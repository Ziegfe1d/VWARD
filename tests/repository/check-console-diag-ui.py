#!/usr/bin/env python3
"""Panel, 01.11: «Запустить проверку» shows progress and the result on the page (a failed run is
not «выполнена»), and «Управление» names the switched-off components, not a bare count."""
import re
import subprocess
from html.parser import HTMLParser
from pathlib import Path

js = (Path(__file__).resolve().parents[2] / "web/assets/vward-console.js").read_text()


def fail(m):
    raise SystemExit(f"CONSOLE_DIAG_UI=FAIL: {m}")


if "a === 'diag-run') diagRun()" not in js:
    fail("diag-run must call diagRun()")
if "load('diag', true).then(() => { render(); toast('Диагностика выполнена'); })" in js:
    fail("the old toast-only handler is back")
m = re.search(r"function diagRun\(\) \{.*?\n\}\n", js, re.S)
if not m or "S.errors.diag" not in m.group(0) or "busy: true" not in m.group(0) or "if (DIAG_RUN && DIAG_RUN.busy) return" not in m.group(0):
    fail("diagRun must show busy, ignore a second click and report S.errors.diag")
if "Проверка выполняется" not in js or "diagRunNote() +" not in js:
    fail("the page must say the check is running and show the result")
if "'выключено: ' + n :" in js or "off.join(', ')" not in js:
    fail("«Управление» must name the switched-off components")
# Smart DNS (01.11): a server that does not answer is said so; «Убрать свой сервер» tells what was cleared.
if "sd.alive === 'no'" not in js or "Smart DNS не отвечает" not in js:
    fail("the Panel must say that the Smart DNS server does not answer")
if "в Keenetic строк ' + (c.keenetic || 0)" not in js or "Убирать нечего" not in js:
    fail("«Убрать свой сервер» must report what was cleared, and say when there was nothing")
# 13 (owner 02.11): «DNS» screen - one status line of the chosen way with a dot; while a check runs
# only the button's icon turns (owner 16.11, no line; no toast), «Проверить» with the refresh icon and disabled meanwhile, Smart DNS segment
# off with its reason when the server does not answer; not installed components folded.
if "{ id: 'ai', title: 'DNS'," not in js or "const SHORT = { ai: 'DNS'," not in js:
    fail("«ИИ-сервисы»/«ИИ» must be «DNS»")
# Owner 13.11.2026: three actions, three icons - «Проверить» a pulse, «Перезапустить» refresh,
# «Обновить серверы» a download (one icon for all three on a tunnel's page).
if "[/^Проверить/, 'pulse']" not in js or "[/^Переустановить/, 'refresh']" not in js or "[/^Обновить серверы/, 'download']" not in js:
    fail("«Проверить», «Перезапустить» and «Обновить серверы» each with its own icon")
# Owner 16.11.2026: «IP-категории» off in «Компоненты» while its page still showed switches and «через VPN»
# - the page says the component is off, what is kept and what the mark means.
ipc = js[js.index("  'd-ipcats'() {"):]
ipc = ipc[:ipc.index("\n  },")]
if "compOn('policy-sync')" not in ipc or 'IP-категории выключены в «Компонентах»' not in ipc:
    fail("the IP categories page must say when the component is off")
# Owner 16.11.2026 «Источники»: v2fly is no hint of autopick (fix.39.2).
# check-route-sources.py renders the source statuses with «IP-категории» on and off.
src = js[js.index('const ROUTE_SOURCES = ['):]
src = src[:src.index('];')]
if 'Автоподбор его не берёт' not in src or src.count('ip: true') != 3 or 'при сбое напрямую сразу уходит' in src:
    fail("the sources page must say what each source is for, as the core of fix.39.2 uses them")
at = js.index('  const status = s => {', js.index('function aiPage()'))
status = js[at:js.index('\n  };', at)+5]
scope_helpers = js[js.index('const DOH_MODES = '):js.index('function dohScopeEditor(')]
at = js.index('function aiSlider(')
slider = js[at:js.index('\n}', at)+2]
# The owner's «Smart DNS» switch (08.11) the slider reads; S.ai has no smartdns_enabled here (on).
feature = re.search(r"^const sdFeatureOff = .*$", js, re.M).group()
slider = feature + "\n" + slider
# Rendering must meet the contract even when the reason is assembled rather
# than written as one source-code literal. No UI guard is bypassed here.
checks = '''
const assert=require('node:assert/strict');
const esc=String,tunLabel=String,prof=()=>({tunnel_interface:'tun'});
const cfgOk=()=>true, S={ai:{}}, SVC={busy:false};
const AICHK={},SVC_VERDICT={},aiPrev={}; const AIBUSY=null;
const AI_VIA=[['vpn','VPN'],['dns','Smart DNS'],['isp','Провайдер']];
const wayName={vpn:'VPN',dns:'Smart DNS',isp:'Провайдер'};
let sdDown=false,sdServerDown=false,sdReason='';
'''+scope_helpers+'\n'+status+'\n'+slider+'''
assert(status({id:'s',via:'vpn',selected:'vpn'}).includes('VPN · не проверен'));
// Owner 16.11.2026: while a check runs only the button's icon turns - no «проверяется…» line; the
// line keeps what it said before (the card does not jump), empty before the first check.
AICHK.s={busy:true};
let text=status({id:'s',via:'vpn',selected:'vpn'});
assert(!text.includes('проверяется') && !text.includes('spin') && text.includes('aria-busy'));
AICHK.s={busy:true,prev:{ok:true,results:[{via:'tun',verdict:'open'}]}};
text=status({id:'s',via:'vpn',selected:'vpn'});
assert(!text.includes('проверяется') && text.includes('VPN · ') && text.includes('dot ok'));
// No way chosen: plain words and what to do (owner 16.11.2026), never «Связь сервиса не задана».
text=status({id:'s',via:'vpn',selected:null,effective:'mixed',coverage:{routed:2,catalog:10},paths:[{title:'ChatGPT',route:'tun0'}]});
assert(text.includes('Через «ChatGPT» (tun0) идут 2 из 10 доменов сервиса. Выберите путь ниже') && !text.includes('Связь сервиса') && !text.includes('покрытие'));
delete AICHK.s; sdDown=true; sdServerDown=true;
for(const why of ['сервер не отвечает','сервер не настроен','ответ сервера не подтверждён']) {
  sdReason=why;
  text=status({id:'s',via:'dns',selected:'dns'});
  assert(text.includes('Smart DNS · '+why) && text.includes('dot crit'));
  text=aiSlider('s','vpn','service',false,true,why);
  const dns=text.match(/<button[^>]*data-ai-via="dns"[^>]*>/)[0];
  assert(dns.includes(' disabled') && dns.includes('title="'+why+'"'));
  assert(text.includes('Smart DNS: '+why));
  for(const way of ['vpn','isp'])
    assert(!text.match(new RegExp('<button[^>]*data-ai-via="'+way+'"[^>]*>'))[0].includes(' disabled'));
}
text=aiSlider('s','dns','service',false,true,'сервер не отвечает');
assert(!text.match(/<button[^>]*data-ai-via="dns"[^>]*>/)[0].includes(' disabled'));
'''
r = subprocess.run(['node', '-e', checks], capture_output=True, text=True)
if r.returncode:
    fail('card/slider render: ' + r.stderr[-700:])
# The complete status gets its own full-width row; the check button must not
# consume its width. Render the real card template, then inspect semantic DOM.
at=js.index('  const row = s =>',js.index('function aiPage()'))
card=js[at:js.index('  // Smart DNS first:',at)]
# Keep the real service-title and route-source helpers in the isolated renderer.
# The shared layout and routing inputs below are fixtures, not a second copy of the card.
card_helpers = js[js.index('const AI_SITES = {'):js.index('function aiPage()')]
esc_helper = re.search(r'^const esc = .*$', js, re.M).group()
prepared_note=re.search(r'^function routingOutcomeNote\(o\) \{.*?^\}\n',js,re.M|re.S).group()
markup=subprocess.check_output(['node','-e', '''
const assert=require('node:assert/strict');
const AICHK={},AIRES={},tuns=[],sdDown=false,sdReason='',S={},sd={};
const fmtInt=String,tunLabel=String;
const ico=(name, cls)=>'<span class="'+cls+'" data-icon="'+name+'"></span>';
const kv=rows=>'<dl>'+rows.map(([k,v])=>'<dt>'+esc(k)+'</dt><dd>'+esc(v)+'</dd>').join('')+'</dl>';
const status=()=>'<span class="stat">Длинный статус сервиса с подробной причиной</span>';
const btn=(a,i,t,c,x)=>'<button '+x+'>'+t+'</button>';
const busyBtn=()=>false,aiSlider=()=>'',aiReferenceChoice=()=>'',detail=()=>'';
'''+esc_helper+'\n'+card_helpers+prepared_note+card+'''
const svc={id:'canva.com',title:'Canva',domain:'canva.com',selected:'vpn',via:'vpn'};
const markup=row({...svc,paths:[{group:'AdaptiveAuto',route:'ISP'}]});
assert(markup.includes('href="https://www.canva.com/"') && markup.includes('rel="noopener noreferrer"'));
assert(markup.includes('data-icon="aiCanva"') && markup.includes('data-icon="external"'));
assert(markup.includes('<details class="ai-route-sources">') && markup.includes('data-icon="chevron"'));
assert(markup.includes('Автоподбор доменов') && markup.includes('Провайдер'));
const noPaths=row({...svc,id:'other',title:'<Сервис>',url:'https://other.example/',paths:[null,{}]});
assert(noPaths.includes('<b>&lt;Сервис&gt;</b>') && !noPaths.includes('href='));
assert(!noPaths.includes('ai-route-sources'));
console.log(markup);
'''],text=True)
class Card(HTMLParser):
    def __init__(self):super().__init__();self.stack=[];self.parents={}
    def handle_starttag(self,tag,attrs):
        a=dict(attrs)
        if a.get('class')=='ai-status':self.parents['status']=list(self.stack)
        if tag=='button':self.parents['button']=list(self.stack)
        if tag not in ('input','br','img','hr'):self.stack.append((tag,a.get('class','')))
    def handle_endtag(self,tag):
        if self.stack and self.stack[-1][0]==tag:self.stack.pop()
p=Card();p.feed(markup)
if p.parents.get('status',[])[-1:]!=[('div','ai-head')] or p.parents.get('button')!=p.parents.get('status'):
    fail('the service status needs its own header row, outside the title/button width')
if "Не установлены (' + missing.length + ')" not in js:
    fail("«Компоненты»: not installed folded into «Не установлены (N)»")
# 14: «Управление» everywhere; AmneziaWG «Установить»; a not installed package shows no update rows.
if "if (id === 'awg' && S.awg && !S.awg.installed) return [b('install', 'primary')];" not in js:
    fail("AmneziaWG not installed: «Установить» in «Управление»")
cc = js[js.index("function compCard("):js.index("const TUN_TYPE =")]
if "f.installed ? [['Автопроверка обновлений'" not in cc or "mgmtNote(" not in cc or "(f.installed ? loadError(['status']) : '')" not in cc:
    fail("a not installed package: state, source, use and «Управление» only, no data warning")
# Feature readiness is independent of the router's live health. One renderer,
# no redundant “soon” chips, and no active send action for deferred telemetry.
mark = re.search(r"^function maturityTag\(state\) \{.*?^\}\n", js, re.M | re.S)
if not mark:
    fail("shared feature maturity label missing")
if "opts.beta" in js or "beta: true" in js or 'class="tag soon"' in js:
    fail("legacy divergent maturity labels remain")
start = js.index('const SOON = {')
planned = js[start:js.index('// Observation mode', start)]
report = re.search(r"^function localReportPanel\(\) \{.*?^\}\n", js, re.M | re.S).group()
if "maturityTag('preview')" not in js[js.index('function portableBackups('):js.index('async function portableLoadLists(')]:
    fail("read-only import preview must be labeled")
r = subprocess.run(['node', '-e', "const assert=require('node:assert/strict'); const esc=String; " + mark.group() + planned + report + """
const panel=(title,body,opt={})=>`<section><h2>${title}</h2>${maturityTag(opt.maturity)}${body}</section>`;
const btn=(a,b,c)=>`<button>${c}</button>`;
const LOCAL_REPORT_BUSY=false;
for (const [k,v] of [['beta','Бета'],['development','В разработке'],['preview','Предпросмотр']]) {
  const h=maturityTag(k); assert(h.includes('class="tag ') && h.includes('>'+v+'</span>'));
}
for(const k of ['ready','unknown','__proto__',undefined]) assert.equal(maturityTag(k),'');
for(const key of ['system','vless']) { const h=soonPanel(key); assert(h && (h.match(/В разработке/g)||[]).length===1 && !h.includes('>скоро<')); }
assert.equal(soonPanel('unused'),'');
const h=localReportPanel(); assert(h.includes('Сохранить диагностику') && h.includes('Отправка диагностики') && h.includes('Сервер приёма отчётов пока не подключён'));
assert.equal((h.match(/В разработке/g)||[]).length,1); assert.equal((h.match(/ disabled/g)||[]).length,3);
"""],capture_output=True,text=True)
if r.returncode:
    fail('feature maturity render: ' + r.stderr[-1000:])
print("CONSOLE_DIAG_UI=PASS")
