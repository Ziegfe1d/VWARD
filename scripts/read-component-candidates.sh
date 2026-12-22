#!/usr/bin/env bash
# Read versions from the exact per-file artifacts staged for the signed v2 feed.
set -euo pipefail
[ "$#" -eq 1 ] || exit 2
v2=$1
host=$(uname -m)
umask 077
probe_dir=$(mktemp -d)
trap 'rm -rf "$probe_dir"' EXIT
while IFS=$'\t' read -r target digest size mode owner; do
    [[ "$owner:$mode:$digest" =~ ^runtime:0755:[0-9a-f]{64}$ ]] || continue
    case "$target" in
        /opt/share/vward/dns-media/vward-dns-linux-amd64) arch=amd64; machine=x86_64; emulator=qemu-x86_64-static ;;
        /opt/share/vward/dns-media/vward-dns-linux-arm64) arch=arm64; machine=aarch64; emulator=qemu-aarch64-static ;;
        /opt/share/vward/dns-media/vward-dns-linux-mips) arch=mips; machine=none; emulator=qemu-mips-static ;;
        /opt/share/vward/dns-media/vward-dns-linux-mipsle) arch=mipsle; machine=none; emulator=qemu-mipsel-static ;;
        *) continue ;;
    esac
    artifact=$v2/files/$digest
    [[ "$size" =~ ^[1-9][0-9]{0,8}$ ]] && [ "$size" -le 67108864 ] || continue
    [ ! -L "$artifact" ] && [ -O "$artifact" ] && [ -x "$artifact" ] && [ -f "$artifact" ] || continue
    [ "$(wc -c < "$artifact" | tr -d '[:space:]')" = "$size" ] || continue
    # Observe the same bytes that passed validation, even if a staged path is
    # replaced in another process. The private copy is never a release output.
    snapshot=$probe_dir/executable
    install -m 0700 -- "$artifact" "$snapshot" &&
        [ "$(wc -c < "$snapshot" | tr -d '[:space:]')" = "$size" ] &&
        [ "$(sha256sum "$snapshot" | awk '{print $1}')" = "$digest" ] || continue
    run=()
    if [ "$host" != "$machine" ]; then
        command -v "$emulator" >/dev/null 2>&1 || continue
        run=("$emulator")
    fi
    (ulimit -f 1 && exec timeout 5 "${run[@]}" "$snapshot" version) > "$probe_dir/report" 2>/dev/null || continue
    report=$(cat "$probe_dir/report")
    [[ "$report" =~ ^vward-dns\ ((0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*))\ linux/"$arch"$ ]] || continue
    jq -cn --arg version "${BASH_REMATCH[1]}" --arg arch "$arch" --arg target "$target" --arg sha256 "$digest" \
        '{id:"vward-dns",version:$version,arch:$arch,target:$target,sha256:$sha256}'
done < "$v2/files.tsv" | jq -s 'sort_by(.id,.arch)'
