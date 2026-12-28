#!/usr/bin/env node
const fs=require('fs'),vm=require('vm'),assert=require('assert'),path=require('path');
const src=fs.readFileSync(process.env.VWARD_TEST_JS||path.resolve(__dirname,'../../web/assets/vward-console.js'),'utf8');
const begin=src.indexOf('let ENTWARE_CHECK = null;'),end=src.indexOf('function partRow(',begin);
assert(begin>=0&&end>begin,'no explicit diagnostic section');
let resolve,reads=0;
const ctx={current:'u-opkg',render(){},apiGet:a=>{assert.equal(a,'entware-check');reads++;return new Promise(r=>resolve=r);},
  errText:x=>x.error,esc:String,kv:rows=>JSON.stringify(rows),btn:(...args)=>args.join(' '),panel:(title,body)=>title+' '+body,Date,Promise,console};
vm.createContext(ctx);vm.runInContext(src.slice(begin,src.indexOf('// partRow PART:',begin)),ctx);
(async()=>{
  assert.match(vm.runInContext('entwareIntegrityPanel()',ctx),/Проверить целостность/);assert.equal(reads,0);
  const first=vm.runInContext('entwareIntegrityRun()',ctx);vm.runInContext('entwareIntegrityRun()',ctx);assert.equal(reads,1);
  resolve({ok:true, files:[
      {file:'bin/jq',state:'different_reference'},{file:'lib/libc.so.6',state:'matches_reference'},
      {file:'bin/curl',state:'reference_unknown'}]});
  await first;const html=vm.runInContext('entwareIntegrityPanel()',ctx);
  assert.match(html,/отличается от эталона/i);assert.match(html,/совпадает с эталоном/i);assert.match(html,/не подтверждён/i);
  assert.doesNotMatch(html,/повреждён|исправлено|в норме/i);
  assert.equal(reads,1);
  console.log('ENTWARE_EXPLICIT_UI_TRUTHFUL PASS');
})().catch(e=>{console.error(e);process.exit(1)});
