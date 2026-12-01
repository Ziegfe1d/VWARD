#!/usr/bin/env python3
"""Exercise the admission producer and supervisor consumer with a private queue."""

import os
import re
import shutil
import signal
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
LIB = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
SUP = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()


def func(name):
    match = re.search(rf"^{name}\(\)\n\{{\n.*?^\}}\n", SUP, re.M | re.S)
    return match[0] if match else ""


def check_queue(shell, work):
    req = work / "queue"
    pending = req / "engine-kick:OpkgTun2"
    applied = work / "actions"
    log = work / "agent.log"
    pidfile = work / "supervisor.pid"
    pidfile.write_text(f"{os.getpid()}\n")
    env = os.environ | {"VWARD_AGENT_REQ": str(req), "VWARD_AGENT_PIDFILE": str(pidfile),
                        "VWARD_ACTOR": "first-agent", "FIXTURE": str(work), "ADMISSION": str(LIB)}
    setup = '''
. "$ADMISSION"
REQ_DIR=$VWARD_AGENT_REQ
OFF_FLAG=$FIXTURE/off
log_event() { printf '%s\\n' "$*" >> "$FIXTURE/agent.log"; }
''' + func("recover_interrupted_requests") + func("process_requests")
    action = '''
agent_do() {
    printf '%s %s\\n' "$1" "$RQ_BY" >> "$FIXTURE/actions"
    if [ "$RQ_BY" = first-agent ]; then
        (VWARD_ACTOR=second-agent; vward_agent_ask "$1")
    fi
}
'''

    def run(body, *, check=True):
        return subprocess.run(shell + ["-c", setup + body], env=env, text=True,
                              capture_output=True, check=check, timeout=10)

    run(action + "vward_agent_ask engine-kick:OpkgTun2; process_requests\n")
    assert applied.read_text().splitlines() == ["engine-kick:OpkgTun2 first-agent"]
    assert pending.exists(), "a second request submitted during the first action disappeared"
    assert pending.read_text() == "second-agent\n"
    run(action + "process_requests\n")
    assert applied.read_text().splitlines()[-1] == "engine-kick:OpkgTun2 second-agent"
    assert not list(req.iterdir())

    # Before processing, repeated requests for the same key occupy one slot.
    run('vward_agent_ask engine-kick:OpkgTun2; VWARD_ACTOR=second-agent vward_agent_ask engine-kick:OpkgTun2\n')
    assert list(req.iterdir()) == [pending]
    result = run("tr() { printf partial; return 1; }; vward_agent_ask engine-kick:OpkgTun2\n",
                 check=False)
    assert result.returncode == 1
    assert list(req.iterdir()) == [pending] and pending.read_text() == "second-agent\n"
    run(action + "process_requests\n")
    assert len(applied.read_text().splitlines()) == 3

    # Waiting does not finish at the instant the consumer claims the file.
    result = run('''
sleep() { mv "$REQ_DIR/engine-kick:OpkgTun2" "$REQ_DIR/.running.engine-kick:OpkgTun2"; }
vward_agent_ask engine-kick:OpkgTun2 1
''', check=False)
    assert result.returncode == 1, "the wait returned before the in-progress request finished"
    run("recover_interrupted_requests\n")
    assert not list(req.iterdir())
    log.unlink()

    # A supervisor crash leaves an uncertain attempt. The next supervisor
    # reports it and carries out the newer explicit request for the same key.
    result = run('''
agent_do() {
    VWARD_ACTOR=second-agent vward_agent_ask "$1"
    kill -KILL "$$"
}
vward_agent_ask engine-kick:OpkgTun2; process_requests
''', check=False)
    assert result.returncode == -signal.SIGKILL
    run(action + "recover_interrupted_requests; process_requests\n")
    assert log.read_text().splitlines() == ["AGENT_REQUEST_INTERRUPTED|engine-kick:OpkgTun2"]
    assert len(applied.read_text().splitlines()) == 4
    assert applied.read_text().splitlines()[-1] == "engine-kick:OpkgTun2 second-agent"
    assert not list(req.iterdir())

    # An update that starts during preparation blocks publication.
    result = run('''
vward_update_pending() { [ -e "$FIXTURE/updating" ]; }
tr() { command tr "$@"; : > "$FIXTURE/updating"; }
vward_agent_ask engine-kick:OpkgTun2
''', check=False)
    assert result.returncode == 75
    assert not list(req.iterdir())


shells = [["sh"]]
if shutil.which("busybox"):
    shells.append(["busybox", "sh"])
for shell in shells:
    with tempfile.TemporaryDirectory(prefix="vward-agent-queue-") as work:
        check_queue(shell, Path(work))
    print(f"AGENT_QUEUE=PASS ({' '.join(shell)})")
