#!/usr/bin/env python3
"""The panel must never mistake an old legacy DNS state file for active filtering."""
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()

def function(name):
    start = JS.index("function " + name + "(")
    return JS[start:JS.index("\n}\n", start) + 3]

def declaration(name):
    start = JS.index("const " + name + " =")
    return JS[start:JS.index(";\n", start) + 2]

source = "\n".join([declaration("CHAIN_WHY"), function("chainNotice"), function("cardData")])
if "function legacyAdsDNS(" in JS:
    source += "\n" + function("legacyAdsDNS")
program = """
const assert = require('node:assert/strict')
const S = {cached:{}, errors:{}, adsstats:{ok:true, blocked:99}};
let STATUS = {};
const st = () => (STATUS || {}), plat = () => ({}), visibleLists = () => ({}), isTrue = v => v === true;
const adsStatusKey = () => 'ads';
const adsOff = a => a && a.component_enabled === false;
const esc = x => x, num = x => x, fmtInt = x => String(x);
""" + source + """
const stale = {ok:true, dns_guard:{chain_state:'out', chain_reason:'absent', chain_since:0}};
const snapshot = (installed, mode, running=false, disabled=false) => ({
  services:{adguard:running, adguard_installed:installed, adguard_disabled:disabled,
    components:mode ? [{id:'dns-mode',state:mode}] : []}
});
let count=0;
function check(label, state, active, cached=false, error=false, ads=stale) {
  STATUS = state;
  S.status = state;
  S.cached.status = cached ? 5 : undefined;
  S.errors.status = error ? 'stale' : undefined;
  S.ads = ads;
  const notice = chainNotice(ads), c = cardData('ads');
  assert.equal(notice.includes('AdGuard Home временно вне цепочки DNS'),active,label+' notice');
  if(active) {
    assert.deepEqual(c.pill, ['warn','Не фильтруется'], label+' actual legacy out');
    assert.equal(c.value,'99');
  } else {
    assert(!notice.includes('вернёт его сам'),label+' misleading restore promise');
    assert.notEqual(c.value,'99',label+' old counters treated as new filter');
    assert(!['Работает','Не фильтруется'].includes(c.pill[1]),label+' unsupported verdict');
  }
  count++;
}
check('fresh confirmed absent, old chain record',snapshot(false,'agh'),false);
check('contradictory installed and running facts',snapshot(false,'agh',true),false);
check('fresh other DNS, AGH still running separately',snapshot(true,'dnsmasq',true),false);
check('pending router response',null,false);
check('installed but DNS selection missing',snapshot(true,null),false);
check('cached selected legacy not trusted',snapshot(true,'agh'),false,true);
check('failed current status',snapshot(true,'agh'),false,false,true);
check('legacy selected but explicitly disabled',snapshot(true,'agh',false,true),false);
check('actual selected legacy temporarily unavailable',snapshot(true,'agh'),true);
STATUS=snapshot(true,'agh',true); S.status=STATUS; S.cached={}; S.errors={};
S.ads={paused:true}; assert.equal(cardData('ads').pill[1],'Пауза');
S.ads={component_enabled:false}; assert.equal(cardData('ads').pill[1],'Выкл');
S.ads={ok:true}; S.cached.adsstats=1; assert.equal(cardData('ads').pill[1],'Нет данных');
S.cached.adsstats=0; S.status=STATUS=snapshot(true,'agh'); assert.equal(cardData('ads').pill[1],'Нет данных');
S.status=STATUS=snapshot(true,'agh',true); assert.equal(cardData('ads').pill[1],'Работает');
console.log('LEGACY_DNS_NOTICE=PASS scenarios='+(count+5));
"""
subprocess.run(["node", "-e", program], check=True, timeout=20)
