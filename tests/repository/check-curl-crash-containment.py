#!/usr/bin/env python3
"""Actual readonly list command with cached subscription. No internet, no secrets."""
import os,subprocess,sys,tempfile,time,shutil,threading
from http.server import BaseHTTPRequestHandler,ThreadingHTTPServer
from pathlib import Path
src=Path(__file__).resolve().parents[2]
if len(sys.argv)==1:
    if not shutil.which("busybox"): sys.exit("BusyBox is required for router shell coverage")
    for shell in [["sh"], [shutil.which("busybox"),"ash"]]:
        subprocess.run([sys.executable,__file__,str(src),*shell],check=True)
    sys.exit(0)
src=Path(sys.argv[1]).resolve();sh=sys.argv[2:]
E=src/'components/tunnel-guard/scripts/vward-vless-engine.sh'
P=src/'components/runtime/lib/vward-device-profile.sh'
with tempfile.TemporaryDirectory() as td:
 d=Path(td); etc=d/'etc'; run=d/'run'; etc.mkdir();run.mkdir()
 (etc/'tunnels.tsv').write_text('0\tOpkgTun0\t192.0.2.1:443\tfixture\n')
 (etc/'v0.links').write_text(''.join(f'vless://fixture@192.0.2.{j}:443#Server{j}\n' for j in range(1,33)))
 (run/'v0.failover').mkdir()
 curl=d/'curl';curl.write_text('''#!/bin/sh
echo call >> "$T/calls"
case "$MODE" in slow) sleep .5 ;; esac
case "$MODE" in 138|139|143) printf '0.002'; exit "$MODE";; esac
case " $* " in
 *' --parallel '*) while [ $# != 0 ]; do case "$1" in --config) cfg=$2; break;; esac; shift; done
   awk '/^url/ {n++; if(n%3==0) print n-1,6,"0.000000"; else if(n%3==2) print n-1,28,"0.000000"; else print n-1,52,"0.042000";}' "$cfg" | sort -nr
   exit 28;;
 *) printf '0.001'; exit 0;;
esac
'''); curl.chmod(0o755)
 env=os.environ|dict(VWARD_CURL_BIN=str(curl),VWARD_VLESS_ETC=str(etc),VWARD_VLESS_RUN=str(run),VWARD_VLESS_LOG=str(d/'engine.log'),VWARD_PROFILE_LIB=str(P),VWARD_TLS_BROKEN_FLAG=str(d/'tls.broken'),T=td)
 cmd=sh+[str(E),'list','OpkgTun0','probe']
 def start(m): return subprocess.Popen(cmd,env=env|dict(MODE=m),stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True)
 def output(p):
  s,err=p.communicate(timeout=25); assert p.returncode==0 and 'result=checked' in s,(s,err)
  return [x for x in s.splitlines() if x.startswith('info.server.')]
 def count(): return len((d/'calls').read_text().splitlines()) if (d/'calls').exists() else 0
 def reset():
  for f in [*(d.glob('tls.broken.list.*')),d/'calls',d/'tls.broken']:
   if f.is_file():f.unlink()
 for sig in ('139','138'):
  reset(); (d/'tls.broken').touch()
  a=output(start(sig)); before=count()
  assert before==1,(f'first round mode={sig}, workers={before}; expected one',a[:2])
  assert len(a)==32 and all(x.endswith('||0|unknown') for x in a),a[:4]
  output(start(sig)); assert count()==before,('not cooling',count())
  print('PASS startup status',sig,': 1 curl, 32 unknown; repeat: 0 curl')
 reset();(d/'tls.broken').touch(); a=output(start('healthy')); assert count()==1 and len(a)==32
 assert a[0].endswith('|42|0|') and a[1].endswith('||0|timeout') and a[2].endswith('||0|dns'),a[:3]
 print('PASS TLS-only marker permits HTTP, out-of-order results mapped, ordinary timeouts and DNS remain distinguishable')
 reset(); a=output(start('143')); n=count(); output(start('healthy')); assert count()==n+1;print('PASS external interruption does not quarantine')
 reset();a=output(start('139')); flag=d/'tls.broken.list.broken'; assert flag.is_file()
 ts=time.time()-3700;os.utime(flag,(ts,ts)); a=output(start('healthy'));assert count()==2 and a[0].endswith('|42|0|');print('PASS expired scoped cooldown recovered')
 reset(); procs=[start('slow') for _ in range(6)]; rows=[output(p) for p in procs]; assert count()==1 and sum(any(r.endswith('|42|0|') for r in rr) for rr in rows)==1,(count(),rows[0][:1]);print('PASS 6 overlapping panel requests share one batch; others return unknown')
 # Real curl: concurrent HTTP requests, in a local test fixture only, no external addresses.
 class Handler(BaseHTTPRequestHandler):
  def do_GET(self):
   self.send_response(200);self.send_header("Content-Length","2");self.end_headers();self.wfile.write(b"OK")
  def log_message(self,*a): pass
 reset()
 with ThreadingHTTPServer(("127.0.0.1",0),Handler) as server:
  worker=threading.Thread(target=server.serve_forever,daemon=True);worker.start()
  try:
   port=server.server_address[1]
   (etc/'v0.links').write_text(''.join(f'vless://fixture@127.0.0.1:{port}#S{n}\n' for n in (1,2,3)))
   env['VWARD_CURL_BIN']=shutil.which("curl")
   a=output(start('real'))
   assert len(a)==3 and all(x.split('|')[3].isdigit() and x.endswith('|0|') for x in a),a
  finally: server.shutdown();worker.join(3)
 print('PASS 3 independent HTTP responses with real local curl; no extra worker processes or external network')
