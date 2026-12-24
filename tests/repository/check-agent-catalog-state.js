'use strict';
// Actual row guard, not a surrogate. Old/partial status is not a running component.
const fs=require('node:fs'),assert=require('node:assert/strict');
const js=fs.readFileSync('web/assets/vward-console.js','utf8');
const src=js.slice(js.indexOf('const agentRowShown ='),js.indexOf('// «Действия агентов»'));
let state={}, legacy=false;
const visible=Function('st','partHidden','legacyAdsPresent',src+'; return agentRowShown')(
  ()=>state, id=>(state.parts?.hidden||[]).includes(id), ()=>legacy);
assert.equal(visible(undefined),true); assert.equal(visible('agh'),false);
for (const part of ['memory-watch','repair']) {
  state={}; assert.equal(visible(part),false);
  state={parts:{hidden:[part]},services:{extras:{all:true}}}; assert.equal(visible(part),false);
  state={parts:{hidden:[]},services:{extras:{on:[]}}}; assert.equal(visible(part),false);
  state={parts:{hidden:[]},services:{extras:{on:[part]}}}; assert.equal(visible(part),true);
}
legacy=true;assert.equal(visible('agh'),true);
console.log('AGENT_CATALOG_OBSERVED=PASS');
const slice=js.slice(js.indexOf('const modePrev ='),js.indexOf('// Reference scenarios.'));
const modes=Function('cfgOk','esc',slice+'; return [agentGroupMode, modeSlider]')(()=>true,String);
assert.equal(modes[0]([['network'],['components']],{network:'watch',components:'act'}),'mixed');
for(const v of ['watch','act']) assert.equal(modes[0]([['network'],['components']],{network:v,components:v}),v);
let m=modes[1]('all','mixed','Режим всех агентов');
assert(!m.includes('aria-checked="true"') && !m.includes('<i class="seg-thumb"'));
console.log('AGENT_GLOBAL_MIXED=PASS');
