#!/bin/sh
# Optional, bounded Keenetic pilot. The global DNS handler has no pilot mode.
set -f
PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export LC_ALL=C
umask 077
BASE=$(CDPATH='' cd -- "$(dirname "$0")" && pwd) || exit 1
BIN=${VWARD_DNS_BIN:-$BASE/vward-dns}
ROOT=${VWARD_ROOT_PREFIX:-}
PROFILE=${VWARD_PROFILE_LIB:-$ROOT/opt/lib/vward/vward-device-profile.sh}
ADMISSION=${VWARD_ADMISSION_LIB:-$ROOT/opt/lib/vward/vward-runtime-admission.sh}
STATE=${VWARD_DNS_PILOT_STATE:-$ROOT/opt/var/lib/vward/dns-pilot}
TRIAL_PENDING=$STATE/pending
RECOVERY=$TRIAL_PENDING
MEDIA_OWNED=$STATE/media-owned
MEDIA_ENABLED=$STATE/media-enabled
MEDIA_CONFIG=$ROOT/opt/etc/vward/dns-vpn-zones.conf
MEDIA_SCOPE=
MEDIA_RUN=$ROOT/tmp/vward-dns-media
MEDIA_OFF=${VWARD_COMPONENT_STATE:-$ROOT/opt/etc/vward/components}/vward.off
MEDIA_SYS=${VWARD_SYSFS_NET:-$ROOT/sys/class/net}
LOCK=${VWARD_ROUTE_CHANGE_LOCK:-$ROOT/tmp/vward-route-change.lock}
NDMC=${VWARD_NDMC:-ndmc}
PORT=65153
if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then
    PORT=65154
    MEDIA_RUN=$ROOT/tmp/vward-dns-auto
fi
WORK=
LOCKED=0
UNDO=0
MEDIA_START=0
SCOPE_AWK='
    function overlaps(d, i, a, b) {
        d = tolower(d); sub(/\.$/, "", d); sub(/^\*\./, "", d)
        for (i in zones) {
            a = "." zones[i]; b = "." d
            if (d == zones[i] || (length(d) > length(a) && substr(d, length(d)-length(a)+1) == a) ||
                (length(zones[i]) > length(b) && substr(zones[i], length(zones[i])-length(b)+1) == b)) return 1
        }
        return 0
    }
    BEGIN {split(domains, zones, "\n")}
'

fail() { MEDIA_REASON=$1; printf 'error=%s\n' "$1" >&2; exit 1; }

ndmc_timed() {
    "$NDMC" -c "$1" & nd_pid=$!
    (
        sleep 8 & pause_pid=$!
        trap 'kill "$pause_pid" 2>/dev/null; exit 0' TERM
        wait "$pause_pid" && kill "$nd_pid" 2>/dev/null
    ) </dev/null >/dev/null 2>&1 & nd_timer=$!
    wait "$nd_pid"; nd_rc=$?
    nd_pid=
    kill "$nd_timer" 2>/dev/null || :
    wait "$nd_timer" 2>/dev/null || :
    nd_timer=
    return "$nd_rc"
}

# Includes both suffix directions to catch overlapping user bindings, as well
# as domain-specific encrypted upstreams. The global chain is outside the scope.
snapshot() {
    config_kind=${2:-running}
    case "$config_kind" in
        running) ndmc_timed 'show running-config' > "$WORK/config" 2>/dev/null ;;
        # A tunnel can exist in the running configuration before it is saved.
        startup) ndmc_timed 'more flash:startup-config' > "$WORK/config" 2>&1 ;;
        *) return 1 ;;
    esac || return 1
    awk -v domains="$DOMAINS" -v iface="$TUNNEL" -v kind="$config_kind" "$SCOPE_AWK"'
        {sub(/\r$/, "")}
        $1 == "interface" && $2 == iface {seen_interface = 1}
        /^interface[[:space:]]/ && NF >= 2 {seen_config_interface = 1}
        $1 == "!" {seen_separator = 1}
        kind == "startup" && /^([[:alnum:]_]+::)+[[:alnum:]_]+[[:space:]]+error([^[:alnum:]_]|$)/ {exit 1}
        ($1 == "ip" || $1 == "ipv6") && $2 == "name-server" && NF >= 4 && overlaps($4) {
            $1 = $1; print; next
        }
        $1 == "https" || $1 == "tls" || $1 == "dns-proxy" || $1 == "filter" {
            for (i = 1; i < NF; i++) if ($i == "domain" && overlaps($(i+1))) {print "foreign encrypted DNS rule"; next}
        }
        END {
            if (!seen_separator || (kind == "startup" ? !seen_config_interface : !seen_interface)) exit 1
        }
    ' "$WORK/config" > "$WORK/rows" || return 1
    LC_ALL=C sort "$WORK/rows" > "$1"
}

ndm() {
    nd_status=0
    ndmc_timed "$1" > "$WORK/ndm.reply" 2>&1 || nd_status=$?
    if [ "$nd_status" -eq 0 ] &&
       ! grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command|not found|no such entry)' "$WORK/ndm.reply"; then
        return 0
    fi
    printf 'ndmc_failed rc=%s command=%s\n' "$nd_status" "$1" >&2
    awk 'NR > 3 {exit} {print "ndmc_reply: " substr($0, 1, 220)}' "$WORK/ndm.reply" >&2
    return 1
}

# The Viva BusyBox has awk but no comm. Count duplicates so the same scope
# checks work even when the running configuration contains repeated entries.
compare_rules() {
    case "$1" in -23|-12) ;; *) return 2 ;; esac
    [ -r "$2" ] && [ -r "$3" ] || return 1
    awk -v mode="$1" '
        FILENAME == ARGV[1] { count[$0]++; next }
        count[$0] > 0 { count[$0]--; if (mode == "-12") print; next }
        mode == "-23" { print }
    ' "$3" "$2"
}

# Every remembered rule is checked against the scope preserved in the recovery journal.
# Recovery tolerates a partially executed switch or a lost response to a Keenetic command.
restore() {
    [ -f "$RECOVERY" ] && [ ! -L "$RECOVERY" ] || return 1
    cmp -s "$RECOVERY" "$WORK/recovery" || return 1
    snapshot "$WORK/current" || return 1
    if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then
        # Remove only exact owned rows, even if a foreign rule appeared
        # after activation. Duplicates are ambiguous and block removal.
        compare_rules -23 "$WORK/current" "$WORK/pilot" > "$WORK/remaining" &&
            compare_rules -12 "$WORK/remaining" "$WORK/pilot" > "$WORK/duplicates" &&
            [ ! -s "$WORK/duplicates" ] || return 1
        compare_rules -12 "$WORK/pilot" "$WORK/current" > "$WORK/remove" || return 1
        if [ -s "$WORK/remove" ]; then
            auto_event detach "${VWARD_DNS_AUTO_DISABLE_REASON:-rollback}" "$WORK/remove"
        fi
        while IFS= read -r rule; do ndm "no $rule" || :; done < "$WORK/remove"
        snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/remaining" || return 1
        live_left=5
        while :; do
            read_live_rules && compare_rules -12 "$WORK/live" "$WORK/pilot" > "$WORK/left" &&
                [ ! -s "$WORK/left" ] && break
            [ "$live_left" -gt 0 ] || return 1
            live_left=$((live_left - 1))
            sleep 1
        done
        # An unrelated VWARD or Keenetic change may have saved the running
        # config while the DNS override was active. Remove its saved copy too.
        snapshot "$WORK/startup" startup &&
            compare_rules -12 "$WORK/startup" "$WORK/pilot" > "$WORK/saved" || return 1
        if [ -s "$WORK/saved" ]; then
            ndm 'system configuration save' &&
                snapshot "$WORK/startup" startup &&
                compare_rules -12 "$WORK/startup" "$WORK/pilot" > "$WORK/saved" &&
                [ ! -s "$WORK/saved" ] || return 1
        fi
        [ "${1:-}" = keep-record ] || rm -f "$RECOVERY"
        return $?
    fi
    compare_rules -23 "$WORK/current" "$WORK/allowed" > "$WORK/diff" && [ ! -s "$WORK/diff" ] || return 1
    compare_rules -23 "$WORK/before" "$WORK/current" > "$WORK/diff" || return 1
    while IFS= read -r rule; do ndm "$rule" || :; done < "$WORK/diff"
    # Read the new state before taking out the local server so there is always a
    # configured path back. Running-config proof is distinct from DNS success.
    snapshot "$WORK/current" || return 1
    compare_rules -23 "$WORK/before" "$WORK/current" > "$WORK/diff" && [ ! -s "$WORK/diff" ] || return 1
    compare_rules -12 "$WORK/pilot" "$WORK/current" > "$WORK/diff" || return 1
    while IFS= read -r rule; do
        ndm "no $rule" || :
    done < "$WORK/diff"
    snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/before" || return 1
    # An accepted Keenetic command can leave rules inactive in ndnproxy. Keep
    # the recovery record until the previous rules are back in both places.
    if ! wait_live_rules "$WORK/before"; then
        [ -s "$WORK/before" ] && repair_legacy_live || return 1
    fi
    [ "${1:-}" = keep-record ] || rm -f "$RECOVERY"
}

cleanup() {
    status=$?
    trap '' HUP INT TERM
    [ -z "${hold_pid:-}" ] || { kill "$hold_pid" 2>/dev/null; wait "$hold_pid" 2>/dev/null; }
    [ -z "${nd_pid:-}" ] || { kill "$nd_pid" 2>/dev/null; wait "$nd_pid" 2>/dev/null; }
    [ -z "${nd_timer:-}" ] || { kill "$nd_timer" 2>/dev/null; wait "$nd_timer" 2>/dev/null; }
    if [ "$UNDO" = 1 ] && { [ "$RECOVERY" = "$TRIAL_PENDING" ] || [ ! -e "$MEDIA_ENABLED" ]; }; then
        if restore; then echo "result=original_dns_configuration_restored"
        else printf 'error=dns_restore_unverified recovery=%s\n' "$RECOVERY" >&2; status=1; fi
    fi
    if [ "$MEDIA_START" = 1 ] && [ ! -e "$MEDIA_OWNED" ] && [ ! -L "$MEDIA_OWNED" ]; then
        media_stop || status=1
    fi
    if [ "$RECOVERY" = "$MEDIA_OWNED" ] && [ "$LOCKED" = 1 ] &&
       [ -d "$MEDIA_RUN" ] && [ ! -L "$MEDIA_RUN" ] && [ -O "$MEDIA_RUN" ]; then
        if [ "$status" != 0 ]; then
            rm -f "$MEDIA_RUN/interface"
            printf '%s\n' "${MEDIA_REASON:-unverified}" >"$MEDIA_RUN/status"
        else
            printf '%s\n' "${MEDIA_STATUS:-off}" >"$MEDIA_RUN/status"
        fi
    fi
    [ "$LOCKED" = 0 ] || vward_lock_release "$LOCK" || status=1
    [ -z "$WORK" ] || rm -rf "${WORK:?}"
    command -v vward_admission_leave >/dev/null 2>&1 && vward_admission_leave
    trap - EXIT
    exit "$status"
}

read_live_rules() {
    live_file=
    for live in ${VWARD_NDNPROXY_CONF:-/var/ndnproxymain.conf /tmp/ndnproxymain.conf}; do
        [ ! -r "$live" ] || { live_file=$live; break; }
    done
    [ -n "$live_file" ] || return 1
    awk -v domains="$DOMAINS" -v upstream="$PILOT_ADDRESS:$PORT" -v iface="$TUNNEL" "$SCOPE_AWK"'
        BEGIN {for (i in zones) selected[zones[i]] = 1}
        $1 == "dns_server" && $2 == "=" && NF >= 3 {
            if (NF == 3 || $4 == ".") {
                endpoint = $3; gsub(/\[|\]/, "", endpoint)
                if (endpoint ~ /^[0-9]+\.[0-9.]+(:[0-9]+)?$/ || endpoint ~ /^[0-9A-Fa-f.:]*:[0-9A-Fa-f.:]+$/)
                    seen_default = 1
                next
            }
            name = tolower($4); sub(/\.$/, "", name)
            if (!overlaps(name)) next
            seen_scoped = 1
            if (!selected[name]) {print "overlapping live DNS rule " name; next}
            if ($3 == upstream) {print "ip name-server " $3 " " name; next}
            address = $3; sub(/:53$/, "", address)
            if (address == "1.1.1.1" || address == "8.8.8.8")
                print "ip name-server " address " " name " on " iface
            else
                print "unexpected live DNS upstream " name
        }
        END {if (!seen_default && !seen_scoped) exit 1}
    ' "$live_file" > "$WORK/live-unsorted" || return 1
    LC_ALL=C sort "$WORK/live-unsorted" > "$WORK/live"
}

auto_event() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] || return 0
    auto_event_count=$(awk 'END {print NR}' "$3") || return 0
    logger -t vward-dns-auto "action=$1 reason=$2 rules=$auto_event_count" 2>/dev/null || :
}

# Success is a known ordinary IPv4 non-router default; 2 confirms a local
# default; 1 is unknown. A syntactically valid IPv6 address may belong to
# the router itself. Without interface inventory, only its loopback is
# conclusive. Uncertainty must not start or withdraw this DNS attachment.
auto_default_dns_unfiltered() {
    for auto_live in ${VWARD_NDNPROXY_CONF:-/var/ndnproxymain.conf /tmp/ndnproxymain.conf}; do
        [ -r "$auto_live" ] || continue
        auto_default=$(awk -v router="$PILOT_ADDRESS" '
            function port(s) {
                return s ~ /^[1-9][0-9]*$/ && length(s) <= 5 && s+0 <= 65535
            }
            function v4(s, a,n,i) {
                n=split(s,a,".")
                if (n != 4) return "unknown"
                for (i=1;i<=n;i++)
                    if (a[i] !~ /^(0|[1-9][0-9]*)$/ || length(a[i]) > 3 || a[i] > 255) return "unknown"
                if (s == router || a[1] == 127) return "local"
                if (a[1] == 0 || a[1] >= 224 || (a[1] == 169 && a[2] == 254))
                    return "unknown"
                return "ordinary"
            }
            function v6(s, parts, n, k, units, compressed) {
                # With no owned LAN IPv6 inventory, only loopback is certain.
                if (s ~ /[^0:1]/ || s ~ /:::/ || s !~ /:0*1$/) return "unknown"
                compressed=index(s,"::")
                if (compressed && index(substr(s,compressed+2),"::")) return "unknown"
                if (s ~ /^:/ && s !~ /^::/) return "unknown"
                n=split(s,parts,":"); units=0
                for (k=1;k<=n;k++) {
                    if (parts[k] == "") continue
                    if (length(parts[k]) > 4 || (k < n && parts[k] !~ /^0+$/)) return "unknown"
                    units++
                }
                if ((compressed && units < 8) || (!compressed && units == 8)) return "local"
                return "unknown"
            }
            function endpoint(s, pos, a, p) {
                if (s ~ /^\[/) {
                    pos=index(s,"]")
                    if (pos < 3) return "unknown"
                    a=substr(s,2,pos-2)
                    p=substr(s,pos+1)
                    if (p != "" && (p !~ /^:/ || !port(substr(p,2)))) return "unknown"
                    return v6(a)
                }
                if (s ~ /:.*:/) return v6(s)
                pos=index(s,":")
                if (!pos) return v4(s)
                if (!port(substr(s,pos+1))) return "unknown"
                return v4(substr(s,1,pos-1))
            }
            $1 == "dns_server" && $2 == "=" && (NF <= 3 || $4 == ".") {
                if (NF < 3 || NF > 4) {bad=1; next}
                v=endpoint($3)
                if (v == "local") loc=1
                else if (v == "ordinary") known=1
                else bad=1
            }
            END {
                if (bad) print "unknown"
                else if (loc) print "local"
                else if (known) print "ordinary"
            }
        ' "$auto_live") || return 1
        case "$auto_default" in
            ordinary) return 0 ;;
            local) return 2 ;;
            *) return 1 ;;
        esac
    done
    return 1
}

auto_routes_current() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] || return 0
    "${VWARD_CORE_BIN:-$ROOT/opt/share/vward/core/vward-core}" dns-auto-verify "$DEVICE" "$DOMAINS" < "$WORK/config" &&
        date +%s > "$WORK/route-checked" && mv -f "$WORK/route-checked" "$MEDIA_RUN/route-checked"
}

copy_auto_proof() {
    owned_file "$1" && dd if="$1" bs=9000 count=1 > "$2" 2>/dev/null &&
        [ "$(wc -c < "$2")" -lt 9000 ] && [ "$(tail -c 1 "$2" | wc -l)" -eq 1 ]
}

validate_auto_proof() {
    {
        IFS= read -r proof_header && IFS= read -r proof_owner && IFS= read -r proof_observed
    } < "$1" || return 1
    [ "$proof_header" = "tunnel=$2" ] || return 1
    case "$proof_owner" in owner=*) proof_owner=${proof_owner#owner=} ;; *) return 1 ;; esac
    proof_pid=${proof_owner%% *}
    proof_started=${proof_owner#* }
    [ "$proof_owner" = "$proof_pid $proof_started" ] || return 1
    case "$proof_observed" in observed=*) proof_observed=${proof_observed#observed=} ;; *) return 1 ;; esac
    case "$proof_pid:$proof_started:$proof_observed" in *[!0-9:]*|:*|*::*|*:) return 1 ;; esac
    proof_now=$(date +%s) || return 1
    [ "$proof_observed" -le "$proof_now" ] && [ "$proof_observed" -gt "$((proof_now - 900))" ] &&
        [ "$proof_pid" -gt 1 ] && vward_pid_start_var "$proof_pid" && [ "$VA_PS" = "$proof_started" ] || return 1
    case "$va_rest" in Z\ *|X\ *|x\ *) return 1 ;; esac
}

auto_snapshot_current() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] || return 0
    auto_current=${VWARD_DNS_AUTO_STATE:-$ROOT/tmp/vward-dns-auto.targets}
    # A fresh observation can renew an unchanged owner, tunnel and scope.
    copy_auto_proof "$auto_current" "$WORK/auto-targets" &&
        copy_auto_proof "${VWARD_DNS_AUTO_PROOF:-/dev/null}" "$WORK/auto-baseline" &&
        validate_auto_proof "$WORK/auto-targets" "$DEVICE" &&
        sed '3d' "$WORK/auto-baseline" > "$WORK/auto-before" &&
        sed '3d' "$WORK/auto-targets" > "$WORK/auto-current" &&
        cmp -s "$WORK/auto-before" "$WORK/auto-current"
}

auto_route_proof_fresh() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] || return 0
    owned_file "$MEDIA_RUN/route-checked" && read -r auto_checked < "$MEDIA_RUN/route-checked" || return 1
    case "$auto_checked" in ''|*[!0-9]*) return 1 ;; esac
    auto_check_now=$(date +%s) || return 1
    [ "$auto_checked" -gt 0 ] && [ "$auto_checked" -le "$auto_check_now" ] &&
        [ "$((auto_check_now-auto_checked))" -lt 300 ]
}

auto_update_owner() {
    auto_token=${VWARD_DNS_AUTO_UPDATE_TOKEN:-}
    case "$auto_token" in *:vward-update) ;; *) return 1 ;; esac
    vward_pid_start_var "${auto_token%%:*}" || return 1
    for auto_marker in "$ROOT/tmp/vward-update-requested" "$ROOT/tmp/vward-update.lock/owner" \
        "${VWARD_UPDATE_RUN_DIR:-$ROOT/opt/var/run/vward}/updater.lock/owner"; do
        owned_file "$auto_marker" && read -r auto_marker_owner < "$auto_marker" &&
            [ "$auto_marker_owner" = "$auto_token" ] || return 1
    done
}

wait_live_rules() {
    live_left=5
    until read_live_rules && cmp -s "$WORK/live" "$1"; do
        [ "$live_left" -gt 0 ] || return 1
        live_left=$((live_left - 1))
        sleep 1
    done
}

repair_legacy_live() {
    read_live_rules && [ -s "$WORK/live" ] || return 1
    compare_rules -23 "$WORK/live" "$WORK/before" > "$WORK/diff" && [ ! -s "$WORK/diff" ] || return 1
    cp "$WORK/live" "$WORK/live-before-repair" || return 1
    snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/before" || return 1
    read_live_rules && cmp -s "$WORK/live" "$WORK/live-before-repair" || return 1
    compare_rules -23 "$WORK/before" "$WORK/live" > "$WORK/diff" && [ -s "$WORK/diff" ] || return 1
    while IFS= read -r rule; do
        ndm "no $rule" || :
        ndm "$rule" || :
    done < "$WORK/diff"
    snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/before" && wait_live_rules "$WORK/before"
}

valid_baseline() {
    [ -f "$1" ] && { [ ! -s "$1" ] || cmp -s "$1" "$WORK/legacy"; }
}

capture_baseline() {
    snapshot "$WORK/current" && valid_baseline "$WORK/current" || fail dns_scope_differs_from_expected
    read_live_rules && cmp -s "$WORK/live" "$WORK/current" || fail live_rules_unverified
    cp "$WORK/current" "$WORK/before" || fail cannot_prepare_restore
}

prepare_recovery() {
    LC_ALL=C sort "$WORK/before" "$WORK/pilot" > "$WORK/allowed" || return 1
    {
        if [ "$LEGACY_RECORD" = 0 ]; then
            printf 'pilot_address=%s\n' "$PILOT_ADDRESS"
        fi
        [ "$RECOVERY" != "$MEDIA_OWNED" ] ||
            printf 'tunnel=%s\nscope_sha256=%s\n' "$MEDIA_TUNNEL" "$MEDIA_SCOPE_SHA"
        if [ -n "$MEDIA_SCOPE" ]; then
            cat "$MEDIA_SCOPE" || return 1
        fi
        cat "$WORK/before"
    } > "$WORK/recovery"
}

present() { [ -e "$1" ] || [ -L "$1" ]; }
owned_file() { [ -f "$1" ] && [ ! -L "$1" ] && [ -O "$1" ]; }
private_dir() {
    [ -d "$1" ] || mkdir -p "$1" || return 1
    [ -d "$1" ] && [ ! -L "$1" ] && [ -O "$1" ] || return 1
    case "$(ls -ldn "$1" 2>/dev/null)" in drwx------[\ .+]*) return 0 ;; esac
    return 1
}

# The runtime PID is checked against the executable and the kernel start time.
media_pid() {
    owned_file "$MEDIA_RUN/pid" || return 1
    read -r MEDIA_PID media_start_time < "$MEDIA_RUN/pid" || return 1
    case "$MEDIA_PID" in ''|*[!0-9]*|0|1) return 1 ;; esac
    case "$(readlink "/proc/$MEDIA_PID/exe" 2>/dev/null)" in
        "$MEDIA_EXE"|"$MEDIA_EXE (deleted)") ;;
        *) return 1 ;;
    esac
    vward_pid_start_var "$MEDIA_PID" && [ "$VA_PS" = "$media_start_time" ]
}

media_current_pid() {
    # media_pid also identifies the old process after an atomic update, so
    # media_stop can retire it. Only the executable on disk may be reused.
    media_pid && [ "/proc/$MEDIA_PID/exe" -ef "$MEDIA_EXE" ]
}

media_stop() {
    if media_pid; then
        kill -TERM "$MEDIA_PID" 2>/dev/null || return 1
        for media_wait in 1 2 3 4; do
            media_pid || break
            sleep 1
        done
        ! media_pid || return 1
    fi
    rm -f "$MEDIA_RUN/pid"
}

media_health() {
    "$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" -forwarding
}

media_probe() {
    if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
    "$BIN" probe "$@"
}

media_listener() {
    if media_current_pid && media_health >/dev/null 2>&1; then return 0; fi
    [ -x "$BIN" ] || return 1
    [ -n "$MEDIA_SCOPE" ] || [ "$("$BIN" domains)" = "$DOMAINS" ] || return 1
    private_dir "$MEDIA_RUN" && media_stop || return 1
    (
        trap '' HUP
        set -- serve -tunnel "$DEVICE" -port "$PORT" -address "$PILOT_ADDRESS"
        if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
        exec "$BIN" "$@"
    ) \
        </dev/null >"$MEDIA_RUN/listener.log" 2>&1 &
    MEDIA_PID=$!
    MEDIA_START=1
    if ! vward_pid_start_var "$MEDIA_PID" ||
       ! printf '%s %s\n' "$MEDIA_PID" "$VA_PS" >"$MEDIA_RUN/pid"; then
        kill -TERM "$MEDIA_PID" 2>/dev/null || :
        return 1
    fi
    for media_wait in 1 2 3; do
        sleep 1
        media_current_pid || return 1
        if media_health >/dev/null 2>&1; then return 0; fi
    done
    return 1
}

media_prove_forwarded() {
    counts=$(media_health) || fail local_health_unverified
    media_probe -port 53 || fail keenetic_probe_failed
    counts_after=$(media_health) || fail local_health_unverified
    printf '%s\n%s\n' "$counts" "$counts_after" |
        awk -v scope="$MEDIA_SCOPE" '
            NR == 1 {a=$1; b=$2}
            NR == 2 {ok=($1+0>a+0 && (scope != "" || $2+0>b+0))}
            END {exit !ok}' ||
        fail queries_not_seen_by_vward_dns
}

record() {
    record_tmp=$(mktemp "$STATE/media.XXXXXX") || return 1
    if cat "$1" >"$record_tmp" && mv -f "$record_tmp" "$2"; then
        sync
        return $?
    fi
    rm -f "$record_tmp"
    return 1
}

media_disable() {
    if present "$MEDIA_ENABLED"; then
        rm -f "$MEDIA_ENABLED" && sync || fail cannot_disable_media_dns
    fi
    # Keep ownership visible to the updater until the listener is stopped.
    restore keep-record || fail dns_restore_unverified
    media_stop || fail resolver_stop_unverified
    rm -f "$RECOVERY" || fail cannot_clear_recovery_record
    rm -f "$MEDIA_RUN/interface" "$MEDIA_RUN/route-checked" "$MEDIA_RUN/answer-checked"
    echo "result=original_dns_configuration_restored"
}

media_interface() {
    read -r media_index < "$MEDIA_SYS/$DEVICE/ifindex" &&
        read -r media_flags < "$MEDIA_SYS/$DEVICE/flags" || return 1
    case "$media_index" in ''|*[!0-9]*) return 1 ;; esac
    case "$media_flags" in 0x*) media_hex=${media_flags#0x} ;; *) return 1 ;; esac
    case "$media_hex" in ''|*[!0-9a-fA-F]*) return 1 ;; esac
    [ "$((media_flags & 1))" = 1 ] || return 1
    MEDIA_INTERFACE=$media_index
}

media_ready() {
    media_current_pid && media_interface 2>/dev/null || fail media_interface_unverified
    media_proof_identity="$MEDIA_INTERFACE $MEDIA_PID $media_start_time"
    media_prove_forwarded
    media_current_pid && media_interface 2>/dev/null &&
        [ "$media_proof_identity" = "$MEDIA_INTERFACE $MEDIA_PID $media_start_time" ] ||
        fail media_interface_unverified
    printf '%s %s %s\n' "$media_proof_identity" "${counts_after##* }" "$DEVICE" >"$MEDIA_RUN/interface" ||
        fail media_interface_unverified
    date +%s >"$MEDIA_RUN/answer-checked" || fail media_answer_time_unverified
    MEDIA_STATUS=ready
}

media_answer_fresh() {
    [ -r "$MEDIA_RUN/answer-checked" ] && read -r media_checked < "$MEDIA_RUN/answer-checked" || return 1
    case "$media_checked" in ''|*[!0-9]*) return 1 ;; esac
    media_now=$(date +%s) || return 1
    [ "$media_checked" -gt 0 ] && [ "$media_checked" -le "$media_now" ] &&
        [ "$((media_now-media_checked))" -lt 300 ]
}

media_reconcile() {
    [ "$PROFILE_LAN" = "$PILOT_ADDRESS" ] || fail media_lan_changed
    [ "$MEDIA_TUNNEL" = "$TUNNEL" ] || fail media_tunnel_changed
    # A legacy filter assigned since activation may be absent from narrow RCI.
    # Reuse a recent full proof during healthy one-minute checks.
    if ! auto_route_proof_fresh; then
        snapshot "$WORK/current" || fail media_dns_snapshot_unverified
        if ! auto_routes_current; then
            MEDIA_STATUS=dns_auto_route_unverified
            VWARD_DNS_AUTO_DISABLE_REASON=route_unverified media_disable
            return
        fi
    fi
    if ! media_interface 2>/dev/null; then
        rm -f "$MEDIA_RUN/interface"
        MEDIA_STATUS=waiting_vpn
        echo "result=media_dns_waiting_vpn"
        return 0
    fi
    # Reuse proof for the same listener and tunnel until forwarding fails.
    if media_current_pid && media_counts=$(media_health 2>/dev/null) &&
       read_live_rules && cmp -s "$WORK/live" "$WORK/pilot"; then
        if [ "$(cat "$MEDIA_RUN/interface" 2>/dev/null)" != \
             "$MEDIA_INTERFACE $MEDIA_PID $media_start_time ${media_counts##* } $DEVICE" ]; then
            media_probe -port "$PORT" -address "$PILOT_ADDRESS" || fail local_dns_probe_failed
            media_ready
        elif ! media_answer_fresh; then
            # A timed renewal does not reattach bindings. A process, tunnel
            # or forwarding-failure change instead requires new active proof.
            media_probe -port "$PORT" -address "$PILOT_ADDRESS" || fail local_dns_probe_failed
            media_probe -port 53 || fail keenetic_probe_failed
            media_current_pid || fail media_interface_unverified
            date +%s >"$MEDIA_RUN/answer-checked" || fail media_answer_time_unverified
        fi
        MEDIA_STATUS=ready
        echo "result=media_dns_ready"
        return 0
    fi
    # Both views may contain a subset after reload. Foreign or duplicate rules
    # remain untouched, even if they overlap with this component's zones.
    snapshot "$WORK/current" && read_live_rules || fail media_dns_snapshot_unverified
    for media_view in current live; do
        compare_rules -23 "$WORK/$media_view" "$WORK/pilot" >"$WORK/diff" &&
            [ ! -s "$WORK/diff" ] || fail media_dns_scope_conflict
    done
    rm -f "$MEDIA_RUN/interface"
    media_listener || fail local_resolver_failed
    media_probe -port "$PORT" -address "$PILOT_ADDRESS" || fail local_resolver_failed
    compare_rules -23 "$WORK/pilot" "$WORK/current" >"$WORK/missing" || fail media_dns_snapshot_unverified
    compare_rules -23 "$WORK/current" "$WORK/live" >"$WORK/reapply" || fail media_dns_snapshot_unverified
    # Revalidate after the potentially slow check. Reapplying one rule preserves
    # all other DNS rules and forces ndnproxy to rebuild that binding.
    snapshot "$WORK/recheck" && cmp -s "$WORK/current" "$WORK/recheck" &&
        cp "$WORK/live" "$WORK/live-before" && read_live_rules &&
        cmp -s "$WORK/live" "$WORK/live-before" || fail media_dns_snapshot_changed
    if ! auto_routes_current; then
        MEDIA_STATUS=dns_auto_route_unverified
        VWARD_DNS_AUTO_DISABLE_REASON=route_unverified media_disable
        return
    fi
    auto_snapshot_current || fail dns_auto_snapshot_changed
    if [ -s "$WORK/missing" ]; then auto_event attach missing_config "$WORK/missing"; fi
    if [ -s "$WORK/reapply" ]; then auto_event reapply missing_live "$WORK/reapply"; fi
    while IFS= read -r rule; do ndm "$rule" || fail attach_failed; done <"$WORK/missing"
    while IFS= read -r rule; do
        ndm "no $rule" && ndm "$rule" || fail attach_failed
    done <"$WORK/reapply"
    snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/pilot" &&
        wait_live_rules "$WORK/pilot" || fail live_dns_attachment_unverified
    media_ready
    echo "result=media_dns_recovered"
}

# Reconcile a separate scope. A nested invocation uses the existing
# guarded DNS controller, with its own port, PID and recovery record.
auto_sync() {
    auto_state=$STATE/auto
    auto_targets=${VWARD_DNS_AUTO_STATE:-$ROOT/tmp/vward-dns-auto.targets}
    auto_switch=${VWARD_ROUTE_ENGINE_ETC:-$ROOT/opt/etc/vward/route-engine}/dns-auto.off
    auto_lock=$ROOT/tmp/vward-dns-auto-sync.lock
    [ -r "$ADMISSION" ] || fail admission_library_missing
    . "$ADMISSION"
    auto_updating=0
    if [ "$1" = auto-suspend ] && [ -n "${VWARD_DNS_AUTO_UPDATE_TOKEN:-}" ]; then
        auto_update_owner || fail updater_busy
        auto_updating=1
    else
        vward_admission_enter dns-auto || exit 1
    fi
    if ! vward_lock_take "$auto_lock"; then
        vward_admission_leave
        [ "$auto_updating" = 0 ] || fail dns_auto_sync_busy
        exit 0
    fi
    auto_tmp=
    trap '[ -z "$auto_tmp" ] || rm -rf "$auto_tmp"; vward_lock_release "$auto_lock"; vward_admission_leave' EXIT
    trap 'exit 130' HUP INT TERM
    auto_tmp=$(mktemp -d "$ROOT/tmp/vward-dns-auto.XXXXXX") || fail work_directory
    auto_call() {
        VWARD_DNS_AUTO_ROLE=1 VWARD_DNS_AUTO_SCOPE="$auto_tmp/scope" \
            VWARD_DNS_AUTO_PROOF="$auto_tmp/targets" VWARD_DNS_AUTO_TUNNEL="${auto_device:-}" \
            VWARD_DNS_AUTO_DISABLE_REASON="${2:-}" VWARD_DNS_PILOT_STATE="$auto_state" "$0" "$1"
    }
    auto_owned() { present "$auto_state/media-owned" || present "$auto_state/media-enabled"; }
    if [ -e "$TRIAL_PENDING" ]; then
        [ "$auto_updating" = 0 ] || fail prior_trial_requires_restore
        exit 0
    fi

    # This path is written atomically by the Go core. A missing or incomplete
    # routing snapshot cannot authorize a new attachment.
    auto_disable_reason=
    if [ "$auto_updating" = 1 ]; then auto_disable_reason=updater
    elif [ "$1" = auto-suspend ]; then auto_disable_reason=requested_suspend
    elif present "$auto_switch" || present "$MEDIA_OFF"; then auto_disable_reason=disabled
    elif ! owned_file "$auto_targets"; then auto_disable_reason=snapshot_unavailable
    fi
    if [ -n "$auto_disable_reason" ]; then
        if auto_owned; then auto_call media-disable "$auto_disable_reason"; fi
        exit $?
    fi
    [ -r "$PROFILE" ] || exit 1
    . "$PROFILE"
    vward_profile_load || exit 1
    auto_device=${VWARD_TUNNEL_DEVICE:-}
    case "$auto_device" in opkgtun[0-9]) ;; *) exit 1 ;; esac
    if ! copy_auto_proof "$auto_targets" "$auto_tmp/targets" ||
       ! validate_auto_proof "$auto_tmp/targets" "$auto_device"; then
        if auto_owned; then auto_call media-disable snapshot_invalid; fi
        exit $?
    fi

    # Manual scope takes precedence. Its active journal is immutable even
    # when the owner edits the configuration file for the next enable.
    : > "$auto_tmp/manual"
    if owned_file "$MEDIA_OWNED"; then
        sed -n '5,$p' "$MEDIA_OWNED" > "$auto_tmp/manual" || exit 1
        if [ ! -s "$auto_tmp/manual" ]; then
            auto_domains=$BASE/domains.txt
            [ -r "$auto_domains" ] || auto_domains=$ROOT/opt/share/vward/dns-media/domains.txt
            cp "$auto_domains" "$auto_tmp/manual" || exit 1
        fi
    elif present "$MEDIA_OWNED"; then
        exit 1
    fi
    awk '
        function inside(a,b) {
            return a == b || (length(a)>length(b) && substr(a,length(a)-length(b))=="." b)
        }
        FILENAME == ARGV[1] {manual[$0]=1; next}
        FNR <= 3 {next}
        {
            if (FNR > 35 || length($0)>253 || $0 !~ /^[a-z0-9-]+(\.[a-z0-9-]+)+$/) exit 1
            for (name in manual) if (inside($0,name) || inside(name,$0)) next
            if (++kept == 1) print "probe=" $0
            print
        }
    ' "$auto_tmp/manual" "$auto_tmp/targets" >"$auto_tmp/scope" || exit 1
    if [ ! -s "$auto_tmp/scope" ]; then
        if auto_owned; then auto_call media-disable scope_empty; fi
        exit $?
    fi
    if auto_owned; then
        owned_file "$auto_state/media-owned" || exit 1
        sed '1,3d' "$auto_state/media-owned" > "$auto_tmp/previous" || exit 1
        if cmp -s "$auto_tmp/scope" "$auto_tmp/previous" && present "$auto_state/media-enabled"; then
            auto_call media-reconcile
            exit $?
        fi
        auto_call media-disable scope_changed || exit 1
    fi
    if auto_call media-enable; then exit 0; fi
    # Restore the previous scope only when it remains a subset of the
    # currently confirmed names.
    if [ -s "$auto_tmp/previous" ] && ! auto_owned; then
        sed '1d' "$auto_tmp/previous" > "$auto_tmp/old-zones" || exit 1
        sed '1d' "$auto_tmp/scope" > "$auto_tmp/new-zones" || exit 1
        compare_rules -23 "$auto_tmp/old-zones" "$auto_tmp/new-zones" > "$auto_tmp/withdrawn" || exit 1
        if [ ! -s "$auto_tmp/withdrawn" ]; then
            cp "$auto_tmp/previous" "$auto_tmp/scope" || exit 1
            auto_call media-enable || exit 1
        fi
    fi
    exit 1
}

# Packaged installs select the signed binary for their CPU. Portable pilot
# bundles continue to use their adjacent executable.
media_select_binary() {
    [ -z "${VWARD_DNS_BIN:-}" ] || return 0
    case "$(uname -m)" in
        aarch64|arm64) media_arch=arm64 ;;
        x86_64|amd64) media_arch=amd64 ;;
        mips*)
            if [ "$(dd if=/bin/sh bs=1 skip=5 count=1 2>/dev/null)" = "$(printf '\002')" ]; then
                media_arch=mips
            else
                media_arch=mipsle
            fi ;;
        *) return 0 ;;
    esac
    media_packaged=$ROOT/opt/share/vward/dns-media/vward-dns-linux-$media_arch
    if [ -x "$media_packaged" ] || [ "${0##*/}" = vward-dns-media.sh ]; then
        BIN=$media_packaged
    fi
}

auto_status() {
    status_run=$ROOT/tmp/vward-dns-auto
    status_owned=$STATE/auto/media-owned
    status_enabled=$STATE/auto/media-enabled
    status_result=idle
    if present "$MEDIA_OFF" || present "${VWARD_ROUTE_ENGINE_ETC:-$ROOT/opt/etc/vward/route-engine}/dns-auto.off"; then
        status_result=off
        if present "$status_owned" || present "$status_enabled"; then status_result=recovery_required; fi
    else
        status_last=
        [ ! -r "$status_run/status" ] || read -r status_last < "$status_run/status"
        if present "$status_owned" || present "$status_enabled"; then
            status_result=recovery_required
            if owned_file "$status_owned" && owned_file "$status_enabled" && cmp -s "$status_owned" "$status_enabled"; then
                status_result=recovering
                case "$status_last" in
                    waiting_vpn) status_result=waiting_vpn ;;
                    ready)
                        MEDIA_RUN=$status_run
                        media_select_binary
                        MEDIA_EXE=$(readlink -f "$BIN") || MEDIA_EXE=$BIN
                        if [ -r "$ADMISSION" ] && owned_file "$MEDIA_RUN/interface" &&
                           read -r status_index status_pid status_start status_failures DEVICE < "$MEDIA_RUN/interface"; then
                            case "$DEVICE" in ''|*[!a-zA-Z0-9._-]*) ;; *)
                                . "$ADMISSION"
                                if ! media_interface 2>/dev/null; then
                                    status_result=waiting_vpn
                                elif [ "$MEDIA_INTERFACE" = "$status_index" ] && media_pid &&
                                     [ "$MEDIA_PID $media_start_time" = "$status_pid $status_start" ]; then
                                    status_result=ready
                                fi ;;
                            esac
                        fi
                        ;;
                esac
            fi
        fi
        if [ "$status_result" = idle ] || [ "$status_result" = recovering ]; then
            case "$status_last" in
                dns_auto_route_unverified|media_dns_snapshot_unverified|dns_auto_local_filter_unverified)
                    status_result=route_unverified ;;
                dns_auto_snapshot_changed) status_result=snapshot_changed ;;
                local_resolver_failed|keenetic_probe_failed|local_health_unverified|media_interface_unverified|queries_not_seen_by_vward_dns)
                    status_result=resolver_unavailable ;;
            esac
        fi
    fi
    printf 'state=%s\n' "$status_result"
}

[ "$#" = 1 ] || fail usage
case "$1" in
    auto-sync|auto-suspend) auto_sync "$1"; exit $? ;;
    auto-status) auto_status; exit $? ;;
    media-status)
        if present "$MEDIA_ENABLED" && present "$MEDIA_OWNED"; then
            media_result=recovering
            [ ! -r "$MEDIA_RUN/status" ] || read -r media_result < "$MEDIA_RUN/status"
            printf 'state=%s\n' "$media_result"
        elif present "$MEDIA_ENABLED" || present "$MEDIA_OWNED"; then
            echo "state=recovery_required"
        else
            echo "state=off"
        fi
        exit 0
        ;;
    media-enable|media-reconcile|media-disable) RECOVERY=$MEDIA_OWNED ;;
    serve|probe|plan|trial|restore|faults) ;;
    *) fail usage ;;
esac
case "$1" in media-reconcile|media-disable)
    if ! present "$RECOVERY" && ! present "$MEDIA_ENABLED"; then exit 0; fi ;;
esac
HOLD_SECONDS=0
if [ "$1" = trial ]; then
    HOLD_SECONDS=${VWARD_DNS_PILOT_HOLD_SECONDS:-0}
    case "$HOLD_SECONDS" in *[!0-9]*) fail invalid_hold_seconds ;; esac
    [ "$HOLD_SECONDS" -le 180 ] 2>/dev/null || fail invalid_hold_seconds
fi
case "$1" in media-enable|media-reconcile|media-disable|faults) media_select_binary ;; esac
case "$1" in
    media-disable|media-reconcile|restore) ;;
    *) [ -x "$BIN" ] || fail binary_missing ;;
esac
[ -r "$PROFILE" ] || fail profile_missing
. "$PROFILE"
vward_profile_load || fail profile_unavailable
PROFILE_LAN=${VWARD_LAN_ADDRESS:-}
PILOT_ADDRESS=$PROFILE_LAN
MEDIA_TUNNEL=${VWARD_TUNNEL_INTERFACE:-}
LEGACY_RECORD=0
if [ "$1" = restore ]; then
    [ -f "$STATE/pending" ] && [ ! -L "$STATE/pending" ] || fail missing_recovery_record
    IFS= read -r pending_first < "$STATE/pending" || fail invalid_recovery_record
    case "$pending_first" in
        pilot_address=*) PILOT_ADDRESS=${pending_first#pilot_address=} ;;
        'ip name-server '*) PILOT_ADDRESS=127.0.0.1; LEGACY_RECORD=1 ;;
        *) fail invalid_recovery_record ;;
    esac
fi
if [ "$RECOVERY" = "$MEDIA_OWNED" ] && present "$RECOVERY"; then
    owned_file "$RECOVERY" || fail invalid_recovery_record
    {
        IFS= read -r pending_first &&
        IFS= read -r pending_tunnel
    } < "$RECOVERY" || fail invalid_recovery_record
    case "$pending_first" in pilot_address=*) PILOT_ADDRESS=${pending_first#pilot_address=} ;;
        *) fail invalid_recovery_record ;;
    esac
    case "$pending_tunnel" in tunnel=OpkgTun[0-9]) MEDIA_TUNNEL=${pending_tunnel#tunnel=} ;;
        *) fail invalid_recovery_record ;;
    esac
fi
vward_valid_ipv4 "$PILOT_ADDRESS" || fail invalid_pilot_address
case "$PILOT_ADDRESS" in
    0.*) fail invalid_pilot_address ;;
    127.*) [ "$LEGACY_RECORD" = 1 ] || fail invalid_pilot_address ;;
esac
[ "$1" != faults ] || exec "$BIN" faults -port "$PORT" -address "$PILOT_ADDRESS"
[ "$1" != probe ] || exec "$BIN" probe -port "$PORT" -address "$PILOT_ADDRESS"
TUNNEL=${VWARD_TUNNEL_INTERFACE:-}
DEVICE=${VWARD_TUNNEL_DEVICE:-}
case "$TUNNEL" in OpkgTun[0-9]) ;; *) fail not_an_opkg_tunnel ;; esac
[ "$DEVICE" = "$(printf '%s' "$TUNNEL" | tr 'A-Z' 'a-z')" ] || fail tunnel_device_unverified
[ "$1" != serve ] || exec "$BIN" serve -tunnel "$DEVICE" -port "$PORT" -address "$PILOT_ADDRESS"

WORK=$(mktemp -d "$ROOT/tmp/vward-dns-pilot.XXXXXX") || fail work_directory
trap cleanup EXIT
trap 'exit 130' HUP INT TERM

if [ "$RECOVERY" = "$MEDIA_OWNED" ]; then
    if present "$RECOVERY"; then
        # New records carry their scope. Older records retain the built-in scope.
        sed '1,3d' "$RECOVERY" > "$WORK/scope" || fail invalid_recovery_record
        if [ -s "$WORK/scope" ]; then MEDIA_SCOPE=$WORK/scope; fi
    elif [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then
        owned_file "${VWARD_DNS_AUTO_SCOPE:-}" || fail unsafe_dns_scope_file
        MEDIA_SCOPE=$VWARD_DNS_AUTO_SCOPE
    elif present "$MEDIA_CONFIG"; then
        owned_file "$MEDIA_CONFIG" || fail unsafe_dns_scope_file
        case "$(ls -ldn "$MEDIA_CONFIG" 2>/dev/null)" in
            -rw-------[\ .+]*) ;;
            *) fail unsafe_dns_scope_file ;;
        esac
        # Bounded before parsing, even if a malformed file has no line breaks.
        dd if="$MEDIA_CONFIG" bs=17000 count=1 > "$WORK/scope" 2>/dev/null || fail scope_file_missing
        [ "$(wc -c < "$WORK/scope")" -lt 17000 ] || fail invalid_dns_scope
        MEDIA_SCOPE=$WORK/scope
    fi
fi

if [ -n "$MEDIA_SCOPE" ]; then
    awk '
        function host(s, labels, n, i) {
            if (length(s) > 253 || s !~ /^[a-z0-9-]+(\.[a-z0-9-]+)+$/) return 0
            n=split(s, labels, ".")
            for (i=1; i<=n; i++)
                if (length(labels[i]) > 63 || labels[i] ~ /^-|-$/) return 0
            return 1
        }
        function inside(a, b) {
            return a == b || (length(a) > length(b) &&
                substr(a, length(a)-length(b)) == "." b)
        }
        NR == 1 {
            probe=substr($0,7)
            if ($0 !~ /^probe=/ || !host(probe)) bad=1
            next
        }
        {
            if (NR > 65 || !host($0)) {bad=1; exit}
            for (z in zones) if (inside(z,$0) || inside($0,z)) {bad=1; exit}
            zones[$0]=1
            if (inside(probe,$0)) covered=1
            print
        }
        END {if (bad || !covered) exit 1}
    ' "$MEDIA_SCOPE" > "$WORK/zones" || fail invalid_dns_scope
    # Normalize a missing trailing newline so the journal can reproduce this file.
    { head -n 1 "$MEDIA_SCOPE"; cat "$WORK/zones"; } > "$WORK/canonical-scope" || fail invalid_dns_scope
    MEDIA_SCOPE=$WORK/canonical-scope
    DOMAINS=$(cat "$WORK/zones") || fail invalid_dns_scope
else
    DOMAIN_FILE=$BASE/domains.txt
    [ -r "$DOMAIN_FILE" ] || DOMAIN_FILE=$ROOT/opt/share/vward/dns-media/domains.txt
    DOMAINS=$(cat "$DOMAIN_FILE" 2>/dev/null) || fail scope_file_missing
    [ "$(printf '%s\n' "$DOMAINS" | grep -Ec '^[a-z0-9-]+(\.[a-z0-9-]+)+$')" = 8 ] &&
        [ "$(printf '%s\n' "$DOMAINS" | wc -l)" -eq 8 ] || fail invalid_pilot_domains
fi
if [ "$RECOVERY" = "$MEDIA_OWNED" ]; then
    if [ -n "$MEDIA_SCOPE" ]; then
        MEDIA_SCOPE_SHA=$(sha256sum < "$MEDIA_SCOPE") || fail media_scope_unverified
    else
        MEDIA_SCOPE_SHA=$(printf '%s\n' "$DOMAINS" | sha256sum) || fail media_scope_unverified
    fi
    MEDIA_SCOPE_SHA=${MEDIA_SCOPE_SHA%% *}
fi
for domain in $DOMAINS; do
    for resolver in 8.8.8.8 1.1.1.1; do
        printf 'ip name-server %s %s on %s\n' "$resolver" "$domain" "$TUNNEL"
    done
done | LC_ALL=C sort > "$WORK/legacy" || fail cannot_prepare_restore
for domain in $DOMAINS; do
    printf 'ip name-server %s:%s %s\n' "$PILOT_ADDRESS" "$PORT" "$domain"
done | LC_ALL=C sort > "$WORK/pilot" || fail cannot_prepare_restore
if [ "$1" = plan ]; then
    capture_baseline
    count=$(awk 'END {print NR}' "$WORK/before") || fail cannot_count_baseline
    echo "result=plan_ready tunnel=$TUNNEL pilot_address=$PILOT_ADDRESS port=$PORT domains=8 current_rules=$count active_rules=$count"
    exit 0
fi

if [ "$1" = media-enable ] && [ "${VWARD_DNS_AUTO_ROLE:-0}" != 1 ] && ! present "$MEDIA_OWNED" &&
   present "$STATE/auto/media-owned"; then
    "$0" auto-suspend || fail auto_scope_release_failed
fi
# Reuse VWARD's updater admission and route-change lock. The pilot must not
# bypass a router where the routing journal already owns native writes.
[ ! -e "$ROOT/opt/var/lib/vward/routing" ] && [ ! -L "$ROOT/opt/var/lib/vward/routing" ] ||
    fail routing_journal_present
[ -r "$ADMISSION" ] || fail admission_library_missing
. "$ADMISSION"
if [ "$1" = media-disable ] && [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "${VWARD_DNS_AUTO_UPDATE_TOKEN:-}" ]; then
    auto_update_owner || fail updater_busy
else
    vward_admission_enter dns-pilot || fail updater_busy
fi
vward_lock_take "$LOCK" || fail route_change_busy
LOCKED=1
if [ "$RECOVERY" = "$MEDIA_OWNED" ]; then
    private_dir "$MEDIA_RUN" || fail runtime_directory_unverified
    ! present "$TRIAL_PENDING" || fail prior_trial_requires_restore
    if present "$RECOVERY"; then private_dir "$STATE" || fail unsafe_state_directory; fi
    MEDIA_EXE=$(readlink -f "$BIN") || MEDIA_EXE=$BIN
    if present "$MEDIA_ENABLED"; then
        owned_file "$MEDIA_ENABLED" && cmp -s "$MEDIA_ENABLED" "$RECOVERY" || fail invalid_media_dns_state
    fi
    case "$1" in
        media-disable|media-reconcile)
            owned_file "$RECOVERY" || fail missing_recovery_record
            : >"$WORK/before" && prepare_recovery &&
                cmp -s "$WORK/recovery" "$RECOVERY" || fail invalid_recovery_record
            if [ "$1" = media-disable ]; then
                VWARD_DNS_AUTO_DISABLE_REASON=${VWARD_DNS_AUTO_DISABLE_REASON:-requested_disable} media_disable
                exit $?
            fi
            if ! present "$MEDIA_ENABLED"; then
                VWARD_DNS_AUTO_DISABLE_REASON=incomplete_enable media_disable
                exit $?
            fi
            if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then
                if present "${VWARD_ROUTE_ENGINE_ETC:-$ROOT/opt/etc/vward/route-engine}/dns-auto.off"; then
                    VWARD_DNS_AUTO_DISABLE_REASON=disabled media_disable
                    exit $?
                fi
                auto_default_rc=0
                auto_default_dns_unfiltered || auto_default_rc=$?
                case "$auto_default_rc" in
                    0) ;;
                    2)
                        MEDIA_STATUS=dns_auto_route_unverified
                        VWARD_DNS_AUTO_DISABLE_REASON=local_default_dns media_disable
                        exit $? ;;
                    *) fail dns_auto_local_filter_unverified ;;
                esac
            fi
            [ ! -e "$MEDIA_OFF" ] || fail vward_is_off
            media_reconcile
            exit $?
            ;;
        media-enable)
            [ ! -e "$MEDIA_OFF" ] || fail vward_is_off
            if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then
                [ "${VWARD_DNS_AUTO_TUNNEL:-}" = "$DEVICE" ] || fail media_tunnel_changed
                [ ! -e "${VWARD_ROUTE_ENGINE_ETC:-$ROOT/opt/etc/vward/route-engine}/dns-auto.off" ] || fail dns_auto_is_off
                auto_default_dns_unfiltered || fail dns_auto_local_filter_unverified
                grep -q '^vu_dns_auto_quiesce()' "${VWARD_UPDATER_ROOT:-$ROOT/opt/share/vward/updater}/current/vward-update-common-base.sh" || fail dns_auto_updater_unverified
                snapshot "$WORK/startup" startup || fail startup_dns_unverified
            fi
            ! present "$RECOVERY" || fail media_dns_already_owned
            capture_baseline
            [ ! -s "$WORK/before" ] || fail media_dns_requires_zero_rules
            media_interface 2>/dev/null || fail media_vpn_not_ready
            # An interrupted enable can leave a listener without an ownership
            # record. Start the new scope with a fresh listener.
            media_stop || fail resolver_stop_unverified
            media_listener || fail local_resolver_failed
            media_probe -port "$PORT" -address "$PILOT_ADDRESS" || fail local_resolver_failed
            private_dir "$STATE" && prepare_recovery || fail cannot_prepare_restore
            capture_baseline
            [ ! -s "$WORK/before" ] || fail media_dns_requires_zero_rules
            if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then
                auto_routes_current || fail dns_auto_route_unverified
                auto_snapshot_current || fail dns_auto_snapshot_changed
            fi
            record "$WORK/recovery" "$RECOVERY" || fail cannot_record_restore
            UNDO=1
            auto_event attach enable "$WORK/pilot"
            while IFS= read -r rule; do ndm "$rule" || fail attach_failed; done <"$WORK/pilot"
            snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/pilot" &&
                wait_live_rules "$WORK/pilot" || fail live_dns_attachment_unverified
            media_ready
            record "$WORK/recovery" "$MEDIA_ENABLED" || fail cannot_commit_media_dns
            echo "result=media_dns_enabled"
            exit 0
            ;;
    esac
fi
[ "$1" != trial ] || { ! present "$MEDIA_OWNED" && ! present "$MEDIA_ENABLED"; } || fail media_dns_already_owned
if [ "$1" = restore ]; then
    if [ "$LEGACY_RECORD" = 1 ]; then
        cp "$STATE/pending" "$WORK/before" && cmp -s "$WORK/before" "$WORK/legacy" || fail invalid_recovery_record
    else
        sed '1d' "$STATE/pending" > "$WORK/before" && valid_baseline "$WORK/before" || fail invalid_recovery_record
    fi
    prepare_recovery || fail cannot_prepare_restore
    restore || fail dns_restore_unverified
    echo "result=original_dns_configuration_restored"
    exit 0
fi

[ ! -e "$STATE/pending" ] && [ ! -L "$STATE/pending" ] || fail prior_trial_requires_restore
capture_baseline
prepare_recovery || fail cannot_prepare_restore
"$BIN" probe -port "$PORT" -address "$PILOT_ADDRESS" || fail local_resolver_failed
"$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" >/dev/null || fail local_health_unverified
mkdir -p "$STATE" && [ -d "$STATE" ] && [ ! -L "$STATE" ] && [ -O "$STATE" ] || fail unsafe_state_directory
pending=$(mktemp "$STATE/pending.XXXXXX") || fail cannot_record_restore
if ! cat "$WORK/recovery" > "$pending" || ! mv "$pending" "$STATE/pending"; then
    rm -f "$pending"
    fail cannot_record_restore
fi
UNDO=1
while IFS= read -r rule; do ndm "$rule" || fail attach_failed; done < "$WORK/pilot"
while IFS= read -r rule; do ndm "no $rule" || fail attach_failed; done < "$WORK/before"
snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/pilot" || fail attachment_unverified
wait_live_rules "$WORK/pilot" || fail live_dns_attachment_unverified
media_prove_forwarded
echo "result=trial_verified"
if [ "$HOLD_SECONDS" -gt 0 ]; then
    sleep "$HOLD_SECONDS" </dev/null >/dev/null 2>&1 & hold_pid=$!
    echo "result=trial_hold seconds=$HOLD_SECONDS"
    wait "$hold_pid" || fail trial_hold_interrupted
    hold_pid=
fi
