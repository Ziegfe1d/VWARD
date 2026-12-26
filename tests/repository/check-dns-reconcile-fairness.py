#!/usr/bin/env python3
"""The actual supervisor DNS tick functions, isolated jobs and real lock admission."""
import os
from pathlib import Path
import subprocess
import tempfile
import time

ROOT=Path(__file__).resolve().parents[2]
SUP=ROOT/"components/runtime/scripts/vward-cron-supervisor.sh"
ADMISSION=ROOT/"components/runtime/lib/vward-runtime-admission.sh"
source=SUP.read_text()
functions=source[source.index("DNS_MEDIA_STATE="):source.index("dns_front_tick()")]
with tempfile.TemporaryDirectory() as work:
    p=Path(work)
    (p/"state/auto").mkdir(parents=True)
    (p/"state/media-owned").touch()
    (p/"state/auto/media-owned").touch()
    (p/"ticks.sh").write_text(functions)
    helper=p/"dns"
    helper.write_text('''#!/bin/sh
set -eu
. "$ADMISSION"
if ! vward_lock_take "$TESTDIR/route.lock"; then
    echo "$1 busy" >> "$TESTDIR/events"
    exit 1
fi
echo "$1 start" >> "$TESTDIR/events"
sleep 1
echo "$1 end" >> "$TESTDIR/events"
vward_lock_release "$TESTDIR/route.lock"
''')
    helper.chmod(0o700)
    env=os.environ | {
        "ADMISSION":str(ADMISSION),"TESTDIR":str(p),
        "VWARD_DNS_PILOT_STATE":str(p/"state"),"VWARD_DNS_MEDIA_BIN":str(helper),"VWARD_DNS_PAIR_LOCK":str(p/"pair.lock"),"UNNICE":"",
    }
    script=r'''
set -eu
. "$ADMISSION"
. "$TESTDIR/ticks.sh"
if command -v dns_pair_tick >/dev/null 2>&1; then
    dns_pair_tick
    # Model an unavailable PID-start read directly after fork; a live worker
    # must not be duplicated just because its start-time read was unavailable.
    first_pid=$DNS_PAIR_PID
    DNS_PAIR_START=
    dns_pair_tick
    [ "$DNS_PAIR_PID" = "$first_pid" ] || exit 49
    wait "$DNS_PAIR_PID"
    dns_pair_tick
    wait "$DNS_PAIR_PID"
else
    dns_media_tick
    dns_auto_tick
    sleep 3
    dns_media_tick
    dns_auto_tick
    sleep 3
fi
'''
    for cmd in (["sh"],):
        (p/"events").write_text("")
        r=subprocess.run(cmd+["-c",script],env=env,capture_output=True,text=True,timeout=20)
        assert r.returncode==0,(r.stdout,r.stderr)
        events=(p/"events").read_text().splitlines()
        assert events==[
            "media-reconcile start","media-reconcile end","auto-sync start","auto-sync end",
            "auto-sync start","auto-sync end","media-reconcile start","media-reconcile end",
        ],events
    # Restart while the old pair is inside its first helper. New supervisor
    # must not start a competing worker; the orphan should not run auto.
    (p/"events").write_text("")
    preamble='. "$ADMISSION"; . "$TESTDIR/ticks.sh"; '
    old=subprocess.Popen(["sh","-c",preamble+'dns_pair_tick; while ! grep -q "start" "$TESTDIR/events"; do sleep .02; done'],env=env)
    old.wait(timeout=5)
    restarted=subprocess.run(["sh","-c",preamble+'dns_pair_tick; wait "$DNS_PAIR_PID"'],env=env,capture_output=True,text=True,timeout=5)
    assert restarted.returncode==0,(restarted.stdout,restarted.stderr)
    deadline=time.monotonic()+5
    while time.monotonic()<deadline and ((p/"pair.lock").exists() or "media-reconcile end" not in (p/"events").read_text()):
        time.sleep(.025)
    assert (p/"events").read_text().splitlines()==["media-reconcile start","media-reconcile end"],(p/"events").read_text()
    assert not (p/"pair.lock").exists()
    r=subprocess.run(["sh","-c",preamble+'dns_pair_tick; wait "$DNS_PAIR_PID"'],env=env,capture_output=True,text=True,timeout=5)
    assert r.returncode==0,(r.stdout,r.stderr)
    assert (p/"events").read_text().splitlines()==[
        "media-reconcile start","media-reconcile end","media-reconcile start","media-reconcile end","auto-sync start","auto-sync end",
    ],(p/"events").read_text()
print("DNS_RECONCILE_FAIRNESS=PASS (alternating priority, unavailable readback, supervisor restart, no duplicate worker)")
