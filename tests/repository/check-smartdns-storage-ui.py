#!/usr/bin/env python3
"""One existing segmented storage control, factual counts and explicit preference."""
import subprocess
from pathlib import Path

root = Path(__file__).resolve().parents[2]
js = (root / 'web/assets/vward-console.js').read_text()
assert "['Где хранится'" not in js and "ctrlRow('Новые домены хранить'" not in js
assert 'data-sd-store' not in js
start = js.index('function sdStoreRow(')
end = js.index('\n}', start) + 2
code = '''
const cfgOk=()=>true, fmtInt=String, esc=String;
const ctrlRow=(a,b,c)=>a+b+c;
const choiceSlider=(key,opts,cur)=>JSON.stringify({key,opts,cur});
let SDSTORE_BUSY=false;
'''+js[start:end]+'''
let sd={store:'auto',keenetic:0,agh_domains:0,storage:{component:'AdGuard Home',available:false,reason:'not_running',target:'keenetic'}};
let x=sdStoreRow({},sd);
if(!x.includes('Привязок пока нет') || !x.includes('"cur":"auto"') || !x.includes('Роутер')) throw Error(x);
const cold=sdStoreRow(null,{store:'keenetic'},{store:'keenetic'});
if(!cold.includes('"cur":"keenetic"') || cold.includes('Привязок пока нет')) throw Error(cold);
sd={...sd,store:'agh',keenetic:2,agh_domains:3}; x=sdStoreRow({},sd);
if(!x.includes('"cur":"agh"') || !x.includes('Роутер: 2') || !x.includes('AdGuard Home: 3') || !x.includes('не запущен')) throw Error(x);
'''
subprocess.run(['node', '-e', code], check=True, capture_output=True, text=True)
assert "data: ['sdPrefs', 'ai', 'status']" in js, 'the DNS page should request local preferences instead of full config-data'
assert 'Незавершённая операция сервисов' not in js
assert "actionRecovery(a && a.recovery)" in js and 'actionRecovery(V.recovery)' in js

def fn(name):
    at = js.index('async function '+name+'(')
    return js[at:js.index('\n}',at)+2]

functional = '''
let S={ai:{services:[],smartdns:{store:'auto'}},sdPrefs:{store:'auto'},loadedAt:{}}, SVC={busy:false}, SDSTORE_BUSY=false;
let actionResult=null,AIBUSY=null,AIQ=null,SVREC_ACTION=false;
const AIRES={},AIREF={},inflight={}; const render=()=>{},load=async()=>{},errText=x=>x.error||'unknown',cfgOk=()=>true;
let nextReadback, nextJob={ok:true,done:true,x:{ok:true}};
const gets=[];
let apiPost=async()=>{throw Error('lost reply')},apiGet=async action=>{gets.push(action);return nextReadback;},bgJob=async()=>nextJob;
'''+fn('sdStoreSet')+'\n'+fn('aiJob')+'''
(async()=>{
  nextReadback={ok:true,store:'agh'};
  await sdStoreSet('agh');
  if(SDSTORE_BUSY || S.ai.smartdns.store!=='agh' || !actionResult.text.includes('сохранено') || gets.join()!=='smartdns-server') throw Error('lost reply not read back');
  apiPost=async()=>({ok:true,store:'keenetic'});
  inflight.ai={}; inflight.sdPrefs={};
  await sdStoreSet('keenetic');
  if(SDSTORE_BUSY || S.sdPrefs.store!=='keenetic' || inflight.ai.smartdnsStore!=='keenetic' || inflight.sdPrefs || gets.length!==1) throw Error('confirmed write reloaded details');
  apiPost=async()=>({ok:true,store:'agh'});
  await sdStoreSet('auto');
  if(SDSTORE_BUSY || S.ai.smartdns.store!=='keenetic' || !actionResult.text.includes('не подтверждён')) throw Error('mismatch replaced preference');
  apiPost=async()=>({ok:false,error:'updater_busy'});
  await sdStoreSet('auto');
  if(SDSTORE_BUSY || S.ai.smartdns.store!=='keenetic' || gets.length!==1) throw Error('rejected write was retried');
  apiPost=async()=>{throw Error('timed out')};
  nextReadback=null;
  await sdStoreSet('agh');
  if(SDSTORE_BUSY || S.ai.smartdns.store!=='keenetic' || gets.length!==2) throw Error('missing readback changed preference');
  nextReadback={ok:true,services:[{id:'s',selected:'dns',effective:'dns'}],smartdns:{}};
  await aiJob('s','dns','verified');
  if(SVC.busy || AIRES.s!=='verified') throw Error('mode not verified');
  nextReadback={ok:true,services:[{id:'s',selected:'dns',effective:'mixed'}],smartdns:{}};
  await aiJob('s','dns','verified');
  if(SVC.busy || !AIRES.s.includes('пересекающиеся')) throw Error('conflict hidden');
  nextReadback=null;
  await aiJob('s','dns','verified');
  if(SVC.busy || !AIRES.s.includes('не подтверждён')) throw Error('missing readback declared success');
  bgJob=async()=>{throw Error('broken body')};
  await aiJob('s','vpn','verified');
  if(SVC.busy || !AIRES.s.includes('Не выполнено')) throw Error('waiting never ended');
})().catch(e=>{console.error(e);process.exitCode=1});
'''
subprocess.run(['node','-e',functional],check=True,capture_output=True,text=True)

loader = js[js.index("const scopedResources ="):js.index("const st = ()")]
race = r"""
const assert = require('node:assert/strict');
let current = 'ai', SDSTORE_BUSY = false, actionResult;
const S = {errors: {}, loadedAt: {}, cached: {}}, inflight = {}, KEY_TTL = {};
const cfgOk = () => !!S.sdPrefs, render = () => {}, cacheWrite = () => {}, errText = x => x.error;
const requests = [];
let details;
const prefs = {ok:true,store:'auto',enabled:true,has_server:true,writable:true};
const LOADERS = {
  ai: () => { requests.push('ai'); return new Promise(resolve => { details = resolve; }); },
  sdPrefs: async () => { requests.push('sdPrefs'); return {...prefs}; }
};
const apiPost = async () => ({ok:true,store:'keenetic'});
""" + loader + fn('sdStoreSet') + r"""
(async () => {
  const pending = load('ai');
  await load('sdPrefs');
  assert.equal(S.ai, undefined, 'details are still pending');
  assert.equal(S.sdPrefs.store, 'auto', 'the setting is already available');
  await sdStoreSet('keenetic');
  assert.equal(S.sdPrefs.store, 'keenetic');
  assert.deepEqual(requests, ['ai','sdPrefs'], 'saving needs no additional read');
  details({ok:true,services:[{id:'sample'}],smartdns:{store:'auto'}});
  await pending;
  assert.deepEqual(S.ai.services, [{id:'sample'}], 'the catalog from the pending request is retained');
  assert.equal(S.ai.smartdns.store, 'keenetic', 'the pre-write response cannot replace the verified choice');
})().catch(err => { console.error(err); process.exitCode = 1; });
"""
subprocess.run(['node', '-e', race], check=True, capture_output=True, text=True)
print('SMARTDNS_STORAGE_UI=PASS')
