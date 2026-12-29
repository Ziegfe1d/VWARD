#!/usr/bin/env python3
import os,pathlib,subprocess,tempfile,sys,json
from concurrent.futures import ThreadPoolExecutor
from native_recovery_matrix import mock
D=pathlib.Path(sys.argv[1]).resolve();
complete=['description VWARD','ip address 198.18.0.1 255.255.255.252','security-level public','ip tcp adjust-mss pmtu','up']
base_dns=['route object-group RU_Segment ISP auto','route object-group Auto_Domains OpkgTun0 auto','https upstream https://dns.google/dns-query','https upstream https://cloudflare-dns.com/dns-query']
base_groups={'RU_Segment':['ru','xn--p1ai'],'Auto_Domains':['example.net']}
initial='!\nsystem\n!\nobject-group fqdn Foreign\n include test.example\n!\n'

def run(mode):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td); n=p/'ndmc';n.write_text(mock);n.chmod(0o700);state=p/'state';log=p/'calls';log.write_text('');pending=p/'pending'
  s=dict(tun=None,groups={},dns=[],saved=initial);env=dict(os.environ,VWARD_NDMC=str(n),MOCK_STATE=str(state),MOCK_LOG=str(log),FAULT='',WHERE='',VWARD_PREPARE_STATE=str(pending));
  if mode in ('nochange','custom','legacy-partial'):
   s.update(dict(tun=complete.copy(),groups=base_groups,dns=base_dns))
   if mode=='custom':s['tun']=['description User Work','ip address 198.18.0.5 255.255.255.252']
   if mode=='legacy-partial':s['tun']=['ip address 198.18.0.1 255.255.255.252']
  if mode=='startup-denied':env['DENY_STARTUP']='yes'
  if mode=='startup-denied-allowed':env.update(DENY_STARTUP='yes',VWARD_ALLOW_SAVE_CURRENT='1')
  if mode=='unsaved-foreign':s['foreign']='unsaved.example'
  if mode=='foreign-during-write':env['FOREIGN_ON']='object-group fqdn RU_Segment'
  if mode in ('save-failure','save-failure-then-change','lost-copy-ack'):env.update(FAULT='copy running-config startup-config',WHERE='after' if mode=='lost-copy-ack' else 'before')
  if mode=='malformed-journal':pending.write_text('bogus marker')
  state.write_text(json.dumps(s));before=state.read_bytes()
  def call(e):return subprocess.run(['sh',str(D/'router-prepare.sh')],env=e,capture_output=True,text=True)
  r=call(env);calls=log.read_text().splitlines();result=json.loads(state.read_text())
  if mode in ('nochange','custom'):assert r.returncode==0 and calls==['show running-config'] and state.read_bytes()==before and not pending.exists(),(mode,r.stdout,r.stderr,calls)
  elif mode in ('startup-denied','unsaved-foreign','legacy-partial','malformed-journal'):
   assert r.returncode!=0 and state.read_bytes()==before and not any(x.startswith(('interface OpkgTun0','object-group fqdn','dns-proxy','copy running')) for x in calls),(mode,r.stdout,r.stderr,calls)
  elif mode=='foreign-during-write':assert r.returncode!=0 and result['foreign']=='changed.example' and result['saved']==initial and pending.exists() and 'copy running-config startup-config' not in calls
  elif mode=='startup-denied-allowed':assert r.returncode==0 and 'copy running-config startup-config' in calls and not pending.exists() and result['saved']!=initial
  elif mode in ('save-failure','save-failure-then-change','lost-copy-ack'):
   assert r.returncode!=0 and pending.exists() and 'copy running-config startup-config' in calls,(mode,r.stdout,r.stderr,calls)
   if mode=='save-failure-then-change':result['foreign']='changed.example';state.write_text(json.dumps(result))
   log.write_text('');rr=call(dict(env,FAULT=''));newcalls=log.read_text().splitlines();newstate=json.loads(state.read_text())
   if mode=='save-failure-then-change': assert rr.returncode!=0 and newcalls==['show running-config'] and newstate['saved']==initial and pending.exists(),(rr.stdout,rr.stderr,newcalls)
   else:assert rr.returncode==0 and newcalls.count('copy running-config startup-config')==1 and not any(x.startswith(('interface OpkgTun0','object-group fqdn','dns-proxy')) for x in newcalls) and not pending.exists() and newstate['saved']!=initial,(rr.stdout,rr.stderr,newcalls)
  else:raise AssertionError(mode)
  print(mode,'PASS',flush=True)
  return True
modes=['nochange','custom','legacy-partial','startup-denied','startup-denied-allowed','unsaved-foreign','foreign-during-write','save-failure','save-failure-then-change','lost-copy-ack','malformed-journal']
with ThreadPoolExecutor(max_workers=3) as ex:out=list(ex.map(run,modes))
print('NATIVE_CONTROLS',len(out),'PASS',flush=True)
