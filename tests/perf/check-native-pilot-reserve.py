#!/usr/bin/env python3
"""Exercise the local reserve verifier with an existing production-signed release."""
import hashlib
import json
from pathlib import Path
import shutil
import subprocess
import sys
import tempfile

repo = Path(__file__).resolve().parents[2]
assert len(sys.argv) == 3, "pass the archived 39.31 manifest and package"
manifest, package = [Path(p).resolve(strict=True) for p in sys.argv[1:]]
tool = repo / "scripts/check-native-pilot-reserve.py"
data = json.loads(manifest.read_text())
assert data["signed"]["version"] == "0.2.0-rc.2.fix.39.31"
original = tuple(hashlib.sha256(p.read_bytes()).digest() for p in (manifest, package))


def verify(m, p):
    return subprocess.run([sys.executable, str(tool), str(m), str(p)],
                          text=True, capture_output=True, timeout=160)


r = verify(manifest, package)
assert r.returncode == 0, ("valid already signed rollback archive must verify", r.stdout, r.stderr)
report = json.loads(r.stdout)
assert report == {
    "scope": "offline_only",
    "reserve": "verified",
    "version": "0.2.0-rc.2.fix.39.31",
    "sequence": 2026121801,
    "archive_sha256": "663e872ce44608cbe38e4c0031a8fbfa6ea39cbaffd1d6c21030b1fa4eb519fc",
    "dry_run_safety": "blocked_by_design",
    "replay_policy": "older_sequence_rejected",
    "same_installed_version": "no_update",
    "files_or_trust_changed": False,
    "network_attempted": False,
    "native_device_readiness": "unverified",
}, report

with tempfile.TemporaryDirectory(prefix="vward-reserve-negative.") as d:
    p = Path(d)
    m = p / "changed.json"
    data["signed"]["published_at"] = "2026-12-20T13:05:00Z"
    m.write_text(json.dumps(data))
    r = verify(m, package)
    assert r.returncode != 0 and not r.stdout and "signature_or_manifest_rejected" in r.stderr, r
    bad = p / "changed.tar.gz"
    shutil.copyfile(package, bad)
    with bad.open("r+b") as f:
        offset = bad.stat().st_size // 2
        f.seek(offset)
        b = f.read(1)
        f.seek(offset)
        f.write(bytes([b[0] ^ 1]))
    assert bad.stat().st_size == package.stat().st_size
    r = verify(manifest, bad)
    assert r.returncode != 0 and not r.stdout and "signed_archive_rejected" in r.stderr, r

assert tuple(hashlib.sha256(p.read_bytes()).digest() for p in (manifest, package)) == original
print("NATIVE_PILOT_RESERVE=PASS real signed archive, read-only isolated dry-run, replay/same-version gates and tamper refusal")
