#!/usr/bin/env python3
"""Exact native log cache function: failed refresh must not erase last good snapshot."""
from pathlib import Path
import tempfile, subprocess, os, json, time, shutil
root=Path(__file__).resolve().parents[2]
api=(root/'web/cgi-bin/api.cgi').read_text()
func=api[api.index('        keenetic_snapshot() ('):api.index('        log_timeline_source() {')]
with tempfile.TemporaryDirectory() as d:
    d=Path(d)
    curl=d/'curl'
    curl.write_text('#!/bin/sh\nprintf "request\\n" >> "$CALLS"\n[ "$MODE" = good ] || exit 28\ncat "$ROWS"\n')
    curl.chmod(0o700)
    rows=d/'rows'; rows.write_text(json.dumps({'log':[{'id':1,'timestamp':'2026-12-12T00:01:01Z','ident':'ndm','message':{'level':'Info','message':'last-good-marker'}}]}))
    now=int(time.time())
    env=os.environ|{'NDM_CACHE_DIR':str(d/'cache'),'CURL':str(curl),'JQ':shutil.which('jq') or 'jq','LOG_NOW':str(now),'LOG_TZ':'+0000','VWARD_RCI_BASE':'http://127.0.0.1/rci','CALLS':str(d/'calls'),'ROWS':str(rows)}
    def run(mode,t):
        return subprocess.run(['sh','-c',func+'\nkeenetic_snapshot'],env=env|{'MODE':mode,'LOG_NOW':str(t)},text=True,capture_output=True,check=True).stdout
    old=now-60
    fresh=run('good',old)
    assert 'last-good-marker' in fresh and f'@@VWARD-SNAPSHOT fresh {old}' in fresh,repr(fresh)
    cache=d/'cache/keenetic-log/current'; first=cache.read_bytes()
    os.utime(cache,(old,old))
    assert run('fail',old+10)==fresh  # fresh cache hit retains its source timestamp, not request time
    assert (d/'calls').read_text().count('request')==1
    failed=run('fail',now)
    assert 'last-good-marker' in failed and 'Снимок Keenetic не обновлён' in failed and f'@@VWARD-SNAPSHOT stale {old}' in failed,repr(failed)
    assert cache.read_bytes()==first and int(cache.stat().st_mtime)==old
    # Keep the fixture clock deterministic across an actual wall-clock second boundary.
    os.utime(d/'cache/keenetic-log/failure',(now,now))
    assert 'last-good-marker' in run('fail',now)
    assert (d/'calls').read_text().count('request')==2
    os.utime(d/'cache/keenetic-log/failure',(old,old))
    rows.write_text(json.dumps({'log':[]}))
    clean=run('good',now)
    assert 'last-good-marker' not in clean and 'Журнал пуст' in clean and f'@@VWARD-SNAPSHOT fresh {now}' in clean
    # Old cache migration: retain the original text, never claim a new provenance.
    cache.write_text('2026-12-12T00:01:01Z|KEENETIC|info|ndm|legacy-marker\n');os.utime(cache,(now,now))
    legacy=run('fail',now)
    assert '@@VWARD-SNAPSHOT unknown 0' in legacy and 'legacy-marker' in legacy
    os.utime(cache,(old,old))
    legacy=run('fail',now)
    assert '@@VWARD-SNAPSHOT unknown 0' in legacy and 'legacy-marker' in legacy and 'прежние записи на неизвестно' in legacy
print('KEENETIC_LOG_LAST_GOOD=PASS')
