#!/usr/bin/env python3
"""Overview cards (owner 2026-10-12): three lines on any screen - title, value, one short line
(longer text ends in «…», the whole of it on hover); Ads shows what AdGuard Home blocked today;
Internet the port speed; Storage what is used; Wi-Fi which client and why; no «Среда выполнения»
card (a stopped scheduler is in the bell); «Маршруты» named as in the bottom bar."""

import json
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()
CSS = (ROOT / "web/assets/vward-console.css").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_OVERVIEW_CARDS=FAIL: {message}")


for rule in (".card-value{grid-area:value;", ".card-sub{grid-area:sub;", ".card-title{grid-area:title;"):
    css = CSS[CSS.index(rule):CSS.index("}", CSS.index(rule))]
    if "white-space:nowrap" not in css or "text-overflow:ellipsis" not in css:
        fail(f"{rule} must stay on one line: {css}")
if "const CARD_IDS = ['system', 'updates', 'wan', 'vpn', 'lists', 'routes', 'ads', 'storage'];" not in JS or "'Среда выполнения', to:" in JS:
    fail("no «Среда выполнения» card")
if "{ id: 'routes', title: 'Маршруты'" not in JS or "routes: 'Маршруты'" not in JS:
    fail("the routing section is «Маршруты» on the card, the page and the bottom bar")
# No Wi-Fi card: «Контроль Wi-Fi клиентов» is frozen (fix.39).
if "data: ['status', 'route', 'adsOverview', 'adsstats', 'listsOverview', 'awgOverview', 'tq', 'update']" not in JS:
    fail("the Overview loads the lightweight summaries, statistics and verified update feed evidence")
API = (ROOT / "web/cgi-bin/api.cgi").read_text()
if '(if $inet | has("internet") then $inet.internet else null end)' not in API:
    fail("an unanswered internet status must be unknown (null), not «no internet»")
# A run that ended with an error is a hint under «Работает» (owner 2026-10-17).
if "title: 'Роутер отвечает медленно'" not in JS or "ST.on.concat(ok ? '' : 'последний запуск с ошибкой')" not in JS:
    fail("a slow Keenetic and a run that ended with an error are not «Нет связи» and «Не работает»")
if not shutil.which("node"):
    print("CONSOLE_OVERVIEW_CARDS=PASS (node not found: texts not run)")
    sys.exit(0)


def grab(start, end="\n}\n"):
    i = JS.index(start)
    return JS[i:JS.index(end, i) + len(end)]


def line(start):
    i = JS.index(start)
    return JS[i:JS.index("\n", i) + 1]


code = "".join([line("const isTrue = "), grab("const tunPill = ", "];\n"), line("const tunGuardOff = "), line("const tunOff = "), line("const viaIs = "),
                line("const defaultTunnelUnavailable = "), line("const lowDisk = "), line("const adsOff = "), grab("function wifiWarnText("),
                line("const tunnelModuleState = "), line("const vlessOf = "), line("const awgOf = "), grab("const tunLost = ", "\n};\n"),
                grab("function visibleLists() {"), grab("function adsStatusKey() {"),
                grab("function routeSummary() {"), grab("function vpnSummary() {"), grab("function updateFeedLabel() {"), grab("function updateSummary() {"),
                grab("function overviewWan("), grab("function legacyAdsDNS("), grab("function cardData(id) {")])
harness = """
let STATUS = {}; const current = 'overview'; const S = { lists: null, loadedAt: {}, cached: {}, errors: {}, route: null, wifi: null, ads: null, adsstats: null };
const inflight = {}; let lastWan = null, runningId = null; const KEY_TTL={update:110}, REFRESH_SEC=15;
const wanAt = at => '12:34';
const st = () => STATUS; const prof = () => ({ tunnel_interface: 'OpkgTun2' }); let platform={}; const plat = () => platform;
const TUNBUSY = {}, TUNUP = {}, TUN_BUSY = {};
const tunLabel = n => n; const fmtTime = t => 'T' + t; const num = v => v == null ? null : Number(v); const fmtKB = v => (v / 1048576).toFixed(1) + ' ГБ';
const fmtStamp = t => 'T' + t;
const fmtInt = v => String(v); const phaseText = v => v; const durText = v => v; const fmtSpeed = v => (v / 1000) + ' Гбит/с';
const plural = (n, a, b, c) => { n = Math.abs(n) % 100; const m = n % 10; return n > 10 && n < 20 ? c : m > 1 && m < 5 ? b : m === 1 ? a : c; };
const wifiName = mac => mac === 'aa' ? 'iPhone' : mac;
const compOn = id => true; const svcOf = g => null;
""" + code + """
const T = (name, connected, state) => ({ name, connected: connected ? 'yes' : 'no', state });
STATUS = { services:{adguard:true, adguard_installed:true, components:[{id:'dns-mode',state:'agh'}]}, wan: { internet: true, address: '100.86.0.1', speed: 1000 }, storage: { total_kb: 60606054, free_kb: 60186624 },
  wg: { interfaces: [T('OpkgTun0', false, 'down'), T('OpkgTun2', true, 'up')] } };
S.lists = { lists: [{ name: 'a', via: 'vpn', count: 300 }, { name: 'b', via: 'vpn', count: 100 }, { name: 'c', via: 'bypass', count: 18 }], subnet_counts: { OpkgTun2: 431 } };
S.route = { ip: { managed_routes: 431, active_count: 8 } };
S.wifi = { enabled: true, count: 6, clients: [{ mac: 'aa', health: 'WARNING', recommendation: 'bind_2g' }, { mac: 'bb', health: 'OK' }] };
S.status = STATUS;
const updateCard = () => cardData('updates').value;
const coldUpdate = updateCard();
platform={feed_ok_at:Math.floor(Date.now()/1000)-5,check_interval_seconds:900};
S.loadedAt.update=S.loadedAt.status=Date.now(); S.update={ok:true,pending:{present:false}};
const readyUpdate=updateCard();
S.update={ok:true,pending:{present:true,feed:'current'}};
const availableUpdate=updateCard();
S.update={ok:true,pending:{present:false}};
S.errors.update='timeout'; const failedUpdate=updateCard();
S.errors.update=null; delete S.update; delete S.loadedAt.update; delete S.loadedAt.status;platform={};
S.ads = { counts: { blocked: 1 } }; S.adsstats = { ok: true, blocked: 12430 };
const out = {}; out.updateStates=[coldUpdate,readyUpdate,availableUpdate,failedUpdate];
for (const id of ['wan', 'vpn', 'lists', 'routes', 'wifi', 'ads', 'storage']) { const c = cardData(id); out[id] = [c.title, c.value, c.sub]; }
S.listsOverview = { ok: true, stale_at: 1791770000, ...S.lists }; S.lists = null;
out.stale = ['lists', 'routes'].map(id => cardData(id).pill);
const wg = STATUS.wg;
const routesState = () => ['lists', 'routes'].map(id => [cardData(id).sub, cardData(id).pill[1]]);
out.unknownRoutes = [
  { interfaces: [], interfaces_unknown: true },
  { interfaces: [T('OpkgTun2', false, 'down')], interfaces_cached: true }
].map(v => { STATUS.wg = v; return routesState(); });
STATUS.wg = { interfaces: [T('OpkgTun2', false, 'down')] };
out.unavailableRoutes = routesState();
STATUS.wg = { interfaces: [] };
out.emptyRoutes = routesState();
STATUS.wg = wg;
const wan = () => { const c = cardData('wan'); return [c.value, c.sub, c.pill[0]]; };
delete STATUS.wan; out.cold = wan();
inflight.status = {};
STATUS.wan = { internet: null, speed: 1000 }; out.partial = wan();
delete inflight.status; S.loadedAt.status = 100000; out.unknown = wan();
STATUS.wan = { internet: true, speed: 1000 }; S.loadedAt.status = 100000;
inflight.status = {}; out.refresh = wan();
delete inflight.status; S.errors.status = 'timed out'; out.timeout = wan();
S.errors.status = null; STATUS.wan = { internet: false, address: '100.86.0.1' }; out.down = wan();
// «Мало места»: a tenth of a big drive is plenty (252 GB with 23.8 GB free is not a warning).
// The ads component switched off (fix.34): «выключено», not «0 заблокировано».
{ const keep = S.ads; S.ads = { component_enabled: false, counts: { blocked: 0 } }; const c = cardData('ads'); out.adsoff = [c.value, c.sub, c.pill[1]]; S.ads = keep; }
S.adsOverview = { ok: true, component_enabled: true, paused: false, dns_guard: {chain_state: 'out'} };
S.loadedAt.adsOverview = 10;
out.adsChain = cardData('ads').pill;
S.ads = { ok: true, component_enabled: true, paused: true, dns_guard: {chain_state: 'in'} };
S.loadedAt.ads = 11;
out.adsPaused = cardData('ads').pill;
S.adsOverview.dns_guard = {};
S.loadedAt.adsOverview = 12;
out.adsResumed = cardData('ads').pill;
out.low = [lowDisk(264241152, 24956108), lowDisk(8388608, 200000), lowDisk(8388608, 700000), lowDisk(33554432, 2097152)];
console.log(JSON.stringify(out));
"""
r = subprocess.run(["node", "-e", harness], capture_output=True, text=True, timeout=30)
if r.returncode:
    fail(r.stderr[-1000:])
o = json.loads(r.stdout)
if o.pop('updateStates') != ['Нет данных','Новых нет','Доступно','Ошибка проверки']:
    fail('Overview update card must reflect verified feed evidence')
for name, expected in {
    "cold": ["Проверяем…", "", ""],
    "partial": ["Проверяем…", "порт 1 Гбит/с", ""],
    "unknown": ["Не удалось проверить", "порт 1 Гбит/с", ""],
    "refresh": ["В сети", "На 12:34 · Обновляем…", ""],
    "timeout": ["Не удалось проверить", "На 12:34 · В сети", ""],
    "down": ["Нет связи", "100.86.0.1", "crit"],
}.items():
    actual = o.pop(name)
    if actual != expected:
        fail(f"WAN {name}: {actual!r}, want {expected!r}")
if o.pop("adsoff") != ["выключено", "компонент выключен", "Выкл"]:
    fail("the ads component switched off: the card says «выключено»")
if [o.pop("adsChain"), o.pop("adsPaused"), o.pop("adsResumed")] != [
    ["warn", "Не фильтруется"], ["warn", "Пауза"], ["ok", "Работает"]
]:
    fail("the Overview ad card uses the newest status, from the summary or the detailed page")
if o.pop("low") != [False, True, True, False]:
    fail("«Мало места» by a share alone: a big drive with gigabytes free warns")
if o.pop("stale") != [["warn", "Данные на T1791770000"]] * 2:
    fail("the cards show the age of a stale routing snapshot")
if o.pop("unknownRoutes") != [[["Нет данных", "Нет данных"]] * 2] * 2:
    fail("an unsuccessful current interface read must report unknown routing")
if [v[0] for v in o.pop("unavailableRoutes")] != ["Туннель недоступен"] * 2:
    fail("a fresh down interface is not evidence that protected traffic went direct")
if o.pop("emptyRoutes") != [["Нет данных", "Нет данных"]] * 2:
    fail("no default tunnel is not proof of WAN routing")
want = {
    "wan": ["Интернет", "В сети", "порт 1 Гбит/с"],
    "vpn": ["VPN", "1 из 1", "ещё 1 выключен вами"],
    "lists": ["Доменные списки", "2 через VPN", "1 в обход"],
    # One summary (owner 13.11.2026): the tunnels' subnets and the lists' domains, not the IP categories alone.
    "routes": ["Маршруты", "431 подсеть", "418 доменов в 3 списках"],
    "wifi": ["Wi-Fi клиенты", "6 клиентов", "iPhone: лучше 2,4 ГГц"],
    "ads": ["Реклама", "12430", "блокировок за сутки"],
    "storage": ["Хранилище", "0.4 ГБ", "занято из 57.8 ГБ"],
}
for k, v in want.items():
    if o[k] != v:
        fail(f"{k}: {o[k]} want {v}")
# Short enough for one line on a narrow phone (about 22 characters under the value).
for k, v in o.items():
    if len(v[2]) > 24:
        fail(f"{k}: the line under the value is too long for one line: {v[2]!r}")
# The first screen starts its own requests immediately. Cached resources
# never produce a paint, and replies in one frame share a paint.
refresh = JS[JS.index("let pendingPageDraw = null,"):JS.index("// The open journal follows")]
startup = JS[JS.index("const initialPage = current;"):JS.rindex("restartTimer();")]
program = r"""
const assert = require('node:assert/strict');
let current = 'overview', editing = false, pageBusy = null, paints = 0, panelLocked = false;
const S = {}, inflight = {}, ACTAT = {}, calls = [], frames = [], resolve = {};
const DATA_FOR = () => ['route', 'listsOverview'];
const freshResource = key => ['off', 'notes'].includes(key);
const resourceRequestKey = key => key;
let focused = true;
const listeners = {};
const document = {activeElement: {matches: () => focused},
  addEventListener: (name, handler) => { listeners[name] = handler; }};

const requestAnimationFrame = callback => frames.push(callback);
const render = () => { paints++; };
const busyStart = id => pageBusy = {id};
const busyEnd = () => { pageBusy = null; };
function load(key) {
  calls.push(key);
  return new Promise(done => { resolve[key] = done; });
}
""" + refresh + startup + r"""
(async () => {
  await new Promise(setImmediate);
  assert.deepEqual(calls, ['route', 'listsOverview', 'status']);
  resolve.route();
  resolve.listsOverview();
  await new Promise(setImmediate);
  assert.deepEqual(calls, ['route', 'listsOverview', 'status', 'security', 'update']);
  assert.equal(frames.length, 1);
  frames.shift()();
  assert.equal(paints, 0);
  assert.equal(frames.length, 0);
  focused = false;
  listeners.focusout();
  listeners.focusout();
  assert.equal(frames.length, 1);
  frames.shift()();
  assert.equal(paints, 1);
  resolve.status();
  await new Promise(setImmediate);
  assert.equal(frames.length, 1);
  current = 'routes';
  frames.shift()();
  assert.equal(paints, 1);
  resolve.security();
  resolve.update();
})();
"""
r = subprocess.run(["node", "-e", program], capture_output=True, text=True)
if r.returncode:
    fail(r.stderr[-1800:])

# Exercise partial, cached, slow and failed responses through the real resource loader.
wan_loader = JS[JS.index("const scopedResources ="):JS.index("const st = ()")]
overview = grab("  overview() {", "\n  },\n").replace("  overview() {", "function overview() {").rstrip()[:-1]
loading = JS[JS.index("let pageBusy = null;"):JS.index("// The open journal follows")]
program = r"""
const assert = require('node:assert/strict');
let current = 'overview', editing = false, cardView = 'grid', lastWan = null, panelLocked = false;
const S = {status: null, route: null, loadedAt: {}, cached: {}, errors: {}}, inflight = {}, KEY_TTL = {};
const DATA_FOR = () => ['status', 'route'], CARD_KEY = {wan: 'status'};
const cardOrder = ['wan'], hiddenCards = [];
const cardData = () => overviewWan(S.status && S.status.wan);
const ico = () => '', btn = () => '', cardAlert = p => p.join(':'), esc = s => s;
const loadError = () => '', chainNotice = () => '', cacheWrite = () => {}, panelVerWatch = () => {};
const previewChecks = [], updPreviewSync = allowOpen => previewChecks.push(allowOpen);
const fmtSpeed = () => '1 Гбит/с', wanAt = at => '12:34';
const calls = [], replies = {}, timers = [];
const document = {activeElement: null, body: {classList: {add() {}, remove() {}, toggle() {}}}, addEventListener() {}};
const requestAnimationFrame = fn => Promise.resolve().then(fn);
const setTimeout = fn => timers.push(fn);
const render = () => {};
const request = key => {
  calls.push(key);
  return new Promise((done, fail) => { replies[key] = {done, fail}; });
};
const LOADERS = Object.fromEntries(['status', 'route', 'off', 'notes'].map(key => [key, () => request(key)]));
""" + grab("function rememberWan(") + wan_loader + grab("function overviewWan(") + grab("function adsStatusKey() {") + grab("function legacyAdsDNS(") + overview + loading + r"""
(async () => {
  assert.match(overview(), /card skel/);
  const first = refreshPage(true);
  await new Promise(setImmediate);
  assert.deepEqual(calls, ['status', 'route', 'off']);
  const concurrent = load('status', true);
  assert.equal(calls.filter(k => k === 'status').length, 1);
  replies.status.done({wan: {internet: true, speed: 1000}});
  await concurrent;
  await new Promise(setImmediate);
  assert.deepEqual(calls, ['status', 'route', 'off', 'notes']);
  assert.match(overview(), /В сети.*порт 1 Гбит\/с/);
  timers.shift()();
  assert.match(overview(), /Проверка занимает больше времени.*В сети/);
  assert.doesNotMatch(overview(), /Нет ответа|адрес не получен|Роутер отвечает медленно/);
  for (const key of ['route', 'off', 'notes']) replies[key].done({ok: true});
  await first;
  const lastGoodAt = lastWan.at;
  const partial = load('status', true);
  assert.match(overview(), /В сети.*Обновляем/);
  replies.status.done({wan: {internet: null, speed: 1000}});
  await partial;
  assert.match(overview(), /Не удалось проверить.*На 12:34 · В сети/);
  assert.equal(lastWan.at, lastGoodAt);
  const timeout = load('status', true);
  replies.status.fail(new Error('timeout'));
  await timeout;
  assert.match(overview(), /Повторить обновление.*Не удалось проверить.*На 12:34 · В сети/);
  assert.doesNotMatch(overview(), /crit:/);
  const confirmed = load('status', true);
  replies.status.done({wan: {internet: false}});
  await confirmed;
  assert.match(overview(), /crit:Не работает.*Нет связи/);
  assert.equal(calls.filter(k => k === 'status').length, 4);
  assert.deepEqual(previewChecks, [false,false,false,false]); // stale notices revalidate, never open from this loader
})();
"""
r = subprocess.run(["node", "-e", program], capture_output=True, text=True, timeout=30)
if r.returncode:
    fail(r.stderr[-1800:])

# A late result from the previous list must not block or replace the
# currently selected list. Requests for the same target still share a flight.
loader_start = JS.index("const scopedResources =")
loader = JS[loader_start:JS.index("const st =", loader_start)]
program = r"""
const assert = require('node:assert/strict');
let current = 'l-alpha';
let now = 100000;
Date.now = () => now;
const S = {loadedAt: {}, errors: {}, cached: {}}, KEY_TTL = {listd: 110}, inflight = {};
const FILES = {root: 'etc', path: ''}, ADSV = {filter: 'all', search: ''};
const calls = [], replies = {};
let writes = 0;
const cacheWrite = () => { writes++; }, errText = x => x.error;
const request = target => {
  calls.push(target);
  return new Promise((done, fail) => { replies[target] = {done, fail}; });
};
const LOADERS = {listd: () => request(current), files: () => request(FILES.path), qlog: () => request(ADSV.search)};
""" + loader + r"""
(async () => {
  const first = load('listd');
  current = 'l-beta';
  const second = load('listd');
  const again = load('listd', true);
  assert.deepEqual(calls, ['l-alpha', 'l-beta']);
  replies['l-beta'].done({name: 'beta'});
  await Promise.all([second, again]);
  replies['l-alpha'].done({name: 'alpha'});
  await first;
  assert.equal(resourceData('listd').name, 'beta');
  assert.equal((await load('listd')).name, 'beta');
  const betaTimestamp = S.loadedAt.listd;
  current = 'l-gamma';
  assert.equal(resourceData('listd'), null);
  const third = load('listd');
  replies['l-gamma'].fail(new Error('failed'));
  assert.equal(await third, null);
  assert.equal(await load('listd'), null, 'backoff must not return another list');
  assert.equal(resourceIssue('listd'), 'failed');
  assert.equal(S.loadedAt.listd, betaTimestamp);
  assert.deepEqual(calls, ['l-alpha', 'l-beta', 'l-gamma']);
  current = 'l-beta';
  assert.equal(resourceIssue('listd'), null, 'a previous list error must not follow the user');
  const background = load('listd', true);
  const beforeWrite = replies['l-beta'];
  const afterWrite = load('listd', true, true);
  assert.equal(calls.filter(target => target === 'l-beta').length, 3);
  replies['l-beta'].done({name: 'beta', revision: 2});
  await afterWrite;
  beforeWrite.done({name: 'beta', revision: 1});
  await background;
  assert.equal(resourceData('listd').revision, 2);
  const old = load('listd', true);
  const oldReply = replies['l-beta'];
  const replacement = load('listd', true, true);
  oldReply.fail(new Error('stale transport error'));
  await old;
  assert.equal(S.errors.listd, null);
  const sameReplacement = load('listd', true);
  assert.equal(calls.filter(target => target === 'l-beta').length, 5);
  replies['l-beta'].done({name: 'beta', revision: 3});
  await Promise.all([replacement, sameReplacement]);
  assert.equal(resourceData('listd').revision, 3);
  const lastGood = S.loadedAt.listd, lastWrites = writes;
  now += 1;
  const busy = load('listd', true);
  replies['l-beta'].done({ok: false, error: 'busy'});
  await busy;
  assert.equal(resourceData('listd').revision, 3, 'a failed API envelope must keep good data');
  assert.equal(S.errors.listd, 'busy');
  assert.equal(S.loadedAt.listd, lastGood);
  assert.equal(writes, lastWrites);
  const afterFailure = calls.length;
  await load('listd');
  assert.equal(calls.length, afterFailure, 'an immediate background retry must back off');
  now += 15000;
  const retry = load('listd');
  assert.equal(calls.length, afterFailure + 1, 'failure must not inherit the 110 s success TTL');
  replies['l-beta'].done({});
  await retry;
  assert.equal(resourceData('listd').revision, 3, 'an empty API object must preserve the last good data');
  now += 15000;
  const recovery = load('listd');
  replies['l-beta'].done({ok: true, name: 'beta', revision: 4});
  await recovery;
  assert.equal(S.errors.listd, null);
  assert.equal(S.loadedAt.listd, now);
  assert.equal(resourceData('listd').revision, 4);
  for (const [key, params, field] of [['files', FILES, 'path'], ['qlog', ADSV, 'search']]) {
    const callsBefore = calls.length;
    params[field] = 'first';
    const first = load(key);
    params[field] = 'second';
    const second = load(key);
    assert.deepEqual(calls.slice(callsBefore), ['first', 'second']);
    replies.second.done({ok: true, entries: ['second']});
    await second;
    replies.first.done({ok: true, entries: ['first']});
    await first;
    assert.deepEqual(resourceData(key).entries, ['second']);
  }
})();
"""
r = subprocess.run(["node", "-e", program], capture_output=True, text=True)
if r.returncode:
    fail(r.stderr[-1800:])

# Background cycles with identical markup never parse or patch the DOM.
patch = JS[JS.index("let rendered = null, renderedContent"):JS.index("/* ---------- Потянуть вниз")]
program = r"""
const assert = require('node:assert/strict');
let parsed = 0, replaced = 0, draft = '';
const field = {get value() { return draft; }, defaultValue: ''};
const old = [
  {querySelector: () => null, querySelectorAll: () => [field], isEqualNode: () => false, replaceWith: () => assert.fail('draft replaced')},
  {querySelector: () => null, querySelectorAll: () => [], isEqualNode: () => false, replaceWith: () => { replaced++; }}
];
const box = {children: old, querySelector: () => null, querySelectorAll: () => [], style: {}, offsetHeight: 100};
const $ = () => box;
const ddEnhance = () => {};
const FERR = null;
const requestAnimationFrame = () => {};
const document = {createElement: () => {
  parsed++;
  return {content: {children: [{querySelector: () => null}, {querySelector: () => null}], querySelector: () => null, querySelectorAll: () => []}};
}};
""" + patch + r"""
renderedContent = 'same';
for (let i = 0; i < 10; i++) patchContent('same', false, true);
assert.equal(parsed, 0);
draft = 'unsaved';
patchContent('different', false, true);
assert.equal(parsed, 1);
assert.equal(replaced, 1);
assert.equal(field.value, 'unsaved');
"""
r = subprocess.run(["node", "-e", program], capture_output=True, text=True)
if r.returncode:
    fail(r.stderr[-1800:])

print("CONSOLE_OVERVIEW_CARDS=PASS")
