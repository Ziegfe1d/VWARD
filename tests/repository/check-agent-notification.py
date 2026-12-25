#!/usr/bin/env python3
"""A queued request outlives its optional wake; one proposal per decision."""
import concurrent.futures, os, subprocess, tempfile
from pathlib import Path
src=Path(__file__).resolve().parents[2]; lib=src/"components/runtime/lib/vward-runtime-admission.sh"
shell=os.getenv("TEST_SHELL","/bin/sh").split()
notes=[]
with tempfile.TemporaryDirectory() as td:
    t=Path(td); (t/"tmp").mkdir(); q=t/"queue"; q.mkdir(); state=t/"components"; state.mkdir()
    pid=t/"supervisor"; pid.write_text(str(os.getpid())+"\n")
    env=dict(os.environ,VWARD_AGENT_REQ=str(q),VWARD_AGENT_PIDFILE=str(pid),VWARD_ROOT_PREFIX=td,
             VWARD_COMPONENT_STATE=str(state),VWARD_PROPOSED=str(t/"records.tsv"),VWARD_AGENT_INIT=str(t/"no-daemon"))
    runner=t/"opt/bin/vward-cron-supervisor.sh"; runner.parent.mkdir(parents=True); runner.touch(); runner.chmod(0o700)
    def ask(cmd):
        return subprocess.run(shell+["-c",'. "$1"; '+cmd,'sh',str(lib)],env=env,capture_output=True,timeout=10)
    (state/"vward.off").touch()
    r=ask("vward_agent_ask start:panel 0")
    notes.append(("off before admission",r.returncode!=0 and not (q/"start:panel").exists()))
    (state/"vward.off").unlink()
    with concurrent.futures.ThreadPoolExecutor(4) as pool:
        ps=list(pool.map(ask, ['vward_agent_acts network tunnel:one "Тест"']*4))
    rows=(t/"records.tsv").read_text().splitlines(); notes.append(("concurrent identical proposals",len(rows)==1 and all(r.returncode==1 for r in ps)))
    # A missing optional wake utility must leave the durable file as authority.
    r=ask("vward_agent_ask start:route-engine 0"); notes.append(("no FIFO poll fallback",r.returncode==0 and (q/"start:route-engine").is_file()))
    runner.unlink(); r=ask("vward_agent_ask restart:panel 0"); notes.append(("retired package cannot queue",r.returncode==75 and not (q/"restart:panel").exists()))
for k,v in notes: print("PASS" if v else "FAIL", k)
assert all(v for k,v in notes), notes
