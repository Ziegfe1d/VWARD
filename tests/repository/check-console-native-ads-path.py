#!/usr/bin/env python3
"""Actual request planner and normal Ads panel without an optional legacy backend."""
from pathlib import Path
import subprocess

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / 'web/assets/vward-console.js').read_text()

def piece(start, end, include=False):
    i = JS.index(start)
    j = JS.index(end, i)
    return JS[i:j+len(end) if include else j]

code = piece('const PAGES = [', '\n];', True)
code += piece('function legacyAdsDNS()', '\n}', True)
for helper in ('legacyAdsPresent', 'legacyAdsPage', 'legacyAdsRequests', 'legacyAdsFallback'):
    if f'function {helper}(' in JS:
        code += piece(f'function {helper}(', '\n}', True)
code += piece('const DATA_FOR =', '\n/*', False)
code += '\nconst RENDER={\n' + piece('  ads() {', "\n  'd-adrecent'()") + '\n};'
harness = """
const assert = require('node:assert/strict');
const S={status:null,cached:{},errors:{},ads:{counts:{blocked:3,review:4}, sources:[]}};
const DETAILS={'d-agh': {data:['status','ads','agh','security','ext','adsstats']}}, navId = x => x;
const location={hostname:'router.invalid'};
let adsStatsAsked=false, loaded=[];
const st=()=>S.status||{}, loadError=()=>'', chainNotice=()=>'', render=()=>{};
const load=(name)=>{loaded.push(name); return Promise.resolve({})};
const kv=rows=>JSON.stringify(rows.filter(Boolean)), ico=()=>'', ctrlRow=(...x)=>x.join(' '), sw=()=>'', btn=(...x)=>x.join(' '), resultBox=()=>'', panel=(a,b)=>a+': '+b;
const aghState=()=>['ok','legacy',''], num=x=>Number(x)||0, fmtInt=x=>String(x||0), fmtStamp=x=>x, isTrue=x=>!!x,
      adsOff=()=>false, adsNow=()=>['warn','old engine','d-agh'], adsCheckPanel=()=>'<legacy-address-check>', blockedShare=()=>'', plural=(_n,x)=>x;
"""
assertion = """
const absent={services:{adguard:false,adguard_installed:false,components:[{id:'dns-mode',state:'native'}]}};
const legacy={services:{adguard:true,adguard_installed:true,components:[{id:'dns-mode',state:'agh'}]}};
function normal(label,snapshot){
 S.status=snapshot; loaded=[];
 const requests=['overview','utils','ads','d-agh'].flatMap(n=>DATA_FOR(n));
 for(const key of ['agh','adsstats','adspub','qlog']) assert(!requests.includes(key), label+': legacy request '+key);
 const html=RENDER.ads();
 assert(!/AdGuard|d-agh|d-adspub|d-querylog|legacy-address-check|Проверить сейчас/.test(html),label+': legacy control visible');
 assert(!loaded.length,label+': legacy resolver queried');
 assert(html.includes('Источники')&&html.includes('Мои правила'), label+': VWARD sources/rules missing');
}
normal('cold panel',null);
normal('no legacy on ordinary router',absent);
S.cached.status=123; normal('stale installed evidence',legacy); delete S.cached.status;
S.status=legacy;
assert(DATA_FOR('overview').includes('adsstats'),'explicit legacy stats omitted');
assert(RENDER.ads().includes('Управление AdGuard Home'),'existing owner legacy access removed');
assert(loaded.includes('adsstats'),'explicitly selected legacy stats did not load');
console.log('CONSOLE_NATIVE_ADS_PATH=PASS scenarios=4');
"""
subprocess.run(['node','-e',harness+code+assertion],check=True,timeout=20)
