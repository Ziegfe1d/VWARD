#!/usr/bin/env python3
"""Independent signed routing-core contract, exact 2.0.16 bridge, and publisher readback."""
import argparse, base64, copy, gzip, hashlib, json, os, pathlib, re, shutil, subprocess, tempfile
P=pathlib.Path
ap=argparse.ArgumentParser()
ap.add_argument('--repo', type=P, default=P(__file__).resolve().parents[2])
ap.add_argument('--release', type=P, help='Actual prepare-dev-release output (rehearsal key accepted)')
ap.add_argument('--public-key', type=P)
args=ap.parse_args()
repo=args.repo.resolve(); engine=repo/'components/update-engine'
fixture=P(__file__).resolve().parent/'fixtures/40.4/v2.json'
old=json.loads(fixture.read_text())['signed']
floor='2.0.17'; arches=('mipsle','mips','arm64')
assert old['engine']['version']=='2.0.16' and old['version']=='0.2.0-rc.2.fix.40.4'
def run(cmd, **kw):
    return subprocess.run(list(map(str,cmd)),stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True,timeout=90,**kw)
def ok(cmd,**kw):
    q=run(cmd,**kw);assert q.returncode==0,(cmd,q.stdout);return q
def put(path,data):
    path.parent.mkdir(parents=True,exist_ok=True)
    path.write_bytes(data if isinstance(data,bytes) else data.encode())
def sha(b):return hashlib.sha256(b).hexdigest()
def canonical(d):return (json.dumps(d,ensure_ascii=False,sort_keys=True,separators=(',',':'))+'\n').encode()
def verify_manifest(path,key,root):
    m=json.loads(path.read_text())
    put(root/'verify.canon',canonical(m['signed']));put(root/'verify.sig',base64.b64decode(m['signature'],validate=True))
    ok(['openssl','pkeyutl','-verify','-pubin','-inkey',key,'-rawin','-in',root/'verify.canon','-sigfile',root/'verify.sig'])
    return m['signed']
def sign(data,path,root):
    put(root/'canon',canonical(data));ok(['openssl','pkeyutl','-sign','-inkey',root/'key','-rawin','-in',root/'canon','-out',root/'sig'])
    put(path,json.dumps({'signed':data,'signature':base64.b64encode((root/'sig').read_bytes()).decode()}))
def core_rows():
    pin=(repo/'components/runtime/init.d/S91vward-route-engine').read_text()
    ver=re.findall(r'^CORE_PIN_VERSION=([0-9.]+)$',pin,re.M);assert len(ver)==1
    rows=[]
    for arch in arches:
        gz=(repo/f'tools/vward-core/dist/vward-core-linux-{arch}.gz').read_bytes()
        raw=gzip.decompress(gz)
        pinsha=re.findall(r'^\s*'+arch+r'\) echo ([0-9a-f]{64}) ;;$',pin,re.M)
        assert pinsha==[sha(raw)],(arch,pinsha,sha(raw))
        rows.append(dict(arch=arch,version=ver[0],gz_sha256=sha(gz),gz_size=len(gz),raw_sha256=sha(raw),raw_size=len(raw)))
    return rows
rows=core_rows()
with tempfile.TemporaryDirectory(prefix='vward-core-delivery-contract-') as td:
    root=P(td)
    if args.release:
        assert args.public_key
        v1=verify_manifest(args.release/'update-manifest.json',args.public_key,root)
        v2=verify_manifest(args.release/'v2/manifest.json',args.public_key,root)
        for k in ('update_id','version','sequence','channel','min_updater_version'):
            assert v1[k]==v2[k],k
        assert v1['min_updater_version']==floor and v2['engine']['version']==floor
        assert v2['routing_core']==rows
        assert not any(x.get('id')=='vward-core' for x in v2.get('component_candidates',[]))
        assert not any(x['target'].startswith('/opt/share/vward/core/') for x in v2['files'])
        for row in rows:
            blob=(args.release/'v2/files'/row['gz_sha256']).read_bytes()
            assert len(blob)==row['gz_size'] and sha(blob)==row['gz_sha256']
            raw=gzip.decompress(blob)
            assert len(raw)==row['raw_size'] and sha(raw)==row['raw_sha256']
        package=args.release/'candidate'/f"vward-{v1['version']}.tar.gz"
        assert package.stat().st_size==v1['package']['size']<=16777216 and sha(package.read_bytes())==v1['package']['sha256']
        print('PUBLISHER_ROUTING_CORE=PASS signed both manifests, exact three content assets/pins, v1 cap')
        raise SystemExit(0)

    ok(['openssl','genpkey','-algorithm','ED25519','-out',root/'key'])
    ok(['openssl','pkey','-in',root/'key','-pubout','-out',root/'public'])
    old_verified=verify_manifest(fixture,repo/'config/updater/update-public.pem',root)
    assert old_verified==old
    # Compare exact old engine's ten blobs, not a version string patched into current source.
    def make_fixture(label):
        r=root/label; slot=r/'opt/share/vward/updater/slots/A';slot.mkdir(parents=True)
        for f in old['engine']['files']:
            src=repo/'updates/dev/v2/files'/f['sha256']
            b=src.read_bytes();assert len(b)==f['size'] and sha(b)==f['sha256']
            put(slot/f['name'],b);(slot/f['name']).chmod(int(f['mode'],8))
        updater=slot.parents[1];(updater/'current').symlink_to(slot)
        put(r/'opt/share/vward/VERSION',old['version']+'\n')
        put(r/'opt/bin/vward-route.sh','unchanged\n')
        config=r/'opt/etc/vward/update.conf'
        put(config, f'update_enabled=1\nauto_apply=0\nchannel=dev\npublic_key_file={root}/public\ncurrent_version_file={r}/opt/share/vward/VERSION\nmanifest_url=https://example.invalid/updates/dev/update-manifest.json\nminimum_free_kb=1\nbarrier_integration_ready=1\nsafe_window_start=00:00\nsafe_window_end=23:59\n')
        (r/'tmp').mkdir()
        return r,slot,updater,config
    def env(r,updater,config):
        return dict(os.environ,VWARD_ROOT_PREFIX=str(r),VWARD_UPDATE_CONFIG=str(config),VWARD_UPDATER_ROOT=str(updater),VWARD_TEST_MANIFEST=str(root/'offer'),VWARD_TEST_FILES_DIR=str(root/'files'))
    def still(r,updater,slotname):
        assert (updater/'current').resolve()==updater/'slots'/slotname
        assert (r/'opt/share/vward/VERSION').read_text()==old['version']+'\n'
        assert (r/'opt/bin/vward-route.sh').read_text()=='unchanged\n'
    # Actual prospective engine, exact signed inventory. No fake production key.
    d=copy.deepcopy(old)
    d.update(version=(repo/'VERSION').read_text().strip(),sequence=old['sequence']+1,update_id='routing-core-bridge-fixture',min_updater_version=floor,files_base='https://example.invalid/files/',routing_core=rows)
    d['compatibility']['max_vward']=d['version']
    d['engine']['version']=floor
    for f in d['engine']['files']:
        src=repo/'config/components/component-registry.json' if f['name']=='component-registry.json' else engine/f['name']
        b=src.read_bytes();f.update(sha256=sha(b),size=len(b));put(root/'files'/f['sha256'],b)
    # Bind the actual candidate S91 file, even though --check should not download it.
    s91=next(x for x in d['files'] if x['target']=='/opt/etc/init.d/S91vward-route-engine')
    b=(repo/'components/runtime/init.d/S91vward-route-engine').read_bytes();s91.update(sha256=sha(b),size=len(b))
    sign(d,root/'offer',root)
    r,slot,u,c=make_fixture('positive')
    q=run([u/'current/vward-update.sh','--check'],env=env(r,u,c))
    assert q.returncode==0,(q.returncode,q.stdout)
    still(r,u,'B')
    assert (u/'current/engine-release-manifest.json').read_bytes()==(root/'offer').read_bytes()
    assert re.search(r'^VU_ENGINE_VERSION=2\.0\.17$',(u/'current/vward-update-common-base.sh').read_text(),re.M)
    print('EXACT_2.0.16_BRIDGE=PASS signed offer adopts only engine, exact receipt, product unchanged')
    # The old validator intentionally accepts extra signed metadata, but the
    # prospective engine must reject malformed core metadata BEFORE adoption.
    bad=copy.deepcopy(d);bad['routing_core'][0]['arch']='amd64';sign(bad,root/'offer',root)
    rb,sb,ub,cb=make_fixture('malformed-before-adoption')
    q=run([ub/'current/vward-update.sh','--check'],env=env(rb,ub,cb))
    assert q.returncode!=0,(q.returncode,q.stdout);still(rb,ub,'A')
    assert not (ub/'current/engine-release-manifest.json').exists()
    print('MALFORMED_BEFORE_ADOPTION=PASS')
    # The current validator must reject signed malformed rows before any product work.
    def malformed(label,edit):
        bad=copy.deepcopy(d);edit(bad);sign(bad,root/'offer',root)
        q=run([u/'current/vward-update.sh','--self-test',root/'offer'],env=env(r,u,c))
        assert q.returncode!=0,(label,q.stdout)
        still(r,u,'B')
        print(label,'PASS')
    malformed('missing routing_core',lambda x:x.pop('routing_core'))
    malformed('empty rows',lambda x:x.update(routing_core=[]))
    malformed('duplicate architecture',lambda x:x['routing_core'][1].update(arch='mipsle'))
    malformed('wrong architecture',lambda x:x['routing_core'][1].update(arch='amd64'))
    malformed('extra member',lambda x:x['routing_core'][1].update(url='https://evil.invalid/core'))
    malformed('bad gzip hash',lambda x:x['routing_core'][0].update(gz_sha256='0'*63))
    malformed('bad raw hash',lambda x:x['routing_core'][0].update(raw_sha256='g'*64))
    malformed('zero size',lambda x:x['routing_core'][0].update(gz_size=0))
    malformed('too large raw',lambda x:x['routing_core'][0].update(raw_size=10**12))
    malformed('fraction size',lambda x:x['routing_core'][0].update(raw_size=1.5))
    malformed('bad version',lambda x:x['routing_core'][0].update(version='x'))
    malformed('mixed core versions',lambda x:x['routing_core'][0].update(version='1.2.3'))
    # Old signed v2 feeds remain schema-valid under the new engine.
    historical=copy.deepcopy(old);sign(historical,root/'offer',root)
    ok([u/'current/vward-update.sh','--self-test',root/'offer'],env=env(r,u,c));still(r,u,'B')
    # A signed v1 higher floor without exact v2 engine receipt cannot bridge an old engine.
    v1=json.loads((repo/'tests/updater/fixtures/39.31/v1.json').read_text())['signed']
    for k in ('version','sequence','update_id','min_updater_version','compatibility'):v1[k]=d[k]
    sign(v1,root/'offer',root);r2,slot2,u2,c2=make_fixture('v1-only')
    q=run([u2/'current/vward-update.sh','--check'],env=env(r2,u2,c2))
    assert q.returncode!=0,(q.returncode,q.stdout);still(r2,u2,'A')
    print('HISTORIC_AND_V1_HOLD=PASS')
    print('ROUTING_CORE_DELIVERY_CONTRACT=PASS')
