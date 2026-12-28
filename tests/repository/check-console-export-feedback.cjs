#!/usr/bin/env node
const fs=require('fs'), vm=require('vm'), assert=require('assert'), path=require('path');
const src=fs.readFileSync(process.env.VWARD_TEST_JS||path.resolve(__dirname,'../../web/assets/vward-console.js'),'utf8');
const css=fs.readFileSync(process.env.VWARD_TEST_CSS||path.resolve(__dirname,'../../web/assets/vward-console.css'),'utf8');
const a=src.indexOf("else if (a === 'log-save')"), b=src.indexOf("\n});",a);
const branch=src.slice(a,b).replace(/^else if/,'if');
const helperStart=src.indexOf('let LOGSAVE = null;'),helperEnd=helperStart<0? -1:src.indexOf('async function loadLogOnce',helperStart);
let calls=[],downloaded=[],messages=[],pending=[],paints=0;
const buttons=[{disabled:false,setAttribute(){},removeAttribute(){}},{disabled:false,setAttribute(){},removeAttribute(){}}];
const ctx={a:'log-save-all',logTab:'wan',today:()=> '2026-12-27',toast:(...args)=>messages.push(args),
  popup:n=>{messages.push([n.title,n.sev]);return ()=>{};},render(){paints++},document:{querySelectorAll:()=>buttons},current:'logs',
  logFull:tab=>{calls.push(tab);return new Promise((resolve,reject)=>pending.push({resolve,reject}));},
  download:(...args)=>downloaded.push(args),Promise,console};
vm.createContext(ctx);
if(helperStart>=0)vm.runInContext(src.slice(helperStart,helperEnd),ctx);
(async()=>{
  vm.runInContext(branch,ctx);vm.runInContext(branch,ctx);
  ctx.a='log-save';vm.runInContext(branch,ctx);
  assert.deepStrictEqual(calls,['all'],'multiple export taps must not launch overlapping exports');
  assert(buttons.every(b=>b.disabled),'export actions should be disabled while pending');
  pending[0].resolve('[VWARD · VPN] Журнал недоступен: лимит времени выгрузки.\nvalid history');await new Promise(r=>setImmediate(r));
  assert.equal(downloaded.length,1);assert.match(downloaded[0][0],/^keenetic-vward-/);
  assert(buttons.every(b=>!b.disabled),'export actions must recover after completion');assert.equal(paints,0,'export should not redraw journal or lose search focus');
  assert(messages.some(x=>x[1]==='warn'&&x[0].includes('частично')),'partial file must be announced as partial');
  ctx.a='log-save';vm.runInContext(branch,ctx);
  assert.equal(calls[1],'wan');pending[1].reject(new Error('timeout'));await new Promise(r=>setImmediate(r));
  assert.equal(downloaded.length,1);assert(messages.some(x=>x[1]==='err'&&x[0].includes('timeout')));
  vm.runInContext(branch,ctx);assert.equal(calls.length,3,'failed export must re-enable retry');
  const loading=css.match(/\.log-wait\{([^}]+)\}/)[1];
  assert(/display:flex/.test(loading)&&/align-items:center/.test(loading)&&/justify-content:center/.test(loading),'loading row lacks centering');
  console.log('EXPORT_NO_DUPLICATES_AND_FEEDBACK PASS');
})().catch(e=>{console.error(e);process.exit(1)});
