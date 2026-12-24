#!/usr/bin/env python3
"""Exercise decisions and receipts with an isolated state directory and stub actuators."""
import os
import re
import subprocess
import tempfile
from pathlib import Path
src = Path(__file__).resolve().parents[2]
sup = (src / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
lib = src / "components/runtime/lib/vward-runtime-admission.sh"
source = "\n".join(re.findall(r"^"+n+r"\(\)\n\{\n[\s\S]*?^\}\n", sup, re.M)[0]
                   for n in ("restart_allowed","agent_do"))
source = "\n".join(re.findall(r"^"+n+r"\(\)\n\{\n[\s\S]*?^\}\n", sup, re.M)[0]
                   for n in ("target_identity","target_signal") if n+"()" in sup)+"\n"+source
setup = """
. "$LIB" || exit 1
VWARD_AGENTS_CONF=$T/conf; VWARD_PROPOSED=$T/proposed.tsv
RUN_DIR=$T/run; CONSOLE_PIDFILE=$T/panel.pid; CONSOLE_INIT=$T/console
PROC=$T/proc; RESTART_DIR=$T/count; RESTART_MAX=2; RQ_BY=stand
pidfile_of() { echo "$T/panel.pid"; }
engine_of() { echo "$T/engine"; }
start_of() { echo "$*" >>"$T/requests"; return "${START_RC:-0}"; }
log_event() { echo "$*" >>"$T/events"; }
kill() { echo "unexpected signal" >>"$T/signals"; return 1; }
"""
cases = {
    "watch_then_activate": ("echo all=watch >$T/conf; agent_do restart:panel; agent_do restart:panel; echo all=act >$T/conf; agent_do restart:panel",1,"RESTARTED|panel|",True),
    "start_error": ("echo all=act >$T/conf; START_RC=7; agent_do restart:panel",1,"RESTART_FAILED|panel|",False),
    "queued_module_observes_current_mode": ("echo all=watch >$T/conf; agent_do engine-kick:OpkgTun0",0,None,True),
    "module_error": ("echo all=act >$T/conf; agent_do engine-kick:OpkgTun0",1,"MODULE_FAILED|OpkgTun0|",False),
    "budget_unavailable": ("echo all=act >$T/conf; echo bad >$T/count; agent_do restart:panel",0,None,True),
    "budget_malformed": ("echo all=act >$T/conf; mkdir $T/count; echo broken >$T/count/panel; agent_do restart:panel",0,None,True),
    "checked_budget": ("echo all=act >$T/conf; agent_do restart:panel; agent_do restart:panel; agent_do restart:panel",2,"RESTART_LIMIT|panel|",True),
}
shell=os.environ.get("TEST_SHELL","/bin/sh").split()
fail=[]
for name,(body,amount,event,_) in cases.items():
    with tempfile.TemporaryDirectory() as td:
        t=Path(td)
        (t/"engine").write_text('#!/bin/sh\necho module >>"$T/requests"; exit 7\n')
        (t/"engine").chmod(0o700)
        p=subprocess.run(shell+["-c",setup+source+"\n"+body],env={**os.environ,"LIB":str(lib),"T":td,"VWARD_ROOT_PREFIX":td},capture_output=True,timeout=10)
        calls=(t/"requests").read_text().splitlines() if (t/"requests").exists() else []
        history=(t/"events").read_text() if (t/"events").exists() else ""
        ok=len(calls)==amount and (not event or event in history) and not (t/"signals").exists()
        if name.endswith("_error"):
            ok=ok and "rc=7" in history and not any(s in history for s in ("RESTARTED|","MODULE_KICK|"))
        print(f"{'PASS' if ok else 'FAIL'} {name}: calls={len(calls)} events={history.strip()!r}")
        if not ok: fail.append(name)
assert not fail,fail
# Count actual legacy supervisor lookups at the same one-minute entry. A local
# stub records the OS process query; no legacy binary or packages are installed.
watch=re.search(r"^agh_watched\(\)\n\{\n[\s\S]*?^\}\n",sup,re.M)[0]
with tempfile.TemporaryDirectory() as td:
    t=Path(td)
    body=r'''. "$1"; AGH_INIT=$T/absent; AGH_OFF_FILE=$T/off; AGH_PLANNED_FILE=$T/planned
pidof(){ echo called >>"$T/lookups"; return 1; }
''' + watch + r'''
i=0; while [ "$i" -lt 24 ]; do if agh_watched; then vward_agh_ensure "$AGH_INIT" || :; fi; i=$((i+1)); done
'''
    p=subprocess.run(shell+["-c",body,"sh",str(lib)],env={**os.environ,"T":td,"VWARD_COMPONENT_STATE":td,"VWARD_ROOT_PREFIX":td},capture_output=True,timeout=10)
    calls=(t/"lookups").read_text().splitlines() if (t/"lookups").exists() else []
    print(f"VWARD-DNS-only: legacy process lookups={len(calls)} over 24 minute ticks")
    assert p.returncode==0 and not calls
