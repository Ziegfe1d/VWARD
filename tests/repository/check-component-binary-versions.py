#!/usr/bin/env python3
"""Independent component versions: installed facts, not runtime status or platform version."""
import json
import os
import subprocess
import tempfile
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

    # Execute the real CGI resource without contacting Keenetic.
    core, dns = Path(td)/"core", Path(td)/"dns"
    core.write_text("#!/bin/sh\nprintf 'vward-core 1.2.3\\n'\n")
    dns.write_text("#!/bin/sh\nprintf 'vward-dns 2.3.4\\n'\n")
    core.chmod(0o700)
    dns.chmod(0o700)
    e = env | {"VWARD_CORE_BIN": str(core), "VWARD_DNS_BIN": str(dns),
               "VWARD_PROFILE_LIB": str(Path(td)/"missing-profile"),
               "VWARD_CONSOLE_AUTH_CONF": str(Path(td)/"missing-auth"),
               "REQUEST_METHOD": "GET", "QUERY_STRING": "action=component-versions",
               "HTTP_HOST": "localhost", "JQ": "jq"}
    r = subprocess.run(["sh", str(ROOT/"web/cgi-bin/api.cgi")],
                       text=True, capture_output=True, check=True, timeout=6, env=e)
    result = json.loads(r.stdout.split("\n\n", 1)[1])
    assert result == {"ok": True, "installed_versions": {"routing-core": "1.2.3", "vward-dns": "2.3.4"}}, result

    # Status does not execute either version probe: keep the test tied to the
    # actual action guard and make arbitrary metadata keys unavailable to POST.
    endpoint = api.index('if [ "$ACTION" = component-versions ]; then')
    assert api.count('$(part_binary_version') == 2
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
print("COMPONENT_BINARY_VERSIONS=PASS")
