#!/usr/bin/env python3
"""Stand only: preserve config, Xray and router settings in 1.0.6 -> 1.0.7 upgrade."""
import hashlib,pathlib,subprocess,tempfile,os
D=pathlib.Path(__file__).resolve().parents[1]
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); opt=p/'opt'; pkg=p/'pkg';pkg.mkdir()
 (opt/'bin').mkdir(parents=True);(opt/'etc/vward-v1').mkdir(parents=True);(opt/'etc/init.d').mkdir(parents=True)
 cfg=opt/'etc/vward-v1/config.json';cfg.write_text('{"country":"DE","auto_group":"Auto_Domains"}\n');old=cfg.read_bytes()
 def binary(ver):return f'#!/bin/sh\ncase "$1" in\nversion) echo "VWARD {ver}";;\nstart) echo started;;\nstatus) echo "VWARD {ver} | страна=DE | сервер=fixture | VPN=true";;\nstop) echo stopped;;\nads) printf "%s:%s\\n" "{ver}" "$2" >> "$ADS_CALLS";;\nesac\n'
 v=opt/'bin/vward';v.write_text(binary('1.0.6'));v.chmod(0o755)
 vnew=pkg/'vward-linux-mipsle';vnew.write_text(binary('1.0.7'));vnew.chmod(0o755)
 x=opt/'bin/xray';x.write_bytes(b'unchanged-xray');x.chmod(0o755);(pkg/'xray').write_bytes(x.read_bytes());ino=x.stat().st_ino
 init=opt/'etc/init.d/S95vward1';init.write_text('#!/bin/sh\n');init.chmod(0o755);(pkg/'S95vward1').write_bytes((D/'S95vward1').read_bytes())
 (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux-mipsle','xray')))
 (pkg/'router-prepare.sh').write_text('#!/bin/sh\necho unexpected >&2; exit 99\n')
 script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(p/'runtime')+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0')
 (pkg/'install.sh').write_text(script)
 calls=p/'ads-calls';calls.write_text(''); env=dict(os.environ,ADS_CALLS=str(calls))
 for i in range(2):
  out=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=env);assert out.returncode==0,(out.stdout,out.stderr);assert 'VWARD 1.0.7 |' in out.stdout;assert cfg.read_bytes()==old;assert x.stat().st_ino==ino;assert x.read_bytes()==b'unchanged-xray';assert v.read_bytes()==vnew.read_bytes();assert calls.read_text().splitlines()==['1.0.7:resume']*(i+1),calls.read_text();print('Upgrade' if i==0 else 'Repeat','PASS')
