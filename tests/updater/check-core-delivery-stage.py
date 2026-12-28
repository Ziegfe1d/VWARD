#!/usr/bin/env python3
"""New updater stage verifies signed artifact and preserves executable until activation."""
import base64, gzip, hashlib, json, os, pathlib, subprocess, tempfile
P=pathlib.Path; repo=P(__file__).resolve().parents[2]; engine=repo/'components/update-engine'
def digest(b):return hashlib.sha256(b).hexdigest()
raw=b'#!/bin/sh\nprintf "vward-core 0.1.2 linux/mipsle write=selftest,adaptive,list\\n"\n'; gz=gzip.compress(raw,mtime=0); pin=digest(raw); stage='/opt/share/vward/core/vward-core.release-candidate'
with tempfile.TemporaryDirectory() as td:
 d=P(td);root=d/'root';pkg=d/'transaction/package'; (pkg/'files/opt/etc/init.d').mkdir(parents=True); f=pkg/'files/opt/etc/init.d/S91vward-route-engine'; f.write_text('CORE_PIN_VERSION=0.1.2\n        mipsle) echo '+pin+' ;;\n');f.chmod(0o755)
 old=root/'opt/share/vward/core/vward-core';old.parent.mkdir(parents=True);old.write_bytes(b'old');old.chmod(0o755);(root/'opt/var/cache/vward/updater').mkdir(parents=True)
 row={'source':'files/opt/etc/init.d/S91vward-route-engine','target':'/opt/etc/init.d/S91vward-route-engine','sha256':digest(f.read_bytes()),'mode':'0755','component':'runtime','restart_policy':'none','config_policy':'program-only'}
 (pkg/'package-manifest.json').write_text(json.dumps({'schema':1,'files':[row]})); (d/'assets').mkdir();(d/'assets'/digest(gz)).write_bytes(gz)
 s={'schema':2,'health_profile':'full','min_updater_version':'2.0.17','routing_core':[dict(arch=a,version='0.1.2',gz_sha256=digest(gz),gz_size=len(gz),raw_sha256=pin,raw_size=len(raw)) for a in ('mipsle','mips','arm64')],'files':[dict(target=row['target'],sha256=row['sha256'],mode='0755',component='runtime')],'files_base':'https://example.invalid/files/','affected_components':['runtime']}
 (d/'manifest').write_text(json.dumps({'signed':s}));
 # The stage helper is called only after real updater manifest admission;
 # this local fixture replaces that prior boundary, not the content checks.
 script='''
SELF_DIR=$ENGINE
. "$ENGINE/vward-update-common-base.sh"
. "$ENGINE/vward-update-hardening.sh"
. "$ENGINE/vward-update-delta.sh"
vu_dns_migration_engine_admit() { return 0; }
vu_manifest_validate_v2() { return 0; }
vu_manifest_verify_signature() { return 0; }
vu_feed_bound() { return 0; }
manifest=sentinel
vu_core_stage "$MANIFEST" "$PKG" || exit 1
[ "$manifest" = sentinel ] || exit 11
mkdir -p "$VU_ROOT_PREFIX/backup"
b=$VU_ROOT_PREFIX/backup
printf '%s\t0\t0755\t-\t-\n' "$VU_CORE_STAGE_TARGET" > "$b/files.tsv"
: > "$b/backup.meta"
vu_core_backup_active "$b" || exit 12
# Stage prewrite/readback and core activation are distinct; emulate only the
# managed local activation by copying the verified candidate to the active path.
cp "$PKG/files$VU_CORE_STAGE_TARGET" "$VU_ROOT_PREFIX$VU_CORE_STAGE_TARGET" || exit 13
cp "$PKG/files$VU_CORE_STAGE_TARGET" "$VU_ROOT_PREFIX/opt/share/vward/core/vward-core" || exit 14
vu_core_rollback_prepare "$b" || exit 15
[ "$(cat "$VU_ROOT_PREFIX/opt/share/vward/core/vward-core")" = old ] || exit 16
printf foreign > "$VU_ROOT_PREFIX/opt/share/vward/core/vward-core"
if vu_core_rollback_prepare "$b"; then exit 17; fi
[ "$(cat "$VU_ROOT_PREFIX/opt/share/vward/core/vward-core")" = foreign ] || exit 18
printf old > "$VU_ROOT_PREFIX/opt/share/vward/core/vward-core"
rm "$VU_ROOT_PREFIX$VU_CORE_STAGE_TARGET"
'''
 e=dict(os.environ,ENGINE=str(engine),VWARD_ROOT_PREFIX=str(root),VWARD_TEST_CORE_ARCH='mipsle',VWARD_TEST_FILES_DIR=str(d/'assets'),MANIFEST=str(d/'manifest'),PKG=str(pkg))
 pre=script.split('manifest=sentinel',1)[0]+'manifest=sentinel\nvu_core_stage "$MANIFEST" "$PKG"\n'
 asset=d/'assets'/digest(gz); installed=root/stage.lstrip('/')
 # Version output is the native Go CLI contract (main.go/version_test.go),
 # not a prefix: reject missing capability, foreign arch/version or surplus.
 probe=d/'probe'; out=d/'report'
 version_script=script.split('manifest=sentinel',1)[0]+'vu_core_version_check "$PROBE" mipsle 0.1.2 "$REPORT"\n'
 for report,valid in [('vward-core 0.1.2 linux/mipsle write=selftest,adaptive,list',True),('vward-core 0.1.2 linux/mipsle',False),('vward-core 0.1.2 linux/mips write=selftest,adaptive,list',False),('vward-core 0.1.3 linux/mipsle write=selftest,adaptive,list',False),('vward-core 0.1.2 linux/mipsle write=selftest,adaptive,list foreign',False)]:
    probe.write_text('#!/bin/sh\nprintf "%s\\n" '+repr(report)+'\n');probe.chmod(0o755)
    q=subprocess.run(['sh','-c',version_script],env=dict(e,PROBE=str(probe),REPORT=str(out)),timeout=20)
    assert (q.returncode==0)==valid,(report,q.returncode)
 print('CORE_VERSION_CONTRACT=PASS exact native capability, arch, version and surplus refusal')
 for fault in ('missing_asset','wrong_bytes','stage_symlink','stage_hardlink','wrong_s91'):
    if fault=='missing_asset': asset.unlink()
    elif fault=='wrong_bytes': asset.write_bytes(b'wrong')
    elif fault=='stage_symlink': installed.symlink_to(old)
    elif fault=='stage_hardlink': os.link(old,installed)
    elif fault=='wrong_s91': f.write_text('foreign launcher\n')
    q=subprocess.run(['sh','-c',pre],env=e,text=True,capture_output=True,timeout=20)
    assert q.returncode!=0 and old.read_bytes()==b'old' and len(json.loads((pkg/'package-manifest.json').read_text())['files'])==1,(fault,q.stdout,q.stderr)
    if fault in ('missing_asset','wrong_bytes'): asset.write_bytes(gz)
    elif fault in ('stage_symlink','stage_hardlink'): installed.unlink()
    else: f.write_text('CORE_PIN_VERSION=0.1.2\n        mipsle) echo '+pin+' ;;\n')
    print(fault,'HOLD')
 q=subprocess.run(['sh','-c',script],env=e,text=True,capture_output=True,timeout=20)
 assert q.returncode==0,(q.returncode,q.stdout,q.stderr)
 assert old.read_bytes()==b'old' and not (root/stage.lstrip('/')).exists()
 p=json.loads((pkg/'package-manifest.json').read_text()); x=[x for x in p['files'] if x['target']==stage]; assert len(x)==1 and x[0]['sha256']==pin
 assert (pkg/x[0]['source']).read_bytes()==raw
 # Exact previously delivered bytes permit a second staging without transport.
 (pkg/'package-manifest.json').write_text(json.dumps({'schema':1,'files':[row]}))
 (pkg/x[0]['source']).unlink(); installed.write_bytes(raw);installed.chmod(0o755);asset.unlink()
 q=subprocess.run(['sh','-c',pre],env=e,text=True,capture_output=True,timeout=20)
 assert q.returncode==0 and old.read_bytes()==b'old',(q.stdout,q.stderr)
 print('CORE_DELIVERY_STAGE=PASS native staging, rollback exact old bytes, foreign hold, offline reuse')
