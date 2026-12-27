#!/usr/bin/env python3
"""Panel «Проверить сайт»: site-test opens the site through the provider and every VPN
connection to one address, says opens / blocked / no answer, refuses a bad name; the
Panel shows it first on «Сеть» and «Домены» with «Диагностика и восстановление»; a tunnel can be
restarted (nothing saved) or switched on after Keenetic switched it off (saved)."""

import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path
from curl_turn_fixture import curl_turn_fixture

ROOT = Path(__file__).resolve().parents[2]


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_SITE_TEST=FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    tools = tmp / "tools"; tools.mkdir()
    for dev in ("eth3", "nwg0", "nwg1"):
        (tmp / "sys" / dev).mkdir(parents=True)
    (tools / "resolve4").write_text("#!/bin/sh\n[ \"$1\" = nx.example ] && exit 1\nprintf 'Server:    10.77.0.1\\nAddress 1: 10.77.0.1\\n\\nName: %s\\nAddress 1: 203.0.113.9\\n' \"$1\"\n")
    # fix.35.3: Keenetic answers api.smart.example through Smart DNS (a line of its dns-proxy).
    (tools / "ndmc").write_text("#!/bin/sh\n[ \"$2\" = 'show running-config' ] || exit 1\nprintf 'dns-proxy\\n    https upstream https://sd.example/dns-query domain smart.example\\n!\\n'\n")
    # The provider gets no answer, Wireguard0 a 451 page, Wireguard1 the site.
    (tools / "curl").write_text(f"""#!/bin/sh
echo "$*" >> "{tmp}/curl.args"
[ -z "$TEST_CURL_FAULT" ] || {{ printf '200 0.020 '; exit "$TEST_CURL_FAULT"; }}
case "$*" in *denied.example*) printf '403 0.100 '; exit 0 ;; *missing.example*) printf '404 0.100 '; exit 0 ;; *broken.example*) printf '502 0.100 '; exit 0 ;; esac
dev=
while [ $# -gt 0 ]; do [ "$1" = --interface ] && dev=$2; shift; done
case "$dev" in eth3) printf '000 6.001 '; exit 28 ;; nwg0) printf '451 0.210 ' ;; nwg1) printf '200 0.180 ' ;; esac
""")
    for f in ("resolve4", "curl", "ndmc"):
        (tools / f).chmod(0o755)
    (tmp / "profile.sh").write_text(curl_turn_fixture() +
        "vward_profile_load(){ VWARD_WAN_DEVICE=eth3; return 0; }\nvward_valid_ifname(){ case \"$1\" in ''|*[!A-Za-z0-9_.:-]*) return 1;; esac; }\n"
        "vward_valid_ipv4(){ printf '%s\\n' \"$1\" | grep -Eq '^[0-9]+\\.[0-9]+\\.[0-9]+\\.[0-9]+$'; }\n"
        "vward_device_map(){ printf 'I\\tWireguard0\\twireguard\\tnwg0\\nI\\tWireguard1\\twireguard\\tnwg1\\nI\\tISP\\tethernet\\teth3\\n'; }\n"
        "vward_map_vpns(){ printf '%s\\n' \"$1\" | awk -F '\\t' '$1==\"I\" && tolower($3)==\"wireguard\" {print $2 \" \" $4}'; }\n")
    env = os.environ | {"VWARD_TLS_BROKEN_FLAG": str(tmp/"tls.broken"),"REQUEST_METHOD": "GET", "JQ": shutil.which("jq"), "CURL": str(tools / "curl"),
                        "VWARD_RESOLVE4_BIN": str(tools / "resolve4"), "VWARD_SYSFS_NET": str(tmp / "sys"),
                        "VWARD_PROFILE_LIB": str(tmp / "profile.sh"), "VWARD_ROOT_PREFIX": str(tmp / "root"),
                        "VWARD_NDMC": str(tools / "ndmc"), "VWARD_CONSOLE_CACHE_TTL": "0"}

    def site(domain):
        r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=env | {"QUERY_STRING": "action=site-test&domain=" + domain},
                           text=True, capture_output=True, timeout=60)
        if r.returncode != 0:
            fail(f"{domain}: rc={r.returncode} {r.stderr}")
        return json.loads(r.stdout.split("\n\n", 1)[1])

    got = site("Example.COM")
    want = {"ok": True, "domain": "example.com", "ip": "203.0.113.9", "dns": "10.77.0.1", "smartdns": False, "results": [
        {"via": "direct", "device": "eth3", "code": 0, "ms": 6001, "verdict": "none"},
        {"via": "Wireguard0", "device": "nwg0", "code": 451, "ms": 210, "verdict": "blocked"},
        {"via": "Wireguard1", "device": "nwg1", "code": 200, "ms": 180, "verdict": "open"}]}
    if got != want:
        fail(f"result: {got}")
    args = (tmp / "curl.args").read_text()
    if args.count("--resolve example.com:443:203.0.113.9") != 3 or "--interface nwg1" not in args:
        fail(f"every path must go to the same address on its own device: {args}")
    # fix.35.3: only a page or a redirect «opens»; 403, 404 and server errors are named as they are.
    for dom, verdict in (("denied.example", "denied"), ("missing.example", "answer"), ("broken.example", "error")):
        if {r["verdict"] for r in site(dom)["results"]} != {verdict}:
            fail(f"RED: {dom} must be {verdict}, not «opens»: {site(dom)}")
    # A Smart DNS domain (or below one): the address may be the Smart DNS proxy's - said so.
    if site("api.smart.example").get("smartdns") is not True or site("notsmart.example").get("smartdns") is not False:
        fail("the probe must say when the address came for a Smart DNS domain")
    if site("nx.example").get("error") != "domain_not_resolved":
        fail("a name without an address")
    for bad in ("a;reboot", "../x", "", "-x.example", "a..b"):
        if site(bad).get("error") != "invalid_domain":
            fail(f"{bad!r} must be refused")

    for rc in (138, 139):
        marker=tmp/"tls.broken";marker.unlink(missing_ok=True)
        env["TEST_CURL_FAULT"]=str(rc)
        n=len((tmp/"curl.args").read_text().splitlines())
        for _ in range(2):
            rows=site("example.com")["results"]
            assert len(rows)==3 and all(y["verdict"]=="unknown" and not y["code"] and y["ms"] is None for y in rows),rows
            assert len((tmp/"curl.args").read_text().splitlines())==n+1
        del env["TEST_CURL_FAULT"]
    marker.unlink()
    # Fresh no-VPN or deliberately paused mode uses the real provider-only
    # CGI branch, never tries a second tunnel, and refuses an unknown path
    # before making a TCP request. The provider proof itself is separately
    # exercised against the production profile and actual fixture ip entry.
    source=(tmp/"profile.sh").read_text()
    (tmp/"profile.sh").write_text(source+"\nvward_profile_load(){ VWARD_SETUP_WAITING_VPN=1; return 1; }\n"
        "vward_provider_profile_load(){ VWARD_WAN_DEVICE=eth3; VWARD_WAN_INTERFACE=ISP; [ \"${TEST_PROVIDER:-yes}\" = yes ]; }\n"
        "vward_provider_route_get(){ [ \"${TEST_PATH:-yes}\" = yes ] && printf 'provider eth3\\n'; }\n")
    start=(tmp/"curl.args").read_text()
    direct=site("example.com")
    assert direct.get("ok") and [r["via"] for r in direct["results"]]==["direct"],direct
    delta=(tmp/"curl.args").read_text()[len(start):];assert delta.count("--interface eth3")==1 and "nwg" not in delta,delta
    env["TEST_PATH"]='no';start=(tmp/"curl.args").read_text();assert site("example.com").get("error")=="provider_path_unverified"
    env["TEST_PROVIDER"]='no';assert site("example.com").get("error")=="vpn_waiting" and (tmp/"curl.args").read_text()==start
    print("PROVIDER_ONLY_SITE_TEST=PASS")

js = (ROOT / "web/assets/vward-console.js").read_text()
for need in ("return loadError(['route']) + sitePanel()", "apiGet('site-test'",
             "btn('site-fix'", "function siteFix(", "await tunnelState('restart', tun)",
             "btn('tunnel-up'", "btn('tunnel-restart'",
             '''tunnelState(a === 'tunnel-up' ? 'up' : 'restart', t.dataset.name)'''):
    if need not in js:
        fail(f"the Panel lacks {need}")
helper = (ROOT / "components/console/scripts/vward-console-config.sh").read_text()
for need in ("tunnel-state) op_tunnel_state", 'ndm "interface $2 down"', "save_router || die config_save_failed"):
    if need not in helper:
        fail(f"the helper lacks {need}")
# «Перезапустить» saves nothing: the save is only on «Включить» and «Выключить».
body = helper[helper.index("op_tunnel_state() {"):helper.index("# dns_on_move OLD NEW:")]
down = body[body.index('if [ "$1" = down ]; then'):body.index('done_ok "tunnel-state down $2" changed')]
if body.count("save_router") != 2 or down.count("save_router") != 1 or '[ "$1" != up ] || save_router' not in body:
    fail("a restart must not save the router's settings")
# One ordinary address check, on Routing. Legacy ads rendering is covered in
# check-console-native-ads-path.py, not by an unconditional JS concatenation.
if js.count("sitePanel()") != 2:
    fail("the ordinary routing address check must stand once")
def grab(name):
    a = js.index(name)
    return js[a:js.index("\n}\n", a) + 3]

harness = r'''
const assert = require('node:assert/strict');
const S = { status: null, cached: {}, errors: {} };
const IPV4 = /^\d+\.\d+\.\d+\.\d+$/;
let RPROBE, calls = [], pendingAds;
const render = () => {};
const apiGet = (op, args) => {
  calls.push([op, args]);
  if (op === 'ads-view' && pendingAds) return new Promise(resolve => pendingAds.resolve = resolve);
  return Promise.resolve(op === 'ads-view' ? { ok: true, blocked: true } : { ok: true });
};
function status(mode, extra={}) {
  return { services: {adguard_installed: true, adguard: true, components: [{id:'dns-mode', state:mode}], ...extra} };
}
(async () => {
  for (const [label, snapshot, cached, error] of [
    ['cold', null, false, false],
    ['native with a prior install', status('native'), false, false],
    ['unknown DNS mode', status('unknown'), false, false],
    ['stale legacy', status('agh'), true, false],
    ['failed status read', status('agh'), false, true],
    ['legacy disabled', status('agh', {adguard_disabled:true}), false, false]
  ]) {
    S.status = snapshot; S.cached.status = cached; S.errors.status = error; calls = [];
    await siteCheck('safe.example');
    assert.deepEqual(calls, [
      ['route-probe', {type:'domain', value:'safe.example'}], ['site-test', {domain:'safe.example'}]
    ], label + ': routing/site check must not ask legacy DNS');
    assert(RPROBE.t.ok && RPROBE.x.ok && RPROBE.b === null, label + ': independent verdicts');
  }
  S.status = status('agh'); calls = [];
  await siteCheck('safe.example');
  assert.deepEqual(calls.map(x => x[0]), ['route-probe', 'site-test', 'ads-view']);
  assert.deepEqual(calls[2][1], {view:'check', search:'safe.example'});
  assert.equal(RPROBE.b.blocked, true);
  calls = [];
  await siteCheck('192.0.2.1');
  assert.deepEqual(calls, [['route-probe', {type:'ip', value:'192.0.2.1'}]]);
  pendingAds = {}; calls = [];
  const previous = siteCheck('example.net');
  S.status = status('native');
  pendingAds.resolve({ok:true, blocked:true});
  await previous;
  assert(RPROBE.x.ok && RPROBE.t.ok && RPROBE.b === null, 'pending reply must not keep legacy after switch to native');
  pendingAds = {}; S.status = status('agh');
  const earlier = siteCheck('old.example');
  S.status = status('native');
  await siteCheck('new.example');
  pendingAds.resolve({ok:true, blocked:true});
  await earlier;
  assert(RPROBE.value === 'new.example' && RPROBE.b === null, 'older check replaced current result');
})().catch(err => { console.error(err); process.exitCode = 1; });
'''
ui = subprocess.run(["node", "-e", grab("function legacyAdsDNS()") + grab("async function siteCheck(") + harness],
                    capture_output=True, text=True, timeout=30)
if ui.returncode:
    fail(f"routing UI checked independently from legacy: {ui.stderr.strip()[-1800:]}")
# fix.35.4: «проверяется…» always ends - an error clears it, and the late answer of an older check
# is not taken for the result of the new one.
a = js.index("let AISEQ = 0;"); b = js.index("\n}\n", js.index("async function aiCheck(")) + 3
script = "const AICHK = {}; const render = () => {}; let calls = [];\n" \
    "function apiGet(a, q) { return new Promise((ok, no) => calls.push({ ok, no })); }\n" + js[a:b] + """
(async () => {
  const p1 = aiCheck('x', 'x.example'), p2 = aiCheck('x', 'x.example');
  calls[1].ok({ ok: true, results: [{ via: 'direct', verdict: 'open', code: 200 }] }); await p2;
  calls[0].ok({ ok: true, results: [{ via: 'direct', verdict: 'none', code: 0 }] }); await p1;
  const kept = AICHK.x.results[0].verdict;
  const p3 = aiCheck('y', 'y.example'); calls[2].no(new Error('роутер не передал ответ за 20 секунд')); await p3;
  console.log(JSON.stringify({ kept, busy: !!AICHK.y.busy, why: AICHK.y.why }));
})();"""
r = subprocess.run(["node", "-e", script], capture_output=True, text=True, timeout=30)
o = json.loads(r.stdout or "{}")
if o != {"kept": "open", "busy": False, "why": "роутер не передал ответ за 20 секунд"}:
    fail(f"RED: a check must end and keep its own answer: {r.stdout} {r.stderr[-300:]}")
print("CONSOLE_SITE_TEST=PASS")
