#!/usr/bin/env python3
"""Stand only: preserve config, Xray and router settings in 1.0.26 -> 1.0.27 upgrade."""
import hashlib,pathlib,subprocess,tempfile,os
D=pathlib.Path(__file__).resolve().parents[1]
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); opt=p/'opt'; pkg=p/'pkg';pkg.mkdir()
 (opt/'bin').mkdir(parents=True);(opt/'etc/vward-v1').mkdir(parents=True);(opt/'etc/init.d').mkdir(parents=True)
 cfg=opt/'etc/vward-v1/config.json';cfg.write_text('{"country":"DE","auto_group":"Auto_Domains"}\n');old=cfg.read_bytes(); pending=cfg.parent/'catalog-domains.pending.json'; pending.write_text('{"Service":"roblox","Group":"Test","Plan":["rbxcdn.com"]}\n');pending_before=pending.read_bytes()
 def binary(ver):return f'#!/bin/sh\ncase "$1" in\nversion) echo "VWARD {ver}";;\ncomponents) echo all;;\nstart) echo started;;\nstatus) echo "VWARD {ver} | страна=DE | сервер=fixture | VPN=true";;\nstop) echo stopped;;\nads) if [ "$2" = prefetch ] && [ "$FAIL_PREFETCH" = yes ]; then exit 55; fi; printf "%s:%s\\n" "{ver}" "$2" >> "$ADS_CALLS";;\nesac\n'
 v=opt/'bin/vward';v.write_text(binary('1.0.26'));v.chmod(0o755)
 vnew=pkg/'vward-linux';vnew.write_text(binary('1.0.27'));vnew.chmod(0o755)
 x=opt/'bin/xray';x.write_bytes(b'unchanged-xray');x.chmod(0o755);(pkg/'xray').write_bytes(x.read_bytes());ino=x.stat().st_ino
 init=opt/'etc/init.d/S95vward1';init.write_text('#!/bin/sh\n');init.chmod(0o755);(pkg/'S95vward1').write_bytes((D/'S95vward1').read_bytes())
 (pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n');(pkg/'hardware-probe.sh').write_text('#!/bin/sh\necho mipsle-softfloat\n')
 (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','hardware-probe.sh','PACKAGE-ID')))
 (pkg/'router-prepare.sh').write_text('#!/bin/sh\necho unexpected >&2; exit 99\n')
 script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(p/'runtime')+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0')
 script=script.replace('c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e',hashlib.sha256(init.read_bytes()).hexdigest())
 (pkg/'install.sh').write_text(script)
 calls=p/'ads-calls';calls.write_text(''); env=dict(os.environ,ADS_CALLS=str(calls))
 adsdir=opt/'etc/vward-v1/ads';adsdir.mkdir();(adsdir/'enabled').write_text('1\n')
 iot=adsdir/'iot.rules';iot.write_text('block exact telemetry.device.invalid\n');iot.chmod(0o600);iot_before=(iot.read_bytes(),iot.stat().st_ino,iot.stat().st_mode)
 selected=adsdir/'selected-filter';selected.write_text('normal\n');selected.chmod(0o600)
 selected_cache=adsdir/'normal.txt';selected_cache.write_text('synthetic-staged-list\n');selected_cache.chmod(0o600)
 snapshots={x:(x.read_bytes(),x.stat().st_ino,x.stat().st_mode) for x in (iot,selected,selected_cache)}
 def iot_preserved():return all((x.read_bytes(),x.stat().st_ino,x.stat().st_mode)==before for x,before in snapshots.items())
 prior=v.read_bytes();oldinit=init.read_bytes()
 out=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=dict(env,FAIL_PREFETCH='yes'))
 assert out.returncode!=0 and v.read_bytes()==prior and init.read_bytes()==oldinit and cfg.read_bytes()==old and x.stat().st_ino==ino and not calls.read_text() and iot_preserved(),(out.stdout,out.stderr)
 print('Pro download refusal before update PASS')
 for i in range(2):
  out=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=env);assert out.returncode==0,(out.stdout,out.stderr);assert 'VWARD 1.0.27 |' in out.stdout;assert cfg.read_bytes()==old;assert pending.read_bytes()==pending_before;assert x.stat().st_ino==ino;assert x.read_bytes()==b'unchanged-xray';assert v.read_bytes()==vnew.read_bytes();assert iot_preserved();assert calls.read_text().splitlines()==['1.0.27:prefetch','1.0.27:resume','1.0.27:migrate']*(i+1),calls.read_text();print('Upgrade' if i==0 else 'Repeat','PASS')

 # Direct install of a self-consistent archive for another architecture is refused before replacing anything.
 (pkg/'PACKAGE-ID').write_text('arm64\n')
 (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','hardware-probe.sh','PACKAGE-ID')))
 before=v.read_bytes(); prior=calls.read_text(); out=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=env)
 assert out.returncode!=0 and 'Пакет другой архитектуры' in out.stderr and v.read_bytes()==before and calls.read_text()==prior and cfg.read_bytes()==old and x.stat().st_ino==ino,(out.stdout,out.stderr)
 assert pending.read_bytes()==pending_before and iot_preserved()
 print('Wrong architecture HOLD PASS; pending receipt preserved')
