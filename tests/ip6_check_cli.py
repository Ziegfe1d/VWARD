#!/usr/bin/env python3
"""Read-only IPv6 feasibility diagnostic using compiled CLI and fake ndmc."""
import json, os, pathlib, subprocess, sys, tempfile
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=str(pathlib.Path(sys.argv[1]).resolve())
raw='''! $$$ Synthetic metadata
interface OpkgTun0
 description VWARD
 ip address 198.18.0.1 255.255.255.252
 ipv6 address fd00:ab12::1/64
 up
!
ipv6 route 2001:db8:40::/48 OpkgTun0
!
ip policy Synthetic
 ipv6 route 2001:db8:60::/48 Wireguard0 auto reject
!
'''
routes='''route6:
 destination: 2001:db8:40::/48
 gateway: ::
 interface: OpkgTun0
 metric: 256
 flags: U
 rejecting: no
 proto: boot
 floating: no
 static: yes
'''
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td); config=p/'config';ndmc=p/'ndmc';snapshot=p/'native';route=p/'route';calls=p/'calls'
 snapshot.write_text(raw);route.write_text(routes)
 config.write_text(json.dumps(dict(subscription='https://example.invalid/sub',country='FI',wan='fixture-wan',lan='fixture-lan',router_dns='192.0.2.1',native_tunnel='OpkgTun0',tunnel='fixture-tun',ndmc=str(ndmc),runtime=str(p/'runtime'),log=str(p/'runtime.log'),xray='/nonexistent')))
 ndmc.write_text('#!/bin/sh\necho "$2" >> "$MOCK_CALLS"\ncase "$2" in "show running-config") cat "$MOCK_NATIVE";; "show ipv6 route") cat "$MOCK_ROUTE";; *) exit 9;; esac\n');ndmc.chmod(0o700)
 env=dict(os.environ,VWARD_CONFIG=str(config),MOCK_CALLS=str(calls),MOCK_NATIVE=str(snapshot),MOCK_ROUTE=str(route))
 for view in (routes,'route6:\n destination: ::/0\n',''):
  route.write_text(view);calls.write_text('');before={x:x.read_bytes() for x in (config,snapshot,route)}
  r=subprocess.run([binary,'ip','ipv6-check'],env=env,capture_output=True,text=True,timeout=25)
  assert r.returncode==1 and 'IPv6 HOLD' in r.stderr and 'native=confirmed' in r.stdout,r
  assert ('runtime=confirmed' if view==routes else 'runtime=unknown') in r.stdout,r
  assert calls.read_text().splitlines()==['show running-config','show ipv6 route'],r
  assert all(x.read_bytes()==y for x,y in before.items()) and not (p/'runtime').exists(),r
  assert not any(v in (r.stdout+r.stderr) for v in ('fd00:', '2001:', 'OpkgTun0','Wireguard0','fixture-')),r
  print('IPv6 diagnostic HOLD read-only PASS',bool(view),view==routes)
