#!/bin/sh

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Who acts, for the journals of the programs it asks (one decision, one agent).
VWARD_ACTOR=network-agent
export VWARD_ACTOR


VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "VWARD runtime admission library is unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"
# The components agent checks DNS rules independently of the VPN guard switch.
[ "${1:-}" = dns-rules ] || vward_component_gate tunnel-guard
VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "VWARD device profile library is unavailable" >&2; exit 1; }
. "$VWARD_PROFILE_LIB"
vward_profile_load || exit 1

# DNS rules of the tunnel after a boot (fix.34.1, r6). 25.10 after a reboot Keenetic's DNS proxy
# took 1 of the 16 «ip name-server <server> <domain> on <tunnel>» lines of the configuration (the
# live ndnproxymain.conf), Instagram did not resolve; «no» and the same line again fixed it.
# With the tunnel up and the router up for 5 minutes, every such line of
# the running configuration must be in the live file (its server and domain on one line); the
# missing ones are given again, up to 3 tries a minute apart (none found: «unknown», nothing done). State in RAM (/tmp/vward-dns-rules).
# A completed check is valid for the checked version of the live file. Keenetic can lose
# bindings again when it rebuilds the file without rebooting.
# dns_rules_check in domain-lists.conf: 1 - the missing lines are given again (as before);
# 0 - no check at all; anything else, or no line - observation only (owner 08.11: the 16 rules are
# his, VWARD does not write them by default): the mismatch is compared and logged, nothing is sent.
dns_rules_check()
{
    DR=${VWARD_DNS_RULES_STATE:-/tmp/vward-dns-rules}
    DR_LOG=${VWARD_DNS_RULES_LOG:-$LOG}
    DR_RESULT='' DR_TRIES=0 DR_PREV_SIG=''
    [ ! -r "$DR" ] || while IFS='=' read -r K V; do
        case "$K" in RESULT) DR_RESULT=$V ;; TRIES) DR_TRIES=$V ;; SIGNATURE) DR_PREV_SIG=$V ;; esac
    done < "$DR"
    case "$DR_RESULT" in gave_up|off) return 0 ;; esac
    case "$DR_TRIES" in ''|*[!0-9]*) DR_TRIES=0 ;; esac
    DR_CONF=${VWARD_DOMAIN_LISTS_CONF:-/opt/etc/vward/route-engine/domain-lists.conf}
    DR_MODE=$(awk -F= '$1 == "dns_rules_check" {print $2; exit}' "$DR_CONF" 2>/dev/null)
    case "$DR_MODE" in
        0) printf 'RESULT=off\n' > "$DR"; return 0 ;;
        1) DR_MODE=act ;;
        *) DR_MODE=observe ;;
    esac
    DR_UP=
    read -r DR_UP _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}" || return 0
    DR_UP=${DR_UP%%.*}
    case "$DR_UP" in ''|*[!0-9]*) return 0 ;; esac
    [ "$DR_UP" -ge "${VWARD_DNS_RULES_DELAY:-300}" ] || return 0

    DR_LIVE=
    for f in ${VWARD_NDNPROXY_CONF:-/var/ndnproxymain.conf /tmp/ndnproxymain.conf}; do
        [ -r "$f" ] && { DR_LIVE=$f; break; }
    done
    if [ -z "$DR_LIVE" ]; then
        # Nothing to compare with: nothing is done (a check that cannot see says so, not «ok»).
        [ "$DR_RESULT" != no_live_file ] || return 0
        printf 'RESULT=no_live_file\nTRIES=%s\nAT=%s\n' "$DR_TRIES" "$NOW_EPOCH" > "$DR"
        echo "$NOW_TEXT|DNS_RULES result=no_live_file" >> "$DR_LOG"
        return 0
    fi
    DR_SIG=$(md5sum < "$DR_LIVE" 2>/dev/null) || return 0
    DR_SIG=${DR_SIG%% *}
    [ "$DR_SIG" != "$DR_PREV_SIG" ] || return 0
    [ "$DR_RESULT" != ok ] || DR_TRIES=0
    # Only «ip name-server»: its RCI subtree when proven (owner 08.11), else the whole config.
    if command -v vward_keenetic_part >/dev/null 2>&1 && DR_RUN=$(vward_keenetic_part nameservers 2>/dev/null) && [ -n "$DR_RUN" ]; then :
    else DR_RUN=$(vward_running_config 2>/dev/null) || return 0; fi
    [ -n "$DR_RUN" ] || return 0
    DR_RULES=$(printf '%s\n' "$DR_RUN" | tr -d '\r' | awk -v t="$VWARD_TUNNEL_INTERFACE" '
        $1 == "ip" && $2 == "name-server" && NF == 6 && $5 == "on" && $6 == t {print $3, tolower($4)}')
    DR_RUN=
    DR_WANT=$(printf '%s\n' "$DR_RULES" | grep -c .)
    DR_MISS=$(printf '%s\n' "$DR_RULES" | awk '
        function tok(l,  a, n, i) {n = split(tolower(l), a, /[^a-z0-9._-]+/); for (i = 1; i <= n; i++) {sub(/[.]+$/, "", a[i]); if (a[i] != "") have[FNR, a[i]] = 1}}
        NR == FNR {if (NF == 2) {srv[++m] = $1; dom[m] = $2}; next}
        {tok($0); lines = FNR}
        END {
            for (r = 1; r <= m; r++) {
                s = srv[r]; sub(/:[0-9]+$/, "", s); found = 0
                for (l = 1; l <= lines && !found; l++) if (have[l, s] && have[l, dom[r]]) found = 1
                if (!found) print srv[r], dom[r]
            }
        }' - "$DR_LIVE") || return 0
    # A rebuild during the comparison invalidates the result and any planned writes.
    DR_CURRENT_SIG=$(md5sum < "$DR_LIVE" 2>/dev/null) || return 0
    [ "${DR_CURRENT_SIG%% *}" = "$DR_SIG" ] || return 0
    DR_MISSN=$(printf '%s\n' "$DR_MISS" | grep -c .)
    DR_LIVEN=$((DR_WANT - DR_MISSN))
    if [ "$DR_MISSN" -eq 0 ]; then
        DR_RES=skipped
        DR_FIRST=$(printf '%s\n' "$DR_RULES" | awk 'NF == 2 {print $2; exit}')
        if [ -n "$DR_FIRST" ]; then
            DR_RES=no
            if "${VWARD_NSLOOKUP:-nslookup}" "$DR_FIRST" 127.0.0.1 2>/dev/null |
                awk '/^Name:/ {n = 1; next} n && /[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+/ {ok = 1} END {exit !ok}'; then
                DR_RES=yes
            fi
        fi
        printf 'RESULT=ok\nCONFIG=%s\nLIVE=%s\nTRIES=%s\nRESOLVES=%s\nAT=%s\nSIGNATURE=%s\n' "$DR_WANT" "$DR_LIVEN" "$DR_TRIES" "$DR_RES" "$NOW_EPOCH" "$DR_SIG" > "$DR"
        echo "$NOW_TEXT|DNS_RULES result=ok config=$DR_WANT live=$DR_LIVEN tries=$DR_TRIES resolves=$DR_RES" >> "$DR_LOG"
        return 0
    fi
    if [ "$DR_LIVEN" -eq 0 ]; then
        # Not one rule found: the file may be written otherwise than read here. Nothing is done.
        printf 'RESULT=unknown\nCONFIG=%s\nLIVE=0\nTRIES=%s\nAT=%s\nSIGNATURE=%s\n' "$DR_WANT" "$DR_TRIES" "$NOW_EPOCH" "$DR_SIG" > "$DR"
        echo "$NOW_TEXT|DNS_RULES result=unknown config=$DR_WANT live=0 file=$DR_LIVE" >> "$DR_LOG"
        return 0
    fi
    if [ "$DR_MODE" = observe ]; then
        # Observation: log what would be given again; do not send a command.
        printf 'RESULT=observed\nCONFIG=%s\nLIVE=%s\nTRIES=%s\nAT=%s\nSIGNATURE=%s\n' "$DR_WANT" "$DR_LIVEN" "$DR_TRIES" "$NOW_EPOCH" "$DR_SIG" > "$DR"
        echo "$NOW_TEXT|DNS_RULES result=mismatch_observed config=$DR_WANT live=$DR_LIVEN would_reapply=$DR_MISSN missing=$(printf '%s\n' "$DR_MISS" | awk 'NF == 2 {printf "%s%s", c, $2; c = ","}')" >> "$DR_LOG"
        return 0
    fi
    if [ "$DR_TRIES" -ge 3 ]; then
        printf 'RESULT=gave_up\nCONFIG=%s\nLIVE=%s\nTRIES=%s\nAT=%s\n' "$DR_WANT" "$DR_LIVEN" "$DR_TRIES" "$NOW_EPOCH" > "$DR"
        echo "$NOW_TEXT|DNS_RULES result=gave_up config=$DR_WANT live=$DR_LIVEN tries=$DR_TRIES" >> "$DR_LOG"
        return 0
    fi
    DR_FIX=0
    while read -r S D; do
        [ -n "$D" ] || continue
        ndmc -c "no ip name-server $S $D on $VWARD_TUNNEL_INTERFACE" >/dev/null 2>&1
        ndmc -c "ip name-server $S $D on $VWARD_TUNNEL_INTERFACE" >/dev/null 2>&1 && DR_FIX=$((DR_FIX + 1))
    done <<EOF_DR
$DR_MISS
EOF_DR
    command -v vward_keenetic_dirty >/dev/null 2>&1 && vward_keenetic_dirty
    DR_TRIES=$((DR_TRIES + 1))
    printf 'RESULT=reapplied\nCONFIG=%s\nLIVE=%s\nTRIES=%s\nAT=%s\n' "$DR_WANT" "$DR_LIVEN" "$DR_TRIES" "$NOW_EPOCH" > "$DR"
    echo "$NOW_TEXT|DNS_RULES result=mismatch config=$DR_WANT live=$DR_LIVEN reapplied=$DR_FIX try=$DR_TRIES missing=$(printf '%s\n' "$DR_MISS" | awk 'NF == 2 {printf "%s%s", c, $2; c = ","}')" >> "$DR_LOG"
}

# «dns-rules» (16.11.2026): the check above alone, scheduled by the components agent - not by
# this agent's own rounds: the VPN agent is off by default since fix.37, and
# the owner's Instagram rules stayed 1 of 16 after a reboot (www.instagram.com «имени нет» from the provider).
# The component gate does not apply to it; the tunnel's device must be up.
if [ "${1:-}" = dns-rules ]; then
    [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] || exit 0
    DRT_DEV=${VWARD_TUNNEL_DEVICE:-}
    if [ -n "$DRT_DEV" ]; then
        DRT_SYS=${VWARD_SYSFS_NET:-/sys/class/net}/$DRT_DEV
        [ -d "$DRT_SYS" ] || exit 0
        DRT_FLAGS=; [ ! -r "$DRT_SYS/flags" ] || read -r DRT_FLAGS < "$DRT_SYS/flags" 2>/dev/null || :
        case "$DRT_FLAGS" in 0x*) [ $((DRT_FLAGS & 1)) -eq 1 ] || exit 0 ;; esac
    fi
    vward_admission_enter dns-rules || exit $?
    trap 'vward_admission_leave' EXIT
    trap 'exit 130' HUP INT TERM
    DRT_LOCK=${VWARD_ROUTE_CHANGE_LOCK:-${VWARD_ROOT_PREFIX:-}/tmp/vward-route-change.lock}
    vward_lock_take "$DRT_LOCK" || exit 0
    trap 'vward_lock_release "$DRT_LOCK"; vward_admission_leave' EXIT
    # shellcheck disable=SC2046
    set -- $(date '+%s %Y-%m-%d %H:%M:%S')
    NOW_EPOCH=$1 NOW_TEXT="$2 $3" LOG=${VWARD_DNS_RULES_LOG:-/opt/var/log/vward-tunnel-health.log}
    dns_rules_check
    exit 0
fi

vward_component_gate tunnel-guard
vward_admission_enter tunnel-health || exit $?

# One clock read for the whole run, the quality check and the device map included.
# shellcheck disable=SC2046
set -- $(date '+%s %Y-%m-%d %H:%M:%S')
NOW_EPOCH=$1
NOW_TEXT="$2 $3"
VWARD_NOW=$NOW_EPOCH
export VWARD_NOW

# The tunnels' modules (AmneziaWG, VLESS) are kept running by the components agent.

# Every VPN connection pinged through its own device: the quality table of the Panel and
# the guard's choice of a fallback tunnel. In RAM; a few seconds, all tunnels at once.
[ ! -x /opt/bin/vward-tunnel-quality.sh ] || /opt/bin/vward-tunnel-quality.sh >/dev/null 2>&1 || :

# The health snapshot is rebuilt every minute, so it lives in RAM, not on USB.
DIR="${VWARD_TUNNEL_HEALTH_DIR:-/tmp/vward-tunnel-health}"
STATE="$DIR/state"
RCI_CACHE="$DIR/interface-rci-cache"
LOG="${VWARD_TUNNEL_HEALTH_LOG:-/opt/var/log/vward-tunnel-health.log}"
LOCK="${VWARD_TUNNEL_HEALTH_LOCK:-/tmp/vward-tunnel-health-watch.lock}"
SYSFS_NET="${VWARD_SYSFS_NET:-/sys/class/net}"

WG_IF="$VWARD_TUNNEL_DEVICE"

# Healthy WG only needs an NDM snapshot periodically.
# Any anomaly forces an immediate refresh.
RCI_REFRESH_INTERVAL=900

[ -d "$DIR" ] || mkdir -p "$DIR"

if ! mkdir "$LOCK" 2>/dev/null; then
    OLD=$(cat "$LOCK/pid" 2>/dev/null)

    if [ -n "$OLD" ] && kill -0 "$OLD" 2>/dev/null; then
        exit 0
    fi

    rm -rf "${LOCK:?}"
    mkdir "$LOCK" || exit 1
fi

echo $$ > "$LOCK/pid"

cleanup()
{
    rm -rf "${LOCK:?}"
    vward_admission_leave 2>/dev/null || true
}

trap cleanup EXIT
trap 'exit 1' HUP INT TERM


OLD_STATUS="UNKNOWN"
OLD_EVIDENCE=""
FAIL_COUNT=0
OK_COUNT=0

if [ -f "$STATE" ]; then
    while IFS='=' read -r K V; do
        case "$K" in
            STATUS) OLD_STATUS=$V ;;
            HTTP_EVIDENCE_VERSION) OLD_EVIDENCE=$V ;;
            FAIL_COUNT) FAIL_COUNT=$V ;;
            OK_COUNT) OK_COUNT=$V ;;
        esac
    done < "$STATE"
fi

# Previous producer counted any HTTP reply as success. Keep the prior file until the
# atomic next snapshot, but do not grant its old counts authority.
if [ "$OLD_EVIDENCE" != 2 ]; then
    OLD_STATUS="UNKNOWN"
    FAIL_COUNT=0
    OK_COUNT=0
fi

case "$FAIL_COUNT" in
    ''|*[!0-9]*) FAIL_COUNT=0 ;;
esac

case "$OK_COUNT" in
    ''|*[!0-9]*) OK_COUNT=0 ;;
esac


# Bounded plain HTTP reachability contract, not authenticated TLS or VPN identity.
# Cloudflare trace has the requested host and structured fields; a captive portal 200 is unknown.
trace_reply_ok()
{
    printf '%s\n' "$1" | LC_ALL=C awk -v host="${2#*://}" -v expected_scheme="${2%%://*}" '
        BEGIN {sub(/\/.*/, "", host)}
        function valid_ip(s, a,n,j,compressed,groups) {
            if (s !~ /:/) {
                n=split(s,a,"."); if (n!=4) return 0
                for(j=1;j<=4;j++) if(a[j]!~/^(0|[1-9][0-9]?[0-9]?)$/ || a[j]+0>255) return 0
                return 1
            }
            if (s!~/^[0-9A-Fa-f:]+$/ || s~/:::/) return 0
            compressed=(s~/::/); n=split(s,a,":"); groups=0
            for(j=1;j<=n;j++) if(a[j]!="") {if(length(a[j])>4) return 0; groups++}
            if (compressed) {sub(/::/,"X",s); return s!~/::/ && groups<8}
            return groups==8 && n==8
        }
        /^h=/ {h++; if (substr($0,3)==host) host_ok=1}
        /^ip=/ {ip++; if (valid_ip(substr($0,4))) ip_ok=1}
        /^loc=/ {loc++; if (substr($0,5)~/^[A-Z][A-Z]$/) loc_ok=1}
        /^colo=/ {colo++; if (substr($0,6)~/^[A-Z][A-Z][A-Z]$/) colo_ok=1}
        /^visit_scheme=/ {scheme++; if ($0=="visit_scheme=" expected_scheme) scheme_ok=1}
        END {exit !(h==1 && host_ok && ip==1 && ip_ok && loc==1 && loc_ok && colo==1 && colo_ok && scheme==1 && scheme_ok)}'
}

probe()
{
    URL="$1"

    PROBE_RC=0
    PROBE_HTTP_REPLY=$("${VWARD_CURL_BIN:-curl}" --http1.1 -4 -k \
      --noproxy '*' \
      --interface "$WG_IF" \
      --connect-timeout "${VWARD_PROBE_CONNECT:-4}" \
      --max-time "${VWARD_PROBE_MAX:-8}" \
      -sS --max-filesize 16384 -o - \
      -w '\n%{http_code}' "$URL" 2>/dev/null) || PROBE_RC=$?
    PROBE_HTTP_NL='
'
    PROBE_HTTP=${PROBE_HTTP_REPLY##*"$PROBE_HTTP_NL"}
    case "$PROBE_RC:$PROBE_HTTP" in
        0:200) trace_reply_ok "${PROBE_HTTP_REPLY%"$PROBE_HTTP_NL"*}" "$URL" && return 0 ;;
        7:000|28:000|52:000|55:000|56:000) return 1 ;;
    esac
    return 2
}




# ------------------------------------------------------------
# LOCAL INTERFACE STATE
# ------------------------------------------------------------

IF_EXISTS=0
CARRIER="unknown"
ADDR=""
FLAGS=""
LOCAL_IF_OK=0

if [ -d "$SYSFS_NET/$WG_IF" ]; then
    IF_EXISTS=1
    CARRIER=unknown
    [ ! -r "$SYSFS_NET/$WG_IF/carrier" ] || read -r CARRIER 2>/dev/null < "$SYSFS_NET/$WG_IF/carrier" || CARRIER=unknown

    # One process a minute instead of five: the address taken apart by the shell, the UP
    # flag read from sysfs (IFF_UP = 1), `ip link` only where sysfs has no flags.
    ADDR=$(ip -4 addr show dev "$WG_IF" 2>/dev/null)
    case "$ADDR" in
        *" inet "*) ADDR=${ADDR#* inet }; ADDR=${ADDR%% *} ;;
        *) ADDR= ;;
    esac

    UP_FLAG=0
    if [ -r "$SYSFS_NET/$WG_IF/flags" ] && read -r FLAGS 2>/dev/null < "$SYSFS_NET/$WG_IF/flags"; then
        case "$FLAGS" in 0x*) [ $((FLAGS & 1)) -eq 0 ] || UP_FLAG=1 ;; esac
    else
        case "$(ip link show "$WG_IF" 2>/dev/null)" in *UP*) UP_FLAG=1 ;; esac
    fi

    if [ "$CARRIER" = "1" ] && [ -n "$ADDR" ] && [ "$UP_FLAG" = 1 ]; then
        LOCAL_IF_OK=1
    fi
fi


# ------------------------------------------------------------
# REAL WG TRAFFIC
# ------------------------------------------------------------

P1=0
P2=0

# Through HTTP: whether pages pass needs no TLS, and Entware's OpenSSL 3.5.5 crashes on some
# routers («Illegal instruction», a Viva, 2026-10-11): every check through it said «dead».
PR1=0 PR2=0
probe "http://1.1.1.1/cdn-cgi/trace" || PR1=$?
probe "http://1.0.0.1/cdn-cgi/trace" || PR2=$?
[ "$PR1" != 0 ] || P1=1
[ "$PR2" != 0 ] || P2=1

NET_OK=0
NET_UNVERIFIED=0

if [ "$P1" -eq 1 ] || [ "$P2" -eq 1 ]; then
    NET_OK=1
elif [ "$PR1:$PR2" != 1:1 ]; then
    NET_UNVERIFIED=1
fi


# ------------------------------------------------------------
# CACHED KEENETIC STATE
# ------------------------------------------------------------

CONFIG_STATE="unknown"
LINK_STATE="unknown"
ONLINE_STATE="unknown"
HS=999999
LAST_RCI=0

if [ -f "$RCI_CACHE" ]; then
    while IFS='=' read -r K V; do
        case "$K" in
            CONFIG_STATE) CONFIG_STATE=$V ;;
            LINK_STATE) LINK_STATE=$V ;;
            ONLINE_STATE) ONLINE_STATE=$V ;;
            HANDSHAKE_AGE) HS=$V ;;
            LAST_RCI) LAST_RCI=$V ;;
        esac
    done < "$RCI_CACHE"
fi

[ -n "$CONFIG_STATE" ] || CONFIG_STATE="unknown"
[ -n "$LINK_STATE" ] || LINK_STATE="unknown"
[ -n "$ONLINE_STATE" ] || ONLINE_STATE="unknown"

case "$HS" in
    ''|*[!0-9]*) HS=999999 ;;
esac

case "$LAST_RCI" in
    ''|*[!0-9]*) LAST_RCI=0 ;;
esac

RCI_AGE=$((NOW_EPOCH - LAST_RCI))

case "$RCI_AGE" in
    -*)
        RCI_AGE=999999
        ;;
esac


# ------------------------------------------------------------
# RCI REFRESH POLICY
# ------------------------------------------------------------

NEED_RCI=0

[ "$LAST_RCI" -eq 0 ] && NEED_RCI=1
[ "$RCI_AGE" -ge "$RCI_REFRESH_INTERVAL" ] && NEED_RCI=1

# Any real/local anomaly gets an immediate authoritative snapshot.
[ "$LOCAL_IF_OK" -ne 1 ] && NEED_RCI=1
[ "$NET_OK" -ne 1 ] && NEED_RCI=1
[ "$OLD_STATUS" != "UP" ] && NEED_RCI=1

RCI_REFRESHED=0
RCI_OK=0

if [ "$NEED_RCI" -eq 1 ]; then

    # RCI first: ndmc would add a session line to the router's log every time.
    INFO=$(vward_interface_state "$VWARD_TUNNEL_INTERFACE" 2>/dev/null)

    if [ -n "$INFO" ]; then

        # Four lines, read by the shell.
        CONFIG_STATE= LINK_STATE= ONLINE_STATE= HS=
        { read -r CONFIG_STATE; read -r LINK_STATE; read -r ONLINE_STATE; read -r HS; } <<EOF_INFO
$INFO
EOF_INFO

        [ -n "$CONFIG_STATE" ] || CONFIG_STATE="unknown"
        [ -n "$LINK_STATE" ] || LINK_STATE="unknown"
        [ -n "$ONLINE_STATE" ] || ONLINE_STATE="unknown"

        case "$HS" in
            ''|*[!0-9]*) HS=999999 ;;
        esac

        CTMP="$RCI_CACHE.tmp.$$"

        {
            echo "CONFIG_STATE=$CONFIG_STATE"
            echo "LINK_STATE=$LINK_STATE"
            echo "ONLINE_STATE=$ONLINE_STATE"
            echo "HANDSHAKE_AGE=$HS"
            echo "LAST_RCI=$NOW_EPOCH"
        } > "$CTMP" &&
        mv "$CTMP" "$RCI_CACHE"

        LAST_RCI=$NOW_EPOCH
        RCI_AGE=0
        RCI_REFRESHED=1
        RCI_OK=1
    fi
fi


# ------------------------------------------------------------
# HEALTH DECISION
# ------------------------------------------------------------

IF_OK="$LOCAL_IF_OK"

HS_OK=0
[ "$HS" -le 300 ] && HS_OK=1

# Real traffic remains the primary criterion.
GOOD=0

if [ "$IF_OK" -eq 1 ] &&
   [ "$NET_OK" -eq 1 ]; then
    GOOD=1
fi

# Keenetic must carry it too: an OpkgTun switched off or without link in Keenetic routes nothing,
# while its program (Xray) still answers through the adapter.
if [ "$CONFIG_STATE" = down ] || [ "$LINK_STATE" = down ]; then
    GOOD=0
fi


if [ "$GOOD" -eq 1 ]; then

    FAIL_COUNT=0
    OK_COUNT=$((OK_COUNT + 1))

    if [ "$OLD_STATUS" = "DOWN" ] ||
       [ "$OLD_STATUS" = "RECOVERING" ]; then

        if [ "$OK_COUNT" -ge 2 ]; then
            STATUS="UP"
        else
            STATUS="RECOVERING"
        fi

    else
        STATUS="UP"
    fi

elif [ "$NET_UNVERIFIED" = 1 ] && [ "$IF_OK" = 1 ] &&
     [ "$CONFIG_STATE" != down ] && [ "$LINK_STATE" != down ]; then
    # Neither a working HTTP path nor two transport failures were proven.
    # Do not advance failure count or erase a prior confirmed failure.
    OK_COUNT=0
    STATUS="UNKNOWN"
else

    OK_COUNT=0
    FAIL_COUNT=$((FAIL_COUNT + 1))

    if [ "$FAIL_COUNT" -ge 2 ]; then
        STATUS="DOWN"
    else
        STATUS="DEGRADED"
    fi
fi


TMP_STATE="$STATE.tmp.$$"

{
    echo "STATUS=$STATUS"
    echo "HTTP_EVIDENCE_VERSION=2"
    echo "LAST_CHECK=$NOW_EPOCH"
    echo "FAIL_COUNT=$FAIL_COUNT"
    echo "OK_COUNT=$OK_COUNT"

    # Kept for the previous tunnel-guard state format.
    echo "CONFIG_STATE=${CONFIG_STATE:-unknown}"
    echo "LINK_STATE=${LINK_STATE:-unknown}"
    echo "ONLINE_STATE=${ONLINE_STATE:-unknown}"

    echo "INTERFACE_OK=$IF_OK"
    echo "LOCAL_IF_EXISTS=$IF_EXISTS"
    echo "LOCAL_CARRIER=$CARRIER"
    echo "LOCAL_ADDRESS=${ADDR:-none}"

    echo "HANDSHAKE_AGE=$HS"
    echo "HANDSHAKE_OK=$HS_OK"

    echo "PROBE_1=$P1"
    echo "PROBE_2=$P2"
    echo "NETWORK_OK=$NET_OK"

    echo "RCI_REFRESHED=$RCI_REFRESHED"
    echo "RCI_OK=$RCI_OK"
    echo "RCI_LAST=$LAST_RCI"
    echo "RCI_AGE=$RCI_AGE"
} > "$TMP_STATE" &&

mv "$TMP_STATE" "$STATE" || rm -f "$TMP_STATE"


if [ "$STATUS" != "$OLD_STATUS" ]; then
    echo "$NOW_TEXT|$OLD_STATUS->$STATUS|if=$IF_OK|hs=$HS|p1=$P1|p2=$P2|rci=$RCI_REFRESHED" \
        >> "$LOG"
fi





echo "WG_STATUS=$STATUS"
echo "Interface=$IF_OK Network=$NET_OK HandshakeAge=$HS"
echo "Probe1=$P1 Probe2=$P2"
echo "FailCount=$FAIL_COUNT OkCount=$OK_COUNT"
echo "RCI_Refreshed=$RCI_REFRESHED RCI_Age=$RCI_AGE"

exit 0
