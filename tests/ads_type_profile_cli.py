#!/usr/bin/env python3
"""Actual binary CLI with isolated, read-only mocked Keenetic. No listeners or router writes."""
import json,os,pathlib,subprocess,sys,tempfile
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=str(pathlib.Path(sys.argv[1]).resolve());prefix=sys.argv[2:]
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);cfg=p/'config.json';ndm=p/'ndmc';native=p/'native';calls=p/'calls'
 ndm.write_text('#!/bin/sh\necho "$2" >> "$MOCK_CALLS"\n[ "$2" = "show running-config" ] || exit 9\ncat "$MOCK_NATIVE"\n');ndm.chmod(0o700)
 env=dict(os.environ,VWARD_CONFIG=str(cfg),MOCK_CALLS=str(calls),MOCK_NATIVE=str(native))
 config=dict(components='ads',lan='fixture-lan',router_dns='192.0.2.1',runtime=str(p/'runtime'),ndmc=str(ndm));cfg.write_text(json.dumps(config))
 base='!\nsystem\n!\ndns-proxy\n filter engine public\n filter profile VWARD_ADS description VWARD ADS BASE\n filter profile VWARD_ADS dns53 upstream 192.0.2.1:15353\n filter profile VWARD_ADS_HONOR description VWARD ADS HONOR\n filter profile VWARD_ADS_HONOR dns53 upstream 192.0.2.1:15354\n filter assign interface profile Home VWARD_ADS\n'
 tv=' filter profile VWARD_ADS_TV description VWARD ADS TV\n filter profile VWARD_ADS_TV dns53 upstream 192.0.2.1:15358\n'
 foreign=' filter profile Foreign description Foreign\n filter profile Foreign dns53 upstream 192.0.2.1:15359\n filter assign host profile 02:00:00:00:00:01 Foreign\n'
 native.write_text(base+tv+foreign+'!\n');count=0
 def run(args,code,needle):
  global count
  snapshot=native.read_bytes();before=cfg.read_bytes();calls.write_text('')
  r=subprocess.run([*prefix,binary,*args],env=env,capture_output=True,text=True,timeout=30)
  assert r.returncode==code and needle in r.stdout+r.stderr,(args,r.returncode,r.stdout,r.stderr)
  assert native.read_bytes()==snapshot and cfg.read_bytes()==before and all(x=='show running-config' for x in calls.read_text().splitlines()),args
  count+=1;print(' '.join(args),'PASS',r.returncode)
  return r.stdout
 out=run(['ads','profile','list'],0,'tv | тип устройства | порт 15358 | совпадает по настройке, владение неизвестно')
 for x in ('base | универсальный | порт 15353','mobile | тип устройства | порт 15359','iot | тип устройства, BASE + локальные точные правила | порт 15360','honor | legacy (совместимость) | порт 15354','tcl | legacy (совместимость) | порт 15355','samsung | legacy (совместимость) | порт 15356','lg | legacy (совместимость) | порт 15357','Штатных DNS-профилей Keenetic: 4/8'):
  assert x in out,x
 assert '02:00:00:00:00:01' not in out
 run(['ads','profile','tv'],1,'владение профилем типа ADS не подтверждено')
 run(['ads','profile','mobile'],1,'сторонний DNS-профиль использует порт')
 run(['ads','profile','remove','tv'],1,'владение DNS-профилем не подтверждено')
 run(['ads','device','02:00:00:00:00:01','iot'],1,'у устройства уже выбран другой DNS-профиль')
 own={'Schema':1,'Profiles':{'VWARD_ADS_TV':['filter profile VWARD_ADS_TV description VWARD ADS TV','filter profile VWARD_ADS_TV dns53 upstream 192.0.2.1:15358']},'Assignments':[]}
 (p/'ads-owned.json').write_text(json.dumps(own));run(['ads','profile','list'],0,'tv | тип устройства | порт 15358 | профиль настроен')
 config.update(components='vpn',subscription='https://example.invalid/sub',wan='fixture-wan');cfg.write_text(json.dumps(config));run(['ads','profile','list'],1,'ADS не установлен')
 print('ADS_TYPE_PROFILE_CLI',count,'PASS, native/config unchanged')
