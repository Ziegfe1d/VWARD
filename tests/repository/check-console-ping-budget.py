#!/usr/bin/env python3
"""An updater's real CGI ping must not wait on a network topology read.

Simulate an independently slow device profile; exercise actual CGI output and
host/request guards, not a fabricated health response. A slow profile must
still be used by non-ping actions.
"""
import json, os, shutil, subprocess, tempfile, time
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]
API = ROOT / 'web/cgi-bin/api.cgi'
with tempfile.TemporaryDirectory(prefix='vward-ping-budget-') as td:
    tmp=Path(td); (tmp/'root/tmp').mkdir(parents=True)
    auth=tmp/'auth.conf'; auth.write_text('AUTH_ENABLED=1\nDEVICES_ONLY=1\n')
    profile=tmp/'profile.sh'; marker=tmp/'profile.calls'
    profile.write_text('vward_profile_load(){ printf x >>"$PING_MARK"; sleep "${PING_DELAY:-0}"; return 75; }\n')
    env=os.environ | {'JQ': shutil.which('jq'), 'CURL':'/bin/false', 'VWARD_PROFILE_LIB':str(profile), 'VWARD_CONSOLE_AUTH_CONF':str(auth), 'VWARD_CONSOLE_CACHE_DIR':str(tmp/'cache'), 'VWARD_CONSOLE_SESSIONS':str(tmp/'sessions'), 'VWARD_ADMISSION_LIB':str(ROOT/'components/runtime/lib/vward-runtime-admission.sh'), 'VWARD_ROOT_PREFIX':str(tmp/'root'),'QUERY_STRING':'action=ping','REQUEST_METHOD':'GET','HTTP_HOST':'192.168.1.1:8088','REMOTE_ADDR':'192.168.1.1','PING_MARK':str(marker),'PING_DELAY':'6'}
    def run(shell, extra=None):
        start=time.monotonic()
        p=subprocess.run(shell+[str(API)],env=env|(extra or {}),capture_output=True,text=True,timeout=10)
        duration=time.monotonic()-start
        headers,_,body=p.stdout.partition('\n\n'); assert p.returncode==0,(p.returncode,p.stderr)
        return headers,json.loads(body),duration
    shells=[['sh']]
    bb=os.environ.get('VWARD_HEALTH_TEST_BUSYBOX') or shutil.which('busybox')
    if bb: shells.append([bb,'ash'])
    for shell in shells:
        marker.unlink(missing_ok=True)
        h,b,t=run(shell); assert b=={'ok':True,'service':'vward-console'},b
        assert not marker.exists() and t<5, f'ping performed topology read: {t:.2f}s'
        h,b,t=run(shell,{'HTTP_HOST':'untrusted.example.net'}); assert '403' in h and b.get('error')=='host_not_allowed',b
        assert not marker.exists()
        h,b,t=run(shell,{'REQUEST_METHOD':'POST','HTTP_X_VWARD_REQUEST':'console','CONTENT_TYPE':'application/x-www-form-urlencoded'}); assert '405' in h and b.get('error')=='method_not_allowed',b
        assert not marker.exists()
        # Other actions still load the profile; authentication must not be bypassed.
        h,b,t=run(shell,{'QUERY_STRING':'action=status','PING_DELAY':'0'}); assert b.get('ok') is False and marker.read_text()=='x',b
        print('PING_FAST_AND_GUARDED', ' '.join(shell), 'PASS')
