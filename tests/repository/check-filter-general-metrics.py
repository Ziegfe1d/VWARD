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

# Production paths, no explicit report directory override. The scoped roles
# are separate leaf DNS listeners and must match their current controller PID
# and native endpoint port; the stock/general path is not summed into them.
with tempfile.TemporaryDirectory() as td:
    d=Path(td); exe=d/'report'
    exe.write_text('#!/bin/sh\n[ "$1" = filter-report ] && [ "$2" = -stats-dir ] || exit 1\ncat "$3/sample.json"\n');exe.chmod(0o700)
    env=dict(os.environ,VWARD_ROOT_PREFIX=td,VWARD_DNS_BIN=str(exe),
        QUERY_STRING='action=ads-data&view=filter-metrics',HTTP_X_VWARD_REQUEST='console',REQUEST_METHOD='GET',
        VWARD_CONSOLE_AUTH_CONF=str(d/'auth'),VWARD_CONSOLE_CACHE_DIR=str(d/'cache'),VWARD_COMPONENT_STATE=str(d/'components'),
        VWARD_RCI_BASE='http://127.0.0.1:1',JQ='/usr/bin/jq')
    env.pop('VWARD_FILTER_STATS_DIR',None)
    def call():
        o=subprocess.check_output(['sh',str(root/'web/cgi-bin/api.cgi')],env=env)
        return json.loads(o.split(b'\n\n',1)[1])['filter_metrics']
    def write(role,pid,start,port,total,blocked,enabled=True,hold=False):
        if role=='stock':
            p=d/'tmp/vward-filter-metrics'
        else:
            p=d/f'tmp/vward-dns-{role}/filter-metrics'
        p.mkdir(parents=True,exist_ok=True)
        if role!='stock':(p.parent/'pid').write_text(f'{pid} {start}\n')
        (p/'filter-receipt').write_text(json.dumps(dict(PID=pid,Start=start,Endpoint=f'127.0.0.1:{port}',Token='a'*32)))
        report=dict(scope='global_listener' if role=='stock' else 'scoped_listener', enabled=enabled,identity='unverified',total=total,blocked=blocked,unknown_total=total,unknown_blocked=blocked)
        if role=='stock':report['generation']='hold' if hold else 'b'*64
        (p/'sample.json').write_text(json.dumps(report))
        return p,report
    assert call() is None
    auto,a=write('auto',123,'456',65154,5,2)
    assert call()==dict(a,coverage='listener_only'),call()
    media,m=write('media',124,'457',65153,3,1)
    def aggregate(total,blocked,expected,observed,active,held=0):
        return dict(scope='multiple_listeners',enabled=active>0,identity='unverified',total=total,blocked=blocked,unknown_total=total,unknown_blocked=blocked,coverage='listener_only',sources_expected=expected,sources_observed=observed,active_sources=active,held_sources=held)
    assert call()==aggregate(8,3,2,2,2),call()
    # Same process identity in two receipts must not double count its meter.
    media,m=write('media',123,'456',65153,5,2)
    assert call()==aggregate(5,2,2,1,1),call()
    media,m=write('media',124,'457',65153,3,1)
    (media.parent/'pid').write_text('999 457\n')
    assert call()==aggregate(5,2,2,1,1),call()
    media,m=write('media',124,'457',65153,90,80,False)
    assert call()==aggregate(5,2,2,2,1),call()
    media,m=write('media',124,'457',65153,3,1)
    stock,s=write('stock',125,'458',65155,999,800)
    assert call()==aggregate(8,3,3,2,2),call()  # never combine stock/scoped paths
    (media.parent/'pid').write_text('999 457\n');(auto.parent/'pid').write_text('999 456\n')
    assert call()==aggregate(999,800,3,1,1),call()
    (media/'filter-receipt').unlink();(auto/'filter-receipt').unlink()
    stock,s=write('stock',125,'458',65155,0,0,False,True)
    assert call()==dict(s,coverage='listener_only'),call()
    print('FILTER_SCOPED_ROLES_CGI=PASS')
