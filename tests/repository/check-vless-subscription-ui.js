#!/usr/bin/env node
// Run production render helpers, including the authentic KV / button / icon paths.
const fs = require('fs'), vm = require('vm'), assert = require('assert');
const s = fs.readFileSync(require('path').join(__dirname, '../../web/assets/vward-console.js'), 'utf8');
const part=(a,b)=>{const i=s.indexOf(a), j=s.indexOf(b,i); assert(i>=0 && j>i); return s.slice(i,j);};
const snippet = [
 part('const esc =','const dom ='),part('const num =','const fmtInt ='),part('const ICON_PATHS =','const ico ='),
 part('const ico =','\n'),part('function fmtBytes(','\n'),part('function fmtTime(','\n'),part('function ctrlRow(','\n'),
 'function dtHtml(key){return esc(key)}',
 part('function vlessSubscriptionHeader(', 'function vlessServersPanel('),
 'this.header=vlessSubscriptionHeader'
].join('\n');
const ctx={URL}; vm.runInNewContext(snippet,ctx);
const now = 1700000000000, end=now/1000+3*86400;
const a=ctx.header({title:'Финляндия',updated:now/1000,hours:24,upload:30,download:12,total:50,expire:end,
 announce:'<img src=x onerror=alert(1)> https://support.example.org/news',web:'data:text/html,test',support:'https://t.me/SupportFixture'},now);
for(const need of ['Финляндия','24 ч','42 Б / 50 Б','value="42"','<progress','До 3 дней','noopener noreferrer','referrerpolicy="no-referrer"','https://t.me/SupportFixture','&lt;img','href="https://support.example.org/news"']) assert(a.includes(need),need);
for(const bad of ['data:text/html','<img','<script','Страница провайдера'])assert(!a.includes(bad),bad);
assert(ctx.header({expire:end},now-1000).indexOf('До 3 дней')<0);
assert(ctx.header({expire:end},end*1000).includes('Истекла'));
assert(ctx.header({total:0}).includes('∞'));
assert(!ctx.header({download:52,total:0}).includes('Использовано'));
assert(!ctx.header({}).includes('<dl') && !ctx.header(null));
assert(!ctx.header({support:'https://a.example/help?token=abc',web:'javascript:location=1'}));
const panel = part('function vlessServersPanel(name)', 'async function vlessCountry(');
assert(panel.includes("allShown ? 'Проверить все серверы' : 'Проверить показанные серверы'"));
console.log('PASS: VLESS subscription UI, quotas, windows, neutral escaped text, public-only links / rel');
if(process.argv[2]) fs.writeFileSync(process.argv[2],a);
