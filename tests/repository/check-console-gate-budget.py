#!/usr/bin/env python3
"""Exact CGI GET gate must not wait for topology; other auth checks stay protected."""
import json, os, shutil, subprocess, tempfile, time, shlex
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
API=Path(os.environ.get('VWARD_TEST_API', ROOT/'web/cgi-bin/api.cgi'))
with tempfile.TemporaryDirectory(prefix='vward-gate-') as td:
    tmp=Path(td); (tmp/'root/tmp').mkdir(parents=True)
    auth=tmp/'auth.conf'; marker=tmp/'calls'
    profile=tmp/'profile.sh'; profile.write_text('vward_profile_load(){ printf x >>"$GATE_MARK"; sleep 1; return 75; }\n')
    env=os.environ|{'JQ':shutil.which('jq'),'CURL':'/bin/false','VWARD_PROFILE_LIB':str(profile),
      'VWARD_CONSOLE_AUTH_CONF':str(auth),'VWARD_CONSOLE_CACHE_DIR':str(tmp/'cache'),
      'VWARD_CONSOLE_SESSIONS':str(tmp/'sessions'),'VWARD_CONSOLE_DEVICES_CACHE':str(tmp/'devices'),
      'VWARD_ROOT_PREFIX':str(tmp/'root'),'GATE_MARK':str(marker),
      'QUERY_STRING':'action=auth&view=gate','REQUEST_METHOD':'GET','HTTP_HOST':'192.168.1.1:8088','REMOTE_ADDR':'192.168.1.2'}
    def run(text=False,**extra):
        marker.unlink(missing_ok=True)
        t=time.monotonic()
        p=subprocess.run(shlex.split(os.environ.get('VWARD_TEST_SHELL','sh'))+[str(API)],env=env|extra,capture_output=True,text=True,timeout=8)
        assert p.returncode==0,p.stderr
        h,_,b=p.stdout.partition('\n\n')
        return h,(b if text else json.loads(b)),time.monotonic()-t
    h,b,t=run()
    assert b['ok'] and not b['enabled'] and b['device']['state']=='unknown',b
    assert not marker.exists() and t<3, f'gate topology read: {t:.2f}s'
    # Local version metadata and detached receipts need neither topology nor network.
    for action in ['component-versions','control-data']:
        h,b,t=run(QUERY_STRING='action='+action,VWARD_CORE_BIN='/nonexistent',VWARD_DNS_BIN='/nonexistent',
            VWARD_XRAY_BIN='/nonexistent',VWARD_AWG_ENGINE_BIN='/nonexistent',VWARD_CONSOLE_CONTROL_RUN=str(tmp/'control'))
        assert b['ok'],b
        assert not marker.exists() and t<3, f'{action} topology read: {t:.2f}s'
    h,b,t=run(text=True,QUERY_STRING='action=log&name=wan&timeline=1&hours=1')
    assert '@@VWARD-LOG wan' in b and 'Журнал недоступен' in b,b
    assert not marker.exists() and t<3, f'local journal topology read: {t:.2f}s'
    auth.write_text('AUTH_ENABLED=1\nDEVICES_ONLY=1\n')
    (tmp/'devices').write_text(str(int(time.time()))+'\n192.168.1.3\n')
    h,b,t=run(); assert b['ok'] and b['enabled'] and not b['logged_in'] and b['device']['state']=='unregistered',b
    assert not marker.exists()
    h,b,t=run(HTTP_HOST='evil.example.org'); assert '403' in h and b['error']=='host_not_allowed'
    assert not marker.exists()
    h,b,t=run(QUERY_STRING='action=component-versions'); assert '403' in h and b['error']=='device_not_registered',b
    h,b,t=run(QUERY_STRING='action=auth'); assert marker.exists(), 'full auth must retain profile'
    h,b,t=run(REQUEST_METHOD='POST',CONTENT_TYPE='application/x-www-form-urlencoded'); assert '403' in h and b['error']=='request_guard_failed'
    assert marker.exists(), 'POST gate must not bypass original profile/guards'
    print('GATE_BUDGET_AND_GUARDS PASS')
