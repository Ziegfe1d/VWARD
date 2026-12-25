#!/usr/bin/env python3
"""Exercise the DNS card renderer with zero, one and several route sources."""
from pathlib import Path
import subprocess

root = Path(__file__).resolve().parents[2]
test = r"""
const assert = require('node:assert/strict');
const fs = require('node:fs');
const vm = require('node:vm');
const source = fs.readFileSync('web/assets/vward-console.js', 'utf8');
const marker = "\n$('backBtn').innerHTML = ico('back');";
assert.equal(source.split(marker).length, 2, 'renderer harness entry');
const w = {addEventListener(){}, matchMedia(){return {matches:false, addEventListener(){}}}};
const handlers = [];
const context = {window:w, document:{addEventListener(n,f){if(n==="click") handlers.push(f);}},
  location:{pathname:'/', hostname:'panel.example', hash:'', protocol:'http:'},
  URL, URLSearchParams, setTimeout(){}, clearTimeout(){}};
vm.runInNewContext(source.split(marker)[0] + `
 current='ai';
 S.ai={ok:true,smartdns_enabled:false,smartdns:{},services:[]};
 S.config={ok:true,writable:true};
 globalThis.renderCase=(items)=>{S.ai.services=items;return aiPage();};
 globalThis.bulkState=()=>confirm && ({id:confirm.id,mode:confirm.mode});
 globalThis.jobArgs=[];
 render=()=>{};
 aiJob=(...args)=>{ globalThis.jobArgs.push(args); };

` + '\n})();', context);
const make=(id,title,paths,via='vpn')=>({id,title,paths,via,selected:via});
const item=(title,group,route)=>({title,group,route});
const single=context.renderCase([make('chatgpt.com','ChatGPT',[item('Список ChatGPT','domain-list0','ISP')])]);
assert.match(single, /Источники маршрута/, 'one source must be visible');
assert.match(single, /Список ChatGPT/);
assert.match(single, />Провайдер</);
assert.doesNotMatch(single, /Список ChatGPT \(domain-list0\)/);
assert.match(single, /ai-route-toggle/);
assert.match(single, /ai-route-count[^>]*>1</);
assert.match(single, /class="icon chev"/);
assert.match(single, /href="https:\/\/chatgpt\.com\/" target="_blank" rel="noopener noreferrer"/);
assert.match(single, /VPN · не проверен/);
const multiple=context.renderCase([make('claude.ai','Claude',[item('AdaptiveAuto','AdaptiveAuto','ISP'),item('','some-list','')])]);
assert.match(multiple,/ai-route-count[^>]*>2</);
assert.match(multiple,/Автоподбор доменов/);
assert.match(multiple,/some-list/);
assert.match(multiple,/Не задан/);
assert.match(multiple,/href="https:\/\/claude\.ai\//);
const none=context.renderCase([make('not-cataloged.example','Unknown <service>',[],'isp')]);
assert.doesNotMatch(none,/Источники маршрута|href="https:\/\/not-cataloged.example/);
assert.match(none,/Unknown &lt;service&gt;/);
assert.match(none,/Провайдер · не проверен/);
for (const [id,label,domain] of [
 ['canva.com','Canva','www.canva.com'], ['copilot','Copilot','copilot.com'],
 ['claude.ai','Claude','claude.ai'],['chatgpt.com','ChatGPT','chatgpt.com']
]) {
 const html=context.renderCase([make(id,label,[])]);
 assert.ok(html.includes('https://'+domain+'/'),label);
 assert.match(html,/class="icon ai-service-icon"/);
 assert.match(html,/class="icon ai-service-external"/);
 assert.match(html,/data-act="ai-check"/);
}
const hostile=context.renderCase([make('unlisted.example','Unknown',[item('<img src=x onerror=alert(1)>','safe','ISP')])]);
assert.doesNotMatch(hostile,/<img src=/);
assert.match(hostile,/&lt;img src=/);
const click = handlers.find(fn => String(fn).includes('t.dataset.aiVia'));
assert.ok(click);
function hit(dataset) {
  const button = {dataset, disabled: false, getAttribute(){return 'false';}};
  click({target:{closest(){return button;}}});
}
hit({ai:'all', aiVia:'vpn'});
assert.equal(context.bulkState().id, 'ai-bulk');
assert.equal(context.bulkState().mode, 'vpn');
assert.equal(context.jobArgs.length, 0);
assert.match(context.renderCase([make('claude.ai','Claude',[],'isp')]), /Переключить все ИИ-сервисы \(1\): VPN/);
hit({act:'confirm-yes'});
assert.equal(context.jobArgs.length, 1);
assert.deepEqual([...context.jobArgs[0]], ['all','auto','Все ИИ-сервисы: VPN']);
console.log('CONSOLE_DNS_PANEL=PASS');
"""
subprocess.run(["node", "-e", test], cwd=root, check=True)
