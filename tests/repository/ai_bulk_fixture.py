"""Use the production authenticated panel handler for test-fixture bulk jobs."""
import json
import re
import shutil
import subprocess
import time
from urllib.parse import urlencode

from service_fixture import ROOT, HELPER

def cgi(s, action, method="GET", form=None, query=""):
    data = urlencode(form or {})
    env = s.env | {
        "REQUEST_METHOD": method,
        "QUERY_STRING": "action=" + action + query,
        "CONTENT_LENGTH": str(len(data)),
        "HTTP_X_VWARD_REQUEST": "console",
        "CONTENT_TYPE": "application/x-www-form-urlencoded",
        "JQ": shutil.which("jq"),
        "VWARD_CONSOLE_CONTROL_RUN": str(s.tmp / "control"),
        "VWARD_CONSOLE_CONFIG_BIN": str(s.env.get("VWARD_CONSOLE_CONFIG_BIN", HELPER)),
    }
    t0 = time.monotonic()
    r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=env, input=data,
                       text=True, capture_output=True, timeout=12, check=True)
    return json.loads(r.stdout.split("\n\n", 1)[1]), time.monotonic() - t0


def launch_bulk(s, target):
    ack, elapsed = cgi(s, "services", "POST", {"op": "ai", "id": "all",
                                              "tunnel": target, "confirm": "AI_BULK_CHANGE"})
    assert ack.get("ok") and elapsed < 12 and re.fullmatch(r"[a-zA-Z0-9]{12}", ack.get("receipt", "")), ack
    return ack["receipt"], elapsed


def wait_bulk(s, receipt, limit=210):
    # This is completion of a detached operation; the POST's 12 s bound above
    # never changes. A different receipt cannot provide this operation's result.
    t0 = time.monotonic()
    while time.monotonic() - t0 < limit:
        status, _ = cgi(s, "control-data", query="&receipt=" + receipt)
        assert status.get("ok") and status["run"]["receipt"] == receipt, status
        run = status["run"]
        if run["finished"] or run.get("interrupted"):
            return run, time.monotonic() - t0
        time.sleep(1)
    raise AssertionError(f"Bulk receipt {receipt} never reached a terminal state")
