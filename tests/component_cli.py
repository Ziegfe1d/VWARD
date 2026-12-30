#!/usr/bin/env python3
"""Actual compiled CLI capability gates; no real NDM or network mutations."""
import pathlib,subprocess,tempfile,os,json,sys
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=pathlib.Path(sys.argv[1]).resolve();prefix=sys.argv[2:]
with tempfile.TemporaryDirectory() as d:
 p=pathlib.Path(d);n=p/'ndmc';log=p/'native';c=p/'config.json'
 n.write_text('#!/bin/sh\necho "$2" >> "$NATIVE_LOG"\nprintf "!\\nsystem\\n!\\n"\n');n.chmod(0o700)
 env=dict(os.environ,VWARD_CONFIG=str(c),NATIVE_LOG=str(log))
 def call(mode,args,want,needle):
  raw={'components':mode,'lan':'br0','router_dns':'192.168.9.1','ndmc':str(n),'runtime':str(p/'runtime')}
  if mode!='ads':raw.update(subscription='https://fixture.invalid/s',wan='eth3')
  c.write_text(json.dumps(raw));log.write_text('')
  r=subprocess.run([*prefix,str(binary),*args],env=env,capture_output=True,text=True,timeout=30)
  assert r.returncode==want and needle in r.stdout+r.stderr,(mode,args,r.returncode,r.stdout,r.stderr)
  assert not log.read_text(),(mode,args,log.read_text())
  print(mode,args,'PASS')
 call('ads',['components'],0,'ads')
 call('vpn',['components'],0,'vpn')
 call('all',['components'],0,'all')
 for cmd in [['start'],['run'],['domains','list'],['ip','status'],['tunnel','check'],['next'],['country','DE']]:call('ads',cmd,1,'VPN не установлен')
 for cmd in [['ads','on'],['ads','prepare'],['ads','fetch']]:call('vpn',cmd,1,'ADS не установлен')
 call('vpn',['ads','status'],0,'ADS не установлен')
print('COMPONENT_CLI 14/14')
