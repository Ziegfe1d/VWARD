#!/bin/sh

# Shared primitives for VWARD Update Engine. POSIX sh only.

VU_OK=0
VU_NO_UPDATE=10
VU_QUARANTINED=11
VU_DEFERRED=20
# Internal handoff only; never authorizes a product install.
VU_ENGINE_REQUIRED=21
VU_CONFIG_ERROR=30
VU_VERIFY_ERROR=31
VU_COMPAT_ERROR=32
VU_SAFETY_ERROR=33
VU_NETWORK_ERROR=34
VU_INSTALL_ERROR=40
VU_HEALTH_ERROR=41
VU_ROLLBACK_ERROR=42

VU_ROOT_PREFIX=${VWARD_ROOT_PREFIX:-}
VU_CONFIG=${VWARD_UPDATE_CONFIG:-${VU_ROOT_PREFIX}/opt/etc/vward/update.conf}
VU_STATE_DIR=${VWARD_UPDATE_STATE_DIR:-${VU_ROOT_PREFIX}/opt/var/lib/vward/updater}
VU_LOG_DIR=${VWARD_UPDATE_LOG_DIR:-${VU_ROOT_PREFIX}/opt/var/log/vward}
VU_BACKUP_DIR=${VWARD_UPDATE_BACKUP_DIR:-${VU_ROOT_PREFIX}/opt/var/backups/vward}
VU_RUN_DIR=${VWARD_UPDATE_RUN_DIR:-${VU_ROOT_PREFIX}/opt/var/run/vward}
VU_STAGING_DIR=${VWARD_UPDATE_STAGING_DIR:-${VU_ROOT_PREFIX}/opt/var/cache/vward/updater}
VU_BOOT_ID_FILE=${VWARD_UPDATE_BOOT_ID_FILE:-${VU_ROOT_PREFIX}/proc/sys/kernel/random/boot_id}

update_enabled=0
auto_apply=0
auto_critical=0
auto_important=0
auto_routine=0
manifest_url=
public_key_file=${VU_ROOT_PREFIX}/opt/etc/vward/update-public.pem
channel=dev
safe_window_start=03:00
safe_window_end=05:00
# window: IMPORTANT/ROUTINE wait for the safe window; any: apply as soon as allowed.
apply_window=window
minimum_free_kb=8192
max_manifest_size=262144
max_package_size=16777216
max_unpacked_size=67108864
backup_keep=3
barrier_integration_ready=0
current_version_file=${VU_ROOT_PREFIX}/opt/share/vward/VERSION
health_timeout_seconds=30
check_interval_seconds=900
request_timeout_seconds=120
important_max_delay_seconds=7200
routine_max_delay_seconds=86400
# full: the whole package of a release (its files all, settings kept); files: only the files that
# changed. Either way the other one when the first cannot be done (owner 2026-10-12).
update_method=full
# This engine's own version: a manifest may ask for a newer one (min_updater_version),
# and a signed manifest carrying a newer engine makes it update itself.
VU_ENGINE_VERSION=2.0.17
VU_CORE_DELIVERY_ENGINE_FLOOR=2.0.17
VU_CORE_STAGE_TARGET=/opt/share/vward/core/vward-core.release-candidate
# Signed releases with the legacy-DNS migration require this engine floor.
VU_DNS_MIGRATION_ENGINE_FLOOR=2.0.15
minimum_updater_version=$VU_ENGINE_VERSION
manifest_v2_url=

VU_REQUEST_MARKER=${VU_ROOT_PREFIX}/tmp/vward-update-requested
VU_BARRIER_LOCK=${VU_ROOT_PREFIX}/tmp/vward-update.lock
VU_DNS_PRESERVE_DIR=
VU_DNS_PRESERVE_MANIFEST=
VU_DNS_RECOVERY=0
VU_REQUEST_OWNED=0
VU_BARRIER_OWNED=0
VU_LOCK_OWNED=0
VU_LOCK_TOKEN=
VU_RUNTIME_QUIESCED=0
VU_ROUTING_EDIT_OWNED=0
VU_ROUTING_EDIT=${VU_ROOT_PREFIX}/tmp/vward-console-edit.lock
VU_RESTART_CROND=0
VU_RESTART_LIVE=0
VU_RESTART_SUPERVISOR=0
VU_COMMITTED_FILE=$VU_STATE_DIR/committed.state
VU_JOURNAL_FILE=$VU_STATE_DIR/journal.state
VU_PENDING_DIR=$VU_STATE_DIR/pending
VU_TRUST_FILE=$VU_STATE_DIR/trust.state
VU_QUARANTINE_FILE=$VU_STATE_DIR/quarantine.state

vu_log() {
    level=$1
    shift
    [ -d "$VU_LOG_DIR" ] || mkdir -p "$VU_LOG_DIR" 2>/dev/null || :
    message="$(date -u '+%Y-%m-%dT%H:%M:%SZ') [$level] $*"
    printf '%s\n' "$message" >&2
    [ "${VWARD_NO_PERSIST_LOG:-0}" = 1 ] || printf '%s\n' "$message" >> "$VU_LOG_DIR/updater.log" 2>/dev/null || :
}

vu_die() {
    code=$1
    shift
    vu_log ERROR "$*"
    exit "$code"
}

# vu_assign_config KEY VALUE: in vward-update-hardening.sh (the one definition; a second copy
# here was silently overridden, and a key added only here was ignored).

vu_load_config() {
    [ -r "$VU_CONFIG" ] || return 0
    # One awk normalises the whole file (key without blanks, value trimmed);
    # the loop then runs without a process per line.
    vu_config_lines=$(awk '{
        i = index($0, "=")
        if (i) { k = substr($0, 1, i - 1); v = substr($0, i + 1) } else { k = $0; v = "" }
        gsub(/[ \t\r]/, "", k)
        sub(/^[[:space:]]+/, "", v)
        sub(/[[:space:]]+$/, "", v)
        print k "=" v
    }' "$VU_CONFIG") || return 1
    while IFS='=' read -r key value; do
        case "$value" in
            \"*\") value=${value#\"}; value=${value%\"} ;;
            \'*\') value=${value#\'}; value=${value%\'} ;;
        esac
        vu_assign_config "$key" "$value"
    done <<VU_CONFIG_EOF
$vu_config_lines
VU_CONFIG_EOF
    case "$update_enabled:$auto_apply:$auto_critical:$auto_important:$auto_routine:$barrier_integration_ready" in
        [01]:[01]:[01]:[01]:[01]:[01]) ;;
        *) vu_die "$VU_CONFIG_ERROR" "Boolean config values must be 0 or 1" ;;
    esac
    for numeric_value in "$minimum_free_kb" "$max_manifest_size" "$max_package_size" "$max_unpacked_size" "$backup_keep" "$health_timeout_seconds" "$check_interval_seconds" "$request_timeout_seconds" "$important_max_delay_seconds" "$routine_max_delay_seconds"; do
        printf '%s\n' "$numeric_value" | grep -Eq '^[0-9]+$' || vu_die "$VU_CONFIG_ERROR" "Numeric config value is invalid"
    done
    [ "$max_manifest_size" -gt 0 ] && [ "$max_package_size" -gt 0 ] && [ "$max_unpacked_size" -gt 0 ] || vu_die "$VU_CONFIG_ERROR" "Size limits must be greater than zero"
    case "$apply_window" in window|any) ;; *) vu_die "$VU_CONFIG_ERROR" "apply_window must be window or any" ;; esac
    case "$update_method" in full|files) ;; *) update_method=full ;; esac
    for window_value in "$safe_window_start" "$safe_window_end"; do
        printf '%s\n' "$window_value" | grep -Eq '^([01][0-9]|2[0-3]):[0-5][0-9]$' || vu_die "$VU_CONFIG_ERROR" "Safe-window time is invalid"
    done
}

vu_require_commands() {
    missing=
    for command_name in "$@"; do
        command -v "$command_name" >/dev/null 2>&1 || missing="$missing $command_name"
    done
    [ -z "$missing" ] || vu_die "$VU_CONFIG_ERROR" "Missing required commands:$missing"
}

vu_state_get() {
    key=$1
    file=${2:-$VU_STATE_DIR/state}
    [ -r "$file" ] || return 1
    state_value=$(sed -n "s/^${key}=//p" "$file" | tail -n 1)
    [ -n "$state_value" ] || return 1
    printf '%s\n' "$state_value"
}

vu_state_set() {
    key=$1
    value=$2
    [ -d "$VU_STATE_DIR" ] || mkdir -p "$VU_STATE_DIR" || return 1
    file=${3:-$VU_STATE_DIR/state}
    # The same single line already there: no rewrite, no sync (owner 08.11: fewer USB writes; the
    # check every 15 minutes rewrote unchanged state). Duplicates or another value: as before.
    if [ -r "$file" ] && grep -qxF -- "$key=$value" "$file" 2>/dev/null &&
       [ "$(grep -c "^${key}=" "$file" 2>/dev/null)" = 1 ]; then
        return 0
    fi
    tmp=$file.tmp.$$
    if [ -r "$file" ]; then
        sed "/^${key}=/d" "$file" > "$tmp" || return 1
    else
        : > "$tmp" || return 1
    fi
    printf '%s=%s\n' "$key" "$value" >> "$tmp" || return 1
    chmod 600 "$tmp" || return 1
    mv -f "$tmp" "$file" || return 1
    sync
}

vu_atomic_write() {
    destination=$1
    source_file=$2
    mkdir -p "$(dirname "$destination")" || return 1
    temporary=$destination.atomic.$$
    cp "$source_file" "$temporary" || return 1
    chmod 600 "$temporary" || return 1
    cmp -s "$source_file" "$temporary" || { rm -f "$temporary"; return 1; }
    sync
    mv -f "$temporary" "$destination" || return 1
    sync
}

vu_file_mode() {
    path=$1
    mode=$(find "$path" -prune -printf '%m\n' 2>/dev/null | sed -n '1p')
    case "$mode" in
        [0-7]*) printf '%s\n' "$mode"; return 0 ;;
    esac
    # BusyBox find has no -printf: read the permission bits from ls.
    ls -ldn "$path" 2>/dev/null | awk 'NR == 1 {
        p = substr($1, 2, 9); m = 0; s = 0
        for (i = 1; i <= 9; i++) {
            c = substr(p, i, 1); b = (i - 1) % 3
            v = (b == 0) ? 4 : (b == 1) ? 2 : 1
            if (c == "r" || c == "w" || c == "x") m += v * (i <= 3 ? 64 : i <= 6 ? 8 : 1)
            if (c == "s" || c == "t") { m += (i <= 3 ? 64 : i <= 6 ? 8 : 1); s += (i == 3 ? 4 : i == 6 ? 2 : 1) }
            if (c == "S" || c == "T") s += (i == 3 ? 4 : i == 6 ? 2 : 1)
        }
        printf "%s%o\n", (s ? s : ""), m
    }'
}

vu_committed_get() { vu_state_get "$1" "$VU_COMMITTED_FILE"; }
vu_trust_get() { vu_state_get "$1" "$VU_TRUST_FILE"; }
vu_pending_get() { vu_state_get "$1" "$VU_PENDING_DIR/pending.state"; }

vu_installed_version() {
    installed=$(vu_committed_get installed_version 2>/dev/null || :)
    if [ -z "$installed" ] && [ -r "$current_version_file" ]; then
        installed=$(sed -n '1p' "$current_version_file")
    fi
    [ -n "$installed" ] || return 1
    printf '%s\n' "$installed"
}

vu_committed_write() {
    installed_version_value=$1
    installed_update_id_value=$2
    sequence_value=$3
    manifest_hash_value=$4
    health_value=$5
    snapshot=$VU_STATE_DIR/committed.new.$$
    mkdir -p "$VU_STATE_DIR" || return 1
    {
        printf 'installed_version=%s\n' "$installed_version_value"
        printf 'installed_update_id=%s\n' "$installed_update_id_value"
        printf 'last_sequence=%s\n' "$sequence_value"
        printf 'manifest_hash=%s\n' "$manifest_hash_value"
        printf 'last_health_check=%s\n' "$health_value"
    } > "$snapshot" || return 1
    vu_atomic_write "$VU_COMMITTED_FILE" "$snapshot" || { rm -f "$snapshot"; return 1; }
    rm -f "$snapshot"
}

vu_journal_set() { vu_state_set "$1" "$2" "$VU_JOURNAL_FILE"; }

# These phases may already have changed package files. Only recovery or
# rollback may advance the transaction from one of them.
vu_recovery_phase() {
    vu_rp_phase=$(vu_state_get phase "$VU_JOURNAL_FILE" 2>/dev/null || :)
    case "$vu_rp_phase" in
        INSTALLING|VERIFYING|COMMIT_PREPARED|ROLLING_BACK|RECOVERY_REQUIRED)
            printf '%s\n' "$vu_rp_phase" ;;
        *) return 1 ;;
    esac
}

vu_transition() {
    next=$1
    vu_journal_set phase "$next" || vu_die "$VU_INSTALL_ERROR" "Cannot persist updater phase"
    vu_journal_set phase_changed_at "$(date -u '+%Y-%m-%dT%H:%M:%SZ')" || vu_die "$VU_INSTALL_ERROR" "Cannot persist updater timestamp"
    vu_log INFO "State transition: $next"
}

vu_owner_token_valid() {
    printf '%s\n' "$1" | grep -Eq '^[1-9][0-9]*:[0-9]+:vward-update$'
}

vu_boot_id() {
    boot_id=${VWARD_UPDATE_BOOT_ID:-}
    if [ -z "$boot_id" ] && [ -r "$VU_BOOT_ID_FILE" ]; then
        boot_id=$(sed -n '1p' "$VU_BOOT_ID_FILE" 2>/dev/null || :)
    fi
    printf '%s\n' "$boot_id" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]*$' || return 1
    printf '%s\n' "$boot_id"
}

vu_pid_start() {
    proc_pid=$1
    case "$proc_pid" in ''|*[!0-9]*) return 1 ;; esac
    [ -r "/proc/$proc_pid/stat" ] || return 1
    sed 's/^.*) //' "/proc/$proc_pid/stat" 2>/dev/null | awk 'NF>=20 {print $20; exit}'
}

# Fixed kernel reader. 1 means gone; 2 means identity could not be established.
# No pathname/executable selector or "assume dead" fallback is accepted.
vu_process_stat() {
    vu_ps_pid=$1
    [ -d "/proc/$vu_ps_pid" ] || return 1
    vu_ps_line=
    if [ -r "/proc/$vu_ps_pid/stat" ] && IFS= read -r vu_ps_line < "/proc/$vu_ps_pid/stat"; then return 0;fi
    if [ -d "/proc/$vu_ps_pid" ]; then return 2;fi
    return 1
}
vu_actor_status() (
    IFS=' '
    [ "$#" -eq 2 ] || return 2
    case $1 in ''|0*|*[!0-9]*) return 2 ;; esac
    case $2 in ''|*[!0-9]*) return 2 ;; esac
    vu_as_expected=$2
    vu_process_stat "$1" || return $?
    vu_as_rest=${vu_ps_line##*) }
    [ "$vu_as_rest" != "$vu_ps_line" ] || return 2
    # Kernel comm can contain spaces/parentheses; only the fields after its
    # final delimiter are split. A zombie cannot issue more IO, but its lost
    # HTTP/native request still remains fenced by the persistent journal.
    # shellcheck disable=SC2086
    set -- $vu_as_rest
    [ "$#" -ge 20 ] || return 2
    case $1 in Z|X|x) return 1 ;; [A-Za-z]) ;; *) return 2 ;; esac
    shift 19
    case $1 in ''|*[!0-9]*) return 2 ;; esac
    [ "$1" = "$vu_as_expected" ] && return 0
    return 1
)

vu_owner_status() {
    token=$1
    vu_owner_token_valid "$token" || return 2
    pid=${token%%:*}
    if kill -0 "$pid" 2>/dev/null; then
        if [ -r "/proc/$pid/cmdline" ]; then
            tr '\000' ' ' < "/proc/$pid/cmdline" | grep -q 'vward-update' && return 0
            return 2
        fi
        return 2
    fi
    return 1
}

vu_lock_acquire() {
    mkdir -p "$VU_RUN_DIR" || return 1
    lock=$VU_RUN_DIR/updater.lock
    reclaim=$VU_RUN_DIR/updater.lock.reclaim
    recovery=$VU_RUN_DIR/updater.lock.recovery
    [ ! -L "$lock" ] && [ ! -e "$reclaim" ] && [ ! -L "$reclaim" ] && \
        [ ! -e "$recovery" ] && [ ! -L "$recovery" ] || return 1
    if mkdir "$lock" 2>/dev/null; then
        VU_LOCK_TOKEN="$$:$(date +%s):vward-update"
        if ! printf '%s\n' "$VU_LOCK_TOKEN" > "$lock/owner"; then
            rmdir "$lock" 2>/dev/null
            return 1
        fi
        if [ -e "$reclaim" ] || [ -L "$reclaim" ] || [ -e "$recovery" ] || [ -L "$recovery" ]; then
            current=$(sed -n '1p' "$lock/owner" 2>/dev/null || :)
            if [ "$current" = "$VU_LOCK_TOKEN" ]; then
                rm -f "$lock/owner" 2>/dev/null
                rmdir "$lock" 2>/dev/null
            fi
            VU_LOCK_TOKEN=
            return 1
        fi
        VU_LOCK_OWNED=1
        return 0
    fi
    [ -d "$lock" ] && [ ! -L "$lock" ] || return 1
    [ -f "$lock/owner" ] && [ ! -L "$lock/owner" ] && [ -r "$lock/owner" ] || return 1
    owner=$(sed -n '1p' "$lock/owner")
    vu_owner_status "$owner"
    owner_status=$?
    [ "$owner_status" -eq 1 ] || return 1
    case "$lock" in
        */opt/var/run/vward/updater.lock|*/tmp/vward-updater-dryrun.*/run/updater.lock)
            mkdir "$reclaim" 2>/dev/null || return 1
            reclaim_boot_id=$(vu_boot_id) || {
                rmdir "$reclaim" 2>/dev/null
                return 1
            }
            reclaim_token="$reclaim_boot_id:$$:$(date +%s):vward-update-reclaim"
            if ! printf '%s\n' "$reclaim_token" > "$reclaim/owner"; then
                rmdir "$reclaim" 2>/dev/null
                return 1
            fi
            if [ -n "$VU_ROOT_PREFIX" ] && [ -n "${VWARD_TEST_UPDATER_RECLAIM_HOLD:-}" ]; then
                : > "${VWARD_TEST_UPDATER_RECLAIM_HOLD}.ready"
                while [ -e "$VWARD_TEST_UPDATER_RECLAIM_HOLD" ]; do sleep 1; done
            fi
            current=$(sed -n '1p' "$lock/owner" 2>/dev/null || :)
            if [ "$current" != "$owner" ]; then
                rm -f "$reclaim/owner" 2>/dev/null
                rmdir "$reclaim" 2>/dev/null
                return 1
            fi
            if [ -n "$VU_ROOT_PREFIX" ] && [ "${VWARD_TEST_UPDATER_SUCCESSOR_AFTER_STALE:-0}" = 1 ]; then
                rm -f "$lock/owner" || return 1
                rmdir "$lock" 2>/dev/null || return 1
                mkdir "$lock" 2>/dev/null || return 1
                printf '%s\n' 'test-successor-owner' > "$lock/owner" || return 1
            fi
            current=$(sed -n '1p' "$lock/owner" 2>/dev/null || :)
            if [ "$current" != "$owner" ]; then
                rm -f "$reclaim/owner" 2>/dev/null
                rmdir "$reclaim" 2>/dev/null
                return 1
            fi
            if ! rm -f "$lock/owner" || ! rmdir "$lock" 2>/dev/null; then
                rm -f "$reclaim/owner" 2>/dev/null
                rmdir "$reclaim" 2>/dev/null
                return 1
            fi
            ;;
        *) return 1 ;;
    esac
    if mkdir "$lock" 2>/dev/null; then
        VU_LOCK_TOKEN="$$:$(date +%s):vward-update"
        if ! printf '%s\n' "$VU_LOCK_TOKEN" > "$lock/owner"; then
            rmdir "$lock" 2>/dev/null
            rm -f "$reclaim/owner" 2>/dev/null
            rmdir "$reclaim" 2>/dev/null
            return 1
        fi
        current=$(sed -n '1p' "$reclaim/owner" 2>/dev/null || :)
        [ "$current" = "$reclaim_token" ] || return 1
        rm -f "$reclaim/owner" || return 1
        rmdir "$reclaim" 2>/dev/null || return 1
        VU_LOCK_OWNED=1
        return 0
    fi
    rm -f "$reclaim/owner" 2>/dev/null
    rmdir "$reclaim" 2>/dev/null
    return 1
}

vu_lock_release() {
    lock=$VU_RUN_DIR/updater.lock
    [ "$VU_LOCK_OWNED" = 1 ] || return 0
    [ -d "$lock" ] || return 0
    current=$(sed -n '1p' "$lock/owner" 2>/dev/null || :)
    [ "$current" = "$VU_LOCK_TOKEN" ] || return 1
    rm -f "$lock/owner" || return 1
    rmdir "$lock" 2>/dev/null || return 1
    VU_LOCK_OWNED=0
}

vu_barrier_recover_stale() {
    request_exists=0
    barrier_exists=0
    request_token=
    barrier_token=
    { [ -e "$VU_REQUEST_MARKER" ] || [ -L "$VU_REQUEST_MARKER" ]; } && request_exists=1
    { [ -e "$VU_BARRIER_LOCK" ] || [ -L "$VU_BARRIER_LOCK" ]; } && barrier_exists=1
    [ "$request_exists" -eq 0 ] && [ "$barrier_exists" -eq 0 ] && return 0

    if [ "$request_exists" -eq 1 ]; then
        [ -f "$VU_REQUEST_MARKER" ] || return 1
        request_token=$(sed -n '1p' "$VU_REQUEST_MARKER" 2>/dev/null || :)
        vu_owner_token_valid "$request_token" || return 1
    fi
    if [ "$barrier_exists" -eq 1 ]; then
        [ -r "$VU_BARRIER_LOCK/owner" ] || return 1
        barrier_token=$(sed -n '1p' "$VU_BARRIER_LOCK/owner" 2>/dev/null || :)
        vu_owner_token_valid "$barrier_token" || return 1
    fi
    if [ -n "$request_token" ] && [ -n "$barrier_token" ] && [ "$request_token" != "$barrier_token" ]; then
        return 1
    fi
    token=${request_token:-$barrier_token}
    vu_owner_status "$token"
    status=$?
    [ "$status" -eq 1 ] || return 1

    if [ "$barrier_exists" -eq 1 ]; then
        current=$(sed -n '1p' "$VU_BARRIER_LOCK/owner" 2>/dev/null || :)
        [ "$current" = "$token" ] || return 1
        rm -f "$VU_BARRIER_LOCK/owner" || return 1
        rmdir "$VU_BARRIER_LOCK" 2>/dev/null || return 1
    fi
    if [ "$request_exists" -eq 1 ]; then
        current=$(sed -n '1p' "$VU_REQUEST_MARKER" 2>/dev/null || :)
        [ "$current" = "$token" ] || return 1
        rm -f "$VU_REQUEST_MARKER" || return 1
    fi
    vu_log WARN "Recovered stale update barrier owned by $token"
    return 0
}

vu_staging_cleanup_orphans() {
    [ -d "$VU_STAGING_DIR" ] || return 0
    for orphan in "$VU_STAGING_DIR"/transaction.*; do
        [ -d "$orphan" ] || continue
        case "$orphan" in "$VU_STAGING_DIR"/transaction.[0-9]*) rm -rf "${orphan:?}" || return 1 ;; *) return 1 ;; esac
    done
}

vu_semver_valid() {
    version_value=$1
    printf '%s\n' "$version_value" | grep -Eq '^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)(-[0-9A-Za-z-]+(\.[0-9A-Za-z-]+)*)?$' || return 1
    prerelease=${version_value#*-}
    [ "$prerelease" = "$version_value" ] && return 0
    old_ifs=$IFS
    IFS=.
    for identifier in $prerelease; do
        case "$identifier" in 0|'') ;; 0[0-9]*) IFS=$old_ifs; return 1 ;; esac
    done
    IFS=$old_ifs
}

# Only the product gains a two-part stable name. Engine versions keep the
# original grammar. Preserve the signed spelling in manifests and state.
vu_product_version_valid() {
    [ "$1" = 2.0 ] || vu_semver_valid "$1"
}

vu_version_cmp() {
    awk -v left="$1" -v right="$2" '
      function splitver(v, core, pre, p) { p=index(v,"-"); if (p) { core=substr(v,1,p-1); pre=substr(v,p+1) } else { core=v; pre="" } return core SUBSEP pre }
      function numeric(v) { return v ~ /^[0-9]+$/ }
      BEGIN {
        l=splitver(left); split(l,lv,SUBSEP); r=splitver(right); split(r,rv,SUBSEP)
        split(lv[1],lc,"."); split(rv[1],rc,".")
        # AWK converts an absent patch field in product version 2.0 to zero.
        for(i=1;i<=3;i++){ if((lc[i]+0)<(rc[i]+0)){print -1;exit} if((lc[i]+0)>(rc[i]+0)){print 1;exit} }
        if(lv[2]=="" && rv[2]==""){print 0;exit} if(lv[2]==""){print 1;exit} if(rv[2]==""){print -1;exit}
        ln=split(lv[2],lp,"."); rn=split(rv[2],rp,"."); n=(ln>rn?ln:rn)
        for(i=1;i<=n;i++){
          if(i>ln){print -1;exit} if(i>rn){print 1;exit}
          lnum=numeric(lp[i]); rnum=numeric(rp[i])
          if(lnum && rnum){if((lp[i]+0)<(rp[i]+0)){print -1;exit} if((lp[i]+0)>(rp[i]+0)){print 1;exit}}
          else if(lnum && !rnum){print -1;exit} else if(!lnum && rnum){print 1;exit}
          else {if(lp[i]<rp[i]){print -1;exit} if(lp[i]>rp[i]){print 1;exit}}
        }
        print 0
      }'
}

vu_version_lt() { [ "$(vu_version_cmp "$1" "$2")" -lt 0 ]; }

vu_manifest_validate() {
    manifest=$1
    jq -e '
      type == "object" and
      (.signed | type == "object") and
      ((.signature | type) == "string" and (.signature | length) > 0) and
      (.signed.schema == 1) and
      (.signed.update_id | type == "string") and
      (.signed.sequence as $sequence |
        ($sequence | type) == "number" and
        $sequence >= 1 and
        $sequence == ($sequence | floor)) and
      (.signed.version | type == "string") and
      (.signed.channel | type == "string") and
      (.signed.priority | IN("ROUTINE", "IMPORTANT", "CRITICAL")) and
      (.signed.published_at | type == "string") and
      (.signed.min_updater_version | type == "string") and
      ((.signed.package.url | type) == "string" and
       (.signed.package.url | startswith("https://"))) and
      (.signed.package.sha256 | type == "string") and
      (.signed.package.size as $package_size |
        ($package_size | type) == "number" and
        $package_size > 0 and
        $package_size == ($package_size | floor)) and
      (((.signed.package.unpacked_size as $unpacked_size |
          ($unpacked_size | type) == "number" and
          $unpacked_size > 0 and
          $unpacked_size == ($unpacked_size | floor))) or
       (((env.VWARD_ROOT_PREFIX // "") != "") and
        ((env.VWARD_TEST_PACKAGE // "") != "") and
        ((.signed.package | has("unpacked_size")) | not))) and
      (.signed.compatibility.min_vward | type == "string") and
      (.signed.compatibility.max_vward | type == "string") and
      (.signed.affected_components | type == "array") and
      (.signed.affected_services | type == "array") and
      (.signed.health_profile | type == "string") and
      (.signed.requires_reboot | type == "boolean") and
      (.signed.rollback_policy | IN("automatic", "manual")) and
      (.signed.signature.algorithm == "Ed25519") and
      ((.signed.signature.key_id | type) == "string" and
       (.signed.signature.key_id | length) > 0)
    ' "$manifest" >/dev/null 2>&1 || return 1

    manifest_update_id=$(jq -r '.signed.update_id' "$manifest") || return 1
    case "$manifest_update_id" in
        ''|*[!A-Za-z0-9._-]*) return 1 ;;
    esac

    manifest_package_sha=$(jq -r '.signed.package.sha256' "$manifest") || return 1
    [ "${#manifest_package_sha}" -eq 64 ] || return 1
    case "$manifest_package_sha" in
        *[!0-9a-f]*) return 1 ;;
    esac

    return 0
}

vu_signed_hash() {
    manifest=$1
    jq -cS '.signed' "$manifest" | sha256sum | awk '{print $1}'
}

# vu_tool_state PROGRAM ARGS...: «runs», or «rc=N» (N 128 and up: the program itself crashed -
# 132 illegal instruction, 139 memory) - for the journal when a check fails (11.11.2026: «Manifest
# structure/signature verification failed» did not say which tool, and it could not be told).
vu_tool_state() {
    "$@" </dev/null >/dev/null 2>&1
    vts_rc=$?
    if [ "$vts_rc" = 0 ]; then echo runs; else echo "rc=$vts_rc"; fi
}

vu_manifest_verify_signature() {
    manifest=$1
    [ -r "$public_key_file" ] || return 1
    signed=$VU_STAGING_DIR/signed.json
    signature=$VU_STAGING_DIR/signature.bin
    mkdir -p "$VU_STAGING_DIR" || return 1
    jq -cS '.signed' "$manifest" > "$signed" || return 1
    vu_sig=$(jq -r '.signature' "$manifest") || return 1
    printf '%s' "$vu_sig" | openssl base64 -d -A > "$signature" 2>/dev/null && [ -s "$signature" ] ||
        printf '%s' "$vu_sig" | base64 -d > "$signature" 2>/dev/null || return 1
    if openssl pkeyutl -verify -pubin -inkey "$public_key_file" -rawin -in "$signed" -sigfile "$signature" >/dev/null 2>&1; then
        vu_openssl_keep
        return 0
    fi
    # Entware's openssl after an upgrade can crash on this check (3.5.5 on MIPS, Viva
    # 2026-10-04: «Segmentation fault», every update refused as unsigned). The copy kept
    # from the last openssl that verified checks instead; nothing else is ever accepted.
    vu_ok=$(vu_openssl_dir)/openssl
    [ -x "$vu_ok" ] || return 1
    "$vu_ok" pkeyutl -verify -pubin -inkey "$public_key_file" -rawin -in "$signed" -sigfile "$signature" >/dev/null 2>&1 || return 1
    vu_log WARN "System openssl failed the signature check; the kept copy verified it"
}

# The engine's own copy of an openssl that verified a signature: the program and its
# libraries, run through a wrapper. Kept once, never replaced by one that did not verify.
vu_openssl_dir() { printf '%s\n' "$VU_STATE_DIR/openssl"; }
vu_openssl_keep() {
    # A dry run writes nothing outside its own temporary folder.
    [ "${persist_trust:-1}" != 0 ] || return 0
    ok_dir=$(vu_openssl_dir)
    [ -x "$ok_dir/openssl" ] && return 0
    ok_bin=$(command -v openssl 2>/dev/null) || return 0
    case "$ok_bin" in /*) ;; *) return 0 ;; esac
    ok_lib=$(dirname "$(dirname "$ok_bin")")/lib
    rm -rf "${ok_dir:?}.new.$$"
    mkdir -p "$ok_dir.new.$$/lib" || return 0
    cp -p "$ok_bin" "$ok_dir.new.$$/openssl.bin" 2>/dev/null || { rm -rf "${ok_dir:?}.new.$$"; return 0; }
    for ok_f in "$ok_lib"/libcrypto.so* "$ok_lib"/libssl.so*; do
        [ -e "$ok_f" ] && cp -pP "$ok_f" "$ok_dir.new.$$/lib/" 2>/dev/null
    done
    printf '#!/bin/sh\nLD_LIBRARY_PATH=%s/lib exec %s/openssl.bin "$@"\n' "$ok_dir" "$ok_dir" > "$ok_dir.new.$$/openssl" &&
        chmod 755 "$ok_dir.new.$$/openssl" && rm -rf "${ok_dir:?}" && mv "$ok_dir.new.$$" "$ok_dir" ||
        rm -rf "${ok_dir:?}.new.$$"
    return 0
}

vu_manifest_static_policy() {
    manifest=$1
    version=$(jq -r '.signed.version' "$manifest")
    manifest_channel=$(jq -r '.signed.channel' "$manifest")
    vu_product_version_valid "$version" || return "$VU_COMPAT_ERROR"
    # A first install (vward-update.sh --install) has no version yet.
    if [ "${VU_FIRST_INSTALL:-0}" != 1 ]; then
        current_version=$(vu_installed_version) || return "$VU_COMPAT_ERROR"
        vu_product_version_valid "$current_version" || return "$VU_COMPAT_ERROR"
    fi
    [ "$manifest_channel" = "$channel" ] || return "$VU_COMPAT_ERROR"
    [ "$(jq -r '.signed.requires_reboot' "$manifest")" = false ] || return "$VU_COMPAT_ERROR"
    [ "$(jq -r '.signed.affected_services | length' "$manifest")" -eq 0 ] || return "$VU_COMPAT_ERROR"
    required_updater=$(jq -r '.signed.min_updater_version' "$manifest")
    vu_semver_valid "$required_updater" || return "$VU_COMPAT_ERROR"
    vu_version_lt "${2:-$minimum_updater_version}" "$required_updater" && return "$VU_COMPAT_ERROR"
    min=$(jq -r '.signed.compatibility.min_vward' "$manifest")
    max=$(jq -r '.signed.compatibility.max_vward' "$manifest")
    vu_product_version_valid "$min" && vu_product_version_valid "$max" || return "$VU_COMPAT_ERROR"
    return "$VU_OK"
}

vu_trust_check_and_maybe_advance() {
    manifest=$1
    persist=${2:-1}
    sequence=$(jq -r '.signed.sequence' "$manifest")
    update_id=$(jq -r '.signed.update_id' "$manifest")
    signed_hash=$(vu_signed_hash "$manifest") || return "$VU_VERIFY_ERROR"
    highest=$(vu_trust_get highest_seen_sequence 2>/dev/null || vu_committed_get last_sequence 2>/dev/null || printf '0')
    highest_id=$(vu_trust_get highest_seen_update_id 2>/dev/null || vu_committed_get installed_update_id 2>/dev/null || :)
    if [ "$sequence" -lt "$highest" ]; then
        return "$VU_COMPAT_ERROR"
    fi
    if [ "$sequence" -eq "$highest" ]; then
        # One release is signed twice, for the full-package (v1) and the
        # per-file (v2) feed: the same sequence and update_id with another
        # hash is that release, not a replay.  Another update_id still is.
        [ "$update_id" = "$highest_id" ] || return "$VU_COMPAT_ERROR"
        return "$VU_OK"
    fi
    [ "$persist" = 1 ] || return "$VU_OK"
    snapshot=$VU_STATE_DIR/trust.new.$$
    mkdir -p "$VU_STATE_DIR" || return "$VU_INSTALL_ERROR"
    {
        printf 'highest_seen_sequence=%s\n' "$sequence"
        printf 'highest_seen_update_id=%s\n' "$update_id"
        printf 'highest_seen_manifest_hash=%s\n' "$signed_hash"
        printf 'trusted_at=%s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
    } > "$snapshot" || return "$VU_INSTALL_ERROR"
    vu_atomic_write "$VU_TRUST_FILE" "$snapshot" || { rm -f "$snapshot"; return "$VU_INSTALL_ERROR"; }
    rm -f "$snapshot"
    return "$VU_OK"
}

vu_quarantine_matches() {
    manifest=$1
    [ -r "$VU_QUARANTINE_FILE" ] || return 1
    qseq=$(vu_state_get sequence "$VU_QUARANTINE_FILE" 2>/dev/null || :)
    qid=$(vu_state_get update_id "$VU_QUARANTINE_FILE" 2>/dev/null || :)
    seq=$(jq -r '.signed.sequence' "$manifest")
    id=$(jq -r '.signed.update_id' "$manifest")
    # The release is sequence + update_id: a v1 and a v2 manifest of the same release have
    # different hashes, and a hash match let a quarantined release in again.
    [ -n "$qseq" ] && [ "$qseq" = "$seq" ] && [ "$qid" = "$id" ]
}

vu_quarantine_store() {
    manifest=$1
    failure_class=$2
    snapshot=$VU_STATE_DIR/quarantine.new.$$
    mkdir -p "$VU_STATE_DIR" || return 1
    {
        printf 'update_id=%s\n' "$(jq -r '.signed.update_id' "$manifest")"
        printf 'sequence=%s\n' "$(jq -r '.signed.sequence' "$manifest")"
        printf 'manifest_hash=%s\n' "$(vu_signed_hash "$manifest")"
        printf 'failure_class=%s\n' "$failure_class"
        printf 'failed_at=%s\n' "$(date -u '+%Y-%m-%dT%H:%M:%SZ')"
    } > "$snapshot" || return 1
    vu_atomic_write "$VU_QUARANTINE_FILE" "$snapshot" || { rm -f "$snapshot"; return 1; }
    rm -f "$snapshot"
}

# Product admission always uses the executing engine's own version.
vu_manifest_check_policy() { vu_release_policy_for_engine "$1" "${2:-1}" "$minimum_updater_version"; }

# Internal to the signed engine bridge as well as ordinary product admission.
vu_release_policy_for_engine() {
    manifest=$1
    persist_trust=${2:-1}
    vu_manifest_static_policy "$manifest" "$3"
    rc=$?
    [ "$rc" -eq "$VU_OK" ] || return "$rc"

    sequence=$(jq -r '.signed.sequence' "$manifest")
    version=$(jq -r '.signed.version' "$manifest")
    update_id=$(jq -r '.signed.update_id' "$manifest")
    committed_seq=$(vu_committed_get last_sequence 2>/dev/null || printf '0')
    committed_id=$(vu_committed_get installed_update_id 2>/dev/null || :)
    if [ "${VU_FIRST_INSTALL:-0}" = 1 ]; then
        # Nothing installed to compare with: signature, sequence and trust only.
        vu_trust_check_and_maybe_advance "$manifest" "$persist_trust"
        rc=$?
        [ "$rc" -eq "$VU_OK" ] || return "$rc"
        vu_quarantine_matches "$manifest" && return "$VU_QUARANTINED"
        return "$VU_OK"
    fi
    current_version=$(vu_installed_version) || return "$VU_COMPAT_ERROR"

    # The release already installed: nothing to do.  Its per-file (v2) manifest
    # is signed apart from the v1 one the release may have come in with, so its
    # hash differs from the one kept at commit; that is not a replay, and nothing
    # is applied from it either way.
    if [ "$sequence" -eq "$committed_seq" ] && [ "$update_id" = "$committed_id" ] && [ "$version" = "$current_version" ]; then
        return "$VU_NO_UPDATE"
    fi

    [ "$sequence" -gt "$committed_seq" ] || return "$VU_COMPAT_ERROR"
    min=$(jq -r '.signed.compatibility.min_vward' "$manifest")
    max=$(jq -r '.signed.compatibility.max_vward' "$manifest")
    vu_version_lt "$current_version" "$min" && return "$VU_COMPAT_ERROR"
    vu_version_lt "$max" "$current_version" && return "$VU_COMPAT_ERROR"
    vu_version_lt "$current_version" "$version" || return "$VU_COMPAT_ERROR"

    vu_trust_check_and_maybe_advance "$manifest" "$persist_trust"
    rc=$?
    [ "$rc" -eq "$VU_OK" ] || return "$rc"
    vu_quarantine_matches "$manifest" && return "$VU_QUARANTINED"
    return "$VU_OK"
}

# The feed an update is taken from: manifest_url and manifest_v2_url (tab-separated) as
# update.conf holds them NOW, read from the file and not from this process's memory, so a
# channel changed in the Panel after this process started is seen.  The owner may switch
# «Стабильная» / «Разработка» at any time (2026-11-01): an update found on one feed is
# never applied once the router follows another one.
vu_feed_now() {
    if [ -r "$VU_CONFIG" ]; then
        awk -v u="$manifest_url" -v v="$manifest_v2_url" '
            function val(x) { x = substr(x, index(x, "=") + 1); gsub(/^[ \t]+|[ \t\r]+$/, "", x)
                if (x ~ /^".*"$/ || x ~ /^\047.*\047$/) x = substr(x, 2, length(x) - 2); return x }
            { k = $0; sub(/=.*/, "", k); gsub(/[ \t\r]/, "", k) }
            k == "manifest_url" { u2 = val($0); hu = 1 }
            k == "manifest_v2_url" { v2 = val($0); hv = 1 }
            END { printf "%s\t%s\n", hu ? u2 : u, hv ? v2 : v }' "$VU_CONFIG"
    else
        printf '%s\t%s\n' "$manifest_url" "$manifest_v2_url"
    fi
}
# The feed this process fetched from (its configuration as loaded at start).
vu_feed_loaded() { printf '%s\t%s\n' "$manifest_url" "$manifest_v2_url"; }

# vu_feed_bound: the update in hand belongs to the feed update.conf names now - the one
# this process fetched from and, for a stored (pending) update, the one it was found on.
# A pending update stored before this binding existed has no feed: it is never used as it is
# (vward-update.sh reads the configured feed again instead).
vu_feed_bound() {
    vfb_now=$(vu_feed_now) || return 1
    [ "$(vu_feed_loaded)" = "$vfb_now" ] || return 1
    [ "${use_pending_manifest:-0}" = 1 ] || return 0
    [ "$(sed -n 's/^feed=//p' "$VU_PENDING_DIR/pending.state" 2>/dev/null | tail -n 1 | tr '\001' '\t')" = "$vfb_now" ]
}

vu_pending_store() {
    manifest=$1
    mkdir -p "$VU_PENDING_DIR" || return 1
    manifest_tmp=$VU_PENDING_DIR/manifest.json.tmp.$$
    cp "$manifest" "$manifest_tmp" || return 1
    manifest_hash=$(vu_signed_hash "$manifest_tmp") || return 1
    new_update_id=$(jq -r '.signed.update_id' "$manifest")
    old_update_id=$(vu_pending_get update_id 2>/dev/null || :)
    if [ "$new_update_id" = "$old_update_id" ]; then
        first_seen=$(vu_pending_get first_seen_at 2>/dev/null || vu_now_epoch)
    else
        first_seen=$(vu_now_epoch)
        rm -f "$VU_PENDING_DIR/package.tar.gz"
        rm -rf "${VU_PENDING_DIR:?}/files"
    fi
    pending_state=$VU_PENDING_DIR/pending.new.$$
    {
        printf 'update_id=%s\n' "$new_update_id"
        printf 'sequence=%s\n' "$(jq -r '.signed.sequence' "$manifest")"
        printf 'version=%s\n' "$(jq -r '.signed.version' "$manifest")"
        printf 'priority=%s\n' "$(jq -r '.signed.priority' "$manifest")"
        printf 'first_seen_at=%s\n' "$first_seen"
        printf 'manifest_hash=%s\n' "$manifest_hash"
        printf 'escalated=0\n'
        # The feed it was found on (\001 between the two addresses: one line, no tab).
        printf 'feed=%s\n' "$(vu_feed_loaded | tr '\t' '\001')"
    } > "$pending_state" || return 1
    vu_atomic_write "$VU_PENDING_DIR/manifest.json" "$manifest_tmp" || return 1
    vu_atomic_write "$VU_PENDING_DIR/pending.state" "$pending_state" || return 1
    rm -f "$manifest_tmp" "$pending_state"
}

vu_pending_clear() {
    rm -rf "${VU_PENDING_DIR:?}/files"
    for pending_file in manifest.json package.tar.gz pending.state; do
        rm -f "$VU_PENDING_DIR/$pending_file"
    done
}

vu_auto_allowed() {
    [ "$auto_apply" = 1 ] || return 1
    case "$1" in
        CRITICAL) [ "$auto_critical" = 1 ] ;;
        IMPORTANT) [ "$auto_important" = 1 ] ;;
        ROUTINE) [ "$auto_routine" = 1 ] ;;
        *) return 1 ;;
    esac
}

vu_now_epoch() { printf '%s\n' "${VWARD_TEST_NOW_EPOCH:-$(date +%s)}"; }

vu_schedule_ready() {
    priority=$1
    first_seen=$2
    # The owner pressed «Установить» in VWARD (confirmed there): no waiting for the window.
    [ "${VWARD_UPDATE_MANUAL:-0}" != 1 ] || return 0
    now=$(vu_now_epoch)
    waited=$((now - first_seen))
    [ "$waited" -ge 0 ] || waited=0
    case "$priority" in
        CRITICAL) return 0 ;;
        IMPORTANT)
            vu_in_safe_window && return 0
            [ "$waited" -ge "$important_max_delay_seconds" ] || return 1
            [ ! -r "$VU_PENDING_DIR/pending.state" ] || vu_state_set escalated 1 "$VU_PENDING_DIR/pending.state" || return 1
            return 0 ;;
        ROUTINE)
            vu_in_safe_window && return 0
            [ "$waited" -ge "$routine_max_delay_seconds" ] || return 1
            [ ! -r "$VU_PENDING_DIR/pending.state" ] || vu_state_set escalated 1 "$VU_PENDING_DIR/pending.state" || return 1
            return 0 ;;
        *) return 1 ;;
    esac
}

vu_free_kb() {
    space_kind=$1
    space_path=$2
    case "$space_kind" in
        staging) override=${VWARD_TEST_FREE_STAGING_KB:-} ;;
        backup) override=${VWARD_TEST_FREE_BACKUP_KB:-} ;;
        target) override=${VWARD_TEST_FREE_TARGET_KB:-} ;;
        *) override= ;;
    esac
    if [ -n "$VU_ROOT_PREFIX" ] && [ -n "$override" ]; then
        printf '%s\n' "$override"
        return 0
    fi
    df -Pk "$space_path" 2>/dev/null | awk 'NR==2 {print $4}'
}

vu_manifest_unpacked_size() {
    manifest=$1
    unpacked=$(jq -r '.signed.package.unpacked_size // empty' "$manifest")
    if [ -n "$unpacked" ]; then
        printf '%s\n' "$unpacked"
        return 0
    fi
    if [ -n "$VU_ROOT_PREFIX" ] && [ -r "${VWARD_TEST_PACKAGE:-}" ]; then
        tar -tvzf "$VWARD_TEST_PACKAGE" 2>/dev/null | awk '
          BEGIN {sum=0}
          {t=substr($1,1,1); if(t=="-"){if($3 !~ /^[0-9]+$/) exit 1; sum+=$3} else if(t!="d") exit 1}
          END {printf "%.0f\n",sum}'
        return $?
    fi
    return 1
}

vu_manifest_space_preflight() {
    manifest=$1
    package_size=$(jq -r '.signed.package.size' "$manifest")
    unpacked_size=$(vu_manifest_unpacked_size "$manifest") || return 1
    [ "$package_size" -le "$max_package_size" ] || return 1
    [ "$unpacked_size" -le "$max_unpacked_size" ] || return 1
    package_kb=$(((package_size + 1023) / 1024))
    unpacked_kb=$(((unpacked_size + 1023) / 1024))
    required_kb=$((package_kb + unpacked_kb + minimum_free_kb))
    mkdir -p "$VU_STAGING_DIR" || return 1
    staging_free=$(vu_free_kb staging "$VU_STAGING_DIR")
    [ -n "$staging_free" ] && [ "$staging_free" -ge "$required_kb" ]
}

# vu_curl ARGS: curl, and when it fails, the same request once more bound to the
# device of the main default route (the provider): a dead VPN tunnel that the
# router's policy sends the feed host through must not stop updates.
vu_wan_dev() {
    ip -4 route show default 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "dev") { print $(i + 1); exit }}'
}

# vu_get ARGS: curl, through VWARD's vward_fetch when the device profile has it: when curl
# crashes on HTTPS (Entware's OpenSSL 3.5.5 on some MIPS routers, a Viva 2026-10-11, every
# update failed with curl 138) uclient-fetch with mbedTLS downloads instead.
vu_get() {
    command -v vward_fetch >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    if command -v vward_fetch >/dev/null 2>&1; then vward_fetch "$@"; else curl --http1.1 "$@"; fi
}

vu_curl() {
    vu_get "$@" && return 0
    vu_curl_rc=$?
    [ "${VU_DIRECT_FALLBACK:-1}" = 1 ] || return "$vu_curl_rc"
    vu_curl_dev=$(vu_wan_dev | head -n 1)
    [ -n "$vu_curl_dev" ] || return "$vu_curl_rc"
    vu_log WARN "Download failed (curl $vu_curl_rc); retrying directly through $vu_curl_dev"
    vu_get --interface "$vu_curl_dev" "$@"
}

# vu_fetch_feed URL OUTPUT MAX: 0 fetched, 44 no such feed (404), 1 failed.
vu_fetch_feed() {
    url=$1 output=$2 max_bytes=$3
    case "$url" in https://*) ;; *) return 1 ;; esac
    tmp=$output.part.$$
    rm -f "$tmp"
    code=$(vu_curl --silent --show-error --location --proto '=https' --tlsv1.2 \
        --connect-timeout 15 --max-time 180 --retry 3 \
        --max-filesize "$max_bytes" --output "$tmp" --write-out '%{http_code}' "$url") || { rm -f "$tmp"; return 1; }
    # A retried request printed two codes; the last one is the answer.
    code=$(printf '%s' "$code" | tail -c 3)
    case "$code" in
        200) ;;
        404) rm -f "$tmp"; return 44 ;;
        *) rm -f "$tmp"; return 1 ;;
    esac
    size=$(wc -c < "$tmp" | tr -d ' ')
    [ "$size" -le "$max_bytes" ] || { rm -f "$tmp"; return 1; }
    mv -f "$tmp" "$output"
}

vu_fetch_bounded() {
    url=$1
    output=$2
    max_bytes=$3
    case "$url" in https://*) ;; *) return 1 ;; esac
    tmp=$output.part.$$
    rm -f "$tmp"
    vu_curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
        --connect-timeout 15 --max-time 180 --retry 3 --retry-all-errors \
        --max-filesize "$max_bytes" --output "$tmp" "$url" || { rm -f "$tmp"; return 1; }
    size=$(wc -c < "$tmp" | tr -d ' ')
    [ "$size" -le "$max_bytes" ] || { rm -f "$tmp"; return 1; }
    mv -f "$tmp" "$output"
}

vu_safe_target() {
    target=$1
    case "$target" in *../*|*/..|*/./*|*//* ) return 1 ;; esac
    case "$target" in
        /opt/share/vward/core/vward-core.release-candidate) return 0 ;;
        /opt/bin/vward-dns-media.sh|/opt/share/vward/dns-media/domains.txt) return 0 ;;
        /opt/share/vward/dns-media/vward-dns-linux-mipsle|/opt/share/vward/dns-media/vward-dns-linux-mips|/opt/share/vward/dns-media/vward-dns-linux-arm64|/opt/share/vward/dns-media/vward-dns-linux-amd64) return 0 ;;
        /opt/bin/vward-route-test.sh|/opt/bin/vward-route-reconciler.sh|/opt/bin/vward-route-hints-update.sh|/opt/bin/vward-housekeeping.sh|/opt/bin/vward-route-resolve4.sh|/opt/bin/vward-route.sh|/opt/bin/vward-route-engine.sh|/opt/bin/vward-route-discovery.sh|/opt/bin/vward-busybox-recover.sh|/opt/bin/vward-cron-supervisor.sh|/opt/bin/vward-sentinel.sh|/opt/bin/vward-sentinel-act.sh|/opt/bin/vward-off.sh|/opt/bin/vward-policy-chain.sh|/opt/bin/vward-policy-audit.sh|/opt/bin/vward-policy-reconcile.sh|/opt/bin/vward-policy-sync.sh|/opt/bin/vward-wan-guard.sh|/opt/bin/vward-wan-recovery.sh|/opt/bin/vward-tunnel-guard.sh|/opt/bin/vward-tunnel-health.sh|/opt/bin/vward-awg-engine.sh|/opt/bin/vward-vless-engine.sh|/opt/bin/vward-tunnel-quality.sh|/opt/lib/vward/vward-device-profile.sh|/opt/lib/vward/vward-runtime-admission.sh|/opt/lib/vward/vward-entware-pkg.sh|/opt/lib/vward/vward-dns-mode.sh|/opt/lib/vward/vward-vpn-engines.sh|/opt/lib/vward/vward-components-status.sh|/opt/etc/init.d/S89vward-update-recovery|/opt/etc/init.d/S90crond|/opt/etc/init.d/S91vward-route-engine|/opt/etc/init.d/S92vward-runtime|/opt/etc/init.d/S93vward-console|/opt/share/vward/console/lighttpd.conf|/opt/share/vward/console/www/index.html|/opt/share/vward/console/www/assets/vward-console.css|/opt/share/vward/console/www/assets/vward-console.js|/opt/share/vward/console/www/cgi-bin/api.cgi|/opt/bin/vward-console-config.sh|/opt/share/vward/settings-registry.json|/opt/share/vward/console/services-catalog.json|/opt/share/vward/package-map.tsv|/opt/share/vward/VERSION) return 0 ;;
        /opt/bin/vward-wifi-client-monitor.sh|/opt/bin/vward-wifi-client-analyze.sh|/opt/bin/vward-wifi-client-control.sh|/opt/bin/vward-wifi-client-scheduler.sh) return 0 ;;
        /opt/bin/vward-ads-privacy-guard.sh|/opt/bin/vward-ads-privacy-sources-update.sh|/opt/bin/vward-ads-privacy-publish.sh|/opt/bin/vward-ads-privacy-probe.sh|/opt/bin/vward-ads-privacy-control.sh|/opt/bin/vward-ads-privacy-scheduler.sh|/opt/bin/vward-ads-privacy-settings.sh|/opt/bin/vward-ads-privacy-source-control.sh|/opt/bin/vward-ads-privacy-query-read.sh|/opt/bin/vward-ads-privacy-view.sh|/opt/bin/vward-ads-privacy-clients.sh|/opt/bin/vward-ads-privacy-dns-guard.sh|/opt/bin/vward-ads-privacy-route-dns.sh|/opt/bin/vward-ads-privacy-rules-rebuild.sh|/opt/bin/vward-ads-privacy-job.sh|/opt/bin/vward-ads-privacy-health.sh|/opt/bin/vward-ads-privacy-https.sh) return 0 ;;
        /opt/bin/vward-domain-classifier.sh|/opt/bin/vward-domain-migrate-dry-run.sh|/opt/lib/vward/vward-domain-classifier-lib.sh) return 0 ;;
        /opt/share/vward/ads-privacy-guard/vward-ads-privacy-common.sh|/opt/share/vward/ads-privacy-guard/source-registry.json|/opt/share/vward/ads-privacy-guard/trust-core.tsv|/opt/share/vward/ads-privacy-guard/https/vward-ads-privacy-https-common.sh|/opt/share/vward/ads-privacy-guard/https/providers/3proxy.sh) return 0 ;;
        /opt/share/vward/route-engine/catalogs/4pda.domains|/opt/share/vward/route-engine/catalogs/adult.domains|/opt/share/vward/route-engine/catalogs/epic-games.domains|/opt/share/vward/route-engine/catalogs/steam.domains|/opt/share/vward/route-engine/catalogs/x-twitter.domains) return 0 ;;
        *) return 1 ;;
    esac
}

vu_local_target() {
    case "$1" in
        /opt/etc/vward/*|/opt/var/*|/tmp/*|/opt/share/vward/updater/*|*/hints.conf|*/skip-domains.conf|*.bak|*.before-*|*.failed-*) return 0 ;;
        *) return 1 ;;
    esac
}

vu_package_validate() {
    package_dir=$1
    package_manifest=$package_dir/package-manifest.json
    jq -e '.schema == 1 and
      ((.files | type) == "array" and (.files | length) > 0) and
      all(.files[];
        (.source | type) == "string" and
        (.target | type) == "string" and
        (.sha256 | type) == "string" and
        (.mode | type) == "string" and
        ((.component | type) == "string" and (.component | length) > 0) and
        (.restart_policy | IN("none", "deferred")) and
        (.config_policy == "program-only"))' "$package_manifest" >/dev/null 2>&1 || return 1
    jq -r '.files[] | [.source,.target,.sha256,.mode] | @tsv' "$package_manifest" |
    while IFS="$(printf '\t')" read -r source target expected mode; do
        case "$source" in ''|..|/*|*../*|../*|*/..) return 1 ;; esac
        [ "${#expected}" -eq 64 ] || return 1
        case "$expected" in *[!0-9a-f]*) return 1 ;; esac
        vu_safe_target "$target" || return 1
        vu_local_target "$target" && return 1
        [ -f "$package_dir/$source" ] || return 1
        actual=$(sha256sum "$package_dir/$source" | awk '{print $1}')
        [ "$actual" = "$expected" ] || return 1
        [ "$mode" = 0644 ] || [ "$mode" = 0755 ] || return 1
    done
}

vu_in_safe_window() {
    [ "$apply_window" != any ] || return 0
    now=${VWARD_TEST_NOW_HM:-$(date '+%H:%M')}
    if [ "$safe_window_start" \< "$safe_window_end" ]; then
        [ "$now" \> "$safe_window_start" ] && [ "$now" \< "$safe_window_end" ]
    else
        [ "$now" \> "$safe_window_start" ] || [ "$now" \< "$safe_window_end" ]
    fi
}

vu_activity_clear() {
    # VU_ACTIVITY_WHY: what is still at work when it is not clear (fix.35.4: «Could not quiesce»
    # at 02:02:59 03.11 said nothing more). A name of a component or a lock, nothing secret.
    VU_ACTIVITY_WHY=
    active_root="$VU_ROOT_PREFIX/tmp/vward-runtime-active"
    if [ -d "$active_root" ] && [ ! -L "$active_root" ]; then
        active_owner_uid=${VWARD_ADMISSION_OWNER_UID:-$(id -u)}
        # Keenetic's BusyBox stat has no -c, so owner and mode come from ls.
        [ "$(ls -ldn "$active_root" 2>/dev/null | awk '{sub(/[.+]$/, "", $1); print $3, $1}')" = "$active_owner_uid drwx------" ] || return 1
        for active_slot in "$active_root"/*; do
            [ -e "$active_slot" ] || continue
            [ -d "$active_slot" ] && [ ! -L "$active_slot" ] || return 1
            active_pid=$(cat "$active_slot/pid" 2>/dev/null) || return 1
            active_saved_start=$(cat "$active_slot/pid_start" 2>/dev/null) || return 1
            case "$active_pid:$active_saved_start" in *[!0-9:]*|:*|*:) return 1 ;; esac
            active_status=0;vu_actor_status "$active_pid" "$active_saved_start" || active_status=$?
            case $active_status in
                0) VU_ACTIVITY_WHY="active:$(tr -cd 'A-Za-z0-9._-' < "$active_slot/component" 2>/dev/null | cut -c1-40)";return 1 ;;
                1) ;; # Gone/reused/zombie: no execution authority; never an IO ACK.
                *) VU_ACTIVITY_WHY="active-unknown:$(tr -cd 'A-Za-z0-9._-' < "$active_slot/component" 2>/dev/null | cut -c1-40)";return 1 ;;
            esac
            active_reap="${active_slot}.stale.$$"
            [ ! -e "$active_reap" ] || return 1
            mv "$active_slot" "$active_reap" 2>/dev/null || return 1
            rm -f "$active_reap/pid" "$active_reap/pid_start" "$active_reap/component" 2>/dev/null || return 1
            rmdir "$active_reap" 2>/dev/null || return 1
        done
    elif [ -e "$active_root" ]; then
        return 1
    fi
    [ ! -e "$VU_RUN_DIR/runtime-active" ] || { VU_ACTIVITY_WHY=runtime-active; return 1; }
    for conflict in \
        "$VU_ROOT_PREFIX/tmp/vward-route-reconciler-maint.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-route-engine.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-policy-sync.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-policy-reconcile.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-tunnel-health-watch.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-tunnel-guard-guard.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-wan-guard.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-wan-guard.lock.d" \
        "$VU_ROOT_PREFIX/tmp/vward-route.lock" \
        "$VU_ROOT_PREFIX/tmp/vward-route-discovery.lock" \
        "$VU_ROOT_PREFIX/opt/var/lib/vward/policy-sync/lock" \
        "$VU_ROOT_PREFIX/opt/var/lib/vward/route-engine/classifier.lock" \
        "$VU_ROOT_PREFIX/opt/var/lib/vward/ads-privacy-guard/scan.lock" \
        "$VU_ROOT_PREFIX/opt/var/lib/vward/ads-privacy-guard/sources-update.lock" \
        "$VU_ROOT_PREFIX/opt/var/lib/vward/ads-privacy-guard/publish.lock" \
        "$VU_ROOT_PREFIX/opt/var/lib/vward/ads-privacy-guard/jobs/worker.lock"; do
        [ ! -e "$conflict" ] || { VU_ACTIVITY_WHY="lock:${conflict##*/}"; return 1; }
    done
    return 0
}

# cron is shared with Entware: its own S10cron may run it and VWARD's S90crond may be absent
# (not installed yet, or removed with an older VWARD).
vu_crond_stop() {
    if [ -x /opt/etc/init.d/S90crond ]; then
        /opt/etc/init.d/S90crond stop >/dev/null 2>&1
    else
        killall crond 2>/dev/null
    fi
    n=0
    while pidof crond >/dev/null 2>&1 && [ "$n" -lt 5 ]; do sleep 1; n=$((n + 1)); done
    ! pidof crond >/dev/null 2>&1
}

vu_crond_start() {
    pidof crond >/dev/null 2>&1 && return 0
    for s in /opt/etc/init.d/S90crond /opt/etc/init.d/S*cron*; do
        [ -x "$s" ] || continue
        "$s" start >/dev/null 2>&1
        break
    done
    pidof crond >/dev/null 2>&1 && return 0
    mkdir -p /opt/var/spool/cron/crontabs /opt/var/log
    /opt/sbin/crond -b -l 8 -L /opt/var/log/crond.log -c /opt/var/spool/cron/crontabs >/dev/null 2>&1
    pidof crond >/dev/null 2>&1
}

# An older supervisor executes a VPN request without an admission record.
# Its worker may still be running after S92 has stopped that supervisor.
# Once the producers are stopped, only observe these jobs and let them finish.
vu_legacy_vpn_quiet() {
    for vu_vq_proc in "${1:-/proc}"/[0-9]*; do
        { IFS= read -r vu_vq_comm < "$vu_vq_proc/comm"; } 2>/dev/null || continue
        case "$vu_vq_comm" in vward-awg*|vward-vless*|sh|ash|dash|bash|busybox) ;; *) continue ;; esac
        [ -r "$vu_vq_proc/cmdline" ] || continue
        if { tr '\000' '\n' < "$vu_vq_proc/cmdline"; } 2>/dev/null | awk '
            function engine(arg) { return arg == "/opt/bin/vward-awg-engine.sh" || arg == "/opt/bin/vward-vless-engine.sh" }
            function changes(arg) { return arg == "restart" || arg == "kick" || arg == "failover" || arg == "supervise" }
            NR == 1 { direct = engine($0); next }
            NR == 2 { if (direct) { active = changes($0); exit } script = engine($0); next }
            NR == 3 { active = script && changes($0); exit }
            END { exit active ? 0 : 1 }
        '; then
            VU_ACTIVITY_WHY=legacy-vpn-worker
            return 1
        fi
    done
    return 0
}

vu_runtime_quiesce() {
    [ "$VU_RUNTIME_QUIESCED" = 0 ] || return 0

    if [ -n "$VU_ROOT_PREFIX" ]; then
        VU_RUNTIME_QUIESCED=1
        return 0
    fi

    supervisor_pid=$(sed -n '1p' /opt/var/run/vward/cron-supervisor.pid 2>/dev/null || :)
    live_pid=$(sed -n '1p' /opt/var/run/vward/route-engine.pid 2>/dev/null || :)

    [ -z "$supervisor_pid" ] || ! kill -0 "$supervisor_pid" 2>/dev/null || VU_RESTART_SUPERVISOR=1
    pidof crond >/dev/null 2>&1 && VU_RESTART_CROND=1
    [ -z "$live_pid" ] || ! kill -0 "$live_pid" 2>/dev/null || VU_RESTART_LIVE=1
    VU_RUNTIME_QUIESCED=1

    # The real-time watcher would take the programs stopped here for fallen ones and ask the
    # components agent to bring them back (it did, every 15 minutes, on a router: «Could not
    # quiesce»). It rests during the update; the components agent starts it again on resume.
    [ ! -x "${VU_SENTINEL_CTL:-/opt/bin/vward-sentinel.sh}" ] || "${VU_SENTINEL_CTL:-/opt/bin/vward-sentinel.sh}" stop >/dev/null 2>&1 || :
    VU_QUIESCE_WHY=
    if [ "$VU_RESTART_SUPERVISOR" = 1 ]; then
        /opt/etc/init.d/S92vward-runtime stop >/dev/null 2>&1 || { VU_QUIESCE_WHY=supervisor-stop; return 1; }
    fi
    if [ "$VU_RESTART_CROND" = 1 ]; then
        vu_crond_stop || { VU_QUIESCE_WHY=crond-stop; return 1; }
    fi
    if [ "$VU_RESTART_LIVE" = 1 ]; then
        /opt/etc/init.d/S91vward-route-engine stop >/dev/null 2>&1 || { VU_QUIESCE_WHY=route-engine-stop; return 1; }
    fi

    waited=0
    while ! { vu_activity_clear && vu_legacy_vpn_quiet; } && [ "$waited" -lt "$request_timeout_seconds" ]; do
        sleep 1
        waited=$((waited + 1))
    done
    { vu_activity_clear && vu_legacy_vpn_quiet; } || { VU_QUIESCE_WHY="busy ${VU_ACTIVITY_WHY:-unknown} after ${waited}s"; return 1; }
    pidof crond >/dev/null 2>&1 && { VU_QUIESCE_WHY=crond-running; return 1; }

    VU_RUNTIME_QUIESCED=1
    vu_log INFO "Runtime quiesced for update"
    return 0
}

vu_runtime_resume() {
    [ "$VU_RUNTIME_QUIESCED" = 1 ] || return 0

    if [ -z "$VU_ROOT_PREFIX" ]; then
        resume_rc=0
        if [ "$VU_RESTART_CROND" = 1 ]; then
            vu_crond_start || resume_rc=1
        fi
        if [ "$VU_RESTART_LIVE" = 1 ]; then
            /opt/etc/init.d/S91vward-route-engine start >/dev/null 2>&1 || resume_rc=1
        fi
        if [ "$VU_RESTART_SUPERVISOR" = 1 ]; then
            /opt/etc/init.d/S92vward-runtime start >/dev/null 2>&1 || resume_rc=1
        fi
        [ "$resume_rc" -eq 0 ] || return 1
        vu_log INFO "Runtime resumed after update"
    fi

    VU_RUNTIME_QUIESCED=0
    return 0
}

vu_hard_safety_check() {
    package_dir=$1
    [ "$barrier_integration_ready" = 1 ] || return 1
    vu_activity_clear || return 1
    mkdir -p "$VU_STAGING_DIR" "$VU_BACKUP_DIR" || return 1
    [ -w "$VU_STAGING_DIR" ] && [ -w "$VU_BACKUP_DIR" ] || return 1

    jq -r '.files[].target' "$package_dir/package-manifest.json" | while IFS= read -r target; do
        source=$VU_ROOT_PREFIX$target
        [ ! -f "$source" ] || wc -c < "$source"
    done > "$package_dir/backup-sizes" || return 1
    backup_bytes=$(awk '{sum += $1} END {print sum+0}' "$package_dir/backup-sizes")
    backup_required=$(((backup_bytes + 1023) / 1024 + minimum_free_kb))
    backup_free=$(vu_free_kb backup "$VU_BACKUP_DIR")
    [ -n "$backup_free" ] && [ "$backup_free" -ge "$backup_required" ] || return 1

    plan=$package_dir/target-space.tsv
    : > "$plan" || return 1
    jq -r '.files[] | [.target,.source] | @tsv' "$package_dir/package-manifest.json" |
    while IFS="$(printf '\t')" read -r target source; do
        destination=$VU_ROOT_PREFIX$target
        parent=$(dirname "$destination")
        probe=$parent
        while [ ! -d "$probe" ] && [ "$probe" != / ]; do probe=$(dirname "$probe"); done
        fskey=$(df -Pk "$probe" 2>/dev/null | awk 'NR==2 {print $1}')
        [ -n "$fskey" ] || exit 1
        payload_bytes=$(wc -c < "$package_dir/$source")
        printf '%s\t%s\t%s\n' "$fskey" "$probe" "$payload_bytes"
    done > "$plan" || return 1

    awk -F '\t' '{sum[$1]+=$3; if(!path[$1]) path[$1]=$2} END {for(k in sum) printf "%s\t%s\t%.0f\n",k,path[k],sum[k]}' "$plan" |
    while IFS="$(printf '\t')" read -r fskey probe total_bytes; do
        target_free=$(vu_free_kb target "$probe")
        target_required=$(((total_bytes + 1023) / 1024 + minimum_free_kb))
        [ -n "$target_free" ] && [ "$target_free" -ge "$target_required" ] || return 1
    done
}

vu_routing_request_thaw() {
    [ "$VU_ROUTING_EDIT_OWNED" = 1 ] || return 0
    vward_lock_release "$VU_ROUTING_EDIT" || return 1
    VU_ROUTING_EDIT_OWNED=0
}

# Recheck after quiescence too: a final leased bootstrap publisher may have
# survived its coordinator and made incomplete state visible after the first
# EDIT check. A request marker freezes new admission, not an already issued IO.
vu_routing_quiet_check() {
    # A staged exclusive service may have a durable native route but no
    # published selection. Do not replace its controller while unresolved.
    for vu_sb_pending in "$VU_ROOT_PREFIX/opt/var/lib/vward/core-journal"/service-bootstrap-*/pending; do
        [ -e "$vu_sb_pending" ] || [ -L "$vu_sb_pending" ] || continue
        vu_sb_dir=${vu_sb_pending%/pending}
        if [ -f "$vu_sb_dir/done" ] && [ ! -L "$vu_sb_dir/done" ] &&
            jq -e '.state == "done" and .saved == true' "$vu_sb_dir/done" >/dev/null 2>&1; then continue; fi
        VU_QUIESCE_WHY=service-bootstrap-pending
        return 1
    done
    vu_rq_root=$VU_ROOT_PREFIX/opt/var/lib/vward/routing
    [ -e "$vu_rq_root" ] || [ -L "$vu_rq_root" ] || return 0
    VU_QUIESCE_WHY=routing-admission
    vu_rq_lib=$VU_ROOT_PREFIX/opt/lib/vward
    [ -f "$vu_rq_lib/vward-routing-loader.sh" ] && [ ! -L "$vu_rq_lib/vward-routing-loader.sh" ] &&
        [ -O "$vu_rq_lib/vward-routing-loader.sh" ] && [ -r "$vu_rq_lib/vward-routing-loader.sh" ] || return 1
    # shellcheck source=/dev/null
    . "$vu_rq_lib/vward-routing-loader.sh" || return 1
    vward_routing_modules_load "$vu_rq_lib" &&
        vrj_dir "$vu_rq_root" && vrj_dir "$vu_rq_root/decision" && vrj_dir "$vu_rq_root/journal" &&
        vrj2_file "$vu_rq_root/decision/version.tsv" &&
        [ "$(cat "$vu_rq_root/decision/version.tsv")" = "$(printf 'routing-state\t2')" ] &&
        vward_routing_state_gate 2 "$vu_rq_root/decision" &&
        vward_routing_update_eligibility2 "$vu_rq_root/journal" || return 1
    VU_QUIESCE_WHY=
}

# Freeze admission, inspect durable state, then publish the ordinary updater
# request under EDIT. Release EDIT before waiting for runtime quiescence. A
# coordinator waiting for EDIT must recheck this request before its first write.
vu_routing_request_freeze() {
    vu_rr_root=$VU_ROOT_PREFIX/opt/var/lib/vward/routing
    vu_rr_lib=$VU_ROOT_PREFIX/opt/lib/vward
    if [ ! -e "$vu_rr_root" ] && [ ! -L "$vu_rr_root" ] &&
       [ ! -e "$vu_rr_lib/vward-routing-loader.sh" ] && [ ! -L "$vu_rr_lib/vward-routing-loader.sh" ]; then
        return 0
    fi
    VU_QUIESCE_WHY=routing-admission
    [ -f "$vu_rr_lib/vward-routing-loader.sh" ] && [ ! -L "$vu_rr_lib/vward-routing-loader.sh" ] &&
        [ -O "$vu_rr_lib/vward-routing-loader.sh" ] && [ -r "$vu_rr_lib/vward-routing-loader.sh" ] || return 1
    # shellcheck source=/dev/null
    . "$vu_rr_lib/vward-routing-loader.sh" || return 1
    vward_routing_modules_load "$vu_rr_lib" || return 1
    vward_lock_take "$VU_ROUTING_EDIT" || return 1
    VU_ROUTING_EDIT_OWNED=1
    if ! vu_routing_quiet_check; then
        vu_routing_request_thaw || return 1
        return 1
    fi
    VU_QUIESCE_WHY=
}

vu_barrier_request() {
    vu_barrier_recover_stale || return 1
    vu_routing_request_freeze || return 1
    vu_barrier_request_publish
    vu_rr_request_rc=$?
    vu_routing_request_thaw || return 1
    return "$vu_rr_request_rc"
}

vu_barrier_request_publish() {
    mkdir -p "$(dirname "$VU_REQUEST_MARKER")" || return 1
    [ ! -e "$VU_REQUEST_MARKER" ] && [ ! -L "$VU_REQUEST_MARKER" ] || return 1
    # Publish in the elected EDIT owner, never in an unleased child that can
    # outlive it and write after another coordinator has reclaimed EDIT.
    vu_rr_umask=$(umask) || return 1
    vu_rr_noclobber=0
    case $- in *C*) vu_rr_noclobber=1 ;; esac
    umask 077
    set -C
    vu_rr_publish_rc=0
    printf '%s\n' "$VU_LOCK_TOKEN" > "$VU_REQUEST_MARKER" 2>/dev/null || vu_rr_publish_rc=$?
    [ "$vu_rr_publish_rc" != 0 ] || VU_REQUEST_OWNED=1
    [ "$vu_rr_noclobber" = 1 ] || set +C
    umask "$vu_rr_umask" || return 1
    return "$vu_rr_publish_rc"
}

# An old installed pilot would remove its active per-domain DNS rows on
# auto-suspend. Do not execute it during a release migration. Only a verified
# candidate that declares preservation may be installed over legacy ownership.
vu_dns_preserve_candidate() {
    vu_dp_dir=${VU_DNS_PRESERVE_DIR:-}
    vu_dp_manifest=${VU_DNS_PRESERVE_MANIFEST:-}
    [ -n "$vu_dp_dir" ] && [ -f "$vu_dp_manifest" ] && [ -f "$vu_dp_dir/package-manifest.json" ] || return 1
    vu_dp_target=/opt/bin/vward-dns-media.sh
    vu_dp_schema=$(vu_manifest_schema "$vu_dp_manifest") || return 1
    vu_dp_rows=$(jq -er --arg t "$vu_dp_target" '[.files[]|select(.target==$t)] | if length==1 then .[0] | [.source,.sha256] | @tsv elif length==0 then "unchanged" else error("duplicate") end' "$vu_dp_dir/package-manifest.json") || return 1
    if [ "$vu_dp_schema" = 2 ]; then
        vu_dp_signed=$(jq -er --arg t "$vu_dp_target" '[.signed.files[]|select(.target==$t)] | if length==1 then .[0].sha256 else error("missing or duplicate") end' "$vu_dp_manifest") || return 1
    else
        # Schema-1 package index came from the already digest/signature-checked
        # archive; unchanged installed files are not separately signed here.
        [ "$vu_dp_schema" = 1 ] && [ "$vu_dp_rows" != unchanged ] || return 1
        vu_dp_signed=
    fi
    if [ "$vu_dp_rows" = unchanged ]; then
        vu_dp_file=$VU_ROOT_PREFIX$vu_dp_target
        vu_dp_expected=$vu_dp_signed
    else
        vu_dp_source=$(printf '%s\n' "$vu_dp_rows" | cut -f1)
        vu_dp_expected=$(printf '%s\n' "$vu_dp_rows" | cut -f2)
        case "$vu_dp_source" in ''|..|/*|*../*|../*|*/..) return 1 ;; esac
        [ -z "$vu_dp_signed" ] || [ "$vu_dp_signed" = "$vu_dp_expected" ] || return 1
        vu_dp_file=$vu_dp_dir/$vu_dp_source
    fi
    [ "${#vu_dp_expected}" -eq 64 ] || return 1
    case "$vu_dp_expected" in *[!0-9a-f]*) return 1 ;; esac
    [ -f "$vu_dp_file" ] && [ ! -L "$vu_dp_file" ] || return 1
    vu_dp_hash=$(sha256sum "$vu_dp_file") || return 1
    [ "${vu_dp_hash%% *}" = "$vu_dp_expected" ] &&
        grep -qxF '# VWARD_LEGACY_DNS_PRESERVE_V1' "$vu_dp_file"
}

# Retaining native rows is not enough if a rollback would revive the old
# writing controller. A legacy installation requires a separately committed
# preserving baseline before a program transaction can safely start.
vu_dns_legacy_present() {
    vu_dl_root=${VWARD_DNS_PILOT_STATE:-$VU_ROOT_PREFIX/opt/var/lib/vward/dns-pilot}
    for vu_dl_record in "$vu_dl_root/pending" "$vu_dl_root/media-owned" "$vu_dl_root/media-enabled" "$vu_dl_root/auto/media-owned" "$vu_dl_root/auto/media-enabled"; do
        if [ -e "$vu_dl_record" ] || [ -L "$vu_dl_record" ]; then return 0; fi
    done
    return 1
}
vu_dns_preserving_helper() {
    [ -f "$1" ] && [ ! -L "$1" ] && [ -O "$1" ] &&
        grep -qxF '# VWARD_LEGACY_DNS_PRESERVE_V1' "$1"
}

# The only admitted old rollback baseline is the exact published 39.31 helper.
# Its signed candidate must be verified by the new adopted engine BEFORE this
# bridge is run. V1 uses the same release's signed v2 receipt for target digest.
VU_DNS_3931_HELPER_SHA=6a0454ff7546e9da0ae1bf46d755110ff2efc3a50c4fc7af856f81f5e6b6028f
vu_dns_baseline_eligible() {
    [ "$(vu_installed_version)" = 0.2.0-rc.2.fix.39.31 ] || return 1
    vu_db_old=$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh
    [ -f "$vu_db_old" ] && [ ! -L "$vu_db_old" ] && [ -O "$vu_db_old" ] &&
        [ "$(vu_file_mode "$vu_db_old")" = 755 ] &&
        [ "$(sha256sum "$vu_db_old" | awk '{print $1}')" = "$VU_DNS_3931_HELPER_SHA" ] || return 1
    vu_db_arch=$(vu_dns_arch) || return 1
    case "$vu_db_arch" in
      amd64) vu_db_oldbin_sha=d969faa89062bb00048b77b512e4355fb2a5dbef6c1f7547fe20ae83a367666b ;;
      arm64) vu_db_oldbin_sha=b6b20717909952a6de63d395f687f3be5b9e8f970971b04bdafd14832c51c93f ;;
      mips) vu_db_oldbin_sha=41fe202efd31508677bdb41e6072c5bc01255e54f177925e695624305b42705e ;;
      mipsle) vu_db_oldbin_sha=eba9339a829785bba1915a6841c510b61bf63d2d2ec37e11085808783e5ff63f ;;
      *) return 1 ;;
    esac
    vu_db_oldbin=$VU_ROOT_PREFIX/opt/share/vward/dns-media/vward-dns-linux-$vu_db_arch
    [ -x "$vu_db_oldbin" ] && [ -f "$vu_db_oldbin" ] && [ ! -L "$vu_db_oldbin" ] && [ -O "$vu_db_oldbin" ] &&
      [ "$(sha256sum "$vu_db_oldbin" | awk '{print $1}')" = "$vu_db_oldbin_sha" ] || return 1
    vu_manifest_requires_dns_migration "$VU_DNS_PRESERVE_MANIFEST" &&
        vu_dns_migration_engine_admit "$VU_DNS_PRESERVE_MANIFEST" || return 1
    # The candidate was independently verified by the adopted engine. For v1,
    # require the same target SHA in the signed v2 whole-release receipt.
    if [ "$(vu_manifest_schema "$VU_DNS_PRESERVE_MANIFEST")" = 2 ]; then
        vu_db_manifest=$VU_DNS_PRESERVE_MANIFEST
    else
        vu_db_manifest=$SELF_DIR/engine-release-manifest.json
    fi
    [ "$(jq -er '[.signed.files[]|select(.target=="/opt/bin/vward-dns-media.sh")]|if length==1 and .[0].mode=="0755" then .[0].sha256 else error("target") end' "$vu_db_manifest")" = "$vu_dp_expected" ] || return 1
    grep -qxF '# VWARD_LEGACY_DNS_PRESERVE_V1' "$vu_dp_file"
}
vu_dns_baseline_scope() {
    # Never export domains/client data. Bind the exact immutable ownership
    # record bytes in both scopes, including absence, and recheck under lock.
    vu_bs_root=${VWARD_DNS_PILOT_STATE:-$VU_ROOT_PREFIX/opt/var/lib/vward/dns-pilot}
    for vu_bs_file in "$vu_bs_root/media-owned" "$vu_bs_root/media-enabled" "$vu_bs_root/auto/media-owned" "$vu_bs_root/auto/media-enabled"; do
        if [ -e "$vu_bs_file" ] || [ -L "$vu_bs_file" ]; then
            [ -f "$vu_bs_file" ] && [ ! -L "$vu_bs_file" ] && [ -O "$vu_bs_file" ] || return 1
            vu_bs_sha=$(sha256sum "$vu_bs_file") || return 1
            printf '%s\n' "${vu_bs_sha%% *}"
        else printf '%s\n' absent
        fi
    done
}

# One small monotonic compatibility transaction, separate from program backup.
# The receipt and old before-image are durable BEFORE atomic helper rename.
# No old native writer is ever restored by a subsequent program rollback.
vu_dns_baseline_migrate() (
    vu_dns_legacy_present || exit 0
    vu_dns_preserving_helper "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh" && exit 0
    vu_dns_preserve_candidate && vu_dns_baseline_eligible || exit 1
    vu_bm_dir=$VU_STATE_DIR/legacy-dns-baseline
    vu_bm_scope=$(vu_dns_baseline_scope) || exit 1
    vu_bm_sig=$(vu_signed_hash "$vu_db_manifest") || exit 1
    vu_bm_expected=$vu_dp_expected
    vu_bm_payload=$vu_dp_file
    vu_bm_temp=$(umask 077; mktemp "$vu_db_old.compat.XXXXXX") || exit 1
    trap 'rm -f "$vu_bm_temp"' EXIT
    (cp "$vu_bm_payload" "$vu_bm_temp" && chmod 0755 "$vu_bm_temp" &&
      [ "$(sha256sum "$vu_bm_temp" | awk '{print $1}')" = "$vu_bm_expected" ]) || exit 1
    if [ ! -e "$vu_bm_dir" ] && [ ! -L "$vu_bm_dir" ]; then
        vu_bm_stage=$(umask 077; mktemp -d "$VU_STATE_DIR/legacy-dns-baseline.XXXXXX") || exit 1
        (umask 077
         cp "$vu_db_old" "$vu_bm_stage/before.sh" &&
         cp "$vu_db_manifest" "$vu_bm_stage/signed-manifest.json" &&
         printf '%s\n' "$vu_bm_scope" > "$vu_bm_stage/scope.sha256" &&
         printf 'old_version=0.2.0-rc.2.fix.39.31\nold_sha=%s\nnew_sha=%s\nsigned_hash=%s\n' "$VU_DNS_3931_HELPER_SHA" "$vu_bm_expected" "$vu_bm_sig" > "$vu_bm_stage/receipt") || exit 1
        sync && mv -T "$vu_bm_stage" "$vu_bm_dir" && sync || exit 1
    fi
    [ -d "$vu_bm_dir" ] && [ ! -L "$vu_bm_dir" ] && [ -O "$vu_bm_dir" ] || exit 1
    for vu_bm_file in before.sh signed-manifest.json scope.sha256 receipt; do
        [ -f "$vu_bm_dir/$vu_bm_file" ] && [ ! -L "$vu_bm_dir/$vu_bm_file" ] && [ -O "$vu_bm_dir/$vu_bm_file" ] || exit 1
    done
    [ "$(sha256sum "$vu_bm_dir/before.sh" | awk '{print $1}')" = "$VU_DNS_3931_HELPER_SHA" ] &&
      [ "$(vu_state_get new_sha "$vu_bm_dir/receipt")" = "$vu_bm_expected" ] &&
      [ "$(vu_state_get signed_hash "$vu_bm_dir/receipt")" = "$vu_bm_sig" ] &&
      cmp -s "$vu_db_manifest" "$vu_bm_dir/signed-manifest.json" &&
      [ "$(cat "$vu_bm_dir/scope.sha256")" = "$vu_bm_scope" ] &&
      [ "$(vu_dns_baseline_scope)" = "$vu_bm_scope" ] &&
      [ "$(sha256sum "$vu_db_old" | awk '{print $1}')" = "$VU_DNS_3931_HELPER_SHA" ] &&
      [ "$(sha256sum "$vu_db_oldbin" | awk '{print $1}')" = "$vu_db_oldbin_sha" ] || exit 1
    sync
    if [ -n "$VU_ROOT_PREFIX" ] && [ "${VWARD_TEST_DNS_BASELINE_FAIL:-}" = before ]; then exit 1; fi
    mv -f "$vu_bm_temp" "$vu_db_old" && sync || exit 1
    [ "$(sha256sum "$vu_db_old" | awk '{print $1}')" = "$vu_bm_expected" ] || exit 1
    if [ -n "$VU_ROOT_PREFIX" ] && [ "${VWARD_TEST_DNS_BASELINE_FAIL:-}" = after ]; then exit 1; fi
    vu_log INFO "Legacy DNS compatibility baseline prepared independently of program release"
)
vu_dns_baseline_status() {
    vu_ds_dir=$VU_STATE_DIR/legacy-dns-baseline
    [ -e "$vu_ds_dir" ] || [ -L "$vu_ds_dir" ] || return 0
    vu_ds_sha=$(vu_state_get new_sha "$vu_ds_dir/receipt" 2>/dev/null) || vu_ds_sha=
    vu_ds_current=$(sha256sum "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh" 2>/dev/null | awk '{print $1}')
    if [ "$vu_ds_sha" = "$vu_ds_current" ] && [ -n "$vu_ds_sha" ] &&
       vu_dns_preserving_helper "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh"; then
        printf '%s\n' 'legacy_dns_compatibility=preserving_baseline'
    elif [ "$vu_ds_current" = "$VU_DNS_3931_HELPER_SHA" ]; then
        printf '%s\n' 'legacy_dns_compatibility=prepared_not_applied'
    else printf '%s\n' 'legacy_dns_compatibility=historical_or_unverified'
    fi
    printf 'legacy_dns_program_version=%s\n' "$(vu_installed_version 2>/dev/null || printf unknown)"
}

# No interruption or native-profile mutation is permitted while a stock
# foreground listener owns the endpoint. Metadata and cosmetic-only updates
# can proceed; mixed/unknown packages and recovery must wait.
vu_front_update_compatible() {
    vu_fu_dir=$VU_ROOT_PREFIX/tmp/vward-dns-front
    [ -e "$vu_fu_dir" ] || [ -L "$vu_fu_dir" ] || return 0
    vu_fu_controller=$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh
    if [ -x "$vu_fu_controller" ] && "$vu_fu_controller" front-update-check >/dev/null 2>&1; then
        return 0
    fi
    [ "$#" = 1 ] && [ -r "$1/package-manifest.json" ] || return 1
    # Compare exact signed package files with installed bytes/modes, just as
    # install_package does. Permit only immutable visual assets/version.
    vu_fu_rows=$(jq -er '.files[] | [.target,.mode,.sha256] | @tsv' "$1/package-manifest.json") || return 1
    printf '%s\n' "$vu_fu_rows" | (
        while IFS="$(printf '\t')" read -r vu_fu_target vu_fu_mode vu_fu_sha; do
            vu_fu_file=$VU_ROOT_PREFIX$vu_fu_target
            if [ -f "$vu_fu_file" ] && [ ! -L "$vu_fu_file" ] &&
                [ "$(sha256sum "$vu_fu_file" | awk '{print $1}')" = "$vu_fu_sha" ] &&
                [ "$(vu_file_mode "$vu_fu_file")" = "${vu_fu_mode#0}" ]; then
                continue
            fi
            case "$vu_fu_target" in
                /opt/share/vward/VERSION|/opt/share/vward/console/www/index.html|/opt/share/vward/console/www/assets/vward-console.css|/opt/share/vward/console/www/assets/vward-console.js) ;;
                *) exit 1 ;;
            esac
        done
    )
}


vu_dns_auto_quiesce() {
    VU_DNS_QUIESCE_WHY=
    vu_da_root=${VWARD_DNS_PILOT_STATE:-$VU_ROOT_PREFIX/opt/var/lib/vward/dns-pilot}
    if [ -e "$vu_da_root/pending" ] || [ -L "$vu_da_root/pending" ]; then
        VU_DNS_QUIESCE_WHY=prior_trial_requires_restore; return 1
    fi
    vu_da_present=0
    for vu_da_state in "$vu_da_root" "$vu_da_root/auto"; do
        vu_da_owned=$vu_da_state/media-owned
        vu_da_enabled=$vu_da_state/media-enabled
        if [ ! -e "$vu_da_owned" ] && [ ! -L "$vu_da_owned" ] && [ ! -e "$vu_da_enabled" ] && [ ! -L "$vu_da_enabled" ]; then continue; fi
        vu_da_present=1
        [ ! -L "$vu_da_root" ] && [ ! -L "$vu_da_state" ] &&
            [ -f "$vu_da_owned" ] && [ ! -L "$vu_da_owned" ] && [ -O "$vu_da_owned" ] &&
            [ -f "$vu_da_enabled" ] && [ ! -L "$vu_da_enabled" ] && [ -O "$vu_da_enabled" ] &&
            [ "$(wc -c < "$vu_da_owned")" -gt 0 ] && [ "$(wc -c < "$vu_da_owned")" -lt 20000 ] &&
            cmp -s "$vu_da_owned" "$vu_da_enabled" || { VU_DNS_QUIESCE_WHY=legacy_ownership_unverified; return 1; }
    done
    [ "$vu_da_present" = 1 ] || return 0
    if [ "$VU_DNS_RECOVERY" = 1 ]; then
        # Recovery is only reachable from an explicit updater command. The
        # rollback code independently checks the exact hash-verified backup
        # before running replacement, including the preserving helper.
        vu_dns_preserving_helper "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh" ||
            { VU_DNS_QUIESCE_WHY=legacy_rollback_controller_unverified; return 1; }
        vu_log INFO "Legacy DNS retained during guarded program recovery"
        return 0
    fi
    vu_dns_preserve_candidate || { VU_DNS_QUIESCE_WHY=legacy_dns_migration_required; return 1; }
    vu_dns_preserving_helper "$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh" || vu_dns_baseline_eligible || { VU_DNS_QUIESCE_WHY=legacy_rollback_controller_unverified; return 1; }
    # The update barrier already excludes runtime writers. Retain all records,
    # native bindings and listener PID; no old controller call is necessary.
    vu_log INFO "Legacy DNS ownership retained for preserving candidate"
    return 0
}

vu_barrier_enter() {
    [ "$VU_REQUEST_OWNED" = 1 ] || vu_barrier_request || return 1
    waited=0
    while ! vu_activity_clear && [ "$waited" -lt "$request_timeout_seconds" ]; do
        sleep 1
        waited=$((waited + 1))
    done
    vu_activity_clear || return 1
    vu_routing_quiet_check || return 1
    mkdir "$VU_BARRIER_LOCK" 2>/dev/null || return 1
    printf '%s\n' "$VU_LOCK_TOKEN" > "$VU_BARRIER_LOCK/owner" || return 1
    VU_BARRIER_OWNED=1
    [ -z "$VU_ROOT_PREFIX" ] || [ "${VWARD_TEST_CONFLICT_AFTER_BARRIER:-0}" != 1 ] || : > "$VU_ROOT_PREFIX/tmp/vward-wan-guard.lock"
    # Test fixture: the channel changed in the Panel while the update was downloading.
    [ -z "$VU_ROOT_PREFIX" ] || [ -z "${VWARD_TEST_FEED_BEFORE_BARRIER:-}" ] ||
        sed -i "s#^manifest_url=.*#manifest_url=$VWARD_TEST_FEED_BEFORE_BARRIER#" "$VU_CONFIG"
    vu_activity_clear || return 1
    vu_routing_quiet_check || return 1
    if ! vu_dns_auto_quiesce; then
        vu_log ERROR "Could not preserve legacy DNS before changing package files: $VU_DNS_QUIESCE_WHY"
        case "$VU_DNS_QUIESCE_WHY" in
            dns_auto_sync_busy|route_change_busy) vu_da_message='В этот момент менялись правила DNS или маршруты' ;;
            legacy_dns_migration_required) vu_da_message='Новые файлы не подтверждают сохранение действующего DNS' ;;
            legacy_rollback_controller_unverified) vu_da_message='Требуется безопасная миграция прежнего контроллера DNS перед обновлением (откат вернул бы запись DNS)' ;;
            legacy_ownership_unverified) vu_da_message='Не подтверждены записи существующего DNS' ;;
            dns_restore_unverified) vu_da_message='Не удалось подтвердить восстановление исходных правил DNS' ;;
            resolver_stop_unverified) vu_da_message='Не удалось подтвердить остановку авто-DNS' ;;
            prior_trial_requires_restore) vu_da_message='Сначала требуется восстановить DNS после диагностической пробы' ;;
            *) vu_da_message="Не удалось приостановить авто-DNS ($VU_DNS_QUIESCE_WHY)" ;;
        esac
        vu_note warn 'Обновлятор остановлен при подготовке DNS' "$vu_da_message"
        return 1
    fi
    return 0
}

vu_barrier_leave() {
    vu_routing_request_thaw || return 1
    if [ "$VU_BARRIER_OWNED" = 1 ] && [ -d "$VU_BARRIER_LOCK" ]; then
        current=$(sed -n '1p' "$VU_BARRIER_LOCK/owner" 2>/dev/null || :)
        [ "$current" = "$VU_LOCK_TOKEN" ] || return 1
        rm -f "$VU_BARRIER_LOCK/owner" || return 1
        rmdir "$VU_BARRIER_LOCK" 2>/dev/null || return 1
        VU_BARRIER_OWNED=0
    fi
    if [ "$VU_REQUEST_OWNED" = 1 ] && [ -f "$VU_REQUEST_MARKER" ]; then
        current=$(sed -n '1p' "$VU_REQUEST_MARKER" 2>/dev/null || :)
        [ "$current" = "$VU_LOCK_TOKEN" ] || return 1
        rm -f "$VU_REQUEST_MARKER" || return 1
        VU_REQUEST_OWNED=0
    fi
}
