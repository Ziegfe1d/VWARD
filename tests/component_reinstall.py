#!/usr/bin/env python3
"""Actual shell entry with mocked native/runtime and archived retirement receipts.
Go exact archives/recovery/retirement tested separately.
"""
import pathlib,tempfile,os,subprocess,hashlib
D=pathlib.Path(__file__).resolve().parents[1]
SHELL=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
def fixture(mode,choice,fail='',new_mode=None,disabled=()):
 new_mode=new_mode or mode
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td);opt=p/'opt';pkg=p/'pkg';pkg.mkdir();rt=p/'runtime';rt.mkdir()
  for d in ('bin','etc/init.d','etc/vward-v1','share/vward-v1'):(opt/d).mkdir(parents=True,exist_ok=True)
  c=opt/'etc/vward-v1/config.json';calls=p/'calls';calls.write_text('');sock=rt/'control.sock';enabled=opt/'etc/vward-v1/ads/enabled'
  def put(f,value):f.write_bytes(value if isinstance(value,bytes) else value.encode());f.chmod(0o755)
  put(pkg/'vward-linux','''#!/bin/sh
echo "$*" >> "$CALLS"
case "$1" in
version) echo "VWARD 1.0.27";;
components) cat "${VWARD_CONFIG:-$CFG}";;
setup) printf "%s\\n" "$3" > "${VWARD_CONFIG:-$CFG}";;
start) echo started > "$SOCKET";;
status) echo "VWARD 1.0.27 | fixture | VPN=true";;
ads) if [ "$2" = on ];then mkdir -p "${ADS%/*}";echo 1 > "$ADS";fi;;
reinstall) case "$2" in
inspect) cat "${CFG%/*}/reinstall-ready";;
validate-network) [ "$FAIL" != changed-net ];;
archive) [ "$FAIL" != prearchive ] || exit 1; mkdir -p "$ARCHIVE";mv "${CFG%/*}" "$ARCHIVE/previous";printf '%s\n' "$ARCHIVE/previous";;
finish) true;;
esac;;
esac
''')
  put(pkg/'xray',b'fixture-xray');put(pkg/'S95vward1',(D/'S95vward1').read_bytes());put(pkg/'hardware-probe.sh','#!/bin/sh\necho mipsle-softfloat\n');(pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
  put(pkg/'router-prepare.sh','#!/bin/sh\necho prepare >> "$CALLS"\n')
  (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','PACKAGE-ID','router-prepare.sh')))
  script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
  (pkg/'install.sh').write_text(script)
  env=dict(os.environ,CALLS=str(calls),CFG=str(c),SOCKET=str(sock),ADS=str(enabled))
  def run(*args):return subprocess.run(SHELL+[str(pkg/'install.sh'),*args],capture_output=True,text=True,env=env,stdin=subprocess.DEVNULL)
  r=run('--components',mode);assert r.returncode==0,(mode,r.stdout,r.stderr)
  # Model the exact confirmed retirement outcome: only stock files moved,
  # native components removed, retained config/data and any Xray untouched.
  retired=c.parent/'retired';retired.mkdir();(retired/'state').write_text('VWARD files retired; configuration and native state retained\n')
  for path,name in [(opt/'bin/vward','vward'),(opt/'etc/init.d/S95vward1','S95vward1'),(opt/'share/vward-v1/hardware-probe.sh','hardware-probe.sh')]:path.rename(retired/name)
  sock.unlink(missing_ok=True);enabled.unlink(missing_ok=True)
  xray=opt/'bin/xray';oldhash=(c.parent/'install-owned').read_text().strip()
  (c.parent/'reinstall-ready').write_text(f'{mode} 1 {int(mode!="ads" and "vpn" not in disabled)} {int(mode!="vpn" and "ads" not in disabled)} {oldhash}\n')
  (c.parent/'private-data').write_text('private-reserve')
  # User-only IoT rules belong to private retained ADS configuration.
  iot=c.parent/'ads/iot.rules'
  selected=c.parent/'ads/selected-filter';selected_cache=c.parent/'ads/oisd-small.txt'
  if mode!='vpn':
   iot.parent.mkdir(exist_ok=True);iot.write_text('block exact telemetry.device.invalid\n');iot.chmod(0o600)
   selected.write_text('oisd-small\n');selected.chmod(0o600)
   selected_cache.write_text('synthetic-staged-list\n');selected_cache.chmod(0o600)
  archive=p/'archive';env.update(ARCHIVE=str(archive),FAIL=fail)
  if fail=='xray':xray.write_text('foreign')
  old={x.relative_to(opt):x.read_bytes() for x in opt.rglob('*') if x.is_file()};calls.write_text('')
  args=[] if choice=='cancel' else ['--reinstall',choice]
  if choice=='fresh':args+=['--components',new_mode]
  r=run(*args)
  if fail or choice=='cancel':
   after={x.relative_to(opt):x.read_bytes() for x in opt.rglob('*') if x.is_file()}
   assert r.returncode!=0 and old==after and not archive.exists(),(mode,choice,r.stdout,r.stderr)
  else:
   assert r.returncode==0,(mode,choice,r.stdout,r.stderr)
   assert (archive/'previous/private-data').read_text()=='private-reserve'
   if mode!='vpn':
    saved_iot=archive/'previous/ads/iot.rules';assert saved_iot.read_text()=='block exact telemetry.device.invalid\n' and (saved_iot.stat().st_mode & 0o777)==0o600
    if choice=='restore':assert iot.read_bytes()==saved_iot.read_bytes() and (iot.stat().st_mode & 0o777)==0o600
    else:assert not iot.exists()
    for active,expected in [(selected,'oisd-small\n'),(selected_cache,'synthetic-staged-list\n')]:
     retained=archive/'previous/ads'/active.name
     assert retained.read_text()==expected and (retained.stat().st_mode & 0o777)==0o600
     if choice=='restore':assert active.read_bytes()==retained.read_bytes() and (active.stat().st_mode & 0o777)==0o600
     else:assert not active.exists()
   assert c.read_text().strip()==new_mode and (c.parent/'install-owned').exists()
   assert not (c.parent/'retired').exists()
   assert sock.exists()==(new_mode!='ads' and (choice!='restore' or 'vpn' not in disabled)) and enabled.exists()==(new_mode!='vpn' and (choice!='restore' or 'ads' not in disabled))
   assert xray.exists()==(mode!='ads' or new_mode!='ads')
   assert ('setup' in calls.read_text())==(choice=='fresh')
  print('REINSTALL',mode,'to',new_mode,choice,fail or 'normal',disabled,'PASS')
for mode in ('vpn','ads','all'):
 for choice in ('fresh','restore','cancel'):fixture(mode,choice)
fixture('all','restore','changed-net')
fixture('all','fresh','xray')
fixture('ads','fresh','prearchive')
for old in ('ads','vpn','all'):
 for new in ('ads','vpn','all'):
  if old!=new:fixture(old,'fresh',new_mode=new)
# A retired installation must restore previously disabled components as disabled.
for mode,disabled in [('vpn',('vpn',)),('ads',('ads',)),('all',('vpn',)),('all',('ads',)),('all',('vpn','ads'))]:
 fixture(mode,'restore',disabled=disabled)
print('REINSTALL_SHELL 23/23')
