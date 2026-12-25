#!/usr/bin/env python3
"""Chaos run on the router emulator: VWARD's minute jobs under faults, minute by minute.

The emulated clock moves one minute a round (a stand-in for date in /opt/bin); each round
runs what cron runs every minute (route engine watchdog, tunnel health + guard, runtime
watchdog, WAN guard, the DNS guard's «scheduler.sh dns») and every five minutes (the ads
scheduler round, route reconciler, Wi-Fi scheduler). Faults are flags the fake router tools read:

  wan            no internet (pings, sites, Keenetic's internet status)
  tunnel         the VPN server is silent (old handshake, nothing through nwg1)
  wan-flap       the internet comes and goes every minute
  dns            the router's DNS does not answer
  ndmc-refuse    Keenetic refuses every change
  ndmc-slow      every Keenetic command takes 8 s
  agh            AdGuard Home does not answer (agh-down: its port closed too; agh-loop: a new
                 process every minute); agh-blip: silent for two minutes only; agh-silent 4
                 minutes (fix.34, observation: the journal only), agh-silent-long 11 (out,
                 hold while TCP ownership differs, back after ownership matches),
                 agh-native-leftover (healthy legacy listener, native DNS stays selected)
  kill           a job killed with SIGKILL in the middle, every round
  twice          every job started twice at the same time

Broken environment (ROADMAP 4.5: what broke on routers, not what the healthy emulator shows);
these also run the updater and the hourly maintenance in their first and last fault minute:
  curl-https-crash  curl dies on every https:// («Illegal instruction», Entware's OpenSSL)
  jq-crash          jq dies on every call (SIGSEGV)
  wget-crash        no curl at all, BusyBox wget of /opt/bin dies (SIGSEGV)
  rci-slow          Keenetic answers RCI in 8 s
  agh-broken        AdGuard Home is not running and its program dies on --version
  opkg-missing      opkg has no package to install
A crash is tolerated, a crash loop is not: curl on HTTPS at most twice a scenario (VWARD
remembers it for an hour), wget once (remembered until a reboot), AdGuard Home's start
script never while its program is broken.

What must hold, under each fault and after it:
  * no job hangs (60 s) or dies of a shell error (syntax, «not found», bad number);
  * no change to Keenetic repeats without end (the same command more than 6 times in a
    scenario is a loop);
  * a lock left by a job that is gone is taken over by the next round (the job runs on);
  * after the fault the guards come back: the tunnel guard is not in fail-open, the route
    engine runs.
Needs root (chroot, mknod, mount).
  check-chaos-emulated.py [--scenario NAME] [--report FILE]
"""
import argparse
import collections
import json
import os
import re
import select
import shutil
import signal
import subprocess
import sys
import tempfile
import time
from pathlib import Path

REPO = Path(__file__).resolve().parents[2]
PATH_ENV = "/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"

MINUTE_JOBS = [
    ("route-engine watchdog", "/opt/etc/init.d/S91vward-route-engine start"),
    ("tunnel health", "/opt/bin/vward-tunnel-health.sh"),
    ("tunnel guard", "/opt/bin/vward-tunnel-guard.sh"),
    ("runtime watchdog", "/opt/etc/init.d/S92vward-runtime start"),
    ("WAN guard", "/opt/bin/vward-wan-guard.sh"),
    # Owner 08.11 (housekeeping's cron): the DNS guard keeps its own minute line, the rest of the
    # ads scheduler runs every 5 minutes.
    ("ads scheduler", "/opt/bin/vward-ads-privacy-scheduler.sh dns"),
]
FIVE_JOBS = [
    ("ads scheduler round", "/opt/bin/vward-ads-privacy-scheduler.sh"),
    ("route reconciler", "/opt/bin/vward-route-reconciler.sh"),
    ("Wi-Fi scheduler", "/opt/bin/vward-wifi-client-scheduler.sh"),
]

# (name, minutes with the fault, minutes after it, fault flags)
SCENARIOS = [
    ("healthy", 0, 4, []),
    ("wan", 6, 6, ["wan"]),
    ("tunnel", 8, 8, ["tunnel"]),
    ("wan-flap", 8, 6, ["wan-flap"]),
    ("dns", 4, 4, ["dns"]),
    ("ndmc-refuse", 6, 6, ["ndmc-refuse", "tunnel"]),
    ("ndmc-slow", 3, 4, ["ndmc-slow"]),
    ("kill", 4, 4, ["kill"]),
    ("twice", 3, 3, ["twice"]),
    ("agh-silent", 4, 4, ["agh"]),
    ("agh-silent-long", 11, 5, ["agh"]),
    ("agh-native-leftover", 0, 4, []),
    ("agh-blip", 2, 4, ["agh"]),
    ("agh-loop", 6, 8, ["agh-loop"]),
    ("agh-down", 5, 5, ["agh", "agh-down"]),
    ("curl-https-crash", 4, 3, ["curl-https-crash"]),
    ("jq-crash", 4, 4, ["jq-crash"]),
    ("wget-crash", 3, 3, ["wget-crash"]),
    ("rci-slow", 3, 3, ["rci-slow"]),
    ("agh-broken", 4, 3, ["agh-broken", "agh", "agh-down"]),
    ("opkg-missing", 2, 2, ["opkg-missing"]),
]
BROKEN = {"curl-https-crash", "jq-crash", "wget-crash", "rci-slow", "agh-broken", "opkg-missing"}
# The hourly work, run in the first and last minute of a broken-environment fault.
BROKEN_JOBS = [
    ("updater", "/opt/share/vward/updater/current/vward-update-watch.sh --once"),
    ("housekeeping", "/opt/bin/vward-housekeeping.sh"),
]

SHELL_ERRORS = re.compile(r"syntax error|unexpected|not found|bad number|integer expression|"
                          r"arithmetic|Segmentation|Illegal|can't open|Permission denied|parameter not set", re.I)
# Fake tools and expected messages that look like errors but are not VWARD's.
SHELL_OK = re.compile(r"curl: \(28\)|no servers could be reached|/emu/|Command::Base error")
JOB_TIMEOUT = 60
LOOP_LIMIT = 6
AGH_ENDPOINT = "192.0.2.1:65053"
AGH_LINE = "ip name-server " + AGH_ENDPOINT
AGH_REMOVE = "no " + AGH_LINE
AGH_RESTORE_HOLD = "DNS_CHAIN_RESTORE_HOLD|reason=legacy_ownership_unverified"


def sync_dns_proc_net(root):
    """The socket rows must agree with the emulator's netstat, not the CI host's /proc/net.

    AdGuardHome --fixture-idle provides executable identity, not a real socket.  The
    DNS guard also reads /proc/net/udp{,6} directly to find orphaned name servers.
    Without this view a slow soak can remove a healthy modeled DNS listener.
    """
    emu = root / "emu"
    net = emu / "proc-net"
    net.mkdir(exist_ok=True)
    head = "  sl  local_address rem_address   st\n"
    udp = head + "   0: 00000000:0035 00000000:0000 07\n"
    tcp = head
    # Keep the same predicate as the netstat stand-in.  A silent application can
    # still own a socket; only its absent PID or the closed-port fault removes it.
    if (emu / "agh-pid").read_text().strip() and not (emu / "fault-agh-down").exists():
        udp += f"   1: 010200C0:{int(AGH_ENDPOINT.rsplit(':', 1)[1]):04X} 00000000:0000 07\n"
        tcp += f"   0: 010200C0:{int(AGH_ENDPOINT.rsplit(':', 1)[1]):04X} 00000000:0000 0A\n"
    for name, rows in (("udp", udp), ("tcp", tcp), ("udp6", head), ("tcp6", head)):
        target = net / name
        if target.exists() and target.read_text() == rows:
            continue
        with tempfile.NamedTemporaryFile(mode="w", dir=net, delete=False) as f:
            f.write(rows)
        os.replace(f.name, target)


def sh(root, command, timeout=JOB_TIMEOUT, background=False):
    # Refresh before each command, including directly injected PID changes.
    sync_dns_proc_net(root)
    cmd = ["env", "-i", f"PATH={PATH_ENV}", "HOME=/root", "VWARD_EMU_DNS_INTERVAL=1",
           "VWARD_PROC_NET=/emu/proc-net",
           # Some BusyBox builds prefer compiled applets over PATH. Explicit
           # existing tool overrides keep the emulator's socket/DNS observation
           # on its modeled tools, never host network or host socket luck.
           "VWARD_NSLOOKUP=/opt/bin/nslookup", "VWARD_NETSTAT=/opt/bin/netstat",
           "VWARD_PIDOF=/opt/bin/pidof", "VWARD_IP=/opt/sbin/ip",
           "chroot", str(root), "/bin/sh", "-c", command]
    if background:
        return subprocess.Popen(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, start_new_session=True)
    t0 = time.time()
    try:
        r = subprocess.run(cmd, stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True, timeout=timeout)
        return r.returncode, r.stdout, time.time() - t0
    except subprocess.TimeoutExpired as e:
        return "timeout", (e.stdout or "") if isinstance(e.stdout, str) else "", time.time() - t0


def build(tmp, legacy_core=False):
    root = tmp / "root"
    subprocess.run([str(REPO / "tests/perf/emulator/build-rootfs.sh"), str(root)], check=True, stdout=subprocess.DEVNULL)
    if legacy_core:
        core = os.environ.get("VWARD_EMULATOR_CORE_BIN")
        if not core or not Path(core).is_file():
            raise RuntimeError("legacy DNS emulator requires the pinned Linux host core in VWARD_EMULATOR_CORE_BIN")
        target = root / "opt/share/vward/core/vward-core"
        target.parent.mkdir(parents=True, exist_ok=True)
        shutil.copyfile(core, target)
        target.chmod(0o755)
        # This host binary is installed for the real legacy DNS scope command.
        # Preserve the Shell route-engine fixture used by chaos and stress and by
        # automation's engine-kill (Shell process identity/pidfile). Installing
        # a runnable core otherwise changes the engine under test to Go.
        # Use the product's explicit Shell selection, not a fake engine/status.
        shell_mode = root / "opt/etc/vward/route-engine/engine.shell"
        shell_mode.parent.mkdir(parents=True, exist_ok=True)
        shell_mode.touch()
        # Legacy shell emulator has fake curl/ndmc, not a TCP RCI server.
        # Keep panel writes on its real Shell path as well; the installed core
        # remains executable for the independently tested DNS scope reader.
        (shell_mode.parent / "core.panel.off").touch()
        # Native RCI returns a complete frame. Keep the emulator's raw mutable
        # configuration in one place; the framing is part of the modeled RCI
        # reply, never a fake implementation of core's scope check.
        curl = root / "opt/bin/curl"
        old = """\"$JQ\" -Rn '{message: [inputs]}' < /emu/running-config"""
        frame = """{ printf '%s\\n' '! $$$ Model: Fixture' '! $$$ Version: 5.1.10' '! $$$ Agent: default' 'system' ' hostname emulated' '!'; cat /emu/running-config; if [ -e /emu/fault-native-frame ]; then printf '...\\n'; else printf '!\\n'; fi; } | "$JQ" -Rn '{message: [inputs]}'"""
        raw = curl.read_text()
        if raw.count(old) != 1:
            raise RuntimeError("native RCI fixture source not found exactly once")
        curl.write_text(raw.replace(old, frame, 1))
    # The clock moves a minute a round: date answers with the emulated time.
    (root / "emu/clock-offset").write_text("0\n")
    date = root / "opt/bin/date"
    date.write_text('#!/bin/sh\n'
                    'case " $* " in *" -d "*|*" -r "*|*" -s "*|*" -u -d "*) exec /bin/busybox date "$@" ;; esac\n'
                    'o=$(cat /emu/clock-offset 2>/dev/null); case "$o" in ""|*[!0-9]*) o=0 ;; esac\n'
                    'exec /bin/busybox date -d "@$(( $(/bin/busybox date +%s) + o ))" "$@"\n')
    date.chmod(0o755)
    (root / "opt/var/run/vward").mkdir(parents=True, exist_ok=True)
    # AdGuard Home in the DNS chain: its settings, Keenetic handing it the queries, and
    # stand-ins for what the DNS guard asks (its port open, its answers, its process id).
    agh = root / "opt/etc/AdGuardHome"; agh.mkdir(parents=True, exist_ok=True)
    (agh / "AdGuardHome.yaml").write_text("dns:\n  bind_hosts:\n    - 192.0.2.1\n  port: 65053\n  upstream_dns:\n    - 9.9.9.10\n")
    rc = root / "emu/running-config"
    rc.write_text(AGH_LINE + "\n" + rc.read_text())
    # Read-only panel emulators need inventory claims, not ownership.
    # The scenarios that verify restoration replace both with a true PID.
    for marker in ("agh-pid", "agh-good-pid"):
        (root / "emu" / marker).write_text("4321\n")
    for name, body in (
        ("netstat", '#!/bin/sh\npid=$(cat /emu/agh-pid)\n'
                    'if [ ! -e /emu/fault-agh-down ] && [ -n "$pid" ]; then\n'
                    '  owner=$pid; [ ! -e /emu/fault-agh-unverified-owner ] || owner=1\n'
                    '  echo "udp 0 0 192.0.2.1:65053 0.0.0.0:* $pid/AdGuardHome"\n'
                    '  echo "tcp 0 0 192.0.2.1:65053 0.0.0.0:* LISTEN $owner/fixture"\n'
                    'fi\n'
                    'echo "udp 0 0 0.0.0.0:53 0.0.0.0:* 1/ndnproxy"\n'),
        ("pidof", '#!/bin/sh\n[ "$1" = AdGuardHome ] && { [ -s /emu/agh-pid ] && cat /emu/agh-pid && exit 0; exit 1; }\nexec /bin/busybox pidof "$@"\n'),
    ):
        f = root / "opt/bin" / name; f.write_text(body); f.chmod(0o755)
    ns = root / "opt/bin/nslookup"
    ns.write_text(ns.read_text().replace("#!/bin/sh\n", '#!/bin/sh\ncase "$2" in *:65053) [ ! -e /emu/fault-agh ] || { echo ";; connection timed out; no servers could be reached"; exit 1; } ;; esac\n'
                                         '[ ! -e /emu/fault-wan ] || { echo ";; connection timed out; no servers could be reached"; exit 1; }\n', 1))
    nd = root / "bin/ndmc"
    nd.write_text(nd.read_text().replace("    show*) : ;;", "    'show ip name-server') if grep -Fqx 'ip name-server 192.0.2.1:65053' /emu/running-config; then printf '  address: 192.0.2.1\\n     port: 65053\\n'; fi; printf '  address: 198.51.100.53\\n' ;;\n"
                  "    show*) : ;;\n"
                  "    'no ip name-server '*) printf '%s\\n' \"$cmd\" >> /emu/ndmc-changes.log; arg=${cmd#no ip name-server }; case \"$arg\" in *\" \"*) grep -vx \"ip name-server $arg\" /emu/running-config > /emu/rc.n ;; *) awk -v n=\"$arg\" '!($1==\"ip\" && $2==\"name-server\" && $3==n)' /emu/running-config > /emu/rc.n ;; esac; cat /emu/rc.n > /emu/running-config ;;\n"
                  "    'ip name-server '*) printf '%s\\n' \"$cmd\" >> /emu/ndmc-changes.log; { echo \"$cmd\"; cat /emu/running-config; } > /emu/rc.n; cat /emu/rc.n > /emu/running-config ;;", 1))
    # Stand-ins a broken-environment profile switches to crashing (a flag in /emu): jq, BusyBox
    # wget of /opt/bin, AdGuard Home's program; its start script only counts its starts.
    (root / "opt/bin/jq").rename(root / "opt/bin/jq.real")
    (root / "opt/bin/busybox").unlink()
    for path, body in (
        ("opt/bin/jq", '#!/bin/sh\n[ ! -e /emu/fault-jq-crash ] || { echo jq >> /emu/crash.log; kill -SEGV $$; }\nexec /opt/bin/jq.real "$@"\n'),
        ("opt/bin/busybox", '#!/bin/sh\n[ "$1" != wget ] || [ ! -e /emu/fault-wget-crash ] || { echo wget >> /emu/crash.log; kill -SEGV $$; }\nexec /bin/busybox "$@"\n'),
        ("opt/etc/init.d/S99adguardhome", '#!/bin/sh\necho "$1" >> /emu/agh-starts.log\n'),
    ):
        f = root / path; f.write_text(body); f.chmod(0o755)
    subprocess.run(["cc", "-O2", "-static", "-o", str(root / "opt/bin/AdGuardHome"),
                    str(REPO / "tests/perf/emulator/fakes/adguardhome.c")], check=True)
    subprocess.run(["mount", "-t", "proc", "proc", str(root / "proc")], check=True)
    subprocess.run(["mount", "--bind", str(root / "opt"), str(root / "opt")], check=True)
    return root


def start_agh_fixture(root):
    proc = subprocess.Popen(["chroot", str(root), "/opt/bin/AdGuardHome", "--fixture-idle"],
                            stdout=subprocess.PIPE, stderr=subprocess.STDOUT, text=True)
    try:
        if not select.select([proc.stdout], [], [], 5)[0] or proc.stdout.readline().strip() != "ready":
            raise RuntimeError("legacy fixture process did not start")
        rc, path, _ = sh(root, f"readlink -f /proc/{proc.pid}/exe", timeout=5)
        if rc != 0 or path.strip() != "/opt/bin/AdGuardHome":
            raise RuntimeError("legacy fixture has no exact executable identity")
        for marker in ("agh-pid", "agh-good-pid"):
            (root / "emu" / marker).write_text(f"{proc.pid}\n")
    except BaseException:
        proc.kill()
        proc.wait()
        raise
    finally:
        proc.stdout.close()
    return proc


def stop_agh_fixture(proc):
    if proc is not None:
        proc.terminate()
        try:
            proc.wait(timeout=5)
        except subprocess.TimeoutExpired:
            proc.kill()
            proc.wait()


def select_legacy_fixture(root):
    (root / "opt/etc/vward/dns-mode.conf").write_text("mode=agh\n")


def setup_agh_scenario(root, name):
    rc = root / "emu/running-config"
    chain = root / "tmp/vward-dns-chain"
    mode = root / "opt/etc/vward/dns-mode.conf"
    shutil.rmtree(chain, ignore_errors=True)
    mode.unlink(missing_ok=True)
    rows = [line for line in rc.read_text().splitlines() if line != AGH_LINE]
    if name == "agh-native-leftover":
        mode.write_text("mode=native\n")
        # A stale receipt cannot restore legacy DNS when native was selected.
        chain.mkdir(mode=0o700)
        prior = chain / "restore.endpoint"
        prior.write_text(AGH_ENDPOINT + "\n")
        prior.chmod(0o600)
    else:
        rows.insert(0, AGH_LINE)
        if name == "agh-silent-long":
            select_legacy_fixture(root)
    rc.write_text("\n".join(rows) + "\n")


def check_agh_socket_observation(root):
    """Exercise the real orphan guard with both socket states, not host port luck."""
    chain = root / "tmp/vward-dns-chain"
    rc = root / "emu/running-config"
    initial = rc.read_text().splitlines()
    before = len(ndmc_changes(root))
    since = chain / "orphan.65053.since"
    command = ("VWARD_DNS_ORPHAN_EVERY_MIN=0 VWARD_DNS_ORPHAN_SETTLE=0 "
               "/opt/bin/vward-ads-privacy-dns-guard.sh orphan")
    select_legacy_fixture(root)
    chain.mkdir(parents=True, exist_ok=True)
    since.write_text(f"{int(time.time()) - 660}\n")
    try:
        scope = "/opt/share/vward/core/vward-core dns-legacy-scope " + AGH_ENDPOINT
        status, out, _ = sh(root, scope)
        if status != 0 or out.strip() != AGH_LINE:
            raise RuntimeError(f"real core did not observe the selected exact legacy global row: {out}")
        # Even an old absence observation must be cleared when the modeled socket exists.
        status, out, _ = sh(root, command)
        if status != 0 or since.exists() or rc.read_text().splitlines() != initial:
            raise RuntimeError(f"healthy orphan socket view did not clear the stale observation: {out}")
        # A closed socket is genuinely observable. The first look only records absence.
        (root / "emu/fault-agh-down").touch()
        status, out, _ = sh(root, command)
        if status != 0 or not since.exists() or rc.read_text().splitlines() != initial:
            raise RuntimeError(f"closed orphan socket view did not record absence: {out}")
        since.write_text(f"{int(time.time()) - 660}\n")
        # A foreign row at the same endpoint must prevent unqualified removal.
        foreign = AGH_LINE + " foreign.example"
        rc.write_text("\n".join(initial + [foreign]) + "\n")
        status, out, _ = sh(root, command)
        if status != 0 or rc.read_text().splitlines() != initial + [foreign] or AGH_REMOVE in ndmc_changes(root)[before:]:
            raise RuntimeError("ambiguous same-endpoint scope was mutated")
        # Any incomplete framed native response is non-proof. Only the exact
        # live row, without foreign scope, may finally be removed.
        rc.write_text("\n".join(initial) + "\n")
        (root / "emu/fault-native-frame").touch()
        status, out, _ = sh(root, scope)
        if status == 0:
            raise RuntimeError("truncated native frame accepted by real core")
        status, out, _ = sh(root, command)
        if status != 0 or rc.read_text().splitlines() != initial or AGH_REMOVE in ndmc_changes(root)[before:]:
            raise RuntimeError("malformed native frame authorized orphan removal")
        (root / "emu/fault-native-frame").unlink()
        # A HOLD never consumes the successful-removal rate limit.
        if (chain / "outs").exists():
            raise RuntimeError("HOLD consumed the successful-removal budget")
        since.write_text(f"{int(time.time()) - 660}\n")
        status, out, _ = sh(root, command)
        if status != 0 or rc.read_text().splitlines() != [line for line in initial if line != AGH_LINE]:
            raise RuntimeError(f"confirmed orphan socket was not removed exactly: {out}")
        # A healthy response alone is not enough: the fixture process has actual executable
        # identity and both modeled socket owners match it, so normal tick can restore it.
        (root / "emu/fault-agh-down").unlink()
        for _ in range(3):
            status, out, _ = sh(root, "/opt/bin/vward-ads-privacy-dns-guard.sh tick")
            if status != 0:
                raise RuntimeError(f"orphan restoration tick failed: {out}")
        changes = [c for c in ndmc_changes(root)[before:] if c != "system configuration save"]
        if rc.read_text().splitlines() != initial or changes != [AGH_REMOVE, AGH_LINE]:
            raise RuntimeError(f"orphan restoration did not perform exactly one remove/restore: {changes}")
        print("AGH_SOCKET_VIEW=PASS healthy clears stale absence, closed port detected and restored", flush=True)
    finally:
        (root / "emu/fault-agh-down").unlink(missing_ok=True)
        (root / "emu/fault-native-frame").unlink(missing_ok=True)
        setup_agh_scenario(root, "healthy")


def set_faults(root, flags, minute):
    emu = root / "emu"
    for f in ("wan", "tunnel", "dns", "ndmc-refuse", "ndmc-slow", "agh", "agh-down", "agh-unverified-owner", *BROKEN):
        (emu / f"fault-{f}").unlink(missing_ok=True)
    on = set(flags)
    if "wan-flap" in on and minute % 2 == 0:
        on.add("wan")
    for f in on & ({"wan", "tunnel", "dns", "ndmc-refuse", "agh", "agh-down", "agh-unverified-owner"} | BROKEN):
        (emu / f"fault-{f}").write_text("1\n")
    # No curl at all (fix.15: a boot without curl): Keenetic's RCI through BusyBox wget.
    curl, hidden = root / "opt/bin/curl", root / "opt/bin/.curl.hidden"
    if "wget-crash" in on and curl.exists():
        curl.rename(hidden)
    elif "wget-crash" not in on and hidden.exists():
        hidden.rename(curl)
    # An explicit injected loop or dead process ends with the original fixture
    # identity. Keep manually injected restarts in the automation scenarios
    # while those scenarios still control their own PID.
    pid, simulated = emu / "agh-pid", emu / "agh-fault-pid"
    if "agh-broken" in on:
        pid.write_text("")
        simulated.touch()
    elif "agh-loop" in on:
        pid.write_text(f"{5000 + minute}\n")
        simulated.touch()
    elif simulated.exists() or not pid.read_text().strip():
        pid.write_text((emu / "agh-good-pid").read_text())
        simulated.unlink(missing_ok=True)
    if "ndmc-slow" in on:
        (emu / "fault-ndmc-slow").write_text("8\n")
    internet = "wan" not in on
    (emu / "rci-internet.json").write_text(json.dumps({"gateway": {"address": "203.0.113.1"}, "gateway-accessible": internet,
                                                       "dns-accessible": internet, "internet": internet, "reliable": internet}))


def advance(root, seconds=60):
    f = root / "emu/clock-offset"
    f.write_text(f"{int(f.read_text().strip() or 0) + seconds}\n")


def stale_locks(root):
    """Lock folders whose pid file names a process that is gone."""
    out = []
    for base in (root / "tmp", root / "opt/var/run/vward"):
        if not base.exists():
            continue
        for d in base.glob("*.lock"):
            pid_f = d / "pid"
            if d.is_dir() and pid_f.exists():
                pid = pid_f.read_text().strip()
                if pid.isdigit() and not Path(f"/proc/{pid}").exists():
                    out.append(f"{d.relative_to(root)} pid {pid}")
    return out


def ndmc_changes(root):
    f = root / "emu/ndmc-changes.log"
    return f.read_text().splitlines() if f.exists() else []


def run_round(root, minute, flags, findings, scenario, extra=()):
    jobs = list(MINUTE_JOBS) + (list(FIVE_JOBS) if minute % 5 == 0 else []) + list(extra)
    for name, cmd in jobs:
        if "kill" in flags and name in ("tunnel guard", "WAN guard", "ads scheduler", "tunnel health", "route-engine watchdog"):
            p = sh(root, cmd, background=True)
            time.sleep(0.05 + (minute % 4) * 0.07)
            try:
                os.killpg(p.pid, signal.SIGKILL)
            except ProcessLookupError:
                pass
            p.wait()
            continue
        if "twice" in flags:
            a, b = sh(root, cmd, background=True), sh(root, cmd, background=True)
            for p in (a, b):
                try:
                    out, _ = p.communicate(timeout=JOB_TIMEOUT)
                except subprocess.TimeoutExpired:
                    os.killpg(p.pid, signal.SIGKILL); p.communicate()
                    findings.append((scenario, minute, name, "hang (twice)", ""))
                    continue
                check_output(out, scenario, minute, name, findings)
            continue
        rc, out, took = sh(root, cmd)
        if rc == "timeout":
            findings.append((scenario, minute, name, f"hang over {JOB_TIMEOUT} s", ""))
        check_output(out, scenario, minute, name, findings)


# The shell telling that the crashing stand-in of a broken-environment profile died: the
# profile itself, not an error of VWARD (crash loops are counted separately).
CRASH_NOTE = re.compile(r"^(Segmentation fault|Illegal instruction)( \(core dumped\))?$")


def check_output(out, scenario, minute, name, findings):
    for line in (out or "").splitlines():
        if scenario in BROKEN and CRASH_NOTE.match(line.strip()):
            continue
        if SHELL_ERRORS.search(line) and not SHELL_OK.search(line):
            findings.append((scenario, minute, name, "shell error", line.strip()[:200]))


def guard_state(root):
    f = root / "opt/var/lib/vward/tunnel-guard/state"
    if not f.exists():
        for alt in root.glob("opt/**/tunnel-guard*/state"):
            f = alt
            break
    return dict(l.split("=", 1) for l in f.read_text().splitlines() if "=" in l) if f.exists() else {}


def engine_running(root):
    # Chaos and stress intentionally exercise the Shell engine watchdog and
    # its capture process. Go-mode launcher checks belong to the separate core
    # tests; dns-legacy-scope above still executes the genuine installed core.
    # The panel-toggles harness also uses this helper, but its build() does not
    # install a host core and therefore already selects Shell without a marker.
    if ((root / "opt/share/vward/core/vward-core").is_file() and
            not (root / "opt/etc/vward/route-engine/engine.shell").is_file()):
        raise RuntimeError("legacy chaos/stress fixture lost explicit Shell engine selection")
    rc, out, _ = sh(root, "/opt/etc/init.d/S91vward-route-engine status", timeout=30)
    return "Adaptive Live RUNNING" in out


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("--scenario", action="append")
    ap.add_argument("--report")
    args = ap.parse_args()
    if os.geteuid() != 0:
        sys.exit("check-chaos-emulated: needs root")
    tmp = Path(tempfile.mkdtemp(prefix="vward-chaos."))
    root = build(tmp, legacy_core=True)
    findings, summary = [], []
    agh_proc = None
    try:
        agh_proc = start_agh_fixture(root)
        check_agh_socket_observation(root)
        sh(root, "/opt/etc/init.d/S91vward-route-engine start")
        # The lock of a job killed with SIGKILL (a process that is gone): the next run takes it over.
        gone = subprocess.Popen(["true"]); gone.wait()
        lock = root / "tmp/vward-tunnel-health-watch.lock"
        lock.mkdir(parents=True, exist_ok=True)
        (lock / "pid").write_text(f"{gone.pid}\n")
        sh(root, "/opt/bin/vward-tunnel-health.sh")
        if lock.exists():
            findings.append(("healthy", 0, "tunnel health", "stale lock", "the lock of a gone process is not taken over"))
        minute = 0
        for name, bad, after, flags in SCENARIOS:
            if args.scenario and name not in args.scenario:
                continue
            setup_agh_scenario(root, name)
            rc = root / "emu/running-config"
            other_dns = sorted(line for line in rc.read_text().splitlines()
                               if line.startswith("ip name-server ") and line != AGH_LINE)
            before = len(ndmc_changes(root))
            ads_log = root / "opt/var/log/vward-ads-privacy-guard.log"
            log_before = ads_log.read_text() if ads_log.exists() else ""
            would_before = log_before.count("WOULD_TAKE_OUT|")
            holds_before = log_before.count(AGH_RESTORE_HOLD)
            refused_f = root / "emu/ndmc-refused.log"
            refused_before = len(refused_f.read_text().splitlines()) if refused_f.exists() else 0
            for log in ("crash.log", "agh-starts.log"):
                (root / "emu" / log).unlink(missing_ok=True)
            broken = bool(BROKEN & set(flags))
            t0 = time.time()
            prev_stale = []
            for i in range(bad + after):
                minute += 1
                advance(root)
                active = flags if i < bad else []
                # DNS answers alone cannot put back the selected legacy resolver,
                # even after three successes. First report the wrong TCP owner.
                uncertain_owner = name == "agh-silent-long" and 0 <= i - bad < 3
                if uncertain_owner:
                    active = active + ["agh-unverified-owner"]
                set_faults(root, active, minute)
                extra = BROKEN_JOBS if broken and i in (0, bad - 1) else ()
                # The real-time watcher: DNS did not answer, AdGuard Home is not running.
                if "agh-broken" in active:
                    extra = tuple(extra) + (("sentinel dns-fail", "/opt/bin/vward-sentinel-act.sh dns-fail; sleep 2"),)
                run_round(root, minute, active, findings, name, extra)
                if uncertain_owner and (AGH_LINE in rc.read_text().splitlines() or
                                        AGH_LINE in ndmc_changes(root)[before:]):
                    findings.append((name, minute, "-", "unsafe restore", "legacy DNS restored with unverified TCP owner"))
                # A job killed with SIGKILL leaves its lock (no trap runs); the next round must
                # take it over: a lock of a gone process still there a round later is a finding.
                # Only after a round the jobs ran to their end: a job killed again before it gets
                # to its lock cannot take the old one over (CI #726, minute 77: tunnel health takes
                # its lock 0.05-0.14 s after its start on a busy runner and was killed at 0.12 s).
                now_stale = stale_locks(root)
                if "kill" not in active:
                    for lock in now_stale:
                        if lock in prev_stale:
                            findings.append((name, minute, "-", "stale lock", lock))
                prev_stale = now_stale
            changes = ndmc_changes(root)[before:]
            refused = (refused_f.read_text().splitlines() if refused_f.exists() else [])[refused_before:]
            counts = collections.Counter(c for c in changes + refused if c != "system configuration save")
            for cmd, n in counts.items():
                if n > LOOP_LIMIT:
                    findings.append((name, minute, "-", f"loop: {n} times", cmd[:160]))
            running_lines = rc.read_text().splitlines()
            chain_in = AGH_LINE in running_lines
            if name in ("agh-silent-long", "agh-native-leftover"):
                if sorted(line for line in running_lines if line.startswith("ip name-server ") and line != AGH_LINE) != other_dns:
                    findings.append((name, minute, "-", "unexpected DNS change", "other configured name-servers changed"))
            holds = (ads_log.read_text().count(AGH_RESTORE_HOLD) if ads_log.exists() else 0) - holds_before
            if name == "agh-native-leftover":
                if chain_in or AGH_LINE in changes or AGH_REMOVE in changes:
                    findings.append((name, minute, "-", "unexpected legacy write", "native DNS was selected"))
                if holds == 0:
                    findings.append((name, minute, "-", "not reached", "native mode was not checked at legacy restoration gate"))
            elif not chain_in:
                findings.append((name, minute, "-", "not recovered", "AdGuard Home not back in the DNS chain"))
            # fix.34, observation: only 10 minutes of silence in a row take AdGuard Home out; a
            # shorter silence, restarts, a closed port or a slow Keenetic write WOULD_TAKE_OUT only.
            took_out = AGH_REMOVE in changes
            if name in ("agh-blip", "wan", "wan-flap", "ndmc-slow", "rci-slow", "agh-silent", "agh-loop", "agh-down", "agh-broken") and took_out:
                findings.append((name, minute, "-", "too eager", "AdGuard Home taken out though it was not 10 minutes silent (a short pause, restarts, the whole internet down, a slow Keenetic)"))
            if name == "agh-silent-long":
                chain_writes = [c for c in changes if c in (AGH_REMOVE, AGH_LINE)]
                if chain_writes != [AGH_REMOVE, AGH_LINE]:
                    findings.append((name, minute, "-", "wrong legacy recovery sequence", str(chain_writes)))
                if holds == 0:
                    findings.append((name, minute, "-", "not reached", "unverified TCP owner did not reach restoration gate"))
            ads_log = root / "opt/var/log/vward-ads-privacy-guard.log"
            would = ads_log.read_text().count("WOULD_TAKE_OUT|") if ads_log.exists() else 0
            if name in ("agh-silent", "agh-down") and would <= would_before:
                findings.append((name, minute, "-", "not seen", "a silent AdGuard Home is not noted (WOULD_TAKE_OUT) in the journal"))
            crashes = collections.Counter(l.split()[0] for l in (root / "emu/crash.log").read_text().splitlines() if l.strip()) if (root / "emu/crash.log").exists() else collections.Counter()
            if name == "curl-https-crash":
                if crashes["curl"] > 2:
                    who = collections.Counter(" ".join(l.split()[1:]) for l in (root / "emu/crash.log").read_text().splitlines() if l.startswith("curl "))
                    findings.append((name, minute, "-", "crash loop", f"curl crashed on HTTPS {crashes['curl']} times: {who.most_common()}"))
                feed = root / "tmp/vward-update-feed.state"  # in RAM since 08.11
                if not crashes["curl"] or not feed.exists() or "fail_at=" not in feed.read_text():
                    findings.append((name, minute, "-", "not seen", f"the update feed's failure is not noted for «Стабильность» (curl crashes {crashes['curl']})"))
            # The profile reached what it breaks (else it proves nothing).
            for scen, tool in (("jq-crash", "jq"), ("wget-crash", "wget"), ("agh-broken", "AdGuardHome")):
                if name == scen and not crashes[tool]:
                    findings.append((name, minute, "-", "not reached", f"no job ran {tool} under the fault"))
            if name == "wget-crash" and crashes["wget"] > 1:
                findings.append((name, minute, "-", "crash loop", f"BusyBox wget crashed {crashes['wget']} times"))
            if name == "agh-broken":
                starts = (root / "emu/agh-starts.log").read_text().split() if (root / "emu/agh-starts.log").exists() else []
                if starts.count("start"):
                    findings.append((name, minute, "-", "start loop", f"AdGuard Home's start script ran {starts.count('start')} times with a broken program"))
                if crashes["AdGuardHome"] > 1:
                    findings.append((name, minute, "-", "crash loop", f"the broken AdGuard Home program was run {crashes['AdGuardHome']} times"))
                if not (root / "tmp/vward-agh-start/broken").exists():
                    findings.append((name, minute, "-", "not seen", "the broken AdGuard Home program is not noted for the Panel"))
            gs = guard_state(root)
            if gs.get("FAILOPEN_ACTIVE") == "1":
                findings.append((name, minute, "-", "not recovered", "tunnel guard still in fail-open after the fault"))
            if not engine_running(root):
                findings.append((name, minute, "-", "not recovered", "route engine not running after the fault"))
            summary.append({"scenario": name, "minutes": bad + after, "seconds": round(time.time() - t0, 1),
                            "changes": len(changes), "refused": len(refused), "top": counts.most_common(3),
                            "guard": gs.get("LAST_ACTION", ""), "crashes": dict(crashes),
                            "legacy_holds": holds})
    finally:
        stop_agh_fixture(agh_proc)
        sh(root, "/opt/etc/init.d/S91vward-route-engine stop", timeout=30)
        sh(root, "/opt/etc/init.d/S92vward-runtime stop", timeout=30)
        subprocess.run(["umount", "-l", str(root / "opt")], check=False)
        subprocess.run(["umount", "-l", str(root / "proc")], check=False)
    report = {"summary": summary, "findings": [dict(zip(("scenario", "minute", "job", "what", "detail"), f)) for f in findings]}
    if args.report:
        Path(args.report).write_text(json.dumps(report, ensure_ascii=False, indent=1))
    for s in summary:
        print(f"{s['scenario']:12} {s['minutes']:3} min {s['seconds']:6} s  changes {s['changes']:3}  refused {s['refused']:3}  guard {s['guard']}  top {s['top']}" + (f"  crashes {s['crashes']}" if s['crashes'] else ""))
    seen = set()
    for f in findings:
        key = (f[0], f[2], f[3], f[4])
        if key in seen:
            continue
        seen.add(key)
        print("FINDING", f)
    shutil.rmtree(tmp, ignore_errors=True)
    print("CHAOS_EMULATED=" + ("FAIL" if findings else "PASS"))
    sys.exit(1 if findings else 0)


if __name__ == "__main__":
    main()
