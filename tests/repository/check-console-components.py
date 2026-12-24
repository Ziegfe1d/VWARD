#!/usr/bin/env python3
"""«Компоненты» (owner 2026-11-01; fix.38: the groups from the parts' registry): one state model.

Installed / selected / enabled / running / works / known are separate facts; the user sees
Работает, Установлен, Выкл (owner 13.11.2026: «Выкл · Песочница · Вкл»), Не используется, Не установлен, Не работает, Нет связи or
Нет данных. Green only when the work is confirmed; never green from a process alone, from
unknown data, from the browser's copy or after the router stopped answering. New Entware
components (dnsmasq, sing-box) are never selected by themselves."""

import json
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_COMPONENTS=FAIL: {message}")


page = JS[JS.index("  utils() {"):JS.index("  'd-dnsmasq'()")]
# fix.38 (owner 12.11.2026, stages 1-4): the groups, names and descriptions come from the parts'
# registry the router sends; the page draws every registry group that has parts.
REG = json.loads((ROOT / "config/settings/settings-registry.json").read_text(encoding="utf-8"))
parts = {p["id"]: p for p in REG["parts"]}
# Owner 13.11.2026: the agents one line here (their page has them all), VWARD's base one line (details on
# «Система»), each part in the group of its work.
for need in ("const groups = (P.groups || []).map(g => {", "panel('Агенты', kv([['Все агенты'].concat(agentsRow().slice(1))])) + groups",
             "if (g === 'Платформа') {", "kv([['Основа VWARD', bad ? bad[1] : 'Работает', bad ? bad[0] : 'ok', 'system', '',"):
    if need not in page:
        fail(f"the page is not drawn from the registry: {need!r}")
for group in ("DNS и реклама", "VPN", "Обслуживание"):
    if group not in REG["parts_groups"]:
        fail(f"group {group!r} missing in the registry")
for pid, title in (("agh", "AdGuard Home"), ("dnsmasq", "dnsmasq"), ("vless", "Xray (VLESS)"), ("awg", "AmneziaWG"),
                   ("singbox", "sing-box"), ("sentinel", "Контроль состояния"), ("dnscap", "Захват DNS-запросов")):
    if parts.get(pid, {}).get("title") != title or not parts[pid].get("desc"):
        fail(f"{pid} - «{title}» with a description missing in the registry")
for word in ("Основной", "Альтернативный", "Отключён"):
    if word in page:
        fail(f"no «{word}» on «Компоненты»")
# Every program opens its card.
pp = JS[JS.index("const PART_PAGE = {"):JS.index("};", JS.index("const PART_PAGE = {"))]
for slug in ("'d-agh'", "'d-dnsmasq'", "'d-doh'", "'d-vless'", "'d-awg'", "'d-singbox'", "'d-stability'", "'d-dnscap'"):
    if slug not in pp:
        fail(f"no card link {slug}")
# sing-box serves no tunnel until the owner moves one: never selected here.
if "pkgFacts('sing-box-go'), { selected: false }" not in JS:
    fail("sing-box must not be selected by itself")
if not shutil.which("node"):
    print("CONSOLE_COMPONENTS=PASS (node not found: model not run)")
    sys.exit(0)


def grab(start, end="\n}\n"):
    i = JS.index(start)
    return JS[i:JS.index(end, i) + len(end)]


def stmt(start):
    i = JS.index(start)
    return JS[i:JS.index(";\n", i) + 2]


code = "".join([grab("const CS = {", ";\n"), grab("function compStatus(f) {"), stmt("const sentinelFacts = "),
                stmt("const dnscapFacts = "), stmt("const dohFacts = "), grab("const dnsMode = ", "\nconst pkgFacts").split("\nconst pkgFacts", 1)[0] + "\n",
                grab("const pkgFacts = ", "\n};\n"), grab("function legacyAdsPresent()"), grab("function aghState()"), grab("function aghVerdict()"),
                stmt("const PART_PAGE = "), stmt("const partPage = "),
                "const RENDER = {"+page.split("\n  },", 1)[0]+"\n  }\n};\n"])
# Keep the real renderer and group composition; substitute only leaf layout helpers.
harness = """
let STATUS = {}; const S = { status: {}, cached: {}, errors: {} }; const st = () => STATUS;
const loadError = () => '', panel = (h,body) => '<'+h+'>'+body+'</'+h+'>', empty = x => x, ico = () => '',
      kv = value => JSON.stringify(value), partPill = () => ['', 'state'], agentsRow = () => ['name','state'],
      partRow = p => 'row:'+p.id+':'+partPage(p), comp = () => null, aghDown = () => false;
""" + code + """
const registry = """ + json.dumps(REG, ensure_ascii=False) + """;

const out = {}, cs = f => compStatus(f).join('|');
// The model on its own: every state, unknown first.
out.model = {
  unknown: cs({ known: false, installed: true, selected: true, running: true, works: true }),
  missing: cs(null),
  none: cs({ known: true, installed: false }),
  off: cs({ known: true, installed: true, enabled: false, selected: true, running: true, works: true }),
  installed: cs({ known: true, installed: true, selected: false, running: false }),
  unused: cs({ known: true, installed: true, selected: false, running: true }),
  works: cs({ known: true, installed: true, selected: true, running: true, works: true }),
  bad: cs({ known: true, installed: true, selected: true, running: false, works: false }),
  nolink: cs({ known: true, installed: true, selected: true, running: true, works: false, vpn: true }),
  nodata: cs({ known: true, installed: true, selected: true, running: true, works: null })
};
// Контроль состояния: a process without a fresh check is not green; a stale one is red.
const k = true;
out.sentinel = [cs(sentinelFacts({ installed: true, running: true, fresh: true }, k)), cs(sentinelFacts({ installed: true, running: true, fresh: false }, k)),
  cs(sentinelFacts({ installed: true, running: true }, k)), cs(sentinelFacts({ installed: true, running: false, fresh: true }, k)),
  cs(sentinelFacts({}, k)), cs(sentinelFacts({ installed: true, running: true, fresh: true }, false))];
// Захват DNS-запросов: running but nothing captured for 15 minutes is «Нет данных», not green.
out.dnscap = [cs(dnscapFacts({ installed: true, running: true, fresh: true }, k)), cs(dnscapFacts({ installed: true, running: true, fresh: null }, k)),
  cs(dnscapFacts({ installed: true, running: false }, k)), cs(dnscapFacts({ installed: false }, k))];
out.doh = [cs(dohFacts({ installed: true, running: true }, k)), cs(dohFacts({ installed: true, running: false }, k))];
// Entware packages from the router's component report (TSV through the API).
const fixtureComponent = (id, state) => ({ id, source: 'entware', state, version: state === 'not-installed' ? '-' : '1.0', label: '' });
const pkg = (states, mode, who, sel) => {
  STATUS = { services: { components: states.concat(mode ? [{ id: 'dns-mode', state: mode }] : []) } };
  const f = Object.assign(pkgFacts(who), { selected: sel(dnsMode()) });
  if (f.selected) f.works = f.running ? null : false;
  return cs(f);
};
const dm = m => m === 'dnsmasq';
out.dnsmasq = {
  absent: pkg([fixtureComponent('dnsmasq-full', 'not-installed')], 'agh', 'dnsmasq-full', dm),
  fresh: pkg([fixtureComponent('dnsmasq-full', 'installed-off')], 'agh', 'dnsmasq-full', dm),
  noMode: pkg([fixtureComponent('dnsmasq-full', 'installed-off')], '', 'dnsmasq-full', dm),
  runningAside: pkg([fixtureComponent('dnsmasq-full', 'running-unverified')], 'agh', 'dnsmasq-full', dm),
  selectedDown: pkg([fixtureComponent('dnsmasq-full', 'installed-off')], 'dnsmasq', 'dnsmasq-full', dm),
  selectedUp: pkg([fixtureComponent('dnsmasq-full', 'running-unverified')], 'dnsmasq', 'dnsmasq-full', dm),
  unknown: pkg([fixtureComponent('dnsmasq-full', 'unknown')], 'agh', 'dnsmasq-full', dm),
  noReport: pkg([], 'agh', 'dnsmasq-full', dm)
};
out.singbox = [pkg([fixtureComponent('sing-box-go', 'installed-off')], 'agh', 'sing-box-go', () => false),
  pkg([fixtureComponent('sing-box-go', 'running-unverified')], 'agh', 'sing-box-go', () => false)];
// The browser's copy, the router not answering yet / any more: no verdict.
S.cached = { status: Date.now() };
out.cached = pkg([fixtureComponent('dnsmasq-full', 'running-unverified')], 'dnsmasq', 'dnsmasq-full', dm);
S.cached = {}; S.status = null;
out.lost = pkg([fixtureComponent('dnsmasq-full', 'running-unverified')], 'dnsmasq', 'dnsmasq-full', dm);
S.status = {}; out.defaultMode = (STATUS = {}, dnsMode());
const renderSnapshot = (installed, stale, mode) => {
  STATUS = S.status = {services:{adguard:installed, adguard_installed:installed,
      components:mode ? [{id:'dns-mode',state:mode}] : []},
      parts:{groups:registry.parts_groups, list:registry.parts.map(p=>p.id === 'agh' ? {...p,installed} : p)}};
  S.cached.status = stale ? Date.now() : false;
  const html = RENDER.utils();
  return {legacy:html.includes('row:agh:d-agh'), ordinary:html.includes('row:dnsmasq:d-dnsmasq') && html.includes('row:awg:d-awg') &&
    html.includes('Основа VWARD')};
};
out.components = [renderSnapshot(false, false, 'native'), renderSnapshot(true, true, 'agh'), renderSnapshot(true, false, 'agh')];
S.ads={agh_connected:true}; S.agh={ok:true,protection:true};
renderSnapshot(true, false, ''); const noMode = aghState().slice(0,2).join('|');
renderSnapshot(true, false, 'agh'); const activeLegacy = aghState().slice(0,2).join('|');
renderSnapshot(true, true, 'agh'); const cachedLegacy = aghState().slice(0,2).join('|');
out.aghMode = [noMode, activeLegacy, cachedLegacy];
console.log(JSON.stringify(out));
"""
r = subprocess.run(["node", "-e", harness], capture_output=True, text=True, timeout=30)
if r.returncode:
    fail(r.stderr.strip()[-600:])
got = json.loads(r.stdout)
want = {
    "model": {"unknown": "|Нет данных", "missing": "|Нет данных", "none": "off|Не установлен", "off": "off|Выкл",
              "installed": "off|Установлен", "unused": "off|Не используется", "works": "ok|Работает", "bad": "crit|Не работает",
              "nolink": "crit|Нет связи", "nodata": "|Нет данных"},
    "sentinel": ["ok|Работает", "crit|Не работает", "|Нет данных", "crit|Не работает", "off|Не установлен", "|Нет данных"],
    "dnscap": ["ok|Работает", "|Нет данных", "crit|Не работает", "off|Не установлен"],
    "doh": ["|Нет данных", "off|Установлен"],
    "dnsmasq": {"absent": "off|Не установлен", "fresh": "off|Установлен", "noMode": "off|Установлен",
                "runningAside": "off|Не используется", "selectedDown": "crit|Не работает", "selectedUp": "|Нет данных",
                "unknown": "|Нет данных", "noReport": "|Нет данных"},
    "singbox": ["off|Установлен", "off|Не используется"],
    "cached": "|Нет данных", "lost": "|Нет данных", "defaultMode": "unknown",
    "components": [{"legacy": False, "ordinary": True}, {"legacy": False, "ordinary": True}, {"legacy": True, "ordinary": True}],
    "aghMode": ["|Нет данных", "ok|Работает", "|Нет данных"],
}
for key, value in want.items():
    if got.get(key) != value:
        fail(f"{key}: {json.dumps(got.get(key), ensure_ascii=False)} != {json.dumps(value, ensure_ascii=False)}")
# Nothing on the page is green unless compStatus said so: no literal 'ok' pill for the rows.
if "'Работает', 'ok'" in page:
    fail("a literal «Работает» on «Компоненты»")
_parts = {p["id"]: p for p in REG["parts"]}
for _id, _g in (("services-refresh", "Маршрутизация"), ("dnscap", "Маршрутизация"), ("ext-update", "Обновления")):
    if _parts[_id]["group"] != _g:
        fail(f"RED: {_id} belongs to «{_g}», not «{_parts[_id]['group']}»")
print("CONSOLE_COMPONENTS=PASS")

# Exercise the stock module confirmation renderer and request dispatch (actual
# extracted functions, not a reconstruction of their decisions).
parts = "".join([JS[JS.index("function compModTunnels("):].splitlines()[0]+"\n", grab("function moduleAlternatives("),
                 grab("function compPanel("), grab("async function compRun(")])
module_harness=r"""
let S = {status: {}, awg: {installed:true,tunnels:[{name:'OpkgTun0'},{name:'OpkgTun1'}]}};
const st=()=>S.status, prof=()=>({tunnel_interface:'OpkgTun0'}), isTrue=v=>v===true,
      tunOff=t=>t.state==='down', compPreview=()=>'', compBusy=()=>null, compButtons=()=>['button'],
      compName=x=>x, tunLabel=x=>x, resultBox=()=>'', esc=x=>String(x), panel=(h,b)=>b,
      sel=(k,l,options,v)=>JSON.stringify({k,l,options,v});
const COMP_ACT={disable:'Отключить'}, COMP_DONE={disable:'отключён'};
let COMP_JOB=null, actionResult=null, confirm=null, posts=[], warns=[];
const document={querySelector:()=>null}, render=()=>{}, toast=(...x)=>warns.push(x),
      load=async()=>{}, bgJob=async(f)=>{posts.push(f);return {ok:true,done:true}};
function yesDisabled(html) {return /data-act="comp-yes" disabled/.test(html)}
""" + parts + r"""
function ck(ok,msg) {if(!ok) throw Error(msg)}
(async()=>{
  let defaultRows=[{name:'OpkgTun0',connected:true},{name:'OpkgTun1',connected:true},
             {name:'WG2',connected:true},{name:'WG3',connected:true,state:'down'},{name:'WG4',connected:false}];
  S.status.wg={interfaces:defaultRows};
  confirm={id:'comp',act:'disable',comp:'awg'};
  let html=compPanel('awg');
  ck(yesDisabled(html)&&html.includes('Выберите туннель')&&html.includes('WG2')&&!html.includes('WG3')&&!html.includes('direct'),'selection default');
  await compRun(confirm); ck(posts.length===0,'missing selection sent');
  confirm.to='direct'; await compRun(confirm); ck(posts.length===0,'WAN token sent');
  confirm.to='OpkgTun1'; await compRun(confirm); ck(posts.length===0,'same-module token sent');
  confirm.to='WG2'; S.status.wg.interfaces_cached=true; await compRun(confirm); ck(posts.length===0&&yesDisabled(compPanel('awg')),'stale selection sent');
  S.status.wg={interfaces:[]}; await compRun(confirm); ck(posts.length===0&&yesDisabled(compPanel('awg')),'no alternative sent');
  S.status.wg={interfaces:defaultRows}; ck(!yesDisabled(compPanel('awg')),'explicit selection disabled');
  await compRun(confirm); ck(posts.length===1 && posts[0].tunnel==='WG2','explicit VPN choice not sent');
})().catch(err=>{console.error(err.message);process.exit(1)});
"""
res=subprocess.run(["node","-e",module_harness],capture_output=True,text=True,timeout=10)
if res.returncode:
    fail("module confirmation: "+res.stderr)
print("CONSOLE_MODULE_EXPLICIT_VPN=PASS")
