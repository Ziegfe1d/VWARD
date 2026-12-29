#!/usr/bin/env python3
"""Exercise the universal bootstrap with actual shell, SHA and tar; simulated hardware/network."""
import hashlib, os, pathlib, subprocess, tempfile, tarfile
root=pathlib.Path(__file__).resolve().parents[1]
sha=lambda b:hashlib.sha256(b).hexdigest()
IDS=('mipsle-softfloat','mips-softfloat','arm64')
for mode in ('mipsle-softfloat','mips-softfloat','arm64','unknown','bad-probe','bad-manifest','bad-part','wrong-length','low-disk','bad-inner-probe'):
 with tempfile.TemporaryDirectory() as d:
  d=pathlib.Path(d); source=d/'remote'; (source/'packages').mkdir(parents=True); opt=d/'opt'; opt.mkdir(); bin=d/'bin';bin.mkdir(); calls=d/'calls';calls.write_text('')
  probe=b'#!/bin/sh\ncase "$1" in --package-id) case "$MOCK_ID" in mipsle-softfloat|mips-softfloat|arm64) echo "$MOCK_ID";; *) exit 1;; esac;; *) echo model=fixture;;esac\n'
  (source/'hardware-probe.sh').write_bytes(probe); rows=[]
  for ident in IDS:
   pkg=d/ident;pkg.mkdir();(pkg/'PACKAGE-ID').write_text(ident+'\n');(pkg/'install.sh').write_text('#!/bin/sh\nset -e\nsha256sum -c SHA256SUMS\ncmp hardware-probe.sh "$MOCK_SOURCE/hardware-probe.sh"\ncat PACKAGE-ID > "$MOCK_INSTALLED"\n')
   old_probe=b'#!/bin/sh\nexit 1\n';(pkg/'hardware-probe.sh').write_bytes(old_probe if mode!='bad-inner-probe' else b'tampered')
   (pkg/'SHA256SUMS').write_text(sha(old_probe)+'  hardware-probe.sh\n')
   archive=source/'packages'/f'VWARD_1.0.10-{ident}.tar.gz';
   with tarfile.open(archive,'w:gz') as f:
    for x in pkg.iterdir():f.add(x,arcname=x.name)
   b=archive.read_bytes(); archive.unlink(); (source/'packages'/f'VWARD_1.0.10-{ident}.tar.gz.part0').write_bytes(b); rows.append(f'{ident} {sha(b)} {len(b)} 4096 1')
  manifest=('\n'.join(rows)+'\n').encode(); (source/'packages'/'manifest-1.0.10.tsv').write_bytes(manifest)
  text=(root/'bootstrap-1.0.10.sh.in').read_text().replace('@PROBE_SHA@',sha(probe)).replace('@OLD_PROBE_SHA@',sha(old_probe)).replace('@MANIFEST_SHA@',sha(manifest)).replace('PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin','PATH='+str(bin)+':/usr/bin:/bin').replace('/opt/',str(opt)+'/').replace('df -Pk /opt','df -Pk '+str(opt))
  text=text.replace('export LC_ALL=C', 'export LC_ALL=C\nwget(){ '+str(bin/'wget')+' \"$@\"; }\ndf(){ '+str(bin/'df')+' \"$@\"; }')
  script=d/'bootstrap.sh';script.write_text(text)
  wget=bin/'wget';wget.write_text('#!/bin/sh\nprintf "%s\\n" "$3" >> "$MOCK_CALLS"\ncp "$MOCK_SOURCE/${3#https://fixture.invalid/}" "$2"\n');wget.chmod(0o755)
  df=bin/'df';df.write_text('#!/bin/sh\nif [ "$MOCK_LOW" = yes ]; then printf "Filesystem 1024-blocks Used Available Capacity Mounted on\\n/dev/test 1 1 0 100%% /opt\\n"; else exec /bin/df "$@"; fi\n');df.chmod(0o755)
  if mode=='bad-probe':(source/'hardware-probe.sh').write_bytes(probe+b'#tampered')
  if mode=='bad-manifest':(source/'packages'/'manifest-1.0.10.tsv').write_bytes(manifest+b'bad\n')
  if mode=='bad-part':f=source/'packages'/'VWARD_1.0.10-mipsle-softfloat.tar.gz.part0';f.write_bytes(f.read_bytes()[:-1]+b'x')
  if mode=='wrong-length':f=source/'packages'/'VWARD_1.0.10-mipsle-softfloat.tar.gz.part0';f.write_bytes(f.read_bytes()+b'x')
  env=dict(os.environ,MOCK_ID=mode if mode in IDS+('unknown',) else 'mipsle-softfloat',MOCK_CALLS=str(calls),MOCK_SOURCE=str(source),MOCK_LOW='yes' if mode=='low-disk' else 'no',MOCK_INSTALLED=str(d/'installed'))
  shell=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
  result=subprocess.run(shell+[str(script),'https://fixture.invalid'],text=True,capture_output=True,env=env)
  if mode in IDS:assert result.returncode==0 and (d/'installed').read_text().strip()==mode,(mode,result.stdout,result.stderr)
  else:assert result.returncode!=0 and not (d/'installed').exists(),(mode,result.stdout,result.stderr)
  requested=calls.read_text();
  if mode in ('unknown','bad-probe','bad-manifest','low-disk'):assert '.part' not in requested,(mode,requested)
  print(mode,'PASS')
print('BOOTSTRAP_PLATFORM=10/10')
