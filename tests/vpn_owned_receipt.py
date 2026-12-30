#!/usr/bin/env python3
"""Actual native installer shell creates ownership receipt in isolated fixture."""
import os,pathlib,subprocess,sys,json
from native_recovery_matrix import mock
D=pathlib.Path(sys.argv[1]).resolve();p=pathlib.Path(sys.argv[2]).resolve()
n=p/'ndmc';n.write_text(mock);n.chmod(0o700);state=p/'state';calls=p/'calls';calls.write_text('');pending=p/'pending'
st=dict(tun=None,groups={},dns=[],saved='')
if os.environ.get('PRESERVED_RU')=='1':
 st['groups']['RU_Segment']=['ru','xn--p1ai','custom.ru'];st['dns']=['route object-group RU_Segment ISP auto']
if os.environ.get('FOREIGN_AUTO')=='1':
 st['groups']['Auto_Domains']=['foreign.example'];st['dns']=['route object-group Auto_Domains Wireguard0 auto']
if os.environ.get('RU_INCOMPLETE')=='1':
 st['groups']['RU_Segment']=['custom.ru'];st['dns']=['route object-group RU_Segment ISP auto']
state.write_text(json.dumps(st))
env=dict(os.environ,VWARD_NDMC=str(n),MOCK_STATE=str(state),MOCK_LOG=str(calls),FAULT='',WHERE='',VWARD_PREPARE_STATE=str(pending))
st['saved']=subprocess.check_output([str(n),'-c','show running-config'],env=env,text=True);state.write_text(json.dumps(st))
before=state.read_bytes()
preflight=subprocess.run(['sh',str(D/'router-prepare.sh'),'--check-fresh'],env=env,capture_output=True,text=True)
assert state.read_bytes()==before
r=subprocess.run(['sh',str(D/'router-prepare.sh'),'--apply-fresh'],env=env,capture_output=True,text=True)
if os.environ.get('FOREIGN_AUTO')=='1' or os.environ.get('RU_INCOMPLETE')=='1':
 assert preflight.returncode!=0 and r.returncode!=0 and state.read_bytes()==before and not (p/'vpn-prepare-owned').exists(),(r.stdout,r.stderr)
 print('FOREIGN NATIVE GROUP HOLD no native changes');sys.exit(0)
assert preflight.returncode==0,(preflight.stdout,preflight.stderr)
assert r.returncode==0,(r.stdout,r.stderr)
raw=subprocess.check_output([str(n),'-c','show running-config'],env=env,text=True)
(p/'running-config').write_text(raw)
assert (p/'vpn-prepare-owned').read_text().startswith('VWARD_VPN_OWNED_2 ')
assert not pending.exists()
print('VPN_OWNED_RECEIPT shell save and receipt confirmed')
