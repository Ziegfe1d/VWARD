#!/usr/bin/env python3
"""An enabled tunnel can lose active IPv4 routes while its native config stays intact."""

import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "tests/perf/emulator/viva-static-route-lab.sh"
ADMISSION = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
PROFILE = ROOT / "components/runtime/lib/vward-device-profile.sh"

LIVE = (
    "default via 192.0.2.1 dev wan0\n"
    "192.0.2.0/24 dev wan0 proto kernel scope link src 192.0.2.2\n"
    "10.20.30.0/24 dev opkgtun7 proto kernel scope link src 10.20.30.2\n"
    "local 10.20.30.2 dev opkgtun7 table local proto kernel scope host src 10.20.30.2\n"
    "203.0.113.0/25 dev opkgtun7 table 1001 proto static\n"
    "198.19.0.0/16 dev wan0 table 1024 proto static\n"
)
RESTORE_NET = "ip route 198.18.0.0 255.255.0.0 OpkgTun7 auto"
RESTORE_HOST = "ip route 203.0.113.128 OpkgTun7 auto"
CONFIG = (
    "interface OpkgTun7\n    description VPN\n!\n"
    f"{RESTORE_NET}\n{RESTORE_HOST}\n"
    "ip route 203.0.113.0 255.255.255.128 OpkgTun7 auto\n"  # already active
    "ip route 198.19.0.0 255.255.0.0 OpkgTun7 auto\n"  # exact live foreign route
    "ip route 198.20.0.0 255.255.0.0 OpkgTun7 auto\n"  # exact configured foreign route
    "ip route 198.20.0.0 255.255.0.0 Wireguard8 auto\n"
    "ip route 198.22.0.0 255.255.0.0 OpkgTun7\n"  # native option changed by owner
    "ip route 198.23.0.0 255.255.0.0 OpkgTun7 auto\n"  # configured, ownership was never recorded
    "ip route 192.0.2.8 192.0.2.1\n"  # unrelated host with an IPv4 gateway
    "ip route 0.0.0.0 0.0.0.0 OpkgTun7 auto\n"
)
OWNED = ("198.18.0.0/16\n203.0.113.128/32\n203.0.113.0/25\n198.19.0.0/16\n"
         "198.20.0.0/16\n198.22.0.0/16\n198.24.0.0/16\n0.0.0.0/0\n")


def fail(message):
    raise SystemExit(f"STATIC_ROUTE_RECOVERY=FAIL: {message}")


def run(shell):
    with tempfile.TemporaryDirectory() as tmp:
        t = Path(tmp)
        live = LIVE if len(shell) == 1 else LIVE.replace(" proto kernel", "").replace(" proto static", "")
        (t / "tmp").mkdir()
        (t / "policy").mkdir()
        (t / "policy/owned.dynamic.routes").write_text(OWNED)
        (t / "policy/owned.interface").write_text("OpkgTun7\n")
        net = t / "sys/opkgtun7"
        net.mkdir(parents=True)
        (net / "ifindex").write_text("20\n")
        (net / "flags").write_text("0x1003\n")
        (t / "config").write_text(CONFIG)
        (t / "uptime").write_text("900.00 1.00\n")
        (t / "agents.conf").write_text("all=act\n")
        (t / "interface").write_text("up\nup\nyes\n\n")
        (t / "fib").write_text(live + "198.18.0.0/16 dev opkgtun7 proto static\n"
                               "203.0.113.128 dev opkgtun7 proto static\n"
                               "198.20.0.0/16 dev wg8 proto static\n"
                               "198.22.0.0/16 dev opkgtun7 proto static\n"
                               "198.24.0.0/16 dev opkgtun7 proto static\n")
        (t / "profile.sh").write_text(""". "$REAL_PROFILE"
vward_profile_load() { VWARD_TUNNEL_INTERFACE=OpkgTun7; VWARD_TUNNEL_DEVICE=opkgtun7; }
vward_valid_ifname() { return 0; }
vward_interface_state() { cat "$FIXTURE/interface"; }
ndmc() { "$FIXTURE/ndmc" "$@"; }
""")
        (t / "ip").write_text("""#!/bin/sh
[ "$*" = '-4 -o route show table all' ] || exit 2
cat "$FIXTURE/fib"
""")
        (t / "ndmc").write_text(f"""#!/bin/sh
[ "$1" = -c ] || exit 2
if [ "$2" = 'show running-config' ]; then
    echo config >> "$FIXTURE/reads"
    exec cat "$FIXTURE/config"
fi
printf '%s\\n' "$2" >> "$FIXTURE/writes"
[ ! -e "$FIXTURE/timeout" ] || exit 124
case "$2" in
    '{RESTORE_NET}') echo '198.18.0.0/16 dev opkgtun7 proto static' ;;
    '{RESTORE_HOST}') echo '203.0.113.128 dev opkgtun7 proto static' ;;
    *) exit 2 ;;
esac >> "$FIXTURE/fib"
[ ! -e "$FIXTURE/late-answer" ] || exit 124
""")
        for name in ("ip", "ndmc"):
            (t / name).chmod(0o755)
        env = dict(os.environ, FIXTURE=str(t), REAL_PROFILE=str(PROFILE), VWARD_PROFILE_LIB=str(t / "profile.sh"),
                   VWARD_ADMISSION_LIB=str(ADMISSION), VWARD_ROOT_PREFIX=str(t),
                   VWARD_SYSFS_NET=str(t / "sys"), VWARD_UPTIME_FILE=str(t / "uptime"),
                   VWARD_COMPONENT_STATE=str(t / "components"),
                   VWARD_DOMAIN_LISTS_CONF=str(t / "lists.conf"), VWARD_STATIC_ROUTES_IP=str(t / "ip"),
                   VWARD_STATIC_ROUTES_POLICY=str(t / "policy"), VWARD_STATIC_ROUTES_STATE=str(t / "state"),
                   VWARD_AGENTS_CONF=str(t / "agents.conf"), VWARD_STATIC_ROUTES_LOG=str(t / "recovery.log"),
                   VWARD_KEENETIC_BUSY="0", VWARD_FOREGROUND="1")

        def commands():
            return (t / "writes").read_text().splitlines() if (t / "writes").exists() else []

        def tick(uptime, settings=env):
            (t / "uptime").write_text(f"{uptime}.00 1.00\n")
            return subprocess.run(shell + [str(SCRIPT), "static-routes"], env=settings, text=True,
                                  capture_output=True, timeout=10)

        def result_is(expected):
            return (t / "state/status").read_text().splitlines()[0] == f"RESULT={expected}"

        # A legacy ledger can contain a foreign route recorded by --restore-last-good (#76).
        # Missing configuration must never authorize the new writer based on that ledger.
        initial_fib = (t / "fib").read_text()
        (t / "fib").write_text(live)
        tick(780)
        tick(840)
        if commands() or (t / "reads").exists():
            fail("the default mode treated legacy ownership as permission to write")
        (t / "lists.conf").write_text("static_route_recovery=1\n")
        implicit = t / "opt/var/lib/vward/policy-sync"
        implicit.parent.mkdir(parents=True)
        shutil.copytree(t / "policy", implicit)
        settings = {key: value for key, value in env.items() if key != "VWARD_STATIC_ROUTES_POLICY"}
        tick(850, settings)
        tick(870, settings)
        if commands() or (t / "reads").exists():
            fail("the exercise must require an explicit fixture ledger")
        (t / "fib").write_text(initial_fib)

        tick(900)
        tick(960)
        if commands() or (t / "reads").exists():
            fail("healthy routes should require no native configuration call")
        (net / "flags").write_text("0x1002\n")
        large_fib = "".join(f"10.{n // 256}.{n % 256}.9 dev wan0 proto static\n" for n in range(34356))
        (t / "fib").write_text(live + large_fib)
        tick(1020)
        if commands() or not result_is("waiting_vpn"):
            fail("a down tunnel must not trigger native route writes")
        (net / "flags").write_text("0x1003\n")
        tick(1080)
        if commands():
            fail("a reconnect must settle before the route recovery writes")
        (t / "tmp/vward-update-requested").touch()
        tick(1140)
        if commands():
            fail("the runtime update barrier must prevent native writes")
        (t / "tmp/vward-update-requested").unlink()
        (t / "components").mkdir()
        (t / "components/policy-sync.disabled").touch()
        tick(1170)
        if commands() or (t / "reads").exists():
            fail("disabled policy-sync must not authorize recovery")
        (t / "components/policy-sync.disabled").unlink()
        (t / "late-answer").touch()
        result = tick(1200)
        if commands() != [RESTORE_NET]:
            fail(f"only one native write is allowed per tick: {commands()}, rc={result.returncode}")
        result = tick(1260)
        if commands() != [RESTORE_NET, RESTORE_HOST]:
            fail(f"after reconnect, reissue only exact owned commands missing from FIB: {commands()}, rc={result.returncode}")
        if "198.18.0.0/16 dev opkgtun7 proto static\n" not in (t / "fib").read_text():
            fail("the reissued route never reached the live IPv4 table")
        if (t / "config").read_text() != CONFIG or (t / "policy/owned.dynamic.routes").read_text() != OWNED:
            fail("recovery altered configured routes or ownership")
        tick(1320)
        if commands() != [RESTORE_NET, RESTORE_HOST]:
            fail("a repeat must leave the reactivated routes alone")

        (t / "fib").write_text("incomplete route dump\n" + live)
        if tick(1380).returncode == 0 or not result_is("unknown"):
            fail("malformed dump must not give a healthy result")
        (t / "fib").write_text(live)
        (t / "config").write_text(f"{RESTORE_NET}\n{RESTORE_HOST}\n")
        if tick(1620).returncode == 0 or not result_is("unknown") or len(commands()) != 2:
            fail("partial running config must not authorize replay")
        (t / "config").write_text(CONFIG)
        (t / "timeout").touch()
        if tick(1920).returncode == 0 or commands()[2:] != [RESTORE_NET]:
            fail("an unconfirmed native write must suspend the current batch")
        (t / "timeout").unlink()
        if tick(2220).returncode == 0 or commands()[2:] != [RESTORE_NET] or not result_is("blocked"):
            fail("an unconfirmed native write must block subsequent replay")


run(["sh"])
if busybox := shutil.which("busybox"):
    run([busybox, "ash"])
print("STATIC_ROUTE_RECOVERY=PASS")
