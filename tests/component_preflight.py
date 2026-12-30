#!/usr/bin/env python3
"""Actual native preparation read-only preflight against a stateful fake."""
import pathlib,tempfile,os,subprocess,json
from native_recovery_matrix import mock
D=pathlib.Path(__file__).resolve().parents[1]
def fixture(tun,mode,want):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td);ndm=p/'ndmc';ndm.write_text(mock);ndm.chmod(0o700);state=p/'state';calls=p/'calls';calls.write_text('');pending=p/'pending'
  st=dict(tun=tun,groups={},dns=[],saved='');state.write_text(json.dumps(st))
  env=dict(os.environ,VWARD_NDMC=str(ndm),MOCK_STATE=str(state),MOCK_LOG=str(calls),FAULT='',WHERE='',VWARD_PREPARE_STATE=str(pending))
  st['saved']=subprocess.check_output([str(ndm),'-c','show running-config'],env=env,text=True);state.write_text(json.dumps(st));calls.write_text('')
  before=state.read_bytes()
  r=subprocess.run(['sh',str(D/'router-prepare.sh'),mode],env=env,capture_output=True,text=True)
  assert (r.returncode==0)==want,(r.returncode,r.stdout,r.stderr)
  assert state.read_bytes()==before and not pending.exists() and all(x.startswith(('show running-config','more running-config','more startup-config')) for x in calls.read_text().splitlines()),calls.read_text()
  print(mode,tun,'PASS',calls.read_text().splitlines())
fixture(None,'--check-fresh',True)
fixture(['description VWARD','ip address 198.18.0.1 255.255.255.252','security-level public','ip tcp adjust-mss pmtu','up'],'--check-fresh',False)
fixture(['description External','ip address 10.77.0.1 255.255.255.252','up'],'--check-fresh',False)
