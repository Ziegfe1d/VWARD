"""Offline-only ordinary native preparation; synthetic Keenetic metadata and save acknowledgment."""
import os,pathlib,tempfile,subprocess,json
from native_recovery_matrix import mock
D=pathlib.Path(__file__).resolve().parents[1]
mock=mock.replace('import os,sys,json,pathlib','import os,sys,json,pathlib,hashlib')
mock=mock.replace("return '\\n'.join(out)+'\\n'","body='\\n'.join(out)+'\\n';return '! $$$ Agent: cli\\n! $$$ Last change: Thu, 31 Dec 2026 06:52:43 GMT\\n! $$$ Md5 checksum: '+hashlib.md5(body.encode()).hexdigest()+'\\n! $$$ Model: Viva\\n! $$$ Username: admin\\n! $$$ Version: 5.02.C.2.0-1\\n'+body")
mock=mock.replace("Copied: running-config -> startup-config",'Core::FileSystem::Repository: Copied "flash:startup-config".')
assert 'hashlib.md5' in mock
for mode in ('ordinary','foreign','bad_ack'):
 foreign='interface OpkgTun0' if mode=='foreign' else ''
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td);n=p/'ndmc';n.write_text(mock.replace('flash:startup-config".', 'flash:startup-config". unexpected') if mode=='bad_ack' else mock);n.chmod(0o700);state=p/'state';calls=p/'calls';calls.write_text('');pending=p/'pending'
  st=dict(tun=None,groups={},dns=[],saved='');state.write_text(json.dumps(st))
  env=dict(os.environ,VWARD_NDMC=str(n),MOCK_STATE=str(state),MOCK_LOG=str(calls),FAULT='',WHERE='',FOREIGN_ON=foreign,VWARD_PREPARE_STATE=str(pending))
  st['saved']=subprocess.check_output([str(n),'-c','show running-config'],env=env,text=True);state.write_text(json.dumps(st));calls.write_text('')
  shell=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']; r=subprocess.run(shell+[str(D/'router-prepare.sh')],env=env,capture_output=True,text=True);s=json.loads(state.read_text())
  if foreign:
   assert r.returncode!=0 and pending.exists() and 'copy running-config startup-config' not in calls.read_text(),(r.stdout,r.stderr)
  elif mode=='bad_ack':
   assert r.returncode!=0 and pending.exists() and 'Подтверждение сохранения неизвестно' in r.stderr,(r.stdout,r.stderr)
  else:
   assert r.returncode==0 and not pending.exists() and 'interface OpkgTun0' in s['saved'],(r.stdout,r.stderr)
  print('metadata prepare', mode, 'PASS assertion')
