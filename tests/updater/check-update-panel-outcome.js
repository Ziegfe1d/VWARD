'use strict';
// Run the production interaction with a deterministic clock; no waits or network.
const fs=require('fs'),vm=require('vm'),assert=require('assert/strict');
const src=fs.readFileSync(__dirname+'/../../web/assets/vward-console.js','utf8');
const code=src.slice(src.indexOf('const UPD_STEPS ='),src.indexOf('const UPDATE_OK ='));
async function test(kind){
  let now=0,out=[],html={},calls=0;
  let ctx={S:{update:{pending:{version:'0.2.0-rc.2.fix.40'}}},Date:{now:()=>now},document:{createElement:()=>({}),body:{appendChild:el=>{html[el.id]=el;el.remove=()=>delete html[el.id]}}},
    $:id=>html[id],plat:()=>({version:'old'}),render(){},updPreviewClose(){},esc:String,verHuman:String,ico:()=>'',toast:s=>out.push(s),errText:()=>'',cfg:()=>({update:{feed:'main'}}),
    setTimeout:cb=>{now+=400000;cb()},load:async()=>{},
    apiPost:async()=>{if(kind==='post-timeout'||kind==='post-lost-verified')throw Error('timeout');return {ok:true,action:'update-apply',run_id:'job1'}},
    apiGet:async name=>{calls++;if(name==='status')return {ok:true,platform:{version:'0.2.0-rc.2.fix.40'}};if(kind==='timeout'||kind==='rejoin'&&calls===1)throw Error('offline');return {phase:'INSTALLING',run:{run_id:kind==='stale'?'other':'job1',finished:kind==='rejoin'||kind==='stale',rc:0,output:''}}}
  };vm.createContext(ctx);vm.runInContext(code,ctx);
  await vm.runInContext('runLongBody("updates","update-control",{op:"apply"},"update-data","ok",()=>{})',ctx);
  if(kind==='post-lost-verified')await vm.runInContext('updRecheck()',ctx);
  const x=vm.runInContext('updOverlay',ctx);const h=(html.updOverlay||{}).innerHTML||'';
  assert(!/\d+%/.test(h),'No invented percent');
  if(kind==='rejoin'||kind==='post-lost-verified')assert(x&&x.done&&x.ok,'reconnected matching job accepted');
  else {assert(x&&!x.done,'unobserved result must not end in a terminal verdict: '+kind);assert(!/не установлено|Прежняя версия работает|Обновление установлено/.test(h));}
  console.log(kind,'PASS');
}
const feedback={};vm.createContext(feedback);vm.runInContext(code,feedback);
for (const rc of [20,30,31,33]) {
  const message=vm.runInContext('updRc('+rc+')',feedback);
  assert(!/Файлы VWARD не менялись|установится в назначенное время/i.test(message),'Do not infer file state or a schedule from code '+rc);
}
assert.match(vm.runInContext('updRc(20, "Another updater process is active")',feedback),/занят|выполняет/);
console.log('reason-specific outcome without assumed rollback or schedule PASS');
(async()=>{for(const t of ['timeout','post-timeout','post-lost-verified','stale','rejoin'])await test(t)})().catch(e=>{console.error(e);process.exit(1)});
