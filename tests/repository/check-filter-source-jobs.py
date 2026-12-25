#!/usr/bin/env python3
"""The actual FIFO shell worker forwards only the explicit staged approval hash."""
import os
import hashlib
import json
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JOB = ROOT / "components/ads-privacy-guard/scripts/vward-ads-privacy-job.sh"
with tempfile.TemporaryDirectory() as tmp:
    d = Path(tmp)
    (d / "root/tmp").mkdir(parents=True)
    env = os.environ | {
        "VWARD_ADS_LIB": str(ROOT / "components/ads-privacy-guard/lib/vward-ads-privacy-common.sh"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_ADS_ETC": str(d / "etc"),
        "VWARD_ADS_STATE": str(d / "state"),
        "VWARD_ADS_LOG_DIR": str(d / "logs"),
        "VWARD_ADS_BACKUP_ROOT": str(d / "backups"),
        "VWARD_COMPONENT_STATE": str(d / "components"),
        "VWARD_ROOT_PREFIX": str(d / "root"),
        "TMPDIR": str(d),
        "VWARD_DNS_BIN": str(d / "fixture-dns"),
    }
    fixture = d / "fixture-dns"
    ran = d / "ran"
    fixture.write_text(f'#!/bin/sh\nprintf "%s\\n" "$@" >> "{ran}"\n')
    fixture.chmod(0o700)
    def job(*args, expected=0):
        p = subprocess.run(["sh", str(JOB), *args], env=env, text=True, capture_output=True, timeout=30)
        if expected == 0:
            assert p.returncode == 0, (args, p.stdout, p.stderr)
        else:
            assert p.returncode != 0, (args, p.stdout, p.stderr)
        return p.stdout
    pin = 'a' * 64
    second = 'b' * 64
    job("enqueue", "filter-sources-update", pin, expected=1)
    approval = d / "etc/filter-approvals"; approval.mkdir(mode=0o700)
    store = d / "state/filter-generations"; store.mkdir(mode=0o700)
    (approval / ("approval-" + pin + ".json")).touch(mode=0o600)
    pending = approval / "PENDING"; pending.write_text(pin+"\n"); pending.chmod(0o600)
    job("enqueue", "filter-sources-update", "../etc", expected=1)
    job("enqueue", "filter-sources-update", "https://example.test", expected=1)
    job("enqueue", "filter-sources-update", pin+"\n", expected=1)
    job("enqueue", "filter-sources-update", second, expected=1)
    job("enqueue", "filter-sources-update", pin)
    pending.write_text(second+"\n")
    job("worker", expected=1)
    assert not ran.exists(), "stale pending reached HTTP worker"
    assert "LAST_state=FAILED" in job("status")
    pending.write_text(pin+"\n")
    job("enqueue", "filter-sources-update", pin)
    job("worker")
    assert ran.read_text().splitlines() == ["filter-sources-update", "-dir", str(approval), "-approval", pin, "-store", str(store)]
    assert "LAST_state=DONE" in job("status")
    # Native-only draining must leave queued legacy publish and scanner untouched.
    ran.unlink()
    job("enqueue", "publish")
    job("enqueue", "filter-sources-update", pin)
    job("drain-native")
    assert ran.read_text().splitlines() == ["filter-sources-update", "-dir", str(approval), "-approval", pin, "-store", str(store)]
    status=job("status")
    assert "JOB_QUEUE=1" in status and "|publish|" in status and "LAST_state=DONE" in status
    queued_id=next(line.split("=",1)[1].split("|",1)[0] for line in status.splitlines() if "|publish|" in line)
    job("cancel",queued_id)
    binary = os.environ.get("VWARD_TEST_FILTER_DNS")
    if binary:
        # This second fixture uses the compiled product binary, not a worker
        # substitute. A stale expected digest is refused before opening HTTPS.
        source = b"||old.example^\n"
        staged = approval / "source"; staged.write_bytes(source); staged.chmod(0o600)
        spec = {"id":"hagezi-light", "sha256":hashlib.sha256(source).hexdigest(),
                "snapshot_date":"2026-12-22", "bytes":len(source)}
        req = approval / "request.json"
        req.write_text(json.dumps({"expected":"none","ram_mib":256,"sources":[spec|{"file":"source"}]}))
        req.chmod(0o600)
        subprocess.run([binary, "filter-generation-prepare", "-request", str(req), "-store", str(store)],
                       check=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE, timeout=30)
        current = (store / "CURRENT").read_bytes()
        files = {f.name:f.read_bytes() for f in store.glob("gen-*")}
        manifest = json.dumps({"expected":"9"*64,"ram_mib":256,"sources":[spec|{"revision":"a"*40}]}).encode()
        digest = hashlib.sha256(manifest).hexdigest()
        ap = approval / ("approval-"+digest+".json"); ap.write_bytes(manifest); ap.chmod(0o600)
        pending.write_text(digest+"\n")
        env["VWARD_DNS_BIN"] = binary
        job("enqueue", "filter-sources-update", digest)
        job("worker", expected=1)
        assert "LAST_state=FAILED" in job("status")
        assert (store / "CURRENT").read_bytes() == current
        assert {f.name:f.read_bytes() for f in store.glob("gen-*")} == files
        print("FILTER_SOURCE_REAL_WORKER_STALE_CAS=PASS")
print("FILTER_SOURCE_JOBS=PASS")
