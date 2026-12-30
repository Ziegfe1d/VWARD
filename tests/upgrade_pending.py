#!/usr/bin/env python3
"""Mocked native runtime, actual installer shell, isolated legacy upgrade window."""
import hashlib,json,os,pathlib,subprocess,tempfile,time
D=pathlib.Path(__file__).resolve().parents[1]
for scenario in ('active-success','stopped-success','confirmed-rollback','uncertain-rollback','stale-marker','held-lock','interrupted'):
 with tempfile.TemporaryDirectory() as td:
  root=pathlib.Path(td);opt=root/'opt';pkg=root/'pkg';pkg.mkdir();rt=root/'runtime';rt.mkdir()
  for d in ('bin','etc/vward-v1/ads','etc/init.d','share/vward-v1','tmp'):(opt/d).mkdir(parents=True,exist_ok=True)
  cfg=opt/'etc/vward-v1/config.json';cfg.write_text(json.dumps({'country':'DE','subscription':'https://fixture.invalid/sub','wan':'eth3','lan':'br0','router_dns':'192.168.9.1','auto_group':'Auto_Domains','unknown':{'keep':True}}));cfg_before=cfg.read_bytes()
  owned=cfg.parent/'ip-owned-meta.json';owned.write_text(json.dumps({'Schema':1,'Tunnel':'OpkgTun0','Owned':[f'13.2.{i}.0/24' for i in range(81)],'Pending':False}));owned_before=owned.read_bytes()
  marker=cfg.parent/'upgrade.pending';(cfg.parent/'ads/enabled').write_text('1\n');calls=root/'calls';calls.write_text('');sock=rt/'control.sock'
  if scenario!='stopped-success':sock.write_text('old')
  if scenario=='stale-marker':marker.write_text('upgrade-in-progress\n')
  if scenario=='held-lock':(opt/'tmp/vward-install.lock').mkdir()
  def fake(tag):return f'''#!/bin/sh
set -eu
printf '%s\\n' '{tag}:'"$*" >> "$CALLS"
case "$1" in
 version) echo 'VWARD 1.0.22';;
 components) echo all;;
 status) if [ -e "$SOCKET" ]; then echo 'VWARD 1.0.22 | fixture | VPN=true';else echo 'VWARD не запущен';fi;;
 start|stop) [ "$(cat "$MARKER")" = upgrade-in-progress ] || exit 71; if [ "$1" = start ];then echo {tag} > "$SOCKET";else if [ "$SCENARIO" = interrupted ];then touch "$READY";sleep 1;fi; rm -f "$SOCKET";fi;;
 ads) case "$2" in prefetch) :;; resume) [ "$(cat "$MARKER")" = upgrade-in-progress ] || exit 72; if [ "$SCENARIO" = uncertain-rollback ] || [ "$SCENARIO:{tag}" = confirmed-rollback:new ];then exit 73;fi;; *) exit 74;; esac;;
 *) exit 75;;
esac
'''
  def put(p,data):p.write_bytes(data if isinstance(data,bytes) else data.encode());p.chmod(0o755)
  v=opt/'bin/vward';put(v,fake('old'));old_v=v.read_bytes();put(pkg/'vward-linux',fake('new'));x=opt/'bin/xray';put(x,b'fixture-xray');(pkg/'xray').write_bytes(x.read_bytes());ino=x.stat().st_ino
  i=opt/'etc/init.d/S95vward1';put(i,'#!/bin/sh\n# old init\n');h=opt/'share/vward-v1/hardware-probe.sh';put(h,'#!/bin/sh\n# old probe\n');put(pkg/'S95vward1',(D/'S95vward1').read_bytes());put(pkg/'hardware-probe.sh','#!/bin/sh\necho mipsle-softfloat\n');put(pkg/'router-prepare.sh','#!/bin/sh\nexit 99\n');(pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
  names=('vward-linux','xray','S95vward1','hardware-probe.sh','router-prepare.sh','PACKAGE-ID');(pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in names))
  script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
  script=script.replace('c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e',hashlib.sha256(i.read_bytes()).hexdigest()).replace('3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56',hashlib.sha256(h.read_bytes()).hexdigest());(pkg/'install.sh').write_text(script)
  ready=root/'ready';env=dict(os.environ,CALLS=str(calls),SOCKET=str(sock),MARKER=str(marker),SCENARIO=scenario,READY=str(ready))
  if scenario=='interrupted':
   proc=subprocess.Popen(['sh',str(pkg/'install.sh')],stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,env=env)
   until=time.monotonic()+5
   while not ready.exists() and proc.poll() is None and time.monotonic()<until:time.sleep(.01)
   assert ready.exists() and marker.exists(),(calls.read_text(),proc.poll());proc.kill();out,err=proc.communicate(timeout=5)
   r=subprocess.CompletedProcess(proc.args,proc.returncode,out,err)
  else:r=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=env)
  trace=calls.read_text();assert cfg.read_bytes()==cfg_before and owned.read_bytes()==owned_before and x.stat().st_ino==ino,(scenario,trace,r.stdout,r.stderr)
  if scenario in ('active-success','stopped-success'):
   assert r.returncode==0 and not marker.exists() and v.read_bytes()==(pkg/'vward-linux').read_bytes(),(scenario,trace,r.stdout,r.stderr)
   assert ('old:stop' in trace and 'new:start' in trace)==(scenario=='active-success'),(scenario,trace)
  elif scenario=='confirmed-rollback':
   assert r.returncode!=0 and not marker.exists() and v.read_bytes()==old_v and sock.read_text().strip()=='old' and 'old:ads resume' in trace,(trace,r.stdout,r.stderr)
  elif scenario=='interrupted':
   assert r.returncode<0 and marker.exists() and list(cfg.parent.glob('.upgrade-backup.*')) and (opt/'tmp/vward-install.lock').exists(),(trace,r.stdout,r.stderr)
  elif scenario=='uncertain-rollback':
   assert r.returncode!=0 and marker.exists() and list(cfg.parent.glob('.upgrade-backup.*')) and 'Автовосстановление не подтверждено' in r.stderr,(trace,r.stdout,r.stderr)
   calls.write_text('');again=subprocess.run(['sh',str(pkg/'install.sh')],capture_output=True,text=True,env=env);assert again.returncode!=0 and not calls.read_text(),(again.stdout,again.stderr)
  else:
   assert r.returncode!=0 and not trace and v.read_bytes()==old_v,(scenario,trace,r.stdout,r.stderr)
  assert all(not x for x in ('router-prepare' in trace,'ads on' in trace,'system configuration save' in trace)),trace
  print(scenario,'PASS')
