import os, subprocess,tempfile,shutil,time,json
from pathlib import Path
R=Path(__file__).resolve().parents[2]
# Synthetic known-shape profile: 22 FQDN groups, 1 ISP, 21 VPN; 35 native
# DNS rows (8 local media, 9 local auto, 18 direct). No actual user addresses.
groups=['domain-list'+str(n) for n in [23,11,12,13,14,15,16,17,18,19,20,21,22,25,27,6,7,8,9,0,1]]+['AdaptiveAuto']
base='! $$$ Model: synthetic Viva fixture\nsystem\n!\ninterface Bridge0\n ip address 192.168.1.1 255.255.255.0\n!\ninterface GigabitEthernet1\n!\ninterface OpkgTun0\n!\n'
base+=''.join(f'ip name-server 192.168.1.1:65153 media-{n}.example.test\n' for n in range(8))
base+=''.join(f'ip name-server 192.168.1.1:65154 auto-{n}.example.test\n' for n in range(9))
base+=''.join(f'ip name-server {ip} cloud-{n}.example.test on ISP\n' for ip in ['192.0.2.53','198.51.100.53'] for n in range(9))
base+=''.join(f'object-group fqdn {g}\n    include {g.lower()}.example.test\n!\n' for g in groups)
base+='dns-proxy\n'+''.join(f'    route object-group {g} {"ISP" if g=="domain-list23" else "OpkgTun0"} auto\n' for g in groups)+'!\n'
base+='ip route 203.0.113.14 ISP auto\n'
assert base.count('route object-group ')==22 and base.count('ip name-server ')==35
# Hypothetical strict override only in fixture, not claimed user config.
original=base.replace('route object-group domain-list11 OpkgTun0 auto','route object-group domain-list11 OpkgTun0 auto reject')
original=original.replace('    include domain-list11.example.test','    include domain-list11.example.test\n    include strict-overlap.example.test')
original=original.replace('    include adaptiveauto.example.test','    include adaptiveauto.example.test\n    include force-keep.example.test\n    include strict-overlap.example.test')
shells=[['sh']]
if shutil.which('busybox'): shells.append([shutil.which('busybox'),'ash'])
else: print('SKIP BusyBox executable unavailable')
for shell in shells:
 for failure in os.environ.get('ADAPTIVE_CASES','zero,EAGAIN,timeout,partial,server-only,empty,invalid-address').split(','):
  with tempfile.TemporaryDirectory() as td:
   t=Path(td);opt=t/'opt';tmp=t/'tmp';tmp.mkdir()
   b=opt/'bin';b.mkdir(parents=True)
   state=opt/'var/lib/vward/route-engine';state.mkdir(parents=True)
   (opt/'var/log').mkdir()
   etc=opt/'etc/vward/route-engine';etc.mkdir(parents=True)
   (etc/'force-vpn.conf').write_text('force-keep.example.test\n')
   persist=state/'adaptive-persist.txt';persist.write_text('adaptiveauto.example.test\nforce-keep.example.test\nstrict-overlap.example.test\n')
   cfg=t/'cfg';cfg.write_text(original)
   (t/'writes').touch();(t/'calls').touch()
   src=Path(os.environ.get('ADAPTIVE_SRC',str(R/'components/route-reconciler/scripts/vward-route-reconciler.sh'))).read_text()
   script=t/'script';script.write_text(src.replace('/tmp/','@T@/').replace('/opt/',str(opt)+'/').replace('@T@',str(tmp)))
   profile=t/'profile';profile.write_text('''vward_profile_load() { VWARD_WAN_DEVICE=eth3; VWARD_TUNNEL_DEVICE=opkgtun0; VWARD_PROBE_DNS=1.1.1.1; VWARD_DNS_SERVER=192.168.1.1; }
vward_running_config() { cat "$FIXTURE_ADAPT/cfg"; }
vward_https_broken() { return 1; }
nslookup() { echo "local:$*" >> "$FIXTURE_ADAPT/calls"; case "$FAILURE" in
 healthy) printf "Name: %s\nAddress 1: 192.0.2.8\n" "$1"; return 0 ;;
 partial) printf "Name: %s\nAddress 1: 192.0.2.8\n" "$1"; return 1 ;;
 server-only) printf "Server: 192.168.1.1\nAddress 1: 192.168.1.1\n"; return 0 ;;
 empty) printf "Name: %s\n" "$1"; return 0 ;;
 invalid-address) printf "Name: %s\nAddress 1: 999.0.0.1\n" "$1"; return 0 ;;
 *) echo "$FAILURE" >&2; return 1 ;;
 esac; }
curl() { echo "http:$*" >> "$FIXTURE_ADAPT/calls"; echo "200|0.02"; }
date() { if [ "$*" = "+%s" ]; then echo "$NOW"; else command date "$@"; fi; }
sleep() { :; } # deterministic fake clock; no wall-time sleeps in emulator
ndmc() { "$FIXTURE_ADAPT/ndmc" "$@"; }
''')
   adm=t/'admission';adm.write_text('''vward_component_gate() { :; }; vward_admission_enter() { :; }; vward_admission_leave() { :; }; vward_lock_take() { :; }; vward_lock_release() { :; }
''')
   ext=b/'vward-route-resolve4.sh';ext.write_text('#!/bin/sh\necho "external:$*" >> "$FIXTURE_ADAPT/calls"; echo "Address 1: 192.0.2.8"\n');ext.chmod(0o755)
   nd=t/'ndmc';nd.write_text('''#!/usr/bin/env python3
import sys,os
from pathlib import Path
t=Path(os.environ['FIXTURE_ADAPT']);cmd=sys.argv[2]
with (t/'writes').open('a') as f:f.write(cmd+'\\n')
if cmd=='system configuration save':sys.exit(0)
prefix='no object-group fqdn AdaptiveAuto include '
if cmd.startswith(prefix):
 h=cmd[len(prefix):];p=t/'cfg';a=p.read_text();st=a.index('object-group fqdn AdaptiveAuto\\n');en=a.index('!\\n',st)
 p.write_text(a[:st]+a[st:en].replace('    include '+h+'\\n','')+a[en:]);sys.exit(0)
sys.exit(99)
''');nd.chmod(0o755)
   statuses=[]
   now=int(time.time())
   if failure=='zero':
    cfg.write_text('!\nsystem\n!\ninterface Bridge0\n ip address 192.168.1.1 255.255.255.0\n!\ndns-proxy\n!\n')
    persist.write_text('')
    r=subprocess.run(shell+[str(script)],env=os.environ|{'FIXTURE_ADAPT':td,'FAILURE':failure,'NOW':str(now),'VWARD_PROFILE_LIB':str(profile),'VWARD_ADMISSION_LIB':str(adm),'VWARD_SYSFS_NET':str(t/'sys')},capture_output=True,text=True,timeout=30)
    assert r.returncode==0,(r.returncode,r.stdout,r.stderr)
    assert not (t/'writes').read_text() and not (t/'calls').read_text(),(r.stdout,r.stderr)
    print('PASS',shell,'zero inventory no probes/writes',flush=True)
    continue
   hyst=opt/'var/lib/vward/route-reconciler';hyst.mkdir()
   hf=hyst/'adaptiveauto.example.test.state'
   hf.write_text(f"HOST=adaptiveauto.example.test\nDIRECT_OK_STREAK=2\nLAST_SUCCESS={now-300}\n")
   sf=state/'adaptiveauto.example.test.state';sf.write_text("STATUS=KEEP_LAST\n")
   prior=(hf.read_bytes(), sf.read_bytes())
   for i in range(3):
    r=subprocess.run(shell+[str(script)],env=os.environ|{'FIXTURE_ADAPT':td,'FAILURE':failure,'NOW':str(now+i*300),'VWARD_PROFILE_LIB':str(profile),'VWARD_ADMISSION_LIB':str(adm),'VWARD_SYSFS_NET':str(t/'sys')},capture_output=True,text=True,timeout=30)
    assert r.returncode==0,(r.returncode,r.stdout,r.stderr)
    statuses.append([x.read_text() for x in state.glob('*.state')])
    print('cycle',shell,failure,i+1,'writes',(t/'writes').read_text().splitlines(),'states',statuses[-1],flush=True)
    if i<2:assert not (t/'writes').read_text(),(i,r.stdout)
   writes=(t/'writes').read_text().splitlines()

   if failure != 'healthy':
    assert not writes,(shell,failure,writes)
    assert cfg.read_text()==original
    assert persist.read_text()=='adaptiveauto.example.test\nforce-keep.example.test\nstrict-overlap.example.test\n'
    assert not any(x.startswith(('external:','http:')) for x in (t/'calls').read_text().splitlines())
    assert (hf.read_bytes(),sf.read_bytes())==prior and len(list(state.glob('*.state')))==1 and len(list(hyst.glob('*.state')))==1
    print('PASS',shell,failure,'no probes/mutation/streak',flush=True)
    for i in range(3):
     r=subprocess.run(shell+[str(script)],env=os.environ|{'FIXTURE_ADAPT':td,'FAILURE':'healthy','NOW':str(now+900+i*300),'VWARD_PROFILE_LIB':str(profile),'VWARD_ADMISSION_LIB':str(adm),'VWARD_SYSFS_NET':str(t/'sys')},capture_output=True,text=True,timeout=30)
     assert r.returncode==0,(r.returncode,r.stdout,r.stderr)
     writes=(t/'writes').read_text().splitlines()
     if i<2:assert not writes,(i,writes)
    assert 'no object-group fqdn AdaptiveAuto include adaptiveauto.example.test' in writes,writes
    assert 'no object-group fqdn AdaptiveAuto include force-keep.example.test' not in writes,writes
    assert 'route object-group domain-list11 OpkgTun0 auto reject' in cfg.read_text()
    print('PASS',shell,failure,'three recovery confirmations; strict/force preserved',flush=True)
    continue
   assert 'no object-group fqdn AdaptiveAuto include adaptiveauto.example.test' in writes,writes
   assert all(x.startswith('no object-group fqdn AdaptiveAuto include ') or x=='system configuration save' for x in writes),writes
   assert not any('force-keep' in x for x in writes)
   assert 'system configuration save' in writes,writes
   actual=cfg.read_text();expected=original
   for x in writes:
    if x=='system configuration save':continue
    st=expected.index('object-group fqdn AdaptiveAuto\n');en=expected.index('!\n',st)
    expected=expected[:st]+expected[st:en].replace('    include '+x.split()[-1]+'\n','')+expected[en:]
   assert actual==expected,actual
   assert 'force-keep.example.test' in persist.read_text() and 'adaptiveauto.example.test' not in persist.read_text()
   assert 'route object-group domain-list11 OpkgTun0 auto reject' in actual and 'include strict-overlap.example.test' in actual
   print('persist',repr(persist.read_text()),'log',(opt/'var/log/vward-route-engine-events.log').read_text(),flush=True)
   print('PASS',shell,failure,'three direct cycles remove only adaptive membership; strict rules preserved',flush=True)
