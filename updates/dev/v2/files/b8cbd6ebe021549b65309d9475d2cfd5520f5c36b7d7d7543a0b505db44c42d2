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
    # Cancel by a private completion receipt, not only a TERM signal. A fast
    # ndmc may finish before the watchdog starts or arms its TERM trap.
    nd_watch=$(mktemp -d "$WORK/.nd-watch.XXXXXX") || return 1
    "$NDMC" -c "$1" & nd_pid=$!
    (
        [ ! -d "$nd_watch/decided" ] || exit 0
        sleep "${2:-8}" & pause_pid=$!
        trap 'kill "$pause_pid" 2>/dev/null; wait "$pause_pid" 2>/dev/null; exit 0' TERM
        # The parent must not signal before this receipt: otherwise a signal
        # can either be lost or kill an unarmed watcher and orphan its sleep.
        if ! mkdir "$nd_watch/armed" 2>/dev/null; then
            kill "$pause_pid" 2>/dev/null || :
            wait "$pause_pid" 2>/dev/null || :
            exit 125
        fi
        if [ -d "$nd_watch/decided" ]; then
            kill "$pause_pid" 2>/dev/null || :
            wait "$pause_pid" 2>/dev/null || :
            exit 0
        fi
        if wait "$pause_pid"; then
            # The winner of this private decision gate owns completion or
            # expiration. Once armed for expiration, cancellation cannot hide
            # actual TERM delivery, even if ndmc then exits zero.
            trap '' TERM
            if ! mkdir "$nd_watch/decided" 2>/dev/null; then
                [ -d "$nd_watch/decided" ] && exit 0
                exit 125
            fi
            kill "$nd_pid" 2>/dev/null || exit 0
            exit 124
        fi
    ) </dev/null >/dev/null 2>&1 & nd_timer=$!
    wait "$nd_pid"; nd_rc=$?
    nd_pid=
    nd_decided=0
    if mkdir "$nd_watch/decided" 2>/dev/null || [ -d "$nd_watch/decided" ]; then
        nd_decided=1
    fi
    [ ! -d "$nd_watch/armed" ] || kill "$nd_timer" 2>/dev/null || :
    nd_timeout_rc=0
    wait "$nd_timer" 2>/dev/null || nd_timeout_rc=$?
    nd_timer=
    rmdir "$nd_watch/decided" "$nd_watch/armed" "$nd_watch" 2>/dev/null || :
    [ "$nd_decided" = 1 ] || return 1
    case "$nd_timeout_rc" in 124|125) return "$nd_timeout_rc" ;; esac
    return "$nd_rc"
}

# Includes both suffix directions to catch overlapping user bindings, as well
# as domain-specific encrypted upstreams. The global chain is outside the scope.
snapshot() {
    config_kind=${2:-running}
    case "$config_kind" in
        running)
            # Live migration needs the complete native image, not the cached
            # RCI fragments (which cannot prove all filter/IPv6 rules). A Viva
            # measured 12.7s for this read, so 8s can reject a valid response.
            # Only read-only media recovery gets the bounded 20s budget;
            # historical restore startup and mutation commands retain 8s.
            if [ "$RECOVERY" = "$MEDIA_OWNED" ]; then
                ndmc_timed 'show running-config' 20 > "$WORK/config" 2>"$WORK/config.err" &&
                    [ ! -s "$WORK/config.err" ]
            else
                ndmc_timed 'show running-config' > "$WORK/config" 2>/dev/null
            fi ;;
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
        /^([[:alnum:]_]+::)+[[:alnum:]_]+[[:space:]]+error([^[:alnum:]_]|$)/ {bad=1}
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
    if [ -n "${nd_timer:-}" ]; then
        [ -z "${nd_watch:-}" ] || mkdir "$nd_watch/decided" 2>/dev/null || :
        if [ -z "${nd_watch:-}" ] || [ -d "$nd_watch/armed" ]; then
            kill "$nd_timer" 2>/dev/null || :
        fi
        wait "$nd_timer" 2>/dev/null || :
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
        "$STATE/handover-legacy")
            owned_file "$STATE/handover" && owned_file "$STATE/handover-legacy" &&
                [ "/proc/$MEDIA_PID/exe" -ef "$STATE/handover-legacy" ] &&
                media_handover_reserve_binary "/proc/$MEDIA_PID/exe" || return 1 ;;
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
media_digest_3931() {
    case "$1" in
        eba9339a829785bba1915a6841c510b61bf63d2d2ec37e11085808783e5ff63f|41fe202efd31508677bdb41e6072c5bc01255e54f177925e695624305b42705e|b6b20717909952a6de63d395f687f3be5b9e8f970971b04bdafd14832c51c93f|d969faa89062bb00048b77b512e4355fb2a5dbef6c1f7547fe20ae83a367666b) return 0 ;;
        *) return 1 ;;
    esac
}
media_exact_3931_binary() {
    media_old_digest=$(media_sha "${1:-$BIN}") || return 1
    media_digest_3931 "$media_old_digest"
}

# Exact DNS binaries from the signed fix.40.1 v2 manifest. They support
# forwarding health and policy flags, unlike 39.31; active selected policy
# requires independent current old-generation receipts before takeover.
media_digest_401() {
    case "$1" in
        ae58392626eeed757ce751270a112858ab669b84fcae3f8d3926467afad35bd3|af895818520a9d272ecad21e042fe0d74becb11d4678dedae42db5c78877d3c9|c67ef4299bdb612050c55e3fed4830b3992fb585ac717f57dc80aa898af94b4c|261ebfb8ae75efe4ce32fd19e76a41f77c308f42f75a06c8480668a5df76ef30) return 0 ;;
        *) return 1 ;;
    esac
}
media_exact_401_binary() {
    media_old_digest=$(media_sha "${1:-$BIN}") || return 1
    media_digest_401 "$media_old_digest"
}
media_handover_reserve_binary() {
    media_old_digest=$(media_sha "${1:-$BIN}") || return 1
    media_digest_3931 "$media_old_digest" || media_digest_401 "$media_old_digest"
}

# A rollback must not downgrade a previously selected persisted policy when
# volatile /tmp admission markers disappear on reboot. The legacy binary has
# no parser for these features; only explicit empty/off records are safe.
media_old_policy_safe() {
    media_doh_empty_intent || return 1
    if [ -n "${FILTER_STORE:-}" ] && present "$FILTER_STORE/SCOPED-INTENT"; then
        owned_file "$FILTER_STORE/SCOPED-INTENT" || return 1
        [ "$(wc -c < "$FILTER_STORE/SCOPED-INTENT")" -le 100 ] && [ "$(tail -c 1 "$FILTER_STORE/SCOPED-INTENT" | wc -l)" = 1 ] || return 1
        awk 'NR!=1 || NF!=4 || $1!="VWFI1" || length($2)!=64 || $2~/[^0-9a-f]/ || $3!="off" || $4!="none" || $0!=$1 " " $2 " " $3 " " $4 {bad=1} END{exit bad||NR!=1}' "$FILTER_STORE/SCOPED-INTENT" || return 1
    fi
}

media_doh_empty_intent() {
    if ! present "$DOH_INTENTS"; then return 0; fi
    owned_file "$DOH_INTENTS" || return 1
    [ "$(wc -c < "$DOH_INTENTS")" -le 40 ] && [ "$(tail -c 1 "$DOH_INTENTS" | wc -l)" = 1 ] || return 1
    awk -F '\t' 'NR!=1 || NF!=2 || $1!="VWARD_DOH_INTENT_V1" || $2!~/^[1-9][0-9]*$/ || length($2)>8 {bad=1} END{exit bad||NR!=1}' "$DOH_INTENTS"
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
    if media_tx_exact_ack "$MEDIA_RUN/doh-applied" "$MEDIA_PID" "$media_start_time" "$doh_selected" &&
       owned_file "$MEDIA_RUN/doh-hold" && [ "$(wc -c < "$MEDIA_RUN/doh-hold")" = 5 ] &&
       [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ]; then doh_same=1; fi
    # Renew the DNS-only VPN fallback lease while the already owned path and
    # live scope are still current. DoH endpoint failure is not a native route
    # failure. Re-read the full config only for new selection or expired
    # existing route proof (the normal five-minute proof budget).
    if { [ "$doh_same" != 1 ] || ! auto_route_proof_fresh; } &&
       ! { [ "$doh_selected" = "${MEDIA_DOH_SCOPE_PROOF:-}" ] && auto_route_proof_fresh; }; then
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
    [ "${#doh_ack_hash}" -eq 64 ] &&
        media_tx_exact_ack "$MEDIA_RUN/doh-applied" "$MEDIA_PID" "$media_start_time" "$doh_ack_hash" &&
        owned_file "$MEDIA_RUN/doh-hold" && [ "$(wc -c < "$MEDIA_RUN/doh-hold")" = 5 ] &&
        [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ]
}
media_doh_wait() {
    present "$MEDIA_RUN/doh-hold" || return 0
    owned_file "$MEDIA_RUN/doh-hold" || return 1
    for doh_wait in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16; do
        media_current_pid || return 1
        # A re-selection can leave a valid PID-bound receipt for the old
        # active digest while the verified replacement is starting. A caller
        # with a pinned transaction must wait for that exact new digest.
        if media_doh_applied_current && { [ "$#" -eq 0 ] || [ "$doh_ack_hash" = "$1" ]; }; then return 0; fi
        owned_file "$MEDIA_RUN/doh-approved" || return 1
        sleep 1
    done
    return 1
}

# Authenticated local receipt distinguishes intentional filter refusal or
# suspended selected DoH from an unverified upstream. None is a forwarding
# certificate. scope-health deliberately exits nonzero without fresh answer.
media_scope_health() {
    "$BIN" scope-health -stats-dir "$1" -slot 0 > "$WORK/scope-observation" 2>/dev/null || :
    [ -s "$WORK/scope-observation" ] && [ "$(wc -c < "$WORK/scope-observation")" -le 512 ] || return 1
    scope_observation=$(jq -er '
        select(.firmware_path_verified==false and .write_authorized==false
            and (.fresh_upstream_response|type)=="boolean")
        | .observation' "$WORK/scope-observation" 2>/dev/null) || return 1
    case "$scope_observation" in
        allowed|policy_blocked_cname|policy_blocked_qname|policy_wait) return 0 ;;
        *) return 1 ;;
    esac
}

media_doh_wait_only() {
    owned_file "$DOH_INTENTS" && [ "$(wc -c < "$DOH_INTENTS")" -le 49152 ] &&
        [ "$(tail -c 1 "$DOH_INTENTS" | wc -l)" = 1 ] &&
        awk -F '\t' 'NR==1 {if(NF!=2||$1!="VWARD_DOH_INTENT_V1")bad=1; next}
            NF!=3||$3!="wait" {bad=1}
            END{exit bad||NR<2||NR>65}' "$DOH_INTENTS"
}

media_doh_waiting_policy() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "$MEDIA_SCOPE" ] &&
        media_doh_wait_only && media_current_pid &&
        owned_file "$MEDIA_RUN/doh-hold" && [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ] &&
        ! media_doh_applied_current &&
        owned_file "$MEDIA_RUN/doh-capable" &&
        read -r wait_pid wait_start wait_inventory < "$MEDIA_RUN/doh-capable" &&
        [ "$wait_pid $wait_start" = "$MEDIA_PID $media_start_time" ] || return 1
    media_doh_inventory
    [ "$wait_inventory" = "$DOH_INVENTORY" ] || return 1
    wait_selection=$("$BIN" doh-pilot-selection -scope "$MEDIA_SCOPE" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" 2>/dev/null) || return 1
    case "$wait_selection" in ''|*[!0-9a-f]*) return 1 ;; esac
    [ "${#wait_selection}" = 64 ] &&
        media_scope_health "$MEDIA_RUN/filter-metrics" &&
        [ "$scope_observation" = policy_wait ] &&
        media_current_pid && [ "$wait_pid $wait_start" = "$MEDIA_PID $media_start_time" ] &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" || return 1
    rm -f "$MEDIA_RUN/interface" "$MEDIA_RUN/answer-checked"
    if auto_route_proof_fresh && auto_snapshot_current &&
       media_interface 2>/dev/null && owned_file "$MEDIA_RUN/route-checked" &&
       read -r wait_checked < "$MEDIA_RUN/route-checked"; then
        wait_file=$(mktemp "$MEDIA_RUN/.doh-wait.XXXXXX")
        if [ -n "$wait_file" ]; then
            printf '%s %s %s %s %s %s\n' "$MEDIA_PID" "$media_start_time" "$MEDIA_INTERFACE" "$wait_checked" "$MEDIA_SCOPE_SHA" "$wait_selection" > "$wait_file" &&
                mv -f "$wait_file" "$MEDIA_RUN/doh-wait-proof" || rm -f "$wait_file"
        fi
    fi
    MEDIA_STATUS=waiting_doh
    return 0
}


# The child cannot bind before its kernel start time is durably observable in
# the private runtime PID file. SIGKILL before the gate opens leaves no listener.
media_record_live() {
    [ -f "$1" ] && [ ! -L "$1" ] && [ -O "$1" ] &&
        read -r record_pid record_start record_extra < "$1" || return 1
    case "$record_pid:$record_start" in :*|*:|*[!0-9:]*) return 1 ;; esac
    [ "$record_pid" -gt 1 ] && [ -z "$record_extra" ] &&
        vward_pid_start_var "$record_pid" && [ "$VA_PS" = "$record_start" ] || return 1
    case "$va_rest" in Z\ *|X\ *|x\ *) return 1 ;; esac
}
media_spawn() {
    spawn_pidfile=$1; spawn_log=$2; shift 2
    spawn_gate=$(mktemp "$MEDIA_RUN/.launch.XXXXXX") || return 1
    spawn_record=$(mktemp "$MEDIA_RUN/.pid.XXXXXX") || { rm -f "$spawn_gate"; return 1; }
    (
        trap '' HUP
        for spawn_try in 1 2 3 4 5; do
            if [ -s "$spawn_gate" ]; then
                rm -f "$spawn_gate"
                exec "$@"
            fi
            sleep 1
        done
        rm -f "$spawn_gate"
        exit 1
    ) </dev/null > "$spawn_log" 2>&1 &
    MEDIA_PID=$!
    if ! vward_pid_start_var "$MEDIA_PID" ||
       ! printf '%s %s\n' "$MEDIA_PID" "$VA_PS" > "$spawn_record" ||
       ! mv -f "$spawn_record" "$spawn_pidfile" ||
       ! printf 'go\n' > "$spawn_gate"; then
        rm -f "$spawn_gate" "$spawn_record"
        return 1
    fi
    # A parent killed immediately after publishing the gate can leave an
    # exec pending, but never a second untracked listener.
    for spawn_ack in 1 2 3 4 5; do
        [ -e "$spawn_gate" ] || return 0
        sleep 1
    done
    rm -f "$spawn_gate"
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
    ! media_record_live "$MEDIA_RUN/pid" || return 1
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
    if [ "${MEDIA_FORCE_DOH_HOLD:-0}" = 1 ] || present "$MEDIA_RUN/doh-hold" || present "$MEDIA_RUN/doh-applied" ||
       { [ "$MEDIA_OLD_BINARY" = 0 ] && [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] &&
         [ -n "$MEDIA_SCOPE" ] && ! media_doh_empty_intent; }; then
        if present "$MEDIA_RUN/doh-hold"; then owned_file "$MEDIA_RUN/doh-hold" && [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ] || return 1; fi
        DOH_START_HOLD=1
        printf 'hold\n' > "$MEDIA_RUN/doh-hold" || return 1
        private_dir "$MEDIA_RUN/filter-metrics" || return 1
    fi
    rm -f "$MEDIA_RUN/doh-approved" "$MEDIA_RUN/doh-vpn-approved" "$MEDIA_RUN/doh-dns-fallback" "$MEDIA_RUN/doh-applied" "$MEDIA_RUN/doh-capable"
    media_doh_inventory
    set -- "$BIN" serve -tunnel "$DEVICE" -port "$PORT" -address "$PILOT_ADDRESS"
    if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
    if [ "$MEDIA_OLD_BINARY" = 0 ] && [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "$MEDIA_SCOPE" ]; then
        set -- "$@" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" -service-approval-dir "$MEDIA_RUN"
        if [ "$DOH_START_HOLD" = 1 ]; then set -- "$@" -service-hold-until-approval; fi
    fi
    if [ "$MEDIA_FILTER_GENERATION" != off ]; then
        set -- "$@" -filter-store "$FILTER_STORE" -filter-generation "$MEDIA_FILTER_GENERATION" -filter-pilot-consent -filter-stats-dir "$MEDIA_RUN/filter-metrics"
    elif [ "$DOH_START_HOLD" = 1 ]; then
        set -- "$@" -filter-stats-dir "$MEDIA_RUN/filter-metrics"
    fi
    media_spawn "$MEDIA_RUN/pid" "$MEDIA_RUN/listener.log" "$@" || return 1
    for media_wait in 1 2 3; do
        sleep 1
        media_current_pid || continue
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
                if [ "$DOH_START_HOLD" = 1 ]; then
                    media_doh_reconcile
                    media_doh_wait || { media_doh_waiting_policy || return 1; }
                fi
            fi
            return 0
        fi
    done
    return 1
}

media_prove_forwarded() {
    counts=$(media_health) || { MEDIA_REASON=local_health_unverified; return 1; }
    media_probe -port 53 || { MEDIA_REASON=keenetic_probe_failed; return 1; }
    counts_after=$(media_health) || { MEDIA_REASON=local_health_unverified; return 1; }
    printf '%s\n%s\n' "$counts" "$counts_after" |
        awk -v scope="$MEDIA_SCOPE" '
            NR == 1 {a=$1; b=$2}
            NR == 2 {ok=($1+0>a+0 && (scope != "" || $2+0>b+0))}
            END {exit !ok}' ||
        { MEDIA_REASON=queries_not_seen_by_vward_dns; return 1; }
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

media_ready_try() {
    media_pid && media_interface 2>/dev/null || { MEDIA_REASON=media_interface_unverified; return 1; }
    media_proof_identity="$MEDIA_INTERFACE $MEDIA_PID $media_start_time"
    media_prove_forwarded || return 1
    media_pid && media_interface 2>/dev/null &&
        [ "$media_proof_identity" = "$MEDIA_INTERFACE $MEDIA_PID $media_start_time" ] ||
        { MEDIA_REASON=media_interface_unverified; return 1; }
    printf '%s %s %s\n' "$media_proof_identity" "${counts_after##* }" "$DEVICE" >"$MEDIA_RUN/interface" ||
        { MEDIA_REASON=media_interface_unverified; return 1; }
    date +%s >"$MEDIA_RUN/answer-checked" || { MEDIA_REASON=media_answer_time_unverified; return 1; }
    MEDIA_STATUS=preserved
}
media_ready() { media_ready_try || fail "$MEDIA_REASON"; }

media_answer_fresh() {
    [ -r "$MEDIA_RUN/answer-checked" ] && read -r media_checked < "$MEDIA_RUN/answer-checked" || return 1
    case "$media_checked" in ''|*[!0-9]*) return 1 ;; esac
    media_now=$(date +%s) || return 1
    [ "$media_checked" -gt 0 ] && [ "$media_checked" -le "$media_now" ] &&
        [ "$((media_now-media_checked))" -lt 300 ]
}

# A one-time listener replacement is intentionally separate from updating files.
# Every health sample must belong to this exact private listener, not a second
# SO_REUSEPORT socket or an unrelated process using the same port.
media_port_sockets() {
    socket_hex=$(printf '%04X' "$1") || return 1
    set -- /proc/net/tcp /proc/net/udp
    if [ -r /proc/net/tcp6 ] && [ -r /proc/net/udp6 ]; then
        set -- "$@" /proc/net/tcp6 /proc/net/udp6
    elif present /proc/net/tcp6 || present /proc/net/udp6 || present /proc/net/if_inet6; then
        return 1
    fi
    awk -v p="$socket_hex" '
        FNR==1 {if ($1!="sl" || $2!="local_address") bad=1; next}
        NF<10 {bad=1; next}
        {split($2,a,":"); if (toupper(a[2])!=p) next}
        FILENAME~/tcp6?$/ && $4!="0A" {next}
        {
            if ($10!~/^[1-9][0-9]*$/) {bad=1; next}
            print (FILENAME~/tcp6?$/?"tcp":"udp"), $10
        }
        END {if(bad) exit 1}' "$@" > "$WORK/handover-sockets"
}

media_port_owned() {
    media_port_sockets "$1" || return 1
    if [ "$#" = 1 ]; then [ ! -s "$WORK/handover-sockets" ]; return $?; fi
    ls -l "/proc/$2/fd" > "$WORK/handover-fds" 2>/dev/null || return 1
    awk '
        FILENAME==ARGV[1] {
            if ($NF~/^socket:\[[1-9][0-9]*\]$/) {
                i=$NF; sub(/^socket:\[/,"",i); sub(/\]$/,"",i); own[i]=1
            }
            next
        }
        NF!=2 || !own[$2] {bad=1}
        $1=="tcp" {tcp++}
        $1=="udp" {udp++}
        END {exit bad||!tcp||!udp}' "$WORK/handover-fds" "$WORK/handover-sockets"
}

media_sha() {
    sha256sum "$1" 2>/dev/null | awk 'NF>=2 && length($1)==64 && $1!~/[^0-9a-f]/ {print $1; seen++} END{if(seen!=1)exit 1}'
}

# Stop only an exclusively owned, still-current executable/PID. A stale PID
# or missing executable is *not* permission to signal. Never escalate TERM.
media_tx_identity() {
    owned_file "$1" && read -r tx_pid tx_start tx_extra < "$1" || return 1
    case "$tx_pid:$tx_start" in :*|*:|*[!0-9:]*) return 1 ;; esac
    [ "$tx_pid" -gt 1 ] && [ -z "$tx_extra" ] &&
        vward_pid_start_var "$tx_pid" && [ "$VA_PS" = "$tx_start" ] || return 1
    case "$(readlink "/proc/$tx_pid/exe" 2>/dev/null)" in
        "$2"|"$2 (deleted)") ;;
        *) return 1 ;;
    esac
    [ "$(media_sha "/proc/$tx_pid/exe")" = "$3" ]
}

media_tx_stop() {
    media_tx_identity "$1" "$2" "$3" || return 1
    stop_pid=$tx_pid; stop_start=$tx_start
    # Revalidate start time immediately before signalling, even after hashing.
    vward_pid_start_var "$stop_pid" && [ "$VA_PS" = "$stop_start" ] || return 1
    kill -TERM "$stop_pid" 2>/dev/null || :
    for stop_wait in 1 2 3 4 5; do
        if ! vward_pid_start_var "$stop_pid" || [ "$VA_PS" != "$stop_start" ]; then return 0; fi
        case "$va_rest" in Z\ *|X\ *|x\ *) return 0 ;; esac
        sleep 1
    done
    return 1
}


# Pin candidate policy for the whole transaction. Invalid/unknown policy may
# neither retire the old server nor authorize a rollback to ordinary DNS.
media_tx_policy() {
    media_filter_selection || return 1
    tx_doh=off
    media_doh_inventory
    if [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] && [ -n "$MEDIA_SCOPE" ] && ! media_doh_empty_intent; then
        tx_doh=$("$BIN" doh-pilot-selection -scope "$MEDIA_SCOPE" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" 2>/dev/null) || return 1
        case "$tx_doh" in ''|*[!0-9a-f]*) return 1 ;; esac
        [ "${#tx_doh}" = 64 ] || return 1
    fi
    tx_policy="$MEDIA_FILTER_GENERATION $tx_doh"
}

media_tx_scope() {
    owned_file "$RECOVERY" && owned_file "$MEDIA_ENABLED" &&
        cmp -s "$RECOVERY" "$WORK/recovery" && cmp -s "$MEDIA_ENABLED" "$WORK/recovery" &&
        snapshot "$WORK/handover-current" && cmp -s "$WORK/handover-current" "$WORK/pilot" &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" && auto_routes_current &&
        media_interface 2>/dev/null && [ "$MEDIA_INTERFACE" = "$tx_interface" ] || return 1
    if [ "$tx_doh" != off ]; then auto_snapshot_current || return 1; fi
}

media_tx_journal() {
    tx_journal=$STATE/handover
    tx_reserve=$STATE/handover-legacy
    tx_pre_pid=$MEDIA_RUN/preflight.pid
    tx_pre_port=65157
    [ "${VWARD_DNS_AUTO_ROLE:-0}" != 1 ] || tx_pre_port=65158
}

# A reconciler killed just after recording a launch PID may leave an exec
# pending. Wait a bounded interval for that private gate to settle; do not
# signal an unrelated process or take over a foreign port.
media_tx_clear_preflight() {
    clear_digest=$1
    clear_candidate=${2:-}
    if present "$tx_pre_pid"; then
        for clear_try in 1 2 3 4 5 6; do
            clear_match=
            if media_tx_identity "$tx_pre_pid" "$MEDIA_EXE" "$clear_digest"; then
                clear_match=$clear_digest
            elif [ -n "$clear_candidate" ] &&
                 media_tx_identity "$tx_pre_pid" "$MEDIA_EXE" "$clear_candidate"; then
                # A recorded exec pending across an atomic replacement may
                # already have opened the new candidate path.
                clear_match=$clear_candidate
            fi
            if [ -n "$clear_match" ]; then
                if media_port_owned "$tx_pre_port" "$tx_pid" || media_port_owned "$tx_pre_port"; then
                    media_tx_stop "$tx_pre_pid" "$MEDIA_EXE" "$clear_match" || return 1
                    break
                fi
            fi
            ! media_record_live "$tx_pre_pid" || { sleep 1; continue; }
            break
        done
        ! media_record_live "$tx_pre_pid" && media_port_owned "$tx_pre_port" || return 1
        rm -f "$tx_pre_pid" || return 1
    fi
    media_port_owned "$tx_pre_port"
}

# Test candidate bind + actual query with the exact selected generation, and
# no native exposure: the spare listener binds loopback and never receives
# a native binding. The persisted plan is tested without writing approval.
media_tx_preflight_attempt() {
    pre_mode=$1
    # A free socket may still be a foreign configured DNS destination.
    # Inspect the complete already-read native images, not merely this scope.
    [ -r "$WORK/config" ] && [ -n "${live_file:-}" ] && [ -r "$live_file" ] || return 1
    grep -Eq "[:#]$tx_pre_port([^0-9]|$)" "$WORK/config" "$live_file"
    # No match is 1; a read error is not proof of no configured destination.
    [ "$?" = 1 ] || return 1
    media_tx_clear_preflight "$tx_candidate" || return 1
    set -- "$BIN" serve -tunnel "$DEVICE" -port "$tx_pre_port" -address 127.0.0.1
    if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
    if [ "$tx_doh" != off ]; then
        set -- "$@" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY"
        if [ "$pre_mode" = selected ]; then
            private_dir "$MEDIA_RUN/preflight-approval" || return 1
            rm -f "$MEDIA_RUN/preflight-approval/doh-approved" "$MEDIA_RUN/preflight-approval/doh-applied" "$MEDIA_RUN/preflight-approval/doh-hold" "$MEDIA_RUN/preflight-approval/doh-vpn-approved" "$MEDIA_RUN/preflight-approval/doh-dns-fallback" || return 1
            set -- "$@" -service-approval-dir "$MEDIA_RUN/preflight-approval" -service-hold-until-approval
        elif [ "$pre_mode" = wait ]; then
            private_dir "$MEDIA_RUN/preflight-approval" &&
                ! present "$MEDIA_RUN/preflight-approval/doh-approved" &&
                ! present "$MEDIA_RUN/preflight-approval/doh-applied" || return 1
            set -- "$@" -service-approval-dir "$MEDIA_RUN/preflight-approval" -service-hold-until-approval
        fi
    fi
    if [ "$MEDIA_FILTER_GENERATION" != off ]; then
        set -- "$@" -filter-store "$FILTER_STORE" -filter-generation "$MEDIA_FILTER_GENERATION" -filter-pilot-consent
    fi
    if [ "$MEDIA_FILTER_GENERATION" != off ] || [ "$pre_mode" = wait ] || [ "$pre_mode" = selected ]; then
        private_dir "$MEDIA_RUN/preflight-metrics" || return 1
        set -- "$@" -filter-stats-dir "$MEDIA_RUN/preflight-metrics"
    fi
    media_spawn "$tx_pre_pid" "$MEDIA_RUN/preflight.log" "$@" || return 1
    tx_good=0
    for pre_wait in 1 2 3 4 5 6 7 8; do
        sleep 1
        media_record_live "$tx_pre_pid" || break
        if media_tx_identity "$tx_pre_pid" "$MEDIA_EXE" "$tx_candidate" &&
           media_port_owned "$tx_pre_port" "$tx_pid" &&
           "$BIN" health -port "$tx_pre_port" -address 127.0.0.1 -forwarding >/dev/null 2>&1; then
            if [ "$pre_mode" = selected ]; then
                pre_pid=$tx_pid; pre_start=$tx_start
                pre_approval="$MEDIA_RUN/preflight-approval"
                pre_stamp=$(date +%s) || break
                pre_file=$(mktemp "$pre_approval/.approve.XXXXXX") || break
                printf '%s %s %s %s\n' "$pre_pid" "$pre_start" "$pre_stamp" "$tx_doh" > "$pre_file" &&
                    mv -f "$pre_file" "$pre_approval/doh-approved" || { rm -f "$pre_file"; break; }
                # The product writes applied only after the exact dynamic plan
                # verifies every selected endpoint. No VPN fallback lease here.
                for pre_ack_wait in 1 2 3 4 5 6 7 8 9 10 11 12 13 14 15 16; do
                    media_tx_identity "$tx_pre_pid" "$MEDIA_EXE" "$tx_candidate" &&
                        media_port_owned "$tx_pre_port" "$tx_pid" || break
                    if media_tx_exact_ack "$pre_approval/doh-applied" "$pre_pid" "$pre_start" "$tx_doh"; then
                        if media_probe -port "$tx_pre_port" -address 127.0.0.1; then tx_good=1; fi
                        break
                    fi
                    sleep 1
                done
                rm -f "$pre_approval/doh-approved"
            elif [ "$pre_mode" = wait ]; then
                if media_scope_health "$MEDIA_RUN/preflight-metrics" &&
                   [ "$scope_observation" = policy_wait ]; then tx_good=1; fi
            elif media_probe -port "$tx_pre_port" -address 127.0.0.1; then
                tx_good=1
            elif [ "$MEDIA_FILTER_GENERATION" != off ] &&
                 media_scope_health "$MEDIA_RUN/preflight-metrics"; then
                case "$scope_observation" in policy_blocked_qname|policy_blocked_cname) tx_good=1 ;; esac
            fi
            if [ "$tx_good" = 1 ] && [ "$MEDIA_FILTER_GENERATION" != off ]; then
                media_tx_identity "$tx_pre_pid" "$MEDIA_EXE" "$tx_candidate" &&
                    media_port_owned "$tx_pre_port" "$tx_pid" &&
                    media_tx_filter_receipt "$BIN" "$tx_pid" "$tx_start" "127.0.0.1:$tx_pre_port" "$MEDIA_RUN/preflight-metrics" || tx_good=0
            fi
            break
        fi
    done
    if media_tx_identity "$tx_pre_pid" "$MEDIA_EXE" "$tx_candidate"; then
        media_tx_stop "$tx_pre_pid" "$MEDIA_EXE" "$tx_candidate" || return 1
    fi
    ! media_record_live "$tx_pre_pid" || return 1
    media_port_owned "$tx_pre_port" || return 1
    rm -f "$tx_pre_pid"
    if [ "$pre_mode" = selected ]; then
        rm -f "$MEDIA_RUN/preflight-approval/doh-approved" "$MEDIA_RUN/preflight-approval/doh-applied" "$MEDIA_RUN/preflight-approval/doh-hold" || return 1
    fi
    [ "$tx_good" = 1 ]
}
media_tx_preflight() {
    # Never retire an active selected prior generation on WAIT-only proof.
    if media_digest_401 "$tx_old" && [ "$tx_doh" != off ]; then
        media_tx_preflight_attempt selected
        return $?
    fi
    media_tx_preflight_attempt normal && return 0
    [ "$tx_doh" != off ] && media_doh_wait_only || return 1
    # Deliberately unavailable selected WAIT is valid configuration. Test the
    # exact binary's authenticated suspended behavior; never approve the
    # isolated preflight. The final candidate will wait for real admission.
    media_tx_preflight_attempt wait
}

# Record only nonsecret policy digests. The reserve is an exact published old
# executable, never an arbitrary proc image, and never written over the signed
# new component. It cannot authorize reverting a selected DoH/filter policy.
media_tx_prepare() {
    media_pid && media_handover_reserve_binary "/proc/$MEDIA_PID/exe" || return 1
    tx_old=$(media_sha "/proc/$MEDIA_PID/exe") || return 1
    if media_digest_401 "$tx_old"; then media_tx_modern_policy || return 1; fi
    tx_old_pid="$MEDIA_PID $media_start_time"
    if present "$tx_reserve"; then
        owned_file "$tx_reserve" && media_handover_reserve_binary "$tx_reserve" &&
            [ "$(media_sha "$tx_reserve")" = "$tx_old" ] || return 1
    else
        old_copy=$(mktemp "$STATE/.legacy.XXXXXX") || return 1
        if ! cp "/proc/$MEDIA_PID/exe" "$old_copy" || ! chmod 700 "$old_copy" ||
           [ "$(media_sha "$old_copy")" != "$tx_old" ] ||
           ! media_pid || [ "$MEDIA_PID $media_start_time" != "$tx_old_pid" ] ||
           ! mv -f "$old_copy" "$tx_reserve"; then
            rm -f "$old_copy"
            return 1
        fi
    fi
    media_tx_write
}

media_tx_write() {
    tx_tmp=$(mktemp "$STATE/.handover.XXXXXX") || return 1
    if ! printf 'VWARD_DNS_HANDOVER_V1\n%s\n%s\n%s\n%s\n' "$MEDIA_SCOPE_SHA" "$tx_candidate" "$tx_old" "$tx_policy" > "$tx_tmp" ||
       ! mv -f "$tx_tmp" "$tx_journal"; then
        rm -f "$tx_tmp"; return 1
    fi
    media_tx_sync
}

media_tx_sync() {
    # Ensure restart evidence reaches storage before retiring the old process.
    sync "$tx_reserve" "$tx_journal" "$STATE" </dev/null >/dev/null 2>&1 & sync_pid=$!
    (
        sleep 8 & sync_pause=$!
        trap 'kill "$sync_pause" 2>/dev/null; exit 0' TERM
        wait "$sync_pause" && kill -TERM "$sync_pid" 2>/dev/null
    ) </dev/null >/dev/null 2>&1 & sync_timer=$!
    wait "$sync_pid"; sync_rc=$?
    kill "$sync_timer" 2>/dev/null || :
    wait "$sync_timer" 2>/dev/null || :
    [ "$sync_rc" = 0 ]
}

# Validate the immutable journal frame independently of the installed
# candidate: a later signed update may atomically replace that candidate.
media_tx_read_record() {
    owned_file "$tx_journal" && owned_file "$tx_reserve" &&
        [ "$(wc -c < "$tx_journal")" -le 400 ] &&
        [ "$(tail -c 1 "$tx_journal" | wc -l)" = 1 ] &&
        media_handover_reserve_binary "$tx_reserve" || return 1
    tx_old=$(media_sha "$tx_reserve") || return 1
    awk 'function hex(s){return length(s)==64 && s!~/[^0-9a-f]/}
        function digest(s){return s=="off" || hex(s)}
        NR>=2 && NR<=4 && !hex($0){bad=1}
        NR==5 && (NF!=2 || !digest($1)||!digest($2)||$0!=$1 " " $2){bad=1}
        END{exit bad||NR!=5}' "$tx_journal" || return 1
    [ "$(sed -n '1,2p' "$tx_journal")" = "$(printf 'VWARD_DNS_HANDOVER_V1\n%s' "$MEDIA_SCOPE_SHA")" ] &&
        [ "$(sed -n '4p' "$tx_journal")" = "$tx_old" ] || return 1
    tx_previous_candidate=$(sed -n '3p' "$tx_journal")
}
media_tx_read_base() {
    media_tx_read_record && [ "$tx_previous_candidate" = "$tx_candidate" ]
}

# A new signed installation may supersede an incomplete same-policy
# handover only while the exact old resolver still owns its socket.
# Do not retire anything here. Keep the reserve, scope and backoff intact;
# the new candidate must still pass the normal spare and native path proofs.
media_tx_repin() {
    media_tx_read_record && [ "$tx_previous_candidate" != "$tx_candidate" ] &&
        [ "$(sed -n '5p' "$tx_journal")" = "$tx_policy" ] &&
        media_pid && ! media_current_pid &&
        media_handover_reserve_binary "/proc/$MEDIA_PID/exe" &&
        [ "$(media_sha "/proc/$MEDIA_PID/exe")" = "$tx_old" ] &&
        media_port_owned "$PORT" "$MEDIA_PID" && media_tx_listener_argv "$MEDIA_PID" || return 1
    if media_digest_401 "$tx_old"; then
        media_tx_modern_policy || return 1
    else
        [ "$tx_policy" = 'off off' ] && media_old_policy_safe &&
            ! present "$MEDIA_RUN/doh-hold" && ! present "$MEDIA_RUN/doh-applied" || return 1
    fi
    repin_policy=$tx_policy
    repin_pid="$MEDIA_PID $media_start_time"
    repin_previous=$tx_previous_candidate
    repin_old=$tx_old
    # A prior updater might have died with the previous candidate's spare
    # loopback listener alive. Its exact old journal digest, PID and exclusive
    # socket are sufficient to retire only that spare, never an unknown owner.
    # The complete native images were read by media_tx_scope above.
    [ -r "$WORK/config" ] && [ -n "${live_file:-}" ] && [ -r "$live_file" ] || return 1
    grep -Eq "[:#]$tx_pre_port([^0-9]|$)" "$WORK/config" "$live_file"
    [ "$?" = 1 ] || return 1
    media_tx_clear_preflight "$repin_previous" "$tx_candidate" || return 1
    media_tx_policy && [ "$tx_policy" = "$repin_policy" ] &&
        media_tx_scope && media_tx_read_record &&
        [ "$tx_previous_candidate" = "$repin_previous" ] && [ "$tx_old" = "$repin_old" ] &&
        [ "$(sed -n '5p' "$tx_journal")" = "$repin_policy" ] &&
        [ "$(media_sha "$BIN")" = "$tx_candidate" ] &&
        media_pid && [ "$MEDIA_PID $media_start_time" = "$repin_pid" ] &&
        media_port_owned "$PORT" "$MEDIA_PID" && media_tx_listener_argv "$MEDIA_PID" || return 1
    if media_digest_401 "$tx_old"; then media_tx_modern_policy || return 1; fi
    media_tx_write
}

media_tx_repin_absent() {
    media_tx_read_record && media_digest_401 "$tx_old" &&
        [ "$(sed -n '5p' "$tx_journal")" = "$tx_policy" ] &&
        [ "$tx_previous_candidate" != "$tx_candidate" ] &&
        ! present "$MEDIA_RUN/pid" && media_port_owned "$PORT" &&
        ! present "$tx_pre_pid" && media_port_owned "$tx_pre_port" || return 1
    absent_old=$tx_old; absent_previous=$tx_previous_candidate; absent_policy=$tx_policy
    media_tx_policy && [ "$tx_policy" = "$absent_policy" ] &&
        media_tx_scope && media_tx_read_record &&
        [ "$tx_old $tx_previous_candidate" = "$absent_old $absent_previous" ] &&
        [ "$(sed -n '5p' "$tx_journal")" = "$absent_policy" ] &&
        [ "$(media_sha "$BIN")" = "$tx_candidate" ] &&
        ! present "$MEDIA_RUN/pid" && media_port_owned "$PORT" &&
        ! present "$tx_pre_pid" && media_port_owned "$tx_pre_port" || return 1
    media_tx_write
}


media_tx_read() {
    media_tx_read_base || return 1
    printf 'VWARD_DNS_HANDOVER_V1\n%s\n%s\n%s\n%s\n' "$MEDIA_SCOPE_SHA" "$tx_candidate" "$tx_old" "$tx_policy" > "$WORK/handover-expected" &&
        cmp -s "$tx_journal" "$WORK/handover-expected"
}

media_tx_rollback() {
    # Old code must never be relaunched against active or unknown selections.
    # No rollback if actual DoH became effective, scope/identity changed, or
    # a new user selection appeared after the preflight.
    media_old_policy_safe && [ "$tx_policy" = 'off off' ] && media_tx_scope && media_tx_read || return 1
    if media_digest_401 "$tx_old"; then
        # The modern reserve was admitted only with actual ordinary proof.
        # A current candidate may have written a restart guard acknowledging
        # that same empty plan. Unknown or selected receipts remain HOLD.
        media_tx_modern_receipts_off 0 || return 1
    else
        ! present "$MEDIA_RUN/doh-hold" && ! present "$MEDIA_RUN/doh-applied" || return 1
    fi
    if media_current_pid; then
        media_port_owned "$PORT" "$MEDIA_PID" &&
            media_tx_stop "$MEDIA_RUN/pid" "$MEDIA_EXE" "$tx_candidate" || return 1
    fi
    ! media_record_live "$MEDIA_RUN/pid" && media_port_owned "$PORT" || return 1
    set -- "$tx_reserve" serve -tunnel "$DEVICE" -port "$PORT" -address "$PILOT_ADDRESS"
    if [ -n "$MEDIA_SCOPE" ]; then set -- "$@" -scope "$MEDIA_SCOPE"; fi
    media_spawn "$MEDIA_RUN/pid" "$MEDIA_RUN/listener.log" "$@" || return 1
    for rollback_wait in 1 2 3 4 5; do
        sleep 1
        if media_tx_identity "$MEDIA_RUN/pid" "$tx_reserve" "$tx_old" &&
           media_port_owned "$PORT" "$tx_pid" &&
           tx_before=$("$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" 2>/dev/null); then
            # Keep reserve and journal for crash/retry, but back off instead
            # of repeatedly restarting a functional ordinary resolver.
            date +%s > "$MEDIA_RUN/handover-backoff"
            if media_probe -port 53 &&
               tx_after=$("$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" 2>/dev/null) &&
               printf '%s\n%s\n' "$tx_before" "$tx_after" |
                   awk 'NR==1{a=$1} NR==2{ok=$1+0>a+0} END{exit !ok}'; then
                echo "result=legacy_dns_handover_rolled_back"
                return 0
            fi
            return 1
        fi
    done
    return 1
}

media_tx_listener_argv() {
    tr '\000' '\n' < "/proc/$1/cmdline" > "$WORK/handover-argv" || return 1
    awk -v port="$PORT" -v address="$PILOT_ADDRESS" -v dev="$DEVICE" -v scope="$MEDIA_SCOPE" '
        NR==2 && $0!="serve" {bad=1}
        prev=="-port" {p=$0; np++}
        prev=="-address" {a=$0; na++}
        prev=="-tunnel" {d=$0; nd++}
        prev=="-scope" {if($0=="")bad=1; ns++}
        {prev=$0}
        END {exit bad||NR<8||np!=1||na!=1||nd!=1||p!=port||a!=address||d!=dev||(scope!=""?ns!=1:ns!=0)}
    ' "$WORK/handover-argv"
}

# Empty intent and off filter on disk are necessary but not sufficient
# when the previous generation could have a dynamically selected DoH plan.
# A guard/ack must be a complete receipt for exactly that empty selection;
# live proof furthermore pins the ack/approval to the exact previous PID.
media_tx_modern_receipts_off() {
    modern_require_pid=$1
    modern_off=
    # A previous suspended or selected fallback observation cannot prove
    # ordinary policy merely because its persisted intent is now empty.
    ! present "$MEDIA_RUN/doh-wait-proof" && ! present "$MEDIA_RUN/doh-dns-fallback" || return 1
    if present "$MEDIA_RUN/doh-hold"; then
        owned_file "$MEDIA_RUN/doh-hold" && [ "$(wc -c < "$MEDIA_RUN/doh-hold")" = 5 ] &&
            [ "$(wc -l < "$MEDIA_RUN/doh-hold")" = 1 ] && [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ] || return 1
        [ "$modern_require_pid" = 0 ] || present "$MEDIA_RUN/doh-applied" || return 1
    fi
    if present "$MEDIA_RUN/doh-applied" || present "$MEDIA_RUN/doh-approved" || present "$MEDIA_RUN/doh-vpn-approved"; then
        [ -n "$MEDIA_SCOPE" ] || return 1
        modern_off=$("$BIN" doh-pilot-selection -scope "$MEDIA_SCOPE" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" 2>/dev/null) || return 1
        case "$modern_off" in ''|*[!0-9a-f]*) return 1 ;; esac
        [ "${#modern_off}" = 64 ] || return 1
    fi
    if present "$MEDIA_RUN/doh-applied"; then
        owned_file "$MEDIA_RUN/doh-applied" && [ "$(wc -c < "$MEDIA_RUN/doh-applied")" -le 160 ] &&
            [ "$(wc -l < "$MEDIA_RUN/doh-applied")" = 1 ] &&
            read -r modern_pid modern_start modern_digest modern_extra < "$MEDIA_RUN/doh-applied" &&
            [ "$modern_digest" = "$modern_off" ] && [ -z "$modern_extra" ] &&
            [ "$(cat "$MEDIA_RUN/doh-applied")" = "$modern_pid $modern_start $modern_digest" ] || return 1
        for modern_number in "$modern_pid" "$modern_start"; do
            case "$modern_number" in ''|*[!0-9]*) return 1 ;; esac
        done
        [ "$modern_require_pid" = 0 ] || [ "$modern_pid $modern_start" = "$MEDIA_PID $media_start_time" ] || return 1
    fi
    if present "$MEDIA_RUN/doh-approved"; then
        owned_file "$MEDIA_RUN/doh-approved" && [ "$(wc -c < "$MEDIA_RUN/doh-approved")" -le 160 ] &&
            [ "$(wc -l < "$MEDIA_RUN/doh-approved")" = 1 ] &&
            read -r modern_pid modern_start modern_stamp modern_digest modern_extra < "$MEDIA_RUN/doh-approved" &&
            [ "$modern_digest" = "$modern_off" ] && [ -z "$modern_extra" ] &&
            [ "$(cat "$MEDIA_RUN/doh-approved")" = "$modern_pid $modern_start $modern_stamp $modern_digest" ] || return 1
        for modern_number in "$modern_pid" "$modern_start" "$modern_stamp"; do
            case "$modern_number" in ''|*[!0-9]*) return 1 ;; esac
        done
        [ "$modern_require_pid" = 0 ] || [ "$modern_pid $modern_start" = "$MEDIA_PID $media_start_time" ] || return 1
    fi
    if present "$MEDIA_RUN/doh-vpn-approved"; then
        owned_file "$MEDIA_RUN/doh-vpn-approved" && [ "$(wc -c < "$MEDIA_RUN/doh-vpn-approved")" -le 240 ] &&
            [ "$(wc -l < "$MEDIA_RUN/doh-vpn-approved")" = 1 ] &&
            read -r modern_pid modern_start modern_stamp modern_digest modern_device modern_index modern_scope modern_extra < "$MEDIA_RUN/doh-vpn-approved" &&
            [ "$modern_digest" = "$modern_off" ] && [ -z "$modern_extra" ] &&
            [ "$modern_device $modern_index $modern_scope" = "$DEVICE $MEDIA_INTERFACE $MEDIA_SCOPE_SHA" ] &&
            [ "$(cat "$MEDIA_RUN/doh-vpn-approved")" = "$modern_pid $modern_start $modern_stamp $modern_digest $modern_device $modern_index $modern_scope" ] || return 1
        for modern_number in "$modern_pid" "$modern_start" "$modern_stamp" "$modern_index"; do
            case "$modern_number" in ''|*[!0-9]*) return 1 ;; esac
        done
        [ "$modern_require_pid" = 0 ] || [ "$modern_pid $modern_start" = "$MEDIA_PID $media_start_time" ] || return 1
    fi
}

media_tx_modern_ordinary() {
    [ "$tx_policy" = 'off off' ] && media_old_policy_safe &&
        media_tx_listener_argv "$MEDIA_PID" && media_port_owned "$PORT" "$MEDIA_PID" || return 1
    # Admit only the known ordinary launch grammar. A static service plan,
    # explicit filter, direct-policy binding, or any unknown flag is HOLD.
    modern_mode=$(awk -v auto="${VWARD_DNS_AUTO_ROLE:-0}" -v intents="$DOH_INTENTS" -v catalog="$DOH_CATALOG" -v inventory="$DOH_INVENTORY" -v approval="$MEDIA_RUN" '
        NR<=2{next}
        pending!=""{if($0=="")bad=1; v[pending]=$0; pending=""; next}
        {
            if($0=="-service-hold-until-approval"){if(++seen[$0]!=1)bad=1; hold=1;next}
            if($0!~/^-(tunnel|port|address|scope|service-intents|service-catalog|service-inventory|service-approval-dir)$/){bad=1;next}
            if(++seen[$0]!=1)bad=1
            pending=$0
        }
        END {
            if(bad||pending!="")exit 1
            n=seen["-service-intents"]+seen["-service-catalog"]+seen["-service-inventory"]+seen["-service-approval-dir"]
            if(n==0){if(hold)exit 1; print "plain"; exit}
            if(n!=4||auto!="1"||v["-service-intents"]!=intents||v["-service-catalog"]!=catalog||v["-service-inventory"]!=inventory||v["-service-approval-dir"]!=approval)exit 1
            print hold?"dynamic_hold":"dynamic"
        }' "$WORK/handover-argv") || return 1
    case "$modern_mode" in
        plain)
            # A proven reserve created by this ordinary journal may retain a
            # stale off receipt from the preceding candidate, not an active
            # policy. An unrelated plain process cannot claim that exception.
            if present "$MEDIA_RUN/doh-hold" || present "$MEDIA_RUN/doh-applied" || present "$MEDIA_RUN/doh-approved" ||
               present "$MEDIA_RUN/doh-vpn-approved" || present "$MEDIA_RUN/doh-wait-proof" || present "$MEDIA_RUN/doh-dns-fallback"; then
                [ "/proc/$MEDIA_PID/exe" -ef "$tx_reserve" ] &&
                    media_tx_read_record && [ "$(sed -n '5p' "$tx_journal")" = 'off off' ] &&
                    media_tx_modern_receipts_off 0 || return 1
            fi ;;
        dynamic|dynamic_hold)
            # Exact 40.1 media_listener writes this record for every dynamic
            # auto process, even with no DoH assignments. The plain scoped
            # media listener and a verified ordinary reserve never require it.
            owned_file "$MEDIA_RUN/doh-capable" &&
                [ "$(wc -c < "$MEDIA_RUN/doh-capable")" -le 512 ] &&
                [ "$(wc -l < "$MEDIA_RUN/doh-capable")" = 1 ] &&
                [ "$(cat "$MEDIA_RUN/doh-capable")" = "$MEDIA_PID $media_start_time $DOH_INVENTORY" ] || return 1
            [ "$modern_mode" != dynamic_hold ] || present "$MEDIA_RUN/doh-applied" || return 1
            media_tx_modern_receipts_off 1 || return 1 ;;
        *) return 1 ;;
    esac
    return 0
}

# A selected previous-generation listener needs evidence of the *effective*
# plan, not merely persisted intent. Invoke the old exact inode for its
# authenticated metrics because the newer binary cannot authenticate an
# old-inode metrics receipt. The old scope argument may point at an expired
# work directory; the durable owned native scope is independently re-read.
media_tx_filter_receipt() {
    fr_exe=$1; fr_pid=$2; fr_start=$3; fr_ep=$4; fr_dir=$5
    fr_receipt=$fr_dir/filter-receipt
    owned_file "$fr_receipt" && [ "$(wc -c < "$fr_receipt")" -le 512 ] &&
        jq -e --arg pid "$fr_pid" --arg start "$fr_start" --arg ep "$fr_ep" '
            ((.PID|tostring)==$pid) and .Start==$start and .Endpoint==$ep' "$fr_receipt" >/dev/null 2>&1 || return 1
    "$fr_exe" filter-report -stats-dir "$fr_dir" > "$WORK/handover-generation-stats" 2>/dev/null &&
        jq -e --arg gen "$MEDIA_FILTER_GENERATION" '
            .scope=="scoped_listener" and .enabled==true and .generation==$gen
        ' "$WORK/handover-generation-stats" >/dev/null 2>&1
}

media_tx_exact_ack() {
    ack_file=$1; ack_pid=$2; ack_start=$3; ack_selection=$4
    owned_file "$ack_file" && [ "$(wc -c < "$ack_file")" -le 160 ] &&
        [ "$(wc -l < "$ack_file")" = 1 ] &&
        [ "$(cat "$ack_file")" = "$ack_pid $ack_start $ack_selection" ]
}

media_tx_modern_selected_observation() {
    if present "$MEDIA_RUN/doh-wait-proof"; then
        # A previous WAIT can leave a runtime receipt even after the same
        # process has an exact applied ACK. Accept only canonical identity,
        # scope and selection from that *same* process; no other wait proof.
        owned_file "$MEDIA_RUN/doh-wait-proof" &&
            [ "$(wc -c < "$MEDIA_RUN/doh-wait-proof")" -le 256 ] &&
            [ "$(wc -l < "$MEDIA_RUN/doh-wait-proof")" = 1 ] &&
            read -r wpid wstart windex wchecked wscope wselection wextra < "$MEDIA_RUN/doh-wait-proof" &&
            [ "$wpid $wstart $windex $wscope $wselection" = "$MEDIA_PID $media_start_time $MEDIA_INTERFACE $MEDIA_SCOPE_SHA $tx_doh" ] &&
            [ -z "$wextra" ] &&
            [ "$(cat "$MEDIA_RUN/doh-wait-proof")" = "$wpid $wstart $windex $wchecked $wscope $wselection" ] || return 1
        case "$wchecked" in ''|*[!0-9]*) return 1 ;; esac
    fi
    if present "$MEDIA_RUN/doh-dns-fallback"; then
        fback="$MEDIA_RUN/doh-dns-fallback"
        owned_file "$fback" && [ "$(wc -c < "$fback")" -le 8192 ] &&
            jq -e --arg pid "$MEDIA_PID" --arg start "$media_start_time" --arg sel "$tx_doh" --arg scope "$MEDIA_SCOPE_SHA" '
                (.pid|tostring)==$pid and .start==$start and .selection==$sel and .scope_digest==$scope and
                .scope=="existing_bound_vpn_dns_only" and .native_route_changed==false and
                (.states|type)=="object" and (.states|length)>0 and all(.states[]; .=="doh") and
                (.services==null or .services==[])
            ' "$fback" >/dev/null 2>&1 || return 1
        # Old exact executable verifies its own PID, selection, lease expiry
        # and actual point-to-point interface. Never trust raw JSON alone.
        "/proc/$MEDIA_PID/exe" doh-fallback-status -approval-dir "$MEDIA_RUN" \
            -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" \
            > "$WORK/handover-fallback" 2>/dev/null &&
            jq -e '.observed==true and .scope=="existing_bound_vpn_dns_only" and .native_route_changed==false and
                (.states|type)=="object" and (.states|length)>0 and all(.states[]; .=="doh") and
                (.services==null or .services==[])' "$WORK/handover-fallback" >/dev/null 2>&1 || return 1
    fi
}


media_tx_modern_selected() {
    [ "$tx_policy" != 'off off' ] &&
        media_pid && media_exact_401_binary "/proc/$MEDIA_PID/exe" &&
        media_tx_listener_argv "$MEDIA_PID" && media_port_owned "$PORT" "$MEDIA_PID" || return 1
    selected_pid="$MEDIA_PID $media_start_time"
    if [ -n "$MEDIA_SCOPE" ]; then
        selected_scope_arg=$(awk 'previous=="-scope" {print} {previous=$0}' "$WORK/handover-argv")
        case "$selected_scope_arg" in "$ROOT"/tmp/vward-dns-pilot.*/canonical-scope) ;; *) return 1 ;; esac
        if present "$selected_scope_arg"; then
            owned_file "$selected_scope_arg" && cmp -s "$selected_scope_arg" "$MEDIA_SCOPE" || return 1
        fi
    fi
    # Exact launch grammar: no duplicate/surplus/unknown flags; only the
    # dynamic scoped plan, explicit consent generation and private metrics.
    awk -v auto="${VWARD_DNS_AUTO_ROLE:-0}" -v scope="$MEDIA_SCOPE" \
        -v intents="$DOH_INTENTS" -v catalog="$DOH_CATALOG" -v inventory="$DOH_INVENTORY" \
        -v approval="$MEDIA_RUN" -v metrics="$MEDIA_RUN/filter-metrics" \
        -v store="$FILTER_STORE" -v gen="$MEDIA_FILTER_GENERATION" -v doh="$tx_doh" '
        NR<=2{next}
        pending!=""{if($0=="")bad=1; v[pending]=$0; pending=""; next}
        {
            if($0~/^-(service-hold-until-approval|filter-pilot-consent)$/){if(++seen[$0]!=1)bad=1;next}
            if($0!~/^-(tunnel|port|address|scope|service-intents|service-catalog|service-inventory|service-approval-dir|filter-store|filter-generation|filter-stats-dir)$/){bad=1;next}
            if(++seen[$0]!=1)bad=1
            pending=$0
        }
        END {
            if(bad||pending!="")exit 1
            n=seen["-service-intents"]+seen["-service-catalog"]+seen["-service-inventory"]+seen["-service-approval-dir"]
            if(n!=0 && (n!=4||auto!="1"||scope==""||v["-service-intents"]!=intents||v["-service-catalog"]!=catalog||v["-service-inventory"]!=inventory||v["-service-approval-dir"]!=approval))exit 1
            if(doh!="off"&&n!=4)exit 1
            if(n==0&&seen["-service-hold-until-approval"])exit 1
            if(gen!="off"&&(seen["-filter-pilot-consent"]!=1||v["-filter-store"]!=store||v["-filter-generation"]!=gen||v["-filter-stats-dir"]!=metrics))exit 1
            if(gen=="off"&&(seen["-filter-pilot-consent"]||seen["-filter-store"]||seen["-filter-generation"]))exit 1
            if(seen["-filter-stats-dir"]&&v["-filter-stats-dir"]!=metrics)exit 1
        }' "$WORK/handover-argv" || return 1
    if [ "$MEDIA_FILTER_GENERATION" != off ]; then
        media_tx_filter_receipt "/proc/$MEDIA_PID/exe" "$MEDIA_PID" "$media_start_time" "$PILOT_ADDRESS:$PORT" "$MEDIA_RUN/filter-metrics" || return 1
    fi
    if grep -qx -- -service-intents "$WORK/handover-argv"; then
        owned_file "$MEDIA_RUN/doh-capable" &&
            [ "$(wc -c < "$MEDIA_RUN/doh-capable")" -le 512 ] &&
            [ "$(wc -l < "$MEDIA_RUN/doh-capable")" = 1 ] &&
            [ "$(cat "$MEDIA_RUN/doh-capable")" = "$MEDIA_PID $media_start_time $DOH_INVENTORY" ] || return 1
        if [ "$tx_doh" = off ]; then
            media_tx_modern_receipts_off 1 || return 1
        else
            # A stale/suspended/fallback selection is not proof of the active
            # selected DNS. No previous approval is copied to the candidate.
            owned_file "$MEDIA_RUN/doh-hold" &&
                [ "$(wc -c < "$MEDIA_RUN/doh-hold")" = 5 ] &&
                [ "$(cat "$MEDIA_RUN/doh-hold")" = hold ] &&
                media_tx_exact_ack "$MEDIA_RUN/doh-applied" "$MEDIA_PID" "$media_start_time" "$tx_doh" &&
                media_tx_modern_selected_observation || return 1
            if present "$MEDIA_RUN/doh-vpn-approved"; then
                owned_file "$MEDIA_RUN/doh-vpn-approved" &&
                    [ "$(wc -c < "$MEDIA_RUN/doh-vpn-approved")" -le 240 ] &&
                    [ "$(wc -l < "$MEDIA_RUN/doh-vpn-approved")" = 1 ] &&
                    read -r spid sstart stamp sdigest sdev sindex sscope extra < "$MEDIA_RUN/doh-vpn-approved" &&
                    [ "$spid $sstart $sdigest $sdev $sindex $sscope" = "$MEDIA_PID $media_start_time $tx_doh $DEVICE $MEDIA_INTERFACE $MEDIA_SCOPE_SHA" ] &&
                    [ -z "$extra" ] &&
                    [ "$(cat "$MEDIA_RUN/doh-vpn-approved")" = "$spid $sstart $stamp $sdigest $sdev $sindex $sscope" ] || return 1
                case "$stamp" in ''|*[!0-9]*) return 1 ;; esac
            fi
        fi
    else
        [ "$tx_doh" = off ] &&
            ! present "$MEDIA_RUN/doh-hold" && ! present "$MEDIA_RUN/doh-applied" &&
            ! present "$MEDIA_RUN/doh-vpn-approved" && ! present "$MEDIA_RUN/doh-wait-proof" &&
            ! present "$MEDIA_RUN/doh-dns-fallback" || return 1
    fi
    media_pid && [ "$MEDIA_PID $media_start_time" = "$selected_pid" ] &&
        media_exact_401_binary "/proc/$MEDIA_PID/exe" && media_port_owned "$PORT" "$MEDIA_PID"
}

media_tx_modern_policy() {
    if [ "$tx_policy" = 'off off' ]; then media_tx_modern_ordinary
    else media_tx_modern_selected
    fi
}


media_tx_filter_applied() {
    media_current_pid || return 1
    media_tx_listener_argv "$MEDIA_PID" || return 1
    awk -v generation="$MEDIA_FILTER_GENERATION" -v store="$FILTER_STORE" '
        previous=="-filter-generation" {g=$0; ng++}
        previous=="-filter-store" {s=$0; ns++}
        $0=="-filter-rules" {bad=1}
        {previous=$0}
        END {
            if (generation=="off") exit bad||ng||ns
            exit bad||ng!=1||ns!=1||g!=generation||s!=store
        }' "$WORK/handover-argv" || return 1
    [ "$MEDIA_FILTER_GENERATION" != off ] || return 0
    receipt=$MEDIA_RUN/filter-metrics/filter-receipt
    owned_file "$receipt" && [ "$(wc -c < "$receipt")" -le 512 ] &&
        jq -e --arg pid "$MEDIA_PID" --arg start "$media_start_time" --arg ep "$PILOT_ADDRESS:$PORT" '
            ((.PID|tostring)==$pid) and .Start==$start and .Endpoint==$ep' "$receipt" >/dev/null 2>&1 || return 1
    media_tx_filter_receipt "$BIN" "$MEDIA_PID" "$media_start_time" "$PILOT_ADDRESS:$PORT" "$MEDIA_RUN/filter-metrics" &&
        media_current_pid
}

# A policy-blocked proof name is not a DNS outage. Require the actual native
# NXDOMAIN and a new authenticated blocked counter on the *same* listener.
# Unlike media_ready_try this never produces an interface forwarding receipt.
media_policy_blocked_probe() {
    media_filter_selection && [ "$MEDIA_FILTER_GENERATION" != off ] &&
        media_tx_filter_applied &&
        media_scope_health "$MEDIA_RUN/filter-metrics" || return 1
    case "$scope_observation" in policy_blocked_qname|policy_blocked_cname) ;; *) return 1 ;; esac
    policy_before=$("$BIN" filter-report -stats-dir "$MEDIA_RUN/filter-metrics" 2>/dev/null |
        jq -er 'select(.enabled==true and (.blocked|type)=="number") | .blocked') || return 1
    set -- handover-policy-check -port 53
    [ -z "$MEDIA_SCOPE" ] || set -- "$@" -scope "$MEDIA_SCOPE"
    "$BIN" "$@" >/dev/null 2>&1 || return 1
    policy_after=$("$BIN" filter-report -stats-dir "$MEDIA_RUN/filter-metrics" 2>/dev/null |
        jq -er 'select(.enabled==true and (.blocked|type)=="number") | .blocked') || return 1
    case "$policy_before:$policy_after" in :*|*:|*[!0-9:]*) return 1 ;; esac
    [ "$policy_after" -gt "$policy_before" ] && media_tx_filter_applied &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" || return 1
    rm -f "$MEDIA_RUN/interface" "$MEDIA_RUN/answer-checked"
    MEDIA_STATUS=policy_blocked
    return 0
}


# A waiting receipt is runtime-only and cannot authorize starting/stopping a
# listener. Pin current executable inode by media_current_pid, old reserve
# stat, exact persisted journal bytes, process identity, policy, scope and
# a short route proof lease. Any change falls through to full reconciliation.
media_tx_wait_save() {
    media_current_pid || return 1
    wait_reserve=$(stat -c '%d:%i:%s:%Y' "$tx_reserve" 2>/dev/null) || return 1
    wait_now=$(date +%s) || return 1
    wait_tmp=$(mktemp "$MEDIA_RUN/.handover-wait.XXXXXX") || return 1
    printf '%s %s %s %s %s %s %s %s %s %s\n' "$MEDIA_PID" "$media_start_time" "$tx_interface" "$wait_now" "$MEDIA_SCOPE_SHA" "$tx_candidate" "$tx_old" "$MEDIA_FILTER_GENERATION" "$tx_doh" "$wait_reserve" > "$wait_tmp" &&
        mv -f "$wait_tmp" "$MEDIA_RUN/handover-wait" || { rm -f "$wait_tmp"; return 1; }
}

media_tx_wait_tick() {
    owned_file "$MEDIA_RUN/handover-wait" && [ "$(wc -c < "$MEDIA_RUN/handover-wait")" -le 512 ] &&
        read -r wt_pid wt_start wt_index wt_at wt_scope tx_candidate tx_old wt_filter wt_doh wt_reserve wt_extra < "$MEDIA_RUN/handover-wait" &&
        [ -z "$wt_extra" ] && [ "$wt_scope" = "$MEDIA_SCOPE_SHA" ] &&
        media_current_pid && [ "$MEDIA_PID $media_start_time" = "$wt_pid $wt_start" ] &&
        [ "$MEDIA_INTERFACE" = "$wt_index" ] && auto_route_proof_fresh || return 1
    case "$wt_at" in ''|*[!0-9]*) return 1 ;; esac
    [ "${#wt_at}" -le 12 ] || return 1
    wt_now=$(date +%s) || return 1
    [ "$wt_now" -ge "$wt_at" ] && [ "$((wt_now-wt_at))" -lt 300 ] &&
        owned_file "$tx_journal" && owned_file "$tx_reserve" &&
        [ "$(stat -c '%d:%i:%s:%Y' "$tx_reserve" 2>/dev/null)" = "$wt_reserve" ] &&
        media_tx_policy && [ "$tx_policy" = "$wt_filter $wt_doh" ] &&
        [ "$tx_doh" != off ] && media_doh_wait_only || return 1
    printf 'VWARD_DNS_HANDOVER_V1\n%s\n%s\n%s\n%s\n' "$MEDIA_SCOPE_SHA" "$tx_candidate" "$tx_old" "$tx_policy" > "$WORK/handover-expected" &&
        cmp -s "$tx_journal" "$WORK/handover-expected" &&
        owned_file "$RECOVERY" && owned_file "$MEDIA_ENABLED" &&
        cmp -s "$RECOVERY" "$WORK/recovery" && cmp -s "$MEDIA_ENABLED" "$WORK/recovery" &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" &&
        auto_snapshot_current &&
        media_port_owned "$PORT" "$MEDIA_PID" && media_tx_filter_applied || return 1
    # Fresh approval can activate during this tick. If it already did, full
    # handover proof/commit is needed; do not renew the waiting observation.
    if media_doh_applied_current; then return 1; fi
    MEDIA_DOH_SCOPE_PROOF=$tx_doh
    media_doh_reconcile
    if ! media_doh_waiting_policy || [ "$wait_selection" != "$tx_doh" ]; then
        MEDIA_DOH_SCOPE_PROOF=
        return 1
    fi
    echo "result=legacy_dns_handover_waiting_doh"
    return 0
}


media_doh_wait_tick() {
    [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] &&
        owned_file "$MEDIA_RUN/doh-wait-proof" && [ "$(wc -c < "$MEDIA_RUN/doh-wait-proof")" -le 256 ] &&
        read -r dw_pid dw_start dw_index dw_checked dw_scope dw_selection dw_extra < "$MEDIA_RUN/doh-wait-proof" &&
        [ -z "$dw_extra" ] && [ "$dw_scope" = "$MEDIA_SCOPE_SHA" ] &&
        media_current_pid && [ "$MEDIA_PID $media_start_time" = "$dw_pid $dw_start" ] &&
        [ "$MEDIA_INTERFACE" = "$dw_index" ] && auto_route_proof_fresh &&
        [ "$(cat "$MEDIA_RUN/route-checked" 2>/dev/null)" = "$dw_checked" ] &&
        owned_file "$RECOVERY" && owned_file "$MEDIA_ENABLED" &&
        cmp -s "$RECOVERY" "$WORK/recovery" && cmp -s "$MEDIA_ENABLED" "$WORK/recovery" &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" &&
        auto_snapshot_current && media_doh_wait_only &&
        media_tx_policy && [ "$tx_doh" = "$dw_selection" ] &&
        media_port_owned "$PORT" "$MEDIA_PID" && media_tx_filter_applied &&
        ! media_doh_applied_current || return 1
    MEDIA_DOH_SCOPE_PROOF=$dw_selection
    media_doh_reconcile
    if ! media_doh_waiting_policy || [ "$wait_selection" != "$dw_selection" ]; then
        MEDIA_DOH_SCOPE_PROOF=
        return 1
    fi
    echo "result=legacy_dns_waiting_doh"
    return 0
}


# Return 2 only when no handover is required. Any incomplete transaction is
# explicitly reported; old native rules are not modified anywhere here.
media_handover() {
    media_tx_journal
    if present "$tx_journal" && media_tx_wait_tick; then return 0; fi
    MEDIA_DOH_SCOPE_PROOF=
    MEDIA_HANDOVER_REASON=
    if ! present "$tx_journal"; then
        media_pid && ! media_current_pid && media_handover_reserve_binary "/proc/$MEDIA_PID/exe" || return 2
    fi
    [ -x "$BIN" ] && ! media_exact_3931_binary "$BIN" || return 1
    tx_candidate=$(media_sha "$BIN") || return 1
    tx_interface=$MEDIA_INTERFACE
    media_tx_policy && media_tx_scope || return 1
    tx_policy_before=$tx_policy
    MEDIA_DOH_SCOPE_PROOF=$tx_doh
    if present "$tx_journal"; then
        media_tx_read_record || return 1
        if media_digest_401 "$tx_old" && [ "$(sed -n '5p' "$tx_journal")" != "$tx_policy" ]; then
            MEDIA_HANDOVER_REASON=previous_generation_policy_hold
            return 1
        fi
        if ! media_tx_read; then
            # The user may change an unaccepted selection, including while
            # the candidate is deliberately waiting. Re-pin only the same
            # immutable candidate/scope/reserve and verified process state.
            if ! media_tx_read_base; then
                media_tx_repin || media_tx_repin_absent || return 1
            elif media_current_pid; then
                media_port_owned "$PORT" "$MEDIA_PID" && media_tx_filter_applied || return 1
            elif media_pid; then
                media_handover_reserve_binary "/proc/$MEDIA_PID/exe" &&
                    [ "$(media_sha "/proc/$MEDIA_PID/exe")" = "$tx_old" ] &&
                    media_port_owned "$PORT" "$MEDIA_PID" &&
                    ! present "$MEDIA_RUN/doh-hold" && ! present "$MEDIA_RUN/doh-applied" || return 1
            else
                ! media_record_live "$MEDIA_RUN/pid" && media_port_owned "$PORT" || return 1
            fi
            media_tx_read || media_tx_write || return 1
        fi
    else
        if media_pid && media_exact_401_binary "/proc/$MEDIA_PID/exe" && ! media_tx_modern_policy; then
            MEDIA_HANDOVER_REASON=previous_generation_policy_hold
            return 1
        fi
        media_tx_prepare || return 1
    fi
    if media_pid && ! media_current_pid; then
        # The old executable may now live in the private verified reserve.
        media_handover_reserve_binary "/proc/$MEDIA_PID/exe" || return 1
        if media_digest_401 "$tx_old" && ! media_tx_modern_policy; then
            MEDIA_HANDOVER_REASON=previous_generation_policy_hold
            return 1
        fi
        tx_old_exe=$(readlink "/proc/$MEDIA_PID/exe") || return 1
        tx_old_exe=${tx_old_exe% (deleted)}
        tx_old_pid="$MEDIA_PID $media_start_time"
        [ "$(media_sha "/proc/$MEDIA_PID/exe")" = "$tx_old" ] &&
            media_port_owned "$PORT" "$MEDIA_PID" && media_tx_listener_argv "$MEDIA_PID" &&
            "$BIN" health -port "$PORT" -address "$PILOT_ADDRESS" >/dev/null 2>&1 || return 1
        if owned_file "$MEDIA_RUN/handover-backoff"; then
            read -r tx_backoff < "$MEDIA_RUN/handover-backoff" || return 1
            case "$tx_backoff" in ''|*[!0-9]*) return 1 ;; esac
            tx_now=$(date +%s) || return 1
            [ "$tx_now" -ge "$tx_backoff" ] && [ "$((tx_now-tx_backoff))" -ge 300 ] || return 1
        fi
        if ! media_tx_preflight; then
            date +%s > "$MEDIA_RUN/handover-backoff"
            return 1
        fi
        media_tx_policy && [ "$tx_policy" = "$tx_policy_before" ] &&
            [ "$(media_sha "$BIN")" = "$tx_candidate" ] &&
            media_tx_scope && media_tx_read && media_tx_sync &&
            media_pid && [ "$MEDIA_PID $media_start_time" = "$tx_old_pid" ] &&
            media_port_owned "$PORT" "$MEDIA_PID" && media_tx_listener_argv "$MEDIA_PID" ||
            return 1
        if media_digest_401 "$tx_old" && ! media_tx_modern_policy; then
            MEDIA_HANDOVER_REASON=previous_generation_policy_hold
            return 1
        fi
        media_tx_stop "$MEDIA_RUN/pid" "$tx_old_exe" "$tx_old" || return 1
    fi
    if ! media_current_pid; then
        ! media_record_live "$MEDIA_RUN/pid" && media_port_owned "$PORT" || return 1
        rm -f "$MEDIA_RUN/interface" "$MEDIA_RUN/answer-checked"
        # Selected DoH must start suspended (including interrupted handover or
        # reboot), not fall through to ordinary DNS.
        MEDIA_FORCE_DOH_HOLD=0
        [ "$tx_doh" = off ] || MEDIA_FORCE_DOH_HOLD=1
        if ! media_listener; then media_tx_rollback || :; return 1; fi
    fi
    if ! media_tx_scope || ! media_current_pid ||
       ! media_port_owned "$PORT" "$MEDIA_PID" ||
       ! media_tx_policy || [ "$tx_policy" != "$tx_policy_before" ] ||
       ! media_tx_read || ! media_tx_filter_applied; then return 1; fi
    if [ "$tx_doh" != off ]; then
        if [ "${MEDIA_STATUS:-}" = waiting_doh ] && [ "${wait_selection:-}" = "$tx_doh" ]; then
            media_tx_wait_save || :
            echo "result=legacy_dns_handover_waiting_doh"
            return 0
        fi
        media_doh_reconcile
        if ! media_doh_wait "$tx_doh" || ! media_doh_applied_current || [ "$doh_ack_hash" != "$tx_doh" ]; then
            media_doh_waiting_policy && [ "$wait_selection" = "$tx_doh" ] || return 1
            media_tx_wait_save || :
            echo "result=legacy_dns_handover_waiting_doh"
            return 0
        fi
    elif [ "${VWARD_DNS_AUTO_ROLE:-0}" = 1 ] &&
         { present "$MEDIA_RUN/doh-hold" || present "$MEDIA_RUN/doh-applied"; }; then
        media_doh_reconcile
        media_doh_wait || return 1
        tx_off_digest=$("$BIN" doh-pilot-selection -scope "$MEDIA_SCOPE" -service-intents "$DOH_INTENTS" -service-catalog "$DOH_CATALOG" -service-inventory "$DOH_INVENTORY" 2>/dev/null) || return 1
        media_doh_applied_current && [ "$doh_ack_hash" = "$tx_off_digest" ] || return 1
    fi
    if ! media_probe -port "$PORT" -address "$PILOT_ADDRESS" ||
       ! media_ready_try; then
        if ! media_policy_blocked_probe; then media_tx_rollback || :; return 1; fi
    fi
    media_tx_policy && [ "$tx_policy" = "$tx_policy_before" ] &&
        media_tx_scope && media_current_pid &&
        media_port_owned "$PORT" "$MEDIA_PID" && media_tx_filter_applied || return 1
    if [ "$tx_doh" != off ]; then
        media_tx_exact_ack "$MEDIA_RUN/doh-applied" "$MEDIA_PID" "$media_start_time" "$tx_doh" || return 1
    fi
    rm -f "$tx_journal" "$tx_reserve" "$MEDIA_RUN/handover-backoff" "$MEDIA_RUN/handover-wait" || return 1
    if [ "$MEDIA_STATUS" = policy_blocked ]; then
        echo "result=legacy_dns_handover_policy_blocked"
    else
        echo "result=legacy_dns_handover_completed"
    fi
    return 0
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
    media_handover
    media_handover_rc=$?
    case "$media_handover_rc" in
        0) return 0 ;;
        2) ;;
        *) fail "${MEDIA_HANDOVER_REASON:-legacy_dns_handover_pending}" ;;
    esac
    if media_doh_wait_tick; then return 0; fi
    # Renew scoped fallback admission even during DoH failure, before
    # a failing upstream probe can exit reconciliation.
    if media_current_pid && present "$MEDIA_RUN/doh-capable"; then media_doh_reconcile; fi
    # A restarted, intentionally suspended DoH listener must regain its
    # already owned path approval before any ordinary upstream probe.
    if media_current_pid && present "$MEDIA_RUN/doh-hold" && ! media_doh_applied_current; then
        media_doh_reconcile
        if ! media_doh_wait; then
            media_doh_waiting_policy || fail media_doh_pending
            echo "result=legacy_dns_waiting_doh"
            return 0
        fi
    fi
    # Reuse proof for the same listener and tunnel until forwarding fails.
    if media_pid && media_counts=$(media_health 2>/dev/null) &&
       read_live_rules && cmp -s "$WORK/live" "$WORK/pilot"; then
        if [ "$(cat "$MEDIA_RUN/interface" 2>/dev/null)" != \
             "$MEDIA_INTERFACE $MEDIA_PID $media_start_time ${media_counts##* } $DEVICE" ]; then
            if ! media_probe -port "$PORT" -address "$PILOT_ADDRESS"; then
                media_policy_blocked_probe || fail local_dns_probe_failed
                echo "result=legacy_dns_policy_blocked"; return 0
            fi
            if ! media_ready_try; then
                media_policy_blocked_probe || fail "$MEDIA_REASON"
                echo "result=legacy_dns_policy_blocked"; return 0
            fi
        elif ! media_answer_fresh; then
            # A timed renewal does not reattach bindings. A process, tunnel
            # or forwarding-failure change instead requires new active proof.
            if ! media_probe -port "$PORT" -address "$PILOT_ADDRESS"; then
                media_policy_blocked_probe || fail local_dns_probe_failed
                echo "result=legacy_dns_policy_blocked"; return 0
            fi
            if ! media_probe -port 53; then
                media_policy_blocked_probe || fail keenetic_probe_failed
                echo "result=legacy_dns_policy_blocked"; return 0
            fi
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
    if [ "${MEDIA_STATUS:-}" = waiting_doh ]; then
        echo "result=legacy_dns_waiting_doh"
        return 0
    fi
    # The exact old binary exposes only request counts, not forwarding proof.
    # Preserve it (including after restart) without falsely marking ready.
    if media_exact_3931_binary "$BIN" || { media_pid && media_exact_3931_binary "/proc/$MEDIA_PID/exe"; }; then
        fail legacy_forwarding_unverified
    fi
    # A jointly observed owned subset may still be using this port. Keep its
    # listener usable, but never call the incomplete full scope ready or add
    # the missing rows. There is deliberately no full-forwarding certificate.
    cmp -s "$WORK/current" "$WORK/pilot" || fail legacy_dns_migration_required
    if ! media_probe -port "$PORT" -address "$PILOT_ADDRESS"; then
        media_policy_blocked_probe || fail local_resolver_failed
        echo "result=legacy_dns_policy_blocked"; return 0
    fi
    snapshot "$WORK/recheck" && cmp -s "$WORK/current" "$WORK/recheck" &&
        read_live_rules && cmp -s "$WORK/live" "$WORK/pilot" || fail media_dns_snapshot_changed
    if ! auto_routes_current; then fail dns_auto_route_unverified; fi
    if ! media_ready_try; then
        media_policy_blocked_probe || fail "$MEDIA_REASON"
        echo "result=legacy_dns_policy_blocked"; return 0
    fi
    media_doh_reconcile
    echo "result=legacy_dns_preserved"
}

# Lock/admission failure cannot overwrite the current owner's status or
# forwarding proof. Keep only a short-lived diagnostic in our private run
# directory; a fresh verified current generation may still be serving traffic.
media_mark_deferred() {
    defer_reason=$1
    case "$defer_reason" in route_change_busy|updater_busy|auto_sync_busy) ;; *) return 1 ;; esac
    private_dir "$MEDIA_RUN" || return 1
    defer_now=$(date +%s) || return 1
    defer_tmp=$(mktemp "$MEDIA_RUN/.deferred.XXXXXX") || return 1
    if ! printf '%s %s\n' "$defer_reason" "$defer_now" > "$defer_tmp" ||
       ! mv -f "$defer_tmp" "$MEDIA_RUN/reconcile-deferred"; then
        rm -f "$defer_tmp"; return 1
    fi
}

media_deferred_reason() {
    defer_reason=none
    if owned_file "$MEDIA_RUN/reconcile-deferred" &&
       read -r defer_value defer_stamp defer_extra < "$MEDIA_RUN/reconcile-deferred" &&
       [ -z "$defer_extra" ]; then
        case "$defer_value:$defer_stamp" in
            route_change_busy:*|updater_busy:*|auto_sync_busy:*)
                case "$defer_stamp" in ''|*[!0-9]*) ;; *)
                    if [ "${#defer_stamp}" -le 12 ]; then
                        defer_now=$(date +%s) || defer_now=0
                        if [ "$defer_now" -ge "$defer_stamp" ] &&
                           [ "$((defer_now-defer_stamp))" -lt 180 ]; then defer_reason=$defer_value; fi
                    fi ;;
                esac ;;
        esac
    fi
    printf '%s\n' "$defer_reason"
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
    if ! vward_admission_enter dns-auto; then
        (MEDIA_RUN=$ROOT/tmp/vward-dns-auto; media_mark_deferred updater_busy) || :
        exit 1
    fi
    auto_lock=$ROOT/tmp/vward-dns-auto-sync.lock
    if ! vward_lock_take "$auto_lock"; then
        (MEDIA_RUN=$ROOT/tmp/vward-dns-auto; media_mark_deferred auto_sync_busy) || :
        vward_admission_leave
        exit 0
    fi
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
                    elif [ "$MEDIA_INTERFACE" = "$status_index" ] && media_current_pid &&
                         [ "$MEDIA_PID $media_start_time" = "$status_pid $status_start" ] && media_answer_fresh; then
                        media_result=preserved
                    fi ;;
                esac
            fi ;;
        waiting_vpn) ;;
        waiting_doh|policy_blocked)
            # A policy receipt from the replaced executable is not current.
            media_select_binary
            MEDIA_EXE=$(readlink -f "$BIN") || MEDIA_EXE=$BIN
            if [ ! -r "$ADMISSION" ]; then
                media_result=recovering
            else
                . "$ADMISSION"
                media_current_pid || media_result=recovering
            fi ;;
        legacy_dns_migration_required) media_result=migration_required ;;
        dns_auto_route_unverified|media_dns_snapshot_unverified) media_result=route_unverified ;;
        dns_auto_snapshot_changed|media_dns_snapshot_changed) media_result=snapshot_changed ;;
        legacy_dns_handover_pending|legacy_forwarding_unverified|local_resolver_failed|keenetic_probe_failed|local_health_unverified|local_dns_probe_failed|media_interface_unverified|queries_not_seen_by_vward_dns) media_result=resolver_unavailable ;;
        *) media_result=recovering ;;
    esac
    printf 'state=%s\n' "$media_result"
}

# Read-only installed-versus-active generation observation. File installation
# and a previous generation's health record are never forwarding certification.
# This intentionally does not probe external services or take the route lock,
# so the full updater may call it while its own admission is held.
media_generation() {
    media_select_binary
    MEDIA_EXE=$(readlink -f "$BIN") || MEDIA_EXE=$BIN
    generation_installed=0
    [ -x "$BIN" ] && [ -f "$BIN" ] && generation_installed=1
    generation=unverified
    activation=degraded
    generation_state=$(media_observed_status)
    generation_state=${generation_state#state=}
    case "$generation_state" in
        off) generation=not_required; activation=not_required ;;
        *)
            if [ -r "$ADMISSION" ] && [ "$generation_installed" = 1 ]; then
                . "$ADMISSION"
                if media_pid; then
                    generation_pid="$MEDIA_PID $media_start_time"
                    if media_current_pid; then
                        generation=current
                        # Re-read current generation's forwarding receipt and
                        # verify the identical PID again before claiming active.
                        if [ "$generation_state" = preserved ] &&
                           [ "$(media_observed_status)" = state=preserved ] &&
                           media_current_pid && [ "$MEDIA_PID $media_start_time" = "$generation_pid" ]; then
                            activation=active
                        fi
                    elif media_exact_3931_binary "/proc/$MEDIA_PID/exe"; then
                        generation=legacy
                    else
                        generation=previous
                    fi
                fi
            fi ;;
    esac
    generation_deferred=$(media_deferred_reason)
    printf 'installed=%s\ngeneration=%s\nactivation=%s\nstate=%s\ndeferred=%s\n' \
        "$generation_installed" "$generation" "$activation" "$generation_state" "$generation_deferred"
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
    media-generation) media_generation; exit $? ;;
    auto-generation) VWARD_DNS_AUTO_ROLE=1 VWARD_DNS_PILOT_STATE="$STATE/auto" "$0" media-generation; exit $? ;;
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
if ! vward_admission_enter dns-pilot; then
    [ "$RECOVERY" != "$MEDIA_OWNED" ] || media_mark_deferred updater_busy || :
    fail updater_busy
fi
if ! vward_lock_take "$LOCK"; then
    [ "$RECOVERY" != "$MEDIA_OWNED" ] || media_mark_deferred route_change_busy || :
    fail route_change_busy
fi
LOCKED=1
if [ "$RECOVERY" = "$MEDIA_OWNED" ]; then
    private_dir "$MEDIA_RUN" || fail runtime_directory_unverified
    if owned_file "$MEDIA_RUN/reconcile-deferred"; then rm -f "$MEDIA_RUN/reconcile-deferred"; fi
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
