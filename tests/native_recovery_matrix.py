#!/usr/bin/env python3
"""Stateful ndmc model: apply all install native commands and interrupt before/after each. No live router."""
import os,pathlib,subprocess,tempfile,sys,json
D=pathlib.Path(sys.argv[1]).resolve(); shell=['sh'];
commands=['interface OpkgTun0','interface OpkgTun0 description VWARD','interface OpkgTun0 ip address 198.18.0.1 255.255.255.252','interface OpkgTun0 security-level public','interface OpkgTun0 ip tcp adjust-mss pmtu','interface OpkgTun0 up','object-group fqdn RU_Segment','object-group fqdn RU_Segment include ru','object-group fqdn RU_Segment include xn--p1ai','dns-proxy route object-group RU_Segment ISP auto','object-group fqdn Auto_Domains','dns-proxy route object-group Auto_Domains OpkgTun0 auto','dns-proxy https upstream https://dns.google/dns-query','dns-proxy https upstream https://cloudflare-dns.com/dns-query','copy running-config startup-config']
# Running and saved config tracked separately; includes preexisting foreign objects always retained.
mock='''#!/usr/bin/env python3
import os,sys,json,pathlib
p=pathlib.Path(os.environ['MOCK_STATE']);s=json.loads(p.read_text());cmd=sys.argv[2];log=pathlib.Path(os.environ['MOCK_LOG']);log.open('a').write(cmd+'\\n')
def config():
 out=['!','system','!','object-group fqdn Foreign',' include '+s.get('foreign','test.example'),'!']
 if s['tun'] is not None:out+=['interface OpkgTun0']+[' '+x for x in s['tun']]+['!']
 for name,m in s['groups'].items():out+=['object-group fqdn '+name]+[' include '+x for x in m]+['!']
 if s['dns']:out+=['dns-proxy']+[' '+x for x in s['dns']]+['!']
 return '\\n'.join(out)+'\\n'
if cmd in ('show running-config','more running-config'):print(config(),end='');sys.exit(0)
if cmd=='more startup-config':
 if os.environ.get('DENY_STARTUP')=='yes':sys.exit(10)
 print(s['saved'],end='');sys.exit(0)
fail=os.environ['FAULT']==cmd;where=os.environ['WHERE']
if fail and where=='before':sys.exit(9)
if cmd=='interface OpkgTun0':s['tun']=[]
elif cmd.startswith('interface OpkgTun0 '):s['tun'].append(cmd[len('interface OpkgTun0 '):])
elif cmd.startswith('object-group fqdn '):
 a=cmd.split();s['groups'].setdefault(a[2],[])
 if len(a)>3:s['groups'][a[2]].append(a[4])
elif cmd.startswith('dns-proxy '):s['dns'].append(cmd[len('dns-proxy '):])
elif cmd=='copy running-config startup-config':s['saved']=config();print('Copied: running-config -> startup-config')
if os.environ.get('FOREIGN_ON')==cmd:s['foreign']='changed.example'
p.write_text(json.dumps(s))
if fail and where=='after':sys.exit(8)
'''
from concurrent.futures import ThreadPoolExecutor

def run_case(case):
 cmd,where=case
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td);ndm=p/'ndmc';ndm.write_text(mock);ndm.chmod(0o700);state=p/'state';state.write_text(json.dumps(dict(tun=None,groups={},dns=[],saved='!\nsystem\n!\nobject-group fqdn Foreign\n include test.example\n!\n')));log=p/'calls';log.write_text('')
  env=dict(os.environ,VWARD_NDMC=str(ndm),MOCK_STATE=str(state),MOCK_LOG=str(log),FAULT=cmd,WHERE=where,VWARD_PREPARE_STATE=str(p/'pending'))
  r=subprocess.run(shell+[str(D/'router-prepare.sh')],env=env,capture_output=True,text=True);assert r.returncode!=0,(cmd,where,r.stdout,r.stderr)
  log.write_text('');r2=subprocess.run(shell+[str(D/'router-prepare.sh')],env=dict(env,FAULT=''),capture_output=True,text=True);s=json.loads(state.read_text())
  if r2.returncode!=0:
   assert log.read_text()=='show running-config\n',(cmd,where,log.read_text(),r2.stdout,r2.stderr);status='HOLD'
  else:
   missing=any(x not in s['tun'] for x in ('description VWARD','ip address 198.18.0.1 255.255.255.252','security-level public','ip tcp adjust-mss pmtu','up'))
   finalread=subprocess.run([str(ndm),'-c','show running-config'],env=dict(env,FAULT=''),capture_output=True,text=True).stdout
   unsaved=s['saved']!=finalread
   assert not (missing or unsaved),(cmd,where,missing,unsaved)
   assert not (p/'pending').exists();status='PASS retry'
  assert 'object-group fqdn Foreign\n include test.example' in s['saved'];print(where,cmd,status,flush=True)
  return status
if __name__=='__main__':
 with ThreadPoolExecutor(max_workers=4) as ex:results=list(ex.map(run_case,[(cmd,where) for cmd in commands for where in ('before','after')]))
 print('NATIVE_INTERRUPTION',len(results),'characterized 0 false-success',results.count('HOLD'),'HOLD',results.count('PASS retry'),'completed',flush=True)
 assert len(results)==30 and results.count('HOLD')>0
