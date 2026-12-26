#!/usr/bin/env python3
"""Real CGI and config helper with isolated state: no named-origin or foreign peer authority."""
import hashlib
import json
import os
import subprocess
import tempfile
import time
import urllib.parse
from pathlib import Path
root=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as d:
    p=Path(d)
    etc=p/'etc'; (etc/'console').mkdir(parents=True)
    (p/'root/tmp').mkdir(parents=True)
    ses=p/'sessions'; ses.mkdir(mode=0o700)
    auth=etc/'console/auth.conf'; auth.write_text('AUTH_ENABLED=1\n')
    token='a'*64
    (ses/hashlib.sha256(token.encode()).hexdigest()).write_text('login=admin\nexpires='+str(int(time.time())+600)+'\n')
    profile=p/'profile.sh'
    profile.write_text("""vward_profile_load() {
      VWARD_LAN_ADDRESS=192.168.10.1
      VWARD_LAN_SUBNET=192.168.10.0/24
      VWARD_WAN_INTERFACE=eth3
      export VWARD_LAN_ADDRESS VWARD_LAN_SUBNET VWARD_WAN_INTERFACE
    }
""")
    env=os.environ | {
        'VWARD_PROFILE_LIB':str(profile), 'VWARD_CONSOLE_AUTH_CONF':str(auth),
        'VWARD_CONSOLE_SESSIONS':str(ses),'VWARD_ROOT_PREFIX':str(p/'root'),
        'VWARD_CONSOLE_CONFIG_BIN':str(root/'components/console/scripts/vward-console-config.sh'),
        'VWARD_ADMISSION_LIB':str(root/'components/runtime/lib/vward-runtime-admission.sh'),
        'VWARD_CONSOLE_ETC':str(etc),'VWARD_CONSOLE_AUDIT_LOG':str(p/'audit'),
        'VWARD_CONSOLE_BACKUP_DIR':str(p/'backup'), 'JQ':'/usr/bin/jq', 'CURL':'/bin/false',
        'HTTP_HOST':'192.168.10.1:8088','REMOTE_ADDR':'192.168.10.8',
        'HTTP_COOKIE':'vward_session='+token,
        'HTTP_ORIGIN':'http://192.168.10.1:8088','HTTP_X_VWARD_REQUEST':'console',
        'QUERY_STRING':'action=auth','CONTENT_TYPE':'application/x-www-form-urlencoded'
    }
    def request(body=None,**extra):
        data=urllib.parse.urlencode(body or {})
        r=subprocess.run(['sh',str(root/'web/cgi-bin/api.cgi')],env=env | {
            'REQUEST_METHOD':'POST' if body is not None else 'GET','CONTENT_LENGTH':str(len(data))
        } | extra,input=data,text=True,capture_output=True,timeout=15)
        try:return json.loads(r.stdout.split('\n\n',1)[1])
        except Exception:raise AssertionError((r.stdout,r.stderr))
    def same(body,expected,**extra):
        before=auth.read_bytes()
        reply=request(body,**extra)
        assert reply.get('error')==expected,(reply,expected)
        assert auth.read_bytes()==before
    alias='vward.home.keenetic.pro'
    setname={'op':'keendns-set','name':alias,'epoch':'0','confirm':'CONSOLE_KEENDNS_SET'}
    same(setname,'auth_required',HTTP_COOKIE='')
    auth.write_text('AUTH_ENABLED=0\n')
    same(setname,'auth_required')
    auth.write_text('AUTH_ENABLED=1\n')
    same(setname,'local_access_settings_only',REMOTE_ADDR='198.51.100.8')
    same(setname,'host_not_allowed',HTTP_HOST='spoof.example')
    same(setname,'local_access_settings_only',HTTP_X_FORWARDED_PROTO='https')
    same(setname,'local_access_settings_only',HTTP_X_FORWARDED_HOST=alias)
    same(setname,'local_access_settings_only',HTTP_X_FORWARDED_FOR='192.168.10.8')
    same(setname,'local_access_settings_only',HTTP_FORWARDED='proto=https')

    same({'op':'keendns-set','name':alias},'confirmation_required')
    same(setname,'local_access_settings_only',REMOTE_ADDR='127.0.0.1')
    same(setname,'local_access_settings_only',REMOTE_ADDR='192.168.11.8')
    same(setname,'request_guard_failed',HTTP_ORIGIN='https://unrelated.example')
    same(setname,'request_guard_failed',HTTP_ORIGIN='')
    same(setname|{'name':'https://unrelated.example'},'invalid_domain')
    before=request()
    assert before['keendns_editable'] is True and before['keendns_host']=='',before
    assert request(setname).get('ok') is True
    assert 'KEENDNS_HOST='+alias in auth.read_text()
    assert 'KEENDNS_PROXY=\n' in auth.read_text() and 'KEENDNS_EPOCH=1' in auth.read_text(), auth.read_text()
    same(setname,'local_access_settings_only',HTTP_HOST=alias,HTTPS='on',REMOTE_ADDR='127.0.0.1',HTTP_ORIGIN='https://'+alias)
    named=request(HTTP_HOST=alias,HTTPS='on',HTTP_COOKIE='')
    assert not named.get('keendns_editable') and 'keendns_host' not in named
    assert request()['keendns_host']==alias
    before=auth.read_bytes()
    stale=subprocess.run(['sh',env['VWARD_CONSOLE_CONFIG_BIN'],'console-keendns','stale.home.keenetic.pro','tls'],env=env|{'VWARD_KEENDNS_EXPECT_EPOCH':'0'},capture_output=True,text=True)
    assert 'error=keendns_conflict' in stale.stdout,stale.stdout
    assert auth.read_bytes()==before

    assert request(HTTP_HOST=alias,HTTP_COOKIE='',REMOTE_ADDR='198.51.100.8').get('error')=='https_required'
    assert request(HTTP_HOST=alias,HTTP_COOKIE='',REMOTE_ADDR='198.51.100.8',HTTP_X_FORWARDED_PROTO='https').get('error')=='https_required'
    assert request(HTTP_HOST=alias,HTTP_COOKIE='',HTTPS='on').get('enabled') is True
    assert request(HTTP_HOST=alias,HTTP_COOKIE='',HTTPS='on').get('logged_in') is False
    assert request(HTTP_HOST=alias,HTTPS='on',REMOTE_ADDR='192.168.10.8').get('logged_in') is False
    assert not (etc/'device.conf').exists()
    assert not (etc/'route-engine').exists()

    same(setname|{'name':'new.home.keenetic.pro'},'keendns_conflict')
    assert request(setname|{'name':'new.home.keenetic.pro','epoch':'1'}).get('ok') is True
    assert 'KEENDNS_EPOCH=2' in auth.read_text()
    remove={'op':'keendns-off','epoch':'2','confirm':'CONSOLE_KEENDNS_OFF'}
    same(remove,'auth_required',HTTP_COOKIE='')
    same({'op':'keendns-off'},'confirmation_required')
    assert request(remove).get('ok') is True
    assert 'KEENDNS_HOST=\n' in auth.read_text() and 'KEENDNS_EPOCH=3' in auth.read_text()
    assert request()['logged_in'] is True
    assert request()['keendns_host']==''
print('CONSOLE_KEENDNS_UI=PASS')
