#!/usr/bin/env python3
"""Exercise the normal authenticated panel CGI and its private DoH-directory settings."""
import json
import os
import platform
import shutil
import subprocess
import tempfile
from pathlib import Path
from urllib.parse import urlencode

ROOT = Path(__file__).resolve().parents[2]
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"
API = ROOT / "web/cgi-bin/api.cgi"
FIRST = "https://shared.example/alpha-token-fixture/dns-query"
SECOND = "https://shared.example/beta-token-fixture/dns-query"
EDIT = "https://other.example/new-token-fixture/dns-query"
LEGACY = "https://legacy.example/old-token-fixture/dns-query"
ARCH = {"x86_64": "amd64", "aarch64": "arm64"}.get(platform.machine())
PACKAGED = ROOT / f"tools/vward-dns/dist/vward-dns-linux-{ARCH}" if ARCH else None

with tempfile.TemporaryDirectory(prefix="vward-catalog-") as temp:
    t = Path(temp)
    etc = t / "etc"
    etc.mkdir(); (t / "tmp").mkdir()
    p = etc / "doh-catalog.private"
    conf = etc / "smartdns.conf"
    cfg = t / "running.cfg"
    cfg.write_text("interface Wireguard0\n!\ndns-proxy\n!\n")
    ndmc = t / "ndmc"
    ndmc.write_text(f'''#!/bin/sh
case "$2" in 'show running-config') cat "{cfg}" ;; *) printf 'unexpected\\n' >> "{t}/writes"; exit 1 ;; esac
''')
    ndmc.chmod(0o755)
    env = os.environ | {"JQ": shutil.which("jq"), "VWARD_CONSOLE_ETC": str(etc),
        "VWARD_PROFILE_LIB": "/nonexistent", "VWARD_NDMC": str(ndmc),
        "VWARD_CONSOLE_CONFIG_BIN": str(HELPER), "HTTP_X_VWARD_REQUEST": "console",
        "VWARD_CONSOLE_AUDIT_LOG": str(t / "audit"), "VWARD_CONSOLE_BACKUP_DIR": str(t / "backup"),
        "VWARD_ROOT_PREFIX": str(t), "VWARD_CONSOLE_CACHE_DIR": str(t / "cache"),
        "VWARD_ROUTE_CHANGE_LOCK": str(t / "route-change"), "VWARD_CONSOLE_EDIT_LOCK": str(t / "edit-lock"),
        "VWARD_CONSOLE_SETTINGS_LOCK": str(t / "settings-lock"),
        "VWARD_CONSOLE_AUTH_CONF": str(t / "auth.conf"), "VWARD_SNAPSHOT_RETRY": "0",
        "VWARD_ADGUARD_CONFIG": str(t / "absent"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh")}

    def api(**data):
        body = urlencode(data)
        r = subprocess.run(["sh", str(API)], env=env | {"QUERY_STRING": "action=smartdns-server" if data else "action=doh-catalog",
                           "REQUEST_METHOD": "POST" if data else "GET", "CONTENT_LENGTH": str(len(body)),
                           "CONTENT_TYPE": "application/x-www-form-urlencoded"}, input=body,
                           text=True, capture_output=True, timeout=30, check=True)
        for s in ("alpha-token-fixture", "beta-token-fixture", "new-token-fixture", "old-token-fixture"):
            assert s not in r.stdout + r.stderr, "private address escaped the CGI"
        return json.loads(r.stdout.split("\n\n", 1)[1])

    def resolver(*args, expected=0, prefix=""):
        r = subprocess.run([str(PACKAGED), *map(str, args)], text=True, capture_output=True, timeout=6)
        assert r.returncode==expected and r.stdout.startswith(prefix), (r.returncode, r.stdout, r.stderr)
        assert "token-fixture" not in r.stdout + r.stderr
        return r

    scope = t / "scope"
    scope.write_text("probe=one.example.test\nexample.test\n")

    def bridge(revision, rows):
        if not PACKAGED:
            return
        if not rows:
            resolver("doh-plan-check", "-scope", scope, prefix="doh_bindings=0 client_path=not_admitted")
            return
        request, plan = t / f"request-{revision}", t / f"plan-{revision}"
        payload = {"schema":1, "revision":revision, "upstreams":[], "bindings":[]}
        for idx, row in enumerate(rows,1):
            payload["upstreams"].append({"id":row["id"], "bootstrap":f"192.0.2.{idx}"})
            payload["bindings"].append({"id":f"scope-{idx}", "server":row["id"], "domains":[f"s{idx}.example.test"]})
        request.write_text(json.dumps(payload)); request.chmod(0o600)
        prior = p.read_bytes()
        resolver("prepare-service-plan", "-catalog", p, "-request", request, "-output", plan)
        resolver("doh-plan-check", "-service-plan", plan, "-service-catalog", p, "-scope", scope,
                 prefix=f"doh_bindings={len(rows)} client_path=not_admitted")
        assert prior==p.read_bytes() and plan.stat().st_mode & 0o777==0o600
        return plan

    first = api()
    assert first.get("ok") and first["servers"] == [] and first["revision"] == 0, first
    bridge(0, [])
    conf.write_text("SMARTDNS_URL=" + LEGACY + "\nSMARTDNS_STORE=keenetic\n"); conf.chmod(0o600)
    original = conf.read_bytes()
    state = api()
    assert state["servers"] == [{"id": "legacy", "host": "legacy.example", "legacy": True}], state
    assert not p.exists() and conf.read_bytes() == original

    assert api(op="catalog-add", revision=0, url=FIRST).get("ok") is True
    bridge(1, [r for r in api()["servers"] if not r["legacy"]])
    assert api(op="catalog-add", revision=0, url=SECOND).get("error") == "stale_doh_catalog"
    assert api(op="catalog-add", revision=1, url=SECOND).get("ok") is True
    state = api()
    a, b = [v for v in state["servers"] if not v["legacy"]]
    assert state["revision"] == 2 and a["host"] == b["host"] == "shared.example" and a["id"] != b["id"], state
    plan_for_revision_two = bridge(2, [a,b])
    assert p.stat().st_mode & 0o777 == 0o600 and conf.read_bytes() == original
    intact = p.read_bytes()
    assert api(op="catalog-add", revision=2, url=FIRST).get("error") == "doh_server_duplicate"
    assert api(op="catalog-add", revision=2, url="https://other.example:0/dns-query").get("error") == "invalid_value"
    assert api(op="catalog-add", revision=2, url="https://other.example/a\nb").get("error") == "invalid_value"
    assert p.read_bytes() == intact

    cfg.write_text(f"interface Wireguard0\n!\ndns-proxy\n    https upstream {FIRST} domain one.example\n!\n")
    assert api(op="catalog-edit", revision=2, id=a["id"], url=EDIT).get("error") == "doh_server_in_use"
    assert api(op="catalog-remove", revision=2, id=a["id"]).get("error") == "doh_server_in_use"
    assert p.read_bytes() == intact and cfg.read_text().count(FIRST) == 1
    assert api(op="catalog-edit", revision=2, id=b["id"], url=EDIT).get("ok") is True
    if PACKAGED:
        resolver("doh-plan-check", "-service-plan", plan_for_revision_two,
                 "-service-catalog", p, "-scope", scope, expected=1)
    state = api()
    assert {v["id"]: v["host"] for v in state["servers"]}[b["id"]] == "other.example", state
    cfg.write_text("interface Wireguard0\n!\n")
    assert api(op="catalog-remove", revision=3, id=b["id"]).get("error") == "doh_usage_unverified"
    cfg.write_text("interface Wireguard0\n!\ndns-proxy\n!\n")
    assert api(op="catalog-remove", revision=3, id=b["id"]).get("ok") is True
    assert api()["revision"] == 4 and len(api()["servers"]) == 2
    assert not (t / "writes").exists(), "catalog edit wrote to the router"
    audit = (t / "audit").read_text()
    assert "token-fixture" not in audit and conf.read_bytes() == original

    # When login is enabled, both reads and mutations obey the existing guard.
    auth = t / "auth.conf"
    auth.write_text("AUTH_ENABLED=1\n")
    assert api().get("error") == "auth_required"
    assert api(op="catalog-add", revision=4, url=SECOND).get("error") == "auth_required"
    auth.unlink()
    conf.write_bytes(original + original)
    assert api().get("error") == "doh_catalog_unverified"
    conf.write_bytes(original)

    # A symlink or partial/corrupt private file must not cause an empty state or be replaced.
    p.unlink(); p.symlink_to(conf)
    assert api().get("error") == "doh_catalog_unverified"
    assert api(op="catalog-add", revision=0, url=SECOND).get("error") == "doh_catalog_unverified"
    assert p.is_symlink() and conf.read_bytes() == original

print("DOH_CATALOG=PASS")
