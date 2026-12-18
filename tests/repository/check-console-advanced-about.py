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

# The DNS view must fetch route-data on a cold direct entry, but not during routine timer ticks.
ai_entry = next(line for line in js.splitlines() if "{ id: 'ai'," in line).strip().rstrip(",")
status = js[js.index("function mediaDnsStatusRow("):js.index("function aiPage(")]
reads = js[js.index("const pageReadKeys"):js.index("// The open journal follows")]
manual = js[js.index("  else if (a === 'dns-media-reload')"):js.index("  else if (a === 'reload')")].replace("else if", "if", 1)
dns_harness = """
const assert = require('node:assert/strict');
const page = """ + ai_entry + """;
const DATA_FOR = () => page.data;
const S = { route: null };
let current = 'ai', result, pending = false, error = '', calls = [];
const inflight = {};
const resourceRequestKey = key => key, freshResource = () => false;
const resourceIssue = () => error, schedulePageDraw = () => {};
const render = () => {};
const load = async (key, force) => {
  calls.push([key, force === true]);
  if (key !== 'route') return;
  if (result instanceof Error) error = result.message;
  else { error = ''; S.route = result; }
};
""" + status + reads + """
const row = () => mediaDnsStatusRow(S.route, resourceIssue('route'), pending);
(async () => {
  assert.equal(row()[1], 'Проверяем…');
  result = {media_dns: {state: 'ready'}};
  await refreshPage(false, false);
  assert.deepEqual(calls.filter(([key]) => key === 'route'), [['route', false]]);
  assert.equal(row()[1], 'Подключены');
  calls = [];
  await refreshPage(false, true);
  assert.ok(!calls.some(([key]) => key === 'route'));
  const a = 'dns-media-reload';
  result = new Error('test failure');
""" + manual + """
  assert.deepEqual(calls.filter(([key]) => key === 'route'), [['route', true]]);
  assert.equal(row()[1], 'Не удалось получить состояние');
  pending = true;
  assert.equal(row()[1], 'Проверяем…');
  pending = false;
  result = {media_dns: {state: 'off'}};
""" + manual + """
  assert.equal(row()[1], 'Выключены');
  assert.equal(mediaDnsStatusRow({}, '', false)[1], 'нет данных');
})().catch(err => { console.error(err); process.exitCode = 1; });
"""
subprocess.run(["node", "-"], input=dns_harness, text=True, check=True)
print("CONSOLE_ADVANCED_ABOUT=PASS")
