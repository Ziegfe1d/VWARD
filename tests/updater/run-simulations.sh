#!/bin/sh

set -eu

# Feed simulations exercise update application, not the wall-clock window.
# Use a time strictly inside the configured 00:00-23:59 window.
export VWARD_TEST_NOW_HM=12:00

REPO=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
UPDATER=$REPO/components/update-engine
. "$REPO/tests/updater/seed-runtime.sh"
WORK=$(mktemp -d "${TMPDIR:-/tmp}/vward-updater-test.XXXXXX")
trap 'rm -rf "$WORK"' EXIT HUP INT TERM

passed=0
failed=0

case_number=0
pass() { passed=$((passed + 1)); case_number=$((case_number + 1)); printf 'ok %s - %s\n' "$case_number" "$1"; }
fail() { failed=$((failed + 1)); case_number=$((case_number + 1)); printf 'not ok %s - %s\n' "$case_number" "$1"; }
expect_code() {
    name=$1 expected=$2
    shift 2
    set +e
    "$@" >"$WORK/last.out" 2>&1
    actual=$?
    set -e
    if [ "$actual" -eq "$expected" ]; then
        pass "$name"
    else
        sed 's/^/  # /' "$WORK/last.out"
        fail "$name (expected $expected, got $actual)"
    fi
}

openssl genpkey -algorithm ED25519 -out "$WORK/private.pem" >/dev/null 2>&1
openssl pkey -in "$WORK/private.pem" -pubout -out "$WORK/public.pem" >/dev/null 2>&1

new_root() {
    ROOT=$WORK/root-$1
    mkdir -p "$ROOT/opt/etc/vward" "$ROOT/opt/share/vward" "$ROOT/opt/bin" \
        "$ROOT/opt/share/vward/console/www" "$ROOT/opt/var/lib/vward/updater"
    cp "$WORK/public.pem" "$ROOT/opt/etc/vward/update-public.pem"
    printf '%s\n' '0.1.0-dev' > "$ROOT/opt/share/vward/VERSION"
    printf '%s\n' old > "$ROOT/opt/bin/vward-route.sh"
    printf '%s\n' wan > "$ROOT/opt/bin/vward-wan-guard.sh"
    printf '%s\n' html > "$ROOT/opt/share/vward/console/www/index.html"
    CONFIG=$ROOT/opt/etc/vward/update.conf
    {
        printf '%s\n' 'update_enabled=1' 'auto_apply=0' 'channel=dev'
        printf 'public_key_file=%s\n' "$ROOT/opt/etc/vward/update-public.pem"
        printf 'current_version_file=%s\n' "$ROOT/opt/share/vward/VERSION"
        printf '%s\n' 'minimum_free_kb=1' 'barrier_integration_ready=1' 'safe_window_start=00:00' 'safe_window_end=23:59'
    } > "$CONFIG"
    seed_runtime "$ROOT" || exit 1
}

make_package() {
    label=$1
    PKGDIR=$WORK/package-$label
    mkdir -p "$PKGDIR/files"
    printf '%s\n' "new-$label" > "$PKGDIR/files/vward-route.sh"
    printf '%s\n' "wan-$label" > "$PKGDIR/files/vward-wan-guard.sh"
    digest=$(sha256sum "$PKGDIR/files/vward-route.sh" | awk '{print $1}')
    wan_digest=$(sha256sum "$PKGDIR/files/vward-wan-guard.sh" | awk '{print $1}')
    jq -n --arg digest "$digest" --arg wan_digest "$wan_digest" '{schema:1,files:[{source:"files/vward-route.sh",target:"/opt/bin/vward-route.sh",sha256:$digest,mode:"0755",component:"route-tools",restart_policy:"none",config_policy:"program-only"},{source:"files/vward-wan-guard.sh",target:"/opt/bin/vward-wan-guard.sh",sha256:$wan_digest,mode:"0755",component:"wan-guard",restart_policy:"none",config_policy:"program-only"}]}' > "$PKGDIR/package-manifest.json"
    PACKAGE=$WORK/package-$label.tar.gz
    tar -czf "$PACKAGE" -C "$PKGDIR" .
}

make_manifest() {
    label=$1 priority=$2 sequence=$3 version=$4 product_baseline=${5:-0.1.0-dev}
    sha=$(sha256sum "$PACKAGE" | awk '{print $1}')
    size=$(wc -c < "$PACKAGE" | tr -d ' ')
    MANIFEST=$WORK/manifest-$label.json
    signed=$WORK/signed-$label.json
    jq -n --arg version "$version" --arg product_baseline "$product_baseline" --arg priority "$priority" --arg sha "$sha" --argjson size "$size" --argjson sequence "$sequence" \
      '{schema:1,update_id:("test-"+($sequence|tostring)+"-"+$priority),sequence:$sequence,version:$version,channel:"dev",priority:$priority,published_at:"2026-09-07T00:00:00Z",min_updater_version:"1.0.0",package:{url:"https://example.invalid/package.tar.gz",sha256:$sha,size:$size},compatibility:{min_vward:$product_baseline,max_vward:$product_baseline},affected_components:["route-tools","wan-guard"],affected_services:[],health_profile:"default",requires_reboot:false,rollback_policy:"automatic",signature:{algorithm:"Ed25519",key_id:"test-key"}}' > "$signed"
    jq -cS . "$signed" > "$signed.canonical"
    openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$signed.canonical" -out "$signed.sig"
    signature=$(openssl base64 -A -in "$signed.sig")
    jq -n --slurpfile signed "$signed" --arg signature "$signature" '{signed:$signed[0],signature:$signature}' > "$MANIFEST"
}

run_update() {
    VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_MANIFEST=$MANIFEST VWARD_TEST_PACKAGE=$PACKAGE \
        "$UPDATER/vward-update.sh" "$@"
}

for item in ROUTINE IMPORTANT CRITICAL; do
    new_root "priority-$item"
    make_package "priority-$item"
    make_manifest "priority-$item" "$item" 1 0.1.1-dev
    expect_code "priority $item validates" 0 run_update --dry-run
done

# Use independently signed fixtures, not a rewrite of signed version strings.
for legacy in 0.2.0-rc.2.fix.39.31 0.2.0-rc.2.fix.40 0.2.0-rp.2; do
    new_root "stable-$legacy"; make_package "stable-$legacy"
    printf '%s\n' "$legacy" > "$ROOT/opt/share/vward/VERSION"
    printf 'installed_version=%s\ninstalled_update_id=old\nlast_sequence=5\nmanifest_hash=old\nlast_health_check=old\n' "$legacy" > "$ROOT/opt/var/lib/vward/updater/committed.state"
    make_manifest "stale-$legacy" CRITICAL 4 2.0 "$legacy"
    expect_code "2.0 rejects a stale sequence over $legacy" 32 run_update --apply
    make_manifest "stable-$legacy" CRITICAL 6 2.0 "$legacy"
    expect_code "signed 2.0 installs over $legacy" 0 run_update --apply
    expect_code "2.0 stays canonical in committed state over $legacy" 0 grep -qx 'installed_version=2.0' "$ROOT/opt/var/lib/vward/updater/committed.state"
    make_manifest "equivalent-$legacy" CRITICAL 7 2.0.0 2.0.0
    expect_code '2.0.0 cannot supersede equivalent 2.0' 32 run_update --apply
done

new_root stable-health; make_package stable-health
make_manifest stable-health CRITICAL 1 2.0
expect_code '2.0 health failure rolls back' 41 env VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" VWARD_TEST_MANIFEST="$MANIFEST" VWARD_TEST_PACKAGE="$PACKAGE" VWARD_TEST_FORCE_HEALTH_FAIL=1 "$UPDATER/vward-update.sh" --apply
expect_code '2.0 rollback restores the original program file' 0 grep -qx old "$ROOT/opt/bin/vward-route.sh"

new_root malformed; make_package malformed; make_manifest malformed ROUTINE 1 0.1.1-dev
jq 'del(.signed.package.sha256)' "$MANIFEST" > "$MANIFEST.bad" && MANIFEST=$MANIFEST.bad
expect_code 'malformed manifest rejected' 31 run_update --dry-run

new_root package-sha; make_package package-sha; make_manifest package-sha ROUTINE 1 0.1.1-dev
printf x >> "$PACKAGE"
expect_code 'package digest mismatch rejected' 31 run_update --dry-run

new_root signature; make_package signature; make_manifest signature ROUTINE 1 0.1.1-dev
jq '.signature="AAAA"' "$MANIFEST" > "$MANIFEST.bad" && MANIFEST=$MANIFEST.bad
expect_code 'invalid signature rejected' 31 run_update --dry-run

new_root replay; make_package replay; make_manifest replay ROUTINE 1 0.1.1-dev
    printf 'installed_version=0.1.0-dev\ninstalled_update_id=old\nlast_sequence=1\nmanifest_hash=old\nlast_health_check=old\n' > "$ROOT/opt/var/lib/vward/updater/committed.state"
set +e
run_update --dry-run >/dev/null 2>&1; replay_code=$?
new_root downgrade; make_package downgrade; make_manifest downgrade ROUTINE 1 0.0.9
run_update --dry-run >/dev/null 2>&1; downgrade_code=$?
set -e
[ "$replay_code" -eq 32 ] && [ "$downgrade_code" -eq 32 ] && pass 'downgrade and replay rejected' || fail 'downgrade/replay rejection'

new_root compatibility; make_package compatibility; make_manifest compatibility ROUTINE 1 0.1.1-dev
jq '.compatibility.min_vward="0.2.0"' "$WORK/signed-compatibility.json" > "$WORK/signed-compatibility.changed"
mv "$WORK/signed-compatibility.changed" "$WORK/signed-compatibility.json"
jq -cS . "$WORK/signed-compatibility.json" > "$WORK/re-sign"
openssl pkeyutl -sign -inkey "$WORK/private.pem" -rawin -in "$WORK/re-sign" -out "$WORK/re-sign.sig"
sig=$(openssl base64 -A -in "$WORK/re-sign.sig")
jq -n --slurpfile signed "$WORK/signed-compatibility.json" --arg signature "$sig" '{signed:$signed[0],signature:$signature}' > "$MANIFEST"
expect_code 'incompatible current version rejected' 32 run_update --dry-run

new_root space; make_package space; make_manifest space CRITICAL 1 0.1.1-dev
printf '%s\n' 'minimum_free_kb=999999999999' >> "$CONFIG"
expect_code 'insufficient free space blocks apply' 33 run_update --apply

new_root download; make_package download; make_manifest download ROUTINE 1 0.1.1-dev
printf broken > "$PACKAGE"
expect_code 'interrupted package rejected' 31 run_update --dry-run

new_root install; make_package install; make_manifest install CRITICAL 1 0.1.1-dev
set +e
VWARD_TEST_FAIL_INSTALL_AT=2 run_update --apply >/dev/null 2>&1
code=$?
set -e
[ "$code" -eq 40 ] && [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = old ] && pass 'install failure rolls back' || fail 'install failure rollback'

new_root health; make_package health; make_manifest health CRITICAL 1 0.1.1-dev
set +e
VWARD_TEST_FORCE_HEALTH_FAIL=1 run_update --apply >"$WORK/health.out" 2>&1
code=$?
set -e
if [ "$code" -eq 41 ] && [ "$(cat "$ROOT/opt/bin/vward-route.sh")" = old ]; then
    pass 'health failure rolls back'
else
    sed 's/^/  # /' "$WORK/health.out"
    printf '  # code=%s content=%s phase=%s\n' "$code" "$(cat "$ROOT/opt/bin/vward-route.sh")" "$(sed -n 's/^phase=//p' "$ROOT/opt/var/lib/vward/updater/journal.state" 2>/dev/null || :)"
    fail 'health failure rollback'
fi

new_root rollback; make_package rollback; make_manifest rollback CRITICAL 1 0.1.1-dev
run_update --apply >/dev/null 2>&1
expect_code 'explicit rollback succeeds' 0 env VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" "$UPDATER/vward-update-rollback.sh"

new_root interrupted-rollback; make_package interrupted-rollback; make_manifest interrupted-rollback CRITICAL 1 0.1.1-dev
run_update --apply >/dev/null 2>&1
expect_code 'interrupted rollback is reported' 42 env VWARD_TEST_FAIL_ROLLBACK_AT=1 VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" "$UPDATER/vward-update-rollback.sh"

new_root recovery; make_package recovery; make_manifest recovery CRITICAL 1 0.1.1-dev
mkdir -p "$ROOT/opt/var/backups/vward/recovery/files/opt/bin"
cp "$ROOT/opt/bin/vward-route.sh" "$ROOT/opt/var/backups/vward/recovery/files/opt/bin/vward-route.sh"
recovery_sha=$(sha256sum "$ROOT/opt/bin/vward-route.sh" | awk '{print $1}')
printf '/opt/bin/vward-route.sh\t1\t644\t%s\t%s\n' "$recovery_sha" "$recovery_sha" > "$ROOT/opt/var/backups/vward/recovery/files.tsv"
printf '0\n' > "$ROOT/opt/var/backups/vward/recovery/committed.existed"
recovery_index_sha=$(sha256sum "$ROOT/opt/var/backups/vward/recovery/files.tsv" | awk '{print $1}')
printf 'index_sha=%s\ncommitted_sha=-\n' "$recovery_index_sha" > "$ROOT/opt/var/backups/vward/recovery/backup.meta"
printf 'phase=INSTALLING\nactive_backup=%s\n' "$ROOT/opt/var/backups/vward/recovery" > "$ROOT/opt/var/lib/vward/updater/journal.state"
expect_code 'interrupted transaction recovers' 0 env VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" "$UPDATER/vward-update.sh" --recover

new_root bootstrap
mkdir -p "$ROOT/opt/share/vward/updater/slot-a"
printf '#!/bin/sh\nexit 0\n' > "$ROOT/opt/share/vward/updater/slot-a/vward-update.sh"
chmod 755 "$ROOT/opt/share/vward/updater/slot-a/vward-update.sh"
ln -s slot-a "$ROOT/opt/share/vward/updater/current"
expect_code 'stable bootstrap hands off to current slot' 0 env VWARD_ROOT_PREFIX="$ROOT" "$UPDATER/vward-update-bootstrap.sh" --status

# Owner 2026-11-01: an update found on «Разработка» (dev) must never be applied after the
# router was switched to «Стабильная» (main) - not by the schedule, not by «Установить», not
# after a reboot; back on dev it is applied as usual. Everything else stays as it is.
FEED=https://raw.githubusercontent.com/Owner/Repo
feed_set() { sed -i '/^manifest_url=/d' "$CONFIG"; printf 'manifest_url=%s/%s/updates/dev/update-manifest.json\n' "$FEED" "$1" >> "$CONFIG"; }
route_now() { cat "$ROOT/opt/bin/vward-route.sh"; }
new_root feed-switch; make_package feed-switch; make_manifest feed-switch ROUTINE 1 0.1.1-dev
feed_set dev
expect_code 'feed: update found on dev is pending' 0 run_update --check
grep -q "^feed=$FEED/dev/" "$ROOT/opt/var/lib/vward/updater/pending/pending.state" && pass 'feed: pending records the feed it came from' || fail 'feed: pending has no feed'
feed_set main
cp "$CONFIG" "$WORK/conf-main"
expect_code 'feed: dev update refused on main (schedule / Install / after reboot)' 32 run_update --apply-pending
if [ "$(route_now)" = old ] && [ -r "$ROOT/opt/var/lib/vward/updater/pending/manifest.json" ] && cmp -s "$CONFIG" "$WORK/conf-main" &&
    [ "$(sed -n 's/^phase=//p' "$ROOT/opt/var/lib/vward/updater/journal.state" | tail -n 1)" = IDLE ]; then
    pass 'feed: nothing applied, pending, channel and settings kept, phase IDLE'
else
    fail "feed: state after refusal (route=$(route_now))"
fi
expect_code 'feed: refused again on retry (idempotent)' 32 run_update --apply-pending
feed_set dev
expect_code 'feed: back on dev (dev -> main -> dev) the same update applies' 0 run_update --apply-pending
[ "$(route_now)" = new-feed-switch ] && pass 'feed: applied after returning to dev' || fail 'feed: not applied on dev'

# The channel changed while the update was downloading: checked again inside the barrier.
new_root feed-race; make_package feed-race; make_manifest feed-race ROUTINE 1 0.1.1-dev
feed_set dev
expect_code 'feed race: pending on dev' 0 run_update --check
expect_code 'feed race: switch during download refused inside the barrier' 32 env VWARD_TEST_FEED_BEFORE_BARRIER="$FEED/main/updates/dev/update-manifest.json" \
    VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" VWARD_TEST_MANIFEST="$MANIFEST" VWARD_TEST_PACKAGE="$PACKAGE" "$UPDATER/vward-update.sh" --apply-pending
[ "$(route_now)" = old ] && [ ! -e "$ROOT/tmp/vward-update.lock" ] && pass 'feed race: nothing written, barrier released' || fail 'feed race: written or barrier left'
# The same race on a direct «Проверить и установить» (no pending update yet).
new_root feed-race-direct; make_package feed-race-direct; make_manifest feed-race-direct CRITICAL 1 0.1.1-dev
feed_set dev
expect_code 'feed race: direct apply refused when the channel changes mid-way' 32 env VWARD_TEST_FEED_BEFORE_BARRIER="$FEED/main/updates/dev/update-manifest.json" \
    VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" VWARD_TEST_MANIFEST="$MANIFEST" VWARD_TEST_PACKAGE="$PACKAGE" "$UPDATER/vward-update.sh" --apply
[ "$(route_now)" = old ] && pass 'feed race: direct apply wrote nothing' || fail 'feed race: direct apply wrote'

# A pending update stored by an engine without the binding (2.0.9 - the engine that installs
# this one and hands the run over): it is not used as it is; the configured feed is read again.
new_root feed-legacy; make_package feed-legacy; make_manifest feed-legacy ROUTINE 1 0.1.1-dev
feed_set dev
expect_code 'feed legacy: pending on dev' 0 run_update --check
sed -i '/^feed=/d' "$ROOT/opt/var/lib/vward/updater/pending/pending.state"
expect_code 'feed legacy: unbound pending - the configured feed is read again and applied' 0 run_update --apply-pending
[ "$(route_now)" = new-feed-legacy ] && pass 'feed legacy: applied from the configured feed' || fail 'feed legacy: not applied'
# Unbound pending while the configured feed offers an older build: nothing is applied.
new_root feed-legacy-old; make_package feed-legacy-old; make_manifest feed-legacy-old ROUTINE 1 0.1.1-dev
feed_set dev
expect_code 'feed legacy old: pending on dev' 0 run_update --check
sed -i '/^feed=/d' "$ROOT/opt/var/lib/vward/updater/pending/pending.state"
feed_set main
make_manifest feed-legacy-old-main ROUTINE 1 0.0.9
expect_code 'feed legacy old: the configured feed only has an older build - refused' 32 run_update --apply-pending
[ "$(route_now)" = old ] && pass 'feed legacy old: nothing written' || fail 'feed legacy old: written'

# Own feed (custom manifest_url) and the retired beta branch are bound the same way.
new_root feed-custom; make_package feed-custom; make_manifest feed-custom ROUTINE 1 0.1.1-dev
printf 'manifest_url=https://mirror.example/vward/update-manifest.json\n' >> "$CONFIG"
expect_code 'feed custom: pending on own feed' 0 run_update --check
expect_code 'feed custom: applies on the same feed' 0 run_update --apply-pending
new_root feed-beta; make_package feed-beta; make_manifest feed-beta ROUTINE 1 0.1.1-dev
feed_set beta
expect_code 'feed beta: pending on beta' 0 run_update --check
expect_code 'feed beta: applies while still on beta' 0 run_update --apply-pending

printf '1..%s\n' "$((passed + failed))"
[ "$failed" -eq 0 ]
