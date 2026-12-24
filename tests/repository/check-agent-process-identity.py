#!/usr/bin/env python3
"""Use inert /proc fixture and signal recorder; no real process is targeted."""
import os,re,tempfile,subprocess,sys
from pathlib import Path
src=Path(__file__).resolve().parents[2]; shell=os.getenv("TEST_SHELL","/bin/sh").split()
sup=(src/'components/runtime/scripts/vward-cron-supervisor.sh').read_text()
func='\n'.join(re.search('^'+f+r'\(\)\n\{\n[\s\S]*?^\}\n',sup,re.M)[0] for f in ('target_identity','target_signal'))
with tempfile.TemporaryDirectory() as d:
 d=Path(d); proc=d/'proc/42'; proc.mkdir(parents=True);cfg='/opt/var/run/vward/console-lighttpd.conf'
 exe=d/'opt/sbin/lighttpd';exe.parent.mkdir(parents=True);exe.touch();other=d/'other';other.touch();pf=d/'pid'
 for label,valid,inode,birth,expected_cfg,pid in [('owned',True,exe,'100',cfg,42),('stale birth',False,exe,'101',cfg,42),('other executable',False,other,'100',cfg,42),('different service',False,exe,'100','/different.conf',42),('owner record changed',False,exe,'100',cfg,43)]:
  (proc/'stat').write_text('42 (lighttpd) S '+'0 '*18+birth+' 0\n')
  (proc/'exe').unlink(missing_ok=True);(proc/'exe').symlink_to(inode)
  (proc/'cmdline').write_bytes(('\x00'.join(['/opt/sbin/lighttpd','-f',expected_cfg])+'\x00').encode())
  pf.write_text(str(pid)+'\n');marker=d/'seen';marker.unlink(missing_ok=True)
  code=func+'\nkill() { echo called > "$out"; }; target_signal panel 42 100 TERM "$pf"'
  e=os.environ|{'VWARD_ROOT_PREFIX':str(d),'PROC':str(proc.parent),'out':str(marker),'pf':str(pf)}
  p=subprocess.run(shell+['-c',code],env=e)
  assert (p.returncode==0)==valid and marker.exists()==valid,label
  print('PASS',label)
