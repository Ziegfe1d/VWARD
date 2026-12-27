#!/bin/sh

set -u

SELF_DIR=$(CDPATH= cd -- "$(dirname -- "$0")" && pwd)
. "$SELF_DIR/vward-update-common.sh"

profile=${1:-default}

[ -z "$VU_ROOT_PREFIX" ] || [ "${VWARD_TEST_FORCE_HEALTH_FAIL:-0}" != 1 ] || exit "$VU_HEALTH_ERROR"

check_path()
{
    path=$1
    mode=${2:-}
    [ -r "$path" ] || vu_die "$VU_HEALTH_ERROR" "Health check failed: missing $path"
    if [ "$mode" = 0755 ]; then
        [ -x "$path" ] || vu_die "$VU_HEALTH_ERROR" "Health check failed: not executable $path"
    fi
    case "$path" in
        *.sh|*/init.d/S*|*/cgi-bin/*.cgi)
            sh -n "$path" >/dev/null 2>&1 ||
                vu_die "$VU_HEALTH_ERROR" "Health check failed: shell syntax $path"
            ;;
        *.json)
            jq -e . "$path" >/dev/null 2>&1 ||
                vu_die "$VU_HEALTH_ERROR" "Health check failed: invalid JSON $path"
            ;;
    esac
}

# The updater holds runtime admission while committing a signed file set;
# starting a DNS handover or forcing a rollback here would be unsafe. Record
# the *actual* scoped generation and the existing forwarding receipt separately
# from installed-file health. An already-broken upstream must not roll back an
# otherwise valid installation. The regular DNS supervisor later reconciles it.
dns_generation_report()
{
    dns_role=$1
    dns_helper=$VU_ROOT_PREFIX/opt/bin/vward-dns-media.sh
    [ -x "$dns_helper" ] || return 1
    dns_output=$(VWARD_ROOT_PREFIX="$VU_ROOT_PREFIX" "$dns_helper" "$dns_role-generation" 2>/dev/null) || return 1
    # Permit only the exact machine-readable fields, never echo arbitrary
    # helper output into logs or certify a contradictory active state.
    printf '%s\n' "$dns_output" | awk -F= '
        NR==1 && NF==2 && $1=="installed" && ($2=="0" || $2=="1") {i=$2;next}
        NR==2 && NF==2 && $1=="generation" && $2~/^(current|legacy|previous|not_required|unverified)$/ {g=$2;next}
        NR==3 && NF==2 && $1=="activation" && $2~/^(active|degraded|not_required)$/ {a=$2;next}
        NR==4 && NF==2 && $1=="state" && $2~/^(off|preserved|recovering|waiting_vpn|waiting_doh|policy_blocked|migration_required|recovery_required|route_unverified|snapshot_changed|resolver_unavailable)$/ {s=$2;next}
        NR==5 && NF==2 && $1=="deferred" && $2~/^(none|route_change_busy|updater_busy|auto_sync_busy)$/ {d=$2;next}
        {bad=1}
        END{
            if(bad||NR!=5||i==""||g==""||a==""||s==""||d=="")exit 1
            if(a=="active"&&(i!="1"||g!="current"||s!="preserved"))exit 1
            if(a=="not_required"&&(g!="not_required"||s!="off"))exit 1
            if((g=="not_required"||s=="off")&&a!="not_required")exit 1
            printf "%s (installed=%s generation=%s state=%s deferred=%s)",a,i,g,s,d
        }'
}

case "$profile" in
    default)
        required="$VU_ROOT_PREFIX/opt/bin/vward-route.sh $VU_ROOT_PREFIX/opt/bin/vward-wan-guard.sh $VU_ROOT_PREFIX/opt/share/vward/console/www/index.html"
        ;;
    updater)
        required="$VU_ROOT_PREFIX/opt/share/vward/updater/current/vward-update.sh"
        ;;
    full)
        required="$VU_ROOT_PREFIX/opt/share/vward/VERSION $VU_ROOT_PREFIX/opt/share/vward/package-map.tsv"
        ;;
    route-engine)
        required="$VU_ROOT_PREFIX/opt/bin/vward-route-engine.sh $VU_ROOT_PREFIX/opt/bin/vward-route-reconciler.sh"
        ;;
    route-tools)
        required="$VU_ROOT_PREFIX/opt/bin/vward-route.sh $VU_ROOT_PREFIX/opt/bin/vward-route-discovery.sh"
        ;;
    tunnel-guard)
        required="$VU_ROOT_PREFIX/opt/bin/vward-tunnel-health.sh $VU_ROOT_PREFIX/opt/bin/vward-tunnel-guard.sh"
        ;;
    wan-guard)
        required="$VU_ROOT_PREFIX/opt/bin/vward-wan-guard.sh $VU_ROOT_PREFIX/opt/bin/vward-wan-recovery.sh"
        ;;
    policy-sync)
        required="$VU_ROOT_PREFIX/opt/bin/vward-policy-audit.sh $VU_ROOT_PREFIX/opt/bin/vward-policy-sync.sh"
        ;;
    wifi-client-guard)
        required="$VU_ROOT_PREFIX/opt/bin/vward-wifi-client-monitor.sh $VU_ROOT_PREFIX/opt/bin/vward-wifi-client-analyze.sh $VU_ROOT_PREFIX/opt/bin/vward-wifi-client-control.sh $VU_ROOT_PREFIX/opt/bin/vward-wifi-client-scheduler.sh"
        ;;
    runtime)
        required="$VU_ROOT_PREFIX/opt/bin/vward-cron-supervisor.sh $VU_ROOT_PREFIX/opt/etc/init.d/S91vward-route-engine"
        ;;
    console)
        required="$VU_ROOT_PREFIX/opt/share/vward/settings-registry.json $VU_ROOT_PREFIX/opt/share/vward/console/www/index.html $VU_ROOT_PREFIX/opt/share/vward/console/www/assets/vward-console.css $VU_ROOT_PREFIX/opt/share/vward/console/www/assets/vward-console.js $VU_ROOT_PREFIX/opt/share/vward/console/www/cgi-bin/api.cgi"
        ;;
    ads-privacy-guard)
        required="$VU_ROOT_PREFIX/opt/bin/vward-ads-privacy-health.sh $VU_ROOT_PREFIX/opt/bin/vward-ads-privacy-scheduler.sh $VU_ROOT_PREFIX/opt/share/vward/ads-privacy-guard/vward-ads-privacy-common.sh $VU_ROOT_PREFIX/opt/share/vward/ads-privacy-guard/source-registry.json"
        ;;
    *) vu_die "$VU_CONFIG_ERROR" "Unknown health profile: $profile" ;;
esac

for path in $required; do
    check_path "$path"
done

if [ "$profile" = full ]; then
    package_map="$VU_ROOT_PREFIX/opt/share/vward/package-map.tsv"
    checked=0
    while IFS="$(printf '\t')" read -r component source target mode extra; do
        case "$component" in ''|'#'*) continue ;; esac
        [ -z "${extra:-}" ] || vu_die "$VU_HEALTH_ERROR" "Health check failed: malformed package map"
        case "$target:$mode" in /opt/*:0644|/opt/*:0755) ;; *)
            vu_die "$VU_HEALTH_ERROR" "Health check failed: unsafe package map entry"
            ;;
        esac
        check_path "$VU_ROOT_PREFIX$target" "$mode"
        checked=$((checked + 1))
    done < "$package_map"
    [ "$checked" -gt 0 ] || vu_die "$VU_HEALTH_ERROR" "Health check failed: empty package map"
    dns_media=$(dns_generation_report media) || dns_media=unverified
    dns_auto=$(dns_generation_report auto) || dns_auto=unverified
    dns_level=INFO
    case "$dns_media" in active\ *|not_required\ *) ;; *) dns_level=WARN ;; esac
    case "$dns_auto" in active\ *|not_required\ *) ;; *) dns_level=WARN ;; esac
    vu_log "$dns_level" "Scoped DNS activation: media=$dns_media; auto=$dns_auto"
fi

if [ -z "$VU_ROOT_PREFIX" ]; then
    command -v ndmc >/dev/null 2>&1 || vu_die "$VU_HEALTH_ERROR" "ndmc is unavailable"
    ndmc -c "show version" >/dev/null 2>&1 || vu_die "$VU_HEALTH_ERROR" "Keenetic control plane is unavailable"

    if [ "$profile" = updater ] || [ "$profile" = full ]; then
        updater_status=$("$VU_ROOT_PREFIX/opt/share/vward/updater/current/vward-update.sh" --status 2>/dev/null || true)
        printf '%s\n' "$updater_status" | grep -Eq '^phase=(IDLE|AVAILABLE|VERIFYING|COMMITTED|ROLLED_BACK)$' ||
            vu_die "$VU_HEALTH_ERROR" "VWARD Update Engine status check failed"
    fi

    # A component disabled from the Panel keeps its files but does not run.
    if { [ "$profile" = ads-privacy-guard ] ||
         { [ "$profile" = full ] && [ -r /opt/etc/vward/ads-privacy-guard/ads-privacy-guard.conf ]; }; } &&
       [ ! -e "${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}/ads-privacy-guard.disabled" ] &&
       [ ! -e "${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}/vward.off" ]; then
        /opt/bin/vward-ads-privacy-health.sh >/dev/null 2>&1 ||
            vu_die "$VU_HEALTH_ERROR" "Ads & Privacy Guard functional health check failed"
    fi

    if [ "$profile" = console ] || [ "$profile" = full ]; then
        VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
        [ -r "$VWARD_PROFILE_LIB" ] || vu_die "$VU_HEALTH_ERROR" "device profile library is unavailable"
        . "$VWARD_PROFILE_LIB"
        if ! vward_profile_load; then
            # This is not a downgrade of a broken full installation. Only
            # a root-owned explicit fresh setup with positive zero inventory
            # and complete unchanged native dependency frames is eligible.
            command -v vward_setup_values >/dev/null 2>&1 &&
                command -v vward_setup_native_clear >/dev/null 2>&1 ||
                vu_die "$VU_HEALTH_ERROR" "device profile is incomplete"
            _vh_setup=$(vward_setup_values) && vward_setup_native_clear ||
                vu_die "$VU_HEALTH_ERROR" "setup network/dependencies unverified"
            set -- $_vh_setup
            [ "$#" = 4 ] || vu_die "$VU_HEALTH_ERROR" "setup listener values unverified"
            VWARD_LAN_ADDRESS=$1 VWARD_CONSOLE_PORT=$2
            vu_log INFO "Fresh setup: panel check only; VPN routing and filter activation not certified"
        fi
        console_pid=$(cat /opt/var/run/vward-console-lighttpd.pid 2>/dev/null || true)
        [ -n "$console_pid" ] && kill -0 "$console_pid" 2>/dev/null ||
            vu_die "$VU_HEALTH_ERROR" "VWARD Panel service is unavailable"

        # Right after a restart the Panel may need a few seconds: retry before failing.
        console_try=0
        while :; do
            console_ping_rc=0
            console_ping_start=$(date +%s)
            console_ping=$(/opt/bin/curl --fail --silent --show-error \
                --connect-timeout 2 --max-time 5 \
                "http://$VWARD_LAN_ADDRESS:$VWARD_CONSOLE_PORT/cgi-bin/api.cgi?action=ping" 2>/dev/null) || console_ping_rc=$?
            [ "$console_ping_rc" = 0 ] && printf '%s\n' "$console_ping" | /opt/bin/jq -e \
                '.ok == true and .service == "vward-console"' >/dev/null 2>&1 && break
            console_try=$((console_try + 1))
            console_ping_elapsed=$(( $(date +%s) - console_ping_start ))
            console_ping_reason=transport
            [ "$console_ping_rc" != 0 ] || console_ping_reason=invalid_response
            vu_log WARN "Panel API health retry=$console_try rc=$console_ping_rc reason=$console_ping_reason elapsed_seconds=$console_ping_elapsed"
            [ "$console_try" -lt "${VU_CONSOLE_PING_TRIES:-4}" ] ||
                vu_die "$VU_HEALTH_ERROR" "VWARD Panel API health check failed"
            sleep "${VU_CONSOLE_PING_PAUSE:-5}"
        done
    fi
fi

vu_log INFO "Health profile $profile passed"
exit "$VU_OK"
