#!/usr/bin/env python3
"""Isolated package/installer rehearsal for 1.0.28. No publication or real router access."""
import gzip
import hashlib
import io
import json
import os
import pathlib
import shutil
import stat
import struct
import subprocess
import sys
import tarfile
import tempfile

ROOT = pathlib.Path(__file__).resolve().parents[1]
OLD, NEW = '1.0.27', '1.0.28'
TARGETS = ('mipsle-softfloat', 'mips-softfloat', 'arm64')
ARCHES = ('mipsle', 'mips', 'arm64')
SHA = lambda b: hashlib.sha256(b).hexdigest()
PRIOR_MANIFEST_SHA = '3e62de90d220d92b0b808b961ae2e5f634b9e7d23f668363e5fd8d89fd686188'
EXPECTED_PROBE_SHA = '3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56'
PART_SIZE = 7340032
SHELL_CASES = {
    'clean_matrix.py': ['{root}'],
    'retired_install_guard.py': ['{root}'],
    'component_install.py': [],
    'component_reinstall.py': [],
    'component_menu.py': [],
    'fresh_install_receipt_resume.py': [],
    'lifecycle_symlinks.py': [],
    'upgrade_regression.py': [],
    'upgrade_pending.py': [],
    'upgrade_rollback.py': [],
    'upgrade_interrupt.py': ['{root}', 'fixed'],
    'bootstrap_component_options.py': [],
    'bootstrap_platform_regression.py': [],
    'bootstrap_disk.py': ['{root}', 'fixed'],
    'init_start.py': ['{root}', 'fixed'],
    'command_reference_readonly.py': ['{host}'],
}


def run(argv, **kwargs):
    print('+', ' '.join(map(str, argv)), flush=True)
    subprocess.run(list(map(str, argv)), check=True, timeout=180, **kwargs)


def checked(name, digest):
    data = (ROOT / name).read_bytes()
    assert SHA(data) == digest, (name, SHA(data), digest)
    return data


def package_files(old_archive, target, binary, target_meta):
    with tarfile.open(fileobj=io.BytesIO(old_archive), mode='r:gz') as old:
        members = old.getmembers()
        assert len({m.name for m in members}) == len(members), 'duplicate member'
        assert all(m.isfile() and not pathlib.PurePosixPath(m.name).is_absolute() and
                   '..' not in pathlib.PurePosixPath(m.name).parts for m in members)
        oldfiles = {m.name: old.extractfile(m).read() for m in members}
        modes = {m.name: m.mode for m in members}
    inner = dict((line.split('  ', 1)[1], line.split('  ', 1)[0])
                 for line in oldfiles['SHA256SUMS'].decode().splitlines())
    assert set(inner) == set(oldfiles) - {'SHA256SUMS'}
    assert all(SHA(oldfiles[n]) == h for n, h in inner.items())
    assert oldfiles['PACKAGE-ID'].decode().strip() == target
    assert len(oldfiles['xray']) == target_meta['raw_bytes']
    assert SHA(oldfiles['xray']) == target_meta['raw_sha256']
    payload = {}
    for n in oldfiles:
        if n == 'SHA256SUMS':
            continue
        if n == 'vward-linux':
            payload[n] = binary
        elif n in ('xray', 'PACKAGE-ID'):
            payload[n] = oldfiles[n]
        else:
            assert (ROOT/n).is_file()
            payload[n] = (ROOT/n).read_bytes()
    assert payload['xray'] == oldfiles['xray']
    payload['SHA256SUMS'] = ''.join(f'{SHA(b)}  {n}\n' for n, b in payload.items()).encode()
    return payload, modes


def elf_checked(binary, target_meta):
    assert binary[:4] == b'\x7fELF'
    assert list(binary[4:6]) == [target_meta['elf_class'], target_meta['elf_data']]
    endian = '<' if binary[5] == 1 else '>'
    assert struct.unpack_from(endian + 'H', binary, 18)[0] == target_meta['elf_machine']
    # Go build info is verified on the CLI via go version -m in CI as well.


def archive_bytes(payload, modes):
    buf = io.BytesIO()
    with gzip.GzipFile(filename='', mode='wb', fileobj=buf, mtime=0, compresslevel=9) as gz:
        with tarfile.open(fileobj=gz, mode='w|', format=tarfile.GNU_FORMAT) as archive:
            for n, b in payload.items():
                m = tarfile.TarInfo(n)
                m.size, m.mode, m.mtime = len(b), modes[n], 0
                archive.addfile(m, io.BytesIO(b))
    result = buf.getvalue()
    with tarfile.open(fileobj=io.BytesIO(result), mode='r:gz') as archive:
        assert all(archive.extractfile(n).read() == b for n, b in payload.items())
        assert len(archive.getmembers()) == len(payload)
    return result


def rehearsal_bootstrap(remote, template, target, bad=None):
    """Run actual bootstrap with path and local fixture seams. Installer verifies but never runs."""
    with tempfile.TemporaryDirectory(prefix='vward-128-bootstrap-') as td:
        p = pathlib.Path(td)
        opt = p / 'opt'
        opt.mkdir()
        # Real target paths are not reachable in this script. Only local fixture reads.
        source = template.replace('/opt/', str(opt) + '/').replace('df -Pk /opt', 'df -Pk ' + str(opt))
        source = source.replace('export LC_ALL=C', '''export LC_ALL=C
wget(){
  case "$3" in https://fixture.invalid/*) ;; *) return 1;; esac
  cp "$FIXTURE_ROOT/${3#https://fixture.invalid/}" "$2" || return 1
  if [ "${BAD_PART:-0}" = "1" ]; then
    case "$3" in *part0) printf 'x' >> "$2";; esac
  fi
}
sh(){
  if [ "$1" = hardware-probe.sh ]; then
    if [ "${2:-}" = --package-id ]; then echo "$FIXTURE_ARCH"; else echo "fixture $FIXTURE_ARCH"; fi
  elif [ "$1" = install.sh ]; then
    sha256sum -c SHA256SUMS && [ "$(cat PACKAGE-ID)" = "$FIXTURE_ARCH" ] &&
      [ "$2" = --components ] && [ "$3" = ads ] && echo VERIFIED_ONLY
  else
    command sh "$@"
  fi
}
''')
        script = p / 'bootstrap.sh'
        script.write_text(source)
        env = dict(os.environ, FIXTURE_ROOT=str(remote), FIXTURE_ARCH=target, BAD_PART=str(int(bool(bad))))
        r = subprocess.run(['sh', str(script), 'https://fixture.invalid', '--components', 'ads'],
                           env=env, text=True, capture_output=True, timeout=90)
        if bad:
            assert r.returncode != 0 and 'VERIFIED_ONLY' not in r.stdout, (target, r.stdout, r.stderr)
        else:
            assert r.returncode == 0 and 'VERIFIED_ONLY' in r.stdout, (target, r.stdout, r.stderr)
        print(target, 'corrupted part refused' if bad else 'exact manifest/archive/inner SHA-256 + flags PASS', flush=True)


def lifecycle(host, template):
    with tempfile.TemporaryDirectory(prefix='vward-128-lifecycle-') as td:
        stage = pathlib.Path(td)
        (stage/'tests').mkdir()
        for name in ('install.sh', 'router-prepare.sh', 'S95vward1', 'hardware-probe.sh'):
            shutil.copyfile(ROOT/name, stage/name)
        (stage/f'bootstrap-{NEW}.sh.in').write_text(template)
        # Re-use frozen historical test assertions but construct fresh 1.0.27->1.0.28 fixtures.
        for name, args in SHELL_CASES.items():
            src = (ROOT/'tests'/name).read_text().replace(OLD, NEW).replace('1.0.26', OLD)
            f = stage/'tests'/name
            f.write_text(src)
            run([sys.executable, f, *[a.format(root=stage, host=host) for a in args]])
        print('Lifecycle fixture scripts completed:', len(SHELL_CASES), flush=True)


def main():
    assert len(sys.argv) == 5, 'build arguments: host mipsle mips arm64 binaries'
    host = pathlib.Path(sys.argv[1]).resolve()
    cross = [pathlib.Path(x).resolve() for x in sys.argv[2:]]
    assert (ROOT/'VERSION').read_text().strip() == NEW
    assert f'const version = "{NEW}"' in (ROOT/'main.go').read_text()
    assert subprocess.check_output([host, 'version'], text=True).strip() == f'VWARD {NEW}'
    assert f'## {NEW}' in (ROOT/'CHANGELOG.md').read_text()
    installer = (ROOT/'install.sh').read_text()
    assert f"wait_vpn 'VWARD {NEW}'" in installer
    assert f"[ \"$new\" = 'VWARD {NEW}' ]" in installer
    assert f"'VWARD {OLD}'|'VWARD {NEW}')" in installer
    run(['sh', '-n', ROOT/'install.sh'])
    manifest_data = checked(f'packages/manifest-{OLD}.tsv', PRIOR_MANIFEST_SHA)
    root_checks = dict((line.split('  ', 1)[1], line.split('  ', 1)[0])
                       for line in (ROOT/'SHA256SUMS').read_text().splitlines())
    probe = checked('hardware-probe.sh', EXPECTED_PROBE_SHA)
    manifest_rows = {}
    for line in manifest_data.decode().splitlines():
        ident, digest, size, unpacked, count = line.split()
        assert ident not in manifest_rows
        manifest_rows[ident] = (digest, int(size), int(unpacked), int(count))
    assert set(manifest_rows) == set(TARGETS)
    metas = {row['id']: row for row in json.loads((ROOT/'docs/arch-assets.json').read_text())['targets']}
    # A rehearsal uses only this disposable template; no published bootstrap file is written or replaced.
    template = (ROOT/f'bootstrap-{OLD}.sh.in').read_text().replace(OLD, NEW)
    lifecycle(host, template)
    with tempfile.TemporaryDirectory(prefix='vward-128-package-') as td:
        remote = pathlib.Path(td)
        (remote/'packages').mkdir()
        (remote/'hardware-probe.sh').write_bytes(probe)
        rows = []
        for target, arch, path in zip(TARGETS, ARCHES, cross):
            digest, size, unpacked, count = manifest_rows[target]
            prior_name = f'packages/VWARD_{OLD}-{target}.tar.gz.part'
            prior = b''.join(checked(prior_name + str(i), root_checks[prior_name + str(i)])
                             for i in range(count))
            assert len(prior) == size and SHA(prior) == digest
            binary = path.read_bytes()
            elf_checked(binary, metas[target])
            payload, modes = package_files(prior, target, binary, metas[target])
            built = archive_bytes(payload, modes)
            # Ensure deterministic output including metadata and ordering.
            assert built == archive_bytes(payload, modes)
            chunks = [built[i:i+PART_SIZE] for i in range(0, len(built), PART_SIZE)]
            assert 0 < len(chunks) <= 10
            for i, b in enumerate(chunks):
                (remote/'packages'/f'VWARD_{NEW}-{target}.tar.gz.part{i}').write_bytes(b)
            rows.append(f'{target}\t{SHA(built)}\t{len(built)}\t{sum(map(len,payload.values()))}\t{len(chunks)}')
            print(target, 'ELF / original Xray SHA-256 / deterministic archive PASS', flush=True)
            print('  VWARD bytes=', len(binary), 'sha256=', SHA(binary), flush=True)
        manifest = ('\n'.join(rows)+'\n').encode()
        (remote/'packages'/f'manifest-{NEW}.tsv').write_bytes(manifest)
        bootstrap = template.replace('@PROBE_SHA@', SHA(probe)).replace('@MANIFEST_SHA@', SHA(manifest))
        assert '@PROBE_SHA@' not in bootstrap and '@MANIFEST_SHA@' not in bootstrap
        print('Candidate rehearsal manifest SHA-256:', SHA(manifest), flush=True)
        for target in TARGETS:
            rehearsal_bootstrap(remote, bootstrap, target)
            rehearsal_bootstrap(remote, bootstrap, target, bad=True)
        print('All three exact package rehearsal checks complete. Nothing uploaded, signed or installed.', flush=True)


if __name__ == '__main__':
    main()
