#!/opt/bin/sh

PATH="/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"
# Who acts, for the journals of the programs it asks (one decision, one agent).
VWARD_ACTOR=network-agent
export VWARD_ACTOR


VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "VWARD device profile library is unavailable" >&2; exit 1; }
. "$VWARD_PROFILE_LIB"
vward_profile_load || { command -v vward_provider_profile_load >/dev/null 2>&1 && vward_provider_profile_load; } || exit 1
command -v vward_keenetic_timed >/dev/null 2>&1 || { vward_uptime_cs() { _VCS=0; }; vward_keenetic_timed() { :; }; }
VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "VWARD runtime admission library is unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"
vward_admission_enter wan-guard || exit $?

VERSION="0.3-recovery"
MODE="recovery"

ETH="$VWARD_WAN_DEVICE"
[ -n "${VWARD_WAN_INTERFACE:-}" ] || {
    echo "VWARD logical WAN interface is not configured" >&2
    exit 1
}
BOOT_GRACE=180

RCI_ISP="$VWARD_RCI_BASE/show/interface?name=$VWARD_WAN_INTERFACE"
RCI_NET="$VWARD_RCI_BASE/show/internet/status"

LOG="/opt/var/log/vward-wan-guard.log"
STATE="/tmp/vward-wan-guard.state"
LOCKDIR="${VWARD_WAN_GUARD_LOCK:-/tmp/vward-wan-guard.lock.d}"

CURL="/opt/bin/curl"
JQ="/opt/bin/jq"
PING="/opt/bin/ping"
NDMC=${NDMC:-/bin/ndmc}
# Present = automatic recovery off; the connection is still checked and logged.
WAN_GUARD_DISABLE_FILE=${VWARD_WAN_GUARD_DISABLE_FILE:-/opt/etc/vward/wan-guard.disabled}

LOCK_OWNED=0
WAN_BOUNCE_PHASE=IDLE
WAN_CANCEL_REQUESTED=0

now()
{
    date '+%Y-%m-%d %H:%M:%S%z'
}

cleanup()
{
    if [ "$LOCK_OWNED" = "1" ]; then
        vward_lock_release "$LOCKDIR" || :
    fi
    vward_admission_leave 2>/dev/null || true
}

# The first line is the existing class for old readers. The second, when
# present, is a completed WAN+DNS observation for the background scheduler.
# last_check is written by this same guard before probing; the reader checks
# the identical boot uptime and rejects in-flight/stale/missing observations.
wg_background_state() {
    (
        umask 077
        set -C
        {
            printf '%s\n' "$CLASS"
            case "${UPTIME:-}" in ''|*[!0-9]*) exit 0 ;; esac
            case "${ETH:-}" in ''|*[!a-zA-Z0-9_.:-]*) exit 0 ;; esac
            if [ "$CLASS" = HEALTHY ] && [ "${DNS_ACCESSIBLE:-}" = true ] &&
               [ "${INTERNET:-}" = true ] && [ "${CARRIER:-}" = 1 ] &&
               [ "${LINK:-}" = up ] && [ "${PORT_LINK:-}" = up ]; then
                # DISABLED_BY_USER suppresses WAN automation, not the
                # independent completed health observation (owner's switch).
                case "${ACTION:-NONE}" in NONE|DISABLED_BY_USER)
                    printf 'background-v1 %s %s\n' "$UPTIME" "$ETH" ;;
                esac
            fi
        } > "$STATE.$$"
    ) || return 1
    mv -f "$STATE.$$" "$STATE" || { rm -f "$STATE.$$"; return 1; }
}

emit_state()
{
    CLASS="$1"
    DETAIL="$2"
    wan_recover "$CLASS"

    PREV=
    [ ! -r "$STATE" ] || IFS= read -r PREV < "$STATE" || :

    echo "VERSION=$VERSION"
    echo "MODE=$MODE"
    echo "CLASS=$CLASS"
    echo "$DETAIL"
    echo "ACTION=${ACTION:-NONE}"

    if [ "$PREV" != "$CLASS" ]
    then
        printf '%s class=%s previous=%s %s\n' \
            "$(now)" \
            "$CLASS" \
            "${PREV:-NONE}" \
            "$DETAIL" >> "$LOG"

    fi
    # Refresh the existing volatile state only on a class transition or a
    # completed healthy check. This adds neither an RCI request nor a probe.
    if [ "$PREV" != "$CLASS" ] || [ "$CLASS" = HEALTHY ]; then
        wg_background_state || :
    fi
}

# WAN_GUARDIAN_RECOVERY_V03

REC_DIR="${VWARD_WAN_RECOVERY_DIR:-/tmp/vward-wan-guard-recovery}"
REC_LOG="${VWARD_WAN_RECOVERY_LOG:-/opt/var/log/vward-wan-guard-recovery.log}"
WAN_BOUNCE_MARKER="$REC_DIR/owned-down"
WG_REC_READY=0

wg_recovery_dir()
{
    [ "${WG_REC_READY:-0}" = 0 ] || return 0
    { [ -d "$REC_DIR" ] || (umask 077; mkdir -p "$REC_DIR"); } &&
        vward_wan_recovery_dir_ok "$REC_DIR" || return 1
    WG_REC_READY=1
}

CONFIRM_FAILURES=3
# Minutes between checks (cron starts this every minute); a failure being
# confirmed or recovered is followed every minute whatever this says.
CHECK_INTERVAL_MIN=1

RENEW_COOLDOWN=600
BOUNCE_COOLDOWN=1800

MAX_RENEW_HOUR=3
MAX_BOUNCE_HOUR=2
MAX_BOUNCE_DAY=6

# Values set in VWARD (wan-guard.conf) replace the defaults above when they are in range.
WAN_GUARD_CONF=${VWARD_WAN_GUARD_CONF:-/opt/etc/vward/wan-guard.conf}
wg_conf_apply()
{
    [ -r "$WAN_GUARD_CONF" ] || return 0
    while IFS='=' read -r WC_KEY WC_VALUE; do
        case "$WC_VALUE" in ''|*[!0-9]*) continue ;; esac
        case "$WC_KEY" in
            CONFIRM_FAILURES) [ "$WC_VALUE" -ge 1 ] && [ "$WC_VALUE" -le 10 ] && CONFIRM_FAILURES=$WC_VALUE ;;
            CHECK_INTERVAL_MIN) [ "$WC_VALUE" -ge 1 ] && [ "$WC_VALUE" -le 60 ] && CHECK_INTERVAL_MIN=$WC_VALUE ;;
            RENEW_COOLDOWN) [ "$WC_VALUE" -ge 60 ] && [ "$WC_VALUE" -le 7200 ] && RENEW_COOLDOWN=$WC_VALUE ;;
            BOUNCE_COOLDOWN) [ "$WC_VALUE" -ge 300 ] && [ "$WC_VALUE" -le 21600 ] && BOUNCE_COOLDOWN=$WC_VALUE ;;
            MAX_RENEW_HOUR) [ "$WC_VALUE" -ge 1 ] && [ "$WC_VALUE" -le 10 ] && MAX_RENEW_HOUR=$WC_VALUE ;;
            MAX_BOUNCE_HOUR) [ "$WC_VALUE" -ge 1 ] && [ "$WC_VALUE" -le 6 ] && MAX_BOUNCE_HOUR=$WC_VALUE ;;
            MAX_BOUNCE_DAY) [ "$WC_VALUE" -ge 1 ] && [ "$WC_VALUE" -le 24 ] && MAX_BOUNCE_DAY=$WC_VALUE ;;
        esac
    done < "$WAN_GUARD_CONF"
    return 0
}
wg_conf_apply

wg_num()
{
    WR_VALUE=; [ ! -r "$1" ] || read -r WR_VALUE < "$1" || :

    case "$WR_VALUE" in
        ''|*[!0-9]*)
            echo "$2"
            ;;
        *)
            echo "$WR_VALUE"
            ;;
    esac
}

# wg_rci_get URL: Keenetic's answer, or nothing.  When several cron jobs start
# on the same minute the router can take longer than 3 s; one more try after
# 2 s tells a busy router from a missing answer (a failure costs 2 s + 5 s).
wg_rci_get()
{
    # Timed like every request to Keenetic (fix.33.2): the retry included, one entry.
    vward_uptime_cs; WG_T0=$_VCS
    # Kept whole: a reply cut by the timeout is never glued to the retry.
    WG_RCI=$("$CURL" -fsS --connect-timeout 2 --max-time 3 "$1" 2>/dev/null) ||
        { sleep 2; WG_RCI=$("$CURL" -fsS --connect-timeout 2 --max-time 5 "$1" 2>/dev/null); } || WG_RCI=""
    WG_ST=; [ -n "$WG_RCI" ] || WG_ST=no_answer
    vward_keenetic_timed "rci:${1#"$VWARD_RCI_BASE"/}" "$WG_T0" "$WG_ST"
    printf '%s' "$WG_RCI"
}

wg_probe_paths()
{
    "$PING" -c 1 -W 2 -I "$ETH" 1.0.0.1 >/dev/null 2>&1
    PING_CF=$?
    if [ "$PING_CF" = 0 ] && [ "$INTERNET" = true ] && [ "$DNS_ACCESSIBLE" = true ]; then
        # The provider path and routing/DNS reports agree. More probes cannot
        # change the classification; keep them for unconfirmed rounds.
        PING_GW=skipped PING_YA=skipped
        return 0
    fi

    PING_GW=1
    if [ -n "$GW" ] && [ "$GW" != "null" ]; then
        "$PING" -c 1 -W 2 -I "$ETH" "$GW" >/dev/null 2>&1
        PING_GW=$?
    fi

    "$PING" -c 1 -W 2 -I "$ETH" 77.88.8.1 >/dev/null 2>&1
    PING_YA=$?
}

# wg_rci_missing REASON: Keenetic's RCI did not answer (busy: 99 «UTILITY_DEGRADED» in 17 hours
# on a router whose internet worked, 2026-10-24). The connection is checked without it (fix.33.2,
# WP-B): the carrier and an outside address through the WAN device. Up: nothing is known to be
# wrong - the state stays as it was, the recovery is reset as before, the miss is counted and
# journaled once an episode. Down, or VWARD_WAN_RCI_PROBES=0: UTILITY_DEGRADED as before.
RCI_MISS=${VWARD_WAN_RCI_MISS:-/tmp/vward-wan-guard-rci-miss}
wg_rci_missing()
{
    WM_PROBES=
    if [ "${VWARD_WAN_RCI_PROBES:-1}" = 1 ]; then
        read -r WM_CARRIER 2>/dev/null < "${VWARD_SYSFS_NET:-/sys/class/net}/$ETH/carrier" || WM_CARRIER=unknown
        "$PING" -c 1 -W 2 -I "$ETH" 1.0.0.1 >/dev/null 2>&1
        WM_CF=$? WM_YA=1
        [ "$WM_CF" = 0 ] || { "$PING" -c 1 -W 2 -I "$ETH" 77.88.8.1 >/dev/null 2>&1; WM_YA=$?; }
        WM_PROBES=" carrier=${WM_CARRIER:-unknown} ping_cf=$WM_CF ping_ya=$WM_YA"
        if [ "$WM_CARRIER" = 1 ] && { [ "$WM_CF" = 0 ] || [ "$WM_YA" = 0 ]; }; then
            WM_PREV=; [ ! -r "$STATE" ] || read -r WM_PREV < "$STATE" || :
            DETAIL="carrier=1 rci=unavailable reason=$1 ping_cf=$WM_CF ping_ya=$WM_YA"
            wan_recover UTILITY_DEGRADED
            WM_N=$(wg_num "$RCI_MISS" 0)
            [ "$WM_N" -gt 0 ] ||
                printf '%s rci_unavailable reason=%s probes=ok class_kept=%s\n' "$(now)" "$1" "${WM_PREV:-NONE}" >> "$LOG"
            echo $((WM_N + 1)) > "$RCI_MISS"
            echo "VERSION=$VERSION"
            echo "MODE=$MODE"
            echo "CLASS=${WM_PREV:-UNKNOWN}"
            echo "$DETAIL"
            echo "ACTION=${ACTION:-NONE}"
            exit 0
        fi
        WM_PROBES=" probes=fail$WM_PROBES"
    fi
    emit_state "UTILITY_DEGRADED" "reason=$1$WM_PROBES"
    exit 0
}

wg_reset_fail()
{
    if [ -e "$REC_DIR/fail_class" ] || [ -L "$REC_DIR/fail_class" ]; then
        rm -f "$REC_DIR/fail_class"
    fi
    echo 0 > "$REC_DIR/fail_count"
}

wg_reset_all()
{
    wg_reset_fail
    echo 0 > "$REC_DIR/stage"
}

wg_bucket_count()
{
    WR_PREFIX="$1"
    WR_KEY="$2"

    WR_OLDKEY=; [ ! -r "$REC_DIR/${WR_PREFIX}_key" ] || read -r WR_OLDKEY < "$REC_DIR/${WR_PREFIX}_key" || :
    WR_COUNT="$(wg_num "$REC_DIR/${WR_PREFIX}_count" 0)"

    if [ "$WR_OLDKEY" != "$WR_KEY" ]; then
        WR_COUNT=0
    fi

    echo "$WR_COUNT"
}

wg_bucket_inc()
{
    WR_PREFIX="$1"
    WR_KEY="$2"

    WR_OLDKEY=; [ ! -r "$REC_DIR/${WR_PREFIX}_key" ] || read -r WR_OLDKEY < "$REC_DIR/${WR_PREFIX}_key" || :
    WR_COUNT="$(wg_num "$REC_DIR/${WR_PREFIX}_count" 0)"

    if [ "$WR_OLDKEY" != "$WR_KEY" ]; then
        WR_COUNT=0
    fi

    WR_COUNT=$((WR_COUNT + 1))

    echo "$WR_KEY" > "$REC_DIR/${WR_PREFIX}_key"
    echo "$WR_COUNT" > "$REC_DIR/${WR_PREFIX}_count"
}

wan_run_up()
{
    WR_PRE_UP_PHASE=$WAN_BOUNCE_PHASE
    WAN_BOUNCE_PHASE=UP_COMMAND
    WR_UP_RC=0
    WR_UP_TRIES=$(vward_wan_bounce_step "$LOCKDIR" "$WAN_BOUNCE_MARKER" "$NDMC" "$VWARD_WAN_INTERFACE" up) ||
        WR_UP_RC=$?
    WAN_BOUNCE_PHASE=$WR_PRE_UP_PHASE
    [ "$WR_UP_RC" -eq 0 ]
}

wan_restore_incomplete_bounce()
{
    vward_wan_bounce_uncertain "$WAN_BOUNCE_MARKER" && return 1
    [ -e "$WAN_BOUNCE_MARKER" ] || [ -L "$WAN_BOUNCE_MARKER" ] || return 0
    vward_wan_recovery_dir_ok "$REC_DIR" && vward_wan_marker_ok "$WAN_BOUNCE_MARKER" || return 1

    WR_MARKER_INTERFACE=; [ ! -r "$WAN_BOUNCE_MARKER" ] || read -r WR_MARKER_INTERFACE < "$WAN_BOUNCE_MARKER" || :
    if [ "$WR_MARKER_INTERFACE" != "$VWARD_WAN_INTERFACE" ]; then
        mv "$WAN_BOUNCE_MARKER" "$WAN_BOUNCE_MARKER.invalid.$$" 2>/dev/null ||
            return 1
        printf '%s action=WAN_BOUNCE_MARKER_REJECTED expected=%s actual=%s\n' \
            "$(date '+%Y-%m-%d %H:%M:%S%z')" \
            "$VWARD_WAN_INTERFACE" \
            "$WR_MARKER_INTERFACE" >> "$REC_LOG"
        return 0
    fi

    if wan_run_up; then
        printf '%s action=WAN_BOUNCE_RECOVERY interface=%s up_rc=0 up_tries=%s\n' \
            "$(date '+%Y-%m-%d %H:%M:%S%z')" \
            "$VWARD_WAN_INTERFACE" \
            "$WR_UP_TRIES" >> "$REC_LOG"
        return 0
    fi

    printf '%s action=WAN_BOUNCE_RECOVERY_FAILED interface=%s up_rc=%s up_tries=%s\n' \
        "$(date '+%Y-%m-%d %H:%M:%S%z')" \
        "$VWARD_WAN_INTERFACE" \
        "$WR_UP_RC" \
        "$WR_UP_TRIES" >> "$REC_LOG"
    return 1
}

wan_signal_exit()
{
    [ "${LOCK_OWNED:-0}" = 1 ] || exit 1
    case "$WAN_BOUNCE_PHASE" in DOWN_COMMAND|UP_COMMAND) WAN_CANCEL_REQUESTED=1; return ;; esac

    trap '' 1 2 15
    if [ "$WAN_BOUNCE_PHASE" = OWNED_DOWN ]; then
        if wan_run_up >/dev/null 2>&1; then
            WAN_BOUNCE_PHASE=IDLE
        fi
    else
        wan_restore_incomplete_bounce >/dev/null 2>&1 || true
    fi
    exit 1
}

wan_recover()
{
    ACTION="NONE"

    WR_CLASS="$1"

    wg_recovery_dir || {
        ACTION="WAN_BOUNCE_MARKER_FAILED"
        return
    }

    if [ -n "${WAN_GUARD_DISABLE_FILE:-}" ] && [ -e "$WAN_GUARD_DISABLE_FILE" ]; then
        wg_reset_all
        ACTION="DISABLED_BY_USER"
        DETAIL="$DETAIL recovery_count=0 recovery_stage=0 automation=disabled"
        return
    fi

    WR_FAIL_COUNT="$(wg_num "$REC_DIR/fail_count" 0)"
    WR_STAGE="$(wg_num "$REC_DIR/stage" 0)"
    WR_PREV_CLASS=; [ ! -r "$REC_DIR/fail_class" ] || read -r WR_PREV_CLASS < "$REC_DIR/fail_class" || :

    case "$WR_CLASS" in

        HEALTHY|BOOT_GRACE|UTILITY_DEGRADED|DNS_ONLY_FAILURE|VPN_ONLY_FAILURE|UNKNOWN)
            wg_reset_all
            WR_FAIL_COUNT=0
            WR_STAGE=0

            DETAIL="$DETAIL recovery_count=0 recovery_stage=0"
            return
            ;;

        PHY_DOWN|DHCP_FAILURE|GATEWAY_FAILURE|INTERNET_FAILURE)
            ;;

        *)
            wg_reset_all
            WR_FAIL_COUNT=0
            WR_STAGE=0

            DETAIL="$DETAIL recovery_count=0 recovery_stage=0"
            return
            ;;
    esac

    if [ "$WR_PREV_CLASS" = "$WR_CLASS" ]; then
        WR_FAIL_COUNT=$((WR_FAIL_COUNT + 1))
    else
        WR_FAIL_COUNT=1
        echo "$WR_CLASS" > "$REC_DIR/fail_class"
    fi

    echo "$WR_FAIL_COUNT" > "$REC_DIR/fail_count"

    if [ "$WR_FAIL_COUNT" -lt "$CONFIRM_FAILURES" ]; then
        ACTION="WAIT_CONFIRM_${WR_FAIL_COUNT}_OF_${CONFIRM_FAILURES}"

        DETAIL="$DETAIL recovery_count=$WR_FAIL_COUNT recovery_stage=$WR_STAGE"
        return
    fi

    WR_NOW="$(date '+%s')"

    if [ "$WR_CLASS" = "PHY_DOWN" ] || [ "$WR_STAGE" -ge 1 ]; then

        WR_LAST_BOUNCE="$(wg_num "$REC_DIR/last_bounce" 0)"

        if [ "$WR_LAST_BOUNCE" -gt 0 ]; then
            WR_AGE=$((WR_NOW - WR_LAST_BOUNCE))

            if [ "$WR_AGE" -ge 0 ] && [ "$WR_AGE" -lt "$BOUNCE_COOLDOWN" ]; then
                ACTION="BOUNCE_COOLDOWN"

                DETAIL="$DETAIL recovery_count=$WR_FAIL_COUNT recovery_stage=$WR_STAGE"
                return
            fi
        fi

        WR_HOUR="$(date '+%Y%m%d%H')"
        WR_DAY="$(date '+%Y%m%d')"

        WR_BOUNCE_HOUR="$(wg_bucket_count bounce_hour "$WR_HOUR")"
        WR_BOUNCE_DAY="$(wg_bucket_count bounce_day "$WR_DAY")"

        if [ "$WR_BOUNCE_HOUR" -ge "$MAX_BOUNCE_HOUR" ] || \
           [ "$WR_BOUNCE_DAY" -ge "$MAX_BOUNCE_DAY" ]; then

            ACTION="BOUNCE_RATE_LIMIT"

            DETAIL="$DETAIL recovery_count=$WR_FAIL_COUNT recovery_stage=$WR_STAGE"
            return
        fi

        ACTION="WAN_BOUNCE"
        # Observation mode of the network agent (fix.28.6): proposed, not done.
        if command -v vward_agent_acts >/dev/null 2>&1 &&
           ! vward_agent_acts network wan-bounce "Интернет не отвечает: выключить и включить подключение $VWARD_WAN_INTERFACE"; then
            ACTION="WOULD_WAN_BOUNCE"
            return
        fi

        WAN_BOUNCE_PHASE=DOWN_COMMAND
        vward_wan_bounce_step "$LOCKDIR" "$WAN_BOUNCE_MARKER" "$NDMC" "$VWARD_WAN_INTERFACE" down
        WR_DOWN_RC=$?

        if [ "$WR_DOWN_RC" -ne 0 ]; then
            WAN_BOUNCE_PHASE=IDLE
            case "$WR_DOWN_RC" in
                2) ACTION="WAN_BOUNCE_MARKER_FAILED" ;;
                3) ACTION="WAN_BOUNCE_STATE_UNVERIFIED" ;;
                4) ACTION="WAN_BOUNCE_DOWN_UNVERIFIED" ;;
                75) ACTION="WAN_BOUNCE_BUSY" ;;
                *) ACTION="WAN_BOUNCE_DOWN_FAILED" ;;
            esac
            DETAIL="$DETAIL recovery_count=$WR_FAIL_COUNT recovery_stage=$WR_STAGE down_rc=$WR_DOWN_RC"
            [ "$WAN_CANCEL_REQUESTED" = 0 ] || exit 1
            return
        fi

        WAN_BOUNCE_PHASE=OWNED_DOWN
        [ "$WAN_CANCEL_REQUESTED" = 0 ] || wan_signal_exit

        sleep 5

        if wan_run_up; then
            WAN_BOUNCE_PHASE=IDLE
        fi

        echo "$WR_NOW" > "$REC_DIR/last_bounce"

        wg_bucket_inc bounce_hour "$WR_HOUR"
        wg_bucket_inc bounce_day "$WR_DAY"

        echo 2 > "$REC_DIR/stage"

        WR_STAGE=2
        WR_FAIL_COUNT=0

        wg_reset_fail

        printf '%s action=WAN_BOUNCE class=%s down_rc=%s up_rc=%s up_tries=%s\n' \
            "$(date '+%Y-%m-%d %H:%M:%S%z')" \
            "$WR_CLASS" \
            "$WR_DOWN_RC" \
            "$WR_UP_RC" \
            "$WR_UP_TRIES" >> "$REC_LOG"

        if [ "$WR_UP_RC" -ne 0 ]; then
            ACTION="WAN_BOUNCE_UP_FAILED"
        fi

        DETAIL="$DETAIL recovery_count=0 recovery_stage=2 down_rc=$WR_DOWN_RC up_rc=$WR_UP_RC"
        return
    fi

    WR_LAST_RENEW="$(wg_num "$REC_DIR/last_renew" 0)"

    if [ "$WR_LAST_RENEW" -gt 0 ]; then
        WR_AGE=$((WR_NOW - WR_LAST_RENEW))

        if [ "$WR_AGE" -ge 0 ] && [ "$WR_AGE" -lt "$RENEW_COOLDOWN" ]; then
            ACTION="RENEW_COOLDOWN"

            DETAIL="$DETAIL recovery_count=$WR_FAIL_COUNT recovery_stage=$WR_STAGE"
            return
        fi
    fi

    WR_HOUR="$(date '+%Y%m%d%H')"
    WR_RENEW_HOUR="$(wg_bucket_count renew_hour "$WR_HOUR")"

    if [ "$WR_RENEW_HOUR" -ge "$MAX_RENEW_HOUR" ]; then
        ACTION="RENEW_RATE_LIMIT"

        DETAIL="$DETAIL recovery_count=$WR_FAIL_COUNT recovery_stage=$WR_STAGE"
        return
    fi

    ACTION="DHCP_RENEW"
    if command -v vward_agent_acts >/dev/null 2>&1 &&
       ! vward_agent_acts network dhcp-renew "Интернет не отвечает: заново получить адрес у провайдера на $VWARD_WAN_INTERFACE"; then
        ACTION="WOULD_DHCP_RENEW"
        return
    fi

    LD_LIBRARY_PATH= "$NDMC" -c "interface $VWARD_WAN_INTERFACE ip dhcp client renew" \
        >/tmp/vward-wan-guard.ndmc.renew 2>&1
    WR_RENEW_RC=$?

    echo "$WR_NOW" > "$REC_DIR/last_renew"

    wg_bucket_inc renew_hour "$WR_HOUR"

    echo 1 > "$REC_DIR/stage"

    WR_STAGE=1
    WR_FAIL_COUNT=0

    wg_reset_fail

    printf '%s action=DHCP_RENEW class=%s rc=%s\n' \
        "$(date '+%Y-%m-%d %H:%M:%S%z')" \
        "$WR_CLASS" \
        "$WR_RENEW_RC" >> "$REC_LOG"

    DETAIL="$DETAIL recovery_count=0 recovery_stage=1 renew_rc=$WR_RENEW_RC"
}

trap cleanup 0
trap wan_signal_exit 1 2 15

if ! vward_lock_take "$LOCKDIR"; then
    echo "CLASS=LOCKED"
    echo "ACTION=NONE"
    exit 0
fi
LOCK_OWNED=1

if { [ -e "$REC_DIR" ] || [ -L "$REC_DIR" ]; } && ! wg_recovery_dir; then
    echo "CLASS=WAN_RECOVERY_FAILED"
    echo "ACTION=WAN_BOUNCE_MARKER_FAILED"
    exit 1
fi

if vward_wan_bounce_uncertain "$WAN_BOUNCE_MARKER"; then
    echo "CLASS=WAN_RECOVERY_FAILED"
    echo "ACTION=WAN_BOUNCE_DOWN_UNVERIFIED"
    exit 1
fi
if ! wan_restore_incomplete_bounce; then
    echo "CLASS=WAN_RECOVERY_FAILED"
    echo "ACTION=WAN_BOUNCE_UP_FAILED"
    exit 1
fi
[ "$WAN_CANCEL_REQUESTED" = 0 ] || exit 1

# Disabled: an interrupted bounce above was still finished; nothing else runs.
vward_component_gate wan-guard

UPTIME=
read -r UPTIME _ < /proc/uptime 2>/dev/null || UPTIME=
UPTIME=${UPTIME%%.*}

case "$UPTIME" in
    ''|*[!0-9]*)
        emit_state \
            "UTILITY_DEGRADED" \
            "reason=uptime_unavailable"
        exit 0
        ;;
esac

if [ "$UPTIME" -lt "$BOOT_GRACE" ]
then
    emit_state \
        "BOOT_GRACE" \
        "uptime=${UPTIME}s grace=${BOOT_GRACE}s"
    exit 0
fi

# Not due yet: the uptime clock needs no extra process on the other minutes.
if [ "$CHECK_INTERVAL_MIN" -gt 1 ] && [ "$(wg_num "$REC_DIR/fail_count" 0)" -eq 0 ]; then
    WG_LAST="$(wg_num "$REC_DIR/last_check" 0)"
    if [ "$WG_LAST" -le "$UPTIME" ] && [ $((UPTIME - WG_LAST)) -lt $((CHECK_INTERVAL_MIN * 60 - 30)) ]; then
        exit 0
    fi
fi
wg_recovery_dir 2>/dev/null && echo "$UPTIME" > "$REC_DIR/last_check" 2>/dev/null

ISP_JSON="$(wg_rci_get "$RCI_ISP")"
NET_JSON="$(wg_rci_get "$RCI_NET")"

# One jq per answer instead of one per field: this runs every minute.
US=$(printf '\037')

# Require explicit link values and keep record delimiters out of all fields.
ISP_FIELDS="$(printf '%s' "$ISP_JSON" | "$JQ" -ers '
    def known_link: . == "up" or . == "down";
    select(length == 1) | .[0] | select(type == "object") |
    select((.link | known_link) and (.port.link | known_link)) |
    select(.address | type == "string" or type == "null") |
    [.link, .port.link, .connected // "unknown", .state // "unknown",
     (if has("address") then .address // "" else "unknown" end),
     (.defaultgw | if type == "boolean" then . else "unknown" end),
     (.summary.layer.ipv4 | if . == "running" or . == "stopped" then . else "unknown" end)] |
    map(tostring) | select(all(explode | all(. > 31))) | join("\u001f")' 2>/dev/null)" || ISP_FIELDS=""

if [ -z "$ISP_FIELDS" ]; then
    wg_rci_missing isp_rci_unavailable
fi

NET_FIELDS="$(printf '%s' "$NET_JSON" | "$JQ" -ers '
    select(length == 1) | .[0] | select(type == "object") |
    select(.gateway.address | type == "string" or type == "null") |
    select([."gateway-accessible", ."dns-accessible", .internet] | all(type == "boolean")) |
    [.gateway.address // "", ."gateway-accessible", ."dns-accessible", .internet,
     .reliable // false] |
    map(tostring) | select(all(explode | all(. > 31))) | join("\u001f")' 2>/dev/null)" || NET_FIELDS=""

if [ -z "$NET_FIELDS" ]; then
    wg_rci_missing internet_rci_unavailable
fi

# Keenetic answers again: the misses of the episode in one line.
if [ -e "$RCI_MISS" ]; then
    printf '%s rci_back misses=%s\n' "$(now)" "$(wg_num "$RCI_MISS" 0)" >> "$LOG"
    rm -f "$RCI_MISS"
fi

IFS="$US" read -r LINK PORT_LINK CONNECTED STATE_RCI ADDRESS DEFAULTGW LAYER_IPV4 <<FIELDS
$ISP_FIELDS
FIELDS

IFS="$US" read -r GW GW_ACCESSIBLE DNS_ACCESSIBLE INTERNET RELIABLE <<FIELDS
$NET_FIELDS
FIELDS

read -r CARRIER 2>/dev/null < "/sys/class/net/$ETH/carrier" || CARRIER=unknown
read -r OPERSTATE 2>/dev/null < "/sys/class/net/$ETH/operstate" || OPERSTATE=unknown
[ -n "$CARRIER" ] || CARRIER=unknown
[ -n "$OPERSTATE" ] || OPERSTATE=unknown

wg_probe_paths

CLASS="UNKNOWN"

if [ "$CARRIER" != "0" ] && [ "$CARRIER" != "1" ]
then
    CLASS="UNKNOWN"

elif [ "$CARRIER" = "0" ] || [ "$LINK" = "down" ] || [ "$PORT_LINK" = "down" ]
then
    CLASS="PHY_DOWN"

elif [ "$DEFAULTGW" = "unknown" ] || [ "$LAYER_IPV4" = "unknown" ] || \
     { [ "$DEFAULTGW" = "true" ] && [ "$LAYER_IPV4" = "running" ] &&
       { [ -z "$ADDRESS" ] || [ "$ADDRESS" = "null" ] || [ "$ADDRESS" = "unknown" ]; }; }
then
    CLASS="UNKNOWN"

elif [ -z "$ADDRESS" ] || \
     [ "$ADDRESS" = "null" ] || \
     [ "$DEFAULTGW" != "true" ] || \
     [ "$LAYER_IPV4" != "running" ]
then
    CLASS="DHCP_FAILURE"

elif { [ "$PING_CF" = 0 ] || [ "$PING_YA" = 0 ]; } && \
     [ "$DNS_ACCESSIBLE" != "true" ]
then
    CLASS="DNS_ONLY_FAILURE"

elif [ "$INTERNET" = "true" ] && \
     { [ "$PING_CF" = 0 ] || \
       [ "$PING_YA" = 0 ] || \
       [ "$GW_ACCESSIBLE" = "true" ]; }
then
    CLASS="HEALTHY"

elif [ "$PING_GW" != 0 ] && \
     [ "$GW_ACCESSIBLE" != "true" ] && \
     [ "$PING_CF" != 0 ] && \
     [ "$PING_YA" != 0 ]
then
    CLASS="GATEWAY_FAILURE"

elif [ "$PING_CF" != 0 ] && \
     [ "$PING_YA" != 0 ] && \
     [ "$INTERNET" != "true" ]
then
    CLASS="INTERNET_FAILURE"
fi

DETAIL="carrier=$CARRIER operstate=$OPERSTATE link=$LINK port_link=$PORT_LINK connected=$CONNECTED state=$STATE_RCI address=${ADDRESS:-none} defaultgw=$DEFAULTGW gateway=${GW:-none} gateway_accessible=$GW_ACCESSIBLE dns_accessible=$DNS_ACCESSIBLE internet=$INTERNET reliable=$RELIABLE ping_gw=$PING_GW ping_cf=$PING_CF ping_ya=$PING_YA"

emit_state "$CLASS" "$DETAIL"

exit 0
