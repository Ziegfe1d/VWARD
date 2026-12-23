#!/usr/bin/env python3
"""Exercise the same DNS, service and domain-list renderers and ordinary save/readback."""
from pathlib import Path
import subprocess
root=Path(__file__).resolve().parents[2]
js=r"""
const assert=require('node:assert/strict'),fs=require('fs'),vm=require('vm');
const src=fs.readFileSync('web/assets/vward-console.js','utf8').split("\n$('backBtn').innerHTML = ico('back');")[0];
const cx={window:{addEventListener(){},matchMedia(){return {matches:false,addEventListener(){}}}},
document:{addEventListener(){}},location:{pathname:'/',hostname:'panel.example',hash:'',protocol:'http:'},URL,URLSearchParams,setTimeout(){},clearTimeout(){}};
vm.runInNewContext(src+`
current='ai';render=()=>{};S.config={ok:true,writable:true};S.status={ok:true};SVC.cat='';
const rows=[{id:'chatgpt.com',title:'ChatGPT',category:'ai',domain:'chatgpt.com',count:1,via:'isp',selected:'isp',paths:[]},{id:'netflix.com',title:'Netflix',category:'media',domain:'netflix.com',count:2,via:'vpn',selected:'vpn',paths:[]}];
S.ai={ok:true,services:rows.slice(0,1),smartdns:{catalog:{ok:true,revision:2,servers:[]}}};
S.services={ok:true,services:rows,enabled:[{id:'netflix.com',group:'legacy',tunnel:'auto'}],categories:[]};
S.lists={ok:true,lists:[{name:'manualx',description:'Мои домены',count:2,domains:['a.chatgpt.com','other.example']}]};
globalThis.set=(state)=>{S.dohScope=state};globalThis.views=()=>[aiPage(),RENDER['d-services'](),RENDER.lists(), servicePage('netflix.com')];
globalThis.sent=[];globalThis.ret=null;globalThis.wire=null;globalThis.msg=()=>actionResult&&actionResult.text;
apiPost=async(a,b)=>{sent.push({a,b}); return wire};load=async()=>S.dohScope=ret;
globalThis.submit=()=>dohScopeApply('bind','netflix.com',{server:'s2',mode:'wait'});
globalThis.stale=()=>{DOH_SCOPE_EDIT.set('netflix.com',{token:'0'.repeat(64),server:'s1',mode:'vpn'});return dohScopeSave('netflix.com')};
`+'\n})();',cx);
(async()=>{
const base={ok:true,scope:'product_intent_only',generation:1,catalog_revision:2,active:false,client_path_verified:false,fallback_applied:false,token:'a'.repeat(64),
services:['chatgpt.com','netflix.com'],endpoints:[{id:'s1',host:'same.example'},{id:'s2',host:'same.example'}],domains:{'chatgpt.com':['chatgpt.com']},bindings:{'chatgpt.com':{server:'s1',mode:'auto'}}};
cx.set(base);const v=cx.views();
assert.match(v[0],/DoH ожидает применения/);assert.match(v[1],/DoH ожидает применения/);assert.match(v[2],/DoH ожидает применения · 1 из 2/);
assert.match(v[3],/data-doh-scope-server="netflix.com"/);assert.match(v[3],/same.example · 1/);assert.match(v[3],/same.example · 2/);
for(const label of ['Авто','VPN','Провайдер','Ожидание'])assert.match(v[3],new RegExp('>'+label+'<'));
assert.doesNotMatch(v.join(''),/DNS · стенд VWARD|data-svc="chatgpt.com"[^>]+(?:disabled|checked)/);
cx.stale();assert.match(cx.msg(),/изменил/);assert.equal(cx.sent.length,0);
const next={...base,generation:2,token:'b'.repeat(64),bindings:{...base.bindings,'netflix.com':{server:'s2',mode:'wait'}}};
cx.wire=next;cx.ret=null;await cx.submit();assert.match(cx.msg(),/не подтверждена/);
cx.set(base);cx.wire=next;cx.ret=next;await cx.submit();assert.equal(cx.sent[1].a,'doh-intent');assert.match(cx.msg(),/ожидает применения/);
console.log('DOH_PRODUCT_UI_PASS: three views (no active route invented); any service; two servers; stale picker, lost ACK and positive readback')
})().catch(err=>{console.error(err.message);process.exitCode=1;});
"""
subprocess.run(["node","-e",js],cwd=root,check=True)
