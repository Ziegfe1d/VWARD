#!/usr/bin/env python3
"""Portable list export/import preview: projection, format, bounds and integration."""
import subprocess
from pathlib import Path

src = (Path(__file__).resolve().parents[2] / "web/assets/vward-console.js").read_text()
start = src.index("// Portable settings v1 preview:")
end = src.index("function portableBackups()", start)
assert "portableBackups() + resultBox('backup')" in src
assert "apiGet('list-data', { name })" in src and "apiGet('lists-data', { view: 'summary' })" in src
assert 'disabled>Применить' in src and 'file.size > PORTABLE_LIMIT' in src
script = src[start:end] + """
const assert = require('node:assert/strict');
const valid = {format:PORTABLE_KIND,version:1,list:{name:'domain-list2',include:['example.com'],exclude:['mail.example.com']}};
const wire = portableFromRouter('domain-list2', {...valid.list, ok:true, description:'private', token:'secret',
  route:'OpkgTun0', addresses:['192.0.2.3']},1);
assert.deepEqual(portableParse(wire),valid);
for (const secret of ['private','secret','OpkgTun0','192.0.2.3']) assert(!wire.includes(secret));
const invalid = [
  {...valid, version:2}, {...valid, token:'secret'}, {...valid,list:{...valid.list,route:'VPN'}},
  {...valid,list:{...valid.list,name:'AdaptiveAuto'}}, {...valid,list:{...valid.list,name:'../config'}},
  {...valid,list:{...valid.list,include:['https://example.com/']}},
  {...valid,list:{...valid.list,include:['192.0.2.3']}},
  {...valid,list:{...valid.list,include:['a.example','a.example']}},
  {...valid,list:{...valid.list,include:Array.from({length:1001},(_,i)=>'n'+i+'.example')}},
];
for (const bad of invalid) assert.throws(()=>portableParse(JSON.stringify(bad)));
const duplicate = '{"token":null,"token":"secret",' + JSON.stringify(valid).slice(1);
assert.throws(()=>portableParse(duplicate));
assert.throws(()=>portableParse('{"version":2,'+JSON.stringify(valid).slice(1)));
assert.throws(()=>portableParse(' '.repeat(PORTABLE_LIMIT+1)));
assert.throws(()=>portableFromRouter('another',{...valid.list,ok:true}));
assert.throws(()=>portableFromRouter('domain-list2',{...valid.list,ok:false}));
assert.throws(()=>portableFromRouter('domain-list2',{...valid.list,ok:true,include:null},1));
assert.throws(()=>portableFromRouter('domain-list2',{...valid.list,ok:true},2));
console.log('CONSOLE_PORTABLE_LIST=PASS');
"""
subprocess.run(["node", "-e", script], check=True)
