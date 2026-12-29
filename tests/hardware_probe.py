#!/usr/bin/env python3
import os, pathlib, struct, subprocess, tempfile, shutil
ROOT=pathlib.Path(__file__).parent.parent
SRC=(ROOT/'hardware-probe.sh').read_text()
BB=os.environ.get('VWARD_TEST_BUSYBOX') or shutil.which('busybox')
if not BB: raise SystemExit('Install BusyBox or set VWARD_TEST_BUSYBOX')
assert pathlib.Path(BB).is_file(), 'Set VWARD_TEST_BUSYBOX to verified BusyBox executable'

def elf(kind,fp=3):
 if kind=='arm64':
  b=bytearray(64); b[:7]=b'\x7fELF\x02\x01\x01'; struct.pack_into('<H',b,18,183);return b
 endian='<' if kind!='mips' else '>';b=bytearray(128)
 b[:7]=b'\x7fELF\x01'+(b'\x01' if endian=='<' else b'\x02')+b'\x01';struct.pack_into(endian+'H',b,18,8);struct.pack_into(endian+'I',b,36,0x70001000)
 if fp is not None:
  struct.pack_into(endian+'I',b,28,52);struct.pack_into(endian+'HH',b,42,32,1);struct.pack_into(endian+'II',b,52,0x70000003,84);struct.pack_into(endian+'I',b,68,24);b[91]=fp
 return b

def run(arch='mipsel-3.4',kind='mipsle',kernel='mips',fp=3,libc=True,pkg=True,configured=None,status=None,release='4.9-ndm-5',mode='--package-id',model='Viva (KN-1913)',hw_id='KN-1913',firmware='5.01.C.10.0-0',shell='sh',missing_mem=False,raw=None,od_failure=False,legacy_od=False,hex_failure=False):
 with tempfile.TemporaryDirectory() as t:
  p=pathlib.Path(t); opt=p/'opt'; proc=p/'proc'; bin=p/'bin'; (opt/'bin').mkdir(parents=True);(opt/'lib/opkg').mkdir(parents=True);proc.mkdir();bin.mkdir()
  # The real script reads actual synthetic ELF bytes with native/BusyBox od.
  # Only paths/command sources are substituted in the copied isolated fixture.
  (opt/'bin/opkg.elf').write_bytes(raw if raw is not None else elf(kind,fp)); a=arch if configured is None else configured
  cfg='arch all 1\narch noarch 1\n'+''.join('arch '+x+' 160\n' for x in a.split())
  def script(path,body):path.write_text('#!/bin/sh\n'+body);path.chmod(0o700)
  script(opt/'bin/opkg', 'printf %b '+repr(cfg)+'\n')
  def stanza(name,show):return 'Package: '+name+'\nVersion: 1.0\nStatus: install ok installed\n'+('Architecture: '+arch+'\n' if show else '')+'\n'
  (opt/'lib/opkg/status').write_text(status if status is not None else stanza('libc',libc)+stanza('opkg',pkg))
  script(bin/'uname','case "$1" in -m) echo '+kernel+';; -r) echo '+release+';; *) exit 1;; esac\n')
  script(bin/'df',"printf '%s\\n' 'Filesystem 1024-blocks Used Available Capacity Mounted on' '/dev/sda2 64000000 2000000 62000000 4% /opt'\n")
  script(p/'ndmc','[ "$2" = "show version" ] || exit 1\n'+"printf '%s\\n' "+' '.join(repr(x) for x in ['  release: '+firmware,'model: '+model,'hw_id: '+hw_id,'serial: NOT_EXPOSED'])+'\n')
  (proc/'meminfo').write_text('MemTotal: 254640 kB\n'+('' if missing_mem else 'MemAvailable: 24200 kB\n')+'SwapTotal: 1310712 kB\n');(proc/'mounts').write_text('/dev/sda2 '+str(opt)+' ext4 rw 0 0\n')
  (bin/'hexdump').symlink_to(BB)
  if shell=='ash':
   for app in ('awk','od','grep','cmp','readlink'):(bin/app).symlink_to(BB)
  sf=p/'probe.sh';sf.write_text(SRC.replace('export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin','export PATH='+str(bin)+':/bin:/usr/bin').replace('OPT=/opt','OPT='+str(opt)).replace('PROC=/proc','PROC='+str(proc)).replace('NDMC=/bin/ndmc','NDMC='+str(p/'ndmc')).replace('OPKG_ELF="$OPKG"','OPKG_ELF="$OPT/bin/opkg.elf"\nuname(){ '+str(bin/'uname')+' "$@"; }\ndf(){ '+str(bin/'df')+' "$@"; }'))
  if od_failure:
   text=sf.read_text().replace('mode=${1:---summary}', 'od(){ command od "$@"; return 1; }\nhexdump(){ return 1; }\nmode=${1:---summary}'); sf.write_text(text)
  if legacy_od:
   text=sf.read_text().replace('mode=${1:---summary}', 'od(){ echo "od: invalid option -- A" >&2; return 1; }\nmode=${1:---summary}');sf.write_text(text)
  if hex_failure:
   text=sf.read_text().replace('mode=${1:---summary}', 'hexdump(){ return 1; }\nmode=${1:---summary}');sf.write_text(text)
  return subprocess.run(([BB,'ash'] if shell=='ash' else ['sh'])+[str(sf),mode],capture_output=True,text=True)

cases=[({},'mipsle-softfloat'),({'arch':'mips-3.4','kind':'mips'},'mips-softfloat'),({'arch':'aarch64-3.10','kind':'arm64','kernel':'aarch64'},'arm64'),({'kernel':'mipsel'},'mipsle-softfloat'),({'libc':False},'mipsle-softfloat'),({'libc':False,'pkg':False},'mipsle-softfloat'),({'libc':False,'pkg':False,'arch':'aarch64-3.10','kind':'arm64','kernel':'aarch64'},'arm64'),({'fp':None},'mipsle-softfloat'),({'fp':None,'libc':False,'pkg':False},None),({'fp':1},None),({'kind':'mips'},None),({'kernel':'mipseb'},None),({'kernel':'x86_64'},None),({'release':'3.3.8'},None),({'arch':'aarch64-3.10','kind':'arm64','kernel':'aarch64','release':'3.9.9'},None),({'configured':'mips-3.4'},None),({'arch':'armv7-3.2'},None),({'libc':False,'pkg':False,'configured':'mipsel-3.4 mips-3.4'},None),({'raw':b'not elf'},None),({'od_failure':True},None),({'status':'Package: libc\nArchitecture: mipsel-3.4\nStatus: install ok installed\n\nPackage: libc\nArchitecture: mips-3.4\nStatus: install ok installed\n'},None),({'model':'','mode':'--summary'},None),({'arch':'mipsel-3.4','model':'Giga (NC-1013)','hw_id':'NC-1013','firmware':'5.02.C.2.0-0'},'mipsle-softfloat')]
for sh in ('sh','ash'):
 for args,expected in cases:
  r=run(**args,shell=sh)
  assert (r.returncode==0 and r.stdout==expected+'\n') if expected else (r.returncode!=0 and r.stdout==''),(sh,args,r.returncode,r.stdout,r.stderr)
 r=run(mode='--summary',shell=sh);assert r.returncode==0,r.stderr;out=dict(x.split('=',1) for x in r.stdout.splitlines());assert out['mem_total_kib']=='254640' and out['mem_available_kib']=='24200' and out['disk_free_kib']=='62000000' and out['disk_fs']=='ext4' and out['firmware']=='5.01.C.10.0-0' and 'NOT_EXPOSED' not in r.stdout,r.stdout
 r=run(mode='--summary',shell=sh,missing_mem=True);assert 'mem_available_kib=unknown' in r.stdout,r.stdout
 print(sh, len(cases)+2, 'PASS')
