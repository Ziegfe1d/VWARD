#!/usr/bin/env python3
"""Actual CGI acknowledgement, duplicate exclusion and subsequent distinct updater job."""
import sys,tempfile,time
from pathlib import Path
sys.path.insert(0,str(Path(__file__).resolve().parents[1]/'repository'))
from ai_bulk_fixture import cgi
from service_fixture import Services

with tempfile.TemporaryDirectory() as td:
    s=Services(Path(td)); gate=s.tmp/'hold-updater'; stub=s.tmp/'test-updater'
    gate.touch();stub.write_text('#!/bin/sh\n[ "$1" = --check ] || exit 98\nwhile [ -f "$TEST_GATE" ]; do sleep 0.1; done\necho "Update engine migration pending: engine download failed"\nexit 34\n');stub.chmod(0o755)
    s.env.update(TEST_GATE=str(gate),VWARD_UPDATER_BIN=str(stub),VWARD_CONSOLE_UPDATE_RUN=str(s.tmp/'update'))
    def check():return cgi(s,'update-control','POST',{'op':'check'})[0]
    def status():return cgi(s,'update-data')[0]['run']
    def result(job):
        deadline=time.monotonic()+15
        while time.monotonic()<deadline:
            r=status()
            if r.get('run_id')==job and r['finished']:
                assert r['rc']==34 and 'engine download failed' in r['output'],r
                return
            time.sleep(.1)
        raise AssertionError('missing final result for '+job)
    try:
        first=check(); assert first.get('started') and first.get('run_id'),first
        r=status();assert r.get('run_id')==first['run_id'] and r['running'] and not r['finished'],r
        dup=check();assert dup.get('error')=='updater_busy',dup
    finally:
        gate.unlink(missing_ok=True)
    result(first['run_id'])
    other=check();assert other.get('run_id') and other['run_id']!=first['run_id'],other
    result(other['run_id'])
    print('CGI update-control -> update-data: running, duplicate blocked, exact failure, two distinct job identities PASS')
