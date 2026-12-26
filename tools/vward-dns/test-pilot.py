#!/usr/bin/env python3
"""Exercise release-default DNS preservation; retain the historical write-suite for archived source."""

from concurrent.futures import ThreadPoolExecutor
import hashlib
import os
from pathlib import Path
import re
import select
import shutil
import signal
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
DOMAINS = ("youtube.com", "youtu.be", "youtube-nocookie.com", "googlevideo.com",
           "ytimg.com", "ggpht.com", "instagram.com", "cdninstagram.com")
OLD = sorted(f"ip name-server {ip} {d} on OpkgTun0" for ip in ("1.1.1.1", "8.8.8.8") for d in DOMAINS)
BUSYBOX = shutil.which("busybox")
SHELL = [BUSYBOX, "sh"] if BUSYBOX else ["sh"]
if sys.argv[1:] == ["--legacy-write-suite"] and "# VWARD_LEGACY_DNS_PRESERVE_V1" in (HERE / "pilot.sh").read_text():
    raise SystemExit("Historical mutation assertions require the matching archived controller and supervisor, not this release")

def test_auto_proof_refresh():
    """Only time may refresh; both proof images have to be bounded, owned files."""
    program = (HERE / "pilot.sh").read_text()
    owned = next(row for row in program.splitlines() if row.startswith("owned_file()"))
    helpers = program[program.index("\ncopy_auto_proof()"):program.index("\nauto_route_proof_fresh()")]
    admission = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
    with tempfile.TemporaryDirectory() as td:
        tmp = Path(td)
        base, current, other = (tmp / name for name in ("before", "current", "other"))
        start = Path("/proc/self/stat").read_text().rsplit(")", 1)[1].split()[19]
        now = int(time.time())
        def proof(at, tunnel="opkgtun0", zone="auto.example.edu"):
            return f"tunnel={tunnel}\nowner={os.getpid()} {start}\nobserved={at}\n{zone}\n"
        for label, saved, latest, expected in (
                ("refreshed", proof(now - 5), proof(now - 1), True),
                ("changed scope", proof(now - 5), proof(now - 1, zone="other.example.edu"), False),
                ("changed device", proof(now - 5), proof(now - 1, tunnel="opkgtun1"), False),
                ("expired", proof(now - 5), proof(now - 901), False),
                ("partial baseline", proof(now - 5).rstrip("\n"), proof(now - 1), False),
                ("linked baseline", None, proof(now - 1), False)):
            base.unlink(missing_ok=True)
            if saved is not None:
                base.write_text(saved)
            else:
                other.write_text(proof(now - 5))
                base.symlink_to(other)
            current.write_text(latest)
            r = subprocess.run(SHELL + ["-c", '. "$ADMISSION"\n' + owned + helpers + "\nauto_snapshot_current"],
                               env=os.environ | {"ADMISSION": str(admission), "WORK": td, "DEVICE": "opkgtun0",
                                                  "VWARD_DNS_AUTO_ROLE": "1", "VWARD_DNS_AUTO_PROOF": str(base),
                                                  "VWARD_DNS_AUTO_STATE": str(current)}, text=True,
                               capture_output=True, timeout=5)
            assert (r.returncode == 0) == expected, (label, r.returncode, r.stderr)


subprocess.run([sys.executable, str(HERE / "test-effective-default.py")], check=True, timeout=30)
test_auto_proof_refresh()
# An opt-in marker alone only schedules the product's read-only supervisor;
# absent marker never launches the new path.
with tempfile.TemporaryDirectory() as fronttd:
    frontroot=Path(fronttd)
    marker=frontroot/"opt/var/lib/vward/dns-front/selection"
    marker.parent.mkdir(parents=True)
    log=frontroot/"invoked"
    helper=frontroot/"helper"
    helper.write_text('#!/bin/sh\nprintf "%s\\n" "$*" > "$FRONT_LOG"\n'); helper.chmod(0o700)
    src=(ROOT/"components/runtime/scripts/vward-cron-supervisor.sh").read_text()
    fn=src[src.index("\ndns_front_tick()") : src.index("\nkeep_route_engine()")]
    fenv=os.environ|{"VWARD_ROOT_PREFIX":fronttd,"DNS_MEDIA_BIN":str(helper),"FRONT_LOG":str(log)}
    subprocess.run(SHELL+["-c",fn+"\ndns_front_tick; wait"],env=fenv,check=True,timeout=5)
    assert not log.exists()
    marker.write_text("explicit local opt-in")
    subprocess.run(SHELL+["-c",fn+"\ndns_front_tick; wait"],env=fenv,check=True,timeout=5)
    # The cron intentionally detaches the helper inside a subshell: the
    # caller's "wait" cannot wait on that grandchild. Observe completion.
    deadline=time.monotonic()+3
    while time.monotonic()<deadline and (not log.exists() or not log.stat().st_size):
        time.sleep(0.01)
    assert log.exists() and log.read_text().strip()=="front-supervise", "detached helper did not record its invocation"
print("DNS_FRONT_SUPERVISOR=PASS")
subprocess.run([sys.executable, str(HERE / "test-pilot-doh-consent.py")], check=True, timeout=30)
subprocess.run([sys.executable, str(HERE / "test-pilot-filter-consent.py")], check=True, timeout=30)
if sys.argv[1:] == ["--proof-only"]:
    print("DNS_AUTO_PROOF_REFRESH=PASS")
    raise SystemExit(0)

if sys.argv[1:] != ["--legacy-write-suite"]:
    # The expanded migration matrix runs in sh and ash sequentially. Give
    # each shell its own bounded budget: a shared 900s limit cut off ash
    # after sh had completed, although every finished scenario passed.
    for handover_shell in (("sh", "ash") if BUSYBOX else ("sh",)):
        subprocess.run([sys.executable, str(HERE / "test-pilot-handover.py")],
                       env=os.environ | {"DNS_HANDOVER_SHELL": handover_shell},
                       check=True, timeout=900)

with tempfile.TemporaryDirectory() as temp:
    fake = Path(temp)
    (fake / "tmp").mkdir()
    profile = fake / "profile.sh"
    profile.write_text(
        'vward_profile_load() { VWARD_TUNNEL_INTERFACE=OpkgTun0; VWARD_TUNNEL_DEVICE=opkgtun0; '
        'VWARD_LAN_ADDRESS=${PILOT_LAN_ADDRESS:-192.168.1.1}; }\n'
        'vward_valid_ipv4() { case "$1" in 192.168.1.1|192.168.2.1|127.0.0.1) return 0 ;; esac; return 1; }\n'
    )
    state, live = fake / "state", fake / "live"
    ndmc = fake / "ndmc"
    ndmc.write_text(r"""#!/usr/bin/env python3
import os, sys, time
from pathlib import Path
d = Path(os.environ['PILOT_FIXTURE'])
state = d / 'state'
rules = set(state.read_text().splitlines())
cmd = sys.argv[2]
if cmd == 'fixture-refresh-auto-targets':
    snapshot = d / 'tmp/vward-dns-auto.targets'
    lines = snapshot.read_text().splitlines()
    change = os.environ['PILOT_REFRESH_AUTO_SNAPSHOT']
    if change == 'timestamp':
        lines[2] = 'observed=' + str(int(time.time()))
    elif change == 'stale':
        lines[2] = 'observed=1'
    elif change == 'future':
        lines[2] = 'observed=' + str(int(time.time()) + 600)
    elif change == 'identity':
        owner, start = lines[1].split()
        lines[1] = owner + ' ' + str(int(start) + 1)
    elif change == 'owner':
        lines[1] = 'owner=' + (d / 'tmp/vward-dns-auto/pid').read_text().strip()
    elif change == 'tunnel':
        lines[0] = 'tunnel=opkgtun1'
    elif change == 'scope':
        lines[-1] = 'another.example.org'
    updated = snapshot.with_suffix('.new')
    updated.write_text('\n'.join(lines) + ('' if change == 'partial' else '\n'))
    updated.chmod(0o600)
    updated.replace(snapshot)
    sys.exit()
if cmd in ('show running-config', 'show startup-config', 'more flash:startup-config'):
    with (d / 'reads').open('a') as stream:
        print(cmd, file=stream)
    if cmd == 'show startup-config':
        print('Command::Base error: unknown command')
        sys.exit(0)
    if cmd == 'more flash:startup-config':
        if os.environ.get('PILOT_STARTUP_REPLY') == 'not_config':
            print('!')
            sys.exit(0)
        if os.environ.get('PILOT_STARTUP_REPLY') == 'invalid':
            print('interface Home\n!')
            print('Command::Base error[123]: incomplete startup-config', file=sys.stderr)
            sys.exit(0)
        if os.environ.get('PILOT_STARTUP_REPLY') == 'failed':
            print('interface Home\n!')
            sys.exit(1)
        saved = d / 'startup'
        if os.environ.get('PILOT_STRICT_FRAME') == '1':
            print('! $$$ Model: Fixture\nsystem\n!')
        print('interface Home\n!')
        print(saved.read_text() if saved.exists() else '')
        if os.environ.get('PILOT_STRICT_FRAME') == '1':
            print('!')
        sys.exit(0)
    failed_read = d / 'fail-next-running-read'
    if failed_read.exists():
        failed_read.unlink()
        sys.exit(1)
    print('interface OpkgTun0\n!')
    if os.environ.get('PILOT_RUNNING_TIMEOUT') == '1':
        sys.exit(28)
    print('object-group fqdn AutoFixture\n include auto.example.edu')
    extra_auto_names = d / 'extra-auto-names'
    if extra_auto_names.exists():
        for name in extra_auto_names.read_text().splitlines():
            print(' include ' + name)
    print('!\ndns-proxy')
    print(' rebind-protect auto\n filter profile Fixture\n filter profile Fixture description Test')
    print(' filter profile Fixture dns53 upstream 192.0.2.53\n filter profile Fixture intercept enable')
    if os.environ.get('PILOT_ACTIVE_FILTER') == '1':
        print(' filter engine public\n filter assign interface profile Home Fixture')
    print(' route object-group AutoFixture ' + os.environ.get('PILOT_AUTO_ROUTE_TARGET', 'OpkgTun0') + ' auto\n!')
    if os.environ.get('PILOT_LEGACY_FILTER') == '1':
        print('ip hotspot\n host 02:00:00:00:00:01 filter profile Fixture\n!')
    print('\n'.join(sorted(rules)))
    sys.exit()
with (d / 'mutations').open('a') as stream:
    print(cmd, file=stream)
if cmd == 'system configuration save':
    (d / 'startup').write_text(state.read_text())
    sys.exit()
if cmd.startswith('ip name-server 127.0.0.1:65153 '):
    print('Dns::Manager error[22544486]: invalid IP address: 127.0.0.1.')
    sys.exit(122)
if os.environ.get('PILOT_REJECT_ATTACHMENT') == '1' and cmd.startswith('ip name-server 192.168.1.1:65153 '):
    print('Command::Base error: attachment refused by fixture')
    sys.exit(0)
if cmd.startswith('no ip name-server '):
    rules.discard(cmd[3:])
else:
    assert cmd.startswith('ip name-server '), cmd
    rules.add(cmd)
state.write_text(''.join(f'{rule}\n' for rule in sorted(rules)))
local = [r for r in rules if ':65153 ' in r]
target = 'ip name-server 1.1.1.1 cdninstagram.com on OpkgTun0'
lost = d / 'lost-live-rule'
if cmd == target:
    if local and os.environ.get('PILOT_DROP_DURING_RESTORE') == '1':
        lost.touch()
    elif not local and os.environ.get('PILOT_DROP_PERSISTS') != '1':
        lost.unlink(missing_ok=True)
active = [r.split()[2:4] for r in sorted(rules) if r != target or not lost.exists()]
(d / 'live').write_text('dns_server = 192.0.2.53:53 .\n' +
                       ''.join(f'dns_server = {ip if ":" in ip else ip + ":53"} {name}.\n' for ip, name in active))
if os.environ.get('PILOT_LOST_ATTACHMENT_REPLY') == '1' and cmd == 'ip name-server 192.168.1.1:65153 ggpht.com':
    sys.exit(1)
if os.environ.get('PILOT_STALE_ATTACHMENT') == '1' and cmd == 'no ip name-server 192.168.1.1:65153 ytimg.com':
    with (d / 'live').open('a') as stream:
        print('dns_server = 192.168.1.1:65153 ytimg.com.', file=stream)
if os.environ.get('PILOT_LOST_REPLY') == '1' and cmd == 'no ip name-server 1.1.1.1 cdninstagram.com on OpkgTun0':
    sys.exit(1)
""")
    binary = fake / "vward-dns"
    binary_script = fake / "dns-fixture.sh"
    binary_script.write_text(f"""#!/bin/sh
case "$1:$3" in
    domains:) printf '%s\n' {' '.join(DOMAINS)} ;;
    doh-pilot-selection:*) [ -n "${{PILOT_DOH_SELECTION:-}}" ] || exit 1; printf '%s\\n' "$PILOT_DOH_SELECTION" ;;
    probe:53) [ "${{PILOT_BAD_PROBE:-0}}" != 1 ] || exit 1
              if [ "${{PILOT_CACHE_ONLY:-0}}" != 1 ]; then
                  n=$(cat "$PILOT_FIXTURE/forwarded" 2>/dev/null) || n=1
                  echo "$((n+1))" > "$PILOT_FIXTURE/forwarded"
              fi ;;
    probe:65153|probe:65154) if [ "$3" = 65154 ] && [ -n "${{PILOT_REFRESH_AUTO_SNAPSHOT:-}}" ]; then
                  "$VWARD_NDMC" -c fixture-refresh-auto-targets || exit 1
              fi
              [ "${{PILOT_BAD_LOCAL_PROBE:-0}}" != 1 ] && {{ [ -z "$4" ] || [ "$4:$5" = '-address:192.168.1.1' ]; }} ;;
    health:65153|health:65154) [ -z "$4" ] || [ "$4:$5" = '-address:192.168.1.1' ] || exit 1
                 n=$(cat "$PILOT_FIXTURE/forwarded" 2>/dev/null) || n=1
                 if [ "${{6:-}}" = -forwarding ]; then
                     printf '%s %s %s\n' "$n" "$n" "${{PILOT_RECORDED_FAILURES:-0}}"
                 else
                     echo "$n $n"
                 fi ;;
    *) exit 1 ;;
esac
""")
    # A real process for the listener so the controller verifies /proc and the
    # start time exactly as on the router.
    fixture_c = fake / "resolver.c"
    fixture_c.write_text(r"""#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
int main(int argc, char **argv) {
    if (argc > 1 && strcmp(argv[1], "serve") == 0) {
        char logpath[4096];snprintf(logpath,sizeof(logpath),"%s/dns-serve-args",getenv("PILOT_FIXTURE"));FILE *log=fopen(logpath,"w");if(log){for(int i=1;i<argc;i++)fprintf(log,"%s\n",argv[i]);fclose(log);}
        if (getenv("PILOT_IGNORE_TERM")) {
            signal(SIGTERM, SIG_IGN);
            puts("ready");
            fflush(stdout);
        }
        for (;;) pause();
    }
    char path[4096];
    const char *root = getenv("PILOT_FIXTURE");
    if (!root) return 1;
    snprintf(path, sizeof(path), "%s/dns-fixture.sh", root);
    if (argc < 1) return 1;
    argv[0] = path;
    execv(path, argv);
    return 1;
}
""")
    subprocess.run([os.environ.get("CC", "cc"), str(fixture_c), "-o", str(binary)], check=True)
    for cmd in (ndmc, binary, binary_script):
        cmd.chmod(0o700)
    env = os.environ | {
        "PILOT_FIXTURE": temp, "VWARD_ROOT_PREFIX": temp, "VWARD_PROFILE_LIB": str(profile),
        "VWARD_DNS_BIN": str(binary), "VWARD_NDMC": str(ndmc),
        "VWARD_NDNPROXY_CONF": str(live), "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
    }
    pending = fake / "opt/var/lib/vward/dns-pilot/pending"

    # Keenetic's shell has awk but no comm applet.
    invoke = 'comm() { echo "comm: not found" >&2; return 127; }; . "$0"'
    pilot = SHELL + ["-c", invoke, str(HERE / "pilot.sh")]

    installed_pilot = None

    def call(action, **settings):
        if installed_pilot is not None and action.startswith(("media-", "auto-")):
            return subprocess.run(installed_pilot + [action], env=env | settings | {"VWARD_DNS_BIN": ""},
                                  text=True, capture_output=True, timeout=60)
        return subprocess.run(pilot + [action], env=env | settings, text=True, capture_output=True, timeout=60)

    def set_rules(rules):
        state.write_text("".join(f"{rule}\n" for rule in rules))
        entries = [r.split()[2:4] for r in sorted(rules)]
        live.write_text("dns_server = 192.0.2.53:53 .\n" +
                        "".join(f"dns_server = {ip} {name}\n" for ip, name in entries))

    def assert_restored(expected=OLD):
        assert sorted(state.read_text().splitlines()) == expected
        assert live.read_text().splitlines()[0] == "dns_server = 192.0.2.53:53 ."
        active = sorted(f"ip name-server {server.removesuffix(':53')} {name.rstrip('.')} on OpkgTun0"
                        for _, _, server, name in map(str.split, live.read_text().splitlines()[1:]))
        assert active == expected, active
        assert not pending.exists()

    # The current release uses the same real shell, native CLI fixture and
    # executable/PID proof. Historical write-enabled assertions below are
    # retained for a matching archived checkout, not the current release.
    if sys.argv[1:] != ["--legacy-write-suite"]:
        set_rules([])
        plan = call("plan")
        assert plan.returncode == 0 and "current_rules=0" in plan.stdout, plan
        for action in ("trial", "media-enable"):
            r = call(action)
            assert r.returncode != 0 and "legacy_dns_migration_required" in r.stderr, r
        assert call("auto-sync").returncode == 0
        assert call("auto-status").stdout.strip() == "state=migration_required"
        assert not (fake / "mutations").exists(), "new release wrote legacy DNS"
        supervisor=(ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
        tick_spy=fake / "tick-spy"
        tick_log=fake / "tick-spy.log"
        # The scoped helpers now run synchronously inside one serialized pair.
        # Observe their side effect without altering production redirection.
        tick_spy.write_text('#!/bin/sh\nprintf "%s\\n" "$1" >> "$TICK_LOG"\n');tick_spy.chmod(0o700)
        off_flag=fake / "router-off"
        def tick(name):
            body=re.search(r"^"+name+r"\(\)\n\{\n.*?^\}",supervisor,re.M|re.S).group()
            tick_log.unlink(missing_ok=True)
            subprocess.run(SHELL+["-c",body+"\n"+name],env=env|{"DNS_MEDIA_STATE":str(pending.parent),"DNS_MEDIA_BIN":str(tick_spy),"OFF_FLAG":str(off_flag),"TICK_LOG":str(tick_log)},text=True,capture_output=True,check=True)
            return tick_log.read_text().strip() if tick_log.exists() else ""
        (fake / "tmp/vward-dns-auto.targets").write_text("new discovered targets\n")
        assert tick("dns_media_tick")=="" and tick("dns_auto_tick")==""
        net = fake / "sys/class/net/opkgtun0"
        net.mkdir(parents=True)
        (net / "ifindex").write_text("13\n")
        (net / "flags").write_text("0x11\n")
        media = sorted(f"ip name-server 192.168.1.1:65153 {d}" for d in DOMAINS)
        scope_hash = hashlib.sha256((HERE / "domains.txt").read_bytes()).hexdigest()
        record = f"pilot_address=192.168.1.1\ntunnel=OpkgTun0\nscope_sha256={scope_hash}\n"
        pending.parent.mkdir(parents=True, mode=0o700)
        owned = pending.with_name("media-owned")
        enabled = pending.with_name("media-enabled")
        for path in (owned, enabled):
            path.write_text(record)
            path.chmod(0o600)
        assert tick("dns_media_tick")=="media-reconcile"
        off_flag.touch();assert tick("dns_media_tick")=="media-reconcile";off_flag.unlink()
        pidfile = fake / "tmp/vward-dns-media/pid"
        auto_pid = fake / "tmp/vward-dns-auto/pid"
        def no_writes():
            assert not (fake / "mutations").exists(), "routine legacy DNS mutation"
        def preserve():
            assert owned.read_text() == enabled.read_text() == record
            assert pidfile.exists()
        try:
            set_rules(media)
            r=call("media-reconcile")
            assert r.returncode == 0 and "legacy_dns_preserved" in r.stdout, r
            assert call("media-status").stdout.strip() == "state=preserved"
            listener=pidfile.read_text()
            for action in ("media-enable", "media-disable", "trial"):
                r=call(action)
                assert r.returncode != 0 and "legacy_dns_migration_required" in r.stderr, r
                preserve(); assert pidfile.read_text()==listener
            no_writes()
            # Loss/restoration of the tunnel, including cached answer without
            # a real forwarding counter increment, must not fabricate readiness.
            (net / "flags").write_text("0x10\n")
            r=call("media-reconcile")
            assert r.returncode==0 and "waiting_vpn" in r.stdout, r
            assert call("media-status").stdout.strip()=="state=waiting_vpn"
            preserve(); assert pidfile.read_text()==listener
            (net / "flags").write_text("0x11\n")
            for knobs,reason in (({"PILOT_BAD_PROBE":"1"}, "keenetic_probe_failed"),
                                 ({"PILOT_CACHE_ONLY":"1"}, "queries_not_seen_by_vward_dns")):
                r=call("media-reconcile",**knobs)
                assert r.returncode and reason in r.stderr,r
                assert call("media-status").stdout.strip()=="state=resolver_unavailable"
                assert not (pidfile.parent / "interface").exists()
                preserve();assert pidfile.read_text()==listener
            r=call("media-reconcile")
            assert r.returncode==0 and call("media-status").stdout.strip()=="state=preserved",r
            # No reattachment or reapply on partial, stale or foreign native rows.
            for rules in (media[:-1], media+["ip name-server 9.9.9.9 www.youtube.com"]):
                set_rules(rules)
                r=call("media-reconcile")
                assert r.returncode and "legacy_dns_migration_required" in r.stderr,r
                assert sorted(state.read_text().splitlines())==sorted(rules)
                preserve();assert pidfile.read_text()==listener
            set_rules(media[:-1])
            old_partial_pid=int(listener.split()[0]);os.kill(old_partial_pid,signal.SIGTERM)
            for _ in range(50):
                try: os.readlink(f"/proc/{old_partial_pid}/exe")
                except FileNotFoundError: break
                time.sleep(.02)
            r=call("media-reconcile")
            assert r.returncode and "legacy_dns_migration_required" in r.stderr,r
            listener=pidfile.read_text()
            assert int(listener.split()[0])!=old_partial_pid and sorted(state.read_text().splitlines())==media[:-1]
            set_rules(media)
            r=call("media-reconcile")
            assert r.returncode==0 and call("media-status").stdout.strip()=="state=preserved",r
            # Old executable may still be healthy after atomic package update.
            replacement=binary.with_suffix(".new")
            shutil.copy2(binary,replacement);replacement.replace(binary)
            assert os.readlink(f"/proc/{listener.split()[0]}/exe").endswith(" (deleted)")
            r=call("media-reconcile")
            assert r.returncode==0 and "legacy_dns_preserved" in r.stdout,r
            assert pidfile.read_text()==listener
            no_writes()
            # Auto scope retains its own existing journal, regardless of new
            # target snapshots, disabled toggle, supervisor or updater requests.
            auto_dir=pending.parent / "auto"
            auto_dir.mkdir(mode=0o700)
            scope="probe=auto.example.edu\nauto.example.edu\n"
            auto_record=f"pilot_address=192.168.1.1\ntunnel=OpkgTun0\nscope_sha256={hashlib.sha256(scope.encode()).hexdigest()}\n"+scope
            for path in (auto_dir / "media-owned",auto_dir / "media-enabled"):
                path.write_text(auto_record);path.chmod(0o600)
            assert tick("dns_auto_tick")=="auto-sync"
            auto_rule="ip name-server 192.168.1.1:65154 auto.example.edu"
            set_rules(media+[auto_rule])
            core=fake / "core-fixture"
            # Run the real core DNS scope verifier as on prior CI, not an ACK
            # substitute. It verifies configuration only, not client egress.
            subprocess.run(["go","build","-o",str(core),"."],cwd=ROOT / "tools/vward-core",check=True)
            env["VWARD_CORE_BIN"]=str(core)
            result=call("auto-sync")
            assert result.returncode==0 and "legacy_dns_preserved" in result.stdout,result
            assert call("auto-status").stdout.strip()=="state=preserved"
            old_auto=auto_pid.read_text()
            etc=fake / "opt/etc/vward/route-engine";etc.mkdir(parents=True)
            (etc / "dns-auto.off").touch()
            targets=fake / "tmp/vward-dns-auto.targets";targets.write_text("invalid changed targets\n")
            r=call("auto-sync")
            assert r.returncode==0 and auto_pid.read_text()==old_auto,r
            assert call("auto-suspend").returncode!=0
            assert all((auto_dir/n).read_text()==auto_record for n in ("media-owned","media-enabled"))
            no_writes()
            # Proved old non-empty saved baseline, explicit trial recovery only.
            # An empty or partial baseline, even with journal, is never cleanup authority.
            pending.write_text("pilot_address=192.168.1.1\n")
            pending.chmod(0o600)
            r=call("restore")
            assert r.returncode and "legacy_dns_migration_required" in r.stderr and pending.exists(),r
            no_writes()
            pending.write_text("pilot_address=192.168.1.1\n"+"\n".join(OLD)+"\n")
            (fake / "startup").write_text("\n".join(OLD)+"\n")
            trial_row="ip name-server 192.168.1.1:65153 cdninstagram.com"
            set_rules(OLD+[trial_row])
            r=call("restore")
            assert r.returncode and "legacy_dns_migration_required" in r.stderr and pending.exists(),r
            no_writes()
            # Never operate on a trial while active permanent ownership exists.
            # Only isolated acknowledged baseline can be restored.
            owned.unlink();enabled.unlink()
            for name in ("media-owned","media-enabled"):(auto_dir/name).unlink()
            r=call("restore")
            assert r.returncode and "dns_restore_unverified" in r.stderr and pending.exists(),r
            no_writes()
            r=call("restore",PILOT_STRICT_FRAME="1")
            assert r.returncode==0 and "original_dns_configuration_restored" in r.stdout,r
            assert not pending.exists() and sorted(state.read_text().splitlines())==OLD
            assert (fake/"mutations").read_text().splitlines()==["no "+trial_row]
        finally:
            for p in (pidfile,auto_pid):
                if p.exists():
                    pid=int(p.read_text().split()[0])
                    try:
                        executable=os.readlink(f"/proc/{pid}/exe")
                        if executable.removesuffix(" (deleted)")==str(binary):os.kill(pid,signal.SIGTERM)
                    except ProcessLookupError:pass
                    except FileNotFoundError:pass
        print("PILOT_LEGACY_PRESERVATION=PASS")
        raise SystemExit(0)

    set_rules([])
    result = call("plan")
    assert result.returncode == 0 and "current_rules=0 active_rules=0" in result.stdout, result
    assert not (fake / "mutations").exists(), "planning wrote the router"
    result = call("trial", VWARD_DNS_PILOT_HOLD_SECONDS="181")
    assert result.returncode and "invalid_hold_seconds" in result.stderr, result
    assert not (fake / "mutations").exists()
    for unverified in ("", "dns_server =\n", "dns_server = 9.9.9.9:53 *.www.youtube.com.\n"):
        live.write_text(unverified)
        result = call("trial")
        assert result.returncode and "live_rules_unverified" in result.stderr, result
        assert not (fake / "mutations").exists(), "pilot changed an unverified baseline"
    set_rules(OLD[:1])
    result = call("plan")
    assert result.returncode and "dns_scope_differs_from_expected" in result.stderr, result
    set_rules(OLD)
    result = call("plan")
    assert result.returncode == 0 and "plan_ready" in result.stdout, result
    assert not (fake / "mutations").exists(), "planning wrote the router"
    state.write_text(state.read_text() + "ip name-server 9.9.9.9 www.youtube.com\n")
    result = call("trial")
    assert result.returncode and "dns_scope_differs_from_expected" in result.stderr, result
    assert not (fake / "mutations").exists(), "pilot touched a foreign DNS rule"
    set_rules(OLD)

    # A correct running-config can coexist with only one active DNS rule.
    live.write_text("dns_server = 8.8.8.8 youtube.com\n")
    result = call("plan")
    assert result.returncode and "live_rules_unverified" in result.stderr, result
    result = call("trial")
    assert result.returncode and "live_rules_unverified" in result.stderr, result
    assert not (fake / "mutations").exists(), "an unverified live baseline was changed"
    set_rules(OLD)

    result = call("trial")
    assert (result.returncode == 0 and "result=trial_verified" in result.stdout
            and "result=original_dns_configuration_restored" in result.stdout), result
    assert_restored()

    # The current Viva baseline contains no old media rules. Rejection and
    # recovery must never bring those old rules back.
    for settings, marker in (({}, "trial_verified"),
                             ({"PILOT_LOST_ATTACHMENT_REPLY": "1"}, "attach_failed")):
        (fake / "forwarded").unlink(missing_ok=True)
        (fake / "mutations").unlink()
        set_rules([])
        result = call("trial", **settings)
        assert (result.returncode == bool(settings) and marker in result.stdout + result.stderr
                and "original_dns_configuration_restored" in result.stdout), result
        assert_restored([])
        assert all(":65153 " in line for line in (fake / "mutations").read_text().splitlines())

    (fake / "forwarded").unlink(missing_ok=True)
    result = call("trial", PILOT_STALE_ATTACHMENT="1")
    assert result.returncode and "dns_restore_unverified" in result.stderr, result
    assert pending.read_text() == "pilot_address=192.168.1.1\n"
    set_rules([])
    result = call("restore")
    assert result.returncode == 0, result
    assert_restored([])

    pending.write_text("pilot_address=192.168.1.1\n" + OLD[0] + "\n")
    result = call("restore")
    assert result.returncode and "invalid_recovery_record" in result.stderr, result
    pending.write_text("pilot_address=192.168.1.1\n")
    set_rules(["ip name-server 192.168.1.1:65153 cdninstagram.com"])
    result = call("restore", PILOT_LAN_ADDRESS="192.168.2.1")
    assert result.returncode == 0, result
    assert_restored([])

    (fake / "forwarded").unlink(missing_ok=True)
    with subprocess.Popen(pilot + ["trial"], env=env | {"VWARD_DNS_PILOT_HOLD_SECONDS": "90"},
                          stdout=subprocess.PIPE, stderr=subprocess.PIPE) as process:
        try:
            # The binary fixture emits nothing before this pair of shell writes.
            assert select.select([process.stdout], [], [], 12)[0], "trial never reached the hold"
            assert process.stdout.readline() == b"result=trial_verified\n"
            assert process.stdout.readline() == b"result=trial_hold seconds=90\n"
            assert len(state.read_text().splitlines()) == 8 and pending.exists()
            process.terminate()
            output, errors = process.communicate(timeout=12)
            assert process.returncode == 130 and b"original_dns_configuration_restored" in output, (output, errors)
        finally:
            if process.poll() is None:
                process.kill()
    assert_restored([])
    set_rules(OLD)

    (fake / "forwarded").unlink(missing_ok=True)
    result = call("trial", PILOT_REJECT_ATTACHMENT="1")
    assert result.returncode and "attach_failed" in result.stderr, result
    assert "ndmc_failed rc=0 command=ip name-server 192.168.1.1:65153 " in result.stderr, result
    assert "attachment refused by fixture" in result.stderr, result
    assert_restored()

    (fake / "forwarded").unlink(missing_ok=True)
    result = call("trial", PILOT_DROP_DURING_RESTORE="1")
    assert result.returncode == 0 and "original_dns_configuration_restored" in result.stdout, result
    assert not (fake / "lost-live-rule").exists(), "rollback left a configured rule inactive"
    assert_restored()

    (fake / "forwarded").unlink(missing_ok=True)
    result = call("trial", PILOT_DROP_DURING_RESTORE="1", PILOT_DROP_PERSISTS="1")
    assert result.returncode and "dns_restore_unverified" in result.stderr, result
    assert "original_dns_configuration_restored" not in result.stdout and pending.exists(), result
    result = call("restore")
    assert result.returncode == 0, result
    assert not (fake / "lost-live-rule").exists(), "manual recovery did not restore live DNS"
    assert_restored()
    (fake / "forwarded").unlink(missing_ok=True)
    result = call("trial", PILOT_LOST_REPLY="1")
    assert result.returncode and "attach_failed" in result.stderr, result
    assert_restored()
    result = call("trial", PILOT_BAD_PROBE="1")
    assert result.returncode and "keenetic_probe_failed" in result.stderr, result
    assert_restored()
    result = call("trial", PILOT_CACHE_ONLY="1")
    assert result.returncode and "queries_not_seen_by_vward_dns" in result.stderr, result
    assert_restored()

    # A detached recovery has the same effect if the shell was killed before cleanup.
    pending.write_text("\n".join(OLD) + "\n")
    set_rules([*OLD[1:], "ip name-server 127.0.0.1:65153 cdninstagram.com"])
    result = call("restore")
    assert result.returncode == 0, result
    assert_restored()

    # The address recorded before a trial remains the scope of a detached recovery.
    pending.write_text("pilot_address=192.168.1.1\n" + "\n".join(OLD) + "\n")
    set_rules([*OLD[1:], "ip name-server 192.168.1.1:65153 cdninstagram.com"])
    result = call("restore", PILOT_LAN_ADDRESS="192.168.2.1")
    assert result.returncode == 0, result
    assert_restored()

    # Permanent mode only admits the accepted zero-rule baseline.
    net = fake / "sys/class/net/opkgtun0"
    net.mkdir(parents=True)
    (net / "ifindex").write_text("13\n")
    (net / "flags").write_text("0x11\n")
    media = sorted(f"ip name-server 192.168.1.1:65153 {d}" for d in DOMAINS)
    scope_hash = hashlib.sha256((HERE / "domains.txt").read_bytes()).hexdigest()
    media_record = f"pilot_address=192.168.1.1\ntunnel=OpkgTun0\nscope_sha256={scope_hash}\n"
    owned = pending.with_name("media-owned")
    enabled = pending.with_name("media-enabled")
    pidfile = fake / "tmp/vward-dns-media/pid"
    supervisor = (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text()
    media_tick = re.search(r"^dns_media_tick\(\)\n\{\n.*?^\}", supervisor, re.M | re.S).group()
    media_tick = media_tick.replace(
        '( $UNNICE "$DNS_MEDIA_BIN" "$DMT_ACTION" </dev/null >/dev/null 2>&1 & )',
        '"$DNS_MEDIA_BIN" "$DMT_ACTION"',
    )
    tick_spy = fake / "media-tick"
    tick_spy.write_text('#!/bin/sh\nprintf "%s\\n" "$1"\n')
    tick_spy.chmod(0o700)
    off_flag = fake / "vward.off"

    def tick():
        return subprocess.run(
            SHELL + ["-c", media_tick + "\ndns_media_tick"],
            env=env | {"DNS_MEDIA_STATE": str(pending.parent), "DNS_MEDIA_BIN": str(tick_spy),
                       "OFF_FLAG": str(off_flag)}, capture_output=True, text=True, check=True,
        ).stdout.strip()

    assert tick() == "", "disabled mode must not spawn its minute job"
    before = (fake / "mutations").read_text()
    assert call("media-enable").returncode and not owned.exists()
    assert (fake / "mutations").read_text() == before
    set_rules([])

    packaged = binary
    try:
        r = call("media-enable", PILOT_BAD_PROBE="1")
        assert r.returncode and "original_dns_configuration_restored" in r.stdout, r
        assert_restored([])
        assert not owned.exists() and not enabled.exists() and not pidfile.exists()

        # The installed helper must use the packaged resolver with no bin override.
        package_dir = fake / "opt/share/vward/dns-media"
        package_dir.mkdir(parents=True, exist_ok=True)
        arch = {"x86_64": "amd64", "amd64": "amd64", "aarch64": "arm64", "arm64": "arm64"}[os.uname().machine]
        packaged = package_dir / f"vward-dns-linux-{arch}"
        shutil.copy2(binary, packaged)
        shutil.copy2(HERE / "domains.txt", package_dir / "domains.txt")
        helper = fake / "opt/bin/vward-dns-media.sh"
        helper.parent.mkdir(parents=True, exist_ok=True)
        shutil.copy2(HERE / "pilot.sh", helper)
        installed_pilot = SHELL + ["-c", invoke, str(helper)]
        r = call("media-enable")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        assert sorted(state.read_text().splitlines()) == media
        assert owned.read_text() == enabled.read_text() == media_record
        assert call("media-status").stdout.strip() == "state=ready"
        assert tick() == "media-reconcile"
        off_flag.touch()
        assert tick() == "media-disable"
        off_flag.unlink()
        assert call("trial").returncode and not pending.exists(), "trial reused an owned scope"
        reads = (fake / "reads").read_text()
        r = call("media-reconcile")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
        assert (fake / "reads").read_text() == reads, "healthy minute reread Keenetic"

        # A quick bounce may leave the same interface index and resolver PID.
        # A failed forwarded query invalidates cached proof without touching bindings.
        before = (fake / "mutations").read_text()
        listener = pidfile.read_text()
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1", PILOT_BAD_PROBE="1")
        assert r.returncode and "keenetic_probe_failed" in r.stderr, r
        assert call("media-status").stdout.strip() == "state=keenetic_probe_failed"
        forwarded = (fake / "forwarded").read_text()
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
        assert (fake / "forwarded").read_text() != forwarded
        assert (fake / "mutations").read_text() == before and pidfile.read_text() == listener

        # A working cache is fine for a timed check of unchanged proof;
        # after a failed check the production cleanup must drop that proof.
        answer_checked = fake / "tmp/vward-dns-media/answer-checked"
        proof_file = fake / "tmp/vward-dns-media/interface"
        before = (fake / "mutations").read_text()
        answer_checked.write_text(f"{int(time.time()) - 301}\n")
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1", PILOT_CACHE_ONLY="1")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
        assert int(answer_checked.read_text()) > int(time.time()) - 60

        # A listener can answer health TXT while both public DNS servers
        # fail. After a denial, a cached answer alone cannot certify recovery.
        answer_checked.write_text(f"{int(time.time()) - 301}\n")
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1", PILOT_BAD_LOCAL_PROBE="1", PILOT_BAD_PROBE="1")
        assert r.returncode and "error=local_dns_probe_failed" in r.stderr, r
        assert call("media-status").stdout.strip() == "state=local_dns_probe_failed"
        assert not proof_file.exists(), "an unsuccessful check kept stale proof"
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1", PILOT_BAD_PROBE="1")
        assert r.returncode and "error=keenetic_probe_failed" in r.stderr, r
        assert call("media-status").stdout.strip() == "state=keenetic_probe_failed"
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1", PILOT_CACHE_ONLY="1")
        assert r.returncode and "queries_not_seen_by_vward_dns" in r.stderr, r
        r = call("media-reconcile", PILOT_RECORDED_FAILURES="1")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout and proof_file.exists(), r
        assert (fake / "mutations").read_text() == before

        # A signed update replaces the binary atomically. The old listener
        # can still answer until its process exits, so TXT alone is stale.
        old_pid = int(pidfile.read_text().split()[0])
        replacement = packaged.with_suffix(".new")
        shutil.copy2(packaged, replacement)
        replacement.replace(packaged)
        assert os.readlink(f"/proc/{old_pid}/exe").endswith(" (deleted)")
        r = call("media-reconcile")
        assert r.returncode == 0 and "result=media_dns_recovered" in r.stdout, r
        new_pid = int(pidfile.read_text().split()[0])
        assert new_pid != old_pid and Path(f"/proc/{new_pid}/exe").samefile(packaged)
        assert (fake / "mutations").read_text() == before

        # Losing the tunnel alone changes no DNS rule. On link return, require
        # fresh forwarding proof even if the listener and rules never moved.
        (net / "flags").write_text("0x10\n")
        before = (fake / "mutations").read_text()
        r = call("media-reconcile")
        assert r.returncode == 0 and "result=media_dns_waiting_vpn" in r.stdout, r
        assert call("media-status").stdout.strip() == "state=waiting_vpn"
        assert (fake / "mutations").read_text() == before
        (net / "flags").write_text("0x11\n")
        (net / "ifindex").write_text("14\n")
        forwarded = (fake / "forwarded").read_text()
        r = call("media-reconcile")
        assert r.returncode == 0 and (fake / "forwarded").read_text() != forwarded, r
        assert (fake / "mutations").read_text() == before

        # The supervisor repairs only the missing live binding.
        lost = media[0].split()[-1]
        live.write_text("\n".join(line for line in live.read_text().splitlines()
                                    if line.split()[-1] != lost + ".") + "\n")
        r = call("media-reconcile")
        assert r.returncode == 0 and "result=media_dns_recovered" in r.stdout, r
        assert (fake / "mutations").read_text()[len(before):].splitlines() == [
            "no " + media[0], media[0]
        ]

        # Emulate restart with no listener and no configured/live media rules.
        pid = int(pidfile.read_text().split()[0])
        os.kill(pid, signal.SIGTERM)
        for _ in range(30):
            if not Path(f"/proc/{pid}/exe").exists():
                break
            time.sleep(.05)
        set_rules([])
        r = call("media-reconcile")
        assert r.returncode == 0 and "result=media_dns_recovered" in r.stdout, r
        assert int(pidfile.read_text().split()[0]) != pid
        assert sorted(state.read_text().splitlines()) == media

        foreign = "ip name-server 9.9.9.9 www.youtube.com"
        set_rules([*media[1:], foreign])
        before = (fake / "mutations").read_text()
        r = call("media-reconcile")
        assert r.returncode and "media_dns_scope_conflict" in r.stderr, r
        assert (fake / "mutations").read_text() == before and owned.exists()
        set_rules(media)
        # Rollback still works after the listener's binary has been removed.
        backup = fake / "resolver-backup"
        shutil.copy2(packaged, backup)
        packaged.unlink()
        r = call("media-disable", PILOT_LAN_ADDRESS="192.168.2.1")
        assert r.returncode == 0 and "original_dns_configuration_restored" in r.stdout, r
        assert_restored([])
        assert not owned.exists() and not enabled.exists() and not pidfile.exists()
        shutil.copy2(backup, packaged)

        # Power loss interrupted the initial commit. The owned journal alone
        # authorizes removal of the recorded partial attachment, not enabling.
        owned.write_text(media_record)
        unrelated = "ip name-server 9.9.9.9 example.net"
        set_rules([media[0], unrelated])
        r = call("media-reconcile")
        assert r.returncode == 0 and "original_dns_configuration_restored" in r.stdout, r
        assert state.read_text().splitlines() == [unrelated]
        assert not owned.exists() and not enabled.exists()

        # A custom scope is stored in the journal. Reconcile and rollback must
        # keep using it if the owner edits the configuration while it is active.
        scope = fake / "opt/etc/vward/dns-vpn-zones.conf"
        scope.parent.mkdir(parents=True, exist_ok=True)
        scope.write_text("probe=www.example.org\nexample.org\n")
        scope.chmod(0o600)
        custom_rule = "ip name-server 192.168.1.1:65153 example.org"
        r = call("media-enable")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        assert sorted(state.read_text().splitlines()) == sorted([unrelated, custom_rule])
        assert owned.read_text().endswith(scope.read_text())
        targets = fake / "tmp/vward-dns-auto.targets"
        core = fake / "vward-core"
        subprocess.run(["go", "build", "-o", str(core), "."], cwd=ROOT / "tools/vward-core", check=True)
        env["VWARD_CORE_BIN"] = str(core)
        updater = fake / "opt/share/vward/updater/current"
        updater.mkdir(parents=True)
        shutil.copy2(ROOT / "components/update-engine/vward-update-common-base.sh", updater)
        auto_rule = "ip name-server 192.168.1.1:65154 auto.example.edu"
        identity = Path("/proc/self/stat").read_text().rsplit(")", 1)[1].split()[19]
        proof = f"owner={os.getpid()} {identity}\nobserved={int(time.time()) - 60}\n"
        target_snapshot = "tunnel=opkgtun0\n" + proof + "www.example.org\nauto.example.edu\n"
        targets.write_text(target_snapshot)
        targets.chmod(0o600)
        before = (fake / "mutations").read_text()
        auto_owned = pending.with_name("auto") / "media-owned"
        assert call("auto-status").stdout.strip() == "state=idle"
        # Effective DNS may return a dangling or non-IP placeholder while
        # starting. Before attachment this must not authorize any rule.
        live_rules = live.read_text()
        live.write_text(live_rules.replace("192.0.2.53:53 .", "unavailable ."))
        r = call("auto-sync")
        assert r.returncode and "dns_auto_local_filter_unverified" in r.stderr, r
        assert (fake / "mutations").read_text() == before and not auto_owned.exists()
        live.write_text(live_rules)
        for reply in ("not_config", "invalid", "failed"):
            r = call("auto-sync", PILOT_STARTUP_REPLY=reply)
            assert r.returncode and "error=startup_dns_unverified" in r.stderr, r
            assert (fake / "mutations").read_text() == before
            assert not auto_owned.exists()
        for conflict in ({"PILOT_AUTO_ROUTE_TARGET": "OpkgTun1"}, {"PILOT_ACTIVE_FILTER": "1"}):
            r = call("auto-sync", **conflict)
            assert r.returncode and "error=dns_auto_route_unverified" in r.stderr, r
            assert (fake / "mutations").read_text() == before
            assert not auto_owned.exists()
            assert call("auto-status").stdout.strip() == "state=route_unverified"
        for change in ("stale", "future", "identity", "owner", "tunnel", "scope", "partial"):
            targets.write_text(target_snapshot)
            r = call("auto-sync", PILOT_REFRESH_AUTO_SNAPSHOT=change)
            assert r.returncode and "error=dns_auto_snapshot_changed" in r.stderr, r
            assert (fake / "mutations").read_text() == before and not auto_owned.exists()
            assert call("auto-status").stdout.strip() == "state=snapshot_changed"
        targets.write_text(target_snapshot)
        selection = "a" * 64
        r = call("auto-sync", PILOT_REFRESH_AUTO_SNAPSHOT="timestamp", PILOT_DOH_SELECTION=selection)
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        run_dir = fake / "tmp/vward-dns-auto"
        args = (fake / "dns-serve-args").read_text().splitlines()
        for flag, value in (("-service-intents",fake/"opt/etc/vward/doh-service-intents.private"),("-service-catalog",fake/"opt/etc/vward/doh-catalog.private"),("-service-inventory",fake/"opt/share/vward/console/services-catalog.json"),("-service-approval-dir",run_dir)):
            assert args[args.index(flag)+1] == str(value), args
        approval=(run_dir/"doh-approved").read_text().split()
        assert approval[:2] == (run_dir/"pid").read_text().split() and approval[-1]==selection, approval
        assert sorted(state.read_text().splitlines()) == sorted([unrelated, custom_rule, auto_rule])
        assert call("auto-status").stdout.strip() == "state=ready"
        (net / "flags").write_text("0x10\n")
        assert call("auto-status").stdout.strip() == "state=waiting_vpn"
        (net / "flags").write_text("0x11\n")
        (net / "ifindex").write_text("15\n")
        assert call("auto-status").stdout.strip() == "state=recovering"
        (net / "ifindex").write_text("14\n")
        before = (fake / "mutations").read_text()
        reads = (fake / "reads").read_text()
        r = call("auto-sync")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
        assert (fake / "mutations").read_text() == before
        assert (fake / "reads").read_text() == reads, "recent automatic route proof was reread"

        # A failed read during ndnproxy reload does not justify removing
        # active bindings. A later successful read is not proof of a conflict.
        route_checked = fake / "tmp/vward-dns-auto/route-checked"
        route_checked.write_text(f"{int(time.time()) - 301}\n")
        (fake / "fail-next-running-read").touch()
        r = call("auto-sync")
        assert r.returncode and "error=media_dns_snapshot_unverified" in r.stderr, r
        assert (fake / "mutations").read_text() == before and auto_owned.exists()
        assert call("auto-status").stdout.strip() == "state=route_unverified"

        # ndnproxy may momentarily omit the default row during reload.
        live_rules = live.read_text()
        live.write_text("".join(row for row in live_rules.splitlines(keepends=True)
                                if not row.endswith(" .\n")))
        r = call("auto-sync")
        assert r.returncode and "error=dns_auto_local_filter_unverified" in r.stderr, r
        assert (fake / "mutations").read_text() == before and auto_owned.exists()
        assert call("auto-status").stdout.strip() == "state=route_unverified"
        live.write_text(live_rules.replace("192.0.2.53:53 .", "unknown ."))
        r = call("auto-sync")
        assert r.returncode and "dns_auto_local_filter_unverified" in r.stderr, r
        assert (fake / "mutations").read_text() == before and auto_owned.exists()
        live.write_text(live_rules)
        r = call("auto-sync")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
        assert (fake / "mutations").read_text() == before

        # Keep the same eight names through three reloads with overlapping
        # auto-sync calls. The manual binding and the foreign rule must stay.
        extra_names = [f"zone{i}.example.edu" for i in range(7)]
        extra_file = fake / "extra-auto-names"
        extra_file.write_text("\n".join(extra_names) + "\n")
        targets.write_text(target_snapshot + extra_file.read_text())
        r = call("auto-sync")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        before_reload = (fake / "mutations").read_text()
        eight_rules = sorted([unrelated, custom_rule, auto_rule] +
                             [f"ip name-server 192.168.1.1:65154 {name}" for name in extra_names])
        assert sorted(state.read_text().splitlines()) == eight_rules
        live_rules = live.read_text()
        for _ in range(3):
            live.write_text("".join(row for row in live_rules.splitlines(keepends=True)
                                    if not row.endswith(" .\n")))
            with ThreadPoolExecutor(max_workers=2) as workers:
                attempts = [workers.submit(call, "auto-sync") for _ in range(2)]
                results = [attempt.result() for attempt in attempts]
            assert any(r.returncode and "dns_auto_local_filter_unverified" in r.stderr for r in results), results
            assert sorted(state.read_text().splitlines()) == eight_rules
            assert call("auto-status").stdout.strip() == "state=route_unverified"
            live.write_text(live_rules)
            r = call("auto-sync")
            assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
            assert (fake / "mutations").read_text() == before_reload

        # A positively identified local forwarder still requires withdrawal.
        live.write_text(live_rules.replace("192.0.2.53:53 .", "127.0.0.1:5300 ."))
        r = call("auto-sync")
        assert r.returncode == 0 and "result=original_dns_configuration_restored" in r.stdout, r
        assert sorted(state.read_text().splitlines()) == sorted([unrelated, custom_rule])
        extra_file.unlink()
        targets.write_text(target_snapshot)
        r = call("auto-sync")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        before = (fake / "mutations").read_text()

        # A filter assigned later may only be observable in running-config.
        route_checked = fake / "tmp/vward-dns-auto/route-checked"
        route_checked.write_text(f"{int(time.time()) - 301}\n")
        before_timeout = (state.read_bytes(), live.read_bytes(), (fake / "mutations").read_bytes())
        auto_enabled = auto_owned.with_name("media-enabled")
        r = call("auto-sync", PILOT_RUNNING_TIMEOUT="1")
        assert r.returncode and "error=media_dns_snapshot_unverified" in r.stderr, r
        assert auto_owned.exists() and auto_enabled.exists(), "timed-out read withdrew the DNS profile"
        assert before_timeout == (state.read_bytes(), live.read_bytes(), (fake / "mutations").read_bytes())
        (net / "flags").write_text("0x10\n")
        r = call("auto-sync", PILOT_LEGACY_FILTER="1")
        assert r.returncode == 0 and "result=original_dns_configuration_restored" in r.stdout, r
        assert (fake / "mutations").read_text()[len(before):].splitlines() == ["no " + auto_rule]
        assert sorted(state.read_text().splitlines()) == sorted([unrelated, custom_rule])
        assert not auto_owned.exists() and not route_checked.exists()
        (net / "flags").write_text("0x11\n")
        r = call("auto-sync")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        before = (fake / "mutations").read_text()

        # The updater can remove live and saved automatic rules before
        # rollback. A caller without the established barrier cannot act.
        startup = fake / "startup"
        startup.write_text(state.read_text())
        token = f"{os.getpid()}:{int(time.time())}:vward-update"
        markers = (fake / "tmp/vward-update-requested", fake / "tmp/vward-update.lock/owner",
                   fake / "opt/var/run/vward/updater.lock/owner")
        for marker in markers:
            marker.parent.mkdir(parents=True, exist_ok=True)
            marker.write_text(token + "\n")
        r = call("auto-suspend", VWARD_DNS_AUTO_UPDATE_TOKEN="wrong:vward-update")
        assert r.returncode and "error=updater_busy" in r.stderr and (fake / "mutations").read_text() == before, r
        auto_lock = fake / "tmp/vward-dns-auto-sync.lock"
        auto_lock.mkdir()
        (auto_lock / "pid").write_text(f"{os.getpid()}\n")
        r = call("auto-suspend", VWARD_DNS_AUTO_UPDATE_TOKEN=token)
        assert r.returncode and "error=dns_auto_sync_busy" in r.stderr and auto_owned.exists(), r
        assert (fake / "mutations").read_text() == before
        shutil.rmtree(auto_lock)
        pending.touch()
        r = call("auto-suspend", VWARD_DNS_AUTO_UPDATE_TOKEN=token)
        assert r.returncode and "error=prior_trial_requires_restore" in r.stderr and auto_owned.exists(), r
        assert (fake / "mutations").read_text() == before
        pending.unlink()
        r = call("auto-suspend", VWARD_DNS_AUTO_UPDATE_TOKEN=token, PILOT_STARTUP_REPLY="invalid")
        assert r.returncode and "error=dns_restore_unverified" in r.stderr and auto_owned.exists(), r
        assert sorted(startup.read_text().splitlines()) == sorted([unrelated, custom_rule, auto_rule])
        assert (fake / "mutations").read_text()[len(before):].splitlines() == ["no " + auto_rule]

        auto_pid = fake / "tmp/vward-dns-auto/pid"
        os.kill(int(auto_pid.read_text().split()[0]), signal.SIGTERM)
        stubborn = subprocess.Popen([str(packaged), "serve"], env=env | {"PILOT_IGNORE_TERM": "1"},
                                    stdout=subprocess.PIPE, text=True)
        try:
            assert select.select([stubborn.stdout], [], [], 5)[0] and stubborn.stdout.readline().strip() == "ready"
            started = Path(f"/proc/{stubborn.pid}/stat").read_text().rsplit(")", 1)[1].split()[19]
            auto_pid.write_text(f"{stubborn.pid} {started}\n")
            for _ in range(2):
                r = call("auto-suspend", VWARD_DNS_AUTO_UPDATE_TOKEN=token)
                assert r.returncode and "error=resolver_stop_unverified" in r.stderr and auto_owned.exists(), r
                assert stubborn.poll() is None
                assert sorted(startup.read_text().splitlines()) == sorted([unrelated, custom_rule])
        finally:
            stubborn.kill()
            stubborn.wait(timeout=5)
            stubborn.stdout.close()
        r = call("auto-suspend", VWARD_DNS_AUTO_UPDATE_TOKEN=token)
        assert r.returncode == 0 and "result=original_dns_configuration_restored" in r.stdout, r
        assert sorted(startup.read_text().splitlines()) == sorted([unrelated, custom_rule])
        assert not auto_owned.exists()
        for marker in markers:
            marker.unlink()
        markers[1].parent.rmdir()
        markers[2].parent.rmdir()
        r = call("auto-sync")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r

        switch = fake / "opt/etc/vward/route-engine/dns-auto.off"
        switch.parent.mkdir(parents=True, exist_ok=True)
        switch.touch()
        foreign_auto = "ip name-server 9.9.9.9 child.auto.example.edu"
        set_rules([unrelated, custom_rule, auto_rule, foreign_auto])
        r = call("auto-sync")
        assert r.returncode == 0 and "result=original_dns_configuration_restored" in r.stdout, r
        assert sorted(state.read_text().splitlines()) == sorted([unrelated, custom_rule, foreign_auto])
        set_rules([unrelated, custom_rule])
        switch.unlink()
        targets.write_text("tunnel=opkgtun1\n" + proof + "auto.example.edu\n")
        r = call("auto-sync")
        assert r.returncode == 0 and sorted(state.read_text().splitlines()) == sorted([unrelated, custom_rule]), r
        targets.unlink()
        # Emulate a process left by an interrupted enable before ownership
        # was recorded. Changing the scope must replace that process.
        orphan = pidfile.read_text()
        owned.unlink()
        enabled.unlink()
        set_rules([unrelated])
        scope.write_text("probe=www.example.org\nexample.org\nexample.net\n")
        # The existing unrelated binding overlaps example.net and blocks it.
        r = call("media-enable")
        assert r.returncode and "dns_scope_differs_from_expected" in r.stderr, r
        assert pidfile.read_text() == orphan
        scope.write_text("probe=www.example.org\nexample.org\nexample.edu\n")
        r = call("media-enable")
        assert r.returncode == 0 and "result=media_dns_enabled" in r.stdout, r
        assert pidfile.read_text() != orphan
        assert owned.read_text().endswith(scope.read_text())
        scope.write_text("probe=www.example.com\nexample.com\n")
        r = call("media-reconcile")
        assert r.returncode == 0 and "result=media_dns_ready" in r.stdout, r
        r = call("media-disable")
        assert r.returncode == 0 and "original_dns_configuration_restored" in r.stdout, r
        assert state.read_text().splitlines() == [unrelated]
        scope.write_text("probe=www.example.com\n*\n")
        before = (fake / "mutations").read_text()
        r = call("media-enable")
        assert r.returncode and "invalid_dns_scope" in r.stderr, r
        assert (fake / "mutations").read_text() == before
    finally:
        if pidfile.exists():
            pid = int(pidfile.read_text().split()[0])
            exe = Path(f"/proc/{pid}/exe")
            if exe.is_symlink() and os.readlink(exe).removesuffix(" (deleted)") in (str(binary), str(packaged)):
                os.kill(pid, signal.SIGTERM)

print("VWARD_DNS_PILOT=PASS")
