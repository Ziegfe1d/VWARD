#!/usr/bin/env python3
"""Preference is for new bindings; neither store changes on preference/repeat."""
import ast
import json
import shutil
import subprocess
import tempfile
from pathlib import Path
import service_fixture as fixture
from agh_fixture import install
from doh_fixture import responder

tree = ast.parse(Path(__file__).with_name('check-ai-catalog-cycle.py').read_text())
DNS = next(ast.literal_eval(n.value) for n in tree.body if isinstance(n, ast.Assign) and n.targets[0].id == 'DNS')

for first, second in (('agh','keenetic'),('keenetic','agh')):
    with tempfile.TemporaryDirectory() as td:
        s = fixture.Services(Path(td)); responder(Path(td),s.env); yaml = install(Path(td),s.env)
        ndmc = Path(s.env['VWARD_NDMC'])
        ndmc.write_text(ndmc.read_text().replace('if w[:1] == ["dns-proxy"]:',DNS+'\nif w[:1] == ["dns-proxy"]:'))
        conf = s.etc/'smartdns.conf'
        conf.write_text('SMARTDNS_URL=https://dns.example.test/dns-query/synthetic\nSMARTDNS_STORE='+first+'\n')
        assert s.run('smartdns-domain','add','claude.ai').returncode == 0
        before_cfg, before_agh = s.cfg.read_bytes(),yaml.read_bytes()
        s_cache = s.tmp / 'console-cache'
        s_cache.mkdir()
        (s_cache / 'running').write_text('warm fixture\n')
        changed = s.run('smartdns-store',second, VWARD_CONSOLE_CACHE_DIR=str(s_cache))
        assert changed.returncode == 0 and changed.stdout.splitlines()[-2:] == ['store='+second, 'result=changed'], changed.stdout
        assert (s_cache / 'running').read_text() == 'warm fixture\n'
        same = s.run('smartdns-store',second)
        assert same.stdout.splitlines()[-2:] == ['store='+second, 'result=unchanged'], same.stdout
        assert s.cfg.read_bytes() == before_cfg and yaml.read_bytes() == before_agh
        r = s.run('smartdns-domain','add','claude.ai')
        assert r.returncode == 0 and 'result=unchanged' in r.stdout, r.stdout+r.stderr
        assert s.cfg.read_bytes() == before_cfg and yaml.read_bytes() == before_agh

with tempfile.TemporaryDirectory() as td:
    s = fixture.Services(Path(td)); before = s.cfg.read_bytes()
    assert s.run('smartdns-store','agh').returncode == 0
    conf = s.etc/'smartdns.conf'; previous = conf.read_bytes()
    assert 'error=smartdns_not_configured' in s.run('smartdns-domain','add','claude.ai').stdout
    assert s.cfg.read_bytes() == before and conf.read_bytes() == previous
    original=fixture.HELPER; fault=s.tmp/'fault-helper.sh'
    fault.write_text(original.read_text().replace('ETC=', 'mv(){ case "$*" in *smartdns.conf*) return 1;; esac; command mv "$@"; }\nETC=',1))
    try:
        fixture.HELPER=fault
        r=s.run('smartdns-store','keenetic')
        assert r.returncode != 0 and 'error=write_failed' in r.stdout, r.stdout
    finally:
        fixture.HELPER=original
    assert s.cfg.read_bytes() == before and conf.read_bytes() == previous

with tempfile.TemporaryDirectory() as td:
    s = fixture.Services(Path(td))
    cache = s.tmp / 'console-cache'
    cache.mkdir()
    (cache / 'running').write_text('warm fixture\n')
    conf = s.etc / 'smartdns.conf'
    conf.write_text('SMARTDNS_URL=https://dns.example.test/dns-query/synthetic\nSMARTDNS_STORE=agh\n')
    wrapper = s.tmp / 'config-helper'
    wrapper.write_text(f'#!/bin/sh\nexec sh "{fixture.HELPER}" "$@"\n')
    wrapper.chmod(0o755)
    auth = s.tmp / 'auth.conf'
    env = s.env | {'VWARD_CONSOLE_CONFIG_BIN': str(wrapper), 'VWARD_CONSOLE_CACHE_DIR': str(cache),
                   'VWARD_CONSOLE_AUTH_CONF': str(auth), 'JQ': shutil.which('jq'),
                   'QUERY_STRING': 'action=smartdns-server', 'CONTENT_TYPE': 'application/x-www-form-urlencoded'}

    def api_request(method, body='', guard='console'):
        run = subprocess.run(['sh', str(fixture.ROOT / 'web/cgi-bin/api.cgi')], text=True, input=body,
                             env=env | {'REQUEST_METHOD': method, 'HTTP_X_VWARD_REQUEST': guard,
                                        'CONTENT_LENGTH': str(len(body))}, capture_output=True, timeout=30, check=True)
        assert 'synthetic' not in run.stdout
        return json.loads(run.stdout.split('\n\n', 1)[1])

    assert api_request('GET') == {'ok': True, 'store': 'agh', 'enabled': True, 'has_server': True, 'writable': True}
    assert api_request('POST', 'op=store&store=keenetic', '')['error'] == 'request_guard_failed'
    assert api_request('POST', 'op=store&store=keenetic') == {'ok': True, 'store': 'keenetic', 'result': 'changed'}
    assert api_request('GET')['store'] == 'keenetic'
    assert (cache / 'running').read_text() == 'warm fixture\n'
    wrapper.write_text("#!/bin/sh\necho result=changed\n")
    assert api_request('POST', 'op=store&store=auto')['error'] == 'verification_failed'
    auth.write_text('AUTH_ENABLED=1\n')
    assert api_request('GET')['error'] == 'auth_required'
print('SMARTDNS_STORAGE_CONTRACT=PASS both stores, no migration, unavailable preference, write failure')
