#!/usr/bin/env python3
import os, pathlib, subprocess, tempfile
root=pathlib.Path(__file__).resolve().parent.parent
fake='''#!/bin/sh
printf '%s\\n' "$2" >> "$MOCK_LOG"
if [ "$2" = 'show running-config' ]; then cat "$MOCK_CONFIG"; fi
exit 0
'''
base='''!
object-group fqdn existing
 include youtube.com
!
dns-proxy
 route object-group existing OpkgTun0 auto
!\n'''
existing='''interface OpkgTun0
 ip address 198.18.0.1 255.255.255.252
!
object-group fqdn Auto_Domains
 include example.net
!
object-group fqdn RU_Segment
 include ru
 include xn--p1ai
!
dns-proxy
 route object-group Auto_Domains OpkgTun0 auto
 route object-group RU_Segment ISP auto
 https upstream https://dns.google/dns-query dnsm
 https upstream https://cloudflare-dns.com/dns-query dnsm
!\n'''
def run(cfg):
 with tempfile.TemporaryDirectory() as d:
  p=pathlib.Path(d); n=p/'ndmc'; n.write_text(fake);n.chmod(0o700)
  (p/'config').write_text(cfg)
  e=dict(os.environ,VWARD_NDMC=str(n),MOCK_CONFIG=str(p/'config'),MOCK_LOG=str(p/'log'))
  r=subprocess.run(['sh',str(root/'router-prepare.sh')],env=e,capture_output=True,text=True)
  return r, (p/'log').read_text() if (p/'log').exists() else ''
r,log=run(base)
assert r.returncode==0,(r.stderr,r.stdout)
for c in ['interface OpkgTun0','interface OpkgTun0 ip address 198.18.0.1 255.255.255.252','object-group fqdn RU_Segment include ru','object-group fqdn RU_Segment include xn--p1ai','dns-proxy route object-group RU_Segment ISP auto','dns-proxy route object-group Auto_Domains OpkgTun0 auto','dns-proxy https upstream https://dns.google/dns-query','dns-proxy https upstream https://cloudflare-dns.com/dns-query','system configuration save']:
 assert c in log.splitlines(),c
assert 'no ' not in log and 'object-group fqdn existing' not in log
r,log=run(existing)
assert r.returncode==0,(r.stderr,r.stdout)
assert log.splitlines()==['show running-config'],log
r,log=run(existing.replace('RU_Segment ISP','RU_Segment OpkgTun0'))
assert r.returncode!=0 and log.splitlines()==['show running-config'],log
r,log=run(existing.replace(' ip address 198.18.0.1 255.255.255.252\n',''))
assert r.returncode!=0 and log.splitlines()==['show running-config'],log
r,log=run(existing.replace(' ip address 198.18.0.1 255.255.255.252',' ip address 198.18.0.5 255.255.255.252'))
assert r.returncode==0 and log.splitlines()==['show running-config'],log
r,log=run(existing.replace(' ip address 198.18.0.1 255.255.255.252',' ip address 198.18.0.1 255.255.255.252\n down'))
assert r.returncode!=0 and log.splitlines()==['show running-config'],log
print('router preparation: clean/existing/conflict/partial-hold/custom-preserved/down-hold PASS')
