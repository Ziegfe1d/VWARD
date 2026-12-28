#!/bin/sh
# Release rehearsal: builds the real candidate from this tree, signs it through
# scripts/prepare-dev-release.sh with a throwaway key, applies it over a root that
# models an installed 0.1.9-beta router, checks the full health profile and rolls
# it back. When origin/beta is available the root is seeded with the files of the
# real signed beta packages; otherwise with a beta VERSION only.

set -eu

REPO=$(CDPATH= cd -- "$(dirname -- "$0")/../.." && pwd)
UPDATER=$REPO/components/update-engine
WORK=$(mktemp -d "${TMPDIR:-/tmp}/vward-release-rehearsal.XXXXXX")
trap 'rm -rf "$WORK"' EXIT HUP INT TERM

BETA_VERSION=0.1.9-beta
BETA_SEQUENCE=2026091701
SEQUENCE=$((BETA_SEQUENCE + 1))
VERSION=$(sed -n '1p' "$REPO/VERSION")

passed=0
failed=0
n=0
pass() { passed=$((passed + 1)); n=$((n + 1)); printf 'ok %s - %s\n' "$n" "$1"; }
fail() { failed=$((failed + 1)); n=$((n + 1)); printf 'not ok %s - %s\n' "$n" "$1"; }
check() { name=$1; shift; if "$@"; then pass "$name"; else fail "$name"; fi; }

openssl genpkey -algorithm ED25519 -out "$WORK/private.pem" >/dev/null 2>&1
openssl pkey -in "$WORK/private.pem" -pubout -out "$WORK/public.pem" >/dev/null 2>&1

# A rehearsal key must never reach the feed.
feed_before=$(sha256sum "$REPO/updates/dev/update-manifest.json" | awk '{print $1}')
set +e
VWARD_SIGNING_KEY_FILE=$WORK/private.pem VWARD_REHEARSAL_PUBLIC_KEY=$WORK/public.pem \
    "$REPO/scripts/prepare-dev-release.sh" "$WORK/refused" "$SEQUENCE" "$BETA_VERSION" --stage >/dev/null 2>&1
code=$?
set -e
feed_after=$(sha256sum "$REPO/updates/dev/update-manifest.json" | awk '{print $1}')
check 'rehearsal key cannot be staged' test "$code" -ne 0 -a "$feed_before" = "$feed_after" -a ! -e "$WORK/refused"

VWARD_SIGNING_KEY_FILE=$WORK/private.pem VWARD_REHEARSAL_PUBLIC_KEY=$WORK/public.pem \
    "$REPO/scripts/prepare-dev-release.sh" "$WORK/release" "$SEQUENCE" "$BETA_VERSION" > "$WORK/release.out"
MANIFEST=$WORK/release/update-manifest.json
PACKAGE=$WORK/release/candidate/vward-$VERSION.tar.gz
check 'release script signs the real candidate' grep -qx 'PUBLISH_READY=YES' "$WORK/release.out"
manifest_ok() { jq -e --arg v "$VERSION" --argjson s "$SEQUENCE" '.signed.version == $v and .signed.sequence == $s and .signed.health_profile == "full"' "$MANIFEST" >/dev/null; }
check 'manifest names this VERSION and sequence' manifest_ok
check 'manifest package digest matches the candidate' \
    test "$(jq -r '.signed.package.sha256' "$MANIFEST")" = "$(sha256sum "$PACKAGE" | awk '{print $1}')"
V2_MANIFEST=$WORK/release/v2/manifest.json
check 'signed native core assets and v1 cap verified' python3 "$REPO/tests/updater/check-routing-core-delivery.py" --release "$WORK/release" --public-key "$WORK/public.pem"
CORE_EMULATOR=$(command -v qemu-mipsel-static) || { echo 'missing qemu-mipsel-static for native delivery rehearsal'; exit 1; }
CORE_TARGET=/opt/share/vward/core/vward-core.release-candidate
CORE_DIGEST=$(jq -er '.signed.routing_core[] | select(.arch=="mipsle") | .raw_sha256' "$V2_MANIFEST")
floor=$(sed -n 's/^VU_CORE_DELIVERY_ENGINE_FLOOR=//p' "$UPDATER/vward-update-common-base.sh")
check 'v1 and v2 require the signed core-delivery updater floor' sh -c '[ "$(jq -r .signed.min_updater_version "$1")" = "$3" ] && [ "$(jq -r .signed.min_updater_version "$2")" = "$3" ]' sh "$MANIFEST" "$V2_MANIFEST" "$floor"

ROOT=$WORK/root
mkdir -p "$ROOT/opt/etc/vward" "$ROOT/opt/share/vward" "$ROOT/opt/var/lib/vward/updater"
seed=minimal
if git -C "$REPO" rev-parse --verify -q origin/beta >/dev/null 2>&1; then
    seed=beta-packages
    for v in $(git -C "$REPO" ls-tree --name-only origin/beta updates/dev/packages/ | sed -n 's|.*/vward-\(.*\)\.tar\.gz$|\1|p' | sort -V); do
        old=$WORK/beta-$v
        mkdir -p "$old"
        git -C "$REPO" show "origin/beta:updates/dev/packages/vward-$v.tar.gz" > "$old.tar.gz"
        tar -xzf "$old.tar.gz" -C "$old" 2>/dev/null || continue
        [ -r "$old/package-manifest.json" ] || continue
        jq -r '.files[] | [.source, .target] | @tsv' "$old/package-manifest.json" |
        while IFS="$(printf '\t')" read -r source target; do
            mkdir -p "$ROOT$(dirname "$target")"
            cp "$old/$source" "$ROOT$target"
        done
    done
fi
printf '%s\n' "$BETA_VERSION" > "$ROOT/opt/share/vward/VERSION"
printf 'installed_version=%s\ninstalled_update_id=vward-%s\nlast_sequence=%s\nmanifest_hash=beta\nlast_health_check=beta\n' \
    "$BETA_VERSION" "$BETA_VERSION" "$BETA_SEQUENCE" > "$ROOT/opt/var/lib/vward/updater/committed.state"
cp "$WORK/public.pem" "$ROOT/opt/etc/vward/update-public.pem"
CONFIG=$ROOT/opt/etc/vward/update.conf
{
    printf '%s\n' 'update_enabled=1' 'auto_apply=0' 'channel=dev'
    printf 'public_key_file=%s\n' "$ROOT/opt/etc/vward/update-public.pem"
    printf 'current_version_file=%s\n' "$ROOT/opt/share/vward/VERSION"
    printf '%s\n' 'minimum_free_kb=1' 'barrier_integration_ready=1' 'apply_window=any'
} > "$CONFIG"
printf '# seed=%s\n' "$seed"
# Production fix.40 requires the independently adopted signed v2 engine,
# even when delivering the v1 archive. Seed a previous slot from exact 39.31
# blobs, then adopt this rehearsal's signed engine before product apply.
SLOTS=$ROOT/opt/share/vward/updater
mkdir -p "$SLOTS/slots/A" "$WORK/adopt-engine"
old=$REPO/tests/updater/fixtures/39.31/v2.json
jq -r '.signed.engine.files[] | [.name,.sha256,.mode] | @tsv' "$old" |
while IFS="$(printf '\t')" read -r name sha mode; do
    cp "$REPO/updates/dev/v2/files/$sha" "$SLOTS/slots/A/$name" && chmod "$mode" "$SLOTS/slots/A/$name" || exit 1
done
ln -s "$SLOTS/slots/A" "$SLOTS/current"
jq -r '.signed.engine.files[] | [.name,.sha256,.mode] | @tsv' "$V2_MANIFEST" |
while IFS="$(printf '\t')" read -r name sha mode; do
    cp "$WORK/release/v2/files/$sha" "$WORK/adopt-engine/$name" && chmod "$mode" "$WORK/adopt-engine/$name" || exit 1
done
check 'signed updater adopts before v1 package apply' env VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" VWARD_UPDATER_ROOT="$SLOTS" "$WORK/adopt-engine/vward-update.sh" --engine-adopt "$WORK/adopt-engine" "$V2_MANIFEST"
check 'the active updater has the exact signed v2 receipt' cmp -s "$SLOTS/current/engine-release-manifest.json" "$V2_MANIFEST"

# The owner had an actual pre-update core different from the old S91 pin;
# preserve those exact bytes even when no historical pinned build is available.
OLD_CORE=$ROOT/opt/share/vward/core/vward-core
mkdir -p "$(dirname "$OLD_CORE")"
if [ ! -e "$OLD_CORE" ]; then
    printf '#!/bin/sh\n: previous actual core fixture\n' > "$OLD_CORE"
    chmod 0755 "$OLD_CORE"
fi
OLD_CORE_DIGEST=$(sha256sum "$OLD_CORE" | awk '{print $1}')
[ "$OLD_CORE_DIGEST" != "$CORE_DIGEST" ] || exit 1

# Snapshot of the beta root: every file with its digest.
snapshot() { (cd "$ROOT/opt" && find . -type f ! -path './var/*' ! -path './etc/vward/update.conf' -exec sha256sum {} + | LC_ALL=C sort -k2); }
snapshot > "$WORK/before.sums"

run_update() {
    VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_MANIFEST=$MANIFEST VWARD_TEST_PACKAGE=$PACKAGE VWARD_TEST_FILES_DIR=$WORK/release/v2/files VWARD_TEST_CORE_ARCH=mipsle VWARD_TEST_CORE_EMULATOR=$CORE_EMULATOR \
        "$SLOTS/current/vward-update.sh" "$@"
}

set +e
run_update --apply > "$WORK/apply.out" 2>&1
code=$?
set -e
[ "$code" -eq 0 ] || sed 's/^/  # /' "$WORK/apply.out"
check "beta $BETA_VERSION upgrades to $VERSION" test "$code" -eq 0
check 'native core staged without touching the active executable' test "$(sha256sum "$ROOT$CORE_TARGET" | awk '{print $1}')" = "$CORE_DIGEST" -a "$(sha256sum "$OLD_CORE" | awk '{print $1}')" = "$OLD_CORE_DIGEST"
check 'installed VERSION is the candidate' test "$(cat "$ROOT/opt/share/vward/VERSION")" = "$VERSION"

mismatch=0
tar -xzOf "$PACKAGE" ./package-manifest.json | jq -r '.files[] | [.target, .sha256, .mode] | @tsv' > "$WORK/targets.tsv"
while IFS="$(printf '\t')" read -r target sha mode; do
    [ "$(sha256sum "$ROOT$target" 2>/dev/null | awk '{print $1}')" = "$sha" ] || { printf '  # digest %s\n' "$target"; mismatch=1; }
    [ "$mode" != 0755 ] || [ -x "$ROOT$target" ] || { printf '  # mode %s\n' "$target"; mismatch=1; }
done < "$WORK/targets.tsv"
check 'every package target matches its signed digest and mode' test "$mismatch" -eq 0

health_ok() { VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG "$SLOTS/current/vward-update-health.sh" full >/dev/null 2>&1; }
check 'full health profile passes on the upgraded root' health_ok

# Files the candidate does not own stay as they were on the beta router.
untouched=0
{ cut -f1 "$WORK/targets.tsv"; printf '%s\n' "$CORE_TARGET"; } | sed 's|^/opt|.|' | LC_ALL=C sort > "$WORK/owned"
awk 'NR==FNR {owned[$1]=1; next} !($2 in owned)' "$WORK/owned" "$WORK/before.sums" > "$WORK/foreign.before"
snapshot | awk 'NR==FNR {owned[$1]=1; next} !($2 in owned)' "$WORK/owned" - > "$WORK/foreign.after"
cmp -s "$WORK/foreign.before" "$WORK/foreign.after" || untouched=1
check 'files outside the package are untouched' test "$untouched" -eq 0

set +e
run_update --apply > "$WORK/replay.out" 2>&1
code=$?
set -e
check 'the same manifest is not applied twice' test "$code" -ne 0 -a "$code" -ne 40 -a "$code" -ne 41

# The rollback fixture models the post-commit activation's atomic disk change;
# the independent S91 fixture actually installs offline via its control path.
cp -p "$ROOT$CORE_TARGET" "$OLD_CORE"
set +e
env VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" "$SLOTS/current/vward-update-rollback.sh" > "$WORK/rollback.out" 2>&1
code=$?
set -e
[ "$code" -eq 0 ] || sed 's/^/  # /' "$WORK/rollback.out"
check 'rollback returns to beta' test "$code" -eq 0
snapshot > "$WORK/after.sums"
if cmp -s "$WORK/before.sums" "$WORK/after.sums"; then
    pass 'rollback restores every beta file and removes new ones'
else
    diff "$WORK/before.sums" "$WORK/after.sums" | sed -n '1,20s/^/  # /p'
    fail 'rollback restores every beta file and removes new ones'
fi
check 'VERSION after rollback is beta' test "$(cat "$ROOT/opt/share/vward/VERSION")" = "$BETA_VERSION"
check 'rollback removes newly staged core' test ! -e "$ROOT$CORE_TARGET"
check 'rollback restores actual prior core digest' test "$(sha256sum "$OLD_CORE" | awk '{print $1}')" = "$OLD_CORE_DIGEST"
# Same release's per-file path is also authenticated and must stage the native
# candidate independently of later curl; automatic rollback remains separate.
printf '\nupdate_method=files\n' >> "$CONFIG"
set +e
VWARD_ROOT_PREFIX=$ROOT VWARD_UPDATE_CONFIG=$CONFIG VWARD_TEST_MANIFEST=$V2_MANIFEST VWARD_TEST_FILES_DIR=$WORK/release/v2/files \
    VWARD_TEST_CORE_ARCH=mipsle VWARD_TEST_CORE_EMULATOR=$CORE_EMULATOR "$SLOTS/current/vward-update.sh" --apply > "$WORK/files.out" 2>&1
code=$?
set -e
[ "$code" -eq 0 ] || sed 's/^/  # /' "$WORK/files.out"
check 'per-file release stages the same native core' test "$code" -eq 0 -a "$(sha256sum "$ROOT$CORE_TARGET" | awk '{print $1}')" = "$CORE_DIGEST" -a "$(sha256sum "$OLD_CORE" | awk '{print $1}')" = "$OLD_CORE_DIGEST"
check 'per-file update method recorded' grep -qx 'last_method=files' "$ROOT/opt/var/lib/vward/updater/method.state"
check 'per-file rollback returns to beta' env VWARD_ROOT_PREFIX="$ROOT" VWARD_UPDATE_CONFIG="$CONFIG" "$SLOTS/current/vward-update-rollback.sh"
check 'per-file rollback removes stage' test ! -e "$ROOT$CORE_TARGET"
snapshot > "$WORK/after-files.sums"
check 'per-file rollback restores beta byte-for-byte' cmp -s "$WORK/before.sums" "$WORK/after-files.sums"

printf '1..%s\n' "$((passed + failed))"
[ "$failed" -eq 0 ]
