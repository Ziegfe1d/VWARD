import os,pathlib,subprocess,tempfile,sys
D=pathlib.Path(sys.argv[1]).resolve();fixed=sys.argv[2]=='fixed'
shell=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);v=p/'vward';s=p/'init'; log=p/'calls'
 v.write_text('#!/bin/sh\necho "$*" >> "$CALLS"\ncase "$1" in components) echo all;; start) exit "$START";; ads) exit "$ADS";; stop) exit "$STOP";;esac\n');v.chmod(0o700)
 s.write_text((D/'S95vward1').read_text().replace('/opt/bin/vward',str(v)))
 def run(mode,start=0,ads=0,stop=0):
  log.write_text('');r=subprocess.run(shell+[str(s),mode],env=dict(os.environ,CALLS=str(log),START=str(start),ADS=str(ads),STOP=str(stop)),capture_output=True,text=True)
  return r.returncode, log.read_text().splitlines()
 assert run('start',start=9)==(1,['components','start','ads resume'])
 print('START failure', 'GREEN propagates and starts independent ADS' if fixed else 'RED success with ADS called')
 for case,want in [(('start',), (0,['components','start','ads resume'])),(('start',0,8),(1,['components','start','ads resume'])),(('restart',9),(1,['components','stop','start','ads resume'])),(('restart',0,0,9),(1,['components','stop','ads resume']))]:
  assert run(*case)==want,(case,run(*case))
  print(case,'PASS')
