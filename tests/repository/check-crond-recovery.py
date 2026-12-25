#!/usr/bin/env python3
"""Exercise the supervisor's route and tunnel recovery in one crond tick."""

import os
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SOURCE = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()


def extract(name):
    start, end = ("(", ")") if name == "agent_process_request" else ("{", "}")
    match = re.search(rf"^{name}\(\)\n{re.escape(start)}\n.*?^{re.escape(end)}\n", SOURCE, re.M | re.S)
    assert match, name
    return match[0]


def check_tick(shell, work, case, expected):
    case_dir = work / case
    case_dir.mkdir()
    calls = case_dir / "calls"
    events = case_dir / "events"
    script = case_dir / "tick.sh"
    limits = case_dir / "route-engine"
    if case == "limit":
        limits.write_text(f"t {int(time.time())}\n" * 5)
    if case == "off":
        (case_dir / "off").touch()
    request = case_dir / "requests/engine-kick:OpkgTun2"
    if case == "updating_queued":
        request.parent.mkdir()
        request.write_text("network-agent\n")
    tick = SOURCE.split("TICK=0", 1)[1].split("while :; do", 1)[1]
    tick = tick.split("\ndone", 1)[0]
    functions = "".join(extract(n) for n in (
        "read_crond_pids", "recover_critical", "start_of", "keep_route_engine", "restart_allowed", "re_held",
        "agent_process_request", "process_requests",
    ))
    body = (functions + tick + "\nwait\n").replace("/opt/etc/init.d/", str(work) + "/").replace("/opt/bin/", str(work) + "/")
    lib=ROOT/"components/runtime/lib/vward-runtime-admission.sh"
    script.write_text(f'. "{lib}" || exit 1\n' + '''
TICK=0 RE_HELD= RE_HELD_AT=0 UNNICE=
CROND_RECOVERY_PID=0 CROND_RECOVERY_START=
RESTART_MAX=5 RESTART_DIR=$WORK RUN_DIR=$WORK OFF_FLAG=$WORK/off HEARTBEAT=$WORK/heartbeat
INITD=$FIXTURE BIN_DIR=$FIXTURE UPTIME_FILE=/proc/uptime
REQ_DIR=$WORK/requests WAIT_PIPE=0 WATCH_EVERY=6 INTERVAL=10
pidof() {
    if [ "$CASE" = multiple ] || { [ "$CASE" = restarted_multiple ] && [ -f "$WORK/crond-started" ]; }; then
        printf '123  456\t789\\n'
        return
    fi
    if [ "$CASE" = running ] || { [ "$CASE" != crond_failed ] && [ -f "$WORK/crond-started" ]; }; then
        echo 123
    fi
}
sleep() {
    if [ "$CASE:$1" = tunnel_requests:10 ]; then
        tries=0
        while [ ! -f "$REQ_DIR/engine-kick:OpkgTun2" ] && [ "$tries" -lt 100 ]; do
            command sleep 0.02
            tries=$((tries+1))
        done
    fi
}
wc() { echo wc >> "$CALLS"; command wc "$@"; }
vward_core_adaptive_pid() { [ "$CASE" = healthy ]; }
core_check() { echo core-check >> "$CALLS"; }
vward_update_pending() { [ "$CASE" = updating ] || [ "$CASE" = updating_queued ]; }
vward_admission_enter() { ! vward_update_pending; }
vward_admission_leave() { :; }
SUPERVISOR_TICKET=stub
vward_lock_gate_pin() { vlg_exec_file=$WORK/test-lease; }
vward_lock_gate_live() { [ "$CASE" != supervisor_stopped ]; }
vward_pid_start_var() { return 1; }
vward_component_enabled() { [ "$CASE" != disabled ]; }
vward_note() { :; }
log_event() { printf '%s\\n' "$*" >> "$EVENTS"; }
agent_do() {
    printf '%s\\n' "$1" >> "$CALLS"
    : > "$WORK/tunnel-resumed"
}
''' + body)
    env = os.environ | {"WORK": str(case_dir), "FIXTURE": str(work), "CASE": case,
                        "EVENTS": str(events), "CALLS": str(calls)}
    subprocess.run(shell + [str(script)], env=env, check=True, timeout=10)
    actual = calls.read_text().splitlines() if calls.exists() else []
    assert actual == expected, f"{case}: got {actual}, expected {expected}"
    if case == "multiple":
        assert "CROND_MULTIPLE|count=3|" in events.read_text()
    if case == "restarted_multiple":
        assert "CROND_RESTART_FAILED|count=3|" in events.read_text()
    if case == "limit":
        assert "RESTART_LIMIT|route-engine|starts_last_hour=5" in events.read_text()
        assert limits.read_text().count("t ") == 5
    if case == "updating_queued":
        assert request.read_text() == "network-agent\n", "update quiescence lost the queued request"
    if case == "tunnel_requests":
        assert not request.exists(), "the tunnel request was not handled during crond recovery"


shells = [["sh"]]
if shutil.which("busybox"):
    shells.append(["busybox", "sh"])
for shell in shells:
    with tempfile.TemporaryDirectory(prefix="vward-crond-recovery-") as tmp:
        work = Path(tmp)
        for name, result in {
            "S90crond": ': > "$WORK/crond-started"',
            "S91vward-route-engine": 'test "$CASE" != failed_start',
            "vward-tunnel-health.sh": 'test "$CASE" != health_failed',
            "vward-tunnel-guard.sh": '''
[ "$CASE" = tunnel_requests ] || exit 0
mkdir -p "$WORK/requests"
printf 'network-agent\\n' > "$WORK/requests/engine-kick:OpkgTun2"
tries=0
while [ "$tries" -lt 25 ]; do
    [ ! -f "$WORK/tunnel-resumed" ] || exit 0
    sleep 0.02
    tries=$((tries+1))
done
echo TUNNEL_REQUEST_TIMEOUT >> "$CALLS"
''',
        }.items():
            path = work / name
            path.write_text(f'#!/bin/sh\necho {name} >> "$CALLS"\n{result}\n')
            path.chmod(0o700)

        cron = ["S90crond"]
        route = ["S91vward-route-engine"]
        tunnel = ["vward-tunnel-health.sh", "vward-tunnel-guard.sh"]
        for case, expected in {
            "healthy": cron + ["core-check"] + tunnel,
            "limit": cron + tunnel,
            "failed_start": cron + route + tunnel,
            "cold": cron + route + tunnel,
            "tunnel_requests": cron + route + tunnel + ["engine-kick:OpkgTun2"],
            "health_failed": cron + route + tunnel[:1],
            "supervisor_stopped": cron + route + tunnel[:1],
            "updating": cron + tunnel,
            "updating_queued": cron + tunnel,
            "disabled": cron + tunnel,
            "off": cron,
            "crond_failed": cron + route,
            "multiple": route,
            "restarted_multiple": cron + route,
            "running": route,
        }.items():
            check_tick(shell, work, case, expected)
    print(f"CROND_RECOVERY=PASS ({' '.join(shell)})")
