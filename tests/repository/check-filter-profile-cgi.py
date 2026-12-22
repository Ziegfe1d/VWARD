"""Existing CGI, real DNS binary, only local synthetic hotspot/approval; no network."""
import hashlib,json,os,subprocess,tempfile
from pathlib import Path
from urllib.parse import urlencode
root=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as w:
    d=Path(w);a=d/'filter-approvals';a.mkdir(mode=0o700)
    def write(p,s,m):
        p.write_text(s);p.chmod(m)
    owner=d/'filter-owners.json';write(owner,json.dumps({'manual_base':'hagezi-light','devices':[{'mac':'00:11:22:33:44:55','vendor':'realme'}]}),0o600)
    hot=d/'hotspot';write(hot,json.dumps({'host':[{'name':'NOT_FOR_EXPORT','ip':'192.0.2.1','mac':'00:11:22:33:44:55','registered':True,'active':True},{'name':'NOT_FOR_EXPORT','ip':'192.0.2.2','mac':'02:11:22:33:44:66','registered':True,'active':True}]}),0o600)
    curl=d/'curl';write(curl,'#!/bin/sh\ncase "$*" in *"/show/ip/hotspot") cat "$TEST_HOTSPOT";; *) exit 8;; esac\n',0o700)
    gate=d/'gate';write(gate,'vward_admission_enter(){ :; }; vward_admission_leave(){ :; }\n',0o600)
    worker=d/'queue';calls=d/'queue.log';write(worker,'#!/bin/sh\n[ "$1" != enqueue ] || printf "%s\\n" "$*" >>"$TEST_QUEUE"\n',0o700)
    pin={'expected':'none','ram_mib':256,'sources':[{'id':'hagezi-light','sha256':'1'*64,'snapshot_date':'2026-12-22','bytes':52,'revision':'a'*40}]}
    raw=json.dumps(pin,separators=(',',':'));h=hashlib.sha256(raw.encode()).hexdigest();write(a/('approval-'+h+'.json'),raw,0o600);write(a/'PENDING',h+'\n',0o600)
    def cgi(fields=None):
        body='' if fields is None else fields if isinstance(fields,str) else urlencode(fields)
        action='ads-data&view=filter-profiles' if fields is None else 'ads-control'
        env=os.environ|{'QUERY_STRING':'action='+action,'REQUEST_METHOD':'GET' if fields is None else 'POST','CONTENT_TYPE':'application/x-www-form-urlencoded','CONTENT_LENGTH':str(len(body)),'HTTP_X_VWARD_REQUEST':'console','CURL':str(curl),'TEST_HOTSPOT':str(hot),'TEST_QUEUE':str(calls),'VWARD_ADS_JOB_BIN':str(worker),'JQ':'/usr/bin/jq','VWARD_FILTER_PROFILE_ETC':str(d),'VWARD_ADMISSION_LIB':str(gate),'VWARD_CONSOLE_AUTH_CONF':str(d/'auth'),'VWARD_COMPONENT_STATE':str(d/'components'),'VWARD_PROFILE_LIB':str(d/'absent')}
        v=subprocess.run(['sh',str(root/'web/cgi-bin/api.cgi')],input=body,text=True,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=8,check=True,env=env)
        return json.loads(v.stdout.split('\n\n',1)[1])
    v=cgi();assert v['offer'] and v['offer']['approval']==h and v['offer']['sources'][0]['url'].startswith('https://'),v
    p=v['plan'];assert p and p['base']=='hagezi-light' and p['online_devices']==2 and p['unknown_devices']==1 and p['recommendations'][0]['source']=='native.oppo-realme',p
    assert 'NOT_FOR_EXPORT' not in str(v) and '00:11:' not in str(v) and '192.0.2' not in str(v)
    write(hot,'{invalid',0o600);v=cgi();assert v['plan'] is None and v['offer']
    req={'op':'enqueue','job':'filter-sources-update','approval':h,'confirm':'FILTER_SOURCES_PREPARE'}
    assert cgi(req|{'url':'https://example.invalid/'})['error']=='unknown_parameter'
    assert cgi(req|{'approval':'2'*64})['error']=='offer_changed'
    assert cgi(req|{'confirm':'no'})['error']=='confirmation_required'
    assert cgi(urlencode(req)+'&approval='+h)['error']=='unknown_parameter';assert not calls.exists()
    res=cgi(req);assert res['ok'],res;assert calls.read_text().splitlines()==['enqueue filter-sources-update '+h]
    write(a/'PENDING','3'*64+'\n',0o600);assert not cgi(req)['ok'] and cgi()['offer'] is None
    assert len(calls.read_text().splitlines())==1
    print('FILTER_PROFILE_CGI=PASS bounded inventory; private offer; denied stale/extra/duplicate/unconfirmed; exactly one enqueue')
