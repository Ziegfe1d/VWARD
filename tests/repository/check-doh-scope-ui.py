#!/usr/bin/env python3
"""The three panel views consume the same verified lab generation."""
from pathlib import Path
import subprocess

root = Path(__file__).resolve().parents[2]
js = r"""
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync('web/assets/vward-console.js','utf8');
const marker = "\n$('backBtn').innerHTML = ico('back');";
assert.equal(source.split(marker).length,2);
const context = {window:{addEventListener(){},matchMedia(){return {matches:false,addEventListener(){}}}},
 document:{addEventListener(){}},location:{pathname:'/',hostname:'panel.example',hash:'',protocol:'http:'},
 URL,URLSearchParams,setTimeout(){},clearTimeout(){}};
vm.runInNewContext(source.split(marker)[0] + `
 current='ai'; render=()=>{};
 S.config={ok:true,writable:true}; S.status={ok:true};
 const catalog={ok:true,revision:2,servers:[{id:'s1',host:'one.example'},{id:'s2',host:'two.example'}]};
 const items=[{id:'chatgpt.com',title:'ChatGPT',category:'ai',domain:'chatgpt.com', count:2, via:'isp', selected:'isp', paths:[]},
   {id:'claude.ai',title:'Claude',category:'ai',domain:'claude.ai',count:1,via:'isp',selected:'isp',paths:[]}];
 S.ai={ok:true,services:items,smartdns:{catalog}};
 S.services={ok:true,services:items,enabled:[],categories:[]};
 S.lists={ok:true,lists:[{name:'mine',description:'Мои домены',count:2,domains:['a.chatgpt.com','another.example']}]};
 globalThis.install=(enabled=true)=>{S.errors.dohScope=null; S.dohScope=enabled? {
    ok:true,scope:'linux_loopback_only',catalog_revision:2,services:['chatgpt.com','claude.ai'],
    token:'a'.repeat(64),generation:5,bindings:{'chatgpt.com':{server:'s1',mode:'auto'}},domains:{'chatgpt.com':['chatgpt.com']}
 }:{ok:true,scope:'off'};};
 globalThis.view=()=>({dns:aiPage(),svc:RENDER['d-services'](),lists:RENDER.lists()});
 globalThis.msg=()=>actionResult&&actionResult.text;
 globalThis.markFailure=()=>{S.errors.dohScope='network';};
 globalThis.chooseAll=()=>{DOH_SCOPE_EDIT.set('all',{server:'s2',mode:'wait'});return dohScopeSave('all');};
 globalThis.gate=()=>confirm;
 globalThis.actions=[]; globalThis.next=null;
 apiPost=async (target,body)=>{actions.push({target,body});return globalThis.next;};
 load=async()=> S.dohScope=globalThis.next || S.dohScope;
 globalThis.apply=(fields)=>dohScopeApply('bind','chatgpt.com',fields);
 ` + '\n})();',context);
(async()=>{
 context.install(false);
 let v=context.view();
 assert.doesNotMatch(Object.values(v).join(''),/стенд VWARD|doh-scope-save/);
 context.install();
 v=context.view();
 assert.match(v.dns,/DNS · стенд VWARD · Авто/);
 assert.match(v.dns,/one\.example/);
 assert.match(v.dns,/two\.example/);
 for (const word of ['Авто','VPN','Провайдер','Ожидание']) assert.match(v.dns,new RegExp('>'+word+'<'));
 assert.match(v.svc,/DNS · стенд VWARD · Авто/);
 assert.match(v.svc,/data-svc="chatgpt.com"[^>]+disabled/);
 assert.doesNotMatch(v.svc,/data-svc="claude.ai"/);
 assert.match(v.lists,/Домены DoH на стенде: 1 из 2/);
 context.chooseAll();
 assert.equal(context.gate().id,'doh-scope-all');
 assert.equal(context.gate().server,'s2');
 assert.equal(context.gate().mode,'wait');
 assert.equal(context.actions.length,0);
 assert.match(context.view().dns,/Назначить выбранный сервер всем сервисам стенда \(2\)\?/);
 await context.apply({server:'s2',mode:'wait'});
 assert.equal(context.actions[0].target,'doh-service');
 assert.match(context.msg(),/Привязка не подтверждена/);
 context.next={ok:true,scope:'linux_loopback_only',catalog_revision:2,services:['chatgpt.com','claude.ai'],
    token:'b'.repeat(64),generation:6,bindings:{'chatgpt.com':{server:'s2',mode:'wait'}},domains:{'chatgpt.com':['chatgpt.com']}};
 await context.apply({server:'s2',mode:'wait'});
 assert.match(context.msg(),/Привязка на стенде подтверждена/);
 assert.match(context.view().svc,/DNS · стенд VWARD · Ожидание/);
 context.markFailure();assert.doesNotMatch(context.view().svc,/стенд VWARD/);
 console.log('DOH_SCOPE_UI=PASS scope lock, four modes, distinct servers, three views, explicit bulk, unknown readback');
})().catch(e=>{console.error(e);process.exitCode=1;});
"""
subprocess.run(["node", "-e", js], cwd=root, check=True)
