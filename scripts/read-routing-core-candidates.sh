#!/usr/bin/env bash
# Stage the exact pinned compressed core assets in the signed V2 content store.
set -euo pipefail
[ "$#" -eq 1 ] || exit 2
root=$(CDPATH= cd -- "$(dirname "$0")/.." && pwd)
store=$1
launcher=$root/components/runtime/init.d/S91vward-route-engine
version=$(sed -n 's/^CORE_PIN_VERSION=//p' "$launcher")
[[ "$version" =~ ^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$ ]] || exit 1
work=$(mktemp -d); trap 'rm -rf "$work"' EXIT
for arch in mipsle mips arm64; do
    src=$root/tools/vward-core/dist/vward-core-linux-$arch.gz
    [ -f "$src" ] && [ ! -L "$src" ] || exit 1
    gz_size=$(wc -c < "$src"); [ "$gz_size" -gt 0 ] && [ "$gz_size" -le 4194304 ] || exit 1
    gz_sha=$(sha256sum "$src" | awk '{print $1}')
    (ulimit -f 32768; gunzip -c "$src" > "$work/core") || exit 1
    raw_size=$(wc -c < "$work/core"); [ "$raw_size" -gt 0 ] && [ "$raw_size" -le 16777216 ] || exit 1
    raw_sha=$(sha256sum "$work/core" | awk '{print $1}')
    [ "$raw_sha" = "$(awk -v a="$arch" '$1==a")" && $2=="echo" && $4==";;" {print $3}' "$launcher")" ] || exit 1
    [ "$raw_sha" = "$(awk -v n="vward-core-linux-$arch" '$2==n{print $1}' "$root/tools/vward-core/SHA256SUMS")" ] || exit 1
    # Verify ELF class, byte order and machine before publishing the version
    # pin. Actual native execution is repeated on the target before staging.
    python3 - "$work/core" "$arch" <<'PY'
import sys
with open(sys.argv[1],'rb') as f: b=f.read(20)
arch=sys.argv[2]; expect={'arm64':(2,1,183),'mips':(1,2,8),'mipsle':(1,1,8)}[arch]
assert b[:4]==b'\x7fELF' and (b[4],b[5],int.from_bytes(b[18:20],'little' if b[5]==1 else 'big'))==expect
PY
    chmod 0755 "$work/core"
    case "$arch" in arm64) emulator=qemu-aarch64-static ;; mips) emulator=qemu-mips-static ;; mipsle) emulator=qemu-mipsel-static ;; esac
    # Mandatory when the release gate supplies emulators. Local unsigned
    # rehearsal can still verify ELF/pin; router always executes native version.
    if command -v "$emulator" >/dev/null 2>&1; then
        [ "$(timeout 8 "$emulator" "$work/core" version)" = "vward-core $version linux/$arch write=selftest,adaptive,list" ] || exit 1
    elif [ "${VWARD_RELEASE_REQUIRE_CORE_EMULATORS:-0}" = 1 ]; then exit 1; fi
    cp "$src" "$store/$gz_sha"
    [ "$(sha256sum "$store/$gz_sha" | awk '{print $1}')" = "$gz_sha" ] || exit 1
    jq -cn --arg arch "$arch" --arg version "$version" --arg gz_sha256 "$gz_sha" --argjson gz_size "$gz_size" --arg raw_sha256 "$raw_sha" --argjson raw_size "$raw_size" '{arch:$arch,version:$version,gz_sha256:$gz_sha256,gz_size:$gz_size,raw_sha256:$raw_sha256,raw_size:$raw_size}'
done | jq -se 'select(length==3)'
