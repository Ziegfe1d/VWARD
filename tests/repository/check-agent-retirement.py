#!/usr/bin/env python3
"""The admission, execution ticket and queue must agree before uninstallation."""
import os,subprocess,tempfile,time
from pathlib import Path
src=Path(__file__).resolve().parents[2];shell=os.getenv("TEST_SHELL","/bin/sh").split()
lib=src/"components/runtime/lib/vward-runtime-admission.sh"
with tempfile.TemporaryDirectory() as td:
 t=Path(td); q=t/"tmp/vward-agent-components";q.mkdir(parents=True,mode=0o700); lock=t/"tmp/vward-cron-supervisor.lock"
 env=os.environ|{"VWARD_ROOT_PREFIX":td,"VWARD_AGENT_REQ":str(q),"LOCK":str(lock)}
 def run(cmd): return subprocess.run(shell+["-c",'. "$1"; '+cmd,'sh',str(lib)],env=env,capture_output=True,timeout=8)
 def retire():return run('vward_lock_gate_enter "$LOCK" || exit 75; trap \'vward_lock_gate_leave "$LOCK"\' EXIT; vward_agent_retire_queue')
 k=q/"restart:panel";k.write_text("components-agent\n");k.chmod(0o600)
 foreign=q/"foreign-note";foreign.write_text("keep"); archived=q/".running.foreign";archived.write_text("keep")
 # A fixture waiting normally on a registered lease; no runtime action is dispatched.
 p=subprocess.Popen(shell+["-c",'. "$1"; vward_lock_gate_enter "$LOCK" || exit 75; trap \'vward_lock_gate_leave "$LOCK"\' EXIT; echo ready; read _','sh',str(lib)],env=env,stdin=subprocess.PIPE,stdout=subprocess.PIPE,text=True)
 assert p.stdout.readline().strip()=="ready"
 try: assert retire().returncode!=0 and k.exists()
 finally: p.communicate(input="done\n",timeout=5)
 print('PASS active supervisor ticket holds request')
 # Do not retire a queue when intake is open.
 assert retire().returncode!=0 and k.exists(); print('PASS open intake holds request')
 (t/'tmp/vward-update-requested').write_text('fixture')
 os.mkfifo(q/'.wake',0o600)
 bad=q/"start:panel";bad.symlink_to(foreign)
 assert retire().returncode!=0 and k.exists() and foreign.read_text()=="keep";bad.unlink()
 print('PASS ambiguous owned name leaves all entries alone')
 assert retire().returncode==0 and not k.exists() and not (q/'.wake').exists()
 assert foreign.read_text()=="keep" and archived.read_text()=="keep"
 print('PASS recognized records removed; unrelated entries remain unchanged')
 assert retire().returncode==0;print('PASS repeated cleanup idempotent')
