#!/usr/bin/env python3
"""Stateful native coexistence fixtures; no real NDM/network operations."""
import os, pathlib, subprocess, tempfile, json, sys
from native_recovery_matrix import mock
D=pathlib.Path(sys.argv[1]).resolve()
mock=mock.replace("return '\\n'.join(out)+'\\n'", "return '\\n'.join(out)+'\\n'+s.get('extra','')")
complete=['description VWARD','ip address 198.18.0.1 255.255.255.252','security-level public','ip tcp adjust-mss pmtu','up']
base_dns=['route object-group RU_Segment ISP auto','route object-group Auto_Domains OpkgTun0 auto','https upstream https://dns.google/dns-query','https upstream https://cloudflare-dns.com/dns-query']
base_groups={'RU_Segment':['ru','xn--p1ai'],'Auto_Domains':['example.net']}
initial='!\nsystem\n!\nobject-group fqdn Foreign\n include test.example\n!\n'

def fixture(name, extra='', tun=None, ready=False, hold=False):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td); n=p/'ndmc';n.write_text(mock);n.chmod(0o700)
  s=dict(tun=tun,groups=base_groups if ready else {},dns=base_dns if ready else [],extra=extra,saved='')
  state=p/'state';state.write_text(json.dumps(s));log=p/'calls';log.write_text('');pending=p/'pending'
  env=dict(os.environ,VWARD_NDMC=str(n),MOCK_STATE=str(state),MOCK_LOG=str(log),FAULT='',WHERE='',VWARD_PREPARE_STATE=str(pending))
  s['saved']=subprocess.check_output([str(n),'-c','show running-config'],env=env,text=True);state.write_text(json.dumps(s));before=state.read_bytes();log.write_text('')
  r=subprocess.run(['sh',str(D/'router-prepare.sh')],env=env,capture_output=True,text=True)
  calls=log.read_text().splitlines();result=json.loads(state.read_text())
  assert 'awk:' not in r.stderr,(name,r.stderr)
  if hold:
   assert r.returncode!=0 and calls==['show running-config'] and state.read_bytes()==before and not pending.exists(),(name,r.returncode,r.stdout,r.stderr,calls)
  elif ready:
   assert r.returncode==0 and calls==['show running-config'] and state.read_bytes()==before and not pending.exists(),(name,r.returncode,r.stdout,r.stderr,calls)
  else:
   assert r.returncode==0 and all(x in result['tun'] for x in complete) and result['extra']==extra and result['saved'].endswith(extra) and not pending.exists(),(name,r.returncode,r.stdout,r.stderr,calls)
   assert all(x.startswith(('show running-config','more running-config','more startup-config','interface OpkgTun0','object-group fqdn RU_Segment','object-group fqdn Auto_Domains','dns-proxy','copy running-config startup-config')) for x in calls),calls
  print(name,'HOLD' if hold else 'PASS',flush=True)

def iface(name,addr='10.88.0.1',mask='255.255.255.0',extra=''):
 return f'interface {name}\n    description "User tunnel"\n    ip address {addr} {mask}\n{extra}    up\n!\n'

def main():
 cases=[]
 for name in ['Wireguard0','OpenVPN0','SSTP0','PPTP0','L2TP0','IPIP0','Gre0','EoIP0','OpenConnect0','OpkgTun8','ZeroTier0','SSTPEthernet0','Proxy0','OpkgTap8','IKE0','XFRM0','TunnelSixInFour0','Clat0','MapT0','DsLite0','TunnelFourInSix0']:
  cases.append((f'{name}-before',dict(extra=iface(name))))
  cases.append((f'{name}-after',dict(extra=iface(name),tun=complete,ready=True)))
 cases.extend([
 ('foreign-custom-name-absent-auto',dict(tun=['description User Work','ip address 10.77.0.5 255.255.255.252','up'],hold=True)),
 ('foreign-custom-name-ready',dict(tun=['description User Work','ip address 10.77.0.5 255.255.255.252','up'],ready=True,hold=True)),
 ('case-alias',dict(extra=iface('opkgtun0'),hold=True)),
 ('duplicate-case-alias',dict(extra=iface('opkgtun0'),tun=complete,ready=True,hold=True)),
 ('same-exact-address',dict(extra=iface('Wireguard0','198.18.0.1','255.255.255.252'),hold=True)),
 ('same-subnet-other-host',dict(extra=iface('OpenVPN0','198.18.0.2','255.255.255.252'),hold=True)),
 ('covering-prefix',dict(extra=iface('Wireguard0','198.18.0.201','255.255.255.0'),hold=True)),
 ('host-prefix',dict(extra=iface('Wireguard0','198.18.0.2/32',''),hold=True)),
 ('nested-peer-allow-list',dict(extra=iface('Wireguard0',extra='    wireguard peer synthetic\n        allow-ips 10.10.0.0 255.255.0.0\n    !\n    wireguard peer synthetic2\n        allow-ips 198.18.0.0 255.254.0.0\n    !\n'),hold=True)),
 ('static-route-collision',dict(extra='ip route 198.18.0.0 255.255.255.0 Wireguard0\n!\n',hold=True)),
 ('static-host-route',dict(extra='ip route 198.18.0.2 Wireguard0\n!\n',hold=True)),
 ('policy-route-collision',dict(extra='ip policy Corporate\n    route 198.18.0.0 255.255.255.252 Wireguard0\n!\n',hold=True)),
 ('policy-route-inline',dict(extra='ip policy Corporate route 198.18.0.0 255.255.255.252 Wireguard0\n!\n',hold=True)),
 ('adjacent-prefix',dict(extra=iface('Wireguard0','198.18.0.5','255.255.255.252'))),
 ('default-peer-and-route',dict(extra=iface('Wireguard0',extra='    wireguard peer synthetic\n        allow-ips 0.0.0.0 0.0.0.0\n    !\n')+'ip route default Wireguard0\n!\n')),
 ('existing-owned-ready',dict(tun=complete,ready=True)),
 ('late-collision-after-ready',dict(extra=iface('Wireguard0','198.18.0.2','255.255.255.252'),tun=complete,ready=True,hold=True)),
 ('foreign-alias-collision',dict(extra=iface('Wireguard0',extra='    rename OpkgTun0\n'),hold=True)),
 ('foreign-alias-quoted-case',dict(extra=iface('Wireguard0',extra='    rename "opkgtun0"\n'),hold=True)),
 ('ip-alias-collision',dict(extra=iface('Wireguard0',extra='    ip alias 198.18.0.2/32\n'),hold=True)),
 ('sstp-pool-collision',dict(extra='sstp-server\n    pool-range 198.17.255.254 10\n!\n',hold=True)),
 ('sstp-pool-default-collision',dict(extra='sstp-server\n    pool-range 198.17.255.254\n!\n',hold=True)),
 ('pptp-pool-crossing',dict(extra='vpn-server\n    pool-range 198.17.255.254 10\n!\n',hold=True)),
 ('openconnect-pool-overlap',dict(extra='oc-server\n    pool-range 198.18.0.2 4\n!\n',hold=True)),
 ('sstp-static-ip',dict(extra='sstp-server\n    static-ip synthetic 198.18.0.2\n!\n',hold=True)),
 ('sstp-router-nonoverlap',dict(extra='sstp-server\n    pool-range 172.16.3.2 100\n!\n',tun=complete,ready=True)),
 ('l2tp-ipsec-range-crossing',dict(extra='crypto map Synthetic\n    l2tp-server range 198.17.255.254 198.18.0.2\n!\n',hold=True)),
 ('ike-range-overlap',dict(extra='crypto map Synthetic\n    virtual-ip range 198.18.0.2 8\n!\n',hold=True)),
 ('dhcp-pool-overlap',dict(extra='ip dhcp pool Synthetic\n    range 198.18.0.2 8\n!\n',hold=True)),
 ('desc-extra-foreign',dict(tun=['description VWARD other',*complete[1:]],hold=True)),
 ('desc-duplicate',dict(tun=[*complete,'description User'],hold=True)),
 ('policy-user-own-list',dict(extra='object-group fqdn Corporate\n    include corporate.example\n    include 2001:db8:4::/48\n!\nip policy Corp\n    dns-proxy\n        route object-group Corporate Wireguard0 auto reject\n!\n',tun=complete,ready=True)),
 ('own-route-mask',dict(extra='ip route 198.18.0.0 255.255.255.252 OpkgTun0 auto reject\n!\n',tun=complete,ready=True)),
 ('own-route-cidr',dict(extra='ip route 198.18.0.0/30 OpkgTun0\n!\n',tun=complete,ready=True)),
 ('own-route-gateway',dict(extra='ip route 198.18.0.0/30 198.18.0.2 OpkgTun0 auto\n!\n',tun=complete,ready=True)),
 ('own-route-alias',dict(extra='ip route 198.18.0.0/30 VWARD_ALIAS\n!\n',tun=[*complete,'rename VWARD_ALIAS'],ready=True)),
 ('own-policy-route',dict(extra='ip policy Corporate\n    route 198.18.0.0 255.255.255.252 OpkgTun0\n!\n',tun=complete,ready=True)),
 ('foreign-route-separated-mask',dict(extra='ip route 198.18.0.0 /30 Wireguard0\n!\n',hold=True)),
 ('ipv6-no-collision',dict(extra=iface('Wireguard0',extra='    ipv6 address 2001:db8:5::1/64\n    wireguard peer synthetic\n        allow-ips ::/0\n    !\n')+'ipv6 route 2001:db8::/32 Wireguard0\n!\n',tun=complete,ready=True)),
 ])
 if os.environ.get("TUNNEL_CASES"):
  wanted=set(os.environ["TUNNEL_CASES"].split(","));cases=[x for x in cases if x[0] in wanted];assert {x[0] for x in cases}==wanted
 from concurrent.futures import ThreadPoolExecutor
 def run_one(case):
  name,kw=case
  try: fixture(name,**kw);return None
  except AssertionError as e: print(name,'FAIL',str(e),flush=True);return name
 with ThreadPoolExecutor(max_workers=3) as ex: errors=[name for name in ex.map(run_one,cases) if name is not None]
 print('TUNNEL_COEXIST',len(cases)-len(errors),'/',len(cases),'PASS; failed=',','.join(errors),flush=True)
 if errors:sys.exit(1)
if __name__=='__main__':main()
