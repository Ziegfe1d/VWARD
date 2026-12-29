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
 description VWARD
 ip address 198.18.0.1 255.255.255.252
 security-level public
 ip tcp adjust-mss pmtu
 up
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
  e=dict(os.environ,VWARD_NDMC=str(n),MOCK_CONFIG=str(p/'config'),MOCK_LOG=str(p/'log'),VWARD_PREPARE_STATE=str(p/'pending'),VWARD_ALLOW_SAVE_CURRENT='1')
  r=subprocess.run(['sh',str(root/'router-prepare.sh')],env=e,capture_output=True,text=True)
  return r, (p/'log').read_text() if (p/'log').exists() else ''
# Static ACK-only fixture must not imply successful installation. The
# stateful full install/interruption tests are native_recovery_matrix.py.
r,log=run(base)
assert r.returncode!=0,(r.stderr,r.stdout)
assert 'interface OpkgTun0' in log.splitlines() and 'copy running-config startup-config' not in log.splitlines(),log
assert 'no ' not in log and 'object-group fqdn existing' not in log
r,log=run(existing)
assert r.returncode==0,(r.stderr,r.stdout)
assert log.splitlines()==['show running-config'],log
r,log=run(existing.replace('RU_Segment ISP','RU_Segment OpkgTun0'))
assert r.returncode!=0 and log.splitlines()==['show running-config'],log
r,log=run(existing.replace(' ip address 198.18.0.1 255.255.255.252\n',''))
assert r.returncode!=0 and log.splitlines()==['show running-config'],log
r,log=run(existing.replace(' description VWARD\n',' description User\n').replace(' ip address 198.18.0.1 255.255.255.252',' ip address 198.18.0.5 255.255.255.252'))
assert r.returncode==0 and log.splitlines()==['show running-config'],log
r,log=run(existing.replace(' ip address 198.18.0.1 255.255.255.252',' ip address 198.18.0.1 255.255.255.252\n down'))
assert r.returncode!=0 and log.splitlines()==['show running-config'],log
print('router preparation: clean/existing/conflict/partial-hold/custom-preserved/down-hold PASS')
