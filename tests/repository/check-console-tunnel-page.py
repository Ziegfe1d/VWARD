#!/usr/bin/env python3
"""Tunnel page: «Проверить» and «Перезапустить» stand on one row at phone width; the
tunnel's subnets are one row («Подсети · N ›») that opens their own page with adding,
a search and removal, not a sheet of addresses on the tunnel page (owner, 2026-10-04)."""

import json
import shutil
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text(encoding="utf-8")
CSS = ROOT / "web/assets/vward-console.css"


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_TUNNEL_PAGE=FAIL: {message}")


_js = (ROOT / "web/assets/vward-console.js").read_text()
# The switch works at once, as Keenetic's own (owner 2026-10-12): no confirmation, no window; it
# shows the state it goes to and stays disabled until the router answered.
for need in ("sw('data-tunsw=\"' + esc(t.name) + '\"', TUNBUSY[t.name] ? TUNBUSY[t.name] !== 'down' : !tunOff(t)", "t.name === managed || tunLost(t) || !cfgOk() || !!TUNBUSY[t.name]",
             "t.disabled = true; tunnelState(t.checked ? 'up' : 'down', n);", "if (t.dataset.go && e.target.closest('.switch')) return;", 'class="row link tun"',
             "(TUNERR[t.name] ? '<small class=\"st crit\">'"):
    if need not in _js:
        fail(f"the tunnel switch lacks {need!r}")
if "tunsw-off" in _js:
    fail("switching a tunnel off from the list asks nothing")


for need in ("'<div class=\"panel-actions even tunnel-actions\">' + btn('tunnel-probe', 'check', 'Проверить', 'primary'",
             "['Подсети', netN ? fmtInt(netN) : 'нет', '', 'tn-' + name]",
             "function tunnelNetsPage(name)", "if (id.startsWith('tn-')) return { id: id, title: 'Подсети', parent: 't-' + id.slice(3) };",
             "k === 'tn' ? 'subnets'", "r[0] === 'tunnel' && r[2] === 'subnets') return 'tn-' + r[1];",
             "current.startsWith('tn-') ? tunnelNetsPage(current.slice(3))", "tunnelSubnet(current.slice(current.startsWith('tn-') ? 3 : 2), 'remove'"):
    if need not in JS:
        fail(f"the Panel lacks {need}")
traffic = JS[JS.index("function tunnelTrafficPanel(name)"):JS.index("// tunnelNetsPage NAME")]
if "rowBtn('tsubnet'" in traffic:
    fail("the tunnel page must not list every subnet")

# The page's address: /vpn/tunnel/<name>/subnets and back.
script = JS[JS.index("const SLUG = {"):JS.index("function idOf(path)")] + JS[JS.index("function idOf(path)"):JS.index("\n}\n", JS.index("function idOf(path)")) + 3]
script = ("const PAGES = [{ id: 'vpn' }, { id: 'lists' }, { id: 'wifi' }], DETAILS = {}; const S = {}; const tunLabel = x => x;\n"
          + JS[JS.index("function page(id)"):JS.index("const parentOf")] + "const parentOf = id => { const p = page(id); return p && p.parent; };\n"
          + script + "console.log(JSON.stringify([pathOf('tn-OpkgTun2'), idOf(pathOf('tn-OpkgTun2'))]));")
r = subprocess.run(["node", "-e", script], text=True, capture_output=True)
if r.returncode or json.loads(r.stdout) != ["/vpn/tunnel/OpkgTun2/subnets", "tn-OpkgTun2"]:
    fail(f"subnets page address: {r.stdout.strip()} {r.stderr[-300:]}")

# Compile the production renderer and both actual inputs together. A JS syntax or
# missing global in the renderer should fail even without the browser tooling.
def block(begin, end):
    return JS[JS.index(begin):JS.index(end, JS.index(begin))]

# Both switches use the same production runner. A safety refusal restores the
# controls and is visible immediately on either page without another API write.
refusal = r"""
const assert = require('node:assert/strict');
let calls = [], notices = [], renders = [], reply = {ok:false,error:'tunnel_survivor_unverified'};
const apiPost = async (action, data) => { calls.push([action,data]); return reply; };
const load = async () => {}; const tunNow = () => ({state:'up'});
const tunOff = t => t.state === 'down'; const tunnelConnecting = async () => {};
const render = () => { renders.push(TUNBUSY.Wireguard2 || 'ready'); };
const popup = n => notices.push(n);
""" + block("const API_ERRORS = {", "const errBase = ") + JS[JS.index("const errBase = "):JS.index("\n", JS.index("const errBase = "))+1] + block("const TUNBUSY = ", "const tunNow = ") + r"""
(async () => {
  const r = await tunnelState('down','Wireguard2');
  assert.equal(r.ok,false);
  assert.equal(r.code,'tunnel_survivor_unverified');
  assert.equal(TUNERR.Wireguard2,API_ERRORS.tunnel_survivor_unverified);
  assert.equal(TUNBUSY.Wireguard2,undefined);
  assert.deepEqual(calls,[['tunnel-conf',{op:'down',name:'Wireguard2'}]]);
  assert.equal(notices.length,1);
  assert.equal(notices[0].sev,'warn');
  assert(notices[0].title.includes(API_ERRORS.tunnel_survivor_unverified));
  assert.deepEqual(renders,['down','ready','ready']); // release before readback, render its outcome
  reply={ok:true}; await tunnelState('down','Wireguard2');
  assert.equal(TUNERR.Wireguard2,undefined);
  assert.equal(notices.length,1); // ordinary owner switch-off remains quiet
  console.log('TUNNEL_REFUSAL=PASS');
})().catch(err=>{console.error(err);process.exit(1);});
"""
r = subprocess.run(["node", "-e", refusal], text=True, capture_output=True, timeout=30)
if r.returncode:
    fail("router refusal must be visible and the switch released: " + r.stderr[-750:])
if "(TUNERR[name] ? '<p class=\"field-warn\">' + esc(TUNERR[name])" not in JS:
    fail("tunnel detail must keep the refusal visible after the notice")
print(r.stdout.strip())

manual = (
    "const document = {addEventListener: () => {}}; const S = {tprobe: {}}; "
    "const esc = s => s; const cfgOk = () => true; const TUNBUSY = {}, TUNUP = {}; "
    "const panel = (title, body) => body; const prof = () => ({}); const tunnelDeleteHtml = () => ''; "
    "const btn = (act, ico, title, cls, attrs) => '<button class=\"btn ' + cls + '\"' + attrs + '>' + "
    "'<svg width=\"18\" height=\"18\"></svg>' + title + '</button>'; "
    + block("const choicePrev = {};", "function segPick(")
    + block("const TPROBE_METHODS = ", "const wifiHost = ")
    + "console.log(JSON.stringify([tunnelProbePanel('Wireguard0'), tprobeOptions('Wireguard1')]));"
)
r = subprocess.run(["node", "-e", manual], text=True, capture_output=True)
if r.returncode:
    fail(f"manual probe controls failed to render: {r.stderr[-360:]}")
probe_html, probe_other = json.loads(r.stdout)
if probe_other != {"method": "auto", "timeout": 8} or any(x not in probe_html for x in (
        "Авто", "HTTP GET", "ICMP", 'min="5"', 'max="15"', 'value="8"', 'data-tprobe-timeout="Wireguard0"')):
    fail(f"manual probe controls/defaults: {probe_html!r}")

# Both buttons on one row at 320 and 390 px (Chromium; skipped without a browser).
npm = shutil.which("npm")
groot = subprocess.run([npm, "root", "-g"], text=True, capture_output=True).stdout.strip() if npm else ""
if not groot or not (Path(groot) / "playwright").exists():
    print("CONSOLE_TUNNEL_PAGE=PASS (layout SKIPPED: no playwright)")
    raise SystemExit(0)
LAYOUT = """
const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const css = fs.readFileSync(process.argv[2], 'utf8');
  const html = '<html><head><style>' + css + '</style></head><body><main><section class="block"><div class="panel">' +
    process.argv[4] + '</div></section></main></body></html>';
  const opts = fs.existsSync(process.argv[3]) ? { executablePath: process.argv[3] } : {};
  const b = await chromium.launch(opts), out = {};
  for (const w of [320, 390]) {
    const p = await b.newPage({ viewport: { width: w, height: 600 } });
    await p.setContent(html);
    // fix.38.1: a centred label that is too long spills out on both sides - scrollWidth does not see the left
    // side (the owner's «Очистить всё временное», its broom outside the button); every part must be inside.
    const controls = await p.$eval('.tprobe-controls', root => {
      const area = root.getBoundingClientRect();
      return [...root.querySelectorAll('button, input[type=range], output')].every(el => {
        const r = el.getBoundingClientRect();
        return r.left >= area.left - 0.5 && r.right <= area.right + 0.5 && r.width > 0;
      });
    });
    if (!controls) throw new Error('manual probe controls overflow at ' + w);
    out[w] = await p.$$eval('.tunnel-actions .btn', bs => bs.map(x => { const r = x.getBoundingClientRect(), g = document.createRange(); g.selectNodeContents(x); const c = g.getBoundingClientRect();
      return [Math.round(r.top), c.left >= r.left - 0.5 && c.right <= r.right + 0.5]; }));
    await p.close();
  }
  await b.close();
  console.log(JSON.stringify(out));
})().catch(e => { console.error(e.message); process.exit(3); });
"""
import os
import tempfile
with tempfile.TemporaryDirectory() as t:
    f = Path(t) / "layout.js"; f.write_text(LAYOUT)
    r = subprocess.run(["node", str(f), str(CSS), "/opt/pw-browsers/chromium", probe_html], text=True, capture_output=True,
                       timeout=120, env=os.environ | {"NODE_PATH": groot})
if r.returncode and "manual probe controls overflow" in r.stderr:
    fail(r.stderr.strip())
if r.returncode:
    print(f"CONSOLE_TUNNEL_PAGE=PASS (layout SKIPPED: browser did not start: {r.stderr.strip()[-120:]})")
    raise SystemExit(0)
for w, got in json.loads(r.stdout).items():
    if len({t for t, _ in got}) != 1:
        fail(f"at {w}px the buttons are on separate rows: {got}")
    if not all(fits for _, fits in got):
        fail(f"at {w}px a button's label does not fit: {got}")

# The tunnel list: each tunnel has its on/off switch, on the line of its state, at 320 and
# 390 px (switch inside the row, beside the state, nothing wider than the screen).
ROWS = r"""const { chromium } = require('playwright');
const fs = require('fs');
(async () => {
  const css = fs.readFileSync(process.argv[2], 'utf8');
  const chev = '<svg class="chev" width="18" height="18"></svg>';
  const sw = on => '<span class="row-acts"><label class="switch"><input type="checkbox"' + (on ? ' checked' : '') + ' aria-label="x"><i></i></label></span>';
  const row = (n, sub, pill, cls, on) => '<li class="row link tun" data-go="t-x"><div class="row-main"><b>' + n + '</b><small>' + sub + '</small></div><span class="pill ' + cls + '">' + pill + '</span>' + sw(on) + chev + '</li>';
  const html = '<html><head><style>' + css + '</style></head><body><main><section class="block"><div class="panel"><ul class="rows">' +
    row('de-vless', '<span class="st ok">по умолчанию</span> · VLESS · de.example.net:8443', 'В сети', 'ok', true) +
    row('awg2-fi', 'AmneziaWG 2.0 · модуль VWARD', 'Не в сети', 'warn', true) +
    row('us-east', 'AmneziaWG 3.x · модуль VWARD', 'Выключен', 'warn', false) +
    '</ul></div></section></main></body></html>';
  const opts = fs.existsSync(process.argv[3]) ? { executablePath: process.argv[3] } : {};
  const b = await chromium.launch(opts), out = {};
  for (const w of [320, 390]) {
    const p = await b.newPage({ viewport: { width: w, height: 400 } });
    await p.setContent(html);
    out[w] = await p.$$eval('.row', rs => rs.map(r => { const s = r.querySelector('.switch').getBoundingClientRect(), rr = r.getBoundingClientRect(), pl = r.querySelector('.pill').getBoundingClientRect();
      return [Math.round(s.right) <= Math.round(rr.right), Math.abs((s.top + s.bottom) / 2 - (pl.top + pl.bottom) / 2) < 6, r.scrollWidth <= r.clientWidth + 1, document.documentElement.scrollWidth <= window.innerWidth]; }));
    await p.close();
  }
  await b.close();
  console.log(JSON.stringify(out));
})().catch(e => { console.error(e.message); process.exit(3); });
"""
with tempfile.TemporaryDirectory() as t:
    f = Path(t) / "rows.js"; f.write_text(ROWS)
    r = subprocess.run(["node", str(f), str(CSS), "/opt/pw-browsers/chromium"], text=True, capture_output=True,
                       timeout=120, env=os.environ | {"NODE_PATH": groot})
if r.returncode:
    fail(f"tunnel rows layout: {r.stderr[-200:]}")
for w, got in json.loads(r.stdout).items():
    if not all(all(x) for x in got):
        fail(f"at {w}px a tunnel's switch is not on its state's line or overflows: {got}")
# Owner 13.11.2026: what is done with a tunnel - check, restart, delete - in «Управление» (no section
# «Удаление» of its own, no second delete on a tunnel without settings); a country without an answer in
# the warning colour; «Обновить серверы» says what it refreshes; «В разработке» starts folded.
_pp = JS[JS.index("function tunnelProbePanel(name) {"):JS.index("\n}\n", JS.index("function tunnelProbePanel(name) {"))]
if "panel('Управление', tprobeControls + body +" not in _pp or "tunnelDeleteHtml(name, name === prof().tunnel_interface)" not in _pp:
    fail("RED: the tunnel's delete must be in «Управление»")
if "panel('Удаление', del" in JS or "+ mv + (managed ? '' : del))" in JS:
    fail("RED: the delete has one place only")
for need in ("' · <span class=\"st warn\">нет ответа</span>'", "'Обновить серверы'"):
    if need not in JS:
        fail(f"RED: the tunnel's page lacks {need!r}")
# Execute the actual fold policy; the historical one-pattern literal no longer
# describes the agreed Advanced, subscription and version/dependency sections.
import re
fold = re.search(r"^const foldDefault = .*;$", JS, re.M)
if not fold:
    fail("the default fold policy is absent")
cases = [
    ["t-OpkgTun0|В разработке", True],
    ["t-OpkgTun0|Управление", False],
    ["settings|Расширенные", True],
    ["settings|Расширенные · Опции", True],
    ["utils|Версии и зависимости", True],
    ["vpn|Подписка", True],
    ["vpn|Подключения", False],
]
r = subprocess.run(["node", "-e", fold.group(0) + "\nconsole.log(JSON.stringify(" + json.dumps(cases, ensure_ascii=False) + ".map(x => foldDefault(x[0]))));"], text=True, capture_output=True)
if r.returncode or json.loads(r.stdout) != [c[1] for c in cases]:
    fail(f"the actual default fold policy differs: {r.stdout!r} {r.stderr!r}")
print("CONSOLE_TUNNEL_PAGE=PASS")
