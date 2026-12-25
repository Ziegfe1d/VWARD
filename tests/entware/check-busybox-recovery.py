#!/usr/bin/env python3
"""Exercise the explicit firmware-shell recovery with isolated package manager."""
import hashlib, io, os, pathlib, shutil, subprocess, tarfile, tempfile
ROOT=pathlib.Path(__file__).resolve().parents[2]
SCRIPT=ROOT/'components/runtime/scripts/vward-busybox-recover.sh'
LIB=ROOT/'components/runtime/lib/vward-runtime-admission.sh'
def archive(entries):
    out=io.BytesIO()
    with tarfile.open(fileobj=out,mode='w:gz') as t:
        for name,data in entries.items():
            info=tarfile.TarInfo(name); info.size=len(data); info.mode=0o755
            t.addfile(info,io.BytesIO(data))
    return out.getvalue()
# Fake executable behaves like the measured 1.37.0 binary, and is the pinned payload.
bb=b'''#!/bin/sh
case "$1" in --help) echo 'BusyBox v1.37.0';; sh) shift; exec /bin/sh "$@";; id) echo uid=0\\(root\\);; *) exit 1;; esac
'''
ctl=b'Package: busybox\nVersion: 1.37.0-6\nArchitecture: mipsel-3.4\nDepends: libc, libssp, librt, libpthread\n'
ipk=archive({'./debian-binary':b'2.0\n','./control.tar.gz':archive({'./control':ctl}),'./data.tar.gz':archive({'./opt/bin/busybox':bb,'./opt/share/busybox_applets.lst.dist':b'bin/sh\nbin/id\n'})})
sha=hashlib.sha256(ipk).hexdigest()
for mode in ('success','bad-sha','bad-arch','not-held','opkg-fail','hold-fail','keep-success','power-loss','other-unpacked','other-mutated'):
    with tempfile.TemporaryDirectory() as td:
        r=pathlib.Path(td); opt=r/'opt'
        for p in ('bin','sbin','share','etc','lib/opkg','lib/vward','var/lib/vward/entware','var/lib/vward/ext-update','var/cache/vward/entware'):(opt/p).mkdir(parents=True,exist_ok=True)
        shutil.copy2(LIB,opt/'lib/vward/vward-runtime-admission.sh')
        (opt/'bin/busybox').write_bytes(bb);(opt/'bin/busybox').chmod(0o755)
        (opt/'bin/sh').symlink_to('busybox');(opt/'bin/id').symlink_to('busybox')
        (opt/'share/busybox_applets.lst.dist').write_text('bin/sh\nbin/id\n')
        state=opt/'lib/opkg/status'; state.write_text('Package: busybox\nVersion: 1.38.0-5\nArchitecture: '+('mips-3.4' if mode=='bad-arch' else 'mipsel-3.4')+'\nStatus: install '+('ok' if mode=='not-held' else 'hold')+' installed\n\n'+''.join(f'Package: {p}\nVersion: 1\nStatus: install ok installed\n\n' for p in ('libc','libssp','librt','libpthread')))
        if mode=='other-unpacked': state.write_text(state.read_text()+'Package: unrelated\nVersion: 2\nStatus: install ok unpacked\n\n')
        (opt/'etc/opkg.conf').write_text('arch mipsel-3.4 100\n')
        # Fixture substitutes the immutable production pin, not a runtime override.
        script=r/'recover.sh';script.write_text(SCRIPT.read_text().replace('9153db51d5bc8f6a9ee8e32d7072a588c7e794abc4c80e9214a6f666c4028289',sha).replace('353409',str(len(ipk))))
        pkg=opt/'var/cache/vward/entware/busybox_1.37.0-6_mipsel-3.4.ipk';pkg.write_bytes(ipk+(b'x' if mode=='bad-sha' else b''))
        opkg=opt/'bin/opkg';opkg.write_text('''#!/bin/sh
set -eu
ROOT="$VWARD_ROOT_PREFIX"
printf '%s\\n' "$*" >> "$ROOT/calls"
case "$*" in
 *--noaction*) exit 0;;
 *install*)
   if [ "$TEST_MODE" = power-loss ]; then rm "$ROOT/opt/bin/sh"; printf bad > "$ROOT/opt/bin/busybox"; kill -KILL "$PPID"; exit 1; fi
   if [ "$TEST_MODE" = opkg-fail ]; then rm "$ROOT/opt/bin/sh"; printf bad > "$ROOT/opt/bin/busybox"; exit 1; fi
   if [ "$TEST_MODE" = keep-success ]; then ln "$ROOT/opt/bin/busybox" "$ROOT/opt/bin/.busybox.opkg-keep"; ln -snf .busybox.opkg-keep "$ROOT/opt/bin/id"; fi
   sed -i '/^Package: busybox$/,/^$/s/1.38.0-5/1.37.0-6/; /^Package: busybox$/,/^$/s/install hold installed/install ok installed/' "$ROOT/opt/lib/opkg/status"
   if [ "$TEST_MODE" = other-mutated ]; then printf 'Package: unrelated\\nVersion: 2\\nStatus: install ok installed\\n\\n' >> "$ROOT/opt/lib/opkg/status"; fi;;
 'flag hold busybox')
   [ "$TEST_MODE" != hold-fail ] || exit 1
   sed -i '/^Package: busybox$/,/^$/s/install ok installed/install hold installed/' "$ROOT/opt/lib/opkg/status";;
 *) exit 2;;
esac
''');opkg.chmod(0o755)
        env=dict(os.environ,VWARD_ROOT_PREFIX=td,TEST_MODE=mode)
        p=subprocess.run(['/bin/sh',str(script),'apply','BUSYBOX_RECOVERY'],env=env,capture_output=True,text=True,timeout=30)
        calls=(r/'calls').read_text() if (r/'calls').exists() else ''
        pending=opt/'var/lib/vward/entware/busybox.pending'
        if mode in ('success','keep-success'): assert p.returncode==0 and '1.37.0-6' in state.read_text() and not pending.exists() and not (opt/'bin/.busybox.opkg-keep').exists() and os.readlink(opt/'bin/id')=='busybox',(mode,p.stdout,p.stderr)
        elif mode=='power-loss':
            assert p.returncode!=0 and pending.exists() and not (opt/'bin/sh').exists(),(mode,p.stdout,p.stderr)
            # The first attempt's owner is dead. Wait until child exits, then explicitly recover.
            import time; time.sleep(.2)
            q=subprocess.run(['/bin/sh',str(script),'restore','BUSYBOX_RECOVERY'],env=env,capture_output=True,text=True,timeout=30)
            assert q.returncode==75 and 'package_state_requires_review' in q.stderr and pending.exists() and (opt/'bin/sh').is_symlink() and (opt/'bin/busybox').read_bytes()==bb,(mode,q.stdout,q.stderr)
        elif mode in ('bad-sha','bad-arch','not-held','other-unpacked'): assert p.returncode==75 and not calls,(mode,p.stdout,p.stderr,calls)
        else: assert p.returncode!=0 and pending.exists() and (opt/'bin/sh').is_symlink() and (opt/'bin/busybox').read_bytes()==bb,(mode,p.stdout,p.stderr,calls)
        print(mode,'PASS')
