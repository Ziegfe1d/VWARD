#!/usr/bin/env python3
"""SSH to the router always works, whatever VWARD does.

- The cron supervisor marks the SSH server and its sessions (dropbear, sshd) as the last thing
  the kernel may stop when memory runs out (oom_score_adj -1000), once a minute, writing only
  what differs; other programs are left alone.
- Entware's SSH server that is not running starts again within a minute: after a reboot its
  start script took a pid file from before the reboot for a running server (a Viva,
  2026-10-12); a failed start is retried with a growing pause, logged once.
- No home, provider-shared or reserved range ever goes into a tunnel, from the IP categories
  or from the Panel: the router's own answers there (an SSH session from the internet, the
  Panel, DNS) would follow it into the VPN."""

import os
import re
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def fail(message: str) -> None:
    raise SystemExit(f"SSH_SAFETY=FAIL: {message}")


sup = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
m = re.search(r"^protect_ssh\(\)\n\{\n.*?^\}\n", sup, re.S | re.M)
if not m or "    protect_ssh\n" not in sup.split("watch_services()", 1)[1][:80]:
    fail("the supervisor does not protect SSH every minute")
with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp)
    for pid, adj in (("101", "0"), ("102", "-1000"), ("103", "0"), ("200", "0")):
        (t / pid).mkdir(); (t / pid / "oom_score_adj").write_text(adj + "\n")
    (t / "pidof").write_text('#!/bin/sh\ncase "$*" in "dropbear sshd") echo "101 102 103 999" ;; esac\n')
    (t / "pidof").chmod(0o755)
    env = dict(os.environ, PATH=f"{t}:{os.environ['PATH']}")
    script = f'PROC={t}\n' + m.group(0) + "protect_ssh\n"
    r = subprocess.run(["sh", "-c", script], env=env, text=True, capture_output=True, timeout=20)
    if r.returncode != 0 or r.stderr:
        fail(f"protect_ssh: {r.returncode} {r.stderr}")
    got = {p: (t / p / "oom_score_adj").read_text().strip() for p in ("101", "102", "103", "200")}
    if got != {"101": "-1000", "102": "-1000", "103": "-1000", "200": "0"}:
        fail(f"oom_score_adj after protect_ssh: {got}")

# keep_ssh: a dropbear from Entware (its program under /opt) counts, Keenetic's own does not.
fns = "".join(re.search(rf"^{n}\(\)\n\{{\n.*?^\}}\n", sup, re.S | re.M).group(0) for n in ("ssh_running", "keep_ssh"))
if "    keep_ssh\n" not in sup.split("watch_services()", 1)[1][:60]:
    fail("the supervisor does not keep the SSH server running every minute")
with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp); proc = t / "proc"; proc.mkdir()
    run_ = t / "run"; run_.mkdir()
    init = t / "S51dropbear"
    # Entware's start script on Keenetic: «running» is a live number in the pid file.
    init.write_text(f"""#!/bin/sh
PIDFILE="{run_}/dropbear.pid"
echo "$1" >> "{t}/init.calls"
[ -f $PIDFILE ] && [ -d "{proc}/$(cat $PIDFILE)" ] && {{ echo dropbear already running; exit 0; }}
[ -e "{t}/fail" ] && exit 1
mkdir -p "{proc}/4242"; ln -sf /opt/sbin/dropbear "{proc}/4242/exe"; echo 4242 > $PIDFILE
""")
    init.chmod(0o755)
    (t / "pidof").write_text(f'#!/bin/sh\nfor d in {proc}/*; do [ -L "$d/exe" ] && basename "$d"; done | tr "\\n" " "\n')
    (t / "pidof").chmod(0o755)
    env = dict(os.environ, PATH=f"{t}:{os.environ['PATH']}")
    log = t / "sup.log"
    def keep(times=1, state=""):
        body = (f'PROC={proc}\nSSH_INIT={init}\nUNNICE=\nSSH_DOWN=0 SSH_WAIT=1 SSH_SKIP=0\n{state}'
                f'log_event() {{ echo "$*" >> {log}; }}\nsleep() {{ :; }}\n' + fns + "keep_ssh\n" * times)
        r = subprocess.run(["sh", "-c", body], env=env, text=True, capture_output=True, timeout=20)
        if r.returncode != 0:
            fail(f"keep_ssh: {r.returncode} {r.stderr}")
    # After the reboot: the old pid file names process 300, which is something else now.
    (proc / "300").mkdir(); (run_ / "dropbear.pid").write_text("300\n")
    keep()
    if not (proc / "4242").exists() or "SSH_STARTED" not in log.read_text():
        fail(f"a stale pid file must not keep SSH down: {log.read_text() if log.exists() else ''}")
    calls = (t / "init.calls").read_text()
    keep()
    if (t / "init.calls").read_text() != calls:
        fail("a running SSH server must be left alone")
    # Keenetic's own dropbear does not stand in for Entware's.
    shutil.rmtree(proc / "4242"); (proc / "77").mkdir(); os.symlink("/sbin/dropbear", proc / "77" / "exe")
    keep()
    if not (proc / "4242").exists():
        fail("Keenetic's dropbear is not Entware's SSH server")
    # A start that fails: logged once, tried again after a pause, not every minute.
    shutil.rmtree(proc / "4242"); (t / "fail").touch(); log.unlink(); (t / "init.calls").unlink()
    keep(times=4)
    if log.read_text().count("SSH_START_FAILED") != 1 or (t / "init.calls").read_text().count("start") != 2:
        fail(f"failed starts: {log.read_text()!r} {(t / 'init.calls').read_text()!r}")
    # Switched off by the owner (ENABLED=no): not started.
    (t / "fail").unlink(); (t / "init.calls").unlink()
    init.write_text("#!/bin/sh\nENABLED=no\n" + init.read_text().split("\n", 1)[1]); init.chmod(0o755)
    keep()
    if (t / "init.calls").exists():
        fail("ENABLED=no must be respected")

# 11.11: dropbear alive on port 22 but no new session reaches it. A server that leaves
# connections in the accept queue 3 minutes in a row is restarted (only the listening one, the
# open sessions stay), logged with what its processes do; once in 30 minutes at most.
fns2 = "".join(re.search(rf"^{n}\(\)\n\{{\n.*?^\}}\n", sup, re.S | re.M).group(0)
               for n in ("ssh_backlog", "ssh_unstick", "ssh_running", "keep_ssh"))
with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp); proc = t / "proc"; (proc / "net").mkdir(parents=True)
    run_ = t / "run"; run_.mkdir()
    init = t / "S51dropbear"
    init.write_text(f"""#!/bin/sh
PIDFILE="{run_}/dropbear.pid"
echo "$1" >> "{t}/init.calls"
mkdir -p "{proc}/4242"; ln -sf /opt/sbin/dropbear "{proc}/4242/exe"; echo "4242 (dropbear) S 1 1" > "{proc}/4242/stat"
""")
    init.chmod(0o755)
    for pid, ppid in (("500", "1"), ("501", "500")):
        (proc / pid).mkdir(); os.symlink("/opt/sbin/dropbear", proc / pid / "exe")
        (proc / pid / "stat").write_text(f"{pid} (dropbear) S {ppid} 1 1\n")
        (proc / pid / "wchan").write_text("do_select\n")
    (t / "pidof").write_text(f'#!/bin/sh\nfor d in {proc}/*; do [ -L "$d/exe" ] && basename "$d"; done | tr "\\n" " "\n')
    (t / "pidof").chmod(0o755)
    (t / "uptime").write_text("100000.00 1.00\n")
    head = "  sl  local_address rem_address   st tx_queue rx_queue tr tm->when retrnsmt   uid  timeout inode\n"
    def tcp(backlog):
        (proc / "net/tcp").write_text(head + f"   0: 00000000:0016 00000000:0000 0A 00000000:{backlog:08X} 00:00000000 00000000     0        0 1\n"
                                      + "   1: 0100007F:0035 00000000:0000 0A 00000000:00000009 00:00000000 00000000     0        0 2\n")
    env = dict(os.environ, PATH=f"{t}:{os.environ['PATH']}")
    log = t / "sup.log"
    def keep(times=1, state="", watch=True):
        # ssh-watch is off by default (lightened VWARD, owner 11.11.2026): on here unless asked.
        body = (f'PROC={proc}\nSSH_INIT={init}\nUNNICE=\nUPTIME_FILE={t}/uptime\nSSH_DOWN=0 SSH_WAIT=1 SSH_SKIP=0\nSSH_STUCK=0 SSH_UNSTUCK_AT=0\n{state}'
                f'vward_extra() {{ {"return 0" if watch else "return 1"}; }}\n'
                f'log_event() {{ echo "$*" >> {log}; }}\nsleep() {{ :; }}\n'
                f'kill() {{ echo "kill $*" >> {t}/kills; [ "$1" != -0 ]; }}\n' + fns2 + "keep_ssh\n" * times)
        r = subprocess.run(["sh", "-c", body], env=env, text=True, capture_output=True, timeout=20)
        if r.returncode != 0:
            fail(f"keep_ssh (stuck): {r.returncode} {r.stderr}")
        return log.read_text() if log.exists() else ""
    tcp(3)
    if keep(times=5, watch=False) or (t / "kills").exists():
        fail("ssh-watch off (the default): a stuck queue is not acted on")
    tcp(0)
    if keep(times=5) or (t / "kills").exists():
        fail("a server that takes its connections must be left alone")
    tcp(3)
    if keep(times=2) or (t / "kills").exists():
        fail("two minutes of waiting connections are not yet a stuck server")
    out = keep(times=3)
    kills = (t / "kills").read_text()
    if "SSH_NOT_ACCEPTING|backlog=3|" not in out or "500:S:ppid=1:do_select" not in out or "SSH_RESTARTED|reason=not_accepting" not in out:
        fail(f"a stuck server must be logged and restarted: {out!r}")
    if "kill 500" not in kills or "501" in kills:
        fail(f"only the listening server is stopped, never an open session: {kills!r}")
    log.unlink(); (t / "kills").unlink()
    out = keep(times=3, state="SSH_UNSTUCK_AT=99000\n")
    if "restart=wait" not in out or (t / "kills").exists():
        fail(f"a second restart within 30 minutes must wait: {out!r}")

# 11.11 (owner): «Child connection» for each try, no login: the server is alive, the session dies
# before the login. The check is of the login path, not of a process: a fresh Entware process looks
# up root (libnss_files, every 10 min), the port answers with its banner (every 30 min). A crash
# (code >= 128) or no banner: logged once, the Panel's ssh=broken; nothing restarted.
lfn = re.search(r"^ssh_login_check\(\)\n\{\n.*?^\}\n", sup, re.S | re.M)
if not lfn or "            ssh_login_check\n" not in sup or "ssh=%s" not in sup or "if vward_extra ssh-watch; then" not in sup:
    fail("the supervisor does not check the SSH login itself")
if "|ssh)$/" not in (ROOT / "web/cgi-bin/api.cgi").read_text() or "ag.ssh === 'broken'" not in (ROOT / "web/assets/vward-console.js").read_text():
    fail("the Panel does not show the SSH login state")
with tempfile.TemporaryDirectory() as tmp:
    t = Path(tmp)
    def tool(name, body):
        (t / name).write_text("#!/bin/sh\n" + body); (t / name).chmod(0o755)
    log = t / "sup.log"
    def probe(id_rc, banner, rounds=1, curl_ok=True):
        tool("id", f"exit {id_rc}\n")
        tool("curl", ('[ "$1" = --version ] && exit 0\n' if curl_ok else 'kill -ILL $$\n') + f"printf '{banner}'\n")
        if log.exists():
            log.unlink()
        body = (f"VWARD_SSH_ID_BIN={t}/id\nVWARD_SSH_CURL_BIN={t}/curl\nVWARD_PROFILE_LIB=/nonexistent\n"
                f'log_event() {{ echo "$*" >> {log}; }}\n' + lfn.group(0).replace("SSH_LOGIN=unknown SSH_PROBE_N=0 SSH_LOGIN_TOLD=\n", "")
                + "SSH_LOGIN=unknown SSH_PROBE_N=0 SSH_LOGIN_TOLD=\n" + "ssh_login_check\n" * rounds + 'echo "STATE=$SSH_LOGIN"\n')
        r = subprocess.run(["sh", "-c", body], text=True, capture_output=True, timeout=30)
        return r.stdout.strip().splitlines()[-1], (log.read_text() if log.exists() else "")
    st, out = probe(0, "SSH-2.0-dropbear\r\n")
    if st != "STATE=ok" or "SSH_LOGIN_OK|user_lookup_rc=0|banner=yes" not in out:
        fail(f"a working login: {st} {out!r}")
    st, out = probe(132, "SSH-2.0-dropbear\r\n", rounds=12)
    if st != "STATE=broken" or out.count("SSH_LOGIN_BROKEN|user_lookup_rc=132") != 1:
        fail(f"a crash at the user lookup (SIGILL) must be logged once: {st} {out!r}")
    st, out = probe(0, "")
    if st != "STATE=broken" or "banner=no" not in out:
        fail(f"no banner on the SSH port: {st} {out!r}")
    st, out = probe(0, "", curl_ok=False)
    if st != "STATE=unknown" or "SSH_LOGIN_OK" in out:
        fail(f"a crashed curl says nothing about SSH: {st} {out!r}")
    st, out = probe(1, "SSH-2.0-x")
    if st != "STATE=ok":
        fail("an unknown user (code 1) is no crash")

RANGES = "0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 198.18.0.0/15 224.0.0.0/3"
for path in ("components/policy-sync/scripts/vward-policy-sync.sh", "components/console/scripts/vward-console-config.sh"):
    if f'split("{RANGES}"' not in (ROOT / path).read_text():
        fail(f"{path}: the reserved ranges are not the shared list")
helper = (ROOT / "components/console/scripts/vward-console-config.sh").read_text()
m = re.search(r"\| awk -F'\[\./\]' '\n(.*?)' \|\| die private_subnet 64", helper, re.S)
if not m:
    fail("the Panel's subnet into a tunnel is not checked against the reserved ranges")
for cidr, private in (("192.168.1.0/24", True), ("10.20.0.0/16", True), ("100.64.0.0/10", True), ("172.0.0.0/8", True),
                      ("149.154.160.0/20", False), ("91.108.4.0/22", False), ("8.8.8.8/32", False), ("230.0.0.0/8", True)):
    r = subprocess.run(["awk", "-F[./]", m.group(1)], input=cidr + "\n", text=True, capture_output=True)
    if (r.returncode == 0) != private:
        fail(f"{cidr}: private={r.returncode == 0}, expected {private}")
if "private_subnet:" not in (ROOT / "web/assets/vward-console.js").read_text():
    fail("the Panel has no words for private_subnet")
print("SSH_SAFETY=PASS")
