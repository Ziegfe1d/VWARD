#!/bin/sh
# VWARD: read-only package selection and hardware inventory, no runtime changes.
set -eu
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
export LC_ALL=C
OPT=/opt
PROC=/proc
NDMC=/bin/ndmc
OPKG="$OPT/bin/opkg"
OPKG_ELF="$OPKG"
mode=${1:---summary}
case "$mode" in --package-id|--summary) [ "$#" -le 1 ] || exit 2;; *) echo 'Usage: hardware-probe.sh [--package-id|--summary]' >&2; exit 2;; esac
fail(){ printf 'VWARD hardware: %s\n' "$*" >&2; exit 1; }
[ -x "$OPKG" ] && [ -f "$OPKG_ELF" ] || fail 'Entware opkg unavailable'
# Read actual ELF identification and, where present, MIPS ABI flags. No readelf dependency.
# Limit the read to 4096 bytes; missing/late flags are unknown, never assumed soft.
if ! header=$(od -An -v -tu1 -N 4096 "$OPKG_ELF" 2>/dev/null); then
 # Some Keenetic BusyBox builds only provide the legacy od applet.
 header=$(hexdump -n 4096 -v -e '1/1 "%u "' "$OPKG_ELF" 2>/dev/null) || fail 'Entware ELF read failed'
fi
elf=$(printf '%s\n' "$header" | awk '
 function u(o,n,  i,v,mul) {v=0;mul=1; if(o+n>N)return -1; for(i=0;i<n;i++) if(e==1){v+=b[o+i]*mul;mul*=256}else v=v*256+b[o+i]; return v}
 {for(i=1;i<=NF;i++) {if($i!~/^[0-9]+$/||$i>255){bad=1;next}; b[N++]=$i+0}}
 END {
  if(bad||N<52||b[0]!=127||b[1]!=69||b[2]!=76||b[3]!=70||b[6]!=1) exit 1
  e=b[5];c=b[4]; if(e!=1&&e!=2)exit 1;m=u(18,2)
  if(c==2&&e==1&&m==183&&N>=64){print "arm64";exit}
  if(c!=1||m!=8)exit 1
  f=u(36,4);if(int(f/32)%2||int(f/4096)%16>1)exit 1 # N32/other ABI not o32
  s=e==1?"mipsle":"mips";a="unknown"
  p=u(28,4);z=u(42,2);n=u(44,2)
  if(p>=52&&z==32&&n>0&&n<=128&&p+z*n<=N) for(i=0;i<n;i++) {
    h=p+i*z;if(u(h,4)!=1879048195)continue # PT_MIPS_ABIFLAGS
    if(found++)exit 1
    o=u(h+4,4);l=u(h+16,4)
    if(o>=0&&l>=8&&o+8<=N&&u(o,2)==0){fp=b[o+7]; if(fp==3)a="soft";else if(fp!=0)a="hard"}
  }
  print s "-" a
 }') || fail 'Unsupported/invalid Entware ELF'
kernel_arch=$(uname -m) || fail 'kernel architecture unavailable'
kernel_release=$(uname -r) || fail 'kernel release unavailable'
case "$kernel_arch" in mips|mipsel|mipseb|aarch64|arm64) ;; *) fail 'Unsupported kernel architecture';; esac
case "$kernel_release" in ''|*[!0-9A-Za-z._+-]*) fail 'Unknown kernel release';; esac
# The installed package database, not feed priorities, identifies Entware ABI.
# Accept the documented installed state, including hold. Refuse duplicate records.
status_file=
for f in "$OPT/lib/opkg/status" "$OPT/var/lib/opkg/status"; do
 [ -r "$f" ] || continue
 if [ -n "$status_file" ] && ! cmp -s "$status_file" "$f"; then fail 'Conflicting opkg status databases'; fi
 status_file=$f
done
[ -n "$status_file" ] || fail 'Entware installed package database unavailable'
metadata=$(awk '
 BEGIN{RS="";FS="\n"}
 {
  p=a=s=""; pn=an=sn=tracked=0
  for(i=1;i<=NF;i++) {
   if($i~/^Package: /){p=substr($i,10);pn++;if(p=="libc"||p=="opkg")tracked=1}
   if($i~/^Architecture: /){a=substr($i,15);an++}
   if($i~/^Status: /){s=substr($i,9);sn++}
  }
  if(tracked){
   if(pn!=1||an>1||sn!=1||s!~/^[a-z-]+ [a-z-]+ installed$/||seen[p]++)bad=1
   if(a!=""&&a!~/^[A-Za-z0-9._-]+$/)bad=1
   arch[p]=a
  }
 }
 END{if(bad)exit 1;print (arch["libc"]==""?"unknown":arch["libc"]), (arch["opkg"]==""?"unknown":arch["opkg"])}' "$status_file") || fail 'Invalid installed package metadata'
set -- $metadata
[ "$#" -eq 2 ] || fail 'Invalid architecture metadata'
libc=$1; pkg_opkg=$2
if [ "$libc" != unknown ] && [ "$pkg_opkg" != unknown ] && [ "$libc" != "$pkg_opkg" ]; then fail 'Conflicting installed architectures'; fi
arches=$("$OPKG" print-architecture 2>/dev/null) || fail 'opkg architecture discovery failed'
configured=$(printf '%s\n' "$arches" | awk '$1=="arch" && NF==3 && $3~/^[0-9]+$/ && $2!="all" && $2!="noarch" {if(!seen[$2]++) print $2}')
arch=$libc
[ "$arch" != unknown ] || arch=$pkg_opkg
if [ "$arch" = unknown ]; then
 # Only a single official target plus actual ABI evidence can recover missing metadata.
 case "$configured" in mipsel-3.4|mips-3.4|aarch64-3.10) arch=$configured;; *) fail 'Installed architecture unknown or ambiguous';; esac
 case "$elf" in mipsle-soft|mips-soft|arm64) ;; *) fail 'No verified ABI fallback';; esac
fi
printf '%s\n' "$configured" | grep -Fxq "$arch" || fail 'Installed ABI not configured in opkg'
case "$arch:$elf:$kernel_arch" in
 mipsel-3.4:mipsle-soft:mips|mipsel-3.4:mipsle-soft:mipsel|mipsel-3.4:mipsle-unknown:mips|mipsel-3.4:mipsle-unknown:mipsel) package_id=mipsle-softfloat; min=4;;
 mips-3.4:mips-soft:mips|mips-3.4:mips-soft:mipseb|mips-3.4:mips-unknown:mips|mips-3.4:mips-unknown:mipseb) package_id=mips-softfloat; min=4;;
 aarch64-3.10:arm64:aarch64|aarch64-3.10:arm64:arm64) package_id=arm64; min=10;;
 *) fail 'Unsupported or inconsistent kernel/Entware/ELF ABI';;
esac
printf '%s\n' "$kernel_release" | awk -F '[.-]' -v min="$min" '$1~/^[0-9]+$/&&$2~/^[0-9]+$/&&($1>3||($1==3&&$2>=min)){ok=1} END{exit !ok}' || fail 'Kernel below Entware target floor'
# Native metadata contains no credentials in these three selected fields. Never print raw output.
[ -x "$NDMC" ] || fail 'Keenetic command interface unavailable'
native=$("$NDMC" -c 'show version' 2>/dev/null) || fail 'Keenetic version unavailable'
# Do not accept conflicting duplicate properties; only safe bounded text.
native_field(){ printf '%s\n' "$native" | awk -v k="$1" '
 {line=$0; sub(/^[[:space:]]*/,"",line); if(index(line,k ":")==1){v=substr(line,length(k)+2);sub(/^[[:space:]]*/,"",v);sub(/[[:space:]]*$/, "",v); if(v!~/^[A-Za-z0-9 .()+_-]+$/||length(v)>100||(seen&&v!=out))bad=1;out=v;seen=1}}
 END{if(bad||!seen)exit 1;print out}' ; }
model=$(native_field model) || fail 'Router model unavailable'
hw_id=$(native_field hw_id) || fail 'Router hardware ID unavailable'
firmware=$(native_field release) || fail 'Router firmware unavailable'
case "$hw_id" in KN-[0-9]*|NC-[0-9]*|NAP-[0-9]*) ;; *) fail 'Unknown router hardware ID';; esac
case "$firmware" in [0-9]*.[0-9]*.*) ;; *) fail 'Invalid firmware version';; esac
if [ "$mode" = --package-id ]; then printf '%s\n' "$package_id"; exit 0; fi
printf 'package_id=%s\nentware_arch=%s\nelf_abi=%s\nkernel_arch=%s\nkernel_release=%s\nmodel=%s\nhw_id=%s\nfirmware=%s\n' "$package_id" "$arch" "$elf" "$kernel_arch" "$kernel_release" "$model" "$hw_id" "$firmware"
# MemAvailable may not exist on a legacy kernel; never substitute MemFree or invent tiers.
awk '/^MemTotal:/{if($2~/^[0-9]+$/&&$3=="kB")t=$2} /^MemAvailable:/{if($2~/^[0-9]+$/&&$3=="kB")a=$2} /^SwapTotal:/{if($2~/^[0-9]+$/&&$3=="kB")s=$2} END{print "mem_total_kib="(t==""?"unknown":t);print "mem_available_kib="(a==""?"unknown":a);print "swap_total_kib="(s==""?"unknown":s)}' "$PROC/meminfo" 2>/dev/null || printf 'mem_total_kib=unknown\nmem_available_kib=unknown\nswap_total_kib=unknown\n'
disk=$(df -Pk "$OPT" 2>/dev/null | awk 'NR==2&&NF>=6&&$2~/^[0-9]+$/&&$4~/^[0-9]+$/{print $2,$4}') || disk=
set -- $disk
printf 'disk_total_kib=%s\ndisk_free_kib=%s\n' "${1:-unknown}" "${2:-unknown}"
resolved=$(readlink -f "$OPT" 2>/dev/null) || resolved=
fs=$(awk -v path="$resolved" 'path!=""&&($2=="/"||$2==path||index(path,$2 "/")==1){if(length($2)>n){n=length($2);fs=$3}} END{if(fs~/^[A-Za-z0-9._+-]+$/)print fs}' "$PROC/mounts" 2>/dev/null) || fs=
printf 'disk_fs=%s\n' "${fs:-unknown}"
