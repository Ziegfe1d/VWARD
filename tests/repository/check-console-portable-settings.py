#!/usr/bin/env python3
"""Detached-list import preview through actual CGI + settings helper; no writes."""
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
API = ROOT / "web/cgi-bin/api.cgi"
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"


def wire(value):
    return json.dumps(value, ensure_ascii=True, separators=(",", ":"))


FILE = {"format": "vward-portable-domain-list", "version": 1,
        "list": {"name": "example", "include": ["new.example", "already.example"],
                 "exclude": ["exclude.example"]}}
REQ = {"target": "manual", "source": wire(FILE)}
RUNNING = ('system\n!\ninterface FixtureWan\n!\n'
           'object-group fqdn manual\n description "unexported fixture note"\n include already.example\n!\n'
           'object-group fqdn other\n include unrelated.example\n!\n'
           'dns-proxy\n route object-group other FixtureWan\n!\n')
with tempfile.TemporaryDirectory(prefix="vward-portable-plan-") as directory:
    d = Path(directory)
    etc = d / "etc"
    (etc / "route-engine").mkdir(parents=True)
    (etc / "services").mkdir()
    (d / "tmp").mkdir()
    managed = etc / "route-engine/domain-lists.conf"
    state = etc / "services/enabled.tsv"
    cfg = d / "running.cfg"
    cfg.write_text(RUNNING)
    managed.write_text("managed.manual=1\n")
    state.write_text("")
    profile = d / "profile.sh"
    profile.write_text('vward_profile_load() { VWARD_POLICY_GROUP=internal; VWARD_WAN_INTERFACE=FixtureWan; }\n')
    ndmc = d / "ndmc"
    ndmc.write_text('''#!/bin/sh
printf '%s\n' "$*" >> "$FIXTURE_ROOT/native.calls"
[ "$#" -eq 2 ] && [ "$1" = -c ] && [ "$2" = "show running-config" ] || exit 99
cat "$FIXTURE_ROOT/running.cfg"
''')
    ndmc.chmod(0o700)
    env = os.environ | {
        "JQ": shutil.which("jq"), "HTTP_X_VWARD_REQUEST": "console",
        "HTTP_HOST": "vward.test.lan", "VWARD_CONSOLE_ETC": str(etc),
        "VWARD_PROFILE_LIB": str(profile), "VWARD_NDMC": str(ndmc),
        "VWARD_CONSOLE_CONFIG_BIN": str(HELPER), "VWARD_CONSOLE_AUDIT_LOG": str(d / "audit"),
        "VWARD_CONSOLE_BACKUP_DIR": str(d / "backup"), "VWARD_ROOT_PREFIX": str(d),
        "VWARD_CONSOLE_CACHE_DIR": str(d / "cache"), "VWARD_CONSOLE_AUTH_CONF": str(d / "auth.conf"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_ROUTE_CHANGE_LOCK": str(d / "route-change"), "VWARD_CONSOLE_EDIT_LOCK": str(d / "edit"),
        "VWARD_CONSOLE_SETTINGS_LOCK": str(d / "settings"),
        "VWARD_DOMAIN_LISTS_CONF": str(managed), "FIXTURE_ROOT": str(d), "VWARD_POLICY_STATE": str(d/"policy"),
    }

    def invoke(value=REQ, method="POST", content_type="application/json", userenv=None, raw=None, query="action=portable-import"):
        body = wire(value) if raw is None else raw
        result = subprocess.run(["sh", str(API)], input=body.encode(), capture_output=True, timeout=20,
                                env=env | {"QUERY_STRING": query, "REQUEST_METHOD": method,
                                           "CONTENT_TYPE": content_type, "CONTENT_LENGTH": str(len(body.encode()))}
                                | (userenv or {}))
        assert result.returncode == 0, result.stderr.decode()
        response = result.stdout.decode()
        assert "unexported fixture note" not in response and "unrelated.example" not in response
        return json.loads(response.split("\n\n", 1)[-1])

    # Allowlisted local settings, actual helper and actual CGI. Never native calls.
    f=etc/'route-engine/categories.tsv';f.write_text('# private comment; keep\nsteam|Steam|AUTO|catalog|1\nadult|Adult|AUTO|catalog|1\n')
    m=etc/'route-engine/adaptive-per-domain.on'
    def doc(section,value):return {"format":"vward-portable-settings","version":1,"section":section,"value":value}
    def req(section,value,confirm=''):return {"confirm":confirm,"source":wire(doc(section,value)),"target":"settings:"+section}
    a=invoke(req('categories',[{'id':'steam','enabled':False}]))
    print('preview',a)
    assert a['ok'] and a['result']=='preview' and a['after']==[{'id':'adult','enabled':True},{'id':'steam','enabled':False}],a
    assert f.read_text().endswith('steam|Steam|AUTO|catalog|1\nadult|Adult|AUTO|catalog|1\n')
    saved=f.read_text();f.write_text(saved+'# new local change\n');assert not invoke(req('categories',[{'id':'steam','enabled':False}],a['token']))['ok']
    a=invoke(req('categories',[{'id':'steam','enabled':False}]))
    assert invoke(req('categories',[{'id':'steam','enabled':False}],a['token']))=={'ok':True,'result':'changed'}
    assert 'steam|Steam|AUTO|catalog|0' in f.read_text() and '# new local change' in f.read_text()
    assert not invoke(req('categories',[{'id':'unknown','enabled':False}]))['ok']
    assert not invoke(req('categories',[{'id':'steam','enabled':False,'secret':'secret-value'}]))['ok']
    a=invoke(req('auto-mode',True));assert a['ok'] and not m.exists(),a
    assert invoke(req('auto-mode',True,a['token']))=={'ok':True,'result':'changed'} and m.exists()
    a=invoke(req('auto-mode',False));assert a['ok'] and m.exists(),a
    assert invoke(req('auto-mode',False,a['token']))=={'ok':True,'result':'changed'} and not m.exists()
    x=invoke({},method='GET',query='action=portable-settings&section=categories');assert x['ok'] and 'private comment' not in wire(x),x
    assert not invoke(req('auto-mode',True),userenv={'HTTP_ORIGIN':'http://foreign.test'})['ok']
    force=etc/'route-engine/force-vpn.conf';force.write_text('# private marker\nkept.example # note')
    a=invoke(req('force-vpn',['new.example']));assert a['ok'] and a['after']==['kept.example','new.example'],a
    assert invoke(req('force-vpn',['new.example'],a['token']))=={'ok':True,'result':'changed'}
    assert force.read_text()=='# private marker\nkept.example # note\nnew.example\n',force.read_text()
    assert not invoke(req('force-vpn',['127.0.0.1']))['ok']
    a=invoke(req('force-vpn',[]));assert a['ok'] and a['before']==a['after'],a
    assert invoke(req('force-vpn',[],a['token']))=={'ok':True,'result':'unchanged'}
    x=invoke({},method='GET',query='action=portable-settings&section=force-vpn');assert x['ok'] and 'private marker' not in wire(x),x
    (d/'policy').mkdir();idx=d/'policy/catalog.index';idx.write_text('foo|1|src\nbar|2|src\n');(etc/'policy-sync').mkdir();ex=etc/'policy-sync/excluded.categories';ex.write_text('bar\n')
    a=invoke(req('ip-exclusions',['foo']));assert a['ok'] and a['after']==['bar','foo'],a
    idx.write_text(idx.read_text()+'third|1|src\n');assert not invoke(req('ip-exclusions',['foo'],a['token']))['ok']
    a=invoke(req('ip-exclusions',['foo']));assert invoke(req('ip-exclusions',['foo'],a['token']))=={'ok':True,'result':'changed'}
    assert ex.read_text()=='bar\nfoo\n';assert not invoke(req('ip-exclusions',['unknown']))['ok']
    x=invoke({},method='GET',query='action=portable-settings&section=ip-exclusions');assert x['ok'] and x['document']['value']==['bar','foo'],x
    assert not (d/'native.calls').exists()
    print('PORTABLE_SETTINGS_CGI=PASS')
