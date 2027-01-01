#!/usr/bin/env python3
"""Synthetic characterization of the existing 1.0.27 installer on hypothetical canonical home.
No migration, process, network or real /opt operations. Every tested path is rooted in TemporaryDirectory.
"""
import hashlib
import os
import pathlib
import subprocess
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[1]
source = (ROOT / 'install.sh').read_text()

def put(path, data, mode=0o600):
    path.parent.mkdir(parents=True, exist_ok=True)
    path.write_bytes(data)
    path.chmod(mode)

def snapshot(root):
    # Only persistent/user-owned content; shared installer locking directory may be created.
    return {str(p.relative_to(root)): (p.lstat().st_ino, p.lstat().st_mode, p.read_bytes())
            for p in root.rglob('*') if p.is_file() and not p.is_symlink()}

for case in ('canonical-active', 'canonical-binary-only', 'canonical-pending',
             'both-with-pending', 'canonical-restore-pending'):
    with tempfile.TemporaryDirectory(prefix='vward-layout-shell-lab-') as td:
        tmp = pathlib.Path(td)
        opt = tmp / 'opt'
        pkg = tmp / 'pkg'
        rt = tmp / 'old-runtime'
        for p in (opt / 'bin', opt / 'etc/init.d', opt / 'etc/vward', pkg, rt):
            p.mkdir(parents=True, exist_ok=True)
        put(opt / 'etc/vward/config.json', b'{"country":"DE","subscription":"synthetic"}\n')
        put(opt / 'etc/vward/ads/custom.rules', b'example.invalid\n')
        put(opt / 'etc/vward/ads/ads-owned.json', b'{"synthetic":true}\n')
        put(opt / 'share/vward/hardware-probe.sh', b'# synthetic\n', 0o755)
        put(opt / 'var/log/vward.log', b'synthetic historical line\n')
        if case in ('canonical-active', 'canonical-binary-only'):
            put(opt / 'bin/vward', b'#!/bin/sh\nexit 99\n', 0o755)
        if case == 'canonical-active':
            put(opt / 'etc/init.d/S95vward1', b'#!/bin/sh\nexit 99\n', 0o755)
        if case in ('canonical-pending', 'both-with-pending', 'canonical-restore-pending'):
            put(opt / 'etc/vward-reinstall.pending', b'{"operation":"layout-migration"}\n')
        if case == 'both-with-pending':
            put(opt / 'etc/vward-v1/config.json', b'{"country":"FI","subscription":"previous"}\n')
        calls = tmp / 'calls'
        put(calls, b'')
        put(pkg / 'vward-linux', b'#!/bin/sh\nprintf "%s\\n" "$*" >> "$CALLS"\nexit 99\n', 0o755)
        put(pkg / 'hardware-probe.sh', b'#!/bin/sh\necho mipsle-softfloat\n', 0o755)
        put(pkg / 'PACKAGE-ID', b'mipsle-softfloat\n')
        put(pkg / 'router-prepare.sh', b'#!/bin/sh\nprintf "native\\n" >> "$CALLS"\nexit 99\n', 0o755)
        put(pkg / 'S95vward1', b'#!/bin/sh\nexit 99\n', 0o755)
        put(pkg / 'xray', b'synthetic')
        names = ('vward-linux', 'hardware-probe.sh', 'PACKAGE-ID', 'router-prepare.sh', 'S95vward1', 'xray')
        sums = ''.join(hashlib.sha256((pkg / name).read_bytes()).hexdigest() + '  ' + name + '\n' for name in names)
        put(pkg / 'SHA256SUMS', sums.encode())
        script = source.replace('/opt/', str(opt) + '/').replace('/tmp/vward1/', str(rt) + '/')
        script = script.replace('[ "$(id -u)" = 0 ]', '[ 1 = 1 ]')
        # Explicit safety check: only the comment referring to /opt itself remains.
        assert not any('/opt/' in line.replace(str(opt) + '/', '') or '/tmp/vward1/' in line
                       for line in script.splitlines() if not line.lstrip().startswith('#'))
        put(pkg / 'install.sh', script.encode())
        before = snapshot(opt)
        argv = ['sh', str(pkg / 'install.sh')]
        if case == 'canonical-restore-pending':
            argv += ['--reinstall', 'restore']
        else:
            argv += ['--components', 'all']
        result = subprocess.run(argv, env=dict(os.environ, CALLS=str(calls)), stdin=subprocess.DEVNULL,
                                capture_output=True, timeout=30, check=False)
        assert result.returncode != 0, (case, result.stdout, result.stderr)
        assert not calls.read_bytes(), (case, calls.read_bytes())
        assert snapshot(opt) == before, case
        assert not (opt / 'tmp/vward-install.lock').exists(), case
        assert not (opt / 'etc/vward-v1/install.pending').exists(), case
        print(case, 'PASS legacy installer refusal; persistent data/inodes/modes unchanged; no mocked runtime/native calls')
print('CANONICAL_CONFLICT_FIXTURE 5/5')
