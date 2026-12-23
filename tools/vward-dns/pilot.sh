#!/bin/sh
# VWARD_LEGACY_DNS_PRESERVE_V1
# Legacy compatibility only. New native per-domain DNS bindings are not admitted.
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
FILTER_STORE=${VWARD_ADS_STATE:-$ROOT/opt/var/lib/vward/ads-privacy-guard}/filter-generations
DOH_ETC=$ROOT/opt/etc/vward
DOH_INTENTS=$DOH_ETC/doh-service-intents.private
DOH_CATALOG=$DOH_ETC/doh-catalog.private
DOH_FETCHED=$ROOT/opt/var/lib/vward/services/catalog.json
DOH_BUNDLED=$ROOT/opt/share/vward/console/services-catalog.json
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
RESTORE_ALLOWED=0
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
        NF {last=$0}
        /^! [$][$][$] Model: / {seen_model=1}
        /^system([[:space:]]|$)/ {seen_system=1}
        kind == "startup" && /^([[:alnum:]_]+::)+[[:alnum:]_]+[[:space:]]+error([^[:alnum:]_]|$)/ {bad=1}
        ($1 == "ip" || $1 == "ipv6") && $2 == "name-server" && NF >= 4 && overlaps($4) {
            $1 = $1; print; next
        }
        $1 == "https" || $1 == "tls" || $1 == "dns-proxy" || $1 == "filter" {
            for (i = 1; i < NF; i++) if ($i == "domain" && overlaps($(i+1))) {print "foreign encrypted DNS rule"; next}
        }
        END {
            if (bad || !seen_separator || (kind == "startup" ? (!seen_config_interface || !seen_model || !seen_system || last != "!") : !seen_interface)) exit 1
        }
    ' "$WORK/config" > "$WORK/rows" || return 1
    LC_ALL=C sort "$WORK/rows" > "$1"
}

ndm() {
    # The only native mutation path is the explicit recovery of an old,
    # independently saved, non-empty baseline. No release-default callers.
    [ "$RESTORE_ALLOWED" = 1 ] && [ "$RECOVERY" = "$TRIAL_PENDING" ] || return 1
    case "$1" in
        'no ip name-server '*) grep -qxF "${1#no }" "$WORK/pilot" || return 1 ;;
        'ip name-server '*) grep -qxF "$1" "$WORK/before" || return 1 ;;
        *) return 1 ;;
    esac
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
    [ "$RESTORE_ALLOWED" = 1 ] && [ "$RECOVERY" = "$TRIAL_PENDING" ] &&
        owned_file "$RECOVERY" && cmp -s "$RECOVERY" "$WORK/recovery" || return 1
    # The old replacement must already be independently confirmed in flash.
    # Empty/unknown baselines cannot authorize deleting an active DNS path.
    [ -s "$WORK/before" ] && snapshot "$WORK/startup" startup &&
        cmp -s "$WORK/startup" "$WORK/before" || return 1
    snapshot "$WORK/current" || return 1
    compare_rules -23 "$WORK/current" "$WORK/allowed" > "$WORK/diff" && [ ! -s "$WORK/diff" ] || return 1
    compare_rules -23 "$WORK/before" "$WORK/current" > "$WORK/diff" || return 1
    while IFS= read -r rule; do ndm "$rule" || :; done < "$WORK/diff"
    # First prove old rows present in both running and effective configuration;
    # if forwarding configuration has not caught up, preserve the pilot.
    snapshot "$WORK/current" && read_live_rules || return 1
    for view in current live; do
        compare_rules -23 "$WORK/before" "$WORK/$view" > "$WORK/diff" && [ ! -s "$WORK/diff" ] || return 1
        compare_rules -23 "$WORK/$view" "$WORK/allowed" > "$WORK/diff" && [ ! -s "$WORK/diff" ] || return 1
    done
    compare_rules -12 "$WORK/pilot" "$WORK/current" > "$WORK/remove" || return 1
    while IFS= read -r rule; do ndm "no $rule" || :; done < "$WORK/remove"
    snapshot "$WORK/current" && cmp -s "$WORK/current" "$WORK/before" &&
        wait_live_rules "$WORK/before" || return 1
    rm -f "$RECOVERY"
}

cleanup() {
    status=$?
    trap '' HUP INT TERM
    [ -z "${hold_pid:-}" ] || { kill "$hold_pid" 2>/dev/null; wait "$hold_pid" 2>/dev/null; }
    [ -z "${nd_pid:-}" ] || { kill "$nd_pid" 2>/dev/null; wait "$nd_pid" 2>/dev/null; }
    [ -z "${nd_timer:-}" ] || { kill "$nd_timer" 2>/dev/null; wait "$nd_timer" 2>/dev/null; }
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
    # When launching a missing listener, prove the new executable started.
    # Existing healthy legacy processes are never retired by reconciliation.
    media_pid && [ "/proc/$MEDIA_PID/exe" -ef "$MEDIA_EXE" ]
}

media_health() {
    "$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" -forwarding
}

media_probe() {
    if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
    "$BIN" probe "$@"
}

# The existing scoped path remains scoped. This is not a global DNS admission.
# Never restart a healthy listener merely because the owner staged another pack.
# A separately committed preserving controller may be running with the exact
# published 39.31 binaries after interrupted main update/rollback. Those
# binaries accept ordinary pilot flags, but not the new DoH/consent flags.
# Check the actual SHA at launch, not its reported version.
media_exact_3931_binary() {
    media_old_digest=$(sha256sum "${1:-$BIN}" 2>/dev/null) || return 1
    case "${media_old_digest%% *}" in
        eba9339a829785bba1915a6841c510b61bf63d2d2ec37e11085808783e5ff63f|41fe202efd31508677bdb41e6072c5bc01255e54f177925e695624305b42705e|b6b20717909952a6de63d395f687f3be5b9e8f970971b04bdafd14832c51c93f|d969faa89062bb00048b77b512e4355fb2a5dbef6c1f7547fe20ae83a367666b) return 0 ;;
        *) return 1 ;;
    esac
}

# A rollback must not downgrade a previously selected persisted policy when
# volatile /tmp admission markers disappear on reboot. The legacy binary has
# no parser for these features; only explicit empty/off records are safe.
media_old_policy_safe() {
    if [ -n "${DOH_INTENTS:-}" ] && present "$DOH_INTENTS"; then
        owned_file "$DOH_INTENTS" || return 1
        [ "$(wc -c < "$DOH_INTENTS")" -le 40 ] && [ "$(tail -c 1 "$DOH_INTENTS" | wc -l)" = 1 ] || return 1
        awk -F '\t' 'NR!=1 || NF!=2 || $1!="VWARD_DOH_INTENT_V1" || $2!~/^[1-9][0-9]*$/ || length($2)>8 {bad=1} END{exit bad||NR!=1}' "$DOH_INTENTS" || return 1
    fi
    if [ -n "${FILTER_STORE:-}" ] && present "$FILTER_STORE/SCOPED-INTENT"; then
        owned_file "$FILTER_STORE/SCOPED-INTENT" || return 1
        [ "$(wc -c < "$FILTER_STORE/SCOPED-INTENT")" -le 100 ] && [ "$(tail -c 1 "$FILTER_STORE/SCOPED-INTENT" | wc -l)" = 1 ] || return 1
        awk 'NR!=1 || NF!=4 || $1!="VWFI1" || length($2)!=64 || $2~/[^0-9a-f]/ || $3!="off" || $4!="none" || $0!=$1 " " $2 " " $3 " " $4 {bad=1} END{exit bad||NR!=1}' "$FILTER_STORE/SCOPED-INTENT" || return 1
    fi
}

media_filter_selection() {
    MEDIA_FILTER_GENERATION=off
    if [ -e "$FILTER_STORE" ] || [ -L "$FILTER_STORE" ]; then
        MEDIA_FILTER_GENERATION=$("$BIN" filter-pilot-selection "$FILTER_STORE") || return 1
    fi
    case "$MEDIA_FILTER_GENERATION" in
        off) return 0 ;;
        ''|*[!0-9a-f]*) return 1 ;;
    esac
    [ "${#MEDIA_FILTER_GENERATION}" -eq 64 ]
}

# DoH can only replace the DNS upstream inside an existing owned auto VPN
# scope. It cannot authorize a native DNS attachment or change any routes.
# The process starts ordinary; activation is a separate fresh PID-bound
# approval, written only after the actual auto-route and forwarding checks.
media_doh_inventory() {
    DOH_INVENTORY=$DOH_BUNDLED
    if present "$DOH_FETCHED"; then DOH_INVENTORY=$DOH_FETCHED; fi
}
media_doh_reconcile() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "$MEDIA_SCOPE" ] || return 0
    media_current_pid && owned_file "$RECOVERY" && owned_file "$MEDIA_ENABLED" &&
        cmp -s "$MEDIA_ENABLED" "$RECOVERY" || return 0
    # Do not signal a previously shipped process or reuse a selection from
    # another listener. Its launch record pins the inventory path and PID.
    owned_file "$MEDIA_RUN/doh-capable" && read -r doh_pid doh_start doh_inventory < "$MEDIA_RUN/doh-capable" &&
        [ "$doh_pid $doh_start" = "$MEDIA_PID $media_start_time" ] || return 0
    media_doh_inventory
    if [ "$doh_inventory" != "$DOH_INVENTORY" ]; then
        rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0
    fi
    doh_selected=$("$BIN" doh-pilot-selection -scope "$MEDIA_SCOPE" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" 2>/dev/null) || {
        rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0;
    }
    case "$doh_selected" in ''|*[!0-9a-f]*) rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0;; esac
    [ "${#doh_selected}" -eq 64 ] || { rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0; }
    doh_same=0
    if owned_file "$MEDIA_RUN/doh-applied" && [ "$(cat "$MEDIA_RUN/doh-applied")" = "$MEDIA_PID $media_start_time $doh_selected" ]; then doh_same=1; fi
    # Renew the DNS-only VPN fallback lease while the already owned path and
    # live scope are still current. DoH endpoint failure is not a native route
    # failure. Re-read the full config only for new selection or expired
    # existing route proof (the normal five-minute proof budget).
    if [ "$doh_same" != 1 ] || ! auto_route_proof_fresh; then
        if ! snapshot "$WORK/doh-current" || ! cmp -s "$WORK/doh-current" "$WORK/pilot" || ! auto_routes_current; then
            rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0
        fi
    fi
    if ! read_live_rules || ! cmp -s "$WORK/live" "$WORK/pilot" ||
       ! auto_snapshot_current || ! media_current_pid || [ "$doh_pid $doh_start" != "$MEDIA_PID $media_start_time" ]; then
        rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0
    fi
    doh_check=$("$BIN" doh-pilot-selection -scope "$MEDIA_SCOPE" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" 2>/dev/null) || return 0
    [ "$doh_check" = "$doh_selected" ] || { rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved"; return 0; }
    doh_stamp=$(date +%s) || return 0
    # Separate receipt for DNS fallback. The prior working forwarding receipt
    # must name the same process AND actual current tunnel index. Ordinary DNS
    # can only use that bound tunnel, never authorize a native route rewrite.
    if media_interface 2>/dev/null && owned_file "$MEDIA_RUN/interface" &&
       read -r doh_index doh_forward_pid doh_forward_start doh_forward_fail doh_forward_device < "$MEDIA_RUN/interface" &&
       [ "$doh_index $doh_forward_pid $doh_forward_start $doh_forward_device" = "$MEDIA_INTERFACE $MEDIA_PID $media_start_time $DEVICE" ]; then
        doh_lease=$(mktemp "$MEDIA_RUN/doh-vpn.XXXXXX") || return 0
        printf '%s %s %s %s %s %s %s\n' "$MEDIA_PID" "$media_start_time" "$doh_stamp" "$doh_selected" "$DEVICE" "$MEDIA_INTERFACE" "$MEDIA_SCOPE_SHA" > "$doh_lease" &&
            mv -f "$doh_lease" "$MEDIA_RUN/doh-vpn-approved" || rm -f "$doh_lease" "$MEDIA_RUN/doh-vpn-approved"
    else
        rm -f "$MEDIA_RUN/doh-vpn-approved"
    fi
    if [ "$doh_same" = 1 ]; then return 0; fi
    doh_tmp=$(mktemp "$MEDIA_RUN/doh-approve.XXXXXX") || return 0
    printf '%s %s %s %s\n' "$MEDIA_PID" "$media_start_time" "$doh_stamp" "$doh_selected" > "$doh_tmp" &&
        mv -f "$doh_tmp" "$MEDIA_RUN/doh-approved" || rm -f "$doh_tmp"
}

media_doh_applied_current() {
    owned_file "$MEDIA_RUN/doh-applied" && read -r doh_ack_pid doh_ack_start doh_ack_hash < "$MEDIA_RUN/doh-applied" &&
        [ "$doh_ack_pid $doh_ack_start" = "$MEDIA_PID $media_start_time" ] || return 1
    case "$doh_ack_hash" in ''|*[!0-9a-f]*) return 1;; esac
    [ "${#doh_ack_hash}" -eq 64 ]
}
media_doh_wait() {
    present "$MEDIA_RUN/doh-hold" || return 0
    owned_file "$MEDIA_RUN/doh-hold" || return 1
    for doh_wait in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16; do
        media_current_pid || return 1
        if media_doh_applied_current; then return 0; fi
        owned_file "$MEDIA_RUN/doh-approved" || return 1
        sleep 1
    done
    return 1
}

media_listener() {
    if media_pid; then
        # An atomically replaced binary leaves a working legacy process.
        # Never stop it merely to take ownership of the new file or filter.
        if media_exact_3931_binary "/proc/$MEDIA_PID/exe"; then
            "$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" >/dev/null 2>&1
        else
            media_health >/dev/null 2>&1
        fi
        return $?
    fi
    [ -x "$BIN" ] || return 1
    [ -n "$MEDIA_SCOPE" ] || [ "$("$BIN" domains)" = "$DOMAINS" ] || return 1
    private_dir "$MEDIA_RUN" || return 1
    MEDIA_OLD_BINARY=0
    if media_exact_3931_binary; then
        MEDIA_OLD_BINARY=1
        # A newer DoH mode must never silently become ordinary on rollback.
        ! present "$MEDIA_RUN/doh-hold" && ! present "$MEDIA_RUN/doh-applied" && media_old_policy_safe || return 1
        MEDIA_FILTER_GENERATION=off
    else
        media_filter_selection || return 1
    fi
    if [ "$MEDIA_FILTER_GENERATION" != off ]; then
        private_dir "$MEDIA_RUN/filter-metrics" || return 1
    fi
    DOH_START_HOLD=0
    if present "$MEDIA_RUN/doh-hold" || present "$MEDIA_RUN/doh-applied"; then
        if present "$MEDIA_RUN/doh-hold"; then owned_file "$MEDIA_RUN/doh-hold" && [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ] || return 1; fi
        DOH_START_HOLD=1
        printf 'hold\n' > "$MEDIA_RUN/doh-hold" || return 1
    fi
    rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved" "$MEDIA_RUN/doh-dns-fallback" "$MEDIA_RUN/doh-applied" "$MEDIA_RUN/doh-capable"
    media_doh_inventory
    (
        trap '' HUP
        set -- serve -tunnel "$DEVICE" -port "$PORT" -address "$PILOT_ADDRESS"
        if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
        if [ "$MEDIA_OLD_BINARY" = 0 ] && [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "$MEDIA_SCOPE" ]; then
            set -- "$@" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" -service-approval-dir "$MEDIA_RUN"
            if [ "$DOH_START_HOLD" = 1 ]; then set -- "$@" -service-hold-until-approval; fi
        fi
        if [ "$MEDIA_FILTER_GENERATION" != off ]; then
            set -- "$@" -filter-store "$FILTER_STORE" -filter-generation "$MEDIA_FILTER_GENERATION" -filter-pilot-consent -filter-stats-dir "$MEDIA_RUN/filter-metrics"
        fi
        exec "$BIN" "$@"
    ) \
        </dev/null >"$MEDIA_RUN/listener.log" 2>&1 &
    MEDIA_PID=$!
    if ! vward_pid_start_var "$MEDIA_PID" ||
       ! printf '%s %s\n' "$MEDIA_PID" "$VA_PS" >"$MEDIA_RUN/pid"; then
        kill -TERM "$MEDIA_PID" 2>/dev/null || :
        return 1
    fi
    for media_wait in 1 2 3; do
        sleep 1
        media_current_pid || return 1
        if [ "$MEDIA_OLD_BINARY" = 1 ]; then
            # This proves the old listener is alive only, not forwarding.
            if "$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" >/dev/null 2>&1; then return 0; fi
            continue
        fi
        if media_health >/dev/null 2>&1; then
            launched_generation=$MEDIA_FILTER_GENERATION
            [ "$MEDIA_OLD_BINARY" = 1 ] || { media_filter_selection && [ "$MEDIA_FILTER_GENERATION" = "$launched_generation" ]; } || return 1
            if [ "$MEDIA_OLD_BINARY" = 0 ] && [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "$MEDIA_SCOPE" ]; then
                printf '%s %s %s\n' "$MEDIA_PID" "$media_start_time" "$DOH_INVENTORY" > "$MEDIA_RUN/doh-capable" || return 1
                if [ "$DOH_START_HOLD" = 1 ]; then media_doh_reconcile; media_doh_wait || return 1; fi
            fi
            return 0
        fi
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
    media_pid && media_interface 2>/dev/null || fail media_interface_unverified
    media_proof_identity="$MEDIA_INTERFACE $MEDIA_PID $media_start_time"
    media_prove_forwarded
    media_pid && media_interface 2>/dev/null &&
        [ "$media_proof_identity" = "$MEDIA_INTERFACE $MEDIA_PID $media_start_time" ] ||
        fail media_interface_unverified
    printf '%s %s %s\n' "$media_proof_identity" "${counts_after##* }" "$DEVICE" >"$MEDIA_RUN/interface" ||
        fail media_interface_unverified
    date +%s >"$MEDIA_RUN/answer-checked" || fail media_answer_time_unverified
    MEDIA_STATUS=preserved
}

media_answer_fresh() {
    [ -r "$MEDIA_RUN/answer-checked" ] && read -r media_checked < "$MEDIA_RUN/answer-checked" || return 1
    case "$media_checked" in ''|*[!0-9]*) return 1 ;; esac
    media_now=$(date +%s) || return 1
    [ "$media_checked" -gt 0 ] && [ "$media_checked" -le "$media_now" ] &&
        [ "$((media_now-media_checked))" -lt 300 ]
}

media_reconcile() {
    if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ]; then rm -f "$MEDIA_RUN/doh-approved"; fi
    [ "$PROFILE_LAN" = "$PILOT_ADDRESS" ] || fail media_lan_changed
    [ "$MEDIA_TUNNEL" = "$TUNNEL" ] || fail media_tunnel_changed
    # A legacy filter assigned since activation may be absent from narrow RCI.
    # Reuse a recent full proof during healthy one-minute checks.
    if ! auto_route_proof_fresh; then
        snapshot "$WORK/current" || { rm -f "$MEDIA_RUN/doh-vpn-approved"; fail media_dns_snapshot_unverified; }
        if ! auto_routes_current; then
            MEDIA_STATUS=dns_auto_route_unverified
            fail dns_auto_route_unverified
        fi
    fi
    if ! media_interface 2>/dev/null; then
        rm -f "$MEDIA_RUN/interface" "$MEDIA_RUN/doh-vpn-approved"
        MEDIA_STATUS=waiting_vpn
        echo "result=media_dns_waiting_vpn"
        return 0
    fi
    # Renew scoped fallback admission even during DoH failure, before
    # a failing upstream probe can exit reconciliation.
    if media_current_pid && present "$MEDIA_RUN/doh-capable"; then media_doh_reconcile; fi
    # A restarted, intentionally suspended DoH listener must regain its
    # already owned path approval before any ordinary upstream probe.
    if media_current_pid && present "$MEDIA_RUN/doh-hold" && ! media_doh_applied_current; then
        media_doh_reconcile
        media_doh_wait || fail media_doh_pending
    fi
    # Reuse proof for the same listener and tunnel until forwarding fails.
    if media_pid && media_counts=$(media_health 2>/dev/null) &&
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
            media_pid || fail media_interface_unverified
            date +%s >"$MEDIA_RUN/answer-checked" || fail media_answer_time_unverified
        fi
        MEDIA_STATUS=preserved
        echo "result=legacy_dns_preserved"
        return 0
    fi
    # Existing matching bindings may need their old listener after reboot.
    # A missing/foreign/duplicate binding is never repaired or recreated.
    snapshot "$WORK/current" && read_live_rules || fail media_dns_snapshot_unverified
    for media_view in current live; do
        compare_rules -23 "$WORK/$media_view" "$WORK/pilot" > "$WORK/diff" &&
            [ ! -s "$WORK/diff" ] || fail legacy_dns_migration_required
    done
    cmp -s "$WORK/current" "$WORK/live" && [ -s "$WORK/current" ] || fail legacy_dns_migration_required
    auto_routes_current || fail dns_auto_route_unverified
    rm -f "$MEDIA_RUN/interface"
    media_listener || fail local_resolver_failed
    # The exact old binary exposes only request counts, not forwarding proof.
    # Preserve it (including after restart) without falsely marking ready.
    if media_exact_3931_binary "$BIN" || { media_pid && media_exact_3931_binary "/proc/$MEDIA_PID/exe"; }; then
        fail legacy_forwarding_unverified
    fi
    # A jointly observed owned subset may still be using this port. Keep its
    # listener usable, but never call the incomplete full scope ready or add
    # the missing rows. There is deliberately no full-forwarding certificate.
    cmp -s "$WORK/current" "$WORK/pilot" || fail legacy_dns_migration_required
    media_probe -port "$PORT" -address "$PILOT_ADDRESS" || fail local_resolver_failed
    snapshot "$WORK/recheck" && cmp -s "$WORK/current" "$WORK/recheck" &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" || fail media_dns_snapshot_changed
    if ! auto_routes_current; then fail dns_auto_route_unverified; fi
    media_ready
    media_doh_reconcile
    echo "result=legacy_dns_preserved"
}

# Reconcile a separate scope. A nested invocation uses the existing
# guarded DNS controller, with its own port, PID and recovery record.
auto_sync() {
    auto_state=$STATE/auto
    if ! present "$auto_state/media-owned" && ! present "$auto_state/media-enabled"; then
        [ "$1" != auto-suspend ] || return 0
        echo "result=legacy_dns_waiting_migration"
        return 0
    fi
    # Old updater expected this operation to detach rules. Never return an
    # attachment-removal ACK while a legacy record still exists.
    [ "$1" != auto-suspend ] || fail legacy_dns_migration_required
    [ -r "$ADMISSION" ] || fail admission_library_missing
    . "$ADMISSION"
    vward_admission_enter dns-auto || exit 1
    auto_lock=$ROOT/tmp/vward-dns-auto-sync.lock
    if ! vward_lock_take "$auto_lock"; then vward_admission_leave; exit 0; fi
    trap 'vward_lock_release "$auto_lock"; vward_admission_leave' EXIT
    trap 'exit 130' HUP INT TERM
    # The immutable legacy journal, not newly discovered targets or toggles,
    # defines the existing listener scope. Neither role can attach rows.
    VWARD_DNS_AUTO_ROLE=1 VWARD_DNS_PILOT_STATE="$auto_state" "$0" media-reconcile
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
    status_owned=$STATE/auto/media-owned
    status_enabled=$STATE/auto/media-enabled
    if ! present "$status_owned" && ! present "$status_enabled"; then
        if present "$MEDIA_OFF" || present "${VWARD_ROUTE_ENGINE_ETC:-$ROOT/opt/etc/vward/route-engine}/dns-auto.off"; then
            echo "state=off"
        else echo "state=migration_required"; fi
        return
    fi
    VWARD_DNS_AUTO_ROLE=1 VWARD_DNS_PILOT_STATE="$STATE/auto" "$0" media-status
}

media_observed_status() {
    if ! present "$MEDIA_OWNED" && ! present "$MEDIA_ENABLED"; then echo "state=off"; return; fi
    if ! owned_file "$MEDIA_OWNED" || ! owned_file "$MEDIA_ENABLED" || ! cmp -s "$MEDIA_OWNED" "$MEDIA_ENABLED"; then
        echo "state=recovery_required"; return
    fi
    media_result=recovering
    [ ! -r "$MEDIA_RUN/status" ] || read -r media_result < "$MEDIA_RUN/status"
    case "$media_result" in
        preserved|ready)
            media_result=recovering
            media_select_binary
            MEDIA_EXE=$(readlink -f "$BIN") || MEDIA_EXE=$BIN
            if [ -r "$ADMISSION" ] && owned_file "$MEDIA_RUN/interface" &&
               read -r status_index status_pid status_start status_failures DEVICE < "$MEDIA_RUN/interface"; then
                case "$DEVICE" in opkgtun[0-9])
                    . "$ADMISSION"
                    if ! media_interface 2>/dev/null; then
                        media_result=waiting_vpn
                    elif [ "$MEDIA_INTERFACE" = "$status_index" ] && media_pid &&
                         [ "$MEDIA_PID $media_start_time" = "$status_pid $status_start" ] && media_answer_fresh; then
                        media_result=preserved
                    fi ;;
                esac
            fi ;;
        waiting_vpn) ;;
        legacy_dns_migration_required) media_result=migration_required ;;
        dns_auto_route_unverified|media_dns_snapshot_unverified) media_result=route_unverified ;;
        dns_auto_snapshot_changed|media_dns_snapshot_changed) media_result=snapshot_changed ;;
        legacy_forwarding_unverified|local_resolver_failed|keenetic_probe_failed|local_health_unverified|local_dns_probe_failed|media_interface_unverified|queries_not_seen_by_vward_dns) media_result=resolver_unavailable ;;
        *) media_result=recovering ;;
    esac
    printf 'state=%s\n' "$media_result"
}

[ "$#" = 1 ] || fail usage
# The owner-managed native profile is observed only. No bindings written here.
if [ "$1" = front-update-check ]; then
    media_select_binary
    [ -x "$BIN" ] || exit 1
    exec "$BIN" front-update-check
fi
if [ "$1" = front-supervise ]; then
    [ "$#" -eq 1 ] || exit 2
    media_select_binary
    [ -x "$BIN" ] && [ -r "$ADMISSION" ] || exit 1
    . "$ADMISSION"
    vward_admission_enter dns-front || exit $?
    trap 'vward_admission_leave' EXIT
    "$BIN" front-supervise
    exit $?
fi
case "$1" in
    auto-sync|auto-suspend) auto_sync "$1"; exit $? ;;
    auto-status) auto_status; exit $? ;;
    media-status) media_observed_status; exit $? ;;
    media-enable|trial) fail legacy_dns_migration_required ;;
    media-reconcile|media-disable) RECOVERY=$MEDIA_OWNED ;;
    serve|probe|plan|restore|faults) ;;
    *) fail usage ;;
esac
case "$1" in media-reconcile|media-disable)
    if ! present "$RECOVERY" && ! present "$MEDIA_ENABLED"; then exit 0; fi
    [ "$1" != media-disable ] || fail legacy_dns_migration_required ;;
esac
case "$1" in media-reconcile|faults) media_select_binary ;; esac
case "$1" in
    media-reconcile|restore) ;;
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
    [ "${VWARD_DNS_AUTO_ROLE:-0}" != 1 ] && owned_file "$STATE/pending" || fail missing_recovery_record
    for existing in "$STATE/media-owned" "$STATE/media-enabled" "$STATE/auto/media-owned" "$STATE/auto/media-enabled"; do
        ! present "$existing" || fail legacy_dns_migration_required
    done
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

# Only an explicitly requested historical restore can change legacy DNS rows.
# Read-only reconciliation can preserve the listener while a routing journal exists.
if [ "$1" = restore ]; then
    [ ! -e "$ROOT/opt/var/lib/vward/routing" ] && [ ! -L "$ROOT/opt/var/lib/vward/routing" ] || fail routing_journal_present
fi
[ -r "$ADMISSION" ] || fail admission_library_missing
. "$ADMISSION"
vward_admission_enter dns-pilot || fail updater_busy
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
    owned_file "$RECOVERY" || fail missing_recovery_record
    : >"$WORK/before" && prepare_recovery &&
        cmp -s "$WORK/recovery" "$RECOVERY" || fail invalid_recovery_record
    # An owner-only record can be an interrupted old enable. If the exact
    # existing bindings are observed, preserve their listener; do not create
    # the missing enabled record or mark the incomplete ownership ready.
    # A user disabling the old feature does not authorize destroying an
    # active DNS path. Preserve the journal and existing working listener.
    media_reconcile
    exit $?
fi

[ "$1" = restore ] || fail usage
if [ "$LEGACY_RECORD" = 1 ]; then
    cp "$STATE/pending" "$WORK/before" && cmp -s "$WORK/before" "$WORK/legacy" || fail invalid_recovery_record
else
    sed '1d' "$STATE/pending" > "$WORK/before" && [ -s "$WORK/before" ] &&
        valid_baseline "$WORK/before" || fail legacy_dns_migration_required
fi
prepare_recovery || fail cannot_prepare_restore
RESTORE_ALLOWED=1
restore || fail dns_restore_unverified
RESTORE_ALLOWED=0
echo "result=original_dns_configuration_restored"
exit 0
