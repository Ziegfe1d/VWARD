#!/usr/bin/env python3
"""The real portable preview UI sends an advisory request, never a write."""
import subprocess
import re
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
source = (ROOT / "web/assets/vward-console.js").read_text()
start = source.index("// Portable settings v1 preview:")
end = source.index("function backupPanel()", start)
maturity = re.search(r"^function maturityTag\(state\) \{.*?^\}\n", source, re.M | re.S).group()
fixtures = r"""
const assert = require('node:assert/strict');
const API = '/cgi-bin/api.cgi';
const esc = x => String(x).replace(/</g, '&lt;');
const btn = (action, icon, label, style, state) => '<button data-act="' + action + '"' + state + '>' + label + '</button>';
function render() {}
const requests = [];
const apiGet = async (action, value) => {
  requests.push({action, value});
  return {ok:true,names:['manual','manual','AdaptiveAuto','bad/name']};
};
const apiJson = async r => r;
let nextReply = null, pending = null;
async function apiFetch(url, args) {
  requests.push({url, args});
  return pending ? pending : nextReply;
}
"""
scenarios = r"""
const input = {
  format:PORTABLE_KIND, version:1, list:{name:'one',include:['new.example'],exclude:[]}
};
const file = { size:200, text:async()=>JSON.stringify(input) };
const correct = {ok:true,target:'manual',add:{include:['new.example'],exclude:[]},write_authorized:false};
(async()=>{
  await portablePreviewFile(file);
  assert.equal(requests.length, 0);
  assert.match(portableBackups(), /data-act="portable-plan-targets"/);
  assert.match(portableBackups(), /<span class="tag preview">Предпросмотр<\/span>/);
  await portablePlanTargets();
  assert.equal(requests.length, 1);
  assert.equal(requests[0].action, 'portable-list');
  assert.deepEqual(portableState.targetNames, ['manual']);
  assert.match(portableBackups(), /data-portable-target/);
  await portablePlanTarget('unlisted');
  assert.equal(requests.length, 1);
  nextReply = correct;
  await portablePlanTarget('manual');
  assert.equal(requests.length, 2);
  assert.equal(requests[1].url, API+'?action=portable-list-plan');
  assert.equal(requests[1].args.method, 'POST');
  assert.equal(requests[1].args.headers['X-VWARD-Request'],'console');
  assert.equal(requests[1].args.headers['Content-Type'],'application/json');
  assert.deepEqual(JSON.parse(requests[1].args.body), {target:'manual',source:JSON.stringify(input)});
  assert.match(portableBackups(), /new\.example/);
  assert.match(portableBackups(), /portable-prepare-import/);
  assert.doesNotMatch(portableBackups(), /portable-confirm-import/);
  nextReply = {...correct,write_authorized:true};
  await portablePlanTarget('manual');
  assert(!portableState.plan);
  nextReply = {...correct,target:'wrong'};
  await portablePlanTarget('manual');
  assert(!portableState.plan);
  let resolve;
  pending = new Promise(ok => { resolve=ok; });
  const old = portablePlanTarget('manual');
  await portablePreviewFile({size:200,text:async()=>JSON.stringify({...input,list:{...input.list,name:'two'}})});
  resolve(correct);
  await old;
  assert(!portableState.plan && portableState.preview.list.name==='two');
  assert(requests.every(r=>r.action==='portable-list' || r.url.endsWith('action=portable-list-plan')));
  pending=null;await portablePlanTargets();nextReply=correct;await portablePlanTarget('manual');
  nextReply={ok:true,result:'preview',token:'a'.repeat(64),add:correct.add};
  await portablePrepareOrApply(false);
  assert.match(portableBackups(),/portable-confirm-import/);
  assert.equal(JSON.parse(requests.at(-1).args.body).confirm,'');
  nextReply={ok:true,result:'changed'};await portablePrepareOrApply(true);
  assert.equal(JSON.parse(requests.at(-1).args.body).confirm,'a'.repeat(64));
  assert.match(portableBackups(),/Список сохранён/);
  assert.doesNotMatch(portableBackups(),/Список и маршрут не изменены/);
  const consumed=requests.length;await portablePrepareOrApply(true);assert.equal(requests.length,consumed);
  nextReply=correct;await portablePlanTarget('manual');
  nextReply={ok:true,result:'preview',token:'b'.repeat(64),add:{include:['different.example'],exclude:[]}};
  await portablePrepareOrApply(false);assert(!portableState.plan);

  console.log('PORTABLE_IMPORT_PREVIEW_UI=PASS');
})().catch(e=>{console.error(e); process.exit(1);});
"""
subprocess.run(["node", "-e", fixtures + maturity + source[start:end] + scenarios], check=True)
