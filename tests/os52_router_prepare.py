#!/usr/bin/env python3
import os,pathlib,subprocess,tempfile,sys
script=pathlib.Path(sys.argv[1]) if len(sys.argv)>1 else pathlib.Path(__file__).parent.parent/'router-prepare.sh'
base='''!
interface OpkgTun0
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
!
'''
def run(raw):
 with tempfile.TemporaryDirectory() as d:
  p=pathlib.Path(d);(p/'state').write_text(raw); n=p/'ndmc';n.write_text('#!/bin/sh\nprintf "%s\\n" "$2" >> "$MOCK_LOG"\nif [ "$2" = "show running-config" ]; then cat "$MOCK_CONFIG"; fi\n');n.chmod(0o700)
  r=subprocess.run(['sh',str(script)],env=dict(os.environ,VWARD_NDMC=str(n),MOCK_LOG=str(p/'log'),MOCK_CONFIG=str(p/'state'),VWARD_PREPARE_STATE=str(p/'pending'),VWARD_ALLOW_SAVE_CURRENT='1'),capture_output=True,text=True)
  return r.returncode,(p/'log').read_text().splitlines()
reads=['show running-config']; cases=0
for extra in ['ip policy MyPolicy\n    dns-proxy\n        route object-group Auto_Domains OpkgTun0 auto\n!\n','ip policy MyPolicy\n    dns-proxy route object-group Auto_Domains ISP auto reject\n!\n','ip policy MyPolicy dns-proxy route object-group Auto_Domains ISP auto\n!\n','ip hotspot filter profile test object-group RU_Segment\n!\n']:
 for raw in [base+extra,base.replace('    route object-group Auto_Domains OpkgTun0 auto\n','')+extra]:
  rc,c=run(raw);assert rc!=0 and c==reads,(extra,rc,c);cases+=1
for raw in [base.replace('    https upstream https://dns.google','    route rule 0 disable\n    https upstream https://dns.google'),base.replace('    https upstream https://dns.google','    route rule 1 order 0\n    https upstream https://dns.google'),base.replace('Auto_Domains OpkgTun0 auto','Auto_Domains OpkgTun0 auto disable'),base.replace('object-group fqdn Auto_Domains','object-group fqdn auto_domains'),'',base.replace('    route object-group Auto_Domains OpkgTun0 auto','    route object-group Auto_Domains OpkgTun0 auto\n    route object-group Auto_Domains ISP auto')]:
 rc,c=run(raw);assert rc!=0 and c==reads,(raw,rc,c);cases+=1
# Unrelated policy group does not disable global setup; nested DoH must not satisfy global existence.
extra='ip policy Guest\n    dns-proxy\n        route object-group Another ISP auto\n        https upstream https://dns.google/dns-query dnsm\n!\n'
rc,c=run(base+extra);assert rc==0 and c==reads,c;cases+=1
rc,c=run(base.replace('    https upstream https://dns.google/dns-query dnsm\n','')+extra);assert rc!=0 and 'dns-proxy https upstream https://dns.google/dns-query' in c and 'copy running-config startup-config' not in c,c;cases+=1
raw=base.rsplit('!\n',1)[0]; rc,c=run(raw); assert rc!=0 and c==reads,(rc,c); cases+=1
print(f'OS5.2 scoped/disabled/duplicate/unreadable/DoH bootstrap model: {cases}/{cases} PASS')
