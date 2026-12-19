"""The chaos stand feeds the production orphan guard the same AGH socket state as netstat."""
import importlib.util
import os
from pathlib import Path
import subprocess
import tempfile

repo = Path(__file__).resolve().parents[2]
spec = importlib.util.spec_from_file_location("chaos", repo / "tests/perf/check-chaos-emulated.py")
chaos = importlib.util.module_from_spec(spec)
spec.loader.exec_module(chaos)
guard = (repo / "components/ads-privacy-guard/scripts/vward-ads-privacy-dns-guard.sh").read_text()
listen = guard[guard.index("orphan_listening()"):guard.index("# ns_release NS CONFIG REASON")]
sweep = guard[guard.index("orphan_sync()"):guard.index("# The observation mode")]
context = """
set -eu
LAN=192.0.2.1
CHAIN_DIR="$ROOT/chain"
CHAIN_OBSERVE=0
ORPHAN_EVERY=4
ndm_running(){ printf '%s\\n' 'ip name-server 192.0.2.1:65053'; }
orphan_settling(){ return 1; }
ads_epoch(){ echo 1; }
ads_log(){ :; }
ndm(){ :; }
ns_release(){ printf '%s\\n' "$3" >> "$ROOT/removed"; echo 1; }
count_up(){ n=0; if [ -f "$1" ]; then read -r n < "$1"; fi; n=$((n+1)); echo "$n" > "$1"; echo "$n"; }
ADS_DEVICE_PROFILE_LIB=/dev/null
vward_note(){ :; }
"""
with tempfile.TemporaryDirectory() as dirname:
    root = Path(dirname)
    (root / "emu").mkdir()
    (root / "emu/agh-pid").write_text("4321\n")

    def sweep_twice(faults):
        chaos.set_faults(root, faults, 1)
        env = dict(os.environ, ROOT=str(root), VWARD_PROC_NET=str(root / "emu/proc-net"))
        code = context + listen + sweep + """
rm -f "$CHAIN_DIR/orphan.at"
orphan_sync
rm -f "$CHAIN_DIR/orphan.at"
orphan_sync
"""
        subprocess.run(["sh", "-c", code], env=env, check=True, capture_output=True, text=True)

    sweep_twice([])
    assert not (root / "removed").exists(), "healthy emulated AGH was removed"
    # DNS silence alone doesn't remove a bound listener via the orphan path.
    sweep_twice(["agh"])
    assert not (root / "removed").exists()
    sweep_twice(["agh", "agh-down"])
    assert (root / "removed").read_text().splitlines() == ["absent"]
    sweep_twice([])
    assert (root / "removed").read_text().splitlines() == ["absent"]
print("EMULATED_AGH_SOCKET=PASS")
