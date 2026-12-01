#!/usr/bin/env python3
"""Run S92 and the supervisor's startup against an isolated runtime directory."""

import os
import shutil
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
RUNTIME = ROOT / "components/runtime"


def wait_for(check, reason):
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        if check():
            return
        time.sleep(0.02)
    raise AssertionError(reason)


def pids(path):
    return list(map(int, path.read_text().split())) if path.exists() else []


def still_running(pid):
    stat = Path(f"/proc/{pid}/stat")
    try:
        return stat.read_text().rsplit(") ", 1)[1][0] != "Z"
    except FileNotFoundError:
        return False


def check_startup(shell, work):
    supervisor = work / "vward-cron-supervisor.sh"
    init = work / "S92vward-runtime"
    pidfile = work / "supervisor.pid"
    lock = work / "supervisor.lock"
    log = work / "supervisor.log"
    attempts = work / "attempts"
    owners = work / "owners"
    held = work / "held"
    resume = work / "resume"

    def runtime_paths(source):
        return (source.replace("/opt/var/run/vward/cron-supervisor.pid", str(pidfile))
                .replace("/tmp/vward-cron-supervisor.lock", str(lock))
                .replace("/opt/var/log/vward-cron-supervisor.log", str(log))
                .replace("mkdir -p /opt/var/run/vward /opt/var/log", ":"))

    init.write_text(runtime_paths((RUNTIME / "init.d/S92vward-runtime").read_text())
                    .replace("/opt/bin/vward-cron-supervisor.sh", str(supervisor)))
    setup = runtime_paths((RUNTIME / "scripts/vward-cron-supervisor.sh").read_text().split("# Boot watch.", 1)[0])
    assert setup.count("INTERVAL=10") == 1
    setup = setup.replace("INTERVAL=10", f'INTERVAL=10\nprintf "%s\\n" "$$" >> "{attempts}"', 1)
    publish = 'echo $$ > "$PIDFILE"'
    assert setup.count(publish) == 1
    setup = setup.replace(publish, f'''if [ "${{TEST_PAUSE:-}}" = yes ]; then
    : > "{held}"
    while [ ! -e "{resume}" ]; do sleep 0.02; done
fi
{publish}''', 1)
    supervisor.write_text(setup + f'\nprintf "%s\\n" "$$" >> "{owners}"\nwhile :; do sleep 0.05; done\n')
    supervisor.chmod(0o700)
    env = os.environ | {"VWARD_ADMISSION_LIB": str(RUNTIME / "lib/vward-runtime-admission.sh")}
    first = subprocess.Popen([str(supervisor)], env=env | {"TEST_PAUSE": "yes"})
    second = None
    try:
        wait_for(held.exists, "the first supervisor never reached PID publication")
        second = subprocess.Popen(shell + [str(init), "start"], env=env,
                                  text=True, stdout=subprocess.PIPE, stderr=subprocess.PIPE)
        wait_for(lambda: len(pids(attempts)) == 2, "S92 never attempted to start a second supervisor")
        contender = pids(attempts)[1]
        wait_for(lambda: contender in pids(owners) or not still_running(contender),
                 "the second process did not finish its lock attempt")
        resume.touch()
        out, err = second.communicate(timeout=10)
        assert second.returncode == 0, (out, err)
        wait_for(lambda: first.pid in pids(owners), "the first supervisor never published")
        assert pids(owners) == [first.pid], f"parallel starts ran two supervisors: {pids(owners)}"
        assert pids(pidfile) == [first.pid]
        subprocess.run(shell + [str(init), "start"], env=env, timeout=10, check=True,
                       capture_output=True)
        assert len(pids(attempts)) == 2, "starting an already running supervisor forked another process"

        # A SIGKILL leaves its metadata behind. The next normal start must recover it.
        first.kill()
        first.wait(timeout=5)
        out = subprocess.run(shell + [str(init), "start"], env=env, text=True,
                             capture_output=True, timeout=10, check=True)
        assert len(pids(owners)) == 2, out.stdout
        replacement = pids(owners)[1]
        assert pids(pidfile) == [replacement]
        subprocess.run(shell + [str(init), "stop"], env=env, timeout=10, check=True,
                       capture_output=True)
        wait_for(lambda: not pidfile.exists(), "shutdown left a published PID behind")

        # Older versions recorded just a PID, which may have been reused.
        with subprocess.Popen(["sleep", "20"]) as unrelated:
            try:
                lock.mkdir(exist_ok=True)
                (lock / "pid").write_text(f"{unrelated.pid}\n")
                subprocess.run(shell + [str(init), "start"], env=env, timeout=10,
                               check=True, capture_output=True)
                assert len(pids(owners)) == 3
                assert pids(pidfile) == pids(owners)[2:]
                assert unrelated.poll() is None, "startup signalled an unrelated process"
            finally:
                unrelated.terminate()
        subprocess.run(shell + [str(init), "stop"], env=env, timeout=10, check=True,
                       capture_output=True)

        # Interrupt the current service before it has made its PID visible.
        held.unlink()
        resume.unlink()
        with subprocess.Popen([str(supervisor)], env=env | {"TEST_PAUSE": "yes"}) as interrupted:
            try:
                wait_for(held.exists, "the supervisor did not reach PID publication")
                assert not pidfile.exists()
            finally:
                interrupted.kill()
                interrupted.wait(timeout=5)
        subprocess.run(shell + [str(init), "start"], env=env, timeout=10, check=True,
                       capture_output=True)
        assert len(pids(owners)) == 4
        assert pids(pidfile) == pids(owners)[3:]
    finally:
        resume.touch()
        if second and second.poll() is None:
            second.kill()
            second.communicate(timeout=5)
        for pid in pids(attempts):
            cmdline = Path(f"/proc/{pid}/cmdline")
            try:
                if os.fsencode(supervisor) in cmdline.read_bytes().split(b"\0"):
                    os.kill(pid, signal.SIGTERM)
                    wait_for(lambda: not still_running(pid), "fixture supervisor did not stop")
            except (FileNotFoundError, ProcessLookupError):
                pass
        first.wait(timeout=5)


shells = [["sh"]]
if shutil.which("busybox"):
    shells.append(["busybox", "sh"])
for shell in shells:
    with tempfile.TemporaryDirectory(prefix="vward-supervisor-startup-") as work:
        check_startup(shell, Path(work))
    print(f"SUPERVISOR_STARTUP=PASS ({' '.join(shell)})")
