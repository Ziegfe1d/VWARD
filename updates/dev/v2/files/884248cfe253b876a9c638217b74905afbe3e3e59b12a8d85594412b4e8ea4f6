#!/bin/sh

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH


VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "VWARD device profile library is unavailable" >&2; exit 1; }
. "$VWARD_PROFILE_LIB"
vward_profile_load || exit 1
VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "VWARD runtime admission library is unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"
vward_component_gate route-engine
vward_admission_enter route-engine || exit $?

GROUP="AdaptiveAuto"

WAN="$VWARD_WAN_DEVICE"
WG="$VWARD_TUNNEL_DEVICE"
DNS="$VWARD_PROBE_DNS"

STATE_DIR="/opt/var/lib/vward/route-engine"

MANUAL="$STATE_DIR/manual-domains.txt"
ADAPTIVE="$STATE_DIR/adaptive-domains.txt"
PERSIST="$STATE_DIR/adaptive-persist.txt"
RU_BACKUP="$STATE_DIR/adaptive-persist.ru-backup.txt"
RU_REMOVED="$STATE_DIR/adaptive-ru-removed.txt"
REFRESH_TS="$STATE_DIR/groups-refresh"

EVENT_LOG="/opt/var/log/vward-route-engine-events.log"
QUALITY=${VWARD_TUNNEL_QUALITY_BIN:-/opt/bin/vward-tunnel-quality.sh}

LOCK="/tmp/vward-route-engine.lock"
CHANGE_LOCK="/tmp/vward-route-change.lock"
# Present: AdaptiveAuto adds nothing new; domains already in it stay (Panel switch).
ADAPTIVE_DISABLED="${VWARD_ADAPTIVE_DISABLED_FLAG:-/opt/etc/vward/route-engine/adaptive.disabled}"

RAW="/tmp/vward-route-engine-dns.$$"
HOSTS="/tmp/vward-route-engine-hosts.$$"

# Results of ordinary domain checks change every few minutes and are cheap to
# repeat, so they live in RAM. Only AdaptiveAuto decisions stay on USB.
VOLATILE_DIR="${VWARD_ROUTE_VOLATILE_STATE:-/tmp/vward-route-engine-state}"
# Smart DNS (DNS-over-HTTPS bound to domains) answers with a proxy address that
# must stay on the provider: AdaptiveAuto never takes those domains.
SMARTDNS="$VOLATILE_DIR/smartdns-domains.txt"

# Domain lists routed around the tunnel whose watch switch is on (Panel):
# when their service fails on that path, the list is moved into the tunnel
# through the Panel writer, the same way as the manual switch.
LISTS_CONF="${VWARD_DOMAIN_LISTS_CONF:-/opt/etc/vward/route-engine/domain-lists.conf}"
LIST_WATCH_MAP="$VOLATILE_DIR/list-watch.map"
# re_acts KEY: the owner turned this writer on (KEY=1 in domain-lists.conf). Observation by default
# (owner 08.11, until the routing core takes these decisions): moving a list into the tunnel
# (list_watch_act) and binding list domains to AdGuard Home in Keenetic (dns_bind_act) are only
# logged as WOULD lines; nothing is sent to Keenetic.
re_acts()
{
    [ "$(awk -F= -v k="$1" '$1 == k {print $2; exit}' "$LISTS_CONF" 2>/dev/null)" = 1 ]
}
SKIP_DOMAINS="/opt/etc/vward/route-engine/skip-domains.conf"
HINTS="/opt/etc/vward/route-engine/hints.conf"
LIST_WATCH_COOLDOWN=60
LIST_WATCH_FAILS=2
CONSOLE_CONFIG_BIN="${VWARD_CONSOLE_CONFIG_BIN:-/opt/bin/vward-console-config.sh}"

# A name seen again within this many seconds is not handled again: every
# handler has a cooldown of at least a minute.
DEDUP_WINDOW=30

CONNECT_TIMEOUT=2
MAX_TIME=3

# Изменения групп перечитываем максимум раз в минуту.
GROUP_REFRESH=300

# Обычный DIRECT-домен можно перепроверить уже через минуту.
DIRECT_COOLDOWN=60

# Ошибки "не работает нигде" не долбим постоянно.
FAIL_COOLDOWN=300

# A check that could not tell (probe 2: not run, curl broken or stopped from outside) keeps
# the last trusted state; the host waits this long before it is tried again.
UNKNOWN_COOLDOWN=60

# Домен в AdaptiveAuto при следующем использовании
# может быть проверен на возврат ISP уже через минуту.
ADAPTIVE_RECHECK=60

TCP_PID=""
AWK_PID=""
AGH_JOBS=""
ABJ_DEFERRED=0

# Where the DNS queries are caught.  The queries to the router come in on the LAN bridge;
# «-i any» made tcpdump die with SIGSEGV in libpcap on the router (seen twice after
# reboots and while tunnels came up: 73 and 151 restarts, and the engine's startup check
# failed for want of a live tcpdump).  «any» stays as the second choice, used after
# three quick deaths on the LAN device.
CAP_LAN=${VWARD_LAN_DEVICE:-}
vward_valid_ifname "$CAP_LAN" 2>/dev/null || CAP_LAN=any
CAP_IF=$CAP_LAN
CAP_FAILS=0

# What catches them: vward-dnscap, VWARD's own static program (no libpcap: Entware's
# libpcap 1.10.6 made tcpdump die at every start on MIPS), else tcpdump.  The choices are
# tried in turn after three quick deaths: dnscap and tcpdump on the LAN device, then «any».
DNSCAP=${VWARD_DNSCAP_BIN:-/opt/share/vward/dnscap/vward-dnscap}
SENTINEL_CTL=${VWARD_SENTINEL_CTL:-/opt/bin/vward-sentinel.sh}
DNSCAP_TRY=${VWARD_DNSCAP_TRY:-/tmp/vward-dnscap-install.try}
CAP_N=0
CAP_TOOL=
CAP_LAST=
CAP_HAD_DNSCAP=0

cap_choices()
{
    for CC_IF in "$CAP_LAN" any; do
        [ ! -x "$DNSCAP" ] || echo "dnscap:$CC_IF"
        ! command -v tcpdump >/dev/null 2>&1 || echo "tcpdump:$CC_IF"
        [ "$CAP_LAN" != any ] || break
    done
}

# Sets CAP_TOOL and CAP_IF from choice CAP_N (wrapped); CAP_TOOL is empty with none.
cap_pick()
{
    # shellcheck disable=SC2046
    set -- $(cap_choices)
    CAP_TOOL=
    CAP_HAD_DNSCAP=0
    [ ! -x "$DNSCAP" ] || CAP_HAD_DNSCAP=1
    [ "$#" -gt 0 ] || return 1
    CAP_N=$((CAP_N % $#))
    shift "$CAP_N"
    # Another program or device (vward-dnscap arrived): its own count of quick deaths.
    [ -z "$CAP_LAST" ] || [ "$CAP_LAST" = "$1" ] || CAP_FAILS=0
    CAP_LAST=$1
    CAP_TOOL=${1%%:*}
    CAP_IF=${1#*:}
}

# A capture that keeps dying without vward-dnscap: fetch it in the background (pinned
# SHA-256, the sentinel branch), at most every 10 minutes.
cap_fetch_dnscap()
{
    [ ! -x "$DNSCAP" ] && [ -x "$SENTINEL_CTL" ] || return 0
    CF_NOW=$(date +%s)
    CF_LAST=$(cat "$DNSCAP_TRY" 2>/dev/null)
    case "$CF_LAST" in ''|*[!0-9]*) CF_LAST=0 ;; esac
    [ $((CF_NOW - CF_LAST)) -ge 600 ] || return 0
    echo "$CF_NOW" > "$DNSCAP_TRY" 2>/dev/null
    "$SENTINEL_CTL" install-dnscap </dev/null >/dev/null 2>&1 &
}

mkdir -p "$STATE_DIR" "$VOLATILE_DIR"


# ------------------------------------------------------------
# LOCK
# ------------------------------------------------------------

if ! mkdir "$LOCK" 2>/dev/null; then

    OLD_PID=$(cat "$LOCK/pid" 2>/dev/null)

    if [ -n "$OLD_PID" ] && kill -0 "$OLD_PID" 2>/dev/null; then
        echo "Adaptive Live already running PID=$OLD_PID"
        exit 0
    fi

    rm -rf "${LOCK:?}"
    mkdir "$LOCK" || exit 1
fi

echo $$ > "$LOCK/pid"


# Why the engine ends, in the STOP line (fix.33.2, WP-A): the signal, or «exit» with its code and
# the last line the shell left in the engine's log (a redirection that fails ends a BusyBox
# script: «can't create ...»), and how long it ran. S91 takes a lock left behind for an end
# without this line (killed: kill -9, out of memory).
STOP_WHY='exit'
read -r STOP_T0 _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}" || STOP_T0=
STOP_T0=${STOP_T0%%.*}
ENGINE_LOG=${VWARD_ROUTE_ENGINE_LOG:-/opt/var/log/vward-route-engine.log}

cleanup()
{
    STOP_RC=$?
    agh_bind_stop
    [ -n "$TCP_PID" ] && kill "$TCP_PID" 2>/dev/null
    [ -n "$TCP_PID" ] && wait "$TCP_PID" 2>/dev/null
    [ -n "$AWK_PID" ] && kill "$AWK_PID" 2>/dev/null
    classifier_stop 2>/dev/null

    rm -f "$RAW" "$HOSTS"
    # A TERM in the middle of a restore or a refresh (S91's start wait) left these every minute.
    rm -f /tmp/vward-route-restore-*."$$" /tmp/vward-route-engine-running."$$" /tmp/vward-route-engine-all."$$"
    rm -rf "${LOCK:?}"
    vward_admission_leave 2>/dev/null || true

    STOP_LAST= STOP_UP=
    [ "$STOP_RC" = 0 ] || [ "$STOP_WHY" != exit ] ||
        STOP_LAST=$(tail -n 1 "$ENGINE_LOG" 2>/dev/null | tr '|\r' '  ' | cut -c1-120)
    read -r STOP_UP _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}" || STOP_UP=
    STOP_UP=${STOP_UP%%.*}
    case "$STOP_UP$STOP_T0" in *[!0-9]*|'') STOP_UP= ;; *) STOP_UP=$((STOP_UP - STOP_T0)) ;; esac
    echo "$(date '+%Y-%m-%d %H:%M:%S')|STOP|reason=$STOP_WHY|rc=$STOP_RC|ran=${STOP_UP:-?}s${STOP_LAST:+|last=$STOP_LAST}" >> "$EVENT_LOG"
}

trap cleanup EXIT
trap 'STOP_WHY=HUP; exit 129' HUP
trap 'STOP_WHY=INT; exit 130' INT
trap 'STOP_WHY=TERM; exit 143' TERM


# ------------------------------------------------------------
# CONFIG SETS
# ------------------------------------------------------------

refresh_sets()
{
    NOW=${QNOW:-$(date +%s)}
    LAST=0

    [ -f "$REFRESH_TS" ] &&
        read -r LAST 2>/dev/null < "$REFRESH_TS"

    case "$LAST" in
        ''|*[!0-9]*) LAST=0 ;;
    esac

    if [ $((NOW - LAST)) -lt "$GROUP_REFRESH" ] &&
       [ -f "$MANUAL" ] &&
       [ -f "$ADAPTIVE" ] &&
       [ -f "$SMARTDNS" ]; then
        return 0
    fi

    CFG="/tmp/vward-route-engine-running.$$"
    ALL="/tmp/vward-route-engine-all.$$"

    shared_config > "$CFG"
    if [ ! -s "$CFG" ]; then
        rm -f "$CFG" "$ALL"
        return 1
    fi

    awk '
        /^object-group fqdn / {
            g=$3
            next
        }

        /^!/ {
            g=""
            next
        }

        g!="" && $1=="include" {
            print g "|" tolower($2)
        }
    ' "$CFG" > "$ALL"

    awk -F'|' '
        $1=="AdaptiveAuto" {
            print $2
        }
    ' "$ALL" |
    sort -u > "${ADAPTIVE}.new"

    awk -F'|' '
        $1!="AdaptiveAuto" {
            print $2
        }
    ' "$ALL" |
    sort -u > "${MANUAL}.new"

    list_watch_map "$CFG" "$ALL"

    mkdir -p "$VOLATILE_DIR" 2>/dev/null
    if [ "$(awk -F= '$1 == "smartdns_guard" {print $2; exit}' "$LISTS_CONF" 2>/dev/null)" = 0 ]; then
        printf '' > "$SMARTDNS" 2>/dev/null
    else
        # Smart DNS lives in Keenetic (DoH rows) or in AdGuard Home ([/domain/]https://...).
        {
            awk '
                /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)}
                ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {print tolower($NF)}
            ' "$CFG"
            vward_agh_smartdns_domains
        } | sort -u > "$SMARTDNS"
    fi

    # Unchanged lists are not rewritten on USB.
    for L in "$ADAPTIVE" "$MANUAL"; do
        if cmp -s "$L.new" "$L"; then
            rm -f "$L.new"
        else
            mv "$L.new" "$L"
        fi
    done

    echo "$NOW" > "$REFRESH_TS"

    rm -f "$CFG" "$ALL"
}


is_manual_known()
{
    H="$1"

    [ -f "$MANUAL" ] || return 1

    # Exact name or an explicit "*." wildcard entry.
    awk -v h="$H" '
        $0 == h {
            found=1
            exit
        }

        /^\*\./ {
            d=substr($0,3)

            if (length(h)>length(d) &&
                substr(h,length(h)-length(d))=="." d) {
                found=1
                exit
            }
        }

        END {
            exit found ? 0 : 1
        }
    ' "$MANUAL"
}


is_adaptive()
{
    grep -Fxq "$1" "$ADAPTIVE" 2>/dev/null
}


is_special()
{
    H="$1"
    F="/opt/etc/vward/route-engine/skip-domains.conf"

    [ -f "$F" ] || return 1

    awk -v h="$H" '
        {
            d=tolower($0)

            if (d=="" || substr(d,1,1)=="#")
                next

            if (h==d ||
               (length(h)>length(d) &&
                substr(h,length(h)-length(d))=="." d)) {
                found=1
                exit
            }
        }

        END {
            exit found ? 0 : 1
        }
    ' "$F"
}


# ------------------------------------------------------------
# STATE
# ------------------------------------------------------------

# Sets SF_OPT (USB), SF_TMP (RAM) and SF (the copy to read) for a domain.
state_path()
{
    case "$1" in
        *[/:*?]*) SF_NAME=$(echo "$1" | tr '/:*?' '____') ;;
        *) SF_NAME=$1 ;;
    esac

    SF_OPT="$STATE_DIR/$SF_NAME.state"
    SF_TMP="$VOLATILE_DIR/$SF_NAME.state"

    # The newer copy wins: policy reconcile publishes DIRECT_OK on USB.
    if [ -f "$SF_TMP" ] &&
       { [ ! -f "$SF_OPT" ] || [ "$SF_TMP" -nt "$SF_OPT" ]; }; then
        SF=$SF_TMP
    else
        SF=$SF_OPT
    fi
}


# Sets ST_STATUS and ST_LAST from the state of a domain (empty when none).
read_state()
{
    ST_STATUS=""
    ST_LAST=""

    state_path "$1"
    [ -f "$SF" ] || return 1

    while IFS='=' read -r K V; do
        case "$K" in
            STATUS) ST_STATUS=$V ;;
            LAST_CHECK) ST_LAST=$V ;;
        esac
    done < "$SF"

    return 0
}


# save_state HOST STATUS: 0 only when the new record is written, published under its read name
# and read back as the authoritative copy (P0-3). AUTO_VPN|BROKEN|ADAPTIVE_* go to USB, the rest
# to RAM; read_state takes the newer of the two (-nt, one-second and on USB coarser resolution),
# so the other copy must be gone before the new one is visible - else an equal-second USB copy
# would still win. The other copy is first renamed aside (same directory: atomic) and given back
# if the new one cannot be published: a failed write, rename or move never loses the previous
# record. 1: nothing changed for the reader (the reason in the event log, no success line).
save_state()
{
    H="$1"
    STATUS="$2"

    state_path "$H"

    case "$STATUS" in
        AUTO_VPN|BROKEN|ADAPTIVE_*)
            STATE=$SF_OPT
            OTHER=$SF_TMP
            ;;
        *)
            STATE=$SF_TMP
            OTHER=$SF_OPT
            ;;
    esac

    TMP="${STATE}.tmp.$$"
    SS_NOW=${QNOW:-$(date +%s)}
    SS_ASIDE=

    if ! {
        echo "HOST=$H"
        echo "STATUS=$STATUS"
        echo "LAST_CHECK=$SS_NOW"
    } 2>/dev/null > "$TMP" || [ "$(sed -n 's/^STATUS=//p' "$TMP" 2>/dev/null)" != "$STATUS" ]; then
        rm -f "$TMP"
        state_save_fail "$H" "$STATUS" write
        return 1
    fi

    if [ -e "$OTHER" ] || [ -L "$OTHER" ]; then
        SS_ASIDE="${OTHER}.prev.$$"
        if ! mv -f "$OTHER" "$SS_ASIDE" 2>/dev/null; then
            rm -f "$TMP"
            state_save_fail "$H" "$STATUS" other
            return 1
        fi
    fi

    if ! mv -f "$TMP" "$STATE" 2>/dev/null; then
        rm -f "$TMP"
        # Give the previous record back under its read name.
        [ -z "$SS_ASIDE" ] || mv -f "$SS_ASIDE" "$OTHER" 2>/dev/null
        state_save_fail "$H" "$STATUS" publish
        return 1
    fi
    [ -z "$SS_ASIDE" ] || rm -f "$SS_ASIDE"

    # Readback: the copy a reader takes now must be this record (a concurrent writer may differ).
    read_state "$H" && [ "$ST_STATUS" = "$STATUS" ] && [ "$ST_LAST" = "$SS_NOW" ] || {
        state_save_fail "$H" "$STATUS" readback
        return 1
    }
    rm -f "$VOLATILE_DIR/$SF_NAME.unknown" 2>/dev/null
    return 0
}

state_save_fail()
{
    echo "$(date '+%Y-%m-%d %H:%M:%S')|STATE_SAVE_FAIL|$1|status=$2|step=$3" >> "$EVENT_LOG"
}

# state_recover: at start, a record renamed aside by a save_state that was killed between its
# two renames (*.state.prev.PID, only save_state makes them) is given back when neither copy of
# that domain exists; otherwise it is an obsolete copy and goes. Nothing else is touched.
state_recover()
{
    for SR_F in "$STATE_DIR"/*.state.prev.* "$VOLATILE_DIR"/*.state.prev.*; do
        [ -f "$SR_F" ] || continue
        SR_BASE=${SR_F%.prev.*}
        SR_NAME=${SR_BASE##*/}
        if [ ! -e "$STATE_DIR/$SR_NAME" ] && [ ! -e "$VOLATILE_DIR/$SR_NAME" ]; then
            mv -f "$SR_F" "$SR_BASE" 2>/dev/null &&
                echo "$(date '+%Y-%m-%d %H:%M:%S')|STATE_RECOVERED|$SR_NAME" >> "$EVENT_LOG"
        else
            rm -f "$SR_F"
        fi
    done
}


regular_cooldown()
{
    H="$1"

    # PREV_STATUS: the last result, so that only changes reach the event log.
    read_state "$H" || { PREV_STATUS=""; return 1; }
    PREV_STATUS=$ST_STATUS
    STATUS=$ST_STATUS
    LAST=$ST_LAST

    case "$LAST" in
        ''|*[!0-9]*) return 1 ;;
    esac

    NOW=${QNOW:-$(date +%s)}
    AGE=$((NOW - LAST))

    case "$STATUS" in

        DIRECT_OK)
            [ "$AGE" -lt "$DIRECT_COOLDOWN" ] &&
                return 0
            ;;

        AGH_BLOCKED|NO_IPV4|ISP_FAIL_WG_FAIL|ISP_FAIL_WG_UNSTABLE|ISP_FAIL_ALT_OK)
            [ "$AGE" -lt "$FAIL_COOLDOWN" ] &&
                return 0
            ;;

    esac

    return 1
}


adaptive_due()
{
    H="$1"

    read_state "$H" || return 0
    LAST=$ST_LAST

    case "$LAST" in
        ''|*[!0-9]*) return 0 ;;
    esac

    NOW=${QNOW:-$(date +%s)}
    AGE=$((NOW - LAST))

    [ "$AGE" -ge "$ADAPTIVE_RECHECK" ]
}


# ------------------------------------------------------------
# DNS / NETWORK TEST
# ------------------------------------------------------------

agh_blocked()
{
    H="$1"

    OUT=$(nslookup "$H" $VWARD_DNS_SERVER 2>&1)

    echo "$OUT" |
    grep -qE 'Address [0-9]+: (0\.0\.0\.0|::)$'
}


resolve_ipv4()
{
    /opt/bin/vward-route-resolve4.sh "$1" 2>/dev/null |
    awk '
        /^Address [0-9]+:/ &&
        $3 ~ /^[0-9]+\./ {
            ip=$3
        }

        END {
            print ip
        }
    '
}


# tls_broken: curl crashed on HTTPS within the hour. tls_crash RC: RC is such a crash (a signal
# of curl's own fault, not a stop from outside or a closed pipe),
# noted for an hour (the device profile's vward_fetch reads the same note).
tls_broken()
{
    [ -n "$(find "${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}" -mmin -60 2>/dev/null)" ]
}

tls_crash()
{
    case "$1" in 132|134|135|136|138|139) ;; *) return 1 ;; esac
    printf '' > "${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}" 2>/dev/null
    return 0
}


# probe HOST IFACE IP: 0 SUCCESS - the site answered (any HTTP answer but 451); 1 NETWORK_FAIL -
# the check ran and gave no usable answer (no connection, time limit, TLS error, 451); 2
# UNKNOWN_NOT_EXECUTED - the check did not run (curl broken within the hour, the shared HTTPS turn
# not given) or its end says nothing about the site (curl's own crash, a stop from outside, no
# curl). Only 0 and 1 are results; 2 must never become a failure state or a route.
# P_EXEC yes|no, P_CLASS SUCCESS|NETWORK_FAIL|UNKNOWN, P_WHY (for 2), P_RC/P_CODE/P_TIME.
probe()
{
    H="$1"
    IFACE="$2"
    IP="$3"
    P_EXEC=no P_CLASS=UNKNOWN P_WHY='' P_RC=- P_CODE=000 P_TIME=-

    # curl crashed on HTTPS within the hour (Entware's OpenSSL 3.5.5 on some MIPS routers):
    # «could not check», and no crash again. Every decision here needs a check that passed.
    # Not known to work yet: one agent tries curl first, the others wait (vward_tls_take).
    if tls_broken; then
        P_WHY=tls_broken
        return 2
    fi
    if command -v vward_tls_take >/dev/null 2>&1 && ! vward_tls_take; then
        P_WHY=tls_turn
        return 2
    fi

    OUT=$(
        curl --http1.1 -4 --no-insecure \
            --noproxy '*' \
            --interface "$IFACE" \
            --resolve "$H:443:$IP" \
            --connect-timeout "$CONNECT_TIMEOUT" \
            --max-time "$MAX_TIME" \
            -A "Mozilla/5.0" \
            -sS \
            -o /dev/null \
            -w '%{http_code}|%{time_total}' \
            "https://$H/" 2>/dev/null
    )

    P_RC=$?
    P_EXEC=yes
    P_CODE=${OUT%%|*}
    P_TIME=${OUT#*|}
    ! command -v vward_tls_done >/dev/null 2>&1 || vward_tls_done "$P_RC"
    tls_crash "$P_RC"

    [ -z "$P_CODE" ] && P_CODE="000"
    [ -z "$P_TIME" ] && P_TIME="-"
    case "$P_CODE" in [0-9][0-9][0-9]) ;; *) P_CODE=000 ;; esac

    if ! probe_ran "$P_RC"; then
        case "$P_RC" in 51|60) P_WHY=tls_verification ;; *) P_WHY=curl_rc ;; esac
        return 2
    fi

    # Любой реальный HTTP-ответ означает доступность сети.
    # 451 отдельно считаем подозрительным блоком.
    if [ "$P_RC" -eq 0 ] && [ "$P_CODE" != "000" ] && [ "$P_CODE" != "451" ]; then
        P_CLASS=SUCCESS
        return 0
    fi
    P_CLASS=NETWORK_FAIL
    return 1
}

# probe_ran RC: curl's exit code is a result about the network (0, or curl's own error code for
# the connection: 6, 7, 28 time limit, 35 TLS, 52 empty reply, 56...). Not one:
# 2 (init), 27 (memory), 43 (internal), 51/60 (certificate verification), 126/127 (no curl) and 128 and up (killed by a signal:
# 132-139 its own crash, 137/143 a stop from outside, 141 a closed pipe).
probe_ran()
{
    case "$1" in
        ''|*[!0-9]*|2|27|43|51|60|126|127) return 1 ;;
    esac
    [ "$1" -lt 128 ]
}

# unknown_recent HOST: the last check of HOST could not tell less than UNKNOWN_COOLDOWN ago.
unknown_recent()
{
    state_path "$1"
    UR_LAST=
    [ -f "$VOLATILE_DIR/$SF_NAME.unknown" ] &&
        read -r UR_LAST _ 2>/dev/null < "$VOLATILE_DIR/$SF_NAME.unknown"
    case "$UR_LAST" in ''|*[!0-9]*) return 1 ;; esac
    [ $((${QNOW:-$(date +%s)} - UR_LAST)) -lt "$UNKNOWN_COOLDOWN" ]
}

# probe_unknown HOST STAGE: the check could not tell. Nothing is saved: the last trusted state
# (DIRECT_OK, AUTO_VPN, BROKEN...) and every route stay as they are. A RAM note (not a state)
# holds the next check back for UNKNOWN_COOLDOWN; one line per note in the event log.
probe_unknown()
{
    state_path "$1"
    printf '%s %s\n' "${QNOW:-$(date +%s)}" "$2" > "$VOLATILE_DIR/$SF_NAME.unknown" 2>/dev/null
    echo "$(date '+%Y-%m-%d %H:%M:%S')|PROBE_UNKNOWN|$1|stage=$2|class=$P_CLASS|executed=$P_EXEC|why=$P_WHY|rc=$P_RC|http=$P_CODE" >> "$EVENT_LOG"
}


# alt_tunnel HOST IP: another tunnel of the router that answers (the tunnel quality samples)
# and opens HOST twice; its name. Several tunnels: a site blocked through VWARD's tunnel may
# open through another one - the Panel says which (a list of that tunnel takes it).
alt_tunnel()
{
    [ -x "$QUALITY" ] || return 1
    for AT in $("$QUALITY" summary 2>/dev/null | awk -F '\t' -v w="$WG" '$2 != w && $5 >= 2 && $3 < 100 {print $1 ":" $2}'); do
        AT_NAME=${AT%%:*} AT_DEV=${AT#*:}
        vward_valid_ifname "$AT_DEV" 2>/dev/null || continue
        probe "$1" "$AT_DEV" "$2" || continue
        sleep 1
        probe "$1" "$AT_DEV" "$2" || continue
        echo "$AT_NAME"
        return 0
    done
    return 1
}


# ------------------------------------------------------------
# CHANGE LOCK
# ------------------------------------------------------------

change_lock()
{
    N=0
    while ! vward_lock_take "$CHANGE_LOCK"; do
        N=$((N+1))
        [ "$N" -lt 10 ] || return 1
        sleep 1
    done
    return 0
}


change_unlock()
{
    vward_lock_release "$CHANGE_LOCK"
}


# ------------------------------------------------------------
# ------------------------------------------------------------
# AUTHORITATIVE ADAPTIVE PERSISTENCE
# ------------------------------------------------------------

persist_sync_cache()
{
    if [ -e "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ] ||
       [ -L "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ]; then
        vward_routing_scope_gate auto AdaptiveAuto || return 75
    fi
    TMPP="${PERSIST}.new.$$"

    grep -v '^[[:space:]]*$' "$ADAPTIVE" 2>/dev/null |
    tr '[:upper:]' '[:lower:]' |
    sort -u > "$TMPP"

    if mv "$TMPP" "$PERSIST"; then
        return 0
    fi

    rm -f "$TMPP"
    return 1
}


# A name Keenetic takes in "object-group fqdn ... include": lower-case letters,
# digits, dots and inner hyphens, no empty label, at most 253 characters.
# Anything else is refused by the router ("argument parse error").
valid_fqdn()
{
    case "$1" in
        ''|*[!a-z0-9.-]*|.*|*.|*..*|-*|*-|*-.*|*.-*) return 1 ;;
    esac
    [ "${#1}" -le 253 ]
}

# restore_time_up: the restore has had its seconds (no clock: never).
restore_time_up()
{
    case "$RS_T0" in ''|*[!0-9]*) return 1 ;; esac
    RS_NOW=
    read -r RS_NOW _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    RS_NOW=${RS_NOW%%.*}
    case "$RS_NOW" in ''|*[!0-9]*) return 1 ;; esac
    [ $((RS_NOW - RS_T0)) -ge "$RS_MAX" ]
}

# ru_clean_files LIST: the names of LIST out of the saved AdaptiveAuto list and its cache (each
# written to a temporary file and moved over, a failed write leaves the file as it was), and their
# state files gone.
ru_clean_files()
{
    for rc_f in "$PERSIST" "$ADAPTIVE"; do
        [ -n "$rc_f" ] && [ -s "$rc_f" ] || continue
        awk -v rf="$1" 'BEGIN {while ((getline l < rf) > 0) ru[l] = 1} !(tolower($0) in ru)' "$rc_f" > "$rc_f.ru.$$" 2>/dev/null &&
            mv -f "$rc_f.ru.$$" "$rc_f" 2>/dev/null || rm -f "$rc_f.ru.$$" 2>/dev/null
    done
    while IFS= read -r rc_h; do
        [ -n "$rc_h" ] || continue
        state_path "$rc_h"
        rm -f "$SF_OPT" "$SF_TMP" 2>/dev/null
    done < "$1"
}

restore_adaptive_from_persist()
{
    if [ ! -f "$PERSIST" ]; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_MISSING_START" \
            >> "$EVENT_LOG"
        return 1
    fi

    change_lock || {
        echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_LOCK_FAIL" \
            >> "$EVENT_LOG"
        return 1
    }

    if [ -e "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ] ||
       [ -L "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ]; then
        vward_routing_scope_gate auto AdaptiveAuto || { change_unlock;return 75; }
    fi

    # A run killed during a restore (S91's start wait, a TERM) left its files: one engine at a time.
    rm -f /tmp/vward-route-restore-* 2>/dev/null
    CFG="/tmp/vward-route-restore-cfg.$$"
    CUR="/tmp/vward-route-restore-cur.$$"
    WANT="/tmp/vward-route-restore-want.$$"
    DEL="/tmp/vward-route-restore-del.$$"
    ADD="/tmp/vward-route-restore-add.$$"

    # The shared copy (at most VWARD_KEENETIC_AGE old; a write by this engine drops it): the refresh
    # and the AGH prune that follow at the start reuse this one read instead of asking again.
    # Viva 31.10: two direct reads of 5-13 s each before the capture started, S91 waits 12 s.
    if ! shared_config > "$CFG" ||
       [ ! -s "$CFG" ]; then

        rm -f "$CFG" "$CUR" "$WANT"
        change_unlock

        echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_CONFIG_FAIL" \
            >> "$EVENT_LOG"

        return 1
    fi

    sed -n '/^object-group fqdn AdaptiveAuto/,/^!/p' "$CFG" |
    sed -n 's/^[[:space:]]*include[[:space:]][[:space:]]*//p' |
    tr '[:upper:]' '[:lower:]' |
    sort -u > "$CUR"

    grep -v '^[[:space:]]*$' "$PERSIST" |
    tr '[:upper:]' '[:lower:]' |
    sort -u > "$WANT"

    # Russian zones never go through the VPN (01.11: api.ozon.ru, *.wb.ru, *.wildberries.ru,
    # magnit.ru ... kept in the saved list from versions before ru_zone, put back at every start,
    # and never taken out: the reconciler needs a direct check that passes, and the direct checks
    # failed). They are left out of what is restored, so the restore takes them out of the group.
    # The saved list is copied once before (adaptive-persist.ru-backup.txt), the names taken out
    # are kept in adaptive-ru-removed.txt. Undo: VWARD_ADAPTIVE_RU=1 in device.conf, the backup
    # back as adaptive-persist.txt, then S91vward-route-engine restart.
    if [ "${VWARD_ADAPTIVE_RU:-0}" != 1 ]; then
        printf '' > "$WANT.ru" 2>/dev/null
        while IFS= read -r H; do
            if ru_zone "$H"; then echo "$H" >> "$WANT.ru"; else echo "$H"; fi
        done < "$WANT" > "$WANT.keep" && mv -f "$WANT.keep" "$WANT"
        if [ -s "$WANT.ru" ]; then
            [ -s "$RU_BACKUP" ] || cp -p "$PERSIST" "$RU_BACKUP" 2>/dev/null
            # Not «grep -v -f»: BusyBox prints nothing with an empty pattern file.
            awk -v rf="$RU_REMOVED" 'BEGIN {while ((getline l < rf) > 0) seen[l] = 1} !($0 in seen)' \
                "$WANT.ru" > "$WANT.new" 2>/dev/null && cat "$WANT.new" >> "$RU_REMOVED" 2>/dev/null
            rm -f "$WANT.new"
            echo "$(date '+%Y-%m-%d %H:%M:%S')|ADAPTIVE_RU_OUT|n=$(wc -l < "$WANT.ru" | tr -d ' ')|$(head -n 12 "$WANT.ru" | tr '\n' ' ' | cut -c1-200)" \
                >> "$EVENT_LOG"
            # The saved list and the cache without them, their VPN states gone (owner 02.11: after a
            # manual removal in Keenetic they stayed in adaptive-persist.txt as BROKEN/AUTO_VPN and
            # could come back at a start). The copy above keeps them for the undo.
            ru_clean_files "$WANT.ru"
        fi
        rm -f "$WANT.ru"
    fi

    # Both differences in one pass (fix.34: a grep for each name, thousands of names, took longer
    # than S91's start wait and the engine was killed every minute - CI #726). Keenetic takes 300
    # names in a group: no more is sent than there is room for after the removals.
    awk -v del="$DEL" -v add="$ADD" -v max="${VWARD_ADAPTIVE_MAX:-300}" '
        FILENAME == ARGV[1] {cur[$0] = 1; n++; next}
        $0 != "" {want[$0] = 1; if (!($0 in cur)) new[++k] = $0}
        END {
            printf "" > del; printf "" > add
            for (h in cur) if (h != "" && !(h in want)) {print h > del; n--}
            for (i = 1; i <= k; i++) if (n < max) {print new[i] > add; n++} else over++
            print over + 0
        }' "$CUR" "$WANT" > "$CFG.over" 2>/dev/null || printf '0\n' > "$CFG.over"
    OVER=$(cat "$CFG.over" 2>/dev/null); OVER=${OVER:-0}

    RC=0
    ADDED=0
    REMOVED=0
    SKIPPED=0
    FAILS=0
    LEFT=0
    # S91 waits 12 s for the engine to be up: the restore stops after VWARD_RESTORE_SECONDS (a
    # Keenetic call is 0.05-1 s; 300 of them would have the engine killed at every start). The
    # names left are counted; a name of them a device asks again is checked and added as usual.
    RS_T0=
    read -r RS_T0 _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    RS_T0=${RS_T0%%.*}
    RS_MAX=${VWARD_RESTORE_SECONDS:-8}

    while IFS= read -r H; do
        [ -n "$H" ] || continue
        # A name Keenetic would not parse is not sent (1.11 17:12: «argument parse error» three
        # times within the engine's restart; the removals were neither checked nor journaled).
        if ! valid_fqdn "$H"; then
            SKIPPED=$((SKIPPED + 1))
            echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_SKIP_INVALID|$(printf '%s' "$H" | tr -c 'A-Za-z0-9._*-' '?' | cut -c1-80)" >> "$EVENT_LOG"
            continue
        fi
        restore_time_up && { LEFT=$((LEFT + 1)); continue; }
        if OUT=$(ndmc -c "no object-group fqdn $GROUP include $H" 2>&1) &&
           ! printf '%s\n' "$OUT" | grep -qi 'error'; then
            REMOVED=$((REMOVED + 1))
        else
            RC=1
            FAILS=$((FAILS + 1))
            [ "$FAILS" -gt 3 ] ||
                echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_FAIL|no include $H|$(printf '%s' "$OUT" | tr '\n|' '  ' | cut -c1-160)" \
                    >> "$EVENT_LOG"
        fi
    done < "$DEL"

    while IFS= read -r H; do
        [ -n "$H" ] || continue
        # A saved name the router would refuse is not sent at all.
        if ! valid_fqdn "$H"; then
            SKIPPED=$((SKIPPED + 1))
            continue
        fi
        restore_time_up && { LEFT=$((LEFT + 1)); continue; }
        if OUT=$(ndmc -c "object-group fqdn $GROUP include $H" 2>&1); then
            case "$OUT" in
                # The group is full after all (names added by hand meanwhile): no more is sent.
                *"too many elements"*) printf '' > "$ADAPTIVE_FULL" 2>/dev/null; RC=1; FAILS=$((FAILS + 1)); break ;;
            esac
            ADDED=$((ADDED + 1))
        else
            RC=1
            FAILS=$((FAILS + 1))
            # The router's own words for the first few, to know why.
            [ "$FAILS" -gt 3 ] ||
                echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_FAIL|$H|$(printf '%s' "$OUT" | tr '\n|' '  ' | cut -c1-160)" \
                    >> "$EVENT_LOG"
            case "$OUT" in *"too many elements"*) printf '' > "$ADAPTIVE_FULL" 2>/dev/null; break ;; esac
        fi
    done < "$ADD"

    rm -f "$CFG" "$CFG.over" "$CUR" "$WANT" "$DEL" "$ADD"
    [ "$LEFT" -eq 0 ] || RC=1

    # The sets are rebuilt at once only when the restore changed the group; an unchanged one needs no
    # second read of the whole configuration (its ndmc writes dropped the shared copy anyway).
    [ $((ADDED + REMOVED)) -eq 0 ] || echo 0 > "$REFRESH_TS"

    change_unlock

    if [ "$RC" -eq 0 ]; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_OK|added=$ADDED|removed=$REMOVED|skipped=$SKIPPED|over_limit=$OVER|left=$LEFT|ru_allowed=${VWARD_ADAPTIVE_RU:-0}" \
            >> "$EVENT_LOG"
    else
        echo "$(date '+%Y-%m-%d %H:%M:%S')|PERSIST_RESTORE_PARTIAL|added=$ADDED|removed=$REMOVED|skipped=$SKIPPED|failed=$FAILS|over_limit=$OVER|left=$LEFT|ru_allowed=${VWARD_ADAPTIVE_RU:-0}" \
            >> "$EVENT_LOG"
    fi

    return "$RC"
}

# ADD TO VPN
# ------------------------------------------------------------

# Keenetic takes at most 300 names in a group («too many elements»). Full: no new name is tried
# for an hour (Viva 15.10: refused every 10-30 s, a Keenetic session each time).
ADAPTIVE_FULL="${VWARD_ADAPTIVE_FULL_FLAG:-$STATE_DIR/adaptive.full}"
ADAPTIVE_FULL_MIN=${VWARD_ADAPTIVE_FULL_MIN:-60}

# ru_zone NAME: Russian zones and services never need the VPN; a direct check of theirs that
# failed is a passing fault (Viva 15.10: 110 of AdaptiveAuto's 300 - *.ru, yandex.net, vk.com).
# VWARD_ADAPTIVE_RU=1 lets them in.
ru_zone()
{
    [ "${VWARD_ADAPTIVE_RU:-0}" != 1 ] || return 1
    case "$1" in
        ru|*.ru|xn--p1ai|*.xn--p1ai|yandex.net|*.yandex.net|yandex.com|*.yandex.com|yastatic.net|*.yastatic.net|\
        vk.com|*.vk.com|vk.me|*.vk.me|userapi.com|*.userapi.com|mycdn.me|*.mycdn.me|avito.st|*.avito.st) return 0 ;;
    esac
    return 1
}

# router_own NAME: the router's own services (KeenDNS remote access and the SSTP server through
# the cloud, Keenetic's cloud and updates, both brands) stay on the provider (owner 12.11.2026).
router_own()
{
    case "$1" in
        keenetic.pro|*.keenetic.pro|keenetic.link|*.keenetic.link|keenetic.name|*.keenetic.name|keenetic.io|*.keenetic.io|\
        keenetic.net|*.keenetic.net|keenetic.com|*.keenetic.com|netcraze.pro|*.netcraze.pro|netcraze.link|*.netcraze.link|\
        netcraze.name|*.netcraze.name|netcraze.io|*.netcraze.io|netcraze.net|*.netcraze.net|netcraze.com|*.netcraze.com) return 0 ;;
    esac
    return 1
}

add_adaptive()
{
    H="$1"

    if [ -e "$ADAPTIVE_DISABLED" ]; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_SKIP_ADAPTIVE_OFF|$H" >> "$EVENT_LOG"
        return 0
    fi

    if ru_zone "$H"; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_SKIP_RU_ZONE|$H" >> "$EVENT_LOG"
        return 0
    fi
    if router_own "$H"; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_SKIP_ROUTER_OWN|$H" >> "$EVENT_LOG"
        return 0
    fi

    # Full within the hour: nothing is tried (the hour is up: one try tells).
    [ -z "$(find "$ADAPTIVE_FULL" -mmin "-$ADAPTIVE_FULL_MIN" 2>/dev/null)" ] || return 0

    change_lock || return 1
    if [ -e "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ] ||
       [ -L "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ]; then
        vward_routing_scope_gate auto AdaptiveAuto || { change_unlock;return 75; }
    fi
    # FINAL_GUARD_V4_ADD
    echo 0 > "$REFRESH_TS"
    refresh_sets

    if is_manual_known "$H" || parent_list_match "$H" "$MANUAL" || \
       is_special "$H" || parent_list_match "$H" "/opt/etc/vward/route-engine/skip-domains.conf" || \
       is_adaptive "$H"; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_ABORT_STATE|$H" >> "$EVENT_LOG"
        change_unlock
        return 0
    fi

    if agh_blocked "$H"; then
        save_state "$H" "AGH_BLOCKED" || { change_unlock; return 1; }
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_ABORT_AGH|$H" >> "$EVENT_LOG"
        change_unlock
        return 0
    fi

    GIP=$(resolve_ipv4 "$H")

    if [ -z "$GIP" ]; then
        change_unlock
        return 0
    fi

    probe "$H" "$WAN" "$GIP"; PRB=$?
    if [ "$PRB" = 0 ]; then
        save_state "$H" "DIRECT_OK" || { change_unlock; return 1; }
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_ABORT_DIRECT_RECOVERED|$H" >> "$EVENT_LOG"
        change_unlock
        return 0
    fi
    if [ "$PRB" != 1 ]; then
        probe_unknown "$H" add-direct
        change_unlock
        return 0
    fi

    DIRECT_RC=$P_RC
    DIRECT_CODE=$P_CODE
    DIRECT_TIME=$P_TIME

    # The direct check failed: does the direct check work at all (01.11: ok 4 of 482, Russian shops
    # «broken»)? If the control sites fail too, nothing is proven about this site: no VPN for it.
    ISPC=0
    ! command -v vward_isp_control >/dev/null 2>&1 || { vward_isp_control; ISPC=$?; }
    if [ "$ISPC" = 1 ]; then
        save_state "$H" "ISP_PROBE_UNRELIABLE" || { change_unlock; return 1; }
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_ABORT_ISP_UNRELIABLE|$H|direct_rc=$DIRECT_RC|direct_http=$DIRECT_CODE" >> "$EVENT_LOG"
        change_unlock
        return 0
    fi
    # The control sites could not be checked (2): the direct failure proves nothing yet.
    if [ "$ISPC" != 0 ]; then
        P_EXEC=no P_WHY=isp_control P_RC=- P_CODE=000
        probe_unknown "$H" add-isp-control
        change_unlock
        return 0
    fi

    probe "$H" "$WG" "$GIP"; PRB=$?
    if [ "$PRB" = 1 ]; then
        save_state "$H" "ISP_FAIL_WG_FAIL" || { change_unlock; return 1; }
        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_ABORT_WG_FAIL|$H" >> "$EVENT_LOG"
        change_unlock
        return 0
    fi
    if [ "$PRB" != 0 ]; then
        probe_unknown "$H" add-vpn
        change_unlock
        return 0
    fi

    VPN_RC=$P_RC
    VPN_CODE=$P_CODE
    VPN_TIME=$P_TIME

    OUT=$(ndmc -c "object-group fqdn $GROUP include $H" 2>&1)
    RC=$?
    # Keenetic may answer «too many elements» without an error code: the name is not in.
    case "$OUT" in
        *"too many elements"*)
            [ -n "$(find "$ADAPTIVE_FULL" -mmin "-$((ADAPTIVE_FULL_MIN * 2))" 2>/dev/null)" ] || {
                command -v vward_note >/dev/null 2>&1 &&
                    vward_note warn "AdaptiveAuto полон" "Keenetic принимает в группу не больше 300 доменов. Новые сайты не добавляются час; уберите ненужные в «Маршруты» - AdaptiveAuto." routes
            }
            printf '' > "$ADAPTIVE_FULL" 2>/dev/null
            echo "$(date '+%Y-%m-%d %H:%M:%S')|ADAPTIVE_FULL|$H|$GROUP|no new name for $ADAPTIVE_FULL_MIN min" >> "$EVENT_LOG"
            change_unlock
            return 0 ;;
    esac

    if [ "$RC" -eq 0 ]; then


        echo "$H" >> "$ADAPTIVE"
        sort -u "$ADAPTIVE" -o "$ADAPTIVE"

        persist_sync_cache

        echo 0 > "$REFRESH_TS"

        SS_OK=1; save_state "$H" "AUTO_VPN" || SS_OK=0

        # Помогаем Keenetic сразу наполнить runtime FQDN IP.
        nslookup "$H" $VWARD_DNS_SERVER >/dev/null 2>&1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|AUTO_VPN|$H|$GROUP|reason=DIRECT_UNAVAILABLE_VPN_OK|ip=$GIP|dns=IPV4_OK|adguard=NOT_BLOCKED|direct_rc=$DIRECT_RC|direct_http=$DIRECT_CODE|direct_time=$DIRECT_TIME|vpn_rc=$VPN_RC|vpn_http=$VPN_CODE|vpn_time=$VPN_TIME" \
            >> "$EVENT_LOG"

        # The route is in (ndmc answered 0); without its saved record this is no success.
        [ "$SS_OK" = 1 ] || { change_unlock; return 1; }
        echo "AUTO_VPN: $H"

        change_unlock
        return 0
    fi

    echo "$(date '+%Y-%m-%d %H:%M:%S')|ADD_ERROR|$H|rc=$RC|$OUT" \
        >> "$EVENT_LOG"

    change_unlock
    return 1
}


# ------------------------------------------------------------
# REMOVE FROM VPN -> DIRECT
# ------------------------------------------------------------

remove_adaptive()
{
    H="$1"

    # Removal from AdaptiveAuto is owned exclusively by
    # vward-route-reconciler.sh with 3-step hysteresis.
    return 0
}


# ------------------------------------------------------------
# DOMAIN ALREADY IN ADAPTIVEAUTO
# ------------------------------------------------------------

handle_adaptive()
{
    HOST="$1"

    adaptive_due "$HOST" || return
    unknown_recent "$HOST" && return

    echo "$(date '+%Y-%m-%d %H:%M:%S')|RECHECK_ADAPTIVE|$HOST" \
        >> "$EVENT_LOG"

    if agh_blocked "$HOST"; then

        save_state "$HOST" "ADAPTIVE_AGH_BLOCKED" || return 1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADAPTIVE_AGH_BLOCKED|$HOST" \
            >> "$EVENT_LOG"

        return
    fi

    IP=$(resolve_ipv4 "$HOST")

    if [ -z "$IP" ]; then

        save_state "$HOST" "ADAPTIVE_NO_IPV4" || return 1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|ADAPTIVE_NO_IPV4|$HOST" \
            >> "$EVENT_LOG"

        return
    fi


    # ISP success №1
    probe "$HOST" "$WAN" "$IP"; PRB=$?
    if [ "$PRB" = 0 ]; then

        sleep 1

        # ISP success №2
        probe "$HOST" "$WAN" "$IP"; PRB=$?
        if [ "$PRB" = 0 ]; then

            remove_adaptive "$HOST"
            return
        fi
        [ "$PRB" = 1 ] || { probe_unknown "$HOST" adaptive-direct; return; }

        save_state "$HOST" "ADAPTIVE_DIRECT_UNSTABLE" || return 1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|DIRECT_UNSTABLE|$HOST" \
            >> "$EVENT_LOG"

        return
    fi


    [ "$PRB" = 1 ] || { probe_unknown "$HOST" adaptive-direct; return; }

    # ISP не работает -> проверяем текущий VPN.
    probe "$HOST" "$WG" "$IP"; PRB=$?
    if [ "$PRB" = 0 ]; then

        save_state "$HOST" "AUTO_VPN" || return 1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|VPN_OK|$HOST" \
            >> "$EVENT_LOG"

        return
    fi
    [ "$PRB" = 1 ] || { probe_unknown "$HOST" adaptive-vpn; return; }

    sleep 1

    probe "$HOST" "$WG" "$IP"; PRB=$?
    if [ "$PRB" = 0 ]; then

        save_state "$HOST" "AUTO_VPN" || return 1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|VPN_OK_RETRY|$HOST" \
            >> "$EVENT_LOG"

        return
    fi


    [ "$PRB" = 1 ] || { probe_unknown "$HOST" adaptive-vpn; return; }

    # Не работает ни ISP, ни VPN.
    # Ничего не удаляем: просто отмечаем.
    save_state "$HOST" "BROKEN" || return 1

    echo "$(date '+%Y-%m-%d %H:%M:%S')|BROKEN_ISP_AND_VPN|$HOST" \
        >> "$EVENT_LOG"
}


# ------------------------------------------------------------
# NEW / UNKNOWN DOMAIN
# ------------------------------------------------------------

# Logs a check result only when it differs from the previous one: a domain
# that stays DIRECT_OK is re-checked every minute and would flood the log.
event_result()
{
    [ "$1" = "$PREV_STATUS" ] && return 0

    echo "$(date '+%Y-%m-%d %H:%M:%S')|$2" >> "$EVENT_LOG"
}


handle_new()
{
    HOST="$1"

    regular_cooldown "$HOST" && return
    unknown_recent "$HOST" && return


    if agh_blocked "$HOST"; then

        save_state "$HOST" "AGH_BLOCKED" || return 1

        event_result AGH_BLOCKED "AGH_BLOCKED|$HOST"

        return
    fi


    IP=$(resolve_ipv4 "$HOST")

    if [ -z "$IP" ]; then

        save_state "$HOST" "NO_IPV4" || return 1

        event_result NO_IPV4 "NO_IPV4|$HOST"

        return
    fi


    # ISP работает -> DIRECT.
    probe "$HOST" "$WAN" "$IP"; PRB=$?
    if [ "$PRB" = 0 ]; then

        save_state "$HOST" "DIRECT_OK" || return 1

        event_result DIRECT_OK "DIRECT_OK|$HOST|$P_CODE|$P_TIME"

        return
    fi
    # Could not tell: no failure state, no route; the last trusted state stays.
    [ "$PRB" = 1 ] || { probe_unknown "$HOST" direct; return; }


    # Подтверждаем ISP FAIL второй раз.
    sleep 1

    probe "$HOST" "$WAN" "$IP"; PRB=$?
    if [ "$PRB" = 0 ]; then

        save_state "$HOST" "DIRECT_OK" || return 1

        event_result DIRECT_OK "DIRECT_OK_RETRY|$HOST|$P_CODE|$P_TIME"

        return
    fi
    [ "$PRB" = 1 ] || { probe_unknown "$HOST" direct-retry; return; }


    # ISP FAIL x2. Проверяем WG.
    probe "$HOST" "$WG" "$IP"; PRB=$?
    [ "$PRB" != 2 ] || { probe_unknown "$HOST" vpn; return; }
    if [ "$PRB" != 0 ]; then

        if ALT=$(alt_tunnel "$HOST" "$IP"); then
            save_state "$HOST" "ISP_FAIL_ALT_OK" || return 1
            event_result ISP_FAIL_ALT_OK "ISP_FAIL_ALT_OK|$HOST|tunnel=$ALT"
            return
        fi

        save_state "$HOST" "ISP_FAIL_WG_FAIL" || return 1

        event_result ISP_FAIL_WG_FAIL "ISP_FAIL_WG_FAIL|$HOST"

        return
    fi


    # Подтверждаем WG второй раз.
    sleep 1

    probe "$HOST" "$WG" "$IP"; PRB=$?
    [ "$PRB" != 2 ] || { probe_unknown "$HOST" vpn-retry; return; }
    if [ "$PRB" != 0 ]; then

        save_state "$HOST" "ISP_FAIL_WG_UNSTABLE" || return 1

        event_result ISP_FAIL_WG_UNSTABLE "ISP_FAIL_WG_UNSTABLE|$HOST"

        return
    fi


    # ISP FAIL x2 + WG OK x2.
    add_adaptive "$HOST"
}


# ------------------------------------------------------------
# EVENT
# ------------------------------------------------------------

parent_list_match()
{
    H="$1"
    FILE="$2"

    [ -s "$FILE" ] || return 1

    awk -v h="$H" '
    {
        d=tolower($0)
        gsub(/^[ \t]+|[ \t]+$/, "", d)

        if (d=="" || substr(d,1,1)=="#")
            next

        sub(/^\\*\\./, "", d)

        if (h==d ||
           (length(h)>length(d) &&
            substr(h,length(h)-length(d))=="." d)) {
            found=1
            exit
        }
    }

    END {
        exit found ? 0 : 1
    }
    ' "$FILE"
}

# classify_host HOST: one pass over every list a DNS name is checked against.
# A process per list per name was the engine's main CPU cost on the router.
# Prints "W <group>" for a watched list and one tag per list holding the name
# or a parent: M my domains, S Smart DNS, K skip list, H hints.  A "*.name"
# entry covers subdomains only.
classify_host()
{
    # The resident classifier answers in a fraction of a millisecond; the scan below
    # (every list read again for one name) only without it.
    # (Alive first: writing to a FIFO nobody reads would end this shell with SIGPIPE.)
    if [ "${CLS_READY:-0}" = 1 ] && kill -0 "$CLS_PID" 2>/dev/null && printf '%s\n' "$1" >&7 2>/dev/null; then
        # shellcheck disable=SC2086
        while IFS= read $CLS_T -r CLS_LINE <&8; do
            [ "$CLS_LINE" != . ] || return 0
            printf '%s\n' "$CLS_LINE"
        done
        # The classifier is gone: this name by the scan, the next ones after a restart.
        printf '' > "$CLS_DIR/dead" 2>/dev/null
    fi
    classify_scan "$1"
}

classify_scan()
{
    CH_FILES=""
    for CH_F in "$LIST_WATCH_MAP" "$MANUAL" "$SMARTDNS" "$SKIP_DOMAINS" "$HINTS"; do
        [ -s "$CH_F" ] && CH_FILES="$CH_FILES $CH_F"
    done
    [ -n "$CH_FILES" ] || return 0

    # shellcheck disable=SC2086 # paths are VWARD's own, without spaces
    awk -v h="$1" -v w="$LIST_WATCH_MAP" -v m="$MANUAL" -v s="$SMARTDNS" -v k="$SKIP_DOMAINS" '
        FNR == 1 {
            tag = FILENAME == w ? "W" : FILENAME == m ? "M" : FILENAME == s ? "S" : FILENAME == k ? "K" : "H"
        }

        tag in hit { next }

        tag == "W" {
            n = length($1)
            if (h == $1 || (length(h) > n && substr(h, length(h) - n) == "." $1)) {
                hit[tag] = 1
                print "W " $2
            }
            next
        }

        {
            d = tolower($0)
            gsub(/^[ \t]+|[ \t]+$/, "", d)

            if (d == "" || substr(d, 1, 1) == "#")
                next

            sub_only = 0
            if (substr(d, 1, 2) == "*.") {
                d = substr(d, 3)
                sub_only = 1
            }

            if ((!sub_only && h == d) ||
                (length(h) > length(d) && substr(h, length(h) - length(d)) == "." d)) {
                hit[tag] = 1
                print tag
            }
        }
    ' $CH_FILES
}

# Resident classifier: one awk holds every list in memory (a hash per list) and answers
# one name at a time over a FIFO: the tags, then ".". On the router a scan of the lists for
# every new name took a quarter of a CPU core (the hints alone are thousands of lines).
# It is started again when a list changes (a file newer than its stamp) or it died.
CLS_READY=0
CLS_PID=""
# An awk that answers a line as soon as it has it: BusyBox's (the router's own); mawk
# holds its input until a block is full unless it is told it is interactive.
CLS_AWK=awk
if busybox awk 'BEGIN {}' </dev/null >/dev/null 2>&1; then
    CLS_AWK="busybox awk"
elif awk -W interactive 'BEGIN {}' </dev/null >/dev/null 2>&1; then
    CLS_AWK="awk -W interactive"
fi
# A classifier that does not answer within 5 s is treated as dead (read -t where the shell
# has it: BusyBox's does), so the live path never waits on it.
CLS_T=""
(read -t 1 CLS_X < /dev/null) 2>/dev/null
[ "$?" != 1 ] || CLS_T="-t 5"

classifier_stop()
{
    [ "$CLS_READY" = 1 ] && exec 7>&- 8<&-
    [ -z "$CLS_PID" ] || kill "$CLS_PID" 2>/dev/null
    CLS_READY=0
    CLS_PID=""
}

classifier_start()
{
    classifier_stop
    CLS_DIR=${CLS_DIR:-$VOLATILE_DIR/classifier}
    [ -d "$CLS_DIR" ] || mkdir -p "$CLS_DIR" || return 1
    rm -f "$CLS_DIR/req" "$CLS_DIR/resp" "$CLS_DIR/dead"
    mkfifo "$CLS_DIR/req" "$CLS_DIR/resp" || return 1
    printf '' > "$CLS_DIR/stamp" 2>/dev/null || return 1
    # shellcheck disable=SC2086 # CLS_AWK is a command and its options
    $CLS_AWK -v w="$LIST_WATCH_MAP" -v m="$MANUAL" -v s="$SMARTDNS" -v k="$SKIP_DOMAINS" -v hf="$HINTS" '
        function load(f, tag,    line, d, n) {
            n = 0
            while ((getline line < f) > 0) {
                n++
                if (tag == "W") {
                    split(line, x, " ")
                    if (x[1] != "" && !(x[1] in wline)) { wline[x[1]] = n; wgroup[x[1]] = x[2] }
                    continue
                }
                d = tolower(line)
                gsub(/^[ \t]+|[ \t]+$/, "", d)
                if (d == "" || substr(d, 1, 1) == "#") continue
                if (substr(d, 1, 2) == "*.") sub_only[tag, substr(d, 3)] = 1
                else exact[tag, d] = 1
            }
            close(f)
            if (n) have[tag] = 1
        }
        BEGIN {
            load(w, "W"); load(m, "M"); load(s, "S"); load(k, "K"); load(hf, "H")
            print "ready"; fflush()
        }
        {
            h = $1
            # W: the first line (in the file) naming h or one of its parents.
            best = 0; g = ""; t = h
            while (1) {
                if ((t in wline) && (best == 0 || wline[t] < best)) { best = wline[t]; g = wgroup[t] }
                i = index(t, "."); if (!i) break; t = substr(t, i + 1)
            }
            if (best) print "W " g
            split("M S K H", tags, " ")
            for (j = 1; j <= 4; j++) {
                tag = tags[j]
                if (!(tag in have)) continue
                hit = ((tag, h) in exact)
                t = h
                while (!hit && (i = index(t, "."))) {
                    t = substr(t, i + 1)
                    hit = ((tag, t) in exact) || ((tag, t) in sub_only)
                }
                if (hit) print tag
            }
            print "."; fflush()
        }
    ' < "$CLS_DIR/req" > "$CLS_DIR/resp" 2>/dev/null &
    CLS_PID=$!
    command exec 7>"$CLS_DIR/req" 8<"$CLS_DIR/resp" || { kill "$CLS_PID" 2>/dev/null; CLS_PID=""; return 1; }
    # shellcheck disable=SC2086
    IFS= read $CLS_T -r CLS_LINE <&8 && [ "$CLS_LINE" = ready ] || { CLS_READY=1; classifier_stop; return 1; }
    CLS_READY=1
}

# classifier_check: started when missing, dead, or older than one of its lists.
classifier_check()
{
    if [ "$CLS_READY" = 1 ] && [ ! -e "$CLS_DIR/dead" ] && kill -0 "$CLS_PID" 2>/dev/null; then
        for CLS_F in "$LIST_WATCH_MAP" "$MANUAL" "$SMARTDNS" "$SKIP_DOMAINS" "$HINTS"; do
            [ ! "$CLS_F" -nt "$CLS_DIR/stamp" ] || { classifier_start; return; }
        done
        return 0
    fi
    classifier_start
}

# ------------------------------------------------------------
# HINT / PRELOAD V5
# ------------------------------------------------------------

hint_direct_fresh()
{
    H="$1"

    read_state "$H" || return 1
    HS=$ST_STATUS
    HL=$ST_LAST

    [ "$HS" = "DIRECT_OK" ] || return 1

    case "$HL" in
        ''|*[!0-9]*) return 1 ;;
    esac

    AGE=$((${QNOW:-$(date +%s)} - HL))

    [ "$AGE" -lt 21600 ]
}


hint_direct_known()
{
    H="$1"

    read_state "$H" || return 1

    [ "$ST_STATUS" = "DIRECT_OK" ]
}

wg_quick_probe()
{
    curl --http1.1 -4 -k \
      --noproxy '*' \
      --interface "$WG" \
      --connect-timeout 1 \
      --max-time 2 \
      -sS -o /dev/null \
      "http://1.1.1.1/cdn-cgi/trace" \
      >/dev/null 2>&1
}


wg_quick_ok()
{
    # Один успех достаточен.
    # WG_DOWN подтверждаем только двумя провалами подряд.
    wg_quick_probe && return 0

    sleep 1

    wg_quick_probe && return 0

    return 1
}

add_hint_adaptive()
{
    H="$1"

    if [ -e "$ADAPTIVE_DISABLED" ]; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_SKIP_ADAPTIVE_OFF|$H" >> "$EVENT_LOG"
        return 0
    fi

    if ru_zone "$H"; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_SKIP_RU_ZONE|$H" >> "$EVENT_LOG"
        return 0
    fi
    if router_own "$H"; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_SKIP_ROUTER_OWN|$H" >> "$EVENT_LOG"
        return 0
    fi

    change_lock || return 1
    if [ -e "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ] ||
       [ -L "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing" ]; then
        vward_routing_scope_gate auto AdaptiveAuto || { change_unlock;return 75; }
    fi

    echo 0 > "$REFRESH_TS"
    refresh_sets

    # Состояние могло измениться, пока ждали lock.
    if hint_direct_fresh "$H"; then
        change_unlock
        return 0
    fi

    if is_manual_known "$H" || \
       parent_list_match "$H" "$MANUAL" || \
       is_special "$H" || \
       parent_list_match "$H" "/opt/etc/vward/route-engine/skip-domains.conf" || \
       is_adaptive "$H" || \
       ! parent_list_match "$H" "/opt/etc/vward/route-engine/hints.conf"; then

        change_unlock
        return 0
    fi

    if agh_blocked "$H"; then
        save_state "$H" "AGH_BLOCKED" || { change_unlock; return 1; }
        echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_AGH_BLOCKED|$H" >> "$EVENT_LOG"
        change_unlock
        return 0
    fi

    # WG HEALTH GATE V5.3
    if ! wg_quick_ok; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_WG_UNAVAILABLE|$H" >> "$EVENT_LOG"

        change_unlock

        # Не создаём чёрную дыру в AdaptiveAuto.
        # Передаём домен обычному Live:
        # DIRECT -> WG probes -> безопасное решение.
        handle_new "$H"
        return 0
    fi

    OUT=$(ndmc -c "object-group fqdn $GROUP include $H" 2>&1)
    RC=$?

    if [ "$RC" -eq 0 ]; then

        echo "$H" >> "$ADAPTIVE"
        sort -u "$ADAPTIVE" -o "$ADAPTIVE"

        persist_sync_cache

        echo 0 > "$REFRESH_TS"

        SS_OK=1; save_state "$H" "AUTO_VPN" || SS_OK=0

        nslookup "$H" $VWARD_DNS_SERVER >/dev/null 2>&1

        echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_AUTO_VPN|$H|$GROUP" >> "$EVENT_LOG"
        [ "$SS_OK" = 1 ] || { change_unlock; return 1; }
        echo "HINT_AUTO_VPN: $H"

        change_unlock
        return 0
    fi

    echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_ADD_ERROR|$H|rc=$RC" >> "$EVENT_LOG"

    change_unlock
    return 1
}


handle_hint()
{
    HOST="$1"

    # Если DIRECT недавно был подтверждён,
    # не загоняем домен обратно в VPN вслепую.
    if hint_direct_known "$HOST"; then

        regular_cooldown "$HOST" && return
        unknown_recent "$HOST" && return

        if agh_blocked "$HOST"; then
            save_state "$HOST" "AGH_BLOCKED" || return 1
            return
        fi

        IP=$(resolve_ipv4 "$HOST")
        # No IPv4 address: nothing was checked, the known DIRECT_OK is not a failure.
        if [ -z "$IP" ]; then
            P_EXEC=no P_WHY=no_ipv4 P_RC=- P_CODE=000
            probe_unknown "$HOST" hint-direct
            return
        fi

        probe "$HOST" "$WAN" "$IP"; PRB=$?
        if [ "$PRB" = 0 ]; then
            save_state "$HOST" "DIRECT_OK" || return 1

            echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_DIRECT_OK|$HOST|$P_CODE|$P_TIME" \
                >> "$EVENT_LOG"

            return
        fi
        [ "$PRB" = 1 ] || { probe_unknown "$HOST" hint-direct; return; }

        # DIRECT перестал работать? One failed check is not enough (02.11: ir-20.ozone.ru answered
        # 403 directly at 18:10 and went into the VPN at 18:12 on one failed check): once more a
        # second later, and the direct check itself must work (vward_isp_control).
        sleep 1
        probe "$HOST" "$WAN" "$IP"; PRB=$?
        if [ "$PRB" = 0 ]; then
            save_state "$HOST" "DIRECT_OK" || return 1
            echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_DIRECT_OK|$HOST|$P_CODE|$P_TIME" >> "$EVENT_LOG"
            return
        fi
        [ "$PRB" = 1 ] || { probe_unknown "$HOST" hint-direct-retry; return; }
        HC=0
        ! command -v vward_isp_control >/dev/null 2>&1 || { vward_isp_control; HC=$?; }
        if [ "$HC" = 1 ]; then
            save_state "$HOST" "ISP_PROBE_UNRELIABLE" || return 1
            echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_ABORT_ISP_UNRELIABLE|$HOST" >> "$EVENT_LOG"
            return
        fi
        if [ "$HC" != 0 ]; then
            P_EXEC=no P_WHY=isp_control P_RC=- P_CODE=000
            probe_unknown "$HOST" hint-isp-control
            return
        fi
        save_state "$HOST" "HINT_DIRECT_FAIL" || return 1

        add_hint_adaptive "$HOST"
        return
    fi

    # Первый вход или DIRECT давно не подтверждался:
    # внешний hint является только сигналом к адаптивной проверке.
    # Решение принимает обычный Adaptive Live:
    # ISP FAIL x2 + WG OK x2 -> VPN, иначе DIRECT/наблюдение.
    echo "$(date '+%Y-%m-%d %H:%M:%S')|HINT_ADAPTIVE_CHECK|$HOST" \
        >> "$EVENT_LOG"
    handle_new "$HOST"
}

list_watch_map()
{
    # "domain group" for each watched list whose DNS route avoids the tunnel.
    [ -s "$LISTS_CONF" ] || { rm -f "$LIST_WATCH_MAP"; return 0; }

    awk -F= '$1 ~ /^watch\./ && $2 == "1" {print substr($1, 7)}' "$LISTS_CONF" > "$LIST_WATCH_MAP.watch"

    awk -v tun="$VWARD_TUNNEL_INTERFACE" -v dev="$WG" -v w="$LIST_WATCH_MAP.watch" '
        BEGIN {while ((getline g < w) > 0) watched[g] = 1}
        FILENAME == ARGV[1] {
            if ($0 ~ /^[^ \t!]/) ctx = ($1 == "dns-proxy" && NF == 1)
            if ($0 ~ /^!/) ctx = 0
            if (ctx && $1 == "route" && $2 == "object-group" && ($3 in watched) && $4 != tun && $4 != dev)
                around[$3] = 1
            next
        }
        {split($0, f, "|"); if (f[1] in around) print f[2], f[1]}
    ' "$1" "$2" > "$LIST_WATCH_MAP.new" &&

    mv -f "$LIST_WATCH_MAP.new" "$LIST_WATCH_MAP" || rm -f "$LIST_WATCH_MAP.new"
    rm -f "$LIST_WATCH_MAP.watch"
}


# list_watch_unknown HOST WHY RC: the watched check could not tell. The failure count stays
# as it was (neither raised nor reset); the cooldown holds the next try back.
list_watch_unknown()
{
    echo "$LW_NOW $LW_FAILS" > "$LW_ST"
    echo "$(date '+%Y-%m-%d %H:%M:%S')|LIST_WATCH_UNKNOWN|$1|$LW_G|why=$2|rc=$3|fails=$LW_FAILS" >> "$EVENT_LOG"
}


list_watch_check()
{
    # A watched list's service is checked the way the client reaches it: the
    # router's DNS answer (Smart DNS included) through the ISP.  Failure is a
    # dead connection, 451, or a redirect to a region/blocked page; 403 is not,
    # Cloudflare answers it to any script.
    # The group comes from classify_host on the live path.
    if [ "$#" -ge 2 ]; then
        LW_G=$2
    else
        [ -s "$LIST_WATCH_MAP" ] || return 0
        LW_G=$(awk -v h="$1" '{
            n = length($1)
            if (h == $1 || (length(h) > n && substr(h, length(h) - n) == "." $1)) {print $2; exit}
        }' "$LIST_WATCH_MAP")
    fi
    [ -n "$LW_G" ] || return 0

    LW_ST="$VOLATILE_DIR/list-watch.$LW_G"
    LW_NOW=${QNOW:-$(date +%s)}
    LW_LAST=0
    LW_FAILS=0
    [ -f "$LW_ST" ] && read -r LW_LAST LW_FAILS 2>/dev/null < "$LW_ST"
    case "$LW_LAST" in ''|*[!0-9]*) LW_LAST=0 ;; esac
    case "$LW_FAILS" in ''|*[!0-9]*) LW_FAILS=0 ;; esac
    [ $((LW_NOW - LW_LAST)) -ge "$LIST_WATCH_COOLDOWN" ] || return 0

    LW_IP=$(resolve_ipv4 "$1")
    [ -n "$LW_IP" ] || return 0
    # No HTTPS check possible: a list is never moved to the tunnel on a crash of curl.
    ! tls_broken || return 0
    # The same shared HTTPS turn as probe(). Not given: nothing was checked, nothing counted.
    if command -v vward_tls_take >/dev/null 2>&1 && ! vward_tls_take; then
        list_watch_unknown "$1" tls_turn -
        return 0
    fi

    LW_OUT=$(
        curl --http1.1 -4 --no-insecure \
            --noproxy '*' \
            --interface "$WAN" \
            --resolve "$1:443:$LW_IP" \
            --connect-timeout "$CONNECT_TIMEOUT" \
            --max-time "$MAX_TIME" \
            -A "Mozilla/5.0" \
            -s \
            -o /dev/null \
            -w '%{http_code} %{redirect_url}' \
            "https://$1/" 2>/dev/null
    )
    LW_RC=$?
    ! command -v vward_tls_done >/dev/null 2>&1 || vward_tls_done "$LW_RC"
    ! tls_crash "$LW_RC" || { list_watch_unknown "$1" curl_rc "$LW_RC"; return 0; }
    # A stop from outside (137/143), a closed pipe (141) or no curl says nothing about the
    # service: UNKNOWN, never a failure toward LIST_AUTO_VPN.
    if ! probe_ran "$LW_RC"; then
        case "$LW_RC" in 51|60) LW_WHY=tls_verification ;; *) LW_WHY=curl_rc ;; esac
        list_watch_unknown "$1" "$LW_WHY" "$LW_RC"
        return 0
    fi
    LW_CODE=${LW_OUT%% *}
    LW_LOC=${LW_OUT#* }
    [ -n "$LW_CODE" ] || LW_CODE=000

    case "$LW_CODE:$(printf '%s' "$LW_LOC" | tr 'A-Z' 'a-z')" in
        000:*|451:*|*unavailable*|*region*|*restricted*|*not-available*|*blocked*)
            LW_FAILS=$((LW_FAILS + 1))
            ;;
        *)
            echo "$LW_NOW 0" > "$LW_ST"
            return 0
            ;;
    esac

    echo "$LW_NOW $LW_FAILS" > "$LW_ST"
    echo "$(date '+%Y-%m-%d %H:%M:%S')|LIST_BYPASS_FAIL|$1|$LW_G|code=$LW_CODE|location=$LW_LOC|fails=$LW_FAILS" >> "$EVENT_LOG"
    [ "$LW_FAILS" -ge "$LIST_WATCH_FAILS" ] || return 0

    if ! wg_quick_ok; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|LIST_AUTO_VPN_SKIP|$1|$LW_G|reason=WG_DOWN" >> "$EVENT_LOG"
        return 0
    fi

    if ! re_acts list_watch_act; then
        echo "$(date '+%Y-%m-%d %H:%M:%S')|LIST_AUTO_VPN_WOULD|$1|$LW_G|observation" >> "$EVENT_LOG"
        rm -f "$LW_ST"
        return 0
    fi
    LW_RES=$("$CONSOLE_CONFIG_BIN" domain-list "$LW_G" vpn 2>/dev/null | tail -n 1)
    echo "$(date '+%Y-%m-%d %H:%M:%S')|LIST_AUTO_VPN|$1|$LW_G|$LW_RES" >> "$EVENT_LOG"
    rm -f "$LW_ST"
    echo 0 > "$REFRESH_TS"
}


# ------------------------------------------------------------
# LIST DOMAINS KEENETIC ASKS OF ADGUARD HOME
# ------------------------------------------------------------
# A list routes by the addresses Keenetic resolved itself. Keenetic asked the provider's DNS,
# the devices asked AdGuard Home, and Google answers each with other addresses (Viva
# 2026-10-13: 9 of 148 addresses of YouTube in the route). A list domain the devices use is
# bound to AdGuard Home in Keenetic («ip name-server <AdGuard Home> <domain>», as Smart DNS):
# Keenetic gets AdGuard Home's cached answer, the one the device got (8 of 8 on the Viva).
# Only the domains in use (the lists hold hundreds), at most AGH_BIND_MAX and only while Keenetic
# has room for DNS servers (agh_ns_room). The DNS guard takes
# them out while AdGuard Home does not answer; «Отключить VWARD» and the uninstaller with VWARD.
# Lines of AGH_BIND: «domain host:port» (VWARD's), «domain ext» (bound by hand: left alone),
# «domain failed» (Keenetic refused: not asked again until the engine restarts).
# Shared with the DNS guard and the uninstaller: in VWARD's own folder, not the engine's.
AGH_BIND="${VWARD_AGH_BINDINGS:-/opt/var/lib/vward/agh-bindings.txt}"
AGH_BIND_MAX=${VWARD_AGH_BIND_MAX:-200}
# The lock and the «full» note in RAM: a mkdir and an rmdir on the USB stick for every name the
# devices asked was the engine's whole write budget (CI 2026-10-15: 36 operations a minute).
AGH_BIND_RUN="${VWARD_AGH_BIND_RUN:-/tmp/vward-agh-bind}"
AGH_YAML="${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}"
DNS_CHAIN_STATE="${VWARD_DNS_CHAIN_STATE:-/tmp/vward-dns-chain}/state"
# Keenetic keeps at most 64 DNS servers in all: the configured ones («ip name-server», with a
# domain or without) and those the provider and Keenetic itself bring. Past that it refuses
# every new one, the owner's own Smart DNS too (Viva 2026-10-17: 64 of 64, 61 configured, 18
# refusals in an evening). VWARD binds only while AGH_BIND_FREE places stay free.
KEENETIC_NS_MAX=${VWARD_KEENETIC_NS_MAX:-64}
AGH_BIND_FREE=${VWARD_AGH_BIND_FREE:-8}

# shared_config: Keenetic's configuration for a look that changes nothing (fix.33.2, WP-C): the
# copy the agents share (every change through ndmc drops it), read fresh when there is none.
# A look before a change (refresh forced to 0) stays fresh. VWARD_ENGINE_SHARED_CONFIG=0: fresh.
shared_config()
{
    # Groups, dns-proxy and name servers through RCI (owner 08.11); the whole shared copy otherwise.
    if [ "${VWARD_ENGINE_SHARED_CONFIG:-1}" = 1 ] && command -v vward_keenetic_parts >/dev/null 2>&1; then
        vward_keenetic_parts groups dnsproxy nameservers && return 0
    fi
    if [ "${VWARD_ENGINE_SHARED_CONFIG:-1}" = 1 ] && command -v vward_keenetic_config >/dev/null 2>&1; then
        vward_keenetic_config && return 0
    fi
    vward_running_config
}

# agh_ns_room RUNNING_CONFIG: how many more servers VWARD may configure (may be below 0).
# Keenetic's own and the provider's are those «show ip name-server» lists from another service
# than Dns::Manager (the configured ones).
agh_ns_room()
{
    AR_SHOW=$(ndmc -c "show ip name-server" 2>/dev/null </dev/null)
    AR_OTHER=$(printf '%s\n' "$AR_SHOW" | awk '$1 == "service:" && $2 != "Dns::Manager" {n++} END {print n + 0}')
    AR_CONF=$(printf '%s\n' "$1" | awk '$1 == "ip" && $2 == "name-server" {n++} END {print n + 0}')
    echo $((KEENETIC_NS_MAX - AR_OTHER - AR_CONF - AGH_BIND_FREE))
}
CONFIG_DIRTY="$STATE_DIR/keenetic-config.dirty"

# agh_ns: AdGuard Home's DNS for Keenetic («host:port»), empty without AdGuard Home.
agh_ns()
{
    awk -v lan="$VWARD_DNS_SERVER" '/^[^ #]/ {d = ($1 == "dns:"); b = 0; next}
        d && /^  bind_hosts:/ {b = 1; next}
        d && /^  [a-z_]+:/ {b = 0}
        d && /^  port:/ {p = $2}
        b && $1 == "-" && h == "" {gsub(/["\047]/, "", $2); if ($2 ~ /^[0-9]+(\.[0-9]+)+$/ && $2 != "0.0.0.0") h = $2}
        END {if (p ~ /^[0-9]+$/ && p != 53 && (h != "" || lan != "")) print (h != "" ? h : lan) ":" p}' "$AGH_YAML" 2>/dev/null
}

# agh_bound NAME: a live binding, or a failed attempt still inside its retry window.
# Old "failed" rows without a timestamp must not suppress retries until restart.
agh_bound()
{
    [ -s "$AGH_BIND" ] || return 1
    AB_RETRY=${VWARD_AGH_BIND_RETRY:-60}
    case "$AB_RETRY" in ''|*[!0-9]*) AB_RETRY=60 ;; esac
    awk -v h="$1" -v now="${QNOW:-$(date +%s)}" -v retry="$AB_RETRY" '
        $2 == "failed" && retry != 0 && ($3 !~ /^[0-9]+$/ || now < $3 || now-$3 >= retry) {next}
        {n = length($1)
         if (h == $1 || (length(h) > n && substr(h, length(h) - n) == "." $1)) {f = 1; exit}}
        END {exit !f}' "$AGH_BIND"
}

# Under the existing binding lock, atomically replace a domain's single state row.
agh_bind_record()
{
    AB_TMP="$AGH_BIND.new.$$"
    (umask 077
     { if [ -f "$AGH_BIND" ]; then awk -v d="$1" '$1 != d' "$AGH_BIND" || exit 1; fi
       printf '%s %s%s\n' "$1" "$2" "${3:+ $3}"
     } > "$AB_TMP") && mv -f "$AB_TMP" "$AGH_BIND"
    AB_RECORD_RC=$?
    rm -f "$AB_TMP"
    return "$AB_RECORD_RC"
}

# Read the longest current list domain for the captured name.
agh_list_domain()
{
    cat "$MANUAL" "$ADAPTIVE" 2>/dev/null | awk -v h="$1" '{d = tolower($1); sub(/^\*\./, "", d); n = length(d)
        if (n > m && (h == d || (length(h) > n && substr(h, length(h) - n) == "." d))) {m = n; b = d}}
        END {if (b != "") print b}'
}

# Waiters are short-lived RAM leases. BusyBox subshells inherit $$; the
# builtin reads the actual process, never an external cat's /proc/self.
agh_wait_identity()
{
    read -r AW_STAT 2>/dev/null < "/proc/$1/stat" || return 1
    AW_PID=${AW_STAT%% *}
    AW_TAIL=${AW_STAT##*) }
    set -- $AW_TAIL
    [ "$#" -ge 20 ] || return 1
    AW_START=${20}
    case "$AW_PID" in ''|0*|*[!0-9]*) return 1 ;; esac
    case "$AW_START" in ''|0*|*[!0-9]*) return 1 ;; esac
    return 0
}

agh_wait_reap()
{
    [ -d "$1" ] && [ ! -L "$1" ] || return 0
    # Without a known mounted proc and readable own identity, absence of
    # another PID's directory is not evidence that it is dead.
    agh_wait_identity self || return 0
    AW_REMOVED=0
    for AW_PATH in "$1"/owner.*; do
        [ -d "$AW_PATH" ] && [ ! -L "$AW_PATH" ] || continue
        AW_NAME=${AW_PATH##*/owner.}
        case "$AW_NAME" in *.*) ;; *) continue ;; esac
        AW_OLD_PID=${AW_NAME%%.*}
        AW_OLD_START=${AW_NAME#*.}
        case "$AW_OLD_PID" in ''|0*|*[!0-9]*) continue ;; esac
        case "$AW_OLD_START" in ''|0*|*[!0-9]*) continue ;; esac
        # A present but unreadable identity is unknown, not dead. An exact
        # starttime mismatch proves PID reuse; remove only that old marker.
        if [ ! -d "/proc/$AW_OLD_PID" ] ||
           { agh_wait_identity "$AW_OLD_PID" && [ "$AW_PID" = "$AW_OLD_PID" ] && [ "$AW_START" != "$AW_OLD_START" ]; }; then
            if rmdir "$AW_PATH" 2>/dev/null; then AW_REMOVED=1; fi
        fi
    done
    # A kill between mkdir and identity publication can leave an empty
    # slot. Age-reap only with rmdir, never a live/foreign marker.
    if [ "$AW_REMOVED" = 1 ] ||
       [ -n "$(find "$1" -maxdepth 0 -mmin +2 2>/dev/null)" ]; then
        rmdir "$1" 2>/dev/null || :
    fi
}

agh_wait_claim()
{
    AB_SLOT= AB_OWNER=
    agh_wait_identity self || return 1
    AB_IDENT="$AW_PID.$AW_START"
    for AB_I in 1 2 3 4; do
        AB_CAND="$AGH_BIND_RUN/wait.$AB_I"
        if ! mkdir "$AB_CAND" 2>/dev/null; then
            agh_wait_reap "$AB_CAND"
            mkdir "$AB_CAND" 2>/dev/null || continue
        fi
        AB_OWNER="$AB_CAND/owner.$AB_IDENT"
        if mkdir "$AB_OWNER" 2>/dev/null; then
            # A delayed empty-slot reaper can race a new publication. Only
            # the sole owner may wait, and only its own marker is removed.
            AB_EXCLUSIVE=1
            for AB_PEER in "$AB_CAND"/owner.*; do
                [ "$AB_PEER" = "$AB_OWNER" ] || AB_EXCLUSIVE=0
            done
            if [ "$AB_EXCLUSIVE" = 1 ]; then AB_SLOT="$AB_CAND"; return 0; fi
            rmdir "$AB_OWNER" 2>/dev/null
        fi
        rmdir "$AB_CAND" 2>/dev/null
    done
    AB_OWNER=
    return 1
}

# agh_bind NAME: the list domain of NAME (the longest one it falls under) is bound to AdGuard
# Home. Run in the background: it waits for Keenetic.
agh_bind()
{
    [ "${VWARD_AGH_BIND:-1}" = 1 ] || return 0
    # AdGuard Home is out of Keenetic's DNS chain (it does not answer): nothing goes to it.
    [ "$(cat "$DNS_CHAIN_STATE" 2>/dev/null)" != out ] || return 0
    # «Домены маршрутов через DNS Keenetic» on: AdGuard Home already sends these domains to
    # Keenetic, which sees the answers; a binding back would make a circle.
    [ ! -e "${VWARD_ROUTE_DNS_ENABLED:-/opt/etc/vward/ads-privacy-guard/route-dns.enabled}" ] || return 0
    agh_bound "$1" && return 0
    AB_D=$(agh_list_domain "$1")
    # A domain with a dot only: a whole zone («com») is never handed to AdGuard Home.
    case "$AB_D" in *.*) ;; *) return 0 ;; esac
    valid_fqdn "$AB_D" || return 0
    # One at a time; a lock a killed run left is taken back after 2 minutes.
    mkdir -p "$AGH_BIND_RUN" 2>/dev/null
    [ -z "$(find "$AGH_BIND_RUN/lock" -maxdepth 0 -mmin +2 2>/dev/null)" ] || rmdir "$AGH_BIND_RUN/lock" 2>/dev/null
    if ! mkdir "$AGH_BIND_RUN/lock" 2>/dev/null; then
        # Only the explicitly enabled legacy writer waits. Capture dedup would
        # otherwise discard a distinct domain for 30s after a busy lock.
        # At most four existing background workers may wait for five seconds;
        # no new daemon, unbounded queue or wait in the capture loop.
        re_acts dns_bind_act || return 0
        if ! agh_wait_claim; then
            echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_BUSY|$AB_D|wait_unavailable" >> "$EVENT_LOG"
            return 0
        fi
        AB_HAVE=0 AB_WAIT=0
        while :; do
            if mkdir "$AGH_BIND_RUN/lock" 2>/dev/null; then AB_HAVE=1; break; fi
            [ "$AB_WAIT" -lt 5 ] || break
            sleep 1
            AB_WAIT=$((AB_WAIT + 1))
        done
        rmdir "$AB_OWNER" 2>/dev/null
        rmdir "$AB_SLOT" 2>/dev/null
        if [ "$AB_HAVE" != 1 ]; then
            echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_BUSY|$AB_D|wait_timeout" >> "$EVENT_LOG"
            return 0
        fi
        # The chain, route-DNS switch, or list may have changed while waiting.
        # Do not publish a stale request; agh_bind_one checks writer opt-in again.
        if [ "$(cat "$DNS_CHAIN_STATE" 2>/dev/null)" = out ] ||
           [ -e "${VWARD_ROUTE_DNS_ENABLED:-/opt/etc/vward/ads-privacy-guard/route-dns.enabled}" ] ||
           [ "$(agh_list_domain "$1")" != "$AB_D" ]; then
            rmdir "$AGH_BIND_RUN/lock" 2>/dev/null
            return 0
        fi
    fi
    agh_bind_one "$AB_D"; AB_BIND_RC=$?
    rmdir "$AGH_BIND_RUN/lock" 2>/dev/null
    return "$AB_BIND_RC"
}

agh_bind_one()
{
    agh_bound "$1" && return 0
    AB_N=0
    [ ! -f "$AGH_BIND" ] || AB_N=$(awk '$2 != "failed" {n++} END {print n+0}' "$AGH_BIND")
    if [ "$AB_N" -ge "$AGH_BIND_MAX" ]; then
        [ -e "$AGH_BIND_RUN/full" ] || echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_FULL|$1|max=$AGH_BIND_MAX" >> "$EVENT_LOG"
        printf '' > "$AGH_BIND_RUN/full" 2>/dev/null
        return 0
    fi
    AB_NS=$(agh_ns)
    [ -n "$AB_NS" ] || return 0
    AB_RC=$(shared_config 2>/dev/null) || return 0
    [ -n "$AB_RC" ] || return 0
    # Bound by hand (Smart DNS, the owner): left as it is, and not looked at again.
    if printf '%s\n' "$AB_RC" | awk -v d="$1" '$1 == "ip" && $2 == "name-server" && $4 == d {f = 1} END {exit !f}'; then
        agh_bind_record "$1" ext
        return $?
    fi
    if [ "$(agh_ns_room "$AB_RC")" -le 0 ]; then
        [ -e "$AGH_BIND_RUN/full" ] || echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_FULL|$1|keenetic=no_room|free=$AGH_BIND_FREE" >> "$EVENT_LOG"
        printf '' > "$AGH_BIND_RUN/full" 2>/dev/null
        return 0
    fi
    if ! re_acts dns_bind_act; then
        # Once per domain and boot (RAM), nothing sent.
        grep -qxF "$1" "$AGH_BIND_RUN/observed" 2>/dev/null || {
            printf '%s\n' "$1" >> "$AGH_BIND_RUN/observed" 2>/dev/null
            echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_WOULD|$1|$AB_NS|observation" >> "$EVENT_LOG"
        }
        return 0
    fi
    AB_OUT=$(ndmc -c "ip name-server $AB_NS $1" 2>&1 </dev/null); AB_STATUS=$?
    # Keenetic may report a rejected command in text while returning exit status zero.
    if [ "$AB_STATUS" = 0 ] && ! printf '%s\n' "$AB_OUT" | grep -Eqi 'error|failed|invalid|unknown command|not found|too many elements'; then
        if ! agh_bind_record "$1" "$AB_NS"; then
            # No durable ownership: do not leave our new DNS rule looking manual.
            AB_UNDO=$(ndmc -c "no ip name-server $AB_NS $1" 2>&1 </dev/null); AB_UNDO_RC=$?
            if [ "$AB_UNDO_RC" != 0 ] || printf '%s\n' "$AB_UNDO" | grep -Eqi 'error|failed|invalid|unknown command|not found'; then
                echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_ROLLBACK_FAILED|$1" >> "$EVENT_LOG"
            fi
            echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_STATE_FAILED|$1" >> "$EVENT_LOG"
            return 1
        fi
        # Keenetic's saved configuration follows within the hour (the route reconciler).
        printf '' > "$CONFIG_DIRTY" 2>/dev/null
        echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND|$1|$AB_NS" >> "$EVENT_LOG"
    else
        agh_bind_record "$1" failed "${QNOW:-$(date +%s)}" || return 1
        echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_BIND_FAILED|$1|$(printf '%s' "$AB_OUT" | tr '\n' ' ' | cut -c1-160)" >> "$EVENT_LOG"
    fi
}

# agh_bind_prune: at the start only the bindings Keenetic still has count (unsaved ones are gone
# after a reboot and are made again on use; a refused one is tried again).
agh_bind_prune()
{
    rm -f "$AGH_BIND_RUN/full" "$AGH_BIND.full"
    AB_PRUNE_BUSY=0
    for AB_I in 1 2 3 4; do
        agh_wait_reap "$AGH_BIND_RUN/wait.$AB_I"
        [ ! -d "$AGH_BIND_RUN/wait.$AB_I" ] || AB_PRUNE_BUSY=1
    done
    # A worker may have survived an abrupt engine death. Do not disturb
    # the native lock or run startup mutations while a waiter is unproved.
    [ "$AB_PRUNE_BUSY" = 0 ] || return 0
    rmdir "$AGH_BIND_RUN/lock" "$AGH_BIND.lock" 2>/dev/null
    [ -s "$AGH_BIND" ] || return 0
    AP_RC=$(shared_config 2>/dev/null) || return 0
    [ -n "$AP_RC" ] || return 0
    printf '%s\n' "$AP_RC" | awk 'FNR == NR {if ($1 == "ip" && $2 == "name-server" && $4 != "" && $4 != "on") have[$4] = 1; next}
        ($1 in have) && $2 != "failed"' - "$AGH_BIND" > "$AGH_BIND.new" && mv -f "$AGH_BIND.new" "$AGH_BIND"
    # Over Keenetic's limit (the free places kept): VWARD's newest bindings go first, the
    # owner's own and those bound by hand stay.
    AP_ROOM=$(agh_ns_room "$AP_RC")
    [ "$AP_ROOM" -lt 0 ] || return 0
    AP_N=$((0 - AP_ROOM))
    awk '$2 ~ /:[0-9]+$/' "$AGH_BIND" | tail -n "$AP_N" > "$AGH_BIND.drop"
    while read -r AP_D AP_NS; do
        if ! re_acts dns_bind_act; then
            echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_UNBIND_WOULD|$AP_D|keenetic=no_room|observation" >> "$EVENT_LOG"
            continue
        fi
        ndmc -c "no ip name-server $AP_NS $AP_D" </dev/null >/dev/null 2>&1 || continue
        echo "$(date '+%Y-%m-%d %H:%M:%S')|AGH_UNBIND|$AP_D|keenetic=no_room" >> "$EVENT_LOG"
        awk -v d="$AP_D" '$1 != d' "$AGH_BIND" > "$AGH_BIND.new" && mv -f "$AGH_BIND.new" "$AGH_BIND"
        printf '' > "$CONFIG_DIRTY" 2>/dev/null
    done < "$AGH_BIND.drop"
    rm -f "$AGH_BIND.drop"
}


# The binding shell must remain a child of Live. Double-forking it made it
# ppid=1 with Live's argv: S91 correctly saw a second root for the duration
# of shared_config/ndmc/nslookup (sometimes more than its 2-second recheck).
agh_bind_start()
{
    ABJ_KEEP= ABJ_COUNT=0
    for ABJ_PID in $AGH_JOBS; do
        if kill -0 "$ABJ_PID" 2>/dev/null; then
            # A completed child's PID can be reused before the next DNS event.
            # Do not let an unrelated process or a zombie occupy a slot.
            if IFS= read -r ABJ_STAT 2>/dev/null < "/proc/$ABJ_PID/stat"; then
                ABJ_STAT=${ABJ_STAT##*) }
                ABJ_PARENT=${ABJ_STAT#* }; ABJ_PARENT=${ABJ_PARENT%% *}
                case "$ABJ_STAT" in "Z "*) ABJ_PARENT= ;; esac
                if [ "$ABJ_PARENT" != "$$" ]; then
                    wait "$ABJ_PID" 2>/dev/null || :
                    continue
                fi
            fi
            ABJ_KEEP="$ABJ_KEEP $ABJ_PID"
            ABJ_COUNT=$((ABJ_COUNT + 1))
        else
            wait "$ABJ_PID" 2>/dev/null || :
        fi
    done
    AGH_JOBS=$ABJ_KEEP
    # One legacy writer plus four waiters is the existing useful concurrency.
    # Bound the WHOLE worker, including supplemental DNS resolution after
    # binding, before forking. These are observations, not the client's lookup.
    # Under pressure defer to a subsequent observation; no synthetic replay,
    # no native writes from refused work, and no wait on the capture path.
    if [ "$ABJ_COUNT" -ge 5 ]; then
        if [ "${ABJ_DEFERRED:-0}" -eq 0 ]; then
            printf '%s|DNS_WARM_BUSY|limit=5\n' "$(date '+%Y-%m-%d %H:%M:%S')" >> "$EVENT_LOG"
        fi
        ABJ_DEFERRED=$((${ABJ_DEFERRED:-0} + 1))
        return 0
    fi
    if [ "${ABJ_DEFERRED:-0}" -gt 0 ]; then
        printf '%s|DNS_WARM_RESUMED|deferred=%s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$ABJ_DEFERRED" >> "$EVENT_LOG"
        ABJ_DEFERRED=0
    fi
    (
        trap - EXIT
        trap - HUP INT TERM
        agh_bind "$1"
        nslookup "$1" "$VWARD_DNS_SERVER"
    ) >/dev/null 2>&1 &
    AGH_JOBS="$ABJ_KEEP $!"
}

agh_bind_stop()
{
    # Let an in-flight binding finish; killing just its shell would orphan its
    # command substitutions. S91's bounded stop already terminates the whole Live tree.
    for ABJ_PID in $AGH_JOBS; do
        wait "$ABJ_PID" 2>/dev/null
    done
    AGH_JOBS=""
}

handle_host()
{
    case "$1" in
        *[A-Z]*) HOST=$(echo "$1" | tr 'A-Z' 'a-z') ;;
        *) HOST=$1 ;;
    esac
    HOST=${HOST%.}

    [ -z "$HOST" ] && return

    case "$HOST" in
        localhost|*.local|*.lan|*.invalid|*.in-addr.arpa|*.ip6.arpa)
            return
            ;;
    esac

    case "$HOST" in
        *.*) ;;
        *) return ;;
    esac

    # Service names (_dmarc...), odd tcpdump tokens and the like never reach Keenetic.
    valid_fqdn "$HOST" || return
    case "$HOST" in
        pool.ntp.org|*.pool.ntp.org)
            if ! unknown_recent "$HOST"; then
                state_path "$HOST"
                printf '%s ntp\n' "${QNOW:-$(date +%s)}" > "$VOLATILE_DIR/$SF_NAME.unknown" 2>/dev/null
                echo "$(date '+%Y-%m-%d %H:%M:%S')|PROTOCOL_UNCHECKED|$HOST|NTP protocol not checked" >> "$EVENT_LOG"
            fi
            return
            ;;
    esac





    refresh_sets

    classifier_check
    HOST_LISTS=$(classify_host "$HOST")
    # Tags (M, S, K, H...) and watched lists ("W group") apart, in the shell:
    # three processes less per query.
    HOST_TAGS= HOST_WATCH=
    while IFS= read -r HL_LINE; do
        case "$HL_LINE" in
            "W "*) HOST_WATCH="$HOST_WATCH${HOST_WATCH:+
}${HL_LINE#W }" ;;
            *) HOST_TAGS="$HOST_TAGS$HL_LINE" ;;
        esac
    done <<EOF_LISTS
$HOST_LISTS
EOF_LISTS

    list_watch_check "$HOST" "$HOST_WATCH"


    # Все ручные Keenetic FQDN-группы live-контур не меняет.
    # Smart DNS: адрес прокси общий для всех его доменов, в VPN его не отправляем.
    case "$HOST_TAGS" in
        *S*) return ;;
        *M*)
            # Keenetic routes a list by the addresses it resolved itself; the device asked
            # AdGuard Home. The list domain is bound to AdGuard Home (agh_bind), then Keenetic
            # is asked the same name and gets the answer the device got.
            agh_bind_start "$HOST"
            return ;;
    esac

    # AdaptiveAuto обслуживается двусторонне.
    if is_adaptive "$HOST"; then
        agh_bind_start "$HOST"
        handle_adaptive "$HOST"
        return
    fi

    # Aeternia / специальные исключения.
    case "$HOST_TAGS" in
        *K*) return ;;
    esac

    # Hint / Preload V5
    case "$HOST_TAGS" in
        *H*)
            handle_hint "$HOST"
            return
            ;;
    esac

    handle_new "$HOST"
}


# ------------------------------------------------------------
# MAIN LIVE LOOP
# ------------------------------------------------------------

startup_phase()
{
    read -r BOOT_NOW _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}" || return 0
    BOOT_NOW=${BOOT_NOW%%.*}
    case "$BOOT_NOW$BOOT_LAST$STOP_T0" in ''|*[!0-9]*) return 0 ;; esac
    echo "$(date '+%Y-%m-%d %H:%M:%S')|START_PHASE|phase=$1|elapsed=$((BOOT_NOW - BOOT_LAST))s|total=$((BOOT_NOW - STOP_T0))s|rc=$2" >> "$EVENT_LOG"
    BOOT_LAST=$BOOT_NOW
}

echo "$(date '+%Y-%m-%d %H:%M:%S')|START" >> "$EVENT_LOG"
BOOT_LAST=$STOP_T0

# A record a killed save_state renamed aside comes back first (P0-3).
state_recover
startup_phase state-recover "$?"

# USB state is authoritative for AdaptiveAuto.
restore_adaptive_from_persist
startup_phase restore "$?"

agh_bind_prune
startup_phase agh-prune "$?"

refresh_sets
startup_phase refresh "$?"

while :; do

    rm -f "$RAW" "$HOSTS"
    mkfifo "$RAW" || exit 1
    mkfifo "$HOSTS" || exit 1


    CAPTURE_FILTER="src net $VWARD_LAN_SUBNET and not src host $VWARD_DNS_SERVER and dst host $VWARD_DNS_SERVER and (udp dst port 53 or tcp dst port 53)"
    read -r CAP_UP _ < "${VWARD_UPTIME_FILE:-/proc/uptime}"; CAP_T0=${CAP_UP%.*}
    cap_pick
    case "$CAP_TOOL" in
        dnscap)
            "$DNSCAP" "$CAP_IF" "$VWARD_LAN_SUBNET" "$VWARD_DNS_SERVER" > "$RAW" 2>/dev/null & ;;
        tcpdump)
            tcpdump -ni "$CAP_IF" -l -vv \
                "$CAPTURE_FILTER" \
                > "$RAW" 2>/dev/null & ;;
        *)
            # Nothing to capture with: the reader still needs its writer to end.
            printf '' > "$RAW" & ;;
    esac

    TCP_PID=$!


    # One awk for the whole capture: takes the query name from each line and
    # drops names already handled within DEDUP_WINDOW seconds, so a DNS query
    # costs no process of its own.  The query's time comes along (QNOW): the
    # checks of the query use it instead of starting date each.
    awk -v window="$DEDUP_WINDOW" '
        {
            now=systime()

            for (i=1; i<NF; i++) {

                if ($i=="A?" ||
                    $i=="AAAA?" ||
                    $i=="HTTPS?") {

                    h=tolower($(i+1))
                    sub(/\.$/,"",h)

                    if (h!="" && (!(h in seen) || now-seen[h]>=window)) {
                        seen[h]=now
                        print h, now
                        fflush()
                    }

                    break
                }
            }

            if (++lines % 2000 == 0)
                for (k in seen)
                    if (now-seen[k]>=window)
                        delete seen[k]
        }
    ' < "$RAW" > "$HOSTS" &

    AWK_PID=$!


    while IFS=' ' read -r HOST QNOW; do

        case "$QNOW" in ''|*[!0-9]*) QNOW= ;; esac
        [ -n "$HOST" ] &&
            handle_host "$HOST"

    done < "$HOSTS"


    wait "$TCP_PID" 2>/dev/null
    TCP_PID=""
    wait "$AWK_PID" 2>/dev/null
    AWK_PID=""

    rm -f "$RAW" "$HOSTS"

    # A capture that lived under 10 s is a quick death: the pause grows (2, 4, 8 ... 60 s)
    # instead of a restart every 2 s, and the second interface is tried after three.
    read -r CAP_UP _ < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    if [ $((${CAP_UP%.*} - CAP_T0)) -lt 10 ]; then
        CAP_FAILS=$((CAP_FAILS + 1))
        cap_fetch_dnscap
        if [ "$CAP_FAILS" -ge 3 ]; then
            CAP_N=$((CAP_N + 1))
            CAP_FAILS=0
        fi
    else
        CAP_FAILS=0
    fi
    CAP_PAUSE=2
    [ "$CAP_FAILS" -gt 0 ] && CAP_PAUSE=$((2 << CAP_FAILS))
    [ "$CAP_PAUSE" -le 60 ] || CAP_PAUSE=60
    # vward-dnscap just arrived: it is the first choice, at once.
    [ "$CAP_HAD_DNSCAP" = 1 ] || [ ! -x "$DNSCAP" ] || { CAP_N=0; CAP_FAILS=0; CAP_PAUSE=1; }

    echo "$(date '+%Y-%m-%d %H:%M:%S')|TCPDUMP_RESTART|if=$CAP_IF|quick=$CAP_FAILS|tool=${CAP_TOOL:-none}" \
        >> "$EVENT_LOG"

    sleep "$CAP_PAUSE"

done
