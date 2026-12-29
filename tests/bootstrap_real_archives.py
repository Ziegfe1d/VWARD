import hashlib, pathlib, tempfile, subprocess, os, sys
root=pathlib.Path(__file__).resolve().parents[1]
original=pathlib.Path(sys.argv[1]).resolve() if len(sys.argv)>1 else root
sha=lambda p:hashlib.sha256(p.read_bytes()).hexdigest()
for ident in ('mipsle-softfloat','mips-softfloat','arm64'):
 with tempfile.TemporaryDirectory(dir=root) as temp:
  p=pathlib.Path(temp);opt=p/'opt';opt.mkdir()
  probe=p/'hardware-probe.sh';probe.write_text('#!/bin/sh\n[ "$1" != --package-id ] || echo '+ident+'\n')
  source=(root/'bootstrap-1.0.10.sh.in').read_text().replace('@PROBE_SHA@',sha(probe)).replace('@OLD_PROBE_SHA@','cee71505ac81cdd9e2892c524aed916be38dbed824b0f576bd037539668d0995').replace('@MANIFEST_SHA@',sha(original/'packages/manifest-1.0.10.tsv')).replace('/opt/',str(opt)+'/').replace('df -Pk /opt','df -Pk '+str(opt))
  source=source.replace('export LC_ALL=C', '''export LC_ALL=C
wget(){ case "$3" in */hardware-probe.sh) cp "$FIXTURE_PROBE" "$2";; *) cp "$FIXTURE_ROOT/${3#https://fixture.invalid/}" "$2";; esac; }
sh(){ if [ "$1" = install.sh ]; then sha256sum -c SHA256SUMS && cmp hardware-probe.sh "$FIXTURE_PROBE" && echo VERIFIED_REAL_ARCHIVE; else command sh "$@"; fi; }
''')
  script=p/'bootstrap.sh';script.write_text(source)
  r=subprocess.run(['sh',str(script),'https://fixture.invalid'],capture_output=True,text=True,env=dict(os.environ,FIXTURE_ROOT=str(original),FIXTURE_PROBE=str(probe)))
  assert r.returncode==0 and 'VERIFIED_REAL_ARCHIVE' in r.stdout,(ident,r.stdout,r.stderr)
  print(ident,'PASS unchanged archive + verified probe overlay')
