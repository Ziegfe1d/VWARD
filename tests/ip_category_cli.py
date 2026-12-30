#!/usr/bin/env python3
"""Stand-only CLI: no real ndmc or upstream access."""
import json, os, pathlib, subprocess, sys, tempfile
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=[str(pathlib.Path(sys.argv[1]).resolve())]
if len(sys.argv)>2: binary.insert(0,str(pathlib.Path(sys.argv[2]).resolve()))
raw='''! $$$ Synthetic metadata
interface OpkgTun0
 description VWARD
 ip address 198.18.0.1 255.255.255.252
 security-level public
 ip tcp adjust-mss pmtu
 up
!
object-group fqdn Auto_Domains
!
object-group fqdn NativeTelegram
 include telegram.org
!
dns-proxy
 route object-group Auto_Domains OpkgTun0 auto
 route object-group NativeTelegram OpkgTun0 auto
!
ip route 149.154.160.0 255.255.240.0 OpkgTun0 auto
!
'''
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); config=p/'config'; ndmc=p/'ndmc'; snapshot=p/'native'; calls=p/'calls'; state=p/'ip-owned.json'
 snapshot.write_text(raw+'\x1b[K')
 config.write_text(json.dumps(dict(subscription='https://127.0.0.1:1',country='FI',wan='lo',lan='fixture-missing-lan',router_dns='127.0.0.1',native_tunnel='OpkgTun0',tunnel='opkgtun0',ndmc=str(ndmc),runtime=str(p/'runtime'),log=str(p/'runtime.log'),xray='/nonexistent',probe_port=17801,check_seconds=30,domain_seconds=5)))
 ndmc.write_text('#!/bin/sh\necho "$2" >> "$MOCK_CALLS"\n[ "$2" = "show running-config" ] || exit 9\ncat "$MOCK_NATIVE"\n');ndmc.chmod(0o700)
 env=dict(os.environ,VWARD_CONFIG=str(config),MOCK_CALLS=str(calls),MOCK_NATIVE=str(snapshot))
 def call(*args):
  calls.write_text(''); before=config.read_bytes(); native=snapshot.read_bytes()
  r=subprocess.run(binary+list(args),env=env,capture_output=True,text=True,timeout=25)
  assert config.read_bytes()==before and snapshot.read_bytes()==native
  assert all(x=='show running-config' for x in calls.read_text().splitlines())
  return r
 r=call('ip','status');assert r.returncode==0 and 'active=true owned=0 pending=false' in r.stdout and not state.exists(),r
 print('IP status preserves external route PASS')
 state.write_text(json.dumps(dict(Schema=1,Tunnel='OpkgTun0',Owned=[],Pending=True)))
 r=call('ip','status');assert r.returncode==0 and 'pending=true' in r.stdout,r
 r=call('ip','release');assert r.returncode==0 and not json.loads(state.read_text())['Pending'] and calls.read_text()=='',r
 print('IP release preserves all native routes PASS')
 # Actual local network interfaces are not exposed by all user-mode QEMU
 # builds. Host tests prove sync refuses to add when the VPN is unconfirmed.
 if len(sys.argv)==2:
  r=call('ip','sync');assert r.returncode==1 and ('VPN не подтверждён' in r.stderr or 'локальные IP-адреса' in r.stderr),r
  snapshot.write_text(raw.replace('NativeTelegram OpkgTun0','NativeTelegram ISP')+'\x1b[K')
  r=call('ip','sync')
  assert (r.returncode==0 and 'active=false' in r.stdout) or (r.returncode==1 and 'локальные IP-адреса' in r.stderr),r
  print('IP sync without VPN does not add; inactive external kept PASS (kernel access may HOLD)')

 # Pending catalog receipt holds mutations without concealing native lists.
 pending=p/'catalog-domains.pending.json';pending.write_text(json.dumps(dict(Service='roblox',Group='NativeTelegram',Plan=['rbxcdn.com'])))
 r=call('domains','pending');assert r.returncode==0 and 'rbxcdn.com' in r.stdout and calls.read_text()=='',r
 r=call('domains','list');assert r.returncode==0 and 'незавершённое' in r.stderr,r
 r=call('domains','add','NativeTelegram','example.com');assert r.returncode!=0 and 'незавершённое' in r.stderr and calls.read_text()=='',r
 r=call('domains','sync');assert r.returncode!=0 and 'незавершённое' in r.stderr and calls.read_text()=='',r
 r=call('ip','sync');assert r.returncode!=0 and 'незавершённое' in r.stderr and calls.read_text()=='',r
 r=call('domains','release');assert r.returncode==0 and not pending.exists() and calls.read_text()=='',r
 print('Catalog pending/status/hold/release PASS; all native settings unchanged')
