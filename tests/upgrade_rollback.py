#!/usr/bin/env python3
"""Isolated ordinary-error rollback: previous installed files and service intent."""
import hashlib,os,pathlib,subprocess,tempfile
D=pathlib.Path(__file__).resolve().parents[1]
for failed in ('replace-init','start','vpn','ads','foreign-init','stopped-start','migrate','ads-disabled','vpn-only'):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td); opt=p/'opt';pkg=p/'pkg';pkg.mkdir();rt=p/'runtime';rt.mkdir()
  for d in ('bin','etc/vward-v1/ads','etc/init.d','share/vward-v1'):(opt/d).mkdir(parents=True,exist_ok=True)
  c=opt/'etc/vward-v1/config.json';c.write_text('{"country":"DE"}')
  (opt/'etc/vward-v1/ads/enabled').write_text('1')
  sock=rt/'control.sock'
  if failed!='stopped-start':sock.write_text('old')
  log=p/'calls';log.write_text('')
  def exe(ver):
   return f'''#!/bin/sh
echo "{ver}:$*" >> "$CALLS"
case "$1" in
version) echo "VWARD {ver}";;
components) if [ "$FAIL" = vpn-only ];then echo vpn;else echo all;fi;;
stop) rm -f "$SOCKET";;
start) [ "{ver}:$FAIL" != "1.0.25:start" ] || exit 1; echo "{ver}" > "$SOCKET";;
status) if [ ! -e "$SOCKET" ]; then echo "VWARD не запущен"; elif [ "{ver}:$FAIL" = "1.0.25:vpn" ]; then echo "VWARD {ver} | fixture | VPN=false"; else echo "VWARD {ver} | fixture | VPN=true"; fi;;
ads) [ "{ver}:$2:$FAIL" != "1.0.25:resume:ads" ] || exit 1; if [ "$2" = migrate ]; then [ ! -e "$MARKER" ] || exit 90; [ "$FAIL" != migrate ] || exit 91; fi;;
esac
'''
  v=opt/'bin/vward';v.write_text(exe('1.0.13'));v.chmod(0o755)
  (pkg/'vward-linux').write_text(exe('1.0.25'));(pkg/'vward-linux').chmod(0o755)
  x=opt/'bin/xray';x.write_bytes(b'unchanged-xray');x.chmod(0o755);(pkg/'xray').write_bytes(x.read_bytes())
  init=opt/'etc/init.d/S95vward1';init.write_text('#!/bin/sh\n# old\n');init.chmod(0o755)
  (pkg/'S95vward1').write_text('#!/bin/sh\n# new\n');(pkg/'S95vward1').chmod(0o755)
  h=opt/'share/vward-v1/hardware-probe.sh';h.write_text('#!/bin/sh\n# old probe\n');h.chmod(0o755)
  (pkg/'hardware-probe.sh').write_text('#!/bin/sh\necho mipsle-softfloat\n');(pkg/'hardware-probe.sh').chmod(0o755)
  (pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
  (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','PACKAGE-ID')))
  before={z:z.read_bytes() for z in (v,init,h,c,x)};ino=x.stat().st_ino
  script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
  script=script.replace('replace(){','replace(){\n  if [ "$FAIL" = replace-init ] && [ "$1" = S95vward1 ]; then return 99; fi\n  if [ "$FAIL" = foreign-init ] && [ "$1" = S95vward1 ]; then printf "# foreign edit\\n" > "$2"; return 99; fi')
  script=script.replace('c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e',hashlib.sha256(init.read_bytes()).hexdigest()).replace('3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56',hashlib.sha256(h.read_bytes()).hexdigest())
  (pkg/'install.sh').write_text(script)
  if failed=='ads-disabled':(opt/'etc/vward-v1/ads/enabled').unlink()
  env=dict(os.environ,CALLS=str(log),SOCKET=str(sock),MARKER=str(c.parent/'upgrade.pending'),FAIL="start" if failed=="stopped-start" else failed)
  r=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=env)
  if failed in ('migrate','ads-disabled','vpn-only'):
   assert r.returncode==0 and v.read_bytes()==(pkg/'vward-linux').read_bytes() and c.read_bytes()==before[c] and x.stat().st_ino==ino,(failed,r.stdout,r.stderr)
   assert ('1.0.25:ads migrate --apply' in log.read_text()) == (failed=='migrate'),log.read_text()
   if failed=='migrate':assert 'миграция ADS не подтверждена' in r.stderr and '1.0.13:ads resume' not in log.read_text(),(r.stderr,log.read_text())
   assert not (c.parent/'upgrade.pending').exists()
   print(failed,'PASS post-commit migration scope');continue
  if failed=='stopped-start':
   assert r.returncode==0 and not sock.exists() and '1.0.25:start' not in log.read_text() and c.read_bytes()==before[c] and x.stat().st_ino==ino,(failed,r.stdout,r.stderr)
   print(failed,'PASS stopped VPN preserved (no start on upgrade)');continue
  assert r.returncode!=0,(failed,r.stdout,r.stderr)
  if failed=='foreign-init':
   assert init.read_text()=='# foreign edit\n' and v.read_bytes()==before[v] and x.stat().st_ino==ino and c.read_bytes()==before[c]
   assert list((opt/'etc/vward-v1').glob('.upgrade-backup.*')) and 'Автовосстановление не подтверждено' in r.stderr
   print(failed,'PASS foreign state untouched, backup kept')
   continue
  assert all(z.read_bytes()==b for z,b in before.items()),(failed,r.stdout,r.stderr)
  if failed=='stopped-start':
   assert not sock.exists() and '1.0.13:start' not in log.read_text(),(failed,log.read_text())
  else:
   assert sock.read_text().strip()=='1.0.13',(failed,log.read_text())
  assert x.stat().st_ino==ino and '1.0.13:ads resume' in log.read_text()
  assert not list((opt/'etc/vward-v1').glob('.upgrade-backup.*'))
  print(failed,'PASS old binary, init, probe, service intent, config and shared Xray preserved')
