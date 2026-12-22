#!/usr/bin/env python3
"""The actual console API admits one explicitly confirmed AI bulk background job."""
import concurrent.futures
import json
import os
import signal
from pathlib import Path
import re
import tempfile
import time

from service_fixture import Services, ROOT
from ai_bulk_fixture import cgi, launch_bulk, wait_bulk



catalog = json.loads((ROOT / "components/console/data/services-catalog.json").read_text())
ai = {v["id"] for v in catalog["services"] if v["category"] == "ai"}
with tempfile.TemporaryDirectory() as td:
    s = Services(Path(td))
    s.cat.write_text(json.dumps(catalog))
    req = {"op": "ai", "id": "all", "tunnel": "auto"}
    refused, _ = cgi(s, "services", "POST", req)
    if refused.get("ok"):
        # Old build: detached operation may have started. Let its local fixture
        # run settle before reporting a refusal regression; do not talk to hardware.
        for _ in range(100):
            meta = s.tmp / "control/run.meta"
            if meta.is_file() and "rc=" in meta.read_text():
                break
            time.sleep(.1)
    assert refused.get("error") == "confirmation_required", refused
    assert not s.state.exists()

    req["confirm"] = "AI_BULK_CHANGE"
    # Hold the real writer long enough to make duplicate launches and closure observable.
    ndmc = Path(s.env["VWARD_NDMC"])
    data = ndmc.read_text().splitlines(keepends=True)
    ndmc.write_text(data[0] + """import time
from pathlib import Path
from sys import argv
gate = Path(__file__).parent / "hold"
if argv[-1] == "show running-config":
    while gate.exists():
        time.sleep(0.05)
""" + "".join(data[1:]))
    gate = s.tmp / "hold"
    gate.touch()
    with concurrent.futures.ThreadPoolExecutor(max_workers=2) as pool:
        a, b = [f.result() for f in [pool.submit(cgi, s, "services", "POST", req) for _ in range(2)]]
    started = [(r, t) for r, t in (a, b) if r.get("ok")]
    rejected = [r for r, _ in (a, b) if not r.get("ok")]
    assert len(started) == len(rejected) == 1 and rejected[0].get("error") == "control_busy", (a, b)
    ack, elapsed = started[0]
    assert elapsed < 12 and re.fullmatch(r"[a-zA-Z0-9]{12}", ack.get("receipt", "")), ack
    receipt = ack["receipt"]
    q = "&receipt=" + receipt
    status, _ = cgi(s, "control-data", query=q)
    assert status["run"]["running"] and status["run"]["receipt"] == receipt and not s.state.exists(), status
    gate.unlink()
    done, complete_s = wait_bulk(s, receipt)
    assert done["finished"] and done["rc"] == 0, done
    assert {r["id"] for r in done["members"] if r["state"] == "verified"} == ai, done
    assert len(done["members"]) == len(ai)
    assert {line.split("\t")[0] for line in s.state.read_text().splitlines()} == ai
    assert not list((s.tmp / "backup/service-transactions").glob("*/pending"))
    assert not cgi(s, "control-data", query="&receipt=unknown00000")[0]["ok"]
    print(f"AI_BULK_JOB=PASS ack={elapsed:.3f}s completion={complete_s:.3f}s services={len(ai)}")

# A later job cannot reuse the previous receipt or overwrite its result.
with tempfile.TemporaryDirectory() as td:
    s = Services(Path(td))
    first, _ = launch_bulk(s, "auto")
    done, _ = wait_bulk(s, first, 40)
    assert done["rc"] == 0 and done["members"] == [{"id": "claude.ai", "state": "verified"}], done
    second, _ = launch_bulk(s, "isp")
    assert second != first
    done2, _ = wait_bulk(s, second, 40)
    assert done2["rc"] == 0 and not s.state.read_text(), done2
    assert cgi(s, "control-data", query="&receipt=" + first)[0]["run"] == done
print("AI_BULK_RECEIPTS=PASS prior result immutable after a second operation")

# Losing the supervisor does not let a second job pass a live child. Once
# that child exits, an unclosed receipt is interrupted, never a successful RC.
with tempfile.TemporaryDirectory() as td:
    s = Services(Path(td))
    ndmc = Path(s.env["VWARD_NDMC"])
    data = ndmc.read_text().splitlines(keepends=True)
    ndmc.write_text(data[0] + """import time
from pathlib import Path
from sys import argv
gate = Path(__file__).parent / "hold"
if argv[-1] == "show running-config":
    while gate.exists():
        (gate.parent / "entered").touch()
        time.sleep(0.05)
""" + "".join(data[1:]))
    gate = s.tmp / "hold"
    gate.touch()
    receipt, _ = launch_bulk(s, "auto")
    try:
        until = time.monotonic() + 8
        while not (s.tmp / "entered").exists() and time.monotonic() < until:
            time.sleep(.05)
        assert (s.tmp / "entered").exists()
        run_meta = s.tmp / "control/bulk" / receipt / "run.meta"
        facts = dict(r.split("=", 1) for r in run_meta.read_text().splitlines())
        assert facts.get("pid_start") and facts.get("worker_start")
        os.kill(int(facts["pid"]), signal.SIGKILL)
        alive = cgi(s, "control-data", query="&receipt=" + receipt)[0]["run"]
        assert alive["running"] and not alive["finished"], alive
        blocked, _ = cgi(s, "services", "POST", {"op": "ai", "id": "all",
                                                  "tunnel": "isp", "confirm": "AI_BULK_CHANGE"})
        assert blocked.get("error") == "control_busy", blocked
    finally:
        gate.unlink()
    interrupted, _ = wait_bulk(s, receipt, 40)
    assert interrupted["interrupted"] and not interrupted["finished"] and interrupted["rc"] is None, interrupted
    assert {line.split("\t")[0] for line in s.state.read_text().splitlines()} == {"claude.ai"}
    assert not list((s.tmp / "backup/service-transactions").glob("*/pending"))
print("AI_BULK_INTERRUPTION=PASS live child blocks repeat, no false terminal success")
