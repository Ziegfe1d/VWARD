#!/usr/bin/env python3
"""Exercise the actual read-only update-data dispatch in an isolated file fixture.
No access to /opt, NDM, external feed, or a real updater. The repository manifests
are real inputs; pending.state models what the updater saved after admission.
"""
import json, tempfile, subprocess, os, hashlib, pathlib, copy, shutil, time
root = pathlib.Path(os.environ.get('VWARD_TEST_ROOT', pathlib.Path(__file__).resolve().parents[2]))
api=(root/'web/cgi-bin/api.cgi').read_text()
body=api.split('if [ "$ACTION" = "update-data" ]; then',1)[1].split('# ---------- One Keenetic domain list:',1)[0].rsplit('fi',1)[0]
jq=shutil.which('jq'); assert jq
with tempfile.TemporaryDirectory() as t:
    t=pathlib.Path(t)
    state=t/'opt/var/lib/vward/updater'; pending=state/'pending'; pending.mkdir(parents=True)
    (state/'journal.state').write_text('phase=AVAILABLE\n')
    conf=t/'opt/etc/vward/update.conf';conf.parent.mkdir(parents=True)
    urls=('https://fixture.invalid/dev','https://fixture.invalid/v2')
    conf.write_text(f'update_enabled=1\nmanifest_url={urls[0]}\nmanifest_v2_url={urls[1]}\n')
    script=t/'probe.sh'
    # Rewrite just path literals to isolate all file reads in this fixture.
    script.write_text('header_json(){ :; }; run_json(){ echo "{\\"running\\":false}"; }; kv_file(){ :; };\n'+body.replace('/opt/',str(t)+'/opt/'))
    env=os.environ|{'JQ':jq,'REQUEST_METHOD':'GET','VWARD_UPDATE_CONFIG':str(conf),'CONFIG_ETC':str(conf.parent),'UPDATE_RUN_DIR':str(t/'no-run'),'VWARD_ROOT_PREFIX':str(t),'NDM_CACHE_DIR':str(t/'cache')}
    shell=['sh']
    if os.environ.get('VWARD_TEST_BUSYBOX'):
        bb=pathlib.Path(os.environ['VWARD_TEST_BUSYBOX']).resolve()
        applets=t/'applets';applets.mkdir()
        for n in ('awk','sed','cat','cut','wc','tr','sha256sum','tail','head','grep','date'):
            (applets/n).symlink_to(bb)
        env['PATH']=str(applets)+os.pathsep+env['PATH'];shell=[str(bb),'ash']
    def bind(doc, *, hash_override=None, feed=urls, mismatch=False):
        mf=pending/'manifest.json'
        mf.write_text(json.dumps(doc))
        canonical = subprocess.check_output([jq,'-cS','.signed',str(mf)])
        digest=hashlib.sha256(canonical).hexdigest()
        s=doc['signed']; (pending/'pending.state').write_text(f'update_id={s["update_id"]}\nsequence={s["sequence"]}\nversion={s["version"] if not mismatch else "0.0.1"}\npriority={s["priority"]}\nmanifest_hash={hash_override or digest}\nfeed={feed[0]}\x01{feed[1]}\n')
        return digest
    def fetch():
        r=subprocess.run(shell+[str(script)],text=True,capture_output=True,env=env,timeout=4)
        assert r.returncode==0,(r.stdout,r.stderr)
        return json.loads(r.stdout)
    v1=json.loads((root/'updates/dev/update-manifest.json').read_text())
    v2=json.loads((root/'updates/dev/v2/manifest.json').read_text())
    if os.environ.get('VWARD_PREVIEW_BENCH'):
        for label, doc in [('pending-v2',v2),('no-pending',None)]:
            if doc: bind(doc)
            else:
                (pending/'manifest.json').unlink(); (pending/'pending.state').unlink()
            durations=[]
            for _ in range(10):
                start=time.monotonic();fetch();durations.append(1000*(time.monotonic()-start))
            print('PERF %s ms median=%.1f max=%.1f'%(label,sorted(durations)[5],max(durations)))
        raise SystemExit(0)
    # Existing engine has accepted identity: projection must match exact digest.
    digest=bind(v1); x=fetch()['pending']; p=x.get('preview'); assert p and p['manifest_hash']==digest,(x,p)
    assert p['schema']==1 and p['package_bytes']==v1['signed']['package']['size']
    assert p['components']==v1['signed']['affected_components'][:12],p
    print('PASS v1 verified-pending projection')
    digest=bind(v2); p=fetch()['pending']['preview'];assert p['schema']==2 and p['package_bytes'] is None and p['manifest_hash']==digest
    print('PASS v2 no fabricated delta size')
    for name,args in [('bad digest',{'hash_override':'0'*64}),('state mismatched',{'mismatch':True}),('other feed',{'feed':('https://another.invalid','')})]:
        bind(v1, **args); assert fetch()['pending'].get('preview') is None,name;print('PASS',name)
    doc=copy.deepcopy(v1);bind(doc);doc['signed']['version']='0.2.0-rc.2.fix.99';(pending/'manifest.json').write_text(json.dumps(doc));assert fetch()['pending'].get('preview') is None
    print('PASS mismatch manifest/cached proof')
    bind(v1); st=pending/'pending.state'; st.write_text(st.read_text()+'sequence=1\n');assert fetch()['pending'].get('preview') is None
    print('PASS duplicate state key')
    doc=copy.deepcopy(v1);doc['signed']['package']['size']=-1;bind(doc);assert fetch()['pending'].get('preview') is None
    print('PASS invalid package size')
    doc=copy.deepcopy(v1);doc['signature']='';bind(doc);assert fetch()['pending'].get('preview') is None
    print('PASS missing signature')
    doc=copy.deepcopy(v1);doc['signature']='!'*88;bind(doc);assert fetch()['pending'].get('preview') is None
    print('PASS invalid signature encoding')
    bind(v1); mf=pending/'manifest.json'; mf.write_text(mf.read_text()+mf.read_text());assert fetch()['pending'].get('preview') is None
    print('PASS multiple JSON frames')
    (pending/'manifest.json').unlink();assert fetch()['pending'].get('preview') is None
    print('PASS missing manifest')
    # Repeat local reads, no network. Report timings (host fixture, not router).
    bind(v2); durations=[]
    for _ in range(10):
        start=time.monotonic();fetch();durations.append(1000*(time.monotonic()-start))
    print('PERF ms median=%.1f max=%.1f'%(sorted(durations)[5],max(durations)))

js=(root/'web/assets/vward-console.js').read_text()
model_src=js[js.index('function updPreviewVersion('):js.index('function updPreviewClose()')]
program=r"""
const assert=require('node:assert/strict');
const S={status:{ok:true},update:{ok:true,phase:'AVAILABLE',busy:false,allowed:{apply:true},pending:{
 present:true,version:'0.2.0-rc.2.fix.40',sequence:'2',feed:'current',preview:{
 manifest_hash:'a'.repeat(64),schema:1,package_bytes:123,components:[],release_notes:[]}}},
 errors:{},cached:{},loadedAt:{status:Date.now(),update:Date.now()}};
const p={version:'0.2.0-rc.2.fix.39.31',phase:'IDLE',last_sequence:1};
const plat=()=>p;let panelLocked=false;const KEY_TTL={update:110},REFRESH_SEC=15;
""" + model_src + r"""
assert(updPreviewModel());assert(updPreviewNewer('0.2.0-rc.2.fix.40','0.2.0-rc.2.fix.39.31'));
assert(updPreviewNewer('2.0','2.0.0-rp.1'));assert(!updPreviewNewer('0.2.0-rc.2.fix.39.30','0.2.0-rc.2.fix.39.31'));
assert(!updPreviewNewer('0.2.0-rc.2.fix.040','0.2.0-rc.2.fix.39.31'));
assert(!updPreviewNewer('invalid','0.2.0'));assert(!updPreviewNewer('0.2.0','0.2.0'));
S.cached.update=Date.now();assert.equal(updPreviewModel(),null);delete S.cached.update;
S.errors.update='timeout';assert.equal(updPreviewModel(),null);delete S.errors.update;
panelLocked=true;assert.equal(updPreviewModel(),null);panelLocked=false;
S.update.pending.sequence='1';assert.equal(updPreviewModel(),null);S.update.pending.sequence='2';
S.update.pending.preview.package_bytes=-1;assert.equal(updPreviewModel(),null);
"""
subprocess.run(['node','-e',program],check=True)
print('PASS JS version/sequence and fresh/auth candidate constraints')
