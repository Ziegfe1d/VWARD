#!/usr/bin/env python3
"""The bell's notification center (fix.26, owner 2026-10-12).

API (action=notes): the history is kept on the router, newest first, the last 200; one key
(a warning several open Panels see) is written once in 6 hours; «Прочитать все» stamps
read_at; a note is one line whatever it holds; bad values and unknown fields are refused.
Panel: pop-ups top right under the bell (none at the bottom), the bell has «Требует внимания» and
«История» with «Прочитать все», input errors are said under the field, not in a pop-up."""

import json
import os
import re
import shutil
import subprocess
import tempfile
import urllib.parse
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_NOTES=FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp)

    def api(method, fields=None):
        body = urllib.parse.urlencode(fields or {})
        e = {"PATH": os.environ["PATH"], "REQUEST_METHOD": method, "QUERY_STRING": "action=notes", "JQ": shutil.which("jq"),
             "VWARD_PROFILE_LIB": "/nonexistent", "VWARD_CONSOLE_NOTES": str(t / "notes"), "VWARD_CONSOLE_AUTH_CONF": str(t / "auth.conf"),
             "CONTENT_TYPE": "application/x-www-form-urlencoded", "CONTENT_LENGTH": str(len(body.encode())), "HTTP_X_VWARD_REQUEST": "console"}
        r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=e, input=body, text=True, capture_output=True, timeout=30)
        return json.loads(r.stdout.split("\n\n", 1)[1])

    d = api("GET")
    if d != {"ok": True, "read_at": 0, "items": []}:
        fail(f"an empty history: {d}")
    d = api("POST", {"op": "add", "sev": "ok", "title": "Сохранено\tс\nпереносом", "text": "строка \"в кавычках\" \\ и <b>", "to": "u-vward", "key": ""})
    it = d["items"][0]
    if it["title"] != "Сохранено с переносом" or it["text"] != "строка \"в кавычках\" \\ и <b>" or it["to"] != "u-vward" or it["sev"] != "ok":
        fail(f"a note is not kept as one line as it was: {it}")
    if (t / "notes/notes.tsv").stat().st_mode & 0o077:
        fail("the history is readable by others")
    for bad in ({"sev": "boom"}, {"to": "../x"}, {"key": "a b"}, {"title": ""}, {"op": "drop"}, {"extra": "1"}):
        f = {"op": "add", "sev": "warn", "title": "x", "text": "", "to": "", "key": ""}
        f.update(bad)
        if api("POST", f).get("ok") is not False:
            fail(f"a bad note is taken: {bad}")
    # One warning seen by two Panels: written once.
    w = {"op": "add", "sev": "warn", "title": "VPN не в сети", "text": "DE", "to": "vpn", "key": "n1abc"}
    api("POST", w)
    if api("POST", w).get("result") != "unchanged" or len(api("GET")["items"]) != 2:
        fail("the same warning is written twice")
    # The newest first, never more than 200.
    for i in range(230):
        api("POST", {"op": "add", "sev": "info", "title": f"n{i}", "text": "", "to": "", "key": ""})
    items = api("GET")["items"]
    if len(items) > 200 or items[0]["title"] != "n229" or len((t / "notes/notes.tsv").read_text().splitlines()) > 220:
        fail(f"the history is not the last 200, newest first: {len(items)}, {items[0]['title']}")
    d = api("POST", {"op": "read"})
    if not d.get("ok") or d["read_at"] < 1_700_000_000:
        fail(f"«Прочитать все» is not kept: {d.get('read_at')}")
    # «Очистить» (owner 13.11.2026): the history goes for every device, kept root-only; new notes come after.
    d = api("POST", {"op": "clear"})
    if not d.get("ok") or d["items"] != [] or d["read_at"] < 1_700_000_000 or (t / "notes/notes.tsv").stat().st_mode & 0o077:
        fail(f"RED: «Очистить» must empty the history: {d.get('ok')}, {len(d.get('items') or [])}")
    if [x["title"] for x in api("POST", {"op": "add", "sev": "ok", "title": "после", "text": "", "to": "", "key": ""})["items"]] != ["после"]:
        fail("a note after «Очистить» is the only one")
    js = (ROOT / "web/assets/vward-console.js").read_text(encoding="utf-8")
    for need in ('data-act="notes-clear">Очистить</button>', "apiPost('notes', { op: 'clear' })", "«Требует внимания» останется.",
                 # One version format; news of a version leaves once nothing is to install; no «целиком».
                 "esc(noteVer(noteTun(x, x.title)))", "&& !(S.update && noteMoot(x))", "x.text === 'целиком' ? '' : x.text"):
        if need not in js:
            fail(f"the Panel lacks {need!r}")
    # The router's own agents write to the same history (the Panel may be closed).
    lib = ROOT / "components/runtime/lib/vward-device-profile.sh"
    r = subprocess.run(["sh", "-c", '. "$1"; vward_note warn "«{t}» выключен агентом VPN" "строка\tс табом" t-Wireguard0', "sh", str(lib)],
                       env=dict(os.environ, VWARD_CONSOLE_NOTES=str(t / "notes")), capture_output=True, text=True, timeout=30)
    top = api("GET")["items"][0]
    if r.returncode or top["title"] != "«{t}» выключен агентом VPN" or top["text"] != "строка с табом" or top["to"] != "t-Wireguard0" or top["sev"] != "warn":
        fail(f"an agent's note is not in the history: {top} {r.stderr[:200]}")
    # Behind the Panel's login like every action.
    (t / "auth.conf").write_text("AUTH_ENABLED=1\n")
    if api("GET").get("error") != "auth_required":
        fail("the history is open without the login")

guard = (ROOT / "components/tunnel-guard/scripts/vward-tunnel-guard.sh").read_text()
if 'vward_note warn "«{t}» выключен агентом VPN"' not in guard or 'vward_note ok "«{t}» снова включён агентом VPN"' not in guard:
    fail("the VPN agent does not write its switch-off and switch-on to the history")
if 'vu_note ok "Установлено обновление' not in (ROOT / "components/update-engine/vward-update.sh").read_text():
    fail("the updater does not write an installed update to the history")
JS = (ROOT / "web/assets/vward-console.js").read_text()
CSS = (ROOT / "web/assets/vward-console.css").read_text()
for need in ("function popup(n)", "function noteKeep(n, quiet)", "notes: () => apiGet('notes')", "data-act=\"notes-read\">Прочитать все",
             "'<div class=\"result-group\">Требует внимания</div>'", "'<div class=\"result-group\">История</div>'", "notesWatch(active)",
             "function fieldErr(form, msg)", "if (!n.own) noteKeep(", "const noteTun = ", "Роутер отвечает медленно…", "'Обновление…'", "card skel"):
    if need not in JS:
        fail(f"the Panel lacks {need!r}")
sub = JS[JS.index("async function onSubmit(e, f) {"):JS.index("/* ---------- Тема и обновление данных")]
if re.search(r"toast\([^;]*\); return;", sub):
    fail("an input error goes to a pop-up instead of under its field")
toasts = re.search(r"#toasts\{[^}]*\}", CSS)
if not toasts or "top:" not in toasts.group(0) or "bottom:" in toasts.group(0) or re.search(r"\.toast\{[^}]*bottom:", CSS):
    fail("pop-ups are not top right under the bell")

def js_section(start, end):
    a = JS.index(start)
    return JS[a:JS.index(end, a)]


downloads = js_section("else if (a === 'log-save')", "\n});")
fixture = r'''
const assert = require('node:assert/strict');
const notices = [], saved = [], posted = [], requests = [];
const S = {notes: {read_at: 5, items: [
  {at: 6, sev: 'ok', title: 'Журнал скачивается'},
  {at: 6, sev: 'ok', title: 'Архив журналов скачивается'},
  {at: 6, sev: 'warn', title: 'Агент VPN выключен', to: 'vpn', text: 'при падении туннеля сайты из списков VPN будут недоступны'},
  {at: 6, sev: 'ok', title: 'Установлено обновление fix.39.21'}
]}};
const LOG_HOURS = 24, logTab = 'wan', today = () => '2026-12-04';
const current='logs', render=()=>{}, document={querySelectorAll:()=>[]};
let response = 'journal line', savedSheet = '';
const popup = n => { notices.push(n); return ()=>{}; }, renderNav = () => {};
const apiPost = (action, fields) => { posted.push({ action, fields }); return Promise.resolve(); };
const apiText = async (action, params) => { requests.push({ action, params }); if (response instanceof Error) throw response; return response; };

const logNewest = true;
const download = (name, data) => saved.push({ name, data });
const store = {get: () => []};

const notifications = () => [], ico = () => '', esc = String, noteWhen = String;
const verHuman = String, tunLabel = String, empty = String;
const openSheet = (name, html) => { savedSheet = html; };
'''
fixture += js_section('const noteTun =', 'const SEARCH_INDEX')
fixture += js_section('const NOTE_QUIET =', '// One line and the time;')
fixture += js_section('function noteKeep(', '// An input error stays')
fixture += js_section('const LOG_TABS =', 'const DETAILS =')
fixture += js_section('const logFailed =', 'async function loadLogOnce')
fixture += js_section('function logSplit(', 'const LOGPARTS')
fixture += "function click(a) { if (false) {} " + downloads + "\n}\n"
fixture += r'''
(async () => {
  assert.equal(notesUnread().length, 1, 'only the real update remains unread');
  openNotes();
  assert.match(savedSheet, /Установлено обновление/);
  assert.doesNotMatch(savedSheet, /скачивается|при падении туннеля/);
  click('log-save');
  await new Promise(setImmediate);
  assert.deepEqual(saved, [{name: 'vward-wan-2026-12-04.txt', data: 'journal line'}]);
  assert.equal(notices.at(-1).sev, 'info');
  assert.equal(posted.length, 0, 'start does not write history');
  response = 'Журнал недоступен: нет прав на чтение.';
  click('log-save');
  await new Promise(setImmediate);
  assert.equal(saved.length, 1, 'a permissions error must not be downloaded as a log');
  assert.equal(notices.at(-1).sev, 'err');
  assert.match(posted[0].fields.title, /Журнал не скачан/);
  response = new Error('ответ роутера оборвался');
  click('log-save');
  await new Promise(setImmediate);
  assert.equal(saved.length, 1);
  assert.equal(notices.at(-1).sev, 'err');
  response = '@@VWARD-TZ +0000\n@@VWARD-LOG wan\n2026-12-04 12:00:00|WAN fixture';
  response += '\n@@VWARD-LOG keenetic\n2026-12-04 12:01:00+0000|KEENETIC|info|ndm|Keenetic fixture';
  click('log-save-all');
  await new Promise(setImmediate);
  assert.equal(saved.length, 2);
  assert.equal(saved[1].name, 'keenetic-vward-2026-12-04.txt');
  assert.match(saved[1].data, /Keenetic fixture/);
  assert.match(saved[1].data, /WAN fixture/);
  assert.match(saved[1].data, /источник отсутствует в ответе/);
  assert.deepEqual(requests.at(-1), {action: 'log', params: {name: 'all', timeline: 1, history: 1, hours: 24}});
  assert.equal(notices.at(-1).sev, 'warn'); // missing sources make this a partial export
  assert.match(notices.at(-1).title,/частично/);
  assert.equal(posted.length, 2, 'successful downloads do not add history');
  response = new Error('ответ роутера оборвался');
  click('log-save-all');
  await new Promise(setImmediate);
  assert.equal(saved.length, 2, 'failed combined export must not save a file');
  assert.equal(notices.at(-1).sev, 'err');
  assert.match(posted.at(-1).fields.title, /Журналы не скачаны/);
})().catch(err => { console.error(err); process.exitCode = 1; });
'''
r = subprocess.run(["node", "-"], input=fixture, capture_output=True, text=True, timeout=30)
if r.returncode:
    fail(r.stderr.strip())
if "title: 'Автовосстановление VPN выключено', to: 'vpn'" not in JS:
    fail("a disabled setting must describe only automatic VPN recovery")
print("CONSOLE_NOTES=PASS")
