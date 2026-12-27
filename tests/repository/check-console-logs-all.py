#!/usr/bin/env python3
"""Технические журналы: «Все» is the first chip and open by default; it shows every
journal in one timeline (times with and without a zone), a line without a time stays
with its entry, and each entry is marked with its journal; copy, share and save take
what is shown."""

import gzip
import io
import json
import os
import subprocess
import tarfile
from datetime import datetime
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
JS = (ROOT / "web/assets/vward-console.js").read_text(encoding="utf-8")


def fail(message: str) -> None:
    raise SystemExit(f"CONSOLE_LOGS_ALL=FAIL: {message}")


a = JS.index("function logTime")
funcs = JS[a:JS.index("\n}\n", JS.index("function mergeLogs")) + 3]
if "function logRestamp(line, t) {" not in funcs:
    fail("RED: the timeline keeps each journal's own time zone")
script = funcs + """
console.log(JSON.stringify(mergeLogs([
  {label: "Интернет", text: "2026-10-04 11:40:00+0300 class=HEALTHY\\n2026-10-04 12:00:00+0300 class=DOWN\\n  details\\n"},
  {label: "VPN", text: "2026-10-04 11:30:00|OK\\n2026-10-04 11:50:00|FAILOPEN_DOWN"},
  {label: "Обновления", text: "2026-10-04T08:45:00Z [INFO] check\\nno time line"},
  {label: "Wi-Fi", text: "Лог пока пуст или недоступен."}]).split("\\n")));
"""
r = subprocess.run(["node", "-e", script], text=True, capture_output=True, env=os.environ | {"TZ": "Europe/Moscow"})
if r.returncode:
    fail(r.stderr[-400:])
got = json.loads(r.stdout)
# One time zone in the timeline, its offset said (owner 13.11.2026: UTC «+0000», «Z» and local
# time without a zone side by side in one export).
want = ["[VPN] 2026-10-04 11:30:00+0300|OK", "[Интернет] 2026-10-04 11:40:00+0300 class=HEALTHY",
        "[Обновления] 2026-10-04 11:45:00+0300 [INFO] check", "    no time line", "[VPN] 2026-10-04 11:50:00+0300|FAILOPEN_DOWN",
        "[Интернет] 2026-10-04 12:00:00+0300 class=DOWN", "      details"]
if got != want:
    fail(f"timeline: {got}")
for need in ("const LOG_VIEW = [{ id: 'all', label: 'Все' }", "{ id: 'vward', label: 'VWARD' }",
             "{ id: 'keenetic', label: 'Keenetic' }", "logTab = 'all'",
             "LOG_VIEW.map(t => '<button type=\"button\" data-log=\"'", "const info = [], merged = mergeLogs(parts, logNewest, info, want);",
             "btn('log-copy', 'copy', 'Копировать')", "copyText(logPick(S.logs[logTab], logQuery));", "LOG_TABS.filter(t => t.id !== 'cron')", "name = 'vward-' + tab + '-' + today() + '.txt'", "logFull(tab).then(text => download(name, text || '')"):
    if need not in JS:
        fail(f"the Panel lacks {need}")
# Owner 2026-11-01: newest first by default (the choice kept in the browser); an entry keeps its
# continuation lines; each source's last event or state (empty / not created / unreadable).
if "let logNewest = store.get('vward-log-order') !== 'oldest';" not in JS:
    fail("«Все» must open newest first")
script2 = funcs + """
const info = [];
const out = mergeLogs([
  {label: "Интернет", text: "2026-10-18 11:40:00+0300 old\\n2026-11-01 12:00:00+0300 new\\n  details\\n"},
  {label: "VPN", text: "Журнал пуст: записей пока нет."},
  {label: "Wi-Fi", text: "Журнал ещё не создан: программа пока ничего не записала."},
  {label: "ИИ", text: "Журнал недоступен: нет прав на чтение."}], true, info).split("\\n");
console.log(JSON.stringify({out, info: info.map(i => [i.label, i.state, i.last != null])}));
"""
r = subprocess.run(["node", "-e", script2], text=True, capture_output=True, env=os.environ | {"TZ": "Europe/Moscow"})
if r.returncode:
    fail(r.stderr[-400:])
got = json.loads(r.stdout)
if got["out"] != ["[Интернет] 2026-11-01 12:00:00+0300 new", "      details", "[Интернет] 2026-10-18 11:40:00+0300 old"]:
    fail(f"newest first: {got['out']}")
if got["info"] != [["Интернет", "ok", True], ["VPN", "empty", False], ["Wi-Fi", "missing", False], ["ИИ", "error", False]]:
    fail(f"source states: {got['info']}")
API = (ROOT / "web/cgi-bin/api.cgi").read_text(encoding="utf-8")
for need in ("Журнал пуст: записей пока нет.", "Журнал недоступен: нет прав на чтение.", "Журнал ещё не создан: программа пока ничего не записала."):
    if need not in API:
        fail(f"API: {need}")

# owner 12.11.2026: «Все» in one request (each source after «@@VWARD-LOG name»), the newest N of the
# timeline, nothing loaded by itself; «Очистить» empties the live journal(s), archives stay.
split = JS[JS.index("function logSplit(text) {"):JS.index("\n}\n", JS.index("function logSplit(text) {")) + 3]
pick = JS[JS.index("function logPick(text, q) {"):JS.index("\n}\n", JS.index("function logPick(text, q) {")) + 3]
script3 = funcs + split + pick + """
const got = logSplit('@@VWARD-LOG wan\\n2026-11-12 10:00:00+0300 a\\n@@VWARD-LOG tunnel\\nЖурнал пуст: записей пока нет.\\n@@VWARD-LOG ads\\n');
const parts = [{label: 'Интернет', text: got.wan}, {label: 'VPN', text: '2026-11-12 09:00:00|x\\n2026-11-12 11:00:00|y\\n2026-11-12 12:00:00|z'}];
console.log(JSON.stringify({got, newest: mergeLogs(parts, true, null, 2).split('\\n'), oldest: mergeLogs(parts, false, null, 2).split('\\n'),
  pick: logPick('[VPN] 2026-11-12 09:00:00|alpha\\n    more\\n[VPN] 2026-11-12 10:00:00|beta', 'alpha').split('\\n'), none: logPick('[VPN] 2026-11-12 09:00:00|a', 'zzz')}));
"""
r = subprocess.run(["node", "-e", script3], text=True, capture_output=True, env=os.environ | {"TZ": "Europe/Moscow"})
if r.returncode:
    fail(r.stderr[-400:])
o = json.loads(r.stdout)
if o["got"] != {"wan": "2026-11-12 10:00:00+0300 a", "tunnel": "Журнал пуст: записей пока нет.", "ads": "", "notes": {}, "untimed": {}}:
    fail(f"the «Все» answer split by source: {o['got']}")
if o["newest"] != ["[VPN] 2026-11-12 12:00:00+0300|z", "[VPN] 2026-11-12 11:00:00+0300|y"] or o["oldest"] != ["[VPN] 2026-11-12 11:00:00+0300|y", "[VPN] 2026-11-12 12:00:00+0300|z"]:
    fail(f"the newest N of the timeline in either order: {o}")
if o["pick"] != ["[VPN] 2026-11-12 09:00:00|alpha", "    more"] or o["none"] != "Ничего не найдено":
    fail(f"«Найти в журнале» keeps whole entries: {o}")
# Structured native source provenance is scoped, must not become a log row,
# and a malformed/duplicate frame can never claim a fresh timestamp.
script_meta = split + r"""
const prefix = '@@VWARD-LOG keenetic\n', title = '2026-12-27T12:00:00Z|KEENETIC|warn|ndm|test';
const cases = ['@@VWARD-SNAPSHOT fresh 1798372800', '@@VWARD-SNAPSHOT stale 1798372800', '@@VWARD-SNAPSHOT unknown 0',
               '@@VWARD-SNAPSHOT fresh 0', '@@VWARD-SNAPSHOT', '@@VWARD-SNAPSHOT stale 99999999999',
               '@@VWARD-SNAPSHOT fresh 1798372800\n@@VWARD-SNAPSHOT fresh 1798372801'];
const got = cases.map(m => logSplit(prefix + m + '\n' + title));
if (got.some(x => x.keenetic !== title)) throw Error('metadata leaked into journal');
if (got[0].snapshots.keenetic.state !== 'fresh' || got[0].snapshots.keenetic.at !== 1798372800000 ||
    got[1].snapshots.keenetic.state !== 'stale' || got[1].snapshots.keenetic.at !== 1798372800000 ||
    !got.slice(2).every(x=>x.snapshots.keenetic.state==='unknown'&&x.snapshots.keenetic.at===null)) throw Error(JSON.stringify(got));
const foreign=logSplit('@@VWARD-LOG wan\n@@VWARD-SNAPSHOT fresh 1798372800\n'+title);
if (foreign.snapshots || foreign.wan !== title) throw Error('non-native source was given native provenance');
"""
r = subprocess.run(["node", "-e", script_meta], text=True, capture_output=True, timeout=30)
if r.returncode:
    fail("native snapshot metadata validation: " + r.stderr[-1000:])

import re, shutil, tempfile
API = (ROOT / "web/cgi-bin/api.cgi").read_text(encoding="utf-8")
HELPER = (ROOT / "components/console/scripts/vward-console-config.sh").read_text(encoding="utf-8")
def cases(text, start):
    body = text[text.index(start):]; body = body[:body.index("    esac")]
    return dict(re.findall(r"^\s+([a-z]+)\)\s*(?:#[^\n]*\n\s*)*(?:\n\s*)?echo (\S+)", body, re.M))
api_map, helper_map = cases(API, "log_file() {"), cases(HELPER, "journal_file() {")
tabs = re.findall(r"\{ id: '([a-z]+)', label: '", JS[JS.index("const LOG_TABS = ["):JS.index("];", JS.index("const LOG_TABS = ["))])
all_api = re.search(r'LOG_ALL_NAMES="([^"]+)"', API).group(1).split()
all_helper = re.search(r'all\) jc_names="([^"]+)"', HELPER).group(1).split()
if api_map != helper_map or len(api_map) < 19:
    fail(f"«Очистить» must clear the files «Журналы» read: {set(api_map.items()) ^ set(helper_map.items())}")
if all_api != [t for t in tabs if t != "cron"] or all_helper != all_api:
    fail(f"«Все» is every source but «Расписание», in the Panel's order: {all_api} / {all_helper} / {tabs}")
for need in ("loadLog(logTab, true, true)", "else if (current === 'logs') loadLog"):
    if need in JS:
        fail(f"RED: «Журналы» still load by themselves: {need}")
if "if (id === 'logs') { busyEnd(b); load('journal')" not in JS or "'log-clear': c => cfgSet({ op: 'journal', target: 'clear', value: c.what, confirm: 'LOG_CLEAR' }" not in JS:
    fail("«Журналы» open without a request; «Очистить» goes through the confirmed journal op")
if '[ "$OP:$TARGET" != journal:clear ] || REQUIRED=LOG_CLEAR' not in API:
    fail("the API asks the confirmation for «Очистить»")
jq = shutil.which("jq")
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp); log = tmp / "opt/var/log"; (log / "vward/archive").mkdir(parents=True); (tmp / "tmp").mkdir()
    (log / "vward-wan-guard.log").write_text("2026-11-12 10:00:00+0300 class=HEALTHY\n")
    (log / "vward-tunnel-guard.log").write_text("".join(f"2026-11-12 10:{i:02d}:00|OK\n" for i in range(40)))
    (log / "vward-tunnel-health.log").write_text(
        "2026-11-12 10:00:00|DOWN->UP|if=1\n"
        "2026-11-12 10:01:00|DNS_RULES result=mismatch config=16 live=1 reapplied=15 try=1 missing=private.example\n"
        "2026-11-12 10:02:00|DNS_RULES result=ok config=16 live=16 tries=1 resolves=no\n"
        "2026-11-12 10:03:00|DNS_RULES result=no_live_file\n"
        "2026-11-12 10:04:00|DNS_RULES result=ok config=0 live=0 tries=0 resolves=skipped\n")
    (log / "vward-policy-audit-chain.log").write_text(
        "2026-11-12 00:10:04 ===== AUDIT_CHAIN_START =====\n"
        "2026-11-12 00:10:04 SUMMARY_BEFORE=private.example\n"
        "2026-11-12 00:10:09 AUDIT_PROCESS_FINISHED rc=1\n"
        "2026-11-12 00:10:09 CHAIN_ABORT audit_rc=1\n"
        "2026-11-12 00:11:08 CHAIN_ABORT audit_summary_not_confirmed\n"
        "2026-11-12 00:12:09 CHAIN_ABORT signal=TERM\n"
        "2026-11-12 00:13:09 CHAIN_ABORT signal=private.example\n"
        "2026-11-12 01:10:04 SUBNET_SYNC_START\n"
        "2026-11-12 01:10:06 SUBNET_SYNC_FINISHED rc=0\n"
        "2026-11-12 01:12:06 SUBNET_SYNC_FINISHED rc=75\n"
        "2026-11-12 01:14:06 SUBNET_SYNC_FINISHED rc=75 private.example\n"
        "untimestamped https://private.example/\n")
    (log / "vward-policy-audit-summary.log").write_text(
        "2026-11-11 00:10:12|SKIPPED_TUNNEL_DOWN|tunnel=OpkgTun0|health=none\n"
        "2026-11-10 00:39:47|duration=1785s|targets=538|checked=538|ok=23\n")
    (log / "vward/archive/vward-tunnel-guard.log.20261111-000000.gz").write_text("old")
    e = os.environ | {"REQUEST_METHOD": "GET", "QUERY_STRING": "action=log&name=all&count=20", "VWARD_ROOT_PREFIX": str(tmp), "JQ": jq or "jq",
                      "VWARD_PROFILE_LIB": str(tmp / "none")}
    def archive(root):
        return subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], capture_output=True, timeout=30,
                              env=e | {"VWARD_ROOT_PREFIX": str(root), "VWARD_LOG_ROOT": str(root / "opt/var/log"),
                                       "QUERY_STRING": "action=log-archive"}).stdout

    archive_head, archive_data = archive(tmp).split(b"\n\n", 1)
    if b"Content-Type: application/gzip" not in archive_head or b"Content-Disposition: attachment" not in archive_head:
        fail(f"archive must be streamed as a download: {archive_head!r}")
    with tarfile.open(fileobj=io.BytesIO(archive_data), mode="r:gz") as tar:
        names = tar.getnames()
        if "vward-wan-guard.log" not in names or "vward/archive/vward-tunnel-guard.log.20261111-000000.gz" not in names:
            fail(f"archive omitted a live or retained journal: {names!r}")
    missing_head, _ = archive(tmp / "no-logs").split(b"\n\n", 1)
    if b"Status: 404 Not Found" not in missing_head or b"Content-Disposition: attachment" in missing_head:
        fail(f"an unavailable archive must be an HTTP failure, not a downloaded error document: {missing_head!r}")
    out = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=e, capture_output=True, text=True).stdout.split("\n\n", 1)[-1]
    heads = re.findall(r"^@@VWARD-LOG ([a-z]+)$", out, re.M)
    if heads != all_api or "class=HEALTHY" not in out or out.count("|OK") != 20 or "10:39:00|OK" not in out:
        fail(f"RED: name=all must answer every source once, each cut to count: {heads} {out[:400]!r}")
    samples = [
        "@@VWARD-LOG dnsrules\n2026-11-12 10:01:00|DNS_RULES|result=mismatch|config=16|live=1|reapplied=15|try=1",
        "10:02:00|DNS_RULES|result=ok|config=16|live=16|tries=1|resolves=no",
        "10:03:00|DNS_RULES|result=no_live_file",
        "10:04:00|DNS_RULES|result=ok|config=0|live=0|tries=0|resolves=skipped",
        "@@VWARD-LOG policyrun\n2026-11-12 00:10:04|POLICY_SCAN_START",
        "00:10:09|POLICY_SCAN_ABORT|audit_rc=1",
        "00:11:08|POLICY_SCAN_ABORT|reason=summary_unconfirmed",
        "00:12:09|POLICY_SCAN_ABORT|signal=TERM",
        "01:10:04|POLICY_SYNC_START",
        "01:10:06|POLICY_SYNC_RESULT|rc=0",
        "01:12:06|POLICY_SYNC_RESULT|rc=75",
        "|SKIPPED_TUNNEL_DOWN|",
        "|duration=1785s|targets=538|checked=538|ok=23",
    ]
    def check_diagnostics(out):
        for sample in samples:
            if sample not in out:
                fail(f"the DNS and scan events are missing: {sample!r}")
        if any(raw in out for raw in ("DOWN->UP", "private.example", "SUMMARY_BEFORE", "AUDIT_PROCESS_FINISHED")):
            fail("the diagnostic journals must export only the relevant events and fields")
    check_diagnostics(out)
    # Filter first, so unrelated tunnel state changes do not push the recent DNS event
    # outside the read limit. The filtered journal can also be requested on its own.
    live_health = log / "vward-tunnel-health.log"
    now = datetime.now().strftime("%Y-%m-%d %H:%M:%S")
    with live_health.open("a") as live:
        live.write(f"{now}|DNS_RULES result=gave_up config=16 live=15 tries=3\n")
        live.write(f"{now}|DEGRADED->UP|if=1\n" * 110)
    e["QUERY_STRING"] = "action=log&name=dnsrules&count=20&hours=1"
    out = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=e, capture_output=True, text=True).stdout.split("\n\n", 1)[-1]
    if out.strip() != f"{now}|DNS_RULES|result=gave_up|config=16|live=15|tries=3":
        fail(f"recent DNS events must survive the count and hour filters: {out!r}")
    # «Скачать» (owner 13.11.2026): the whole live journal, not the entries shown.
    listener = tmp / "opt/bin/vward-dns-media.sh"
    listener.parent.mkdir()
    listener.write_text(
        "#!/bin/sh\n"
        '[ "$1" = faults ] || exit 1\n'
        'if [ "$VWARD_DNS_AUTO_ROLE" = 1 ]; then echo error=profile_unavailable >&2; exit 1; fi\n'
        "echo '2026-11-12T10:04:02Z reason=answered name=www.example.org type=1 addresses=192.0.2.1'\n"
        "echo 'unexpected https://private.example/'\n"
    )
    listener.chmod(0o755)
    e["QUERY_STRING"] = "action=log&name=all&count=20&full=1"
    out = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=e, capture_output=True, text=True).stdout.split("\n\n", 1)[-1]
    if ("|DNS_LISTENER|role=media|reason=answered name=www.example.org type=1 addresses=192.0.2.1" not in out
            or "|DNS_LISTENER_HISTORY|role=auto result=unavailable reason=profile_unavailable" not in out
            or "|DNS_LISTENER_HISTORY|role=media result=read_ok" not in out
            or "|DNS_LISTENER_STATUS|" in out
            or "https://private.example/" in out):
        fail("the full journal omitted valid DNS listener evidence or exposed raw listener output")
    listener.write_text('#!/bin/sh\nprintf "error=profile_unavailable\\nhttps://private.example/\\n" >&2; exit 1\n')
    unread = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=e, capture_output=True, text=True).stdout.split("\n\n", 1)[-1]
    if ("|DNS_LISTENER_HISTORY|role=auto result=unavailable reason=unclassified" not in unread
            or "|DNS_LISTENER_HISTORY|role=media result=unavailable reason=unclassified" not in unread
            or "https://private.example/" in unread or "reason=profile_unavailable" in unread):
        fail("ambiguous listener failure must not emit raw output or a falsely specific error")

    if out.count("|OK") != 40 or "10:00:00|OK" not in out:
        fail(f"RED: full=1 must answer the whole live journal: {out.count('|OK')} entries")
    check_diagnostics(out)
    if jq:
        parts = tmp / "parts"
        parts.mkdir()
        (parts / "vward.off").touch()
        audit_file = log / "vward/console-audit.log"
        audit_env = e | {"VWARD_COMPONENT_STATE": str(parts), "VWARD_CONSOLE_AUDIT_LOG": str(audit_file),
                         "VWARD_ACTOR": "components-agent asked-by=private.example"}
        helper = ROOT / "components/console/scripts/vward-console-config.sh"
        for service in ("example-service", "https://private.example/path"):
            refused = subprocess.run(["sh", str(helper), "service", "on", service, "auto"],
                                     env=audit_env, capture_output=True, text=True, timeout=10)
            if refused.returncode != 75 or refused.stdout.strip() != "error=vward_off":
                fail(f"failed service call's result changed: {refused.stdout!r}")
        audit = audit_file.read_text()
        if "|service on example-service error=vward_off|actor=components-agent" not in audit or "private.example" in audit:
            fail(f"failed service audit must name its safe id and actor only: {audit!r}")

        def clear(value, confirm="LOG_CLEAR"):
            body = f"op=journal&target=clear&value={value}" + (f"&confirm={confirm}" if confirm else "")
            e2 = os.environ | {"REQUEST_METHOD": "POST", "QUERY_STRING": "action=config", "HTTP_X_VWARD_REQUEST": "console",
                               "CONTENT_TYPE": "application/x-www-form-urlencoded", "CONTENT_LENGTH": str(len(body)), "VWARD_ROOT_PREFIX": str(tmp),
                               "JQ": jq, "VWARD_PROFILE_LIB": str(tmp / "none"), "VWARD_CONSOLE_CONFIG_BIN": str(ROOT / "components/console/scripts/vward-console-config.sh"),
                               "VWARD_CONSOLE_AUDIT_LOG": str(log / "vward/console-audit.log"), "VWARD_CONSOLE_CACHE_DIR": str(tmp / "cache"),
                               "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"), "TMPDIR": str(tmp)}
            r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=e2, input=body, capture_output=True, text=True)
            return r.stdout.split("\n\n", 1)[-1].strip()
        if '"confirmation_required"' not in clear("tunnel", None) or (log / "vward-tunnel-guard.log").stat().st_size == 0:
            fail(f"«Очистить» without the confirmation must not clear: {clear('tunnel', None)}")
        got = clear("tunnel")
        if '"ok":true' not in got and "action_unavailable" not in got:
            fail(f"«Очистить» VPN: {got}")
        if "action_unavailable" not in got:
            if (log / "vward-tunnel-guard.log").stat().st_size or not (log / "vward/archive/vward-tunnel-guard.log.20261111-000000.gz").exists() or \
               (log / "vward-wan-guard.log").stat().st_size == 0:
                fail("RED: «Очистить» empties the chosen live journal only, the archive stays")
            if '"invalid_value"' not in clear("passwd") and '"invalid_operation"' not in clear("passwd"):
                fail("an unknown journal is refused")
# «Скачать»: no reload, no redraw (owner 12.11.2026), the whole live journal (owner 13.11.2026).
_a = JS.index("else if (a === 'log-save')"); _b = JS.index("else if", _a + 10)
if "render()" in JS[_a:_b] or "loadLog(" in JS[_a:_b]:
    raise SystemExit("CONSOLE_LOGS_ALL=FAIL: «Скачать» reloads or redraws the journal")
if "logFull(tab)" not in JS[_a:_b] or "apiText('log', { name: tab, full: 1 })" not in JS:
    fail("«Скачать» must save the whole live journal for a legacy component tab")
if "logFull('all').then(text => download(" not in JS or "timeline: 1, history: 1, hours: hours" not in JS:
    fail("«Скачать оба» must download one combined file for the selected period")


def check_keenetic_timeline():
    # Reconstruct the reported chronology without real router data or network requests.
    with tempfile.TemporaryDirectory() as work:
        root = Path(work)
        logs = root / "opt/var/log"
        archives = logs / "vward/archive"
        archives.mkdir(parents=True)
        clock = int(datetime.fromisoformat("2026-12-12T01:15:00+03:00").timestamp())
        profile = root / "profile"
        profile.write_text(f'''vward_profile_load() {{ return 1; }}
date() {{
    case "$*" in
        '+%s'|-r*" +%s") echo {clock} ;;
        '+%Y-%m-%d %H:%M:%S') echo '2026-12-12 01:15:00' ;;
        *) command date "$@" ;;
    esac
}}
''')
        curl = root / "curl"
        curl.write_text('''#!/bin/sh
printf '%s\n' "$*" >> "$TEST_CALLS"
[ "$TEST_RCI" = up ] || exit 28
cat "$TEST_NATIVE"
''')
        curl.chmod(0o700)
        rows = {}
        for i in range(1, 17):
            stamp = "00:54:07" if i <= 4 else "00:54:08" if i <= 8 else "00:56:17"
            action = "removed" if i <= 8 else "restored"
            rows[str(i)] = {"id": i, "timestamp": f"Dec 12 {stamp}", "ident": "ndm",
                            "message": {"level": "Info", "message": f"Dns::Manager: binding {action}."}}
        rows["17"] = {"id": 17, "timestamp": "Dec 12 00:56:27", "ident": "ndm", "message": {
            "level": "Warning", "message": 'Multiline warning\n  continuation now\n  "token":"private-fixture-value"'}}
        rows["18"] = {"id": 18, "timestamp": "2026-12-11T21:56:30.123Z", "ident": "ndm|test", "message": {
            "level": "ERR", "message": "ISO fractional marker"}}
        rows["19"] = {"id": 19, "timestamp": "2026-12-12 00:56:31.123", "ident": "ndm", "message": {
            "level": "INFO", "message": "ISO local marker"}}
        rows["20"] = {"id": 20, "timestamp": "2026-12-12 00:56:32.+0300", "ident": "ndm", "message": {
            "level": "INFO", "message": "INVALID_NATIVE_STAMP"}}
        native = root / "native"
        native.write_text(json.dumps({"log": rows, "continued": False}))
        live = logs / "vward-tunnel-health.log"
        observed = "2026-12-12 {}|DNS_RULES result=ok config=0 live=0 tries=0 resolves=skipped\n"
        live.write_text(observed.format("00:55:02") + observed.format("00:57:05"))
        with gzip.open(archives / "vward-tunnel-health.log.20261212-005600.gz", "wt") as retired:
            retired.write(observed.format("00:55:02"))
        env = os.environ | {"TZ": "Europe/Moscow", "REQUEST_METHOD": "GET", "JQ": jq or "jq",
                            "CURL": str(curl), "VWARD_LOG_ROOT": str(logs), "VWARD_ROOT_PREFIX": str(root),
                            "VWARD_PROFILE_LIB": str(profile), "VWARD_CONSOLE_CACHE_DIR": str(root / "cache"),
                            "TEST_RCI": "up", "TEST_NATIVE": str(native), "TEST_CALLS": str(root / "calls")}

        def read(params, **extra):
            r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=env | extra | {"QUERY_STRING": params},
                               text=True, capture_output=True, timeout=10, check=True)
            return r.stdout.split("\n\n", 1)[1]

        screen_query = "action=log&name=all&timeline=1&hours=1&count=50"
        history_query = screen_query + "&history=1"
        screen = read(screen_query)
        native_meta = f"@@VWARD-SNAPSHOT fresh {clock}"
        if screen.count(native_meta) != 1 or f"@@VWARD-LOG keenetic\n{native_meta}\n" not in screen:
            fail("native snapshot provenance must travel with the source, not other journal lines")
        if read(screen_query) != screen:
            fail("re-reading the same snapshot changes or duplicates records")
        if ("2026-12-11T21:56:30.123Z|KEENETIC|error|ndm_test|ISO fractional marker" not in screen or
                "2026-12-12 00:56:31.123+0300|KEENETIC|info|ndm|ISO local marker" not in screen or
                "INVALID_NATIVE_STAMP" in screen):
            fail(f"native ISO time/zone, component validation or level failed: {screen}")

        # The first VWARD record rotates into the .gz before export.
        live.write_text(observed.format("00:57:05"))
        export = read(history_query)
        calls = (root / "calls").read_text().splitlines()
        if len(calls) != 1 or '{"once":true,"max-lines":500}' not in calls[0] or not calls[0].endswith("/rci/show/log"):
            fail(f"Keenetic must be read via one bounded RCI snapshot: {calls}")
        if "private-fixture-value" in screen + export:
            fail("a token in a native continuation was exposed")
        start = JS.index("const LOG_TABS =")
        render = JS[start:JS.index("const DETAILS =", start)]
        load = JS[JS.index("const LOGRUN = {}"):JS.index("function logStamp(")]
        js = '''
const { screen, exportText, unavailable } = JSON.parse(require("fs").readFileSync(0, "utf8"));
const S = { logs: {}, loadedAt: {} }, LOGINFO = [], LOGMORE = {}, LOG_HOURS = 1, LOG_MAX = 1000;
const logNewest = false, logTab = 'all', logShown = {all: 50}, logN = 50;
const esc = s => String(s), ico = () => '', plural = () => '';
async function apiText(action, options) { return options.history ? exportText : screen; }
''' + render + load + '''
(async () => {
    await loadLogOnce('all');
    console.log(JSON.stringify({ panel: logFeed(S.logs.all), file: await logFull('all'),
      degraded: logTimelineExport('all', 1, logSplit(unavailable), false) }));
})();
'''
        unavailable = read(history_query, TEST_RCI="down", VWARD_CONSOLE_CACHE_DIR=str(root / "no-rci"))
        data = {"screen": screen, "exportText": export, "unavailable": unavailable}
        r = subprocess.run(["node", "-e", js], input=json.dumps(data), text=True, capture_output=True,
                           env=os.environ | {"TZ": "UTC"}, timeout=10)
        if r.returncode:
            fail(r.stderr)
        result = json.loads(r.stdout)
        for key in ("panel", "file"):
            text = result[key]
            if "@@VWARD-SNAPSHOT" in text:
                fail(f"{key} exposed metadata as a journal entry")
            if text.count("binding removed.") != 8 or text.count("binding restored.") != 8 or "continuation now" not in text:
                fail(f"{key} lost Keenetic records or multiline warning: {text}")
            fragments = ["21:54:07", "21:54:08", "21:55:02", "21:56:17", "21:57:05"]
            positions = [text.find(x) for x in fragments]
            if -1 in positions or positions != sorted(positions):
                fail(f"{key} has the wrong timeline order across time zones: {positions}")
        if "config=0|live=0" not in result["file"] or "Начало интервала не покрыто" not in result["file"]:
            fail("the combined export omitted VWARD counters or the Keenetic retention warning")
        if "[Keenetic] Журнал недоступен:" not in result["degraded"] or "21:55:02" not in result["degraded"]:
            fail("unavailable Keenetic must be identified without losing VWARD's archive")
        if "host_not_allowed" not in read(screen_query, HTTP_HOST="untrusted.example.com"):
            fail("the combined journal bypassed the existing request guard")


check_keenetic_timeline()
print("CONSOLE_LOGS_ALL=PASS")
