#!/usr/bin/env python3
"""Exercise the normal IP-category reconcile and restore entry points with a fake Keenetic."""

import os
import hashlib
import json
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
if cmd == "more flash:startup-config":
    with (p / "saved-reads").open("a") as f:
        f.write("read\\n")
    if os.getenv("FIXTURE_NO_SAVED_READBACK") == "1":
        sys.exit(1)
    saved = p / "saved"
    if saved.exists():
        print(saved.read_text(), end="")
    else:
        print((p / "running").read_text(), end="")
    sys.exit(0)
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
    if os.getenv("FIXTURE_SAVE_NO_EFFECT") != "1":
        (p / "saved").write_text((p / "running").read_text())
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
        # A previous lost running readback left the save obligation pending.
        # Retry only that save, independently verify flash, never adopt/re-add.
        assert r.returncode != 0 and "RESTORED=0" in r.stdout and f.writes() == [SAVE], r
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


def check_conflicts(shell):
    for native_form in ("ip route 203.0.113.5 ISP auto", "ip route 203.0.113.5 255.255.255.255 ISP auto", "ip route 203.0.113.5/32 ISP auto", "ip route 203.0.113.5 OpkgTun4 metric 10", "ip route 203.0.113.5 OpkgTun4 auto\nip route 203.0.113.5 ISP auto"):
        with tempfile.TemporaryDirectory() as work:
            f = Fixture(Path(work), shell)
            before = LIVE + native_form + "\n"
            f.running.write_text(before)
            (f.state / "catalog/sample.cidr").write_text("203.0.113.5/32\n")
            r = f.sync()
            assert r.returncode != 0 and not f.writes(), (native_form, r.stdout, f.writes())
            assert f.running.read_text() == before and not f.owned.read_text() and not f.last_good.exists()
    # Corrupted category content (not a canonical prefix) must never reach NDM.
    for invalid in ("203.0.113.5/24", "1.1.1.1/99", "192.0.2.1/32 extra"):
        with tempfile.TemporaryDirectory() as work:
            f = Fixture(Path(work), shell)
            (f.state / "catalog/sample.cidr").write_text(invalid + "\n")
            r = f.sync()
            assert r.returncode != 0 and not f.writes(), (invalid, r.stdout, f.writes())
    # A single conflict is scoped; a disjoint category route may still be added.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        foreign = "ip route 203.0.113.5 ISP auto\n"
        f.running.write_text(LIVE + foreign)
        (f.state / "catalog/sample.cidr").write_text(NET + "\n203.0.113.5/32\n")
        r = f.sync()
        assert r.returncode != 0 and f.owned.read_text() == NET + "\n" and foreign in f.running.read_text(), (r.stdout, f.writes())
        assert f.writes() == ["ip route 198.51.100.0 255.255.255.0 OpkgTun4 auto", SAVE]
    # A complete frame with the old owned interface is a valid move input.
    # Native readback must confirm withdrawal before the owner can change.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        f.owned.write_text(NET + "\n")
        (f.state / "owned.interface").write_text("OpkgTun3\n")
        f.running.write_text(LIVE + route(NET, "OpkgTun3") + "\n")
        r = f.sync()
        assert r.returncode == 0 and "MOVED=1" in r.stdout and f.owned.read_text() == NET + "\n", (r.stdout, f.writes())
        assert f.writes() == ["no ip route 198.51.100.0 255.255.255.0 OpkgTun3", "ip route 198.51.100.0 255.255.255.0 OpkgTun4 auto", SAVE]
        assert (f.state / "owned.interface").read_text() == "OpkgTun4\n" and route(NET) in f.running.read_text()
    # A recorded legacy route does not authorize removal after a user changed
    # the native target/flags. Preserve it and the ownership journal for audit.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        changed = "ip route 203.0.113.5 ISP auto\n"
        f.running.write_text(LIVE + route(NET) + "\n" + changed)
        f.owned.write_text(NET + "\n203.0.113.5/32\n")
        r = f.sync()
        assert r.returncode != 0 and not f.writes(), (r.stdout, f.writes())
        assert changed in f.running.read_text()
    # No effect despite a successful command is not new ownership.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        r = f.sync(FIXTURE_NO_EFFECT="198.51.100.0")
        assert r.returncode != 0 and not f.owned.read_text() and not f.last_good.exists(), (r.stdout, f.owned.read_text())
    # A removal ACK without effect must preserve ownership and report partial.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        other = "203.0.113.5/32"
        f.running.write_text(LIVE + route(NET) + "\n" + route(other) + "\n")
        f.owned.write_text(NET + "\n" + other + "\n")
        r = f.sync(FIXTURE_NO_EFFECT="203.0.113.5")
        assert r.returncode != 0 and set(f.owned.read_text().splitlines()) == {NET, other} and not f.last_good.exists(), (r.stdout, f.writes())
    # Lost post-write observation is not permission to claim or immediately save
    # the row. A subsequent exact row is foreign/unmanaged unless already owned.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        r = f.sync(FIXTURE_NO_READBACK="1")
        assert r.returncode != 0 and not f.owned.read_text() and not f.last_good.exists() and SAVE not in f.writes(), (r.stdout, f.writes())
        r = f.sync()
        assert not f.owned.read_text() and "EXISTING_UNMANAGED=1" in r.stdout and f.writes() == [SAVE], (r.stdout, f.writes())
    # Save ACK without persistent readback cannot promote last-good.
    for fault in ("FIXTURE_SAVE_NO_EFFECT", "FIXTURE_NO_SAVED_READBACK"):
        with tempfile.TemporaryDirectory() as work:
            f = Fixture(Path(work), shell)
            (f.path / "saved").write_text(LIVE)
            previous = "203.0.113.8/32\n"
            f.last_good.write_text(previous)
            r = f.sync(**{fault: "1"})
            assert r.returncode != 0 and f.last_good.read_text() == previous and (f.state / "owned.dynamic.routes.save-pending").exists(), (fault, r.stdout, f.last_good.read_text())
            r = f.sync()
            assert r.returncode == 0 and f.last_good.read_text() == NET + "\n", (fault, r.stdout)
            assert f.writes() == [SAVE], f.writes()
    print("POLICY_ROUTE_CONFLICTS=PASS")


def check_endpoints(shell):
    def slot(f, host, verified=True):
        etc = f.path / "opt/etc/vward/vless-engine"
        etc.mkdir(parents=True, mode=0o700)
        conf = etc / "v0.json"
        conf.write_text(json.dumps({"inbounds": [{"tag": "tun", "protocol": "tun", "settings": {"name": "opkgtun4", "mtu": 1400}}], "outbounds": [{"tag": "vless", "protocol": "vless", "settings": {"vnext": [{"address": host, "port": 443, "users": [{"id": "fixture"}]}]}}, {"tag": "direct", "protocol": "freedom"}]}))
        digest = hashlib.sha256(conf.read_bytes()).hexdigest() if verified else "0" * 64
        (etc / "v0.applied").write_text(f"{digest}\n{host}:443\nfixture\n")
        (etc / "tunnels.tsv").write_text(f"0\tOpkgTun4\t{host}:443\tfixture\n")
        for p in (conf, etc / "v0.applied", etc / "tunnels.tsv"):
            p.chmod(0o600)
        return etc
    # New broad CIDR contains a positively bound numeric endpoint: HOLD the
    # proposal, never split it or create a competing direct route. An unrelated
    # route must still be usable when no endpoint conflict exists.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        slot(f, "203.0.113.5")
        (f.state / "catalog/sample.cidr").write_text("203.0.113.0/24\n")
        r = f.sync()
        assert r.returncode != 0 and "VPN_ENDPOINT" in r.stdout and not f.writes(), (r.stdout, f.writes())
        assert "203.0.113.5" not in r.stdout and not f.owned.read_text()
        (f.state / "catalog/sample.cidr").write_text(NET + "\n")
        r = f.sync()
        assert r.returncode == 0 and f.owned.read_text() == NET + "\n", (r.stdout, f.writes())
        (f.state / "catalog/sample.cidr").write_text(NET + "\n203.0.113.0/24\n192.0.2.0/24\n")
        r = f.sync()
        assert r.returncode != 0 and "VPN_ENDPOINT_HOLD=1" in r.stdout and f.owned.read_text().splitlines() == ["192.0.2.0/24", NET], (r.stdout, f.writes())
        assert f.writes() == ["ip route 192.0.2.0 255.255.255.0 OpkgTun4 auto", SAVE]
    # Switching the whole owner's tunnel cannot withdraw the previously owned
    # broad endpoint prefix and then skip the add: keep its old topology.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        slot(f, "203.0.113.5")
        f.owned.write_text("203.0.113.0/24\n")
        (f.state / "owned.interface").write_text("OpkgTun3\n")
        before = LIVE + route("203.0.113.0/24", "OpkgTun3") + "\n"
        f.running.write_text(before)
        (f.state / "catalog/sample.cidr").write_text("203.0.113.0/24\n")
        r = f.sync()
        assert r.returncode != 0 and "ERROR=VPN_ENDPOINT_MOVE_HOLD" in r.stdout and not f.writes(), (r.stdout, f.writes())
        assert f.running.read_text() == before and (f.state / "owned.interface").read_text() == "OpkgTun3\n"
    # Last-good recovery uses the same scoped endpoint guard.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        slot(f, "203.0.113.5")
        f.last_good.write_text(NET + "\n203.0.113.0/24\n")
        r = f.sync("--restore-last-good")
        assert r.returncode != 0 and "VPN_ENDPOINT_HOLD=1" in r.stdout and f.owned.read_text() == NET + "\n", (r.stdout, f.writes())
        assert f.writes() == ["ip route 198.51.100.0 255.255.255.0 OpkgTun4 auto", SAVE]
    # Unproven endpoint identity or a hostname is unknown; no guessing a WAN
    # exemption, no removal or splitting of existing CIDRs. Never label it verified.
    for host, good in (("vpn.example.org", True), ("203.0.113.5", False)):
        with tempfile.TemporaryDirectory() as work:
            f = Fixture(Path(work), shell)
            slot(f, host, good)
            f.owned.write_text(NET + "\n")
            f.running.write_text(LIVE + route(NET) + "\n")
            r = f.sync()
            assert "VPN_ENDPOINT_PROOF=HOLD" in r.stdout and not f.writes(), (r.stdout, f.writes())
            assert f.owned.read_text() == NET + "\n"
    # A hostname profile is normal, not permission to stop IP-category sync.
    # Many independent safe CIDRs and existing native/foreign rows still work.
    with tempfile.TemporaryDirectory() as work:
        f = Fixture(Path(work), shell)
        slot(f, "vpn.example.org")
        safe = [f"192.0.2.{i}/32" for i in range(1, 33)]
        foreign = "ip route 203.0.113.5 ISP auto\n"
        f.running.write_text(LIVE + route(NET) + "\n" + foreign)
        f.owned.write_text(NET + "\n")
        (f.state / "catalog/sample.cidr").write_text(NET + "\n" + "\n".join(safe) + "\n")
        r = f.sync()
        assert r.returncode == 0 and "VPN_ENDPOINT_PROOF=HOLD" in r.stdout and "ADDED=32" in r.stdout, (r.stdout, f.writes())
        assert set(f.owned.read_text().splitlines()) == {NET, *safe} and foreign in f.running.read_text()
        assert all("ISP" not in call and "no ip route" not in call for call in f.writes())
    print("POLICY_VPN_ENDPOINT_HOLD=PASS")


shells = [["sh"]]
if busybox := shutil.which("busybox"):
    shells.append([busybox, "ash"])
cases = {"empty": check_empty, "restore": check_restore, "save": check_save_retry, "conflicts": check_conflicts, "endpoints": check_endpoints}
for shell in shells:
    for case in sys.argv[1:] or cases:
        cases[case](shell)
print("POLICY_ROUTE_OWNERSHIP=PASS")
