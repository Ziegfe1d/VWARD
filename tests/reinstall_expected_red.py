#!/usr/bin/env python3
"""Known lifecycle gap: actual installer entry after a simulated verified file retirement.
Diagnostic expected RED: not a passing reinstall test, no production changes.
The actual Go retirementFiles exact rename is separately covered by TestRetireRestoreLifecycle.
"""
import pathlib,tempfile,os,subprocess,hashlib
D=pathlib.Path(__file__).resolve().parents[1]
def fixture(mode):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td);opt=p/'opt';pkg=p/'pkg';pkg.mkdir();rt=p/'runtime';rt.mkdir()
  for d in ('bin','etc/init.d','etc/vward-v1','share/vward-v1'):(opt/d).mkdir(parents=True,exist_ok=True)
  c=opt/'etc/vward-v1/config.json';calls=p/'calls';calls.write_text('');sock=rt/'control.sock';enabled=opt/'etc/vward-v1/ads/enabled'
  def put(f,value):f.write_bytes(value if isinstance(value,bytes) else value.encode());f.chmod(0o755)
  put(pkg/'vward-linux','''#!/bin/sh
echo "$*" >> "$CALLS"
case "$1" in
version) echo "VWARD 1.0.19";;
components) cat "${VWARD_CONFIG:-$CFG}";;
setup) printf "%s\\n" "$3" > "${VWARD_CONFIG:-$CFG}";;
start) echo started > "$SOCKET";;
status) echo "VWARD 1.0.19 | fixture | VPN=true";;
ads) if [ "$2" = on ];then mkdir -p "${ADS%/*}";echo 1 > "$ADS";fi;;
esac
''')
  put(pkg/'xray',b'fixture-xray');put(pkg/'S95vward1',(D/'S95vward1').read_bytes());put(pkg/'hardware-probe.sh','#!/bin/sh\necho mipsle-softfloat\n');(pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
  put(pkg/'router-prepare.sh','#!/bin/sh\necho prepare >> "$CALLS"\n')
  (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','PACKAGE-ID','router-prepare.sh')))
  script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
  (pkg/'install.sh').write_text(script)
  env=dict(os.environ,CALLS=str(calls),CFG=str(c),SOCKET=str(sock),ADS=str(enabled))
  def run():return subprocess.run(['sh',str(pkg/'install.sh'),'--components',mode],capture_output=True,text=True,env=env)
  r=run();assert r.returncode==0,(mode,r.stdout,r.stderr)
  # Model the exact confirmed retirement outcome: only stock files moved,
  # native components removed, retained config/data and any Xray untouched.
  retired=c.parent/'retired';retired.mkdir();(retired/'state').write_text('VWARD files retired; configuration and native state retained\n')
  for path,name in [(opt/'bin/vward','vward'),(opt/'etc/init.d/S95vward1','S95vward1'),(opt/'share/vward-v1/hardware-probe.sh','hardware-probe.sh')]:path.rename(retired/name)
  sock.unlink(missing_ok=True);enabled.unlink(missing_ok=True)
  old={x.relative_to(opt):x.read_bytes() for x in opt.rglob('*') if x.is_file()};calls.write_text('')
  r=run()
  after={x.relative_to(opt):x.read_bytes() for x in opt.rglob('*') if x.is_file()}
  assert r.returncode!=0 and 'ранее выведенные из эксплуатации' in r.stderr and old==after and not calls.read_text(),(mode,r.stdout,r.stderr)
  print('EXPECTED_RED',mode,'fresh reinstall blocked by retained retirement marker; no prior state changed',repr(r.stderr.strip()))
for mode in ('vpn','ads','all'):fixture(mode)
print('REINSTALL_GAP 3/3 reproduced; NOT full lifecycle PASS')
