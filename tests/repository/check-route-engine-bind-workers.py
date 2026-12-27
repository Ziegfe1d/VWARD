#!/usr/bin/env python3
"""Real shell process regression: DNS binding workers stay children of Live.

The old double fork yields ppid=1 with the engine argv, briefly or beyond
S91's two-second recheck. Neither is another engine. A real second engine
must still count. No router commands are executed.
"""
import os
import re
import shutil
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
ENGINE = (ROOT / 'components/route-engine/scripts/vward-route-engine.sh').read_text()
S91 = (ROOT / 'components/runtime/init.d/S91vward-route-engine').read_text()


def fn(src, name):
    m = re.search(r'^' + name + r'\(\)\n\{\n.*?^\}\n', src, re.M | re.S)
    return m.group(0) if m else ''


def pids(path):
    result = {}
    for entry in Path('/proc').glob('[0-9]*'):
        try:
            if str(path).encode() in (entry / 'cmdline').read_bytes().split(b'\0'):
                fields = (entry / 'stat').read_text().rsplit(')', 1)[1].split()
                result[int(entry.name)] = (fields[0], int(fields[1]))
        except (OSError, IndexError):
            pass
    return result


def count(rows):
    live = 'adaptive_live_pids() { printf "%s\\n" ' + ' '.join(map(str, rows)) + '; }\n'
    return subprocess.check_output(['sh', '-c', live + fn(S91, 'adaptive_core_count') + 'adaptive_core_count'], text=True).strip()


shells = [['sh']] + ([[shutil.which('busybox'), 'ash']] if shutil.which('busybox') else [])
errors = []
for shell in shells:
    for delay in (0.5, 3.5):
        with tempfile.TemporaryDirectory() as td:
            t = Path(td)
            script = t / 'engine.sh'
            body = f'''HOST_TAGS=M
VWARD_DNS_SERVER=192.0.2.1
valid_fqdn() {{ return 0; }}
refresh_sets() {{ :; }}
classifier_check() {{ :; }}
classify_host() {{ echo M; }}
list_watch_check() {{ :; }}
agh_bind() {{ AB_REPLY=$(sleep {delay}; echo ok); }}
nslookup() {{ :; }}
{fn(ENGINE, 'agh_bind_start')}
{fn(ENGINE, 'agh_bind_stop')}
{fn(ENGINE, 'handle_host')}
handle_host example.org
touch '{t}/ready'
while [ ! -f '{t}/stop' ]; do sleep 0.1; done
{('agh_bind_stop' if fn(ENGINE, 'agh_bind_stop') else ':')}
'''
            script.write_text(body)
            with (t / 'out').open('w') as out:
                main = subprocess.Popen(shell + [str(script)], stdout=out, stderr=out, start_new_session=True)
                other = None
                try:
                    deadline = time.monotonic() + 4
                    while not (t / 'ready').exists() and time.monotonic() < deadline:
                        time.sleep(0.01)
                    assert (t / 'ready').exists(), (t / 'out').read_text()
                    initial = pids(script)
                    workers = {p: v for p, v in initial.items() if p != main.pid}
                    assert workers, 'fixture did not start the real binding worker'
                    c1 = count(initial)
                    time.sleep(2.05)
                    c2 = count(pids(script))
                    if c1 != '1' or c2 != '1' or any(v[1] not in initial for v in workers.values()):
                        errors.append(f'{shell} bind={delay}s cores={c1}->{c2} processes={initial}; DNS worker orphaned')
                    # Real independent shell with the same engine argv remains a duplicate.
                    other = subprocess.Popen(shell + [str(script)], stdout=out, stderr=out, start_new_session=True)
                    time.sleep(0.1)
                    assert int(count(pids(script))) >= 2, 'real independent engine was hidden'
                    os.killpg(other.pid, signal.SIGKILL)
                    other.wait()
                    other = None
                    (t / 'stop').touch()
                    main.wait(timeout=5)
                    left = {p: v for p, v in pids(script).items() if v[0] != 'Z'}
                    if left:
                        errors.append(f'worker left after engine cleanup: {left}')
                finally:
                    for proc in (main, other):
                        if proc:
                            try:
                                os.killpg(proc.pid, signal.SIGKILL)
                            except ProcessLookupError:
                                pass
                            proc.wait()
if errors:
    raise SystemExit('BIND_WORKERS=FAIL: ' + '\n'.join(errors))
print('BIND_WORKERS=PASS')

# A slow native DNS queue must not turn a burst of distinct observed names
# into an equally large number of supplemental native lookups. No network:
# only the lookup endpoint and the surrounding classifiers are fakes.
def pressure_case(shell, mode):
    with tempfile.TemporaryDirectory() as td:
        t = Path(td)
        script = t / 'burst.sh'
        body = r'''
T=$1
MODE=$2
EVENT_LOG="$T/events"
VWARD_DNS_SERVER=192.0.2.1
VWARD_AGH_BIND=0
AGH_JOBS=
valid_fqdn() { return 0; }
refresh_sets() { :; }
classifier_check() { :; }
classify_host() { case "$1" in smart.*) echo S ;; adaptive*) : ;; *) echo M ;; esac; }
list_watch_check() { :; }
is_adaptive() { return 0; }
handle_adaptive() { echo "$1" >> "$T/adaptive"; }
# Opt-in legacy uses a harmless policy ledger. Disabled mode exercises the
# production agh_bind early return; neither mode can call a real router tool.
ndmc() { echo accidental-mutation >> "$T/unexpected"; return 1; }
nslookup() {
    [ "$2" = "$VWARD_DNS_SERVER" ] || echo wrong-target >> "$T/unexpected"
    : > "$T/lookup.$1"
    while [ ! -e "$T/release" ]; do sleep 0.05; done
    : > "$T/done.$1"
    [ "$1" = again.test ] && return 0
    return 1
}
''' + fn(ENGINE, 'agh_bind') + r'''
if [ "$MODE" = writer ]; then
    agh_bind() { : > "$T/accepted.$1"; }
fi
''' + fn(ENGINE, 'agh_bind_start') + fn(ENGINE, 'agh_bind_stop') + fn(ENGINE, 'handle_host') + r'''
# Exercise pruning a stale pid from a previous finished job. This live pid is
# unrelated to this engine; it must not consume a worker slot.
AGH_JOBS="$PPID"
handle_host smart.test
for i in 1 2 3 4 5 6 7 8 9 10 11 12; do
    case "$i" in 2|4|6|8|10|12) n=adaptive ;; *) n=manual ;; esac
    handle_host "$n$i.test"
done
: > "$T/arrived"
while [ ! -e "$T/release" ]; do sleep 0.05; done
# Wait for just our actual jobs to finish; production stop+restart is not
# needed for admission to resume on the next organic observation.
wait
handle_host manual7.test
handle_host again.test
agh_bind_stop
'''
        script.write_text(body)
        with (t / 'out').open('w') as out:
            proc = subprocess.Popen([*shell, str(script), td, mode],
                                    stdout=out, stderr=out, start_new_session=True)
            try:
                def await_file(path):
                    deadline = time.monotonic() + 5
                    while not path.exists() and time.monotonic() < deadline:
                        time.sleep(0.01)
                    assert path.exists(), ('capture loop blocked', (t / 'out').read_text())
                await_file(t / 'arrived')
                (t / 'release').touch()
                assert proc.wait(timeout=5) == 0, (t / 'out').read_text()
                names = {p.name[7:] for p in t.glob('lookup.*')}
                assert 'smart.test' not in names and 'again.test' in names
                assert len((t / 'adaptive').read_text().splitlines()) == 6
                assert not (t / 'unexpected').exists()
                expected = {'manual1.test', 'adaptive2.test', 'manual3.test',
                            'adaptive4.test', 'manual5.test', 'manual7.test', 'again.test'}
                assert names == expected, (shell, mode, "unbounded DNS workers or lost re-observation", names)
                assert {p.name[5:] for p in t.glob('done.*')} == expected
                accepted = {p.name[9:] for p in t.glob('accepted.*')}
                assert accepted == (expected if mode == 'writer' else set())
                events = (t / 'events').read_text().splitlines()
                assert sum('|DNS_WARM_BUSY|' in x for x in events) == 1, events
                assert sum('|DNS_WARM_RESUMED|deferred=7' in x for x in events) == 1, events
                print(f'DNS_WARM_PRESSURE=PASS shell={shell} mode={mode} admitted=5/12 deferred=7 reobserved=1 fresh=1 adaptive=6')
            finally:
                (t / 'release').touch()
                if proc.poll() is None:
                    os.killpg(proc.pid, signal.SIGKILL)
                    proc.wait()

for shell in shells:
    for mode in ('disabled', 'writer'):
        pressure_case(shell, mode)
