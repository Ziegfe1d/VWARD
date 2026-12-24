#!/usr/bin/env python3
"""Exercise the admission producer and supervisor consumer with a private queue."""

import os
import re
import shutil
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
LIB = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
UPDATER = ROOT / "components/update-engine/vward-update-common-base.sh"
SUP = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()


def func(name):
    start, end = ("(", ")") if name == "agent_process_request" else ("{", "}")
    match = re.search(rf"^{name}\(\)\n{re.escape(start)}\n.*?^{re.escape(end)}\n", SUP, re.M | re.S)
    return match[0] if match else ""


def check_queue(shell, work):
    req = work / "queue"
    pending = req / "engine-kick:OpkgTun2"
    applied = work / "actions"
    log = work / "agent.log"
    pidfile = work / "supervisor.pid"
    pidfile.write_text(f"{os.getpid()}\n")
    (work / "tmp").mkdir()
    env = os.environ | {"VWARD_AGENT_REQ": str(req), "VWARD_AGENT_PIDFILE": str(pidfile),
                        "VWARD_ACTOR": "first-agent", "FIXTURE": str(work), "ADMISSION": str(LIB),
                        "VWARD_ROOT_PREFIX": str(work)}
    runner=work/"opt/bin/vward-cron-supervisor.sh"; runner.parent.mkdir(parents=True); runner.touch(); runner.chmod(0o700)
    setup = '''
. "$ADMISSION"
REQ_DIR=$VWARD_AGENT_REQ
OFF_FLAG=$FIXTURE/off
LOCK=$FIXTURE/supervisor-lock
PIDFILE=$FIXTURE/active.pid
vward_lock_gate_enter "$LOCK" || exit 75
SUPERVISOR_TICKET=$vlg_claim
printf '%s\\n' "$$" > "$PIDFILE"
log_event() { printf '%s\\n' "$*" >> "$FIXTURE/agent.log"; }
''' + func("cleanup") + "trap cleanup EXIT\n" + func("recover_interrupted_requests") + func("agent_process_request") + func("process_requests")
    action = '''
agent_do() {
    [ "${VWARD_ADMISSION_OWNED:-0}" = 1 ] && [ -f "$VWARD_ADMISSION_SLOT/pid" ] || return 1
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
    read -r worker _ < /proc/self/stat
    kill -KILL "$$" "$worker"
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

    # A queued action must wait if update quiescence starts before the
    # supervisor can claim it. The producer's guard alone cannot cover this.
    run("VWARD_ACTOR=second-agent vward_agent_ask engine-kick:OpkgTun2\n")
    (work / "tmp/vward-update-requested").touch()
    before = applied.read_text()
    active = work / "tmp/vward-runtime-active"
    previous_slots = set(active.glob("*"))
    run(action + "process_requests\n")
    assert pending.exists() and applied.read_text() == before, "the supervisor took a request while the updater was waiting"
    (work / "tmp/vward-update-requested").unlink()
    run(action + "process_requests\n")
    assert not list(req.iterdir())
    assert applied.read_text() == before + "engine-kick:OpkgTun2 second-agent\n"
    assert set(active.glob("*")) == previous_slots, "a finished request held the updater"

    # Stopping S92's supervisor cannot give an in-flight child to a replacement
    # supervisor or let the updater start taking files while it is active.
    run("VWARD_ACTOR=first-agent vward_agent_ask engine-kick:OpkgTun2\n")
    blocking_action = r'''
agent_do() {
    sh -c 'trap "touch \"$FIXTURE/action-signalled\"; exit 0" TERM
           printf "%s\n" "$$" > "$FIXTURE/action-child.pid"
           printf "%s\n" "$1" > "$FIXTURE/worker.pid"
           : > "$FIXTURE/action-started"
           while [ ! -e "$FIXTURE/action-release" ]; do sleep 0.02; done' sh "$(cat "$VWARD_ADMISSION_SLOT/pid")"
}
process_requests
'''
    supervisor = subprocess.Popen(shell + ["-c", setup + blocking_action], env=env,
                                  stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)

    def updater_activity():
        return subprocess.run(shell + ["-c", '''
. "$1"
if vu_activity_clear; then printf 'clear\\n'; else printf '%s\\n' "$VU_ACTIVITY_WHY"; fi
''', "sh", str(UPDATER)], env=env, text=True, capture_output=True, check=True, timeout=5).stdout.strip()

    try:
        deadline = time.monotonic() + 5
        while not (work / "action-started").exists() and time.monotonic() < deadline:
            time.sleep(0.01)
        worker = int((work / "worker.pid").read_text())
        assert worker != supervisor.pid
        (work / "tmp/vward-update-requested").touch()
        supervisor.kill()
        supervisor.wait(timeout=5)
        os.kill(worker, 0)
        assert any(p.name.startswith(f"agent-request.{worker}.") for p in active.iterdir())
        assert updater_activity() == "active:agent-request"
        assert run(action + "recover_interrupted_requests; process_requests\n", check=False).returncode == 75
        assert (req / ".running.engine-kick:OpkgTun2").exists()
        os.kill(int((work / "action-child.pid").read_text()), signal.SIGTERM)
        deadline = time.monotonic() + 5
        while not (work / "action-signalled").exists() and time.monotonic() < deadline:
            time.sleep(0.01)
        assert (work / "action-signalled").exists(), "the worker made its command immune to SIGTERM"
    finally:
        (work / "action-release").touch()
        if supervisor.poll() is None:
            supervisor.kill()
            supervisor.wait(timeout=5)
    deadline = time.monotonic() + 5
    while list(active.glob("*")) and time.monotonic() < deadline:
        time.sleep(0.01)
    assert updater_activity() == "clear", "the admitted worker did not leave on completion"
    assert not list(req.iterdir())
    assert run(action + "recover_interrupted_requests; process_requests\n").returncode == 0


shells = [["sh"]]
if shutil.which("busybox"):
    shells.append(["busybox", "sh"])
for shell in shells:
    with tempfile.TemporaryDirectory(prefix="vward-agent-queue-") as work:
        check_queue(shell, Path(work))
    print(f"AGENT_QUEUE=PASS ({' '.join(shell)})")
