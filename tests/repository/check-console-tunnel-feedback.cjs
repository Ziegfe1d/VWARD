#!/usr/bin/env node
const fs=require('fs'),vm=require('vm'),assert=require('assert'),path=require('path');
const src=fs.readFileSync(process.env.VWARD_TEST_JS||path.resolve(__dirname,'../../web/assets/vward-console.js'),'utf8');
const start=src.indexOf('const TUNBUSY ='),end=src.indexOf('// KeeneticOS 5.2',start);
const code=src.slice(start,end);
let reads=[],popups=[],requests=[],resolvePreview;
const ctx={current:'t-OpkgTun0',S:{errors:{},cached:{},loadedAt:{}},render(){},
  apiPost:async(_,fields)=>{requests.push(fields);if(fields.op==='adoption-preview')return new Promise(r=>resolvePreview=r);throw new Error('роутер не ответил за 20 секунд');},
  popup:n=>popups.push([n.sev,n.title]),toast:(msg,sev)=>popups.push([sev||'ok',msg]),errText:()=> 'принадлежность туннеля не подтверждена. Настройки не изменены',
  load:(key)=>new Promise(r=>reads.push(r)),st:()=>({}),tunOff:()=>false,isTrue:x=>x===true,
  Date,Promise,console,setTimeout};
vm.createContext(ctx);
vm.runInContext(code,ctx);
const a=src.indexOf("else if (a === 'last-vless-preview')"), b=src.indexOf("else if (a === 'tunnel-delete')",a);
const branch=src.slice(a,b).replace(/^else if/,'if');
(async()=>{
 let p=vm.runInContext("tunnelState('restart','OpkgTun0')",ctx);
 await new Promise(r=>setImmediate(r));
 assert(!vm.runInContext("TUNBUSY.OpkgTun0",ctx),'restart spinner survives failed POST while slow readback pending');
 assert(popups.some(n=>n[0]==='warn'&&n[1].startsWith('Не выполнено')),'refusal not visible before readback');
 reads.splice(0).forEach(r=>r());await p;
 ctx.a='last-vless-preview';ctx.t={dataset:{name:'OpkgTun0'}};
 vm.runInContext(branch,ctx);vm.runInContext(branch,ctx);
 assert.equal(requests.filter(x=>x.op==='adoption-preview').length,1,'duplicate ownership preview');
 resolvePreview({ok:false,error:'adoption_unverified'});await new Promise(r=>setImmediate(r));
 assert(popups.some(n=>n[0]==='warn'&&n[1].includes('принадлежность туннеля')),'ownership refusal displayed as success');
 assert(!ctx.S.vlessLast.ok,'failed preview must never authorize pause');
 // A restart acknowledgement is not proof of a working connection. The only
 // available status here is stale, so no success may be returned to site repair.
 let clock=100000;ctx.Date={now:()=>clock};ctx.setTimeout=(fn,ms)=>{clock+=ms;fn();};
 ctx.apiPost=async(_,fields)=>({ok:true});ctx.load=async()=>{};
 ctx.S.cached.status=true;ctx.S.loadedAt.status=1;
 ctx.st=()=>({wg:{interfaces:[{name:'OpkgTun0',connected:true}]}});
 const unconfirmed=await vm.runInContext("tunnelState('restart','OpkgTun0')",ctx);
 assert(!unconfirmed.ok && unconfirmed.acknowledged===true,'restart ack + stale connected flag presented as success');
 assert(!vm.runInContext('TUNUP.OpkgTun0',ctx),'unverified restart left connection spinner');
 assert(src.includes('|| !!TUNBUSY[t.name] || !!TUNUP[t.name]'),'row switch remains enabled during verification');
 assert(src.includes('|| !!TUNBUSY[name] || !!TUNUP[name]'),'detail switch remains enabled during verification');
 console.log('TUNNEL_REFUSAL_AND_PENDING PASS');
})().catch(e=>{console.error(e);process.exit(1)});
