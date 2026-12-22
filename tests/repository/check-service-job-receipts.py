#!/usr/bin/env python3
"""Normal service jobs must correlate to their own durable control result."""
import re
import subprocess
import tempfile
import time
from pathlib import Path

from ai_bulk_fixture import cgi, wait_bulk
from service_fixture import ROOT, Services

with tempfile.TemporaryDirectory() as td:
    s = Services(Path(td))
    ndmc = Path(s.env["VWARD_NDMC"])
    initial = ndmc.read_text().splitlines(keepends=True)
    ndmc.write_text(initial[0] + """import time
from pathlib import Path
from sys import argv
gate = Path(__file__).parent / "hold"
if argv[-1] == "show running-config":
    while gate.exists():
        time.sleep(0.05)
""" + "".join(initial[1:]))
    gate = s.tmp / "hold"
    gate.touch()
    req = {"op": "on", "id": "claude.ai", "tunnel": "Wireguard0"}
    try:
        ack, elapsed = cgi(s, "services", "POST", req)
        duplicate, _ = cgi(s, "services", "POST", req)
        assert duplicate.get("error") == "control_busy", duplicate
    finally:
        gate.unlink(missing_ok=True)
    if not ack.get("receipt"):
        # Cleanly settle the old untracked job on RED; do not orphan its
        # fixture processes merely to demonstrate the missing receipt.
        until = time.monotonic() + 30
        meta = s.tmp / "control/run.meta"
        while time.monotonic() < until and meta.exists() and "rc=" not in meta.read_text():
            time.sleep(.2)
    assert ack.get("ok") and elapsed < 10 and re.fullmatch(r"[a-zA-Z0-9]{12}", ack.get("receipt", "")), (
        "a regular service operation did not acknowledge a correlatable receipt", ack, elapsed)
    first = ack["receipt"]
    done, _ = wait_bulk(s, first, 40)
    assert done["finished"] and done["rc"] == 0, done
    assert "claude.ai" in s.state.read_text()
    results = [(first, done)]
    device_map = Path(s.env["VWARD_DEVICE_MAP_CACHE"])
    device_map.write_text(
        "I\tWireguard0\tWireguard\tnwg0\tprivate\n"
        "I\tWireguard1\tWireguard\tnwg1\tprivate\n"
        "I\tGigabitEthernet1\tGigabitEthernet\teth3\tpublic\n"
    )
    device_map.chmod(0o600)
    for op, tunnel in (("tunnel", "Wireguard1"), ("off", "")):
        ack, elapsed = cgi(s, "services", "POST", {"op": op, "id": "claude.ai", "tunnel": tunnel})
        assert ack.get("ok") and elapsed < 10 and re.fullmatch(r"[a-zA-Z0-9]{12}", ack.get("receipt", "")), ack
        receipt = ack["receipt"]
        assert receipt not in [r for r, _ in results], ack
        done, _ = wait_bulk(s, receipt, 40)
        assert done["finished"] and done["rc"] == 0, done
        results.append((receipt, done))
        if op == "tunnel":
            assert "Wireguard1" in s.state.read_text()
    assert not s.state.read_text()
    for receipt, result in results:
        assert cgi(s, "control-data", query="&receipt=" + receipt)[0]["run"] == result
print("SERVICE_JOB_RECEIPTS=PASS distinct on/tunnel/off results; concurrent duplicate refused")


# Browser must never fall back to the latest shared job for service actions.
ui = (ROOT / "web/assets/vward-console.js").read_text()
start = ui.index("async function bgJob(")
end = ui.index("// Switching on writes", start)
program = ui[start:end] + r"""
const assert = require('node:assert/strict');
let reply, updates, polled;
let now = 0;
Date.now = () => (now += 1000);
const setTimeout = fn => fn();
const apiPost = async () => reply;
const apiGet = async (_a, q) => {
  polled.push(q);
  return updates.shift() || {ok:false,error:'receipt_not_found'};
};
(async () => {
  reply={ok:true,started:true}; updates=[]; polled=[];
  const missing=await bgJob({op:'on',id:'example.test'});
  assert.equal(missing.x.error,'receipt_not_found');
  assert.equal(polled.length,0);

  const id='receipt12345';
  reply={ok:true,receipt:id}; polled=[];
  updates=[{run:{receipt:'second000000',finished:true,rc:1,output:'error=helper_failed'}},
           {run:{receipt:id,finished:true,rc:0,output:'result=changed'}}];
  const finished=await bgJob({op:'off',id:'example.test'});
  assert.equal(finished.ok,true);
  assert.equal(finished.x.result,'changed');
  assert.deepEqual(polled,[{receipt:id},{receipt:id}]);

  updates=[{run:{receipt:id,interrupted:true}}];
  const interrupted=await bgJob({op:'tunnel',id:'example.test'});
  assert.equal(interrupted.x.error,'service_job_interrupted');
})().catch(err => { console.error(err); process.exitCode = 1; });
"""
subprocess.run(["node", "-e", program], check=True, timeout=10)
print("SERVICE_JOB_BROWSER=PASS fails closed without a receipt and ignores foreign latest results")
