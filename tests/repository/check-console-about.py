#!/usr/bin/env python3
"""Read-only, truthful application identity in the existing System layout."""
import html
import json
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
js = (ROOT / "web/assets/vward-console.js").read_text()
assert "'d-about': { title: 'О программе', parent: 'system', data: ['status'] }" in js
system = js[js.index("  system() {"):js.index("  'u-agh'() {")]
assert "['О программе', 'открыть', '', 'd-about']" in system
at=js.index("  'd-about'() {"); end=js.index("\n  },",at)+5
render=js[at:end]
harness = """
const assert = require('node:assert/strict');
let p = {}; const plat = () => p;
const panel = (h, b) => h + b;
const kv = rows => JSON.stringify(rows);
const esc = s => s.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;').replaceAll('"', '&quot;');
const render = {
""" + render + """
};
const empty = render['d-about']();
assert.ok(empty.includes('Нет данных') && !empty.includes('fixture-version'));
p = { version: 'fixture-version', last_sequence: 12345 };
const known = render['d-about']();
assert.ok(known.includes('fixture-version') && known.includes('12345'));
assert.ok(known.includes('https://github.com/Ziegfe1d/VWARD/issues/new/choose'));
console.log(JSON.stringify(known));
"""
known = json.loads(subprocess.run(["node", "-"], input=harness, text=True, capture_output=True, check=True).stdout)
assert html.unescape(re.search(r'<pre class="logbox">(.*?)</pre>', known, re.S)[1]) == (ROOT/"LICENSE").read_text()
print("CONSOLE_ABOUT=PASS route-free version and exact MIT license")
