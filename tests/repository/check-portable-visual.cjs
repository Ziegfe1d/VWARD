// Actual production validation/write functions, isolated localStorage and live-state variables.
const assert=require('node:assert/strict'),fs=require('node:fs'),path=require('node:path'),vm=require('node:vm');
const src=fs.readFileSync(path.resolve(__dirname,'../../web/assets/vward-console.js'),'utf8');
const piece=src.slice(src.indexOf('const PORTABLE_VISUAL_KEYS'),src.indexOf('async function portableSettingsExport'));
const values=new Map([['vward-theme','"system"'],['vward-auth','secret'],['vward-cache-route','private']]);
let fail=null;const ctx={console,assert,localStorage:{getItem:k=>values.get(k)??null,setItem:(k,v)=>{if(k===fail){fail=null;throw Error('quota');}values.set(k,v);},removeItem:k=>values.delete(k)}};
vm.createContext(ctx);vm.runInContext(`const PAGES=[{id:'overview'},{id:'wan'},{id:'logs'}],TAB_MAX=4,CARD_IDS=['system','updates'],LOG_STEPS=[50,100,200],PORTABLE_SECTIONS={visual:'View'}; const portableKeys=(o,k)=>o&&Object.keys(o).length===k.length&&k.every(x=>Object.prototype.hasOwnProperty.call(o,x));let theme='system',tabIds=['overview'],cardOrder=['system','updates'],hiddenCards=[],cardView='grid',logNewest=true,logN=50,logImportant=true;function applyTheme(){};${piece};globalThis.api={portableVisualCurrent,portableVisualSnapshot,portableVisualWrite,portableSettingsValidate};`,ctx);
const a=ctx.api,desired={theme:'dark',tabs:['wan','overview'],cardOrder:['updates','system'],hiddenCards:['system'],cardView:'list',logOrder:'oldest',logCount:100,logView:'all'};
const snap=a.portableVisualSnapshot();assert.equal(a.portableSettingsValidate({format:'vward-portable-settings',version:1,section:'visual',value:desired}).value,desired);
assert.throws(()=>a.portableSettingsValidate({format:'vward-portable-settings',version:1,section:'visual',value:{...desired,secret:'token'}}));
assert.throws(()=>a.portableVisualWrite({...desired,tabs:['unknown']},snap));
assert.throws(()=>a.portableVisualWrite({...desired,cardOrder:['system','system']},snap));
assert.equal(values.get('vward-theme'),'"system"');
values.set('vward-theme','"light"');assert.throws(()=>a.portableVisualWrite(desired,snap));values.set('vward-theme','"system"');
fail='vward-card-view';assert.throws(()=>a.portableVisualWrite(desired,snap));assert.equal(JSON.stringify(a.portableVisualSnapshot()),JSON.stringify(snap));
a.portableVisualWrite(desired,snap);assert.equal(JSON.stringify(a.portableVisualCurrent()),JSON.stringify(desired));assert.equal(values.get('vward-auth'),'secret');assert.equal(values.get('vward-cache-route'),'private');
assert.equal(values.get('vward-theme'),'"dark"');assert.equal(values.get('vward-card-view'),'"list"');console.log('PORTABLE_VISUAL=PASS (validation, stale preview, write rollback, live state, secret exclusions)');
