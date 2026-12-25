#!/usr/bin/env python3
"""A tunnel health workflow must not guess that a missing WAN proof is success."""
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
src = (ROOT / "components/tunnel-guard/scripts/vward-vless-engine.sh").read_text()
a=src.index("profile() {")
b=src.index("# kick NAME", a)
functions=src[a:b]
with tempfile.TemporaryDirectory() as area:
    t=Path(area)
    profile=t/"profile"; calls=t/"calls"
    for case, text, expect, probe in (
        ("missing", None, 2, False),
        ("partially populated", "VWARD_WAN_DEVICE=eth3; return 1", 2, False),
        ("same adapter", "VWARD_WAN_DEVICE=opkgtun0; return 0", 2, False),
        ("known independent WAN", "VWARD_WAN_DEVICE=eth3; return 0", 0, True),
    ):
        profile.unlink(missing_ok=True)
        calls.unlink(missing_ok=True)
        if text is not None:
            profile.write_text("vward_valid_ifname() { test -n \"$1\"; }\nvward_profile_load() { " + text + "; }\n")
        harness=f"""
VWARD_PROFILE_LIB='{profile}'
{functions}
primary_probe() {{ printf '%s\\n' "$1" > '{calls}'; return 0; }}
secondary_probe() {{ exit 98; }}
wan_alive opkgtun0
"""
        result=subprocess.run(["sh","-c",harness],capture_output=True,timeout=4)
        assert result.returncode == expect and calls.exists() == probe, (
            "restart requires independently confirmed WAN", case, result
        )
        if probe:
            assert calls.read_text()=="eth3\n"
print("VLESS_WAN_PROOF=PASS")
