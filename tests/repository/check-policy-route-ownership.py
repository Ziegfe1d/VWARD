#!/usr/bin/env python3
"""Exercise the normal IP-category reconcile and restore entry points with a fake Keenetic."""

import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "components/policy-sync/scripts/vward-policy-sync.sh"
LIVE = "object-group fqdn service\n    include example.org\n!\ndns-proxy\n    route object-group service OpkgTun4 auto\n!\n"
NET = "198.51.100.0/24"
SAVE = "system configuration save"


def route(net, tunnel="OpkgTun4"):
    ip, bits = net.split("/")
    return f"ip route {ip} {'255.255.255.0 ' if bits == '24' else ''}{tunnel} auto"


class Fixture:
    def __init__(self, path, shell):
        self.path = path
        self.shell = shell
        self.state = path / "state"
        (self.state / "catalog").mkdir(parents=True)
        (path / "tmp").mkdir()
        proc = path / "proc"
        proc.mkdir()
        (proc / "cpuinfo").write_text("processor : 0\n")
        (proc / "loadavg").write_text("0.00 0.00 0.00 1/1 1\n")
        (proc / "meminfo").write_text("MemAvailable: 65536 kB\n")
        self.owned = self.state / "owned.dynamic.routes"
        self.last_good = self.state / "owned.last-good"
        self.pending = self.state / "shrink.pending"
        self.running = path / "running"
        self.running.write_text(LIVE)
        (path / "hints").write_text("example.org|fixture|sample\n")
        (self.state / "catalog/sample.cidr").write_text(NET + "\n")
        (path / "lists.conf").write_text("smartdns_guard=0\n")
        self.script = path / "policy-sync.sh"
        self.script.write_text(SCRIPT.read_text().replace('STATE="/opt/var/lib/vward/policy-sync"', f'STATE="{self.state}"')
                               .replace('HINT_CATALOG="/opt/etc/vward/route-engine/hints-catalog.tsv"', f'HINT_CATALOG="{path}/hints"')
                               .replace('HINT_INCLUDES="/opt/etc/vward/route-engine/hints-includes.tsv"', f'HINT_INCLUDES="{path}/includes"')
                               .replace('LOG="/opt/var/log/vward-policy-sync-sync.log"', f'LOG="{path}/sync.log"'))
        profile = path / "profile.sh"
        profile.write_text(f'''. "{ROOT}/components/runtime/lib/vward-device-profile.sh"
vward_profile_load() {{ VWARD_TUNNEL_INTERFACE=OpkgTun4; VWARD_TUNNEL_DEVICE=opkgtun4; }}
vward_keenetic_part() {{ return 1; }}
vward_running_config() {{
    echo read >> "$FIXTURE/reads"
    [ "${{FIXTURE_NO_READBACK:-0}}" != 1 ] || [ ! -e "$FIXTURE/writes" ] || return 1
    cat "$FIXTURE/running"
}}
ndmc() {{ "{sys.executable}" "$FIXTURE/router.py" "$@"; }}
''')
        (path / "router.py").write_text('''import ipaddress
import os
import sys
from pathlib import Path
p = Path(os.environ["FIXTURE"])
cmd = sys.argv[2]
with (p / "writes").open("a") as f:
    f.write(cmd + "\\n")
if cmd == "system configuration save":
    failure = p / "save-failed"
    if failure.exists():
        reply = failure.read_text()
        if reply:
            print(reply)
            sys.exit(0)
        sys.exit(1)
    sys.exit(0)
remove = cmd.startswith("no ")
parts = cmd.removeprefix("no ").split()
assert parts[:2] == ["ip", "route"], cmd
ip, mask, target = parts[2:5]
if ip == os.getenv("FIXTURE_REJECT"):
    sys.exit(1)
if ip == os.getenv("FIXTURE_NO_EFFECT"):
    sys.exit(0)
prefix = ipaddress.IPv4Network(f"{ip}/{mask}")
key = f"ip route {ip} " + (f"{mask} " if prefix.prefixlen < 32 else "")
running = p / "running"
lines = [line for line in running.read_text().splitlines() if not line.startswith(key)]
if not remove:
    lines.append(key + target + " auto")
running.write_text("\\n".join(lines) + "\\n")
''')
        self.env = dict(os.environ, FIXTURE=str(path), VWARD_PROFILE_LIB=str(profile),
                        VWARD_ADMISSION_LIB=str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
                        VWARD_ROOT_PREFIX=str(path), VWARD_COMPONENT_STATE=str(path / "components"),
                        VWARD_POLICY_EXCLUDED=str(path / "excluded"), VWARD_DOMAIN_LISTS_CONF=str(path / "lists.conf"),
                        VWARD_PROC=str(proc), VWARD_KEENETIC_BUSY="0")

    def sync(self, mode="--reconcile", **env):
        for name in ("writes", "reads"):
            self.path.joinpath(name).unlink(missing_ok=True)
        return subprocess.run(self.shell + [str(self.script), mode], env=self.env | env,
                              capture_output=True, text=True, timeout=30)

    def writes(self):
        log = self.path / "writes"
        return log.read_text().splitlines() if log.exists() else []


def check_empty(shell):
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        f.running.write_text(LIVE + route(NET) + "\n")
        f.owned.write_text(NET + "\n")
        (f.path / "excluded").write_text("sample\n")
        (f.path / "lists.conf").write_text("smartdns_guard=0\nshrink_guard=0\n")
        load = f.path / "proc/loadavg"
        load.write_text("1.00 1.00 1.00 1/1 1\n")
        r = f.sync("--confirm-shrink")
        assert "SHRINK_HELD=busy" in r.stdout and not f.writes(), r
        load.write_text("0.00 0.00 0.00 1/1 1\n")
        r = f.sync("--confirm-shrink")
        assert "SHRINK_HELD=empty_wanted" in r.stdout and not f.writes(), r
        assert f.owned.read_text() == NET + "\n"
        r = f.sync("--confirm-shrink")
        assert r.returncode == 0 and "REMOVED=1" in r.stdout, r
        assert f.writes() == ["no ip route 198.51.100.0 255.255.255.0 OpkgTun4", SAVE], f.writes()
        assert f.owned.read_text() == ""
        assert f.sync().returncode == 0 and f.writes() == []

        many = [f"203.0.113.{n}/32" for n in range(1, 13)]
        f.owned.write_text("\n".join(many) + "\n")
        f.running.write_text(LIVE + "\n".join(map(route, many)) + "\n")
        r = f.sync()
        assert "SHRINK_HELD=empty_wanted" in r.stdout and not f.writes(), r
        assert f.owned.read_text().splitlines() == sorted(many)
        assert f.pending.with_suffix(".pending.routes").exists()

        altered = route(many[0]).removesuffix(" auto") + " metric 10"
        f.running.write_text(f.running.read_text().replace(route(many[0]) + "\n", altered + "\n"))
        r = f.sync("--confirm-shrink")
        assert "SHRINK_HELD=empty_wanted" in r.stdout and "ERROR=SHRINK_ROUTE_CHANGED" in r.stdout, r
        assert not f.writes() and altered in f.running.read_text() and f.owned.read_text().splitlines() == sorted(many)

        previous = f.state / "owned.interface"
        previous.write_text("OpkgTun3\n")
        r = f.sync("--confirm-shrink")
        assert "ERROR=OWNERSHIP_INTERFACE_MISMATCH" in r.stdout and not f.writes(), r
        assert previous.read_text() == "OpkgTun3\n" and f.owned.read_text().splitlines() == sorted(many)


def check_restore(shell):
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        own, foreign, conflict, failed, unconfirmed, good = [f"203.0.113.{n}/32" for n in range(1, 7)]
        f.running.write_text(LIVE + "\n".join([route(own), route(foreign), route(conflict, "ISP")]) + "\n")
        f.owned.write_text(own + "\n")
        f.last_good.write_text("\n".join([own, foreign, conflict, failed, unconfirmed, good, good]) + "\n")
        f.pending.write_text("reason=limit\n")
        fault = {"FIXTURE_REJECT": "203.0.113.4", "FIXTURE_NO_EFFECT": "203.0.113.5"}
        r = f.sync("--restore-last-good", **fault)
        assert r.returncode != 0 and "RESTORED=1" in r.stdout and "SUBNET_SYNC=PARTIAL" in r.stdout, r
        assert f.owned.read_text().splitlines() == [own, good], f.owned.read_text()
        assert route(conflict, "ISP") in f.running.read_text() and f.pending.exists()
        assert f.writes() == [f"ip route 203.0.113.{n} 255.255.255.255 OpkgTun4 auto" for n in (4, 5, 6)] + [SAVE], f.writes()
        assert (f.path / "reads").read_text().splitlines() == ["read", "read"], "restore must use one batch read-back"
        r = f.sync("--restore-last-good", **fault)
        assert r.returncode != 0 and "RESTORED=0" in r.stdout and f.owned.read_text().splitlines() == [own, good], r
        assert all("203.0.113.6" not in write for write in f.writes())

        # A lost read-back after a write never creates a new ownership claim.
        new = "203.0.113.7/32"
        f.last_good.write_text(new + "\n")
        r = f.sync("--restore-last-good", FIXTURE_NO_READBACK="1")
        assert r.returncode != 0 and "RESTORED=0" in r.stdout, r
        assert route(new) in f.running.read_text() and f.owned.read_text().splitlines() == [own, good]
        assert f.pending.exists()
        r = f.sync("--restore-last-good")
        assert r.returncode != 0 and "RESTORED=0" in r.stdout and not f.writes(), r
        assert f.owned.read_text().splitlines() == [own, good] and f.pending.exists()

        # A noncanonical subnet or visibly shortened native config cannot authorize an add.
        f.last_good.write_text("198.51.100.77/24\n")
        r = f.sync("--restore-last-good")
        assert r.returncode != 0 and not f.writes(), r
        f.running.write_text(f.running.read_text() + "\x1b[KCommand::Base: error: incomplete response\n")
        f.last_good.write_text("203.0.113.8/32\n")
        r = f.sync("--restore-last-good")
        assert r.returncode != 0 and not f.writes(), r


def check_save_retry(shell):
    for reply in ("", "Command::Base: error: rejected", "Command::Base error: busy", "\x1b[KCommand::Base: error: rejected"):
        with tempfile.TemporaryDirectory() as work:
            f = Fixture(Path(work), shell)
            previous = "203.0.113.18/32\n"
            f.last_good.write_text(previous)
            failed = f.path / "save-failed"
            failed.write_text(reply)
            r = f.sync()
            assert "ADDED=1" in r.stdout and "CONFIG_SAVE=FAILED" in r.stdout, (reply,r)
            assert f.owned.read_text() == NET + "\n" and f.last_good.read_text() == previous
            failed.unlink()
            r = f.sync()
            assert "ADDED=0" in r.stdout and "CONFIG_SAVE=YES" in r.stdout and f.writes() == [SAVE], r
            assert f.last_good.read_text() == NET + "\n"
            r = f.sync()
            assert "CONFIG_SAVE=NOT_NEEDED" in r.stdout and not f.writes(), r


shells = [["sh"]]
if busybox := shutil.which("busybox"):
    shells.append([busybox, "ash"])
cases = {"empty": check_empty, "restore": check_restore, "save": check_save_retry}
for shell in shells:
    for case in sys.argv[1:] or cases:
        cases[case](shell)
print("POLICY_ROUTE_OWNERSHIP=PASS")
