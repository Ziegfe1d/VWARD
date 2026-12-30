#!/usr/bin/env python3
"""Actual installer shell logic in temporary opt, fake verified package and runtime."""
import os,pathlib,subprocess,tempfile,hashlib
D=pathlib.Path(__file__).resolve().parents[1]
def fixture(selection,existing=None,running=False,enabled=False,failed='',want=0,foreign=False,interrupted=False):
 with tempfile.TemporaryDirectory() as td:
  p=pathlib.Path(td); opt=p/'opt'; rt=p/'runtime'; rt.mkdir(); pkg=p/'pkg';pkg.mkdir()
  for d in ('bin','etc/init.d','etc/vward-v1','share/vward-v1'):(opt/d).mkdir(parents=True,exist_ok=True)
  c=opt/'etc/vward-v1/config.json'; a=opt/'etc/vward-v1/ads/enabled';v=opt/'bin/vward';x=opt/'bin/xray';i=opt/'etc/init.d/S95vward1';h=opt/'share/vward-v1/hardware-probe.sh';calls=p/'calls';calls.write_text('');sock=rt/'control.sock'
  def exe(ver,marker):
   return f'''#!/bin/sh
# {marker}
echo "{marker}:$*" >> "$CALLS"
case "$1" in
version) echo "VWARD {ver}";;
components) cat "${{VWARD_CONFIG:-$CFG}}";;
setup) [ "$FAIL" != setup ] || exit 44; [ "$2" = "--components" ] || exit 89; printf "%s\\n" "$3" > "${{VWARD_CONFIG:-$CFG}}";;
start) [ "$FAIL" != vpn ] || exit 45; echo "{marker}" > "$SOCKET";;
stop) rm -f "$SOCKET";;
status) if [ -e "$SOCKET" ]; then echo "VWARD {ver} | fixture | VPN=true"; else echo "VWARD не запущен"; fi;;
ads) case "$2" in
check) [ "$FAIL" != ads-check ] || exit 46;;
fetch) [ "$FAIL" != ads-fetch ] || exit 47;;
on) [ "$FAIL" != ads-on ] || exit 48; mkdir -p "${{ADS%/*}}"; echo 1 > "$ADS";;
resume) [ "$FAIL" != ads-resume ] || exit 49;;
test) true;;
esac;;
esac
'''
  def put(f,data):
   f.write_bytes(data if isinstance(data,bytes) else data.encode());f.chmod(0o755)
  put(pkg/'vward-linux',exe('1.0.20','new'));put(pkg/'xray',b'exact-xray');put(pkg/'S95vward1',(D/'S95vward1').read_bytes());put(pkg/'hardware-probe.sh','#!/bin/sh\necho mipsle-softfloat\n');(pkg/'PACKAGE-ID').write_text('mipsle-softfloat\n')
  put(pkg/'router-prepare.sh','#!/bin/sh\necho "prepare:$*" >> "$CALLS"\n[ "$FAIL" != native-check ]\n')
  if existing:
   put(v,exe('1.0.18','old'));c.write_text(existing+'\n');put(i,'#!/bin/sh\n# old\n');put(h,'#!/bin/sh\n# old probe\n')
   if existing!='ads':put(x,b'exact-xray')
   if foreign: put(i,'#!/bin/sh\n# foreign init\n')
   if interrupted:(opt/'etc/vward-v1/.upgrade-backup.fixture').mkdir()
   if running:sock.write_text('old')
   if enabled:a.parent.mkdir();a.write_text('1')
  (pkg/'SHA256SUMS').write_text(''.join(hashlib.sha256((pkg/n).read_bytes()).hexdigest()+'  '+n+'\n' for n in ('vward-linux','xray','S95vward1','hardware-probe.sh','PACKAGE-ID','router-prepare.sh')))
  script=(D/'install.sh').read_text().replace('/opt/',str(opt)+'/').replace('/tmp/vward1/',str(rt)+'/').replace('[ "$(id -u)" = 0 ]','[ 1 = 1 ]').replace('sleep 35','sleep 0').replace('sleep 5','sleep 0').replace('sleep 1','sleep 0').replace('[ -S ','[ -e ').replace('[ ! -S ','[ ! -e ')
  script=script.replace('c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e',hashlib.sha256(b'#!/bin/sh\n# old\n').hexdigest()).replace('3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56',hashlib.sha256(b'#!/bin/sh\n# old probe\n').hexdigest())
  (pkg/'install.sh').write_text(script)
  env=dict(os.environ,CALLS=str(calls),CFG=str(c),SOCKET=str(sock),ADS=str(a),FAIL=failed)
  args=[] if selection is None else ['--components',selection]
  r=subprocess.run(['sh',str(pkg/'install.sh'),*args],stdin=subprocess.DEVNULL,capture_output=True,text=True,env=env)
  log=calls.read_text().splitlines();s=dict(rc=r.returncode,mode=c.read_text().strip() if c.exists() else None,xray=x.exists(),daemon=sock.exists(),ads=a.exists(),v=v.exists(),init=i.exists(),calls=log,stderr=r.stderr)
  assert (r.returncode==0)==(want==0),(selection,existing,failed,s,r.stdout)
  return s
def check(name,s,predicate):
 assert predicate(s),(name,s)
 print(name,'PASS',s,flush=True)
if __name__=='__main__':
 check('fresh-ads',fixture('ads'),lambda s:s['mode']=='ads' and not s['xray'] and not s['daemon'] and s['ads'] and not any('prepare' in x or ':start' in x for x in s['calls']))
 check('fresh-vpn',fixture('vpn'),lambda s:s['mode']=='vpn' and s['xray'] and s['daemon'] and not s['ads'] and not any(':ads ' in x for x in s['calls']))
 check('fresh-all',fixture('all'),lambda s:s['mode']=='all' and s['xray'] and s['daemon'] and s['ads'])
 check('fresh-no-tty',fixture(None,want=1),lambda s:not s['v'] and not s['init'] and not s['xray'] and s['mode'] is None)
 check('fresh-bad-arg',fixture('bad',want=1),lambda s:not s['v'] and not s['init'])
 check('setup-failed',fixture('vpn',failed='setup',want=1),lambda s:not s['v'] and not s['xray'] and s['mode'] is None)
 check('native-check-failed',fixture('vpn',failed='native-check',want=1),lambda s:not s['v'] and not s['xray'] and s['mode'] is None)
 check('ads-check-failed',fixture('ads',failed='ads-check',want=1),lambda s:not s['v'] and not s['init'] and s['mode'] is None)
 check('ads-fetch-failed',fixture('ads',failed='ads-fetch',want=1),lambda s:not s['v'] and not s['init'] and s['mode'] is None)
 check('ads-upgrade',fixture(None,existing='ads',enabled=True),lambda s:s['mode']=='ads' and not s['xray'] and not s['daemon'] and s['ads'] and 'new:ads resume' in s['calls'] and not any(':start' in x for x in s['calls']))
 check('vpn-stopped-upgrade',fixture(None,existing='vpn'),lambda s:s['mode']=='vpn' and not s['daemon'] and not any(':start' in x for x in s['calls']))
 check('full-active-upgrade',fixture(None,existing='all',running=True,enabled=True),lambda s:s['mode']=='all' and s['daemon'] and s['ads'] and 'new:ads resume' in s['calls'])
 check('interrupted-upgrade-hold',fixture(None,existing='all',running=True,interrupted=True,want=1),lambda s:s['daemon'] and not any('old:stop' in x or 'new:start' in x for x in s['calls']))
 check('foreign-init-hold',fixture(None,existing='all',running=True,foreign=True,want=1),lambda s:s['daemon'] and not any('old:stop' in x or 'new:start' in x for x in s['calls']))
 check('selection-change-hold',fixture('ads',existing='vpn',running=True,want=1),lambda s:s['mode']=='vpn' and s['daemon'] and not any('new:start' in x or 'old:stop' in x for x in s['calls']))
 print('COMPONENT_INSTALL 15/15')
