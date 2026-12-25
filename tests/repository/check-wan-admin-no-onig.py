#!/usr/bin/env python3
"""Production WAN admin readback must work when jq has no regex support."""
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
PROFILE = ROOT / "components/runtime/lib/vward-device-profile.sh"
ADMISSION = ROOT / "components/runtime/lib/vward-runtime-admission.sh"


def readback(ident, name="Uplink7", conf="running"):
    return {"id": ident, "name": name, "summary": {"layer": {"conf": conf}}}


scenarios = [
    ("alias to stable ID", "Uplink7", readback("Physical1"), "Physical1 running"),
    ("direct ID", "Uplink7", readback("Uplink7", "other"), "Uplink7 running"),
    ("allowed ASCII", "Uplink7", readback("Az09._-"), "Az09._- running"),
    ("length 1", "Uplink7", readback("-"), "- running"),
    ("length 63", "Uplink7", readback("A" * 63), "A" * 63 + " running"),
    ("disabled state", "Uplink7", readback("Physical1", conf="disabled"), "Physical1 disabled"),
    ("different interface", "Uplink7", readback("Other", "Other"), None),
    ("administrative state absent", "Uplink7", readback("Physical1", conf=None), None),
    ("unexpected state", "Uplink7", readback("Physical1", conf="up"), None),
    ("RCI error object", "Uplink7", readback("Physical1") | {"error": "error"}, None),
]
scenarios += [
    ("invalid ID " + label, "Uplink7", readback(ident), None)
    for label, ident in (
        ("empty", ""), ("length 64", "A" * 64), ("slash", "a/b"), ("colon", "a:b"),
        ("space", "a b"), ("newline", "a\n"), ("NUL", "a\x00b"), ("non-ASCII", "é"),
        ("number", 77), ("null", None), ("array", ["A"]),
    )
]
scenarios += [
    ("extra JSON value", "Uplink7", json.dumps(readback("Physical1")) + "\n{}", None),
    ("invalid JSON", "Uplink7", "{", None),
    ("wrong frame type", "Uplink7", [readback("Physical1")], None),
]
command = r"""
. "$1"
. "$2"
vward_rci_get() {
    [ "$1" = "show/interface?name=$TEST_REQUESTED" ] && [ "$2" = 5 ] || return 1
    printf '%s\n' "$TEST_RCI_JSON"
}
vward_wan_admin_snapshot "$3"
"""
with tempfile.TemporaryDirectory() as directory:
    root = Path(directory)
    jq = root / "jq-no-regex"
    jq.write_text(r"""#!/usr/bin/env python3
import os
import re
import sys
if any(re.search(r"\b(?:test|match|capture|scan|splits|sub|gsub)\s*\(", argument)
       for argument in sys.argv[1:]):
    sys.exit(3)
real = os.environ["TEST_REAL_JQ"]
os.execv(real, [real, *sys.argv[1:]])
""")
    jq.chmod(0o700)
    real = shutil.which("jq")
    if not real:
        raise SystemExit("FAIL: jq not available")
    for label, requested, value, expected in scenarios:
        env = os.environ | {
            "TEST_REAL_JQ": real, "TEST_REQUESTED": requested,
            "TEST_RCI_JSON": value if isinstance(value, str) else json.dumps(value),
            "VWARD_JQ_BIN": str(jq),
        }
        verify = subprocess.run(["sh", "-c", command, "wan", str(PROFILE), str(ADMISSION), requested],
                                env=env, text=True, capture_output=True, timeout=5)
        if expected is None:
            ok = verify.returncode != 0 and not verify.stdout
        else:
            ok = verify.returncode == 0 and verify.stdout == expected + "\n"
        if not ok:
            raise SystemExit(f"FAIL: {label}: rc={verify.returncode}, response={verify.stdout!r}")
print(f"WAN_ADMIN_NO_ONIG=PASS scenarios={len(scenarios)}")
