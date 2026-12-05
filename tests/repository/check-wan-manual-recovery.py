#!/usr/bin/env python3
"""Manual WAN recovery tool: renew, reconnect, shared lock, ownership marker, signals."""

import os
import re
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
TOOL = ROOT / "components/wan-guard/scripts/vward-wan-recovery.sh"
GUARD = ROOT / "components/wan-guard/scripts/vward-wan-guard.sh"
UPDATER = ROOT / "components/update-engine/vward-update-common-base.sh"


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


source = TOOL.read_text()
if '"ISP"' in source or "IFACE=" in source or "EXECUTED=NO" in source:
    fail("the manual tool must use the profile interface and really execute")

with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    (tmp / "root/tmp").mkdir(parents=True)
    profile = tmp / "profile.sh"
    profile.write_text('vward_profile_load(){ VWARD_WAN_INTERFACE=Uplink7; }\n'
                       'vward_interface_state(){ printf "%s\\n" "${WAN_TEST_INTERFACE_STATE:-up}"; }\n')
    ndmc = tmp / "ndmc"
    ndmc.write_text(f"""#!/bin/sh
echo "$2" >> "{tmp}/calls"
case "$2" in
  *" down")
    [ ! -e "{tmp}/fail-down" ] || {{ printf '%s\\n' "error: rejected"; exit 1; }}
    [ ! -e "{tmp}/lose-down-reply" ] || {{ printf '%s\\n' "socket error: connection reset"; exit 1; }}
    if [ -e "{tmp}/reject-down" ]; then printf '%s\\n' "error: rejected"; exit 0; fi
    if [ -e "{tmp}/pause-down" ]; then
        : > "{tmp}/down-started"
        while [ ! -e "{tmp}/release-down" ]; do sleep 0.02; done
    fi
    ;;
  *" up")
    [ ! -e "{tmp}/fail-up" ] || exit 1
    if [ -e "{tmp}/pause-up" ]; then
        : > "{tmp}/up-started"
        while [ ! -e "{tmp}/release-up" ]; do sleep 0.02; done
    fi
    ;;
esac
exit 0
""")
    ndmc.chmod(0o755)
    rec = tmp / "rec"; marker = rec / "owned-down"
    lock = tmp / "root/tmp/vward-wan-guard.lock.d"
    env = os.environ | {
        "VWARD_PROFILE_LIB": str(profile), "NDMC": str(ndmc), "VWARD_ROOT_PREFIX": str(tmp / "root"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_WAN_GUARD_LOCK": str(lock), "VWARD_WAN_RECOVERY_DIR": str(rec),
        "VWARD_WAN_RECOVERY_LOG": str(tmp / "recovery.log"), "VWARD_WAN_MANUAL_COOLDOWN": "0",
        "VWARD_WAN_BOUNCE_WAIT": "0",
    }

    def calls():
        f = tmp / "calls"
        return f.read_text().splitlines() if f.exists() else []

    def check_updater_activity(expected):
        command = '. "$1"; if vu_activity_clear; then echo clear; else printf "%s\n" "$VU_ACTIVITY_WHY"; fi'
        result = subprocess.run(["sh", "-c", command, "updater", str(UPDATER)], env=env,
                                text=True, capture_output=True, timeout=10)
        if result.returncode or result.stdout.strip() != expected:
            fail(f"updater activity: expected {expected}, got {result.stdout!r} {result.stderr!r}")

    def run(request, expect, rc, **extra):
        (tmp / "calls").unlink(missing_ok=True)
        r = subprocess.run(["sh", str(TOOL), request], env=env | extra, text=True, capture_output=True)
        if expect not in r.stdout.splitlines() or r.returncode != rc:
            fail(f"{request}: rc={r.returncode} out={r.stdout!r} err={r.stderr!r}, expected {expect} rc={rc}")
        if lock.exists():
            fail(f"{request}: lock left behind")
        return calls()

    run("reboot", "ERROR=INVALID_REQUEST", 64)
    if calls():
        fail("an invalid request must not reach the router")

    if run("dhcp-renew", "RESULT=DONE", 0) != ["interface Uplink7 ip dhcp client renew"]:
        fail("renew must use the profile interface")
    if run("wan-bounce", "ERROR=WAN_STATE_UNVERIFIED", 1, WAN_TEST_INTERFACE_STATE="down") or marker.exists():
        fail("manual WAN shutdown must be left alone")
    if run("wan-bounce", "ERROR=WAN_STATE_UNVERIFIED", 1, WAN_TEST_INTERFACE_STATE="unknown") or marker.exists():
        fail("unavailable WAN state must not authorize down")
    if run("wan-bounce", "RESULT=DONE", 0) != ["interface Uplink7 down", "interface Uplink7 up"] or marker.exists():
        fail("bounce must take the interface down and up and clear its marker")

    (tmp / "fail-down").touch()
    if run("wan-bounce", "ERROR=DOWN_UNVERIFIED", 1) != ["interface Uplink7 down"] or marker.exists():
        fail("a rejected down must not be followed by up or leave a marker")
    (tmp / "fail-down").unlink()
    (tmp / "reject-down").touch()
    if run("wan-bounce", "ERROR=DOWN_FAILED", 1) != ["interface Uplink7 down"] or marker.exists():
        fail("a textual refusal must not authorize recovery")
    (tmp / "reject-down").unlink()
    (tmp / "lose-down-reply").touch()
    if run("wan-bounce", "ERROR=DOWN_UNVERIFIED", 1) != ["interface Uplink7 down"] or marker.exists():
        fail("a missing reply must not authorize WAN up")
    (tmp / "lose-down-reply").unlink()
    if (rec / "owned-down.unverified").read_text().strip() != "Uplink7":
        fail("an unconfirmed command must leave evidence")
    (tmp / "foreign").write_text("Uplink7\n")
    marker.symlink_to(tmp / "foreign")
    if run("dhcp-renew", "ERROR=INCOMPLETE_BOUNCE", 1) or not marker.is_symlink():
        fail("a linked marker must not authorize WAN up")
    marker.unlink()

    (tmp / "fail-up").touch()
    run("wan-bounce", "ERROR=UP_FAILED", 1)
    if marker.read_text().strip() != "Uplink7":
        fail("a bounce that did not come back must keep the marker for WAN Guard")
    run("dhcp-renew", "ERROR=INCOMPLETE_BOUNCE", 1)
    (tmp / "fail-up").unlink()
    if run("dhcp-renew", "RESULT=DONE", 0) != ["interface Uplink7 up", "interface Uplink7 ip dhcp client renew"] or marker.exists():
        fail("an unfinished bounce must be completed before anything else")

    # Cooldown between manual actions.
    run("dhcp-renew", "ERROR=COOLDOWN", 75, VWARD_WAN_MANUAL_COOLDOWN="60")

    # The lock is shared with WAN Guard: a live guard run blocks, a dead one is reclaimed.
    holder = subprocess.Popen(["sh", "-c", "sleep 30", "vward-wan-guard.sh"])
    try:
        lock.mkdir(); (lock / "pid").write_text(f"{holder.pid}\n")
        r = subprocess.run(["sh", str(TOOL), "dhcp-renew"], env=env, text=True, capture_output=True)
        if "ERROR=BUSY" not in r.stdout or r.returncode != 75 or not lock.exists():
            fail("a running WAN Guard must block manual actions and keep its lock")
    finally:
        holder.kill(); holder.wait()
    run("dhcp-renew", "RESULT=DONE", 0)

    # TERM while the interface is down: it is brought back up.
    (tmp / "calls").unlink(missing_ok=True)
    p = subprocess.Popen(["sh", str(TOOL), "wan-bounce"], env=env | {"VWARD_WAN_BOUNCE_WAIT": "2"}, text=True,
                         stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    for _ in range(50):
        if marker.exists():
            break
        time.sleep(0.05)
    p.send_signal(signal.SIGTERM)
    out, _ = p.communicate(timeout=20)
    if "ERROR=INTERRUPTED" not in out or calls()[-1] != "interface Uplink7 up" or marker.exists():
        fail(f"TERM during a bounce must restore the interface: {out!r} {calls()}")

    # Keenetic has applied down, and the reply is still in flight when the
    # calling process disappears. A second job must wait for that command.
    guard_source = GUARD.read_text()
    guard_functions = ["wg_recovery_dir", "wg_num", "wg_reset_fail", "wg_reset_all", "wg_bucket_count", "wg_bucket_inc", "wan_recover"]
    automatic = """
. "$VWARD_PROFILE_LIB"; vward_profile_load
. "$VWARD_ADMISSION_LIB"
LOCKDIR=$VWARD_WAN_GUARD_LOCK; REC_DIR=$VWARD_WAN_RECOVERY_DIR; REC_LOG=$VWARD_WAN_RECOVERY_LOG
WAN_BOUNCE_MARKER=$REC_DIR/owned-down
CONFIRM_FAILURES=1; BOUNCE_COOLDOWN=0; MAX_BOUNCE_HOUR=10; MAX_BOUNCE_DAY=10; DETAIL=test
WAN_BOUNCE_PHASE=IDLE; WAN_CANCEL_REQUESTED=0
vward_agent_acts(){ return 0; }
vward_lock_take "$LOCKDIR" || exit 98
""" + "\n".join(re.search(rf"^{fn}\(\)\n\{{\n.*?^\}}$", guard_source, re.M | re.S).group()
                for fn in guard_functions) + "\nwan_recover PHY_DOWN"
    for cmd in (["sh", str(TOOL), "wan-bounce"], ["sh", "-c", automatic]):
        for name in ("calls", "down-started", "release-down"):
            (tmp / name).unlink(missing_ok=True)
        (tmp / "pause-down").touch()
        p = subprocess.Popen(cmd, env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        try:
            deadline = time.monotonic() + 5
            while not (tmp / "down-started").exists() and p.poll() is None and time.monotonic() < deadline:
                time.sleep(0.01)
            if not (tmp / "down-started").exists():
                fail("the mock router did not start down")
            p.kill()
            p.wait(timeout=5)
            check_updater_activity("lock:vward-wan-guard.lock.d")
            r = subprocess.run(["sh", str(TOOL), "dhcp-renew"], env=env, text=True, capture_output=True, timeout=10)
            if "ERROR=BUSY" not in r.stdout or calls() != ["interface Uplink7 down"]:
                fail("a second job ran before the interrupted down command finished")
        finally:
            (tmp / "release-down").touch()
            if p.poll() is None:
                p.kill()
                p.wait(timeout=5)
        deadline = time.monotonic() + 5
        while not marker.exists() and time.monotonic() < deadline:
            time.sleep(0.01)
        if not marker.exists() or marker.read_text().strip() != "Uplink7":
            fail("the accepted down command lost its recovery marker with its caller")
        if run("dhcp-renew", "RESULT=DONE", 0) != ["interface Uplink7 up", "interface Uplink7 ip dhcp client renew"]:
            fail("a later job must complete interrupted down before renewing")

    # An acknowledged up clears ownership even if the caller disappears.
    (tmp / "calls").unlink()
    (tmp / "pause-up").touch()
    marker.write_text("Uplink7\n")
    p = subprocess.Popen(["sh", str(TOOL), "dhcp-renew"], env=env, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    try:
        deadline = time.monotonic() + 5
        while not (tmp / "up-started").exists() and p.poll() is None and time.monotonic() < deadline:
            time.sleep(0.01)
        if not (tmp / "up-started").exists():
            fail("the mock router did not start up")
        p.kill()
        p.wait(timeout=5)
        check_updater_activity("lock:vward-wan-guard.lock.d")
        r = subprocess.run(["sh", str(TOOL), "dhcp-renew"], env=env, text=True, capture_output=True, timeout=10)
        if "ERROR=BUSY" not in r.stdout or calls() != ["interface Uplink7 up"]:
            fail("an interrupted up must finish before the next job")
    finally:
        (tmp / "release-up").touch()
        if p.poll() is None:
            p.kill()
            p.wait(timeout=5)
    deadline = time.monotonic() + 5
    while marker.exists() and time.monotonic() < deadline:
        time.sleep(0.01)
    if marker.exists():
        fail("acknowledged up left stale recovery authority")
    if run("dhcp-renew", "RESULT=DONE", 0) != ["interface Uplink7 ip dhcp client renew"]:
        fail("the next job repeated an acknowledged up")

    check_updater_activity("clear")

    # An update in progress blocks manual actions.
    (tmp / "root/tmp/vward-update-requested").write_text("x")
    run("dhcp-renew", "ERROR=UPDATER_BUSY", 75)
    (tmp / "root/tmp/vward-update-requested").unlink()

    log = (tmp / "recovery.log").read_text()
    for action in ("MANUAL_DHCP_RENEW", "MANUAL_WAN_BOUNCE", "MANUAL_BOUNCE_RECOVERY", "MANUAL_WAN_BOUNCE_INTERRUPTED"):
        if f"action={action} interface=Uplink7" not in log:
            fail(f"recovery log misses {action}")

print("WAN_MANUAL_RECOVERY=PASS")
