#!/bin/sh
# VWARD universal bootstrap. Release tooling substitutes the two SHA256 values.
set -e
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
export LC_ALL=C
umask 077
BASE=${1:-https://raw.githubusercontent.com/Ziegfe1d/VWARD/v1.0.0}
mkdir -p /opt/tmp
D=$(mktemp -d /opt/tmp/vward-install.XXXXXX)
trap 'rm -rf "$D"' EXIT
trap 'exit 1' HUP INT TERM
cd "$D"
wget -O hardware-probe.verified "$BASE/hardware-probe.sh"
echo '3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56  hardware-probe.verified' | sha256sum -c -
ID=$(sh hardware-probe.verified --package-id) || { echo 'Не удалось определить поддерживаемую архитектуру Entware.' >&2; exit 1; }
case "$ID" in mipsle-softfloat|mips-softfloat|arm64) ;; *) echo 'Архитектура не поддерживается.' >&2; exit 1;; esac
sh hardware-probe.verified
wget -O manifest.tsv "$BASE/packages/manifest-1.0.10.tsv"
echo 'eea1aa45df8a57ad18569b1b7862e88901ad3d8dab6d905f4603f7795fb23eb0  manifest.tsv' | sha256sum -c -
row=$(awk -v id="$ID" '
 NF!=5 || $1!~/^(mipsle-softfloat|mips-softfloat|arm64)$/ || length($2)!=64 || $2!~/^[0-9a-f]+$/ || $3!~/^[1-9][0-9]*$/ || $4!~/^[1-9][0-9]*$/ || $5!~/^[1-9][0-9]*$/ || $3>999999999 || $4>999999999 || $5>10 || seen[$1]++ {bad=1; next}
 $1==id {line=$0;n++}
 END {if(bad||n!=1)exit 1;print line}' manifest.tsv) || { echo 'Нет подтверждённого пакета для этой архитектуры.' >&2; exit 1; }
set -- $row
[ "$1" = "$ID" ] || exit 1
hash=$2; bytes=$3; unpacked=$4; parts=$5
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
  wget -O "part$n" "$BASE/packages/VWARD_1.0.10-$ID.tar.gz.part$n"
  cat "part$n" >> vward.tar.gz
  rm -f "part$n"
  n=$((n+1))
done
[ "$(wc -c < vward.tar.gz)" -eq "$bytes" ] || { echo 'Размер архива не совпадает.' >&2; exit 1; }
printf '%s  vward.tar.gz\n' "$hash" | sha256sum -c -
tar -xzf vward.tar.gz
[ "$(cat PACKAGE-ID)" = "$ID" ] || { echo 'Архив другой архитектуры.' >&2; exit 1; }
rm -f vward.tar.gz
# The immutable original 1.0.10 archives contain the pre-hotfix probe.
# Check every extracted payload before replacing only that exact script.
sha256sum -c SHA256SUMS
printf '%s  hardware-probe.sh\n' 'cee71505ac81cdd9e2892c524aed916be38dbed824b0f576bd037539668d0995' | sha256sum -c -
awk -v old='cee71505ac81cdd9e2892c524aed916be38dbed824b0f576bd037539668d0995' -v new='3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56' '
 $2=="hardware-probe.sh" {if(NF!=2||$1!=old||++seen!=1)exit 1;print new "  hardware-probe.sh";next}
 {print}
 END{if(seen!=1)exit 1}' SHA256SUMS > SHA256SUMS.new
mv hardware-probe.verified hardware-probe.sh
mv SHA256SUMS.new SHA256SUMS
printf '%s  hardware-probe.sh\n' '3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56' | sha256sum -c -
sh install.sh
