#!/usr/bin/env python3
"""Actual stock init shell with component-aware fake binary."""
import pathlib,tempfile,os,subprocess
D=pathlib.Path(__file__).resolve().parents[1]
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);v=p/'vward';s=p/'init';log=p/'calls'
 v.write_text('#!/bin/sh\necho "$*" >> "$CALLS"\ncase "$1" in components) echo "$MODE";; start) exit "$VPN";; ads) exit "$ADS";; stop) exit "$STOP";;esac\n');v.chmod(0o700)
 s.write_text((D/'S95vward1').read_text().replace('/opt/bin/vward',str(v)))
 def run(mode,cmd,vpn=0,ads=0,stop=0):
  log.write_text('');r=subprocess.run(['sh',str(s),cmd],env=dict(os.environ,CALLS=str(log),MODE=mode,VPN=str(vpn),ADS=str(ads),STOP=str(stop)),capture_output=True,text=True)
  return r.returncode, log.read_text().splitlines()
 for args,want in [
  (('ads','start'),(0,['components','ads resume'])),
  (('vpn','start'),(0,['components','start'])),
  (('all','start'),(0,['components','start','ads resume'])),
  (('all','start',9),(1,['components','start','ads resume'])),
  (('ads','stop'),(0,['components','ads halt'])),
  (('all','stop',0,8),(1,['components','stop','ads halt'])),
  (('all','restart',9),(1,['components','stop','start','ads resume'])),
  (('all','restart',0,0,9),(1,['components','stop','ads resume'])),
  (('ads','status'),(0,['components','status'])),
  (('all','status'),(0,['components','status','ads status'])),
  (('bad','start'),(1,['components'])),
 ]:
  got=run(*args);assert got==want,(args,got,want);print(args,'PASS')
print('COMPONENT_INIT 11/11')
