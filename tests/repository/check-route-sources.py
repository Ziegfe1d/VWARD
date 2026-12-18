#!/usr/bin/env python3
"""Routing sources: the small hint lists and the official subnets.

The functions are taken from the scripts themselves and run with a stand-in
download: a good list is kept and reported, a missing or too short one leaves
the last good copy in place and is reported as failed.
"""

import json
import os
import re
import shlex
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HINTS = (ROOT / "components/route-tools/scripts/vward-route-hints-update.sh").read_text()
POLICY = (ROOT / "components/policy-sync/scripts/vward-policy-sync.sh").read_text()
JS = (ROOT / "web/assets/vward-console.js").read_text()
API = (ROOT / "web/cgi-bin/api.cgi").read_text()
ADMISSION = ROOT / "components/runtime/lib/vward-runtime-admission.sh"


def fail(msg):
    raise SystemExit(f"ROUTE_SOURCES=FAIL: {msg}")


def func(src, name):
    m = re.search(r"^" + re.escape(name) + r"\(\)\n\{\n.*?^\}\n", src, re.S | re.M)
    if not m:
        fail(f"function {name} not found")
    return m.group(0)


for url in ("https://raw.githubusercontent.com/1andrevich/Re-filter-lists/main/community.lst",
            "https://community.antifilter.download/list/domains.lst"):
    if url not in HINTS:
        fail(f"hint source missing: {url}")
if '"$CACHE/refilter.tsv" "$CACHE/antifilter.tsv"' not in HINTS:
    fail("the hint lists must join the catalog")
if "https://core.telegram.org/resources/cidr.txt" not in POLICY or '"$OFFICIAL_SRC"/*.cidr' not in POLICY:
    fail("official subnets must join the IP catalog")

start = JS.index("const ROUTE_SOURCES = [")
end = JS.index("// Addresses Keenetic learned", start)
ui = """
const assert = require('node:assert/strict');
let ipOn = true;
const compOn = id => id !== 'policy-sync' || ipOn;
const fmtStamp = t => 'T' + t, fmtInt = String;
""" + JS[start:end] + """
const one = {sources:[{id:'refilter',ts:20,ok:true,status:'ok'}]};
assert.match(routeSourcesRow(one)[5], /6.*нет данных/);
const failure = {id:'refilter',ts:20,ok:false,status:'fail',count:4,last_success:10,copy:'catalog'};
const data = {sources:[failure, {id:'official',ts:21,ok:false,status:'fail'}, {id:'itdog',ts:22,ok:true,status:'unchanged'}]};
let states = routeSourceStates(data);
assert.match(routeSourcesRow(data)[5], /2 из 7.*4.*нет данных.*1 без изменений/);
let details = routeSourceDetails(states.find(x => x.source.id === 'refilter')).join(' ');
assert.match(details, /Попытка T20.*Последняя успешная загрузка T10.*Предыдущая копия использована при сборке каталога/);
states = routeSourceStates({sources:[{id:'refilter',ts:20,ok:false,count:4}]});
details = routeSourceDetails(states.find(x => x.source.id === 'refilter')).join(' ');
assert.match(details, /Нет даты.*Использование предыдущей копии не подтверждено/);
ipOn = false;
assert.match(routeSourcesRow(data)[5], /1 из 4.*2.*нет данных.*3 выключены/);
assert.match(routeSourceDetails(routeSourceStates(data).find(x => x.source.id === 'official'))[0], /IP-категории/);
assert.equal(routeSourcesRow({sources: ROUTE_SOURCES.filter(x => !x.ip).map(x => ({id:x.id,ts:10,ok:true}))})[5], '3 выключены');
ipOn = true;
assert.equal(routeSourcesRow({sources: ROUTE_SOURCES.map(x => ({id:x.id,ts:10,ok:true}))})[5], 'все обновлены');
"""
page_start = JS.index("  'd-rsources'() {")
page_end = JS.index("  'd-adaptive'() {", page_start)
ui += "const pages = {\n" + JS[page_start:page_end] + "};\n" + r"""
const S = { route: data, services: { ok: true, services: [{id:'test'}] } };
const esc = String, catalogStamp = String, panel = (title, body) => '<section title="' + title + '">' + body + '</section>';
const loadError = () => '', kv = () => '', btn = () => '', resultBox = () => '', ico = () => '';
const page = pages['d-rsources']();
const disabledReason = 'Источник не обновляется. IP-категории выключены.';
assert.ok(!page.includes(disabledReason));
ipOn = false;
const disabledPage = pages['d-rsources']();
assert.equal(disabledPage.split(disabledReason).length - 1, 3);
assert.match(disabledPage, /Официальные подсети сервисов.*Источник не обновляется\. IP-категории выключены\..*Попытка T21/);
ipOn = true;
assert.equal((page.split('</section>')[0].match(/<li class="row">/g) || []).length, 7);
assert.match(page, /<section title="Сервисы">.*Каталог сервисов iplist/);
delete S.services;
assert.doesNotMatch(pages['d-rsources'](), /Каталог сервисов iplist/);
"""
r = subprocess.run(["node", "-e", ui], capture_output=True, text=True)
if r.returncode:
    fail(r.stderr)

with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    served = tmp / "served"; served.mkdir()
    status = tmp / "sources.status"

    def run_writer(script, stamp, catalog_ready=1):
        env = dict(os.environ, VWARD_ROOT_PREFIX=str(tmp), NOW=str(stamp), TEST_CATALOG_READY=str(catalog_ready))
        shell = f'. {shlex.quote(str(ADMISSION))}\n' + """
date() { if [ "$*" = '+%s' ]; then printf '%s\\n' "$NOW"; else command date "$@"; fi; }
""" + script + """
vward_route_sources_publish "$SOURCES_STATUS" "$WORK/source-results.tsv" "$TEST_CATALOG_READY"
"""
        res = subprocess.run(["sh", "-c", shell], env=env, text=True, capture_output=True)
        if res.returncode:
            fail(f"writer failed: {res.stdout} {res.stderr}")
        return {r[0]: r[2:] for r in (line.split("|") for line in status.read_text().splitlines())}

    hints = "\n".join([
        f'WORK="{tmp}/work"; CACHE="{tmp}/cache"; SOURCES_STATUS="{status}"; mkdir -p "$WORK" "$CACHE"',
        'rm -f "$WORK/source-results.tsv"',
        # fetch URL OUT: the file named after the URL's last part, if served.
        'fetch() { f="' + str(served) + '/$(basename "$1")"; [ -s "$f" ] && cp "$f" "$2"; }',
        func(HINTS, "normalize_domains"), func(HINTS, "update_text_list"), func(HINTS, "source_status"),
        'if update_text_list refilter "https://x/community.lst" refilter-community 3; then source_status refilter ok; else source_status refilter fail; fi',
        'if update_text_list antifilter "https://x/domains.lst" antifilter-community 3; then source_status antifilter ok; else source_status antifilter fail; fi',
    ])
    domains = "4pda.ru\n# comment\nautodesk.com\n*.adguard.com\nwww.chatgpt.com.\nBAD DOMAIN\n"
    (served / "community.lst").write_text(domains)
    (served / "domains.lst").write_text("a.example\nb.example\n")
    status.write_text("itdog|3|ok|30\nv2fly|4|fail|10\n")
    rows = run_writer(hints, 10)
    if rows["refilter"] != ["ok", "4", "10", "catalog", "ok"] or rows["antifilter"] != ["fail", "0", "", "missing", "fail"]:
        fail(f"first run: {rows}")
    if (tmp / "cache/refilter.tsv").read_text().splitlines() != [
            "4pda.ru|refilter|refilter-community", "adguard.com|refilter|refilter-community",
            "autodesk.com|refilter|refilter-community", "www.chatgpt.com|refilter|refilter-community"]:
        fail(f"catalog rows: {(tmp / 'cache/refilter.tsv').read_text()}")
    rows = run_writer(hints, 11)
    if rows["refilter"] != ["ok", "4", "11", "catalog", "unchanged"]:
        fail(f"successful unchanged download: {rows}")
    # A failed download keeps its previous successful timestamp even when catalog construction fails.
    (served / "community.lst").unlink()
    rows = run_writer(hints, 12, catalog_ready=0)
    if rows["refilter"] != ["fail", "4", "11", "retained", "fail"]:
        fail(f"source down without catalog publication: {rows}")
    rows = run_writer(hints, 13)
    if rows["refilter"] != ["fail", "4", "11", "catalog", "fail"] or len((tmp / "cache/refilter.tsv").read_text().splitlines()) != 4:
        fail(f"previous copy published: {rows}")

    policy = "\n".join([
        f'WORK="{tmp}/pwork"; OFFICIAL_SRC="{tmp}/official"; SOURCES_STATUS="{status}"; mkdir -p "$WORK"',
        'rm -f "$WORK/source-results.tsv"',
        'download() { f="' + str(served) + '/$(basename "$1")"; [ -s "$f" ] && cp "$f" "$2"; }',
        func(POLICY, "source_dir_unchanged"), func(POLICY, "replace_source_dir"),
        func(POLICY, "normalize_ipv4"), func(POLICY, "update_official_catalog"), func(POLICY, "source_status"),
        'if update_official_catalog; then source_status official ok "$OFFICIAL_SRC"; else source_status official fail "$OFFICIAL_SRC"; fi',
    ])
    (served / "cidr.txt").write_text("91.108.56.0/22\n91.108.4.0/22\n149.154.160.0/20\n2001:b28:f23d::/48\n")
    rows = run_writer(policy, 20)
    tg = (tmp / "official/telegram.cidr").read_text().split()
    if rows["official"] != ["ok", "3", "20", "catalog", "ok"] or "149.154.160.0/20" not in tg or any(":" in x for x in tg):
        fail(f"official subnets: {rows} {tg}")
    if rows["refilter"] != ["fail", "4", "11", "catalog", "fail"]:
        fail("one script must not wipe the other's status")
    rows = run_writer(policy, 21)
    if rows["official"] != ["ok", "3", "21", "catalog", "unchanged"]:
        fail(f"identical subnets: {rows}")
    (served / "cidr.txt").write_text("91.108.56.0/22\n91.108.4.0/22\n149.154.160.0/21\n")
    rows = run_writer(policy, 22)
    if rows["official"] != ["ok", "3", "22", "catalog", "ok"]:
        fail(f"changed subnets with the same count: {rows}")
    (served / "cidr.txt").write_text("<html>maintenance</html>\n")
    rows = run_writer(policy, 23)
    if rows["official"] != ["fail", "3", "22", "catalog", "fail"]:
        fail(f"bad answer: {rows}")
    if run_writer(policy, 17) != rows:
        fail("an older publication overwrote a newer attempt")

    parser = re.search(r'--argjson route_sources.*?\$JQ" -Rn \'(.*?)\' 2>', API, re.S)
    parsed = subprocess.run(["jq", "-Rn", parser.group(1)], input=status.read_text(), text=True, capture_output=True, check=True)
    values = {row["id"]: row for row in json.loads(parsed.stdout)}
    if (values["itdog"]["last_success"], values["itdog"]["copy"]) != (3, None):
        fail(f"legacy success: {values['itdog']}")
    if (values["v2fly"]["last_success"], values["v2fly"]["copy"]) != (None, None):
        fail(f"legacy failure: {values['v2fly']}")
    if (values["official"]["last_success"], values["official"]["copy"], values["official"]["status"]) != (22, "catalog", "fail"):
        fail(f"new failure: {values['official']}")

print("ROUTE_SOURCES=PASS")
