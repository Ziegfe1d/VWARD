#!/usr/bin/env python3
"""Real --install entry, clean disposable roots, production URLs through isolated curl.
No VWARD_TEST_MANIFEST/PACKAGE/FILES bypass and no network or router calls.
"""
import base64, hashlib, io, json, os, pathlib, shutil, subprocess, tarfile, tempfile
ROOT=pathlib.Path(__file__).resolve().parents[2]
BASE='https://raw.githubusercontent.com/Ziegfe1d/VWARD/dev/updates/dev/'
VERSION=(ROOT/'VERSION').read_text().strip()
FLOOR='2.0.15'
ENGINE=ROOT/'components/update-engine'
ENGINE_VERSION=next(l.split('=',1)[1] for l in (ENGINE/'vward-update-common-base.sh').read_text().splitlines() if l.startswith('VU_ENGINE_VERSION='))
NAMES=['vward-update-bootstrap.sh','vward-update-common-base.sh','vward-update-common.sh','vward-update-delta.sh','vward-update-hardening.sh','vward-update-health.sh','vward-update-rollback.sh','vward-update-watch.sh','vward-update.sh','component-registry.json']
def canon(x):return (json.dumps(x,sort_keys=True,separators=(',',':'))+'\n').encode()
def sha(b):return hashlib.sha256(b).hexdigest()
def write(p,b,mode=0o644):
    p.parent.mkdir(parents=True,exist_ok=True)
    p.write_bytes(b if isinstance(b,bytes) else b.encode());p.chmod(mode)
def cmd(*a,**kw):
    return subprocess.run(a,check=True,stdout=subprocess.PIPE,stderr=subprocess.PIPE,**kw).stdout
def sign(data,key,work):
    p=work/'canonical';s=work/'signature';p.write_bytes(canon(data))
    cmd('openssl','pkeyutl','-sign','-inkey',str(key),'-rawin','-in',str(p),'-out',str(s))
    return canon(dict(signed=data,signature=base64.b64encode(s.read_bytes()).decode()))
def engine_source(n):return ROOT/'config/components/component-registry.json' if n.endswith('.json') else ENGINE/n
def engine_mode(n):return 0o644 if n.endswith('.json') else 0o755
def fixture(base):
    key=base/'private.pem';pub=base/'public.pem'
    cmd('openssl','genpkey','-algorithm','ED25519','-out',str(key));cmd('openssl','pkey','-in',str(key),'-pubout','-out',str(pub))
    feed=base/'feed';(feed/'v2/files').mkdir(parents=True)
    rows=[];items=[];eng=[]
    registry=json.loads((ROOT/'config/components/component-registry.json').read_text())
    runtime=set(next(c for c in registry['components'] if c['id']=='runtime')['runtime_targets'])
    other={'/opt/bin/vward-route.sh','/opt/bin/vward-wan-guard.sh','/opt/share/vward/console/www/index.html','/opt/share/vward/VERSION','/opt/share/vward/package-map.tsv'}
    for l in (ROOT/'config/components/package-map.tsv').read_text().splitlines():
        if not l or l.startswith('#'):continue
        comp,src,target,mode=l.split('\t')
        if target not in runtime|other:continue
        data=(VERSION+'\n').encode() if target.endswith('/VERSION') else (b'#!/bin/sh\nexit 0\n' if target.endswith('.sh') or '/init.d/' in target else b'cold fixture\n')
        digest=sha(data);write(feed/'v2/files'/digest,data)
        source='files/'+str(len(rows))
        rows.append(dict(source=source,target=target,sha256=digest,mode=mode,component=comp,restart_policy='none',config_policy='program-only'))
        items.append((source,data,mode))
    assert runtime<=set(r['target'] for r in rows)
    for n in NAMES:
        b=engine_source(n).read_bytes();d=sha(b);write(feed/'v2/files'/d,b)
        eng.append(dict(name=n,mode=f'{engine_mode(n):04o}',size=len(b),sha256=d))
    pm=canon(dict(schema=1,files=rows))
    package=feed/'packages/candidate.tar.gz';package.parent.mkdir()
    with tarfile.open(package,'w:gz') as t:
        for name,data,mode in items+[('package-manifest.json',pm,'0644')]:
            info=tarfile.TarInfo(name);info.mode=int(mode,8);info.size=len(data);t.addfile(info,io.BytesIO(data))
    common=dict(update_id='cold-fix40-fixture',sequence=2026123001,version=VERSION,channel='dev',priority='ROUTINE',published_at='2026-12-23T00:00:00Z',min_updater_version=FLOOR,compatibility=dict(min_vward='0.2.0-rc.2.fix.39.31',max_vward=VERSION),affected_components=sorted(set(r['component'] for r in rows)),affected_services=[],health_profile='default',requires_reboot=False,rollback_policy='automatic',signature=dict(algorithm='Ed25519',key_id='test-key'))
    v1=dict(common,schema=1,package=dict(url=BASE+'packages/candidate.tar.gz',sha256=sha(package.read_bytes()),size=package.stat().st_size,unpacked_size=len(pm)+sum(len(d) for _,d,_ in items)))
    v2rows=[dict(target=r['target'],sha256=r['sha256'],mode=r['mode'],component=r['component'],size=len(d)) for r,(_,d,_) in zip(rows,items)]
    v2=dict(common,schema=2,files_base=BASE+'v2/files/',files=v2rows,engine=dict(version=ENGINE_VERSION,files=eng))
    write(feed/'update-manifest.json',sign(v1,key,base));write(feed/'v2/manifest.json',sign(v2,key,base))
    return pub,feed
FAKE_CURL=r'''#!/usr/bin/env python3
import os,sys,pathlib,re,shutil
base="https://raw.githubusercontent.com/Ziegfe1d/VWARD/dev/updates/dev/"
feed=pathlib.Path(os.environ["COLD_FEED"]);log=pathlib.Path(os.environ["COLD_LOG"])
args=sys.argv[1:]; out=None; code=False; fail=False; url=None; config=None
takes={"--connect-timeout","--max-time","--retry","--max-filesize","--proto","--interface","--config","--output","--write-out"}
i=0
while i<len(args):
 a=args[i];i+=1
 if a in takes:
  v=args[i];i+=1
  if a=="--output":out=v
  elif a=="--write-out":code=True
  elif a=="--config":config=v
 elif a=="--fail":fail=True
 elif not a.startswith("-"):url=a
def fetch(u,o):
 if not u.startswith(base):raise SystemExit(90)
 rel=u[len(base):]
 with log.open("a") as f:f.write(rel+"\n")
 if os.environ.get("COLD_NO_V2")=="1" and rel=="v2/manifest.json":return 404
 if os.environ.get("COLD_NO_WHOLE")=="1" and rel=="packages/candidate.tar.gz":return 404
 p=feed/rel
 if not p.is_file():return 404
 data=p.read_bytes()
 if os.environ.get("COLD_BAD_V2")=="1" and rel=="v2/manifest.json":data=data.replace(b'"signature":"',b'"signature":"AAAA',1)
 if o:pathlib.Path(o).write_bytes(data)
 else:sys.stdout.buffer.write(data)
 return 200
if config:
 lines=pathlib.Path(config).read_text().splitlines()
 if len(lines)%2:raise SystemExit(91)
 for x,y in zip(lines[::2],lines[1::2]):
  u=re.fullmatch(r'url = "(.*)"',x);o=re.fullmatch(r'output = "(.*)"',y)
  if not u or not o or fetch(u[1],o[1])!=200:raise SystemExit(22)
 raise SystemExit(0)
if url is None:raise SystemExit(92)
c=fetch(url,out)
if code:print(c,end="")
raise SystemExit(22 if fail and c!=200 else 0)
'''
def run_case(base,pub,feed,label,flags,expected,receipt=False,mismatch=False):
    r=base/label.replace(' ','-').replace('>','to');slot=r/'opt/share/vward/updater/slots/A';slot.mkdir(parents=True)
    for n in NAMES:write(slot/n,engine_source(n).read_bytes(),engine_mode(n))
    if mismatch:write(slot/'vward-update-watch.sh',(slot/'vward-update-watch.sh').read_bytes()+b'\n# unsigned staging difference\n',0o755)
    current=slot.parents[1]/'current';current.symlink_to(slot)
    cfg=r/'opt/etc/vward/update.conf'
    raw=(ROOT/'config/updater/update.conf.production').read_text().replace('public_key_file=/opt/','public_key_file='+str(r)+'/opt/').replace('current_version_file=/opt/','current_version_file='+str(r)+'/opt/')
    write(cfg,raw,0o600);write(r/'opt/etc/vward/update-public.pem',pub.read_bytes())
    for d in ('tmp','opt/var/cache/vward/updater','opt/var/run/vward','opt/var/lib/vward/updater/pending','opt/var/log/vward'):(r/d).mkdir(parents=True,exist_ok=True)
    if receipt:write(slot/'engine-release-manifest.json',(feed/'v2/manifest.json').read_bytes(),0o600)
    fake=r/'bin/curl';write(fake,FAKE_CURL,0o755)
    log=r/'requests';env={k:v for k,v in os.environ.items() if not k.startswith('VWARD_') and not k.startswith('COLD_')}
    env|={'PATH':str(fake.parent)+':'+os.environ['PATH'],'VWARD_ROOT_PREFIX':str(r),'VWARD_UPDATE_CONFIG':str(cfg),'VWARD_PROFILE_LIB':str(r/'no-profile'),'COLD_FEED':str(feed),'COLD_LOG':str(log)}|flags
    # This is exactly the entry used by stock install_engine(), not --apply
    # or the updater's fixture manifest/asset shortcut.
    p=subprocess.run([str(current/'vward-update.sh'),'--install'],env=env,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,timeout=80)
    assert p.returncode==expected,(label,p.returncode,p.stdout)
    req=log.read_text().splitlines();assert req[0]=='v2/manifest.json',(label,req)
    v=r/'opt/share/vward/VERSION'
    if not expected:
        assert v.read_text().strip()==VERSION and (r/'opt/var/lib/vward/updater/committed.state').is_file(),p.stdout
        assert (current/'engine-release-manifest.json').read_bytes()==(feed/'v2/manifest.json').read_bytes()
        if mismatch:assert current.resolve().name=='B' and any(x.startswith('v2/files/') for x in req),req
        again=subprocess.run([str(current/'vward-update.sh'),'--install'],env=env,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,timeout=15)
        assert again.returncode!=0 and 'already installed' in again.stdout,again.stdout
    else:
        assert not v.exists() and not (r/'opt/bin/vward-route.sh').exists() and not (r/'opt/var/lib/vward/updater/committed.state').exists(),p.stdout
    print(label,'PASS')
with tempfile.TemporaryDirectory(prefix='vward-cold-') as td:
    base=pathlib.Path(td);pub,feed=fixture(base)
    run_case(base,pub,feed,'exact slot V2 -> full V1',{},0)
    run_case(base,pub,feed,'same-version changed slot signed adoption',{},0,mismatch=True)
    run_case(base,pub,feed,'V2 per-file fallback when full unavailable',{'COLD_NO_WHOLE':'1'},0)
    run_case(base,pub,feed,'V1 floor without signed engine receipt holds',{'COLD_NO_V2':'1'},33)
    run_case(base,pub,feed,'V1 floor with exact prior signed receipt',{'COLD_NO_V2':'1'},0,receipt=True)
    run_case(base,pub,feed,'bad V2 signature no V1 bypass',{'COLD_BAD_V2':'1'},31)
print('FIX40_COLD_INSTALL=PASS')
