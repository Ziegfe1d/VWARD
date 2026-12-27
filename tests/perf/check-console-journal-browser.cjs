const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict');
const {withPanelBrowser}=require('../repository/test-chromium.cjs');
const root=path.resolve(__dirname,'../..'),outDir=process.env.VWARD_JOURNAL_EVIDENCE || fs.mkdtempSync(path.join(require('node:os').tmpdir(),'vward-journal-'));
fs.mkdirSync(outDir,{recursive:true});
const read=f=>fs.readFileSync(path.join(root,f));
const js=read('web/assets/vward-console.js').toString();
const old=read('tests/perf/check-console-advanced-browser.cjs').toString();
const fake=vm.runInNewContext('('+old.slice(old.indexOf('const fake=')+11,old.indexOf('\n};')+2)+')');
const cx={window:{addEventListener(){},matchMedia(){return {matches:false,addEventListener(){}}}},document:{addEventListener(){}},location:{pathname:'/',hostname:'panel.example',hash:'',protocol:'http:'},URL,URLSearchParams,setTimeout(){},clearTimeout(){}};
vm.runInNewContext(js.split("\n$('backBtn').innerHTML = ico('back');")[0]+'\nglobalThis.routes=PAGES.map(x=>x.id).concat(Object.keys(DETAILS)).map(id=>({id,url:pathOf(id)}));globalThis.logIds=LOG_TABS.map(t=>t.id);\n})();',cx);
let allRoutes=cx.routes.concat([{id:'t-OpkgTun0',url:'/vpn/tunnel/OpkgTun0'},{id:'t-OpkgTun1',url:'/vpn/tunnel/OpkgTun1'}]);
const origin='http://192.168.10.1:8088',secure='https://panel-fixture.test';
const long='Длинная запись журнала '+('сегмент.очень-длинный-домен.example.test/'.repeat(9));
const stamp=new Date().toISOString().slice(0,19)+'Z';
const fixtureLog=(name,timeline,history)=>{const lines=history?stamp+'|WARN|история-файла '+long:stamp+'|WARN|первая запись\n    продолжение Кириллица\n'+stamp+'|ERROR|вторая запись';if(!timeline)return lines;return '@@VWARD-TZ +0300\n'+[...new Set(cx.logIds.concat(['keenetic','wifi','policysync']))].map(n=>'@@VWARD-LOG '+n+'\n'+(n==='wan'||n==='keenetic'?lines:'Журнал пуст: записей пока нет.')).join('\n')};
const sleep=ms=>new Promise(r=>setTimeout(r,ms));
const result={meta:{browser:'',widths:[390],fixture:'deterministic mocked API; real Chromium click and paste, no secure-origin override'},checks:[]};
let serial=0;
function check(width,name,ok,detail={}){ result.checks.push({width,name,ok,...detail});if(!ok)console.log('CHECK_FAIL',width,name,JSON.stringify(detail).slice(0,350)); }
function checkpoint(){fs.writeFileSync(path.join(outDir,'results.json'),JSON.stringify(result,null,2))}
async function setup(browser,width,{https=false,authMode='good',mode='good'}={}){
 const base=https?secure:origin;
 const context=await browser.newContext({viewport:{width,height:width<600?800:900},acceptDownloads:true});
 if(https)await context.grantPermissions(['clipboard-read','clipboard-write'],{origin:base});
 const page=await context.newPage(),state={mode,authMode,logMode:'good',logDelay:0,posts:[],calls:[],errors:[],access:{...fake.auth},diagDelay:0};
 page.setDefaultTimeout(6000);
 page.on('pageerror',e=>state.errors.push(String(e.stack||e)));
 await page.route('**/*',async r=>{
  const u=new URL(r.request().url());if(u.origin!==base){state.errors.push('external '+u.origin);return r.abort()}
  const fulfill=(body,contentType='application/json',status=200)=>r.fulfill({status,contentType,body:typeof body==='string'?body:JSON.stringify(body)});
  if(u.pathname==='/assets/vward-console.js')return fulfill(read('web/assets/vward-console.js').toString(),'application/javascript');
  if(u.pathname==='/assets/vward-console.css')return fulfill(read('web/assets/vward-console.css').toString(),'text/css');
  if(u.pathname.endsWith('/cgi-bin/api.cgi')){
   const a=u.searchParams.get('action'),post=r.request().method()==='POST';
   state.calls.push({a,post,q:u.search});
   if(post){const d=Object.fromEntries(new URLSearchParams(r.request().postData()));state.posts.push({a,...d});
    if(a==='auth'&&d.op==='login'){state.access={...state.access,logged_in:true};state.authMode='good';}
    if(a==='auth'&&d.op==='keendns-set'){if(d.epoch!==state.access.keendns_epoch)return fulfill({ok:false,error:'stale_config'});state.access.keendns_host=d.name;state.access.keendns_epoch=String(+state.access.keendns_epoch+1)}
    if(a==='auth'&&d.op==='keendns-off'){state.access.keendns_host='';state.access.keendns_epoch=String(+state.access.keendns_epoch+1)}
    return fulfill({ok:true});
   }
   if(a==='auth'){
     if(u.searchParams.get('view')==='gate'){
       if(state.authMode==='fail')return fulfill({ok:false,error:'busy'});
       if(state.authMode==='empty')return fulfill({});
       if(state.authMode==='garbage')return fulfill('<bad>');
       if(state.authMode==='logged-out')return fulfill({...state.access,logged_in:false});
       if(state.authMode==='unregistered')return fulfill({...state.access,enabled:false,devices_only:true,logged_in:false,device:{state:'unregistered'}});
     }
     return fulfill(state.access);
   }
   if(a==='log'){
     if(state.logDelay)await sleep(state.logDelay);
     if(state.logMode==='timeout'){await sleep(22000);return fulfill('late','text/plain').catch(()=>{})}
     if(state.logMode==='fail')return fulfill({ok:false,error:'busy'});
     return fulfill(fixtureLog(u.searchParams.get('name'),u.searchParams.get('timeline'),u.searchParams.get('history')),'text/plain');
   }
   if(a==='diagnostics'&&state.diagDelay)await sleep(state.diagDelay);
   if(state.mode==='fail')return fulfill({ok:false,error:'busy'});
   if(state.mode==='empty')return fulfill({});
   if(state.mode==='garbage')return fulfill('<bad>');
   if(state.mode==='http500')return fulfill({ok:false,error:'busy'},'application/json',500);
   if(a==='ads-data')return fulfill({ok:true,component_enabled:true,paused:false,dns_guard:{},native_filter_enabled:true,entries:[],sources:[]});
   if(a==='ads-view')return fulfill({ok:true,entries:[],items:[]});
   if(a==='cron-data')return fulfill({ok:true,jobs:[]});
   if(a==='files'||a==='list-addrs')return fulfill({ok:true,entries:[]});
   if(a==='diagnostics')return fulfill({ok:true,checks:[{id:'dns',label:'DNS',status:'PASS',detail:'fixture'}]});
   if(a==='notes')return fulfill({ok:true,items:[],history:[],notes:[]});
   if(a==='ping')return fulfill({ok:true,service:'vward-console'});
   return fulfill(fake[a]||{ok:true});
  }
  if(u.pathname==='/favicon.ico')return fulfill('','image/x-icon',204);
  return fulfill(read('web/index.html').toString(),'text/html');
 });
 async function go(url){await page.goto(base+url,{waitUntil:'domcontentloaded'});await page.locator('#panelApp').waitFor({state:'visible',timeout:6000});await page.locator('#pageTitle').waitFor({state:'visible'});await page.waitForLoadState('networkidle',{timeout:6000}).catch(()=>{});}
 return {context,page,state,go,base};
}
withPanelBrowser(async b=>{
 result.meta.browser=b.version();
 for(const https of [false,true]){
 const {context,page,state,go}=await setup(b,390,{https});
 const kind=https?'https':'http';
 const verify=await context.newPage();
 await context.grantPermissions(['clipboard-read','clipboard-write'],{origin:secure});
 await verify.route('**/*',r=>r.fulfill({contentType:'text/html',body:'<html><body><textarea id="paste"></textarea></body></html>'}));
 await verify.goto(secure);
 const search=page.locator('[data-form="log-search"] input');
 try{
 await go('/logs'); assert.equal(await page.evaluate(()=>isSecureContext),https); await page.locator('[data-act=log-show]').click();
 await page.locator('#logBox').getByText('первая запись',{exact:false}).first().waitFor();
 await page.locator('[data-act=log-filters]').click();
 await page.locator('[data-log=wan]').click();
 await page.locator('#logBox').getByText('первая запись',{exact:false}).first().waitFor();
 const expected= stamp+'|WARN|первая запись\n    продолжение Кириллица';
 for(const [query,want] of [['первая запись',expected],['Кириллица',expected],['несуществующее','SENTINEL']]){
  await search.fill(query); await verify.bringToFront();
  await verify.evaluate(()=>navigator.clipboard.writeText('SENTINEL'));
  await page.bringToFront(); await page.locator('[data-act=log-copy]').click();
  await page.waitForTimeout(100);
  const toast=await page.locator('#toasts').innerText();
  await verify.bringToFront(); await verify.locator('#paste').fill(''); await verify.locator('#paste').focus(); await verify.keyboard.press('Control+V');
  const got=await verify.locator('#paste').inputValue();
  check(390,kind+'-'+query,got===want && (want==='SENTINEL'? !toast.includes('Журнал скопирован'):toast.includes('Журнал скопирован')),{got,want,toast});
 }
 await search.fill('первая запись');
 await verify.bringToFront(); await verify.evaluate(()=>navigator.clipboard.writeText('DENIED-SENTINEL'));
 await page.bringToFront();
 await page.evaluate(()=>{
  if(navigator.clipboard)Object.defineProperty(navigator.clipboard,'writeText',{value:()=>Promise.reject(new Error('denied')),configurable:true});
  document.execCommand=()=>false;
 });
 await page.locator('[data-act=log-copy]').click(); await page.waitForTimeout(100);
 const deniedToast=await page.locator('#toasts').innerText();
 await verify.bringToFront(); await verify.locator('#paste').fill(''); await verify.locator('#paste').focus(); await verify.keyboard.press('Control+V');
 check(390,kind+'-denied',await verify.locator('#paste').inputValue()==='DENIED-SENTINEL'&&deniedToast.includes('Не удалось скопировать'),{toast:deniedToast});
 await page.bringToFront();
 const d1=page.waitForEvent('download');await page.locator('[data-act=log-save]').click();let file=await d1;let dl=fs.readFileSync(await file.path(),'utf8');check(390,kind+'-download-single',dl.includes('вторая запись'),{dl:dl.slice(0,100)});
 const d2=page.waitForEvent('download');await page.locator('[data-act=log-save-all]').click();file=await d2;dl=fs.readFileSync(await file.path(),'utf8');check(390,kind+'-download-full',dl.includes('история-файла'),{dl:dl.slice(0,100)});
 }catch(e){check(390,kind+'-runtime',false,{error:String(e.stack||e)})}
 finally{await context.close();checkpoint()}
 }
 console.log(JSON.stringify(result.checks)); process.exitCode=result.checks.every(x=>x.ok)?0:1
}).catch(e=>{console.error(e);process.exitCode=1})
