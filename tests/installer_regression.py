#!/usr/bin/env python3
"""Stand-only exact router-prepare; installer shell copied with path/time/test seams."""
import os,pathlib,subprocess,tempfile,hashlib,sys
D=pathlib.Path(sys.argv[1]).resolve();fixed=sys.argv[2]=='fixed';npass=0
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);n=p/'ndmc';log=p/'calls';state=p/'state';state.write_text('system\n!\n')
 n.write_text('''#!/bin/sh
printf '%s\\n' "$2" >> "$MOCK_LOG"
case "$2" in
 'show running-config') cat "$MOCK_STATE";;
 'interface OpkgTun0') printf 'system\\n!\\ninterface OpkgTun0\\n!\\n' > "$MOCK_STATE";;
 'interface OpkgTun0 description VWARD') printf 'system\\n!\\ninterface OpkgTun0\\n description VWARD\\n!\\n' > "$MOCK_STATE";;
 'interface OpkgTun0 ip address 198.18.0.1 255.255.255.252') if [ "$FAIL_IP" = 1 ]; then echo 'Error: injected interruption'; exit 1; fi;;
esac
exit 0
''');n.chmod(0o700)
 env=dict(os.environ,VWARD_NDMC=str(n),MOCK_LOG=str(log),MOCK_STATE=str(state),FAIL_IP='1',VWARD_PREPARE_STATE=str(p/'pending'),VWARD_ALLOW_SAVE_CURRENT='1')
 r1=subprocess.run(['sh',str(D/'router-prepare.sh')],env=env,capture_output=True,text=True);assert r1.returncode!=0
 calls1=log.read_text().splitlines();log.write_text('')
 env['FAIL_IP']='0';r2=subprocess.run(['sh',str(D/'router-prepare.sh')],env=env,capture_output=True,text=True)
 calls2=log.read_text().splitlines()
 if fixed:assert r2.returncode!=0 and calls2==['show running-config'],(r2.stderr,calls2)
 else:assert r2.returncode==0 and not any('ip address' in c for c in calls2) and 'system configuration save' in calls2
 print('partial interface', 'GREEN HOLD' if fixed else 'RED false success',r1.returncode,r2.returncode,calls2,flush=True);npass+=1
for mode in ('absent','false','true','late'):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td);root=p/'fake-opt';(root/'bin').mkdir(parents=True);(root/'etc/init.d').mkdir(parents=True);(root/'etc/vward-v1').mkdir(parents=True)
  fake=root/'bin/vward';counter=p/'counter';counter.write_text('0')
  fake.write_text('''#!/bin/sh
case "$1" in
 version) echo "VWARD 1.0.25";;
 components) echo all;;
 start) echo "Запуск инициирован";;
 status)
  c=$(cat "$COUNTER"); c=$((c+1)); echo "$c" > "$COUNTER"
  case "$MODE" in absent) echo "VWARD не запущен";; false) echo "VWARD 1.0.25 | страна=FI | сервер=FI | VPN=false";; true) echo "VWARD 1.0.25 | страна=FI | сервер=FI | VPN=true";; late) if [ "$c" -gt 2 ]; then echo "VWARD 1.0.25 | страна=FI | сервер=FI | VPN=true"; else echo "VWARD 1.0.25 | страна=FI | сервер=FI | VPN=false"; fi;; esac;;
esac
exit 0
''');fake.chmod(0o755)
  x=root/'bin/xray';x.write_bytes(b'fake xray');x.chmod(0o755);(root/'etc/init.d/S95vward1').write_text('#!/bin/sh\n');(root/'etc/init.d/S95vward1').chmod(0o755);(root/'etc/vward-v1/config.json').write_text('{}')
  pkg=p/'pkg';pkg.mkdir();(pkg/'xray').write_bytes(x.read_bytes());(pkg/'vward-linux').write_bytes(fake.read_bytes());(pkg/'vward-linux').chmod(0o755)
  (pkg/'S95vward1').write_bytes((D/'S95vward1').read_bytes())
  (pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n');(pkg/'hardware-probe.sh').write_text('#!/bin/sh\necho mipsle-softfloat\n')
  (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','hardware-probe.sh','PACKAGE-ID')))
  script=(D/'install.sh').read_text().replace('/opt/',str(root)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0')
  script=script.replace('c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e',hashlib.sha256((root/'etc/init.d/S95vward1').read_bytes()).hexdigest())
  (pkg/'install.sh').write_text(script)
  env=dict(os.environ,COUNTER=str(counter),MODE=mode);r=subprocess.run(['sh',str(pkg/'install.sh')],env=env,capture_output=True,text=True)
  if fixed:
   assert r.returncode==(0 if mode in ('absent','true','late') else 1),(mode,r.returncode,r.stderr,r.stdout)
   if mode=='absent':assert counter.read_text().strip()=='1' # intentionally stopped stays stopped
   if mode=='false':assert 'VWARD запущен, VPN не подтверждён' in r.stderr
   if mode=='late':assert int(counter.read_text())==3
  else:assert r.returncode==0
  print('status',mode,'GREEN' if fixed else ('RED false success' if mode in ('absent','false','late') else 'baseline positive'),r.returncode,'status-reads',counter.read_text(),flush=True);npass+=1
print(f'INSTALLER_FIXTURE={npass}/{npass} expected outcomes (not live router)')
