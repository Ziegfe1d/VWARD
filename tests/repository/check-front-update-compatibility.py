#!/usr/bin/env python3
"""Exercise the actual updater foreground guard in an isolated filesystem."""
import hashlib
import json
import pathlib
import subprocess
import tempfile

root = pathlib.Path(__file__).resolve().parents[2]
src = (root / "components/update-engine/vward-update-common-base.sh").read_text()
guard = src.split("vu_front_update_compatible() {", 1)[1].split("\nvu_dns_auto_quiesce()", 1)[0]
updates = (root / "components/update-engine/vward-update.sh").read_text()
apply = updates.split("apply_update() {", 1)[1].split("vu_transition BACKING_UP", 1)[0]
assert apply.index("vu_barrier_request") < apply.index("vu_front_update_compatible") < apply.index("vu_runtime_quiesce")
assert apply.rindex("vu_front_update_compatible") > apply.index("vu_barrier_enter")
with tempfile.TemporaryDirectory() as tmp:
    t = pathlib.Path(tmp)
    (t / "pkg").mkdir()
    (t / "tmp").mkdir()
    path = t / "opt/share/vward/core/vward-core"
    path.parent.mkdir(parents=True)
    path.write_bytes(b"old")
    path.chmod(0o755)
    code = "vu_file_mode() { stat -c %a \"$1\"; }\nvu_front_update_compatible() {" + guard
    def check(files, expected, recovery=False):
        (t / "pkg/package-manifest.json").write_text(json.dumps({"files": files}))
        call = "vu_front_update_compatible" + ("" if recovery else ' "$VU_ROOT_PREFIX/pkg"')
        run = subprocess.run(["sh", "-c", code + "\nVU_ROOT_PREFIX=$1\n" + call, "fixture", tmp])
        assert (run.returncode == 0) == expected, (files, run.returncode)
    old = {"target": "/opt/share/vward/core/vward-core", "mode": "0755", "sha256": hashlib.sha256(b"old").hexdigest()}
    changed = dict(old, sha256=hashlib.sha256(b"new").hexdigest())
    css = {"target": "/opt/share/vward/console/www/assets/vward-console.css", "mode": "0644", "sha256": hashlib.sha256(b"css").hexdigest()}
    check([changed], True)
    (t / "tmp/vward-dns-front").mkdir(mode=0o700)
    # Missing verifier is unverified, strict identical/cosmetic only.
    check([changed], False)
    check([old, css], True)
    check([css, changed], False)
    check([old], True)
    check([old], False, recovery=True)
print("FRONT_UPDATE_COMPATIBILITY PASS")
