#!/usr/bin/env python3
"""The diagnostic is an on-demand read-only package reference comparison."""
import os,json,shutil,subprocess,tempfile,shlex
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
API=Path(os.environ.get('VWARD_TEST_API',ROOT/'web/cgi-bin/api.cgi'))
with tempfile.TemporaryDirectory(prefix='vward-entware-check-') as td:
    root=Path(td); (root/'opt/bin').mkdir(parents=True); (root/'opt/lib/opkg').mkdir(parents=True); (root/'tmp').mkdir()
    meta=root/'opt/lib/opkg/status'
    meta.write_text('Package: jq\nVersion: 1.8.2-1\nArchitecture: mipsel-3.4\nStatus: install user installed\n\nPackage: curl\nVersion: 8.23.0-1\nArchitecture: aarch64-3.10\nStatus: install user installed\n')
    if os.environ.get('VWARD_TEST_REFERENCE_LIBATOMIC'):
        with meta.open('a') as fh:fh.write('\nPackage: libatomic\nVersion: 8.4.0-12\nArchitecture: mipsel-3.4\nStatus: install user installed\n')
        shutil.copyfile(os.environ['VWARD_TEST_REFERENCE_LIBATOMIC'],root/'opt/lib/libatomic.so.1.2.0')
        (root/'opt/lib/libatomic.so.1').symlink_to('libatomic.so.1.2.0')
    (root/'opt/bin/jq').write_bytes(b'different build')
    (root/'opt/bin/curl').write_bytes(b'not this architecture')
    secret=root/'secret'; secret.write_bytes(b'never read this unrelated file')
    (root/'opt/lib/libjq.so.1').symlink_to(secret)
    auth=root/'auth.conf'
    profile=root/'profile.sh'; profile.write_text('vward_profile_load(){ printf x >> "$TEST_MARK"; return 75; }\n')
    env=os.environ|{'JQ':shutil.which('jq'),'CURL':'/bin/false','VWARD_ROOT_PREFIX':str(root),
      'VWARD_PROFILE_LIB':str(profile),'TEST_MARK':str(root/'profile.calls'),
      'VWARD_CONSOLE_AUTH_CONF':str(auth),'VWARD_CONSOLE_SESSIONS':str(root/'sessions'),
      'VWARD_OPKG_STATUS':str(meta),'VWARD_ENTWARE_DIAG_DIR':str(root/'tmp/monitor'),
      'QUERY_STRING':'action=entware-check','REQUEST_METHOD':'GET','HTTP_HOST':'192.168.1.1:8088','REMOTE_ADDR':'192.168.1.2'}
    def call(**kw):
        p=subprocess.run(shlex.split(os.environ.get('VWARD_TEST_SHELL','sh'))+[str(API)],env=env|kw, text=True,capture_output=True,timeout=18)
        assert p.returncode==0,p.stderr
        h,_,body=p.stdout.partition('\n\n');return h,json.loads(body)
    h,b=call()
    assert b.get('ok') and len(b['files'])==13,b
    rows={r['file']:r for r in b['files']}
    assert rows['bin/jq']['state']=='different_reference' and rows['bin/jq']['sha256_first']==rows['bin/jq']['sha256_second'],rows['bin/jq']
    assert rows['bin/curl']['state']=='reference_unknown' and rows['bin/curl']['sha256_first']==None,rows['bin/curl']
    assert rows['lib/libjq.so.1']['state']=='path_unverified' and rows['lib/libjq.so.1']['sha256_first']==None,rows['lib/libjq.so.1']
    assert rows['lib/ld-2.27.so']['state']=='reference_unknown'
    if os.environ.get('VWARD_TEST_REFERENCE_LIBATOMIC'):
        assert rows['lib/libatomic.so.1']['state']=='matches_reference',rows['lib/libatomic.so.1']

    assert not (root/'profile.calls').exists(),'monitor should not discover topology'
    assert b['reference']['date']=='2026-12-27' and not b['reference']['signature_verified'],b['reference']
    assert 'never read' not in json.dumps(b) and str(root) not in json.dumps(b)
    h,b=call(); assert not b['ok'] and b['error']=='entware_check_rate_limited',b
    (root/'tmp/monitor/last').unlink()
    (root/'tmp/monitor/lock').mkdir()
    h,b=call();assert not b['ok'] and b['error']=='entware_check_busy',b
    (root/'tmp/monitor/lock').rmdir()
    with meta.open('a') as fh:fh.write('\nPackage: jq\nVersion: 1.8.2-1\nArchitecture: mipsel-3.4\nStatus: install user installed\n')
    h,b=call();assert b['ok'] and next(r for r in b['files'] if r['file']=='bin/jq')['state']=='reference_unknown',b
    auth.write_text('AUTH_ENABLED=1\n')
    h,b=call(); assert '401' in h and b['error']=='auth_required',b
    h,b=call(HTTP_HOST='foreign.example.org'); assert '403' in h and b['error']=='host_not_allowed',b
    assert (root/'opt/bin/jq').read_bytes()==b'different build' and secret.read_bytes()==b'never read this unrelated file'
    print('ENTWARE_REFERENCE_READ_ONLY PASS')
