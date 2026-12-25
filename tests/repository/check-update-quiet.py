#!/usr/bin/env python3
"""An update stops VWARD's programs before replacing them; nothing may bring them back meanwhile.
On a router the real-time watcher saw the stopped route engine as fallen, asked the components
agent, which the request itself started again: every automatic update ended in «Could not quiesce».

- The update engine stops the real-time watcher before the programs (the components agent
  starts it again on resume).
- While an update is requested or under way, a request to the components agent is refused and
  does not start it; the watcher's actions are only logged."""

import os
import re
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def fail(message: str) -> None:
    raise SystemExit(f"UPDATE_QUIET=FAIL: {message}")


base = (ROOT / "components/update-engine/vward-update-common-base.sh").read_text()
q = re.search(r"^vu_runtime_quiesce\(\) \{\n.*?^\}\n", base, re.S | re.M)
if not q:
    fail("no vu_runtime_quiesce")
body = q.group(0)
if "vward-sentinel.sh}\" stop" not in body or body.index("vward-sentinel.sh}\" stop") > body.index("S92vward-runtime stop"):
    fail("the watcher is not stopped before the components agent")

adm = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
act = ROOT / "components/runtime/scripts/vward-sentinel-act.sh"
shells = [["sh"]]
busybox = shutil.which("busybox")
if busybox:
    shells.append([busybox, "ash"])

for shell in shells:
    with tempfile.TemporaryDirectory() as tmp:
        t = Path(tmp)
        (t / "tmp").mkdir()
        init = t / "S92"; init.write_text(f"#!/bin/sh\necho started >> {t}/init.log\n"); init.chmod(0o755)
        # Model the installed supervisor separately from its init stub. The
        # publisher deliberately refuses to recreate its queue after uninstall.
        runner = t / "opt/bin/vward-cron-supervisor.sh"
        runner.parent.mkdir(parents=True)
        runner.write_bytes((ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_bytes())
        env = dict(os.environ, VWARD_ROOT_PREFIX=str(t), VWARD_AGENT_REQ=str(t / "req"), VWARD_AGENT_PIDFILE=str(t / "none.pid"),
                   VWARD_AGENT_INIT=str(init), VWARD_ADMISSION_LIB=str(adm), VWARD_SENTINEL_LOG=str(t / "sentinel.log"))

        def ask():
            return subprocess.run(shell + ["-c", f'. "{adm}"; vward_agent_ask start:route-engine'], env=env, capture_output=True, text=True, timeout=20).returncode

        def watcher():
            return subprocess.run(shell + [str(act), "down", "route-engine"], env=env, capture_output=True, text=True, timeout=20)

        pending = t / "req/start:route-engine"
        log = t / "init.log"

        def quiet():
            return not log.exists() and not pending.exists()

        if ask() != 75 or not quiet() or (t / "req").exists():
            fail(f"{shell}: an uninstalled/non-executable supervisor must not start or recreate a request")
        runner.chmod(0o700)

        if ask() != 0 or not pending.exists() or log.read_text() != "started\n":
            fail(f"{shell}: without an update the request is made and the agent started once")
        log.unlink(); pending.unlink()

        for marker in ("vward-update-requested", "vward-update.lock"):
            m = t / "tmp" / marker
            m.mkdir() if marker.endswith(".lock") else m.write_text("token\n")
            rc = ask()
            if rc != 75 or not quiet():
                fail(f"{shell}: during an update ({marker}) the request is refused and nothing starts: rc={rc}")
            r = watcher()
            if r.returncode != 0 or not quiet() or "down|route-engine|update" not in (t / "sentinel.log").read_text():
                fail(f"{shell}: during an update ({marker}) the watcher's action only logs: rc={r.returncode}")
            m.rmdir() if m.is_dir() else m.unlink()
            (t / "sentinel.log").unlink()
            # Normal operation resumes after each updater marker is retired.
            r = watcher()
            if r.returncode != 0 or not pending.exists() or log.read_text() != "started\n":
                fail(f"{shell}: normal watcher request after {marker} retirement was not admitted")
            log.unlink(); pending.unlink()

        runner.unlink()
        (t / "req").rmdir()
        if ask() != 75 or not quiet() or (t / "req").exists():
            fail(f"{shell}: a caller after uninstall must not recreate its request or start the agent")
    print(f"{shell[-1]} update admission and resume PASS")
print("UPDATE_QUIET=PASS")
