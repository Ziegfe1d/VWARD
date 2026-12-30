#!/usr/bin/env python3
"""Actual compiled CLI documentation readbacks, isolated ndmc/config fixture.
No external network, real router or native writes. Runtime socket checks may HOLD.
"""
import json, os, pathlib, subprocess, sys, tempfile
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=str(pathlib.Path(sys.argv[1]).resolve())
raw='''!
system
!
interface OpkgTun0
 description VWARD
 ip address 198.18.0.1 255.255.255.252
 security-level public
 ip tcp adjust-mss pmtu
 up
!
object-group fqdn Auto_Domains
 include site.example.invalid
!
object-group fqdn NativeTelegram
 include telegram.org
!
dns-proxy
 route object-group Auto_Domains OpkgTun0 auto
 route object-group NativeTelegram OpkgTun0 auto
!
'''
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);cfg=p/'config.json';ndm=p/'ndmc';native=p/'native';calls=p/'calls'
 native.write_text(raw);ndm.write_text('#!/bin/sh\necho "$2" >> "$MOCK_CALLS"\n[ "$2" = "show running-config" ] || exit 9\ncat "$MOCK_NATIVE"\n');ndm.chmod(0o700)
 env=dict(os.environ,VWARD_CONFIG=str(cfg),MOCK_CALLS=str(calls),MOCK_NATIVE=str(native))
 fixture=dict(components='all',subscription='https://example.invalid/sub',country='FI',wan='fixture-wan',lan='fixture-lan',router_dns='192.0.2.1',runtime=str(p/'runtime'),ndmc=str(ndm),xray='/nonexistent')
 cfg.write_text(json.dumps(fixture));count=0
 def run(args,code,needle):
  global count
  calls.write_text('');before=cfg.read_bytes();snapshot=native.read_bytes()
  r=subprocess.run([binary,*args],env=env,capture_output=True,text=True,timeout=25)
  assert (r.returncode in code and needle.lower() in (r.stdout+r.stderr).lower()),(args,r.returncode,r.stdout,r.stderr)
  assert cfg.read_bytes()==before and native.read_bytes()==snapshot and all(x=='show running-config' for x in calls.read_text().splitlines()),args
  count+=1;print(' '.join(args),'PASS',r.returncode)
 run(['version'],[0],'1.0.23')
 run(['help'],[0],'domains')
 run(['components'],[0],'all')
 run(['status'],[0],'не запущен')
 run(['domains','help'],[0],'move FROM TO ITEM')
 run(['domains','list'],[0],'Auto_Domains')
 run(['domains','show','Auto_Domains'],[0],'site.example.invalid')
 run(['domains','pending'],[0],'нет незавершённого')
 run(['domains','check'],[1],'domains sync')
 run(['ip','status'],[0],'IP telegram: active=true')
 run(['ip','pending'],[1],'ip status')
 run(['ads','status'],[0],'Назначения VWARD ADS в Keenetic: 0')
 # A nonexistent fake LAN address intentionally makes the real port check HOLD.
 run(['ads','check'],[1],'порт ADS')
 run(['ads','pending'],[0],'Нет незавершённых')
 run(['uninstall','--check','--components','all'],[1],'нестандартная конфигурация')
 print('DOC_READONLY',count,'PASS; no native/config writes')
