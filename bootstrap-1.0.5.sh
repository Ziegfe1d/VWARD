#!/bin/sh
set -e
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
umask 077
BASE=${1:-https://raw.githubusercontent.com/Ziegfe1d/VWARD/v1.0.0}
mkdir -p /opt/tmp
D=$(mktemp -d /opt/tmp/vward-install.XXXXXX)
trap 'rm -rf "$D"' EXIT
trap 'exit 1' HUP INT TERM
cd "$D"
for n in 0 1 2; do
  wget -O "part$n" "$BASE/packages/VWARD_1.0.5.tar.gz.part$n"
done
cat part0 part1 part2 > vward.tar.gz
echo '0a268d92e46ad4cc721c820f691667b513e0643e828f0f807ab890e0ee054698  vward.tar.gz' | sha256sum -c -
rm -f part0 part1 part2
tar -xzf vward.tar.gz
sh install.sh
