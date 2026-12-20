#!/bin/sh
# Exercise a deliberately isolated route recovery with synthetic policy ownership.

VWARD_ACTOR=network-agent
export VWARD_ACTOR

# Keep the recovery exercise out of scheduled work until policy-sync can prove
# ownership independently of a legacy ledger populated by --restore-last-good.
[ "${1:-}" = static-routes ] || exit 2
case "${VWARD_STATIC_ROUTES_POLICY:-}" in /*) ;; *) exit 0 ;; esac
SR_MODE=$(awk -F= '$1=="static_route_recovery" {print $2; exit}' "${VWARD_DOMAIN_LISTS_CONF:-/opt/etc/vward/route-engine/domain-lists.conf}" 2>/dev/null)
[ "$SR_MODE" = 1 ] || exit 0

VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:?fixture profile required}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "VWARD device profile library is unavailable" >&2; exit 1; }
. "$VWARD_PROFILE_LIB"
vward_profile_load || exit 1

# The isolated lab replaces ndmc and interface discovery with its own profile.
static_routes_native()
(
    sr_limit=$1; shift
    ulimit -f 8192 || return 1
    timeout -k 1 "$sr_limit" sh -c '. "$1" || exit 1; shift; "$@"' sh "$VWARD_PROFILE_LIB" "$@"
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
    timeout -k 1 3 "${VWARD_STATIC_ROUTES_IP:-ip}" -4 -o route show table all > "$SR_WORK/fib" 2>/dev/null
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
    SR_POLICY=$VWARD_STATIC_ROUTES_POLICY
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

VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:?fixture admission library required}
[ -r "$VWARD_ADMISSION_LIB" ] || exit 1
. "$VWARD_ADMISSION_LIB"
static_routes_recover
