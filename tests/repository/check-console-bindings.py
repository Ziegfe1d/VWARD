#!/usr/bin/env python3
"""Panel contract: every control is wired, every link resolves, every API call is allowed."""

import json
import re
import shutil
import subprocess
from pathlib import Path


root = Path(__file__).resolve().parents[2]
html = (root / "web/index.html").read_text(encoding="utf-8")
js = (root / "web/assets/vward-console.js").read_text(encoding="utf-8")
api = (root / "web/cgi-bin/api.cgi").read_text(encoding="utf-8")
registry = json.loads((root / "config/components/component-registry.json").read_text(encoding="utf-8"))


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


# Shell markup: stable anchors only, no inline code or styles (CSP: script-src/style-src 'self').
for marker in ("pageTitle", "content", "tabbar", "layer", "toasts", "backBtn", "searchBtn", "bellBtn", "themeBtn"):
    if f'id="{marker}"' not in html:
        fail(f"нет элемента каркаса Панель VWARD: {marker}")
html_ids = re.findall(r'\bid="([^"]+)"', html)
if len(html_ids) != len(set(html_ids)):
    fail("повторяющиеся id в index.html")
if re.search(r"\son[a-z]+=", html) or "style=" in html or "<style" in html or re.search(r"<script>(?!</script>)", html):
    fail("index.html содержит встроенные обработчики, стили или скрипты")
if 'style="' in js or "style=\\\"" in js:
    fail("JavaScript строит разметку со встроенными стилями - CSP их заблокирует")

node = shutil.which("node")
if node:
    result = subprocess.run([node, "--check", root / "web/assets/vward-console.js"], capture_output=True, text=True)
    if result.returncode != 0:
        fail("синтаксис JavaScript: " + (result.stderr.strip() or result.stdout.strip()))
if re.search(r"\?\.|\?\?", js):
    fail("optional chaining / nullish coalescing не поддерживаются старыми WebView")

# Actions: every button has a handler and every handler has a button.
produced = set(re.findall(r"data-act=\"([a-z-]+)\"", js)) | set(re.findall(r"btn\('([a-z-]+)'", js))
handled = set(re.findall(r"a === '([a-z-]+)'", js))
if produced - handled:
    fail("кнопки без обработчика: " + ", ".join(sorted(produced - handled)))
if handled - produced:
    fail("обработчики без кнопок: " + ", ".join(sorted(handled - produced)))
confirms = set(re.findall(r"data-confirm=\"([a-z-]+)\"", js))
confirmed = set(re.findall(r"^\s+'([a-z-]+)': (?:\(\)|c) =>", js, re.MULTILINE))
if confirms - confirmed:
    fail("подтверждения без действия: " + ", ".join(sorted(confirms - confirmed)))
forms = set(re.findall(r'data-form="([a-z-]+)"', js))
form_handlers = set(re.findall(r"f === '([a-z-]+)'", js))
if forms - form_handlers:
    fail("формы без обработчика: " + ", ".join(sorted(forms - form_handlers)))

# Every action the Panel sends by POST is one the API accepts by POST.
api_src = api
post_ok = set(re.search(r'case "\$ACTION" in\n\s+(settings\|control[^)]*)\) ;;', api_src).group(1).split("|"))
posted = set(re.findall(r"apiPost\('([a-z-]+)'", js)) | set(re.findall(r"runLong\('[a-z-]+', '([a-z-]+)'", js)) | set(re.findall(r"runAction\('[a-z-]+', '([a-z-]+)'", js))
if posted - post_ok:
    fail("POST-действия, которые API отклонит: " + ", ".join(sorted(posted - post_ok)))

# Navigation: every page and detail page has a renderer, every static link resolves.
pages = set(re.findall(r"\{ id: '([a-z]+)', title: '[^']+', icon: '[a-z]+', group:", js))
if len(pages) != 10:
    fail(f"ожидалось 10 разделов, найдено {len(pages)}")
details = set(re.findall(r"^  '?([a-z][a-z-]*)'?: \{ title:", js.replace(js.split("const ACTIVITY = {", 1)[1].split("\n};", 1)[0], ""), re.MULTILINE))
renderers = set(re.findall(r"^  ([a-z]+)\(\) \{", js, re.MULTILINE)) | set(re.findall(r"^  '([du]-[a-z-]+)'\(\) \{", js, re.MULTILINE))
# Section event pages (a-<key>) come from ACTIVITY and share one renderer.
activity_block = js.split("const ACTIVITY = {", 1)[1].split("\n};", 1)[0]
activity = set(re.findall(r"^  ([a-z]+): \{ title:", activity_block, re.MULTILINE))
if not activity or "RENDER['a-' + k] = () => activityPage(k);" not in js:
    fail("section event pages are not registered")
if (pages | details) - renderers:
    fail("разделы без отрисовки: " + ", ".join(sorted((pages | details) - renderers)))
targets = set(re.findall(r"data-go=\"([a-z][a-z-]*)\"", js)) | set(re.findall(r"'(d-[a-z-]+|u-[a-z-]+|c-[a-z-]+)'\]", js))
targets |= {m for m in re.findall(r"\['[^']+', [^\]]*?'([a-z][a-z-]+)'(?:, '[^']*')?\]", js) if m in pages or m in details}
components = set(re.findall(r"\{ id: '([a-z-]+)', when: '", js))
unknown = {t for t in targets if t not in pages and t not in details and not (t.startswith("c-") and t[2:] in components) and not (t.startswith("a-") and t[2:] in activity)}
if unknown:
    fail("переходы на несуществующие страницы: " + ", ".join(sorted(unknown)))

# Components: the Panel lists exactly the registry.
# Frozen components (fix.39, settings-registry «parts_hidden») have no section.
hidden = set(json.loads((root / "config/settings/settings-registry.json").read_text(encoding="utf-8")).get("parts_hidden", []))
registry_ids = {c["id"] for c in registry["components"]} - hidden
if components != registry_ids:
    fail("компоненты Панель VWARD не совпадают с реестром: " + ", ".join(sorted(components ^ registry_ids)))

# Search index points at rows that exist.
row_keys = set(re.findall(r"\[\s*'([^']+)',", js)) | set(re.findall(r"ctrlRow\('([^']+)'", js)) | set(re.findall(r'data-key="([^"]+)"', js))
for page_id, key in re.findall(r"\['([a-z][a-z-]*)', '([^']+)'\]", js.split("const SEARCH_INDEX = [", 1)[1].split("];", 1)[0]):
    if (page_id not in pages and page_id not in details) or key not in row_keys:
        fail(f"запись поиска без строки: {page_id}:{key}")

# API: every call is an allowed action; POST only for mutation actions; confirmation tokens exist server-side.
api_actions = set(re.search(r'case "\$ACTION" in\s*\n\s*([^)]+)\)', api).group(1).split("|"))
post_actions = set(re.search(r'case "\$ACTION" in\s*\n\s*(settings\|control[^)]+)\)', api).group(1).split("|"))
gets = set(re.findall(r"apiGet\('([a-z-]+)'", js)) | set(re.findall(r"apiText\('([a-z-]+)'", js))
posts = set(re.findall(r"(?:apiPost|runAction)\((?:'[a-z-]+', )?'([a-z-]+)'", js))
if gets - api_actions:
    fail("GET-действия вне allowlist API: " + ", ".join(sorted(gets - api_actions)))
if posts - post_actions:
    fail("POST-действия вне allowlist API: " + ", ".join(sorted(posts - post_actions)))
for token in set(re.findall(r"confirm: '([A-Z_0-9]+)'", js)) | set(re.findall(r"'(WIFI_[A-Z0-9_]+)'", js)):
    if token not in api:
        fail(f"токен подтверждения неизвестен API: {token}")
if "'X-VWARD-Request': 'console'" not in js or "application/x-www-form-urlencoded" not in js:
    fail("POST-запросы без заголовка защиты от подделки")

# Journals: component tabs go through log_file; aggregate tabs go through
# the timeline dispatcher. Check the actual server cases for each, separately.
def log_ids(block: str) -> set[str]:
    return set(re.findall(r"\{ id: '([a-z]+)', label: '", block))


log_tabs = log_ids(js.split("const LOG_TABS = [", 1)[1].split("];", 1)[0])
log_views = log_ids(js.split("const LOG_VIEW = [", 1)[1].split("].concat(LOG_TABS);", 1)[0])
raw_dispatch = re.search(r'(?ms)^log_file\(\) \{\n\s*case "\$1" in\n(.*?)^    esac$', api)
timeline_dispatch = re.search(
    r'(?ms)^    if \[ "\$TIMELINE" = 1 \]; then\n.*?^        case "\$NAME" in\n(.*?)^        esac$',
    api,
)
if not raw_dispatch or not timeline_dispatch:
    fail("не найден диспетчер источников журналов API")
api_logs = set(re.findall(r"^ {8}([a-z]+)\)\s*$", raw_dispatch.group(1), re.MULTILINE))
timeline_cases = re.findall(r"^ {12}([a-z]+(?:\|[a-z]+)*)\)\s*$", timeline_dispatch.group(1), re.MULTILINE)
api_views = {name for clause in timeline_cases for name in clause.split("|")}
missing_logs = (log_tabs - api_logs) | (log_views - api_views)
if missing_logs:
    fail("вкладки журналов вне allowlist API: " + ", ".join(sorted(missing_logs)))

# Server-side guarantees that the Panel relies on.
if "action=exec" in api or "action=file" in api or "action=ndmc" in api:
    fail("обнаружен запрещённый generic control API")
for token in ("ROUTE_RECONCILE", "POLICY_REFRESH", "POLICY_RECONCILE", "APPLY_UPDATE", "ROLLBACK_UPDATE", "RECOVER_UPDATE", "ADS_PUBLISH", "HTTPS_START"):
    if token not in api:
        fail(f"нет server-side confirmation token: {token}")
if "state_action_not_allowed" not in api or "rollback_unavailable" not in api or "recovery_not_required" not in api:
    fail("Update Engine server-side state preconditions are incomplete")
tcpdump_counter = re.search(r"^TCPDUMP_COUNT=.*$", api, re.MULTILINE)
if not tcpdump_counter or "udp dst port 53" in tcpdump_counter.group(0):
    fail("Panel API tcpdump counter is missing or depends on the truncated ps command tail")

# Sections show their own events: nothing jumps to the raw journals, and timing is
# not shown as a setting nobody can change.
if "data-log-go" in js or "'open-log'" in js:
    fail("a section still sends the user to the raw journals")
# fix.38: autopick's history is «Вся история» on its own page; route reconciliation keeps its row.
if 'data-go="a-adaptive">' not in js:
    fail("autopick's page lacks «Вся история»")
for row in ("['Сверка маршрутов', '', '', 'a-routing']",
            "['История агента VPN', '', '', 'a-tunnel']", "ctrlRow('Восстановление VPN', modeSlider('network',"):
    if row not in js:
        fail(f"Panel row changed: {row}")

# fix.38.1 (owner 12.11.2026): the service's tunnel is a slider when it fits; «Восстановление VPN» is the
# network agent's mode in place (no jump to the agents' list); each agent is one switch, no stack of sliders.
for need in ("tuns.length + 1 <= 4 ? choiceSlider('svc-tun:' + id,", "else if (key.startsWith('svc-tun:'))",
             "sw('data-agent-act=\"' + a[0] + '\"'", "if (t.dataset.agentAct) {"):
    if need not in js:
        fail(f"fix.38.1: {need!r} is missing")
# fix.38.1: a page with its data on the screen is renewed quietly; «медленно» only with data missing.
if "keys && keys.every(k => S[k] != null))) return; b.slow = true;" not in js or "busyStart(id, keys)" not in js:
    fail("fix.38.1: the slow-router words show although the page's data is on the screen")
# fix.38.1 (Panel audit 12.11.2026): no «Зависимости» pages without a way in (an old address opens the
# component); the Overview's «Обновления» opens VWARD's updates; the AdGuard Home update page has its own title.
if "DETAILS['deps-'" in js or "function depsPage(" in js or "if (/\\/deps$/.test(p)) return idOf(p.slice(0, -5));" not in js:
    fail("fix.38.1: the «Зависимости» pages are back, or an old address of one opens nothing")
if "title: 'Обновления', to: 'u-vward'," not in js or "'u-agh': { title: 'Обновление AdGuard Home'," not in js:
    fail("fix.38.1: «Обновления» on the Overview or the AdGuard Home update page title")
# fix.38.1 (owner 12.11.2026, technical clutter): no «Запрошено в» under a history, «Отказов подряд» only above
# zero, «Очистка» only what takes space, no per-part version and date, no «opkg», no «HTTPS-фильтр: недоступен»,
# two cron lines of one script told apart.
for need in ("(num(wg.down_streak) ? kv([['Отказов подряд'", "const rows = CLEAN.filter(g => kb[g[0]]).map(", "kv([['Запуск', c.when]]) +",
             "S.https && S.https.ok ? ['HTTPS-фильтр'", "esc(JOB_TAGS[x.tag] || JOB_NAMES[x.name] || x.name)"):
    if need not in js:
        fail(f"fix.38.1 clutter: {need!r} is missing")
for gone in ("'<p class=\"log-at\">Запрошено в '", "['Обновляется через'", "['Версия', verHuman(x.release"):
    if gone in js:
        fail(f"fix.38.1 clutter: {gone!r} is back")
if 'tag: (.[4] // "")' not in api:
    fail("fix.38.1: cron-data gives each line its status tag")
if "watch ? 'd-agents' : null" in js or "compact-modes" in js:
    fail("fix.38.1: «Восстановление VPN» leads to the agents' list again, or the per-agent sliders are back")

print("CONSOLE_BINDINGS=PASS")
