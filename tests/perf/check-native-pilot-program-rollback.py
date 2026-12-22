#!/usr/bin/env python3
"""Stand-only actual updater rollback with an authorized archive's preimages."""
import hashlib
import os
from pathlib import Path
import stat
import subprocess
import sys
import tarfile
import tempfile

repo = Path(__file__).resolve().parents[2]
assert len(sys.argv) == 3, "pass the archived 39.31 manifest and package"
manifest, package = [Path(p).resolve(strict=True) for p in sys.argv[1:]]
checked = subprocess.run([sys.executable, str(repo / "scripts/check-native-pilot-reserve.py"),
                          str(manifest), str(package)], capture_output=True, timeout=160)
assert checked.returncode == 0, (checked.returncode, checked.stderr)

payload = {
    "/opt/share/vward/VERSION": 0o644,
    "/opt/bin/vward-route-engine.sh": 0o755,
}
with tarfile.open(package, "r:gz") as archive:
    signed_prior = {name: archive.extractfile("./files" + name).read() for name in payload}
assert signed_prior["/opt/share/vward/VERSION"] == b"0.2.0-rc.2.fix.39.31\n"


def install_fixture(root, unsafe):
    def put(p, data, mode=0o600):
        p.parent.mkdir(parents=True, exist_ok=True)
        p.write_bytes(data)
        p.chmod(mode)
        return p

    device = root / "device"
    state = device / "opt/var/lib/vward/updater"
    backup = device / "opt/var/backups/vward/pilot_fixture"
    config = put(device / "opt/etc/vward/update.conf",
                 b"update_enabled=1\nchannel=dev\nbarrier_integration_ready=1\n")
    dns = put(device / "etc/resolv.conf", b"nameserver 192.0.2.53\n")
    private = put(device / "opt/etc/vward/native-pilot-sentinel", b"never a program payload\n")
    trust = put(state / "trust.state", b"highest_seen_sequence=2026121802\nhighest_seen_update_id=future-fixture\n")
    put(state / "journal.state", f"phase=ROLLING_BACK\nactive_backup={backup}\n".encode())
    prior_committed = b"installed_version=0.2.0-rc.2.fix.39.31\nlast_sequence=2026121801\n"
    future_committed = b"installed_version=0.2.0-rc.2.fix.40\nlast_sequence=2026121802\n"
    committed = put(state / "committed.state", future_committed)
    put(backup / "committed.existed", b"1\n")
    put(backup / "committed.state", prior_committed)
    put(backup / "components.existed", b"-\n")
    rows = []
    observed = {}
    for dest, old in signed_prior.items():
        local = device / dest[1:]
        put(local, b"synthetic new program bytes\n", payload[dest])
        observed[local] = local.read_bytes()
        put(backup / "files" / dest[1:], old, payload[dest])
        h = hashlib.sha256(old).hexdigest()
        rows.append(f"{dest}\t1\t{payload[dest]:04o}\t{h}\t{h}\n")

    if unsafe:
        rows.append("/opt/etc/vward/update.conf\t0\t0600\t-\t-\n")
    index = "".join(rows).encode()
    put(backup / "files.tsv", index)
    put(backup / "backup.meta",
        f"index_sha={hashlib.sha256(index).hexdigest()}\ncommitted_sha={hashlib.sha256(prior_committed).hexdigest()}\n".encode())

    poison = root / "bin"
    marker = root / "forbidden"
    for tool in ("curl", "ndmc", "ip"):
        put(poison / tool, b"#!/bin/sh\nprintf '%s\\n' blocked > \"$FIXTURE_DENIED\"\nexit 9\n", 0o700)
    env = {"PATH": str(poison) + ":" + os.defpath, "LC_ALL": "C", "HOME": str(root),
           "VWARD_ROOT_PREFIX": str(device), "VWARD_UPDATE_BOOT_ID": "offline-pilot-rollback",
           "FIXTURE_DENIED": str(marker)}
    untouched = {p: p.read_bytes() for p in (config, dns, private, trust)}
    result = subprocess.run(["sh", str(repo / "components/update-engine/vward-update.sh"), "--rollback"],
                            env=env, cwd=root, text=True, capture_output=True, timeout=80)
    assert not marker.exists() and all(p.read_bytes() == b for p, b in untouched.items())
    phase = (state / "journal.state").read_text()
    if unsafe:
        assert result.returncode == 42 and "rollback target" in result.stderr, result
        assert "phase=RECOVERY_REQUIRED\n" in phase
        assert committed.read_bytes() == future_committed and all(p.read_bytes() == b for p, b in observed.items())
    else:
        assert result.returncode == 0 and "phase=ROLLED_BACK\n" in phase, result
        assert committed.read_bytes() == prior_committed
        for dest, old in signed_prior.items():
            local = device / dest[1:]
            assert local.read_bytes() == old and stat.S_IMODE(local.stat().st_mode) == payload[dest]


with tempfile.TemporaryDirectory(prefix="vward-pilot-program-rollback.") as p:
    root = Path(p)
    install_fixture(root / "owned", unsafe=False)
    install_fixture(root / "unsafe", unsafe=True)
print("NATIVE_PILOT_PROGRAM_ROLLBACK=PASS actual updater restores signed-source program preimages/modes; trust/DNS unchanged; protected target fails before file writes")
