/* Run with Node + Playwright, CHROMIUM pointing to a local Chromium executable.
 * Uses actual index/script/style, only fixture API transport. No external traffic. */
const fs = require('node:fs'), path = require('node:path'), assert = require('node:assert/strict');
const { chromium } = require('playwright');
const root = path.resolve(process.env.VWARD_TEST_ROOT || path.join(__dirname, '../..'));
const bin = process.env.CHROMIUM;
if (!bin) throw new Error('CHROMIUM executable path is required');
const current = '0.2.0-rc.2.fix.39.31', next = '0.2.0-rc.2.fix.40', seq = 2026121801;
const digest = 'a'.repeat(64);
const offer = (v=next, sequence=seq+1) => ({
  ok:true,phase:'AVAILABLE',busy:false,allowed:{check:true,apply:true},
  pending:{present:true,version:v,sequence:String(sequence),feed:'current',preview:{
    manifest_hash:digest, schema:1, package_bytes:16777216, release_notes:['Новые маршруты <img src=x onerror=alert(1)>','DNS и фильтрация'],
    components:['console','route-engine']
  }},run:{}
});
const old = { ok:true, phase:'IDLE', busy:false,allowed:{check:true,apply:false},pending:{present:false},run:{} };
const wait = ms => new Promise(r=>setTimeout(r,ms));
(async()=>{
 const browser=await chromium.launch({executablePath:bin,headless:true,args:['--no-sandbox','--disable-dev-shm-usage','--disable-background-networking','--disable-sync','--no-default-browser-check','--disable-gpu']});
 let fail=0;
 const run=async(name, fn)=>{
   if (process.env.VWARD_TEST_INVENTORY || process.env.VWARD_TEST_ONLY && !name.includes(process.env.VWARD_TEST_ONLY)) return;
   try { await fn(); console.log('PASS',name); }
   catch(e){ fail++; console.error('FAIL',name,e.stack); }
 };
 async function fixture(width, options={}){
  const c=await browser.newContext({viewport:{width,height:760},colorScheme:options.theme||'dark',serviceWorkers:'block'});
  const p=await c.newPage(), calls=[], errors=[];
  p.setDefaultTimeout(5000); p.on('pageerror', e=>errors.push(e.message));
  let data=options.data??offer(), status={ok:true,platform:{phase:'IDLE',version:current,last_sequence:seq},wan:{internet:true}}, logged=options.logged!==false;
  let delay=options.delay||0, response=200, denied=false;
  await c.route('**/*',async r=>{
   const req=r.request(), u=new URL(req.url());
   if(u.hostname!=='vward.fixture') return r.abort();
   if(u.pathname==='/assets/vward-console.js'||u.pathname==='/assets/vward-console.css'){
    return r.fulfill({contentType:u.pathname.endsWith('.js')?'application/javascript':'text/css',body:fs.readFileSync(path.join(root,'web',u.pathname))});
   }
   if(u.pathname!=='/cgi-bin/api.cgi')return r.fulfill({contentType:'text/html',body:fs.readFileSync(path.join(root,'web/index.html'))});
   const a=u.searchParams.get('action'), m=req.method(), f=new URLSearchParams(req.postData()||''); calls.push({a,m,op:f.get('op'),confirm:f.get('confirm'),logged});
   let j={ok:true}; let code=200;
   if(a==='auth'){if(m==='POST'&&f.get('op')==='login')logged=true;else if(m==='POST'&&f.get('op')==='logout')logged=false; j={ok:true,enabled:true,logged_in:logged};}
   else if(!logged||denied){code=401;j={ok:false,error:'login_required'};}
   else if(a==='status')j=status;
   else if(a==='update-data'){if(delay)await wait(delay);j=data;code=response;}
   else if(a==='security-data')j={ok:true,profile:{}};
   else if(a==='config-data')j={ok:true,writable:true,update:{feed:'dev'}};
   else if(a==='ads-data')j={ok:true,component_enabled:true,paused:false,dns_guard:{}};
   else if(a==='update-control')j={ok:false,error:'fixture_refused'};
   return r.fulfill({status:code,contentType:'application/json',body:JSON.stringify(j)});
  });
  const start=()=>p.goto('http://vward.fixture/');
  return {c,p,calls,errors,start,setData:x=>{data=x},setStatus:x=>{status=x},setDelay:x=>{delay=x},setDenied:x=>{denied=x},setResponse:x=>{response=x}};
 }
 const manifest=(f)=>f.p.locator('#updPreview');
 const has=async(f)=>manifest(f).waitFor({state:'visible'});
 const lacks=async(f)=>{await f.p.waitForTimeout(500);assert.equal(await manifest(f).isVisible(),false);};
 for(const width of [320,390,1280])await run('approved responsive dark/light '+width,async()=>{
  for(const theme of ['dark','light']){
   const f=await fixture(width,{theme});
   try{
    await f.start(); await has(f);
    const d=manifest(f);
    assert.equal(await d.getByRole('button',{name:'Позже',exact:true}).isVisible(),true);
    assert.equal(await d.getByRole('button',{name:'Обновить',exact:true}).isVisible(),true);
    assert.match(await d.innerText(),/0\.2\.0 RC2/);assert.match(await d.innerText(),/#40\.0/);
    assert.match(await d.innerText(),/16[,\.]0?\s*МБ|16 МБ/);
    assert.match(await d.innerText(),/#39\.31/);
    assert.match(await d.innerText(),/Новые маршруты <img/);
    assert.equal(await d.locator('img').count(),0);
    assert.equal(await f.p.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
    assert.equal(await d.evaluate(x=>x.scrollWidth>x.clientWidth+1),false);
    assert.equal(await f.p.evaluate(()=>document.activeElement?.textContent?.trim()),'Позже');
    if (width===390 && process.env.VWARD_SCREENSHOT_DIR) await f.p.screenshot({path:path.join(process.env.VWARD_SCREENSHOT_DIR,'preview-'+theme+'.png')});
    await f.p.keyboard.press('Tab'); assert(await d.evaluate(x=>x.contains(document.activeElement)));
    await f.p.keyboard.press('Escape'); await lacks(f);
    assert.equal(f.calls.filter(x=>x.m==='POST' && x.a!=='notes').length,0);
    await f.p.reload(); await lacks(f);
    assert.equal(f.errors.length,0,f.errors.join('; '));
   }finally{await f.c.close();}
  }
 });
 await run('invalid / absent / downgrade / cached',async()=>{
  for(const data of [old, {...offer(),ok:false},offer(current,seq),offer('0.2.0-rc.2.fix.39.30',seq+5),
    {...offer(),pending:{...offer().pending,feed:'other'}}, {...offer(),pending:{...offer().pending,feed:'unbound'}},
    {...offer(),pending:{...offer().pending,preview:null}}, {...offer(),busy:true}, {...offer(),phase:'INSTALLING'}]){
   const f=await fixture(390,{data});try{await f.start();await lacks(f);}finally{await f.c.close();}
  }
  const f=await fixture(390,{data:old,delay:1400});
  try {await f.c.addInitScript(x=>localStorage.setItem('vward-cache-update',JSON.stringify({t:Date.now(),d:x})),offer());await f.start();await lacks(f);await f.p.waitForTimeout(1600);await lacks(f);}finally{await f.c.close();}
 });
 await run('login gate / delayed response / one notice / no extra requests',async()=>{
  const f=await fixture(390,{logged:false,delay:1600});
  try{
   await f.start();await f.p.getByRole('heading',{name:'Вход в панель VWARD'}).waitFor();
   assert(f.calls.every(x=>x.a==='auth'));await lacks(f);
   await f.p.getByLabel('Логин',{exact:true}).fill('fixture');await f.p.getByLabel('Пароль',{exact:true}).fill('password');await f.p.getByRole('button',{name:'Войти',exact:true}).click();
   await f.p.locator('#panelApp').waitFor({state:'visible'}); assert.equal(await manifest(f).isVisible(),false);
   await has(f); assert.equal(f.calls.filter(x=>x.a==='update-data').length,1);
   await manifest(f).getByRole('button',{name:'Позже'}).click();await lacks(f);
   assert.equal(f.calls.filter(x=>x.a==='release-notes').length,0);
   await f.p.reload();await f.p.waitForTimeout(1900);await lacks(f);
   assert.equal(f.calls.filter(x=>x.a==='update-data').length,2);
  }finally{await f.c.close();}
 });
 await run('Update opens existing confirmation and no automatic POST',async()=>{
  const f=await fixture(390);
  try{
   await f.start();await has(f);
   await manifest(f).getByRole('button',{name:'Обновить',exact:true}).click();
   await f.p.locator('button[data-act="confirm-yes"]').waitFor({state:'visible'});
   assert.equal(f.calls.filter(x=>x.a==='update-control'&&x.m==='POST').length,0);
   await f.p.locator('button[data-act="confirm-yes"]').click();
   await f.p.waitForTimeout(700);
   assert(f.calls.some(x=>x.a==='update-control'&&x.m==='POST'&&x.op==='apply'&&x.confirm==='APPLY_UPDATE'));
  }finally{await f.c.close();}
 });
 await run('Update rejects changed/failed or unauthorized stale offer',async()=>{
  for(const mode of ['changed','error','unauthorized']){
   const f=await fixture(390);
   try {
    await f.start();await has(f);
    if(mode==='changed')f.setData(offer('0.2.0-rc.2.fix.40.1',seq+2));
    else if(mode==='error')f.setData({ok:false,error:'offline'});
    else f.setDenied(true);
    await manifest(f).getByRole('button',{name:'Обновить',exact:true}).click();await f.p.waitForTimeout(800);
    assert.equal(await f.p.locator('button[data-act="confirm-yes"]').isVisible(),false);
    assert.equal(f.calls.filter(x=>x.a==='update-control'&&x.m==='POST').length,0);
   }finally{await f.c.close();}
  }
 });
 await run('backdrop and automatic status invalidation',async()=>{
  const f=await fixture(390);
  try{
   await f.start();await has(f);await f.p.mouse.click(2,2);await lacks(f);
   assert.equal(f.calls.filter(x=>x.m==='POST'&&x.a!=='notes').length,0);
  }finally{await f.c.close();}
  const b=await fixture(390);
  try{
   await b.start();await has(b);
   b.setStatus({ok:true,platform:{phase:'INSTALLING',version:current,last_sequence:seq},wan:{internet:true}});
   // Actual existing periodic status read: do not introduce a dedicated timer.
   await b.p.locator('#updPreview').waitFor({state:'hidden',timeout:20000});
   assert.equal(b.calls.filter(x=>x.a==='update-data').length,1);
   assert(b.calls.filter(x=>x.a==='status').length>=2);
  }finally{await b.c.close();}
 });
 await run('schema2 no false package size / no fake changelog',async()=>{
  const data=offer(); data.pending.preview={manifest_hash:digest,schema:2,package_bytes:null,release_notes:[],components:['console']};
  const f=await fixture(390,{data});try{await f.start();await has(f);assert(!/МБ/.test(await manifest(f).innerText()));assert(!/Новые маршруты/.test(await manifest(f).innerText()));}finally{await f.c.close();}
 });
 // Standalone request inventory for exact baseline and candidate comparison.
 for (const [label, data] of [['no-update', old], ['offer',offer()]]) {
  const f=await fixture(390,{data});try{
   await f.start();await f.p.waitForTimeout(1100);
   console.log('REQUESTS '+label+' login',JSON.stringify(f.calls.map(x=>x.m+' '+x.a).sort()));
   if (await manifest(f).isVisible()) await manifest(f).getByRole('button',{name:'Позже'}).click();
   const n=f.calls.length;
   await f.p.locator('#tabbar [data-tab="vpn"]').click();
   await f.p.waitForTimeout(1100);assert.match(f.p.url(),/vpn/);
   console.log('REQUESTS '+label+' navigation',JSON.stringify(f.calls.slice(n).map(x=>x.m+' '+x.a).sort()));
  }finally{await f.c.close();}
 }
 await browser.close();console.log('FAILURES',fail);process.exitCode=fail?1:0;
})().catch(e=>{console.error(e);process.exitCode=2});
