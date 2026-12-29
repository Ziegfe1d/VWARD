#!/usr/bin/env python3
"""Actual bootstrap with synthetic remote archive, df and peak-copy contract."""
import pathlib,hashlib,tarfile,subprocess,tempfile,os,sys
D=pathlib.Path(sys.argv[1]).resolve(); expect_fixed=sys.argv[2]=='fixed'
sha=lambda b:hashlib.sha256(b).hexdigest()
shell=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
with tempfile.TemporaryDirectory() as td:
 d=pathlib.Path(td);remote=d/'remote'; (remote/'packages').mkdir(parents=True); opt=d/'opt';opt.mkdir();bin=d/'bin';bin.mkdir()
 probe=b'#!/bin/sh\n[ "$1" != --package-id ] || echo mipsle-softfloat\n'
 (remote/'hardware-probe.sh').write_bytes(probe); pkg=d/'pkg';pkg.mkdir();
 (pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
 old_probe=b'#!/bin/sh\nexit 1\n';(pkg/'hardware-probe.sh').write_bytes(old_probe);(pkg/'SHA256SUMS').write_text(sha(old_probe)+'  hardware-probe.sh\n')
 (pkg/'payload').write_bytes(b'A'*1024*1024)
 (pkg/'install.sh').write_text('#!/bin/sh\nif [ -e vward.tar.gz ]; then echo archive-present > "$RESULT"; else echo archive-removed > "$RESULT"; fi\n')
 archive=remote/'packages'/'VWARD_1.0.10-mipsle-softfloat.tar.gz.part0'
 with tarfile.open(archive,'w:gz') as f:
  for x in pkg.iterdir():f.add(x,arcname=x.name)
 a=archive.read_bytes();u=sum(x.stat().st_size for x in pkg.iterdir())
 manifest=f'mipsle-softfloat {sha(a)} {len(a)} {u} 1\n'.encode();(remote/'packages'/'manifest-1.0.10.tsv').write_bytes(manifest)
 oldneed=(max(len(a)*2,len(a)+u)+1023)//1024+128; newneed=(max(len(a)*2,len(a)+u,u*2)+1023)//1024+128
 assert oldneed<newneed
 source=(D/'bootstrap-1.0.10.sh.in').read_text().replace('@PROBE_SHA@',sha(probe)).replace('@OLD_PROBE_SHA@',sha(old_probe)).replace('@MANIFEST_SHA@',sha(manifest)).replace('/opt/',str(opt)+'/').replace('df -Pk /opt','df -Pk '+str(opt)).replace('export LC_ALL=C','export LC_ALL=C\nwget(){ cp "$MOCK_SOURCE/${3#https://fixture.invalid/}" "$2"; }\ndf(){ printf "Filesystem 1024-blocks Used Available Capacity Mounted on\\n/dev/test 999999 1 %s 1%% /opt\\n" "$MOCK_FREE"; }')
 script=d/'bootstrap.sh';script.write_text(source)
 def run(free):
  result=d/'result'; result.unlink(missing_ok=True)
  r=subprocess.run(shell+[str(script),'https://fixture.invalid'],text=True,capture_output=True,env=dict(os.environ,MOCK_SOURCE=str(remote),MOCK_FREE=str(free),RESULT=str(result)))
  assert not list((opt/'tmp').iterdir()),'scratch cleanup failed'
  return r,result.read_text().strip() if result.exists() else ''
 r,v=run(oldneed)
 assert (r.returncode!=0 and not v) if expect_fixed else (r.returncode==0 and v=='archive-present'),(r.stdout,r.stderr,v)
 print('Claimed old disk floor:', 'GREEN refuse before download/install' if expect_fixed else 'RED installs despite copy peak > free')
 r,v=run(newneed)
 assert r.returncode==0 and v==('archive-removed' if expect_fixed else 'archive-present'),(r.stdout,r.stderr,v)
 print('Corrected disk floor:', 'GREEN archive removed before installer' if expect_fixed else 'RED archive retained',newneed)
 r,v=run(oldneed-1);assert r.returncode!=0 and not v
 print('Lower disk refusal PASS')
