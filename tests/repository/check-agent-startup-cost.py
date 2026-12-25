#!/usr/bin/env python3
"""Skipped cron jobs must not discover the router or write an unrelated catalog."""

import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
BUSYBOX = shutil.which("busybox")
SHELL = [BUSYBOX, "sh"] if BUSYBOX else ["sh"]
GUARD = ROOT / "components/tunnel-guard/scripts"
RECONCILER = ROOT / "components/route-reconciler/scripts/vward-route-reconciler.sh"
ADS = ROOT / "components/ads-privacy-guard/scripts"


def run(script, env, *args):
    return subprocess.run(SHELL + [str(script), *args], env=env, text=True, capture_output=True, timeout=10)


with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp)
    (t / "tmp").mkdir()
    parts = t / "components"
    parts.mkdir()
    profile, reads = t / "profile.sh", t / "profile-read"
    profile.write_text(f"vward_profile_load() {{ printf 'read\\n' >> '{reads}'; return 1; }}\n")
    pid = str(os.getpid())
    proc = t / "proc"
    (proc / pid).mkdir(parents=True)
    cmdline = proc / pid / "cmdline"
    cmdline.write_text("/opt/share/vward/core/vward-core adaptive\n")
    (t / "core.pid").write_text(pid + "\n")
    env = {
        "PATH": os.environ["PATH"], "VWARD_ROOT_PREFIX": str(t), "VWARD_PROFILE_LIB": str(profile),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_COMPONENT_STATE": str(parts), "VWARD_CORE_PIDFILE": str(t / "core.pid"), "VWARD_PROC": str(proc),
    }
    (parts / "tunnel-guard.disabled").touch()
    for script, skipped in (
        (RECONCILER, "it reconciles AdaptiveAuto itself"),
        (GUARD / "vward-tunnel-health.sh", "COMPONENT_DISABLED=tunnel-guard"),
        (GUARD / "vward-tunnel-guard.sh", "COMPONENT_DISABLED=tunnel-guard"),
    ):
        result = run(script, env)
        assert result.returncode == 0 and skipped in result.stdout and not reads.exists(), (
            script.name, "idle run initialized the device profile", result.returncode, result.stdout, result.stderr
        )

    # A stale PID must not disable the shell fallback. The active paths must
    # still load a profile and handle failure before reaching the router.
    cmdline.write_text("/usr/bin/sleep 120\n")
    assert run(RECONCILER, env).returncode == 1 and reads.read_text() == "read\n"
    reads.unlink()
    assert run(GUARD / "vward-tunnel-health.sh", env, "dns-rules").returncode == 1 and reads.read_text() == "read\n"
    reads.unlink()
    (parts / "tunnel-guard.disabled").unlink()
    for name in ("vward-tunnel-health.sh", "vward-tunnel-guard.sh"):
        assert run(GUARD / name, env).returncode == 1 and reads.read_text() == "read\n"
        reads.unlink()

    # The profile may take seconds to load. Recheck ownership before a
    # previously eligible shell invocation proceeds to reconciliation.
    profile.write_text(f"vward_profile_load() {{ printf 'vward-core adaptive\\n' > '{cmdline}'; }}\n")
    result = run(RECONCILER, env)
    assert result.returncode == 0 and "it reconciles AdaptiveAuto itself" in result.stdout, result
    assert not (t / "tmp/vward-runtime-active").exists()

    cmdline.write_text("/usr/bin/sleep 120\n")
    profile.write_text(f"vward_profile_load() {{ :; }}\n"
                       f"vward_spread() {{ printf 'vward-core adaptive\\n' > '{cmdline}'; }}\n"
                       f"vward_admission_enter() {{ touch '{t}/unexpected-admission'; return 75; }}\n")
    result = run(RECONCILER, env)
    assert result.returncode == 0 and "it reconciles AdaptiveAuto itself" in result.stdout, (
        "Go ownership must be rechecked after the scheduled delay", result
    )
    assert not (t / "tmp/vward-runtime-active").exists()

    assert not (t / "unexpected-admission").exists()

    etc, state = t / "ads-etc", t / "ads-state"
    etc.mkdir()
    (etc / "ads-privacy-guard.conf").write_text("ENABLED=1\n")
    registry, custom = t / "sources.json", t / "custom.json"
    registry.write_text('{"sources":[]}\n')
    custom.write_text('{"sources":[{"id":"custom-0123456789","url":"https://example.test/list","format":"domains"}]}\n')
    tick_bin, ticks = t / "dns-tick", t / "ticks"
    tick_bin.write_text(f'#!/bin/sh\nprintf "%s\\n" "$1" >> "{ticks}"\n')
    tick_bin.chmod(0o700)
    env.update({
        "VWARD_ADS_LIB": str(ROOT / "components/ads-privacy-guard/lib/vward-ads-privacy-common.sh"),
        "VWARD_ADS_JQ": shutil.which("jq"), "VWARD_ADS_ETC": str(etc), "VWARD_ADS_STATE": str(state),
        "VWARD_ADS_BACKUP_ROOT": str(t / "backup"), "VWARD_ADS_LOG_DIR": str(t / "log"),
        "VWARD_ADS_SOURCE_REGISTRY": str(registry), "VWARD_ADS_CUSTOM_SOURCES": str(custom),
        "VWARD_ADS_DNS_GUARD": str(tick_bin), "ADS_REQUIRE_SECURE_CONFIG": "0",
        "VWARD_ADS_DEVICE_PROFILE_LIB": str(t / "missing-profile"), "VWARD_DNS_CHAIN_STATE": str(t / "chain"),
    })
    scheduler = ADS / "vward-ads-privacy-scheduler.sh"
    result = run(scheduler, env, "dns")
    assert result.returncode == 0 and "SCHEDULER=DNS_TICK" in result.stdout and ticks.read_text() == "tick\n", result
    merged = state / "source-registry.merged.json"
    assert not merged.exists(), "scheduled DNS tick rewrote the custom-source catalog"
    result = run(ADS / "vward-ads-privacy-dns-guard.sh", env, "status")
    assert result.returncode == 0 and "chain_state=" in result.stdout, result
    assert not merged.exists(), "DNS status rewrote the custom-source catalog"

    # Orphan DNS recovery is independent of the ad-filtering switch.
    (parts / "ads-privacy-guard.disabled").touch()
    (t / "uptime").write_text("300.00 1.00\n")
    env.update(VWARD_UPTIME_FILE=str(t / "uptime"), VWARD_ADS_ORPHAN_MARK=str(t / "orphan-last"))
    result = run(scheduler, env)
    assert result.returncode == 0 and ticks.read_text() == "tick\norphan\n", result
    assert not merged.exists(), "orphan DNS check rewrote the custom-source catalog"

print("AGENT_STARTUP_COST=PASS")
