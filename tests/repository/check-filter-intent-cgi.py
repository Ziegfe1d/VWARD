"""Existing CGI, real DNS binary, only local synthetic hotspot/approval; no network."""
import hashlib,json,os,subprocess,tempfile,re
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
        env=os.environ|{'QUERY_STRING':'action='+action,'REQUEST_METHOD':'GET' if fields is None else 'POST','CONTENT_TYPE':'application/x-www-form-urlencoded','CONTENT_LENGTH':str(len(body)),'HTTP_X_VWARD_REQUEST':'console','CURL':str(curl),'TEST_HOTSPOT':str(hot),'TEST_QUEUE':str(calls),'VWARD_ADS_STATE':str(d),'VWARD_ADS_JOB_BIN':str(worker),'JQ':'/usr/bin/jq','VWARD_FILTER_PROFILE_ETC':str(d),'VWARD_ADMISSION_LIB':str(gate),'VWARD_CONSOLE_AUTH_CONF':str(d/'auth'),'VWARD_COMPONENT_STATE':str(d/'components'),'VWARD_PROFILE_LIB':str(d/'absent')}
        v=subprocess.run(['sh',str(root/'web/cgi-bin/api.cgi')],input=body,text=True,stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=8,check=True,env=env)
        return json.loads(v.stdout.split('\n\n',1)[1])

    store=d/'filter-generations';store.mkdir(mode=0o700)
    def prepare(body,old):
        write(d/'src',body,0o600);manifest={'expected':old,'ram_mib':256,'sources':[{'id':'peter-lowe','file':'src','sha256':hashlib.sha256(body.encode()).hexdigest(),'snapshot_date':'2026-12-22','bytes':len(body)}]}
        write(d/'req',json.dumps(manifest),0o600);out=subprocess.check_output([os.environ['VWARD_DNS_BIN'],'filter-generation-prepare','-request',d/'req','-store',store],text=True)
        return re.search(r'generation=([a-f0-9]{64})',out).group(1)
    g=prepare('blocked.test\n','none')
    a=cgi();assert 'intent'in a and a['intent']['revision']=='none' and a['intent']['prepared_generation']==g,a
    assert not (store/'SCOPED-INTENT').exists()
    req={'op':'filter-intent','mode':'on','confirm':'FILTER_INTENT_ON','generation':g,'revision':'none'}
    for denied in [req|{'confirm':'FILTER_SOURCES_PREPARE'},req|{'url':'x'},req|{'revision':'a'*64},req|{'generation':'b'*64},urlencode(req)+'&mode=on']:
        ans=cgi(denied);assert not ans['ok'],(denied,ans);assert not (store/'SCOPED-INTENT').exists()
    cs=d/'components';cs.mkdir(mode=0o700)
    marker=cs/'ads-privacy-guard.disabled'
    # Existing owner disable and malformed/symlink markers fail closed.
    write(marker,'disabled from VWARD Panel 2026-12-23T12:15:00+0300\n',0o600)
    assert cgi()['native_filter_enabled'] is False
    assert cgi(req)['error']=='component_disabled'
    marker.unlink();marker.symlink_to(d/'missing')
    assert cgi(req)['error']=='component_disabled';marker.unlink()
    write(marker,'disabled by install.sh 2026-12-20T12:15:00+0300: AdGuard Home not found\nextra\n',0o600)
    assert cgi(req)['error']=='component_disabled'
    for legacy in ('AdGuard Home not found','legacy AdGuard Home not found'):
        write(marker,'disabled by install.sh 2026-12-20T12:15:00+0300: '+legacy+'\n',0o600)
        assert cgi()['native_filter_enabled'] is True
        assert cgi({'op':'pause'})['error']=='component_disabled'
    s=cgi(req);assert s['ok'],s;v=cgi()['intent'];assert v['mode']=='on' and v['requested_generation']==g and v['effective_state']=='not_admitted' and not v['write_authorized']
    assert not cgi(req)['ok']
    g2=prepare('other.test\n',g);v=cgi()['intent'];assert v['requested_generation']==g and v['prepared_generation']==g2
    assert not cgi(req|{'revision':v['revision']})['ok']
    v2=cgi(req|{'revision':v['revision'],'generation':g2});assert v2['ok'],v2
    v=cgi()['intent'];(store/('gen-'+g2)).write_bytes(b'torn')
    off=req|{'revision':v['revision'],'generation':'none','mode':'off','confirm':'FILTER_INTENT_OFF'}
    # Old installer bootstrap remains permissive; new installer bootstrap too.
    write(marker,'disabled by install.sh 2026-12-20T12:15:00+0300: AdGuard Home not found\n',0o600)
    assert cgi(off)['ok']; assert cgi()['intent']['mode']=='off' and not calls.exists()
    print('FILTER_INTENT_CGI=PASS none/off by default; wrong/stale/extra/duplicate rejected; explicitly requested only, no DNS changes; replacement, torn image, disable; no queue/adapter called.')
