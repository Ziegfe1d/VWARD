#!/usr/bin/env python3
"""Deterministic signal boundary at actual switch transaction staging."""
from pathlib import Path
import hashlib
import shutil
import subprocess
import tempfile
root=Path(__file__).resolve().parents[2]
src=(root/'components/tunnel-guard/scripts/vward-vless-engine.sh').read_text()
funcs=src[src.index('failover_busy() {'):src.index('# bell SEV')]
shells = [['sh']]
if shutil.which('busybox'):
    shells.append([shutil.which('busybox'), 'ash'])
for shell in shells:
    for scenario in ('after-rename','foreign-after-rename','lost-owner','stage-failure','rollback-failure','restart-no-ack','metadata-commit'):
        with tempfile.TemporaryDirectory() as d:
            t=Path(d); run=t/'run';run.mkdir();etc=t/'etc';etc.mkdir();work=t/'work';work.mkdir();lock=run/'v0.failover';lock.mkdir();(lock/'pid').write_text('999999999\n');(etc/'v0.json').write_text('OLD\n');(work/'old.json').write_text('OLD\n');(work/'links').write_text('candidate\n')
            script=t/'test.sh'
            script.write_text(r'''#!/bin/sh
n=0; switch_name=OpkgTun0; BIN=/bin/true; TS_TRIAL=0
ENGINE_ETC=$1/etc; ENGINE_RUN=$1/run; TMPD=$1/work; CASE=$2; ROOT=$1
cleanup(){ [ -z "$TMPD" ] || rm -rf "$TMPD"; }
log(){ :; }
config(){ printf 'NEW\n' > "$3"; }
adapter_of(){ echo opkgtun0; }
stop_one(){ echo stop >> "$ROOT/restarts"; rm -f "$ROOT/running"; }
start_one(){ echo start >> "$ROOT/restarts"; [ "$CASE" = restart-no-ack ] || wc -l < "$ROOT/restarts" > "$ROOT/running"; return 0; }
pid_of(){ [ -f "$ROOT/running" ] && cat "$ROOT/running"; }
connected(){ [ "$CASE" = metadata-commit ]; }
parse(){ printf 'host\tfoo\nport\t443\n'; }
profile_name(){ echo New; }
sha256_of(){ sha256sum "$1" | cut -d' ' -f1; }
save_applied(){ printf '%s\n' "$2" "$3" "$4" > "$ENGINE_ETC/v0.applied"; [ "$CASE" != metadata-commit ] || kill -TERM "$$"; }
replace_private(){
    if [ "$1" = "$TMPD/c.json" ]; then
        [ "$CASE" != stage-failure ] || return 1
        cp "$1" "$2" || return 1
        case "$CASE" in
        foreign-after-rename) printf 'FOREIGN\n' > "$2"; kill -TERM "$$";;
        lost-owner) printf '999999999\n' > "$ENGINE_RUN/v0.failover/pid"; kill -TERM "$$";;
        after-rename|rollback-failure) kill -TERM "$$";;
        esac
    else
        [ "$CASE" != rollback-failure ] || return 1
        cp "$1" "$2"
    fi
}
sleep(){ :; }
'''+funcs+r'''
printf '%s\n' "$$" > "$ENGINE_RUN/v0.failover/pid"
trap switch_cleanup EXIT
trap 'exit 130' HUP INT TERM
try_server 0 OpkgTun0 1
r=$?
[ "$r" = 0 ] || restore_server 0
exit "$r"
''')
            p=subprocess.run([*shell,str(script),d,scenario],capture_output=True,timeout=10,text=True)
            content=(etc/'v0.json').read_text(); hold=lock.exists(); restarted=(t/'restarts').exists()
            if scenario=='after-rename': assert p.returncode==130 and content=='OLD\n' and not hold and not restarted,(scenario,p.returncode,content,hold,restarted)
            elif scenario=='foreign-after-rename': assert content=='FOREIGN\n' and (lock/'rollback.pending').is_file() and (work/'old.json').is_file() and not restarted,(scenario,p.returncode,content,hold,restarted)
            elif scenario=='lost-owner': assert content=='NEW\n' and (lock/'rollback.pending').is_file() and (work/'old.json').is_file() and not restarted,(scenario,p.returncode,content,hold,restarted)
            elif scenario=='stage-failure': assert content=='OLD\n' and not hold and not restarted,(scenario,p.returncode,content,hold,restarted)
            elif scenario=='rollback-failure': assert content=='NEW\n' and (lock/'rollback.pending').is_file() and (work/'old.json').is_file(),(scenario,p.returncode,content,hold)
            elif scenario=='restart-no-ack': assert content=='OLD\n' and (lock/'rollback.pending').is_file() and (work/'old.json').is_file(),(scenario,p.returncode,content,hold)
            elif scenario=='metadata-commit': assert content=='NEW\n' and not hold and (etc/'v0.applied').read_text().splitlines()[0]==hashlib.sha256(b'NEW\n').hexdigest(),(scenario,p.returncode,content,hold)
            print(shell[-1],scenario,'PASS')
    # Exercise the real replace_private helper (not the signal fixture double)
    # with a mismatched and matching exact before image.
    with tempfile.TemporaryDirectory() as d:
        t=Path(d); (t/'expected').write_text('OLD\n');(t/'candidate').write_text('NEW\n');(t/'actual').write_text('FOREIGN\n')
        replacement=src[src.index('replace_private() ('):src.index('# The private digest')]
        script=replacement+funcs+'\nreplace_private "$1/candidate" "$1/actual" "$1/expected"\n'
        p=subprocess.run([*shell,'-c',script,'sh',d]);assert p.returncode!=0 and (t/'actual').read_text()=='FOREIGN\n'
        (t/'actual').write_text('OLD\n');p=subprocess.run([*shell,'-c',script,'sh',d]);assert p.returncode==0 and (t/'actual').read_text()=='NEW\n'
        (t/'actual').unlink();(t/'actual').symlink_to(t/'expected');p=subprocess.run([*shell,'-c',script,'sh',d]);assert p.returncode!=0 and (t/'actual').is_symlink()
print('VLESS_SWITCH_INTERRUPTION=PASS')
