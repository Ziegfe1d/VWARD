#!/usr/bin/env bash
# Host setup only: write one pinned decoder-independent gzip encoder into a new
# private directory. No root, package installation or router changes. Stdout:
# exact absolute path to the checked .so (usable as VWARD_V1_LIBDEFLATE).
set -euo pipefail
export LC_ALL=C
die() { printf 'FAIL: %s\n' "$*" >&2; exit 1; }
[[ $# = 1 && $1 = /* && ! -e $1 ]] || die 'usage: prepare-host-v1-gzip.sh NEW_ABSOLUTE_DIRECTORY'
[[ $(uname -s) = Linux && $(uname -m) = x86_64 ]] || die 'pinned dense encoder requires an amd64 Linux build host'
umask 077
mkdir -- "$1"
out=$(cd -- "$1" && pwd -P)
lib="$out/libdeflate-v1.so"
pin=1f21f19cb8406b030cdf01b598ff399e084618e53164b56c813d8c2cd6e88aca
sys=/usr/lib/x86_64-linux-gnu/libdeflate.so.0
if [[ -f $sys && $(sha256sum -- "$sys" | cut -d' ' -f1) = "$pin" ]]; then
    cp -- "$sys" "$lib"
else
    pkg="$out/libdeflate0_1.23-2_amd64.deb"
    curl --fail --silent --show-error --proto '=https' --connect-timeout 10 --max-time 60 --retry 2 \
        --output "$pkg" 'https://deb.debian.org/debian/pool/main/libd/libdeflate/libdeflate0_1.23-2_amd64.deb'
    printf '%s  %s\n' 5fe37fb79d53f5c91da6ba3ac4c1a8453e1f2b1ff0e0ea45189c5338bbfdbf82 "$pkg" | sha256sum --check --status
    # Extract just the verified member; no maintainer scripts are executed.
    dpkg-deb --fsys-tarfile "$pkg" | tar -xOf - ./usr/lib/x86_64-linux-gnu/libdeflate.so.0 > "$lib"
fi
printf '%s  %s\n' "$pin" "$lib" | sha256sum --check --status
printf '%s\n' "$lib"
