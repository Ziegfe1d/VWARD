#!/usr/bin/env python3
"""Portable list export/import preview: projection, format, bounds and integration."""
import subprocess
from pathlib import Path

src = (Path(__file__).resolve().parents[2] / "web/assets/vward-console.js").read_text()
start = src.index("// Portable settings v1 preview:")
end = src.index("function portableBackups()", start)
assert "portableBackups() + resultBox('backup')" in src
assert "apiGet('portable-list', { name })" in src and "apiGet('portable-list')" in src
assert 'disabled>Применить' in src and 'file.size > PORTABLE_LIMIT' in src
script = src[start:end] + """
const assert = require('node:assert/strict');
const valid = {format:PORTABLE_KIND,version:1,list:{name:'domain-list2',include:['example.com'],exclude:['mail.example.com']}};
const wire = portableFromRouter('domain-list2', {...valid.list, ok:true, description:'private', token:'secret',
  route:'OpkgTun0', addresses:['192.0.2.3']});
assert.deepEqual(portableParse(wire),valid);
for (const secret of ['private','secret','OpkgTun0','192.0.2.3']) assert(!wire.includes(secret));
const invalid = [
  {...valid, version:2}, {...valid, token:'secret'}, {...valid,list:{...valid.list,route:'VPN'}},
  {...valid,list:{...valid.list,name:'AdaptiveAuto'}}, {...valid,list:{...valid.list,name:'../config'}},
  {...valid,list:{...valid.list,include:['https://example.com/']}},
  {...valid,list:{...valid.list,include:['192.0.2.3']}},
  {...valid,list:{...valid.list,include:['a.example','a.example']}},
  {...valid,list:{...valid.list,include:Array.from({length:1001},(_,i)=>'n'+i+'.example')}},
];
for (const bad of invalid) assert.throws(()=>portableParse(JSON.stringify(bad)));
const duplicate = '{"token":null,"token":"secret",' + JSON.stringify(valid).slice(1);
assert.throws(()=>portableParse(duplicate));
assert.throws(()=>portableParse('{"version":2,'+JSON.stringify(valid).slice(1)));
assert.throws(()=>portableParse(' '.repeat(PORTABLE_LIMIT+1)));
assert.throws(()=>portableFromRouter('another',{...valid.list,ok:true}));
assert.throws(()=>portableFromRouter('domain-list2',{...valid.list,ok:false}));
assert.throws(()=>portableFromRouter('domain-list2',{...valid.list,ok:true,include:null}));
assert.deepEqual(portableParse(portableFromRouter('domain-list2',{...valid.list,ok:true,include:['new.example'],exclude:['new-exclude.example']})).list, {...valid.list,include:['new.example'],exclude:['new-exclude.example']});
assert.match(portableExportReason('portable_provenance_unavailable', false), /происхождение/);
assert.match(portableExportReason('router_config_unavailable', false), /свежий/);
assert.match(portableExportReason('portable_list_not_manual', true), /обнови список/);
console.log('CONSOLE_PORTABLE_LIST=PASS');
"""
subprocess.run(["node", "-e", script], check=True)

# Exercise the exact CGI handler, including real shell/awk/jq parsing.
import json
import os
import tempfile

cgi = (Path(__file__).resolve().parents[2] / "web/cgi-bin/api.cgi").read_text()
assert "|list-data|portable-list|services-data|" in cgi
handler = cgi[cgi.index("# Explicit adoption is required"):cgi.index("# list-addrs NAME:")]
prefix = """
ACTION=portable-list
PROFILE_READY=true
VWARD_POLICY_GROUP=mine
CONFIG_ETC=$FIXTURE_DIR
header_json() { :; }
qget() { [ "$1" != name ] || printf '%s' "$FIXTURE_NAME"; }
"""
with tempfile.TemporaryDirectory() as d:
    root = Path(d)
    (root / "services").mkdir()
    (root / "route-engine").mkdir()
    managed = root / "route-engine/domain-lists.conf"
    managed.write_text("managed.manual=1\nmanaged.mine=1\nmanaged.service=1\n"
                       "managed.AdaptiveAuto=1\nwatch.watch-only=1\n"
                       "managed.revoked=1\nmanaged.revoked=0\n")
    enabled = root / "services/enabled.tsv"
    enabled.write_text("video\tservice\tOpkgTun0\n")
    groups = root / "groups"
    def snapshot(include, exclude):
        groups.write_text("system\n!\n" +
            "".join(f'object-group fqdn {g}\n description "Private metadata"\n'
                    f' include {include}\n exclude {exclude}\n!\n'
                    for g in ("manual", "mine", "service", "AdaptiveAuto", "watch-only", "revoked", "unknown")))
    snapshot("old.example", "old-exclude.example")
    readback = root / "ndmc"
    readback.write_text('#!/bin/sh\n[ "$1" = -c ] && [ "$2" = "show running-config" ] || exit 1\ncat "$FIXTURE_DIR/groups"\n')
    readback.chmod(0o755)
    env = dict(os.environ, REQUEST_METHOD="GET", FIXTURE_DIR=d, VWARD_NDMC=str(readback), JQ="jq",
               VWARD_DOMAIN_LISTS_CONF=str(managed), VWARD_CONSOLE_BACKUP_DIR=d)
    def get(name="", method="GET"):
        return json.loads(subprocess.run(["sh", "-c", prefix + handler], text=True, capture_output=True,
                          check=True, env=dict(env, FIXTURE_NAME=name, REQUEST_METHOD=method)).stdout)
    assert get() == {"ok": True, "names": ["manual"]}
    for group in ("mine", "service", "AdaptiveAuto", "watch-only", "revoked", "unknown"):
        assert not get(group)["ok"], group
    assert not get("manual", "POST")["ok"]
    first = get("manual")
    snapshot("new.example", "old-exclude.example")
    assert get("manual") == dict(first, include=["new.example"])
    snapshot("new.example", "new-exclude.example")
    assert get("manual") == {"ok": True, "name": "manual", "include": ["new.example"], "exclude": ["new-exclude.example"]}
    enabled.write_text("video\tservice\tOpkgTun0\nother\tmanual\tOpkgTun0\n")
    assert get() == {"ok": True, "names": []} and not get("manual")["ok"]
    enabled.write_text("")
    rci = root / "rci.json"
    rci.write_text(json.dumps({"message": groups.read_text().splitlines()}))
    rci_prefix = prefix + """
vward_rci_get() {
    [ "$1" = show/running-config ] && [ "$2" = 12 ] || return 1
    [ "$FIXTURE_RCI_OK" = 1 ] || return 1
    cat "$FIXTURE_DIR/rci.json"
}
"""
    def get_rci(ok):
        return json.loads(subprocess.run(["sh", "-c", rci_prefix + handler], text=True, capture_output=True,
                          check=True, env=dict(env, VWARD_NDMC="", FIXTURE_NAME="manual", FIXTURE_RCI_OK=str(ok))).stdout)
    assert get_rci(1) == get("manual")
    assert get_rci(0) == {"ok": False, "error": "router_config_unavailable"}
    snapshot("new.example extra-token", "new-exclude.example")
    assert get("manual") == {"ok": False, "error": "portable_rule_unsupported"}
    snapshot("new.example", "new-exclude.example")
    baseline_claims = managed.read_text()
    enabled.write_text("video\tservice\tOpkgTun0\n")
    for conflict in ("managed.revoked=0\nmanaged.revoked=1\n",
                     "managed.revoked=1\nmanaged.revoked=0\n",
                     "managed.revoked=1\nmanaged.revoked=1\n",
                     "managed.revoked=1=unexpected\n"):
        managed.write_text(baseline_claims.split("managed.revoked=", 1)[0] + conflict)
        assert get("revoked") == {"ok": False, "error": "portable_list_not_manual"}, conflict
        assert get() == {"ok": True, "names": ["manual"]}, conflict
        assert get("manual")["ok"], conflict
    groups.write_text("object-group fqdn manual\n include truncated.example\n")
    assert not get("manual")["ok"]
print("CONSOLE_PORTABLE_CGI=PASS")
