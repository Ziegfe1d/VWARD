#!/usr/bin/env python3
"""Verify exact local 1.0.27 manifest/archive via actual bootstrap against isolated staging. No real install."""
import pathlib,tempfile,subprocess,os
root=pathlib.Path(__file__).resolve().parents[1]
for ident in ('mipsle-softfloat','mips-softfloat','arm64'):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td); opt=p/'opt';opt.mkdir();
  source=(root/'bootstrap-1.0.27.sh').read_text().replace('/opt/',str(opt)+'/').replace('df -Pk /opt','df -Pk '+str(opt))
  source=source.replace('export LC_ALL=C', '''export LC_ALL=C
wget(){ cp "$FIXTURE_ROOT/${3#https://fixture.invalid/}" "$2"; }
sh(){
 if [ "$1" = hardware-probe.sh ]; then
   if [ "${2:-}" = --package-id ]; then echo "$FIXTURE_ARCH"; else echo "fixture hardware $FIXTURE_ARCH"; fi
 elif [ "$1" = install.sh ]; then
   sha256sum -c SHA256SUMS && [ "$(cat PACKAGE-ID)" = "$FIXTURE_ARCH" ] && [ "$2" = --components ] && [ "$3" = ads ] && echo VERIFIED_REAL_ARCHIVE
 else command sh "$@"; fi
}
''')
  script=p/'bootstrap.sh';script.write_text(source)
  r=subprocess.run(['sh',str(script),'https://fixture.invalid','--components','ads'],capture_output=True,env=dict(os.environ,FIXTURE_ROOT=str(root),FIXTURE_ARCH=ident),text=True,timeout=60)
  assert r.returncode==0 and 'VERIFIED_REAL_ARCHIVE' in r.stdout,(ident,r.stdout,r.stderr)
  print(ident,'PASS exact SHA manifest/archive/files + ADS flag')
