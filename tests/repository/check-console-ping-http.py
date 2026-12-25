#!/usr/bin/env python3
"""Exercise the actual CGI through a real local HTTP request, as updater health does.
The local HTTP bridge intentionally runs the same CGI and passes the actual Host.
A slow topology fixture must not cause a false rollback; invalid host remains forbidden.
"""
import os, json, shutil, subprocess, tempfile, time, threading
from pathlib import Path
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
ROOT=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory(prefix='vward-ping-http-') as td:
    tmp=Path(td); (tmp/'root/tmp').mkdir(parents=True)
    profile=tmp/'profile.sh'; auth=tmp/'auth.conf'; marker=tmp/'marker'
    profile.write_text('vward_profile_load(){ printf x >>"$PING_MARK"; sleep 6; return 75; }\n'); auth.write_text('AUTH_ENABLED=1\nDEVICES_ONLY=1\n')
    env=os.environ | {'JQ': shutil.which('jq'), 'CURL':'/bin/false','VWARD_PROFILE_LIB':str(profile),'VWARD_CONSOLE_AUTH_CONF':str(auth),'VWARD_ROOT_PREFIX':str(tmp/'root'),'VWARD_CONSOLE_CACHE_DIR':str(tmp/'cache'),'VWARD_CONSOLE_SESSIONS':str(tmp/'sessions'),'VWARD_ADMISSION_LIB':str(ROOT/'components/runtime/lib/vward-runtime-admission.sh'), 'PING_MARK':str(marker)}
    class Handler(BaseHTTPRequestHandler):
        def log_message(self,*args): pass
        def do_GET(self):
            cgi_env=env|{'REQUEST_METHOD':'GET','QUERY_STRING':self.path.partition('?')[2],'HTTP_HOST':self.headers.get('Host',''),'REMOTE_ADDR':self.client_address[0]}
            p=subprocess.run(['sh',str(ROOT/'web/cgi-bin/api.cgi')],env=cgi_env,capture_output=True,timeout=10)
            head,_,body=p.stdout.partition(b'\n\n'); status=200
            for line in head.splitlines():
                if line.startswith(b'Status: '): status=int(line.split()[1]); break
            try:
                self.send_response(status);self.send_header('Content-Type','application/json');self.end_headers();self.wfile.write(body)
            except (BrokenPipeError,ConnectionResetError): pass
    srv=ThreadingHTTPServer(('127.0.0.1',0),Handler);threading.Thread(target=srv.serve_forever,daemon=True).start()
    try:
        url=f'http://127.0.0.1:{srv.server_port}/cgi-bin/api.cgi?action=ping'
        start=time.monotonic(); p=subprocess.run(['curl','--fail','--silent','--show-error','--connect-timeout','2','--max-time','5',url],capture_output=True,timeout=7)
        duration=time.monotonic()-start
        assert p.returncode==0 and json.loads(p.stdout)=={'ok':True,'service':'vward-console'},(p.returncode,p.stderr)
        assert not marker.exists() and duration<5,(marker.exists(),duration)
        q=subprocess.run(['curl','--silent','--show-error','--max-time','5','-H','Host: evil.example.com','-w','\n%{http_code}',url],capture_output=True,timeout=7)
        body,_,status=q.stdout.rpartition(b'\n');assert status==b'403' and json.loads(body)['error']=='host_not_allowed'
        print(f'PING_HTTP=PASS elapsed={duration:.3f}s host_guard=403')
    finally: srv.shutdown();srv.server_close()
