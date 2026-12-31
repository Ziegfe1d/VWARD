#!/bin/sh
# VWARD universal bootstrap. Release tooling substitutes the two SHA256 values.
set -e
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
export LC_ALL=C
umask 077
BASE=https://raw.githubusercontent.com/Ziegfe1d/VWARD/v1.0.0
if [ "$#" -gt 0 ] && [ "$1" != --components ] && [ "$1" != --reinstall ];then BASE=$1;shift;fi
# Installer validates both option pairs; reject other flags before downloading.
case "$#" in 0|2|4) ;; *) exit 1;;esac
for arg in "$@";do case "$arg" in --components|--reinstall|all|vpn|ads|fresh|restore|recover) ;; *) exit 1;;esac;done
mkdir -p /opt/tmp
D=$(mktemp -d /opt/tmp/vward-install.XXXXXX)
trap 'rm -rf "$D"' EXIT
trap 'exit 1' HUP INT TERM
cd "$D"
wget -O hardware-probe.sh "$BASE/hardware-probe.sh"
echo '3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56  hardware-probe.sh' | sha256sum -c -
ID=$(sh hardware-probe.sh --package-id) || { echo 'Не удалось определить поддерживаемую архитектуру Entware.' >&2; exit 1; }
case "$ID" in mipsle-softfloat|mips-softfloat|arm64) ;; *) echo 'Архитектура не поддерживается.' >&2; exit 1;; esac
sh hardware-probe.sh
wget -O manifest.tsv "$BASE/packages/manifest-1.0.27.tsv"
echo '3e62de90d220d92b0b808b961ae2e5f634b9e7d23f668363e5fd8d89fd686188  manifest.tsv' | sha256sum -c -
row=$(awk -v id="$ID" '
 NF!=5 || $1!~/^(mipsle-softfloat|mips-softfloat|arm64)$/ || length($2)!=64 || $2!~/^[0-9a-f]+$/ || $3!~/^[1-9][0-9]*$/ || $4!~/^[1-9][0-9]*$/ || $5!~/^[1-9][0-9]*$/ || $3>999999999 || $4>999999999 || $5>10 || seen[$1]++ {bad=1; next}
 $1==id {line=$1" "$2" "$3" "$4" "$5;n++}
 END {if(bad||n!=1)exit 1;print line}' manifest.tsv) || { echo 'Нет подтверждённого пакета для этой архитектуры.' >&2; exit 1; }
IFS=' ' read -r package hash bytes unpacked parts <<EOF
$row
EOF
[ "$package" = "$ID" ] || exit 1
# Download may hold all parts plus their archive; extraction holds archive plus files.
# install.sh copies package executables/config support to /opt, allocating new files.
# After extraction remove the archive, and bound the install peak by two unpacked copies.
need=$((bytes * 2))
[ "$((bytes + unpacked))" -le "$need" ] || need=$((bytes + unpacked))
[ "$((unpacked * 2))" -le "$need" ] || need=$((unpacked * 2))
need=$(((need + 1023) / 1024 + 128))
free=$(df -Pk /opt | awk 'NR==2 && $4~/^[0-9]+$/ {print $4}')
[ -n "$free" ] && [ "$free" -ge "$need" ] || { echo 'Недостаточно места в Entware для выбранного пакета.' >&2; exit 1; }
: > vward.tar.gz
n=0
while [ "$n" -lt "$parts" ]; do
  wget -O "part$n" "$BASE/packages/VWARD_1.0.27-$ID.tar.gz.part$n"
  cat "part$n" >> vward.tar.gz
  rm -f "part$n"
  n=$((n+1))
done
[ "$(wc -c < vward.tar.gz)" -eq "$bytes" ] || { echo 'Размер архива не совпадает.' >&2; exit 1; }
printf '%s  vward.tar.gz\n' "$hash" | sha256sum -c -
tar -xzf vward.tar.gz
[ "$(cat PACKAGE-ID)" = "$ID" ] || { echo 'Архив другой архитектуры.' >&2; exit 1; }
rm -f vward.tar.gz
sh install.sh "$@"
