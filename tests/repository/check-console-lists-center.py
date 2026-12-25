#!/usr/bin/env python3
"""r-lists (owner 2026-11-01): «Доменные списки» - a way for all and for each list VWARD manages,
0 lists as a normal state; Keenetic's own, service and unknown lists are never offered for mass actions.
Owner 2026-11-02: ONE list of all lists, every row opens its list (a managed list was a row without a
link - Supercell could not be opened), «Авто | VPN | DNS | Провайдер», «Разные» when the ways differ,
«под управлением VWARD» as a small mark, no check boxes or «Удалить выбранные» on this page."""

import json
import shutil
import subprocess
import sys
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()
API = (ROOT / "web/cgi-bin/api.cgi").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_LISTS_CENTER=FAIL: {message}")


page = JS[JS.index("  lists() {"):JS.index("  'd-wanrec'()")]
# fix.38 (owner 12.11.2026, mock-up v3): the way in words under each list, one search over the
# domains of every list, the path switch on a list's own page; «Все списки VWARD» stays.
for need in ("Доменных списков пока нет", "form:'list-create'", "ctrlRow('Все списки VWARD'",
             "' · маршрут: '", "' · список VWARD'", "' · не под управлением VWARD'",
             "data-list-filter placeholder=\"Найти домен\"", "data-find=", "ordered.map(row)"):
    if need not in page:
        fail(f"lists page: {need} missing")
for gone in ("'Удалить выбранные'", "data-list-pick", "'Другие списки'", "panel('Списки VWARD'"):
    if gone in page:
        fail(f"RED: lists page still has {gone} (owner 02.11)")
if "const LIST_MODES = [['auto', 'Авто'], ['vpn', 'VPN'], ['dns', 'DNS'], ['bypass', 'Провайдер']];" not in JS:
    fail("the ways are «Авто | VPN | DNS | Провайдер» everywhere")
# fix.38.1 (owner 12.11.2026): one slider on every list's page; a list made outside VWARD is taken under
# management first (the owner confirms), then gets the way; VWARD's own list opens its own page.
for need in ("let rows = ctrlRow('Маршрут', choiceSlider('list-mode:' + l.name, listModes(l), mode,",
             "if (l && !l.managed && !l.dns_mode) { confirm = { id: 'list-adopt', name: g, then: v }; render(); } else listModeSet(g, v); }",
             "if (x && x.ok && c.then) return listModeSet(c.name, c.then);",
             "if (listOwn(l)) return ownListPage(l);", "data-go=\"l-' + esc(l.name) + '\""):
    if need not in JS:
        fail(f"list page: {need!r} is missing")
# fix.38.1 (owner 12.11.2026): empty lists are named and deleted on one confirmation, read again first;
# VWARD's own list, AdaptiveAuto and a service's list are never offered.
for need in ("const listEmpty = items => items.filter(l => !l.count && !listOwn(l) && l.name !== 'AdaptiveAuto' && !svcOf(l.name));",
             "listDupPanel(items) + listEmptyPanel(items)", "'list-empty-del': () => listEmptyDelete(),",
             "await load('lists', true);\n  const names = listEmpty("):
    if need not in JS:
        fail(f"empty lists: {need!r} is missing")
# fix.38.1 (owner 12.11.2026): technical words, no «Куда идёт», «сюда VWARD…», «выбирает сам».
for gone in ("data-list-watch=", "data-list-bypass=", "go('d-mydomains')", "'Взять под управление'", "ctrlRow('Куда идёт'",
             "сюда VWARD добавляет", "VWARD этот список не меняет", "'VWARD выбирает сам"):
    if gone in JS:
        fail(f"list page: {gone!r} is back")
# The mass switch skips service lists and lists already on the chosen way.
if "l.managed && !svcOf(l.name)" not in JS or "listMode(l) !== v" not in JS:
    fail("«Все списки» must only touch managed non-service lists that differ")
# Exact manual-domain transfer is only offered for two unbound list cards;
# confirmation goes through the stock config CGI with its own token.
for need in ("data-form=\"list-move\"", "viaIs(x,'none')", "confirm:'LIST_MOVE'", "target:c.name+':'+c.what", "'Перенос домена'"):
    if need not in JS:
        fail("detached move UI: " + need)
if 'REQUIRED=LIST_MOVE' not in API:
    fail("detached move confirmation")
# Taking a list under management is explicit and confirmed; the API asks for the token.
if "'list-adopt': c => cfgSet({ op: 'list-adopt', target: c.name, value: '1', confirm: 'LIST_ADOPT' }" not in JS:
    fail("list-adopt confirmation")
if "{op:'list',action:'create',target:v}" not in JS or 'case "$ACT" in create)' not in API:
    fail("create form must dispatch explicit list creation without a delete token")
if 'list-adopt) set -- "$OP" "$TARGET" "$VALUE"; [ "$VALUE" != 1 ] || REQUIRED=LIST_ADOPT ;;' not in API:
    fail("API: list-adopt needs LIST_ADOPT")
if "managed: (($managed | index([$n]) != null) and ($unmanaged | index([$n]) == null))" not in API:
    fail("API: managed flag")
if not shutil.which("node"):
    print("CONSOLE_LISTS_CENTER=PASS (node not found: texts not run)")
    sys.exit(0)

# Execute the actual panel JS, replacing only boot (no network) and supplying
# a minimal browser event-registration shim. Exercise both real route renderers
# and handlers, not a second implementation of dohManagedList/listRoute.
boot = "bootPanel();\n})();"
assert JS.count(boot) == 1
browser_shim = """
global.document={documentElement:{removeAttribute(){},setAttribute(){}},addEventListener(){},getElementById(){return {addEventListener(){},setAttribute(){},removeAttribute(){},style:{},classList:{add(){},remove(){},toggle(){}}}}};
global.window={addEventListener(){},matchMedia(){return {matches:false,addEventListener(){},addListener(){}}}};
global.localStorage={getItem(){return null},setItem(){},removeItem(){}};
global.location={pathname:'/',hash:'',search:''};
"""
proof = r"""
(async()=>{
const assert=(x,m)=>{if(!x)throw Error(m)};
const lists=[
 {name:'Own',managed:true,via:'vpn',domains:['chat.example'],count:1},
 {name:'VPNList',managed:true,via:'vpn',domains:['vpn.example'],count:1},
 {name:'ISPList',managed:true,via:'bypass',domains:['isp.example'],count:1},
 {name:'Detached',managed:false,via:'none',domains:['manual.example'],count:1},
 {name:'Observed',managed:true,via:'vpn',domains:['chat.example'],count:1},
 {name:'Partial',managed:true,via:'bypass',domains:['chat.example'],count:2},
 {name:'Mixed',managed:true,via:'bypass',domains:['chat.example','manual.example'],count:2},
 {name:'Ambiguous',managed:true,via:'vpn',domains:['shared.example'],count:1},
 {name:'Peer',managed:false,via:'none',domains:[],count:0}
];
S.config={ok:true,writable:true,route:{group:'Own',domains:['chat.example'],router_available:true}};
S.lists={lists,smartdns_state:'ready',doh_used:0,doh_limit:8};
S.status={wg:{interfaces:[{name:'Wireguard1'}]}};
S.dohScope={ok:true,scope:'product_intent_only',active:false,client_path_verified:false,fallback_applied:false,token:'a'.repeat(64),
services:['chat','other'],bindings:{chat:{mode:'vpn'},other:{mode:'vpn'}},
domains:{chat:['chat.example','shared.example'],other:['shared.example']},
dns_observation:{observed:true,scope:'existing_bound_front_dns_only',scope_exit:'vpn',native_route_changed:false,ttl_seconds:60,states:{chat:'doh',other:'doh'}}};
S.loadedAt.dohScope=Date.now();
function row(html,name){const hit=html.match(new RegExp('<li[^>]*data-go="l-'+name+'"[^>]*>.*?</li>'));assert(hit,'row '+name);return hit[0]}
const html=RENDER.lists();
for(const [name,route] of [['VPNList','VPN'],['ISPList','провайдер'],['Detached','не задан'],['Observed','DNS'],['Own','DNS'],['Partial','провайдер'],['Mixed','провайдер'],['Ambiguous','VPN']])
 assert(row(html,name).includes('маршрут: '+route),'route '+name+' '+row(html,name));
function open(name){
 current='l-'+name;
 const l=lists.find(x=>x.name===name);
 S.listd={name,include:l.domains,exclude:[]};
 resourceTargets.listd=resourceRequestKey('listd');
 return listPage(name);
}
const observed=open('Observed');
const sliders=observed.match(/<button[^>]*data-seg="list-mode:Observed"[^>]*>/g)||[];
assert(sliders.length===4 && sliders.every(x=>x.includes(' disabled')) && sliders.some(x=>x.includes('data-v="dns"')&&x.includes('aria-checked="true"')),'DNS selector not locked');
assert((observed.match(/<button[^>]*data-list-dom="remove"[^>]*>/g)||[]).every(x=>x.includes(' disabled')) && observed.includes('Настраивается в DNS'),'observed manual edits not locked');
assert((observed.match(/<button[^>]*data-confirm="list-(?:clear|del)"[^>]*>/g)||[]).length===2 && (observed.match(/<button[^>]*data-confirm="list-(?:clear|del)"[^>]*>/g)||[]).every(x=>x.includes(' disabled')),'observed destructive actions not locked');
const own=open('Own');
assert(own.includes('data-v="dns" aria-checked="true" disabled')&&!own.includes('data-my-rm')&&!own.includes('data-form="cfg-add"'),'own DNS route/card disagrees');
const detached=open('Detached');
assert(detached.includes('data-form="list-add"') && detached.match(/<button[^>]*data-list-dom="remove"[^>]*>/) && !detached.match(/<button[^>]*data-list-dom="remove"[^>]* disabled/),'manual list lost edit controls');
let bulk=[],writes=0;
render=()=>{};
listBulk=(_fields,names)=>{bulk=names};
bgJob=async()=>{writes++;return {done:true,x:{ok:true}}};
segPick('list-mode-all','vpn');
assert(bulk.includes('ISPList')&&bulk.includes('Mixed')&&!bulk.includes('Observed')&&!bulk.includes('Own')&&!bulk.includes('Detached'),'bulk dispatch includes locked/foreign route '+bulk);
const refused=await listModeWrite('Observed','bypass');
assert(!refused.ok&&!writes,'direct DNS write bypass');
segPick('list-mode:Observed','bypass');
assert(!confirm&&!writes,'DNS adoption bypass');
segPick('list-mode:Detached','vpn');
assert(confirm&&confirm.id==='list-adopt'&&confirm.name==='Detached'&&!writes,'manual list adoption confirmation missing');
confirm=null;
S.loadedAt.dohScope=Date.now()-61000;
const stale=RENDER.lists();
assert(row(stale,'Observed').includes('маршрут: VPN'),'stale observation falsely active');
assert(open('Observed').match(/<button[^>]*data-seg="list-mode:Observed"[^>]*data-v="vpn"[^>]*aria-checked="true">/),'stale selector locked');
console.log('LIST_ROUTE_REAL_RENDER=PASS');
})().catch(e=>{console.error(e);process.exitCode=1});
"""
render = subprocess.run(["node", "-"], input=browser_shim+JS.replace(boot, proof+"\n})();"), text=True,capture_output=True,timeout=30)
if render.returncode or "LIST_ROUTE_REAL_RENDER=PASS" not in render.stdout:
    fail("actual list rendering/dispatch: "+render.stderr[-900:])
print(render.stdout.strip())

# Render the actual Russian transfer panel function, not a parallel mock-up.
move_start=JS.index("function detachedMovePanel(")
move_end=JS.index("function listPage(", move_start)
move_code=JS[move_start:move_end]
move_harness="""
const viaIs=(x,v)=>x.via===v,listOwn=x=>!!x.own,svcOf=x=>x.startsWith('Service'),dohManagedList=x=>!!x.dnsObserved,
 panel=(t,b)=>'<section><h2>'+t+'</h2>'+b+'</section>',confirmBox=(id,t,y)=>confirm&&confirm.id===id?'<aside>'+t+' '+y+'</aside>':'',
 formLabel=x=>x,ico=x=>'',sel=(a,l,o,v)=>'<select '+a+'>'+o.map(x=>'<option>'+x[0]+'</option>').join('')+'</select>';
let confirm=null;const src={name:'Source',via:'none'},dst={name:'Destination',via:'none'},
 S={lists:{lists:[src,dst,{name:'Routed',via:'vpn'},{name:'Managed',via:'none',managed:true},{name:'Observed',via:'none',dnsObserved:true}]}};
"""+move_code+"""
const yes=detachedMovePanel(src,['one.example.org'],true);
const no=detachedMovePanel({name:'Routed',via:'vpn'},['one.example.org'],true);
confirm={id:'list-move',domain:'one.example.org',what:'Destination'};
const ok=detachedMovePanel(src,['one.example.org'],true);
if(!yes.includes('Перенос домена')||!yes.includes('Destination')||!yes.includes('one.example.org')||yes.includes('Routed')||yes.includes('Managed')||yes.includes('Observed')||no!==''||!ok.includes('Маршруты не изменятся'))process.exit(1);
"""
move_result=subprocess.run(["node","-e",move_harness],capture_output=True,text=True,timeout=30)
if move_result.returncode:
    fail("detached transfer panel rendering: "+move_result.stderr[-300:])


def stmt(start, end=";\n"):
    i = JS.index(start)
    return JS[i:JS.index(end, i) + len(end)]


code = stmt("function listDnsWhy(l) {", "\n}\n") + stmt("function listModes(l) {", "\n") + stmt("const LIST_MODES = ") + stmt("const listMode = ") + stmt("function listDelText(ls) {", "\n}\n")
harness = """
const S={lists:{}},num=x=>Number(x),LISTBULK={busy:''};
const viaIs = (l, v) => l.via === v; const fmtInt = n => String(n);
const plural = (n, a, b, c) => { n = Math.abs(n) % 100; const m = n % 10; return n > 10 && n < 20 ? c : m > 1 && m < 5 ? b : m === 1 ? a : c; };
""" + code + """
const L = (name, via, watch, count, description) => ({ name, via, watch, count, description });
const blocked=listModes({domains:['example.com'],count:1}).find(x=>x[0]==='dns')[2];
S.lists={smartdns_state:'ready',doh_used:2,doh_limit:8};
const available=!listModes({domains:['example.com'],count:1}).find(x=>x[0]==='dns')[2];
S.lists.doh_used=8;
const full=listModes({domains:['example.com'],count:1}).find(x=>x[0]==='dns')[2];
console.log(JSON.stringify({
  dns: [blocked,available,full,listMode({dns_mode:true,via:'bypass'})],
  modes: [listMode(L('a', 'vpn', true)), listMode(L('b', 'vpn', false)), listMode(L('c', 'bypass', false)), listMode(L('d', 'none', false))],
  one: listDelText([L('domain-list5', 'vpn', false, 3, 'Игры')]),
  two: listDelText([L('x', 'bypass', false, 1, ''), L('y', 'vpn', true, 21, 'Видео')])
}));
"""
r = subprocess.run(["node", "-e", harness], capture_output=True, text=True, timeout=30)
if r.returncode:
    fail(r.stderr.strip()[-500:])
got = json.loads(r.stdout)
if got["dns"] != [True, True, True, "dns"]:
    fail(f"DNS readiness/slot guard: {got['dns']}")
if got["modes"] != ["auto", "vpn", "bypass", ""]:
    fail(f"modes: {got['modes']}")
if got["one"] != ("Удалить 1 список (Игры)? 3 домена перестанут подбираться; 1 список сейчас идёт через VPN и пойдёт напрямую. "
                  "Перед удалением каждого списка сохраняется копия настроек VWARD; вернуть список одной кнопкой нельзя."):
    fail(f"preview of one: {got['one']}")
if not got["two"].startswith("Удалить 2 списка (x, Видео)? 22 домена"):
    fail(f"preview of two: {got['two']}")
print("CONSOLE_LISTS_CENTER=PASS")
