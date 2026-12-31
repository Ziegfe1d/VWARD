#!/usr/bin/env python3
"""Actual shell installer isolated path seams, failed init replacement after updated binary."""
import hashlib,pathlib,subprocess,tempfile,os,sys
D=pathlib.Path(sys.argv[1]).resolve();expect_fixed=sys.argv[2]=='fixed'
shell=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); opt=p/'opt'; pkg=p/'pkg';pkg.mkdir()
 (opt/'bin').mkdir(parents=True);(opt/'etc/vward-v1').mkdir(parents=True);(opt/'etc/init.d').mkdir(parents=True)
 cfg=opt/'etc/vward-v1/config.json';cfg.write_text('{"country":"DE","auto_group":"Auto_Domains"}\n');old=cfg.read_bytes()
 def binary(ver, marker):return f'#!/bin/sh\n# {marker}\ncase "$1" in\nversion) echo "VWARD {ver}";;\ncomponents) echo all;;\nstart) echo started;;\nstatus) echo "VWARD {ver} | страна=DE | сервер=fixture | VPN=true";;\nstop) echo stopped;;\nads) echo resumed;;\nesac\n'
 v=opt/'bin/vward';v.write_text(binary('1.0.2','old'));v.chmod(0o755)
 vnew=pkg/'vward-linux';vnew.write_text(binary('1.0.25','new'));vnew.chmod(0o755)
 x=opt/'bin/xray';x.write_bytes(b'unchanged-xray');x.chmod(0o755);(pkg/'xray').write_bytes(x.read_bytes());ino=x.stat().st_ino
 init=opt/'etc/init.d/S95vward1';different=b'#!/bin/sh\nexec /opt/bin/vward "$1"\n';init.write_bytes(different);init.chmod(0o755);(pkg/'S95vward1').write_bytes((D/'S95vward1').read_bytes())
 (pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n');(pkg/'hardware-probe.sh').write_text('#!/bin/sh\necho mipsle-softfloat\n')
 (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','hardware-probe.sh','PACKAGE-ID','S95vward1')))
 (pkg/'router-prepare.sh').write_text('#!/bin/sh\necho unexpected >&2; exit 99\n')
 script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(p/'runtime')+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0')
 script=script.replace('replace(){','replace(){\n  if [ "$FAIL_INIT" = yes ] && [ "$2" = "$I" ]; then return 99; fi')
 script=script.replace('c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e',hashlib.sha256(init.read_bytes()).hexdigest())
 (pkg/'install.sh').write_text(script)
 def run(fail='no'):
  return subprocess.run(shell+[str(pkg/'install.sh')],capture_output=True,text=True,env=dict(os.environ,FAIL_INIT=fail))
 r=run('yes');assert r.returncode!=0 and b'# old' in v.read_bytes() and init.read_bytes()==different,(r.stdout,r.stderr)
 print('Ordinary replacement failure: previous files restored',r.returncode)
 # Model an actual uncatchable interruption independently (new binary, old init).
 v.write_bytes(vnew.read_bytes())
 print('Simulated interruption state: new binary, old init')
 r=run();assert r.returncode==0,(r.stdout,r.stderr)
 assert (init.read_bytes()==(pkg/'S95vward1').read_bytes())==expect_fixed,(r.stdout,r.stderr)
 assert cfg.read_bytes()==old and x.stat().st_ino==ino
 print('Repeat after interruption:', 'GREEN exact init repaired' if expect_fixed else 'RED success despite old init')
 v.write_text(binary('1.0.25','wrong same version bytes'))
 r=run();assert r.returncode==0 and (v.read_bytes()==vnew.read_bytes())==expect_fixed
 print('Wrong same-version binary:', 'GREEN repaired exact content' if expect_fixed else 'RED success despite mismatched binary')
 if expect_fixed:
  vi=v.stat().st_ino;ii=init.stat().st_ino
  r=run();assert r.returncode==0 and v.stat().st_ino==vi and init.stat().st_ino==ii
  print('Identical repeat: GREEN preserved binary/init')
 v.write_text(binary('2.0.0','foreign'));before=v.read_bytes()
 r=run();assert r.returncode!=0 and v.read_bytes()==before and cfg.read_bytes()==old and x.stat().st_ino==ino
 print('Unknown version: refused')
