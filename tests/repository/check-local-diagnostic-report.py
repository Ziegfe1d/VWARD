#!/usr/bin/env python3
"""Exercise the local report through the CGI entry point and the panel wiring."""
import hashlib
import json
import os
from pathlib import Path
import shutil
import subprocess
import tempfile

root = Path(__file__).resolve().parents[2]
cgi = root / 'web/cgi-bin/api.cgi'
js = (root / 'web/assets/vward-console.js').read_text()
assert 'status|ping|' in cgi.read_text() and '|diagnostic-report|' in cgi.read_text()
assert "apiGet('diagnostic-report')" in js and 'Сохранить диагностику' in js
assert 'Отчёты не отправляются' not in js
assert 'aria-pressed="true" disabled>Выкл' in js

with tempfile.TemporaryDirectory() as td:
    d = Path(td)
    secret = 'fixture-password=do-not-export 198.51.100.35 02:00:5e:10:00:00'
    auth = d / 'auth'
    auth.write_text('AUTH_ENABLED=1\nDEVICES_ONLY=1\n')
    sessions = d / 'sessions'
    sessions.mkdir()
    token = 'a' * 64
    session = sessions / hashlib.sha256(token.encode()).hexdigest()
    session.write_text('expires=9999999999\nlogin=' + secret + '\n')
    trap = d / 'trap.sh'
    touched = d / 'touched'
    trap.write_text('#!/bin/sh\nprintf unexpected >> ' + str(touched) + '\nexit 94\n')
    trap.chmod(0o755)
    model = d / 'ke'
    model.write_text(json.dumps({'model':'Keenetic Viva (KN-1913)', 'title':'5.1.10', 'uuid':secret}))
    version = d / 'version'
    version.write_text('0.2.0-rc.2.fix.40\n' + secret + '\n')
    metrics = d / 'mem'
    metrics.write_text('MemTotal: 128000 kB\nMemAvailable: 48000 kB\n' + secret)
    uptime = d / 'uptime'
    uptime.write_text('146.25 8274.18\n')
    states = d / 'states'
    states.mkdir()
    (states / 'vward-wan-guard.cron.rc').write_text('2\n' + secret)
    (states / 'vward-tunnel-health-chain.cron.rc').write_text('0\n')
    (states / 'vward-route-reconciler-maint.cron.rc').write_text(secret)
    env = dict(os.environ, QUERY_STRING='action=diagnostic-report', REQUEST_METHOD='GET',
               HTTP_HOST='router.local', REMOTE_ADDR='192.0.2.2',
               JQ=shutil.which('jq') or '/usr/bin/jq', CURL=str(trap),
               VWARD_CONSOLE_AUTH_CONF=str(auth), VWARD_CONSOLE_SESSIONS=str(sessions),
               VWARD_CONSOLE_DEVICES_CACHE=str(d / 'device-cache'), VWARD_PROFILE_LIB=str(trap),
               VWARD_CONSOLE_VERSION_CACHE=str(model), VWARD_CONSOLE_CACHE_DIR=str(d / 'ndm-cache'),
               VWARD_LOCAL_REPORT_VERSION=str(version), VWARD_LOCAL_REPORT_UPTIME=str(uptime),
               VWARD_LOCAL_REPORT_MEMINFO=str(metrics), VWARD_LOCAL_REPORT_STATE=str(states))

    def request(**extra):
        r = subprocess.run(['/bin/sh', str(cgi)], env=dict(env, **extra), capture_output=True, check=True, timeout=5)
        header, body = r.stdout.decode().split('\n\n', 1)
        assert 'Cache-Control: no-store' in header
        assert 'do-not-export' not in body and '198.51.100.35' not in body
        assert not touched.exists() and not (d / 'ndm-cache').exists()
        return header, json.loads(body)

    assert request()[1]['error'] in ('auth_required', 'device_not_registered')
    cookie = 'vward_session=' + token
    h, data = request(HTTP_COOKIE=cookie)
    assert data == {'ok':True, 'report':{'schema':1, 'router':{'model':'Viva (KN-1913)', 'firmware':'5.1.10'},
             'vward_version':'0.2.0-rc.2.fix.40','metrics':{'uptime_seconds':146,'memory_total_kb':128000,'memory_available_kb':48000},
             'events':['WAN_GUARD_FAILED']}}
    assert request(HTTP_COOKIE=cookie, HTTP_HOST='cross-site.invalid')[1]['error'] == 'host_not_allowed'
    assert request(HTTP_COOKIE=cookie, REQUEST_METHOD='POST', HTTP_X_VWARD_REQUEST='console',
                   CONTENT_TYPE='application/x-www-form-urlencoded')[1]['error'] == 'method_not_allowed'
    assert request(HTTP_COOKIE=cookie, REQUEST_METHOD='HEAD')[1]['error'] == 'method_not_allowed'
    version.write_text('198.51.100.35\n')
    model.write_text(json.dumps({'model':secret,'title':'198.51.100.35'}))
    metrics.write_text('MemTotal: 999999999 kB\nMemAvailable: -9 kB\n')
    assert request(HTTP_COOKIE=cookie)[1]['report'] == {'schema':1, 'router':{'model':None,'firmware':None},'vward_version':None,
                'metrics':{'uptime_seconds':146,'memory_total_kb':None,'memory_available_kb':None},'events':['WAN_GUARD_FAILED']}
    # Exact ASCII allowlists reject newline and Unicode digits.
    model.write_text(json.dumps({'model':'Keenetic Viva (KN-1913)\n', 'device':'Netcraze KN-1913',
                                 'title':'５.1.10', 'release':'5.01.C.10.0-0'}))
    version.write_text('0.2.0-rc.2.fix.40.extra\n')
    assert request(HTTP_COOKIE=cookie)[1]['report']['router'] == {'model':'KN-1913','firmware':'5.01.C.10.0-0'}
    assert request(HTTP_COOKIE=cookie)[1]['report']['vward_version'] is None
    session.write_text('expires=1\nlogin=' + secret + '\n')
    assert request(HTTP_COOKIE=cookie)[1]['error'] in ('auth_required', 'device_not_registered')
    assert session.exists()  # GET does not expire/delete files, or refresh device registration.
print('LOCAL_DIAGNOSTIC_REPORT=PASS')
