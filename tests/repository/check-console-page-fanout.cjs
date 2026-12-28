#!/usr/bin/env node
// Run exact production page refresh with controlled slow loaders; no router.
const fs=require('fs'), vm=require('vm'), assert=require('assert'), path=require('path');
const src=fs.readFileSync(process.env.VWARD_TEST_JS||path.resolve(__dirname,'../../web/assets/vward-console.js'),'utf8');
const start=src.indexOf('async function refreshPage('), end=src.indexOf('// The open journal follows',start);
const a=src.indexOf('/* ---------- Загрузка страницы ----------'), b=src.indexOf('async function refreshPage(',a);
const scheduler=src.slice(a,b).replace(/document\.addEventListener\('focusout',[\s\S]*?\n\}\);/,'');
let active=0,peak=0,started=[],pending=[];
const ctx={current:'overview',panelLocked:false,DATA_FOR:id=>id==='overview'?['status','route','adsOverview','adsstats','listsOverview','awgOverview','tq','update']:['status','security','config'],
  S:{}, inflight:{},resourceRequestKey:k=>k,freshResource:()=>false,
  load:k=>{active++;peak=Math.max(peak,active);started.push(k);return new Promise(r=>pending.push(()=>{active--;r();}));},
  document:{hidden:false,body:{classList:{add(){},remove(){}}}}, setTimeout(){},Date,Promise,Set,console,requestAnimationFrame(){},
  editing:false};
vm.createContext(ctx);
vm.runInContext(scheduler+src.slice(start,end),ctx);
(async()=>{
  const p=vm.runInContext('refreshPage(false)',ctx);
  await new Promise(r=>setImmediate(r));
  assert(peak<=3,'cold overview started '+peak+' simultaneous background loads');
  const before=vm.runInContext('pageReadQueue.length',ctx);const duplicate=vm.runInContext('refreshPage(false,true)',ctx);
  assert.equal(vm.runInContext('pageReadQueue.length',ctx),before,'duplicate polling queued more work');
  ctx.current='wan';
  const q=vm.runInContext('refreshPage(false)',ctx);
  assert(vm.runInContext('pageReadQueue.every(j=>j.id===current)',ctx),'departed-page requests were not pruned immediately');
  await new Promise(r=>setImmediate(r));
  for(let n=0;n<50 && pending.length;n++){pending.shift()();await new Promise(r=>setImmediate(r));}
  await Promise.all([p,q,duplicate]);
  assert(peak<=3,'navigation peak '+peak);
  assert(!started.includes('adsstats'),'abandoned queued resource started after navigation');
  assert(started.includes('security')&&started.includes('config'),'new page lost resources');
  console.log('PAGE_FANOUT_AND_NAVIGATION PASS',peak,started.join(','));
})().catch(e=>{console.error(e);process.exit(1)});
