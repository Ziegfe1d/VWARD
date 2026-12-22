// Isolated Chromium renderer for the real panel; all network requests are fixture-only.
const {chromium}=require('playwright'),fs=require('fs'),path=require('path'),assert=require('assert');
const root=path.resolve(__dirname,'../..');
(async()=>{const browser=await chromium.launch({executablePath:process.env.CHROMIUM || '/usr/bin/chromium',headless:true});try{
 for(const width of [320,390,1280]){
  for(const sample of [null,{scope:'scoped_listener',identity:'unverified',enabled:true,total:3,blocked:2,unknown_total:3,unknown_blocked:2}]){
   const tab=await browser.newPage({viewport:{width,height:820}});const uncaught=[];tab.on('pageerror',e=>uncaught.push(e.message));
   await tab.route('**/*',async r=>{const u=new URL(r.request().url());if(u.hostname!=='vward.fixture')return r.abort();if(u.pathname==='/')return r.fulfill({contentType:'text/html',body:fs.readFileSync(path.join(root,'web/index.html'))});
    if(['/assets/vward-console.css','/assets/vward-console.js'].includes(u.pathname))return r.fulfill({contentType:u.pathname.endsWith('.js')?'application/javascript':'text/css',body:fs.readFileSync(path.join(root,'web',u.pathname))});
    const a=u.searchParams.get('action');let j={ok:true};if(a==='auth')j={ok:true,enabled:false,logged_in:false};if(a==='status')j={ok:true,services:{components:[{id:'ads-privacy-guard',state:'on'}]}};if(a==='ads-data')j={ok:true,component_enabled:true,filter_metrics:sample,counts:{blocked:888,review:0,allow:0},sources:[],recent:[]};return r.fulfill({contentType:'application/json',body:JSON.stringify(j)})});
   await tab.goto('http://vward.fixture/#ads');const label=sample?'Устройство не определено':'Источник запроса не подтверждён';await tab.getByText(label,{exact:true}).first().waitFor({timeout:6000});const text=await tab.locator('#content').innerText();assert(text.includes('Домены в списке блокировки'));if(sample){assert(text.includes('2 из 3'));assert(text.includes('VWARD DNS отвечает'));assert(!text.includes('Фильтр не подключён'));assert(!text.includes('888 из'));}else{assert.equal(await tab.getByText('Устройство не определено',{exact:true}).count(),0);}const over=await tab.evaluate(()=>document.documentElement.scrollWidth>innerWidth+1);assert(!over,'overflow '+width);assert.deepEqual(uncaught,[]);await tab.close();console.log(width+'px '+(sample?'observed':'unavailable')+' PASS')
  }
 }
}finally{await browser.close()}})().catch(e=>{console.error(e.message);process.exit(1)});
