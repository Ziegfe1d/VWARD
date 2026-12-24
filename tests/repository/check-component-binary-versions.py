#!/usr/bin/env python3
"""Independent component versions: installed facts, not runtime status or platform version."""
import json
import os
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
api = (ROOT / "web/cgi-bin/api.cgi").read_text()
ui = (ROOT / "web/assets/vward-console.js").read_text()
reg = json.loads((ROOT / "config/settings/settings-registry.json").read_text())
parts = {p["id"]: p for p in reg["parts"]}
assert parts["vward-dns"]["group"] in reg["parts_groups"]
assert parts["vward-dns"]["group"] == parts["routing-core"]["group"]
assert "component-versions" in ui and "installed_versions:" in api
a = api.index("part_binary_version() (")
b = api.index("\npart_dns_binary()", a)
probe = api[a:b]

with tempfile.TemporaryDirectory() as td:
    exe = Path(td) / "probe"
    env = os.environ | {"TMPDIR": td}
    def check(code, name, want):
        exe.write_text("#!/bin/sh\n" + code + "\n")
        exe.chmod(0o700)
        r = subprocess.run(["sh", "-c", probe + '\npart_binary_version "$1" "$2"',
                            "test", str(exe), name], text=True, capture_output=True,
                           timeout=4, env=env)
        assert r.stdout.strip() == want, (r.returncode, r.stdout, r.stderr)
    check("echo 'vward-core 1.2.3'", "vward-core", "1.2.3")
    check("echo 'vward-core proto-5'", "vward-core", "proto-5")
    check("echo 'vward-dns 1.2.3-rc.2'", "vward-dns", "1.2.3-rc.2")
    check("echo 'vward-core 1.2.3'", "vward-dns", "")
    check("echo 'vward-dns proto-5'", "vward-dns", "")
    check("echo 'vward-dns 1.2.3'; echo 'noise'", "vward-dns", "")
    check("echo 'vward-dns 1.2.3'; exit 2", "vward-dns", "")
    check("exec sleep 30", "vward-dns", "")
    check("printf 'Xray 26.12.18 (Xray) Go\\nsecond line\\n'", "Xray", "26.12.18")
    check("printf 'not Xray 26.12.18\\nXray 26.12.18\\n'", "Xray", "")
    check("printf 'Xray 26.12.18\\n'; exit 2", "Xray", "")
    # A symlink or writable executable is not an installed version authority.
    marker=Path(td)/"called"
    untrusted=Path(td)/"untrusted"
    untrusted.write_text('#!/bin/sh\nprintf "vward-core 9.9.9\\n"\ntouch "'+str(marker)+'"\n')
    untrusted.chmod(0o777)
    alias=Path(td)/"alias"
    alias.symlink_to(untrusted)
    for path in (untrusted,alias):
        r=subprocess.run(["sh","-c",probe+'\npart_binary_version "$1" vward-core',"test",str(path)],
                         text=True,capture_output=True,timeout=4,env=env)
        assert not r.stdout and not marker.exists(), "version read executed an unverified binary"



    # Execute the real CGI resource without contacting Keenetic.
    core, dns, xray = Path(td)/"core", Path(td)/"dns", Path(td)/"xray"
    core.write_text("#!/bin/sh\nprintf 'vward-core 1.2.3\\n'\n")
    dns.write_text("#!/bin/sh\nprintf 'vward-dns 2.3.4\\n'\n")
    xray.write_text("#!/bin/sh\nprintf 'Xray 26.12.18 (Xray) Go\\nAdditional build line\\n'\n")
    xray.chmod(0o700)
    core.chmod(0o700)
    dns.chmod(0o700)
    e = env | {"VWARD_CORE_BIN": str(core), "VWARD_DNS_BIN": str(dns), "VWARD_XRAY_BIN": str(xray),
               "VWARD_PROFILE_LIB": str(Path(td)/"missing-profile"),
               "VWARD_CONSOLE_AUTH_CONF": str(Path(td)/"missing-auth"),
               "REQUEST_METHOD": "GET", "QUERY_STRING": "action=component-versions",
               "HTTP_HOST": "localhost", "JQ": "jq"}
    r = subprocess.run(["sh", str(ROOT/"web/cgi-bin/api.cgi")],
                       text=True, capture_output=True, check=True, timeout=6, env=e)
    result = json.loads(r.stdout.split("\n\n", 1)[1])
    assert result == {"ok": True, "installed_versions": {"routing-core": "1.2.3", "vward-dns": "2.3.4", "vless": "26.12.18"}, "dns_update_candidate": None, "xray_update_candidate": None, "core_update_candidate": None, "awg_update_candidate": None}, result

    init = Path(td)/"S91"
    init.write_text("#!/bin/sh\n[ \"$1\" = core-pinned-update ] || exit 64\n"
                    "printf '%s\\n' installed=1.2.3 candidate=1.3.0 arch=mipsle token=" + ("a"*64) + "\n")
    init.chmod(0o700)
    shown = subprocess.run(["sh", str(ROOT/"web/cgi-bin/api.cgi")],
                           text=True, capture_output=True, check=True, timeout=6,
                           env=e | {"VWARD_ROUTE_ENGINE_INIT": str(init)})
    result = json.loads(shown.stdout.split("\n\n", 1)[1])
    assert result["core_update_candidate"] == dict(installed="1.2.3", candidate="1.3.0", arch="mipsle", token="a"*64)
    assert 'form_only op id action confirm candidate' in api
    assert 'ARGS="core-update-pinned $STO"' in api

    log = Path(td)/"called"
    init.write_text("#!/bin/sh\n[ -n \"$2\" ] || exit 64\nprintf '%s\\n' \"$@\" > " + str(log) + "\n")
    ep = e | {"VWARD_ROUTE_ENGINE_INIT": str(init), "VWARD_CONSOLE_CONFIG_BIN": str(init),
              "VWARD_ADMISSION_LIB": str(ROOT/"components/runtime/lib/vward-runtime-admission.sh"),
              "VWARD_ROOT_PREFIX": td, "VWARD_CONSOLE_CONTROL_RUN": str(Path(td)/"lock"), "REQUEST_METHOD": "POST",
              "QUERY_STRING": "action=services", "HTTP_X_VWARD_REQUEST": "console",
              "VWARD_CONSOLE_CACHE_DIR": str(Path(td)/"cache"), "CONTENT_TYPE": "application/x-www-form-urlencoded"}
    def post(extra, part="routing-core"):
        body = "op=comp&id=" + part + "&action=update-pinned" + extra
        q = subprocess.run(["sh", str(ROOT/"web/cgi-bin/api.cgi")],
                           input=body, text=True, capture_output=True, check=True, timeout=6,
                           env=ep | {"CONTENT_LENGTH": str(len(body)),
                                     "VWARD_CONSOLE_CONTROL_RUN": str(Path(td)/("lock-" + part))})
        return json.loads(q.stdout.split("\n\n", 1)[1])
    assert post("")["error"] == "confirmation_required"
    assert post("&confirm=UPDATE_PINNED_CORE&candidate=bad")["error"] == "invalid_candidate"
    assert not log.exists()
    assert post("&confirm=UPDATE_PINNED_CORE&candidate=" + "a"*64)["started"]
    for _ in range(50):
        if log.exists(): break
        time.sleep(0.02)
    assert log.read_text().splitlines() == ["core-update-pinned", "a"*64]

    assert post("&confirm=UPDATE_PINNED_CORE&candidate=" + "a"*64, "awg")["error"] == "confirmation_required"
    assert post("&confirm=UPDATE_PINNED_AWG&candidate=" + "a"*64)["error"] == "confirmation_required"
    log.unlink()
    assert post("&confirm=UPDATE_PINNED_AWG&candidate=" + "b"*64, "awg")["started"]
    for _ in range(50):
        if log.exists(): break
        time.sleep(0.02)
    assert log.read_text().splitlines() == ["module-component", "awg", "update-pinned", "b"*64]


    # Old clients used to submit direct implicitly. Reject at the CGI boundary
    # without starting a detached job; the same guard also exists in the helper.
    log.unlink()
    for part in ("awg","vless"):
        body=f"op=comp&id={part}&action=disable&confirm=COMPONENT_OP&tunnel=direct"
        q=subprocess.run(["sh",str(ROOT/"web/cgi-bin/api.cgi")],
                         input=body,text=True,capture_output=True,check=True,timeout=6,
                         env=ep|{"CONTENT_LENGTH":str(len(body)),"VWARD_CONSOLE_CONTROL_RUN":str(Path(td)/("lock-direct-"+part))})
        assert json.loads(q.stdout.split("\n\n",1)[1]) == {"ok":False,"error":"default_tunnel_in_module"},q.stdout
        assert not log.exists(), "rejected request launched a helper"
    awg = Path(td)/"awg"
    awg.write_text("#!/bin/sh\n[ \"$*\" = pinned-update ] || exit 1\nprintf 'installed=1.2.0\\ncandidate=1.2.1\\nos=linux\\narch=mipsle\\ntoken=" + "a"*64 + "\\n'\n")
    awg.chmod(0o700)
    rr = subprocess.run(["sh", str(ROOT/"web/cgi-bin/api.cgi")],
                        text=True, capture_output=True, check=True, timeout=6, env=e | {"VWARD_AWG_ENGINE_BIN": str(awg)})
    assert json.loads(rr.stdout.split("\n\n", 1)[1])["awg_update_candidate"] == {
        "installed": "1.2.0", "candidate": "1.2.1", "os": "linux", "arch": "mipsle", "token": "a"*64}

    # Status does not execute either version probe: keep the test tied to the
    # actual action guard and make arbitrary metadata keys unavailable to POST.
    endpoint = api.index('if [ "$ACTION" = component-versions ]; then')
    assert api.count('$(part_binary_version') == 3
    assert api.index('$(part_binary_version') > endpoint

a = ui.index("function partRow(")
b = ui.index("\n// ---- VPN and updates", a)
make = """const S={componentVersions:{installed_versions:{'routing-core':'1.2.3','vward-dns':null,'update-engine':'1.2.3'}}};
const partPill=p=>['off', 'Stopped'], partPage=p=>null;
const kv=r=>JSON.stringify(r);
""" + ui[a:b] + """
const base={title:'Name',desc:'Help',installed:true};
for (const x of [{...base,id:'routing-core',installed_version:'1.2.3'},
                 {...base,id:'vward-dns',installed_version:null},
                 {...base,id:'routing-core',installed:false},
                 {...base,id:'update-engine',installed_version:'1.2.3'}]) console.log(partRow(x));
"""
r = subprocess.run(["node", "-e", make], capture_output=True, text=True, check=True)
rows = [json.loads(l)[0] for l in r.stdout.splitlines()]
assert "1.2.3" in rows[0][5] and rows[0][1] == "Stopped"
assert "не определена" in rows[1][5] and rows[1][1] == "Stopped"
assert rows[2][5] == rows[3][5] == "Help"
i = ui.index("function dnsUpdateCandidate(")
j = ui.index("\nfunction componentDependencyDetails", i)
script = """
const S = { componentVersions: { installed_versions: { 'vward-dns': '2.3.4', vless: '26.12.18' } },
  awg: { installed: true, version: '0.1.4' }, update: {available_version:'0.2.0'} };
""" + ui[i:j] + """
const r = ['vward-dns','vless','awg'].map(componentDependencyRows);
S.awg.installed = false;
console.log(JSON.stringify([r, componentDependencyRows('awg')]));
"""
r = subprocess.run(["node", "-e", script], capture_output=True, text=True, check=True)
rows, absent = json.loads(r.stdout)
known = [dict(x[:2] for x in group) for group in rows]
assert known[0]["Установленная версия"] == "2.3.4"
assert known[1]["Установленная версия"] == "26.12.18"
assert known[2]["Версия в локальной записи установки"] == "0.1.4"
assert dict(x[:2] for x in absent)["Версия в локальной записи установки"] == "Нет данных"
assert known[0]["В составе сборки"] == "dnsproxy, miekg/dns"
assert known[2]["В составе сборки"] == "amneziawg-go"
assert all(x["Последняя версия у автора"] == x["Проверенный пакет VWARD"] == "Нет данных" for x in known)
j = ui.index("\nfunction componentDependencyRows(", i)
candidate_test = """const S = { componentVersions: { installed_versions: { 'vward-dns': '0.9.9' } }};
const manifest_hash = 'a'.repeat(64);
""" + ui[i:j] + """
if (dnsUpdateCandidate() !== null) throw Error('unverified update shown');
S.componentVersions.installed_versions['routing-core'] = '0.0.9';
S.componentVersions.core_update_candidate = { installed: '0.0.9', candidate: '0.1.0', token: manifest_hash, arch: 'mipsle' };
if (!coreUpdateCandidate()) throw Error('eligible pinned core hidden');
S.componentVersions.core_update_candidate.installed = '0.0.8';
if (coreUpdateCandidate()) throw Error('stale installed version accepted');

S.componentVersions.dns_update_candidate = { version: '0.10.0', manifest_hash, release: '0.2.0' };
if (dnsUpdateCandidate().version !== '0.10.0') throw Error('new signed candidate omitted');
S.componentVersions.dns_update_candidate.version = '0.9.9';
if (dnsUpdateCandidate() !== null) throw Error('same version offered');
S.componentVersions.dns_update_candidate.version = '0.9.8';
if (dnsUpdateCandidate() !== null) throw Error('older version offered');
S.componentVersions.dns_update_candidate.version = '0.10.0';
S.componentVersions.dns_update_candidate.manifest_hash = 'bad';
if (dnsUpdateCandidate() !== null) throw Error('malformed token accepted');
"""
subprocess.run(["node", "-e", candidate_test], check=True)

# Card confirmation posts only the token that was displayed; a refreshed
# candidate and unsupported OS cannot cause a request from a stale dialog.
fn = ui[ui.index("function coreUpdateCandidate()"):ui.index("function componentDependencyRows(")]
start = ui.index("  'update-pinned-core':")
handler = ui[start:ui.index("  'update-retry':", start)]
subprocess.run(["node", "-e", fn + "\nconst actions = {\n" + handler + """};
const S = {componentVersions: {}}, token = 'a'.repeat(64), next = 'b'.repeat(64);
const facts = {os: 'linux', arch: 'mipsle', installed: '1.2.0', candidate: '1.2.1', token};
let posts = [];
const toast = () => {}, render = () => {}, load = () => Promise.resolve();
const runLong = (id, api, args) => { posts.push([id, api, args]); return Promise.resolve(); };
(async () => {
  S.componentVersions.awg_update_candidate = {...facts, os:'other'};
  await actions['update-pinned-awg']({name:token});
  S.componentVersions.awg_update_candidate = {...facts, token:next};
  await actions['update-pinned-awg']({name:token});
  if (posts.length) throw Error('unsupported OS or stale confirmation posted');
  S.componentVersions.awg_update_candidate = facts;
  await actions['update-pinned-awg']({name:token});
  const expectedAwg = ['comp-awg','services',{op:'comp', id:'awg', action:'update-pinned', confirm:'UPDATE_PINNED_AWG', candidate:token}];
  if (JSON.stringify(posts) !== JSON.stringify([expectedAwg])) throw Error('AWG confirmation not bound');
  S.componentVersions.installed_versions = {'routing-core':'0.0.9'};
  S.componentVersions.core_update_candidate = {installed:'0.0.9', candidate:'0.1.0', arch:'mipsle', token:next};
  await actions['update-pinned-core']({name:token});
  if (posts.length !== 1) throw Error('stale core confirmation posted');
  await actions['update-pinned-core']({name:next});
  const expectedCore = ['comp-routing-core','services',{op:'comp', id:'routing-core', action:'update-pinned', confirm:'UPDATE_PINNED_CORE', candidate:next}];
  if (JSON.stringify(posts) !== JSON.stringify([expectedAwg, expectedCore])) throw Error('core confirmation not bound');
})().catch(err => { console.error(err); process.exitCode = 1; });
"""], check=True)

print("COMPONENT_BINARY_VERSIONS=PASS")
