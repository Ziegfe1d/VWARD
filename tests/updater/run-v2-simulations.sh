#!/bin/sh
# Update Engine 2: per-file updates and engine self-update.
#
# A router with the engine in slot A (current -> slots/A) gets signed schema-2
# manifests.  Only files whose content or mode differ are fetched, backed up and
# replaced; a tampered or missing file stops the update; a newer signed engine
# goes into slot B after its self-test and finishes the update itself; a broken
# one never becomes current; --engine-adopt moves an engine 1 router over.

set -u

REPO=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
ENGINE_SRC=$REPO/components/update-engine
. "$REPO/tests/updater/seed-runtime.sh"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/vward-updater-v2.XXXXXX")
trap '[ -n "${KEEP:-}" ] || rm -rf "$WORK"' EXIT HUP INT TERM

passed=0 failed=0 case_number=0
pass() { passed=$((passed + 1)); case_number=$((case_number + 1)); printf 'ok %s - %s\n' "$case_number" "$1"; }
fail() { failed=$((failed + 1)); case_number=$((case_number + 1)); printf 'not ok %s - %s\n' "$case_number" "$1"; }
check() { name=$1; shift; if "$@"; then pass "$name"; else fail "$name"; sed 's/^/  # /' "$WORK/last.out" 2>/dev/null | tail -n 15; fi; }

openssl genpkey -algorithm ED25519 -out "$WORK/private.pem" >/dev/null 2>&1
openssl pkey -in "$WORK/private.pem" -pubout -out "$WORK/public.pem" >/dev/null 2>&1

ENGINE_FILES="vward-update-bootstrap.sh vward-update-common-base.sh vward-update-common.sh vward-update-delta.sh
vward-update-hardening.sh vward-update-health.sh vward-update-rollback.sh vward-update-watch.sh vward-update.sh"

# engine_dir NAME VERSION: a copy of this engine that reports VERSION.
engine_dir() {
    dir=$WORK/engine-$1
    mkdir -p "$dir"
    for f in $ENGINE_FILES; do cp "$ENGINE_SRC/$f" "$dir/$f"; done
    cp "$REPO/config/components/component-registry.json" "$dir/component-registry.json"
    sed -i "s/^VU_ENGINE_VERSION=.*/VU_ENGINE_VERSION=$2/" "$dir/vward-update-common-base.sh"
    printf '%s\n' "$dir"
}

CUR_ENGINE=$(engine_dir current 2.0.0)

new_root() {
    ROOT=$WORK/root-$1
    mkdir -p "$ROOT/opt/etc/vward" "$ROOT/opt/share/vward/console/www" "$ROOT/opt/bin" "$ROOT/opt/var/lib/vward/updater"
    cp "$WORK/public.pem" "$ROOT/opt/etc/vward/update-public.pem"
    printf '%s\n' '0.2.0-rc.1' > "$ROOT/opt/share/vward/VERSION"
    printf '%s\n' route-old > "$ROOT/opt/bin/vward-route.sh"
    printf '%s\n' wan-same > "$ROOT/opt/bin/vward-wan-guard.sh"
    printf '%s\n' html > "$ROOT/opt/share/vward/console/www/index.html"
    chmod 0755 "$ROOT/opt/bin/vward-route.sh" "$ROOT/opt/bin/vward-wan-guard.sh"
    CONFIG=$ROOT/opt/etc/vward/update.conf
    {
        printf '%s\n' 'update_enabled=1' 'auto_apply=0' 'channel=dev'
        printf 'public_key_file=%s\n' "$ROOT/opt/etc/vward/update-public.pem"
        printf 'current_version_file=%s\n' "$ROOT/opt/share/vward/VERSION"
        printf '%s\n' 'minimum_free_kb=1' 'barrier_integration_ready=1' 'safe_window_start=00:00' 'safe_window_end=23:59'
    } > "$CONFIG"
    seed_runtime "$ROOT" || exit 1
    SLOTS=$ROOT/opt/share/vward/updater
    mkdir -p "$SLOTS/slots"
    cp -R "$(engine_dir "slot-$1" "${2:-2.0.0}")" "$SLOTS/slots/A"
    ln -s "$SLOTS/slots/A" "$SLOTS/current"
    FILES=$WORK/files-$1
    mkdir -p "$FILES"
}

# blob FILE: stored under its sha256 in FILES; prints "sha size".
blob() {
    digest=$(sha256sum "$1" | awk '{print $1}')
    cp "$1" "$FILES/$digest"
    printf '%s %s\n' "$digest" "$(wc -c < "$1" | tr -d ' ')"
}

# make_manifest LABEL VERSION SEQUENCE ENGINE_DIR [ENGINE_VERSION]: route.sh new,
# wan-guard unchanged; the engine section from ENGINE_DIR.
make_manifest() {
    label=$1 version=$2 sequence=$3 edir=$4 ever=${5:-}
    printf '%s\n' "route-$label" > "$WORK/route-$label"
    set -- $(blob "$WORK/route-$label"); route_sha=$1 route_size=$2
    set -- $(blob "$ROOT/opt/bin/vward-wan-guard.sh"); wan_sha=$1 wan_size=$2
    : > "$WORK/engine-$label.tsv"
    for f in $ENGINE_FILES component-registry.json; do
        set -- $(blob "$edir/$f")
        case "$f" in *.sh) m=0755 ;; *) m=0644 ;; esac
        printf '%s\t%s\t%s\t%s\n' "$f" "$1" "$2" "$m" >> "$WORK/engine-$label.tsv"
    done
    [ -n "$ever" ] || ever=$(sed -n 's/^VU_ENGINE_VERSION=//p' "$edir/vward-update-common-base.sh")
    # EXTRA_TARGET: one more route-tools file, new in this release.
    xs=""; xz=0
    if [ -n "${EXTRA_TARGET:-}" ]; then
        printf '%s\n' "extra-$label" > "$WORK/extra-$label"
        set -- $(blob "$WORK/extra-$label"); xs=$1 xz=$2
    fi
    signed=$WORK/signed-$label.json
    jq -n --arg version "$version" --argjson sequence "$sequence" --arg rs "$route_sha" --argjson rz "$route_size" \
        --arg ws "$wan_sha" --argjson wz "$wan_size" --arg ever "$ever" --rawfile e "$WORK/engine-$label.tsv" \
        --arg xt "${EXTRA_TARGET:-}" --arg xs "$xs" --argjson xz "$xz" '
        {schema:2,update_id:("test-v2-"+($sequence|tostring)),sequence:$sequence,version:$version,channel:"dev",priority:"ROUTINE",
         published_at:"2026-09-25T00:00:00Z",min_updater_version:"2.0.0",files_base:"https://example.invalid/files/",
         files:([{target:"/opt/bin/vward-route.sh",sha256:$rs,size:$rz,mode:"0755",component:"route-tools"},
                {target:"/opt/bin/vward-wan-guard.sh",sha256:$ws,size:$wz,mode:"0755",component:"wan-guard"}]
               + (if $xt == "" then [] else [{target:$xt,sha256:$xs,size:$xz,mode:"0755",component:"route-tools"}] end)),
         engine:{version:$ever,files:($e | split("\n") | map(select(length > 0) | split("\t") | {name:.[0],sha256:.[1],size:(.[2]|tonumber),mode:.[3]}))},
         compatibility:{min_vward:"0.1.0-dev",max_vward:$version},affected_components:["route-tools","wan-guard"],affected_services:[],
         health_profile:"default",requires_reboot:false,rollback_policy:"automatic",signature:{algorithm:"Ed25519",key_id:"test-key"}}' > "$signed"
    jq -cS . "$signed" > "$signed.c"
    openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$signed.c" -out "$signed.sig"
    MANIFEST=$WORK/manifest-$label.json
    jq -n --slurpfile s "$signed" --arg sig "$(openssl base64 -A -in "$signed.sig")" '{signed:$s[0],signature:$sig}' > "$MANIFEST"
}

run() {
    VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_MANIFEST=$MANIFEST VWARD_TEST_FILES_DIR=$FILES \
        VWARD_UPDATER_ROOT=$SLOTS "$SLOTS/current/vward-update.sh" "$@" > "$WORK/last.out" 2>&1
}
slot() { CDPATH= cd -- "$SLOTS/current" && pwd -P; }
inode() { ls -i "$1" | awk '{print $1}'; }

# 1. Only what differs is fetched, backed up and replaced.
new_root delta
make_manifest delta 0.2.0-rc.2 10 "$CUR_ENGINE"
wan_inode=$(inode "$ROOT/opt/bin/vward-wan-guard.sh")
run --apply; rc=$?
backup=$(sed -n 's/^active_backup=//p' "$ROOT/opt/var/lib/vward/updater/journal.state" | tail -n 1)
check 'per-file update applies' [ "$rc" -eq 0 ]
check 'the changed file is replaced' [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = route-delta ]
check 'an unchanged file is not touched' [ "$(inode "$ROOT/opt/bin/vward-wan-guard.sh")" = "$wan_inode" ]
check 'only the changed file is backed up' [ "$(grep -c . "$backup/files.tsv")" = 1 ]
check 'the plan says 1 of 2 files' grep -q 'Changed files: 1 of 2' "$WORK/last.out"
check 'every signed file is recorded as installed' jq -e '.components["wan-guard"].files["/opt/bin/vward-wan-guard.sh"] and .components["route-tools"].files["/opt/bin/vward-route.sh"]' "$ROOT/opt/var/lib/vward/updater/components.json" >/dev/null
check 'the last run is recorded' grep -qx 'changed_files=1' "$ROOT/opt/var/lib/vward/updater/last-apply.state"
check 'the version is committed' grep -qx 'installed_version=0.2.0-rc.2' "$ROOT/opt/var/lib/vward/updater/committed.state"
check 'the engine stays in slot A' [ "$(slot)" = "$SLOTS/slots/A" ]

# The stable product uses 2.0; the updater engine remains independently versioned.
new_root stable-product
printf '%s\n' 0.2.0-rp.2 > "$ROOT/opt/share/vward/VERSION"
make_manifest stable-product 2.0 10 "$CUR_ENGINE"
run --apply; rc=$?
check 'signed per-file stable 2.0 applies over RP2' [ "$rc" -eq 0 ]
check 'stable product spelling remains 2.0' grep -qx 'installed_version=2.0' "$ROOT/opt/var/lib/vward/updater/committed.state"
make_manifest stable-equivalent 2.0.0 11 "$CUR_ENGINE"
run --apply; rc=$?
check 'newer sequence with equivalent stable 2.0.0 is rejected' [ "$rc" -eq 32 ]
make_manifest stable-next 2.0.1 12 "$CUR_ENGINE"
run --apply; rc=$?
check 'stable 2.0 can upgrade to 2.0.1' [ "$rc" -eq 0 ]

# 2. A file that differs from its signed sha256 stops everything.
new_root tampered
make_manifest tampered 0.2.0-rc.2 10 "$CUR_ENGINE"
for f in "$FILES"/*; do [ "$(cat "$f")" = route-tampered ] && printf 'evil\n' > "$f"; done
run --apply; rc=$?
check 'a tampered file is refused' [ "$rc" -eq 31 ]
check 'nothing changes after a refused file' [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = route-old ]

# 3. A missing file stops everything too.
new_root missing
make_manifest missing 0.2.0-rc.2 10 "$CUR_ENGINE"
route_sha=$(jq -r '.signed.files[0].sha256' "$MANIFEST"); rm -f "$FILES/$route_sha"
run --apply; rc=$?
check 'a missing file is refused' [ "$rc" -eq 31 ]

# 4. A mode that differs counts as a change.
new_root mode
chmod 0644 "$ROOT/opt/bin/vward-wan-guard.sh"
make_manifest mode 0.2.0-rc.2 10 "$CUR_ENGINE"
run --apply; rc=$?
check 'a file with the wrong mode is replaced' sh -c '[ "$1" -eq 0 ] && grep -q "Changed files: 2 of 2" "$2" && [ -x "$3" ]' sh "$rc" "$WORK/last.out" "$ROOT/opt/bin/vward-wan-guard.sh"

# 5. Nothing differs: the version is committed without touching any file.
new_root same
make_manifest same 0.2.0-rc.2 10 "$CUR_ENGINE"
cp "$WORK/route-same" "$ROOT/opt/bin/vward-route.sh"; chmod 0755 "$ROOT/opt/bin/vward-route.sh"
run --apply; rc=$?
check 'an update without changed files commits' sh -c '[ "$1" -eq 0 ] && grep -q "Changed files: 0 of 2" "$2" && grep -qx installed_version=0.2.0-rc.2 "$3"' sh "$rc" "$WORK/last.out" "$ROOT/opt/var/lib/vward/updater/committed.state"

# 6. A dry run changes nothing, the engine included.
new_root dry
make_manifest dry 0.2.0-rc.2 10 "$(engine_dir dry-new 2.0.1)"
run --dry-run; rc=$?
check 'a dry run plans without changing anything' sh -c '[ "$1" -eq 0 ] && grep -q "Changed files: 1 of 2" "$2" && [ "$(cat "$3")" = route-old ]' sh "$rc" "$WORK/last.out" "$ROOT/opt/bin/vward-route.sh"
check 'a dry run leaves the engine alone' [ "$(slot)" = "$SLOTS/slots/A" ]

# 7. A newer signed engine goes to slot B and finishes the update itself.
new_root engine
make_manifest engine 0.2.0-rc.2 10 "$(engine_dir new 2.0.1)"
run --apply; rc=$?
check 'the update with a new engine applies' [ "$rc" -eq 0 ]
check 'the new engine is current in slot B' [ "$(slot)" = "$SLOTS/slots/B" ]
check 'slot B holds the new engine' grep -qx 'VU_ENGINE_VERSION=2.0.1' "$SLOTS/slots/B/vward-update-common-base.sh"
check 'the switch is logged' grep -q 'Update engine 2.0.0 -> 2.0.1' "$WORK/last.out"
check 'the new engine finished the files' sh -c '[ "$(cat "$1")" = route-engine ] && grep -qx engine_version=2.0.1 "$2"' sh "$ROOT/opt/bin/vward-route.sh" "$ROOT/opt/var/lib/vward/updater/last-apply.state"
check 'slot A is kept for a revert' grep -qx 'VU_ENGINE_VERSION=2.0.0' "$SLOTS/slots/A/vward-update-common-base.sh"
run --engine-revert; rc=$?
check 'the engine can go back to the previous slot' sh -c '[ "$1" -eq 0 ] && [ "$2" = "$3" ]' sh "$rc" "$(slot)" "$SLOTS/slots/A"

# 7a. «Already replaced» inherited from crond (restarted by an engine that had replaced itself)
# does not stop a newer engine (Viva 2026-10-12: 2.0.7 kept after fix.26); the flag stays with
# the one run that the old engine started.
new_root stale
make_manifest stale 0.2.0-rc.2 10 "$(engine_dir stale-new 2.0.1)"
(VWARD_ENGINE_SWITCHED=1; export VWARD_ENGINE_SWITCHED; run --apply); rc=$?
check 'an inherited «already replaced» does not skip a newer engine' sh -c '[ "$1" -eq 0 ] && [ "$2" = "$3" ] && grep -q "Update engine 2.0.0 -> 2.0.1" "$4"' sh "$rc" "$(slot)" "$SLOTS/slots/B" "$WORK/last.out"
check 'the flag is not passed on to what the run starts' sh -c 'grep -qx "unset VWARD_ENGINE_SWITCHED" "$1" && ! grep -q "export VWARD_ENGINE_SWITCHED" "$1"' sh "$ENGINE_SRC/vward-update.sh"

# 8. An engine that fails its self-test never becomes current; the update still applies.
new_root broken
broken=$(engine_dir broken 2.0.1)
make_manifest broken 0.2.0-rc.2 10 "$broken" 2.0.2
run --apply; rc=$?
check 'a broken engine is not switched to' [ "$(slot)" = "$SLOTS/slots/A" ]
check 'the old engine finishes the update' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2")" = route-broken ]' sh "$rc" "$ROOT/opt/bin/vward-route.sh"

# 9. An older engine in a manifest is never installed.
new_root older
make_manifest older 0.2.0-rc.2 10 "$(engine_dir older 1.9.0)"
run --apply; rc=$?
check 'an older engine is ignored' sh -c '[ "$1" -eq 0 ] && [ "$2" = "$3" ]' sh "$rc" "$(slot)" "$SLOTS/slots/A"

# 10. The move from engine 1: the new engine, unpacked by the old installation, adopts itself.
new_root adopt 1.2.0
sed -i '/^VU_ENGINE_VERSION=/d; s/^minimum_updater_version=.*/minimum_updater_version=1.2.0/' "$SLOTS/slots/A/vward-update-common-base.sh"
make_manifest adopt 0.2.0-rc.2 10 "$CUR_ENGINE"
stage=$WORK/adopt-stage; mkdir -p "$stage"
jq -r '.signed.engine.files[] | [.name, .sha256] | @tsv' "$MANIFEST" | while IFS="$(printf '\t')" read -r n s; do cp "$FILES/$s" "$stage/$n"; done
adopt() {
    VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_UPDATER_ROOT=$SLOTS sh "$stage/vward-update.sh" --engine-adopt "$stage" "$1" > "$WORK/last.out" 2>&1
}
printf 'tampered\n' >> "$stage/vward-update-watch.sh"
adopt "$MANIFEST"; rc=$?
check 'adopt refuses engine files that differ from the signed list' sh -c '[ "$1" -ne 0 ] && [ "$2" = "$3" ]' sh "$rc" "$(slot)" "$SLOTS/slots/A"
cp "$ENGINE_SRC/vward-update-watch.sh" "$stage/vward-update-watch.sh"
printf 'highest_seen_sequence=11\n' > "$ROOT/opt/var/lib/vward/updater/trust.state"
adopt "$MANIFEST"; rc=$?
check 'adopt refuses a manifest older than the trusted one' sh -c '[ "$1" -ne 0 ] && [ "$2" = "$3" ]' sh "$rc" "$(slot)" "$SLOTS/slots/A"
rm -f "$ROOT/opt/var/lib/vward/updater/trust.state"
adopt "$MANIFEST"; rc=$?
check 'engine 2 adopts itself into slot B' sh -c '[ "$1" -eq 0 ] && [ "$2" = "$3" ] && grep -q "^VU_ENGINE_VERSION=" "$3/vward-update-common-base.sh"' sh "$rc" "$(slot)" "$SLOTS/slots/B"
run --apply; rc=$?
check 'after the move the engine applies per-file updates' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2")" = route-adopt ]' sh "$rc" "$ROOT/opt/bin/vward-route.sh"

# 11. A failed health check rolls back exactly the replaced files.
new_root health
make_manifest health 0.2.0-rc.2 10 "$CUR_ENGINE"
VWARD_TEST_FORCE_HEALTH_FAIL=1 run --apply; rc=$?
check 'a failed health check rolls the changed file back' sh -c '[ "$1" -eq 41 ] && [ "$(cat "$2")" = route-old ] && [ "$(cat "$3")" = wan-same ]' sh "$rc" "$ROOT/opt/bin/vward-route.sh" "$ROOT/opt/bin/vward-wan-guard.sh"

# 12. The v1 feed still works with engine 2 (full package).
new_root v1
REPO_ROOT=$REPO
mkdir -p "$WORK/pkg-v1/files"
printf 'route-v1\n' > "$WORK/pkg-v1/files/vward-route.sh"
d=$(sha256sum "$WORK/pkg-v1/files/vward-route.sh" | awk '{print $1}')
jq -n --arg d "$d" '{schema:1,files:[{source:"files/vward-route.sh",target:"/opt/bin/vward-route.sh",sha256:$d,mode:"0755",component:"route-tools",restart_policy:"none",config_policy:"program-only"}]}' > "$WORK/pkg-v1/package-manifest.json"
tar -czf "$WORK/pkg-v1.tar.gz" -C "$WORK/pkg-v1" .
ps=$(sha256sum "$WORK/pkg-v1.tar.gz" | awk '{print $1}'); pz=$(wc -c < "$WORK/pkg-v1.tar.gz" | tr -d ' ')
signed=$WORK/signed-v1.json
jq -n --arg s "$ps" --argjson z "$pz" '{schema:1,update_id:"test-v1",sequence:10,version:"0.2.0-rc.2",channel:"dev",priority:"ROUTINE",published_at:"2026-09-25T00:00:00Z",min_updater_version:"1.0.0",package:{url:"https://example.invalid/p.tar.gz",sha256:$s,size:$z},compatibility:{min_vward:"0.1.0-dev",max_vward:"0.2.0-rc.2"},affected_components:["route-tools"],affected_services:[],health_profile:"default",requires_reboot:false,rollback_policy:"automatic",signature:{algorithm:"Ed25519",key_id:"test-key"}}' > "$signed"
jq -cS . "$signed" > "$signed.c"; openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$signed.c" -out "$signed.sig"
MANIFEST=$WORK/manifest-v1.json
jq -n --slurpfile s "$signed" --arg sig "$(openssl base64 -A -in "$signed.sig")" '{signed:$s[0],signature:$sig}' > "$MANIFEST"
VWARD_TEST_PACKAGE=$WORK/pkg-v1.tar.gz run --apply; rc=$?
check 'engine 2 still installs a full v1 package' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2")" = route-v1 ]' sh "$rc" "$ROOT/opt/bin/vward-route.sh"

# 13. Without any command: hourly housekeeping moves an engine 1 router over.
new_root move 1.2.0
sed -i '/^VU_ENGINE_VERSION=/d; s/^minimum_updater_version=.*/minimum_updater_version=1.2.0/' "$SLOTS/slots/A/vward-update-common-base.sh"
printf '%s\n' 'manifest_url=https://example.invalid/updates/dev/update-manifest.json' >> "$CONFIG"
mkdir -p "$ROOT/tmp" "$ROOT/opt/var/log"
make_manifest move 0.2.0-rc.2 10 "$CUR_ENGINE"
source_dir=$WORK/move-source; mkdir -p "$source_dir"; cp "$MANIFEST" "$source_dir/manifest.json"; cp -R "$FILES" "$source_dir/files"
housekeeping() {
    VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_ENGINE_MOVE_SOURCE=$source_dir \
        VWARD_ADMISSION_LIB=$REPO/components/runtime/lib/vward-runtime-admission.sh VWARD_CONSOLE_CONFIG_BIN=/nonexistent \
        VWARD_BACKUP_DAY_FILE=$WORK/backup-day sh "$REPO/components/runtime/scripts/vward-housekeeping.sh" > "$WORK/last.out" 2>&1
}
jq '.signature = "AAAA"' "$MANIFEST" > "$source_dir/manifest.json"
housekeeping
check 'the move refuses an unsigned manifest' sh -c '[ "$1" = "$2" ] && grep -q "engine_move=failed rc=4 step=signature openssl=runs jq=runs" "$3"' sh "$(slot)" "$SLOTS/slots/A" "$ROOT/opt/var/log/vward-housekeeping.log"
cp "$MANIFEST" "$source_dir/manifest.json"
housekeeping
check 'housekeeping moves engine 1 to engine 2' sh -c 'grep -q ENGINE_MOVED "$1" && [ "$2" = "$3" ] && grep -q "^VU_ENGINE_VERSION=2" "$3/vward-update-common-base.sh"' sh "$WORK/last.out" "$(slot)" "$SLOTS/slots/B"
housekeeping
check 'the move happens once' sh -c '! grep -q ENGINE_MOVED "$1" && [ "$2" = "$3" ]' sh "$WORK/last.out" "$(slot)" "$SLOTS/slots/B"

# 13a. An engine 2 that fell behind its release (it never replaced itself): housekeeping
# brings it up to the release's engine, at most every 6 hours.
new_root catchup
printf '%s\n' 'manifest_url=https://example.invalid/updates/dev/update-manifest.json' >> "$CONFIG"
mkdir -p "$ROOT/tmp" "$ROOT/opt/var/log"
make_manifest catchup 0.2.0-rc.2 10 "$(engine_dir catchup-new 2.0.1)"
source_dir=$WORK/catchup-source; mkdir -p "$source_dir"; cp -R "$FILES" "$source_dir/files"
# The release list does not download (curl 77 on a Viva, 2026-10-13): the next hour tries again.
housekeeping
check 'a check that could not download is tried again the next hour' sh -c '! grep -q ENGINE_MOVED "$1" && [ "$2" = "$3" ] && [ ! -e "$4" ]' sh "$WORK/last.out" "$(slot)" "$SLOTS/slots/A" "$ROOT/opt/var/lib/vward/engine-catchup.stamp"
cp "$MANIFEST" "$source_dir/manifest.json"
housekeeping
check 'housekeeping brings a lagging engine 2 up to its release' sh -c 'grep -q ENGINE_MOVED "$1" && [ "$2" = "$3" ] && grep -qx "VU_ENGINE_VERSION=2.0.1" "$3/vward-update-common-base.sh" && grep -q "engine_move=done from=2.0.0" "$4"' sh "$WORK/last.out" "$(slot)" "$SLOTS/slots/B" "$ROOT/opt/var/log/vward-housekeeping.log"
rm -f "$ROOT/opt/var/lib/vward/engine-catchup.stamp"
housekeeping
check 'an engine as new as its release is left alone' sh -c '! grep -q ENGINE_MOVED "$1" && [ "$2" = "$3" ] && ! grep -q "engine_move=failed" "$4"' sh "$WORK/last.out" "$(slot)" "$SLOTS/slots/B" "$ROOT/opt/var/log/vward-housekeeping.log"

# 14. A release adds a program file while the engine version stays: the registry
# that names its owner travels with the engine, so the engine refreshes it in its own slot
# (same programs: no slot swap, fix.31) and installs the file.
new_root newfile
reg=$(engine_dir reg 2.0.0)
jq '(.components[] | select(.id == "route-tools") | .runtime_targets) += ["/opt/bin/vward-route-extra.sh"]' \
    "$reg/component-registry.json" > "$reg/r.json" && mv "$reg/r.json" "$reg/component-registry.json"
EXTRA_TARGET=/opt/bin/vward-route-extra.sh make_manifest newfile 0.2.0-rc.2 10 "$reg"
run --apply; rc=$?
check 'a new file with a same-version engine applies' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2")" = extra-newfile ]' sh "$rc" "$ROOT/opt/bin/vward-route-extra.sh"
check 'the engine took the new registry in its own slot' sh -c '[ "$1" = "$2" ] && grep -q vward-route-extra.sh "$2/component-registry.json" && grep -q "data files refreshed (slot A)" "$3"' sh "$(slot)" "$SLOTS/slots/A" "$WORK/last.out"
run --check; rc=$?
check 'the refreshed engine is not refreshed again' sh -c '[ "$1" -eq 10 ] && [ "$2" = "$3" ]' sh "$rc" "$(slot)" "$SLOTS/slots/A"

# 15. The release already installed, from a manifest signed apart (the v1 one):
# no update and no replay error.
new_root installed
make_manifest installed 0.2.0-rc.2 10 "$CUR_ENGINE"
run --apply
make_manifest installed-v2 0.2.0-rc.2 10 "$CUR_ENGINE"
run --check; rc=$?
check 'the installed release in another manifest is not a replay' sh -c '[ "$1" -eq 10 ] && ! grep -q "replay" "$2"' sh "$rc" "$WORK/last.out"
check 'the installed files stay' [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = route-installed ]

# 16. «Проверить» from the Панель VWARD: the per-file feed, as the watch reads it,
# even though update.conf names the full-package one; the same release seen
# first in the v1 feed (another hash, same sequence and id) is no replay.
new_root feeds
printf '%s\n' 'manifest_url=https://example.invalid/updates/dev/update-manifest.json' >> "$CONFIG"
make_manifest feeds 0.2.0-rc.2 10 "$CUR_ENGINE"
cp "$MANIFEST" "$WORK/feed-v2.json"
jq '.signed.schema = 1 | .signed.files_base = "x"' "$WORK/feed-v2.json" > "$WORK/feed-v1.signed"
jq '.signed' "$WORK/feed-v1.signed" | jq -cS . > "$WORK/feed-v1.c"
openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$WORK/feed-v1.c" -out "$WORK/feed-v1.sig"
jq --arg sig "$(openssl base64 -A -in "$WORK/feed-v1.sig")" '.signature = $sig' "$WORK/feed-v1.signed" > "$WORK/feed-v1.json"
mkdir -p "$WORK/bin-feeds"
cat > "$WORK/bin-feeds/curl" <<CURL
#!/bin/sh
out=""; url=""; code=0
while [ \$# -gt 0 ]; do case "\$1" in --output) out=\$2; shift ;; --write-out) code=1; shift ;; -*) ;; *) url=\$1 ;; esac; shift; done
case "\$url" in */v2/manifest.json) cp "$WORK/feed-v2.json" "\$out" ;; */update-manifest.json) cp "$WORK/feed-v1.json" "\$out" ;; *) exit 22 ;; esac
[ "\$code" = 0 ] || printf 200
CURL
chmod +x "$WORK/bin-feeds/curl"
printf 'highest_seen_sequence=10\nhighest_seen_update_id=test-v2-10\nhighest_seen_manifest_hash=from-the-v1-feed\n' > "$ROOT/opt/var/lib/vward/updater/trust.state"
PATH=$WORK/bin-feeds:$PATH VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_FILES_DIR=$FILES \
    VWARD_UPDATER_ROOT=$SLOTS "$SLOTS/current/vward-update.sh" --check > "$WORK/last.out" 2>&1; rc=$?
check 'a check takes the per-file feed and the v1-seen release is no replay' sh -c '[ "$1" -eq 0 ] && jq -e ".signed.schema == 2" "$2" >/dev/null' sh "$rc" "$ROOT/opt/var/lib/vward/updater/pending/manifest.json"
printf 'highest_seen_sequence=10\nhighest_seen_update_id=someone-else\nhighest_seen_manifest_hash=x\n' > "$ROOT/opt/var/lib/vward/updater/trust.state"
PATH=$WORK/bin-feeds:$PATH VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_FILES_DIR=$FILES \
    VWARD_UPDATER_ROOT=$SLOTS "$SLOTS/current/vward-update.sh" --check > "$WORK/last.out" 2>&1; rc=$?
check 'the same sequence with another update id is still a replay' [ "$rc" -eq 32 ]

# 17. No room on the USB drive: the update is refused before a single file is touched.
for kind in STAGING BACKUP TARGET; do
    new_root "full-$kind"
    make_manifest "full-$kind" 0.2.0-rc.2 10 "$CUR_ENGINE"
    env "VWARD_TEST_FREE_${kind}_KB=1" sh -c 'VWARD_ROOT_PREFIX=$1 VWARD_UPDATE_CONFIG=$2 VWARD_TEST_MANIFEST=$3 VWARD_TEST_FILES_DIR=$4 VWARD_UPDATER_ROOT=$5 "$5/current/vward-update.sh" --apply' \
        sh "$ROOT" "$CONFIG" "$MANIFEST" "$FILES" "$SLOTS" > "$WORK/last.out" 2>&1; rc=$?
    check "no room ($kind): refused" [ "$rc" -ne 0 ]
    check "no room ($kind): the program files stay as they were" [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = route-old ]
    check "no room ($kind): the version stays" [ "$(cat "$ROOT/opt/share/vward/VERSION")" = 0.2.0-rc.1 ]
done

# 18. A file cut short on the way (a dropped connection): refused, nothing replaced.
new_root cut
make_manifest cut 0.2.0-rc.2 10 "$CUR_ENGINE"
route_sha=$(jq -r '.signed.files[0].sha256' "$MANIFEST")
head -c 3 "$FILES/$route_sha" > "$FILES/$route_sha.cut" && mv "$FILES/$route_sha.cut" "$FILES/$route_sha"
run --apply; rc=$?
check 'a file cut short is refused' [ "$rc" -eq 31 ]
check 'nothing changes after a cut file' [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = route-old ]

# 19. How an update comes (owner 2026-10-12): the whole package of the same release by default,
# only the changed files when chosen; the per-file way failing - the whole package instead.
# whole_release LABEL: a v1 manifest and package for the v2 manifest made last (same id/sequence).
whole_release() {
    wdir=$WORK/whole-$1; mkdir -p "$wdir/files"
    printf '%s\n' "route-whole-$1" > "$wdir/files/vward-route.sh"
    printf '%s\n' wan-same > "$wdir/files/vward-wan-guard.sh"
    one=$(sha256sum "$wdir/files/vward-route.sh" | awk '{print $1}'); two=$(sha256sum "$wdir/files/vward-wan-guard.sh" | awk '{print $1}')
    jq -n --arg one "$one" --arg two "$two" '{schema:1,files:[{source:"files/vward-route.sh",target:"/opt/bin/vward-route.sh",sha256:$one,mode:"0755",component:"route-tools",restart_policy:"none",config_policy:"program-only"},{source:"files/vward-wan-guard.sh",target:"/opt/bin/vward-wan-guard.sh",sha256:$two,mode:"0755",component:"wan-guard",restart_policy:"none",config_policy:"program-only"}]}' > "$wdir/package-manifest.json"
    PACKAGE=$WORK/whole-$1.tar.gz
    tar -czf "$PACKAGE" -C "$wdir" files package-manifest.json
    unpacked=$(find "$wdir" -type f -exec wc -c {} \; | awk '{s+=$1} END {print s+0}')
    jq -n --slurpfile v "$MANIFEST" --arg sha "$(sha256sum "$PACKAGE" | awk '{print $1}')" --argjson size "$(wc -c < "$PACKAGE" | tr -d ' ')" --argjson unpacked "$unpacked" '
        $v[0].signed | {schema:1,update_id,sequence,version,channel,priority,published_at,min_updater_version:"1.0.0",
         package:{url:"https://example.invalid/whole.tar.gz",sha256:$sha,size:$size,unpacked_size:$unpacked},
         compatibility,affected_components,affected_services,health_profile,requires_reboot,rollback_policy,signature}' > "$wdir/signed.json"
    jq -cS . "$wdir/signed.json" > "$wdir/signed.c"
    openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$wdir/signed.c" -out "$wdir/signed.sig"
    WHOLE=$WORK/whole-$1.json
    jq -n --slurpfile s "$wdir/signed.json" --arg sig "$(openssl base64 -A -in "$wdir/signed.sig")" '{signed:$s[0],signature:$sig}' > "$WHOLE"
}
runw() {
    VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_MANIFEST=$MANIFEST VWARD_TEST_FILES_DIR=$FILES \
        VWARD_TEST_WHOLE_MANIFEST=$WHOLE VWARD_TEST_PACKAGE=$PACKAGE VWARD_UPDATER_ROOT=$SLOTS "$SLOTS/current/vward-update.sh" "$@" > "$WORK/last.out" 2>&1
}
new_root whole
make_manifest whole 0.2.0-rc.2 10 "$CUR_ENGINE"; whole_release whole
runw --apply; rc=$?
check 'by default the whole package of the release is installed' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-whole-whole ]' sh "$rc" "$ROOT"
check 'the way it came is noted (whole)' grep -qx 'last_method=full' "$ROOT/opt/var/lib/vward/updater/method.state"
check 'the whole package is committed as the release' grep -qx 'installed_version=0.2.0-rc.2' "$ROOT/opt/var/lib/vward/updater/committed.state"
new_root files
printf '%s\n' update_method=files >> "$CONFIG"
make_manifest files 0.2.0-rc.2 10 "$CUR_ENGINE"; whole_release files
runw --apply; rc=$?
check 'chosen per-file: only the changed files' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-files ]' sh "$rc" "$ROOT"
check 'the way it came is noted (files)' grep -qx 'last_method=files' "$ROOT/opt/var/lib/vward/updater/method.state"
new_root fallback
printf '%s\n' update_method=files >> "$CONFIG"
make_manifest fallback 0.2.0-rc.2 10 "$CUR_ENGINE"; whole_release fallback
rm -f "$FILES/$(jq -r '.signed.files[0].sha256' "$MANIFEST")"
runw --apply; rc=$?
check 'per-file failing: the whole package instead, no error' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-whole-fallback ]' sh "$rc" "$ROOT"
check 'the fallback is in the log' grep -q 'Per-file update failed; the whole package instead' "$WORK/last.out"

# The v1 manifest is valid and current, but the CDN no longer serves its tarball.
download_bin=$WORK/download-bin
mkdir "$download_bin"
cat > "$download_bin/curl" <<'EOF'
#!/bin/sh
for arg do
    case "$arg" in
        https://example.invalid/whole.tar.gz) echo 'fixture: archive unavailable' >&2; exit 22 ;;
    esac
done
exit 99
EOF
chmod +x "$download_bin/curl"
new_root archive-unavailable
make_manifest archive-unavailable 0.2.0-rc.2 10 "$CUR_ENGINE"; whole_release archive-unavailable
PATH="$download_bin:$PATH" VWARD_TEST_WHOLE_MANIFEST=$WHOLE run --apply; rc=$?
check 'unavailable full archive: the signed per-file update is installed' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-archive-unavailable ]' sh "$rc" "$ROOT"
check 'the archive request actually failed before fallback' grep -q 'fixture: archive unavailable' "$WORK/last.out"
check 'fallback records the files method' grep -qx 'last_method=files' "$ROOT/opt/var/lib/vward/updater/method.state"
signed_digest=$(jq -cS '.signed' "$MANIFEST" | sha256sum | awk '{print $1}')
check 'fallback commits the hash of the original signed manifest' grep -Fxq "manifest_hash=$signed_digest" "$ROOT/opt/var/lib/vward/updater/committed.state"

new_root stale-archive
make_manifest stale-archive 0.2.0-rc.2 10 "$CUR_ENGINE"; whole_release stale-archive
mkdir -p "$ROOT/opt/var/lib/vward/updater/pending"
printf '%s\n' 'cached package of another release' > "$ROOT/opt/var/lib/vward/updater/pending/package.tar.gz"
runw --apply; rc=$?
check 'a stale archive cache does not block the valid full archive' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-whole-stale-archive ]' sh "$rc" "$ROOT"

new_root archive-and-file-unavailable
make_manifest archive-and-file-unavailable 0.2.0-rc.2 10 "$CUR_ENGINE"; whole_release archive-and-file-unavailable
rm -f "$FILES/$(jq -r '.signed.files[0].sha256' "$MANIFEST")"
PATH="$download_bin:$PATH" VWARD_TEST_WHOLE_MANIFEST=$WHOLE run --apply; rc=$?
check 'both download methods fail without changing installed files' sh -c '[ "$1" -ne 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && [ ! -e "$2/tmp/vward-update-requested" ]' sh "$rc" "$ROOT"

new_root wrongid
make_manifest other-release 0.2.0-rc.2 11 "$CUR_ENGINE"; whole_release wrongid
make_manifest wrongid 0.2.0-rc.2 10 "$CUR_ENGINE"
runw --apply; rc=$?
check 'a valid signature on a different whole release does not authorize its package' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-wrongid ]' sh "$rc" "$ROOT"

# A candidate with the new preservation policy can replace the old helper,
# without invoking its destructive auto-suspend or deleting ownership.
new_root dns-quiesce
make_manifest dns-quiesce 0.2.0-rc.2 10 "$CUR_ENGINE"
dns_state=$ROOT/opt/var/lib/vward/dns-pilot/auto
mkdir -p "$dns_state"
printf '%s\n' 'pilot_address=192.168.1.1' 'tunnel=OpkgTun0' 'scope_sha256=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' 'probe=auto.example.com' 'auto.example.com' > "$dns_state/media-owned"
cp "$dns_state/media-owned" "$dns_state/media-enabled"
cat > "$ROOT/opt/bin/vward-dns-media.sh" <<'EOF'
#!/bin/sh
# An old runtime would remove ownership here. Never execute it for migration.
touch "$VWARD_ROOT_PREFIX/old-controller-called"
rm -f "$VWARD_ROOT_PREFIX/opt/var/lib/vward/dns-pilot/auto/media-owned" "$VWARD_ROOT_PREFIX/opt/var/lib/vward/dns-pilot/auto/media-enabled"
EOF
chmod +x "$ROOT/opt/bin/vward-dns-media.sh"
run --apply; rc=$?
check 'a release without a signed preserving controller is held before installation' sh -c '[ "$1" -eq 33 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && [ ! -e "$2/opt/var/lib/vward/updater/committed.state" ]' sh "$rc" "$ROOT"
check 'barrier explicitly reports preserving candidate required' grep -q 'Could not preserve legacy DNS.*legacy_dns_migration_required' "$WORK/last.out"
check 'refusal leaves ownership and does not execute old controller' sh -c '[ ! -e "$1/old-controller-called" ] && [ -f "$2/media-owned" ] && cmp -s "$2/media-owned" "$2/media-enabled" && [ ! -e "$1/tmp/vward-update.lock" ]' sh "$ROOT" "$dns_state"
# Add the actual v2 signed pilot content to the staged release.
set -- $(blob "$REPO/tools/vward-dns/pilot.sh"); preserve_sha=$1 preserve_size=$2
signed=$WORK/signed-dns-quiesce.json
jq --arg sha "$preserve_sha" --argjson size "$preserve_size" '.files += [{target:"/opt/bin/vward-dns-media.sh",sha256:$sha,size:$size,mode:"0755",component:"runtime"}] | .affected_components += ["runtime"]' "$signed" > "$signed.new" && mv "$signed.new" "$signed"
jq -cS . "$signed" > "$signed.c"
openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$signed.c" -out "$signed.sig"
jq -n --slurpfile s "$signed" --arg sig "$(openssl base64 -A -in "$signed.sig")" '{signed:$s[0],signature:$sig}' > "$MANIFEST"
touch "$dns_state/../pending"
run --apply;rc=$?
check 'an unresolved old trial is held even for preserving release' sh -c '[ "$1" -eq 33 ] && [ ! -e "$2/old-controller-called" ] && [ -f "$3/media-owned" ]' sh "$rc" "$ROOT" "$dns_state"
rm -f "$dns_state/../pending"
run --apply; rc=$?
check 'old writer rollback baseline refuses before mutation even with signed preserving candidate' sh -c '[ "$1" -eq 33 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && [ -f "$3/media-owned" ] && ! grep -qxF "# VWARD_LEGACY_DNS_PRESERVE_V1" "$2/opt/bin/vward-dns-media.sh"' sh "$rc" "$ROOT" "$dns_state"
check 'reason identifies rollback rather than generic candidate rejection' grep -q 'legacy_rollback_controller_unverified' "$WORK/last.out"
# Model a separately established preserving baseline, not a way to migrate a
# live old installation. Inject health failure, then verify exact rollback.
cp "$REPO/tools/vward-dns/pilot.sh" "$ROOT/opt/bin/vward-dns-media.sh"
chmod +x "$ROOT/opt/bin/vward-dns-media.sh"
VWARD_TEST_FORCE_HEALTH_FAIL=1 run --apply; rc=$?
check 'automatic health rollback preserves legacy controller and ownership' sh -c '[ "$1" -ne 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && [ -f "$3/media-owned" ] && cmp -s "$3/media-owned" "$3/media-enabled" && grep -qxF "# VWARD_LEGACY_DNS_PRESERVE_V1" "$2/opt/bin/vward-dns-media.sh"' sh "$rc" "$ROOT" "$dns_state"
# Quarantine is expected on failed update; use independent successful case
# based on the same baseline after clearing only the fixture quarantine.
rm -f "$ROOT/opt/var/lib/vward/updater/quarantine.state"
run --apply; rc=$?
check 'signed preserving release installs while legacy ownership remains untouched' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-dns-quiesce ] && [ -f "$3/media-owned" ] && cmp -s "$3/media-owned" "$3/media-enabled" && [ ! -e "$2/old-controller-called" ] && grep -qxF "# VWARD_LEGACY_DNS_PRESERVE_V1" "$2/opt/bin/vward-dns-media.sh"' sh "$rc" "$ROOT" "$dns_state"
check 'preservation outcome is logged without private configuration' grep -q 'Legacy DNS ownership retained for preserving candidate' "$WORK/last.out"

# Exact published old controller, independently signed monotonic baseline.
# No live router calls, and no fabricated package rollback to the old writer.
new_root dns-3931-baseline 2.0.15
printf '%s\n' '0.2.0-rc.2.fix.39.31' > "$ROOT/opt/share/vward/VERSION"
safe_engine=$(engine_dir preserving-215 2.0.15)
make_manifest dns-3931-baseline 0.2.0-rc.2.fix.40 11 "$safe_engine"
dns_state=$ROOT/opt/var/lib/vward/dns-pilot/auto
mkdir -p "$dns_state"
printf '%s\n' 'pilot_address=192.168.1.1' 'tunnel=OpkgTun0' 'scope_sha256=0123456789abcdef0123456789abcdef0123456789abcdef0123456789abcdef' 'probe=auto.example.com' 'auto.example.com' > "$dns_state/media-owned"
cp "$dns_state/media-owned" "$dns_state/media-enabled"
old_sha=6a0454ff7546e9da0ae1bf46d755110ff2efc3a50c4fc7af856f81f5e6b6028f
cp "$REPO/updates/dev/v2/files/$old_sha" "$ROOT/opt/bin/vward-dns-media.sh"
chmod 0755 "$ROOT/opt/bin/vward-dns-media.sh"
case "$(uname -m)" in
  x86_64) old_arch=amd64; old_binary_sha=d969faa89062bb00048b77b512e4355fb2a5dbef6c1f7547fe20ae83a367666b ;;
  aarch64) old_arch=arm64; old_binary_sha=b6b20717909952a6de63d395f687f3be5b9e8f970971b04bdafd14832c51c93f ;;
  *) exit 1 ;;
esac
old_binary=$ROOT/opt/share/vward/dns-media/vward-dns-linux-$old_arch
mkdir -p "$(dirname "$old_binary")"
cp "$REPO/updates/dev/v2/files/$old_binary_sha" "$old_binary"; chmod 0755 "$old_binary"
set -- $(blob "$REPO/tools/vward-dns/pilot.sh"); preserve_sha=$1 preserve_size=$2
signed=$WORK/signed-dns-3931-baseline.json
jq --arg sha "$preserve_sha" --argjson size "$preserve_size" '.min_updater_version="2.0.15" | .files += [{target:"/opt/bin/vward-dns-media.sh",sha256:$sha,size:$size,mode:"0755",component:"runtime"}] | .affected_components += ["runtime"]' "$signed" > "$signed.new" && mv "$signed.new" "$signed"
jq -cS . "$signed" > "$signed.c"
openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$signed.c" -out "$signed.sig"
jq -n --slurpfile s "$signed" --arg sig "$(openssl base64 -A -in "$signed.sig")" '{signed:$s[0],signature:$sig}' > "$MANIFEST"
receipt=$ROOT/opt/var/lib/vward/updater/legacy-dns-baseline
printf '%s\n' corrupt >> "$old_binary"
run --apply; rc=$?
check 'modified 39.31 native resolver refuses baseline migration before receipt' sh -c '[ "$1" -eq 33 ] && [ ! -e "$2" ]' sh "$rc" "$receipt"
cp "$REPO/updates/dev/v2/files/$old_binary_sha" "$old_binary"; chmod 0755 "$old_binary"
VWARD_TEST_DNS_BASELINE_FAIL=before run --apply; rc=$?
check 'exact 39.31 crash-before-swap keeps old helper byte-exact and durable beforeimage' sh -c '[ "$1" -eq 33 ] && [ "$(sha256sum "$2/opt/bin/vward-dns-media.sh"|cut -d " " -f1)" = "$3" ] && [ "$(sha256sum "$4/before.sh"|cut -d " " -f1)" = "$3" ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ]' sh "$rc" "$ROOT" "$old_sha" "$receipt"
run --status
check 'before-swap status is explicit' grep -q '^legacy_dns_compatibility=prepared_not_applied$' "$WORK/last.out"
cp "$dns_state/media-owned" "$WORK/original-owner"
printf '%s\n' 'altered.example.com' >> "$dns_state/media-owned"
cp "$dns_state/media-owned" "$dns_state/media-enabled"
run --apply; rc=$?
check 'changed ownership scope refuses prepared transition before swapping helper' sh -c '[ "$1" -eq 33 ] && [ "$(sha256sum "$2/opt/bin/vward-dns-media.sh"|cut -d " " -f1)" = "$3" ]' sh "$rc" "$ROOT" "$old_sha"
cp "$WORK/original-owner" "$dns_state/media-owned"
cp "$WORK/original-owner" "$dns_state/media-enabled"

VWARD_TEST_DNS_BASELINE_FAIL=after run --apply; rc=$?
check 'crash-after-swap retains signed preserving helper but old program is not upgraded' sh -c '[ "$1" -eq 33 ] && [ "$(sha256sum "$2/opt/bin/vward-dns-media.sh"|cut -d " " -f1)" = "$3" ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && [ "$(cat "$2/opt/share/vward/VERSION")" = 0.2.0-rc.2.fix.39.31 ] && cmp -s "$4/media-owned" "$4/media-enabled"' sh "$rc" "$ROOT" "$preserve_sha" "$dns_state"
run --status
check 'after-swap status distinguishes preserving baseline from complete fix40' grep -q '^legacy_dns_compatibility=preserving_baseline$' "$WORK/last.out"
VWARD_TEST_FORCE_HEALTH_FAIL=1 run --apply; rc=$?
check 'program health failure rolls back only to preserving baseline, not original unsafe helper' sh -c '[ "$1" -ne 0 ] && [ "$(sha256sum "$2/opt/bin/vward-dns-media.sh"|cut -d " " -f1)" = "$3" ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && [ "$(cat "$2/opt/share/vward/VERSION")" = 0.2.0-rc.2.fix.39.31 ] && cmp -s "$4/media-owned" "$4/media-enabled"' sh "$rc" "$ROOT" "$preserve_sha" "$dns_state"
rm -f "$ROOT/opt/var/lib/vward/updater/quarantine.state"
VWARD_TEST_FORCE_HEALTH_FAIL=1 VWARD_TEST_FAIL_ROLLBACK_AT=1 run --apply; rc=$?
check 'interrupted rollback reports recovery required and retains preserving controller' sh -c '[ "$1" -eq 42 ] && [ "$(sha256sum "$2/opt/bin/vward-dns-media.sh"|cut -d " " -f1)" = "$3" ]' sh "$rc" "$ROOT" "$preserve_sha"
run --recover; rc=$?
check 'explicit recovery completes guarded rollback without old writer' sh -c '[ "$1" -eq 0 ] && [ "$(sha256sum "$2/opt/bin/vward-dns-media.sh"|cut -d " " -f1)" = "$3" ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-old ] && cmp -s "$4/media-owned" "$4/media-enabled"' sh "$rc" "$ROOT" "$preserve_sha" "$dns_state"
rm -f "$ROOT/opt/var/lib/vward/updater/quarantine.state"
run --apply; rc=$?
check 'retry installs signed program from preserving baseline and retains ownership' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2/opt/bin/vward-route.sh")" = route-dns-3931-baseline ] && cmp -s "$3/media-owned" "$3/media-enabled"' sh "$rc" "$ROOT" "$dns_state"

# Component-card confirmation selects one exactly verified release.
if [ "$(uname -m)" = x86_64 ]; then
    bind_dns_fixture() {
        dns_installed="$ROOT/opt/share/vward/dns-media/vward-dns-linux-amd64"
        mkdir -p "${dns_installed%/*}"
        printf '%s\n' dns-test-old > "$dns_installed"
        printf '%s\n' dns-test-new > "$WORK/dns-artifact"
        set -- $(blob "$WORK/dns-artifact")
        jq -cS --arg hash "$1" --argjson size "$2" --arg target "/opt/share/vward/dns-media/vward-dns-linux-amd64" '
            .signed | .files += [{target:$target,sha256:$hash,size:$size,mode:"0755",component:"runtime"}] |
            .affected_components += ["runtime"] |
            .component_candidates = [{id:"vward-dns",version:"0.1.1",arch:"amd64",target:$target,sha256:$hash}]
        ' "$MANIFEST" > "$WORK/dns-signed.json"
        openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$WORK/dns-signed.json" -out "$WORK/dns.sig"
        jq -n --slurpfile s "$WORK/dns-signed.json" --arg sig "$(openssl base64 -A -in "$WORK/dns.sig")" '{signed:$s[0],signature:$sig}' > "$MANIFEST"
        run --check
    }
    new_root dns-card
    make_manifest dns-card 0.2.0-rc.2 10 "$CUR_ENGINE"
    bind_dns_fixture
    check 'a DNS candidate is available from the locally verified manifest' run --status-dns-candidate
    candidate_hash=$(jq -er '.manifest_hash' "$WORK/last.out") || candidate_hash=
    pending="$ROOT/opt/var/lib/vward/updater/pending/manifest.json"
    cp "$pending" "$WORK/candidate-original.json"
    jq '.signature = "AAAA"' "$WORK/candidate-original.json" > "$pending"
    run --status-dns-candidate; rc=$?
    check 'a failed signature cannot advertise a DNS candidate or a confirmation hash' sh -c '[ "$1" -ne 0 ] && ! grep -q manifest_hash "$2"' sh "$rc" "$WORK/last.out"
    cp "$WORK/candidate-original.json" "$pending"
    bad_hash=$(printf '%064d' 0)
    cp "$ROOT/opt/var/lib/vward/updater/journal.state" "$WORK/dns-journal-before"
    VWARD_UPDATE_MANUAL=1 run --apply-pending-dns "$bad_hash"; rc=$?
    check 'stale DNS confirmation changes neither files nor phase' sh -c '[ "$1" -eq 32 ] && [ "$(cat "$2")" = dns-test-old ] && cmp "$3" "$4"' sh "$rc" "$dns_installed" "$WORK/dns-journal-before" "$ROOT/opt/var/lib/vward/updater/journal.state"
    VWARD_UPDATE_MANUAL=1 VWARD_TEST_FORCE_HEALTH_FAIL=1 run --apply-pending-dns "$candidate_hash"; rc=$?
    check 'confirmed DNS release rolls back the previously installed DNS after a health failure' sh -c '[ "$1" -eq 41 ] && [ "$(cat "$2")" = dns-test-old ]' sh "$rc" "$dns_installed"

    new_root dns-card-ok
    make_manifest dns-card-ok 0.2.0-rc.2 10 "$CUR_ENGINE"
    bind_dns_fixture
    run --status-dns-candidate
    candidate_hash=$(jq -er '.manifest_hash' "$WORK/last.out") || candidate_hash=
    VWARD_UPDATE_MANUAL=1 run --apply-pending-dns "$candidate_hash"; rc=$?
    check 'confirmed DNS action installs the full matching v2 release' sh -c '[ "$1" -eq 0 ] && [ "$(cat "$2")" = dns-test-new ] && [ "$(cat "$3")" = route-dns-card-ok ]' sh "$rc" "$dns_installed" "$ROOT/opt/bin/vward-route.sh"
fi

printf 'v2 simulations: %s passed, %s failed\n' "$passed" "$failed"
[ "$failed" -eq 0 ]
