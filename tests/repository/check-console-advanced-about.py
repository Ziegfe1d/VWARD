#!/usr/bin/env python3
"""Accepted Advanced/About arrangement and preservation of existing handlers."""
import re
import html
import json
import subprocess
from pathlib import Path
root = Path(__file__).resolve().parents[2]
js = (root / "web/assets/vward-console.js").read_text()
fold = next(l for l in js.splitlines() if l.startswith("const foldDefault"))
subprocess.run(["node", "-"], input=fold + """
if (!['routes|Расширенные','ai|Расширенные · Прежний DoH','vpn|Расширенные · История VPN','system|Расширенные','settings|Расширенные','u-vward|Расширенные'].every(foldDefault) || foldDefault('settings|Вход в Панель') || foldDefault('ai|DoH')) process.exit(1);
""", text=True, check=True)
about = js[js.index("  'd-about'() {"):js.index("  ai() { return aiPage(); },")]
harness = """
const assert=require('node:assert/strict');
let p={}; const plat=()=>p;
const panel=(h,b)=>h+b, kv=rows=>JSON.stringify(rows), esc=s=>String(s).replaceAll('<','&lt;').replaceAll('>','&gt;');
const render={""" + about + """};
assert.ok(render['d-about']().includes('Нет данных'));
p={version:'fixture-version',last_sequence:12345};
const h=render['d-about']();
for(const label of ['fixture-version','12345','Лицензии','AdGuard dnsproxy','miekg/dns','Xray-core','amneziawg-go','MIT License','https://github.com/Ziegfe1d/VWARD/issues/new/choose','Что нового']) assert.ok(h.includes(label), label);
console.log(JSON.stringify(h));
"""
known=json.loads(subprocess.run(["node", "-"], input=harness, text=True, capture_output=True, check=True).stdout)
assert html.unescape(re.search(r'<pre class="logbox">(.*?)</pre>', known, re.S)[1]) == (root/"LICENSE").read_text()
assert "['О программе', 'открыть', '', 'd-about']" in js
assert "searchFold && isFolded(foldKey(searchFold))" in js
assert "['routes', 'IP-категории']" in js
assert "['system', 'Файлы VWARD']" in js
assert "['settings', 'Разделы на панели']" in js
assert "['u-vward', 'Интервал проверки']" in js
assert "['vpn', 'История агента VPN']" in js
assert "panel('Расширенные · Резервный туннель'" in js
assert "panel('Расширенные · Прежний DoH'" in js
assert "'Выбор сохранён. Применённые маршруты проверяются отдельно.'" in js
assert "['Ожидаемый путь списков'" in js
print("CONSOLE_ADVANCED_ABOUT=PASS")
