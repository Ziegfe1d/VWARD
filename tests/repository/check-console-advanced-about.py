#!/usr/bin/env python3
"""Read-only About, visible warnings and preserved Advanced entry points."""
import html
import json
import re
import subprocess
from pathlib import Path

root = Path(__file__).resolve().parents[2]
js = (root / "web/assets/vward-console.js").read_text()
license_text = (root / "LICENSE").read_text()
about = js[js.index("  'd-about'() {"):js.index("  ai() { return aiPage(); },")]
harness = """
const assert = require('node:assert/strict');
let p = {}; const plat = () => p;
const panel = (h, b) => h + b;
const kv = rows => JSON.stringify(rows);
const esc = s => s.replaceAll('&', '&amp;').replaceAll('<', '&lt;').replaceAll('>', '&gt;').replaceAll('"', '&quot;');
const render = {
""" + about + """
};
const empty = render['d-about']();
assert.ok(empty.includes('нет данных'));
assert.ok(!empty.includes('fixture-version'));
p = { version: 'fixture-version', last_sequence: 12345 };
const known = render['d-about']();
assert.ok(known.includes('fixture-version') && known.includes('12345'));
assert.ok(known.includes('https://github.com/Ziegfe1d/VWARD/issues/new/choose'));
console.log(JSON.stringify(known));
"""
known = json.loads(subprocess.run(["node", "-"], input=harness, text=True, capture_output=True, check=True).stdout)
assert html.unescape(re.search(r'<pre class="logbox">(.*?)</pre>', known, re.S)[1]) == license_text
assert "'d-about': { title: 'О программе', parent: 'system', data: ['status'] }" in js
assert "if (p === '/vpn/events-policy') return 'a-policy'" in js
assert "policy: { title: 'История IP-категорий', parent: 'd-ipcats'" in js
assert "'Выбор сохранён. Применённые маршруты проверяются отдельно.'" in js
assert "['Ожидаемый путь списков', unknown ? 'Нет данных'" in js
assert "searchFold && isFolded(foldKey(searchFold))" in js
fold = next(line for line in js.splitlines() if line.startswith("const foldDefault"))
subprocess.run(["node", "-"], input=fold + """
if (!foldDefault('routes|Расширенные') || !foldDefault('vpn|Расширенные · История VPN')
    || foldDefault('settings|Вход в Панель')) process.exit(1);
""", text=True, check=True)
print("CONSOLE_ADVANCED_ABOUT=PASS")
