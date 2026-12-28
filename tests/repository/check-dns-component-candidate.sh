#!/bin/sh
set -eu
cd "$(dirname "$0")/../.."
d=$(mktemp -d)
trap 'rm -rf "$d"' EXIT
mkdir "$d/files"
cat > "$d/artifact" <<'ART'
#!/bin/sh
[ "$1" = version ] || exit 1
printf '%s\n' 'vward-dns 0.1.0 linux/amd64'
ART
digest=$(sha256sum "$d/artifact" | awk '{print $1}')
cp "$d/artifact" "$d/files/$digest"
chmod +x "$d/files/$digest"
target=/opt/share/vward/dns-media/vward-dns-linux-amd64
printf '%s\t%s\t%s\t0755\truntime\n' "$target" "$digest" "$(wc -c < "$d/artifact")" > "$d/files.tsv"
if [ "$(uname -m)" = x86_64 ]; then
    bash scripts/read-component-candidates.sh "$d" | jq -e --arg h "$digest" --arg t "$target" 'length == 1 and .[0] == {id:"vward-dns",version:"0.1.0",arch:"amd64",target:$t,sha256:$h}' >/dev/null
    component_candidates=$(bash scripts/read-component-candidates.sh "$d")
    jq --arg target "$target" --arg digest "$digest" --argjson candidates "$component_candidates" \
        '.signed.files = [{target:$target,sha256:$digest,size:1,mode:"0755",component:"runtime"}]
         | .signed.component_candidates = $candidates' updates/dev/v2/manifest.json > "$d/valid.json"

    . ./components/update-engine/vward-update-common-base.sh
    . ./components/update-engine/vward-update-delta.sh
    max_unpacked_size=20000000
    vu_manifest_validate_v2 "$d/valid.json"
    jq 'del(.signed.component_candidates)' "$d/valid.json" > "$d/legacy.json"
    vu_manifest_validate_v2 "$d/legacy.json"
    jq --arg floor "$VU_CORE_DELIVERY_ENGINE_FLOOR" ' .signed.min_updater_version = $floor | del(.signed.routing_core) ' "$d/valid.json" > "$d/core-missing.json"
    if vu_manifest_validate_v2 "$d/core-missing.json"; then echo "Accepted missing routing_core at required engine floor" >&2; exit 1; fi
    # Pending state is written only after native signature/policy validation.
    pending="$d/valid.json"
    vu_pending_get() { printf '%s\n' "$expected"; }
    vu_signed_hash() { sha256sum "$1" | awk '{print $1}'; }
    vu_dns_arch() { printf '%s\n' amd64; }
    expected=$(vu_signed_hash "$pending")
    vu_dns_pending_candidate "$pending" | jq -e --arg h "$expected" '.manifest_hash == $h and .version == "0.1.0"' >/dev/null
    vu_dns_pending_candidate "$pending" "$expected" >/dev/null
    if vu_dns_pending_candidate "$pending" "$(printf '%064d' 0)" >/dev/null; then
        echo 'Accepted a stale confirmation' >&2
        exit 1
    fi
    if vu_dns_pending_candidate "$d/legacy.json" "$expected" >/dev/null; then
        echo 'Accepted replaced pending manifest' >&2
        exit 1
    fi
    for mutation in \
        '.signed.component_candidates |= . + .' \
        '.signed.component_candidates[0].sha256 = ("0" * 64)' \
        '.signed.component_candidates[0].arch = "mipsle"' \
        '.signed.component_candidates[0].version = "01.2.3"' \
        '.signed.component_candidates[0].target = "/opt/bin/foreign"' \
        '.signed.files[0].component = "console"' \
        '.signed.component_candidates[0].url = "https://example.invalid"' \
        '.signed.component_candidates = []'; do
        jq "$mutation" "$d/valid.json" > "$d/invalid.json"
        if vu_manifest_validate_v2 "$d/invalid.json"; then
            printf 'Unexpectedly accepted: %s\n' "$mutation" >&2
            exit 1
        fi
    done
    # Only the actual owned artifact of the declared size may be observed.
    mv "$d/files/$digest" "$d/real"
    ln -s "$d/real" "$d/files/$digest"
    bash scripts/read-component-candidates.sh "$d" | jq -e '. == []' >/dev/null
    rm "$d/files/$digest"
    mv "$d/real" "$d/files/$digest"
    cp "$d/files.tsv" "$d/real.tsv"
    printf '%s\t%s\t1\t0755\truntime\n' "$target" "$digest" > "$d/files.tsv"
    bash scripts/read-component-candidates.sh "$d" | jq -e '. == []' >/dev/null
    mv "$d/real.tsv" "$d/files.tsv"
    printf '# hash mismatch\n' >> "$d/files/$digest"
    bash scripts/read-component-candidates.sh "$d" | jq -e '. == []' >/dev/null
fi
printf '%s\n' 'DNS_COMPONENT_CANDIDATE=PASS'
