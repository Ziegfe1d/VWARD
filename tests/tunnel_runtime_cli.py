#!/usr/bin/env python3
import json,os,pathlib,subprocess,sys,tempfile,time
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=pathlib.Path(sys.argv[1]).resolve(); baseline=len(sys.argv)>2 and sys.argv[2]=='baseline'
base='''!
interface OpkgTun0
    description "Existing tunnel from earlier VWARD"
    ip address 198.18.0.1 255.255.255.252
    security-level public
    ip tcp adjust-mss pmtu
    up
!
object-group fqdn Auto_Domains
 include example.invalid
!
dns-proxy
 route object-group Auto_Domains OpkgTun0 auto
!
'''
foreign='''interface Wireguard0
    ip address 198.18.0.2/32
    up
!
'''
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); config=p/'config'; ndmc=p/'ndmc'; raw=p/'native'; calls=p/'calls'; raw.write_text(base+foreign)
 config.write_text(json.dumps(dict(subscription='https://127.0.0.1:1',country='FI',wan='lo',lan='fixture-missing-lan',router_dns='127.0.0.1',native_tunnel='OpkgTun0',tunnel='opkgtun0',ndmc=str(ndmc),runtime=str(p/'runtime'),log=str(p/'runtime.log'),xray='/nonexistent',probe_port=17801,check_seconds=30,domain_seconds=5)))
 ndmc.write_text('#!/bin/sh\necho "$2" >> "$MOCK_CALLS"\n[ "$2" = "show running-config" ] || exit 9\ncat "$MOCK_NATIVE"\n');ndmc.chmod(0o700)
 env=dict(os.environ,VWARD_CONFIG=str(config),MOCK_CALLS=str(calls),MOCK_NATIVE=str(raw));
 def call(*args):return subprocess.run([str(binary),*args],env=env,capture_output=True,text=True,timeout=25)
 before=config.read_bytes();r=call('start');print('START_WITH_CONFLICT',r.returncode,r.stdout.strip(),r.stderr.strip(),flush=True)
 if baseline:
  # Baseline start falsely initiates before reading native config. Clean the
  # isolated child via its own control socket/lock; no host router I/O occurs.
  time.sleep(0.5); stopped=call('stop'); print('STOP_FIXTURE',stopped.returncode,stopped.stdout.strip(),stopped.stderr.strip(),flush=True)
  assert r.returncode==0 and (not calls.exists() or calls.read_text()=='') and config.read_bytes()==before, 'baseline did not reproduce unsafe start'
  print('RED: baseline start did not inspect foreign overlap',flush=True)
 else:
  assert r.returncode!=0 and calls.read_text().splitlines()==['show running-config'] and not (p/'runtime.log').exists() and config.read_bytes()==before, 'candidate launched/wrote despite explicit collision'
  calls.write_text('');r=call('tunnel','check');print('CHECK_WITH_CONFLICT',r.returncode,r.stdout.strip(),r.stderr.strip(),flush=True)
  assert r.returncode!=0 and calls.read_text().splitlines()==['show running-config'] and config.read_bytes()==before
  raw.write_text(base);calls.write_text('');r=call('tunnel','check');print('CHECK_LEGACY',r.returncode,r.stdout.strip(),r.stderr.strip(),flush=True)
  # Legacy identity warning is not an explicit conflict and is read-only.
  assert r.returncode in (0,1) and 'принадлежность' in (r.stdout+r.stderr) and calls.read_text().splitlines()==['show running-config'] and config.read_bytes()==before
  calls.write_text('');r=call('start');print('START_LEGACY',r.returncode,r.stdout.strip(),r.stderr.strip(),flush=True)
  time.sleep(0.5); stopped=call('stop'); print('STOP_FIXTURE',stopped.returncode,stopped.stdout.strip(),flush=True)
  assert r.returncode==0 and calls.read_text().splitlines()==['show running-config'] and config.read_bytes()==before
  raw.write_text(base.replace('"Existing tunnel from earlier VWARD"','VWARD'));calls.write_text('');r=call('tunnel','check');print('CHECK_CANONICAL',r.returncode,r.stdout.strip(),r.stderr.strip(),flush=True)
  assert r.returncode in (0,1) and ('неполна' in r.stderr if r.returncode==1 else 'конфликтов не обнаружено' in r.stdout) and calls.read_text().splitlines()==['show running-config'] and config.read_bytes()==before
  # Exact observed terminal trailer: canonical and conflicting snapshots
  # must produce the same diagnostic as their plain-text counterparts.
  canonical=base.replace('"Existing tunnel from earlier VWARD"','VWARD')
  for case,snapshot in [('canonical',canonical),('conflict',base+foreign)]:
   raw.write_text(snapshot);calls.write_text('');plain=call('tunnel','check')
   assert calls.read_text().splitlines()==['show running-config']
   raw.write_text(snapshot+'\x1b[K');calls.write_text('');framed=call('tunnel','check')
   assert (plain.returncode,plain.stdout,plain.stderr)==(framed.returncode,framed.stdout,framed.stderr),case
   assert calls.read_text().splitlines()==['show running-config'] and config.read_bytes()==before
   print('TRAILER',case,'PASS',flush=True)
  print('GREEN 7/7 CLI read-only/hold/legacy/trailer controls',flush=True)
