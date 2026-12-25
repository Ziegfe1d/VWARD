#!/usr/bin/env python3
"""The Ads page loads fast on the router: it asks only what it shows (not AdGuard Home's
filters and services, 8 s, nor its counters), ads-data asks the component's programs side
by side, and AdGuard Home's API address is resolved once and kept ten minutes, not with the
whole device profile before every request."""

import json
import os
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()
API = (ROOT / "web/cgi-bin/api.cgi").read_text()
LIB = ROOT / "components/ads-privacy-guard/lib/vward-ads-privacy-common.sh"
VIEW = (ROOT / "components/ads-privacy-guard/scripts/vward-ads-privacy-view.sh").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"ADS_PAGE_SPEED=FAIL: {message}")


def check_overview_response(shell: list[str], fixture: Path) -> None:
    chain = fixture / "chain"
    chain.mkdir(exist_ok=True)
    state = fixture / "components"
    state.mkdir(exist_ok=True)
    control = fixture / "control.state"
    calls = fixture / "guard.calls"
    guard = fixture / "guard"
    guard.write_text('#!/bin/sh\necho "$1" >> "$ADS_TEST_GUARD_CALLS"\n')
    guard.chmod(0o755)
    env = os.environ | {
        "QUERY_STRING": "action=ads-data&view=summary",
        "REQUEST_METHOD": "GET",
        "JQ": shutil.which("jq") or "/opt/bin/jq",
        "VWARD_PROFILE_LIB": str(fixture / "missing-profile"),
        "VWARD_CONSOLE_AUTH_CONF": str(fixture / "missing-auth"),
        "VWARD_ADS_CONTROL_STATE": str(control),
        "VWARD_COMPONENT_STATE": str(state),
        "VWARD_DNS_CHAIN_STATE": str(chain),
        "VWARD_ADS_DNS_GUARD_BIN": str(guard),
        "ADS_TEST_GUARD_CALLS": str(calls),
    }

    def request(view="summary") -> dict:
        env["QUERY_STRING"] = "action=ads-data&view=" + view
        r = subprocess.run(shell + [str(ROOT / "web/cgi-bin/api.cgi")], env=env,
                           capture_output=True, text=True, timeout=10, check=True)
        return json.loads(r.stdout.split("\n\n", 1)[1])

    summary = request
    expected = {"ok": True, "component": "ads-privacy-guard", "component_enabled": True,
                "native_filter_enabled": True, "paused": False, "dns_guard": {}}
    assert summary() == expected, "overview must only return public status fields, even before the first guard run"
    assert not calls.exists(), "overview must not start DNS guard status and its active probes"

    control.write_text("paused=1\n")
    (state / "ads-privacy-guard.disabled").touch()
    (chain / "state").write_text("out\n")
    (chain / "reason").write_text("silent_10min\n")
    (chain / "since").write_text("1796110000\n")
    assert summary() == (expected | {"paused": True, "component_enabled": False, "native_filter_enabled": False,
                                    "dns_guard": {"chain_state": "out", "chain_reason": "silent_10min",
                                                  "chain_since": "1796110000"}})
    (chain / "reason").write_text("legacy_restore_unverified\n")
    assert summary()["dns_guard"] == {"chain_state":"out", "chain_reason":"legacy_restore_unverified", "chain_since":"1796110000"}
    (chain / "reason").write_text("PRIVATE_NATIVE_SCOPE_TOKEN\n")
    (chain / "since").write_text("PRIVATE_EPOCH_TOKEN\n")
    sanitized = summary()
    assert sanitized["dns_guard"] == {"chain_state":"out", "chain_reason":"unknown","chain_since":""}
    assert "PRIVATE_" not in json.dumps(sanitized)
    (chain / "state").unlink()
    assert summary()["dns_guard"] == {}, "leftover reason and time must not show a DNS warning after recovery"
    assert not calls.exists()
    # Legacy bootstrap is not a native component disable. No scope or raw
    # challenge may leave the summary/full native page.
    marker = state / "ads-privacy-guard.disabled"
    marker.write_text("disabled by install.sh 2026-12-20T12:15:00+0300: legacy AdGuard Home not found\n")
    assert summary()["native_filter_enabled"] is True
    stats = fixture / "stats"; stats.mkdir()
    (stats / "filter-receipt").write_text("PRIVATE_RECEIPT_TOKEN")
    binary = fixture / "report"; calls_report = fixture / "report.calls"
    binary.write_text('#!/bin/sh\nprintf "%s\n" "$1" >> "$REPORT_CALLS"\n[ "$1" = filter-report ] || exit 1\ncat "$REPORT_JSON"\n')
    binary.chmod(0o700)
    report = fixture / "report.json"
    metric = {"scope":"global_listener","generation":"b"*64,"enabled":True,"identity":"direct_binding_partial","total":5,"blocked":2,"unknown_total":3,"unknown_blocked":1,"devices":[{"id":11,"total":2,"blocked":1}]}
    report.write_text(json.dumps(dict(metric,coverage="all_clients",token="PRIVATE_RECEIPT_TOKEN",client_ip="PRIVATE_CLIENT_IP",devices=[dict(metric["devices"][0],mac="PRIVATE_MAC",domain="PRIVATE_DOMAIN")])))
    env.update(VWARD_FILTER_STATS_DIR=str(stats),VWARD_DNS_BIN=str(binary),REPORT_CALLS=str(calls_report),REPORT_JSON=str(report),
               VWARD_ADS_CLIENTS_BIN=str(guard),VWARD_ADS_ROUTE_DNS_BIN=str(guard),VWARD_RCI_BASE="http://127.0.0.1:1")
    assert "filter_metrics" not in summary() and not calls_report.exists()
    native = request("native")
    assert native["filter_metrics"] == (metric | {"coverage":"listener_only"}), native
    assert native["native_filter_enabled"] is True and native["component_enabled"] is False
    assert native["agh_connected"] is False and native["dns_guard"] == {"hosts":[]} and native["clients"] == {} and native["route_dns"] == {}
    assert "PRIVATE_" not in json.dumps(native) and not calls.exists()
    assert calls_report.read_text().splitlines() == ["filter-report"]
    # Repeated overview does not repeat probes or query the scope receipt.
    assert "filter_metrics" not in summary()
    assert calls_report.read_text().splitlines() == ["filter-report"]
    assert not calls.exists()


if shutil.which("jq"):
    with tempfile.TemporaryDirectory() as tmp:
        check_overview_response(["sh"], Path(tmp))
    if shutil.which("busybox"):
        with tempfile.TemporaryDirectory() as tmp:
            check_overview_response(["busybox", "sh"], Path(tmp))


if "{ id: 'ads', title: 'Реклама и трекеры', icon: 'block', group: 'Сеть', data: ['ads', 'security', 'adspub'] }" not in JS:
    fail("the Ads page must load only ads, security and adspub")
if "ads: () => apiGet('ads-data', legacyAdsDNS() === 'legacy' ? {} : {view:'native'})" not in JS:
    fail("ordinary Ads page must request native data without legacy probes")
if "if (key === 'ads') return 'ads:' + (legacyAdsDNS() === 'legacy' ? 'legacy' : 'native')" not in JS:
    fail("ads native and legacy responses must not share cache identity")
a = JS.index("  ads() {")
page = JS[a:JS.index("  'd-adrecent'() {", a)]
# AdGuard Home's day numbers at the top (fix.34): the overview's copy, else fetched after the page.
for used in ("S.agh", "S.adsstats"):
    if used in page and not (used == "S.adsstats" and "load('adsstats', true).then(render)" in page):
        fail(f"the Ads page now uses {used!r}: add its loader back to the page data")

blk = API[API.index('if [ "$ACTION" = ads-data ]; then'):]
blk = blk[:blk.index("\nfi\n")]
for name in ("SETJSON", "SOURCES", "JOBS", "GUARD", "GHOSTS", "CLIENTS", "ROUTEDNS"):
    if f'> "$PD/{name}" &' not in blk:
        fail(f"ads-data must ask {name} in the background")
if blk.index("  wait") > blk.index('SETJSON="$(cat "$PD/SETJSON")"'):
    fail("ads-data reads the answers after wait")

if 'case "${1:-}" in stats|querylog|agh|check) ads_agh_base_export ;; esac' not in VIEW:
    fail("the views resolve AdGuard Home's address once")

# The address: resolved once, then read from the cache; a stale or odd cache is resolved again.
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    cache = tmp / "base"
    calls = tmp / "calls"
    script = f'''
. "{LIB}"
ads_agh_api_base() {{ echo x >> "{calls}"; echo http://192.0.2.1:3000/control; }}
unset AGH_API_BASE; ads_agh_base_export; echo "1=$AGH_API_BASE"
unset AGH_API_BASE; ads_agh_base_export; echo "2=$AGH_API_BASE"
echo 'http://evil/x' > "{cache}"; unset AGH_API_BASE; ads_agh_base_export; echo "3=$AGH_API_BASE"
touch -d '@{int(time.time()) - 3600}' "{cache}"; unset AGH_API_BASE; ads_agh_base_export; echo "4=$AGH_API_BASE"
AGH_API_BASE=http://set/control; ads_agh_base_export; echo "5=$AGH_API_BASE"
'''
    env = os.environ | {"ADS_AGH_BASE_CACHE": str(cache), "VWARD_ADS_LIB": str(LIB)}
    for shell in (["sh"], ["busybox", "sh"]):
        if shell[0] == "busybox" and subprocess.run(["which", "busybox"], capture_output=True).returncode:
            continue
        cache.unlink(missing_ok=True); calls.unlink(missing_ok=True)
        r = subprocess.run(shell + ["-c", script], env=env, text=True, capture_output=True)
        got = dict(l.split("=", 1) for l in r.stdout.splitlines() if "=" in l)
        want = {"1": "http://192.0.2.1:3000/control", "2": "http://192.0.2.1:3000/control", "3": "http://192.0.2.1:3000/control",
                "4": "http://192.0.2.1:3000/control", "5": "http://set/control"}
        n = len(calls.read_text().splitlines()) if calls.exists() else 0
        if got != want or n != 3:
            fail(f"{shell[0]}: address cache {got}, resolved {n} times (want 3: first, odd cache, stale cache) {r.stderr[-300:]}")
        if oct(cache.stat().st_mode & 0o777) != "0o600":
            fail(f"the cache is private: {oct(cache.stat().st_mode)}")

# The page's refresh asks each answer again only when it is older than its own freshness:
# settings and catalogs rarely change and were asked every 15 seconds.
if "(KEY_TTL[key] || 5) * 1000" not in JS or "security: 290" not in JS or "ads: 10" not in JS or "status: 5" not in JS:
    fail("per-answer freshness in load()")

print("ADS_PAGE_SPEED=PASS")
