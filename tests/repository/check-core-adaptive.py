#!/usr/bin/env python3
"""Autopodbor in Go on the router (owner 11.11.2026).

1. S91 (core-install) pins exactly the reproducible builds (tools/vward-core/SHA256SUMS) and
   every pinned build is in tools/vward-core/dist (gunzip gives the pinned SHA-256).
2. S91's core block, taken as it is, with stand-ins for the shell engine and the core:
   no core yet -> fetched in the background once an hour, the shell engine runs; a core ->
   it runs (--apply), the shell engine is stopped first; core.observe -> no --apply; a core
   that dies at start -> the shell engine for an hour; engine.shell -> the core is stopped, the
   shell engine runs.
   fix.39: the Panel's switches go to the core as files it looks at itself (--observe-if
   adaptive.disabled, --ads-sandbox-if ads.sandbox): no restart is needed for «выкл». A core of
   an older build (its sum is not the pinned one) is started with the options of its own
   release and the pinned build is fetched in the background - before, an installed core was
   never replaced.
3. vward_core_adaptive_pid knows the core's process by its command line; while it runs the
   components agent does not start the shell engine and the shell reconciler stands aside.
4. Installing the core needs no new file in the package: the updater's target allowlist (2.0.10
   on the routers) takes only known files; the installer is «S91 core-install»."""
import gzip
import hashlib
import json
import os
import shlex
import shutil
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
S91 = (ROOT / "components/runtime/init.d/S91vward-route-engine").read_text()
LIB = ROOT / "components/runtime/lib/vward-runtime-admission.sh"


def fail(m):
    raise SystemExit(f"CORE_ADAPTIVE=FAIL: {m}")


# 1. Pins.
sums = {}
for line in (ROOT / "tools/vward-core/SHA256SUMS").read_text().splitlines():
    s, name = line.split()
    sums[name.replace("vward-core-linux-", "")] = s
for arch, s in sums.items():
    if f"{arch}) echo {s} ;;" not in S91:
        fail(f"S91 core_sum does not pin the {arch} build {s}")
    gz = ROOT / f"tools/vward-core/dist/vward-core-linux-{arch}.gz"
    if not gz.exists():
        fail(f"no {gz.name} in tools/vward-core/dist")
    if hashlib.sha256(gzip.decompress(gz.read_bytes())).hexdigest() != s:
        fail(f"{gz.name} is not the pinned build")

# 2. S91's core block.
BLOCK = S91[S91.index("# ---- Autopodbor in Go"):S91.index('\ncase "$1" in')]


def run(tmp: Path, script: str, stale=False) -> str:
    # The pinned sum: the stand-in core's own (the build this release wants) or another one.
    pinned = "echo 0000" if stale else '[ -f "$VWARD_CORE_BIN" ] && sha256sum "$VWARD_CORE_BIN" 2>/dev/null | cut -d" " -f1 || echo fixture-pin'
    h = tmp / "h.sh"
    h.write_text(f"""EVENT_LOG="{tmp}/events.log"
VWARD_CORE_BIN="{tmp}/share/vward-core" VWARD_CORE_SELF="{tmp}/install.sh"
VWARD_CORE_LOG="{tmp}/core.log" VWARD_CORE_FALLBACK="{tmp}/fallback" VWARD_CORE_FETCH_TRY="{tmp}/try"
VWARD_ROUTE_ENGINE_ETC="{tmp}/etc" VWARD_CORE_PIDFILE="{tmp}/run/core.pid"
VWARD_LAN_DEVICE=br0 VWARD_WAN_DEVICE=ppp0 VWARD_TUNNEL_DEVICE=opkgtun4
stop_service() {{ echo shell-stop >> "{tmp}/calls"; }}
start_service() {{ echo shell-start >> "{tmp}/calls"; }}
. "{LIB}"
{BLOCK}
core_arch() {{ echo test; }}
core_sum() {{ {pinned}; }}
# These legacy fixtures run through /bin/sh, not as actual ELF processes.
core_live_current() {{ vward_core_adaptive_pid >/dev/null; }}
{script}
""")
    return subprocess.run(["sh", str(h)], capture_output=True, text=True, timeout=60).stdout


def calls(tmp):
    p = tmp / "calls"
    out = p.read_text().split() if p.exists() else []
    p.unlink(missing_ok=True)
    return out


def fake_core(tmp: Path, dies=False):
    (tmp / "share").mkdir(exist_ok=True)
    c = tmp / "share/vward-core"
    body = "exit 3" if dies else 'echo "$@" > "%s/args"; sleep 60' % tmp
    c.write_text(f"#!/bin/sh\n[ \"$1\" = adaptive ] || exit 0\n{body}\n")
    c.chmod(0o755)


with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "etc").mkdir()
    (tmp / "install.sh").write_text(f'#!/bin/sh\necho "$@" >> "{tmp}/installed"\n')
    (tmp / "install.sh").chmod(0o755)
    # No core: fetched in the background, the shell engine runs.
    run(tmp, "engine_start")
    time.sleep(0.5)
    if calls(tmp) != ["shell-start"] or (tmp / "installed").read_text().split() != ["core-install"]:
        fail("no core: the shell engine and one background fetch")
    run(tmp, "engine_start")
    time.sleep(0.5)
    if len((tmp / "installed").read_text().splitlines()) != 1:
        fail("the fetch is tried at most once an hour")
    calls(tmp)
    # A core: it runs with --apply, the shell engine stopped first.
    fake_core(tmp)
    out = run(tmp, "engine_start")
    pid = (tmp / "run/core.pid").read_text().strip()
    try:
        if "Autopodbor (Go) started" not in out or calls(tmp) != ["shell-stop"]:
            fail(f"the core starts and the shell engine goes: {out!r}")
        args = (tmp / "args").read_text().split()
        if args[:1] != ["adaptive"] or "--apply" not in args or args[args.index("--tunnel-dev") + 1] != "opkgtun4" or args[args.index("--lan") + 1] != "br0":
            fail(f"core arguments: {args}")
        if "CORE_STARTED" not in (tmp / "events.log").read_text():
            fail("CORE_STARTED not logged")
        # One word for the mode (the owner's journal read «mode=apply--apply» until fix.39.1).
        if "|mode=apply\n" not in (tmp / "events.log").read_text() or "--apply" in (tmp / "events.log").read_text():
            fail(f"CORE_STARTED mode: {(tmp / 'events.log').read_text()[-200:]!r}")
        # fix.39: the switches are files the core reads while it runs.
        if args[args.index("--observe-if") + 1] != f"{tmp}/etc/adaptive.disabled" or args[args.index("--ads-sandbox-if") + 1] != f"{tmp}/etc/ads.sandbox" \
                or args[args.index("--dnsblock-off-if") + 1] != f"{tmp}/etc/dnsblock.off" \
                or args[args.index("--ads-on-if") + 1] != f"{tmp}/etc/ads.on":
            fail(f"the Panel's switch files are not given to the core: {args}")
        if (tmp / "share/vward-core.sum").read_text().strip() != hashlib.sha256((tmp / "share/vward-core").read_bytes()).hexdigest():
            fail("the checked core's sum is kept beside it")
        if len((tmp / "installed").read_text().splitlines()) != 1:
            fail("the pinned build is installed: nothing is fetched")
        # 3. The helper knows it; a second start does nothing.
        got = subprocess.run(["sh", "-c", f'VWARD_CORE_PIDFILE="{tmp}/run/core.pid"; . "{LIB}"; vward_core_adaptive_pid'], capture_output=True, text=True).stdout.strip()
        if got != pid:
            fail(f"vward_core_adaptive_pid: {got!r} != {pid}")
        if "already running" not in run(tmp, "engine_start") or calls(tmp):
            fail("a running core is left alone")
        # engine.shell: the core goes, the shell engine runs.
        (tmp / "etc/engine.shell").write_text("")
        run(tmp, "engine_start")
        if calls(tmp) != ["shell-start"] or (tmp / "run/core.pid").exists():
            fail("engine.shell keeps the shell engine")
        (tmp / "etc/engine.shell").unlink()
        # core.observe: no --apply.
        (tmp / "etc/core.observe").write_text("")
        run(tmp, "engine_start")
        calls(tmp)
        if "--apply" in (tmp / "args").read_text().split():
            fail("core.observe must run without --apply")
        run(tmp, "core_stop")
        (tmp / "etc/core.observe").unlink()
        # Autopodbor switched off in the Panel: the pinned core still runs with --apply and is told
        # the file - it stops writing itself, and writes again when the file goes.
        (tmp / "etc/adaptive.disabled").write_text("")
        run(tmp, "engine_start")
        calls(tmp)
        args = (tmp / "args").read_text().split()
        if "--apply" not in args or "--observe-if" not in args:
            fail(f"Autopodbor off: the core is told the switch file: {args}")
        run(tmp, "core_stop")
        # An older build (not the pinned sum): the options of its own release - no new ones, the
        # switch as before - and the pinned build fetched in the background, once.
        (tmp / "try").unlink()
        run(tmp, "engine_start", stale=True)
        time.sleep(0.5)
        calls(tmp)
        args = (tmp / "args").read_text().split()
        if "--observe-if" in args or "--ads-sandbox-if" in args or "--ads-on-if" in args or "--dnsblock-off-if" in args or "--apply" in args:
            fail(f"an older build gets only the options it knows (Autopodbor off: no --apply): {args}")
        if (tmp / "installed").read_text().split() != ["core-install", "core-install"]:
            fail("an older build: the pinned one is fetched in the background")
        run(tmp, "core_stop")
        (tmp / "etc/adaptive.disabled").unlink()
        run(tmp, "engine_start", stale=True)
        time.sleep(0.5)
        calls(tmp)
        if "--apply" not in (tmp / "args").read_text().split() or len((tmp / "installed").read_text().splitlines()) != 2:
            fail("an older build works on (--apply); the fetch is not started twice within the hour")
        run(tmp, "core_stop")
        (tmp / "etc/core.observe").write_text("")
    finally:
        subprocess.run(["pkill", "-f", f"{tmp}/share/vward-core"], capture_output=True)
    # A core that dies at start: the shell engine, and for an hour.
    (tmp / "etc/core.observe").unlink()
    fake_core(tmp, dies=True)
    run(tmp, "engine_start")
    if calls(tmp) != ["shell-stop", "shell-start"] or not (tmp / "fallback").exists():
        fail("a core that does not start: the shell engine")
    if "CORE_START_FAILED" not in (tmp / "events.log").read_text():
        fail("CORE_START_FAILED not logged")
    fake_core(tmp)
    run(tmp, "engine_start")
    if calls(tmp) != ["shell-start"]:
        fail("within the hour after a failed start: the shell engine")

# A marker for a previous release must not delay the newly pinned core.
with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "install.sh").write_text(f'#!/bin/sh\necho "$@" >> "{tmp}/installed"\n')
    (tmp / "install.sh").chmod(0o755)
    (tmp / "try").write_text("previous-pin\n")
    run(tmp, "core_fetch", stale=True)
    time.sleep(0.5)
    if not (tmp / "installed").exists() or (tmp / "installed").read_text().split() != ["core-install"]:
        fail("a fresh marker for the old pin delayed the new core")
    run(tmp, "core_fetch", stale=True)
    time.sleep(0.5)
    if (tmp / "installed").read_text().split() != ["core-install"]:
        fail("a fresh marker for the current pin did not throttle a duplicate download")



def verify_activation_generation(s91):
    production = s91[s91.index("# ---- Autopodbor in Go"):s91.index('\ncase "$1" in')]
    for mode in ("pending", "rollback", "replaced", "committed"):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            script = root / "S91"
            script.write_text("generation A\n")
            (root / "committed.state").write_text("installed_version=A\n")
            installed = root / "core"
            shutil.copyfile("/bin/tail" if mode == "pending" else "/bin/false", installed)
            installed.chmod(0o755)
            active = subprocess.Popen([str(installed), "-f", "/dev/null"]) if mode == "pending" else None
            try:
                wanted = root / "wanted"
                shutil.copyfile("/bin/sleep" if active else "/bin/true", wanted)
                pin = hashlib.sha256(wanted.read_bytes()).hexdigest()
                marker = root / "try"
                marker.write_text(pin + "\ngeneration-A\n")
                if active:
                    replacement = root / "replacement"
                    shutil.copyfile(wanted, replacement)
                    replacement.chmod(0o755)
                    replacement.replace(installed)
                harness = f'''
VWARD_CORE_BIN={shlex.quote(str(installed))}
VWARD_CORE_SELF={shlex.quote(str(script))}
VWARD_CORE_FETCH_TRY={shlex.quote(str(marker))}
VWARD_CORE_FALLBACK={shlex.quote(str(root / "fallback"))}
VWARD_UPDATE_STATE_DIR={shlex.quote(d)}
VWARD_ROUTE_ENGINE_ETC={shlex.quote(d)}
EVENT_LOG={shlex.quote(str(root / "events"))}
COMPONENT_ENABLED=1
{production}
core_arch() {{ echo fixture; }}
core_sum() {{ echo {pin}; }}
vward_core_adaptive_pid() {{ if [ -f "{d}/replacement.pid" ]; then cat "{d}/replacement.pid"; else {"echo " + str(active.pid) if active else "return 1"}; fi; }}
core_release_pin() {{ echo {pin}; }}
vward_component_enabled() {{ :; }}
# BusyBox ls -i pads the inode field to seven columns.
ls() {{ command ls "$@" | sed 's/^/    /'; }}
vward_admission_enter() {{ :; }}
vward_admission_leave() {{ :; }}
control_lock() {{ [ -f "{d}/available" ]; }}
control_unlock() {{ :; }}
core_restart() {{
    echo restarted >> "{d}/restarts"
    "$CORE_BIN" 30 </dev/null >/dev/null 2>&1 &
    echo "$!" > "{d}/replacement.pid"
    sleep 0.1
}}
vward_fetch() {{
    while [ "$1" != -o ]; do shift; done
    shift
    gzip -c "{wanted}" > "$1"
    touch "{d}/downloaded"
    if [ "{mode}" = rollback ]; then
        printf '%s\\n' "{pin}" generation-B > "{marker}"
        printf '%s\\n' "{pin}" generation-A2 > "{marker}"
    elif [ "{mode}" = committed ]; then
        cp "$CORE_COMMITTED" "$CORE_COMMITTED.next"
        mv "$CORE_COMMITTED.next" "$CORE_COMMITTED"
    else
        cp "$CORE_SELF" "$CORE_SELF.next"
        mv "$CORE_SELF.next" "$CORE_SELF"
    fi
}}
'''
                if mode == "pending":
                    harness += f'''
result=$(core_install)
rc=$?
[ "$rc" = 75 ] && [ "$result" = "result=activation_pending" ] || exit 91
[ ! -e "{d}/restarts" ] && [ ! -e "{d}/downloaded" ] || exit 92
touch "{d}/available"
[ "$(core_install)" = "result=activated" ] || exit 93
[ "$(cat "{d}/restarts")" = restarted ]
'''
                else:
                    harness += f'''
touch "{d}/available"
result=$(VWARD_CORE_FETCH_TOKEN=generation-A core_install)
rc=$?
[ "$rc" = 75 ] && [ "$result" = "error=release_changed" ] || exit 94
[ -e "{d}/downloaded" ] &&
    [ "$(sha256sum "$CORE_BIN" | cut -d' ' -f1)" != "{pin}" ]
'''
                proc = subprocess.run(["sh", "-c", harness], capture_output=True, text=True, timeout=30)
                assert proc.returncode == 0, (mode, proc.returncode, proc.stdout, proc.stderr)
            finally:
                if (root / "replacement.pid").exists():
                    try:
                        os.kill(int((root / "replacement.pid").read_text()), signal.SIGTERM)
                    except ProcessLookupError:
                        pass
                if active is not None:
                    active.terminate()
                    active.wait()

verify_activation_generation(S91)

def verify_panel_core_update(s91):
    production = s91[s91.index("# ---- Autopodbor in Go"):s91.index('\ncase "$1" in')]
    source = (ROOT / "tools/vward-core/main.go").read_text()
    version = next(l.split('"')[1] for l in source.splitlines() if l.startswith("const componentVersion = "))
    assert ('CORE_PIN_VERSION=' + version + '\n') in s91
    for mode in ("success", "busy", "changed", "bad-version", "rollback", "same", "unknown"):
        with tempfile.TemporaryDirectory() as d:
            root = Path(d)
            script, installed, wanted = root / "S91", root / "core", root / "wanted"
            script.write_text("generation A\n")
            old = {"same": version, "unknown": "proto-5"}.get(mode, "0.0.9")
            installed.write_text(f'#!/bin/sh\nprintf "%s\\n" "vward-core {old} linux/mipsle"\n')
            target = "0.9.9" if mode == "bad-version" else version
            wanted.write_text(f'#!/bin/sh\nprintf "%s\\n" "vward-core {target} linux/mipsle"\n')
            installed.chmod(0o755)
            wanted.chmod(0o755)
            previous = installed.read_bytes()
            pin = hashlib.sha256(wanted.read_bytes()).hexdigest()
            (root / "engine.shell").touch()
            harness = f"""
VWARD_CORE_BIN='{installed}'
VWARD_CORE_SELF='{script}'
VWARD_CORE_PIDFILE='{d}/pid'
VWARD_CORE_FETCH_TRY='{d}/fetch-marker'
VWARD_UPDATE_STATE_DIR='{d}'
VWARD_ROUTE_ENGINE_ETC='{d}'
EVENT_LOG='{d}/events'
{production}
core_arch() {{ echo mipsle; }}
core_sum() {{ echo {pin}; }}
core_release_pin() {{ echo {pin}; }}
vward_core_adaptive_pid() {{ return 1; }}
vward_admission_enter() {{ :; }}
vward_admission_leave() {{ :; }}
control_lock() {{ :; }}
control_unlock() {{ :; }}
core_restart() {{ touch '{d}/restarted'; return 1; }}
vward_fetch() {{
    while [ "$1" != -o ]; do shift; done
    shift
    gzip -c '{wanted}' > "$1"
    touch '{d}/downloaded'
    [ "{mode}" != changed ] || rm '{d}/engine.shell'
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
case '{mode}' in same|unknown) [ -z "$token" ] && exit 0; exit 92 ;; esac
[ "${{#token}}" = 64 ] || exit 91
[ '{mode}' != busy ] || touch '{d}/pid'
out=$(core_install "$token")
rc=$?
printf '%s\n' "$out"
case '{mode}' in
    success) [ "$rc" = 0 ] && [ "$out" = result=installed_inactive ] ;;
    busy) [ "$rc" = 75 ] && [ ! -e '{d}/downloaded' ] ;;
    changed) [ "$rc" = 75 ] && [ -e '{d}/downloaded' ] ;;
    bad-version) [ "$rc" = 1 ] && [ "$out" = error=candidate_version_mismatch ] ;;
    rollback) [ "$rc" = 1 ] && [ "$out" = error=readback_failed_rolled_back ] ;;
esac
"""
            proc = subprocess.run(["sh", "-c", harness], capture_output=True, text=True, timeout=30)
            assert proc.returncode == 0, (mode, proc.returncode, proc.stdout, proc.stderr)
            assert not (root / "restarted").exists(), mode
            assert installed.read_bytes() == (wanted.read_bytes() if mode == "success" else previous), mode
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

# fix.39.1: the core that already runs is checked too - an update of VWARD does not restart it
# (15.11.2026: fix.39 installed, the core of fix.37 kept running). core_check_running: the pinned
# build running - nothing; another build running - the pinned one fetched in the background, once
# within the hour, CORE_OUTDATED in the journal; no core running - nothing (its start checks).
with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "etc").mkdir()
    (tmp / "install.sh").write_text(f'#!/bin/sh\necho "$@" >> "{tmp}/installed"\n')
    (tmp / "install.sh").chmod(0o755)
    if "result=not_running" not in run(tmp, "core_check_running"):
        fail("no core running: nothing to check")
    fake_core(tmp)
    run(tmp, "engine_start")
    calls(tmp)
    try:
        out = run(tmp, "core_check_running")
        if "result=unchanged" not in out or (tmp / "installed").exists():
            fail(f"the pinned build running: nothing fetched: {out!r}")
        (tmp / "try").unlink(missing_ok=True)
        out = run(tmp, "core_check_running", stale=True)
        time.sleep(0.5)
        if "result=fetching" not in out or (tmp / "installed").read_text().split() != ["core-install"]:
            fail(f"another build running: the pinned one fetched: {out!r}")
        if "|CORE_OUTDATED|" not in (tmp / "events.log").read_text():
            fail("CORE_OUTDATED not logged")
        out = run(tmp, "core_check_running", stale=True)
        time.sleep(0.5)
        if "result=fetch_pending" not in out or len((tmp / "installed").read_text().split()) != 1:
            fail(f"within the hour the fetch is not started again: {out!r}")
        if (tmp / "events.log").read_text().count("|CORE_OUTDATED|") != 1:
            fail("CORE_OUTDATED once, not every check")
        run(tmp, "core_stop")
    finally:
        subprocess.run(["pkill", "-f", f"{tmp}/share/vward-core"], capture_output=True)
for word in ("    core-check)\n        core_check_running", "|core-install|core-check|core-service-plan|core-service-apply}"):
    if word not in S91:
        fail(f"S91 core-check: {word!r} missing")

# The components agent asks it: on its first round with the core running, then once an hour; in
# the background, never on its own hot path.
SUPV = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
if "vward_core_adaptive_pid >/dev/null || { core_check; return 0; }" not in SUPV:
    fail("the components agent must check the running core")
cc = SUPV[SUPV.index("CORE_CHECK_AT=\ncore_check()"):SUPV.index("keep_route_engine()")]
with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "init.d").mkdir()
    s91 = tmp / "init.d/S91vward-route-engine"
    s91.write_text(f'#!/bin/sh\necho "$1" >> "{tmp}/asked"\n')
    s91.chmod(0o755)
    up = tmp / "uptime"

    def tick(uptimes):
        script = f'INITD="{tmp}/init.d" UPTIME_FILE="{up}" UNNICE=\n{cc}\n'
        for u in uptimes:
            script += f'echo "{u}.00 1.00" > "{up}"; core_check\n'
        subprocess.run(["sh", "-c", script], timeout=30)
        time.sleep(0.5)
        p = tmp / "asked"
        got = p.read_text().split() if p.exists() else []
        p.unlink(missing_ok=True)
        return got

    if tick([100]) != ["core-check"]:
        fail("the first round asks at once")
    if tick([100, 110, 3699]) != ["core-check"]:
        fail("not again within the hour")
    if tick([100, 3700, 3710, 7300]) != ["core-check"] * 3:
        fail("once an hour after that")

# core_install: a local build stands in for the download (file://), its sum for the pinned one.
with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    dist = tmp / "dist"
    dist.mkdir()
    subprocess.run(["go", "build", "-o", str(tmp / "core-amd64"), "."], cwd=ROOT / "tools/vward-core", check=True,
                   env={**os.environ, "CGO_ENABLED": "0"})
    raw = (tmp / "core-amd64").read_bytes()
    (dist / "vward-core-linux-amd64.gz").write_bytes(gzip.compress(raw))
    good = hashlib.sha256(raw).hexdigest()
    (dist / "vward-core-linux-mipsle.gz").write_bytes((ROOT / "tools/vward-core/dist/vward-core-linux-mipsle.gz").read_bytes())

    def install(arch, extra=""):
        h = tmp / "i.sh"
        h.write_text(f"""EVENT_LOG="{tmp}/events.log" VWARD_CORE_BIN="{tmp}/share/vward-core" VWARD_CORE_URL="file://{dist}"
VWARD_CORE_ARCH={arch}
vward_fetch() {{ curl "$@"; }}
vward_admission_enter() {{ :; }}
vward_admission_leave() {{ :; }}
control_lock() {{ :; }}
control_unlock() {{ :; }}
vward_component_enabled() {{ return 1; }}
{BLOCK}
{extra}
core_release_pin() {{ core_sum "$(core_arch)"; }}
core_install
""")
        return subprocess.run(["sh", str(h)], capture_output=True, text=True, timeout=120).stdout.strip()

    sum_amd64 = f'core_sum() {{ [ "$1" = amd64 ] && echo {good}; }}'
    if install("amd64", sum_amd64) != "result=changed" or not os.access(tmp / "share/vward-core", os.X_OK):
        fail("core_install: a good build is installed")
    if (tmp / "share/vward-core.sum").read_text().strip() != good:
        fail("core_install: the installed build's sum is kept beside it")
    # The real program knows the options S91 gives the pinned build (an unknown one would end it).
    usage = subprocess.run([str(tmp / "share/vward-core"), "adaptive", "--help"], capture_output=True, text=True).stderr
    for opt in ("-observe-if", "-ads-sandbox-if", "-ads-on-if", "-dnsblock-off-if"):
        if opt not in usage:
            fail(f"the core does not know {opt}")
    if install("amd64", sum_amd64) != "result=unchanged":
        fail("core_install: the same build again is unchanged")
    (dist / "vward-core-linux-amd64.gz").write_bytes(gzip.compress(raw + b"x"))
    (tmp / "share/vward-core").write_bytes(b"#!/bin/sh\n")
    (tmp / "share/vward-core").chmod(0o755)
    if install("amd64", sum_amd64) != "error=checksum_mismatch" or (tmp / "share/vward-core").read_bytes() != b"#!/bin/sh\n":
        fail("core_install: a changed download is refused and the old program stays")
    mips = tmp / "mipsle-probe"
    mips.write_bytes(gzip.decompress((dist / "vward-core-linux-mipsle.gz").read_bytes()))
    mips.chmod(0o755)
    try:  # qemu binfmt on the host runs it: then this case says nothing
        runs_here = subprocess.run([str(mips), "version"], capture_output=True).returncode == 0
    except OSError:
        runs_here = False
    if not runs_here and install("mipsle") != "error=binary_not_runnable":
        fail("core_install: a build for another processor does not replace the program")
    if "CORE_INSTALLED" not in (tmp / "events.log").read_text() or "CORE_INSTALL_FAILED|checksum_mismatch" not in (tmp / "events.log").read_text():
        fail("core_install journal lines")

# 3. One writer of AdaptiveAuto.
SUP = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
REC = (ROOT / "components/route-reconciler/scripts/vward-route-reconciler.sh").read_text()
keep = SUP[SUP.index("keep_route_engine()"):]
if keep.index("vward_core_adaptive_pid") > keep.index("start_of route-engine"):
    fail("the components agent must not start the shell engine while the core runs")
if REC.index("vward_core_adaptive_pid") > REC.index("ndmc"):
    fail("the shell reconciler must stand aside while the core runs")

# 4. Nothing new in the package.
if "vward-core-install" in (ROOT / "config/components/package-map.tsv").read_text():
    fail("a new file in the package map: the installed updater would refuse it")
for word in ("core-install)", "core_install()", "CORE_INSTALLED", "checksum_mismatch"):
    if word not in S91:
        fail(f"S91 core-install: {word} missing")
# 5. Its journal in the Panel (and in «Все журналы»), with the zone written out.
API = (ROOT / "web/cgi-bin/api.cgi").read_text()
JS = (ROOT / "web/assets/vward-console.js").read_text()
CMD = (ROOT / "tools/vward-core/cmd_adaptive.go").read_text()
# A router that lived before (owner 12.11.2026): on the core's first start the names already in
# AdaptiveAuto are rechecked, as the shell engine rechecked the whole group (TestAdoptGroupOnFirstStart).
if "firstStart := os.IsNotExist(ownedErr)" not in CMD or "owned.AdoptGroup(inGroup(m), time.Now())" not in CMD or "OWNED_ADOPTED" not in CMD:
    fail("the core's first start must recheck the names already in AdaptiveAuto")
if "echo /opt/var/log/vward-core-adaptive.log" not in API or "{ id: 'core', label: 'Автоподбор (Go)' }" not in JS:
    fail("the core's journal is not a Panel journal")
if '"2006-01-02T15:04:05-0700"' not in CMD or 'log.put("STATS"' not in CMD:
    fail("the core's journal: the zone in every line and an hourly summary")
# Fresh service plans use the established admission slot and route lock. The
# core receives a read-only request only while both are held.
with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "tmp").mkdir()
    (tmp / "share").mkdir()
    core = tmp / "share/vward-core"
    core.write_text("""#!/bin/sh
case "$1" in
    service-route-plan-fresh) result=plan ;;
    service-route-apply) result=apply; [ "$(cat "$4/pid")" = "$PPID" ] || exit 2 ;;
    *) exit 2 ;;
esac
[ -d "$VWARD_ROOT_PREFIX/tmp/vward-route-change.lock" ] || exit 3
set -- "$VWARD_ROOT_PREFIX/tmp/vward-runtime-active/"route-engine.*
[ -d "$1" ] || exit 4
printf '%s\n' "$result"
""")
    core.chmod(0o755)
    prefix = f'export VWARD_ROOT_PREFIX="{tmp}"\nCOMPONENT_ENABLED=1\n'
    result = run(tmp, prefix + 'core_service_operation plan; echo "rc=$?"', stale=False)
    if result.splitlines() != ["plan", "rc=0"]:
        fail(f"fresh planner lacks admission or the route lock: {result!r}")
    if (tmp / "tmp/vward-route-change.lock").exists() or any((tmp / "tmp/vward-runtime-active").glob("route-engine.*")):
        fail("fresh planner did not release its admission and route lock")
    result = run(tmp, prefix + 'vward_lock_take "$VWARD_ROOT_PREFIX/tmp/vward-route-change.lock" || exit 1\n'
                 'core_service_operation plan; echo "rc=$?"\n'
                 'vward_lock_release "$VWARD_ROOT_PREFIX/tmp/vward-route-change.lock"', stale=False)
    if result.splitlines() != ["rc=75"]:
        fail(f"fresh planner bypassed a live route lock: {result!r}")
    result = run(tmp, prefix + 'core_service_operation apply; echo "rc=$?"', stale=False)
    if result.splitlines() != ["apply", "rc=0"]:
        fail(f"service writer lacks the shared lock or admission: {result!r}")
    pending = tmp / "opt/var/backups/vward/console-config-recovery/smartdns.fixture"
    pending.mkdir(parents=True)
    result = run(tmp, prefix + 'core_service_operation apply; echo "rc=$?"', stale=False)
    if result.splitlines() != ["rc=75"]:
        fail(f"service writer bypassed unresolved DNS recovery: {result!r}")
    pending.rmdir()
    (tmp / "tmp/vward-update-requested").touch()
    result = run(tmp, prefix + 'core_service_operation plan; echo "rc=$?"', stale=False)
    if result.splitlines() != ["rc=75"]:
        fail(f"fresh planner bypassed updater admission: {result!r}")

print("CORE_ADAPTIVE=PASS")
