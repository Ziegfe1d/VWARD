#!/usr/bin/env python3
"""Concurrent readers share discovery, and invalidating a map cancels its publication."""

import os
import shutil
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
LIB = ROOT / "components/runtime/lib/vward-device-profile.sh"
LOCK_LIB = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
BUSYBOX = shutil.which("busybox")
SHELL = [BUSYBOX, "sh"] if BUSYBOX else ["sh"]


def wait_for(predicate):
    deadline = time.monotonic() + 8
    while time.monotonic() < deadline:
        if predicate():
            return
        time.sleep(0.02)
    raise AssertionError("the map builder did not reach the test barrier")


BUILD = r'''
. "$PROFILE"
vward_build_device_map() {
    M=; IFS= read -r M < "$TEST_DIR/interface"
    printf '%s\n' "$M" >> "$TEST_DIR/calls"
    while [ ! -e "$TEST_DIR/proceed" ]; do sleep 0.02; done
    [ "$M" != fail ] || return 1
    printf 'I\t%s\tBridge\tbr0\tprivate\n' "$M"
}
vward_device_map
'''

with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp)
    env = os.environ | {"PROFILE": str(LIB), "VWARD_ADMISSION_LIB": str(LOCK_LIB),
                        "VWARD_DEVICE_MAP_CACHE": str(t / "map"), "TEST_DIR": str(t),
                        "VWARD_NOW": str(int(time.time()) - 10)}
    interface, proceed, calls = (t / name for name in ("interface", "proceed", "calls"))
    cache = t / "map"

    def start():
        return subprocess.Popen(SHELL + ["-c", BUILD], env=env, text=True, stdout=subprocess.PIPE,
                                stderr=subprocess.PIPE, start_new_session=True)

    def finish(p):
        out, err = p.communicate(timeout=10)
        return p.returncode, out, err

    cache.write_text("I\tExpired\tBridge\tbr0\tprivate\n")
    old = time.time() - 600
    os.utime(cache, (old, old))
    interface.write_text("First\n")
    readers = [start() for _ in range(8)]
    try:
        wait_for(calls.exists)
        time.sleep(0.35)
        proceed.touch()
        for result in map(finish, readers):
            assert result[:2] == (0, "I\tFirst\tBridge\tbr0\tprivate\n"), result
        assert calls.read_text().splitlines() == ["First"], calls.read_text()
    finally:
        proceed.touch()
        for reader in readers:
            if reader.poll() is None:
                reader.kill()
                reader.communicate()

    def invalidate():
        subprocess.run(SHELL + ["-c", '. "$PROFILE"; vward_device_map_invalidate'],
                       env=env, check=True, timeout=5)

    invalidate()
    proceed.unlink()
    calls.unlink()
    stale = start()
    try:
        wait_for(calls.exists)
        interface.write_text("Second\n")
        invalidate()
        proceed.touch()
        assert finish(stale)[:2] == (1, ""), "invalidated build was returned to its caller"
        assert not cache.exists(), "invalidated build republished the old interface"
    finally:
        proceed.touch()
        if stale.poll() is None:
            stale.kill()
            stale.communicate()
    assert finish(start())[:2] == (0, "I\tSecond\tBridge\tbr0\tprivate\n")

    invalidate()
    interface.write_text("fail\n")
    assert finish(start())[:2] == (1, "") and not cache.exists()
    interface.write_text("Third\n")
    assert finish(start())[:2] == (0, "I\tThird\tBridge\tbr0\tprivate\n")

    invalidate()
    proceed.unlink()
    calls.unlink()
    killed = start()
    try:
        wait_for(calls.exists)
        os.killpg(killed.pid, signal.SIGKILL)
        assert finish(killed)[0] < 0 and not cache.exists()
    finally:
        proceed.touch()
        if killed.poll() is None:
            killed.kill()
            killed.communicate()
    assert finish(start())[:2] == (0, "I\tThird\tBridge\tbr0\tprivate\n")

    invalidate()
    cache.write_text("invalid map data\n")
    interface.write_text("Valid\n")
    assert finish(start())[:2] == (0, "I\tValid\tBridge\tbr0\tprivate\n"), "invalid fresh cache must be rebuilt"

    invalidate()
    other = t / "other"
    other.mkdir()
    cache.symlink_to(other, target_is_directory=True)
    calls.unlink()
    assert finish(start())[:2] == (1, ""), "an unexpected cache object cannot be used or replaced"
    assert not list(other.iterdir()) and cache.is_symlink() and not calls.exists(), "an invalid cache destination received a side effect"

    private_cache = t / "private-map"
    inaccessible_admission = t / "must-not-load"
    inaccessible_admission.write_text("exit 88\n")
    private = subprocess.run(SHELL + ["-c", BUILD.replace("\nvward_device_map\n", "\nvward_device_map_private\n")],
                             env=env | {"VWARD_ADMISSION_LIB": str(inaccessible_admission),
                                        "VWARD_DEVICE_MAP_CACHE": str(private_cache)}, text=True,
                             capture_output=True, timeout=5)
    assert private.returncode == 0 and private_cache.read_text() == "I\tValid\tBridge\tbr0\tprivate\n", "owned per-request discovery needs no shared election"
    assert not (t / "private-map.refresh").exists() and cache.is_symlink()

print("DEVICE_MAP_CONCURRENCY=PASS")
