#!/usr/bin/env python3
"""Exercise the saved DoH address controls and revision-aware readback."""
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()
start = JS.find("function dohCatalog(sd) {")
end = JS.find("// Where new Smart DNS domains go", start)
assert start >= 0 and end > start, "DoH catalog controls missing"
code = r'''
let S={ai:{smartdns:{catalog:{ok:true,revision:0,servers:[]}}}}, confirm=null, actionResult=null;
let requests=[], next=null, mode="changed";
const esc=x=>String(x).replaceAll('<','&lt;').replaceAll('"','&quot;');
const cfgOk=()=>true;
function iconBtn(n){return n;}
function inputBar(o){if(o.value)throw Error('secret filled on re-render');return o.form+' '+o.btn;}
function btn(action,icon,label,style,attrs){return action+' '+label+' '+attrs;}
function confirmBox(id){return 'CONFIRM '+id;}
function resultBox(){return '';}
const render=()=>{};
const errText=x=>x.error;
let DOH_EDIT='', DOH_BUSY=false;
const apiPost=async(action,body)=>{requests.push([action,body]);return mode==='rejected'?{ok:false,error:'doh_server_in_use'}:{ok:true,result:mode};};
const apiGet=async()=>next;
''' + JS[start:end] + r'''
(async()=>{
const get=()=>S.ai.smartdns.catalog;
if(!dohCatalog({catalog:{ok:true,revision:0,servers:[]}}).includes('doh-catalog-add Добавить'))throw Error('empty once no add');
const a={id:'s1',host:'shared.example',legacy:false}, b={id:'s2',host:'shared.example',legacy:false};
next={ok:true,revision:1,servers:[a]};
await dohCatalogWrite('add','',0,'https://shared.example/one');
if(get().revision!==1||actionResult.text!=='Сервер сохранён'||requests[0][1].op!=='catalog-add')throw Error('add not verified');
next={ok:true,revision:2,servers:[a,b]};
await dohCatalogWrite('add','',1,'https://shared.example/two');
let html=dohCatalog({catalog:get()});
if((html.match(/data-id=/g)||[]).length!==2||!html.includes('doh-drop:s2:2'))throw Error('same-host rows not independently controllable');
DOH_EDIT='s2';if(!dohCatalog({catalog:get()}).includes('doh-catalog-edit Сохранить'))throw Error('edit not displayed');
next={ok:true,revision:3,servers:[a,{...b,host:'new.example'}]};
await dohCatalogWrite('edit','s2',2,'https://new.example/path');
if(get().servers[1].host!=='new.example'||actionResult.text!=='Сервер сохранён')throw Error('edit not verified');
await dohCatalogWrite('remove','s2',2,'');
if(requests.length!==3||!actionResult.text.includes('изменился'))throw Error('stale confirmation allowed');
mode='rejected';await dohCatalogWrite('remove','s2',3,'');
if(!actionResult.text.includes('doh_server_in_use')||get().revision!==3)throw Error('blocked removal shown as success');
mode='changed';next={ok:true,revision:4,servers:[a]};await dohCatalogWrite('remove','s2',3,'');
if(get().servers.length!==1||actionResult.text!=='Сервер удалён')throw Error('delete not proven');
next={ok:true,revision:6,servers:[a,b]};await dohCatalogWrite('add','',4,'https://shared.example/other');
if(!actionResult.text.includes('не подтверждён'))throw Error('concurrent write shown as success');
console.log('DOH_CATALOG_UI=PASS');
})().catch(err=>{console.error(err.message);process.exitCode=1;});
'''
subprocess.run(["node", "-e", code], check=True)
