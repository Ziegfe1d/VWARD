#!/bin/sh

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Who acts, for the journals of the programs it asks (one decision, one agent).
VWARD_ACTOR=network-agent
export VWARD_ACTOR


VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "VWARD runtime admission library is unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"
vward_component_gate tunnel-guard
VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "VWARD device profile library is unavailable" >&2; exit 1; }
. "$VWARD_PROFILE_LIB"
# The device library of an older release (a file-by-file update half done): read directly.
command -v vward_keenetic_config >/dev/null 2>&1 ||
    vward_keenetic_config() { "${VWARD_NDMC:-ndmc}" -c "show running-config" 2>/dev/null | tr -d '\r'; }
# The bell's history (fix.26); a library from before it records nothing, the agent works the same.
command -v vward_note >/dev/null 2>&1 || vward_note() { :; }
vward_profile_load || exit 1
vward_component_gate tunnel-guard
vward_admission_enter tunnel-guard || exit $?

MODE="AUTO"
# Observation mode of the network agent (fix.28.6): what it would do is written down, not done.
! command -v vward_agent_mode >/dev/null 2>&1 || [ "$(vward_agent_mode network)" = act ] || MODE="WATCH"

HEALTH="${VWARD_TUNNEL_HEALTH_STATE:-/tmp/vward-tunnel-health/state}"

DIR="${VWARD_TUNNEL_GUARD_DIR:-/opt/var/lib/vward/tunnel-guard}"
STATE="$DIR/state"
LOG="${VWARD_TUNNEL_GUARD_LOG:-/opt/var/log/vward-tunnel-guard.log}"
LOCK="${VWARD_TUNNEL_GUARD_LOCK:-/tmp/vward-tunnel-guard-guard.lock}"

WAN_IF="$VWARD_WAN_DEVICE"
WG_IF="$VWARD_TUNNEL_DEVICE"

MAX_HEALTH_AGE=180
# A tunnel is acted on (or an action proposed) only after it has stayed silent DOWN_CONFIRM
# minutes by the clock, not runs (sentinel events start this guard at once, so runs come in
# bursts), and only when the real-time watcher saw its link go down or lose its address in that
# time (owner 08.11: one minute of silence switched VPN off over a 1-2 s glitch). At least 3.
DOWN_CONFIRM=${VWARD_GUARD_DOWN_CONFIRM:-3}
case "$DOWN_CONFIRM" in ''|*[!0-9]*) DOWN_CONFIRM=3 ;; esac
[ "$DOWN_CONFIRM" -ge 3 ] || DOWN_CONFIRM=3
SENTINEL_EVENTS=${VWARD_SENTINEL_EVENTS:-/tmp/vward-sentinel-events}
DOWN_SINCE=
RECOVERY_INTERVAL=300
DISABLE_FILE="${VWARD_ETC:-/opt/etc/vward}/tunnel-guard.disabled"
# Several tunnels: when the one VWARD routes through dies, its routes go to the best other
# tunnel that answers (the quality samples); only with none alive do the lists go direct.
# When the first one answers again for 15 minutes, the routes come back to it.
FALLBACK_OFF="${VWARD_ETC:-/opt/etc/vward}/tunnel-fallback.disabled"
RETURN_OFF="${VWARD_ETC:-/opt/etc/vward}/tunnel-return.disabled"
FALLBACK="$DIR/fallback"
QUALITY=${VWARD_TUNNEL_QUALITY_BIN:-/opt/bin/vward-tunnel-quality.sh}
HELPER=${VWARD_CONSOLE_CONFIG_BIN:-/opt/bin/vward-console-config.sh}
# Routes and lists come back after 15 minutes of answers in a row, not 3: a tunnel that
# answers a few minutes and fails again moved 19 lists back and forth every quarter of an hour
# (Viva 2026-10-16, 38 moves each way a day; VWARD's routes 4 minutes after they left).
RETURN_STREAK=${VWARD_RETURN_STREAK:-15}
# Keenetic's own lists with their own tunnel (and services) move the same way, one by one:
# GROUP<TAB>FIRST TUNNEL<TAB>NOW ON<TAB>SINCE per list moved.
LISTS_FALLBACK="$DIR/lists-fallback"
ADAPTIVE_GROUP=AdaptiveAuto
LW=""

# engine_kick NAME: a tunnel of VWARD's own engines (Xray, AmneziaWG) does not carry anything
# after Keenetic switched its interface off and on (seen on Viva 2026-10-04 with Xray); its
# program starts afresh on the adapter. Other tunnels: nothing.
engine_of()
{
    vward_agent_engine "$1"
}

# The network agent decides, the components agent restarts (it alone touches programs): the
# request waits for it, at most 30 s.
engine_kick()
{
    engine_of "$1" >/dev/null || return 0
    vward_agent_ask "engine-${2:-restart}:$1" "${VWARD_AGENT_WAIT:-30}" || :
}

mkdir -p "$DIR"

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
    [ -z "${LW:-}" ] || rm -rf "${LW:?}"
    rm -rf "${LOCK:?}"
    vward_admission_leave 2>/dev/null || true
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM


# A page through a tunnel: through VLESS or AmneziaWG's engine a TLS answer from 1.1.1.1 takes
# seconds on this router; 2 s (as before) called a working tunnel dead and the guard switched it
# off (a router, 2026-10-07). The engine's own check waits 8 s.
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

probe_iface()
{
    IFACE="$1"
    URL="$2"

    PI_RC=0
    PI_HTTP_REPLY=$("${VWARD_CURL_BIN:-curl}" --http1.1 -4 -k \
      --noproxy '*' \
      --interface "$IFACE" \
      --connect-timeout "${VWARD_PROBE_CONNECT:-4}" \
      --max-time "${VWARD_PROBE_MAX:-8}" \
      -sS --max-filesize 16384 -o - \
      -w '\n%{http_code}' "$URL" 2>/dev/null) || PI_RC=$?
    PI_HTTP_NL='
'
    PI_HTTP=${PI_HTTP_REPLY##*"$PI_HTTP_NL"}
    case "$PI_RC:$PI_HTTP" in
        0:200) trace_reply_ok "${PI_HTTP_REPLY%"$PI_HTTP_NL"*}" "$URL" && return 0 ;;
        7:000|28:000|52:000|55:000|56:000) return 1 ;;
    esac
    # Redirect, unexpected HTTP status or a local curl error proves neither path nor outage.
    return 2
}

# Both independently bound numeric probes must confirm failure before an outage action.
probe_pair()
{
    PP1=0 PP2=0
    probe_iface "$1" "http://1.1.1.1/cdn-cgi/trace" || PP1=$?
    [ "$PP1" != 0 ] || return 0
    probe_iface "$1" "http://1.0.0.1/cdn-cgi/trace" || PP2=$?
    [ "$PP2" != 0 ] || return 0
    [ "$PP1:$PP2" = 1:1 ] && return 1
    return 2
}

# Through HTTP: whether pages pass needs no TLS, and Entware's OpenSSL 3.5.5 crashes on some
# routers («Illegal instruction», a Viva, 2026-10-11): every check through it said «dead».
wan_ok()
{
    WAN_PROBE_RC=0
    probe_pair "$WAN_IF" || WAN_PROBE_RC=$?
    return "$WAN_PROBE_RC"
}


# The tunnel answers, and Keenetic carries it: the program of an OpkgTun (Xray) answers through
# its adapter even while Keenetic has the tunnel switched off or without link, and then routes
# nothing into it (VLESS, a Viva 2026-10-12: «working» for VWARD, every site direct).
wg_ok()
{
    probe_pair "$WG_IF" || return $?
    WO_CONF= WO_LINK=
    { read -r WO_CONF; read -r WO_LINK; } <<WO_EOF
$(vward_interface_state "$VWARD_TUNNEL_INTERFACE" 2>/dev/null)
WO_EOF
    [ "$WO_CONF" != down ] && [ "$WO_LINK" != down ]
}


# wg_wait SECONDS: the tunnel answers within that many seconds. A restarted engine (VLESS,
# AmneziaWG) needs a while before pages open; one look 4 s after the restart failed every time,
# so a tunnel switched off by the guard was never let back (up, 12 s, down again, on a router).
wg_wait()
{
    ww_end=$(( $(date +%s) + ${1:-0} ))
    while :; do
        ww_rc=0
        wg_ok || ww_rc=$?
        [ "$ww_rc" != 0 ] || return 0
        [ "$(date +%s)" -lt "$ww_end" ] || return "$ww_rc"
        sleep 3
    done
}


# fallback_pick: another tunnel answering in its last two samples, least loss, then fastest.
fallback_pick()
{
    [ ! -e "$FALLBACK_OFF" ] && [ -x "$QUALITY" ] && [ -x "$HELPER" ] || return 1
    "$QUALITY" summary 2>/dev/null |
        awk -F '\t' -v cur="$VWARD_TUNNEL_INTERFACE" '$1 != cur && $5 >= 2 && $3 < 100 {print $7 "\t" ($8 == "-" ? 99999 : $8) "\t" $1}' |
        sort -n -k1,1 -k2,2 | head -n 1 | cut -f3
}

# switch_to TUNNEL: VWARD's routes to TUNNEL, the Panel's own «Использовать для маршрутов».
switch_to()
{
    VWARD_TUNNEL_BY_GUARD=1 "$HELPER" tunnel "$1" 2>/dev/null | tail -n 1 | grep -q '^result=changed'
}

# lists_best EXCLUDE: the best tunnel answering in its last two samples, EXCLUDE aside.
lists_best()
{
    awk -F '\t' -v x="$1" '$1 != x && $5 >= 2 && $3 < 100 {print $7 "\t" ($8 == "-" ? 99999 : $8) "\t" $1}' "$LW/q" |
        sort -n -k1,1 -k2,2 | head -n 1 | cut -f3
}

# lists_move GROUP TUNNEL: the Panel's own «Маршрут списка», verified by the helper.
lists_move()
{
    [ "$MODE" = AUTO ] || { vward_agent_acts network "list-move:$1" "Перевести список «$1» на туннель $2"; return 1; }
    VWARD_TUNNEL_BY_GUARD=1 VWARD_GUARD_EXPECTED_FROM="$3" VWARD_SAVE_LATER=1 "$HELPER" domain-list "$1" "$2" </dev/null 2>/dev/null | tail -n 1 | grep -q '^result=changed'
}

# lists_save: the lists moved in this run kept in Keenetic's saved configuration, once for all
# of them; a busy Keenetic that does not save now is asked again on the next run (SAVE_PENDING).
SAVE_PENDING="$DIR/lists-save.pending"
lists_save()
{
    "${VWARD_NDMC:-ndmc}" -c "system configuration save" </dev/null >/dev/null 2>&1 && { rm -f "$SAVE_PENDING"; return 0; }
    sleep "${VWARD_LISTS_SAVE_RETRY:-5}"
    "${VWARD_NDMC:-ndmc}" -c "system configuration save" </dev/null >/dev/null 2>&1 && { rm -f "$SAVE_PENDING"; return 0; }
    [ -e "$SAVE_PENDING" ] ||
        echo "$NOW_TEXT|LISTS_SAVE_LATER|moved=$LISTS_MOVED|back=$LISTS_BACK|Keenetic did not save: asked again on the next run" >> "$LOG"
    : > "$SAVE_PENDING"
}

# A list routed to a tunnel that failed its last two samples goes to the best tunnel that
# answers; back when its tunnel answers 15 minutes in a row. All lists of a run are saved once. VWARD's own group and
# AdaptiveAuto follow VWARD's tunnel (switch_to); with no tunnel answering the list stays
# (Keenetic's «auto» route takes it past the dead tunnel).
lists_fallback()
{
    [ "$MODE" = AUTO ] && [ -x "$QUALITY" ] && [ -x "$HELPER" ] || return 0
    # One tunnel and nothing moved before: nowhere to move a list, and no process spent
    # finding it out (the quality check writes the tunnels it pinged, one per line).
    if [ -r "$QUALITY_MAP" ] && [ ! -s "$LISTS_FALLBACK" ]; then
        lf_n=0
        while read -r _; do lf_n=$((lf_n + 1)); done < "$QUALITY_MAP"
        [ "$lf_n" -ge 2 ] || return 0
    fi
    LW=$(mktemp -d /tmp/vward-guard-lists.XXXXXX 2>/dev/null) || { LW=""; return 0; }
    "$QUALITY" summary > "$LW/q" 2>/dev/null
    # Nothing moved and no tunnel failing: the router's configuration is not read at all.
    if [ ! -s "$LISTS_FALLBACK" ]; then
        [ ! -e "$FALLBACK_OFF" ] && awk -F '\t' '$11 >= 2 {f = 1} END {exit f ? 0 : 1}' "$LW/q" || return 0
    fi
    # Only dns-proxy is needed: its RCI subtree when proven (owner 08.11), else the whole config.
    { if command -v vward_keenetic_parts >/dev/null 2>&1; then vward_keenetic_parts dnsproxy; else vward_keenetic_config; fi; } > "$LW/rc"
    grep -q '^dns-proxy' "$LW/rc" || return 0
    # Only ordinary single-row AUTO routes participate in automatic list
    # fallback. Reject (Exclusive) and ambiguous/unrecognized options must
    # not be stripped by the ordinary domain-list route helper. The helper
    # checks again under CHANGE because this discovery snapshot can be old.
    awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" {
            k=tolower($3)
            if (++n[k]==1) {order[++total]=k; g[k]=$3; t[k]=$4}
            if (NF!=5 || $5!="auto") bad[k]=1
        }
        END {for(i=1;i<=total;i++) {k=order[i];if(n[k]==1 && !bad[k]) print g[k] "\t" t[k]}}' "$LW/rc" > "$LW/routes"
    lf_tab=$(printf '\t')
    : > "$LW/keep"
    # 1. Lists moved before: back to their tunnel when it answers; forgotten when someone
    #    routed them elsewhere since.
    if [ -s "$LISTS_FALLBACK" ]; then
        while IFS="$lf_tab" read -r g from to at; do
            [ -n "$g" ] && [ -n "$from" ] && [ -n "$to" ] || continue
            case "$g$from$to$at" in *[!A-Za-z0-9_.-]*) continue ;; esac
            grep -Fqx "$g$lf_tab$to" "$LW/routes" || continue
            # Its first tunnel was deleted: nowhere to come back to, the move is forgotten.
            if [ -s "$LW/rc" ] && ! grep -qx "interface $from" "$LW/rc"; then
                echo "$NOW_TEXT|LIST_FALLBACK_FORGOTTEN|list=$g|on=$to|gone=$from" >> "$LOG"
                continue
            fi
            ok=$(awk -F '\t' -v n="$from" '$1 == n {print $5}' "$LW/q")
            if [ ! -e "$RETURN_OFF" ] && [ "${ok:-0}" -ge "$RETURN_STREAK" ] 2>/dev/null && lists_move "$g" "$from" "$to"; then
                LISTS_BACK=$((LISTS_BACK + 1))
                echo "$NOW_TEXT|LIST_RETURN|list=$g|to=$from|from=$to" >> "$LOG"
                continue
            fi
            printf '%s\t%s\t%s\t%s\n' "$g" "$from" "$to" "$at" >> "$LW/keep"
        done < "$LISTS_FALLBACK"
    fi
    # 2. Lists on a tunnel that stopped answering.
    if [ ! -e "$FALLBACK_OFF" ]; then
        while IFS="$lf_tab" read -r g t; do
            case "$g" in ''|"$ADAPTIVE_GROUP"|*[!A-Za-z0-9_.-]*) continue ;; esac
            [ "$g" != "${VWARD_POLICY_GROUP:-}" ] || continue
            fails=$(awk -F '\t' -v n="$t" '$1 == n {print $11}' "$LW/q")
            [ "${fails:-0}" -ge 2 ] 2>/dev/null || continue
            alt=$(lists_best "$t")
            [ -n "$alt" ] && lists_move "$g" "$alt" "$t" || continue
            LISTS_MOVED=$((LISTS_MOVED + 1))
            echo "$NOW_TEXT|LIST_FALLBACK|list=$g|to=$alt|from=$t" >> "$LOG"
            # A list moved on again keeps its first tunnel; one back on it is forgotten.
            from=$(awk -F '\t' -v g="$g" '$1 == g {print $2; exit}' "$LW/keep")
            awk -F '\t' -v g="$g" '$1 != g' "$LW/keep" > "$LW/k2" && mv -f "$LW/k2" "$LW/keep"
            [ "${from:-$t}" = "$alt" ] || printf '%s\t%s\t%s\t%s\n' "$g" "${from:-$t}" "$alt" "$NOW" >> "$LW/keep"
        done < "$LW/routes"
    fi
    [ $((LISTS_MOVED + LISTS_BACK)) = 0 ] || lists_save
    # Written only when it changes: the state directory is on the USB stick.
    if [ ! -s "$LW/keep" ]; then
        rm -f "$LISTS_FALLBACK"
    elif [ "$(cat "$LW/keep")" != "$(cat "$LISTS_FALLBACK" 2>/dev/null)" ]; then
        cp "$LW/keep" "$LISTS_FALLBACK.tmp.$$" && mv -f "$LISTS_FALLBACK.tmp.$$" "$LISTS_FALLBACK"
    fi
    return 0
}

LISTS_MOVED=0
LISTS_BACK=0
QUALITY_MAP="${VWARD_TUNNEL_QUALITY_DIR:-/tmp/vward-tunnel-quality}/map"

# «Выбирать лучший туннель» (off by default: a switch breaks open connections): VWARD's routes
# go to a tunnel clearly better by the criterion (30%), after it stays better 15 minutes,
# at most once in 30 minutes. The state is in RAM: after a reboot it starts over.
AUTO_CONF="${VWARD_ETC:-/opt/etc/vward}/tunnel-auto.conf"
QSTATE=${VWARD_TUNNEL_AUTO_STATE:-/tmp/vward-tunnel-auto}
AUTO_BETTER=30
AUTO_HOLD=900
AUTO_GAP=1800
QUALITY_FROM=""

auto_conf()
{
    v=$(awk -F= -v k="$1" '$1 == k {print substr($0, index($0, "=") + 1); exit}' "$AUTO_CONF" 2>/dev/null)
    printf '%s\n' "${v:-$2}"
}

# quality_pick CRITERION: the tunnel clearly better than the current one, or nothing. Only
# tunnels with 15 samples and answering now. Score, lower is better:
#   ping      average + 2 × jitter + 20 × loss%
#   speed     10000 / Mbit/s + 20 × loss% (only tunnels with a measured speed)
#   balanced  (average + jitter + 20 × loss%) / (1 + Mbit/s / 50), the speed where measured
quality_pick()
{
    "$QUALITY" summary 2>/dev/null | awk -F '\t' -v cur="$VWARD_TUNNEL_INTERFACE" -v c="$1" -v pct="$AUTO_BETTER" '
        $6 >= 15 && $5 >= 2 && $3 < 100 && $8 != "-" {
            j = ($9 == "-" ? 0 : $9); sp = ($12 == "" || $12 == "-" ? 0 : $12 + 0)
            if (c == "ping") s = $8 + 2 * j + 20 * $7
            else if (c == "speed") { if (sp <= 0) next; s = 10000 / sp + 20 * $7 }
            else { s = $8 + j + 20 * $7; if (sp > 0) s = s / (1 + sp / 50) }
            if ($1 == cur) { cs = s; have = 1 }
            else if (best == "" || s < bs) { best = $1; bs = s }
        }
        END { if (best != "" && have && bs <= cs * (100 - pct) / 100) print best }'
}

quality_step()
{
    if [ "$MODE" != AUTO ] || [ "$(auto_conf ENABLED 0)" != 1 ] || [ ! -x "$QUALITY" ] || [ ! -x "$HELPER" ]; then
        rm -f "$QSTATE"
        return 0
    fi
    Q_BETTER="" Q_SINCE=0 Q_LAST=0 Q_FROM="" Q_TO=""
    if [ -f "$QSTATE" ]; then
        while IFS='=' read -r K V; do
            case "$K" in BETTER) Q_BETTER=$V ;; SINCE) Q_SINCE=$V ;; LAST) Q_LAST=$V ;; FROM) Q_FROM=$V ;; TO) Q_TO=$V ;; esac
        done < "$QSTATE"
    fi
    case "$Q_SINCE" in ''|*[!0-9]*) Q_SINCE=0 ;; esac
    case "$Q_LAST" in ''|*[!0-9]*) Q_LAST=0 ;; esac
    b=$(quality_pick "$(auto_conf CRITERION balanced)")
    if [ -z "$b" ]; then
        Q_BETTER="" Q_SINCE=0
    elif [ "$b" != "$Q_BETTER" ]; then
        Q_BETTER=$b Q_SINCE=$NOW
    elif [ $((NOW - Q_SINCE)) -ge "$AUTO_HOLD" ] && [ $((NOW - Q_LAST)) -ge "$AUTO_GAP" ]; then
        if switch_to "$b"; then
            ACTION="QUALITY_SWITCH"
            FALLBACK_TO=$b QUALITY_FROM=$VWARD_TUNNEL_INTERFACE
            Q_FROM=$VWARD_TUNNEL_INTERFACE Q_TO=$b Q_LAST=$NOW Q_BETTER="" Q_SINCE=0
        else
            ACTION="QUALITY_SWITCH_ERROR"
        fi
    fi
    # In RAM: rewritten every minute is fine.
    printf 'BETTER=%s\nSINCE=%s\nLAST=%s\nFROM=%s\nTO=%s\n' "$Q_BETTER" "$Q_SINCE" "$Q_LAST" "$Q_FROM" "$Q_TO" > "$QSTATE.tmp.$$" &&
        mv -f "$QSTATE.tmp.$$" "$QSTATE"
}

FALLBACK_FROM=""
FALLBACK_AT=0
FALLBACK_TO=""
if [ -f "$FALLBACK" ]; then
    while IFS='=' read -r K V; do
        case "$K" in
            FROM) FALLBACK_FROM=$V ;;
            AT) FALLBACK_AT=$V ;;
        esac
    done < "$FALLBACK"
fi
case "$FALLBACK_FROM" in *[!A-Za-z0-9_.-]*) FALLBACK_FROM="" ;; esac
# The first tunnel was deleted since: nothing to come back to.
# An empty answer (ndmc failed) proves nothing and keeps the memory.
FB_RC=""
[ -z "$FALLBACK_FROM" ] || FB_RC=$(vward_keenetic_config)
if [ -n "$FALLBACK_FROM" ] && [ -n "$FB_RC" ] && ! printf '%s\n' "$FB_RC" | grep -qx "interface $FALLBACK_FROM"; then
    echo "$(date '+%Y-%m-%d %H:%M:%S')|FALLBACK_FORGOTTEN|gone=$FALLBACK_FROM" >> "$LOG"
    FALLBACK_FROM="" FALLBACK_AT=0
    rm -f "$FALLBACK"
fi

DOWN_STREAK=0
FAILOPEN_ACTIVE=0
LAST_RECOVERY_TEST=0
# When and why the guard switched the tunnel off: the Panel tells the owner (and the guard
# turns it back on); kept across reboots like the rest of the state.
FAILOPEN_AT=
FAILOPEN_REASON=

OLD_MODE=""
OLD_ACTION=""

if [ -f "$STATE" ]; then
    while IFS='=' read -r K V; do
        case "$K" in
            MODE) OLD_MODE=$V ;;
            DOWN_STREAK) DOWN_STREAK=$V ;;
            DOWN_SINCE) DOWN_SINCE=$V ;;
            FAILOPEN_ACTIVE) FAILOPEN_ACTIVE=$V ;;
            LAST_RECOVERY_TEST) LAST_RECOVERY_TEST=$V ;;
            LAST_ACTION) OLD_ACTION=$V ;;
            FAILOPEN_AT) FAILOPEN_AT=$V ;;
            FAILOPEN_REASON) FAILOPEN_REASON=$V ;;
        esac
    done < "$STATE"
fi
OLD_STREAK=$DOWN_STREAK OLD_ACTIVE=$FAILOPEN_ACTIVE OLD_RECOVERY=$LAST_RECOVERY_TEST OLD_FO_AT=$FAILOPEN_AT
case "$FAILOPEN_AT" in *[!0-9]*) FAILOPEN_AT= ;; esac
case "$FAILOPEN_REASON" in *[!a-z_,]*) FAILOPEN_REASON= ;; esac

case "$DOWN_STREAK" in
    ''|*[!0-9]*) DOWN_STREAK=0 ;;
esac
case "$DOWN_SINCE" in *[!0-9]*) DOWN_SINCE= ;; esac
OLD_SINCE=$DOWN_SINCE

# sentinel_saw_down: the watcher noted «link DEV down» or «addr DEV lost» of the tunnel's device
# since the silence began, or up to 10 minutes before it (the link goes down at once; the health
# check notices the silence a few minutes later).
sentinel_saw_down()
{
    ssd_at=
    [ -r "$SENTINEL_EVENTS/$WG_IF.down" ] && read -r ssd_at < "$SENTINEL_EVENTS/$WG_IF.down" 2>/dev/null || return 1
    case "$ssd_at" in ''|*[!0-9]*) return 1 ;; esac
    [ "$ssd_at" -ge $(( ${DOWN_SINCE:-$NOW} - 600 )) ]
}

case "$FAILOPEN_ACTIVE" in
    1) ;;
    *) FAILOPEN_ACTIVE=0 ;;
esac

case "$LAST_RECOVERY_TEST" in
    ''|*[!0-9]*) LAST_RECOVERY_TEST=0 ;;
esac


NOW=$(date +%s)
NOW_TEXT=$(date '+%Y-%m-%d %H:%M:%S')

ACTION="NONE"

# Аварийный ручной запрет автоматики.
if [ -f "$DISABLE_FILE" ]; then

    RESTORED=0

    # Если WG был выключен именно Fail-Open автоматом,
    # при аварийном запрете автоматики сначала возвращаем его UP.
    if [ "$FAILOPEN_ACTIVE" -eq 1 ]; then
        if "${VWARD_NDMC:-ndmc}" -c "interface $VWARD_TUNNEL_INTERFACE up" >/dev/null 2>&1; then
            RESTORED=1
            engine_kick "$VWARD_TUNNEL_INTERFACE"
            sleep 4
        fi
    fi

    FAILOPEN_ACTIVE=0
    DOWN_STREAK=0

    if [ "$OLD_MODE|$OLD_STREAK|$OLD_ACTIVE|$OLD_RECOVERY|$OLD_ACTION" != "$MODE|0|0|0|DISABLED_BY_USER" ]; then
        TMP="$STATE.tmp.$$"
        {
            echo "MODE=$MODE"
            echo "DOWN_STREAK=0"
            echo "FAILOPEN_ACTIVE=0"
            echo "LAST_RECOVERY_TEST=0"
            echo "LAST_ACTION=DISABLED_BY_USER"
            echo "LAST_RUN=$NOW"
        } > "$TMP" &&
        mv "$TMP" "$STATE" || rm -f "$TMP"
    fi

    if [ "$OLD_ACTION" != DISABLED_BY_USER ] || [ "$RESTORED" = 1 ]; then
        echo "$NOW_TEXT|DISABLED_BY_USER|restored=$RESTORED" >> "$LOG"
    fi

    echo "ACTION=DISABLED_BY_USER"
    echo "RestoredWG=$RESTORED"
    echo "Mode=$MODE"

    rm -rf "${LOCK:?}"
    exit 0
fi
WG_STATUS="UNKNOWN"
CONFIG_STATE="unknown"
AGE="NA"


if [ ! -f "$HEALTH" ]; then

    ACTION="NO_HEALTH_STATE"
    DOWN_STREAK=0

else

    WG_STATUS=""
    LAST_CHECK=""
    CONFIG_STATE=""
    HEALTH_EVIDENCE=""

    while IFS='=' read -r K V; do
        case "$K" in
            STATUS) WG_STATUS=$V ;;
            LAST_CHECK) LAST_CHECK=$V ;;
            CONFIG_STATE) CONFIG_STATE=$V ;;
            HTTP_EVIDENCE_VERSION) HEALTH_EVIDENCE=$V ;;
        esac
    done < "$HEALTH"

    [ -n "$CONFIG_STATE" ] || CONFIG_STATE="unknown"

    case "$LAST_CHECK" in
        ''|*[!0-9]*) AGE=999999 ;;
        *) AGE=$((NOW - LAST_CHECK)) ;;
    esac


    if [ "$HEALTH_EVIDENCE" != 2 ]; then
        # A previous producer counted HTTP redirects as successful; neither old UP nor DOWN
        # can authorize a route action until the new health producer takes a fresh sample.
        ACTION="UNKNOWN_HEALTH"
        DOWN_STREAK=0
    elif [ "$AGE" -gt "$MAX_HEALTH_AGE" ]; then

        ACTION="HEALTH_STALE"
        DOWN_STREAK=0

    else

        case "$WG_STATUS" in

            UP)
                DOWN_STREAK=0

                if [ "$FAILOPEN_ACTIVE" -eq 1 ]; then
                    if [ "$MODE" = "AUTO" ]; then
                        ACTION="FAILOPEN_RESTORED"
                        # The tunnel answers, but the guard took it down: it must not stay
                        # switched off in Keenetic once the guard forgets it did that.
                        if [ "$CONFIG_STATE" != "up" ] &&
                           ! "${VWARD_NDMC:-ndmc}" -c "interface $VWARD_TUNNEL_INTERFACE up" >/dev/null 2>&1; then
                            ACTION="FAILOPEN_RESTORE_UP_ERROR"
                        fi
                    else
                        ACTION="WOULD_RESTORE"
                    fi

                    [ "$ACTION" = "FAILOPEN_RESTORE_UP_ERROR" ] || FAILOPEN_ACTIVE=0
                elif [ -n "$FALLBACK_FROM" ] && [ "$FALLBACK_FROM" != "$VWARD_TUNNEL_INTERFACE" ] &&
                     [ "$MODE" = "AUTO" ] && [ ! -e "$RETURN_OFF" ] && [ -x "$QUALITY" ] &&
                     [ "$("$QUALITY" summary 2>/dev/null | awk -F '\t' -v n="$FALLBACK_FROM" '$1 == n {print $5}')" -ge "$RETURN_STREAK" ] 2>/dev/null; then
                    # The first tunnel answers again: the routes go back to it.
                    if switch_to "$FALLBACK_FROM"; then
                        ACTION="FALLBACK_RETURN"
                        FALLBACK_TO=$FALLBACK_FROM
                        FALLBACK_FROM=""
                    else
                        ACTION="FALLBACK_RETURN_ERROR"
                    fi
                else
                    ACTION="KEEP_UP"
                    [ -n "$FALLBACK_FROM" ] || quality_step
                fi
                ;;


            RECOVERING)
                DOWN_STREAK=0
                ACTION="WAIT_RECOVERING"
                ;;


            DEGRADED)
                DOWN_STREAK=0
                ACTION="WAIT_DEGRADED"
                ;;


            DOWN)

                # Если WG выключен не нашим автоматом — не вмешиваемся.
                if [ "$FAILOPEN_ACTIVE" -eq 0 ] &&
                   [ "$CONFIG_STATE" != "up" ]; then

                    DOWN_STREAK=0
                    ACTION="INTERFACE_DISABLED_EXTERNAL"


                elif [ "$FAILOPEN_ACTIVE" -eq 0 ]; then

                    # Сначала убеждаемся, что сам интернет жив.
                    if ! wan_ok; then

                        DOWN_STREAK=0
                        ACTION="HOLD_WAN_DOWN"
                        [ "$WAN_PROBE_RC" != 2 ] || ACTION="HOLD_WAN_UNVERIFIED"

                    else

                        DOWN_STREAK=$((DOWN_STREAK + 1))
                        [ -n "$DOWN_SINCE" ] || DOWN_SINCE=$NOW

                        if [ $((NOW - DOWN_SINCE)) -lt $((DOWN_CONFIRM * 60 - 30)) ]; then

                            ACTION="WAIT_DOWN_CONFIRM"

                        elif ! sentinel_saw_down; then

                            # Silent, but its link never went down: no action, said so.
                            ACTION="WAIT_SENTINEL_CONFIRM"

                        else

                            # Финальная защита от устаревшего health-state.
                            WG_CURRENT_RC=0 WG_WAIT_RC=1
                            wg_ok || WG_CURRENT_RC=$?
                            if [ "$WG_CURRENT_RC" = 0 ]; then

                                DOWN_STREAK=0
                                ACTION="ABORT_WG_RECOVERED"

                            elif [ "$WG_CURRENT_RC" = 2 ]; then
                                DOWN_STREAK=0
                                ACTION="HOLD_WG_UNVERIFIED"

                            # A tunnel of VWARD's own engine: its program starts afresh first;
                            # only a tunnel that stays silent after it goes direct.
                            elif [ "$MODE" = "AUTO" ] && engine_of "$VWARD_TUNNEL_INTERFACE" >/dev/null &&
                                 { engine_kick "$VWARD_TUNNEL_INTERFACE" kick; WG_WAIT_RC=0; wg_wait "${VWARD_GUARD_KICK_WAIT:-20}" || WG_WAIT_RC=$?; [ "$WG_WAIT_RC" = 0 ]; }; then

                                DOWN_STREAK=0
                                ACTION="ENGINE_RESTARTED"

                            elif [ "$WG_WAIT_RC" = 2 ]; then
                                DOWN_STREAK=0
                                ACTION="HOLD_WG_UNVERIFIED"

                            elif [ "$MODE" = "AUTO" ] && ALT=$(fallback_pick) && [ -n "$ALT" ] && switch_to "$ALT"; then
                                # Another tunnel answers: VWARD's routes go there, nothing goes direct.
                                [ -n "$FALLBACK_FROM" ] || FALLBACK_FROM=$VWARD_TUNNEL_INTERFACE
                                FALLBACK_AT=$NOW
                                FALLBACK_TO=$ALT
                                DOWN_STREAK=0
                                ACTION="FALLBACK_SWITCH"
                            elif [ "$MODE" = "AUTO" ]; then

                                # Why, for the Panel: silent; what was tried; why not another tunnel.
                                FO_REASON=silent
                                case "$(engine_of "$VWARD_TUNNEL_INTERFACE")" in
                                    *vless*) FO_REASON="$FO_REASON,restart_servers" ;;
                                    ?*) FO_REASON="$FO_REASON,restart" ;;
                                esac
                                if [ -e "$FALLBACK_OFF" ]; then FO_REASON="$FO_REASON,fallback_off"; else FO_REASON="$FO_REASON,no_fallback"; fi
                                if "${VWARD_NDMC:-ndmc}" -c "interface $VWARD_TUNNEL_INTERFACE down" \
                                   >/dev/null 2>&1; then

                                    FAILOPEN_AT=$NOW FAILOPEN_REASON=$FO_REASON
                                    FAILOPEN_ACTIVE=1
                                    LAST_RECOVERY_TEST=$NOW
                                    ACTION="FAILOPEN_DOWN"
                                    vward_note warn "«{t}» выключен агентом VPN" \
                                        "Не отвечал, перезапуск не помог. Сайты из списков идут напрямую; агент проверяет туннель раз в 5 минут и включит его сам." \
                                        "t-$VWARD_TUNNEL_INTERFACE"
                                else
                                    ACTION="FAILOPEN_DOWN_ERROR"
                                fi

                            else

                                # Watching only: the tunnel stays as it is, the action is proposed.
                                # The streak stays, so the next minutes do not count up again; the
                                # line goes to the journal once an hour (below).
                                ACTION="WOULD_DOWN"
                                case "$VWARD_TUNNEL_INTERFACE" in
                                    OpkgTun[0-9]|OpkgTun[0-9][0-9])
                                        engine_of "$VWARD_TUNNEL_INTERFACE" >/dev/null || ACTION="WOULD_DOWN_LOST" ;;
                                esac
                                if [ "$ACTION" = WOULD_DOWN_LOST ]; then
                                    vward_agent_acts network "tunnel-down:$VWARD_TUNNEL_INTERFACE" \
                                        "Туннель $VWARD_TUNNEL_INTERFACE без настроек (модуль VPN его не знает): назначьте другой туннель по умолчанию" || :
                                else
                                    vward_agent_acts network "tunnel-down:$VWARD_TUNNEL_INTERFACE" \
                                        "Туннель $VWARD_TUNNEL_INTERFACE не отвечает: перезапустить его, перевести маршруты на другой туннель или выключить, чтобы сайты из списков шли напрямую" || :
                                fi
                            fi
                        fi
                    fi


                else

                    # Интерфейс ранее был выключен нашим fail-open.
                    SINCE=$((NOW - LAST_RECOVERY_TEST))

                    if [ "$SINCE" -lt "$RECOVERY_INTERVAL" ]; then

                        if [ "$MODE" = "AUTO" ]; then
                            ACTION="STAY_DOWN"
                        else
                            ACTION="WOULD_STAY_DOWN"
                        fi

                    elif ! wan_ok; then

                        LAST_RECOVERY_TEST=$NOW
                        ACTION="RECOVERY_HOLD_WAN_DOWN"
                        [ "$WAN_PROBE_RC" != 2 ] || ACTION="RECOVERY_HOLD_WAN_UNVERIFIED"

                    elif [ "$MODE" = "WATCH" ]; then

                        LAST_RECOVERY_TEST=$NOW
                        ACTION="WOULD_RECOVERY_TEST"

                    else

                        LAST_RECOVERY_TEST=$NOW

                        if "${VWARD_NDMC:-ndmc}" -c "interface $VWARD_TUNNEL_INTERFACE up" \
                           >/dev/null 2>&1; then

                            # An engine tunnel: a restart, and when its server still does not
                            # answer, another server of its subscription (VLESS failover).
                            engine_kick "$VWARD_TUNNEL_INTERFACE" kick

                            WG_WAIT_RC=0
                            wg_wait "${VWARD_GUARD_KICK_WAIT:-20}" || WG_WAIT_RC=$?
                            if [ "$WG_WAIT_RC" = 0 ]; then

                                FAILOPEN_ACTIVE=0
                                DOWN_STREAK=0
                                ACTION="FAILOPEN_RECOVERED"
                                vward_note ok "«{t}» снова включён агентом VPN" "Туннель ответил: сайты из списков снова идут через него." \
                                    "t-$VWARD_TUNNEL_INTERFACE"

                                /opt/bin/vward-tunnel-health.sh \
                                    >/dev/null 2>&1 || true

                            elif [ "$WG_WAIT_RC" = 2 ]; then
                                # A recovery probe without evidence cannot justify switching it off again.
                                ACTION="RECOVERY_UNVERIFIED"
                            else

                                "${VWARD_NDMC:-ndmc}" -c "interface $VWARD_TUNNEL_INTERFACE down" \
                                    >/dev/null 2>&1

                                ACTION="RECOVERY_FAILED"
                            fi

                        else
                            ACTION="RECOVERY_UP_ERROR"
                        fi
                    fi
                fi
                ;;


            *)
                ACTION="UNKNOWN_HEALTH"
                DOWN_STREAK=0
                ;;
        esac
    fi
fi


# Not held by the guard any more: nothing to tell.
[ "$FAILOPEN_ACTIVE" = 1 ] || FAILOPEN_AT= FAILOPEN_REASON=
# The silence ended (or was never counted): its start goes with it.
[ "$DOWN_STREAK" -gt 0 ] || DOWN_SINCE=

# The state survives reboots (fail-open must be undone), so it stays on USB,
# but it is rewritten only when something in it changes.
if [ "$MODE|$DOWN_STREAK|$FAILOPEN_ACTIVE|$LAST_RECOVERY_TEST|$ACTION|$FAILOPEN_AT|$DOWN_SINCE" != \
     "$OLD_MODE|$OLD_STREAK|$OLD_ACTIVE|$OLD_RECOVERY|$OLD_ACTION|$OLD_FO_AT|$OLD_SINCE" ] ||
   [ ! -f "$STATE" ]; then

    TMP="$STATE.tmp.$$"

    {
        echo "MODE=$MODE"
        echo "DOWN_STREAK=$DOWN_STREAK"
        [ -z "$DOWN_SINCE" ] || echo "DOWN_SINCE=$DOWN_SINCE"
        echo "FAILOPEN_ACTIVE=$FAILOPEN_ACTIVE"
        echo "LAST_RECOVERY_TEST=$LAST_RECOVERY_TEST"
        echo "LAST_ACTION=$ACTION"
        echo "LAST_RUN=$NOW"
        [ -z "$FAILOPEN_AT" ] || echo "FAILOPEN_AT=$FAILOPEN_AT"
        [ -z "$FAILOPEN_REASON" ] || echo "FAILOPEN_REASON=$FAILOPEN_REASON"
    } > "$TMP" &&

    mv "$TMP" "$STATE" || rm -f "$TMP"
fi


# A save Keenetic refused on an earlier run.
[ ! -e "$SAVE_PENDING" ] || lists_save
lists_fallback

# lost_sweep: lists and subnets on a tunnel left without settings (an OpkgTun neither engine
# knows, without link) go nowhere - Keenetic withdraws their «auto» route and the sites go via
# the provider (Viva 2026-10-19: 19 lists and 451 subnets on a dead OpkgTun2). With the default
# tunnel answering they move to it, the tunnel stays; watching, it is proposed. Every 30 minutes.
lost_sweep()
{
    [ "$ACTION" = KEEP_UP ] && [ -x "$HELPER" ] || return 0
    ls_at="$DIR/lost-sweep.at"
    [ -z "$(find "$ls_at" -mmin "-${VWARD_LOST_SWEEP_MIN:-30}" 2>/dev/null)" ] || return 0
    : > "$ls_at" 2>/dev/null || return 0
    ls_cands=$({ if command -v vward_keenetic_parts >/dev/null 2>&1; then vward_keenetic_parts dnsproxy iproutes; else vward_keenetic_config; fi; } | awk -v cur="$VWARD_TUNNEL_INTERFACE" '
        { for (k = 3; k <= NF; k++) if ($k ~ /^OpkgTun[0-9]+$/ && $k != cur && ($1 == "route" || ($1 == "ip" && $2 == "route"))) print $k }' | sort -u)
    for ls_if in $ls_cands; do
        engine_of "$ls_if" >/dev/null && continue
        ls_link=$(vward_interface_state "$ls_if" 2>/dev/null | sed -n 2p)
        [ "$ls_link" != up ] || continue
        # Never without the owner (02.11.2026): moving another tunnel's lists and subnets onto the
        # default tunnel changes what goes through it (the owner keeps his own subnets and DNS rules
        # there). Only proposed, in either agent mode, unless VWARD_LOST_MOVE=auto in device.conf.
        if [ "$MODE" != AUTO ] || [ "${VWARD_LOST_MOVE:-ask}" != auto ]; then
            if [ "$(vward_agent_mode network 2>/dev/null)" = act ]; then
                [ -n "$(find "$DIR/lost-asked.$ls_if" -mmin -1440 2>/dev/null)" ] || {
                    : > "$DIR/lost-asked.$ls_if" 2>/dev/null
                    vward_note warn "Туннель «{t}» без настроек" \
                        "Его списки и подсети идут напрямую через провайдера. VWARD сам их не переносит: перенесите на другой туннель или удалите туннель в его карточке." \
                        "t-$ls_if"
                }
            else
                vward_agent_acts network "lost-move:$ls_if" "Туннель $ls_if без настроек: перенести его списки и подсети на туннель по умолчанию (только с вашего подтверждения)" || :
            fi
            continue
        fi
        ls_out=$(VWARD_TUNNEL_BY_GUARD=1 "$HELPER" tunnel-delete "$ls_if" vpn move 2>/dev/null | tail -n 1)
        [ "$ls_out" = result=changed ] || continue
        echo "$NOW_TEXT|LOST_MOVED|from=$ls_if|to=$VWARD_TUNNEL_INTERFACE" >> "$LOG"
        vward_note warn "Списки «{t}» перенесены на туннель по умолчанию" \
            "У туннеля нет настроек на флешке, и его сайты шли напрямую через провайдера. Списки и подсети теперь идут через туннель по умолчанию; сам туннель остался - добавьте его заново или удалите." \
            "t-$ls_if"
    done
}
lost_sweep

# Where the routes went when the first tunnel died, until they come back.
if [ -n "$FALLBACK_FROM" ]; then
    # Written only when it changes: the state directory is on the USB stick.
    if [ "$(cat "$FALLBACK" 2>/dev/null)" != "$(printf 'FROM=%s\nAT=%s' "$FALLBACK_FROM" "$FALLBACK_AT")" ]; then
        { echo "FROM=$FALLBACK_FROM"; echo "AT=$FALLBACK_AT"; } > "$FALLBACK.tmp.$$" && mv -f "$FALLBACK.tmp.$$" "$FALLBACK"
    fi
else
    rm -f "$FALLBACK"
fi

# The tunnel keeps failing and there is nowhere to go: told once. The Viva 2026-10-17 evening:
# the only VLESS tunnel slow or silent again and again (DEGRADED, restarts), AmneziaWG off, no
# other tunnel - the agent restarted it quietly and nobody knew why sites did not open. Bad
# minutes are counted in the last hour (RAM); BAD_TICKS of them and no other answering tunnel:
# one notification, again at most every 6 hours.
BAD_FILE=${VWARD_TUNNEL_BAD:-/tmp/vward-tunnel-bad}
BAD_TICKS=${VWARD_TUNNEL_BAD_TICKS:-4}
case "$ACTION" in
    WAIT_DEGRADED|WAIT_RECOVERING|WAIT_DOWN_CONFIRM|ENGINE_RESTARTED|ABORT_WG_RECOVERED)
        { [ ! -r "$BAD_FILE" ] || awk -v n="$NOW" '$1 == "t" && $2 + 3600 > n' "$BAD_FILE"; echo "t $NOW"
          [ ! -r "$BAD_FILE" ] || awk '$1 == "noted"' "$BAD_FILE"; } > "$BAD_FILE.$$" 2>/dev/null && mv -f "$BAD_FILE.$$" "$BAD_FILE"
        BAD_N=$(awk '$1 == "t" {n++} END {print n + 0}' "$BAD_FILE" 2>/dev/null)
        BAD_NOTED=$(awk '$1 == "noted" {print $2; exit}' "$BAD_FILE" 2>/dev/null)
        if [ "$BAD_N" -ge "$BAD_TICKS" ] && [ $((NOW - ${BAD_NOTED:-0})) -ge 21600 ] && [ -z "$(fallback_pick 2>/dev/null)" ]; then
            vward_note warn "«{t}» работает с перебоями, переключиться некуда" \
                "Туннель за последний час $BAD_N раз не отвечал или отвечал плохо; агент VPN его перезапускает. Другого работающего туннеля нет, поэтому сайты из списков могут открываться медленно или не открываться. Выберите другой сервер, включите или добавьте второй туннель." \
                "t-$VWARD_TUNNEL_INTERFACE"
            { awk '$1 == "t"' "$BAD_FILE"; echo "noted $NOW"; } > "$BAD_FILE.$$" 2>/dev/null && mv -f "$BAD_FILE.$$" "$BAD_FILE"
            echo "$NOW_TEXT|NO_ALTERNATIVE_NOTED|bad_minutes=$BAD_N" >> "$LOG"
        fi
        ;;
esac

# The same proposal while watching: once an hour (fix.30: 11 hours of a line every minute).
WOULD_FILE=${VWARD_TUNNEL_WOULD:-/tmp/vward-tunnel-would}
case "$ACTION" in
    WOULD_DOWN|WOULD_DOWN_LOST)
        W_ACT= W_AT=0
        [ ! -r "$WOULD_FILE" ] || read -r W_ACT W_AT < "$WOULD_FILE"
        case "$W_AT" in ''|*[!0-9]*) W_AT=0 ;; esac
        if [ "${W_ACT:-}" = "$ACTION:$VWARD_TUNNEL_INTERFACE" ] && [ $((NOW - ${W_AT:-0})) -lt 3600 ] && [ $((NOW - ${W_AT:-0})) -ge 0 ]; then
            ACTION_QUIET=1
        else
            echo "$ACTION:$VWARD_TUNNEL_INTERFACE $NOW" > "$WOULD_FILE" 2>/dev/null
        fi
        ;;
    WAIT_DOWN_CONFIRM) ;;
    *) rm -f "$WOULD_FILE" ;;
esac

case "$ACTION" in
    KEEP_UP|STAY_DOWN|WOULD_STAY_DOWN)
        ;;
    WOULD_DOWN|WOULD_DOWN_LOST)
        [ "${ACTION_QUIET:-0}" = 1 ] || echo "$NOW_TEXT|$ACTION|health=$WG_STATUS|config=$CONFIG_STATE|age=$AGE|down_streak=$DOWN_STREAK|active=$FAILOPEN_ACTIVE" >> "$LOG"
        ;;
    *)
        echo "$NOW_TEXT|$ACTION|health=$WG_STATUS|config=$CONFIG_STATE|age=$AGE|down_streak=$DOWN_STREAK|active=$FAILOPEN_ACTIVE${FAILOPEN_REASON:+|reason=$FAILOPEN_REASON}${FALLBACK_TO:+|to=$FALLBACK_TO}${FALLBACK_FROM:+|from=$FALLBACK_FROM}${QUALITY_FROM:+|from=$QUALITY_FROM}" \
            >> "$LOG"
        ;;
esac


echo "ACTION=$ACTION"
echo "Health=$WG_STATUS ConfigState=$CONFIG_STATE Age=${AGE}s"
echo "DownStreak=$DOWN_STREAK FailOpenActive=$FAILOPEN_ACTIVE"
echo "Mode=$MODE"
echo "ListsMoved=$LISTS_MOVED ListsBack=$LISTS_BACK"

exit 0
