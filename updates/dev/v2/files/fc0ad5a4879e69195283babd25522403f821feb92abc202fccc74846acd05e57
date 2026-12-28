#!/bin/sh

set -u

SELF_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd -P)
. "$SELF_DIR/vward-update-common.sh"
# «This run is the new engine VERSION, started by the old one»: for this process only, and only
# for that version. Left exported as «1», it went on to every program the run restarted (crond
# after an update) and from there to every later run, which then never installed a newer engine
# (Viva 2026-10-12: 2.0.7 kept after fix.26).
VU_ENGINE_SWITCHED=${VWARD_ENGINE_SWITCHED:-}
unset VWARD_ENGINE_SWITCHED

usage() {
    printf '%s\n' 'Usage: vward-update.sh --status|--status-components|--status-dns-candidate|--check|--dry-run|--apply|--apply-pending|--install|--rollback|--recover'
    printf '%s\n' '       vward-update.sh --apply-pending-dns MANIFEST_HASH'
    printf '%s\n' '       vward-update.sh --self-test MANIFEST | --engine-adopt DIR MANIFEST | --engine-revert'
}

cleanup() {
    vu_barrier_leave || :
    vu_runtime_resume || vu_log ERROR "Runtime resume failed"
    if [ -n "${dry_run_staging:-}" ]; then
        case "$dry_run_staging" in */tmp/vward-updater-dryrun.*) rm -rf "${dry_run_staging:?}" ;; esac
    fi
    if [ -n "${transaction_staging:-}" ]; then
        case "$transaction_staging" in "$VU_STAGING_DIR"/transaction.*) rm -rf "${transaction_staging:?}" ;; esac
    fi
    for transient in update-manifest.json whole-manifest.json signed.json signature.bin; do
        rm -f "$VU_STAGING_DIR/$transient"
    done
    vu_lock_release || :
}

fetch_and_verify_manifest() {
    mkdir -p "$VU_STAGING_DIR" || return "$VU_INSTALL_ERROR"
    manifest=$VU_STAGING_DIR/update-manifest.json
    if [ "${use_pending_manifest:-0}" = 1 ] && [ -r "$VU_PENDING_DIR/manifest.json" ] &&
        ! grep -q '^feed=' "$VU_PENDING_DIR/pending.state" 2>/dev/null; then
        # Stored by an engine without the binding (2.0.9, the engine that installs this one):
        # where it came from is not known, so it is not used. The feed update.conf names now
        # is read again instead, with every check - the same update when that feed offers it.
        vu_log INFO "Pending update has no recorded feed; reading the configured feed again"
        use_pending_manifest=0
    fi
    if [ "${use_pending_manifest:-0}" = 1 ]; then
        [ -r "$VU_PENDING_DIR/manifest.json" ] || return "$VU_NO_UPDATE"
        vu_feed_bound || { VU_FEED_BLOCKED=1; return "$VU_COMPAT_ERROR"; }
        cp "$VU_PENDING_DIR/manifest.json" "$manifest" || return "$VU_VERIFY_ERROR"
    elif [ -n "${VWARD_LOCAL_MANIFEST:-}" ]; then
        case "$VWARD_LOCAL_MANIFEST" in "$VU_STAGING_DIR"/*) ;; *) return "$VU_VERIFY_ERROR" ;; esac
        cp "$VWARD_LOCAL_MANIFEST" "$manifest" || return "$VU_VERIFY_ERROR"
    elif [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_MANIFEST:-}" ]; then
        cp "$VWARD_TEST_MANIFEST" "$manifest" || return "$VU_VERIFY_ERROR"
    else
        [ -n "$manifest_url" ] || return "$VU_CONFIG_ERROR"
        # The per-file (v2) feed first, as the hourly watch reads it: a check
        # from the Panel must not put the full-package manifest in its place.
        # The v1 feed only for a channel without a v2 one.
        # Cold installation also needs the independently signed engine digest
        # list. Prefer v2; its matching v1 archive remains the full payload.
        feed_v2=$(vu_v2_url 2>/dev/null || :)
        feed_rc=44
        [ -z "$feed_v2" ] || { vu_fetch_feed "$feed_v2" "$manifest" "$max_manifest_size"; feed_rc=$?; }
        case "$feed_rc" in
            0) ;;
            44) vu_fetch_bounded "$manifest_url" "$manifest" "$max_manifest_size" || return "$VU_NETWORK_ERROR" ;;
            *) return "$VU_NETWORK_ERROR" ;;
        esac
    fi
    if [ -n "$expected_dns_manifest" ]; then
        [ "$use_pending_manifest" = 1 ] &&
            vu_dns_pending_candidate "$manifest" "$expected_dns_manifest" >/dev/null &&
            ! vu_engine_outdated "$manifest" || return "$VU_COMPAT_ERROR"
    fi
    manifest_bytes=$(wc -c < "$manifest" | tr -d ' ')
    [ "$manifest_bytes" -le "$max_manifest_size" ] || return "$VU_VERIFY_ERROR"
    if ! vu_manifest_validate_any "$manifest"; then
        vu_log WARN "Manifest structure check failed: schema=$(vu_manifest_schema "$manifest" || :) bytes=$manifest_bytes jq $(vu_tool_state jq -n 1)"
        return "$VU_VERIFY_ERROR"
    fi
    if ! vu_manifest_verify_signature "$manifest"; then
        vmv_kept=none
        [ ! -x "$(vu_openssl_dir)/openssl" ] || vmv_kept=$(vu_tool_state "$(vu_openssl_dir)/openssl" version)
        vmv_key=missing; [ ! -r "$public_key_file" ] || vmv_key=readable
        vu_log WARN "Manifest signature check failed: openssl $(vu_tool_state openssl version) kept_copy=$vmv_kept key=$vmv_key jq $(vu_tool_state jq -n 1)"
        return "$VU_VERIFY_ERROR"
    fi
    # Only a successfully authenticated offer can request a prerequisite.
    # A prospective engine passes every *other* normal release check, with
    # zero trust or pending writes. The old engine never admits this payload.
    offer_floor=$(jq -r '.signed.min_updater_version' "$manifest")
    if vu_semver_valid "$offer_floor" && vu_version_lt "$minimum_updater_version" "$offer_floor"; then
        offer_engine=$(jq -r '.signed.engine.version // empty' "$manifest")
        if [ "$(vu_manifest_schema "$manifest")" = 2 ] && vu_semver_valid "$offer_engine" &&
           ! vu_version_lt "$offer_engine" "$offer_floor"; then
            (vu_release_policy_for_engine "$manifest" 0 "$offer_engine") || return $?
            vu_engine_inventory_complete "$manifest" &&
                jq -e 'all(.signed.engine.files[]; .size > 0 and .size <= 4194304) and
                    ([.signed.engine.files[].size] | add <= 8388608)' "$manifest" >/dev/null ||
                return "$VU_VERIFY_ERROR"
            vu_feed_bound || { VU_FEED_BLOCKED=1; return "$VU_COMPAT_ERROR"; }
            VU_MANIFEST=$manifest
            return "$VU_ENGINE_REQUIRED"
        fi
        vu_log WARN "Signed newer engine unavailable: installed=$VU_ENGINE_VERSION required=$offer_floor"
        return "$VU_COMPAT_ERROR"
    fi
    if [ -n "${VWARD_BRIDGE_EXPECT:-}" ]; then
        [ "$(vu_signed_hash "$manifest")" = "$VWARD_BRIDGE_EXPECT" ] &&
            vu_engine_slots && [ "$SELF_DIR" = "$VU_ACTIVE_SLOT" ] &&
            cmp -s "$manifest" "$VU_ACTIVE_SLOT/engine-release-manifest.json" &&
            vu_engine_check_dir "$VU_ACTIVE_SLOT" "$manifest" || return "$VU_VERIFY_ERROR"
        unset VWARD_BRIDGE_EXPECT
    fi
    persist_trust_now=${persist_trust:-1}
    vu_manifest_check_policy "$manifest" "$persist_trust_now"
    policy_rc=$?
    case "$policy_rc" in
        "$VU_OK") ;;
        "$VU_NO_UPDATE"|"$VU_QUARANTINED") VU_MANIFEST=$manifest; return "$policy_rc" ;;
        *) return "$policy_rc" ;;
    esac
    # A per-file (v2) update checks its space once it knows which files change.
    if [ "$(vu_manifest_schema "$manifest")" = 1 ]; then
        vu_manifest_space_preflight "$manifest" || return "$VU_SAFETY_ERROR"
    fi
    if [ "${persist_pending:-1}" = 1 ]; then
        vu_pending_store "$manifest" || return "$VU_INSTALL_ERROR"
    fi
    VU_MANIFEST=$manifest
    return "$VU_OK"
}

archive_declared_size() {
    package=$1
    listing=$2
    tar -tvzf "$package" > "$listing" 2>/dev/null || return 1
    awk '
      BEGIN { sum=0 }
      {
        type=substr($1,1,1)
        if (type != "-" && type != "d") exit 2
        if (type == "-") {
          if ($3 !~ /^[0-9]+$/) exit 3
          sum += $3
        }
      }
      END { printf "%.0f\n", sum }
    ' "$listing"
}

unpack_whole_package() (
    manifest=$1
    mkdir -p "$whole_staging" || vu_die "$VU_INSTALL_ERROR" "Cannot create transaction staging"
    package=$whole_staging/package.tar.gz
    package_dir=$whole_staging/package
    expected=$(jq -r '.signed.package.sha256' "$manifest")
    expected_size=$(jq -r '.signed.package.size' "$manifest")
    expected_unpacked=$(vu_manifest_unpacked_size "$manifest") || vu_die "$VU_VERIFY_ERROR" "Missing or invalid unpacked size"
    [ "$expected_size" -le "$max_package_size" ] || vu_die "$VU_SAFETY_ERROR" "Package size exceeds configured maximum"
    [ "$expected_unpacked" -le "$max_unpacked_size" ] || vu_die "$VU_SAFETY_ERROR" "Unpacked size exceeds configured maximum"

    cached=$VU_PENDING_DIR/package.tar.gz
    if [ -r "$cached" ] && [ "$(wc -c < "$cached" | tr -d ' ')" = "$expected_size" ] &&
        [ "$(sha256sum "$cached" | awk '{print $1}')" = "$expected" ]; then
        cp "$cached" "$package" || vu_die "$VU_VERIFY_ERROR" "Cannot read pending package"
    elif [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_PACKAGE:-}" ]; then
        test_size=$(wc -c < "$VWARD_TEST_PACKAGE" | tr -d ' ')
        [ "$test_size" -le "$expected_size" ] || vu_die "$VU_VERIFY_ERROR" "Test package exceeds signed size"
        cp "$VWARD_TEST_PACKAGE" "$package" || vu_die "$VU_VERIFY_ERROR" "Cannot copy test package"
    else
        url=$(jq -r '.signed.package.url' "$manifest")
        vu_fetch_bounded "$url" "$package" "$expected_size" || vu_die "$VU_NETWORK_ERROR" "Package download failed or exceeded signed size"
    fi
    actual_size=$(wc -c < "$package" | tr -d ' ')
    [ "$actual_size" = "$expected_size" ] || vu_die "$VU_VERIFY_ERROR" "Package size mismatch"
    actual=$(sha256sum "$package" | awk '{print $1}')
    [ "$actual" = "$expected" ] || vu_die "$VU_VERIFY_ERROR" "Package SHA-256 mismatch"

    listing=$whole_staging/tar.list
    declared=$(archive_declared_size "$package" "$listing") || vu_die "$VU_VERIFY_ERROR" "Package links, special entries or malformed tar listing are forbidden"
    [ "$declared" -eq "$expected_unpacked" ] || vu_die "$VU_VERIFY_ERROR" "Signed unpacked size does not match archive"
    [ "$declared" -le "$max_unpacked_size" ] || vu_die "$VU_SAFETY_ERROR" "Archive unpacked size exceeds configured maximum"

    tar -tzf "$package" | while IFS= read -r member; do
        case "$member" in ''|..|/*|*../*|../*|*/..) exit 1 ;; esac
    done || vu_die "$VU_VERIFY_ERROR" "Unsafe package member path"

    mkdir -p "$package_dir" || vu_die "$VU_INSTALL_ERROR" "Cannot create package directory"
    tar -xzf "$package" -C "$package_dir" || vu_die "$VU_VERIFY_ERROR" "Package extraction failed"
    actual_unpacked=$(find "$package_dir" -type f -exec wc -c {} \; | awk '{sum += $1} END {print sum+0}')
    [ "$actual_unpacked" -eq "$expected_unpacked" ] || vu_die "$VU_VERIFY_ERROR" "Extracted size mismatch"
    vu_package_validate "$package_dir" "$manifest" || vu_die "$VU_VERIFY_ERROR" "Package/component registry validation failed"
)

download_and_unpack() {
    transaction_staging=$VU_STAGING_DIR/transaction.$$
    whole_staging=$transaction_staging/whole
    unpack_whole_package "$1" || {
        whole_unpack_rc=$?
        rm -rf "${whole_staging:?}" || vu_die "$VU_INSTALL_ERROR" "Cannot clear whole-package staging"
        return "$whole_unpack_rc"
    }
    if [ "${persist_pending:-1}" = 1 ]; then
        vu_atomic_write "$VU_PENDING_DIR/package.tar.gz" "$whole_staging/package.tar.gz" ||
            vu_die "$VU_INSTALL_ERROR" "Cannot cache verified package"
    fi
    VU_PACKAGE_DIR=$whole_staging/package
}

print_plan() {
    manifest=$1
    package_dir=$2
    printf 'Version: %s\n' "$(jq -r '.signed.version' "$manifest")"
    printf 'Priority: %s\n' "$(jq -r '.signed.priority' "$manifest")"
    printf 'Sequence: %s\n' "$(jq -r '.signed.sequence' "$manifest")"
    [ -z "${VU_FULL_DIR:-}" ] || printf 'Changed files: %s of %s, %s bytes to fetch\n' "$VU_CHANGED_FILES" \
        "$(jq '.files | length' "$VU_FULL_DIR/package-manifest.json")" "$VU_FETCHED_BYTES"
    printf '%s\n' 'Files:'
    jq -r '.files[] | "  [\(.component)] \(.target) mode=\(.mode)"' "$package_dir/package-manifest.json"
}

create_backup() {
    package_dir=$1
    backup=$VU_BACKUP_DIR/$(date -u '+%Y%m%dT%H%M%SZ')-$$
    mkdir -p "$backup/files" || vu_die "$VU_INSTALL_ERROR" "Cannot create backup"
    : > "$backup/files.tsv" || vu_die "$VU_INSTALL_ERROR" "Cannot create backup index"
    if [ -r "$VU_COMMITTED_FILE" ]; then
        cp "$VU_COMMITTED_FILE" "$backup/committed.state" || vu_die "$VU_INSTALL_ERROR" "Cannot back up committed metadata"
        printf '%s\n' 1 > "$backup/committed.existed"
    else
        printf '%s\n' 0 > "$backup/committed.existed"
    fi
    if [ -r "$VU_COMPONENT_STATE_FILE" ]; then
        cp "$VU_COMPONENT_STATE_FILE" "$backup/components.json" || vu_die "$VU_INSTALL_ERROR" "Cannot back up component state"
        printf '%s\n' 1 > "$backup/components.existed"
    else
        printf '%s\n' 0 > "$backup/components.existed"
    fi
    jq -r '.files[] | [.target,.mode] | @tsv' "$package_dir/package-manifest.json" |
    while IFS="$(printf '\t')" read -r target new_mode; do
        vu_safe_target "$target" || exit 1
        source=$VU_ROOT_PREFIX$target
        if [ -e "$source" ]; then
            mode=$(vu_file_mode "$source")
            [ -n "$mode" ] || exit 1
            mkdir -p "$backup/files$(dirname "$target")" || exit 1
            cp -p "$source" "$backup/files$target" || exit 1
            original_sha=$(sha256sum "$source" | awk '{print $1}')
            backup_sha=$(sha256sum "$backup/files$target" | awk '{print $1}')
            [ "$original_sha" = "$backup_sha" ] || exit 1
            printf '%s\t1\t%s\t%s\t%s\n' "$target" "$mode" "$original_sha" "$backup_sha" >> "$backup/files.tsv"
        else
            printf '%s\t0\t%s\t-\t-\n' "$target" "$new_mode" >> "$backup/files.tsv"
        fi
    done || vu_die "$VU_INSTALL_ERROR" "Backup failed"
    index_sha=$(sha256sum "$backup/files.tsv" | awk '{print $1}')
    if [ -r "$backup/committed.state" ]; then committed_sha=$(sha256sum "$backup/committed.state" | awk '{print $1}'); else committed_sha=-; fi
    if [ -r "$backup/components.json" ]; then components_sha=$(sha256sum "$backup/components.json" | awk '{print $1}'); else components_sha=-; fi
    printf 'index_sha=%s\ncommitted_sha=%s\ncomponents_sha=%s\n' "$index_sha" "$committed_sha" "$components_sha" > "$backup/backup.meta" || vu_die "$VU_INSTALL_ERROR" "Cannot write backup metadata"
    if vu_dns_legacy_present; then
        vu_dns_preserving_helper "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh" ||
            vu_die "$VU_INSTALL_ERROR" "Backup DNS compatibility baseline unverified"
        vu_db_backup_sha=$(sha256sum "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh" | awk '{print $1}')
        [ "${#vu_db_backup_sha}" = 64 ] || vu_die "$VU_INSTALL_ERROR" "Cannot hash DNS rollback baseline"
        printf 'legacy_dns_preserving_sha=%s\n' "$vu_db_backup_sha" >> "$backup/backup.meta" ||
            vu_die "$VU_INSTALL_ERROR" "Cannot record DNS rollback baseline"
        sync
    fi
    vu_core_backup_active "$backup" || vu_die "$VU_INSTALL_ERROR" "Routing core pre-activation backup failed"
    vu_journal_set active_backup "$backup" || vu_die "$VU_INSTALL_ERROR" "Cannot record backup"
    VU_BACKUP=$backup
}

install_package() {
    package_dir=$1
    count=0
    jq -r '.files[] | [.source,.target,.mode,.sha256] | @tsv' "$package_dir/package-manifest.json" |
    while IFS="$(printf '\t')" read -r source target mode expected; do
        count=$((count + 1))
        if [ -n "$VU_ROOT_PREFIX" ] && [ "${VWARD_TEST_FAIL_INSTALL_AT:-0}" = "$count" ]; then exit 1; fi
        destination=$VU_ROOT_PREFIX$target
        if [ -f "$destination" ]; then
            current_sha=$(sha256sum "$destination" | awk '{print $1}')
            current_mode=$(vu_file_mode "$destination")
            if [ "$current_sha" = "$expected" ] && [ "$current_mode" = "${mode#0}" ]; then
                continue
            fi
        fi
        mkdir -p "$(dirname "$destination")" || exit 1
        tmp=$destination.vward-new.$$
        cp "$package_dir/$source" "$tmp" || exit 1
        actual=$(sha256sum "$tmp" | awk '{print $1}')
        [ "$actual" = "$expected" ] || { rm -f "$tmp"; exit 1; }
        chmod "$mode" "$tmp" && sync && mv -f "$tmp" "$destination" || exit 1
    done
}

run_health_bounded() {
    profile=$1
    "$SELF_DIR/vward-update-health.sh" "$profile" &
    health_pid=$!
    elapsed=0
    while kill -0 "$health_pid" 2>/dev/null; do
        if [ "$elapsed" -ge "$health_timeout_seconds" ]; then
            kill "$health_pid" 2>/dev/null || :
            wait "$health_pid" 2>/dev/null || :
            return 1
        fi
        sleep 1
        elapsed=$((elapsed + 1))
    done
    wait "$health_pid"
}

# Nothing starts the Panel before boot on a first install (beta cutover),
# so the health check would always find it stopped. Returns 0 when started here.
console_start_for_health() {
    case "$1" in console|full) ;; *) return 1 ;; esac
    [ -z "$VU_ROOT_PREFIX" ] && [ -x /opt/etc/init.d/S93vward-console ] || return 1
    console_pid=$(cat /opt/var/run/vward-console-lighttpd.pid 2>/dev/null || :)
    if [ -n "$console_pid" ] && kill -0 "$console_pid" 2>/dev/null; then
        return 1
    fi
    /opt/etc/init.d/S93vward-console start >/dev/null 2>&1 ||
        vu_log WARN "VWARD Panel did not start before the health check"
    return 0
}

quarantine_after_rollback() {
    manifest=$1
    reason=$2
    vu_quarantine_store "$manifest" "$reason" || vu_die "$VU_INSTALL_ERROR" "Rollback succeeded but quarantine could not be persisted"
    vu_log WARN "Update $(jq -r '.signed.update_id' "$manifest") quarantined after $reason failure"
}

# The update in hand was found on another feed than the one update.conf names now (the owner
# changed the channel): nothing is applied; the pending update, the channel and every
# setting stay as they are, the reason goes to the log and the Panel's notes. Back on the
# feed it came from, it is applied as usual (sequence and anti-rollback still checked).
feed_blocked() {
    vu_log WARN "Update not applied: it was found on another update feed than the one now configured"
    vu_note warn "Обновление не установлено: оно найдено на другом канале" "канал сменён после проверки"
    vu_transition IDLE
    exit "$VU_COMPAT_ERROR"
}

apply_update() {
    manifest=$1
    package_dir=$2
    # Private in-process pointers to the already verified manifest/package.
    # A new updater must never ask an older installed pilot to remove DNS rows.
    VU_DNS_PRESERVE_DIR=$package_dir
    VU_DNS_PRESERVE_MANIFEST=$manifest
    if vu_manifest_requires_dns_migration "$manifest"; then
        vu_dns_migration_engine_admit "$manifest" || vu_die "$VU_SAFETY_ERROR" "DNS migration engine identity changed"
    fi
    vu_barrier_request || vu_die "$VU_SAFETY_ERROR" "Could not publish the update request"
    vu_front_update_compatible "$package_dir" || vu_die "$VU_DEFERRED" "Active DNS frontend: incompatible update deferred without stopping DNS"
    vu_runtime_quiesce || vu_die "$VU_SAFETY_ERROR" "Could not quiesce VWARD runtime${VU_QUIESCE_WHY:+: $VU_QUIESCE_WHY}"
    vu_hard_safety_check "$package_dir" || vu_die "$VU_SAFETY_ERROR" "Pre-barrier safety, space or activity check failed"
    vu_barrier_enter || vu_die "$VU_SAFETY_ERROR" "Could not enter the update barrier"
    vu_front_update_compatible "$package_dir" || vu_die "$VU_DEFERRED" "Active DNS frontend: incompatible update deferred"
    vu_hard_safety_check "$package_dir" || vu_die "$VU_SAFETY_ERROR" "Post-barrier safety recheck failed"
    # Last check before anything is written: inside the barrier the Panel cannot change the
    # channel any more (its helper is refused while an update holds the barrier), so a change
    # made during the download is seen here and nothing after it can slip in.
    [ "${VU_FIRST_INSTALL:-0}" = 1 ] || vu_feed_bound || feed_blocked

    vu_core_stage_prewrite "$package_dir" || vu_die "$VU_SAFETY_ERROR" "Routing core candidate changed or target authority unverified"

    # Establish a safe rollback baseline before regular backup/install.
    # This migration is monotonic and separate from the program transaction.
    vu_dns_baseline_migrate || vu_die "$VU_SAFETY_ERROR" "Legacy DNS compatibility baseline requires recovery or retry"
    manifest_hash=$(vu_signed_hash "$manifest")
    update_id=$(jq -r '.signed.update_id' "$manifest")
    if [ "${VU_FIRST_INSTALL:-0}" = 1 ]; then
        previous_version=none
    else
        previous_version=$(vu_installed_version) || vu_die "$VU_COMPAT_ERROR" "Installed version is unknown"
    fi
    vu_journal_set pending_update "$update_id" || vu_die "$VU_INSTALL_ERROR" "Cannot persist pending update"
    vu_journal_set manifest_hash "$manifest_hash" || vu_die "$VU_INSTALL_ERROR" "Cannot persist manifest hash"
    vu_journal_set previous_version "$previous_version" || vu_die "$VU_INSTALL_ERROR" "Cannot persist previous version"

    vu_transition BACKING_UP
    create_backup "$package_dir"
    backup=$VU_BACKUP
    vu_transition INSTALLING
    if ! install_package "$package_dir" || ! vu_core_stage_readback; then
        rollback_policy=$(jq -r '.signed.rollback_policy' "$manifest")
        if [ "$rollback_policy" = automatic ]; then
            if VWARD_INTERNAL_ROLLBACK=1 VWARD_INTERNAL_ROLLBACK_TOKEN="$VU_LOCK_TOKEN" "$SELF_DIR/vward-update-rollback.sh" "$backup"; then
                quarantine_after_rollback "$manifest" install
                vu_die "$VU_INSTALL_ERROR" "Install failed; rollback completed and update quarantined"
            fi
            vu_die "$VU_ROLLBACK_ERROR" "Install and rollback both failed"
        fi
        vu_transition RECOVERY_REQUIRED
        vu_die "$VU_INSTALL_ERROR" "Install failed; manual recovery required"
    fi

    sync
    vu_transition VERIFYING
    profile=$(jq -r '.signed.health_profile' "$manifest")
    console_started=0
    console_start_for_health "$profile" && console_started=1
    if ! run_health_bounded "$profile"; then
        # Rollback may remove the init script, so stop what was started here first.
        [ "$console_started" = 0 ] || /opt/etc/init.d/S93vward-console stop >/dev/null 2>&1 || :
        rollback_policy=$(jq -r '.signed.rollback_policy' "$manifest")
        if [ "$rollback_policy" = automatic ]; then
            if VWARD_INTERNAL_ROLLBACK=1 VWARD_INTERNAL_ROLLBACK_TOKEN="$VU_LOCK_TOKEN" "$SELF_DIR/vward-update-rollback.sh" "$backup"; then
                quarantine_after_rollback "$manifest" health
                vu_die "$VU_HEALTH_ERROR" "Health check failed; rollback completed and update quarantined"
            fi
            vu_die "$VU_ROLLBACK_ERROR" "Health check and rollback both failed"
        fi
        vu_transition RECOVERY_REQUIRED
        vu_die "$VU_HEALTH_ERROR" "Health check failed; manual recovery required"
    fi

    sequence=$(jq -r '.signed.sequence' "$manifest")
    version=$(jq -r '.signed.version' "$manifest")
    health_time=$(date -u '+%Y-%m-%dT%H:%M:%SZ')
    # A per-file update records every signed file, changed or not.
    vu_component_state_write "$manifest" "${VU_FULL_DIR:-$package_dir}" "$health_time" || vu_die "$VU_INSTALL_ERROR" "Cannot commit component state"
    vu_journal_set candidate_version "$version" || vu_die "$VU_INSTALL_ERROR" "Cannot journal candidate version"
    vu_journal_set candidate_update_id "$update_id" || vu_die "$VU_INSTALL_ERROR" "Cannot journal candidate update id"
    vu_journal_set candidate_sequence "$sequence" || vu_die "$VU_INSTALL_ERROR" "Cannot journal candidate sequence"
    vu_transition COMMIT_PREPARED

    if [ -n "$VU_ROOT_PREFIX" ]; then
        case "${VWARD_TEST_CRASH_COMMIT:-}" in after_installed_version|after_sequence|before_snapshot) exit 99 ;; esac
    fi
    vu_committed_write "$version" "$update_id" "$sequence" "$manifest_hash" "$health_time" || vu_die "$VU_INSTALL_ERROR" "Cannot atomically commit updater metadata"
    if [ -n "$VU_ROOT_PREFIX" ] && [ "${VWARD_TEST_CRASH_COMMIT:-}" = after_snapshot ]; then exit 99; fi
    vu_pending_clear
    vu_transition COMMITTED
    if [ -n "${VU_FULL_DIR:-}" ]; then
        vu_last_apply_write "$version" 2 "$VU_CHANGED_FILES" "$VU_FETCHED_BYTES" || :
    else
        vu_last_apply_write "$version" 1 "$(jq '.files | length' "$package_dir/package-manifest.json")" "$(($(jq -r '.signed.package.size' "$manifest")+${VU_CORE_STAGE_FETCHED_BYTES:-0}))" || :
    fi
    vu_log INFO "Update $version committed"
    # The Panel's web server takes the settings the update brought (new page
    # addresses need them) now, not at the next hourly housekeeping: S93 start
    # restarts it only when its template is newer than the running configuration.
    if [ -z "$VU_ROOT_PREFIX" ] && [ -x /opt/etc/init.d/S93vward-console ]; then
        /opt/etc/init.d/S93vward-console start >/dev/null 2>&1 || vu_log WARN "VWARD Panel did not take its new settings"
    fi
}

command=${1:-}
# Only the explicit verified empty-root install branch may set this.
VU_FIRST_INSTALL=0
dry_run_staging=
if [ "$command" = --dry-run ]; then
    VWARD_NO_PERSIST_LOG=1
    export VWARD_NO_PERSIST_LOG
    dry_run_staging=${VWARD_DRY_RUN_DIR:-${VU_ROOT_PREFIX}/tmp/vward-updater-dryrun.$$}
    VU_STAGING_DIR=$dry_run_staging/staging
    VU_BACKUP_DIR=$dry_run_staging/backup
    VU_RUN_DIR=$dry_run_staging/run
    VU_LOG_DIR=$dry_run_staging/log
    persist_pending=0
    persist_trust=0
else
    persist_pending=1
    persist_trust=1
fi
use_pending_manifest=0
case "$command" in --apply-pending|--apply-pending-dns|--status-dns-candidate) use_pending_manifest=1 ;; esac
expected_dns_manifest=
if [ "$command" = --apply-pending-dns ]; then
    expected_dns_manifest=${2:-}
    case "$expected_dns_manifest" in ''|*[!0-9a-f]*) exit "$VU_CONFIG_ERROR" ;; esac
    [ "$#" -eq 2 ] && [ "${#expected_dns_manifest}" -eq 64 ] || exit "$VU_CONFIG_ERROR"
fi

vu_load_config
vu_require_commands awk cmp cp curl date df find grep jq kill ls mkdir mv openssl sed sha256sum sleep sort stat tar tr wc xargs

case "$command" in
    --self-test)
        # A new engine, before it becomes current: config, tools and the signed
        # manifest that brought it must all work with its own code.
        [ -r "${2:-}" ] || vu_die "$VU_CONFIG_ERROR" "Self-test needs the manifest"
        vu_manifest_validate_any "$2" || vu_die "$VU_VERIFY_ERROR" "Self-test: manifest does not validate"
        vu_manifest_verify_signature "$2" || vu_die "$VU_VERIFY_ERROR" "Self-test: signature does not verify"
        printf 'engine_version=%s\n' "$VU_ENGINE_VERSION"
        vu_dns_baseline_status
        exit "$VU_OK" ;;
    --engine-adopt)
        # The move from an older engine: this engine, unpacked in DIR by the
        # older installation, checks the signed manifest and installs itself.
        adopt_dir=${2:-} adopt_manifest=${3:-}
        [ -d "$adopt_dir" ] && [ -r "$adopt_manifest" ] || vu_die "$VU_CONFIG_ERROR" "Usage: --engine-adopt DIR MANIFEST"
        vu_lock_acquire || vu_die "$VU_DEFERRED" "Another updater process is active"
        trap 'vu_lock_release || :' EXIT
        trap 'exit 1' HUP INT TERM
        [ "$(vu_manifest_schema "$adopt_manifest")" = 2 ] && vu_manifest_validate_v2 "$adopt_manifest" ||
            vu_die "$VU_VERIFY_ERROR" "Adopt: manifest does not validate"
        vu_manifest_verify_signature "$adopt_manifest" || vu_die "$VU_VERIFY_ERROR" "Adopt: signature does not verify"
        [ "$(jq -r '.signed.channel' "$adopt_manifest")" = "$channel" ] || vu_die "$VU_COMPAT_ERROR" "Adopt: other channel"
        [ "$(jq -r '.signed.engine.version' "$adopt_manifest")" = "$VU_ENGINE_VERSION" ] || vu_die "$VU_VERIFY_ERROR" "Adopt: engine version differs"
        # Re-read normal compatibility and sequence policy in the candidate.
        # An already installed release may repair its engine, but never downgrade it.
        [ "$update_enabled" = 1 ] && ! vu_recovery_phase >/dev/null ||
            vu_die "$VU_SAFETY_ERROR" "Adopt: updater disabled or recovery required"
        (vu_manifest_check_policy "$adopt_manifest" 0)
        case "$?" in
            "$VU_OK"|"$VU_NO_UPDATE") ;;
            "$VU_QUARANTINED") vu_die "$VU_QUARANTINED" "Adopt: quarantined release" ;;
            *) vu_die "$VU_COMPAT_ERROR" "Adopt: incompatible or superseded release" ;;
        esac
        vu_trust_check_and_maybe_advance "$adopt_manifest" 0 || vu_die "$VU_COMPAT_ERROR" "Adopt: sequence or release identity changed"
        ! vu_quarantine_matches "$adopt_manifest" || vu_die "$VU_QUARANTINED" "Adopt: quarantined release"
        live_ver=$(sed -n 's/^VU_ENGINE_VERSION=//p' "$(vu_updater_root)/current/vward-update-common-base.sh" | head -n 1)
        if [ -n "$live_ver" ]; then
            vu_semver_valid "$live_ver" && ! vu_version_lt "$VU_ENGINE_VERSION" "$live_ver" ||
                vu_die "$VU_COMPAT_ERROR" "Adopt: refusing engine downgrade"
        fi
        vu_engine_check_dir "$adopt_dir" "$adopt_manifest" || vu_die "$VU_VERIFY_ERROR" "Adopt: engine files differ from the signed list"
        # A standalone slot adoption is not a product check. Its signed receipt
        # records the engine sequence; do not advance the product trust floor.
        # Otherwise a supported engine-only revert strands the previous product.
        bridge_commit_trust=0
        vu_engine_install_from "$adopt_dir" "$adopt_manifest" || vu_die "$VU_INSTALL_ERROR" "Adopt: engine install failed"
        printf 'ENGINE_ADOPTED=%s\n' "$VU_ENGINE_VERSION"
        exit "$VU_OK" ;;
    --engine-revert)
        vu_lock_acquire || vu_die "$VU_DEFERRED" "Another updater process is active"
        trap 'vu_lock_release || :' EXIT
        trap 'exit 1' HUP INT TERM
        vu_engine_slots || vu_die "$VU_CONFIG_ERROR" "The engine does not run from a slot"
        previous=$(vu_state_get engine_previous_slot "$VU_JOURNAL_FILE" 2>/dev/null || :)
        [ "$previous" = "$VU_NEXT_SLOT" ] && [ -r "$previous/vward-update.sh" ] && sh -n "$previous/vward-update.sh" ||
            vu_die "$VU_CONFIG_ERROR" "No previous engine to return to"
        previous_version=$(sed -n 's/^VU_ENGINE_VERSION=//p' "$previous/vward-update-common-base.sh")
        if vu_dns_migration_revert_floor_active; then
            vu_semver_valid "$previous_version" && ! vu_version_lt "$previous_version" "$VU_DNS_MIGRATION_ENGINE_FLOOR" ||
                vu_die "$VU_SAFETY_ERROR" "Cannot return to engine predating DNS preservation"
            vu_dns_migration_revert_receipt "$previous" "$previous_version" ||
                vu_die "$VU_SAFETY_ERROR" "Previous preserving engine identity unverified"
        fi
        vu_engine_switch_slot "$previous" || vu_die "$VU_INSTALL_ERROR" "Cannot switch the engine slot"
        vu_journal_set engine_previous_slot "$VU_ACTIVE_SLOT" || :
        vu_log WARN "Update engine returned to slot ${previous##*/}"
        exit "$VU_OK" ;;
    --status)
        printf 'engine_version=%s\n' "$VU_ENGINE_VERSION"
        vu_dns_baseline_status
        printf 'enabled=%s\nauto_apply=%s\nbarrier_integration_ready=%s\nphase=%s\nlast_sequence=%s\nhighest_seen_sequence=%s\n' \
            "$update_enabled" "$auto_apply" "$barrier_integration_ready" \
            "$(vu_state_get phase "$VU_JOURNAL_FILE" 2>/dev/null || printf IDLE)" \
            "$(vu_committed_get last_sequence 2>/dev/null || printf 0)" \
            "$(vu_trust_get highest_seen_sequence 2>/dev/null || vu_committed_get last_sequence 2>/dev/null || printf 0)"
        exit "$VU_OK" ;;
    --status-dns-candidate)
        # Read-only: report locally verified metadata, not an upstream check.
        # Snapshot one small manifest in private RAM so concurrent pending writes
        # can only hide the offer, never mix the displayed version and hash.
        persist_trust=0
        VWARD_NO_PERSIST_LOG=1
        export VWARD_NO_PERSIST_LOG
        # Re-read normal compatibility and sequence policy in the candidate.
        # An already installed release may repair its engine, but never downgrade it.
        [ "$update_enabled" = 1 ] && ! vu_recovery_phase >/dev/null 2>&1 || exit "$VU_NO_UPDATE"
        candidate_dir=$(umask 077; mktemp -d "${TMPDIR:-/tmp}/vward-dns-candidate.XXXXXX") || exit "$VU_CONFIG_ERROR"
        candidate_tmp=$candidate_dir/manifest.json
        trap 'rm -f "$candidate_tmp" "$candidate_dir/signed.json" "$candidate_dir/signature.bin"; rmdir "$candidate_dir"' EXIT
        trap 'exit 1' HUP INT TERM
        [ -r "$VU_PENDING_DIR/manifest.json" ] && vu_feed_bound &&
            [ "$(wc -c < "$VU_PENDING_DIR/manifest.json")" -le "$max_manifest_size" ] &&
            cp "$VU_PENDING_DIR/manifest.json" "$candidate_tmp" &&
            vu_manifest_validate_v2 "$candidate_tmp" &&
            (VU_STAGING_DIR=$candidate_dir; vu_manifest_verify_signature "$candidate_tmp") &&
            (vu_manifest_check_policy "$candidate_tmp" 0) &&
            ! vu_engine_outdated "$candidate_tmp" &&
            vu_dns_pending_candidate "$candidate_tmp" || exit "$VU_NO_UPDATE"
        exit "$VU_OK" ;;
    --status-components)
        if [ -r "$VU_COMPONENT_STATE_FILE" ]; then jq . "$VU_COMPONENT_STATE_FILE"; else printf '%s\n' '{"schema":1,"components":{}}'; fi
        exit "$VU_OK" ;;
    --rollback) exec "$SELF_DIR/vward-update-rollback.sh" ;;
    --recover)
        vu_lock_acquire || vu_die "$VU_DEFERRED" "Another updater transaction is active"
        trap cleanup EXIT
        trap 'exit 1' HUP INT TERM
        vu_barrier_recover_stale || vu_die "$VU_SAFETY_ERROR" "Stale or foreign update barrier cannot be recovered safely"
        vu_staging_cleanup_orphans || vu_die "$VU_SAFETY_ERROR" "Cannot clean stale updater staging"
        [ "$barrier_integration_ready" = 1 ] || vu_die "$VU_SAFETY_ERROR" "Recovery barrier integration is disabled"
        VU_DNS_RECOVERY=1
        vu_barrier_request || vu_die "$VU_SAFETY_ERROR" "Cannot publish recovery request"
        vu_front_update_compatible || vu_die "$VU_DEFERRED" "Active DNS frontend: recovery deferred"
        vu_runtime_quiesce || vu_die "$VU_SAFETY_ERROR" "Cannot quiesce runtime for recovery"
        vu_barrier_enter || vu_die "$VU_SAFETY_ERROR" "Cannot enter recovery barrier"
        phase=$(vu_state_get phase "$VU_JOURNAL_FILE" 2>/dev/null || printf IDLE)
        case "$phase" in
            INSTALLING|VERIFYING|ROLLING_BACK|RECOVERY_REQUIRED)
                VWARD_INTERNAL_ROLLBACK=1 VWARD_INTERNAL_ROLLBACK_TOKEN="$VU_LOCK_TOKEN" "$SELF_DIR/vward-update-rollback.sh"; exit $? ;;
            COMMIT_PREPARED)
                candidate=$(vu_state_get candidate_update_id "$VU_JOURNAL_FILE" 2>/dev/null || :)
                committed=$(vu_committed_get installed_update_id 2>/dev/null || :)
                if [ -n "$candidate" ] && [ "$candidate" = "$committed" ]; then
                    vu_pending_clear
                    vu_transition COMMITTED
                    exit "$VU_OK"
                fi
                VWARD_INTERNAL_ROLLBACK=1 VWARD_INTERNAL_ROLLBACK_TOKEN="$VU_LOCK_TOKEN" "$SELF_DIR/vward-update-rollback.sh"; exit $? ;;
            CHECKING|VERIFIED|BACKING_UP) vu_transition IDLE; exit "$VU_OK" ;;
            *) vu_log INFO "No interrupted transaction requires recovery"; exit "$VU_OK" ;;
        esac ;;
    --check|--dry-run|--apply|--apply-pending|--apply-pending-dns) ;;
    --install)
        # First install on a router without VWARD (install.sh): the same signed
        # package, checks and rollback as an update, with no installed version
        # to compare with.  Never over an existing installation.
        [ ! -e "$VU_COMMITTED_FILE" ] && [ ! -L "$VU_COMMITTED_FILE" ] &&
            [ ! -e "$VU_ROOT_PREFIX/opt/etc/init.d/S91vward-route-engine" ] &&
            [ ! -L "$VU_ROOT_PREFIX/opt/etc/init.d/S91vward-route-engine" ] &&
            [ ! -e "$current_version_file" ] && [ ! -L "$current_version_file" ] &&
            ! vu_dns_legacy_present ||
            vu_die "$VU_COMPAT_ERROR" "VWARD is already installed; updates come by themselves"
        VU_FIRST_INSTALL=1 ;;
    *) usage >&2; exit "$VU_CONFIG_ERROR" ;;
esac

[ "$update_enabled" = 1 ] || vu_die "$VU_DEFERRED" "Updater is disabled"
vu_lock_acquire || vu_die "$VU_DEFERRED" "Another updater process is active"
trap 'if [ "$command" = --dry-run ]; then cleanup; else vu_lock_release || :; fi' EXIT
trap 'exit 1' HUP INT TERM
if recovery_phase=$(vu_recovery_phase); then
    vu_die "$VU_SAFETY_ERROR" "Update recovery required ($recovery_phase)"
fi
if [ -n "$expected_dns_manifest" ]; then
    # Hold the native production lock while verifying pending identity.
    # Do this before recovery, phase changes, downloads or trust writes.
    [ -r "$VU_PENDING_DIR/manifest.json" ] && vu_feed_bound &&
        [ "$(wc -c < "$VU_PENDING_DIR/manifest.json")" -le "$max_manifest_size" ] &&
        vu_manifest_validate_v2 "$VU_PENDING_DIR/manifest.json" &&
        vu_dns_pending_candidate "$VU_PENDING_DIR/manifest.json" "$expected_dns_manifest" >/dev/null &&
        ! vu_engine_outdated "$VU_PENDING_DIR/manifest.json" ||
        vu_die "$VU_COMPAT_ERROR" "DNS candidate changed or unavailable; refresh Components"
fi
trap cleanup EXIT
if [ "$command" = --dry-run ]; then
    # This command holds only its private lock. Recovery of the shared
    # request or barrier belongs to the owner of the production lock.
    if [ -e "$VU_REQUEST_MARKER" ] || [ -L "$VU_REQUEST_MARKER" ] ||
       [ -e "$VU_BARRIER_LOCK" ] || [ -L "$VU_BARRIER_LOCK" ]; then
        vu_die "$VU_SAFETY_ERROR" "Update request or barrier present during dry run"
    fi
else
    vu_barrier_recover_stale || vu_die "$VU_SAFETY_ERROR" "Stale or foreign update barrier cannot be recovered safely"
fi
vu_staging_cleanup_orphans || vu_die "$VU_SAFETY_ERROR" "Cannot clean stale updater staging"
[ "$command" = --dry-run ] || vu_transition CHECKING

fetch_and_verify_manifest
fetch_rc=$?
case "$fetch_rc" in
    "$VU_OK") ;;
    "$VU_ENGINE_REQUIRED")
        vu_log INFO "Update engine prerequisite: installed=$VU_ENGINE_VERSION required=$offer_floor offered=$offer_engine"
        [ "$command" != --dry-run ] || vu_die "$VU_COMPAT_ERROR" "Dry run: newer update engine required"
        [ -z "$VU_ENGINE_SWITCHED" ] && [ -z "${VWARD_BRIDGE_EXPECT:-}" ] ||
            vu_die "$VU_SAFETY_ERROR" "Engine handoff changed; retry with a fresh check"
        bridge_hash=$(vu_signed_hash "$VU_MANIFEST") || vu_die "$VU_VERIFY_ERROR" "Engine manifest identity unavailable"
        # Run in a subshell: neither the staging variables nor an alternate
        # policy version may leak into product apply. Hold the native lock.
        ( persist_pending=0; bridge_commit_trust=1; vu_engine_update "$VU_MANIFEST" prerequisite )
        case "$?" in
            0) ;;
            "$VU_NETWORK_ERROR") vu_die "$VU_NETWORK_ERROR" "Update engine migration pending: engine download failed" ;;
            "$VU_VERIFY_ERROR") vu_die "$VU_VERIFY_ERROR" "Update engine migration pending: file verification failed" ;;
            *) vu_die "$VU_INSTALL_ERROR" "Update engine migration pending: staging or slot switch failed" ;;
        esac
        vu_engine_slots && cmp -s "$VU_MANIFEST" "$VU_ACTIVE_SLOT/engine-release-manifest.json" &&
            vu_engine_check_dir "$VU_ACTIVE_SLOT" "$VU_MANIFEST" ||
            vu_die "$VU_VERIFY_ERROR" "Update engine migration pending: active slot not verified"
        # Read the configured feed again under the new lock. Its signed bytes
        # must still match; a rotated feed cannot turn the check into an apply.
        vu_feed_bound || feed_blocked
        trap - EXIT HUP INT TERM
        cleanup
        VWARD_BRIDGE_EXPECT=$bridge_hash VWARD_ENGINE_SWITCHED=$offer_engine exec "$(vu_updater_root)/current/vward-update.sh" "$@"
        ;;
    "$VU_NO_UPDATE") [ "$command" = --dry-run ] || vu_transition IDLE; exit "$VU_NO_UPDATE" ;;
    "$VU_QUARANTINED") [ "$command" = --dry-run ] || vu_transition FAILED; exit "$VU_QUARANTINED" ;;
    "$VU_NETWORK_ERROR") vu_die "$VU_NETWORK_ERROR" "Manifest download failed" ;;
    "$VU_VERIFY_ERROR") vu_die "$VU_VERIFY_ERROR" "Manifest structure/signature verification failed" ;;
    "$VU_COMPAT_ERROR")
        [ "${VU_FEED_BLOCKED:-0}" = 1 ] && feed_blocked
        vu_die "$VU_COMPAT_ERROR" "Manifest violates version, channel, replay or compatibility policy" ;;
    "$VU_SAFETY_ERROR") vu_die "$VU_SAFETY_ERROR" "Manifest/package staging safety preflight failed" ;;
    *) vu_die "$fetch_rc" "Manifest processing failed" ;;
esac
manifest=$VU_MANIFEST
[ "$command" = --dry-run ] || vu_transition VERIFIED

if [ "$command" = --check ]; then
    printf 'Version: %s\nPriority: %s\nSequence: %s\n' "$(jq -r '.signed.version' "$manifest")" "$(jq -r '.signed.priority' "$manifest")" "$(jq -r '.signed.sequence' "$manifest")"
    vu_transition AVAILABLE
    exit "$VU_OK"
fi

priority=$(jq -r '.signed.priority' "$manifest")
first_seen=$(vu_pending_get first_seen_at 2>/dev/null || vu_now_epoch)
if [ "$command" != --dry-run ] && [ "$command" != --install ] && ! vu_schedule_ready "$priority" "$first_seen"; then
    vu_transition WAITING_WINDOW
    vu_die "$VU_DEFERRED" "Pending update is waiting for its scheduling policy"
fi

schema=$(vu_manifest_schema "$manifest")
# A newer signed engine, or the same one with a newer registry, is installed
# first; the rest of this run is done by it.
if [ "$schema" = 2 ] && [ "$command" != --dry-run ] && vu_engine_outdated "$manifest"; then
    if [ "$VU_ENGINE_SWITCHED" = "$VU_ENGINE_VERSION" ]; then
        ! vu_manifest_requires_dns_migration "$manifest" || vu_die "$VU_SAFETY_ERROR" "Switched engine differs from signed release"
    elif vu_engine_update "$manifest"; then
        trap - EXIT
        trap - HUP INT TERM
        cleanup
        VWARD_ENGINE_SWITCHED=$(jq -r '.signed.engine.version' "$manifest") exec "$(vu_updater_root)/current/vward-update.sh" "$command"
    else
        ! vu_manifest_requires_dns_migration "$manifest" || vu_die "$VU_VERIFY_ERROR" "New signed update engine not installed; runtime unchanged"
        vu_log WARN "New update engine not installed; this one continues"
    fi
fi
# Direct schema 1 has no engine digest list: require the independently verified
# v2 adoption receipt for this release. Schema 2 must match the running slot.
# Only historic manifests below the migration floor keep the old path.
# Cold floor-bearing releases must also establish that exact signed receipt.
if [ "$command" != --dry-run ] && vu_manifest_requires_dns_migration "$manifest"; then
    vu_dns_migration_engine_admit "$manifest" || vu_die "$VU_SAFETY_ERROR" "DNS migration engine identity unverified"
fi
if [ "$schema" = 2 ]; then
    # How (owner 2026-10-12): the whole package of the same release by default (its files all,
    # settings kept), only the changed files when chosen; either way the other one when the
    # first cannot be done - a per-file download that failed while curl crashed on HTTPS left
    # fix.24 uninstalled on a Viva.
    if [ "$command" = --apply-pending-dns ]; then
        # The v1 archive is independently signed and does not bind this file
        # identity. Apply the whole v2 release via its listed file digests.
        vu_v2_stage "$manifest" || vu_die "$VU_VERIFY_ERROR" "Verified DNS candidate could not be staged"
        package_dir=$VU_PACKAGE_DIR
        method_used=files
    elif [ "$update_method" = files ] && vu_v2_stage "$manifest"; then
        package_dir=$VU_PACKAGE_DIR
        method_used=files
    else
        whole_rc=
        if vu_whole_manifest "$manifest"; then
            [ "$update_method" = full ] || vu_log WARN "Per-file update failed; the whole package instead"
            download_and_unpack "$VU_WHOLE_MANIFEST"
            whole_rc=$?
        fi
        if [ "$whole_rc" = 0 ]; then
            manifest=$VU_WHOLE_MANIFEST
            package_dir=$VU_PACKAGE_DIR
            method_used=full
        else
            case "$whole_rc" in
                ''|"$VU_NETWORK_ERROR"|"$VU_VERIFY_ERROR") ;;
                *) exit "$whole_rc" ;;
            esac
            if [ "$update_method" = files ]; then
                [ -z "$whole_rc" ] || exit "$whole_rc"
                vu_die "$VU_VERIFY_ERROR" "Per-file update: plan, download or check failed"
            fi
            vu_log WARN "Whole package unavailable; the changed files instead"
            vu_v2_stage "$manifest" || vu_die "$VU_VERIFY_ERROR" "Per-file update: plan, download or check failed"
            package_dir=$VU_PACKAGE_DIR
            method_used=files
        fi
    fi
else
    download_and_unpack "$manifest" || exit $?
    package_dir=$VU_PACKAGE_DIR
    method_used=full
fi
vu_core_stage "$manifest" "$package_dir" || vu_die "$VU_VERIFY_ERROR" "Routing core native delivery unavailable or unverified; runtime unchanged"
print_plan "$manifest" "$package_dir"

case "$command" in
    --dry-run)
        if vu_hard_safety_check "$package_dir"; then printf '%s\n' 'Safety: ready'; else printf '%s\n' 'Safety: blocked'; fi
        exit "$VU_OK" ;;
    --apply|--apply-pending|--apply-pending-dns|--install) apply_update "$manifest" "$package_dir"; vu_method_note "$method_used"
        vu_note ok "Установлено обновление $(jq -r '.signed.version' "$manifest")" "$([ "$method_used" = files ] && echo 'изменённые файлы' || echo 'целиком')" ;;
esac
