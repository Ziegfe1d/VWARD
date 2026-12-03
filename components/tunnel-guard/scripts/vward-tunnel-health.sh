#!/bin/sh

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Who acts, for the journals of the programs it asks (one decision, one agent).
VWARD_ACTOR=network-agent
export VWARD_ACTOR

# Keep the recovery exercise out of scheduled work until policy-sync can prove
# ownership independently of a legacy ledger populated by --restore-last-good.
if [ "${1:-}" = static-routes ]; then
    SR_MODE=$(awk -F= '$1=="static_route_recovery" {print $2; exit}' "${VWARD_DOMAIN_LISTS_CONF:-/opt/etc/vward/route-engine/domain-lists.conf}" 2>/dev/null)
    [ "$SR_MODE" = 1 ] || exit 0
fi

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
    VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
    [ -r "$VWARD_ADMISSION_LIB" ] || exit 1
    . "$VWARD_ADMISSION_LIB"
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

# Bound the native ndmc fallback even on BusyBox builds without timeout. The profile's
# RCI requests already have their own deadline.
static_routes_native()
(
    sr_limit=$1; shift
    VWARD_NDMC_TIME_LIMIT=$sr_limit
    ulimit -f 8192 || return 1
    "$@"
)

static_routes_link()
{
    sr_sys=${VWARD_SYSFS_NET:-/sys/class/net}/$VWARD_TUNNEL_DEVICE
    read -r sr_ifindex < "$sr_sys/ifindex" 2>/dev/null && read -r sr_flags < "$sr_sys/flags" 2>/dev/null || return 1
    case "$sr_ifindex" in ''|*[!0-9]*) return 1 ;; esac
    case "${sr_flags#0x}" in ''|*[!0-9a-fA-F]*) return 1 ;; esac
    case "$sr_flags" in 0x*) [ $((sr_flags & 1)) -ne 0 ] || return 1 ;; *) return 1 ;; esac
    printf '%s %s %s\n' "$VWARD_TUNNEL_INTERFACE" "$VWARD_TUNNEL_DEVICE" "$sr_ifindex"
}

# Compare one complete IPv4 FIB dump with the policy-sync ownership ledger. The config is
# consulted only when there are unexplained missing prefixes. Return a native command only
# for one exact, unambiguous "auto" row that already exists in Keenetic's running config.
static_routes_compare()
{
    LC_ALL=C awk -v device="$VWARD_TUNNEL_DEVICE" -v target="$VWARD_TUNNEL_INTERFACE" -v mode="$1" '
        function ip(s,  a,i) {
            if (split(s,a,".")!=4) return 0
            for (i=1;i<=4;i++) if (a[i]!~/^(0|[1-9][0-9]?[0-9]?)$/ || a[i]+0>255) return 0
            return 1
        }
        function prefix(s,  a,i,j,n,o) {
            if (!ip(s)) return -1
            split(s,a,"."); n=0
            for (i=1;i<=4;i++) {
                o=a[i]+0
                for (j=128;j>=1;j/=2) {
                    if (o<j) { if (o || a[i+1]+a[i+2]+a[i+3]) return -1; return n }
                    n++; o-=j
                }
            }
            return n
        }
        function cidr(s,  a,n) {
            if (s=="default") return "0.0.0.0/0"
            n=split(s,a,"/")
            if (!ip(a[1]) || n>2 || (n==2 && (a[2]!~/^(0|[1-9][0-9]?)$/ || a[2]+0>32))) return ""
            return a[1] "/" (n==1 ? 32 : a[2]+0)
        }
        FNR>65536 || length($0)>4096 {bad=1; exit}
        FILENAME==ARGV[1] {
            kind="unicast"; p=1
            if ($1~/^(unicast|local|broadcast|multicast|throw|unreachable|blackhole|prohibit|anycast|nat)$/) {kind=$1; p=2}
            key=cidr($p)
            if (key=="") {bad=1; exit}
            dev=""; kernel=0; scope=""; table=""; unsafe=0
            for (i=p+1;i<=NF;i++) {
                if ($i=="dev") {if (dev!="") unsafe=1; dev=$(++i)}
                else if ($i=="proto" && $(i+1)=="kernel") kernel=1
                else if ($i=="scope") scope=$(++i)
                else if ($i=="table") table=$(++i)
                else if ($i~/^(linkdown|dead|nexthop)$/) unsafe=1
            }
            # BusyBox ip may omit the protocol field even for kernel routes.
            if (dev==device && !unsafe && ((kernel && scope=="link") ||
                (scope=="host" && kind=="local" && (table=="local" || table==255)))) anchor=1
            if (dev==device && !unsafe && kind=="unicast") active[key]=1
            else foreign[key]=1
            next
        }
        FILENAME==ARGV[2] {
            sub(/\r$/, "")
            if ($0 ~ /^[[:space:]]*(Command::|[Ee][Rr][Rr][Oo][Rr][: []|[Ff]ailed[: ])/ ) {bad=1; exit}
            if ($1=="interface" && $2==target) iface=1
            if ($1=="!") separator=1
            if ($0 !~ /^ip[ \t]+route[ \t]+/) next
            key=cidr($3); if (key=="") {bad=1; exit}
            if (ip($4) && $3!~/\// && NF>=5 && $5!="auto") {
                bits=prefix($4); if (bits<0) {bad=1; exit}
                key=$3 "/" bits; at=5
            } else at=4
            if (++hits[key]==1 && $at==target && $(at+1)=="auto" && NF==at+1) {
                command[key]="ip route " $3 " " $4 " " $5
                if (at==5) command[key]=command[key] " " $6
            }
            next
        }
        FILENAME==ARGV[3] {
            key=cidr($1)
            if (NF!=1 || key!=$1 || key=="") {bad=1; exit}
            if (key~/\/0$/ || seen[key]++) next
            if (mode=="active") { if (key in active && !(key in foreign)) print key; next }
            if (key in active || key in foreign) next
            if (mode=="missing") print key
            else if (hits[key]==1 && key in command) print key "\t" command[key]
        }
        END {if (bad || !anchor || (mode=="plan" && (!iface || !separator))) exit 1}
    ' "$2" "$3" "$4"
}

static_routes_fib()
(
    ulimit -f 8192 || return 1
    vward_run_bounded 3 "${VWARD_STATIC_ROUTES_IP:-ip}" -4 -o route show table all > "$SR_WORK/fib" 2>/dev/null
)

static_routes_status()
{
    sr_status=$(mktemp "$SR_STATE/status.XXXXXX") || return 1
    if printf 'RESULT=%s\nAT=%s\nREASON=%s\n' "$1" "$SR_EPOCH" "$2" > "$sr_status" &&
       mv -f "$sr_status" "$SR_STATE/status"; then return 0; fi
    rm -f "$sr_status"
    return 1
}

static_routes_uncertain()
{
    static_routes_status unknown "$1" || :
    printf '%s|STATIC_ROUTES result=unknown reason=%s\n' "$SR_NOW" "$1" >> "$SR_LOG"
}

static_routes_recover()
{
    SR_STATE=${VWARD_STATIC_ROUTES_STATE:-${VWARD_ROOT_PREFIX:-}/tmp/vward-static-routes}
    SR_POLICY=${VWARD_STATIC_ROUTES_POLICY:-${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/policy-sync}
    SR_OWNED=$SR_POLICY/owned.dynamic.routes
    SR_LOG=${VWARD_STATIC_ROUTES_LOG:-/opt/var/log/vward-tunnel-health.log}
    vward_component_enabled policy-sync || return 0
    [ -s "$SR_OWNED" ] && [ -f "$SR_OWNED" ] && [ ! -L "$SR_OWNED" ] && [ -O "$SR_OWNED" ] || return 0
    [ -f "$SR_POLICY/owned.interface" ] && [ ! -L "$SR_POLICY/owned.interface" ] && [ -O "$SR_POLICY/owned.interface" ] || return 0
    vward_admission_enter static-routes || return $?
    SR_ROUTE_LOCK=${VWARD_ROUTE_CHANGE_LOCK:-${VWARD_ROOT_PREFIX:-}/tmp/vward-route-change.lock}
    SR_ROUTE_HELD= SR_POLICY_HELD= SR_WORK=
    trap 'if [ -n "$SR_WORK" ]; then rm -rf "$SR_WORK"; fi
          if [ -n "$SR_POLICY_HELD" ]; then vward_lock_release "$SR_POLICY/lock"; fi
          if [ -n "$SR_ROUTE_HELD" ]; then vward_lock_release "$SR_ROUTE_LOCK"; fi
          vward_admission_leave' EXIT
    trap 'exit 130' HUP INT TERM
    vward_lock_take "$SR_ROUTE_LOCK" || return 0
    SR_ROUTE_HELD=1
    vward_lock_take "$SR_POLICY/lock" || return 0
    SR_POLICY_HELD=1
    vward_component_enabled policy-sync || return 0
    [ "$(cat "$SR_POLICY/owned.interface" 2>/dev/null)" = "$VWARD_TUNNEL_INTERFACE" ] || return 0
    vward_valid_ifname "$VWARD_TUNNEL_INTERFACE" && vward_valid_ifname "$VWARD_TUNNEL_DEVICE" || return 0
    umask 077
    mkdir -p "$SR_STATE" && [ -d "$SR_STATE" ] && [ ! -L "$SR_STATE" ] && [ -O "$SR_STATE" ] || return 1
    SR_EPOCH=$(date +%s) || return 1
    if ! SR_LINK=$(static_routes_link); then
        rm -f "$SR_STATE/link"
        static_routes_status waiting_vpn interface_down
        return $?
    fi
    SR_PREV=$(cat "$SR_STATE/link" 2>/dev/null)
    if [ "$SR_LINK" != "$SR_PREV" ]; then
        printf '%s\n' "$SR_LINK" > "$SR_STATE/link" || return 1
        static_routes_status waiting_vpn link_settling || :
        return 0 # Let Keenetic restore its own routes before inspecting them next tick.
    fi

    SR_WORK=$(mktemp -d "$SR_STATE/work.XXXXXX") || return 1
    SR_NOW=$(date '+%Y-%m-%d %H:%M:%S')
    static_routes_fib && static_routes_compare missing "$SR_WORK/fib" /dev/null "$SR_OWNED" > "$SR_WORK/missing" || {
        static_routes_uncertain fib
        return 1
    }
    # An interrupted or unverified write requires kernel proof before any repeat. The
    # pending prefix is recorded before invoking ndmc, surviving a killed checker.
    if [ -s "$SR_STATE/pending" ]; then
        if static_routes_compare active "$SR_WORK/fib" /dev/null "$SR_STATE/pending" > "$SR_WORK/active" && [ -s "$SR_WORK/active" ]; then
            rm -f "$SR_STATE/pending"
        else
            static_routes_status blocked unconfirmed_write || :
            return 1
        fi
    fi
    if [ ! -s "$SR_WORK/missing" ]; then
        static_routes_status checked no_eligible_missing_prefix
        return $?
    fi
    vward_keenetic_busy && return 0

    # An unchanged discrepancy with nothing eligible is throttled. Progress in the FIB
    # immediately changes the set, allowing the next bounded batch on the next tick.
    SR_SIG=$(cksum < "$SR_WORK/missing") || return 1
    read -r SR_UP _ < "${VWARD_UPTIME_FILE:-/proc/uptime}" || return 0
    SR_UP=${SR_UP%%.*}
    case "$SR_UP" in ''|*[!0-9]*) return 0 ;; esac
    SR_AT= SR_LAST=
    [ ! -r "$SR_STATE/checked" ] || { read -r SR_AT SR_LAST < "$SR_STATE/checked" || :; }
    case "$SR_AT" in ''|*[!0-9]*) SR_AT=0 ;; esac
    [ "$SR_SIG" != "$SR_LAST" ] || [ "$SR_UP" -lt "$SR_AT" ] || [ $((SR_UP - SR_AT)) -ge 300 ] || return 0
    printf '%s %s\n' "$SR_UP" "$SR_SIG" > "$SR_STATE/checked" || return 1

    # Linux may keep a userspace TUN up while Keenetic has the tunnel disabled.
    SR_NATIVE=$(static_routes_native 4 vward_interface_state "$VWARD_TUNNEL_INTERFACE" 2>/dev/null) || {
        static_routes_uncertain interface_unknown
        return 1
    }
    case "$SR_NATIVE" in 'up
up'|'up
up
'*) ;; *) static_routes_status waiting_vpn interface_not_connected; return $? ;; esac
    # Use a fresh read, never the shared cached running-config, to prove the exact options
    # and rule out competing configured rows for the same prefix.
    if ! static_routes_native 5 ndmc -c 'show running-config' > "$SR_WORK/config" 2>/dev/null || [ ! -s "$SR_WORK/config" ]; then
        static_routes_uncertain config
        return 1
    fi
    static_routes_fib && static_routes_compare plan "$SR_WORK/fib" "$SR_WORK/config" "$SR_WORK/missing" > "$SR_WORK/plan" || {
        static_routes_uncertain changed_snapshot
        return 1
    }
    if [ ! -s "$SR_WORK/plan" ]; then
        static_routes_status checked native_scope_unverified
        return $?
    fi
    vward_agent_acts network static-routes 'Восстановить активные маршруты IP-категорий на подключённом туннеле' || {
        static_routes_status blocked policy_mode
        return $?
    }
    SR_TAB=$(printf '\t')
    IFS="$SR_TAB" read -r SR_PREFIX SR_CMD < "$SR_WORK/plan" || return 1
    [ "$(static_routes_link)" = "$SR_LINK" ] && vward_component_enabled policy-sync && ! vward_update_pending || return 0
    printf '%s\n' "$SR_PREFIX" > "$SR_WORK/pending" && mv -f "$SR_WORK/pending" "$SR_STATE/pending" || return 1
    # A missing answer is not proof of failure. Verify what entered the FIB even after timeout.
    SR_RC=0
    static_routes_native 4 ndmc -c "$SR_CMD" >/dev/null 2>&1 || SR_RC=$?
    if [ "$SR_RC" = 75 ]; then
        rm -f "$SR_STATE/pending" || return 1
        static_routes_status blocked routing_admission
        return $?
    fi
    if [ "$(static_routes_link)" != "$SR_LINK" ] || ! static_routes_fib ||
       ! static_routes_compare active "$SR_WORK/fib" /dev/null "$SR_STATE/pending" > "$SR_WORK/active" ||
       [ ! -s "$SR_WORK/active" ]; then
        static_routes_uncertain unconfirmed_write
        return 1
    fi
    rm -f "$SR_STATE/pending" || return 1
    static_routes_status checked prefix_present_in_fib || :
    printf '%s|STATIC_ROUTES result=prefix_present_in_fib\n' "$SR_NOW" >> "$SR_LOG"
}

# Explicit recovery exercise, used by the network lab with a controlled ledger.
if [ "${1:-}" = static-routes ]; then
    VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
    [ -r "$VWARD_ADMISSION_LIB" ] || exit 1
    . "$VWARD_ADMISSION_LIB"
    static_routes_recover
    exit $?
fi

VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "VWARD runtime admission library is unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"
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
LOG="/opt/var/log/vward-tunnel-health.log"
LOCK="/tmp/vward-tunnel-health-watch.lock"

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
FAIL_COUNT=0
OK_COUNT=0

if [ -f "$STATE" ]; then
    while IFS='=' read -r K V; do
        case "$K" in
            STATUS) OLD_STATUS=$V ;;
            FAIL_COUNT) FAIL_COUNT=$V ;;
            OK_COUNT) OK_COUNT=$V ;;
        esac
    done < "$STATE"
fi

case "$FAIL_COUNT" in
    ''|*[!0-9]*) FAIL_COUNT=0 ;;
esac

case "$OK_COUNT" in
    ''|*[!0-9]*) OK_COUNT=0 ;;
esac


probe()
{
    URL="$1"

    curl --http1.1 -4 -k \
      --noproxy '*' \
      --interface "$WG_IF" \
      --connect-timeout "${VWARD_PROBE_CONNECT:-4}" \
      --max-time "${VWARD_PROBE_MAX:-8}" \
      -sS -o /dev/null \
      "$URL" >/dev/null 2>&1
}




# ------------------------------------------------------------
# LOCAL INTERFACE STATE
# ------------------------------------------------------------

IF_EXISTS=0
CARRIER="unknown"
ADDR=""
FLAGS=""
LOCAL_IF_OK=0

if [ -d "/sys/class/net/$WG_IF" ]; then
    IF_EXISTS=1
    CARRIER=unknown
    [ ! -r "/sys/class/net/$WG_IF/carrier" ] || read -r CARRIER 2>/dev/null < "/sys/class/net/$WG_IF/carrier" || CARRIER=unknown

    # One process a minute instead of five: the address taken apart by the shell, the UP
    # flag read from sysfs (IFF_UP = 1), `ip link` only where sysfs has no flags.
    ADDR=$(ip -4 addr show dev "$WG_IF" 2>/dev/null)
    case "$ADDR" in
        *" inet "*) ADDR=${ADDR#* inet }; ADDR=${ADDR%% *} ;;
        *) ADDR= ;;
    esac

    UP_FLAG=0
    if [ -r "/sys/class/net/$WG_IF/flags" ] && read -r FLAGS 2>/dev/null < "/sys/class/net/$WG_IF/flags"; then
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
probe "http://1.1.1.1/cdn-cgi/trace" && P1=1
probe "http://1.0.0.1/cdn-cgi/trace" && P2=1

NET_OK=0

if [ "$P1" -eq 1 ] || [ "$P2" -eq 1 ]; then
    NET_OK=1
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
