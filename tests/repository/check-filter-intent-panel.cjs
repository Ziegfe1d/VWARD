// Genuine panel renderer, only local request/response fixtures. No router calls.
const {chromium}=require('playwright'),fs=require('fs'),path=require('path'),assert=require('assert');
const root=path.resolve(__dirname,'../..');
(async()=>{const browser=await chromium.launch({executablePath:process.env.CHROMIUM || '/usr/bin/chromium',headless:true});
try{for(const width of [320,390,1280]){
 const page=await browser.newPage({viewport:{width,height:820}}), writes=[],errors=[],digest='1'.repeat(64);let reads=0,mode='off',revision='none';
 page.on('pageerror',e=>errors.push(e.message));
 await page.route('**/*',async r=>{const u=new URL(r.request().url());if(u.hostname!=='vward.fixture')return r.abort();
  if(u.pathname==='/')return r.fulfill({contentType:'text/html',body:fs.readFileSync(path.join(root,'web/index.html'))});
  if(['/assets/vward-console.css','/assets/vward-console.js'].includes(u.pathname))return r.fulfill({contentType:u.pathname.endsWith('.js')?'application/javascript':'text/css',body:fs.readFileSync(path.join(root,'web',u.pathname))});
  let j={ok:true};const action=u.searchParams.get('action');
  if(action==='ads-data'&&u.searchParams.get('view')==='filter-profiles'){reads++;j={ok:true,intent:{mode,revision,prepared_generation:digest,requested_generation:mode==='on'?digest:'none',effective_state:'not_admitted',write_authorized:false},plan:{identity:'unverified',inventory_available:true,ram_mib:256,base:'hagezi-light',base_mode:'recommendation',online_devices:2,unknown_devices:1,recommendations:[{source:'native.oppo-realme',manufacturer:'realme',devices:1,coverage:'unverified',evidence:'owner_annotation',activation:'requires_client_proof'}]},offer:{approval:digest,sources:[{id:'hagezi-light',snapshot_date:'2026-12-22',bytes:2411437,url:'https://raw.githubusercontent.com/hagezi/dns-blocklists/1234/adblock/light.txt',license:'https://github.com/hagezi/dns-blocklists/blob/main/LICENSE'}]}}}
  else if(action==='ads-data')j={ok:true,component_enabled:true,counts:{blocked:33},settings:{},sources:[]};
  if(action==='status')j={ok:true,model:'Keenetic Viva KN-1913',services:{components:[{id:'ads-privacy-guard',state:'on'}]}};
  if(action==='auth')j={ok:true,enabled:false,logged_in:false};
  if(action==='ads-control'){const post=new URLSearchParams(r.request().postData());assert.equal(post.get('op'),'filter-intent');assert.equal(post.get('revision'),revision);mode=post.get('mode');revision=writes.length?'3'.repeat(64):'2'.repeat(64);writes.push(r.request().postData());}
  return r.fulfill({contentType:'application/json',body:JSON.stringify(j)})
 });
 await page.goto('http://vward.fixture/#d-sources');const open=page.getByRole('button',{name:'Подобрать фильтры',exact:true});await open.waitFor({timeout:4000});assert.equal(reads,0);await open.click();
 await page.getByText('HaGeZi Light',{exact:true}).first().waitFor({timeout:4000});assert.equal(reads,1);assert.equal(writes.length,0);
 const on=page.getByRole('button',{name:'Запросить включение',exact:true});await on.click();assert.equal(writes.length,0);
 await page.getByRole('button',{name:'Отмена',exact:true}).click();assert.equal(writes.length,0);
 await on.click();await page.getByRole('button',{name:'Подтвердить',exact:true}).click();await page.getByText('Включение запрошено. Фильтр ещё не применён.',{exact:true}).waitFor();assert.equal(writes.length,1);
 let post=new URLSearchParams(writes[0]);assert.equal(post.get('confirm'),'FILTER_INTENT_ON');assert.equal(post.get('generation'),digest);assert.equal(post.get('revision'),'none');
 await page.getByRole('button',{name:'Отменить включение',exact:true}).click();await page.getByRole('button',{name:'Подтвердить',exact:true}).click();await on.waitFor();assert.equal(writes.length,2);
 post=new URLSearchParams(writes[1]);assert.equal(post.get('generation'),'none');assert.equal(post.get('confirm'),'FILTER_INTENT_OFF');assert.equal(post.get('revision'),'2'.repeat(64));
 assert.deepEqual(errors,[]);assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth+1),false);await page.close();console.log(width+'px explicit shared intent, cancel, CAS and truthful pending state PASS');
}}finally{await browser.close()}})().catch(e=>{console.error(e.message);process.exit(1)});
