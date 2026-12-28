#!/usr/bin/env python3
"""Exact signed 39.31 runtime/engine migration gate; local disposable roots only."""
import base64, hashlib, io, json, os, pathlib, shutil, subprocess, tarfile, tempfile, time
REPO=pathlib.Path(__file__).resolve().parents[2]
FIX=REPO/'tests/updater/fixtures/39.31'
BLOBS=REPO/'updates/dev/v2/files'
PUB=REPO/'config/updater/update-public.pem'
OLD='0.2.0-rc.2.fix.39.31'; NEW=(REPO/'VERSION').read_text().strip(); FLOOR='2.0.15'; SEQ=2026121802
ENGINE_VERSION=next(l.split('=',1)[1] for l in (REPO/'components/update-engine/vward-update-common-base.sh').read_text().splitlines() if l.startswith('VU_ENGINE_VERSION='))
NEXT_ENGINE='.'.join(ENGINE_VERSION.split('.')[:-1]+[str(int(ENGINE_VERSION.split('.')[-1])+1)])

def canonical(o): return (json.dumps(o,sort_keys=True,separators=(',',':'),ensure_ascii=False)+'\n').encode()
def run(argv,**kw): return subprocess.run(argv,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,timeout=60,**kw)
def checked(argv,**kw):
    p=run(argv,**kw); assert p.returncode==0,(argv,p.stdout.decode(errors='replace')); return p.stdout

def sha(x): return hashlib.sha256(x).hexdigest()
def verify_old(path,key,tmp):
    frame=json.loads(path.read_text()); data=tmp/'published.canonical'; sig=tmp/'published.sig'
    data.write_bytes(checked(['jq','-cS','.signed',str(path)]));sig.write_bytes(base64.b64decode(frame['signature']))
    checked(['openssl','pkeyutl','-verify','-pubin','-inkey',str(key),'-rawin','-in',str(data),'-sigfile',str(sig)])
    assert frame['signed']['version']==OLD and frame['signed']['sequence']==2026121801
    return frame['signed']

def check_blob(row):
    b=BLOBS/row['sha256']; assert b.stat().st_size==row['size'] and sha(b.read_bytes())==row['sha256']; return b

def make_signed(data,path,key,tmp):
    p=tmp/'new.canonical'; s=tmp/'new.sig';p.write_bytes(canonical(data))
    checked(['openssl','pkeyutl','-sign','-inkey',str(key),'-rawin','-in',str(p),'-out',str(s)])
    path.write_text(json.dumps({'signed':data,'signature':base64.b64encode(s.read_bytes()).decode()}));return path

def select(data,target): return next(x for x in data['files'] if x['target']==target)

def executable(path,text): path.parent.mkdir(parents=True,exist_ok=True);path.write_text(text);path.chmod(0o755)
def write(path,text): path.parent.mkdir(parents=True,exist_ok=True);path.write_text(text)

def generate_root(base,label,old,public):
    r=base/label; r.mkdir(); s=r/'opt/share/vward/updater'; a=s/'slots/A'; a.mkdir(parents=True)
    for row in old['engine']['files']:
        dst=a/row['name'];shutil.copyfile(check_blob(row),dst);dst.chmod(int(row['mode'],8))
    (s/'current').symlink_to(a)
    cfg=r/'opt/etc/vward/update.conf';write(cfg, f'update_enabled=1\nauto_apply=0\nchannel=dev\npublic_key_file={r}/opt/etc/vward/update-public.pem\ncurrent_version_file={r}/opt/share/vward/VERSION\nmanifest_url=https://example.invalid/updates/dev/update-manifest.json\nminimum_free_kb=1\nbarrier_integration_ready=1\nsafe_window_start=00:00\nsafe_window_end=23:59\nupdate_method=files\n')
    shutil.copyfile(public,r/'opt/etc/vward/update-public.pem')
    write(r/'opt/share/vward/VERSION',OLD+'\n')
    write(r/'opt/bin/vward-route.sh','route-old\n'); (r/'opt/bin/vward-route.sh').chmod(0o755)
    write(r/'opt/bin/vward-wan-guard.sh','wan-old\n'); (r/'opt/bin/vward-wan-guard.sh').chmod(0o755)
    write(r/'opt/share/vward/console/www/index.html','html\n')
    # The release's exact old admission and housekeeping scripts are copied separately.
    for row in old['files']:
        if row['target'] in ('/opt/bin/vward-housekeeping.sh','/opt/lib/vward/vward-runtime-admission.sh'):
            dst=r/row['target'].lstrip('/');dst.parent.mkdir(parents=True,exist_ok=True);shutil.copyfile(check_blob(row),dst);dst.chmod(int(row['mode'],8))
    registry=json.loads((a/'component-registry.json').read_text())
    for target in next(x for x in registry['components'] if x['id']=='runtime')['runtime_targets']:
        f=r/target.lstrip('/');f.parent.mkdir(parents=True,exist_ok=True)
        if not f.exists(): f.write_text('runtime placeholder\n');f.chmod(0o644)
    # Explicit sentinel: old updater's call is the failure mechanism, not simulated DNS changes.
    executable(r/'opt/bin/vward-dns-media.sh', '#!/bin/sh\n[ "$1" = auto-suspend ] || exit 99\nprintf "%s\\n" "$1" >> "$VWARD_ROOT_PREFIX/suspend-calls"\necho error=dns_restore_unverified >&2\nexit 1\n')
    st=r/'opt/var/lib/vward/dns-pilot/auto';write(st/'media-owned','known-legacy\n');write(st/'media-enabled','known-legacy\n')
    write(r/'legacy-rows','\n'.join('legacy-row-%02d'%i for i in range(17))+'\n')
    (r/'tmp').mkdir(exist_ok=True);(r/'opt/var/log').mkdir(parents=True,exist_ok=True)
    return r,s,cfg

def fixture_manifest(base,old,key,minver,new_engine,preserving=False,product_version=None):
    fdir=base/'files';fdir.mkdir(exist_ok=True)
    data=b'route-fix40\n'; digest=sha(data); (fdir/digest).write_bytes(data)
    engine=[]
    for row in old['engine']['files']:
        if new_engine:
            source=REPO/('config/components/component-registry.json' if row['name']=='component-registry.json' else 'components/update-engine/'+row['name'])
        else: source=check_blob(row)
        content=source.read_bytes();d=sha(content);(fdir/d).write_bytes(content)
        engine.append(dict(name=row['name'],sha256=d,size=len(content),mode=row['mode']))
    common=dict(update_id='fix40-engine-migration',sequence=SEQ,version=NEW,channel='dev',priority='ROUTINE',published_at='2026-12-23T00:00:00Z',min_updater_version=minver,compatibility=dict(min_vward=OLD,max_vward=NEW),affected_components=['route-tools'],affected_services=[],health_profile='default',requires_reboot=False,rollback_policy='automatic',signature=dict(algorithm='Ed25519',key_id='test-key'))
    # Valid v1 archive, same release as v2; a minimal route tool, not actual router files.
    package_rows=[dict(source='files/vward-route.sh',target='/opt/bin/vward-route.sh',sha256=digest,mode='0755',component='route-tools',restart_policy='none',config_policy='program-only')]
    v2_rows=[dict(target='/opt/bin/vward-route.sh',sha256=digest,size=len(data),mode='0755',component='route-tools')]
    payloads=[('files/vward-route.sh',data)]
    if preserving:
        pd=(REPO/'tools/vward-dns/pilot.sh').read_bytes();ps=sha(pd);(fdir/ps).write_bytes(pd)
        package_rows.append(dict(source='files/vward-dns-media.sh',target='/opt/bin/vward-dns-media.sh',sha256=ps,mode='0755',component='runtime',restart_policy='none',config_policy='program-only'))
        v2_rows.append(dict(target='/opt/bin/vward-dns-media.sh',sha256=ps,size=len(pd),mode='0755',component='runtime'))
        payloads.append(('files/vward-dns-media.sh',pd));common['affected_components'].append('runtime')
    if product_version:
        vd=(product_version+'\n').encode(); vs=sha(vd); (fdir/vs).write_bytes(vd)
        package_rows.append(dict(source='files/VERSION',target='/opt/share/vward/VERSION',sha256=vs,mode='0644',component='platform-core',restart_policy='none',config_policy='program-only'))
        v2_rows.append(dict(target='/opt/share/vward/VERSION',sha256=vs,size=len(vd),mode='0644',component='platform-core'))
        payloads.append(('files/VERSION',vd)); common['affected_components'].append('platform-core')
    pm=canonical(dict(schema=1,files=package_rows))
    tar=base/'candidate.tar.gz'
    with tarfile.open(tar,'w:gz') as t:
        for name,content in payloads+[('package-manifest.json',pm)]:
            info=tarfile.TarInfo(name);info.size=len(content);info.mode=0o755 if name.startswith('files/') and name!='files/VERSION' else 0o644;t.addfile(info,io.BytesIO(content))
    m1=dict(common,schema=1,package=dict(url='https://example.invalid/candidate.tar.gz',sha256=sha(tar.read_bytes()),size=tar.stat().st_size,unpacked_size=sum(len(c) for _,c in payloads)+len(pm)))
    m2=dict(common,schema=2,files_base='https://example.invalid/files/',files=v2_rows,engine=dict(version=ENGINE_VERSION if new_engine else '2.0.14',files=engine))
    return make_signed(m1,base/'v1.json',key,base),make_signed(m2,base/'v2.json',key,base),fdir,tar

def invoke(r,s,cfg,m1,m2,fdir,tar,mode,manifest,engine=None):
    env=dict(os.environ,VWARD_ROOT_PREFIX=str(r),VWARD_UPDATE_CONFIG=str(cfg),VWARD_UPDATER_ROOT=str(s),VWARD_TEST_MANIFEST=str(manifest),VWARD_TEST_FILES_DIR=str(fdir),VWARD_TEST_WHOLE_MANIFEST=str(m1),VWARD_TEST_PACKAGE=str(tar));return run([str((engine or s/'current')/'vward-update.sh'),*mode],env=env)

def untouched(r):
    assert not (r/'suspend-calls').exists();assert (r/'opt/var/lib/vward/dns-pilot/auto/media-owned').read_text()=='known-legacy\n';assert len((r/'legacy-rows').read_text().splitlines())==17;assert (r/'opt/bin/vward-route.sh').read_text()=='route-old\n'

with tempfile.TemporaryDirectory(prefix='vward-fix40-migration-') as td:
    base=pathlib.Path(td)
    oldv1=verify_old(FIX/'v1.json',PUB,base);old=verify_old(FIX/'v2.json',PUB,base)
    oldtar=REPO/'updates/dev/packages'/f'vward-{OLD}.tar.gz';assert oldtar.stat().st_size==oldv1['package']['size'] and sha(oldtar.read_bytes())==oldv1['package']['sha256']
    # Verify exact original runtime script bytes in both signed formats.
    with tarfile.open(oldtar) as t:
        pm=json.load(t.extractfile('./package-manifest.json'))
        for target in ('/opt/bin/vward-housekeeping.sh','/opt/bin/vward-dns-media.sh','/opt/lib/vward/vward-runtime-admission.sh'):
            b=check_blob(select(old,target));row=next(x for x in pm['files'] if x['target']==target);assert sha(t.extractfile('./'+row['source']).read())==sha(b.read_bytes())
    assert old['engine']['version']=='2.0.14'
    key=base/'private.pem';public=base/'public.pem';checked(['openssl','genpkey','-algorithm','ED25519','-out',str(key)]);checked(['openssl','pkey','-in',str(key),'-pubout','-out',str(public)])
    print('published v1/v2 Ed25519 signatures, archive and original runtime blobs PASS')
    raw=base/'low';raw.mkdir();low1,low2,lowf,lowt=fixture_manifest(raw,old,key,'2.0.0',False)
    for low in (low1,low2):
        r,s,cfg=generate_root(base,'unsafe-'+low.name,old,public)
        p=invoke(r,s,cfg,low1,low2,lowf,lowt,['--apply'],low)
        assert p.returncode==33 and (r/'suspend-calls').read_text()=='auto-suspend\n',p.stdout.decode(errors='replace')
        print('exact old engine low floor invokes legacy auto-suspend',low.name,'REPRODUCED')
    hi=base/'high';hi.mkdir();m1,m2,fdir,tar=fixture_manifest(hi,old,key,FLOOR,True)
    for manifest in (m1,m2):
        r,s,cfg=generate_root(base,'safe-'+manifest.name,old,public)
        p=invoke(r,s,cfg,m1,m2,fdir,tar,['--apply'],manifest)
        assert p.returncode==32,p.stdout.decode(errors='replace');untouched(r)
        assert (s/'current').resolve()==s/'slots/A';print('exact old engine signed minimum rejects',manifest.name,'PASS')
    # Execute exact published housekeeping's independent engine_move function,
    # extracted verbatim to avoid unrelated maintenance operations in the cloud.
    # Its fixture fetch path copies signed artifacts, never touches DNS or network.
    r,s,cfg=generate_root(base,'housekeeping-adopt',old,public)
    oldhouse=(r/'opt/bin/vward-housekeeping.sh').read_text(); start=oldhouse.index('engine_move()\n'); end=oldhouse.index('\nengine_move\n',start)
    src=base/'house-source';src.mkdir();(src/'files').symlink_to(fdir)
    def move():
        env=dict(os.environ,VWARD_ROOT_PREFIX=str(r),VWARD_UPDATE_CONFIG=str(cfg),VWARD_UPDATER_ROOT=str(s),VWARD_ENGINE_MOVE_SOURCE=str(src))
        cmd='R="$VWARD_ROOT_PREFIX"; HOUSE_LOG="$R/opt/var/log/vward-housekeeping.log";\n'+oldhouse[start:end]+'\nengine_move\n'
        return run(['sh','-c',cmd],env=env)
    p=move();assert b'ENGINE_MOVED' not in p.stdout and (s/'current').resolve()==s/'slots/A';untouched(r)
    assert not (r/'opt/var/lib/vward/engine-catchup.stamp').exists()
    bad=json.loads(m2.read_text());bad['signature']='AAAA';(src/'manifest.json').write_text(json.dumps(bad))
    p=move();assert b'ENGINE_MOVED' not in p.stdout and (s/'current').resolve()==s/'slots/A';untouched(r)
    stamp=r/'opt/var/lib/vward/engine-catchup.stamp';stamp.unlink(missing_ok=True)
    shutil.copyfile(m2,src/'manifest.json');bad_digest=next(x['sha256'] for x in json.loads(m2.read_text())['signed']['engine']['files'] if x['name']=='vward-update-health.sh')
    missing=fdir/bad_digest;content=missing.read_bytes();missing.unlink()
    p=move();assert b'ENGINE_MOVED' not in p.stdout and (s/'current').resolve()==s/'slots/A';untouched(r);missing.write_bytes(content)
    stamp.unlink(missing_ok=True)
    p=move();assert b'ENGINE_MOVED|v2' in p.stdout and (s/'current').resolve()==s/'slots/B',p.stdout.decode(errors='replace');untouched(r)
    assert (s/'current'/'engine-release-manifest.json').read_bytes()==m2.read_bytes()
    print('exact old housekeeping: missing manifest, bad signature, interrupted asset, retry/adoption PASS')
    # Reconstruct the verified staged adopter. This is the exact original
    # housekeeping engine_move payload before its final --engine-adopt call.
    r,s,cfg=generate_root(base,'adopt',old,public);stage=base/'stage';stage.mkdir()
    for row in json.loads(m2.read_text())['signed']['engine']['files']:
        dst=stage/row['name'];shutil.copyfile(fdir/row['sha256'],dst);dst.chmod(int(row['mode'],8))
    env=dict(os.environ,VWARD_ROOT_PREFIX=str(r),VWARD_UPDATE_CONFIG=str(cfg),VWARD_UPDATER_ROOT=str(s))
    bad=base/'bad-signature.json';f=json.loads(m2.read_text());f['signature']='AAAA';bad.write_text(json.dumps(f))
    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(bad)],env=env)
    assert p.returncode!=0 and (s/'current').resolve()==s/'slots/A';untouched(r)
    # A missing/truncated engine file must not switch slots.
    name='vward-update-health.sh';data=(stage/name).read_bytes();(stage/name).write_bytes(b'bad')
    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=env)
    assert p.returncode!=0 and (s/'current').resolve()==s/'slots/A';untouched(r);(stage/name).write_bytes(data)
    # Run an actual old process and pause its signed manifest copy on a local FIFO.
    # Its loaded 2.0.14 shell owns the same lock as --engine-adopt.
    fifo=base/'manifest-fifo';os.mkfifo(fifo)
    old_env=dict(env,VWARD_TEST_MANIFEST=str(fifo),VWARD_TEST_FILES_DIR=str(fdir))
    with subprocess.Popen([str(s/'current'/'vward-update.sh'),'--apply'],env=old_env,stdout=subprocess.PIPE,stderr=subprocess.STDOUT) as oldproc:
        lock=r/'opt/var/run/vward/updater.lock/owner'
        for i in range(500):
            if lock.exists():break
            if oldproc.poll() is not None:break
            time.sleep(.02)
        assert lock.exists(),oldproc.poll()
        p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=env)
        assert p.returncode==20 and (s/'current').resolve()==s/'slots/A';untouched(r)
        fifo.write_bytes(m2.read_bytes());old_out=oldproc.communicate(timeout=30)[0]
        assert oldproc.returncode==32,old_out.decode(errors='replace');untouched(r)

    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=env)
    assert p.returncode==0,p.stdout.decode(errors='replace');untouched(r);assert (s/'current').resolve()==s/'slots/B'
    assert (s/'current'/'vward-update-common-base.sh').read_text().find('VU_ENGINE_VERSION='+ENGINE_VERSION)>=0
    receipt=s/'current'/'engine-release-manifest.json';assert receipt.read_bytes()==m2.read_bytes()
    print('signed staged adoption, lock conflict, corruption and signature refusal PASS')
    p=invoke(r,s,cfg,m1,m2,fdir,tar,['--engine-revert'],m2)
    assert p.returncode!=0 and (s/'current').resolve()==s/'slots/B';untouched(r);print('unsafe engine revert refused PASS')
    # A previous safe slot at the required floor may still be restored.
    newer_stage=base/'stage-safe-newer';shutil.copytree(stage,newer_stage)
    common=newer_stage/'vward-update-common-base.sh';common.write_text(common.read_text().replace('VU_ENGINE_VERSION='+ENGINE_VERSION,'VU_ENGINE_VERSION='+NEXT_ENGINE))
    mnew=json.loads(m2.read_text())['signed'];mnew['engine']['version']=NEXT_ENGINE;mnew['sequence']=SEQ+1
    row=next(x for x in mnew['engine']['files'] if x['name']==common.name);b=common.read_bytes();row.update(sha256=sha(b),size=len(b))
    safe_next=make_signed(mnew,base/'safe-next.json',key,base)
    p=run([str(newer_stage/'vward-update.sh'),'--engine-adopt',str(newer_stage),str(safe_next)],env=env)
    assert p.returncode==0 and (s/'current').resolve()==s/'slots/A',p.stdout.decode(errors='replace');untouched(r)
    p=invoke(r,s,cfg,m1,m2,fdir,tar,['--engine-revert'],m2)
    assert p.returncode==0 and (s/'current').resolve()==s/'slots/B',p.stdout.decode(errors='replace');untouched(r)
    print(f'safe revert {NEXT_ENGINE} -> {ENGINE_VERSION} with preservation active PASS')
    # Power loss before/after atomic current switch in either A/B orientation.
    # Only the exact `ln -sfn .../current` call is fault-injected inside scratch.
    for first in ('A','B'):
        for where in ('before','after'):
            crashroot,crashslots,crashcfg=generate_root(base,'power-'+first+'-'+where,old,public)
            if first=='B':
                (crashslots/'slots/A').rename(crashslots/'slots/B');(crashslots/'current').unlink();(crashslots/'current').symlink_to(crashslots/'slots/B')
            second='B' if first=='A' else 'A'; faultbin=base/('faultbin-'+first+'-'+where);faultbin.mkdir()
            executable(faultbin/'mv', '#!/bin/sh\ncase "$*" in *"$FAULT_CURRENT")\n if [ "$FAULT_WHERE" = after ]; then /bin/mv "$@" || exit 1; fi\n # kill the adoption shell, not just its switch helper\n kill -KILL "$FAULT_ADOPTER"; exit 99;;\n esac\nexec /bin/mv "$@"\n')
            cr_env=dict(os.environ,VWARD_ROOT_PREFIX=str(crashroot),VWARD_UPDATE_CONFIG=str(crashcfg),VWARD_UPDATER_ROOT=str(crashslots),VWARD_UPDATE_BOOT_ID='fixture-next-boot')
            badenv=dict(cr_env,PATH=str(faultbin)+':'+os.environ['PATH'],FAULT_CURRENT=str(crashslots/'current'),FAULT_WHERE=where)
            p=run(['sh','-c','FAULT_ADOPTER=$$; export FAULT_ADOPTER; exec "$@"','sh',str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=badenv)
            assert p.returncode!=0,p.stdout.decode(errors='replace');untouched(crashroot)
            expected=first if where=='before' else second
            assert (crashslots/'current').resolve()==crashslots/'slots'/expected,(where,p.stdout)
            # After switch the signed receipt was already written; before switch
            # the old engine still must refuse both signed product formats.
            if where=='after': assert (crashslots/'current'/'engine-release-manifest.json').read_bytes()==m2.read_bytes()
            else:
                for mf in (m1,m2):
                    e=dict(cr_env,VWARD_TEST_MANIFEST=str(mf),VWARD_TEST_FILES_DIR=str(fdir),VWARD_TEST_WHOLE_MANIFEST=str(m1),VWARD_TEST_PACKAGE=str(tar));q=run([str(crashslots/'current'/'vward-update.sh'),'--apply'],env=e)
                    assert q.returncode==32,q.stdout.decode(errors='replace');untouched(crashroot)
            # Valid retry with the updater lock reclaimed after the dead process.
            q=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=cr_env)
            assert q.returncode==0,q.stdout.decode(errors='replace');untouched(crashroot)
            assert (crashslots/'current'/'engine-release-manifest.json').read_bytes()==m2.read_bytes()
            print('adoption SIGKILL',first,where,'retry PASS')
    rcv,scv,ccv=generate_root(base,'mv-T-unsupported',old,public)
    fbin=base/'no-mv-T';fbin.mkdir();executable(fbin/'mv','#!/bin/sh\nif [ "$1" = -fT ]; then exit 1; fi\nexec /bin/mv "$@"\n')
    envcv=dict(os.environ,VWARD_ROOT_PREFIX=str(rcv),VWARD_UPDATE_CONFIG=str(ccv),VWARD_UPDATER_ROOT=str(scv),PATH=str(fbin)+':'+os.environ['PATH'])
    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=envcv)
    assert p.returncode!=0 and (scv/'current').resolve()==scv/'slots/A';untouched(rcv);print('unsupported mv -T refuses without fallback PASS')
    # Entware /opt is commonly a symlink to its mounted USB directory.
    # The slot policy compares canonical paths, never rejects a valid mounted slot.
    linked,lslots,lcfg=generate_root(base,'linked-opt',old,public)
    (linked/'opt').rename(linked/'mounted-opt');(linked/'opt').symlink_to(linked/'mounted-opt')
    lenv=dict(os.environ,VWARD_ROOT_PREFIX=str(linked),VWARD_UPDATE_CONFIG=str(lcfg),VWARD_UPDATER_ROOT=str(lslots))
    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=lenv)
    assert p.returncode==0 and (lslots/'current').resolve()==(lslots/'slots/B').resolve(),p.stdout.decode(errors='replace');untouched(linked)
    print('Entware /opt symlink physical slot PASS')
    # Both delivery formats verify the exact active engine before entering barrier.
    # Remove legacy evidence only in the isolated fixture for this engine admission
    # test; preserving live legacy bindings is a separate runtime integration test.
    st=r/'opt/var/lib/vward/dns-pilot/auto';(st/'media-owned').unlink();(st/'media-enabled').unlink()
    # Full fix.40 includes its new runtime targets; the minimal route-only
    # package in this fixture seeds those unrelated dependencies as placeholders.
    reg=json.loads((s/'current'/'component-registry.json').read_text())
    for target in next(x for x in reg['components'] if x['id']=='runtime')['runtime_targets']:
        f=r/target.lstrip('/')
        if not f.exists(): write(f,'runtime fixture\n')
    # Tampered receipt must block direct v1 before program replacement.
    save=receipt.read_bytes();receipt.write_text('{}')
    p=invoke(r,s,cfg,m1,m2,fdir,tar,['--apply'],m1)
    assert p.returncode!=0 and (r/'opt/bin/vward-route.sh').read_text()=='route-old\n';assert not (r/'suspend-calls').exists();receipt.write_bytes(save)
    p=invoke(r,s,cfg,m1,m2,fdir,tar,['--apply'],m1)
    assert p.returncode==0,p.stdout.decode(errors='replace');assert (r/'opt/bin/vward-route.sh').read_text()=='route-fix40\n';print('v1 exact active engine receipt and apply PASS')
    # Repeat exercise for per-file mode after an authentic adoption, with missing
    # engine blob for a tampered installed file: no older engine or whole archive fallback.
    vroot,vslots,vcfg=generate_root(base,'v2-gate',old,public);v_env=dict(os.environ,VWARD_ROOT_PREFIX=str(vroot),VWARD_UPDATE_CONFIG=str(vcfg),VWARD_UPDATER_ROOT=str(vslots))
    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(m2)],env=v_env);assert p.returncode==0,p.stdout.decode(errors='replace')
    vst=vroot/'opt/var/lib/vward/dns-pilot/auto';(vst/'media-owned').unlink();(vst/'media-enabled').unlink()
    for target in next(x for x in reg['components'] if x['id']=='runtime')['runtime_targets']:
        f=vroot/target.lstrip('/')
        if not f.exists():write(f,'runtime fixture\n')
    target=vslots/'current'/'vward-update-health.sh';original=target.read_bytes();target.write_bytes(original+b'\n# corrupted');blob=fdir/sha(original);data=blob.read_bytes();blob.unlink()
    p=invoke(vroot,vslots,vcfg,m1,m2,fdir,tar,['--apply'],m2)
    assert p.returncode!=0 and (vroot/'opt/bin/vward-route.sh').read_text()=='route-old\n' and not (vroot/'suspend-calls').exists(),p.stdout.decode(errors='replace')
    blob.write_bytes(data);target.write_bytes(original)
    p=invoke(vroot,vslots,vcfg,m1,m2,fdir,tar,['--apply'],m2)
    assert p.returncode==0,p.stdout.decode(errors='replace');assert (vroot/'opt/bin/vward-route.sh').read_text()=='route-fix40\n';print('v2 missing engine blob refuses fallback; correct retry PASS')
    # Active legacy owner, exact old public helper and native binary, signed V1
    # archive plus a same-release V2 engine receipt authorizing identical helper.
    bridge=base/'signed-v1-legacy';bridge.mkdir()
    b1,b2,bf,bt=fixture_manifest(bridge,old,key,FLOOR,True,preserving=True)
    br,bs,bc=generate_root(base,'v1-active-legacy',old,public)
    for target in ('/opt/bin/vward-dns-media.sh','/opt/share/vward/dns-media/vward-dns-linux-'+{'x86_64':'amd64','aarch64':'arm64'}[os.uname().machine]):
        row=select(old,target);dst=br/target.lstrip('/');dst.parent.mkdir(parents=True,exist_ok=True);shutil.copyfile(check_blob(row),dst);dst.chmod(int(row['mode'],8))
    bo=br/'opt/var/lib/vward/dns-pilot/auto';scope=b'probe=auto.example.com\nauto.example.com\n'
    owner=b'pilot_address=192.168.1.1\ntunnel=OpkgTun0\nscope_sha256='+sha(scope).encode()+b'\n'+scope
    (bo/'media-owned').write_bytes(owner);(bo/'media-enabled').write_bytes(owner)
    benv=dict(os.environ,VWARD_ROOT_PREFIX=str(br),VWARD_UPDATE_CONFIG=str(bc),VWARD_UPDATER_ROOT=str(bs))
    p=run([str(stage/'vward-update.sh'),'--engine-adopt',str(stage),str(b2)],env=benv)
    assert p.returncode==0,p.stdout.decode(errors='replace')
    for target in next(x for x in reg['components'] if x['id']=='runtime')['runtime_targets']:
        f=br/target.lstrip('/')
        if not f.exists():write(f,'runtime fixture\n')
    p=invoke(br,bs,bc,b1,b2,bf,bt,['--apply'],b1)
    assert p.returncode==0,p.stdout.decode(errors='replace')
    assert (br/'opt/bin/vward-dns-media.sh').read_bytes()==(REPO/'tools/vward-dns/pilot.sh').read_bytes()
    assert (bo/'media-owned').read_bytes()==(bo/'media-enabled').read_bytes()==owner
    assert (br/'opt/var/lib/vward/updater/legacy-dns-baseline/signed-manifest.json').read_bytes()==b2.read_bytes()
    assert not (br/'suspend-calls').exists()
    print('signed v1 + same-release v2 receipt: active legacy monotonic baseline/apply PASS')
    # Future installed fixed engine -> a higher signed floor, via ordinary apply
    # (not explicit --engine-adopt). Exercise both original configured methods.
    # This is deliberately separate from the unchanged, exact shipped 39.31 cases.
    # This route-only historic fixture models the pre-core-delivery floor raise.
    # The candidate is the real prospective engine (NEXT_ENGINE above), but the
    # incumbent advertises the historical 2.0.15 floor for this test only.
    # Signed floor >=2.0.17 requires routing_core, covered independently by
    # check-routing-core-delivery.py and the signed release rehearsal.
    nf='2.0.16'; mnew['min_updater_version']=nf
    (fdir/sha(common.read_bytes())).write_bytes(common.read_bytes())
    nv2=make_signed(mnew,base/'future-v2.json',key,base)
    wnew=json.loads(m1.read_text())['signed'];wnew.update(sequence=mnew['sequence'],min_updater_version=nf)
    nv1=make_signed(wnew,base/'future-v1.json',key,base)
    rotated=make_signed(dict(mnew,published_at='2026-12-24T00:00:00Z'),base/'rotated.json',key,base)
    for method in ('files','full','rotate'):
        ar,ass,ac=generate_root(base,'auto-floor-'+method,old,public)
        for row in json.loads(m2.read_text())['signed']['engine']['files']:
            shutil.copy2(stage/row['name'],ass/'slots/A'/row['name'])
        incumbent=ass/'slots/A/vward-update-common-base.sh'
        incumbent.write_text(incumbent.read_text().replace('VU_ENGINE_VERSION='+ENGINE_VERSION,'VU_ENGINE_VERSION='+FLOOR))
        assert 'VU_ENGINE_VERSION='+FLOOR+'\n' in incumbent.read_text()
        arst=ar/'opt/var/lib/vward/dns-pilot/auto'
        for name in ('media-owned','media-enabled'): (arst/name).unlink()
        for target in next(x for x in reg['components'] if x['id']=='runtime')['runtime_targets']:
            f=ar/target.lstrip('/')
            if not f.exists():write(f,'runtime fixture\n')
        ac.write_text(ac.read_text().replace('update_method=files','update_method='+('full' if method=='full' else 'files')))
        ee=dict(os.environ,VWARD_ROOT_PREFIX=str(ar),VWARD_UPDATER_ROOT=str(ass),VWARD_UPDATE_CONFIG=str(ac),
                VWARD_TEST_MANIFEST=str(nv2),VWARD_TEST_WHOLE_MANIFEST=str(nv1),VWARD_TEST_PACKAGE=str(tar),VWARD_TEST_FILES_DIR=str(fdir))
        if method=='rotate':
            fb=base/'rotating-feed';fb.mkdir()
            executable(fb/'cp','#!/bin/sh\nif [ "$1" = "$VWARD_TEST_MANIFEST" ]; then if [ -e "$R_COUNT" ]; then exec /bin/cp "$R_ROTATED" "$2"; fi; : > "$R_COUNT"; fi\nexec /bin/cp "$@"\n')
            ee.update(PATH=str(fb)+':'+ee['PATH'],R_COUNT=str(ar/'reads'),R_ROTATED=str(rotated))
        result=run([str(ass/'current/vward-update.sh'),'--apply'],env=ee)
        assert (ass/'current').resolve()==ass/'slots/B' and (ass/'current/engine-release-manifest.json').read_bytes()==nv2.read_bytes(),result.stdout.decode(errors='replace')
        if method=='rotate':
            assert result.returncode==31 and (ar/'opt/bin/vward-route.sh').read_text()=='route-old\n' and (ar/'opt/share/vward/VERSION').read_text().strip()==OLD,result.stdout.decode(errors='replace')
            assert not (ar/'opt/var/lib/vward/updater/last-apply.state').exists()
            print('automatic apply: signed feed rotated during handoff, new slot retained but product untouched PASS')
        else:
            assert result.returncode==0 and (ar/'opt/bin/vward-route.sh').read_text()=='route-fix40\n',result.stdout.decode(errors='replace')
            last=(ar/'opt/var/lib/vward/updater/last-apply.state').read_text().splitlines()
            assert 'engine_version='+NEXT_ENGINE in last and ('schema='+('1' if method=='full' else '2')) in last and 'version='+NEW in last,last
            assert 'installed_version='+NEW in (ar/'opt/var/lib/vward/updater/committed.state').read_text().splitlines()
            assert not (ar/'suspend-calls').exists()
            print('automatic signed floor: normal --apply completes under verified new engine, method='+method+' PASS')
    # Exact published 2.0.15: reproduce fix.40 health failure and rollback,
    # then admit a fresh signed 40.1 with old quarantine intact. The published
    # engine bytes are trusted only after production signature and hash checks.
    old40_path=REPO/'tests/updater/fixtures/40/v2.json'
    frame=json.loads(old40_path.read_text());old40=frame['signed']
    proof,signature=base/'40.canonical',base/'40.sig'
    proof.write_bytes(checked(['jq','-cS','.signed',str(old40_path)]));signature.write_bytes(base64.b64decode(frame['signature']))
    checked(['openssl','pkeyutl','-verify','-pubin','-inkey',str(PUB),'-rawin','-in',str(proof),'-sigfile',str(signature)])
    assert old40['version']=='0.2.0-rc.2.fix.40' and old40['sequence']==2026122501 and old40['engine']['version']=='2.0.15'
    old40_blobs=pathlib.Path(os.environ.get('VWARD_TEST_OLD40_BLOBS',str(BLOBS)))
    signed_assets={}
    for row in old40['engine']['files']:
        blob=old40_blobs/row['sha256']; data=blob.read_bytes()
        assert len(data)==row['size'] and sha(data)==row['sha256'],row['name']
        signed_assets[row['name']]=data
        (bf/row['sha256']).write_bytes(data)
    # Fixture archives actually replace VERSION, so rollback and commit are
    # tested at the product-file boundary, not just the committed journal.
    pd=base/'published-40-fixture';pd.mkdir()
    p1,p2,pf,pt=fixture_manifest(pd,old,key,FLOOR,True,preserving=True,product_version=old40['version'])
    nd=base/'published-401-fixture';nd.mkdir()
    n1base,n2base,nfdir,ntar=fixture_manifest(nd,old,key,FLOOR,True,preserving=True,product_version=NEW)
    for row in old40['engine']['files']:
        (pf/row['sha256']).write_bytes(signed_assets[row['name']])
    for method in ('files','full'):
        qr,qs,qc=generate_root(base,'published-215-recovery-'+method,old,public)
        for row in old40['engine']['files']:
            target=qs/'slots/A'/row['name'];target.write_bytes(signed_assets[row['name']]);target.chmod(int(row['mode'],8))
        for target in ('/opt/bin/vward-dns-media.sh','/opt/share/vward/dns-media/vward-dns-linux-'+{'x86_64':'amd64','aarch64':'arm64'}[os.uname().machine]):
            row=select(old,target);dst=qr/target.lstrip('/');dst.parent.mkdir(parents=True,exist_ok=True);shutil.copyfile(check_blob(row),dst);dst.chmod(int(row['mode'],8))
        qo=qr/'opt/var/lib/vward/dns-pilot/auto'
        (qo/'media-owned').write_bytes(owner);(qo/'media-enabled').write_bytes(owner)
        for target in next(x for x in reg['components'] if x['id']=='runtime')['runtime_targets']:
            f=qr/target.lstrip('/')
            if not f.exists():write(f,'runtime fixture\n')
        qc.write_text(qc.read_text().replace('update_method=files','update_method='+method))
        prior2=json.loads(p2.read_text())['signed']; prior1=json.loads(p1.read_text())['signed']
        for manifest in (prior1,prior2):
            manifest.update(version=old40['version'],sequence=old40['sequence'],update_id=old40['update_id'],compatibility={'min_vward':OLD,'max_vward':old40['version']})
        prior2['engine']=old40['engine']
        prev2=make_signed(prior2,base/('previous-'+method+'-v2.json'),key,base)
        prev1=make_signed(prior1,base/('previous-'+method+'-v1.json'),key,base)
        (qs/'slots/A/engine-release-manifest.json').write_bytes(prev2.read_bytes())
        qenv=dict(os.environ,VWARD_ROOT_PREFIX=str(qr),VWARD_UPDATER_ROOT=str(qs),VWARD_UPDATE_CONFIG=str(qc),VWARD_TEST_MANIFEST=str(prev2),VWARD_TEST_WHOLE_MANIFEST=str(prev1),VWARD_TEST_PACKAGE=str(pt),VWARD_TEST_FILES_DIR=str(pf))
        failed=run([str(qs/'current/vward-update.sh'),'--apply'],env=dict(qenv,VWARD_TEST_FORCE_HEALTH_FAIL='1'))
        assert failed.returncode==41,failed.stdout.decode(errors='replace')
        qstate=qr/'opt/var/lib/vward/updater/quarantine.state'
        assert 'sequence=2026122501' in qstate.read_text() and (qr/'opt/share/vward/VERSION').read_text().strip()==OLD
        assert (qo/'media-owned').read_bytes()==(qo/'media-enabled').read_bytes()==owner
        next1=json.loads(n1base.read_text())['signed'];next2=json.loads(n2base.read_text())['signed']
        for manifest in (next1,next2):
            manifest.update(sequence=2026122502,update_id='vward-'+NEW)
        n1=make_signed(next1,base/('recovery-'+method+'-v1.json'),key,base)
        n2=make_signed(next2,base/('recovery-'+method+'-v2.json'),key,base)
        qenv.update(VWARD_TEST_MANIFEST=str(n2),VWARD_TEST_WHOLE_MANIFEST=str(n1),VWARD_TEST_FILES_DIR=str(nfdir),VWARD_TEST_PACKAGE=str(ntar))
        success=run([str(qs/'current/vward-update.sh'),'--apply'],env=qenv)
        assert success.returncode==0,success.stdout.decode(errors='replace')
        assert (qs/'current').resolve()==qs/'slots/B' and (qs/'current/engine-release-manifest.json').read_bytes()==n2.read_bytes()
        assert (qr/'opt/share/vward/VERSION').read_text().strip()==NEW
        assert (qo/'media-owned').read_bytes()==(qo/'media-enabled').read_bytes()==owner
        assert not (qr/'suspend-calls').exists()
        print('exact published 2.0.15: quarantine 40 then recover 40.1 under 2.0.16, method='+method+' PASS')
print('FIX40_ENGINE_MIGRATION=PASS')
