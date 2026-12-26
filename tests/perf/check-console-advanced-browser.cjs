/* Chromium exercises the real Panel bundle with isolated, explicit API responses.
   Never a substitute for the CGI tests or Keenetic transport verification. */
const {chromium}=require('playwright');
const fs=require('node:fs'), path=require('node:path'), assert=require('node:assert/strict');
const root=path.resolve(__dirname,'../..');
const read=f=>fs.readFileSync(path.join(root,f));
const origin='http://192.168.10.1:8088';
const deny=[];
const fake={
  auth:{ok:true,enabled:true,logged_in:true,login:'admin',session_hours:12,devices_only:false,device:{state:'registered'},keendns_editable:true,keendns_host:'',keendns_proxy:'',keendns_epoch:'0'},
  status:{ok:true, platform:{version:'0.2.0-rc.2.fix.40.2',last_sequence:2026122601},profile:{lan_address:'192.168.10.1',tunnel_interface:'OpkgTun0'},router:{model:'KN-1913',version:'5.1.10'},storage:{free_kb:1000,total_kb:2000},wg:{interfaces:[{name:'OpkgTun0',connected:true},{name:'OpkgTun1',connected:true}]},parts:{agents:{network:'Сеть'}},services:{}},
  'config-data':{ok:true, writable:true,route:{},update:{feed:'dev',check_interval_seconds:900},agents:{mode:{network:'watch'}}},
  'security-data':{ok:true,listener:{address:'192.168.10.1',port:8088}},
  'route-data':{ok:true, media_dns:{state:'resolver_unavailable'},auto_dns:{state:'recovering'},ip:{index:[],active:[],managed_routes:0},adaptive:{}},
  'ai-data':{ok:true,services:[],smartdns:{catalog:{ok:true,servers:[]},server_rows:[],alive:'no',keenetic:1}},
  'services-data':{ok:true,enabled:[],services:[]}, 'lists-data':{ok:true,lists:[]}, 'update-data':{ok:true,allowed:{check:true},pending:{}},'ext-update-data':{ok:true}, 'backup-data':{ok:true,items:[]},
  'tunnel-quality':{ok:true}, 'notes':{ok:true,items:[]}
};
(async()=>{
 const browser=await chromium.launch({executablePath:process.env.CHROMIUM || '/usr/bin/chromium',headless:true,args:['--no-sandbox','--disable-dev-shm-usage']});
 let count=0;
 try{
 for(const width of [320,390,1280]){
  const context=await browser.newContext({viewport:{width,height:900}});
  const page=await context.newPage();const errors=[];
  page.on('pageerror',e=>errors.push(String(e)));
  const auth={...fake.auth}, posts=[];
  await page.route('**/*',async r=>{
    const u=new URL(r.request().url());
    if(u.origin!==origin){deny.push(u.origin);return r.abort();}
    if(u.pathname==='/assets/vward-console.js')return r.fulfill({contentType:'application/javascript',body:read('web/assets/vward-console.js')});
    if(u.pathname==='/assets/vward-console.css')return r.fulfill({contentType:'text/css',body:read('web/assets/vward-console.css')});
    if(u.pathname.includes('/cgi-bin/api.cgi')){
      let act=u.searchParams.get('action');
      if(r.request().method()==='POST'){
        const data=Object.fromEntries(new URLSearchParams(r.request().postData()));posts.push({act,...data});
        if(act==='auth'&&data.op==='keendns-set'){assert.equal(data.epoch,auth.keendns_epoch);auth.keendns_host=data.name;auth.keendns_epoch=String(+auth.keendns_epoch+1);}
        if(act==='auth'&&data.op==='keendns-off'){assert.equal(data.epoch,auth.keendns_epoch);auth.keendns_host='';auth.keendns_epoch=String(+auth.keendns_epoch+1);}
        return r.fulfill({contentType:'application/json',body:JSON.stringify({ok:true})});
      }
      return r.fulfill({contentType:'application/json',body:JSON.stringify(act==='auth'?auth:fake[act]||{ok:true})});
    }
    return r.fulfill({contentType:'text/html',body:read('web/index.html')});
  });
  async function go(url){
    await page.goto(origin+url);await page.locator('#panelApp').waitFor({state:'visible'});
    await page.locator('#content').waitFor({state:'visible'});
  }
  async function folded(title){
    const sel=page.locator('button[data-fold]').filter({hasText:''});
    const item=page.locator('button[data-fold$="|'+title+'"]');
    await item.waitFor({state:'visible'});
    assert.equal(await item.getAttribute('aria-expanded'),'false',title);
    await item.click(); assert.equal(await item.getAttribute('aria-expanded'),'true',title);
    await item.click(); assert.equal(await item.getAttribute('aria-expanded'),'false',title);
    const horizontal=await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth+2);
    assert.equal(horizontal,false,'horizontal overflow '+width+' '+title);
    count++;
  }
  await go('/domains');
  await folded('Расширенные');
  await page.locator('#searchBtn').click();
  await page.locator('#searchInput').fill('IP-категории');
  await page.locator('[data-go="routes"][data-key="IP-категории"]').click();
  assert.equal(await page.locator('button[data-fold$="|Расширенные"]').getAttribute('aria-expanded'),'true');
  await page.locator('#content [data-key="IP-категории"]').waitFor({state:'visible'});
  count++;
  await go('/ai');await folded('Расширенные · Прежний DoH');
  await go('/vpn');await folded('Расширенные · Резервный туннель');await folded('Расширенные · История VPN');
  await go('/system');await folded('Расширенные');
  await page.locator('[data-go="d-about"]').click();
  await page.locator('#content').getByText('Лицензии',{exact:true}).waitFor();
  await page.locator('#content').getByText('Xray-core',{exact:true}).waitFor();
  count++;
  await go('/system/vward');await folded('Расширенные');
  await go('/settings');await folded('Расширенные');
  const field=page.locator('[data-form="keendns-set"] [name=name]');
  await field.fill('vward.home.keenetic.pro');
  await page.locator('[data-form="keendns-set"] button[type=submit]').click();
  assert.equal(posts.filter(p=>p.act==='auth'&&p.op==='keendns-set').length,0);
  await page.locator('[data-act=confirm-yes]').click();
  await page.waitForFunction(()=>document.querySelector('[data-key="Имя KeenDNS"]')?.textContent.includes('vward.home.keenetic.pro'));
  assert.equal(posts.filter(p=>p.act==='auth'&&p.op==='keendns-set').length,1);
  assert.equal(posts.find(p=>p.op==='keendns-set').confirm,'CONSOLE_KEENDNS_SET');
  assert.equal(new URL(page.url()).origin,origin);
  await page.locator('[data-confirm=keendns-off]').click();await page.locator('[data-act=confirm-yes]').click();
  await page.waitForFunction(()=>document.querySelector('[data-key="Имя KeenDNS"]')?.textContent.includes('не задано'));
  assert.equal(posts.filter(p=>p.act==='auth'&&p.op==='keendns-off').length,1);
  count++;
  assert.deepEqual(errors,[]);
  await context.close();
 }
 assert.deepEqual(deny,[]);
 console.log('CONSOLE_ADVANCED_BROWSER=PASS cases='+count+' widths=320,390,1280');
 }finally{await browser.close()}
})().catch(e=>{console.error(e);process.exitCode=1});
