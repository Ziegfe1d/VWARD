/* Real Chromium, deterministic source snapshots. No external network or real router. */
const fs=require('node:fs'),path=require('node:path'),vm=require('node:vm'),assert=require('node:assert/strict');
const {withPanelBrowser}=require('../repository/test-chromium.cjs');
const root=path.resolve(__dirname,'../..'),read=f=>fs.readFileSync(path.join(root,f));
const js=read('web/assets/vward-console.js').toString(),old=read('tests/perf/check-console-advanced-browser.cjs').toString();
const fake=vm.runInNewContext('('+old.slice(old.indexOf('const fake=')+11,old.indexOf('\n};')+2)+')');
const cx={window:{addEventListener(){},matchMedia(){return {matches:false,addEventListener(){}}}},document:{addEventListener(){}},location:{pathname:'/',hostname:'panel.example',hash:'',protocol:'http:'},URL,URLSearchParams,setTimeout(){},clearTimeout(){}};
vm.runInNewContext(js.split("\n$('backBtn').innerHTML = ico('back');")[0]+"\nglobalThis.logIds=LOG_TABS.map(t=>t.id);\n})();",cx);
const base='http://192.168.10.1:8088',epoch=Date.parse('2026-12-27T12:00:00Z')/1000;
const staleNote='Снимок Keenetic не обновлён; прежние записи на 2026-12-27 12:00:00.';
const original='2026-12-27T11:59:30Z|KEENETIC|warn|ndm|native-old-marker';
const wan1='2026-12-27T11:59:40Z|WARN|wan-first-marker',wan2='2026-12-27T12:04:59Z|WARN|wan-new-marker';
withPanelBrowser(async browser=>{
 const ctx=await browser.newContext({viewport:{width:390,height:840},timezoneId:'UTC',serviceWorkers:'block'});
 const page=await ctx.newPage();page.setDefaultTimeout(6000);let phase=0,calls=0;const errors=[];const observations=[];
 page.on('pageerror',e=>errors.push(String(e.message)));
 await page.clock.setFixedTime(new Date('2026-12-27T12:00:00Z'));
 await page.route('**/*',async r=>{
  const u=new URL(r.request().url());if(u.origin!==base){errors.push('external '+u.origin);return r.abort()}
  const fulfill=(body,type='application/json',status=200)=>r.fulfill({status,contentType:type,body:typeof body==='string'?body:JSON.stringify(body)});
  if(u.pathname==='/assets/vward-console.js')return fulfill(read('web/assets/vward-console.js').toString(),'application/javascript');
  if(u.pathname==='/assets/vward-console.css')return fulfill(read('web/assets/vward-console.css').toString(),'text/css');
  if(u.pathname.endsWith('/cgi-bin/api.cgi')){
   const a=u.searchParams.get('action');if(a==='log'){
    calls++;if(phase===2){await new Promise(r=>setTimeout(r,22000));return fulfill('late','text/plain').catch(()=>{})}
    const source=phase===0?'fresh':'stale';
    return fulfill('@@VWARD-TZ +0000\n'+[...new Set(cx.logIds.concat('keenetic'))].map(n=>'@@VWARD-LOG '+n+'\n'+(n==='keenetic'?'@@VWARD-SNAPSHOT '+source+' '+epoch+'\n'+(phase===1?'@@VWARD-NOTE '+staleNote+'\n':'')+original:n==='wan'?(phase===0?wan1:wan2):'Журнал пуст: записей пока нет.')).join('\n'),'text/plain');
   }
   if(a==='auth')return fulfill({...fake.auth,ok:true,logged_in:true});
   if(a==='ping')return fulfill({ok:true,service:'vward-console'});
   return fulfill(fake[a]||{ok:true});
  }
  if(u.pathname==='/favicon.ico')return fulfill('','image/x-icon',204);
  return fulfill(read('web/index.html').toString(),'text/html');
 });
 async function capture(label){
  const d=page.locator('details.log-sources');if(!await d.evaluate(n=>n.open))await d.locator('summary').click();
  const source=(name)=>page.locator('details.log-sources .kv-row').filter({has:page.locator('dt',{hasText:name})}).first().locator('dd').innerText();
  const x={label,warn:await page.locator('#logWarn').textContent(),stamp:await page.locator('#logAt').textContent(),native:await source('Keenetic'),wan:await source('VWARD · Интернет'),feed:await page.locator('#logBox').innerText()};
  observations.push(x);console.log(JSON.stringify(x));return x;
 }
 try{
  await page.goto(base+'/logs');await page.locator('#panelApp').waitFor({state:'visible'});
  await page.locator('[data-act=log-show]').click();await page.getByText('native-old-marker',{exact:false}).first().waitFor();
  await page.locator('[data-act=log-filters]').click();const first=await capture('fresh');
  phase=1;await page.clock.setFixedTime(new Date('2026-12-27T12:05:00Z'));await page.locator('[data-act=log-show]').click();await page.getByText('wan-new-marker',{exact:false}).first().waitFor();const mixed=await capture('native stale, VWARD healthy');
  phase=2;await page.clock.setFixedTime(new Date('2026-12-27T12:06:00Z'));await page.locator('[data-act=log-show]').click();await page.locator('#logWarn').getByText(/20 секунд/).waitFor({timeout:26000});const timeout=await capture('full API timeout');
  assert.equal(calls,3);assert.deepEqual(errors,[]);
  assert.match(first.feed,/native-old-marker/);assert.match(first.feed,/wan-first-marker/);assert(!first.warn);
  assert.match(mixed.warn,/прежние записи на 2026-12-27 12:00:00/);assert.match(mixed.feed,/wan-new-marker/);assert.match(mixed.feed,/native-old-marker/);
  assert.match(timeout.feed,/native-old-marker/);assert.match(timeout.feed,/wan-new-marker/);
  assert.match(timeout.native,/12:00:00/);assert.match(timeout.native,/Снимок Keenetic не обновлён/);
  assert(!timeout.native.includes('12:05:00'),'native cache must not acquire browser refresh time');assert.match(timeout.wan,/12:05:00/);
  assert.match(timeout.warn,/Снимок Keenetic не обновлён/);assert(!/показаны записи на 12:05\b/.test(timeout.warn),'mixed source times cannot be one global freshness time');
  assert(!timeout.feed.includes('@@VWARD-SNAPSHOT'),'transport metadata is not a journal entry');
  console.log('JOURNAL_FRESHNESS_BROWSER=PASS native 12:00 retained; VWARD 12:05; 12:06 timeout; note/provenance retained');
 }finally{await ctx.close()}
}).catch(e=>{console.error(e);process.exitCode=1});
