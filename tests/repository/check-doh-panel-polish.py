#!/usr/bin/env python3
"""DNS panel: inline domain registry, backward links, truthful split storage and status."""
from pathlib import Path
import subprocess
root=Path(__file__).resolve().parents[2]
code=r'''
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const src=fs.readFileSync('web/assets/vward-console.js','utf8').split("\n$('backBtn').innerHTML = ico('back');")[0];
const cx={window:{addEventListener(){},matchMedia(){return {matches:false,addEventListener(){}}}},document:{addEventListener(){}},location:{pathname:'/',hostname:'panel.example',hash:'',protocol:'http:'},URL,URLSearchParams,setTimeout(){},clearTimeout(){}};
vm.runInNewContext(src+`
current='ai';S.config={ok:true,writable:true};S.status={ok:true};
S.ai={ok:true,services:[{id:'chatgpt.com',title:'ChatGPT',category:'ai',domain:'chatgpt.com',count:1,via:'isp',selected:'isp',paths:[]}],smartdns:{store:'keenetic',keenetic:1,keenetic_max:8,storage:{target:'keenetic',available:false},domain_inventory:{observed:true,guard:true,domains:['legacy.example.test'],sources:{keenetic:['legacy.example.test'],adguard:[]}},catalog:{ok:true,revision:0,servers:[]}}};
S.listsOverview={ok:true,smartdns_domains:['legacy.example.test'],smartdns_sources:{keenetic:['legacy.example.test'],adguard:[]},smartdns_guard:true,doh_used:1,doh_limit:8};
S.lists=S.listsOverview;S.loadedAt.listsOverview=Date.now();
globalThis.renderDNS=()=>aiPage();globalThis.toggleLegacy=()=>foldToggle(foldKey('Расширенные · Прежний DoH'));globalThis.route=p=>idOf(p);globalThis.requests=()=>DATA_FOR('ai');
globalThis.addServers=n=>S.ai.smartdns.catalog={ok:true,revision:n,servers:Array.from({length:n},(_,i)=>({id:'s'+(i+1),host:'fixture'+(i+1)+'.example.test',legacy:false}))};
globalThis.unreadable=()=>{S.ai.smartdns.domain_inventory.observed=false;};
globalThis.pending=()=>{S.dohScope={ok:true,scope:'product_intent_only',generation:1,catalog_revision:1,active:false,client_path_verified:false,fallback_applied:false,token:'a'.repeat(64),services:['chatgpt.com'],endpoints:[{id:'s1',host:'fixture1.example.test'}],domains:{'chatgpt.com':['chatgpt.com']},bindings:{'chatgpt.com':{server:'s1',mode:'wait'}}};S.loadedAt.dohScope=Date.now();};
`+'\n})();',cx);
const folded=cx.renderDNS();
assert.match(folded,/data-fold="ai\|Расширенные · Прежний DoH" aria-expanded="false"/);
assert.doesNotMatch(folded,/Домены DoH|data-smartdns-guard|legacy\.<wbr>example\.<wbr>test/);
assert.match(folded,/Каталог VWARD/);assert.match(folded,/data-form="doh-catalog-add"/);
cx.toggleLegacy();
const h=cx.renderDNS();
assert.match(h,/data-fold="ai\|Расширенные · Прежний DoH" aria-expanded="true"/);
assert.doesNotMatch(h,/Smart DNS/,'obsolete Smart DNS label in DNS page');
assert.match(h,/Домены DoH/);assert.match(h,/legacy\.<wbr>example\.<wbr>test/);assert.match(h,/data-smartdns-guard/);assert.doesNotMatch(h,/data-go="d-smartdns"/);assert.equal(cx.route('/ai/smartdns'),'ai');assert(!cx.requests().includes('listsOverview'),'reuse ai-data inventory, no extra NDM reads');assert.doesNotMatch(h,/class="tag beta"/);
assert.match(h,/Каталог VWARD/);assert.match(h,/Роутер: 1 из 8/);assert.doesNotMatch(h,/data-seg="sd-store" data-v="vward"/,'never claim auto is a saved VWARD destination');
assert.match(h,/data-form="doh-catalog-add"/);cx.addServers(10);const ten=cx.renderDNS();assert.equal((ten.match(/data-act="doh-edit"/g)||[]).length,10);assert.match(ten,/Серверов: 10/);assert.match(ten,/Роутер: 1 из 8/);assert.doesNotMatch(ten,/data-seg="sd-store" data-v="vward"/);
cx.pending();const pending=cx.renderDNS();for(const t of ['Авто','VPN','Провайдер','Ожидание'])assert.match(pending,new RegExp('>'+t+'<'));assert.match(pending,/Ожидание · состояние DNS не подтверждено/);
cx.unreadable();const bad=cx.renderDNS();assert.doesNotMatch(bad,/data-smartdns-guard/);assert.match(bad,/не подтверждены|не удалось|offline|нет данных/i);
cx.toggleLegacy();const again=cx.renderDNS();
assert.match(again,/data-fold="ai\|Расширенные · Прежний DoH" aria-expanded="false"/);
assert.doesNotMatch(again,/Домены DoH|data-smartdns-guard/);
console.log('DOH_PANEL_POLISH=PASS');
'''
subprocess.run(['node','-e',code],check=True,cwd=root)
