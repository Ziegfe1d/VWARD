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
globalThis.observedLabel=(id)=>dohObservedDNS(id);globalThis.holdLabel=(id)=>dohCrossExitHold(id);
globalThis.set=(state,age=0)=>{S.dohScope=state;S.loadedAt.dohScope=Date.now()-age};globalThis.views=()=>[aiPage(),RENDER['d-services'](),RENDER.lists(), servicePage('netflix.com')];
globalThis.listControl=(ds,n=ds.length)=>listWayRows({name:'manualx',domains:ds,count:n},[],'Проверка'); globalThis.detail=()=>servicePage('chatgpt.com');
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
const observed={...base,dns_observation:{observed:true,scope:'existing_bound_vpn_dns_only',native_route_changed:false,ttl_seconds:30,states:{'chatgpt.com':'vpn_dns'}}};
cx.set(observed);const actual=cx.views();for(const i of [0,1,2])assert.match(actual[i],/DNS · VPN/);
assert.doesNotMatch(actual[1],/Netflix[^<]*<\/b><small>DNS · VPN/);
cx.set({...observed,dns_observation:{...observed.dns_observation,states:{'chatgpt.com':'doh'}}});assert.match(cx.views()[0],/DNS · DoH/);
cx.set(observed,31000);assert.doesNotMatch(cx.views().slice(0,3).join(''),/DNS · VPN/);
cx.set({...base,bindings:{'chatgpt.com':{server:'s1',mode:'wait'}}});assert.match(cx.views()[0],/Ожидание · состояние DNS не подтверждено/);
const front={...observed,dns_observation:{...observed.dns_observation,scope:'existing_bound_front_dns_only',scope_exit:'isp',states:{'chatgpt.com':'provider_dns'}}};
cx.set(front);for(const i of [0,1,2])assert.match(cx.views()[i],/DNS · Провайдер/);
assert.match(cx.views()[1],/data-svc="chatgpt.com" checked disabled/);
assert.match(cx.views()[0],/data-ai-via="dns" data-ai="chatgpt.com" aria-checked="true" disabled/);
assert.match(cx.detail(),/data-svc="chatgpt.com" checked disabled/);
assert.doesNotMatch(cx.detail(),/Через VPN/);
assert.match(cx.listControl(['a.chatgpt.com']),/data-v="dns" aria-checked="true" disabled/);
assert.doesNotMatch(cx.listControl(['a.chatgpt.com','other.test']),/data-v="dns" aria-checked="true" disabled/);
assert.doesNotMatch(cx.listControl(['a.chatgpt.com'],3),/data-v="dns" aria-checked="true" disabled/);
cx.set(front,31000);assert.doesNotMatch(cx.views()[1],/data-svc="chatgpt.com" checked disabled/);cx.set(front);

cx.set({...front,dns_observation:{...front.dns_observation,scope_exit:'vpn',states:{'chatgpt.com':'vpn_dns'}}});for(const i of [0,1,2])assert.match(cx.views()[i],/DNS · VPN/);
cx.set({...front,bindings:{'chatgpt.com':{server:'s1',mode:'vpn'}}});assert.doesNotMatch(cx.views().slice(0,3).join(''),/DNS · Провайдер/);
cx.set({...front,bindings:{'chatgpt.com':{server:'s1',mode:'wait'}},dns_observation:{...front.dns_observation,states:{'chatgpt.com':'wait'}}});assert.match(cx.views()[0],/DNS · Ожидание/);
cx.set(front,31000);assert.doesNotMatch(cx.views().slice(0,3).join(''),/DNS · Провайдер/);
for (const [mode,exit,label] of [['vpn','isp','VPN'],['isp','vpn','Провайдер']]) {
  const held={...front,bindings:{'chatgpt.com':{server:'s1',mode}},dns_observation:{...front.dns_observation,scope_exit:exit,states:{'chatgpt.com':'cross_exit_hold'}}};
  cx.set(held);for(const i of [0,1,2])assert.match(cx.views()[i],new RegExp('Резерв '+label+': маршрут не подтверждён'));
  assert.doesNotMatch(cx.views()[1],/data-svc="chatgpt.com" checked disabled/);
  assert.doesNotMatch(cx.listControl(['a.chatgpt.com']),/data-v="dns" aria-checked="true" disabled/);
  assert.doesNotMatch(cx.views()[0],/data-ai-via="dns" data-ai="chatgpt.com" aria-checked="true" disabled/);
  cx.set(held,31000);assert.doesNotMatch(cx.views().slice(0,3).join(''),/Резерв.+маршрут не подтверждён/);
  cx.set({...held,bindings:{'chatgpt.com':{server:'s1',mode:'auto'}}});assert.doesNotMatch(cx.views().slice(0,3).join(''),/Резерв.+маршрут не подтверждён/);
}
cx.set({...front,dns_observation:{...front.dns_observation,states:{'chatgpt.com':'auto_origin_hold'}}});for(const i of [0,1,2])assert.match(cx.views()[i],/Авто: последний маршрут не подтверждён/);
// Two separately observed native DNS exits must be labelled per service.
const mixed={...front,bindings:{'chatgpt.com':{server:'s1',mode:'auto'},'netflix.com':{server:'s1',mode:'auto'}},dns_observation:{...front.dns_observation,scope_exit:'mixed',scope_exits:{'chatgpt.com':'isp','netflix.com':'vpn'},states:{'chatgpt.com':'provider_dns','netflix.com':'vpn_dns'}}};
cx.set(mixed);assert.match(cx.observedLabel('chatgpt.com'),/DNS · Провайдер/);assert.match(cx.observedLabel('netflix.com'),/DNS · VPN/);assert.match(cx.views()[0],/DNS · Провайдер/);assert.match(cx.views()[3],/DNS · VPN/);
cx.set({...mixed,dns_observation:{...mixed.dns_observation,scope_exits:{'netflix.com':'vpn'}}});assert.equal(cx.observedLabel('chatgpt.com'),'');assert.match(cx.observedLabel('netflix.com'),/DNS · VPN/);
cx.set({...mixed,bindings:{...mixed.bindings,'chatgpt.com':{server:'s1',mode:'vpn'}},dns_observation:{...mixed.dns_observation,states:{'chatgpt.com':'cross_exit_hold','netflix.com':'vpn_dns'}}});assert.match(cx.holdLabel('chatgpt.com'),/Резерв VPN: маршрут не подтверждён/);assert.match(cx.observedLabel('netflix.com'),/DNS · VPN/);
cx.set(mixed,31000);assert.equal(cx.observedLabel('chatgpt.com'),'');assert.equal(cx.observedLabel('netflix.com'),'');
cx.set(base);
cx.stale();assert.match(cx.msg(),/изменил/);assert.equal(cx.sent.length,0);
const next={...base,generation:2,token:'b'.repeat(64),bindings:{...base.bindings,'netflix.com':{server:'s2',mode:'wait'}}};
cx.wire=next;cx.ret=null;await cx.submit();assert.match(cx.msg(),/не подтверждена/);
cx.set(base);cx.wire=next;cx.ret=next;await cx.submit();assert.equal(cx.sent[1].a,'doh-intent');assert.match(cx.msg(),/ожидает применения/);
console.log('DOH_PRODUCT_UI_PASS: three views (no active route invented); any service; two servers; stale picker, lost ACK and positive readback')
})().catch(err=>{console.error(err.message);process.exitCode=1;});
"""
subprocess.run(["node","-e",js],cwd=root,check=True)
