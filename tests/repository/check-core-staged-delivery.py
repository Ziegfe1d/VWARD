#!/usr/bin/env python3
"""Authenticated release candidate must activate offline, through the existing installer."""
import hashlib, os, pathlib, subprocess, tempfile
ROOT=pathlib.Path(__file__).resolve().parents[2]
s=(ROOT/'components/runtime/init.d/S91vward-route-engine').read_text()
code=s[s.index('core_file_sum()\n'):s.index('core_fetch_marker()\n')]
old=b'#!/bin/sh\n: old\n'; new=b'#!/bin/sh\nprintf "vward-core 0.1.2 linux/mipsle write=selftest,adaptive,list\\n"\n'
pin=hashlib.sha256(new).hexdigest()
for mode in ('valid','bad','symlink','foreign-mode','missing'):
    with tempfile.TemporaryDirectory() as td:
        d=pathlib.Path(td); bin=d/'vward-core'; bin.write_bytes(old); bin.chmod(0o755)
        cand=d/'vward-core.release-candidate'; launcher=d/'S91';launcher.write_text('#!/bin/sh\nprintf "%s\\n" '+pin+'\n');launcher.chmod(0o755)
        if mode=='symlink':
            x=d/'foreign';x.write_bytes(new);x.chmod(0o755);cand.symlink_to(x)
        elif mode!='missing':
            cand.write_bytes(old if mode=='bad' else new);cand.chmod(0o777 if mode=='foreign-mode' else 0o755)
        (d/'committed.state').write_text('prior release\n')
        st='''
core_arch() { echo mipsle; }
core_sum() { printf '%s\\n' "$PIN"; }
vward_update_pending() { return 1; }
vward_admission_enter() { return 0; }
vward_admission_leave() { return 0; }
control_lock() { return 0; }
control_unlock() { return 0; }
vward_fetch() { echo called >> "$WORK/fetch"; return 139; }
'''+code+'\ncore_install\n'
        e=dict(os.environ,PIN=pin,WORK=td,CORE_SELF=str(launcher),CORE_BIN=str(bin),EVENT_LOG=str(d/'events'),COMPONENT_ENABLED='0',CORE_URL='https://invalid.invalid',CORE_FALLBACK=str(d/'fallback'),VWARD_UPDATE_STATE_DIR=td)
        q=subprocess.run(['sh','-c',st],env=e,text=True,capture_output=True,timeout=15)
        if mode=='valid':
            assert q.returncode==0 and bin.read_bytes()==new and not (d/'fetch').exists(), (mode,q.returncode,q.stdout,q.stderr)
        else:
            assert q.returncode!=0 and bin.read_bytes()==old,(mode,q.returncode,q.stdout,q.stderr)
            if mode!='missing': assert not (d/'fetch').exists(),(mode,'invalid staged file fetched instead of refusing')
print('CORE_STAGED_DELIVERY=PASS offline activation and tamper refusal')
