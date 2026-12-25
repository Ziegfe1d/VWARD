#!/usr/bin/env python3
"""Offline dormant Core candidate proof, install, and rollback."""
import hashlib
from pathlib import Path
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
S91 = (ROOT / "components/runtime/init.d/S91vward-route-engine").read_text()

def verify_panel_core_update(s91):
    production = s91[s91.index("# ---- Autopodbor in Go"):s91.index('\ncase "$1" in')]
    source = (ROOT / "tools/vward-core/main.go").read_text()
    version = next(l.split('"')[1] for l in source.splitlines() if l.startswith("const componentVersion = "))
    for mode in ("success", "busy", "changed", "bad-version", "rollback", "same", "unknown", "changed-bytes", "untrusted-shell", "changed-release"):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            script, installed, wanted = root / "S91", root / "core", root / "wanted"
            script.write_text("#!/bin/sh\nprintf '%s\\n' \"$TEST_CORE_PIN\"\n")
            script.chmod(0o755)
            old = {"same": version, "unknown": "proto-5"}.get(mode, "0.0.9")
            installed.write_text(f'#!/bin/sh\nprintf "%s\\n" "vward-core {old} linux/mipsle"\n')
            target = "0.9.9" if mode == "bad-version" else version
            wanted.write_text(f'#!/bin/sh\nprintf "%s\\n" "vward-core {target} linux/mipsle"\n')
            installed.chmod(0o755)
            wanted.chmod(0o755)
            previous = installed.read_bytes()
            pin = hashlib.sha256(wanted.read_bytes()).hexdigest()
            (root / "engine.shell").touch()
            if mode == "untrusted-shell":
                (root / "engine.shell").chmod(0o664)

            harness = f"""
export TEST_CORE_PIN='{pin}'
VWARD_CORE_BIN='{installed}'
VWARD_CORE_SELF='{script}'
VWARD_CORE_PIDFILE='{d}/pid'
VWARD_CORE_FETCH_TRY='{d}/fetch-marker'
VWARD_UPDATE_STATE_DIR='{d}'
VWARD_ROUTE_ENGINE_ETC='{d}'
EVENT_LOG='{d}/events'
COMPONENT_ENABLED=1
{production}
core_arch() {{ echo mipsle; }}
core_sum() {{ echo {pin}; }}
route_engine_enabled() {{ :; }}
vward_update_pending() {{ return 1; }}
vward_core_adaptive_pid() {{ return 1; }}
vward_admission_enter() {{ :; }}
vward_admission_leave() {{ :; }}
control_lock() {{ :; }}
control_unlock() {{ :; }}
engine_restart() {{ touch '{d}/restarted'; return 1; }}
vward_fetch() {{
    while [ "$1" != -o ]; do shift; done
    shift
    gzip -c '{wanted}' > "$1"
    touch '{d}/downloaded'
    [ "{mode}" != changed ] || rm '{d}/engine.shell'
    if [ "{mode}" = changed-release ]; then
        cp '{script}' '{script}.new' && mv -f '{script}.new' '{script}'
    fi
}}
"""
            if mode == "rollback":
                # Fail only the post-rename version readback, not candidate validation.
                harness += f"""
eval "$(sed -n '/^core_version_of()/,/^)$/p' '{ROOT / "components/runtime/init.d/S91vward-route-engine"}' | sed '1s/core_version_of/base_version_of/')"
core_version_of() {{
    [ ! -e '{d}/downloaded' ] || [ "$1" != "$CORE_BIN" ] ||
        [ "$(sha256sum "$CORE_BIN" | cut -d' ' -f1)" != '{pin}' ] || return 1
    base_version_of "$@"
}}
"""
            harness += f"""
token=$(core_pinned_update | sed -n 's/^token=//p')
case '{mode}' in same|unknown|untrusted-shell) [ -z "$token" ] && exit 0; exit 92 ;; esac
[ "${{#token}}" = 64 ] || exit 91
[ '{mode}' != busy ] || touch '{d}/pid'
if [ '{mode}' = changed-bytes ]; then
    printf '%s\n' '# same version with different installed bytes' >> '{installed}'
fi
out=$(core_install "" "$token")
rc=$?
printf '%s\n' "$out"
case '{mode}' in
    success) [ "$rc" = 0 ] && [ "$out" = result=installed_inactive ] ;;
    busy|changed-bytes) [ "$rc" = 75 ] && [ ! -e '{d}/downloaded' ] ;;
    changed|changed-release) [ "$rc" = 75 ] && [ -e '{d}/downloaded' ] ;;
    bad-version) [ "$rc" = 1 ] && [ "$out" = error=candidate_version_mismatch ] ;;
    rollback) [ "$rc" = 1 ] && [ "$out" = error=readback_failed_rolled_back ] ;;
esac
"""
            proc = subprocess.run(["sh", "-c", harness], capture_output=True, text=True, timeout=30)
            assert proc.returncode == 0, (mode, proc.returncode, proc.stdout, proc.stderr)
            assert not (root / "restarted").exists(), mode
            expected = wanted.read_bytes() if mode == "success" else previous
            if mode == "changed-bytes":
                assert installed.read_bytes().startswith(previous), mode
            else:
                assert installed.read_bytes() == expected, mode
            if mode != "changed":
                assert (root / "engine.shell").is_file(), mode

verify_panel_core_update(S91)
def verify_control_lock_owner(s91):
    production = s91[s91.index("control_owner_alive()\n"):s91.index("\n\n", s91.index("}", s91.index("control_unlock()\n")))]
    with tempfile.TemporaryDirectory() as d:
        harness = f'''
CONTROL_LOCK="{d}/lock"
EVENT_LOG="{d}/events"
CONTROL_WAIT=0
{production}
(
    control_lock || exit 10
    IFS=' ' read -r self_pid _ < /proc/self/stat || exit 11
    [ "$(cat "$CONTROL_LOCK/pid")" = "$self_pid" ] || exit 12
    control_unlock
    [ ! -e "$CONTROL_LOCK" ] || exit 13
    control_lock || exit 14
    printf '%s\\n' "$$" > "$CONTROL_LOCK/pid"
    control_unlock
    [ "$(cat "$CONTROL_LOCK/pid")" = "$$" ] || exit 15
)
'''
        r = subprocess.run(["sh", "-c", harness], capture_output=True, text=True, timeout=5)
        assert r.returncode == 0, (r.returncode, r.stdout, r.stderr)


verify_control_lock_owner(S91)
print("CORE_PINNED_UPDATE=PASS")
