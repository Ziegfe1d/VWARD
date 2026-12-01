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
    match = re.search(rf"^{name}\(\)\n\{{\n.*?^\}}\n", SOURCE, re.M | re.S)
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
    tick = SOURCE.split("TICK=0", 1)[1].split("while :; do", 1)[1]
    tick = tick.split("    # Once a minute,", 1)[0]
    functions = "".join(extract(n) for n in
                        ("read_crond_pids", "recover_critical", "start_of", "keep_route_engine", "restart_allowed", "re_held"))
    body = (functions + tick).replace("/opt/etc/init.d/", str(work) + "/").replace("/opt/bin/", str(work) + "/")
    script.write_text('''
TICK=0 RE_HELD= RE_HELD_AT=0 UNNICE=
RESTART_MAX=5 RESTART_DIR=$WORK RUN_DIR=$WORK OFF_FLAG=$WORK/off HEARTBEAT=$WORK/heartbeat
INITD=$FIXTURE BIN_DIR=$FIXTURE UPTIME_FILE=/proc/uptime
pidof() {
    if [ "$CASE" = multiple ] || { [ "$CASE" = restarted_multiple ] && [ -f "$WORK/crond-started" ]; }; then
        printf '123  456\t789\\n'
        return
    fi
    if [ "$CASE" = running ] || { [ "$CASE" != crond_failed ] && [ -f "$WORK/crond-started" ]; }; then
        echo 123
    fi
}
wc() { echo wc >> "$CALLS"; command wc "$@"; }
sleep() { :; }
vward_core_adaptive_pid() { [ "$CASE" = healthy ]; }
core_check() { echo core-check >> "$CALLS"; }
vward_update_pending() { [ "$CASE" = updating ]; }
vward_component_enabled() { [ "$CASE" != disabled ]; }
vward_note() { :; }
log_event() { printf '%s\\n' "$*" >> "$EVENTS"; }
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


shells = [["sh"]]
if shutil.which("busybox"):
    shells.append(["busybox", "sh"])
for shell in shells:
    with tempfile.TemporaryDirectory(prefix="vward-crond-recovery-") as tmp:
        work = Path(tmp)
        for name, result in {
            "S90crond": ': > "$WORK/crond-started"',
            "S91vward-route-engine": 'test "$CASE" != failed_start',
            "vward-tunnel-health.sh": ":",
            "vward-tunnel-guard.sh": ":",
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
            "updating": cron + tunnel,
            "disabled": cron + tunnel,
            "off": cron,
            "crond_failed": cron + route,
            "multiple": route,
            "restarted_multiple": cron + route,
            "running": route,
        }.items():
            check_tick(shell, work, case, expected)
    print(f"CROND_RECOVERY=PASS ({' '.join(shell)})")
