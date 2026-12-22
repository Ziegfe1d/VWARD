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
import shutil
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
GATE_START = S91.index("route_engine_enabled()\n")
GATE_END = S91.index("\n}\n", GATE_START) + 3
BLOCK = S91[GATE_START:GATE_END] + S91[S91.index("# ---- Autopodbor in Go"):S91.index('\ncase "$1" in')]


def run(tmp: Path, script: str, stale=False, pinned=None, include_stderr=False) -> str:
    # The pinned sum: the stand-in core's own (the build this release wants) or another one.
    if stale:
        pinned = "0" * 64
    sum_cmd = f"echo {pinned}" if pinned else (
        'if [ -x "$VWARD_CORE_BIN" ]; then sha256sum "$VWARD_CORE_BIN" | cut -d" " -f1; '
        f'else echo {"9" * 64}; fi'
    )
    h = tmp / "h.sh"
    h.write_text(f"""EVENT_LOG="{tmp}/events.log"
VWARD_CORE_BIN="{tmp}/share/vward-core" VWARD_CORE_SELF="{tmp}/install.sh"
VWARD_CORE_LOG="{tmp}/core.log" VWARD_CORE_FALLBACK="{tmp}/fallback" VWARD_CORE_FETCH_TRY="{tmp}/try"
VWARD_ROUTE_ENGINE_ETC="{tmp}/etc" VWARD_CORE_PIDFILE="{tmp}/run/core.pid"
VWARD_ROOT_PREFIX="{tmp}/root"
VWARD_LAN_DEVICE=br0 VWARD_WAN_DEVICE=ppp0 VWARD_TUNNEL_DEVICE=opkgtun4
stop_service() {{ echo shell-stop >> "{tmp}/calls"; }}
start_service() {{ echo shell-start >> "{tmp}/calls"; }}
. "{LIB}"
{BLOCK}
core_arch() {{ echo test; }}
core_sum() {{ {sum_cmd}; }}
{script}
""")
    r = subprocess.run(["sh", str(h)], capture_output=True, text=True, timeout=60)
    return r.stdout + (r.stderr if include_stderr else "")


def calls(tmp):
    p = tmp / "calls"
    out = p.read_text().split() if p.exists() else []
    p.unlink(missing_ok=True)
    return out


def requested_installs(tmp):
    p = tmp / "installed"
    return [line.split()[0] for line in p.read_text().splitlines()] if p.exists() else []


def fake_core(tmp: Path, dies=False):
    (tmp / "share").mkdir(exist_ok=True)
    c = tmp / "share/vward-core"
    body = "exit 3" if dies else 'echo "$@" > "%s/args"; sleep 60' % tmp
    c.write_text(f"#!/bin/sh\n[ \"$1\" = adaptive ] || exit 0\n{body}\n")
    c.chmod(0o755)


def running_core(tmp: Path):
    """Run a host executable from the core's path and record its actual PID."""
    core = tmp / "share/vward-core"
    core.parent.mkdir(exist_ok=True)
    shutil.copyfile("/bin/sh", core)
    core.chmod(0o755)
    (tmp / "run").mkdir(exist_ok=True)
    proc = subprocess.Popen([f"{core} adaptive", "-c", "read hold"], executable=core, stdin=subprocess.PIPE)
    (tmp / "run/core.pid").write_text(f"{proc.pid}\n")
    return proc


with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "etc").mkdir()
    (tmp / "install.sh").write_text(f'#!/bin/sh\necho "$@" >> "{tmp}/installed"\n')
    (tmp / "install.sh").chmod(0o755)
    old_pin, new_pin = "1" * 64, "2" * 64
    (tmp / "try").write_text(f"{old_pin}\n")
    proc = running_core(tmp)
    try:
        core = tmp / "share/vward-core"
        sum_file = core.with_suffix(".sum")
        sum_file.write_text(f"{hashlib.sha256(core.read_bytes()).hexdigest()}\n")
        out = run(tmp, "core_check_running", pinned=new_pin)
        if "result=fetching" not in out:
            fail(f"a fresh pin bypasses a previous release's recent fetch marker: {out!r}")
        out = run(tmp, "core_check_running", pinned=new_pin)
        if "result=fetch_pending" not in out:
            fail(f"a second check of the same pin respects its retry window: {out!r}")
        out = run(tmp, "core_status", pinned=new_pin)
        if out.splitlines() != [f"expected_sha256={new_pin}", "installed=outdated", "running=outdated"]:
            fail(f"an old disk and running core are visible against a new pin: {out!r}")
        candidate = tmp / "candidate"
        shutil.copyfile("/bin/true", candidate)
        candidate.chmod(0o755)
        new_pin = hashlib.sha256(candidate.read_bytes()).hexdigest()
        candidate.replace(core)
        sum_file.write_text(f"{new_pin}\n")
        out = run(tmp, f'sha256sum() {{ touch "{tmp}/status-hashed"; }}; core_status', pinned=new_pin)
        if out.splitlines() != [f"expected_sha256={new_pin}", "installed=current", "running=outdated"]:
            fail(f"a replaced disk still has an older running image: {out!r}")
        if (tmp / "status-hashed").exists():
            fail("core_status must not hash an executable")
        out = run(tmp, "core_check_running", pinned=new_pin)
        if "result=activating" not in out:
            fail(f"retry activation when disk is already current: {out!r}")
    finally:
        proc.stdin.close()
        proc.wait(timeout=5)


with tempfile.TemporaryDirectory() as t:
    tmp = Path(t)
    (tmp / "etc").mkdir()
    (tmp / "install.sh").write_text(f'#!/bin/sh\necho "$@" >> "{tmp}/installed"\n')
    (tmp / "install.sh").chmod(0o755)
    # No core: fetched in the background, the shell engine runs.
    run(tmp, "engine_start")
    time.sleep(0.5)
    if calls(tmp) != ["shell-start"] or requested_installs(tmp) != ["core-install"]:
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
        if requested_installs(tmp) != ["core-install", "core-install"]:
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
    proc = running_core(tmp)
    core = tmp / "share/vward-core"
    core.with_suffix(".sum").write_text(f"{hashlib.sha256(core.read_bytes()).hexdigest()}\n")
    try:
        out = run(tmp, "core_check_running")
        if "result=unchanged" not in out or (tmp / "installed").exists():
            fail(f"the pinned build running: nothing fetched: {out!r}")
        (tmp / "try").unlink(missing_ok=True)
        out = run(tmp, "core_check_running", stale=True)
        time.sleep(0.5)
        if "result=fetching" not in out or requested_installs(tmp) != ["core-install"]:
            fail(f"another build running: the pinned one fetched: {out!r}")
        if "|CORE_OUTDATED|" not in (tmp / "events.log").read_text():
            fail("CORE_OUTDATED not logged")
        out = run(tmp, "core_check_running", stale=True)
        time.sleep(0.5)
        if "result=fetch_pending" not in out or requested_installs(tmp) != ["core-install"]:
            fail(f"within the hour the fetch is not started again: {out!r}")
        if (tmp / "events.log").read_text().count("|CORE_OUTDATED|") != 1:
            fail("CORE_OUTDATED once, not every check")
    finally:
        proc.stdin.close()
        proc.wait(timeout=5)
for word in ("    core-check)\n        core_check_running", "|core-install|core-check|core-status|core-service-plan|core-service-apply}"):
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

    def install(arch, extra="", worker_pin="", self_pin=None, blocked=False, activate=False, lock_busy=False):
        worker = tmp / "S91vward-route-engine"
        worker.write_text(f"#!/bin/sh\necho {good if self_pin is None else self_pin}\n")
        worker.chmod(0o755)
        h = tmp / "i.sh"
        h.write_text(f"""EVENT_LOG="{tmp}/events.log" VWARD_CORE_BIN="{tmp}/share/vward-core" VWARD_CORE_URL="file://{dist}"
VWARD_CORE_ARCH={arch}
VWARD_CORE_SELF="{worker}" VWARD_CORE_FALLBACK="{tmp}/fallback" COMPONENT_ENABLED={int(activate)}
VWARD_CORE_PIDFILE="{tmp}/run/core.pid" PLANNED_FLAG="{tmp}/planned"
vward_update_pending() {{ return {0 if blocked else 1}; }}
vward_component_enabled() {{ return 0; }}
vward_admission_enter() {{ return 0; }}
vward_admission_leave() {{ return 0; }}
control_lock() {{ return {int(lock_busy)}; }}
control_unlock() {{ return 0; }}
stop_request() {{ :; }}
stop_service() {{ :; }}
start_service() {{ echo shell-start >> "{tmp}/calls"; }}
vward_fetch() {{ curl "$@"; }}
{BLOCK}
core_start() {{ echo core-start >> "{tmp}/calls"; }}
{extra}
core_install "{worker_pin}"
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
    disk = tmp / "share/vward-core"
    disk.unlink()
    proc = running_core(tmp)
    try:
        if install("amd64", sum_amd64) != "result=changed" or proc.poll() is not None:
            fail("an installed artifact alone does not prove that the running process changed")
        if install("amd64", sum_amd64, activate=True, lock_busy=True) != "error=control_busy" or proc.poll() is not None:
            fail("a busy control lock leaves the old process available for a later activation")
        if install("amd64", sum_amd64, activate=True) != "result=unchanged" or calls(tmp) != ["core-start"]:
            fail("core-install retries activation even if the on-disk pin no longer needs a download")
        proc.wait(timeout=5)
        if (tmp / "planned").exists():
            fail("completed activation clears the planned restart flag")
    finally:
        proc.stdin.close()
        proc.wait(timeout=5)
    newer = raw + b"\x00"
    newer_sum = hashlib.sha256(newer).hexdigest()
    sum_newer = f'core_sum() {{ [ "$1" = amd64 ] && echo {newer_sum}; }}'
    (dist / "vward-core-linux-amd64.gz").write_bytes(gzip.compress(newer))
    if install("amd64", sum_newer, worker_pin=good, self_pin=newer_sum) != "result=superseded" or disk.read_bytes() != raw:
        fail("a worker from the previous release cannot switch this release's core")
    if install("amd64", sum_newer, self_pin=good) != "result=superseded" or disk.read_bytes() != raw:
        fail("a pin that changes during download leaves the existing binary intact")
    if install("amd64", sum_newer, self_pin=newer_sum, blocked=True) != "error=update_pending" or disk.read_bytes() != raw:
        fail("core_install obeys the update barrier")
    if install("amd64", sum_newer, self_pin=newer_sum) != "result=changed" or disk.read_bytes() != newer:
        fail("core_install installs a new verified pin")
    if install("amd64", sum_amd64) != "result=changed" or disk.read_bytes() != raw:
        fail("core_install restores the verified prior pin while dev serves the newer one")
    retained = disk.with_name(f"{disk.name}.previous.{newer_sum}")
    retained.write_bytes(newer + b"corrupt")
    (dist / "vward-core-linux-amd64.gz").write_bytes(gzip.compress(raw))
    if install("amd64", sum_newer, self_pin=newer_sum) != "error=checksum_mismatch" or disk.read_bytes() != raw:
        fail("core_install refuses a retained copy whose hash differs from its pin")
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
                 'vward_lock_release "$VWARD_ROOT_PREFIX/tmp/vward-route-change.lock"', include_stderr=True)
    if result.splitlines() != ["rc=75", "VWARD_SERVICE_GATE=route_lock_unavailable"]:
        fail(f"fresh planner bypassed a live route lock: {result!r}")
    result = run(tmp, prefix + 'core_service_operation apply; echo "rc=$?"', stale=False)
    if result.splitlines() != ["apply", "rc=0"]:
        fail(f"service writer lacks the shared lock or admission: {result!r}")
    pending = tmp / "opt/var/backups/vward/console-config-recovery/smartdns.fixture"
    pending.mkdir(parents=True)
    result = run(tmp, prefix + 'core_service_operation apply; echo "rc=$?"', include_stderr=True)
    if result.splitlines() != ["rc=75", "VWARD_SERVICE_GATE=recovery_unverified"]:
        fail(f"service writer bypassed unresolved DNS recovery: {result!r}")
    pending.rmdir()
    (tmp / "tmp/vward-update-requested").touch()
    result = run(tmp, prefix + 'core_service_operation plan; echo "rc=$?"', include_stderr=True)
    if result.splitlines() != ["rc=75", "VWARD_SERVICE_GATE=admission_unavailable"]:
        fail(f"fresh planner bypassed updater admission: {result!r}")
    # Reaching the separate post-lock check models an update request racing with
    # a running operation, not a bypass of the real pre-admission check above.
    retry = 'vward_admission_enter() { return 0; }\n'
    result = run(tmp, prefix + retry + 'core_service_operation plan; echo "rc=$?"', include_stderr=True)
    if result.splitlines() != ["rc=75", "VWARD_SERVICE_GATE=update_in_progress"]:
        fail(f"fresh planner bypassed post-lock updater check: {result!r}")
    (tmp / "tmp/vward-update-requested").unlink()
    for gate, kwargs, command in (
        ("admission_missing", {}, "unset -f vward_admission_enter"),
        ("component_disabled", {}, "COMPONENT_ENABLED=0"),
        ("core_unverified", {"stale": True}, ":"),
    ):
        result = run(tmp, prefix + command + '\ncore_service_operation apply; echo "rc=$?"', include_stderr=True, **kwargs)
        if result.splitlines() != ["rc=75", f"VWARD_SERVICE_GATE={gate}"]:
            fail(f"service writer bypassed {gate}: {result!r}")
    if (tmp / "tmp/vward-route-change.lock").exists() or any((tmp / "tmp/vward-runtime-active").glob("route-engine.*")):
        fail("deferrals must not leave the shared route lock or admission slot behind")

print("CORE_ADAPTIVE=PASS")
