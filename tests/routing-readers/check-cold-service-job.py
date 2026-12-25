#!/usr/bin/env python3
"""Actual installed routing closure, cold private map, via the real Panel API."""
import os
import re
import shutil
import sys
import time
from pathlib import Path
from types import SimpleNamespace

from live_fixture import LiveFixture
sys.path.insert(0, str(Path(__file__).resolve().parents[1] / "repository"))
from ai_bulk_fixture import cgi, wait_bulk

with LiveFixture() as f:
    f.install_console()
    disabled = f.console("service", "off", "svc")
    assert disabled.returncode == 0, (disabled.returncode, disabled.stdout)
    shutil.rmtree(f.live)
    shared = f.prefix / "tmp/vward-device-map.tsv"
    shared.unlink()
    f.install_rci()
    s = SimpleNamespace(tmp=f.p, env=f.env | {
        "VWARD_CONSOLE_CONFIG_BIN": str(f.console_path),
        "VWARD_DEVICE_CONFIG_OWNER_UID": str(os.getuid()),
        "VWARD_CONSOLE_EDIT_LOCK": str(f.prefix / "tmp/vward-console-edit.lock"),
        "VWARD_ROUTE_CHANGE_LOCK": str(f.prefix / "tmp/vward-route-change.lock"),
        "VWARD_CONSOLE_AUDIT_LOG": str(f.p / "console-audit"),
    })
    request = {"op": "on", "id": "svc", "tunnel": "Wireguard1"}
    started = time.monotonic()
    ack, elapsed = cgi(s, "services", "POST", request)
    assert ack.get("ok") and elapsed < 10 and re.fullmatch(r"[a-zA-Z0-9]{12}", ack.get("receipt", "")), ack
    receipt = ack["receipt"]
    print(f"COLD_SERVICE_RECEIPT_ACK={elapsed:.3f}s", flush=True)
    duplicate, _ = cgi(s, "services", "POST", request)
    assert duplicate.get("error") == "control_busy", duplicate
    result, _ = wait_bulk(s, receipt, 150)
    assert result["finished"] and result["rc"] == 0 and result["output"].strip().endswith("result=changed"), result
    assert "\tvpn\tVPN:Wireguard1\tdefault\t" in (f.live / "decision/choices.tsv").read_text()
    assert " Wireguard1 auto" in f.native.read_text() and f.startup.read_bytes() == f.native.read_bytes()
    assert not shared.exists()
    archived = list((f.live / "journal/.migrations").glob("*/legacy/map"))
    assert len(archived) == 1 and "I\tWireguard1\tWireguard\tnwg1\tprivate" in archived[0].read_text()
    calls = (f.p / "rci.calls").read_text().splitlines()
    assert calls and all(c == "/rci/show/interface?" or c.startswith("/rci/show/interface/system-name?name=") for c in calls)
    print(f"COLD_SERVICE_RECEIPT=PASS committed saved route verified; seconds={time.monotonic()-started:.3f}")
