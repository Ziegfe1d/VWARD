// Real Chromium file input, preview, confirm, persistent UI preferences; no router network.
const {withPanelBrowser}=require('./test-chromium.cjs'),fs=require('fs'),path=require('path'),assert=require('node:assert/strict');
const root=path.resolve(__dirname,'../..');const desired={theme:'dark',tabs:['wan','overview'],cardOrder:['updates','system','wan','vpn','lists','routes','ads','storage'],hiddenCards:['system'],cardView:'list',logOrder:'oldest',logCount:100,logView:'all'};
withPanelBrowser(async browser=>{for(const width of [320,390,1280]){
  const tab=await browser.newPage({viewport:{width,height:820}}),errs=[];let releaseBackup;const backupGate=new Promise(resolve=>{releaseBackup=resolve;});tab.on('pageerror',e=>errs.push(e.message));
  await tab.route('**/*',async r=>{const u=new URL(r.request().url());if(u.hostname!=='vward.fixture')return r.abort();
    if(u.pathname==='/')return r.fulfill({contentType:'text/html',body:fs.readFileSync(path.join(root,'web/index.html'))});
    if(['/assets/vward-console.css','/assets/vward-console.js'].includes(u.pathname))return r.fulfill({contentType:u.pathname.endsWith('.js')?'application/javascript':'text/css',body:fs.readFileSync(path.join(root,'web',u.pathname))});
    let j={ok:true};const a=u.searchParams.get('action');if(a==='auth')j={ok:true,enabled:false,logged_in:false};if(a==='backup-data'){await backupGate;j={ok:true,backups:[],period:'off'};}return r.fulfill({contentType:'application/json',body:JSON.stringify(j)});
  });
  await tab.goto('http://vward.fixture/#system');
  const f=tab.locator('input[data-portable-file]');await f.waitFor({timeout:6000});
  await tab.evaluate(()=>localStorage.setItem('vward-auth','secret'));
  const before=await tab.evaluate(()=>localStorage.getItem('vward-theme'));
  // Simulate the chooser opening before the slow backup response redraws its card.
  const chosen=await f.elementHandle(); releaseBackup();
  await tab.getByText('Копий пока нет',{exact:true}).waitFor();
  assert.equal(await chosen.evaluate(node=>node.isConnected),true,'file field was detached while chooser was open');
  await chosen.setInputFiles({name:'settings.json',mimeType:'application/json',buffer:Buffer.from(JSON.stringify({format:'vward-portable-settings',version:1,section:'visual',value:desired}))});
  await tab.getByRole('button',{name:'Сверить перед импортом'}).click();await tab.getByText('Предпросмотр готов. Настройки не изменены.',{exact:true}).waitFor();
  assert.equal(await tab.evaluate(()=>localStorage.getItem('vward-theme')),before);
  assert.equal(await tab.evaluate(()=>document.documentElement.scrollWidth>innerWidth+1),false,'overflow preview '+width);
  await tab.getByRole('button',{name:'Подтвердить и применить'}).click();await tab.getByText('Настройки вида сохранены.',{exact:true}).waitFor();
  assert.equal(await tab.evaluate(()=>localStorage.getItem('vward-theme')),'"dark"');assert.equal(await tab.evaluate(()=>localStorage.getItem('vward-auth')),'secret');
  assert.equal(await f.evaluate(node=>node.files.length),0,'explicit import resets the chooser');
  assert.deepEqual(errs,[]);await tab.close();console.log(width+'px PORTABLE_VISUAL_LIVE=PASS');
}}).catch(e=>{console.error(e);process.exit(1)});
