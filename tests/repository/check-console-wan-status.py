#!/usr/bin/env python3
"""Use the WAN port's current RCI result and distinguish up, down and unknown."""

import json
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
api = (ROOT / "web/cgi-bin/api.cgi").read_text()
js = (ROOT / "web/assets/vward-console.js").read_text()
wan = re.search(r"^  wan:\{(.*?)^  \},\n", api, re.M | re.S).group(1)


def status(isp, inet=None):
    variables = {
        "isp": isp, "inet": inet or {}, "carrier": "0", "rcnt": "0", "rstage": "0",
        "wan_interface": "GigabitEthernet1", "wan_device": "eth3",
        "gv": "", "gm": "", "gc": "", "ga": "",
    }
    args = [arg for key, value in variables.items() for arg in ("--argjson", key, json.dumps(value))]
    result = subprocess.run(["jq", "-n", *args, "{" + wan + "}"], check=True, capture_output=True, text=True)
    return json.loads(result.stdout)


up = status({"port": {"link": "up", "speed": 1000}, "address": "192.0.2.10"},
            {"gateway": {"address": "192.0.2.1"}, "gateway-accessible": True, "dns-accessible": True, "internet": True})
down = status({"link": "up", "port": {"link": "down"}, "address": "192.0.2.10"},
              {"gateway": {"address": "192.0.2.1"}, "gateway-accessible": True, "dns-accessible": True})
unknown = status({"link": "up", "address": "192.0.2.10"})
for state, expected in [(up, "up"), (down, "down"), (unknown, None)]:
    assert state.get("port_link") == expected, (state, expected)
assert status({"port": "unsupported"})["port_link"] is None
assert up["interface"] == "GigabitEthernet1" and up["device"] == "eth3"
assert unknown["gateway_accessible"] is None and unknown["dns_accessible"] is None
unreachable = status({}, {"gateway-accessible": False, "dns-accessible": False})
assert unreachable["gateway_accessible"] is False and unreachable["dns_accessible"] is False

wan_render = re.search(r"^  wan\(\) \{(.*?)^  \},\n", js, re.M | re.S).group(1)
script = r"""
const assert = require('node:assert/strict');
let status = {}, guard = false, pageBusy = null, panels = [];
const S = {cached: {}, loadedAt: {}, errors: {}}, inflight = {};
const [up, down, unknown] = JSON.parse(process.argv[1]);
const st = () => status, prof = () => ({wan_interface: 'Other', wan_device: 'eth-other'});
const num = Number, wanOn = () => guard, cfg = () => ({}), cfgOk = () => true;
const ctrlRow = () => '', sw = () => '', segSel = () => '', loadError = () => '';
const isTrue = v => ['1', 'up', 'yes', true].includes(v);
const busyOn = id => !!pageBusy && pageBusy.id === id;
const headPill = () => '', kv = rows => JSON.stringify(rows), fmtTime = t => String(t), fmtSpeed = () => '1 Гбит/с';
const confirmBox = () => '', wanNowRows = () => '', esc = s => s;
const panel = (name, body, opts) => { panels.push({name, body, opts}); return ''; };
""" + "function renderWAN() {" + wan_render + "}" + r"""
function render(wan) {
    status = {wan};
    panels = [];
    renderWAN();
    return {rows: Object.fromEntries(JSON.parse(panels[0].body)), connection: panels[0].opts, recovery: panels[1].opts};
}
assert.equal(render().rows['Кабель'], 'Проверяем…');
S.loadedAt.status = 123;
assert.equal(render(unknown).rows['Кабель'], 'Не удалось определить');
assert.equal(render(unknown).rows['DNS системы'], 'Нет данных');
const connected = render(up);
assert.equal(connected.rows['Кабель'], 'Подключён · 1 Гбит/с');
assert.equal(connected.rows['Интерфейс'], 'GigabitEthernet1 (eth3)');
assert.equal(render({...up, device: ''}).rows['Интерфейс'], 'GigabitEthernet1');
assert.match(connected.recovery.desc, /вручную/);
guard = true;
assert.match(render(up).recovery.desc, /автоматически/);
assert.equal(render(down).rows['Кабель'], 'Нет сигнала');
assert.equal(render(down).rows['IPv4'], '—');
assert.equal(render(down).rows['DNS системы'], '—');
assert.equal(render(down).rows['Шлюз системы'], '—');
pageBusy = {id: 'wan', at: 124};
assert.equal(render(up).rows['Кабель'], 'Подключён · 1 Гбит/с');
assert.match(render(up).connection.desc, /123/);
pageBusy = null;
S.errors.status = 'timed out';
assert.match(render(up).connection.desc, /123/);
delete S.loadedAt.status;
S.cached.status = 122;
assert.match(render(up).connection.desc, /122/);
"""
subprocess.run(["node", "-e", script, json.dumps([up, down, unknown])], check=True)
print("CONSOLE_WAN_STATUS=PASS")
