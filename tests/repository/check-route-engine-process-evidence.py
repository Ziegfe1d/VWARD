#!/usr/bin/env python3
"""Prove what a raw ps count can distinguish, with inert proc snapshots only."""
import importlib.util
import sys
import tempfile
from pathlib import Path

perf = Path(__file__).resolve().parents[1] / "perf"
sys.path.insert(0, str(perf))
spec = importlib.util.spec_from_file_location("automation", perf / "check-automation-emulated.py")
automation = importlib.util.module_from_spec(spec)
spec.loader.exec_module(automation)
with tempfile.TemporaryDirectory() as d:
    root = Path(d)
    for rel in ("opt/var/run/vward/route-engine.pid", "tmp/vward-route-engine.lock/pid"):
        path = root / rel
        path.parent.mkdir(parents=True, exist_ok=True)
        path.write_text("10\n")

    def snapshot(pid, parent, state="S", exact=True):
        proc = root / "proc" / str(pid)
        proc.mkdir(parents=True, exist_ok=True)
        # /proc/stat fields after comm: state, ppid, then fields 5..21 and starttime.
        (proc / "stat").write_text(f"{pid} (sh) {state} {parent} " + "0 " * 17 + f"{12100 + pid} 0\n")
        argv = b"/bin/sh\0"
        argv += b"/opt/bin/vward-route-engine.sh\0" if exact else b"-c\0echo vward-route-engine.sh\0"
        (proc / "cmdline").write_bytes(argv)
        return f"{pid} root /bin/sh /opt/bin/vward-route-engine.sh"

    rows = [snapshot(10, 1), snapshot(11, 10), snapshot(12, 10),
            snapshot(13, 11), snapshot(14, 12)]
    good = automation.route_engine_process_evidence(root, rows)
    assert len(rows) == 5 and good["root_candidates"] == [10] and good["uncertain"] == []
    assert good["pidfile"] == good["live_lock_pid"] == 10
    print("RAW=5 ROOT_CANDIDATES=1 recognized main+descendants")
    rows[3] = snapshot(13, 1)
    duplicate = automation.route_engine_process_evidence(root, rows)
    assert len(rows) == 5 and duplicate["root_candidates"] == [10, 13]
    print("RAW=5 ROOT_CANDIDATES=2 extra independent or orphaned candidate visible")
    (root / "proc/14/stat").unlink()
    vanished = automation.route_engine_process_evidence(root, rows)
    assert "14" in vanished["uncertain"]
    print("RAW=5 UNCERTAIN=14 vanished identity retained as unknown")
    rows[2] = snapshot(12, 10, exact=False)
    rows[1] = snapshot(11, 10, state="Z")
    uncertain = automation.route_engine_process_evidence(root, rows)
    assert 12 in uncertain["uncertain"] and 11 in uncertain["uncertain"]
    print("RAW=5 UNCERTAIN includes foreign argv or zombie; not asserted as helpers")
print("ROUTE_ENGINE_PROCESS_EVIDENCE=PASS (not a replay of the failed W1R sample)")
