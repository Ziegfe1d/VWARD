#!/bin/sh
# VWARD 1.0.0 — предварительная установка только после чистого Entware.
set -e
[ -d /opt/bin ] && [ -d /opt/etc/init.d ] || { echo 'Сначала установите Entware'; exit 1; }
BASE=${1:-https://raw.githubusercontent.com/Ziegfe1d/VWARD/v1.0.0}
mkdir -p /opt/tmp
D=$(mktemp -d /opt/tmp/vward1-install.XXXXXX)
trap 'rm -rf "$D"' EXIT
cd "$D"
for n in 0 1; do
  wget -O "part$n" "$BASE/packages/VWARD_1.0.0.tar.gz.part$n"
done
cat part0 part1 > vward.tar.gz
printf '%s  %s\n' 1e009ef9e7384bd2b6aec903c29249f22723380bff4992299beb9d185487c8f4 vward.tar.gz | sha256sum -c -
rm -f part0 part1
tar -xzf vward.tar.gz
sh install.sh
