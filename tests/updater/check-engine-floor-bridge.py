#!/usr/bin/env python3
"""The next signed release requires a newer engine. Drive the actual --check/housekeeping entry points."""
import base64, copy, hashlib, json, os, pathlib, shutil, subprocess, tempfile
P=pathlib.Path
repo=P(__file__).resolve().parents[2]
engine=repo/'components/update-engine'
future='2.0.99'
old='0.2.0-rc.2.fix.39.31'
new='0.2.0-rc.2.fix.40'
seq=2026122501
def run(argv,**kw):
    return subprocess.run(argv,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,timeout=90,**kw)
def ok(argv):
    q=run(argv);assert q.returncode==0,(argv,q.stdout)
def put(p,b):
    p.parent.mkdir(parents=True,exist_ok=True)
    p.write_bytes(b) if isinstance(b,bytes) else p.write_text(b)
def exe(p,b):put(p,b);p.chmod(0o755)
def signed(d,p):
    canon=root/'canon'; sig=root/'sig'
    put(canon,json.dumps(d,ensure_ascii=False,sort_keys=True,separators=(',',':'))+'\n')
    ok(['openssl','pkeyutl','-sign','-inkey',str(root/'key'),'-rawin','-in',str(canon),'-out',str(sig)])
    put(p,json.dumps({'signed':d,'signature':base64.b64encode(sig.read_bytes()).decode()}))
def stage(slot,name):
    f=repo/'config/components/component-registry.json' if name=='component-registry.json' else engine/name
    shutil.copy(f,slot/name)
def setting(r):
    return r/'opt/etc/vward/update.conf'
def fixture(label):
    r=root/label; s=r/'opt/share/vward/updater';slot=s/'slots/A';slot.mkdir(parents=True);(s/'current').symlink_to(slot)
    for row in data['engine']['files']:stage(slot,row['name'])
    put(r/'opt/share/vward/VERSION',old+'\n');put(r/'opt/bin/vward-route.sh','unchanged\n')
    put(setting(r),f'update_enabled=1\nauto_apply=0\nchannel=dev\npublic_key_file={root}/public\ncurrent_version_file={r}/opt/share/vward/VERSION\nmanifest_url=https://example.invalid/updates/dev/update-manifest.json\nminimum_free_kb=1\nbarrier_integration_ready=1\nsafe_window_start=00:00\nsafe_window_end=23:59\n')
    (r/'tmp').mkdir()
    return r,s
def env(r,s):
    return dict(os.environ,VWARD_ROOT_PREFIX=str(r),VWARD_UPDATE_CONFIG=str(setting(r)),VWARD_UPDATER_ROOT=str(s),VWARD_TEST_MANIFEST=str(root/'v2'),VWARD_TEST_FILES_DIR=str(root/'files'))
def invoke(r,s,*args,**more):
    e=env(r,s);e.update(more)
    cmd=str(s/'current/vward-update.sh')
    shell=os.environ.get('TEST_ASH')
    return run(([shell,'ash',cmd] if shell else [cmd])+list(args),env=e)
def still(r,s,b='A'):
    assert (s/'current').resolve()==s/('slots/'+b)
    assert (r/'opt/share/vward/VERSION').read_text()==old+'\n' and (r/'opt/bin/vward-route.sh').read_text()=='unchanged\n'
def case(label,edit=None,pre=None,arg='--check',rc=32):
    d=copy.deepcopy(data);r,s=fixture(label)
    if edit:edit(d)
    signed(d,root/'v2')
    if pre:pre(r,s)
    p=invoke(r,s,arg);assert p.returncode==rc,(label,rc,p.returncode,p.stdout)
    still(r,s)
    assert not (r/'opt/var/lib/vward/updater/pending/manifest.json').exists()
    print(label,'PASS')
def state(r,n,t):put(r/('opt/var/lib/vward/updater/'+n+'.state'),t)
with tempfile.TemporaryDirectory(prefix='vward-floor-bridge-') as td:
    root=P(td);files=root/'files';files.mkdir()
    ok(['openssl','genpkey','-algorithm','ED25519','-out',str(root/'key')]);ok(['openssl','pkey','-in',str(root/'key'),'-pubout','-out',str(root/'public')])
    data=json.loads((repo/'tests/updater/fixtures/39.31/v2.json').read_text())['signed']
    data.update(version=new,sequence=seq,update_id='future-engine-bridge',min_updater_version=future,files_base='https://example.invalid/files/',compatibility={'min_vward':old,'max_vward':new})
    data['files']=data['files'][:1]
    data['routing_core']=[dict(arch=a, version='0.1.2', gz_sha256='1'*64, gz_size=1, raw_sha256='2'*64, raw_size=1) for a in ('arm64','mips','mipsle')]
    data['engine']['version']=future
    for row in data['engine']['files']:
        name=row['name'];stage(root,name);raw=(root/name).read_bytes()
        if name=='vward-update-common-base.sh':
            import re
            raw=re.sub(br'(?m)^VU_ENGINE_VERSION=[0-9.]+$',b'VU_ENGINE_VERSION='+future.encode(),raw)
        row.update(sha256=hashlib.sha256(raw).hexdigest(),size=len(raw));put(files/row['sha256'],raw)
    signed(data,root/'v2');r,s=fixture('positive')
    p=invoke(r,s,'--check')
    assert p.returncode==0 and (s/'current').resolve()==s/'slots/B',('signed higher minimum must auto-adopt on --check',p.returncode,p.stdout)
    assert (s/'current/engine-release-manifest.json').read_bytes()==(root/'v2').read_bytes()
    still(r,s,'B')
    p=invoke(r,s,'--check');assert p.returncode==0,p.stdout;still(r,s,'B');print('signed higher floor: auto-adopt, verified receipt, readback, repeat --check, no product changes PASS')
    case('dry-run',arg='--dry-run')
    case('wrong-channel',lambda d:d.update(channel='beta'))
    case('under-floor-engine',lambda d:d['engine'].update(version='2.0.1'))
    case('incompatible-product',lambda d:d['compatibility'].update(max_vward='0.1.9-beta'))
    case('older-sequence',pre=lambda r,s:state(r,'trust',f'highest_seen_sequence={seq+1}\n'))
    case('equal-sequence-foreign-id',pre=lambda r,s:state(r,'trust',f'highest_seen_sequence={seq}\nhighest_seen_update_id=other\n'))
    case('quarantined',pre=lambda r,s:state(r,'quarantine',f'sequence={seq}\nupdate_id=future-engine-bridge\n'),rc=11)
    case('bad-signature',pre=lambda r,s:put(root/'v2',(root/'v2').read_text().replace('future-engine-bridge','changed-id')),rc=31)
    row=next(i for i in data['engine']['files'] if i['name']=='vward-update-common-base.sh')
    original=(files/row['sha256']).read_bytes()
    case('wrong-content',pre=lambda r,s:put(files/row['sha256'],b'bad'),rc=31)
    put(files/row['sha256'],original)
    case('missing-asset',pre=lambda r,s:(files/row['sha256']).unlink(),rc=34)
    put(files/row['sha256'],original)
    case('live-lock',pre=lambda r,s:put(r/'opt/var/run/vward/updater.lock/owner','1:1:vward-update\n'),rc=20)
    case('recovery-in-progress',pre=lambda r,s:state(r,'journal','phase=RECOVERY_REQUIRED\n'),rc=33)
    # Schema 1 cannot establish the slot's identity. No blind product continuation.
    v1=json.loads((repo/'tests/updater/fixtures/39.31/v1.json').read_text())['signed']
    for k in ('version','sequence','update_id','min_updater_version','compatibility'):v1[k]=data[k]
    r,s=fixture('v1');signed(v1,root/'v2');p=invoke(r,s,'--check');assert p.returncode==32,p.stdout;still(r,s);print('v1 without signed engine identity: held PASS')
    # Production housekeeping, real device-profile guard + fallback; only the transport
    # implementation's remote peer is represented by a local file fixture.
    import time
    r,s=fixture('tls-fallback'); signed(data,root/'manifest.json')
    conf=env(r,s);conf.pop('VWARD_TEST_MANIFEST');conf.pop('VWARD_TEST_FILES_DIR')
    flag=r/'tmp/curl.broken';put(flag,'guard');stamp=r/'opt/var/lib/vward/engine-catchup.stamp'
    put(stamp,'');os.utime(stamp,(time.time()-7200,)*2)
    stub=root/'uc';exe(stub,'#!/bin/sh\nout=; while [ "$#" -gt 0 ]; do case "$1" in -O) out=$2; shift;; https://*) url=$1;; --no-check-certificate) exit 98;; esac; shift; done\nprintf "%s\\n" "$url" >> "$FAKE_ROOT/calls"; case "$url" in */v2/manifest.json) cp "$FAKE_ROOT/manifest.json" "$out";; */files/*) cp "$FAKE_ROOT/files/${url##*/}" "$out";; *) exit 4;; esac\n')
    curl=root/'guarded-curl';exe(curl,'#!/bin/sh\necho BAD >> "$FAKE_ROOT/curl-calls"; exit 1\n')
    conf.update(VWARD_CURL_BIN=str(curl),VWARD_UCLIENT_BIN=str(stub),VWARD_PROFILE_LIB=str(repo/'components/runtime/lib/vward-device-profile.sh'),VWARD_TLS_BROKEN_FLAG=str(flag),FAKE_ROOT=str(root))
    hh=(repo/'components/runtime/scripts/vward-housekeeping.sh').read_text();start=hh.index('engine_move()\n');end=hh.index('\nengine_move\n',start)
    script='R="$VWARD_ROOT_PREFIX"; HOUSE_LOG="$R/tmp/house.log";\n'+hh[start:end]+'\nengine_move\n'
    shell=os.environ.get('TEST_ASH');q=run(([shell,'ash'] if shell else ['sh'])+['-c',script],env=conf)
    assert 'ENGINE_MOVED' in q.stdout,(q.stdout,(r/'tmp/house.log').read_text() if (r/'tmp/house.log').exists() else 'no log')
    still(r,s,'B');assert flag.read_text()=='guard' and not (root/'curl-calls').exists()
    assert len((root/'calls').read_text().splitlines())==1+len(data['engine']['files'])
    print('hourly housekeeping, 2h-old stamp, recent TLS guard: real profile fallback for manifest and 10 assets; no curl/no product change PASS')
