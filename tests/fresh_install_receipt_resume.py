#!/usr/bin/env python3
"""Shell entry under actual BusyBox ash; fixture failure after files written, then retry."""
import hashlib, os,pathlib,subprocess,tempfile
D=pathlib.Path(__file__).resolve().parents[1]
SHELL=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
for mode,fault in [('vpn','start'),('ads','ads'),('all','ads'),('all','start')]:
 for receipt_state in ('absent','exact','mismatch','symlink','wrong-permission','fresh-foreign'):
  with tempfile.TemporaryDirectory() as td:
   p=pathlib.Path(td); opt=p/'opt'; pkg=p/'pkg'; rt=p/'runtime';pkg.mkdir();rt.mkdir()
   for d in ('bin','etc/init.d','etc/vward-v1','share/vward-v1'):(opt/d).mkdir(parents=True,exist_ok=True)
   c=opt/'etc/vward-v1/config.json'; marker=c.parent/'install.pending';receipt=c.parent/'install-owned';x=opt/'bin/xray';v=opt/'bin/vward';sock=rt/'control.sock'; calls=p/'calls';calls.write_text('')
   def put(path,data):
    path.write_bytes(data if isinstance(data,bytes) else data.encode());path.chmod(0o755)
   put(pkg/'vward-linux','''#!/bin/sh
printf '%s\\n' "$*" >> "$CALLS"
case "$1" in
 version) echo 'VWARD 1.0.23';;
 components) cat "${VWARD_CONFIG:-$CFG}";;
 setup) printf '%s\\n' "$3" > "${VWARD_CONFIG:-$CFG}";;
 start) [ "$FAULT" != 'start' ] || exit 44; echo started > "$SOCK";;
 status) echo 'VWARD 1.0.23 | fixture | VPN=true';;
 ads) if [ "$2" = on ]; then [ "$FAULT" != 'ads' ] || exit 45; fi;;
esac
''')
   put(pkg/'xray',b'exact-xray');put(pkg/'S95vward1',(D/'S95vward1').read_bytes());put(pkg/'hardware-probe.sh','#!/bin/sh\necho mipsle-softfloat\n');put(pkg/'router-prepare.sh','#!/bin/sh\necho "prepare:$*" >> "$CALLS"\n');(pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
   (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','router-prepare.sh','PACKAGE-ID')))
   script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
   (pkg/'install.sh').write_text(script)
   def run(fail=''):
    return subprocess.run(SHELL+[str(pkg/'install.sh'),'--components',mode],capture_output=True,text=True,env=dict(os.environ,FAULT=fail,CALLS=str(calls),CFG=str(c),SOCK=str(sock)),stdin=subprocess.DEVNULL)
   if receipt_state=='fresh-foreign':
    receipt.write_text('foreign\n');receipt.chmod(0o600)
    r=run(fault);assert r.returncode!=0 and not marker.exists() and not v.exists() and not c.exists() and not calls.read_text(),(mode,fault,r.stdout,r.stderr)
    print('FRESH',mode,fault,receipt_state,'PASS',flush=True);continue
   r=run(fault);assert r.returncode!=0 and marker.exists() and not receipt.exists() and v.exists(),(mode,fault,r.stdout,r.stderr)
   expected=(hashlib.sha256(x.read_bytes()).hexdigest() if mode!='ads' else '-')+'\n'
   if receipt_state=='exact':receipt.write_text(expected);receipt.chmod(0o600)
   elif receipt_state=='mismatch':receipt.write_text('foreign\n');receipt.chmod(0o600)
   elif receipt_state=='wrong-permission':receipt.write_text(expected);receipt.chmod(0o644)
   elif receipt_state=='symlink':
    foreign=p/'foreign';foreign.write_text(expected);receipt.symlink_to(foreign)
   r=run()
   if receipt_state in ('absent','exact'):
    assert r.returncode==0 and not marker.exists() and receipt.exists() and not receipt.is_symlink() and receipt.read_text()==expected and (receipt.stat().st_mode & 0o777)==0o600,(mode,fault,receipt_state,r.stdout,r.stderr,marker.exists(),receipt.exists())
   else:
    assert r.returncode!=0 and marker.exists(),(mode,fault,receipt_state,r.stdout,r.stderr)
    if receipt_state=='symlink':assert receipt.is_symlink() and foreign.read_text()==expected
    elif receipt_state=='wrong-permission':assert receipt.read_text()==expected and (receipt.stat().st_mode & 0o777)==0o644
    else:assert receipt.read_text()=='foreign\n'
   print('RESUME',mode,fault,receipt_state,'PASS',flush=True)
print('FRESH_INSTALL_RECEIPT_RESUME 24/24')
