#!/usr/bin/env python3
"""Shell entry under actual BusyBox ash; fixture failure after files written, then retry."""
import hashlib, os,pathlib,subprocess,tempfile
D=pathlib.Path(__file__).resolve().parents[1]
SHELL=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
for mode,fault in [('vpn','start'),('ads','ads'),('all','ads')]:
 for receipt_state in ('symlink-home','symlink-share','symlink-ads','symlink-pro','symlink-iot','symlink-enabled','foreign-pro','foreign-iot','directory-pro','symlink-selected','symlink-normal','symlink-oisd','foreign-selected','foreign-normal','foreign-oisd','directory-selected','directory-normal','directory-oisd'):
  with tempfile.TemporaryDirectory() as td:
   p=pathlib.Path(td); opt=p/'opt'; pkg=p/'pkg'; rt=p/'runtime';pkg.mkdir();rt.mkdir()
   for d in ('bin','etc/init.d','etc/vward-v1','share/vward-v1'):(opt/d).mkdir(parents=True,exist_ok=True)
   c=opt/'etc/vward-v1/config.json'; marker=c.parent/'install.pending';receipt=c.parent/'install-owned';x=opt/'bin/xray';v=opt/'bin/vward';sock=rt/'control.sock'; calls=p/'calls';calls.write_text('')
   def put(path,data):
    path.write_bytes(data if isinstance(data,bytes) else data.encode());path.chmod(0o755)
   put(pkg/'vward-linux','''#!/bin/sh
printf '%s\\n' "$*" >> "$CALLS"
case "$1" in
 version) echo 'VWARD 1.0.27';;
 components) cat "${VWARD_CONFIG:-$CFG}";;
 setup) printf '%s\\n' "$3" > "${VWARD_CONFIG:-$CFG}";;
 start) [ "$FAULT" != 'start' ] || exit 44; echo started > "$SOCK";;
 status) echo 'VWARD 1.0.27 | fixture | VPN=true';;
 ads) if [ "$2" = on ]; then [ "$FAULT" != 'ads' ] || exit 45; fi;;
esac
''')
   put(pkg/'xray',b'exact-xray');put(pkg/'S95vward1',(D/'S95vward1').read_bytes());put(pkg/'hardware-probe.sh','#!/bin/sh\necho mipsle-softfloat\n');put(pkg/'router-prepare.sh','#!/bin/sh\necho "prepare:$*" >> "$CALLS"\n');(pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
   (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','router-prepare.sh','PACKAGE-ID')))
   script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
   (pkg/'install.sh').write_text(script)
   def run(fail=''):
    return subprocess.run(SHELL+[str(pkg/'install.sh'),'--components',mode],capture_output=True,text=True,env=dict(os.environ,FAULT=fail,CALLS=str(calls),CFG=str(c),SOCK=str(sock)),stdin=subprocess.DEVNULL)
   if mode=='vpn' and receipt_state in ('symlink-ads','symlink-pro','symlink-iot','symlink-enabled','foreign-pro','foreign-iot','directory-pro','symlink-selected','symlink-normal','symlink-oisd','foreign-selected','foreign-normal','foreign-oisd','directory-selected','directory-normal','directory-oisd'):continue
   foreign=p/'foreign';foreign.mkdir();(foreign/'keep').write_text('external-data')
   if receipt_state=='symlink-home':target=c.parent
   elif receipt_state=='symlink-share':target=opt/'share/vward-v1'
   elif receipt_state=='symlink-ads':target=c.parent/'ads'
   else:
    leaf={'symlink-pro':'pro.txt','symlink-iot':'iot.rules','symlink-enabled':'enabled','foreign-pro':'pro.txt','foreign-iot':'iot.rules','directory-pro':'pro.txt','symlink-selected':'selected-filter','symlink-normal':'normal.txt','symlink-oisd':'oisd-small.txt','foreign-selected':'selected-filter','foreign-normal':'normal.txt','foreign-oisd':'oisd-small.txt','directory-selected':'selected-filter','directory-normal':'normal.txt','directory-oisd':'oisd-small.txt'}[receipt_state]
    target=c.parent/'ads'/leaf;target.parent.mkdir();foreign=foreign/'keep'
   if target.is_dir():target.rmdir()
   if receipt_state.startswith('symlink-'):target.symlink_to(foreign, target_is_directory=receipt_state in ('symlink-home','symlink-share','symlink-ads'))
   elif receipt_state.startswith('foreign-'):target.write_text('external-rule')
   else:target.mkdir()
   # Fake ads fetch creates new verified content, as the real staged installer does.
   script=(pkg/'vward-linux').read_text().replace('ads) if', 'ads) if [ "$2" = fetch ]; then mkdir -p "${VWARD_CONFIG%/*}/ads"; echo verified > "${VWARD_CONFIG%/*}/ads/pro.txt"; fi; if')
   (pkg/'vward-linux').write_text(script)
   (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','router-prepare.sh','PACKAGE-ID')))
   r=run()
   assert r.returncode!=0 and not marker.exists() and not v.exists() and not c.exists(),(mode,receipt_state,r.stdout,r.stderr)
   assert (p/'foreign/keep').read_text()=='external-data' and not calls.read_text()
   if receipt_state.startswith('symlink-'):assert target.is_symlink()
   elif receipt_state.startswith('foreign-'):assert target.read_text()=='external-rule'
   else:assert target.is_dir()
   print('LIFECYCLE',mode,receipt_state,'PASS',flush=True)
print('LIFECYCLE_SYMLINKS 38/38')
