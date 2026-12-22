#!/usr/bin/env python3
"""A local updater/rollback during a staged core install invalidates its old epoch."""
import gzip
import hashlib
import os
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
S91 = (ROOT / "components/runtime/init.d/S91vward-route-engine").read_text()
CODE = S91[S91.index("core_file_sum()\n"):S91.index("core_fetch_marker()\n")]
BEFORE = b"#!/bin/sh\n: previous program\n"
AFTER = b"#!/bin/sh\n: candidate program\n"
PIN = hashlib.sha256(AFTER).hexdigest()

for change in ("none", "same_launcher", "same_commit", "new_commit", "deleted_commit"):
    with tempfile.TemporaryDirectory() as td:
        d = Path(td)
        old, archive, state, launcher = (d / n for n in ("vward-core", "candidate.gz", "committed.state", "S91vward-route-engine"))
        archive.write_bytes(gzip.compress(AFTER))
        old.write_bytes(BEFORE); old.chmod(0o755)
        launcher.write_text(f"#!/bin/sh\nprintf '%s\\n' {PIN}\n"); launcher.chmod(0o755)
        if change != "new_commit":
            state.write_text("same state\n")
        script = r'''
core_arch() { echo amd64; }
core_sum() { printf '%s\n' "$PIN"; }
vward_update_pending() { return 1; }
vward_admission_enter() { return 0; }
vward_admission_leave() { return 0; }
control_lock() { return 0; }
control_unlock() { return 0; }
vward_fetch() {
    case "$CHANGE" in
      same_launcher) cp -p "$CORE_SELF" "$WORK/new" && mv "$WORK/new" "$CORE_SELF" ;;
      same_commit) cp "$WORK/committed.state" "$WORK/new" && mv "$WORK/new" "$WORK/committed.state" ;;
      new_commit) printf '%s\n' 'new state' > "$WORK/committed.state" ;;
      deleted_commit) rm -f "$WORK/committed.state" ;;
    esac
    while [ "$#" -gt 1 ]; do
        [ "$1" != -o ] || { cp "$WORK/candidate.gz" "$2"; return; }
        shift
    done
    return 1
}
''' + CODE + '\ncore_install\n'
        r = subprocess.run(["sh", "-c", script], env=os.environ | {
            "PIN": PIN, "CHANGE": change, "WORK": str(d), "CORE_SELF": str(launcher), "CORE_BIN": str(old),
            "CORE_URL": "file://fixture", "EVENT_LOG": str(d / "events"), "COMPONENT_ENABLED": "0",
            "CORE_FALLBACK": str(d / "fallback"), "VWARD_UPDATE_STATE_DIR": str(d),
        }, capture_output=True, text=True, timeout=15)
        result = "result=changed" if change == "none" else "result=superseded"
        assert r.returncode == 0 and r.stdout.strip() == result, (change, r.returncode, r.stdout.strip(), r.stderr[-200:])
        assert old.read_bytes() == (AFTER if change == "none" else BEFORE), change
print("CORE_RELEASE_EPOCH=PASS same bytes, changed launcher/commit/absence, no stale install")
