#!/usr/bin/env python3
"""Read only the saved legacy storage preference; don't refresh routing or reveal its endpoint."""
import json
import shutil
from pathlib import Path
import subprocess
import tempfile
from urllib.parse import urlencode

from service_fixture import Services

ROOT = Path(__file__).resolve().parents[2]
API = ROOT / "web/cgi-bin/api.cgi"

with tempfile.TemporaryDirectory() as area:
    t = Path(area)
    s = Services(t)
    saved = s.etc / "smartdns.conf"
    saved.write_text("SMARTDNS_URL=https://dns.example.test/dns-query/runtime-fixture\nSMARTDNS_STORE=keenetic\n")
    profile_read = t / "profile-read"
    profile = t / "profile-read-stub.sh"
    profile.write_text("vward_profile_load() { printf call >> '$marker'; return 1; }\n".replace("$marker", str(profile_read)))
    native_before = s.cfg.read_bytes()
    (t / "web-cache").mkdir()
    ui_cache = t / "web-cache" / "routing-state"; ui_cache.write_text("confirmed route")
    (t / "route-cache").mkdir()
    route_cache = t / "route-cache" / "running-config"; route_cache.write_text("confirmed config")
    base = s.env | {"JQ": shutil.which("jq"), "HTTP_HOST": "localhost", "REMOTE_ADDR": "127.0.0.1",
                    "VWARD_PROFILE_LIB": str(profile), "VWARD_SMARTDNS_CONF": str(saved),
                    "VWARD_CONSOLE_AUTH_CONF": str(t / "no-auth"),
                    "VWARD_CONSOLE_CONFIG_BIN": str(ROOT/"components/console/scripts/vward-console-config.sh"),
                    "VWARD_CONSOLE_ETC": str(s.etc), "VWARD_CONSOLE_CACHE_DIR": str(t/"web-cache"),
                    "VWARD_CONSOLE_VERSION_CACHE": str(t/"version-cache"),
                    "VWARD_KCACHE": str(t/"route-cache"), "QUERY_STRING": "action=smartdns-server"}

    def resource(method="GET", helper=None, store=None):
        data = "" if store is None else urlencode({"op": "store", "store": store})
        args = base | {"REQUEST_METHOD": method, "CONTENT_LENGTH": str(len(data)),
                       "CONTENT_TYPE": "application/x-www-form-urlencoded", "HTTP_X_VWARD_REQUEST": "console"}
        if helper is not None:
            args["VWARD_CONSOLE_CONFIG_BIN"] = str(helper)
        proc = subprocess.run(["sh", str(API)], input=data, capture_output=True, text=True, timeout=12, check=True, env=args)
        result = json.loads(proc.stdout.split("\n\n", 1)[1])
        assert "runtime-fixture" not in proc.stdout
        return result

    result = resource()
    assert result == {"ok": True, "store": "keenetic"} and not profile_read.exists(), (
        "saved preference must be readable without device discovery", result
    )
    bogus = t/"no-confirmation"
    bogus.write_text("#!/bin/sh\ncase \"$2\" in show) echo store=keenetic;; *) echo result=changed;; esac\n")
    bogus.chmod(0o700)
    assert resource("POST", bogus, "auto") == {"ok": False, "error": "verification_failed"}
    before = saved.read_bytes()
    result = resource("POST", store="auto")
    assert result == {"ok": True, "store": "auto", "result": "changed"}, result
    assert b"SMARTDNS_STORE" not in saved.read_bytes()
    assert saved.read_bytes() == before.split(b"SMARTDNS_STORE=")[0]
    assert resource() == {"ok": True, "store": "auto"}
    assert s.cfg.read_bytes() == native_before
    assert ui_cache.read_text() == "confirmed route" and route_cache.read_text() == "confirmed config"
    saved.chmod(0o664)
    assert resource() == {"ok": False, "error": "verification_failed"}
print("DOH_STORAGE_ACK=PASS")
