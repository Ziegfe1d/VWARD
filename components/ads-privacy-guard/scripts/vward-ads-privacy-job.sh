#!/bin/sh
# Durable single-worker queue for long VWARD Ads & Privacy Guard actions.
PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# The script's own folder, by the shell (no process: some of these run every minute).
case "$0" in */*) SELF_DIR=${0%/*} ;; *) SELF_DIR=. ;; esac
LIB="${VWARD_ADS_LIB:-/opt/share/vward/ads-privacy-guard/vward-ads-privacy-common.sh}"
[ -r "$LIB" ] || LIB="$SELF_DIR/../lib/vward-ads-privacy-common.sh"
[ -r "$LIB" ] || { echo "FAIL: common library not found" >&2; exit 1; }
. "$LIB"
ads_source_registry_merge
ads_admission_enter ads-job
trap ads_admission_leave EXIT
vward_component_gate ads-privacy-guard
trap 'exit 1' HUP INT TERM
ads_mkdirs || ads_die "cannot create component directories"
[ -r "$ADS_CONFIG" ] && ads_load_config

JOBS="$ADS_STATE/jobs"
QUEUED="$JOBS/queued"
RUNNING="$JOBS/running"
LEGACY_QUEUE="$JOBS/queue"
CURRENT="$JOBS/current.status"
LAST="$JOBS/last.status"
LOCK="$JOBS/worker.lock"
ORDER="$JOBS/enqueue-order"
mkdir -p "$QUEUED" "$RUNNING" || ads_die "cannot create jobs directories"
chmod 0700 "$JOBS" "$QUEUED" "$RUNNING" 2>/dev/null || true

job_valid_domain() { jvd="$(ads_normalize_domain "${1:-}")"; ads_valid_domain "$jvd" || return 1; printf '%s\n' "$jvd"; }

status_write()
{
    js_file="$1"; shift
    js_tmp="$ADS_STATE/work/job-status.$$"
    { echo "ts=$(ads_now)"; printf '%s\n' "$@"; } > "$js_tmp" || return 1
    ads_atomic_copy "$js_tmp" "$js_file" 0600
    js_rc=$?; rm -f "$js_tmp"; return "$js_rc"
}

spool_line()
{
    js_line="$1"
    IFS='|' read -r js_id js_type js_arg js_created <<EOJ
$js_line
EOJ
    [ -n "$js_id" ] && [ -n "$js_type" ] && [ -n "$js_created" ] || return 1
    js_dest="$QUEUED/$js_id.job"; js_n=0
    while [ -e "$js_dest" ] || [ -e "$RUNNING/$(basename "$js_dest")" ]; do js_n=$((js_n + 1)); js_dest="$QUEUED/$js_id-$js_n.job"; done
    js_tmp="$ADS_STATE/work/job-spool.$$.$js_n"
    printf '%s\n' "$js_line" > "$js_tmp" || return 1
    chmod 0600 "$js_tmp" 2>/dev/null || true
    if [ "${2:-}" = ordered ]; then
        vward_lock_gate_exec mv "$js_tmp" "$js_dest"
    else
        mv "$js_tmp" "$js_dest"
    fi
}

# FIFO is the order in which the enqueue transaction publishes its job.
# Neither RTC corrections nor PID allocation represent that order. Keep old
# timestamp jobs ahead of new 9-NNNNNNNNN rows; their ids stay cancelable.
spool_new()
(
    vward_lock_gate_enter "$ORDER" || return 75
    sn_tmp=
    trap '[ -z "$sn_tmp" ] || rm -f "$sn_tmp"; vward_lock_gate_leave "$ORDER" || :' EXIT
    trap 'exit 1' HUP INT TERM
    sn_seq=0
    if [ -e "$ORDER" ] || [ -L "$ORDER" ]; then
        [ -f "$ORDER" ] && [ ! -L "$ORDER" ] && [ -O "$ORDER" ] || return 75
        vward_lock_gate_decimal_var "$ORDER" || return 75
        case $vlg_dec in 0[0-9]*) return 75 ;; esac
        [ "${#vlg_dec}" -le 9 ] || return 75
        sn_seq=$vlg_dec
    fi
    sn_next=$((sn_seq + 1))
    [ "$sn_next" -le 999999999 ] || return 75
    sn_id=$(printf '9-%09d' "$sn_next")
    # If a restore put the watermark behind pending work, do not overwrite
    # or reorder it. The ordinals are decimal, including their leading zeroes.
    for sn_f in "$QUEUED"/9-*.job "$RUNNING"/9-*.job; do
        [ -e "$sn_f" ] || [ -L "$sn_f" ] || continue
        sn_old=${sn_f##*/9-}; sn_old=${sn_old%.job}
        case $sn_old in ''|*[!0-9]*) return 75 ;; esac
        [ "${#sn_old}" -eq 9 ] && [ "1$sn_old" -lt "1${sn_id#9-}" ] || return 75
    done
    [ ! -e "$JOBS/$sn_id.out" ] && [ ! -L "$JOBS/$sn_id.out" ] || return 75
    sn_tmp=$(mktemp "$JOBS/.enqueue-order.XXXXXX") || return 1
    printf '%s\n' "$sn_next" > "$sn_tmp" || return 1
    # A crash after reserving the ordinal leaves a harmless gap, not a reuse.
    vward_lock_gate_exec mv "$sn_tmp" "$ORDER" || return 1
    sn_tmp=
    spool_line "$sn_id|$1|$2|$(ads_epoch)" ordered || return 1
    printf '%s\n' "$sn_id"
)

# Explicit owner-staged offers only. The binary repeats private mode, digest,
# current generation and compiler checks before the first network read.
filter_source_job_gate()
{
    fsj_pin="${1:-}"
    case "$fsj_pin" in ''|*[!0-9a-f]*) return 1 ;; esac
    [ "${#fsj_pin}" -eq 64 ] || return 1
    fsj_dir="$ADS_ETC/filter-approvals"
    fsj_store="$ADS_STATE/filter-generations"
    [ -d "$fsj_dir" ] && [ ! -L "$fsj_dir" ] && [ -d "$fsj_store" ] && [ ! -L "$fsj_store" ] || return 1
    [ -f "$fsj_dir/PENDING" ] && [ ! -L "$fsj_dir/PENDING" ] && [ -f "$fsj_dir/approval-$fsj_pin.json" ] && [ ! -L "$fsj_dir/approval-$fsj_pin.json" ] || return 1
    [ "$(head -c 66 "$fsj_dir/PENDING" | wc -c)" -eq 65 ] || return 1
    [ "$(head -c 66 "$fsj_dir/PENDING")" = "$fsj_pin" ] || return 1
}
filter_source_job_binary()
{
    if [ -n "${VWARD_DNS_BIN:-}" ]; then printf '%s\n' "$VWARD_DNS_BIN"; return; fi
    case "$(uname -m)" in
        aarch64|arm64) fsj_arch=arm64 ;;
        x86_64|amd64) fsj_arch=amd64 ;;
        mips*)
            if [ "$(dd if=/bin/sh bs=1 skip=5 count=1 2>/dev/null)" = "$(printf '\002')" ]; then fsj_arch=mips; else fsj_arch=mipsle; fi ;;
        *) return 1 ;;
    esac
    printf '%s\n' "${VWARD_ROOT_PREFIX:-}/opt/share/vward/dns-media/vward-dns-linux-$fsj_arch"
}

enqueue()
{
    je_type="$1"; je_arg="${2:-}"
    case "$je_type" in
        scan|sources-update|publish|rules-rebuild) [ -z "$je_arg" ] || ads_die "unexpected job argument" ;;
        filter-sources-update) filter_source_job_gate "$je_arg" || ads_die "filter source offer not approved" ;;
        probe) je_arg="$(job_valid_domain "$je_arg")" || ads_die "invalid probe domain" ;;
        *) ads_die "unsupported job type: $je_type" ;;
    esac
    je_id="$(spool_new "$je_type" "$je_arg")" || ads_die "cannot safely persist queued job"
    ads_log "JOB_ENQUEUE|id=$je_id|type=$je_type|arg=$je_arg"
    echo "JOB=QUEUED"; echo "JOB_ID=$je_id"; echo "JOB_TYPE=$je_type"
    [ -n "$je_arg" ] && echo "JOB_ARG=$je_arg"
    return 0
}

recover_jobs()
{
    for jr_result in "$RUNNING"/*.result; do
        [ -f "$jr_result" ] || continue
        jr_job="${jr_result%.result}.job"
        [ -r "$jr_job" ] || { rm -f "$jr_result"; continue; }
        IFS='|' read -r jr_id jr_type jr_arg jr_created < "$jr_job"
        jr_rc="$(cat "$jr_result" 2>/dev/null)"; case "$jr_rc" in ''|*[!0-9]*) jr_rc=2 ;; esac
        [ "$jr_rc" -eq 0 ] && jr_state=DONE || jr_state=FAILED
        status_write "$LAST" "id=$jr_id" "type=$jr_type" "arg=$jr_arg" "state=$jr_state" "rc=$jr_rc" "output=$JOBS/$jr_id.out" || return 1
        rm -f "$jr_job" "$jr_result"
        ads_log "JOB_RECOVER_RESULT|id=$jr_id|state=$jr_state|rc=$jr_rc"
    done
    for jr_job in "$RUNNING"/*.job; do
        [ -f "$jr_job" ] || continue
        jr_base="$(basename "$jr_job")"; [ -e "${jr_job%.job}.result" ] && continue
        mv "$jr_job" "$QUEUED/$jr_base" || return 1
        ads_log "JOB_RECOVER_REQUEUE|job=$jr_base"
    done
    rm -f "$CURRENT"
    if [ -s "$LEGACY_QUEUE" ]; then
        while IFS= read -r jr_line; do [ -n "$jr_line" ] && spool_line "$jr_line" || true; done < "$LEGACY_QUEUE"
        : > "$LEGACY_QUEUE" || return 1
        chmod 0600 "$LEGACY_QUEUE" 2>/dev/null || true
        ads_log "JOB_MIGRATE_LEGACY_QUEUE"
    fi
}

run_one()
{
    ads_lock_acquire "$LOCK" "${JOB_LOCK_STALE_SEC:-1800}" || { echo "JOB_WORKER=BUSY"; return 0; }
    trap 'ads_lock_release "$LOCK"' EXIT
    trap 'exit 1' HUP INT TERM
    recover_jobs || ads_die "cannot recover job spool"
    if [ "${1:-}" = native ]; then
        # The same spool lock protects both modes. Never claim a legacy job
        # merely because a user requested a native rule snapshot.
        jw_job="$(for jf in "$QUEUED"/*.job; do
            [ -f "$jf" ] && [ ! -L "$jf" ] || continue
            IFS='|' read -r jn_id jn_type jn_arg jn_created < "$jf"
            [ "$jn_type" = filter-sources-update ] && printf '%s\n' "$jf"
        done | LC_ALL=C sort | sed -n '1p')"
    else
        jw_job="$(find "$QUEUED" -type f -name '*.job' 2>/dev/null | LC_ALL=C sort | sed -n '1p')"
    fi
    [ -n "$jw_job" ] || { echo "JOB_WORKER=IDLE"; return 0; }
    jw_base="$(basename "$jw_job")"; jw_running="$RUNNING/$jw_base"
    mv "$jw_job" "$jw_running" || ads_die "cannot claim queued job"
    IFS='|' read -r jw_id jw_type jw_arg jw_created < "$jw_running"
    status_write "$CURRENT" "id=$jw_id" "type=$jw_type" "arg=$jw_arg" "state=RUNNING" "created_epoch=$jw_created" || ads_die "cannot persist running status"
    jw_rc=0; jw_out="$JOBS/$jw_id.out"
    case "$jw_type" in
        scan) jw_cmd="${VWARD_ADS_SCANNER:-/opt/bin/vward-ads-privacy-guard.sh}"; [ -x "$jw_cmd" ] || jw_cmd="$SELF_DIR/vward-ads-privacy-guard.sh"; "$jw_cmd" scan > "$jw_out" 2>&1 || jw_rc=$? ;;
        sources-update) jw_cmd="${VWARD_ADS_SOURCES_UPDATER:-/opt/bin/vward-ads-privacy-sources-update.sh}"; [ -x "$jw_cmd" ] || jw_cmd="$SELF_DIR/vward-ads-privacy-sources-update.sh"; "$jw_cmd" > "$jw_out" 2>&1 || jw_rc=$? ;;
        filter-sources-update)
            if filter_source_job_gate "$jw_arg" &&
                jw_cmd="$(filter_source_job_binary)" &&
                [ -f "$jw_cmd" ] && [ -x "$jw_cmd" ] && [ -O "$jw_cmd" ] && [ ! -L "$jw_cmd" ] &&
                LC_ALL=C ls -ld "$jw_cmd" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}'; then
                "$jw_cmd" filter-sources-update -dir "$fsj_dir" -approval "$jw_arg" -store "$fsj_store" > "$jw_out" 2>&1 || jw_rc=$?
            else
                jw_rc=2; printf 'filter source offer unavailable\n' > "$jw_out"
            fi ;;
        publish) jw_cmd="${VWARD_ADS_PUBLISHER:-/opt/bin/vward-ads-privacy-publish.sh}"; [ -x "$jw_cmd" ] || jw_cmd="$SELF_DIR/vward-ads-privacy-publish.sh"; "$jw_cmd" apply --confirm > "$jw_out" 2>&1 || jw_rc=$? ;;
        rules-rebuild) jw_cmd="${VWARD_ADS_RULES_REBUILD:-/opt/bin/vward-ads-privacy-rules-rebuild.sh}"; [ -x "$jw_cmd" ] || jw_cmd="$SELF_DIR/vward-ads-privacy-rules-rebuild.sh"; "$jw_cmd" > "$jw_out" 2>&1 || jw_rc=$? ;;
        probe) jw_cmd="${VWARD_ADS_PROBE:-/opt/bin/vward-ads-privacy-probe.sh}"; [ -x "$jw_cmd" ] || jw_cmd="$SELF_DIR/vward-ads-privacy-probe.sh"; "$jw_cmd" "$jw_arg" > "$jw_out" 2>&1 || jw_rc=$? ;;
        *) jw_rc=2; printf 'unsupported job type: %s\n' "$jw_type" > "$jw_out" ;;
    esac
    chmod 0600 "$jw_out" 2>/dev/null || true
    jw_result="$RUNNING/${jw_base%.job}.result"
    printf '%s\n' "$jw_rc" > "$jw_result" || ads_die "cannot persist job result"
    chmod 0600 "$jw_result" 2>/dev/null || true
    [ "$jw_rc" -eq 0 ] && jw_state=DONE || jw_state=FAILED
    status_write "$LAST" "id=$jw_id" "type=$jw_type" "arg=$jw_arg" "state=$jw_state" "rc=$jw_rc" "output=$jw_out" || ads_die "cannot persist completed status"
    rm -f "$CURRENT" "$jw_running" "$jw_result"
    ads_log "JOB_DONE|id=$jw_id|type=$jw_type|state=$jw_state|rc=$jw_rc"
    echo "JOB_WORKER=$jw_state"; echo "JOB_ID=$jw_id"; echo "JOB_RC=$jw_rc"
    return "$jw_rc"
}

# cancel ID: a queued job leaves the queue (a running one finishes).
cancel()
{
    case "$1" in ''|*[!0-9-]*) ads_die "invalid job id" ;; esac
    jc_n=0
    for jc_f in "$QUEUED/$1.job" "$QUEUED/$1"-*.job; do
        [ -f "$jc_f" ] || continue
        rm -f "$jc_f" && jc_n=$((jc_n + 1))
    done
    [ "$jc_n" -gt 0 ] || { echo "JOB=NOT_QUEUED"; return 0; }
    ads_log "JOB_CANCEL|id=$1"
    echo "JOB=CANCELLED"; echo "JOB_ID=$1"
}

# drain: the queue now, one job after another (the Panel's «Выполнить очередь»), at most
# 20; another worker already running leaves it to that one.
drain()
{
    jd_n=0
    while [ "$jd_n" -lt 20 ]; do
        jd_out=$("$0" worker "${1:-}" 2>/dev/null)
        case "$jd_out" in *JOB_WORKER=IDLE*|*JOB_WORKER=BUSY*|'') break ;; esac
        jd_n=$((jd_n + 1))
    done
    echo "JOB_DRAINED=$jd_n"
}

case "${1:-status}" in
    enqueue) [ -n "${2:-}" ] || ads_die "job type required"; enqueue "$2" "${3:-}" ;;
    worker) run_one "${2:-}" ;;
    cancel) cancel "${2:-}" ;;
    drain) drain ;;
    drain-native) drain native ;;
    status)
        echo "JOB_QUEUE=$(find "$QUEUED" -type f -name '*.job' 2>/dev/null | wc -l | tr -d ' ')"
        # The queue itself, oldest first: id|type|arg|queued epoch (at most 20).
        jq_i=0
        for jq_f in $(find "$QUEUED" -type f -name '*.job' 2>/dev/null | LC_ALL=C sort | head -n 20); do
            jq_i=$((jq_i + 1)); IFS= read -r jq_l < "$jq_f" || continue
            printf 'QUEUED_%02d=%s\n' "$jq_i" "$jq_l"
        done
        [ -r "$CURRENT" ] && sed 's/^/CURRENT_/' "$CURRENT" || echo "CURRENT_state=IDLE"
        [ -r "$LAST" ] && sed 's/^/LAST_/' "$LAST" || echo "LAST_state=NONE" ;;
    *) echo "Usage: $0 {enqueue TYPE [ARG]|worker|drain|cancel ID|status}" >&2; exit 2 ;;
esac
