#!/usr/bin/env python3
"""Check the real panel CGI boundary; a registered local report is not network-wide capture."""
import json, os, subprocess, tempfile
from pathlib import Path
root=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as td:
    d=Path(td); receipt=d/'filter-receipt'; receipt.touch()
    exe=d/'report'; exe.write_text('#!/bin/sh\n[ "$1" = filter-report ] || exit 1\ncat "$OBSERVED"\n');exe.chmod(0o700)
    snap=d/'sample'; base=dict(scope='global_listener',enabled=True,generation='b'*64,identity='unverified',total=5,blocked=1,unknown_total=5,unknown_blocked=1)
    def call(v):
        snap.write_text(json.dumps(v))
        env=dict(os.environ,VWARD_FILTER_STATS_DIR=td,VWARD_DNS_BIN=str(exe),OBSERVED=str(snap),
            QUERY_STRING='action=ads-data&view=filter-metrics',HTTP_X_VWARD_REQUEST='console',REQUEST_METHOD='GET',
            VWARD_CONSOLE_AUTH_CONF=str(d/'auth'),VWARD_CONSOLE_CACHE_DIR=str(d/'cache'),VWARD_COMPONENT_STATE=str(d/'components'),
            VWARD_RCI_BASE='http://127.0.0.1:1',JQ='/usr/bin/jq')
        o=subprocess.check_output(['sh',str(root/'web/cgi-bin/api.cgi')],env=env)
        return json.loads(o.split(b'\n\n',1)[1])['filter_metrics']
    assert call(base)==dict(base,coverage="listener_only")
    part=dict(base,identity='direct_binding_partial',total=7,blocked=3,devices=[dict(id=11,total=2,blocked=2)])
    assert call(part)==dict(part,coverage="listener_only")
    assert call(dict(part,devices=[dict(id=11,total=2,blocked=1)])) is None
    assert call(dict(base,generation='')) is None
    assert call(dict(base,unknown_total=4)) is None
    raw=dict(base,device_mac='sensitive',native_active=True,client_verified=True,coverage='all_clients');assert call(raw)==dict(base,coverage='listener_only')
    held=dict(base,enabled=False,generation='hold')
    assert call(held)==dict(held,coverage='listener_only')
    assert call(dict(held,enabled=True)) is None
    assert call(dict(held,identity='direct_binding_partial')) is None
    print('GLOBAL_FILTER_CGI=PASS (nine cases)')
