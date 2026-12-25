#!/usr/bin/env python3
"""Detached-list import preview through actual CGI + settings helper; no writes."""
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
API = ROOT / "web/cgi-bin/api.cgi"
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"


def wire(value):
    return json.dumps(value, ensure_ascii=True, separators=(",", ":"))


FILE = {"format": "vward-portable-domain-list", "version": 1,
        "list": {"name": "example", "include": ["new.example", "already.example"],
                 "exclude": ["exclude.example"]}}
REQ = {"target": "manual", "source": wire(FILE)}
RUNNING = ('system\n!\ninterface FixtureWan\n!\n'
           'object-group fqdn manual\n description "unexported fixture note"\n include already.example\n!\n'
           'object-group fqdn other\n include unrelated.example\n!\n'
           'dns-proxy\n route object-group other FixtureWan\n!\n')
with tempfile.TemporaryDirectory(prefix="vward-portable-plan-") as directory:
    d = Path(directory)
    etc = d / "etc"
    (etc / "route-engine").mkdir(parents=True)
    (etc / "services").mkdir()
    (d / "tmp").mkdir()
    managed = etc / "route-engine/domain-lists.conf"
    state = etc / "services/enabled.tsv"
    cfg = d / "running.cfg"
    cfg.write_text(RUNNING)
    managed.write_text("managed.manual=1\n")
    state.write_text("")
    profile = d / "profile.sh"
    profile.write_text('vward_profile_load() { VWARD_POLICY_GROUP=internal; VWARD_WAN_INTERFACE=FixtureWan; }\n')
    ndmc = d / "ndmc"
    ndmc.write_text('''#!/bin/sh
printf '%s\n' "$*" >> "$FIXTURE_ROOT/native.calls"
[ "$#" -eq 2 ] && [ "$1" = -c ] && [ "$2" = "show running-config" ] || exit 99
cat "$FIXTURE_ROOT/running.cfg"
''')
    ndmc.chmod(0o700)
    env = os.environ | {
        "JQ": shutil.which("jq"), "HTTP_X_VWARD_REQUEST": "console",
        "HTTP_HOST": "vward.test.lan", "VWARD_CONSOLE_ETC": str(etc),
        "VWARD_PROFILE_LIB": str(profile), "VWARD_NDMC": str(ndmc),
        "VWARD_CONSOLE_CONFIG_BIN": str(HELPER), "VWARD_CONSOLE_AUDIT_LOG": str(d / "audit"),
        "VWARD_CONSOLE_BACKUP_DIR": str(d / "backup"), "VWARD_ROOT_PREFIX": str(d),
        "VWARD_CONSOLE_CACHE_DIR": str(d / "cache"), "VWARD_CONSOLE_AUTH_CONF": str(d / "auth.conf"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_ROUTE_CHANGE_LOCK": str(d / "route-change"), "VWARD_CONSOLE_EDIT_LOCK": str(d / "edit"),
        "VWARD_CONSOLE_SETTINGS_LOCK": str(d / "settings"),
        "VWARD_DOMAIN_LISTS_CONF": str(managed), "FIXTURE_ROOT": str(d),
    }

    def invoke(value=REQ, method="POST", content_type="application/json", userenv=None, raw=None):
        body = wire(value) if raw is None else raw
        result = subprocess.run(["sh", str(API)], input=body.encode(), capture_output=True, timeout=20,
                                env=env | {"QUERY_STRING": "action=portable-list-plan", "REQUEST_METHOD": method,
                                           "CONTENT_TYPE": content_type, "CONTENT_LENGTH": str(len(body.encode()))}
                                | (userenv or {}))
        assert result.returncode == 0, result.stderr.decode()
        response = result.stdout.decode()
        assert "unexported fixture note" not in response and "unrelated.example" not in response
        return json.loads(response.split("\n\n", 1)[-1])

    a = invoke()
    assert a == {"ok": True, "target": "manual", "add": {"include": ["new.example"],
                                                        "exclude": ["exclude.example"]},
                 "write_authorized": False}, a
    assert invoke() == a
    for req in (
        REQ | {"confirm": "approved"}, REQ | {"eligible": True}, REQ | {"target": "other"},
        REQ | {"target": "AdaptiveAuto"}, REQ | {"source": "{}"}, REQ | {"target": "../other"},
    ):
        assert not invoke(req)["ok"], req
    assert not invoke(method="GET")["ok"]
    assert not invoke(content_type="application/x-www-form-urlencoded")["ok"]
    assert not invoke(raw='{"source":"{}","source":' + wire(REQ["source"]) + ',"target":"manual"}')["ok"]
    assert not invoke(raw=" " * 140000)["ok"]
    assert invoke(userenv={"HTTP_ORIGIN": "http://vward.test.lan"}) == a
    assert invoke(userenv={"HTTP_ORIGIN": "https://vward.test.lan", "HTTPS": "on",
                           "HTTP_HOST": "vward.test.lan:443"}) == a
    assert invoke(userenv={"HTTP_ORIGIN": "https://different.test"})["error"] == "request_guard_failed"
    (d / "auth.conf").write_text("AUTH_ENABLED=1\n")
    assert invoke()["error"] == "auth_required"
    (d / "auth.conf").unlink()

    for body in (RUNNING.replace("object-group fqdn manual", "object-group fqdn copied"),
                 RUNNING.replace("route object-group other FixtureWan", "route object-group manual FixtureWan"),
                 RUNNING.replace("include already.example", "include already.example extra"),
                 RUNNING.replace("include already.example", "unsupported-manual-directive fixture"),
                 RUNNING.replace("route object-group other", "route object-group MANUAL"),
                 RUNNING[:RUNNING.index("object-group fqdn other") - 2],
                 RUNNING + "x" * 524289):
        cfg.write_text(body)
        assert not invoke()["ok"], body

    cfg.write_text(RUNNING)
    state.write_text("svc\tmanual\tOpkgTun0\n")
    assert not invoke()["ok"]
    state.write_text("")
    pending = d / "backup/service-transactions/txn.fixture/pending"
    pending.parent.mkdir(parents=True)
    pending.touch()
    assert not invoke()["ok"]
    pending.unlink()
    snapshot = (cfg.read_bytes(), managed.read_bytes(), state.read_bytes())
    assert invoke() == a
    assert snapshot == (cfg.read_bytes(), managed.read_bytes(), state.read_bytes())
    assert set((d / "native.calls").read_text().splitlines()) == {"-c show running-config"}
    for name in ("audit", "route-change", "edit", "settings"):
        assert not (d / name).exists(), name
print("PORTABLE_IMPORT_READONLY_PREVIEW=PASS")
