#!/usr/bin/env python3
"""Build deterministic local packages from verified 1.0.19 Xray and staged 1.0.27 binaries. No publication."""
import pathlib,hashlib,tarfile,gzip,io,os
root=pathlib.Path(__file__).resolve().parents[1]; out=root/'packages'; out.mkdir(exist_ok=True)
inputs=pathlib.Path(os.environ.get('VWARD_PACKAGE_INPUTS', str(root.parent/'vward-120-package-inputs')))
sha=lambda p: hashlib.sha256(p.read_bytes()).hexdigest()
files=['S95vward1','XRAY-LICENSE','ADGUARD-DNSPROXY-LICENSE','MIEKG-DNS-LICENSE','install.sh','router-prepare.sh','config.example.json','README.md','hardware-probe.sh','THIRD_PARTY_LICENSES.txt','THIRD_PARTY_NOTICES.md','third_party/README.md','third_party/dnsproxy-vward.patch','docs/arch-assets.json','third_party/golibs/LICENSE']
files.extend(['CHANGELOG.md','SECURITY.md','docs/BEGINNER.md','docs/INSTALL-CURRENT.md','docs/COMMANDS.md','docs/OPERATIONS.md','docs/ROADMAP.md','docs/ADS-PROFILES.md','docs/1.0.20-COMPONENT-LIFECYCLE.md','docs/1.0.20-VPN-SETUP.md','docs/1.0.21-ADS-TYPES-AND-AUTO.md'])
if (root/'LICENSE').is_file():files.append('LICENSE')
rows=[]
for ident,arch in [('mipsle-softfloat','mipsle'),('mips-softfloat','mips'),('arm64','arm64')]:
 data={'vward-linux':(pathlib.Path('/tmp')/f'vward-127-release-{arch}').read_bytes(),'xray':(inputs/ident/'xray').read_bytes()}
 for f in files:data[f]=(root/f).read_bytes()
 data['PACKAGE-ID']=(ident+'\n').encode()
 data['SHA256SUMS']=''.join(hashlib.sha256(b).hexdigest()+'  '+n+'\n' for n,b in data.items()).encode()
 arc=pathlib.Path('/tmp')/f'VWARD_1.0.27-{ident}.tar.gz'
 with open(arc,'wb') as fh:
  with gzip.GzipFile(filename='',mode='wb',fileobj=fh,mtime=0,compresslevel=9) as g:
   with tarfile.open(fileobj=g,mode='w|',format=tarfile.GNU_FORMAT) as t:
    for n,b in data.items():
     i=tarfile.TarInfo(n);i.size=len(b);i.mode=0o755 if n in ('vward-linux','xray','S95vward1','install.sh','router-prepare.sh','hardware-probe.sh') else 0o644;i.mtime=0;t.addfile(i,io.BytesIO(b))
 with tarfile.open(arc,'r:gz') as t:assert all(t.extractfile(n).read()==b for n,b in data.items())
 with open(arc,'rb') as f:
  n=0
  while chunk:=f.read(7340032):
   (out/f'{arc.name}.part{n}').write_bytes(chunk);n+=1
 for p in out.glob(arc.name+'.part*'):
  if int(p.name.rsplit('part',1)[1])>=n:p.unlink()
 rows.append(f'{ident}\t{sha(arc)}\t{arc.stat().st_size}\t{sum(map(len,data.values()))}\t{n}')
 print(ident,arc.stat().st_size,n,sha(arc),flush=True)
manifest=out/'manifest-1.0.27.tsv';manifest.write_text('\n'.join(rows)+'\n')
s=(root/'bootstrap-1.0.27.sh.in').read_text().replace('@PROBE_SHA@',sha(root/'hardware-probe.sh')).replace('@MANIFEST_SHA@',sha(manifest));assert '@PROBE_SHA@' not in s and '@MANIFEST_SHA@' not in s
p=root/'bootstrap-1.0.27.sh';p.write_text(s);p.chmod(0o755)
print('manifest',sha(manifest),'bootstrap',sha(p),flush=True)

# Root checksums describe the publishable immutable files, not complete tarballs
# or historical manifests. Each assembled tarball is validated by its TSV row.
assets=[root/'LICENSE',root/'hardware-probe.sh',p,manifest]
assets.extend(sorted(out.glob('VWARD_1.0.27-*.tar.gz.part*')))
assets.extend(sorted((root/'sources').glob('Xray-*-covered-source.zip')))
assert all(x.is_file() for x in assets)
(root/'SHA256SUMS').write_text(''.join(f'{sha(x)}  {x.relative_to(root)}\n' for x in assets))
