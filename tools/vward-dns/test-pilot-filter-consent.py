#!/usr/bin/env python3
"""Exercise the stock pilot launch argv using the production shell functions."""
from pathlib import Path
import subprocess, tempfile, os
p=(Path(__file__).parent/'pilot.sh').read_text()
start=p.index('\nmedia_digest_3931()')
end=p.index('\nmedia_prove_forwarded()',start)
def function(name):
    begin=p.index('\n'+name+'() {')
    finish=p.index('\n}',begin)+2
    return p[begin:finish]+'\n'
helpers=p[start:end]+function("media_sha")+function("media_tx_exact_ack")
for name in ("present", "owned_file"):
    helper=next(line for line in p.splitlines() if line.startswith(name+"() {"))
    helpers+=helper+"\n"


with tempfile.TemporaryDirectory() as t:
 d=Path(t); store=d/'store'; store.mkdir(); metrics=d/'runtime'; metrics.mkdir()
 binary=d/'dns'; binary.write_text('#!/bin/sh\ncase "$1" in filter-pilot-selection) printf "%s\\n" "$SELECTION";; serve) printf "%s\\n" "$@" > "$ARGV_LOG"; exec sleep 15;; *) exit 1;; esac\n'); binary.chmod(0o700)
 for choice,ok in [('off',True),('a'*64,True),('bad',False),('a'*64+'\nextra',False)]:
  script=helpers+'\nmedia_filter_selection && printf "%s\\n" "$MEDIA_FILTER_GENERATION"\n'
  r=subprocess.run(['sh','-c',script],env=os.environ|{'BIN':str(binary),'FILTER_STORE':str(store),'MEDIA_RUN':str(metrics),'SELECTION':choice},capture_output=True,text=True)
  assert (r.returncode==0)==ok and "not found" not in r.stderr,(choice,r.returncode,r.stdout,r.stderr)
  if ok: assert r.stdout.strip()==choice
 # Call the actual stock media_listener entry point in a bounded isolated stand.
 argv=d/'argv'
 pre='''
 private_dir() { [ -d "$1" ] || mkdir "$1"; }
 media_pid() { [ -n "$MEDIA_PID" ] && kill -0 "$MEDIA_PID" 2>/dev/null; }
 media_current_pid() { [ -n "$MEDIA_PID" ] && kill -0 "$MEDIA_PID" 2>/dev/null; }
 media_health() { [ -s "$ARGV_LOG" ]; }
 media_stop() { :; }
 vward_pid_start_var() { kill -0 "$1" 2>/dev/null || return 1; VA_PS=1; }
 MEDIA_PID=
 trap '[ -z "$MEDIA_PID" ] || { kill "$MEDIA_PID" 2>/dev/null || :; wait "$MEDIA_PID" 2>/dev/null || :; }' EXIT
 '''
 base={'BIN':str(binary),'FILTER_STORE':str(store),'MEDIA_RUN':str(metrics),'ARGV_LOG':str(argv),'DEVICE':'opkgtun0','PORT':'65153','PILOT_ADDRESS':'192.168.1.1','MEDIA_SCOPE':'/private/scope'}
 launch=pre+helpers+'\nmedia_listener\n'
 for choice in ('off','a'*64,'bad'):
  argv.unlink(missing_ok=True)
  r=subprocess.run(['sh','-c',launch],env=os.environ|base|{'SELECTION':choice},capture_output=True,text=True,timeout=10)
  assert (r.returncode==0)==(choice!='bad') and "not found" not in r.stderr,(choice,r.returncode,r.stdout,r.stderr)
  if choice=='bad': assert not argv.exists(); continue
  args=argv.read_text().splitlines(); expected=['serve','-tunnel','opkgtun0','-port','65153','-address','192.168.1.1','-scope','/private/scope']
  if choice!='off': expected+=['-filter-store',str(store),'-filter-generation',choice,'-filter-pilot-consent','-filter-stats-dir',str(metrics/'filter-metrics')]
  assert args==expected,(args,expected)
print('PILOT_FILTER_CONSENT=PASS')
