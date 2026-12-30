#!/usr/bin/env python3
"""Compiled CLI IoT local rules validation, no native or external requests."""
import json,os,pathlib,subprocess,sys,tempfile
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=str(pathlib.Path(sys.argv[1]).resolve()); count=0
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); cfg=p/'config.json'; ads=p/'ads'; ads.mkdir(); rules=ads/'iot.rules'; calls=p/'calls'; ndm=p/'ndm'
 ndm.write_text('#!/bin/sh\necho called > "$NDM_CALLS"\nexit 9\n');ndm.chmod(0o700)
 cfg.write_text(json.dumps(dict(components='ads',lan='fixture-lan',router_dns='192.0.2.1',ndmc=str(ndm),runtime=str(p/'runtime'))));env=dict(os.environ,VWARD_CONFIG=str(cfg),NDM_CALLS=str(calls))
 def run(args,ok,needle):
  global count
  before=cfg.read_bytes(); snap=rules.lstat() if rules.is_symlink() or rules.exists() else None
  r=subprocess.run([binary,'ads',*args],capture_output=True,env=env,text=True,timeout=5)
  assert (r.returncode==0)==ok and needle in r.stdout+r.stderr,(r.returncode,r.stdout,r.stderr)
  assert 'telemetry.device.invalid' not in r.stdout+r.stderr and cfg.read_bytes()==before and not calls.exists()
  if snap:assert rules.lstat().st_ino==snap.st_ino
  count+=1
 run(['iot-rules','check'], True,'отсутствует')
 rules.write_text('block exact telemetry.device.invalid\n');rules.chmod(0o600)
 run(['iot-rules','check'],True,'проверен')
 run(['iot-rules','wrong'],False,'iot-rules check')
 rules.chmod(0o644);run(['iot-rules','check'],False,'0600');rules.chmod(0o600)
 rules.write_text('block suffix telemetry.device.invalid\n');run(['iot-rules','check'],False,'точных правил')
 # fetch verifies the staged rule file before any base download/network use
 run(['fetch'],False,'точных правил')
 rules.unlink();target=p/'target';target.write_text('block exact telemetry.device.invalid\n');target.chmod(0o600);rules.symlink_to(target)
 run(['iot-rules','check'],False,'iot.rules: неверный файл')
 print(f'IOT_RULES_CLI {count}/{count} PASS; no native calls, config writes or rule hostnames printed')
