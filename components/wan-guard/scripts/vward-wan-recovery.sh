#!/opt/bin/sh
# VWARD manual WAN recovery: "dhcp-renew" asks the provider for the address
# again, "wan-bounce" reconnects the WAN interface (down, 5 s, up).
#
# Shares the WAN Guard lock and its ownership protocol. An acknowledged
# down leaves a marker even when the calling job no longer runs.
PATH="/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"

VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "ERROR=PROFILE_UNAVAILABLE"; exit 1; }
. "$VWARD_PROFILE_LIB"
vward_profile_load || { command -v vward_provider_profile_load >/dev/null 2>&1 && vward_provider_profile_load; } || { echo "ERROR=PROFILE_UNAVAILABLE"; exit 1; }
[ -n "${VWARD_WAN_INTERFACE:-}" ] || { echo "ERROR=WAN_INTERFACE_UNKNOWN"; exit 1; }

case "${1:-}" in
    dhcp-renew|wan-bounce) REQUEST=$1 ;;
    *) echo "ERROR=INVALID_REQUEST"; echo "ALLOWED=dhcp-renew|wan-bounce"; exit 64 ;;
esac

VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "ERROR=ADMISSION_UNAVAILABLE"; exit 1; }
. "$VWARD_ADMISSION_LIB"
vward_component_gate wan-guard 69
vward_admission_enter wan-recovery || { echo "ERROR=UPDATER_BUSY"; exit 75; }

NDMC=${NDMC:-/bin/ndmc}
LOCKDIR=${VWARD_WAN_GUARD_LOCK:-/tmp/vward-wan-guard.lock.d}
REC_DIR=${VWARD_WAN_RECOVERY_DIR:-/tmp/vward-wan-guard-recovery}
REC_LOG=${VWARD_WAN_RECOVERY_LOG:-/opt/var/log/vward-wan-guard-recovery.log}
WAN_BOUNCE_MARKER="$REC_DIR/owned-down"
MANUAL_COOLDOWN=${VWARD_WAN_MANUAL_COOLDOWN:-60}
BOUNCE_WAIT=${VWARD_WAN_BOUNCE_WAIT:-5}

LOCK_OWNED=0
PHASE=IDLE
CANCEL=0
UP_RC=1

log_action()
{
    printf '%s action=%s interface=%s %s\n' "$(date '+%Y-%m-%d %H:%M:%S%z')" "$1" "$VWARD_WAN_INTERFACE" "$2" >> "$REC_LOG" 2>/dev/null
    return 0
}

# wan_ndm COMMAND: Keenetic took it - the exit code and the answer (ndmc can end with 0 and
# still print the router's refusal).
wan_ndm()
{
    wn_out=$(LD_LIBRARY_PATH= "$NDMC" -c "$1" 2>&1) || return 1
    ! printf '%s\n' "$wn_out" | grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command)'
}

run_up()
{
    PRE_UP_PHASE=$PHASE
    PHASE=UP_COMMAND
    UP_RC=0
    vward_wan_bounce_step "$LOCKDIR" "$WAN_BOUNCE_MARKER" "$NDMC" "$VWARD_WAN_INTERFACE" up >/dev/null ||
        UP_RC=$?
    PHASE=$PRE_UP_PHASE
    [ "$UP_RC" -eq 0 ]
}

cleanup()
{
    if [ "$LOCK_OWNED" = 1 ]; then
        vward_lock_release "$LOCKDIR" || :
    fi
    vward_admission_leave 2>/dev/null || true
}

on_signal()
{
    # Finish an in-flight router command before deciding on compensation.
    case "$PHASE" in DOWN_COMMAND|UP_COMMAND) CANCEL=1; return ;; esac
    trap '' 1 2 15
    if [ "$PHASE" = OWNED_DOWN ]; then
        if ! run_up; then
            echo "ERROR=UP_FAILED"
            exit 1
        fi
        log_action MANUAL_WAN_BOUNCE_INTERRUPTED "up_rc=0"
    fi
    echo "ERROR=INTERRUPTED"
    exit 1
}

trap cleanup 0
trap on_signal 1 2 15

vward_lock_take "$LOCKDIR" || { echo "ERROR=BUSY"; exit 75; }
LOCK_OWNED=1
mkdir -p "$REC_DIR" && vward_wan_recovery_dir_ok "$REC_DIR" || { echo "ERROR=STATE_UNAVAILABLE"; exit 1; }

# An indeterminate down cannot authorize another WAN operation.
if vward_wan_bounce_uncertain "$WAN_BOUNCE_MARKER"; then
    echo "ERROR=INCOMPLETE_BOUNCE"
    exit 1
fi

# An earlier bounce that never came back up is finished first; nothing else runs.
if [ -e "$WAN_BOUNCE_MARKER" ] || [ -L "$WAN_BOUNCE_MARKER" ]; then
    if run_up; then
        log_action MANUAL_BOUNCE_RECOVERY "up_rc=0"
    else
        echo "ERROR=INCOMPLETE_BOUNCE"
        exit 1
    fi
fi
[ "$CANCEL" = 0 ] || on_signal

NOW=$(date +%s)
LAST=$(cat "$REC_DIR/last_manual" 2>/dev/null)
case "$LAST" in ''|*[!0-9]*) LAST=0 ;; esac
if [ "$LAST" -gt 0 ] && [ $((NOW - LAST)) -ge 0 ] && [ $((NOW - LAST)) -lt "$MANUAL_COOLDOWN" ]; then
    echo "ERROR=COOLDOWN"
    echo "RETRY_AFTER=$((MANUAL_COOLDOWN - (NOW - LAST)))"
    exit 75
fi
echo "$NOW" > "$REC_DIR/last_manual"

echo "REQUEST=$REQUEST"
echo "INTERFACE=$VWARD_WAN_INTERFACE"

if [ "$REQUEST" = dhcp-renew ]; then
    wan_ndm "interface $VWARD_WAN_INTERFACE ip dhcp client renew"
    RC=$?
    log_action MANUAL_DHCP_RENEW "rc=$RC"
    [ "$RC" -eq 0 ] && { echo "RESULT=DONE"; exit 0; }
    echo "ERROR=RENEW_FAILED"
    exit 1
fi

PHASE=DOWN_COMMAND
vward_wan_bounce_step "$LOCKDIR" "$WAN_BOUNCE_MARKER" "$NDMC" "$VWARD_WAN_INTERFACE" down
DOWN_RC=$?
if [ "$DOWN_RC" -ne 0 ]; then
    PHASE=IDLE
    log_action MANUAL_WAN_BOUNCE "down_rc=$DOWN_RC"
    case "$DOWN_RC" in
        2) echo "ERROR=MARKER_FAILED" ;;
        3) echo "ERROR=WAN_STATE_UNVERIFIED" ;;
        4) echo "ERROR=DOWN_UNVERIFIED" ;;
        75) echo "ERROR=BUSY"; exit 75 ;;
        *) echo "ERROR=DOWN_FAILED" ;;
    esac
    exit 1
fi
PHASE=OWNED_DOWN
[ "$CANCEL" = 0 ] || on_signal

sleep "$BOUNCE_WAIT"

if run_up; then
    PHASE=IDLE
    if [ "$CANCEL" != 0 ]; then
        log_action MANUAL_WAN_BOUNCE_INTERRUPTED "up_rc=0"
        on_signal
    fi
    log_action MANUAL_WAN_BOUNCE "down_rc=0 up_rc=0"
    echo "RESULT=DONE"
    exit 0
fi
# The marker stays: WAN Guard keeps bringing the interface up every minute.
log_action MANUAL_WAN_BOUNCE "down_rc=0 up_rc=$UP_RC"
echo "ERROR=UP_FAILED"
exit 1
