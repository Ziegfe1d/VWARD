#!/usr/bin/env python3
"""«Обновления» → «Способ обновления»: whole package or changed files, saved in update.conf.

The Panel offers both, the API gives the choice and how the last update came (method.state),
and the «Модуль обновлений» row says it: «целиком» or «изменённые файлы, заменено N …»."""

import json
import re
import subprocess
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text()
API = (ROOT / "web/cgi-bin/api.cgi").read_text()


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_UPDATE_METHOD=FAIL: {message}")


# Two choices: a slider like the Wi-Fi bands (owner 2026-10-17).
for need in ("choiceSlider('upd-method', [['full', 'Целиком'], ['files', 'Изменённые файлы']]",
             "cfgSet({ op: 'update', target: 'update_method', value: v }",
             "lastApplyNote(u.last_apply, u.last_method)"):
    if need not in JS:
        fail(f"the Panel lacks {need!r}")
for need in ("update_method=U_METHOD", 'update_method:(if $u_method == "files" then "files" else "full" end)',
             'kv_file "$STATE/method.state" last_method=LM_METHOD last_at=LM_AT', "last_method:(if $lm_method"):
    if need not in API:
        fail(f"the API lacks {need!r}")

src = re.search(r"const lastApplyNote = \(la, lm\) => \{.*?\n\};", JS, re.S)
if not src:
    fail("lastApplyNote not found")
prog = ("const plural = (n, a, b, c) => n % 10 == 1 && n % 100 != 11 ? a : n % 10 >= 2 && n % 10 <= 4 && (n % 100 < 10 || n % 100 >= 20) ? b : c;"
        "const fmtKB = kb => kb + ' КБ';" + src.group(0) +
        "const la = {changed_files: 3, fetched_bytes: 4096};"
        "console.log(JSON.stringify([lastApplyNote(null, null), lastApplyNote(la, null), lastApplyNote(la, {method: 'full'}),"
        " lastApplyNote(null, {method: 'full'}), lastApplyNote(la, {method: 'files'})]));")
out = json.loads(subprocess.run(["node", "-e", prog], capture_output=True, text=True, check=True).stdout)
want = ["", "последнее обновление: заменено 3 файла, скачано 4 КБ", "последнее обновление: целиком",
        "последнее обновление: целиком", "последнее обновление: изменённые файлы, заменено 3 файла, скачано 4 КБ"]
if out != want:
    fail(f"the engine row note: {out}")
# «Проверить» that failed (the router did not answer in 20 s) says only the error: no «Новых
# обновлений нет» from the last answer (Viva 2026-10-13).
src = re.search(r"function updateOp\(op, token\) \{.*?\n\}", JS, re.S)
if not src:
    fail("updateOp not found")
prog = ("const out = []; const toast = m => out.push(m); const render = () => {}; const load = () => Promise.resolve();"
        "let actionResult; const updateFeedLabel = () => 'Новых нет'; const S = {update: {pending: {present: false}}}; const UPDATE_OK = {}; const UPDATE_RC_OK = {10: 1, 20: 1};"
        "let next; const runLong = () => Promise.resolve(next);" + src.group(0) +
        "(async () => { for (const r of [undefined, {finished: false}, {finished: true, rc: 31}, {finished: true, rc: 10}, {finished: true, rc: 0}]) {"
        " next = r; await updateOp('check'); out.push('|'); } console.log(JSON.stringify(out)); })();")
out = json.loads(subprocess.run(["node", "-e", prog], capture_output=True, text=True, check=True).stdout)
if out != ["|", "|", "|", "Новых обновлений нет", "|", "Новых обновлений нет", "|"]:
    fail(f"a check result after a failed check: {out}")

feed_src = re.search(r"function updateFeedLabel\(\) \{.*?\n\}", JS, re.S)
if not feed_src:
    fail("no explicit feed evidence model")
prog = ("""const now=Date.now(); const num=v=>v==null||v===''||isNaN(Number(v))?null:Number(v);
const KEY_TTL={update:110}; const REFRESH_SEC=15; const inflight={}; let runningId=null;
let S,p; const plat=()=>p;
""" + feed_src.group(0) + """
function setup(pd, age=30) { S={update:{ok:true,pending:pd},errors:{},cached:{},loadedAt:{update:now,status:now}};p={feed_ok_at:Math.floor(now/1000)-age,check_interval_seconds:900}; }
const cases=[];
function test(pd,expected,mutate=()=>{}) {setup(pd); mutate(); cases.push([updateFeedLabel(),expected]);}
test({},'Нет данных');test({present:false},'Новых нет');test({present:false},'Нет данных',()=>p.feed_ok_at=1);
test({present:false},'Ошибка проверки',()=>p.feed_fail_at=p.feed_ok_at+1);
test({present:false},'Нет данных',()=>S.cached.update=1);
test({present:false},'Нет данных',()=>S.loadedAt.update=1);
test({present:false},'Нет данных',()=>uPhase());
function uPhase(){S.update.phase='AVAILABLE';}
test({present:true,feed:'current'},'Доступно');test({present:true,feed:'other'},'Другой канал');
test({present:true,feed:'unbound'},'Канал не подтверждён');
test({present:false},'Проверяем…',()=>inflight.update=true);
console.log(JSON.stringify(cases));
""")
rows=json.loads(subprocess.run(["node","-e",prog],capture_output=True,text=True,check=True).stdout)
if any(actual != expected for actual,expected in rows):
    fail(f"feed evidence model: {rows}")
print("CONSOLE_UPDATE_METHOD=PASS (11 feed states)")

