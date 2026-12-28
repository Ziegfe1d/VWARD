#!/usr/bin/env node
const fs=require('fs'),vm=require('vm'),assert=require('assert'),path=require('path');
const src=fs.readFileSync(process.env.VWARD_TEST_JS||path.resolve(__dirname,'../../web/assets/vward-console.js'),'utf8');
const start=src.indexOf('function partPill(p)'),end=src.indexOf('\n  if (p.id === \'vless\'',start);
const ctx={S:{status:{},route:{media_dns:{state:'resolver_unavailable'},auto_dns:{state:'recovering'}},cached:{},errors:{},loadedAt:{route:Date.now()}},
  dnsMode:()=>'',KEY_TTL:{route:55},CS:{bad:['crit','Не работает'],installed:['off','Установлен'],works:['ok','Работает'],unknown:['warn','Нет данных'],none:['off','Не установлен']},Date};
vm.createContext(ctx);vm.runInContext(src.slice(start,end)+'\n}',ctx);
const pill=()=>Array.from(vm.runInContext("partPill({id:'vward-dns',installed:true})",ctx));
assert.deepStrictEqual(pill(),['crit','Не отвечает']);
ctx.S.route.media_dns.state='recovering'; assert.deepStrictEqual(pill(),['warn','Восстановление']);
ctx.S.route.media_dns.state='ready';ctx.S.route.auto_dns.state='idle';assert.deepStrictEqual(pill(),['ok','Работает']);
ctx.S.errors.route='timeout';assert.deepStrictEqual(pill(),['off','Установлен']);
ctx.S.errors.status='timeout';assert.deepStrictEqual(pill(),['warn','Нет данных']);
console.log('DNS_AVAILABILITY_TRUTHFUL PASS');
