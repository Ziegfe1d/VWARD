"""Fresh/resumed install with exact installer shell, isolated mock executable, before/after fingerprints."""
import hashlib,pathlib,subprocess,tempfile,os,sys
D=pathlib.Path(sys.argv[1]).resolve();shell=[os.environ['VWARD_TEST_BUSYBOX'],'ash'] if os.environ.get('VWARD_TEST_BUSYBOX') else ['sh']
cases={'fresh':True,'preexisting-matching-vward':False,'preexisting-vward-and-xray':False,'partial-with-config':False,'foreign-vward':False,'foreign-xray':False,'solo-identical-xray':False,'wrong-abi':False,'bad-package':False,'setup-failure':False,'prepare-failure':False,'status-failure':False,'retired-marker':False}
for mode,want in cases.items():
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td); opt=p/'opt';pkg=p/'pkg';pkg.mkdir();(opt/'bin').mkdir(parents=True);(opt/'etc/init.d').mkdir(parents=True)
  c=opt/'etc/vward-v1/config.json';calls=p/'calls';calls.write_text('')
  binary='''#!/bin/sh
 echo "$*" >> "$CALLS"
 case "$1" in
 version) echo "VWARD 1.0.26";;
 components) echo all;;
 setup) [ "$MODE" != setup-failure ] || exit 98; printf '%s\\n' '{"country":"DE"}' > "${VWARD_CONFIG:-$CFG}";;
 start) echo started;;
 status) if [ "$MODE" = status-failure ]; then echo not-running; else echo "VWARD 1.0.26 | country=DE | server=fixture | VPN=true";fi;;
 ads) echo resumed;;
 esac
 '''
  v=opt/'bin/vward';x=opt/'bin/xray';i=opt/'etc/init.d/S95vward1'
  (pkg/'vward-linux').write_text(binary);(pkg/'vward-linux').chmod(0o755);(pkg/'xray').write_bytes(b'exact-xray');(pkg/'S95vward1').write_bytes((D/'S95vward1').read_bytes())
  (pkg/'PACKAGE-ID').write_text('arm64\n' if mode=='wrong-abi' else 'mipsle-softfloat\n');(pkg/'hardware-probe.sh').write_text('#!/bin/sh\necho mipsle-softfloat\n')
  (pkg/'router-prepare.sh').write_text('#!/bin/sh\necho prepare >> "$CALLS"\n[ "$MODE" != prepare-failure ]\n')
  (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','hardware-probe.sh','PACKAGE-ID','S95vward1','router-prepare.sh')))
  if mode=='bad-package':(pkg/'vward-linux').write_text(binary+'# tampered')
  if mode in ('preexisting-matching-vward','preexisting-vward-and-xray','partial-with-config','foreign-vward'):v.write_text(binary if mode!='foreign-vward' else binary.replace('1.0.26','2.0.0'));v.chmod(0o755)
  if mode in ('preexisting-vward-and-xray','partial-with-config','foreign-xray','solo-identical-xray'):x.write_bytes(b'wrong-xray' if mode=='foreign-xray' else b'exact-xray');x.chmod(0o755)
  if mode=='partial-with-config':c.parent.mkdir();c.write_text('{"country":"CUSTOM"}')
  if mode=='retired-marker':
   (c.parent/'retired').mkdir(parents=True);(c.parent/'retired/state').write_text('fixture marker')
  origv=v.read_bytes() if v.exists() else None;origx=x.read_bytes() if x.exists() else None;origc=c.read_bytes() if c.exists() else None
  script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(p/'runtime')+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0')
  (pkg/'install.sh').write_text(script)
  r=subprocess.run(shell+[str(pkg/'install.sh'),'--components','all'],capture_output=True,text=True,env=dict(os.environ,CALLS=str(calls),CFG=str(c),MODE=mode))
  assert (r.returncode==0)==want,(mode,r.stdout,r.stderr)
  if mode in ('foreign-vward','foreign-xray','solo-identical-xray','wrong-abi','bad-package','retired-marker'):
   assert (v.read_bytes() if v.exists() else None)==origv and (x.read_bytes() if x.exists() else None)==origx and not i.exists(),mode
   assert not any(y in calls.read_text().splitlines() for y in ('setup','prepare','start','ads resume'))
  if mode=='partial-with-config':assert c.read_bytes()==origc and 'setup' not in calls.read_text().splitlines()
  if want:assert c.exists() and i.read_bytes()==(pkg/'S95vward1').read_bytes() and 'ads on --install' in calls.read_text().splitlines()
  if mode=='setup-failure':assert not c.exists() and 'prepare' not in calls.read_text().splitlines()
  if mode=='prepare-failure':assert not i.exists() and 'start' not in calls.read_text().splitlines()
  if mode=='status-failure':assert 'ads resume' not in calls.read_text().splitlines()
  print(mode,'PASS',r.returncode)
print('CLEAN_MATRIX',len(cases),'PASS')
