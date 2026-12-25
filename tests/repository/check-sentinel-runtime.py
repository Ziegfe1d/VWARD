#!/usr/bin/env python3
"""The real-time watcher in VWARD's runtime.

vward-sentinel.sh: pins the four router builds (tools/vward-sentinel/SHA256SUMS), refuses
a download with another checksum, starts the program with what to watch (VWARD's programs
with their memory limits, the provider's and the tunnels' interfaces, the router's DNS),
stops it, reports its status.
vward-sentinel-act.sh: a provider interface event runs the WAN guard, a tunnel's the tunnel
checks (the network agent); a program gone, a leak and DNS without a running AdGuard Home go
to the components agent as requests, which it alone carries out (start, restart, AdGuard Home
through its one gate); the network agent's restart of a tunnel's module is asked too.
The cron supervisor keeps the watcher running and leaves leaks to it; vward_busy takes the
watcher's busy flag while it runs; the tunnel engines tell it their tunnels changed."""

import gzip
import os
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
CTL = ROOT / "components/runtime/scripts/vward-sentinel.sh"
ACT = ROOT / "components/runtime/scripts/vward-sentinel-act.sh"


def fail(message: str) -> None:
    raise SystemExit(f"SENTINEL_RUNTIME=FAIL: {message}")


ctl = CTL.read_text()
for line in (ROOT / "tools/vward-sentinel/SHA256SUMS").read_text().splitlines():
    digest, name = line.split()
    arch = name.rsplit("-", 1)[1]
    if f"        {arch}) echo {digest} ;;" not in ctl:
        fail(f"vward-sentinel.sh must pin {name} as in SHA256SUMS")

# vward-dnscap, the route engine's DNS capture, is pinned the same way.
for line in (ROOT / "tools/vward-dnscap/SHA256SUMS").read_text().splitlines():
    digest, name = line.split()
    arch = name.rsplit("-", 1)[1]
    if f"        {arch}) echo {digest} ;;" not in ctl[ctl.index("dnscap_sum()"):]:
        fail(f"vward-sentinel.sh must pin {name} as in SHA256SUMS")

with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    bin_ = tmp / "bin"; bin_.mkdir()
    share, run, state = tmp / "share", tmp / "run", tmp / "state"
    (run / "awg-engine").mkdir(parents=True)
    (run / "awg-engine/t0.pid").write_text("1\n")
    # A switched-off tunnel (t1) and a removed one (t2) left their pid files: not watched.
    (run / "awg-engine/t1.pid").write_text("1\n"); (run / "awg-engine/t2.pid").write_text("1\n")
    awg_etc = tmp / "awg-etc"; awg_etc.mkdir()
    (awg_etc / "tunnels.tsv").write_text("0\tOpkgTun0\t0\tDE\n1\tOpkgTun1\t0\tFI\n")
    (awg_etc / "t1.off").write_text("")
    (tmp / "profile.sh").write_text(
        f"vward_profile_load(){{ VWARD_WAN_DEVICE=eth3; VWARD_LAN_ADDRESS=192.168.1.1; VWARD_ADGUARD_CONFIG={tmp}/agh.yaml; }}\n"
        "vward_device_map(){ :; }\nvward_map_vpns(){ printf 'Wireguard0 nwg0\\nOpkgTun0 opkgtun0\\n'; }\n")
    (tmp / "agh.yaml").write_text("dns:\n  bind_hosts:\n    - 192.168.1.1\n  port: 65053\n")
    (bin_ / "curl").write_text(f'#!/bin/sh\nwhile [ $# -gt 0 ]; do [ "$1" = -o ] && {{ cp "{tmp}/served.gz" "$2"; exit 0; }}; shift; done\nexit 22\n')
    (bin_ / "curl").chmod(0o755)
    env = os.environ | {"PATH": f"{bin_}:{os.environ['PATH']}", "VWARD_SENTINEL_SHARE": str(share), "VWARD_SENTINEL_STATE": str(state),
                        "VWARD_SENTINEL_PIDFILE": str(run / "sentinel.pid"), "VWARD_RUN_DIR": str(run),
                        "VWARD_SENTINEL_LOG": str(tmp / "sentinel.log"), "VWARD_CURL_BIN": str(bin_ / "curl"),
                        "VWARD_PROFILE_LIB": str(tmp / "profile.sh"), "VWARD_SENTINEL_ARCH": "mipsle",
                        "VWARD_SENTINEL_HOURS": str(tmp / "hours.tsv"), "VWARD_SENTINEL_ACT": str(tmp / "act.sh"),
                        "VWARD_AWG_ETC": str(awg_etc), "VWARD_VLESS_ETC": str(tmp / "no-vless")}

    def sh(*args, e=None):
        r = subprocess.run(["sh", str(CTL), *args], env=e or env, text=True, capture_output=True, timeout=60)
        return r.stdout.strip()

    # A download with another checksum is refused, nothing installed.
    (tmp / "served.gz").write_bytes(gzip.compress(b"#!/bin/sh\necho x\n"))
    if sh("install") != "error=checksum_mismatch" or (share / "vward-sentinel").exists():
        fail("a program with another checksum must be refused")
    env["VWARD_DNSCAP_SHARE"] = str(tmp / "dnscap")
    if sh("install-dnscap") != "error=checksum_mismatch" or (tmp / "dnscap/vward-dnscap").exists():
        fail("a capture program with another checksum must be refused")
    if [p.name for p in (tmp / "dnscap").iterdir()]:
        fail("a refused download leaves nothing behind")
    if sh("status") != "status=not_installed" or sh("start") != "result=not_installed":
        fail("without the program nothing starts")

    # The program itself (built here) in place of the router's build.
    share.mkdir(exist_ok=True)
    cc = shutil.which("cc") or shutil.which("gcc")
    subprocess.run([cc, "-O2", "-o", str(share / "vward-sentinel"), str(ROOT / "tools/vward-sentinel/sentinel.c")], check=True)
    if sh("start") != "result=changed" or not sh("status").startswith("status=running"):
        fail(f"start: {sh('status')}")
    conf = (state / "sentinel.conf").read_text()
    for need in (f"WATCH=route-engine:{run}/route-engine.pid:16384", "WATCH=panel:/opt/var/run/vward-console-lighttpd.pid:24576",
                 f"WATCH=awg-t0:{run}/awg-engine/t0.pid:65536", "IFACE=eth3", "IFACE=nwg0", "IFACE=opkgtun0", "DNS=127.0.0.1:53",
                 "CHAIN=192.168.1.1:65053", "CHAIN_EVERY=30", "CHAIN_MISS=3"):
        if need not in conf:
            fail(f"configuration lacks {need!r}:\n{conf}")
    if "awg-t1" in conf or "awg-t2" in conf:
        fail(f"a switched-off or removed tunnel is watched (it was «started» every few minutes):\n{conf}")
    # AdGuard Home not connected: the router's DNS is not asked (fix.31: 115 false «DNS не отвечает»).
    (tmp / "agh.yaml").rename(tmp / "agh.yaml.off")
    sh("reload")
    if "DNS=" in (state / "sentinel.conf").read_text():
        fail("without AdGuard Home connected the DNS probe must be off")
    (tmp / "agh.yaml.off").rename(tmp / "agh.yaml")
    sh("reload")
    if sh("start") != "result=unchanged":
        fail("started once")
    time.sleep(0.5)
    if not (state / "state").exists() or "START|" not in (state / "events.log").read_text():
        fail("the program runs and writes its state")
    if sh("stop") != "result=changed" or sh("status") != "status=stopped":
        fail("stop")

    # Actions.
    initd, obin = tmp / "init.d", tmp / "obin"
    initd.mkdir(); obin.mkdir()
    for f in ("S91vward-route-engine", "S93vward-console", "S99adguardhome"):
        (initd / f).write_text(f'#!/bin/sh\necho "{f} $1" >> "{tmp}/done"\n')
    for f in ("vward-wan-guard.sh", "vward-tunnel-health.sh", "vward-tunnel-guard.sh"):
        (obin / f).write_text(f'#!/bin/sh\necho "{f}" >> "{tmp}/done"\n')
    for f in list(initd.iterdir()) + list(obin.iterdir()):
        f.chmod(0o755)
    (bin_ / "pidof").write_text("#!/bin/sh\nexit 1\n"); (bin_ / "pidof").chmod(0o755)
    (tmp/"tmp").mkdir(exist_ok=True)
    runner=tmp/"opt/bin/vward-cron-supervisor.sh"; runner.parent.mkdir(parents=True,exist_ok=True);runner.touch();runner.chmod(0o700)
    req = tmp / "req"
    agent_init = tmp / "agent-init"; agent_init.write_text(f'#!/bin/sh\necho "agent $1" >> "{tmp}/done"\n'); agent_init.chmod(0o755)
    aenv = env | {"VWARD_ROOT_PREFIX":str(tmp), "VWARD_INITD": str(initd), "VWARD_BIN_DIR": str(obin), "VWARD_CONSOLE_PIDFILE": str(run / "panel.pid"),
                  "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
                  "VWARD_AGENT_REQ": str(req), "VWARD_AGENT_INIT": str(agent_init), "VWARD_AGENT_PIDFILE": str(tmp / "none.pid")}

    def act(*args):
        (tmp / "done").unlink(missing_ok=True)
        r = subprocess.run(["sh", str(ACT), *args], env=aenv, text=True, capture_output=True, timeout=60)
        return r.returncode, ((tmp / "done").read_text().splitlines() if (tmp / "done").exists() else [])

    def asked():
        got = sorted(p.name for p in req.iterdir() if not p.name.startswith(".")) if req.exists() else []
        for p in req.glob("*"):
            p.unlink()
        return got

    if act("link", "eth3", "down") != (0, ["vward-wan-guard.sh"]):
        fail(f"the provider's interface: the WAN guard at once: {act('link', 'eth3', 'down')}")
    if act("link", "nwg0", "down") != (0, ["vward-tunnel-health.sh", "vward-tunnel-guard.sh"]):
        fail("a tunnel's interface: the tunnel checks at once")
    if act("addr", "opkgtun0", "lost")[1] != ["vward-tunnel-health.sh", "vward-tunnel-guard.sh"]:
        fail("a tunnel that lost its address: the tunnel checks")
    # Programs: asked of the components agent (started first when it is not running), never done here.
    rc, done = act("down", "route-engine")
    if rc != 0 or done != ["agent start"] or asked() != ["start:route-engine"]:
        fail(f"a program gone: the components agent is asked to start it: {rc} {done}")
    rc, done = act("leak", "panel", "30000")
    if rc != 0 or "S93vward-console start" in done or asked() != ["restart:panel"]:
        fail(f"a leak: the components agent is asked to restart it: {rc} {done}")
    rc, done = act("dns-fail")
    if rc != 0 or "S99adguardhome start" in done or asked() != ["agh-start"]:
        fail(f"DNS without answers: the components agent is asked to start AdGuard Home: {rc} {done}")

    # The components agent carries the requests out: its functions, from the supervisor itself.
    sup_src = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
    def supervisor_function(name):
        opening, closing = ("(", ")") if name == "agent_process_request" else ("{", "}")
        match = re.search(rf"^{name}\(\)\n{re.escape(opening)}\n.*?^{re.escape(closing)}\n", sup_src, re.S | re.M)
        if not match:
            fail(f"missing supervisor function {name}")
        return match[0]

    funcs = "".join(map(supervisor_function, ("target_identity", "target_signal", "pidfile_of", "start_of", "engine_of", "agh_keep", "restart_allowed",
                                                "agent_do", "agent_process_request", "process_requests")))
    # A fixture of the owned lighttpd process. No real process receives a signal.
    proc = tmp / "panel-proc"
    (proc / "42").mkdir(parents=True)
    owned_program = tmp / "opt/sbin/lighttpd"
    owned_program.parent.mkdir(parents=True, exist_ok=True)
    owned_program.touch()
    (proc / "42/exe").symlink_to(owned_program)
    (proc / "42/cmdline").write_bytes(b"/opt/sbin/lighttpd\0-f\0/opt/var/run/vward/console-lighttpd.conf\0")
    (proc / "42/stat").write_text("42 (lighttpd) S " + "0 " * 18 + "1234 0\n")
    (run / "panel.pid").write_text("42\n")
    req.mkdir(exist_ok=True)
    for r_ in ("start:route-engine", "restart:panel", "agh-start", "bogus"):
        (req / r_).write_text("")
    # The request names who asked (vward_agent_ask writes VWARD_ACTOR into it).
    (req / "start:route-engine").write_text("realtime-agent\n")
    (tmp / "done").unlink(missing_ok=True)
    (tmp / "tmp").mkdir(exist_ok=True)
    agent_config = tmp / "agents.conf"
    agent_config.write_text("components=act\n")
    agent_env = aenv | {"VWARD_ROOT_PREFIX": str(tmp), "VWARD_AGENTS_CONF": str(agent_config)}
    script = ('. "$VWARD_ADMISSION_LIB" || exit 1\n'
              f'vward_lock_gate_enter "{tmp}/supervisor.lock" || exit 75\n'
              f'SUPERVISOR_TICKET=$vlg_claim\ntrap \'vward_lock_gate_leave "{tmp}/supervisor.lock"\' EXIT\n'
              f'RUN_DIR={run}; CONSOLE_PIDFILE={run}/panel.pid; CONSOLE_INIT={initd}/S93vward-console; INITD={initd}; BIN_DIR={obin}\n'
              f'AGH_INIT={initd}/S99adguardhome; REQ_DIR={req}; OFF_FLAG={tmp}/no-off; UNNICE=; RESTART_DIR={tmp}/restarts; RESTART_MAX=5\n'
              f'PROC="{proc}"; kill() {{ if [ "$1" = 42 ]; then echo TERM > "{tmp}/owned-signal"; rm -f "$PROC/42/stat"; else command kill "$@"; fi; }}\n'
              f'log_event() {{ echo "$*" >> {tmp}/agent.log; }}\n'
              'vward_agh_ensure() { "$1" start; return 10; }\nagh_watched() { :; }\n' + funcs + "process_requests\n")
    r = subprocess.run(["sh", "-c", script], env=agent_env, text=True, capture_output=True, timeout=60)
    done = (tmp / "done").read_text().splitlines() if (tmp / "done").exists() else []
    if r.returncode != 0 or sorted(done) != ["S91vward-route-engine start", "S93vward-console start", "S99adguardhome start"] or not (tmp / "owned-signal").is_file():
        fail(f"the components agent: start, restart (stopped first), AdGuard Home: {r.returncode} {done} {r.stderr}")
    if sorted(x.name for x in req.iterdir()) != ["bogus"]:
        fail("recognized requests are consumed; foreign files remain unchanged")
    log = (tmp / "agent.log").read_text()
    if "STARTED|route-engine|asked-by=realtime-agent" not in log or "RESTARTED|panel|asked-by=unknown" not in log or "AGH_STARTED|asked-by=unknown" not in log:
        fail(f"the components agent logs what it did: {log}")
    # While VWARD is switched off: nothing starts, the requests go.
    (req / "start:route-engine").write_text(""); (tmp / "no-off").write_text("")
    (tmp / "done").unlink(missing_ok=True)
    disabled = subprocess.run(["sh", "-c", script], env=agent_env, text=True, capture_output=True, timeout=60)
    if disabled.returncode or (tmp / "done").exists() or sorted(x.name for x in req.iterdir()) != ["bogus"]:
        fail("VWARD switched off: requests are dropped, nothing starts")
    # AdGuard Home silent in the chain: the DNS guard's tick first (the redirect off at once: the
    # ads scheduler runs every 5 minutes since 08.11), then it takes it out (it checks again itself).
    guardbin = obin / "vward-ads-privacy-dns-guard.sh"
    guardbin.write_text(f'#!/bin/sh\necho "dns-guard $*" >> "{tmp}/done"\necho chain_state=out\n'); guardbin.chmod(0o755)
    if act("chain-fail") != (0, ["dns-guard tick", "dns-guard chain-out"]):
        fail(f"chain-fail: the DNS guard takes AdGuard Home out: {act('chain-fail')}")
    guardbin.write_text(f'#!/bin/sh\necho "dns-guard $*" >> "{tmp}/done"\necho chain_state=in\n')
    if act("chain-fail")[0] == 0:
        fail("chain-fail that changed nothing does not count as helped")
    if act("link", "eth3;reboot", "down")[0] != 64 or act("leak", "unknown", "1")[0] != 64 or act("down", "x;reboot")[0] != 64:
        fail("odd names are refused")
    if "|ACT|leak|panel|rss_kb=30000|restart" not in (tmp / "sentinel.log").read_text():
        fail("actions are logged")

sup = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
watch = sup[sup.index("watch_services()"):sup.index("log_event \"SUPERVISOR_START")]
if "if sentinel_alive; then" not in watch or "watch_memory" not in watch.split("if sentinel_alive; then", 1)[1] or '"$SENTINEL_CTL" start' not in watch:
    fail("the supervisor keeps the watcher running and leaves leaks to it")
lib = (ROOT / "components/runtime/lib/vward-runtime-admission.sh").read_text()
if '[ -e "$VWARD_SENTINEL_STATE/busy" ]' not in lib:
    fail("vward_busy takes the watcher's flag")
for engine in ("vward-awg-engine.sh", "vward-vless-engine.sh"):
    src = (ROOT / "components/tunnel-guard/scripts" / engine).read_text()
    if 'op_add "$2" "$3" "${4:-}"; sentinel_reload' not in src or 'op_remove "$2"; sentinel_reload' not in src:
        fail(f"{engine} tells the watcher its tunnels changed")
    if 'op_disable "$2"; sentinel_reload' not in src or 'op_enable "$2"; sentinel_reload' not in src:
        fail(f"{engine} tells the watcher a tunnel was switched off or on")
sup = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
if sup.count("supervise | grep -q '^result=changed$'") != 2:
    fail("the components agent logs STARTED only when an engine started a tunnel")
if '"$SENTINEL_CTL" install && "$SENTINEL_CTL" reload' not in (ROOT / "components/runtime/scripts/vward-housekeeping.sh").read_text():
    fail("housekeeping installs the watcher's program")
# vward_agent_ask puts who asks into the request (letters, digits and a few signs only).
with tempfile.TemporaryDirectory() as tmp:
    Path(tmp,"tmp").mkdir(exist_ok=True)
    runner=Path(tmp,"opt/bin/vward-cron-supervisor.sh");runner.parent.mkdir(parents=True,exist_ok=True);runner.touch();runner.chmod(0o700)
    reqd = Path(tmp) / "req"
    r = subprocess.run(["sh", "-c", f'. "{ROOT}/components/runtime/lib/vward-runtime-admission.sh"; vward_update_pending() {{ return 1; }}; '
                        'vward_agent_ask engine-kick:OpkgTun2 0'],
                       env=os.environ | {"VWARD_ROOT_PREFIX":str(tmp), "VWARD_AGENT_REQ": str(reqd), "VWARD_AGENT_PIDFILE": f"{tmp}/none", "VWARD_AGENT_INIT": "true",
                                         "VWARD_ACTOR": "network-agent;rm"},
                       text=True, capture_output=True, timeout=30)
    if (reqd / "engine-kick:OpkgTun2").read_text() != "network-agentrm\n":
        fail(f"the request names who asks: {r.stderr} {(reqd / 'engine-kick:OpkgTun2').read_text() if (reqd / 'engine-kick:OpkgTun2').exists() else 'none'}")
print("SENTINEL_RUNTIME=PASS")
