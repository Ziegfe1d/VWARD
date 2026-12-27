#!/bin/sh
# VWARD Panel configuration writer.
#
# The only path through which the Panel changes persistent settings.  Every
# operation validates its input against a fixed allowlist, backs the target up,
# writes atomically, verifies the result and records one audit line.  Router
# configuration (FQDN groups) is changed under the shared route change lock and
# rolled back when Keenetic rejects the command or the result does not verify.
#
# Output: "result=changed|unchanged" on success, "error=<code>" on failure.
PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Who acts: the owner through the Panel, unless an agent calling this helper said who it is.
VWARD_ACTOR=${VWARD_ACTOR:-panel-owner}
export VWARD_ACTOR

ETC=${VWARD_CONSOLE_ETC:-/opt/etc/vward}
ROUTE_STATE=${VWARD_ROUTE_STATE:-/opt/var/lib/vward/route-engine}
BACKUP_DIR=${VWARD_CONSOLE_BACKUP_DIR:-/opt/var/backups/vward/console-config}
AUDIT_LOG=${VWARD_CONSOLE_AUDIT_LOG:-/opt/var/log/vward/console-audit.log}
CHANGE_LOCK=${VWARD_ROUTE_CHANGE_LOCK:-/tmp/vward-route-change.lock}
NDMC=${VWARD_NDMC:-ndmc}
BACKUP_KEEP=20
ADAPTIVE_GROUP=AdaptiveAuto

FORCE_FILE="$ETC/route-engine/force-vpn.conf"
CATEGORY_FILE="$ETC/route-engine/categories.tsv"
TUNNEL_GUARD_FLAG="$ETC/tunnel-guard.disabled"
TUNNEL_FALLBACK_FLAG="$ETC/tunnel-fallback.disabled"
TUNNEL_RETURN_FLAG="$ETC/tunnel-return.disabled"
TUNNEL_AUTO_CONF="$ETC/tunnel-auto.conf"
LISTS_CONF="$ETC/route-engine/domain-lists.conf"
JOURNAL_CONF=${VWARD_JOURNAL_CONF:-$ETC/journal.conf}
LISTS_STATE="$ETC/route-engine/domain-lists"
WAN_GUARD_FLAG="$ETC/wan-guard.disabled"
ADAPTIVE_FLAG="$ETC/route-engine/adaptive.disabled"
ADAPTIVE_PER_DOMAIN="$ETC/route-engine/adaptive-per-domain.on"
ADAPTIVE_ADS_FLAG="$ETC/route-engine/ads.sandbox"
# «Вкл» (fix.39.5, owner 17.11.2026): adverts and counters are not sent to the VPN (the core reads it).
ADAPTIVE_ADS_ON="$ETC/route-engine/ads.on"
# «Обход блокировки по имени» (16.11.2026): the sandbox is on unless this file exists.
ADAPTIVE_DNSBLOCK_OFF="$ETC/route-engine/dnsblock.off"
ADAPTIVE_DNS_AUTO_OFF="$ETC/route-engine/dns-auto.off"
CLASSIFIER_FILE="$ETC/route-engine/domain-classifier.conf"
IP_EXCLUDED=${VWARD_POLICY_EXCLUDED:-$ETC/policy-sync/excluded.categories}
AUTH_CONF=${VWARD_CONSOLE_AUTH_CONF:-$ETC/console/auth.conf}
WIFI_FILE=${VWARD_WIFI_CLIENT_GUARD_CONF:-$ETC/wifi-client-guard.conf}
WAN_PARAM_FILE=${VWARD_WAN_GUARD_CONF:-$ETC/wan-guard.conf}
UPDATE_FILE=${VWARD_UPDATE_CONFIG:-$ETC/update.conf}
POLICY_STATE=${VWARD_POLICY_STATE:-/opt/var/lib/vward/policy-sync}
TUNNEL_GUARD_STATE=${VWARD_TUNNEL_GUARD_STATE:-/opt/var/lib/vward/tunnel-guard/state}
TUNNEL_HEALTH_STATE=${VWARD_TUNNEL_HEALTH_STATE:-/tmp/vward-tunnel-health/state}
ROUTE_ENGINE_INIT=${VWARD_ROUTE_ENGINE_INIT:-/opt/etc/init.d/S91vward-route-engine}
POLICY_SYNC_BIN=${VWARD_POLICY_SYNC_BIN:-/opt/bin/vward-policy-sync.sh}
COMPONENT_REGISTRY=${VWARD_COMPONENT_REGISTRY:-/opt/share/vward/updater/current/component-registry.json}
COMPONENT_STATE=${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}
JQ=${JQ:-jq}
# VWARD's own tunnel engine (AmneziaWG 3.x the firmware cannot): tunnels it holds.
AWG_ENGINE=${VWARD_AWG_ENGINE_BIN:-/opt/bin/vward-awg-engine.sh}
AWG_TUNNELS=${VWARD_AWG_ETC:-/opt/etc/vward/awg-engine}/tunnels.tsv
# VLESS servers (Xray on a Keenetic «OpkgTun» connection, like the AmneziaWG engine).
VLESS_ENGINE=${VWARD_VLESS_ENGINE_BIN:-/opt/bin/vward-vless-engine.sh}
VLESS_TUNNELS=${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}/tunnels.tsv
PERSIST="$ROUTE_STATE/adaptive-persist.txt"
ADAPTIVE="$ROUTE_STATE/adaptive-domains.txt"
REFRESH_TS="$ROUTE_STATE/groups-refresh"

LOCKED=0
POLICY_LOCKED=0
RUNCFG=
TMPFILE=
JOURNAL=
DEVCONF_ORIG=
DEVCONF_EXISTED=
FIRST_DIR=
FIRST_DEV=
TXN=0
SV_TXN=0
SV_DIR=
AI_DIR=
AI_TXN=0
AI_CHILD_SLOT=
SD_RECOVERY_DIR=
LD_TXN=0
LD_DIR=
# The download of the official AdGuard Home build (ext-agh-official).
AO_TMP=
# An uploaded .conf holds the private key: it goes away with the helper.
CONF_FILE=
# The request body of ndm_secret while it is sent.
NS_FILE=

# The tunnel and mask of an «ip route» line: Keenetic writes a one-address route without its mask
# («ip route 1.2.3.4 OpkgTun2 auto»); read with $5 it belonged to no tunnel (a Viva 2026-10-12).
ROUTE_AWK='function rdev() {return $4 ~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$/ ? $5 : $4}
function rmask() {return $4 ~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$/ ? $4 : "255.255.255.255"}'

# An engine's reason= line (the refused Keenetic command and its answer) goes on to the
# Panel; it replaces any refusal of our own, so die does not add a second one.
relay_reason() {
    RELAY_REASON=$(printf '%s\n' "$1" | grep '^reason=' | tail -n 1 | cut -c8-)
    [ -z "$RELAY_REASON" ] || printf 'reason=%s\n' "$RELAY_REASON"
    NDM_CMD=
}

# A rejected router command leaves the router's own reply (one line, no quotes or
# control characters) on a reason= line just before the error line.
die() {
    # The command Keenetic refused (never a key: those go through ndm_secret) and its answer.
    # A DoH address carries its owner's token: only its host is shown (Smart DNS lines).
    die_r=
    [ "$1" != router_rejected ] || [ -z "${NDM_CMD:-}" ] ||
        die_r="$(printf '%s' "$NDM_CMD" | sed 's#\(https://[^/ ]*\)/[^ ]*#\1/…#g' | cut -c1-120): ${NDM_REPLY:-no answer}"
    [ -z "$die_r" ] || printf 'reason=%s\n' "$die_r"
    # The journal keeps every refusal with the router's answer (fix.30: a failed tunnel
    # creation left only «rc=1»).
    die_r=${die_r:-${RELAY_REASON:-}}
    die_target=
    case "${OP:-}:${ARG1:-}" in
        service:on|service:off|service:tunnel|service:reference)
            case "${ARG2:-}" in
                ''|[!a-z0-9]*|*[!a-z0-9.@_-]*) ;;
                *) [ "${#ARG2}" -gt 63 ] || die_target=" $ARG2" ;;
            esac ;;
    esac
    audit "${OP:-helper} ${ARG1:-}$die_target error=$1${die_r:+ reason=$die_r}"
    printf 'error=%s\n' "$1"; exit "${2:-1}"
}

cleanup() {
    # Never use the legacy temporary undo journal for a first setup. Native
    # state may already have been saved or a reply lost; keep its private
    # durable checkpoint when exact compensation cannot be proved.
    if [ -n "$FIRST_DIR" ]; then
        if ! first_add_abort; then
            audit "first tunnel recovery pending"
            printf 'error=first_tunnel_recovery_required\n'
        fi
    fi
    if [ "$LD_TXN" = 1 ]; then
        LD_TXN=0
        if ! list_dns_rollback; then
            audit "list DNS rollback unverified"
            printf 'recovery=%s\nerror=rollback_incomplete\n' "$LD_DIR"
        fi
    fi
    if [ "$SV_TXN" = 1 ]; then
        SV_TXN=0
        if ! service_txn_rollback; then
            audit "service rollback incomplete recovery=$SV_DIR"
            printf 'error=rollback_incomplete\nrecovery=%s\n' "$SV_DIR"
        fi
    fi
    if [ "$AI_TXN" = 1 ]; then
        # Only an exact original scope proves a failed composite move undone.
        # Otherwise keep the intent/checkpoint across TERM, lost reply and reboot.
        if [ ! -f "$AI_DIR/inflight" ] && ! ai_writers_live && ai_scope > "$AI_DIR/current" && cmp -s "$AI_DIR/before" "$AI_DIR/current"; then
            rm -f "$AI_DIR/pending"
        fi
    fi
    sd_rollback_bad=0
    if [ "$TXN" = 1 ]; then
        TXN=0
        tunnel_undo || { sd_rollback_bad=1; audit "tunnel rollback incomplete"; printf 'error=rollback_incomplete\n'; }
        # Smart DNS may already have saved the removal before a local write failed.
        if [ "${SD_TRANSACTION:-0}" = 1 ] && [ -s "$JOURNAL" ]; then
            save_router || { sd_rollback_bad=1; audit "smartdns rollback save incomplete"; printf 'error=rollback_incomplete\n'; }
        fi
    fi
    # An API outage cannot be repaired synchronously. Keep the exact undo pairs
    # on persistent storage for owner-directed recovery, never in the public log.
    if [ -n "$SD_RECOVERY_DIR" ]; then
        if [ "$sd_rollback_bad" = 0 ] && [ -e "$SD_RECOVERY_DIR/restore.inexact" ]; then
            sd_rollback_bad=1
            audit "smartdns rollback inexact (AdGuard Home changed meanwhile)"
        fi
        if [ "$sd_rollback_bad" = 1 ]; then
            audit "smartdns rollback recovery=$SD_RECOVERY_DIR/pairs.tsv"
            printf 'recovery=%s/pairs.tsv\n' "$SD_RECOVERY_DIR"
        else
            rm -rf "${SD_RECOVERY_DIR:?}"
        fi
    fi
    [ -z "$TMPFILE" ] || rm -f "$TMPFILE"
    [ -z "$CONF_FILE" ] || rm -f "$CONF_FILE" "$CONF_FILE.raw"
    [ -z "$NS_FILE" ] || rm -f "$NS_FILE"
    [ -z "$TMPFILE" ] || rm -f "$TMPFILE.raw"
    [ -z "$RUNCFG" ] || rm -f "$RUNCFG" "$RUNCFG.domains" "$RUNCFG.identity"
    [ -z "$JOURNAL" ] || rm -f "$JOURNAL.failed" "$JOURNAL.owned" "$JOURNAL.still"
    [ -z "$JOURNAL" ] || rm -f "$JOURNAL" "$JOURNAL.moves" "$JOURNAL.adds" "$JOURNAL.dels" "$JOURNAL.nets" "$JOURNAL.doh" "$JOURNAL.agh" "$JOURNAL.agh.inc" "$JOURNAL.agh.undo"
    [ -z "$JOURNAL" ] || rm -rf "$JOURNAL.saved"
    [ -z "$DEVCONF_ORIG" ] || rm -f "$DEVCONF_ORIG"
    case "${SD_TMPCONF:-}" in /tmp/vward-console-sdconf.*) rm -f "$SD_TMPCONF" "$SD_TMPCONF.all" ;; esac
    [ "$POLICY_LOCKED" != 1 ] || rm -rf "$POLICY_STATE/lock"
    [ "$LOCKED" != 1 ] || vward_lock_release "$CHANGE_LOCK"
    [ "$EDIT_LOCKED" != 1 ] || vward_lock_release "$EDIT_LOCK"
    [ "${SETTINGS_LOCKED:-0}" != 1 ] || vward_lock_release "$SETTINGS_LOCK"
    [ -z "$AI_CHILD_SLOT" ] || rm -f "$AI_CHILD_SLOT"
    [ -z "$AO_TMP" ] || rm -rf "${AO_TMP:?}"
    [ "$EXT_LOCKED" != 1 ] || rm -rf "${EXT_STATE:?}/lock"
    [ -z "${AGH_PLANNED:-}" ] || "$DNS_GUARD" planned-done >/dev/null 2>&1 || :
    # A component operation that failed: its own steps undone, the mark and the lock go.
    if [ "${COMP_LOCKED:-0}" = 1 ]; then comp_undo; rm -f "$COMP_PENDING"; vward_lock_release "$COMP_LOCK"; fi
    # The owner's AdGuard Home login the Panel handed over: gone with the operation that used it.
    [ "${OP:-}" != agh-component ] || case "${VWARD_AGH_CRED_FILE:-}" in /tmp/vward-agh-cred.*) rm -f "$VWARD_AGH_CRED_FILE" ;; esac
    command -v vward_admission_leave >/dev/null 2>&1 && vward_admission_leave 2>/dev/null
    return 0
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

audit() {
    mkdir -p "$(dirname "$AUDIT_LOG")" 2>/dev/null
    # An agent can include its requester in VWARD_ACTOR. Keep just the known role.
    audit_actor=${VWARD_ACTOR%% *}
    case "$audit_actor" in
        panel-owner|components-agent|network-agent|maintenance-agent|realtime-agent|vward-off) ;;
        *) audit_actor=unknown ;;
    esac
    printf '%s|CONSOLE_CONFIG|%s|actor=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$*" "$audit_actor" >> "$AUDIT_LOG" 2>/dev/null
    return 0
}

# A change done (a background job finishes after its request) drops the Panel's short cache
# of the router's answers, so the next page shows the router as it is now.
# The routing core (Go, owner 11.11.2026) writes the owner's lists for the Panel when it is
# installed: the whole change as ONE batch, proven by a read and compensated by the core itself.
# Without it, or with route-engine/core.panel.off, the shell writes them as before.
CORE_BIN=${VWARD_CORE_BIN:-/opt/share/vward/core/vward-core}
CORE_PANEL_OFF=${VWARD_CORE_PANEL_OFF:-$ETC/route-engine/core.panel.off}
CORE_JOURNAL=${VWARD_CORE_JOURNAL:-/opt/var/lib/vward/core-journal}
SV_BOOTSTRAP_PREFIX=
# core_list ARGS (vward-core list ...): 0 changed, 1 unchanged, 2 not used (the shell writes);
# anything else ends the operation with the core's reason.
core_list() {
    [ -x "$CORE_BIN" ] && [ ! -e "$CORE_PANEL_OFF" ] || return 2
    cl_out=$("$CORE_BIN" list --journal "$CORE_JOURNAL" "$@" 2>&1)
    cl_res=$(printf '%s\n' "$cl_out" | sed -n 's/^RESULT=//p' | head -n 1)
    # An earlier operation left open (a lost answer, a partial batch): the core's own check reads
    # the router and closes it by evidence (it never writes to Keenetic); then this one again.
    # The owner did it by hand in SSH (vward-core recover, Viva 12.11.2026).
    if [ "$cl_res" = blocked ] || [ "$cl_res" = unknown ]; then
        cl_rec=$("$CORE_BIN" recover --journal "$CORE_JOURNAL" --yes 2>&1)
        audit "core recover after $cl_res: $(printf '%s\n' "$cl_rec" | sed -n 's/^RECOVER=//p' | head -n 1)"
        if printf '%s\n' "$cl_rec" | grep -qx 'RECOVER=OK'; then
            if [ "$cl_res" = unknown ]; then
                # The batch of this very operation: recovery says whether it was applied.
                printf '%s\n' "$cl_rec" | grep -q 'now=done' && return 0
                die router_rejected
            fi
            cl_out=$("$CORE_BIN" list --journal "$CORE_JOURNAL" "$@" 2>&1)
            cl_res=$(printf '%s\n' "$cl_out" | sed -n 's/^RESULT=//p' | head -n 1)
        fi
    fi
    RELAY_REASON=$(printf '%s\n' "$cl_out" | sed -n 's/^WHY=//p' | head -n 1 | cut -c1-200)
    case "$cl_res" in
        changed) return 0 ;;
        unchanged) return 1 ;;
        refused) die core_refused ;;
        blocked) die core_journal_blocked ;;
        unknown) die verification_failed ;;
        failed) die router_rejected ;;
    esac
    RELAY_REASON=$(printf '%s' "$cl_out" | tail -n 2 | tr '\n' ' ' | cut -c1-200)
    die core_failed
}

done_ok() {
    if [ "$2" = changed ] && [ "$OP" != journal ] && [ "$OP" != smartdns-store ]; then
        rm -rf "${VWARD_CONSOLE_CACHE_DIR:-/tmp/vward-console-cache}" "${VWARD_KCACHE:-${VWARD_ROOT_PREFIX:-}/tmp/vward-keenetic}/running-config" 2>/dev/null
    fi
    audit "$1 result=$2"; printf 'result=%s\n' "$2"; exit 0
}

valid_domain() {
    printf '%s\n' "$1" | awk 'length($0)<4||length($0)>253||index($0,".")==0{exit 1}
        {n=split($0,a,".");if(a[n]!~/^[a-z][a-z0-9-]*[a-z0-9]$/)exit 1
         for(i=1;i<=n;i++)if(length(a[i])<1||length(a[i])>63||a[i]!~/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/)exit 1;exit 0}'
}

valid_int_range() {
    case "$1" in '') return 1 ;; -) return 1 ;; esac
    case "${1#-}" in *[!0-9]*|'') return 1 ;; 0?*) return 1 ;; esac
    [ "${#1}" -le 7 ] || return 1
    [ "$1" -ge "$2" ] && [ "$1" -le "$3" ]
}

# ---------- Files ----------

backup_file() {
    [ -f "$1" ] || return 0
    mkdir -p "$BACKUP_DIR" || return 1
    base=$(basename "$1")
    # Return state and DNS proof share a basename. Two backups within one
    # process/second must preserve BOTH originals, including a private0400 one.
    backup_leaf=$(umask 077;mktemp "$BACKUP_DIR/$base.$(date '+%Y%m%d-%H%M%S').$$.XXXXXX") || return 1
    if ! cp -p "$1" "$backup_leaf"; then rm -f "$backup_leaf";return 1;fi
    ls -1t "$BACKUP_DIR/$base".* 2>/dev/null | tail -n +$((BACKUP_KEEP + 1)) | while IFS= read -r old; do rm -f "$old"; done
    return 0
}

# install_tmp TARGET DEFAULT_MODE: atomically replace TARGET with $TMPFILE,
# keeping the mode of the existing file.
install_tmp() {
    mode=$2
    # Keenetic's BusyBox stat has no -c, so the mode comes from ls.
    [ -f "$1" ] && mode=$(ls -ln "$1" 2>/dev/null | awk '{m=0; for (i=2;i<=10;i++) m=m*2+(substr($1,i,1)!="-"); printf "%o\n", m}')
    [ -n "$mode" ] || mode=$2
    chmod "$mode" "$TMPFILE" && mv "$TMPFILE" "$1" || return 1
    TMPFILE=
}

new_tmp() {
    mkdir -p "$(dirname "$1")" || return 1
    TMPFILE=$(mktemp "$1.console.XXXXXX" 2>/dev/null) || { TMPFILE=; return 1; }
}

# set_kv FILE KEY VALUE DEFAULT_MODE: replace or append KEY=VALUE.
set_kv() {
    if [ -f "$1" ] && [ "$(awk -F= -v k="$2" '$1==k{print substr($0,index($0,"=")+1);exit}' "$1")" = "$3" ] &&
       grep -q "^$2=" "$1"; then
        return 3
    fi
    backup_file "$1" || die backup_failed
    new_tmp "$1" || die write_failed
    if [ -f "$1" ]; then
        awk -F= -v k="$2" -v v="$3" '$1==k{if(!s)print k "=" v;s=1;next}{print}END{if(!s)print k "=" v}' "$1" > "$TMPFILE"
    else
        printf '%s=%s\n' "$2" "$3" > "$TMPFILE"
    fi || die write_failed
    install_tmp "$1" "$4" || die write_failed
    [ "$(awk -F= -v k="$2" '$1==k{print substr($0,index($0,"=")+1);exit}' "$1")" = "$3" ] || die verification_failed
}

# Panel alias only: no Keenetic DNS, firewall or proxy commands.
panel_setting() { awk -F= -v k="$1" '$1==k {value=substr($0,index($0,"=")+1)} END {print value}' "$AUTH_CONF" 2>/dev/null; }
op_console_keendns() {
    pk_name=$1; pk_proxy=$2
    # Optional UI compare-and-set: this runs inside SETTINGS_LOCK. CLI callers
    # without the expected epoch keep the established behavior.
    if [ "${VWARD_KEENDNS_EXPECT_EPOCH+x}" = x ]; then
        pk_expected=$VWARD_KEENDNS_EXPECT_EPOCH
        pk_now=$(panel_setting KEENDNS_EPOCH)
        [ -n "$pk_now" ] || pk_now=0
        case "$pk_now:$pk_expected" in *[!0-9:]*) die keendns_conflict 75 ;; esac
        case "$pk_now" in 0[0-9]*) die keendns_conflict 75 ;; esac
        [ -n "$pk_expected" ] && [ "${#pk_now}" -le 9 ] && [ "$pk_now" = "$pk_expected" ] ||
            die keendns_conflict 75
        [ "$(panel_setting AUTH_ENABLED)" = 1 ] || die local_auth_required
        if [ "$pk_name" != off ] && [ "$(panel_setting KEENDNS_PROXY)" = loopback ]; then
            die keendns_conflict 75
        fi
    fi
    if [ "$pk_name" = off ]; then
        [ -z "$pk_proxy" ] || die usage 64
        pk_name=; pk_proxy=
    else
        valid_domain "$pk_name" || die invalid_domain 64
        case "$pk_name" in
            *.*.keenetic.pro|*.*.keenetic.link|*.*.keenetic.name|*.*.keenetic.io|*.*.netcraze.pro|*.*.netcraze.link|*.*.netcraze.io) ;;
            *) die invalid_domain 64 ;;
        esac
        case "$pk_proxy" in tls) pk_proxy= ;; loopback) ;; *) die invalid_value 64 ;; esac
        [ "$(panel_setting AUTH_ENABLED)" = 1 ] || die local_auth_required
    fi
    if [ "$(panel_setting KEENDNS_HOST)" = "$pk_name" ] && [ "$(panel_setting KEENDNS_PROXY)" = "$pk_proxy" ]; then
        done_ok console-keendns unchanged
    fi
    [ ! -L "$AUTH_CONF" ] || die write_failed
    pk_epoch=$(panel_setting KEENDNS_EPOCH)
    case "$pk_epoch" in ''|*[!0-9]*|0[0-9]*) pk_epoch=0 ;; esac
    [ "${#pk_epoch}" -le 9 ] || die verification_failed
    pk_epoch=$((pk_epoch + 1))
    backup_file "$AUTH_CONF" && new_tmp "$AUTH_CONF" || die write_failed
    {
        if [ -f "$AUTH_CONF" ]; then
            awk -F= '$1!="KEENDNS_HOST" && $1!="KEENDNS_PROXY" && $1!="KEENDNS_EPOCH"' "$AUTH_CONF" || die write_failed
        fi
        printf 'KEENDNS_HOST=%s\nKEENDNS_PROXY=%s\nKEENDNS_EPOCH=%s\n' "$pk_name" "$pk_proxy" "$pk_epoch"
    } > "$TMPFILE" || die write_failed
    chmod 0600 "$TMPFILE" && mv -f "$TMPFILE" "$AUTH_CONF" || die write_failed
    TMPFILE=
    [ "$(panel_setting KEENDNS_HOST)" = "$pk_name" ] &&
        [ "$(panel_setting KEENDNS_PROXY)" = "$pk_proxy" ] &&
        [ "$(panel_setting KEENDNS_EPOCH)" = "$pk_epoch" ] || die verification_failed
    done_ok console-keendns changed
}

# ---------- Router configuration ----------

# Same shared election as runtime take/sweep. No dead-owner observation is
# carried across another contender's acquisition; ownerless locks stay unknown.
dir_lock() {
    dl_n=0
    while ! vward_lock_take "$1"; do
        dl_n=$((dl_n+1))
        [ "$dl_n" -lt 10 ] || return 1
        sleep 1
    done
}

# Persistent AGH undo is unresolved evidence, including an empty reservation
# left by SIGKILL. Never start a second routing/DNS mutation over that evidence.
routing_recovery_check() {
    _fr_conf=${VWARD_DEVICE_CONFIG:-$ETC/device.conf}
    [ ! -e "${_fr_conf%/*}/first-tunnel.pending" ] && [ ! -L "${_fr_conf%/*}/first-tunnel.pending" ] ||
        die first_tunnel_recovery_required 75

    if [ -L "$BACKUP_DIR-recovery" ] ||
       { [ -e "$BACKUP_DIR-recovery" ] && [ ! -d "$BACKUP_DIR-recovery" ]; }; then
        die routing_recovery_required 75
    fi
    if [ -d "$BACKUP_DIR-recovery" ]; then
        [ -r "$BACKUP_DIR-recovery" ] && [ -x "$BACKUP_DIR-recovery" ] || die routing_recovery_required 75
        for rr_dir in "$BACKUP_DIR-recovery"/smartdns.*; do
            [ ! -e "$rr_dir" ] && [ ! -L "$rr_dir" ] || die routing_recovery_required 75
        done
    fi
}

change_lock() {
    dir_lock "$CHANGE_LOCK" || die route_change_busy 75
    LOCKED=1
    _fp_pending=${VWARD_DEVICE_CONFIG:-$ETC/device.conf}
    [ ! -e "${_fp_pending%/*}/first-tunnel.pending" ] && [ ! -L "${_fp_pending%/*}/first-tunnel.pending" ] ||
        die first_tunnel_recovery_required 75
    [ ! -e "${_fp_pending%/*}/first-tunnel.paused" ] && [ ! -L "${_fp_pending%/*}/first-tunnel.paused" ] || die vpn_waiting 75
    routing_recovery_check
    # Core imports may have reached running-config without a proven save.
    # Do not let a shell fallback write over an unresolved import.
    for pi_open in "$CORE_JOURNAL"/portable-import-*/pending; do
        [ -e "$pi_open" ] || [ -L "$pi_open" ] || continue
        pi_dir=${pi_open%/pending}
        [ ! -e "$pi_dir/unknown" ] && [ ! -L "$pi_dir/unknown" ] ||
            die core_journal_blocked 75
        if [ -f "$pi_dir/done" ] && [ ! -L "$pi_dir/done" ] &&
            "$JQ" -e '.state == "done" and .saved == true' "$pi_dir/done" >/dev/null 2>&1; then continue; fi
        if [ -f "$pi_dir/failed" ] && [ ! -L "$pi_dir/failed" ] &&
            "$JQ" -e '.state == "failed"' "$pi_dir/failed" >/dev/null 2>&1; then continue; fi
        die core_journal_blocked 75
    done
    # A staged service bootstrap has its own durable native save journal.
    # Only the exact repeated explicit service request may resume it.
    for sb_open in "$CORE_JOURNAL"/service-bootstrap-*/pending; do
        [ -e "$sb_open" ] || [ -L "$sb_open" ] || continue
        sb_dir=${sb_open%/pending}
        if [ -f "$sb_dir/done" ] && [ ! -L "$sb_dir/done" ] &&
            "$JQ" -e '.state == "done" and .saved == true' "$sb_dir/done" >/dev/null 2>&1; then continue; fi
        case "${sb_dir##*/}" in
            "$SV_BOOTSTRAP_PREFIX"*) [ -n "$SV_BOOTSTRAP_PREFIX" ] || die core_journal_blocked 75 ;;
            *) die core_journal_blocked 75 ;;
        esac
    done
    _crg_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    if [ -e "$_crg_root" ] || [ -L "$_crg_root" ]; then routing_operation_check;fi
    doh_selected_route_guard
}

# This routine is called after CHANGE acquisition. It protects the owner's
# explicit saved selection (even if its DNS health is down), not a status
# receipt or a name-based inference about an unrelated manual group.
doh_selected_scope_image() (
    # Called only for a verified registry ID with a saved selected endpoint.
    # No parity establishment or shared cache fallback in this write path.
    ds_dir=$(umask 077; mktemp -d /tmp/vward-doh-scope.XXXXXX) || return 75
    trap 'rm -rf "${ds_dir:?}"' EXIT
    ds_reg=$(sha256sum < "$SERVICES_STATE") &&
        [ "$2" = "$(vward_doh_registry_service "$SERVICES_STATE" "$3")" ] || return 75
    if ! command -v vward_keenetic_part >/dev/null 2>&1; then
        ds_lib=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
        if [ -f "$ds_lib" ] && [ ! -L "$ds_lib" ] && [ -O "$ds_lib" ]; then
            case "$(LC_ALL=C ls -ld "$ds_lib" | cut -c1-10)" in -rw-------|-r--------|-rw-r--r--|-r--r--r--|-rwx------|-r-x------|-rwxr-xr-x|-r-xr-xr-x) . "$ds_lib" || return 75;; *) return 75;; esac
        fi
    fi
    if command -v vward_keenetic_part >/dev/null 2>&1 &&
       vward_keenetic_part groups verified-strict > "$ds_dir/current" 2>/dev/null; then
        [ -s "$ds_dir/current" ] || return 75
    else
        # A single bounded full read; the real Viva may need more than four
        # seconds. Unknown or truncated reads must NOT grant write admission.
        (ulimit -f 1024 && timeout -s KILL 15 "$NDMC" -c 'show running-config') > "$ds_dir/raw" 2>"$ds_dir/err" || return 75
        [ ! -s "$ds_dir/err" ] && [ "$(wc -c < "$ds_dir/raw")" -lt 524288 ] || return 75
        sed 's/\r$//' "$ds_dir/raw" > "$ds_dir/current" || return 75
        config_snapshot_valid "$ds_dir/current" || return 75
        awk '
          length($0)>8192||NR>16384{bad=1}
          /^! [$][$][$] Model: / {model++}
          /^system([[:space:]]|$)/ {sys++}
          /^interface[[:space:]]/ {iface++}
          NF{last=$0; low=tolower($0)}
          low~/^[[:space:]]*(([a-z0-9_]+::)+[a-z0-9_]+[[:space:]]+(error|warning|failed)|error:|unknown command|access denied|--more--|[.][.][.])/ {bad=1}
          END{exit !(model==1 && sys==1 && iface>0 && last=="!" && !bad)}
        ' "$ds_dir/current" || return 75
    fi
    [ "$1" = "$(dint_context && dint_show)" ] &&
        [ "$ds_reg" = "$(sha256sum < "$SERVICES_STATE")" ] &&
        [ "$2" = "$(vward_doh_registry_service "$SERVICES_STATE" "$3")" ] || return 75
    vward_doh_selected_group_image "$1" "$2" "$3" "$ds_dir/current"
)

doh_selected_service_guard() {
    ds_presence=0
    vward_doh_intent_presence "$ETC/doh-service-intents.private" "$1" || ds_presence=$?
    case "$ds_presence" in 1) return 0;; 0) ;; *) die scope_unverified 75;; esac
    ds_json=$(dint_context && dint_show) || die scope_unverified 75
    vward_doh_selected_service "$ds_json" "$1" || die scope_unverified 75
    die list_dns_active 75
}

doh_selected_route_guard() {
    [ -e "$ETC/doh-service-intents.private" ] || [ -L "$ETC/doh-service-intents.private" ] || return 0
    case "${OP:-}" in
      service) doh_selected_service_guard "${ARG2:-}"; return 0 ;;
      domain-list|domain-list-watch|list-mode|list-adopt) ds_groups=${ARG1:-} ;;
      list-domain) ds_groups=${ARG2:-} ;;
      list) case "${ARG1:-}" in move|merge) ds_groups="${ARG2:-} ${ARG3:-}" ;; clear|delete) ds_groups=${ARG2:-} ;; *) return 0 ;; esac ;;
      *) return 0 ;;
    esac
    for ds_group in $ds_groups; do
        valid_group "$ds_group" || continue
        ds_reg_rc=0
        ds_id=$(vward_doh_registry_service "$SERVICES_STATE" "$ds_group") || ds_reg_rc=$?
        case "$ds_reg_rc" in 1) continue;; 0) ;; *) die scope_unverified 75;; esac
        ds_presence=0
        vward_doh_intent_presence "$ETC/doh-service-intents.private" "$ds_id" || ds_presence=$?
        case "$ds_presence" in 1) continue;; 0) ;; *) die scope_unverified 75;; esac
        ds_json=$(dint_context && dint_show) || die scope_unverified 75
        vward_doh_selected_service "$ds_json" "$ds_id" || die scope_unverified 75
        ds_rc=0
        doh_selected_scope_image "$ds_json" "$ds_id" "$ds_group" || ds_rc=$?
        case "$ds_rc" in 0) die list_dns_active 75;; 1) ;; *) die scope_unverified 75;; esac
    done
    return 0
}

# Quick edits of VWARD's own files (read, change, write back) go one at a time: two tabs
# or quick clicks must not lose each other's change.
EDIT_LOCK=${VWARD_CONSOLE_EDIT_LOCK:-/tmp/vward-console-edit.lock}
EDIT_LOCKED=0
SETTINGS_LOCK=${VWARD_CONSOLE_SETTINGS_LOCK:-/tmp/vward-console-settings.lock}
SETTINGS_LOCKED=0
edit_lock() {
    dir_lock "$EDIT_LOCK" || die route_change_busy 75
    EDIT_LOCKED=1
    _crg_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    if [ -e "$_crg_root" ] || [ -L "$_crg_root" ]; then routing_operation_check;fi
}

routing_gate_load() {
    command -v vward_routing_scope_gate >/dev/null 2>&1 && return 0
    _crg_lib=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
    [ -f "$_crg_lib" ] && [ ! -L "$_crg_lib" ] && [ -O "$_crg_lib" ] && [ -r "$_crg_lib" ] || return 75
    # Definitions only: validation/discovery remains with the original action.
    # shellcheck source=/dev/null
    . "$_crg_lib"
}
# Run before OLD EDIT/CHANGE acquisition: the fixed coordinator owns its own
# admission/locks and calls internal workers, never a second console CLI.
routing_live_dispatch() {
    [ "$OP" = service ] || return 0
    case $ARG1 in on|tunnel|off) ;; *) return 0 ;; esac
    routing_live_load || return 0
    # A legacy confirmation must never turn into an unscoped live on.
    [ -z "${ARG4:-}" ] || die reference_preview_changed 75
    rld_rc=0;rld_out=$(vward_routing_live_command "$ARG1" "$ARG2" "$ARG3") || rld_rc=$?
    [ "$rld_rc" = 0 ] || { [ -z "$rld_out" ] || printf '%s\n' "$rld_out";die routing_not_applied "$rld_rc"; }
    rld_result=changed
    if printf '%s\n' "$rld_out" | grep -q '^outcome[[:space:]]unchanged[[:space:]]'; then rld_result=unchanged;fi
    done_ok "service $ARG1 $ARG2 common routing" "$rld_result"
}
# Explicit owner recovery of a first ROOT stranded at observation0. Runs before
# routing_operation_check: that gate itself refuses while such a ROOT exists.
routing_root0_dispatch() {
    [ "$OP" = routing-root ] || return 0
    case $ARG1 in inspect|abort|compensate) ;; *) die invalid_value 64 ;; esac
    routing_live_load || die routing_unavailable 75
    rr_rc=0;rr_out=$(vward_routing_root0 "$ARG1") || rr_rc=$?
    [ -z "$rr_out" ] || printf '%s\n' "$rr_out"
    [ "$rr_rc" = 0 ] || die routing_root0_refused "$rr_rc"
    case $ARG1 in inspect) done_ok "routing-root inspect" unchanged ;; *) done_ok "routing-root $ARG1" changed ;; esac
}
# Returns 1 when the common routing closure is not installed at all.
routing_live_load() {
    rld_lib=${VWARD_ROOT_PREFIX:-}/opt/lib/vward
    if [ ! -e "$rld_lib/routing-capabilities.tsv" ] && [ ! -L "$rld_lib/routing-capabilities.tsv" ] &&
       [ ! -e "$rld_lib/vward-routing-command.sh" ] && [ ! -L "$rld_lib/vward-routing-command.sh" ]; then return 1;fi
    [ -f "$rld_lib/vward-routing-loader.sh" ] && [ ! -L "$rld_lib/vward-routing-loader.sh" ] &&
        [ -O "$rld_lib/vward-routing-loader.sh" ] || die routing_unavailable 75
    # This first source cannot rely on a helper inside the yet-untrusted file.
    for rld_parent in "$rld_lib" "${rld_lib%/*}"; do
        [ -d "$rld_parent" ] && [ ! -L "$rld_parent" ] && [ -O "$rld_parent" ] || die routing_unavailable 75
        # shellcheck disable=SC2012
        case $(ls -ldn "$rld_parent" | awk '{print substr($1,1,10)}') in
            drwx------|drwxr-x---|drwxr-xr-x|drwx--x--x) ;; *) die routing_unavailable 75 ;;
        esac
    done
    # shellcheck disable=SC2012
    case $(ls -ldn "$rld_lib/vward-routing-loader.sh" | awk '{print substr($1,1,10)}') in
        -rw-------|-r--------|-rwx------|-r-x------|-rw-r-----|-rwxr-x---|-rw-r--r--|-rwxr-xr-x|-r-xr-xr-x) ;; *) die routing_unavailable 75 ;;
    esac
    # shellcheck source=/dev/null
    . "$rld_lib/vward-routing-loader.sh" || die routing_unavailable 75
    vward_routing_live_modules_load "$rld_lib" || die routing_unavailable 75
}

routing_native_check() {
    _crg_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    [ -e "$_crg_root" ] || [ -L "$_crg_root" ] || return 0
    routing_gate_load && vward_routing_ndmc_gate -c "$1"
}
routing_scope_check() {
    _crg_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    [ -e "$_crg_root" ] || [ -L "$_crg_root" ] || return 0
    routing_gate_load && vward_routing_scope_gate "$1" "$2" || die routing_policy_handoff 75
}

# Semantic scope is checked before the FIRST file/native mutation, then again
# after waiting for each shared lock. Low-level ndmc alone would allow an empty
# group to be created before refusing its later protected include.
routing_operation_check() {
    _cro_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    [ -e "$_cro_root" ] || [ -L "$_cro_root" ] || return 0
    case ${OP:-} in
        route-domain|force-vpn|adaptive|smartdns-domain)
            routing_scope_check domain "${ARG2:-}" ;;
        domain-list|domain-list-watch|list-mode|list-adopt)
            routing_scope_check group "${ARG1:-}" ;;
        list-domain)
            routing_scope_check group "${ARG1:-}"
            routing_scope_check domain "${ARG3:-}" ;;
        portable-settings|portable-import|list|domain-category|service|service-category|services-refresh|service-recover|ai|policy-group|ip-category|\
        smartdns-server|smartdns-store|smartdns-keenetic|smartdns-guard|adaptive-mode|classifier|\
        tunnel|tunnel-delete|tunnel-subnet|tunnel-conf|vless-server|tunnel-guard|tunnel-auto|\
        tunnel-return|tunnel-fallback|backup-restore|reset|cleanup|agh-component|module-component|\
        component|component-recover)
            routing_scope_check all routing-state ;;
    esac
}

ndm() {
    # Owner 08.11: no write into Keenetic's DNS filter or its profiles (nor removal of dns-proxy).
    case " $1 " in *' dns-proxy filter'*|*' dns-proxy no filter'*|*' filter profile '*|' no dns-proxy ') NDM_CMD=$1; NDM_REPLY='refused: DNS filter profiles are never written'; return 75 ;; esac
    _crg_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    if [ -e "$_crg_root" ] || [ -L "$_crg_root" ]; then routing_native_check "$1" || return 75;fi
    out=$("$NDMC" -c "$1" 2>&1)
    rc=$?
    if [ "$rc" -ne 0 ] || printf '%s\n' "$out" | grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command|not found|no such entry)'; then
        NDM_CMD=$(printf '%s' "$1" | tr -d '\r\n"\\')
        # Keenetic's whole answer, its lines joined: the last one alone was often a bare «[»
        # and the reason above it was lost (Smart DNS and route refusals, Viva 2026-10-19).
        # sed, not tr: Keenetic's BusyBox tr has no [:print:] and kept only the letters of the
        # class (Viva 2026-10-21); the terminal's «ESC[K» goes too (fix.33.1).
        NDM_REPLY=$(printf '%s\n' "$out" | tr -d '\r"\\' | sed 's/\x1b\[[0-9;]*[A-Za-z]//g;s/\[K//g;s/[^[:print:]]/ /g' | sed 's/^[[:space:]]*//;s/[[:space:]]*$//;/^$/d' | awk 'length($0) > 1 || $0 !~ /^[][]$/' | tr '\n' '|' | sed 's/|$//;s/|/ \/ /g' | cut -c1-400)
        return 1
    fi
    return 0
}

# ndm_secret COMMAND: a command that holds a key (WireGuard private or
# preshared).  It reaches the router in the body of an RCI request, read from a
# root-only file, never in a process's arguments, which any process list shows.
ndm_secret() {
    # Owner 08.11: no write into Keenetic's DNS filter or its profiles (nor removal of dns-proxy).
    case " $1 " in *' dns-proxy filter'*|*' dns-proxy no filter'*|*' filter profile '*|' no dns-proxy ') return 1 ;; esac
    case "$1" in *'"'*|*"$(printf '\134')"*) return 1 ;; esac
    NS_FILE=$(umask 077; mktemp /tmp/vward-console-rci.XXXXXX 2>/dev/null) || { NS_FILE=; return 1; }
    printf '[{"parse":"%s"}]\n' "$1" > "$NS_FILE" || return 1
    ns_out=$("${VWARD_CURL_BIN:-curl}" -fsS --max-time 15 -H 'Content-Type: application/json' \
        --data-binary "@$NS_FILE" "${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}/" 2>/dev/null)
    ns_rc=$?
    rm -f "$NS_FILE"; NS_FILE=
    [ "$ns_rc" -eq 0 ] || return 1
    # Keenetic answers 200 either way: a refused command carries status "error".
    printf '%s\n' "$ns_out" | "$JQ" -e 'type == "array" and length > 0 and ([.. | objects | select(.status? == "error")] | length == 0)' >/dev/null 2>&1
}

invalidate_device_map() {
    if command -v vward_device_map_invalidate >/dev/null 2>&1; then
        vward_device_map_invalidate
    else
        rm -f "$VWARD_DEVICE_MAP_CACHE"
    fi
}

load_profile_base() {
    lib=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
    [ -r "$lib" ] || die profile_unavailable
    . "$lib"
    # Why the profile did not load goes along (fix.39.2: the owner saw only «профиль устройства не
    # определён», 15.11.2026): the library's own line, without its prefix.
    lp_err=$(mktemp "${TMPDIR:-/tmp}/vward-profile.XXXXXX" 2>/dev/null) || lp_err=/dev/null
    if ! vward_profile_load >/dev/null 2>"$lp_err"; then
        lp_why=$(tail -n 1 "$lp_err" 2>/dev/null | sed 's/^VWARD device profile: //' | tr -d '\r' | cut -c1-160)
        [ "$lp_err" = /dev/null ] || rm -f "$lp_err"
        [ -z "$lp_why" ] || printf 'reason=%s\n' "$lp_why"
        die profile_unavailable
    fi
    [ "$lp_err" = /dev/null ] || rm -f "$lp_err"
}

load_profile() {
    load_profile_base
    case "${VWARD_POLICY_GROUP:-}" in ''|"$ADAPTIVE_GROUP") die policy_group_unavailable ;; esac
    case "$VWARD_POLICY_GROUP" in *[!A-Za-z0-9_.-]*) die policy_group_unavailable ;; esac
}

# load_profile_own: as load_profile, but with no group for «Мои домены» VWARD makes its own:
# Keenetic's list «VWARD» routed through the default tunnel, written to device.conf (owner
# 12.11.2026: after the switch to a new tunnel there was no group, «VPN» did nothing for
# claude.ai). A list «VWARD» already there is taken as it is. Undone if any step is refused.
OWN_GROUP=VWARD
load_profile_own() {
    load_profile_base
    case "${VWARD_POLICY_GROUP:-}" in ''|"$ADAPTIVE_GROUP") ;; *) load_profile; return 0 ;; esac
    vward_valid_ndm_name "${VWARD_TUNNEL_INTERFACE:-}" || die tunnel_unavailable
    [ "${LOCKED:-0}" = 1 ] || change_lock
    snapshot
    og_made=0 og_routed=0
    if ! grep -qx "object-group fqdn $OWN_GROUP" "$RUNCFG"; then
        ndm "object-group fqdn $OWN_GROUP" || die router_rejected
        og_made=1
    fi
    if ! route_present "$OWN_GROUP" "$VWARD_TUNNEL_INTERFACE"; then
        ndm "dns-proxy route object-group $OWN_GROUP $VWARD_TUNNEL_INTERFACE auto" ||
            { [ "$og_made" = 0 ] || ndm "no object-group fqdn $OWN_GROUP"; die router_rejected; }
        og_routed=1
    fi
    set_kv "$VWARD_DEVICE_CONFIG" VWARD_POLICY_GROUP "$OWN_GROUP" 0600 || :
    invalidate_device_map
    ( unset VWARD_POLICY_GROUP; vward_profile_load >/dev/null 2>&1 && [ "$VWARD_POLICY_GROUP" = "$OWN_GROUP" ] ) || {
        [ "$og_routed" = 0 ] || ndm "dns-proxy no route object-group $OWN_GROUP $VWARD_TUNNEL_INTERFACE"
        [ "$og_made" = 0 ] || ndm "no object-group fqdn $OWN_GROUP"
        die profile_verification_failed; }
    [ $((og_made + og_routed)) = 0 ] || save_router || die config_save_failed
    audit "policy-group $OWN_GROUP made=$og_made routed=$og_routed via=$VWARD_TUNNEL_INTERFACE"
    VWARD_POLICY_GROUP=$OWN_GROUP
    snapshot
}

config_snapshot_valid() {
    [ -s "$1" ] && awk '
        /^[[:space:]]*(Command::|[Ee][Rr][Rr][Oo][Rr][: ]|[Ff]ailed[: ])/ {bad=1}
        /^(object-group fqdn |dns-proxy$|interface |ip |system$)/ {seen=1}
        END {exit bad || !seen}' "$1"
}

snapshot() {
    [ -n "$RUNCFG" ] || RUNCFG=$(mktemp /tmp/vward-console-config.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    "$NDMC" -c "show running-config" > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" && return 0
    # A busy Keenetic does not answer for a moment («Не сохранено: не удалось прочитать
    # конфигурацию роутера» while the VPN agent moved lists, Viva 2026-10-16): once more.
    sleep "${VWARD_SNAPSHOT_RETRY:-3}"
    "$NDMC" -c "show running-config" > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" || die router_config_unavailable
}

# snapshot_groups: only Keenetic's domain lists in RUNCFG, for a step that reads nothing else:
# their RCI subtree when proven this boot (owner 08.11: ~0.1 s instead of a whole configuration,
# ~4 s on the Viva; vward_keenetic_part), else the whole configuration as before.
snapshot_groups() {
    [ -n "$RUNCFG" ] || RUNCFG=$(mktemp /tmp/vward-console-config.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    if command -v vward_keenetic_part >/dev/null 2>&1 && vward_keenetic_part groups > "$RUNCFG" 2>/dev/null &&
       grep -q '^object-group fqdn ' "$RUNCFG"; then
        return 0
    fi
    snapshot
}

# Selection proof only: the Go transaction still performs its own authoritative
# native reads, ownership, journal and saved-state checks. A partial response
# must never change which legacy writer is permitted. On the full path, only
# one exact target group and an unambiguous syntactically valid route count.
list_domain_route_mode() {
    LC_ALL=C awk -v g="$1" '
        function token(x) {return length(x)>0 && length(x)<=64 && x~/^[A-Za-z0-9._:-]+$/}
        /^[^ \t!]/ {
            if (ctx!="" && (ctx=="target"||ctx=="dns")) bad=1
            ctx=""
            if ($1=="object-group"&&$2=="fqdn"&&tolower($3)==tolower(g)) {
                if (NF!=3||$3!=g||++ng!=1) bad=1
                ctx="target"
            } else if ($1=="dns-proxy"&&NF==1) {if(++nd!=1)bad=1;ctx="dns"}
            next
        }
        /^!/ {ctx="";next}
        ctx=="target" && NF {
            if($1=="include"||$1=="exclude") {
                if(NF!=2||length($2)>253||$2!~/^[A-Za-z0-9.*_-]+$/||seen[$1 SUBSEP tolower($2)]++)bad=1
            } else if($1!="description"||NF<2)bad=1
        }
        ctx=="dns" && $1=="route" && $2=="object-group" {
            if(NF<4||!token($3)||!token($4))bad=1
            if(tolower($3)!=tolower(g))next
            if($3!=g||++nr!=1||NF>6)bad=1
            a=r=0; for(i=5;i<=NF;i++)if($i=="auto")a++;else if($i=="reject")r++;else bad=1
            if(a>1||r>1)bad=1
        }
        END {if(ctx=="target"||ctx=="dns")bad=1;if(bad)exit 75;if(ng!=1)exit 3;print nr?"routed":"detached"}' "$RUNCFG"
}

snapshot_groups_for_domain_edit() {
    [ -n "$RUNCFG" ] || RUNCFG=$(mktemp /tmp/vward-console-config.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    LD_SNAPSHOT=full
    if [ -x "$CORE_BIN" ] && [ ! -e "$CORE_PANEL_OFF" ] && command -v vward_keenetic_part >/dev/null 2>&1 &&
       vward_keenetic_part groups verified-strict > "$RUNCFG" 2>/dev/null &&
       vward_keenetic_part dnsproxy verified-strict >> "$RUNCFG" 2>/dev/null &&
       LD_ROUTE_MODE=$(list_domain_route_mode "$1"); then
        LD_SNAPSHOT=narrow
        return 0
    fi
    # No parity establishment or shared cached full read in the write path.
    snapshot
    LD_ROUTE_MODE=$(list_domain_route_mode "$1")
    case $? in 0) ;; 3) die list_not_found ;; *) die router_config_unavailable ;; esac
}

in_group() {
    awk -v g="$1" -v d="$2" '
        /^object-group fqdn / {cur=$3; next}
        /^!/ {cur=""; next}
        cur==g && $1=="include" && tolower($2)==d {found=1}
        END {exit found ? 0 : 1}' "$RUNCFG"
}

group_set() {
    # group_set GROUP DOMAIN add|remove
    if [ "$3" = add ]; then ndm "object-group fqdn $1 include $2"; else ndm "no object-group fqdn $1 include $2"; fi
}

# B preparation: internal worker, no CLI dispatch/caller is wired. The OFF
# coordinator supplies a checked locked context and a DATA-only ndm emulator.
# There is deliberately no API argument or environment flag to skip locks.
vward_routing_console_group_locked() {
    vrb_worker_context || return 75
    case $1 in
        create) ndm "object-group fqdn $2" ;;
        include) group_set "$2" "$3" "$4" ;;
        route)
            if [ "$4" = add ]; then ndm "dns-proxy route object-group $2 $3 auto"
            else ndm "dns-proxy no route object-group $2 $3 auto";fi ;;
        delete) ndm "no object-group fqdn $2" ;;
        *) return 2 ;;
    esac
}

save_router() {
    # A batch (the VPN agent moving many lists at once) saves once at its end itself: 19 lists
    # were 19 saves in a minute and the busy Keenetic stopped answering (Viva 2026-10-16).
    [ "${VWARD_SAVE_LATER:-0}" != 1 ] || return 0
    ndm "system configuration save" || return 1
    mkdir -p "$ROUTE_STATE" 2>/dev/null && echo 0 > "$REFRESH_TS" 2>/dev/null
    return 0
}

drop_line() {
    # drop_line FILE DOMAIN: remove exact line (case-insensitive) from a state list.
    [ -f "$1" ] || return 3
    grep -Fqix -- "$2" "$1" || return 3
    new_tmp "$1" || return 1
    grep -Fvix -- "$2" "$1" > "$TMPFILE"
    install_tmp "$1" 0644
}

route_group_change() {
    # route_group_change GROUP DOMAIN add|remove: verified, rolled back on failure.
    snapshot_groups
    want=0; [ "$3" = add ] && want=1
    have=0; in_group "$1" "$2" && have=1
    [ "$want" != "$have" ] || return 3
    if ! group_set "$1" "$2" "$3"; then
        die router_rejected
    fi
    snapshot_groups
    have=0; in_group "$1" "$2" && have=1
    if [ "$want" != "$have" ]; then
        if [ "$3" = add ]; then group_set "$1" "$2" remove; else group_set "$1" "$2" add; fi
        die verification_failed
    fi
    return 0
}

# Portable-list v1 server-side planning (advisory). Stdin is one internal envelope with
# raw source JSON and the caller's observed target transcript. Eligibility here
# means no known obstruction in that view. A preview does not establish saved
# state, complete references or authority to write.
portable_list_plan_json() {
    "$JQ" -ces '
      def exact($wanted): type == "object" and (keys == ($wanted | sort));
      def lower: . >= 97 and . <= 122;
      def upper: . >= 65 and . <= 90;
      def digit: . >= 48 and . <= 57;
      def alnum: lower or digit;
      def name:
        type == "string" and length >= 1 and length <= 64 and
        (explode | (.[0] | alnum or upper) and all(.[]; alnum or upper or . == 45 or . == 46 or . == 95)) and
        ascii_downcase != "adaptiveauto";
      def domain_label:
        length >= 1 and length <= 63 and
        (explode | (.[0] | alnum) and (.[-1] | alnum) and all(.[]; alnum or . == 45));
      def domain:
        type == "string" and length <= 253 and (explode | any(.[]; (digit or . == 46) | not)) and
        (split(".") | length >= 2 and all(.[]; domain_label));
      def rules:
        (.include | type == "array") and (.exclude | type == "array") and
        ((.include | length) + (.exclude | length) <= 1000) and
        ([.include[], .exclude[]] | all(.[]; domain) and length == (unique | length));
      if length != 1 then error("missing or repeated request") else first end |
      if exact(["source", "target"]) and (.source | type == "string" and utf8bytelength <= 131072) then .
      else error("invalid request") end |
      .source as $raw | .target as $dst | ($raw | fromjson) as $src |
      if ($src | exact(["format", "version", "list"]) and .format == "vward-portable-domain-list" and .version == 1
        and (.list | exact(["name", "include", "exclude"]) and (.name | name) and rules))
        and (($raw | explode | map(select(. != 32 and . != 9 and . != 13 and . != 10)) | implode) == ($src | tojson))
      then . else error("invalid portable list") end |
      if ($dst | exact(["name", "eligible", "route", "include", "exclude"]) and
        (.name | name) and .eligible == true and .route == "" and rules)
      then . else error("target not eligible or routed") end |
      ($src.list.include - $dst.include | sort) as $inc |
      ($src.list.exclude - $dst.exclude | sort) as $exc |
      if ((($inc - $dst.exclude) | length) != ($inc | length)) or
         ((($exc - $dst.include) | length) != ($exc | length))
      then error("conflicting include and exclude") else . end |
      if (($dst.include | length) + ($dst.exclude | length) + ($inc | length) + ($exc | length)) > 1000
      then error("too many destination rules") else . end |
      {version: 1, target: $dst.name,
       before: {include: ($dst.include | sort), exclude: ($dst.exclude | sort)},
       add: {include: $inc, exclude: $exc}}
    ' 2>/dev/null
}

# Import is an explicit owner edit of an existing adopted, unreferenced
# manual list. Use the same admission and locks for preview and confirmation.
op_portable_import() {
    pi_target=$1 pi_confirm=$2
    printf '%s\n' "$pi_target" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$' || die invalid_group 64
    edit_lock
    change_lock
    load_profile
    [ "$pi_target" != "$VWARD_POLICY_GROUP" ] && [ "$(printf '%s' "$pi_target" | tr 'A-Z' 'a-z')" != adaptiveauto ] ||
        die portable_list_not_manual 64
    [ -x "$CORE_BIN" ] && [ ! -e "$CORE_PANEL_OFF" ] || die action_unavailable
    # A pending writer blocks this operation; preview never invokes recovery.
    for pi_pending in "$BACKUP_DIR"/service-transactions/*/pending; do
        [ ! -e "$pi_pending" ] && [ ! -L "$pi_pending" ] || die service_recovery_required 75
    done
    list_dns_inactive "$pi_target"
    [ ! -e "$SERVICES_ETC/owned/$pi_target" ] && [ ! -L "$SERVICES_ETC/owned/$pi_target" ] ||
        die portable_list_not_manual 64
    [ -f "$LISTS_CONF" ] && [ ! -L "$LISTS_CONF" ] &&
      awk -F= -v key="managed.$pi_target" '$1==key {n++; if (NF!=2 || $2!="1") bad=1} END {exit bad || n!=1}' "$LISTS_CONF" ||
        die portable_list_not_manual 64
    if [ -e "$SERVICES_STATE" ] || [ -L "$SERVICES_STATE" ]; then
        [ -f "$SERVICES_STATE" ] && [ ! -L "$SERVICES_STATE" ] &&
          awk -F '\t' -v g="$pi_target" 'NF && (NF<3 || $2=="" || tolower($2)==tolower(g)) {bad=1} END {exit bad}' "$SERVICES_STATE" ||
            die portable_list_not_manual 64
    fi
    pi_managed_sum=$(sha256sum "$LISTS_CONF") || die portable_provenance_unavailable 64
    pi_service_sum=absent
    if [ -f "$SERVICES_STATE" ]; then pi_service_sum=$(sha256sum "$SERVICES_STATE") || die portable_provenance_unavailable 64; fi
    pi_owner=$(printf '%s\n' "$pi_managed_sum" "$pi_service_sum" "$VWARD_POLICY_GROUP" | sha256sum) ||
        die portable_provenance_unavailable 64
    pi_owner=${pi_owner%% *}
    snapshot
    [ -z "$(group_routes "$pi_target")" ] || die portable_list_routed 64
    # Strictly parse this group's supported rules only. The core independently
    # requires a complete reference-free read before planning and before writing.
    pi_rows=$(awk -v g="$pi_target" '
        /^object-group fqdn / {on=($0=="object-group fqdn "g); if (on) n++; next}
        /^!/ {on=0; next}
        on && ($1=="include" || $1=="exclude") {if (NF!=2) bad=1; else print $1"\t"$2; next}
        on && NF && $1!="description" {bad=1}
        END {exit bad || n!=1}' "$RUNCFG") || die portable_rule_unsupported 64
    pi_state=$(printf '%s\n' "$pi_rows" | "$JQ" -Rs --arg name "$pi_target" '
        [split("\n")[] | select(length>0) | split("\t")] |
        {name:$name, eligible:true, route:"",
         include:[.[]|select(.[0]=="include")|.[1]],
         exclude:[.[]|select(.[0]=="exclude")|.[1]]}') || die helper_failed
    pi_plan=$("$JQ" -Rs --argjson target "$pi_state" '{source:.,target:$target}' |
        portable_list_plan_json) || die portable_plan_invalid 64
    printf '%s\n' "$pi_plan" | "$CORE_BIN" portable-import "$pi_confirm" "$pi_owner" "$CORE_JOURNAL" ||
        die helper_failed
}

# Portable v1 settings are intentionally one local policy per transaction. Never
# import tunnel IDs, service claims, DNS endpoints, native snapshots or secrets.
op_portable_settings() {
    ps_kind=$1 ps_token=$2
    case "$ps_kind" in force-vpn) ps_file=$FORCE_FILE;; categories) ps_file=$CATEGORY_FILE;; ip-exclusions) ps_file=$IP_EXCLUDED;; auto-mode) ps_file=$ADAPTIVE_PER_DOMAIN;; *) die invalid_operation 64;; esac
    edit_lock
    routing_recovery_check
    # Existing pending native/DoH state must not be bypassed by local import.
    service_pending_check
    [ ! -L "$ps_file" ] || die portable_provenance_unavailable 75
    if [ -e "$ps_file" ]; then
        [ -f "$ps_file" ] && [ -O "$ps_file" ] && [ -r "$ps_file" ] && [ "$(wc -c < "$ps_file")" -le 131072 ] || die portable_provenance_unavailable 75
        case $(ls -ldn "$ps_file" | cut -c1-10) in -rw-------|-rw-r-----|-rw-r--r--|-r--------|-r--r--r--) ;; *) die portable_provenance_unavailable 75;; esac
        ps_stamp=$(sha256sum < "$ps_file") || die portable_provenance_unavailable 75
    else ps_stamp=absent; fi
    case "$ps_kind" in
      force-vpn) ps_rows=$(awk '{sub(/#.*/,"");if(NF>1)bad=1;if(NF==1)print tolower($1)} END{exit bad}' "$ps_file" 2>/dev/null) || { [ ! -e "$ps_file" ] || die portable_provenance_unavailable 75; }; ps_current=$(printf '%s\n' "$ps_rows" | "$JQ" -Rsc '[split("\n")[]|select(length>0)]|sort|unique') || die portable_provenance_unavailable 75;;
      ip-exclusions)
        ps_index="$POLICY_STATE/catalog.index"
        [ -f "$ps_index" ] && [ ! -L "$ps_index" ] && [ -O "$ps_index" ] && [ "$(wc -c < "$ps_index")" -le 262144 ] || die config_unavailable 75
        ps_catalog_stamp=$(sha256sum < "$ps_index") || die config_unavailable 75
        ps_known=$(awk -F'|' 'NF>=2 {print $1}' "$ps_index" | "$JQ" -Rsc '[split("\n")[]|select(length>0)]|sort|unique') || die config_unavailable 75
        ps_rows=''; [ ! -e "$ps_file" ] || ps_rows=$(cat "$ps_file") || die portable_provenance_unavailable 75
        ps_current=$(printf '%s\n' "$ps_rows" | "$JQ" -Rsc '[split("\n")[]|select(length>0)]|sort|unique') || die portable_provenance_unavailable 75;;
      categories) [ -f "$ps_file" ] || die config_unavailable 75
        ps_current=$(awk -F'|' 'NF>=5 && $1!~/^[[:space:]]*#/ {print $1 "\t" $5}' "$ps_file" | "$JQ" -Rn '[inputs|split("\t")|{id:.[0],enabled:(if .[1]=="1" then true elif .[1]=="0" then false else error("invalid") end)}]|sort_by(.id)') || die portable_provenance_unavailable 75;;
      auto-mode) ps_current=false; [ ! -e "$ps_file" ] || ps_current=true;;
    esac
    ps_validate='def lower: .>=97 and .<=122; def digit: .>=48 and .<=57; def alnum: lower or digit; def domain_label: length>=1 and length<=63 and (explode|(.[0]|alnum) and (.[-1]|alnum) and all(.[];alnum or .==45)); def domain: type=="string" and length>=4 and length<=253 and (split(".")|length>=2 and all(.[];domain_label) and (last|length>=2 and (explode|.[0]|lower))); def category($max;$extended): type=="string" and length>=1 and length<=$max and (explode|(.[0]|alnum) and all(.[];alnum or .==45 or ($extended and (.==46 or .==95)))); def valid: if $kind=="force-vpn" then type=="array" and length<=500 and all(.[];domain) and length==(unique|length) elif $kind=="ip-exclusions" then type=="array" and length<=500 and all(.[];category(64;true)) and length==(unique|length) elif $kind=="categories" then type=="array" and length<=100 and all(.[];type=="object" and keys==["enabled","id"] and (.id|category(40;false)) and (.enabled|type=="boolean")) and length==([.[].id]|unique|length) else type=="boolean" end;'
    printf '%s' "$ps_current" | "$JQ" -e --arg kind "$ps_kind" "$ps_validate valid" >/dev/null || die portable_provenance_unavailable 75
    if [ "$ps_token" = export ]; then
        "$JQ" -cn --arg k "$ps_kind" --argjson v "$ps_current" '{ok:true,document:{format:"vward-portable-settings",version:1,section:$k,value:$v}}'; return
    fi
    ps_source=$(head -c 132097) || die invalid_body 64
    [ "${#ps_source}" -le 131072 ] || die invalid_body 64
    ps_canon=$(printf '%s' "$ps_source" | "$JQ" -ces --arg kind "$ps_kind" "$ps_validate if length==1 then first else error(\"invalid\") end | select(keys==[\"format\",\"section\",\"value\",\"version\"] and .format==\"vward-portable-settings\" and .version==1 and .section==\$kind and (.value|valid))") || die invalid_body 64
    [ "$ps_source" = "$ps_canon" ] || die invalid_body 64
    ps_value=$(printf '%s' "$ps_canon" | "$JQ" -c .value)
    case "$ps_kind" in
      ip-exclusions) ps_value=$("$JQ" -cn --argjson a "$ps_current" --argjson b "$ps_value" --argjson known "$ps_known" 'select(($b-$known)==[]) | $a+$b|sort|unique|select(length<=500)') || die invalid_category 64;;
      force-vpn) ps_value=$("$JQ" -cn --argjson a "$ps_current" --argjson b "$ps_value" '$a+$b|sort|unique|select(length<=500)') || die list_full 64;;
      categories) ps_value=$("$JQ" -cn --argjson a "$ps_current" --argjson b "$ps_value" 'select(($b|map(.id))-($a|map(.id))==[]) | $a|map(.id as $i | ($b[]|select(.id==$i)) // .)') || die invalid_category 64;;
    esac
    ps_digest=$(printf '%s\n' "$ps_kind" "$ps_stamp" "${ps_catalog_stamp:-}" "$ps_canon" "$ps_value" | sha256sum) || die helper_failed
    ps_digest=${ps_digest%% *}
    if [ -z "$ps_token" ]; then
       "$JQ" -cn --arg token "$ps_digest" --argjson before "$ps_current" --argjson after "$ps_value" '{ok:true,result:"preview",token:$token,before:$before,after:$after}'; return
    fi
    [ "$ps_digest" = "$ps_token" ] || die portable_provenance_changed 75
    [ "$ps_current" != "$ps_value" ] || { echo '{"ok":true,"result":"unchanged"}';return; }
    # Never introduce force entries when the last tunnel is paused or absent.
    [ "$ps_kind" != force-vpn ] || { load_profile; ps_profile=${VWARD_DEVICE_CONFIG:-$ETC/device.conf}; [ ! -e "${ps_profile%/*}/first-tunnel.paused" ] && [ ! -L "${ps_profile%/*}/first-tunnel.paused" ] || die vpn_waiting 75; }
    # Single atomic target; the existing backup/verification path remains the recovery source.
    backup_file "$ps_file" || die backup_failed
    case "$ps_kind" in
      ip-exclusions) new_tmp "$ps_file" || die write_failed
        printf '%s' "$ps_value" | "$JQ" -r '.[]' > "$TMPFILE" || die write_failed;;
      force-vpn) new_tmp "$ps_file" || die write_failed
        # Preserve every existing comment, rule and order; only append absent valid rules.
        { [ ! -f "$ps_file" ] || cat "$ps_file"; printf "\n"; "$JQ" -nr --argjson a "$ps_current" --argjson b "$ps_value" '$b-$a|.[]'; } > "$TMPFILE" || die write_failed;;
      categories) new_tmp "$ps_file" || die write_failed
        ps_rows=$(printf '%s' "$ps_value" | "$JQ" -r '.[]|[.id,(if .enabled then "1" else "0" end)]|@tsv') || die write_failed
        awk -F'|' -v OFS='|' -v changes="$ps_rows" 'BEGIN{n=split(changes,a,"\n");for(i=1;i<=n;i++){split(a[i],v,"\t");m[v[1]]=v[2]}} NF>=5 && $1 in m {$5=m[$1]} {print}' "$ps_file" > "$TMPFILE" || die write_failed;;
      auto-mode) [ "$ps_value" = true ] || { [ ! -L "$ps_file" ] && [ "$(sha256sum < "$ps_file")" = "$ps_stamp" ] || die portable_provenance_changed 75; rm -f "$ps_file" || die write_failed; [ ! -e "$ps_file" ] || die verification_failed; rm -rf "${VWARD_CONSOLE_CACHE_DIR:-/tmp/vward-console-cache}" 2>/dev/null; audit "portable settings $ps_kind changed"; echo '{"ok":true,"result":"changed"}';return; }
        new_tmp "$ps_file" || die write_failed; printf '%s\n' per-domain > "$TMPFILE" || die write_failed;;
    esac
    ps_expected=$(sha256sum < "$TMPFILE") || die write_failed
    # Compare exact source again immediately before replacing.
    ps_now=absent; [ ! -e "$ps_file" ] || ps_now=$(sha256sum < "$ps_file") || die portable_provenance_changed 75
    [ "$ps_now" = "$ps_stamp" ] && [ ! -L "$ps_file" ] || die portable_provenance_changed 75
    [ "$ps_kind" != ip-exclusions ] || { [ ! -L "$ps_index" ] && [ "$(sha256sum < "$ps_index")" = "$ps_catalog_stamp" ] || die portable_provenance_changed 75; }
    install_tmp "$ps_file" 0644 || die write_failed
    [ "$(sha256sum < "$ps_file")" = "$ps_expected" ] || die verification_failed
    rm -rf "${VWARD_CONSOLE_CACHE_DIR:-/tmp/vward-console-cache}" 2>/dev/null
    audit "portable settings $ps_kind changed"
    echo '{"ok":true,"result":"changed"}'
}

# ---------- Operations ----------

# op_list_domain add|remove|exclude|unexclude GROUP DOMAIN: edit a Keenetic
# domain list (domain-listN).  Verified from the router's configuration and
# undone when it does not match; AdaptiveAuto and VWARD's own group are not
# edited here.
op_list_domain() {
    case "$1" in
        add) ld_kind=include; ld_want=1 ;;
        remove) ld_kind=include; ld_want=0 ;;
        exclude) ld_kind=exclude; ld_want=1 ;;
        unexclude) ld_kind=exclude; ld_want=0 ;;
        *) die invalid_operation 64 ;;
    esac
    printf '%s\n' "$2" | grep -Eq '^[A-Za-z0-9._-]{1,64}$' || die invalid_group 64
    valid_domain "$3" || die invalid_domain 64
    load_profile_base
    # AdaptiveAuto is the route engine's; VWARD's own group is edited in «Мои домены».
    [ "$2" != "$ADAPTIVE_GROUP" ] && [ "$2" != "${VWARD_POLICY_GROUP:-}" ] || die invalid_group 64
    change_lock
    list_dns_inactive "$2"
    snapshot_groups_for_domain_edit "$2"
    ld_has() {
        awk -v g="$2" -v d="$3" -v k="$ld_kind" '
            /^object-group fqdn / {cur=$3; next}
            /^!/ {cur=""; next}
            cur==g && $1==k && tolower($2)==d {found=1}
            END {exit found ? 0 : 1}' "$RUNCFG"
    }
    ld_have=0; ld_has "$@" && ld_have=1
    [ "$ld_want" != "$ld_have" ] || done_ok "list-domain $1 $2 $3" unchanged
    if [ "$ld_kind" = include ] || [ "$ld_kind" = exclude ]; then
        case "$ld_kind:$ld_want" in include:1) ld_op=add ;; include:0) ld_op=remove ;; exclude:1) ld_op=exclude ;; *) ld_op=unexclude ;; esac
        # Select the guarded mode explicitly too, so an older core cannot
        # silently accept an unreferenced-list mutation during an update.
        if [ "$LD_ROUTE_MODE" = detached ]; then
            core_list --detached "$ld_op" "$2" "$3"
        else
            core_list "$ld_op" "$2" "$3"
        fi
        case $? in
            0) done_ok "list-domain $1 $2 $3 by=core" changed ;;
            1) done_ok "list-domain $1 $2 $3 by=core" unchanged ;;
        esac
    fi
    # The legacy writer cannot prove the saved state of a detached list.
    # A missing/disabled Go core may only fall back for an actually routed list.
    # core_list only returns 2 here if it did not run. If it disappeared
    # after narrow admission, read the full router now; no cached routing
    # fact grants legacy permission. Otherwise full proof was already fresh.
    if [ "$LD_SNAPSHOT" = narrow ]; then
        snapshot_groups_for_domain_edit "$2"
        [ "$LD_SNAPSHOT" = full ] || die core_failed
        ld_have=0; ld_has "$@" && ld_have=1
        [ "$ld_want" != "$ld_have" ] || done_ok "list-domain $1 $2 $3" unchanged
    fi
    [ "$LD_ROUTE_MODE" = routed ] || die core_failed
    if [ "$ld_want" = 1 ]; then ld_cmd="object-group fqdn $2 $ld_kind $3"; ld_undo="no $ld_cmd"
    else ld_cmd="no object-group fqdn $2 $ld_kind $3"; ld_undo="object-group fqdn $2 $ld_kind $3"; fi
    ndm "$ld_cmd" || die router_rejected
    snapshot_groups
    ld_have=0; ld_has "$@" && ld_have=1
    [ "$ld_want" = "$ld_have" ] || { ndm "$ld_undo"; die verification_failed; }
    save_router || die config_save_failed
    done_ok "list-domain $1 $2 $3" changed
}

op_route_domain() {
    case "$1" in add|remove) ;; *) die invalid_operation 64 ;; esac
    valid_domain "$2" || die invalid_domain 64
    if [ "$1" = add ]; then load_profile_own; else load_profile; fi
    [ "${LOCKED:-0}" = 1 ] || change_lock
    core_list "$1" "$VWARD_POLICY_GROUP" "$2"
    case $? in
        0) done_ok "route-domain $1 $2 group=$VWARD_POLICY_GROUP by=core" changed ;;
        1) done_ok "route-domain $1 $2 by=core" unchanged ;;
    esac
    route_group_change "$VWARD_POLICY_GROUP" "$2" "$1" || done_ok "route-domain $1 $2" unchanged
    save_router || die config_save_failed
    done_ok "route-domain $1 $2 group=$VWARD_POLICY_GROUP" changed
}

op_adaptive() {
    case "$1" in remove|pin) ;; *) die invalid_operation 64 ;; esac
    valid_domain "$2" || die invalid_domain 64
    [ "$1" = remove ] || load_profile_own
    change_lock
    changed=0 router=0
    # The core: the name out of AdaptiveAuto (and into «Мои домены» for pin) as one batch.
    if [ "$1" = pin ]; then core_list pin "$VWARD_POLICY_GROUP" "$2"; else core_list unadapt "$2"; fi
    case $? in
        0) changed=1 ;;
        1) ;;
        *) if [ "$1" = pin ]; then
               route_group_change "$VWARD_POLICY_GROUP" "$2" add && router=1
           fi
           route_group_change "$ADAPTIVE_GROUP" "$2" remove && router=1 ;;
    esac
    # The persist list is authoritative: the reconciler re-adds anything left in it.
    drop_line "$PERSIST" "$2"; case $? in 0) changed=1 ;; 3) ;; *) die write_failed ;; esac
    drop_line "$ADAPTIVE" "$2"; case $? in 0) changed=1 ;; 3) ;; *) die write_failed ;; esac
    if [ "$router" = 1 ]; then
        save_router || die config_save_failed
        changed=1
    fi
    [ "$changed" = 1 ] || done_ok "adaptive $1 $2" unchanged
    done_ok "adaptive $1 $2" changed
}

op_force_vpn() {
    case "$1" in add|remove) ;; *) die invalid_operation 64 ;; esac
    valid_domain "$2" || die invalid_domain 64
    present=0
    [ -f "$FORCE_FILE" ] && sed 's/#.*//' "$FORCE_FILE" | awk '{print tolower($1)}' | grep -Fqx -- "$2" && present=1
    if [ "$1" = add ]; then
        fv_profile=${VWARD_DEVICE_CONFIG:-$ETC/device.conf}
        # A pinned historical VLESS profile lacks the first-setup marker.
        # Do not let a new protected force entry appear while it is paused.
        [ ! -e "${fv_profile%/*}/first-tunnel.paused" ] && [ ! -L "${fv_profile%/*}/first-tunnel.paused" ] || die vpn_waiting 75
        if [ -f "$fv_profile" ] && grep -qx 'VWARD_SETUP_WAITING_VPN=1' "$fv_profile"; then load_profile_base; fi
        [ "$present" = 0 ] || done_ok "force-vpn add $2" unchanged
        [ ! -f "$FORCE_FILE" ] || [ "$(grep -c . "$FORCE_FILE")" -lt 500 ] || die list_full
        backup_file "$FORCE_FILE" || die backup_failed
        new_tmp "$FORCE_FILE" || die write_failed
        { [ ! -f "$FORCE_FILE" ] || cat "$FORCE_FILE"; printf '%s\n' "$2"; } > "$TMPFILE" || die write_failed
    else
        [ "$present" = 1 ] || done_ok "force-vpn remove $2" unchanged
        backup_file "$FORCE_FILE" || die backup_failed
        new_tmp "$FORCE_FILE" || die write_failed
        awk -v d="$2" '{x=$0;sub(/#.*/,"",x);split(x,f," ");if(tolower(f[1])==d)next;print}' "$FORCE_FILE" > "$TMPFILE" || die write_failed
    fi
    install_tmp "$FORCE_FILE" 0644 || die write_failed
    done_ok "force-vpn $1 $2" changed
}

op_domain_category() {
    printf '%s\n' "$1" | grep -Eq '^[a-z0-9][a-z0-9-]{0,39}$' || die invalid_category 64
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    [ -f "$CATEGORY_FILE" ] || die config_unavailable
    cur=$(awk -F'|' -v c="$1" '$1==c&&NF>=5{print $5;exit}' "$CATEGORY_FILE")
    [ -n "$cur" ] || die invalid_category 64
    [ "$cur" != "$2" ] || done_ok "domain-category $1=$2" unchanged
    backup_file "$CATEGORY_FILE" || die backup_failed
    new_tmp "$CATEGORY_FILE" || die write_failed
    awk -F'|' -v OFS='|' -v c="$1" -v v="$2" '$1==c&&NF>=5{$5=v}{print}' "$CATEGORY_FILE" > "$TMPFILE" || die write_failed
    install_tmp "$CATEGORY_FILE" 0644 || die write_failed
    [ "$(awk -F'|' -v c="$1" '$1==c{print $5;exit}' "$CATEGORY_FILE")" = "$2" ] || die verification_failed
    done_ok "domain-category $1=$2" changed
}

# op_guard_flag NAME FLAG-FILE 0|1: a guard is disabled while its flag file exists.
op_guard_flag() {
    case "$3" in
        1) [ -e "$2" ] || done_ok "$1 enabled" unchanged
           rm -f "$2" || die write_failed ;;
        0) [ ! -e "$2" ] || done_ok "$1 disabled" unchanged
           mkdir -p "$(dirname "$2")" && printf 'disabled from VWARD Panel %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$2" || die write_failed ;;
        *) die invalid_value 64 ;;
    esac
    done_ok "$1 enabled=$3" changed
}

# adaptive-mode 0|1: the mode marker is independent of the legacy write lock.
op_adaptive_mode() {
    case "$1" in
        0) [ -e "$ADAPTIVE_PER_DOMAIN" ] || done_ok "adaptive-mode service" unchanged
           rm -f "$ADAPTIVE_PER_DOMAIN" || die write_failed ;;
        1) [ ! -e "$ADAPTIVE_PER_DOMAIN" ] || done_ok "adaptive-mode per-domain" unchanged
           new_tmp "$ADAPTIVE_PER_DOMAIN" || die write_failed
           printf '%s\n' per-domain > "$TMPFILE" &&
               install_tmp "$ADAPTIVE_PER_DOMAIN" 0644 || die write_failed ;;
        *) die invalid_value 64 ;;
    esac
    done_ok "adaptive-mode $1" changed
}

# adaptive-ads off|sandbox|on: «Реклама и счётчики» of Autopodbor (owner 13.11.2026; the rule «сначала
# песочница»). Sandbox - the core only names in its journal the adverts and counters it would not
# send to the VPN and would take out of it; nothing on the router changes. The core looks at the
# file itself, within seconds. «Вкл» comes with a later release, after the owner's check.
op_adaptive_ads() {
    case "$1" in
        sandbox) [ ! -e "$ADAPTIVE_ADS_FLAG" ] || [ -e "$ADAPTIVE_ADS_ON" ] || done_ok "adaptive-ads sandbox" unchanged
           mkdir -p "$(dirname "$ADAPTIVE_ADS_FLAG")" && printf 'sandbox from VWARD Panel %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$ADAPTIVE_ADS_FLAG" &&
               rm -f "$ADAPTIVE_ADS_ON" || die write_failed ;;
        on) [ ! -e "$ADAPTIVE_ADS_ON" ] || [ -e "$ADAPTIVE_ADS_FLAG" ] || done_ok "adaptive-ads on" unchanged
           mkdir -p "$(dirname "$ADAPTIVE_ADS_ON")" && printf 'on from VWARD Panel %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$ADAPTIVE_ADS_ON" &&
               rm -f "$ADAPTIVE_ADS_FLAG" || die write_failed ;;
        off) [ -e "$ADAPTIVE_ADS_FLAG" ] || [ -e "$ADAPTIVE_ADS_ON" ] || done_ok "adaptive-ads off" unchanged
           rm -f "$ADAPTIVE_ADS_FLAG" "$ADAPTIVE_ADS_ON" || die write_failed ;;
        *) die invalid_value 64 ;;
    esac
    done_ok "adaptive-ads $1" changed
}

# adaptive-dnsblock off|sandbox: «Обход блокировки по имени» of Autopodbor (owner 16.11.2026; «сначала
# песочница»): in the sandbox a name the router's DNS has no address for is asked through the tunnel and
# checked through the VPN - only told in the journal (SANDBOX_DNS_BLOCK). On by default: off is a file.
op_adaptive_dnsblock() {
    case "$1" in
        sandbox) [ -e "$ADAPTIVE_DNSBLOCK_OFF" ] || done_ok "adaptive-dnsblock sandbox" unchanged
           rm -f "$ADAPTIVE_DNSBLOCK_OFF" || die write_failed ;;
        off) [ ! -e "$ADAPTIVE_DNSBLOCK_OFF" ] || done_ok "adaptive-dnsblock off" unchanged
           mkdir -p "$(dirname "$ADAPTIVE_DNSBLOCK_OFF")" && printf 'off from VWARD Panel %s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$ADAPTIVE_DNSBLOCK_OFF" || die write_failed ;;
        *) die invalid_value 64 ;;
    esac
    done_ok "adaptive-dnsblock $1" changed
}

# tunnel-auto enabled 0|1 | criterion balanced|speed|ping | speed off|night|6h: the tunnel
# guard's choice by quality and the quality script's speed measurement.
op_tunnel_auto() {
    case "$1:$2" in
        enabled:0|enabled:1|criterion:balanced|criterion:speed|criterion:ping|speed:off|speed:night|speed:6h) ;;
        enabled:*|criterion:*|speed:*) die invalid_value 64 ;;
        *) die invalid_setting 64 ;;
    esac
    ta_key=$(printf '%s' "$1" | tr 'a-z' 'A-Z')
    set_kv "$TUNNEL_AUTO_CONF" "$ta_key" "$2" 0644 || done_ok "tunnel-auto $1=$2" unchanged
    done_ok "tunnel-auto $1=$2" changed
}

op_wifi() {
    case "$1" in
        ENABLED|CONTROL_ENABLED) case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac ;;
        WINDOW_SEC) valid_int_range "$2" 3600 604800 || die invalid_value 64 ;;
        BAND_SWITCH_WARN|WEAK_5G_SAMPLE_WARN) valid_int_range "$2" 1 1000 || die invalid_value 64 ;;
        WEAK_5G_RSSI) valid_int_range "$2" -95 -40 || die invalid_value 64 ;;
        *) die invalid_setting 64 ;;
    esac
    set_kv "$WIFI_FILE" "$1" "$2" 0644 || done_ok "wifi $1=$2" unchanged
    done_ok "wifi $1=$2" changed
}

# wan-param KEY VALUE: recovery limits of the internet guard, same ranges as vward-wan-guard.sh.
op_wan_param() {
    case "$1" in
        CONFIRM_FAILURES|MAX_RENEW_HOUR) valid_int_range "$2" 1 10 || die invalid_value 64 ;;
        CHECK_INTERVAL_MIN) case "$2" in 1|2|5|10|15|30) ;; *) die invalid_value 64 ;; esac ;;
        RENEW_COOLDOWN) valid_int_range "$2" 60 7200 || die invalid_value 64 ;;
        BOUNCE_COOLDOWN) valid_int_range "$2" 300 21600 || die invalid_value 64 ;;
        MAX_BOUNCE_HOUR) valid_int_range "$2" 1 6 || die invalid_value 64 ;;
        MAX_BOUNCE_DAY) valid_int_range "$2" 1 24 || die invalid_value 64 ;;
        *) die invalid_setting 64 ;;
    esac
    set_kv "$WAN_PARAM_FILE" "$1" "$2" 0644 || done_ok "wan-param $1=$2" unchanged
    done_ok "wan-param $1=$2" changed
}

op_update() {
    [ -f "$UPDATE_FILE" ] || die config_unavailable
    case "$1" in
        install_time)
            # One install time: the window opens then and closes an hour later.
            printf '%s\n' "$2" | grep -Eq '^([01][0-9]|2[0-3]):[0-5][0-9]$' || die invalid_value 64
            end=$(printf '%s\n' "$2" | awk -F: '{printf "%02d:%s\n", ($1 + 1) % 24, $2}')
            a=0; b=0
            set_kv "$UPDATE_FILE" safe_window_start "$2" 0600 && a=1
            set_kv "$UPDATE_FILE" safe_window_end "$end" 0600 && b=1
            [ "$a$b" != 00 ] || done_ok "update install_time=$2" unchanged
            done_ok "update install_time=$2" changed ;;
        safe_window_start|safe_window_end)
            printf '%s\n' "$2" | grep -Eq '^([01][0-9]|2[0-3]):[0-5][0-9]$' || die invalid_value 64
            other=safe_window_end; [ "$1" = safe_window_end ] && other=safe_window_start
            [ "$(awk -F= -v k="$other" '$1==k{print $2;exit}' "$UPDATE_FILE")" != "$2" ] || die invalid_window 64 ;;
        check_interval_seconds) valid_int_range "$2" 300 86400 || die invalid_value 64 ;;
        apply_window) case "$2" in window|any) ;; *) die invalid_value 64 ;; esac ;;
        update_method) case "$2" in full|files) ;; *) die invalid_value 64 ;; esac ;;
        *) die invalid_setting 64 ;;
    esac
    set_kv "$UPDATE_FILE" "$1" "$2" 0600 || done_ok "update $1=$2" unchanged
    done_ok "update $1=$2" changed
}

# ip-category NAME 0|1: 0 excludes the IP category from VPN routes.
op_ip_category() {
    printf '%s\n' "$1" | grep -Eq '^[a-z0-9][a-z0-9._-]{0,63}$' || die invalid_category 64
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    have=0; [ -f "$IP_EXCLUDED" ] && grep -Fqx -- "$1" "$IP_EXCLUDED" && have=1
    [ "$2" = 0 ] && [ "$have" = 1 ] && done_ok "ip-category $1=0" unchanged
    [ "$2" = 1 ] && [ "$have" = 0 ] && done_ok "ip-category $1=1" unchanged
    backup_file "$IP_EXCLUDED" || die backup_failed
    new_tmp "$IP_EXCLUDED" || die write_failed
    { [ ! -f "$IP_EXCLUDED" ] || grep -Fvx -- "$1" "$IP_EXCLUDED"; [ "$2" = 1 ] || printf '%s\n' "$1"; } > "$TMPFILE"
    [ "$(grep -c . "$TMPFILE")" -le 500 ] || die list_full
    install_tmp "$IP_EXCLUDED" 0644 || die write_failed
    done_ok "ip-category $1=$2" changed
}

# update-feed main|dev: which branch's signed feed the updater follows - «Стабильная»
# (main) or «Разработка» (dev).  beta is the retired channel: still accepted so an
# install that follows it keeps working and can be set back, never chosen for it.
# Only the branch in a standard raw.githubusercontent.com URL is replaced; the signed
# channel, the key and the sequence/anti-rollback checks stay as they are.
op_update_feed() {
    case "$1" in main|dev|beta) ;; *) die invalid_value 64 ;; esac
    [ -f "$UPDATE_FILE" ] || die config_unavailable
    url=$(awk -F= '$1=="manifest_url"{print substr($0,index($0,"=")+1);exit}' "$UPDATE_FILE")
    new=$(printf '%s\n' "$url" | sed -n -E "s#^(https://raw\.githubusercontent\.com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/)(main|beta|dev)(/updates/[a-z0-9-]+/update-manifest\.json)\$#\1$1\3#p")
    [ -n "$new" ] || die custom_manifest_url
    set_kv "$UPDATE_FILE" manifest_url "$new" 0600 || done_ok "update-feed $1" unchanged
    done_ok "update-feed $1" changed
}

# ---------- Tunnel for routes ----------
#
# Moves VWARD's routing to another WireGuard tunnel: the Keenetic DNS routes of
# the policy group and AdaptiveAuto are re-pointed (new route first, then the old
# one is withdrawn), device.conf records the tunnel and pins the policy group,
# and the profile must load with it.  While TXN=1 any exit (error or signal)
# undoes the executed steps in reverse order through the EXIT trap.  policy-sync
# then moves its own IP routes (owned.interface).

tunnel_undo() {
    # Undo the router steps recorded in the journal, newest first.  Every step is
    # attempted; returns 1 when any of them failed.
    undo_rc=0
    if [ -n "$JOURNAL" ] && [ -s "$JOURNAL" ]; then
        awk '{a[NR]=$0} END{for (i=NR;i>0;i--) print a[i]}' "$JOURNAL" |
            { bad=0; while IFS= read -r undo; do
                case "$undo" in
                    "SD-FILE-RESTORE "*)
                        sf_rest=${undo#SD-FILE-RESTORE }; sf_tab=$(printf '\t')
                        sf_to=${sf_rest%%"$sf_tab"*}; sf_from=${sf_rest#*"$sf_tab"}
                        if [ -L "$sf_to" ] || ! cp -p "$sf_from" "$sf_to.undo.$$" ||
                           ! mv -f "$sf_to.undo.$$" "$sf_to"; then bad=1; fi
                        rm -f "$sf_to.undo.$$"
                        ;;
                    "DOH-REMOVE "*) doh_remove "${undo#DOH-REMOVE }" || bad=1 ;;
                    "AGH-UNCERTAIN "*) bad=1 ;;
                    "AGH-RESTORE "*) f=${undo#AGH-RESTORE }
                        if [ -s "$f" ]; then
                            # The take wrote the list before into the same private directory.
                            VWARD_AGH_RECOVERY_DIR=${f%/*}; export VWARD_AGH_RECOVERY_DIR
                            agh_control smartdns-restore "$f" >/dev/null || bad=1
                            # Additive restore that did not give back the exact earlier rows
                            # (or could not prove it): the evidence must outlive this run.
                            printf '%s\n' "$AGH_OUT" | grep -qx 'RESTORE_EXACT=yes' || : > "${f%/*}/restore.inexact"
                            unset VWARD_AGH_RECOVERY_DIR
                        fi ;;
                    "AGH-PUT "*) agh_control smartdns-put "${undo#AGH-PUT }" >/dev/null || bad=1 ;;
                    "AGH-TAKE "*) f=${undo#AGH-TAKE }; cut -f1 "$f" > "$f.inc" && agh_control smartdns-take "$f.inc" "$f.undo" >/dev/null || bad=1 ;;
                    *" private-key "*|*" preshared-key "*) ndm_secret "$undo" || bad=1 ;;
                    *) ndm "$undo" || bad=1 ;;
                esac
              done; exit "$bad"; } || undo_rc=1
    fi
    case "$DEVCONF_EXISTED" in
        1) cp -p "$DEVCONF_ORIG" "$VWARD_DEVICE_CONFIG" || undo_rc=1 ;;
        0) rm -f "$VWARD_DEVICE_CONFIG" || undo_rc=1 ;;
    esac
    invalidate_device_map
    return "$undo_rc"
}

route_present() {
    # Only the top-level Default-policy block can confirm a global route.
    awk -v g="$1" -v t="$2" '
        /^[^ \t!]/ {global=($1=="dns-proxy" && NF==1); next}
        /^!/ {global=0; next}
        global && $1=="route" && $2=="object-group" && $3==g && $4==t {f=1}
        END{exit f ? 0 : 1}' "$RUNCFG"
}

# The Keenetic group "Мои домены" adds to.  Discovery picks it alone only while one
# group routes to the tunnel; with several (lists of Telegram, YouTube...) the owner
# chooses one of them, and the choice is pinned in device.conf.
policy_group_candidates() {
    awk -v i="$VWARD_TUNNEL_INTERFACE" -v d="$VWARD_TUNNEL_DEVICE" -v a="$ADAPTIVE_GROUP" '
        /^[^ \t!]/ {global=($1=="dns-proxy" && NF==1); next}
        /^!/ {global=0; next}
        global && $1=="route" && $2=="object-group" && ($4==i || $4==d) && $3!=a && !s[$3]++ {print $3}' "$RUNCFG"
}

op_policy_group() {
    case "$1" in ''|*[!A-Za-z0-9_.-]*) die invalid_value 64 ;; esac
    [ "$1" != "$ADAPTIVE_GROUP" ] || die invalid_value 64
    load_profile_base
    snapshot
    policy_group_candidates | grep -qxF "$1" || die group_not_routed
    change_lock
    set_kv "$VWARD_DEVICE_CONFIG" VWARD_POLICY_GROUP "$1" 0600 || done_ok "policy-group $1" unchanged
    invalidate_device_map
    (
        unset VWARD_POLICY_GROUP
        vward_profile_load >/dev/null 2>&1 && [ "$VWARD_POLICY_GROUP" = "$1" ]
    ) || die profile_verification_failed
    done_ok "policy-group $1" changed
}

op_tunnel() {
    case "$1" in ''|*[!A-Za-z0-9_./:-]*) die invalid_tunnel 64 ;; esac
    [ "${#1}" -le 64 ] || die invalid_tunnel 64
    # Not load_profile: the group of «Мои домены» is found from the routes when the profile
    # cannot tell (the old tunnel lost its settings with the USB stick, Viva 2026-10-18:
    # «группа маршрутизации не найдена» and no way to move off the dead tunnel).
    load_profile_base
    case "${VWARD_POLICY_GROUP:-}" in "$ADAPTIVE_GROUP"|*[!A-Za-z0-9_.-]*) VWARD_POLICY_GROUP= ;; esac
    OLD_IF=$VWARD_TUNNEL_INTERFACE OLD_DEV=$VWARD_TUNNEL_DEVICE GROUP=${VWARD_POLICY_GROUP:-} NEW_IF=$1
    [ "$NEW_IF" != "$OLD_IF" ] || done_ok "tunnel $NEW_IF" unchanged
    # tunnel NEW [all|own]: all moves every list and subnet of the old tunnel too.  A tunnel
    # left without settings carries nothing, so its routes always come along (Viva 2026-10-19:
    # 19 lists stayed on the dead OpkgTun2 after the switch).
    case "${2:-own}" in all) MOVE_ALL=1 ;; own) MOVE_ALL=0 ;; *) die invalid_arguments 64 ;; esac
    case "$OLD_IF" in OpkgTun[0-9]|OpkgTun[0-9][0-9]) engine_tunnel "$OLD_IF" || MOVE_ALL=1 ;; esac
    [ "$(awk -F= '$1=="FAILOPEN_ACTIVE"{print $2}' "$TUNNEL_GUARD_STATE" 2>/dev/null)" != 1 ] || die failopen_active

    invalidate_device_map
    map=$(vward_device_map 2>/dev/null) || die router_config_unavailable
    NEW_DEV=$(vward_map_vpns "$map" "${VWARD_WAN_DEVICE:-}" | awk -v n="$NEW_IF" '$1==n {print $2; exit}')
    vward_valid_ifname "$NEW_DEV" || die unknown_tunnel 64
    # A tunnel switched off carries nothing: the lists would lose their route.
    [ "$(vward_interface_state "$NEW_IF" 2>/dev/null | head -n 1)" != down ] || die tunnel_off 64

    change_lock
    mkdir -p "$POLICY_STATE" && vward_lock_take "$POLICY_STATE/lock" || die policy_sync_busy 75
    POLICY_LOCKED=1
    JOURNAL=$(mktemp /tmp/vward-console-tunnel.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    DEVCONF_ORIG=$(mktemp /tmp/vward-console-devconf.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    TXN=1
    snapshot
    [ -n "$GROUP" ] || GROUP=$(awk -v g2="$ADAPTIVE_GROUP" -v i="$OLD_IF" -v d="$OLD_DEV" '
        /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" && $3 != g2 && ($4 == i || $4 == d) && $3 ~ /^[A-Za-z0-9_.-]+$/ {print $3; exit}' "$RUNCFG")

    # ctx<TAB>group<TAB>target<TAB>options for every VWARD group routed to the old tunnel.
    moves=$(awk -v g1="$GROUP" -v g2="$ADAPTIVE_GROUP" -v i="$OLD_IF" -v d="$OLD_DEV" -v all="$MOVE_ALL" '
        /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1) ? "dns-proxy" : ""}
        /^!/ {ctx = ""}
        $1=="route" && $2=="object-group" && ($3==g1 || $3==g2 || (all == 1 && $3 ~ /^[A-Za-z0-9_.-]+$/)) && ($4==i || $4==d) {
            opt = ""; for (k = 5; k <= NF; k++) opt = opt (opt == "" ? "" : " ") $k
            print (ctx == "" ? "-" : ctx) "\t" $3 "\t" $4 "\t" (opt == "" ? "-" : opt)
        }' "$RUNCFG")
    tab=$(printf '\t')
    printf '%s\n' "$moves" | while IFS="$tab" read -r ctx g t opt; do
        [ -n "$g" ] || continue
        case "$opt" in -|auto|reject|"auto reject"|"reject auto") ;; *) exit 1 ;; esac
    done || die unsupported_route

    printf '%s\n' "$moves" > "$JOURNAL.moves"
    # The core moves the routes of all these groups as ONE batch per (old -> new) target, proven
    # and compensated by itself; the shell journal gets the same undo lines it would have
    # written, so a later failure (subnets, device.conf) still takes the routes back.
    CT_DONE=0
    if [ -s "$JOURNAL.moves" ] && ! awk -F '\t' 'NF && $1 != "dns-proxy" {f = 1} END {exit !f}' "$JOURNAL.moves"; then
        CT_DONE=1
        for ct_t in $(awk -F '\t' 'NF {print $3}' "$JOURNAL.moves" | awk '!s[$0]++'); do
            ct_nt=$NEW_IF; [ "$ct_t" = "$OLD_DEV" ] && [ "$OLD_DEV" != "$OLD_IF" ] && ct_nt=$NEW_DEV
            # shellcheck disable=SC2046
            core_list retarget "$ct_t" "$ct_nt" $(awk -F '\t' -v t="$ct_t" '$3 == t {print $2}' "$JOURNAL.moves")
            case $? in 0|1) ;; *) CT_DONE=0; break ;; esac
        done
        if [ "$CT_DONE" = 1 ]; then
            while IFS="$tab" read -r ctx g t opt; do
                [ -n "$g" ] || continue
                nt=$NEW_IF; [ "$t" = "$OLD_DEV" ] && [ "$OLD_DEV" != "$OLD_IF" ] && nt=$NEW_DEV
                echo "dns-proxy no route object-group $g $nt" >> "$JOURNAL"
            done < "$JOURNAL.moves"
            while IFS="$tab" read -r ctx g t opt; do
                [ -n "$g" ] || continue
                o=; [ "$opt" = - ] || o=" $opt"
                echo "dns-proxy route object-group $g $t$o" >> "$JOURNAL"
            done < "$JOURNAL.moves"
            snapshot
        fi
    fi
    # 1. New routes first, so the groups never lose their route.
    [ "$CT_DONE" = 1 ] || while IFS="$tab" read -r ctx g t opt; do
        [ -n "$g" ] || continue
        p=; [ "$ctx" = - ] || p="$ctx "
        o=; [ "$opt" = - ] || o=" $opt"
        nt=$NEW_IF; [ "$t" = "$OLD_DEV" ] && [ "$OLD_DEV" != "$OLD_IF" ] && nt=$NEW_DEV
        route_present "$g" "$nt" && continue
        ndm "${p}route object-group $g $nt$o" || die router_rejected
        echo "${p}no route object-group $g $nt" >> "$JOURNAL"
    done < "$JOURNAL.moves"
    # 2. Withdraw the old routes.
    [ "$CT_DONE" = 1 ] || while IFS="$tab" read -r ctx g t opt; do
        [ -n "$g" ] || continue
        p=; [ "$ctx" = - ] || p="$ctx "
        o=; [ "$opt" = - ] || o=" $opt"
        ndm "${p}no route object-group $g $t" || die router_rejected
        echo "${p}route object-group $g $t$o" >> "$JOURNAL"
    done < "$JOURNAL.moves"
    # 3. The router must show exactly the new routing.
    snapshot
    while IFS="$tab" read -r ctx g t opt; do
        [ -n "$g" ] || continue
        nt=$NEW_IF; [ "$t" = "$OLD_DEV" ] && [ "$OLD_DEV" != "$OLD_IF" ] && nt=$NEW_DEV
        route_present "$g" "$nt" && ! route_present "$g" "$t" || die verification_failed
    done < "$JOURNAL.moves"
    moved=$(grep -c . "$JOURNAL.moves")
    # 3a. Static subnets of the old tunnel (all only).  The routes policy-sync owns stay
    #     with it: --reconcile below moves them itself.
    : > "$JOURNAL.nets"
    if [ "$MOVE_ALL" = 1 ]; then
        awk -v i="$OLD_IF" -v d="$OLD_DEV" -v own="$POLICY_STATE/owned.dynamic.routes" "$ROUTE_AWK"'
            function plen(m,   a, n, k, b) {n = split(m, a, "."); b = 0
                for (k = 1; k <= n; k++) {while (a[k] >= 128) {b++; a[k] = (a[k] - 128) * 2} }
                return b}
            BEGIN {while ((getline l < own) > 0) o[l] = 1}
            $1 == "ip" && $2 == "route" && (rdev() == i || rdev() == d) && !(($3 "/" plen(rmask())) in o) {print $3 " " rmask() " " rdev()}' "$RUNCFG" > "$JOURNAL.nets"
    fi
    while read -r net mask t; do
        [ -n "$net" ] || continue
        nt=$NEW_IF; [ "$t" = "$OLD_DEV" ] && [ "$OLD_DEV" != "$OLD_IF" ] && nt=$NEW_DEV
        if ! subnet_present "$net" "$mask" "$nt"; then
            ndm "ip route $net $mask $nt auto" || die router_rejected
            echo "no ip route $net $mask $nt" >> "$JOURNAL"
        fi
        ndm "no ip route $net $mask $t" || die router_rejected
        echo "ip route $net $mask $t auto" >> "$JOURNAL"
    done < "$JOURNAL.nets"
    if [ -s "$JOURNAL.nets" ]; then
        snapshot
        while read -r net mask t; do
            [ -z "$net" ] || ! subnet_present "$net" "$mask" "$t" || die verification_failed
        done < "$JOURNAL.nets"
    fi
    nets=$(grep -c . "$JOURNAL.nets")
    # 3b. DNS through the old tunnel (all only, as the subnets).
    DNS_MOVED=0
    if [ "$MOVE_ALL" = 1 ]; then
        dns_on_move "$OLD_IF" "$NEW_IF"
        if [ "$DNS_MOVED" != 0 ]; then snapshot; ! dns_on_left "$OLD_IF" || die verification_failed; fi
    fi

    # 4. device.conf: the tunnel, and the policy group pinned so discovery no
    #    longer depends on which tunnel its route points to.
    DEVCONF_EXISTED=0
    if [ -f "$VWARD_DEVICE_CONFIG" ]; then
        cp -p "$VWARD_DEVICE_CONFIG" "$DEVCONF_ORIG" || die backup_failed
        DEVCONF_EXISTED=1
    fi
    backup_file "$VWARD_DEVICE_CONFIG" || die backup_failed
    new_tmp "$VWARD_DEVICE_CONFIG" || die write_failed
    { [ ! -f "$VWARD_DEVICE_CONFIG" ] || cat "$VWARD_DEVICE_CONFIG"; } | awk -v i="$NEW_IF" -v d="$NEW_DEV" -v g="$GROUP" '
        BEGIN {v["VWARD_TUNNEL_INTERFACE"]=i; v["VWARD_TUNNEL_DEVICE"]=d; if (g != "") v["VWARD_POLICY_GROUP"]=g}
        { k=$0; sub(/=.*/, "", k); if (k in v) { if (!(k in done)) print k "=" v[k]; done[k]=1; next } print }
        END {for (k in v) if (!(k in done)) print k "=" v[k]}' > "$TMPFILE" || die write_failed
    install_tmp "$VWARD_DEVICE_CONFIG" 0600 || die write_failed
    invalidate_device_map
    (
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
        vward_profile_load >/dev/null 2>&1 &&
            [ "$VWARD_TUNNEL_INTERFACE" = "$NEW_IF" ] && [ "$VWARD_TUNNEL_DEVICE" = "$NEW_DEV" ] &&
            { [ -z "$GROUP" ] || [ "$VWARD_POLICY_GROUP" = "$GROUP" ]; }
    ) || die profile_verification_failed

    # 5. Persist the router configuration; nothing half-applied survives a reboot.
    save_router || die config_save_failed
    TXN=0

    # 6. Runtime state belonged to the previous tunnel.
    if [ -s "$POLICY_STATE/owned.dynamic.routes" ] && [ ! -s "$POLICY_STATE/owned.interface" ]; then
        echo "$OLD_IF" > "$POLICY_STATE/owned.interface"
    fi
    rm -f "$TUNNEL_GUARD_STATE" "$TUNNEL_HEALTH_STATE"
    rm -rf "$POLICY_STATE/lock"; POLICY_LOCKED=0
    vward_lock_release "$CHANGE_LOCK"; LOCKED=0
    [ ! -x "$ROUTE_ENGINE_INIT" ] || "$ROUTE_ENGINE_INIT" restart </dev/null >/dev/null 2>&1 || true
    # IP routes follow in the background (policy-sync withdraws them from the old device).
    [ ! -x "$POLICY_SYNC_BIN" ] || (trap '' HUP; exec "$POLICY_SYNC_BIN" --reconcile) </dev/null >/dev/null 2>&1 &
    # The owner chose this tunnel: the guard does not take the routes back anywhere else.
    [ "${VWARD_TUNNEL_BY_GUARD:-}" = 1 ] || rm -f "${VWARD_TUNNEL_FALLBACK_STATE:-/opt/var/lib/vward/tunnel-guard/fallback}"
    done_ok "tunnel $OLD_IF($OLD_DEV) -> $NEW_IF($NEW_DEV) group=$GROUP routes=$moved subnets=$nets dns=$DNS_MOVED" changed
}

# ---------- Domain lists: around the tunnel or through it ----------
#
# A list routed around the tunnel (to the ISP, often with a Smart DNS such as
# Aeternia answering for some of its domains) can be moved into the tunnel and
# back.  Into the tunnel, the Smart DNS lines for the list's domains are taken
# out too: their answers point at the Smart DNS proxy, which does not serve
# connections arriving from the tunnel.  The previous route and those lines are
# kept in $LISTS_STATE/<group> and put back on return.  Every router step is
# journaled and undone in reverse on any failure, like op_tunnel.

valid_group() {
    case "$1" in ''|*[!A-Za-z0-9_.-]*) return 1 ;; esac
    [ "${#1}" -le 64 ] && [ "$1" != "$ADAPTIVE_GROUP" ]
}

group_route() {
    # group_route GROUP: "target<TAB>options" of the group's dns-proxy route.
    awk -v g="$1" '
        /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)}
        /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" && $3 == g {
            o = ""; for (k = 5; k <= NF; k++) o = o (o == "" ? "" : " ") $k
            print $4 "\t" (o == "" ? "-" : o); exit
        }' "$RUNCFG"
}

# All routes belong in the ownership identity, including conflicting/extra rows.
group_routes() {
    awk -v g="$1" '/^[^ \t!]/ {ctx=($1=="dns-proxy" && NF==1)} /^!/ {ctx=0}
        ctx && $1=="route" && $2=="object-group" && $3==g {
            o=""; for(k=5;k<=NF;k++) o=o (o==""?"":" ") $k
            print $4 "\t" (o==""?"-":o)
        }' "$RUNCFG" | sort
}

doh_lines() {
    # All dns-proxy https upstream lines, without indentation.
    awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "https" && $2 == "upstream" {sub(/^[ \t]+/, ""); print}' "$RUNCFG"
}

group_doh_lines() {
    # Smart DNS lines whose domain is a domain of GROUP or below one.
    { awk -v g="$1" '/^object-group fqdn / {cur = $3; next} /^!/ {cur = ""}
        cur == g && $1 == "include" {print "I " tolower($2)}' "$RUNCFG"
      doh_lines | awk '$(NF-1) == "domain" {print "D " $0}'; } |
    awk '$1 == "I" {inc[$2] = 1; next}
        {line = substr($0, 3); d = tolower($NF)
         while (d != "") { if (d in inc) {print line; break}
                           i = index(d, "."); d = i ? substr(d, i + 1) : "" }}'
}

doh_present() { doh_lines | grep -qxF -- "$1"; }

# doh_remove LINE: doh_remove_once, again when Keenetic kept the line (fix.34.1, r5): 25.10
# 14:58:01 «domain-list10 error=doh_remove_failed», the same change 55 s later went through -
# Keenetic was still taking another «https upstream» out. Up to 3 tries, VWARD_DOH_RETRY_DELAY
# seconds apart (3); a line gone meanwhile counts as removed; «other lines affected» is final.
doh_remove() {
    dr_try=1
    doh_remove_once "$1"; dr_res=$?
    while [ "$dr_res" = 1 ] && [ "$dr_try" -lt 3 ]; do
        sleep "${VWARD_DOH_RETRY_DELAY:-3}"
        dr_try=$((dr_try + 1))
        snapshot
        if doh_present "$1"; then doh_remove_once "$1"; dr_res=$?; else dr_res=0; fi
    done
    [ "$dr_try" = 1 ] || audit "doh_remove tries=$dr_try rc=$dr_res"
    return "$dr_res"
}

doh_remove_once() {
    # doh_remove_once LINE: take one Smart DNS line out.  Keenetic's delete syntax is
    # not documented for per-domain upstreams, so the forms are tried in turn and
    # each is verified; a form that also took other lines puts them back.
    # Returns 0 removed, 1 not removable, 2 other lines were affected.
    set -- "$1" $1
    dr_url=$4 dr_dom=$(eval "printf '%s' \"\${$#}\"")
    dr_on=$(printf '%s\n' "$1" | awk '{for (i = 1; i < NF; i++) if ($i == "on") {print $(i+1); exit}}')
    dr_before=$(mktemp /tmp/vward-console-doh.XXXXXX 2>/dev/null) || return 1
    snapshot; doh_lines > "$dr_before"
    dr_rc=1
    dr_other_lost=0
    for dr_form in "no $1" ${dr_on:+"no https upstream $dr_url on $dr_on domain $dr_dom"} "no https upstream $dr_url domain $dr_dom"; do
        ndm "dns-proxy $dr_form" || :
        snapshot
        while IFS= read -r dr_other; do
            [ "$dr_other" != "$1" ] || continue
            doh_present "$dr_other" && continue
            ndm "dns-proxy $dr_other" || :
            dr_other_lost=1
        done < "$dr_before"
        [ "$dr_other_lost" = 0 ] || snapshot
        doh_present "$1" || { dr_rc=0; break; }
    done
    if [ "$dr_rc" = 1 ] && [ "$dr_other_lost" = 0 ]; then
        doh_remove_url "$1" "$dr_url" "$dr_before"; dr_rc=$?
        [ "$dr_rc" != 2 ] || dr_other_lost=1
    fi
    rm -f "$dr_before"
    if [ "$dr_other_lost" = 1 ]; then
        # An unsafe form: leave the line as it was, the caller aborts.
        doh_present "$1" || ndm "dns-proxy $1" || :
        return 2
    fi
    return "$dr_rc"
}

# doh_remove_url LINE URL BEFORE: the form KeeneticOS 5.1.8 takes (owner, Viva 01.11.2026):
# «dns-proxy no https upstream URL». It takes EVERY line of that server at once, so it is used
# only as the last form and guarded:
# - the configuration read now must be the one the lines were taken from (BEFORE), else stop;
# - every other line of the same server is put back exactly as it was, unless the caller is
#   taking it out too (DOH_ALLOWED: a file of the lines of this operation);
# - lines of other servers must be untouched;
# - anything not as planned: every line of the server is put back, 2 (the caller aborts).
# Returns 0 removed, 1 not removable (nothing changed), 2 lines affected and restored.
doh_remove_url() {
    case "$2" in https://*) ;; *) return 1 ;; esac
    du_now=$(mktemp /tmp/vward-console-doh.XXXXXX 2>/dev/null) || return 1
    snapshot; doh_lines > "$du_now"
    # A changed or empty read: nothing is done (another program changed Keenetic meanwhile).
    if [ ! -s "$du_now" ] || ! cmp -s "$du_now" "$3"; then rm -f "$du_now"; return 1; fi
    # Lines of this server ($3 == URL) to put back, and lines of other servers to keep.
    awk -v u="$2" '$3 == u' "$du_now" > "$du_now.same"
    awk -v u="$2" '$3 != u' "$du_now" > "$du_now.other"
    awk -v t="$1" -v allowed="${DOH_ALLOWED:-}" '
        BEGIN {if (allowed != "") while ((getline l < allowed) > 0) ok[l] = 1}
        $0 != t && !($0 in ok)' "$du_now.same" > "$du_now.back"
    ndm "dns-proxy no https upstream $2" || :
    snapshot
    du_bad=0
    doh_lines | awk -v u="$2" '$3 != u' | cmp -s - "$du_now.other" || du_bad=1
    if [ "$du_bad" = 0 ]; then
        while IFS= read -r du_l; do
            [ -n "$du_l" ] || continue
            doh_present "$du_l" || ndm "dns-proxy $du_l" || { du_bad=1; break; }
        done < "$du_now.back"
        snapshot
    fi
    if [ "$du_bad" = 0 ]; then
        doh_present "$1" && du_bad=1
        while IFS= read -r du_l; do [ -z "$du_l" ] || doh_present "$du_l" || du_bad=1; done < "$du_now.back"
        doh_lines | awk -v u="$2" '$3 != u' | cmp -s - "$du_now.other" || du_bad=1
    fi
    if [ "$du_bad" = 1 ]; then
        # Not as planned: every line of the server back as it was (the target too).
        while IFS= read -r du_l; do
            [ -z "$du_l" ] || doh_present "$du_l" || ndm "dns-proxy $du_l" || :
        done < "$du_now.same"
        snapshot
        audit "doh_remove_url restored server lines=$(grep -c . "$du_now.same")"
        rm -f "$du_now" "$du_now.same" "$du_now.other" "$du_now.back"
        return 2
    fi
    audit "doh_remove_url removed=1 kept=$(grep -c . "$du_now.back") taken_with=$(($(grep -c . "$du_now.same") - $(grep -c . "$du_now.back") - 1))"
    rm -f "$du_now" "$du_now.same" "$du_now.other" "$du_now.back"
    return 0
}

# Smart DNS kept in AdGuard Home ([/domain/]https://...): the rows of a list sent
# into a tunnel go out there as they do in Keenetic, through the Ads component,
# which holds the AdGuard Home login and reads every change back.
ADS_CONTROL=${VWARD_ADS_CONTROL_BIN:-/opt/bin/vward-ads-privacy-control.sh}
agh_control() {
    [ -x "$ADS_CONTROL" ] || { AGH_ERR=smartdns_agh_unavailable; return 1; }
    ac_out=$("$ADS_CONTROL" agh "$@" 2>&1); ac_rc=$?
    AGH_OUT=$ac_out
    [ "$ac_rc" = 0 ] && printf '%s\n' "$ac_out" | grep -qx 'CONTROL=PASS' && return 0
    AGH_ERR=$(printf '%s\n' "$ac_out" | sed -n 's/^ERROR=//p' | head -n 1)
    case "$AGH_ERR" in adguard_auth_required|adguard_unavailable|upstream_file_unsupported|smartdns_not_configured|smartdns_domain_other_server|smartdns_binding_missing) ;; *) AGH_ERR=smartdns_agh_failed ;; esac
    return 1
}

agh_recovery_reserve() {
    [ ! -L "$BACKUP_DIR-recovery" ] || die backup_failed
    mkdir -p "$BACKUP_DIR-recovery" || die backup_failed
    SD_RECOVERY_DIR=$(umask 077; mktemp -d "$BACKUP_DIR-recovery/smartdns.XXXXXX") || die backup_failed
    printf '%s\n' "$1" > "$SD_RECOVERY_DIR/operation" || die write_failed
    # The router inverse and deferred state remain available after SIGKILL/reboot.
    cp "$JOURNAL" "$SD_RECOVERY_DIR/router.undo" || die backup_failed
    [ ! -f "$LISTS_STATE/${G:-}" ] || cp -p "$LISTS_STATE/$G" "$SD_RECOVERY_DIR/saved.before" || die backup_failed
}

agh_take() {
    # agh_take GROUP OUT: take the AdGuard Home Smart DNS rows of GROUP; pairs to OUT.
    : > "$2"
    awk -v g="$1" '/^object-group fqdn / {cur = $3; next} /^!/ {cur = ""} cur == g && $1 == "include" {print tolower($2)}' "$RUNCFG" > "$2.inc"
    command -v vward_agh_smartdns_domains >/dev/null 2>&1 || return 0
    # Nothing of the list in AdGuard Home: AdGuard Home is not asked at all.
    vward_agh_smartdns_domains | awk 'NR == FNR {inc[$1] = 1; next}
        {d = $1; while (d != "") {if (d in inc) {f = 1; exit} i = index(d, "."); d = i ? substr(d, i + 1) : ""}}
        END {exit f ? 0 : 1}' "$2.inc" - || return 0
    agh_recovery_reserve take
    printf 'AGH-RESTORE %s/pairs.tsv\n' "$SD_RECOVERY_DIR" >> "$JOURNAL" || die write_failed
    VWARD_AGH_RECOVERY_DIR=$SD_RECOVERY_DIR; export VWARD_AGH_RECOVERY_DIR
    agh_control smartdns-take "$2.inc" "$SD_RECOVERY_DIR/pairs.tsv" || { unset VWARD_AGH_RECOVERY_DIR; return 1; }
    unset VWARD_AGH_RECOVERY_DIR
    cp "$SD_RECOVERY_DIR/pairs.tsv" "$2" || die write_failed
}

wan_route_target() {
    # Where a list goes around the tunnel when nothing was recorded: the target
    # other lists already use for the ISP, else the WAN interface.
    t=$(awk -v w="$VWARD_WAN_INTERFACE" '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" && ($4 == "ISP" || $4 == w) {print $4; exit}' "$RUNCFG")
    printf '%s\n' "${t:-$VWARD_WAN_INTERFACE}"
}

# doh_drop_dead FILE doh|agh: lines of FILE whose Smart DNS server does not answer leave FILE
# (vward_doh_alive 1; «cannot tell» keeps them); their number is added to DOH_DEAD_N.
# doh lines: «https upstream URL ...»; agh pairs: «domain<TAB>URL».
# A saved URL is a return image, not current server authorization. In particular
# a healthy removed/replaced server must neither be probed nor resurrected.
doh_restore_allowed() {
    # New return images remember the explicit server selection at capture.
    # Removing/replacing that selection revokes the image, while a legacy
    # image with no configured server keeps its established liveness check.
    dra_proof=$(smartdns_saved_marker) || return 2
    if [ "$dra_proof" != - ]; then
        dra_now=$(smartdns_config_signature) || return 2
        [ "$dra_proof" = "$dra_now" ]; return $?
    fi
    dra_selected=$(smartdns_selected_url) || return 2
    if [ -n "$dra_selected" ]; then [ "$dra_selected" = "$1" ]; return $?; fi
    return 0
}
smartdns_selected_url() {
    if [ ! -e "$SMARTDNS_CONF" ] && [ ! -L "$SMARTDNS_CONF" ]; then return 0; fi
    [ -f "$SMARTDNS_CONF" ] && [ -r "$SMARTDNS_CONF" ] || return 1
    awk -F= '$1=="SMARTDNS_URL" {n++; v=substr($0,index($0,"=")+1)}
        END {if(n>1) exit 1; print v}' "$SMARTDNS_CONF"
}
smartdns_saved_marker() {
    if [ ! -e "${saved:-/dev/null}" ] && [ ! -L "${saved:-/dev/null}" ]; then printf '%s\n' -; return 0; fi
    [ -f "${saved:-/dev/null}" ] && [ -r "${saved:-/dev/null}" ] || return 1
    awk -F= '$1=="smartdns_config" {n++; v=substr($0,index($0,"=")+1)}
        END {if(n>1 || (n && (length(v)!=64 || v ~ /[^0-9a-f]/))) exit 1; print n?v:"-"}' "$saved"
}
smartdns_config_signature() {
    scs_url=$(smartdns_selected_url) || return 1
    scs_hash=$(printf '%s' "$scs_url" | sha256sum) || return 1
    printf '%s\n' "${scs_hash%% *}"
}
smartdns_return_marker() {
    srm_old=$(smartdns_saved_marker) || return 1
    if [ "$srm_old" != - ]; then printf 'smartdns_config=%s\n' "$srm_old"; return 0; fi
    [ -s "$JOURNAL.doh" ] || [ -s "$JOURNAL.agh" ] || return 0
    srm_new=$(smartdns_config_signature) || return 1
    printf 'smartdns_config=%s\n' "$srm_new"
}
doh_drop_dead() {
    [ -s "$1" ] || return 0
    : > "$1.keep" || die write_failed
    while IFS= read -r dd_l; do
        [ -n "$dd_l" ] || continue
        if [ "$2" = doh ]; then set -- "$1" "$2" $dd_l; dd_u=${5:-}; else dd_u=${dd_l#*"$tab"}; fi
        dd_allowed=0
        if [ -n "$dd_u" ]; then doh_restore_allowed "$dd_u" || dd_allowed=$?; fi
        [ "$dd_allowed" != 2 ] || die saved_state_unknown
        if [ "$dd_allowed" != 0 ]; then
            DOH_UNCONFIGURED_N=$((${DOH_UNCONFIGURED_N:-0} + 1))
            continue
        fi
        if [ -n "$dd_u" ] && command -v vward_doh_alive >/dev/null 2>&1 && { vward_doh_alive "$dd_u"; [ $? = 1 ]; }; then
            DOH_DEAD_N=$((${DOH_DEAD_N:-0} + 1))
            continue
        fi
        printf '%s\n' "$dd_l" >> "$1.keep" || die write_failed
    done < "$1"
    mv -f "$1.keep" "$1" || die write_failed
    [ -z "${DOH_UNCONFIGURED_N:-}" ] || audit "saved Smart DNS server no longer configured: $DOH_UNCONFIGURED_N rows not restored"
    [ -z "${DOH_DEAD_N:-}" ] || audit "smartdns server not answering: ${DOH_DEAD_N} line(s) not put back"
}

op_domain_list() {
    if [ "$2" = dns ] || [ -f "$LISTS_STATE.dns/$1" ]; then
        # The automatic guard does not change a selected DNS policy.
        [ "${VWARD_TUNNEL_BY_GUARD:-}" != 1 ] || die tunnel_route_policy_unverified 75
        list_dns_dispatch "$1" "$2"
    fi
    # domain-list GROUP vpn|bypass|TUNNEL: vpn is the VWARD tunnel.
    valid_group "$1" || die invalid_group 64
    case "$2" in ''|*[!A-Za-z0-9_.-]*) die invalid_value 64 ;; esac
    load_profile_base
    G=$1 TUN=$VWARD_TUNNEL_INTERFACE
    vward_valid_ndm_name "$TUN" || die tunnel_unavailable
    case "$2" in
        vpn|bypass) ;;
        *) is_tunnel "$2" || die unknown_tunnel 64; TUN=$2 ;;
    esac
    change_lock
    JOURNAL=$(mktemp /tmp/vward-console-lists.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    TXN=1
    snapshot
    grep -qx "object-group fqdn $G" "$RUNCFG" || die unknown_group 64
    if [ -n "${VWARD_SERVICE_ID:-}" ]; then
        service_pending_check
        sr_row=$(service_row "$VWARD_SERVICE_ID")
        [ "$(printf '%s' "$sr_row" | cut -f2)" = "$G" ] && service_owned "$G" || die service_reference_only 64
    fi
    tab=$(printf '\t')
    cur=$(group_route "$G")
    cur_t=${cur%%"$tab"*} cur_o=${cur#*"$tab"}
    [ -n "$cur" ] || cur_o=-
    saved="$LISTS_STATE/$G"

    # A guard's cached discovery can race an owner edit or a second writer.
    # Only an unambiguous ordinary AUTO route is eligible for this operation.
    # The full image is fresh under CHANGE. No fallback to a different DNS
    # policy, creation of a missing route or rewrite of Exclusive (auto reject).
    if [ "${VWARD_TUNNEL_BY_GUARD:-}" = 1 ]; then
        [ "$2" != bypass ] && [ -n "$cur_t" ] && is_tunnel "$cur_t" &&
            [ ! -L "$LISTS_STATE.dns" ] && [ ! -e "$LISTS_STATE.dns/$G" ] && [ ! -L "$LISTS_STATE.dns/$G" ] &&
            [ "$(list_domain_route_mode "$G")" = routed ] &&
            [ "$(group_routes "$G")" = "$cur_t${tab}auto" ] || die tunnel_route_policy_unverified 75
        [ "$cur_t" != "$TUN" ] || done_ok "domain-list $G $2 guard already routed" unchanged
        [ -n "${VWARD_GUARD_EXPECTED_FROM:-}" ] && [ "$cur_t" = "$VWARD_GUARD_EXPECTED_FROM" ] ||
            die tunnel_route_policy_unverified 75
    fi

    if [ "$2" != bypass ] && [ "$cur_t" != "$TUN" ] && [ -n "$cur_t" ] && is_tunnel "$cur_t"; then
        # From one tunnel to another: only the route moves, Smart DNS lines are already out.
        TXN=0
        # Guard-only retarget-auto requires the exact source and single AUTO
        # option in the Go writer's authoritative read and before-send CAS.
        # An older installed core refuses the unfamiliar operation; no fallback.
        if [ "${VWARD_TUNNEL_BY_GUARD:-}" = 1 ]; then
            core_list retarget-auto "$cur_t" "$TUN" "$G"
        else
            core_list route "$G" "$TUN"
        fi
        case $? in
            1) [ "${VWARD_TUNNEL_BY_GUARD:-}" != 1 ] || done_ok "domain-list $G $2 guard already routed by=core" unchanged
               [ -z "${VWARD_SERVICE_ID:-}" ] || service_claim "$G"
               done_ok "domain-list $G $2 route=$cur_t->$TUN by=core" changed ;;
            0) [ -z "${VWARD_SERVICE_ID:-}" ] || service_claim "$G"
               done_ok "domain-list $G $2 route=$cur_t->$TUN by=core" changed ;;
        esac
        TXN=1
        if [ "${VWARD_TUNNEL_BY_GUARD:-}" = 1 ]; then
            snapshot
            [ ! -L "$LISTS_STATE.dns" ] && [ ! -e "$LISTS_STATE.dns/$G" ] && [ ! -L "$LISTS_STATE.dns/$G" ] &&
                [ "$(list_domain_route_mode "$G")" = routed ] &&
                [ "$(group_routes "$G")" = "$cur_t${tab}auto" ] || die tunnel_route_policy_unverified 75
        fi
        ndm "dns-proxy route object-group $G $TUN auto" || die router_rejected
        echo "dns-proxy no route object-group $G $TUN" >> "$JOURNAL"
        ndm "dns-proxy no route object-group $G $cur_t" || die router_rejected
        o=; [ "$cur_o" = - ] || o=" $cur_o"
        echo "dns-proxy route object-group $G $cur_t$o" >> "$JOURNAL"
        snapshot
        route_present "$G" "$TUN" && ! route_present "$G" "$cur_t" || die verification_failed
        save_router || die config_save_failed
        TXN=0
        [ -z "${VWARD_SERVICE_ID:-}" ] || service_claim "$G"
        done_ok "domain-list $G $2 route=$cur_t->$TUN" changed
    fi

    if [ "$2" != bypass ] && [ "$cur_t" = "$TUN" ]; then
        # fix.35.5 (A9): the route already on the tunnel is not the whole answer - a Smart DNS row of
        # the list's domains still active (a move cut short) would answer them with the proxy. Only
        # those rows go now, added to the saved state; its «route=» (where the list came from) stays.
        group_doh_lines "$G" > "$JOURNAL.doh"
        agh_take "$G" "$JOURNAL.agh" || die "$AGH_ERR"
        if [ ! -s "$JOURNAL.doh" ] && [ ! -s "$JOURNAL.agh" ]; then TXN=0; done_ok "domain-list $G $2" unchanged; fi
        DOH_ALLOWED="$JOURNAL.doh"
        while IFS= read -r L; do
            [ -n "$L" ] || continue
            doh_present "$L" || { echo "dns-proxy $L" >> "$JOURNAL"; continue; }
            doh_remove "$L"; rc=$?
            [ "$rc" = 0 ] || { [ "$rc" = 2 ] && die doh_remove_unsafe; die doh_remove_failed; }
            echo "dns-proxy $L" >> "$JOURNAL"
        done < "$JOURNAL.doh"
        DOH_ALLOWED=
        snapshot
        while IFS= read -r L; do [ -z "$L" ] || ! doh_present "$L" || die verification_failed; done < "$JOURNAL.doh"
        return_marker=$(smartdns_return_marker) || die saved_state_unknown
        new_tmp "$saved" || die write_failed
        { if [ -f "$saved" ] && grep -q '^route=' "$saved"; then sed '/^smartdns_config=/d' "$saved"; else printf 'route=%s\tauto\n' "$(wan_route_target)"; fi
          [ -z "$return_marker" ] || printf '%s\n' "$return_marker"
          sed -n 's/^./doh=&/p' "$JOURNAL.doh"; sed -n 's/^./agh=&/p' "$JOURNAL.agh"; } | awk '!seen[$0]++' > "$TMPFILE" || die write_failed
        install_tmp "$saved" 0600 || die write_failed
        save_router || die config_save_failed
        TXN=0
        done_ok "domain-list $G $2 route=$TUN doh=$(grep -c . "$JOURNAL.doh") agh=$(grep -c . "$JOURNAL.agh")" changed
    fi
    if [ "$2" != bypass ]; then
        group_doh_lines "$G" > "$JOURNAL.doh"
        # 1. The tunnel route first, so the list never loses its route.
        ndm "dns-proxy route object-group $G $TUN auto" || die router_rejected
        echo "dns-proxy no route object-group $G $TUN" >> "$JOURNAL"
        if [ -n "$cur_t" ]; then
            ndm "dns-proxy no route object-group $G $cur_t" || die router_rejected
            o=; [ "$cur_o" = - ] || o=" $cur_o"
            echo "dns-proxy route object-group $G $cur_t$o" >> "$JOURNAL"
        fi
        # 2. Smart DNS answers would send the tunnel to the Smart DNS proxy.
        DOH_ALLOWED="$JOURNAL.doh"
        while IFS= read -r L; do
            [ -n "$L" ] || continue
            # Taken already with another line of this list (removal by server, doh_remove_url).
            doh_present "$L" || { echo "dns-proxy $L" >> "$JOURNAL"; continue; }
            doh_remove "$L"; rc=$?
            [ "$rc" = 0 ] || { [ "$rc" = 2 ] && die doh_remove_unsafe; die doh_remove_failed; }
            echo "dns-proxy $L" >> "$JOURNAL"
        done < "$JOURNAL.doh"
        DOH_ALLOWED=
        # 2b. The same rows kept in AdGuard Home.
        agh_take "$G" "$JOURNAL.agh" || die "$AGH_ERR"
        # 3. Verify, then remember how to come back.
        snapshot
        route_present "$G" "$TUN" || die verification_failed
        [ -z "$cur_t" ] || ! route_present "$G" "$cur_t" || die verification_failed
        while IFS= read -r L; do [ -z "$L" ] || ! doh_present "$L" || die verification_failed; done < "$JOURNAL.doh"
        return_marker=$(smartdns_return_marker) || die saved_state_unknown
        new_tmp "$saved" || die write_failed
        { printf 'route=%s\t%s\n' "${cur_t:--}" "$cur_o"
          [ -z "$return_marker" ] || printf '%s\n' "$return_marker"
          sed -n 's/^./doh=&/p' "$JOURNAL.doh"; sed -n 's/^./agh=&/p' "$JOURNAL.agh"; } > "$TMPFILE" || die write_failed
        install_tmp "$saved" 0600 || die write_failed
        detail="route=${cur_t:--}->$TUN doh=$(grep -c . "$JOURNAL.doh") agh=$(grep -c . "$JOURNAL.agh")"
    else
        rt=$(sed -n 's/^route=//p' "$saved" 2>/dev/null)
        if [ -n "$rt" ]; then new_t=${rt%%"$tab"*} new_o=${rt#*"$tab"}; else new_t=$(wan_route_target) new_o=auto; fi
        { [ -n "$cur_t" ] && is_tunnel "$cur_t"; } || { TXN=0; done_ok "domain-list $G bypass" unchanged; }
        TUN=$cur_t
        sed -n 's/^doh=//p' "$saved" 2>/dev/null > "$JOURNAL.doh"
        sed -n 's/^agh=//p' "$saved" 2>/dev/null > "$JOURNAL.agh"
        # A Smart DNS server that does not answer gets no domains back (01.11.2026: the
        # subscription ended, the saved lines came back and 8 domains stopped resolving for every
        # client): they stay on the ordinary DNS; the saved state goes with this switch.
        if [ "${VWARD_SERVICE_DISCARD_DNS:-0}" = 1 ] && [ -n "${VWARD_SERVICE_ID:-}" ]; then
            : > "$JOURNAL.doh"; : > "$JOURNAL.agh"
        else
            doh_drop_dead "$JOURNAL.doh" doh; doh_drop_dead "$JOURNAL.agh" agh
        fi
        if [ "$new_t" != - ]; then
            o=; [ "$new_o" = - ] || o=" $new_o"
            ndm "dns-proxy route object-group $G $new_t$o" || die router_rejected
            echo "dns-proxy no route object-group $G $new_t" >> "$JOURNAL"
        fi
        ndm "dns-proxy no route object-group $G $TUN" || die router_rejected
        echo "dns-proxy route object-group $G $TUN auto" >> "$JOURNAL"
        while IFS= read -r L; do
            [ -n "$L" ] || continue
            doh_present "$L" && continue
            out=$("$NDMC" -c "dns-proxy $L" 2>&1)
            case "$out" in *"limit exceeded"*) die doh_limit ;; esac
            printf '%s\n' "$out" | grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command|not found)' && die router_rejected
            echo "DOH-REMOVE $L" >> "$JOURNAL"
        done < "$JOURNAL.doh"
        if [ -s "$JOURNAL.agh" ]; then
            agh_recovery_reserve put
            cp "$JOURNAL.agh" "$SD_RECOVERY_DIR/pairs.tsv" || die backup_failed
            # A put may encounter preexisting rows. Broad domain removal is not
            # a safe inverse. Keep before/planned evidence and fail closed on a
            # later error, rather than deleting another owner's upstream.
            printf 'AGH-UNCERTAIN %s\n' "$SD_RECOVERY_DIR" >> "$JOURNAL" || die write_failed
            VWARD_AGH_RECOVERY_DIR=$SD_RECOVERY_DIR
            export VWARD_AGH_RECOVERY_DIR
            agh_control smartdns-put "$SD_RECOVERY_DIR/pairs.tsv" || die "$AGH_ERR"
        fi
        snapshot
        [ "$new_t" = - ] || route_present "$G" "$new_t" || die verification_failed
        ! route_present "$G" "$TUN" || die verification_failed
        while IFS= read -r L; do [ -z "$L" ] || doh_present "$L" || die verification_failed; done < "$JOURNAL.doh"
        detail="route=$TUN->$new_t doh=$(grep -c . "$JOURNAL.doh") agh=$(grep -c . "$JOURNAL.agh")${DOH_DEAD_N:+ smartdns_dead=$DOH_DEAD_N}"
    fi

    save_router || die config_save_failed
    TXN=0
    [ "$2" != bypass ] || rm -f "$saved"
    [ -z "${VWARD_SERVICE_ID:-}" ] || service_claim "$G"
    done_ok "domain-list $G $2 $detail" changed
}

op_domain_list_watch() {
    valid_group "$1" || die invalid_group 64
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    if [ "$2" = 1 ] && [ -f "$LISTS_STATE.dns/$1" ]; then
        list_dns_dispatch "$1" auto
    fi
    change_lock
    set_kv "$LISTS_CONF" "watch.$1" "$2" 0644 || done_ok "domain-list-watch $1 $2" unchanged
    # The route engine rebuilds its watch map on the next group refresh.
    mkdir -p "$ROUTE_STATE" 2>/dev/null && echo 0 > "$REFRESH_TS" 2>/dev/null
    done_ok "domain-list-watch $1 $2" changed
}

# ---------- Domain lists under VWARD's management (r-lists, owner 2026-11-01) ----------
#
# A list is VWARD's to steer only when the owner made it so: taken under management here
# (managed.G=1, list-adopt) or already switched by the owner through VWARD (a watch key or
# a saved return route). A catalog service's list goes with its service, AdaptiveAuto with
# the route engine, «Мои домены» is always the tunnel; Keenetic's own and unknown lists are
# never touched - a number or a name proves nothing. No new way of writing to Keenetic:
# the route goes through the domain-list writer (journal, verification, undo), the rest is
# VWARD's own lists.conf.
list_managed() {
    lm_saved=0; [ ! -f "$LISTS_STATE/$1" ] || lm_saved=1
    { [ -r "$LISTS_CONF" ] && cat "$LISTS_CONF"; } 2>/dev/null |
        awk -F= -v g="$1" -v s="$lm_saved" '$1 == "managed." g {m = $2} $1 == "watch." g {w = 1}
            END {exit (m == "1" || (m != "0" && (w || s))) ? 0 : 1}'
}
list_steerable() {
    # list_steerable GROUP: dies unless the group may be steered or taken under management.
    valid_group "$1" || die invalid_group 64
    load_profile_base
    [ "$1" != "${VWARD_POLICY_GROUP:-}" ] || die invalid_group 64
    ! awk -F '\t' -v g="$1" '$2 == g {f = 1} END {exit f ? 0 : 1}' "$SERVICES_STATE" 2>/dev/null || die service_list 64
}

# list-adopt GROUP 1|0: the owner takes an existing list under VWARD's management (or gives
# it back). Only VWARD's lists.conf changes; the router is only read (the list must exist).
op_list_adopt() {
    list_steerable "$1"
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    change_lock
    [ "$2" != 0 ] || list_dns_inactive "$1"
    if [ "$2" = 1 ]; then
        snapshot
        grep -qx "object-group fqdn $1" "$RUNCFG" || die unknown_group 64
    fi
    set_kv "$LISTS_CONF" "managed.$1" "$2" 0644 || done_ok "list-adopt $1 $2" unchanged
    done_ok "list-adopt $1 $2" changed
}

# list-mode GROUP auto|vpn|bypass: one managed list's way. auto - VWARD's own policy decides
# (the route engine's watch on; the route and the domains stay). vpn / bypass - the route
# first through the domain-list writer, then the watch off: a refused route leaves the list
# exactly as it was; a watch that could not be switched off after a moved route is reported
# as list_mode_partial (the route is moved and verified, the engine may still move it).
op_list_mode() {
    list_steerable "$1"
    case "$2" in auto|vpn|bypass|dns) ;; *) die invalid_value 64 ;; esac
    list_managed "$1" || die list_not_managed 64
    if [ "$2" = dns ] || [ -f "$LISTS_STATE.dns/$1" ]; then
        list_dns_dispatch "$1" "$2"
    fi
    if [ "$2" = auto ]; then
        lm_out=$(sh "$0" domain-list-watch "$1" 1 2>/dev/null); lm_rc=$?
        [ "$lm_rc" = 0 ] || die "$(printf '%s\n' "$lm_out" | sed -n 's/^error=//p' | tail -n 1 | tr -cd 'a-z0-9_')" "$lm_rc"
        done_ok "list-mode $1 auto" "$(printf '%s\n' "$lm_out" | sed -n 's/^result=//p' | tail -n 1)"
    fi
    lm_out=$(sh "$0" domain-list "$1" "$2" 2>/dev/null); lm_rc=$?
    if [ "$lm_rc" != 0 ]; then
        lm_err=$(printf '%s\n' "$lm_out" | sed -n 's/^error=//p' | tail -n 1 | tr -cd 'a-z0-9_')
        die "${lm_err:-router_rejected}" "$lm_rc"
    fi
    lm_route=$(printf '%s\n' "$lm_out" | sed -n 's/^result=//p' | tail -n 1)
    lm_w=$(sh "$0" domain-list-watch "$1" 0 2>/dev/null) || die list_mode_partial
    lm_wr=$(printf '%s\n' "$lm_w" | sed -n 's/^result=//p' | tail -n 1)
    [ "$lm_route" = unchanged ] && [ "$lm_wr" = unchanged ] && done_ok "list-mode $1 $2" unchanged
    done_ok "list-mode $1 $2" changed
}

list_dns_scope() {
    { service_signature "$LD_GROUP" | sed 's/^/G /'; doh_lines | sed 's/^/D /'
      # DNS is global: another group's membership can revoke exclusive domain
      # ownership while we write. Keep it in transaction images, not long-lived proof.
      awk -v g="$LD_GROUP" '/^object-group fqdn / {cur=$3; if(cur!=g) print "O group " cur}
          /^!/ {cur=""} cur!="" && cur!=g && $1=="include" {print "O " cur " " tolower($2)}' "$RUNCFG"
    } | LC_ALL=C sort
}

list_dns_exclusive() {
    awk -v g="$LD_GROUP" 'FILENAME==ARGV[1] {want[$0]=1; next}
        /^object-group fqdn / {cur=$3} /^!/ {cur=""}
        cur!="" && cur!=g && $1=="include" {d=tolower($2); sub(/^\*\./,"",d); for(h in want)
            if(d==h || (length(d)>length(h) && substr(d,length(d)-length(h))=="." h) ||
               (length(h)>length(d) && substr(h,length(h)-length(d))=="." d)) bad=1}
        END {exit bad}' "$RUNCFG.domains" "$RUNCFG"
}

list_dns_read_scope() {
    "$NDMC" -c 'show running-config' > "$RUNCFG" 2>/dev/null &&
        config_snapshot_valid "$RUNCFG" && list_dns_scope > "$LD_DIR/current"
}

list_dns_step() {
    # Exact scope images bracket each write; inverse is durable BEFORE the command.
    list_dns_read_scope && cmp -s "$LD_DIR/current" "$LD_DIR/state.$LD_N" || die list_dns_concurrent
    LD_NEXT=$((LD_N + 1))
    printf '%s\n' "$3" > "$LD_DIR/line" || die write_failed
    if [ "$1" = add ]; then
        { cat "$LD_DIR/state.$LD_N"; cat "$LD_DIR/line"; } | LC_ALL=C sort -u > "$LD_DIR/state.$LD_NEXT"
    else
        awk 'FILENAME==ARGV[1] {d=$0; next} $0!=d' "$LD_DIR/line" "$LD_DIR/state.$LD_N" > "$LD_DIR/state.$LD_NEXT"
    fi
    printf '%s\n' "$4" > "$LD_DIR/inverse.$LD_NEXT" || die write_failed
    LD_N=$LD_NEXT
    [ "${VWARD_JOURNAL_SYNC:-1}" = 0 ] || sync
    ld_rc=0
    case "$2" in
        'REMOVE-DNS '*) doh_remove "${2#REMOVE-DNS }" || ld_rc=1 ;;
        *) ndm "$2" || ld_rc=1 ;;
    esac
    # Never echo a private DoH URL or Keenetic's reply through die/audit.
    # shellcheck disable=SC2034 # consumed by the caller's error renderer
    NDM_CMD='' NDM_REPLY=''
    [ "$ld_rc" = 0 ] || die list_dns_write_failed
    list_dns_read_scope && cmp -s "$LD_DIR/current" "$LD_DIR/state.$LD_N" || die list_dns_verification_failed
}

list_dns_file_before() {
    [ ! -L "$1" ] || die unsafe_target
    if [ -e "$1" ]; then
        [ -f "$1" ] && cp -p "$1" "$LD_DIR/$2.before" || die backup_failed
    else
        : > "$LD_DIR/$2.absent" || die write_failed
    fi
}

list_dns_file_same() {
    [ ! -L "$1" ] || return 1
    if [ -f "$LD_DIR/$2.absent" ]; then [ ! -e "$1" ]
    else cmp -s "$1" "$LD_DIR/$2.before"; fi
}

list_dns_file_restore() {
    list_dns_file_same "$1" "$2" && return 0
    # Only our own written postimage may be replaced; external edits survive.
    [ -f "$LD_DIR/$2.after" ] && [ ! -L "$1" ] && cmp -s "$1" "$LD_DIR/$2.after" || return 1
    if [ -f "$LD_DIR/$2.absent" ]; then rm -f "$1"
    else cp -p "$LD_DIR/$2.before" "$1.undo.$$" && mv -f "$1.undo.$$" "$1"; fi
}

list_dns_rollback() {
    list_dns_read_scope || return 1
    ld_at=$LD_N
    while [ "$ld_at" -ge 0 ]; do
        cmp -s "$LD_DIR/current" "$LD_DIR/state.$ld_at" && break
        ld_at=$((ld_at - 1))
    done
    # Unknown state (lost read or concurrent owner edit): keep evidence, no replay.
    [ "$ld_at" -ge 0 ] || return 1
    while [ "$ld_at" -gt 0 ]; do
        list_dns_read_scope && cmp -s "$LD_DIR/current" "$LD_DIR/state.$ld_at" || return 1
        ld_inverse=$(cat "$LD_DIR/inverse.$ld_at") || return 1
        case "$ld_inverse" in
            'REMOVE-DNS '*) doh_remove "${ld_inverse#REMOVE-DNS }" >/dev/null 2>&1 || return 1 ;;
            *) ndm "$ld_inverse" >/dev/null 2>&1 || return 1 ;;
        esac
        ld_at=$((ld_at - 1))
        list_dns_read_scope && cmp -s "$LD_DIR/current" "$LD_DIR/state.$ld_at" || return 1
    done
    list_dns_file_restore "$LISTS_CONF" conf && list_dns_file_restore "$LD_PROOF" proof &&
        save_router || return 1
    rm -rf "${LD_DIR:?}"
    LD_DIR=
}

op_list_dns() {
    list_steerable "$1"
    list_managed "$1" || die list_not_managed 64
    case "$2" in dns|vpn|bypass|auto) ;; *) is_tunnel "$2" || die invalid_value 64 ;; esac
    [ "$2" != dns ] || smartdns_need_on
    [ "${EDIT_LOCKED:-0}" = 1 ] || edit_lock
    change_lock
    snapshot
    LD_GROUP=$1 LD_MODE=$2 LD_N=0
    LD_PROOF="$LISTS_STATE.dns/$LD_GROUP"
    [ ! -L "$LISTS_STATE.dns" ] && [ ! -L "$LD_PROOF" ] || die unsafe_target
    group_domains "$LD_GROUP" > "$RUNCFG.domains"
    [ -s "$RUNCFG.domains" ] || die empty_list 64
    # This applies on exit too: a later foreign reference revokes compensation rights.
    list_dns_exclusive || die list_dns_shared_domain 75
    # Reuse an owned DNS decision only while its exact group/route proof matches.
    if [ -f "$LD_PROOF" ]; then
        service_signature "$LD_GROUP" > "$RUNCFG.identity"
        ld_old_identity=$(sed -n 's/^G //p' "$LD_PROOF" | service_canonical) || die list_dns_reference_only 75
        [ "$ld_old_identity" = "$(cat "$RUNCFG.identity")" ] || die list_dns_reference_only 75
        while IFS= read -r ld_line; do
            case "$ld_line" in 'D '*) doh_present "${ld_line#D }" || die list_dns_reference_only 75 ;; esac
        done < "$LD_PROOF"
    fi
    if [ "$LD_MODE" = dns ]; then
        ld_url=$(awk -F= '$1=="SMARTDNS_URL" {print substr($0,index($0,"=")+1); exit}' "$SMARTDNS_CONF" 2>/dev/null)
        [ -n "$ld_url" ] || die smartdns_not_configured
        VWARD_DOH_ALIVE_FRESH=1 vward_doh_alive "$ld_url"; ld_alive=$?
        case "$ld_alive" in 0) ;; 1) die smartdns_dead ;; *) die smartdns_unknown ;; esac
        ld_target=$(wan_route_target)
    else
        case "$LD_MODE" in vpn) ld_target=$VWARD_TUNNEL_INTERFACE ;; bypass|auto) ld_target=$(wan_route_target) ;; *) ld_target=$LD_MODE ;; esac
    fi
    ld_current=$(group_route "$LD_GROUP"); ld_tab=$(printf '\t')
    ld_cur=${ld_current%%"$ld_tab"*}; ld_opt=${ld_current#*"$ld_tab"}
    [ "$(group_routes "$LD_GROUP" | grep -c .)" -le 1 ] || die list_dns_reference_only 75
    [ -z "$ld_cur" ] || [ "$ld_cur" = "$ld_target" ] || is_tunnel "$ld_cur" ||
        [ "$ld_cur" = "$(wan_route_target)" ] || die list_dns_reference_only 75
    # A durable private reservation is also the existing global routing recovery barrier.
    umask 077
    mkdir -p "$BACKUP_DIR-recovery" || die backup_failed
    LD_DIR=$(mktemp -d "$BACKUP_DIR-recovery/smartdns.XXXXXX") || die backup_failed
    printf 'list-dns %s %s\n' "$LD_GROUP" "$LD_MODE" > "$LD_DIR/operation" || die write_failed
    list_dns_scope > "$LD_DIR/state.0" || die write_failed
    cp "$RUNCFG" "$LD_DIR/config.before" || die backup_failed
    list_dns_file_before "$LISTS_CONF" conf
    list_dns_file_before "$LD_PROOF" proof
    : > "$LD_DIR/owned"
    [ ! -f "$LD_PROOF" ] || sed -n 's/^D //p' "$LD_PROOF" > "$LD_DIR/owned"
    LD_TXN=1
    # Preflight every domain/slot BEFORE any route or DNS mutation.
    : > "$LD_DIR/add"
    if [ "$LD_MODE" = dns ]; then
        ld_used=$(doh_lines | grep -c .); ld_need=0
        ld_tpl=$(doh_lines | awk '$(NF-1)=="domain" {NF-=1; print; exit}')
        # The URL stays in a private input file, never in awk's arguments.
        printf '%s\n' "$ld_url" > "$LD_DIR/url"
        while IFS= read -r ld_domain; do
            valid_domain "$ld_domain" || die invalid_domain 64
            ld_existing=$(doh_lines | awk -v d="$ld_domain" '$(NF-1)=="domain" && $NF==d')
            if [ -n "$ld_existing" ]; then
                printf '%s\n' "$ld_existing" > "$LD_DIR/existing"
                awk 'FILENAME==ARGV[1] {u=$0; next} $3!=u {bad=1} END{exit bad}' "$LD_DIR/url" "$LD_DIR/existing" || die list_dns_conflict 75
                continue
            fi
            ld_need=$((ld_need + 1))
            if [ -n "$ld_tpl" ]; then
                printf '%s\n' "$ld_tpl" | awk -v d="$ld_domain" 'BEGIN{getline u < ARGV[1]; ARGV[1]=""} {$3=u; print $0 " " d}' "$LD_DIR/url" >> "$LD_DIR/add"
            else
                printf 'https upstream %s dnsm on %s domain %s\n' "$ld_url" "$ld_target" "$ld_domain" >> "$LD_DIR/add"
            fi
        done < "$RUNCFG.domains"
        [ $((ld_used + ld_need)) -le "$SMARTDNS_KEENETIC_MAX" ] || die smartdns_keenetic_full 75
    fi
    if [ "$LD_MODE" != dns ]; then
        while IFS= read -r ld_line; do
            [ -n "$ld_line" ] || continue
            list_dns_step remove "REMOVE-DNS $ld_line" "D $ld_line" "dns-proxy $ld_line"
        done < "$LD_DIR/owned"
        # Remaining matching rows are references owned elsewhere, never delete them.
        [ -z "$(group_doh_lines "$LD_GROUP")" ] || die list_dns_reference_only 75
    fi
    if [ "$ld_cur" != "$ld_target" ]; then
        list_dns_step add "dns-proxy route object-group $LD_GROUP $ld_target auto" "G route=$ld_target${ld_tab}auto" "dns-proxy no route object-group $LD_GROUP $ld_target"
        if [ -n "$ld_cur" ]; then
            ld_old_opts=; [ "$ld_opt" = - ] || ld_old_opts=" $ld_opt"
            list_dns_step remove "dns-proxy no route object-group $LD_GROUP $ld_cur" "G route=$ld_cur$ld_tab$ld_opt" "dns-proxy route object-group $LD_GROUP $ld_cur$ld_old_opts"
        fi
    fi
    while IFS= read -r ld_line; do
        [ -n "$ld_line" ] || continue
        list_dns_step add "dns-proxy $ld_line" "D $ld_line" "REMOVE-DNS $ld_line"
        printf '%s\n' "$ld_line" >> "$LD_DIR/owned"
    done < "$LD_DIR/add"
    ld_watch=0; [ "$LD_MODE" != auto ] || ld_watch=1
    { [ ! -f "$LISTS_CONF" ] || cat "$LISTS_CONF"; } |
        awk -F= -v k="watch.$LD_GROUP" -v v="$ld_watch" '$1==k {next} {print} END{print k "=" v}' > "$LD_DIR/conf.after"
    if [ "$LD_MODE" = dns ]; then
        { service_signature "$LD_GROUP" | sed 's/^/G /'; sed 's/^/D /' "$LD_DIR/owned"; } > "$LD_DIR/proof.after"
    else
        # Empty proof is atomically written first; deletion follows a successful commit.
        : > "$LD_DIR/proof.after"
    fi
    list_dns_file_same "$LISTS_CONF" conf && list_dns_file_same "$LD_PROOF" proof || die list_dns_concurrent
    ld_changed=$LD_N
    cmp -s "$LD_DIR/conf.after" "$LISTS_CONF" && cmp -s "$LD_DIR/proof.after" "$LD_PROOF" || ld_changed=$((ld_changed + 1))
    new_tmp "$LISTS_CONF" && cp "$LD_DIR/conf.after" "$TMPFILE" && install_tmp "$LISTS_CONF" 0644 || die write_failed
    mkdir -p "$LISTS_STATE.dns" && chmod 0700 "$LISTS_STATE.dns" || die write_failed
    new_tmp "$LD_PROOF" && cp "$LD_DIR/proof.after" "$TMPFILE" && install_tmp "$LD_PROOF" 0600 || die write_failed
    list_dns_read_scope && cmp -s "$LD_DIR/current" "$LD_DIR/state.$LD_N" || die list_dns_concurrent
    save_router || die config_save_failed
    # shellcheck disable=SC2034 # consumed by the caller's EXIT trap
    LD_TXN=0
    [ "$LD_MODE" = dns ] || rm -f "$LD_PROOF"
    rm -rf "${LD_DIR:?}"; LD_DIR=
    [ "$ld_changed" != 0 ] || done_ok "list-mode $LD_GROUP $LD_MODE" unchanged
    done_ok "list-mode $LD_GROUP $LD_MODE" changed
}

list_dns_dispatch() {
    op_list_dns "$1" "$2"
}

# Editing an active DNS list would invalidate the exact ownership proof while
# leaving its global DNS rows behind. First select another path explicitly.
list_dns_inactive() {
    [ ! -e "$LISTS_STATE.dns/$1" ] && [ ! -L "$LISTS_STATE.dns/$1" ] || die list_dns_active 75
}

# ---------- Services (catalog from iplist) ----------
# A service switched on is a Keenetic domain list VWARD makes itself (domain-listN,
# described with the service's name), routed like any other list, so it shows in
# Keenetic's own web interface too.  enabled.tsv: ID<TAB>GROUP<TAB>auto|TUNNEL.
SERVICES_ETC="$ETC/services"
SERVICES_STATE="$SERVICES_ETC/enabled.tsv"
SERVICES_BUNDLED=${VWARD_SERVICES_BUNDLED:-/opt/share/vward/console/services-catalog.json}
SERVICES_FETCHED=${VWARD_SERVICES_FETCHED:-/opt/var/lib/vward/services/catalog.json}
SERVICES_URL=${VWARD_SERVICES_URL:-https://raw.githubusercontent.com/Ziegfe1d/VWARD/services-catalog/services-catalog.json}
SERVICE_LIMIT=300

# services_valid FILE: the catalog shape the Panel relies on; names and domains
# that go into Keenetic commands are checked again where they are used.
services_valid() {
    [ -s "$1" ] && [ "$(wc -c < "$1")" -le 524288 ] || return 1
    "$JQ" -e '.schema == 1 and (.services | type) == "array" and (.services | length) > 0 and
        all(.services[]; (.id | type) == "string" and (.title | type) == "string" and (.title | length) <= 64 and
            (.category | type) == "string" and (.domains | type) == "array" and (.domains | length) > 0)' "$1" >/dev/null 2>&1 || return 1
    # Entware jq has no regex functions: names are checked here.
    ! "$JQ" -r '.services[].id' "$1" | grep -Evq '^[a-z0-9][a-z0-9.@_-]{0,62}$' || return 1
    ! "$JQ" -r '.services[].title' "$1" | grep -Eq '["\\[:cntrl:]]|^$'
}

services_catalog() {
    if services_valid "$SERVICES_FETCHED"; then echo "$SERVICES_FETCHED"
    elif services_valid "$SERVICES_BUNDLED"; then echo "$SERVICES_BUNDLED"
    else return 1; fi
}

service_row() { [ -f "$SERVICES_STATE" ] && awk -F'\t' -v i="$1" '$1 == i {print; exit}' "$SERVICES_STATE"; }

# service_state_set ID [GROUP PIN]: replace or drop the service's row.
service_state_set() {
    mkdir -p "$SERVICES_ETC" || die write_failed
    new_tmp "$SERVICES_STATE" || die write_failed
    { [ -f "$SERVICES_STATE" ] && awk -F'\t' -v i="$1" '$1 != i' "$SERVICES_STATE"
      [ -z "${2:-}" ] || printf '%s\t%s\t%s\n' "$1" "$2" "$3"; } > "$TMPFILE" || die write_failed
    service_txn_intend enabled "$SERVICES_STATE"
    install_tmp "$SERVICES_STATE" 0644 || die write_failed
}

free_list_name() {
    n=0
    while [ "$n" -lt 100 ]; do
        grep -qx "object-group fqdn domain-list$n" "$RUNCFG" || { echo "domain-list$n"; return 0; }
        n=$((n + 1))
    done
    return 1
}

# service_adopt TITLE DOMAINS: Keenetic's lists that already are this service (fix.34.1, b), the
# most complete first: «HITS GROUP» per line. The same description (case and spaces aside), or 80 %
# of the catalog's domains in it. Lists of other services switched on are not taken. Before, «on»
# without its row in enabled.tsv made another list: after the reinstall of 18.10 YouTube was
# domain-list1, 24 and 25. service_adopt=0 in domain-lists.conf turns it off.
service_adopt() {
    [ "$(awk -F= '$1 == "service_adopt" {print $2; exit}' "$LISTS_CONF" 2>/dev/null)" != 0 ] || return 0
    sa_taken=$([ ! -f "$SERVICES_STATE" ] || cut -f2 "$SERVICES_STATE" | tr '\n' ' ')
    awk -v t="$1" -v tk="$sa_taken" '
        function norm(x) {x = tolower(x); gsub(/["[:space:]]/, "", x); return x}
        BEGIN {n = split(tk, a, " "); for (i = 1; i <= n; i++) taken[a[i]] = 1}
        NR == FNR {want[tolower($0)] = 1; nw++; next}
        /^object-group fqdn / {g = $3; if (!(g in taken)) order[++ng] = g; next}
        /^!/ {g = ""; next}
        g == "" {next}
        $1 == "description" {d = $0; sub(/^[[:space:]]*description[[:space:]]*/, "", d); same[g] = norm(d) == norm(t)}
        $1 == "include" && (tolower($2) in want) {hit[g]++}
        END {for (i = 1; i <= ng; i++) {g = order[i]; if (same[g] || (nw > 0 && hit[g] * 100 >= 80 * nw)) print hit[g] + 0, g}}
    ' "$2" "$RUNCFG" | sort -k1,1nr -k2,2
}

group_domains() {
    awk -v g="$1" '/^object-group fqdn / {cur = $3; next} /^!/ {cur = ""} cur == g && $1 == "include" {print tolower($2)}' "$RUNCFG" | sort -u
}

# service_domains ID OUT: the catalog's domains of a service, each one checked.
# A catalog match and enabled.tsv are references, never proof of ownership.
# Record the group VWARD actually created; an owner edit or reused ID revokes it.
# LEFT minus RIGHT. FILENAME (not NR==FNR) also handles an empty RIGHT.
# Check inputs before awk: a missing image is unknown, never an empty set.
service_difference() {
    [ -f "$1" ] && [ -r "$1" ] && [ -f "$2" ] && [ -r "$2" ] || return 1
    awk 'FILENAME==ARGV[1] {seen[$0]=1; next} !($0 in seen)' "$2" "$1"
}

# Keenetic removes syntactic quotes from simple descriptions. Only normalize a
# complete quoted description, with no embedded quote/escape; every other byte
# (include/exclude, description value, route and options) remains significant.
service_canonical() {
    awk '/^description "/ && /"$/ {
        d=substr($0,14,length($0)-14)
        if (d !~ /["\\\\]/) $0="description " d
    } {print}' | sort
}
service_matches() {
    [ -f "$2" ] && [ -r "$2" ] || return 1
    sm_now=$(service_signature "$1") && sm_old=$(service_canonical < "$2") && [ "$sm_now" = "$sm_old" ]
}

service_signature() {
    service_signature_raw "$1" | service_canonical
}
service_signature_raw() {
    { awk -v g="$1" '/^object-group fqdn / {cur=$3; next} /^!/ {cur=""}
          cur==g {sub(/^[[:space:]]+/, ""); if (NF) print}' "$RUNCFG"
      group_routes "$1" | sed 's/^/route=/'
    } | sort
}

service_owned() {
    valid_group "$1" || return 1
    so_file="$SERVICES_ETC/owned/$1"
    [ -f "$so_file" ] && [ ! -L "$so_file" ] && [ -O "$so_file" ] || return 1
    so_meta=$(ls -ln "$so_file" 2>/dev/null | awk '{print $1}')
    case "$so_meta" in -rw-------|-r--------) ;; *) return 1 ;; esac
    grep -qx "object-group fqdn $1" "$RUNCFG" || return 1
    service_matches "$1" "$so_file"
}

service_claim() {
    mkdir -p "$SERVICES_ETC/owned" || die write_failed
    chmod 0700 "$SERVICES_ETC/owned" || die write_failed
    new_tmp "$SERVICES_ETC/owned/$1" || die write_failed
    service_signature "$1" > "$TMPFILE" || die write_failed
    install_tmp "$SERVICES_ETC/owned/$1" 0600 || die write_failed
}

# A private creation journal is provenance; catalog/name similarity is not.
# Reconnect only an exact, accepted creation with an authoritative registration
# postimage. A different route is an owner decision, not permission to retarget.
service_origin() {
    so_id=$1 so_target=$2 so_found=
    [ "$so_target" != vpn ] || so_target=$VWARD_TUNNEL_INTERFACE
    for so_dir in "$BACKUP_DIR"/service-transactions.resolved/txn.*; do
        [ -d "$so_dir" ] && [ ! -L "$so_dir" ] && [ -O "$so_dir" ] || continue
        [ "$(ls -ld "$so_dir" | awk '{print $1}')" = drwx------ ] || continue
        so_ok=1
        for so_f in after.enabled resolved groups; do
            [ -f "$so_dir/$so_f" ] && [ ! -L "$so_dir/$so_f" ] && [ -O "$so_dir/$so_f" ] || so_ok=0
        done
        [ "$so_ok" = 1 ] || continue
        grep -Eq '^state=(accepted:partial|committed)$' "$so_dir/resolved" || continue
        so_g=$(awk -F'\t' -v i="$so_id" '$1==i && NF==3 {print $2}' "$so_dir/after.enabled")
        valid_group "$so_g" || continue
        if [ -e "$SERVICES_STATE" ]; then
            [ -r "$SERVICES_STATE" ] && awk -F'\t' -v g="$so_g" '$2==g {found=1} END {exit found}' "$SERVICES_STATE" || continue
        fi
        so_ok=1
        for so_f in new group route; do
            [ -f "$so_dir/$so_f.$so_g" ] && [ ! -L "$so_dir/$so_f.$so_g" ] && [ -O "$so_dir/$so_f.$so_g" ] || so_ok=0
        done
        [ "$so_ok" = 1 ] && [ ! -s "$so_dir/group.$so_g" ] && [ ! -s "$so_dir/route.$so_g" ] || continue
        grep -Fxq "$so_g" "$so_dir/groups" || continue
        so_body=$(service_signature "$so_g" | sed '/^route=/d') || continue
        so_old=$(service_canonical < "$so_dir/new.$so_g") || continue
        [ -n "$so_body" ] && [ "$so_body" = "$so_old" ] || continue
        so_routes=$(group_routes "$so_g")
        [ -z "$so_routes" ] || [ "$so_routes" = "$so_target$(printf '\t')auto" ] || continue
        # Creation began with an absent group: only an empty return route is
        # justified. A live old URL is still not permission to resurrect it.
        if [ -e "$LISTS_STATE/$so_g" ] || [ -L "$LISTS_STATE/$so_g" ]; then
            [ -f "$LISTS_STATE/$so_g" ] && [ ! -L "$LISTS_STATE/$so_g" ] && [ -O "$LISTS_STATE/$so_g" ] || continue
            awk 'BEGIN {n=0} /^route=-([\t](-|auto))?$/ {n++; next} {bad=1} END {exit bad || n!=1}' "$LISTS_STATE/$so_g" || continue
        fi
        [ -z "$so_found" ] || [ "$so_found" = "$so_g" ] || return 1
        so_found=$so_g
    done
    [ -n "$so_found" ] || return 1
    printf '%s\n' "$so_found"
}

# Capture an existing proven resource BEFORE installing a fresh claim. Treating
# it as a new group would give rollback permission to delete the owner's list.
service_txn_reconnect() {
    service_signature_raw "$1" > "$SV_DIR/group.$1" &&
        group_routes "$1" > "$SV_DIR/route.$1" &&
        service_txn_backup "$SERVICES_ETC/owned/$1" "claim.$1" &&
        service_txn_backup "$LISTS_STATE/$1" "saved.$1" &&
        printf '%s\n' "$1" >> "$SV_DIR/groups" || die backup_failed
    service_claim "$1"
}

# service_cover GROUP DOMAINS ID: how much of a service's catalog a user's list already holds (a domain
# counts when it or a parent of it is included there) and the list's route - for the Panel
# (info.cover=GROUP|ROUTE|HAVE|ALL|MISSING|FIRST,FIVE) and the journal's sandbox line. Reads only.
service_cover() {
    sc_route=$(group_route "$1"); sc_route=${sc_route%%"$(printf '\t')"*}
    sc_route=$(printf '%s' "$sc_route" | tr -cd 'A-Za-z0-9_./-')
    sc_cov=$(awk -v g="$1" '
        NR == FNR {if (NF) want[++n] = tolower($1); next}
        /^object-group fqdn / {cur = $3; next}
        /^!/ {cur = ""}
        cur == g && $1 == "include" {have[tolower($2)] = 1}
        END {
            for (i = 1; i <= n; i++) {
                d = want[i]; f = 0
                while (d != "") {if (d in have) {f = 1; break}; k = index(d, "."); d = k ? substr(d, k + 1) : ""}
                if (f) c++; else m[++nm] = want[i]
            }
            s = ""; for (i = 1; i <= nm && i <= 5; i++) s = s (i > 1 ? "," : "") m[i]
            printf "%d|%d|%d|%s\n", c, n, nm, s
        }' "$2" "$RUNCFG") || return 0
    printf 'info.cover=%s|%s|%s\n' "$1" "${sc_route:--}" "$sc_cov"
    sc_add=$(printf '%s' "$sc_cov" | cut -d'|' -f3)
    sc_first=$(printf '%s' "$sc_cov" | cut -d'|' -f4 | sed 's/,/, /g')
    audit "Песочница: сервис $3: список $1 уже есть (путь ${sc_route:-нет}), в нём $(printf '%s' "$sc_cov" | cut -d'|' -f1) из $(printf '%s' "$sc_cov" | cut -d'|' -f2) доменов каталога; сделал бы: добавить $sc_add${sc_first:+ ($sc_first)}; список не изменён"
}

service_domains() {
    "$JQ" -r --arg i "$1" '.services[] | select(.id == $i) | .domains[]' "$SV_CAT" > "$2" 2>/dev/null || return 1
    [ -s "$2" ] || return 1
    while IFS= read -r d; do valid_domain "$d" || return 1; done < "$2"
    sort -u "$2" -o "$2"
}

# Durable compensation for multi-step service changes, with no new worker.
service_txn_backup() {
    if [ -e "$1" ] || [ -L "$1" ]; then
        [ -f "$1" ] && [ ! -L "$1" ] && cp -p "$1" "$SV_DIR/$2"
    else
        : > "$SV_DIR/$2.absent"
    fi
}

# Compare-and-restore only the local global files this operation intended to write.
# An unrelated owner edit is neither an undo target nor transaction-owned data.
service_txn_before() {
    if [ -f "$SV_DIR/$2.absent" ]; then
        [ ! -e "$1" ] && [ ! -L "$1" ]
    else
        [ -f "$1" ] && [ ! -L "$1" ] && cmp -s "$SV_DIR/$2" "$1"
    fi
}

service_txn_intend() {
    [ "${SV_TXN:-0}" = 1 ] || return 0
    service_txn_before "$2" "$1" || die write_failed
    cp -p "$TMPFILE" "$SV_DIR/after.$1" || die write_failed
}

service_txn_restore_written() {
    [ -f "$SV_DIR/after.$2" ] || return 0
    service_txn_before "$1" "$2" && return 0
    [ -f "$1" ] && [ ! -L "$1" ] && cmp -s "$SV_DIR/after.$2" "$1" || return 1
    service_txn_restore "$1" "$2"
}

service_txn_restore() {
    if [ -f "$SV_DIR/$2.absent" ]; then
        rm -f "$1"
    elif [ -f "$SV_DIR/$2" ]; then
        mkdir -p "${1%/*}" && cp -p "$SV_DIR/$2" "$1.restore.$$" && mv -f "$1.restore.$$" "$1"
    else
        return 1
    fi
}

service_pending_check() {
    # Finish child writer compensation before replaying a composite AI intent.
    for sv_kind in writer ai; do
    for sv_pending in "$BACKUP_DIR"/service-transactions/*/pending; do
        [ -e "$sv_pending" ] || continue
        [ "${VWARD_SERVICE_TRANSACTION:-}" != "${sv_pending%/pending}" ] || continue
        [ "${VWARD_AI_TRANSACTION:-}" != "${sv_pending%/pending}" ] || continue
        if [ -f "${sv_pending%/pending}/ai" ]; then [ "$sv_kind" = ai ] || continue
        else [ "$sv_kind" = writer ] || continue; fi
        # Same guarded recovery as the diagnostic operation, before this action's
        # first write. Unknown or live work remains a barrier, never blind accept.
        svr_auto "${sv_pending%/pending}" || die service_recovery_required 75
    done
    done
}

service_txn_begin() {
    service_pending_check
    sv_root="$BACKUP_DIR/service-transactions"
    mkdir -p "$sv_root" && chmod 0700 "$sv_root" || die backup_failed
    SV_DIR=$(umask 077; mktemp -d "$sv_root/txn.XXXXXX") || die backup_failed
    if ! { service_txn_backup "$SERVICES_STATE" enabled &&
           service_txn_backup "$SERVICES_CATS" categories &&
           service_txn_backup "$SERVICES_FETCHED" catalog &&
           : > "$SV_DIR/groups" && : > "$SV_DIR/undo" &&
           # Whose it is and what it was (fix.35.4): «service-recover» tells a running
           # operation from one left behind, and names it for the owner. No secrets here.
           echo "$$" > "$SV_DIR/pid" && vward_admission_pid_start $$ > "$SV_DIR/pid_start" && printf '%s %s %s\n' "$OP" "$ARG1" "${ARG2:-}" > "$SV_DIR/op" &&
           : > "$SV_DIR/pending"; }; then
        rm -rf "${SV_DIR:?}"; SV_DIR=; die backup_failed
    fi
    SV_TXN=1
}

service_txn_group() {
    valid_group "$1" && service_owned "$1" || die service_reference_only 64
    service_txn_snapshot "$1"
}

service_txn_snapshot() {
    grep -Fxq "$1" "$SV_DIR/groups" && return 0
    service_signature_raw "$1" > "$SV_DIR/group.$1" &&
        group_routes "$1" > "$SV_DIR/route.$1" &&
        service_txn_backup "$SERVICES_ETC/owned/$1" "claim.$1" &&
        service_txn_backup "$LISTS_STATE/$1" "saved.$1" &&
        printf '%s\n' "$1" >> "$SV_DIR/groups" || die backup_failed
}

# Record an initially absent resource before the first external create.
service_txn_new_group() {
    : > "$SV_DIR/group.$1" && : > "$SV_DIR/route.$1" &&
        service_txn_backup "$SERVICES_ETC/owned/$1" "claim.$1" &&
        service_txn_backup "$LISTS_STATE/$1" "saved.$1" &&
        { printf 'description "%s"\n' "$2"; sed 's/^/include /' "$JOURNAL.doh"; } > "$SV_DIR/new.$1" &&
        printf '%s\n' "$1" >> "$SV_DIR/groups" &&
        printf 'no object-group fqdn %s\n' "$1" >> "$SV_DIR/undo" || die backup_failed
}

service_txn_commit() {
    # Keep a completed directory after a crash harmless; pending alone blocks retry.
    rm -f "$SV_DIR/pending" || die write_failed
    SV_TXN=0
    rm -rf "${SV_DIR:?}"
    SV_DIR=
}

# Compensation is limited to this transaction's possible delta. An owner edit
# outside it is left intact, with recovery retained instead of blind replay.
service_txn_allowed() {
    [ -f "$SV_DIR/group.$1" ] && [ -f "$SV_DIR/route.$1" ] || return 1
    service_signature "$1" > "$SV_DIR/current.$1" || return 1
    service_canonical < "$SV_DIR/group.$1" > "$SV_DIR/before.$1" || return 1
    if [ -f "$SV_DIR/new.$1" ]; then
        service_canonical < "$SV_DIR/new.$1" > "$SV_DIR/allowed.$1" || return 1
        # A partial create may contain only the intended body, never owner edits.
        awk 'FILENAME==ARGV[1] {ok[$0]=1; next}
            !/^route=/ && !($0 in ok) {bad=1} END {exit bad}' \
            "$SV_DIR/allowed.$1" "$SV_DIR/current.$1" || return 1
    elif [ -f "$SV_DIR/deleted.$1" ] && ! grep -qx "object-group fqdn $1" "$RUNCFG"; then
        [ -z "$(group_routes "$1")" ]
        return $?
    else
    sed '/^include /d;/^route=/d' "$SV_DIR/current.$1" > "$SV_DIR/meta.now"
    sed '/^include /d;/^route=/d' "$SV_DIR/before.$1" > "$SV_DIR/meta.old"
    cmp -s "$SV_DIR/meta.now" "$SV_DIR/meta.old" || return 1
    awk -v g="$1" '
        FILENAME==ARGV[1] && $1=="include" {lo[$2]=1; hi[$2]=1; next}
        FILENAME==ARGV[2] {
            if($1=="object-group" && $3==g && $4=="include") lo[$5]=0
            if($1=="no" && $4==g && $5=="include") hi[$6]=1
            next
        }
        FILENAME==ARGV[3] && $1=="include" {seen[$2]=1; if(!hi[$2]) bad=1}
        END {for(d in lo) if(lo[d] && !seen[d]) bad=1; exit bad}
    ' "$SV_DIR/before.$1" "$SV_DIR/undo" "$SV_DIR/current.$1" || return 1
    fi
    group_routes "$1" > "$SV_DIR/routes.now"
    sv_intended=$(cat "$SV_DIR/target.$1" 2>/dev/null)
    if [ -z "$sv_intended" ]; then
        cmp -s "$SV_DIR/routes.now" "$SV_DIR/route.$1"
    else
        [ "$sv_intended" = bypass ] || [ -f "$SV_DIR/new.$1" ] || [ -s "$SV_DIR/routes.now" ] || return 1
        awk -v t="$sv_intended" 'FILENAME==ARGV[1] {ok[$0]=1; next}
            !($0 in ok) && $0!=t "\tauto" {bad=1} END {exit bad}' \
            "$SV_DIR/route.$1" "$SV_DIR/routes.now"
    fi
}

service_txn_rollback() {
    sv_bad=0
    # Staging can fail before the operation's first snapshot exists.
    [ -n "$RUNCFG" ] || RUNCFG=$(mktemp /tmp/vward-console-config.XXXXXX 2>/dev/null) || return 1
    if [ "$LOCKED" != 1 ]; then
        dir_lock "$CHANGE_LOCK" || return 1
        LOCKED=1
    fi
    "$NDMC" -c "show running-config" > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" || return 1
    while IFS= read -r sv_g; do
        if [ -f "$SV_DIR/foreign.$sv_g" ] || ! service_txn_allowed "$sv_g"; then
            : > "$SV_DIR/foreign.$sv_g"
            sv_bad=1
            audit "service rollback held: owner changed $sv_g"
        fi
    done < "$SV_DIR/groups"
    if [ -s "$SV_DIR/undo" ]; then
        awk '{a[NR]=$0} END {for(i=NR;i>0;i--) print a[i]}' "$SV_DIR/undo" |
            while IFS= read -r sv_cmd; do
                set -- $sv_cmd
                if [ "$1" = no ]; then sv_ug=$4; else sv_ug=$3; fi
                [ ! -f "$SV_DIR/foreign.$sv_ug" ] || continue
                ndm "$sv_cmd" >/dev/null 2>&1 || :
            done
    fi
    while IFS= read -r sv_g; do
        [ ! -f "$SV_DIR/foreign.$sv_g" ] || continue
        # The confirmed switch touched include lines only. Never restore
        # someone else's route, DNS bookkeeping or group claim.
        [ ! -f "$SV_DIR/receipt-id" ] || continue
        "$NDMC" -c "show running-config" > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" || return 1
        group_routes "$sv_g" > "$SV_DIR/routes.now"
        while IFS="$(printf '\t')" read -r sv_t sv_o; do
            [ -n "$sv_t" ] || continue
            grep -Fxq "$sv_t$(printf '\t')$sv_o" "$SV_DIR/routes.now" && continue
            sv_opts=; [ "$sv_o" = - ] || sv_opts=" $sv_o"
            ndm "dns-proxy route object-group $sv_g $sv_t$sv_opts" >/dev/null 2>&1 || :
        done < "$SV_DIR/route.$sv_g"
        "$NDMC" -c "show running-config" > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" || return 1
        group_routes "$sv_g" > "$SV_DIR/routes.now"
        while IFS="$(printf '\t')" read -r sv_t sv_o; do
            awk -F'\t' -v t="$sv_t" '$1==t {f=1} END {exit !f}' "$SV_DIR/route.$sv_g" && continue
            ndm "dns-proxy no route object-group $sv_g $sv_t" >/dev/null 2>&1 || :
        done < "$SV_DIR/routes.now"
        service_txn_restore "$LISTS_STATE/$sv_g" "saved.$sv_g" || sv_bad=1
        service_txn_restore "$SERVICES_ETC/owned/$sv_g" "claim.$sv_g" || sv_bad=1
    done < "$SV_DIR/groups"
    "$NDMC" -c "show running-config" > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" || return 1
    while IFS= read -r sv_g; do
        service_matches "$sv_g" "$SV_DIR/group.$sv_g" || sv_bad=1
        group_routes "$sv_g" | cmp -s - "$SV_DIR/route.$sv_g" || sv_bad=1
    done < "$SV_DIR/groups"
    if [ -f "$SV_DIR/receipt-id" ]; then
        sv_rid=$(cat "$SV_DIR/receipt-id")
        case "$sv_rid" in ''|*[!a-z0-9.@_-]*) return 1 ;; esac
        service_txn_restore_written "$SERVICES_ETC/members.$sv_rid" receipt || sv_bad=1
    fi
    service_txn_restore_written "$SERVICES_STATE" enabled || sv_bad=1
    service_txn_restore_written "$SERVICES_CATS" categories || sv_bad=1
    service_txn_restore_written "$SERVICES_FETCHED" catalog || sv_bad=1
    save_router || sv_bad=1
    # Parent route/file compensation does not prove reversal of child DNS/AGH.
    # Retain exact private before/after evidence for owner-directed recovery.
    for sv_dns in "$SV_DIR"/dns-risk.*; do
        [ ! -f "$sv_dns" ] || { sv_bad=1; audit "service rollback DNS unverified"; }
    done
    [ "$sv_bad" = 0 ] || return 1
    rm -rf "${SV_DIR:?}"
    SV_DIR=
}

# ---------- Unfinished service operations (fix.35.4) ----------
# 02.11-03.11.2026: «service on» and «ai chatgpt.com» refused with service_recovery_required since
# 02.11 06:17 and nothing in VWARD could end it: a pending operation stays pending for ever (a kill,
# or a rollback that could not be confirmed - every DNS-touching one). service-recover compares what
# Keenetic and VWARD's files hold now with the operation's own before and after:
#   status            each pending operation, read only: running or left, its state, why
#   ID resolve        nothing of it left (all as before) -> closed; partly done -> this operation's
#                     own compensation (service_txn_rollback, an owner's edit never undone), then
#                     checked again; anything still unconfirmed stays pending with its reason
#   ID accept         the owner keeps the router as it is now (after seeing the reason)
# Closing never deletes evidence: the directory moves to service-transactions.resolved with a
# «resolved» note (state, time); «pending» goes only with that move. A running operation is never
# touched.
SV_RESOLVED_KEEP=20
svr_auto() {
    svr_auto_dir=$1 svr_auto_locked=$LOCKED
    ! svr_live "$svr_auto_dir" || return 1
    if [ -f "$svr_auto_dir/ai" ]; then
        svr_auto_edit=$EDIT_LOCKED
        if [ "$EDIT_LOCKED" = 1 ]; then vward_lock_release "$EDIT_LOCK"; EDIT_LOCKED=0; fi
        svr_auto_result=0; ai_resume "$svr_auto_dir" || svr_auto_result=1
        [ "$svr_auto_edit" != 1 ] || edit_lock
        return "$svr_auto_result"
    fi
    [ -f "$svr_auto_dir/groups" ] && [ -f "$svr_auto_dir/undo" ] || return 1
    # A journal without global before images cannot prove compensation.
    for svr_auto_f in enabled categories catalog; do
        [ -f "$svr_auto_dir/$svr_auto_f" ] || [ -f "$svr_auto_dir/$svr_auto_f.absent" ] || return 1
    done
    load_profile_base
    change_lock
    snapshot
    svr_classify "$svr_auto_dir"
    if [ "$SVR_STATE" = rolled_back ]; then
        svr_close "$svr_auto_dir" rolled_back; SV_DIR=
    else
        svr_auto_copy=$(umask 077; mktemp -d "$BACKUP_DIR/service-transactions/auto.XXXXXX") || die backup_failed
        cp -Rp "$svr_auto_dir/." "$svr_auto_copy/" || die backup_failed
        SV_DIR=$svr_auto_copy
        # Re-evaluate historical foreign markers against canonical body, rather
        # than trusting a past false mismatch. DNS must already match the before
        # side; this recovery never resurrects a saved server or guesses API state.
        svr_auto_ok=1
        while IFS= read -r svr_auto_g; do
            valid_group "$svr_auto_g" && service_txn_allowed "$svr_auto_g" || { svr_auto_ok=0; break; }
            if [ -f "$SV_DIR/dns-risk.$svr_auto_g" ]; then
                svr_dns_at "$svr_auto_g" "$SV_DIR/saved.$svr_auto_g" || { svr_auto_ok=0; break; }
            fi
        done < "$SV_DIR/groups"
        if [ "$svr_auto_ok" = 1 ]; then
            while IFS= read -r svr_auto_g; do
                rm -f "$SV_DIR/foreign.$svr_auto_g" "$SV_DIR/dns-risk.$svr_auto_g"
            done < "$SV_DIR/groups"
            if service_txn_rollback; then
                SVR_WHY=compensated; svr_close "$svr_auto_dir" rolled_back
            else
                svr_auto_ok=0
            fi
        fi
        rm -rf "${svr_auto_copy:?}"
        SV_DIR=
        [ "$svr_auto_locked" = 1 ] || release_lock
        [ "$svr_auto_ok" = 1 ] || return 1
    fi
    [ "$svr_auto_locked" = 1 ] || release_lock
}
svr_live() {
    # A legacy service shell may be dead while its external request is applying.
    ai_writers_live && return 0
    if [ -f "$1/ai" ]; then
        for svr_child in "$1"/children/*; do
            [ -f "$svr_child" ] || continue
            svr_cp=${svr_child##*/}
            case "$svr_cp" in ''|*[!0-9]*) return 0 ;; esac
            kill -0 "$svr_cp" 2>/dev/null || continue
            svr_cs=$(cat "$svr_child") || return 0
            vward_pid_start_var "$svr_cp" || return 0
            case "$va_rest" in 'Z '*|'X '*) continue ;; esac
            [ "$svr_cs" != "$VA_PS" ] || return 0
        done
    fi
    svr_pid=$(cat "$1/pid" 2>/dev/null)
    case "$svr_pid" in ''|*[!0-9]*)
        # Before fix.35.4 no pid was kept: live while any other helper process runs.
        for svr_p in /proc/[0-9]*; do
            [ "${svr_p#/proc/}" != "$$" ] || continue
            { tr '\000' '\n' < "$svr_p/cmdline"; } 2>/dev/null | grep -Eq '(^|/)vward-console-config[.]sh$' && return 0
        done
        return 1 ;;
    esac
    [ "$svr_pid" != "$$" ] && kill -0 "$svr_pid" 2>/dev/null || return 1
    # Old journals have no birth time: conservatively retain any live saved PID.
    if [ -f "$1/pid_start" ]; then
        svr_start=$(cat "$1/pid_start") || return 0
        vward_pid_start_var "$svr_pid" || { kill -0 "$svr_pid" 2>/dev/null; return $?; }
        [ "$svr_start" = "$VA_PS" ] || return 1
    fi
    return 0
}
ai_writers_live() {
    # A killed shell may leave ndmc/HTTP alive. A retained inflight operation
    # cannot be explicitly closed while a possible writer is still running.
    for aw_p in /proc/[0-9]*/cmdline; do
        { tr '\000' '\n' < "$aw_p"; } 2>/dev/null | awk -v nd="$NDMC" -v ads="$ADS_CONTROL" -v curl="${VWARD_CURL_BIN:-curl}" -v acurl="${VWARD_ADS_CURL:-/opt/bin/curl}" '
            function base(x) {sub(/^.*\//,"",x); return x}
            function writer(x) {return x==nd || x==ads || x==curl || x==acurl || base(x) ~ /^(ndmc|vward-ndmc[.]sh|vward-ads-privacy-control[.]sh|vward-fetch|curl|wget|uclient-fetch)$/}
            {a[NR]=$0}
            END {
                i=1; if(base(a[i])=="env") {i++; while(i<=NR && (a[i] ~ /^-/ || index(a[i],"="))) i++}
                if(base(a[i])=="busybox") i++
                if(writer(a[i])) exit 0
                if(base(a[i]) !~ /^(sh|ash|dash|bash|ksh|zsh|python[0-9.]*)$/) exit 1
                i++; while(i<=NR && a[i] ~ /^-/) {
                    if(a[i]=="-c" || a[i]=="-m" || a[i] ~ /^-[a-zA-Z]*n/) exit 1
                    i++
                }
                exit !writer(a[i])
            }' && return 0
    done
    return 1
}
# agh_domain_urls DOMAIN: the servers of AdGuard Home's Smart DNS rows that name DOMAIN, one a line
# (into a private file by the caller: they may hold a token).
agh_domain_urls() {
    [ -r "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" ] || return 0
    ADU_D=$1 awk '
        /^[^ #]/ {dns = ($1 == "dns:"); u = 0; next}
        /^  [a-z_]+:/ {u = dns && ($1 == "upstream_dns:"); next}
        u && $1 == "-" {l = $0; sub(/^[ \t]*-[ \t]*/, "", l); gsub(/["\047]/, "", l)
            e = index(l, "/]"); if (substr(l, 1, 2) != "[/" || e < 3) next
            n = split(substr(l, 3, e - 3), a, "/"); for (i = 1; i <= n; i++) if (tolower(a[i]) == ENVIRON["ADU_D"]) {print substr(l, e + 2); break}}
    ' "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" | sort -u
}
# svr_rows FILE: the Smart DNS rows of a saved list state («doh=LINE», «agh=DOMAIN<TAB>URL»).
svr_rows() { grep -E '^(doh|agh)=' "$1" 2>/dev/null | sort -u; }
# svr_row_active ROW: the row is in Keenetic (doh) or in AdGuard Home's upstreams (agh) now.
svr_row_active() {
    case "$1" in
        doh=*) doh_present "${1#doh=}" ;;
        agh=*) sra=${1#agh=}; sra_d=${sra%%"$(printf '\t')"*}; sra_u=${sra#*"$(printf '\t')"}
            [ -r "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" ] || return 1
            SRA_D=$sra_d SRA_U=$sra_u awk '
                /^[^ #]/ {dns = ($1 == "dns:"); u = 0; next}
                /^  [a-z_]+:/ {u = dns && ($1 == "upstream_dns:"); next}
                u && $1 == "-" {l = $0; sub(/^[ \t]*-[ \t]*/, "", l); gsub(/["\047]/, "", l)
                    e = index(l, "/]"); if (substr(l, 1, 2) != "[/" || e < 3) next
                    if (substr(l, e + 2) != ENVIRON["SRA_U"]) next
                    n = split(substr(l, 3, e - 3), a, "/"); for (i = 1; i <= n; i++) if (tolower(a[i]) == ENVIRON["SRA_D"]) f = 1}
                END {exit !f}' "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" ;;
        *) return 1 ;;
    esac
}
# svr_dns_at GROUP SAVED: the list's Smart DNS rows sit on the side whose saved state is SAVED:
# the saved file is the same, and every row of either side is active exactly when SAVED does not
# hold it (a list in VPN keeps its rows saved, out of the stores; through the provider, active).
svr_dns_at() {
    if [ -f "$2" ]; then cmp -s "$2" "$LISTS_STATE/$1" || return 1
    else [ ! -e "$LISTS_STATE/$1" ] || return 1; fi
    { svr_rows "$SV_DIR/saved.$1"; svr_rows "$SV_DIR/dns-after.$1"; } | sort -u > "$SV_DIR/rows.all"
    svr_rows "$2" > "$SV_DIR/rows.side"
    while IFS= read -r svr_r; do
        [ -n "$svr_r" ] || continue
        if grep -qxF -- "$svr_r" "$SV_DIR/rows.side"; then
            ! svr_row_active "$svr_r" || return 1
        else
            svr_row_active "$svr_r" || return 1
        fi
    done < "$SV_DIR/rows.all"
}
# svr_classify DIR: SVR_STATE rolled_back (Keenetic and VWARD's files hold exactly what was there
# before this operation) or partial; SVR_WHY what differs (names only). «Completed» is never read
# from the state: an operation records a step only when it begins it, so the steps it never reached
# are unknown - only its own commit says it ended.
svr_classify() {
    SV_DIR=$1 SVR_WHY=
    for svr_f in "enabled:$SERVICES_STATE" "categories:$SERVICES_CATS" "catalog:$SERVICES_FETCHED"; do
        svr_n=${svr_f%%:*} svr_p=${svr_f#*:}
        service_txn_before "$svr_p" "$svr_n" || SVR_WHY="$SVR_WHY file:$svr_n"
    done
    while IFS= read -r svr_g; do
        [ -n "$svr_g" ] || continue
        valid_group "$svr_g" || { SVR_WHY="$SVR_WHY list:invalid"; continue; }
        if [ -f "$SV_DIR/new.$svr_g" ]; then
            ! grep -qx "object-group fqdn $svr_g" "$RUNCFG" && [ -z "$(group_routes "$svr_g")" ] || SVR_WHY="$SVR_WHY list:$svr_g"
        else
            service_matches "$svr_g" "$SV_DIR/group.$svr_g" || SVR_WHY="$SVR_WHY list:$svr_g"
        fi
        # A list whose Smart DNS rows moved with it: they must sit where they were.
        if [ -f "$SV_DIR/dns-risk.$svr_g" ]; then svr_dns_at "$svr_g" "$SV_DIR/saved.$svr_g" || SVR_WHY="$SVR_WHY dns:$svr_g"; fi
        # foreign.GROUP: a rollback found the list changed by something other than this operation
        # (another operation, the autopick or a hand edit - the marker does not say which).
        [ ! -f "$SV_DIR/foreign.$svr_g" ] || SVR_WHY="$SVR_WHY other-change:$svr_g"
    done < "$SV_DIR/groups"
    rm -f "$SV_DIR/rows.all" "$SV_DIR/rows.side"
    SVR_WHY=${SVR_WHY# }
    if [ -z "$SVR_WHY" ]; then SVR_STATE=rolled_back; else SVR_STATE=partial; fi
}
# svr_diff DIR: one «info.diff=» line per list of the operation that differs from before it -
# GROUP|+added|-removed|route before|route now|title (domains and tunnel names, no addresses), so the
# owner sees what «Вернуть как до операции» would change and what «Оставить как есть» keeps.
svr_diff() {
    [ -f "$1/groups" ] && [ -r "$1/groups" ] || return 1
    while IFS= read -r svd_g; do
        valid_group "$svd_g" || continue
        [ -f "$1/group.$svd_g" ] && [ -r "$1/group.$svd_g" ] && [ -f "$1/route.$svd_g" ] || return 1
        sed -n 's/^include //p' "$1/group.$svd_g" | tr 'A-Z' 'a-z' | sort -u > "$1/diff.before"
        group_domains "$svd_g" > "$1/diff.now"
        service_difference "$1/diff.now" "$1/diff.before" > "$1/diff.delta" || return 1
        svd_add=$(wc -l < "$1/diff.delta" | tr -d ' ')
        service_difference "$1/diff.before" "$1/diff.now" > "$1/diff.delta" || return 1
        svd_del=$(wc -l < "$1/diff.delta" | tr -d ' ')
        svd_rb=$(cut -f1 "$1/route.$svd_g" 2>/dev/null | tr '\n' ' ' | sed 's/ $//')
        svd_rn=$(group_routes "$svd_g" | cut -f1 | tr '\n' ' ' | sed 's/ $//')
        svd_t=$(awk -v g="$svd_g" '/^object-group fqdn / {c = $3; next} /^!/ {c = ""} c == g && $1 == "description" {sub(/^[ \t]*description[ \t]*/, ""); gsub(/["|]/, ""); print; exit}' "$RUNCFG")
        [ -n "$svd_t" ] || svd_t=$(sed -n 's/^description //p' "$1/group.$svd_g" 2>/dev/null | tr -d '"|' | head -n 1)
        grep -qx "object-group fqdn $svd_g" "$RUNCFG" || svd_rn=absent
        [ -f "$1/new.$svd_g" ] && svd_rb=absent
        if [ "$svd_add" != 0 ] || [ "$svd_del" != 0 ] || [ "$svd_rb" != "$svd_rn" ]; then
            printf 'info.diff=%s|%s|%s|%s|%s|%s\n' "$svd_g" "$svd_add" "$svd_del" "${svd_rb:-none}" "${svd_rn:-none}" "$svd_t"
        fi
    done < "$1/groups"
    rm -f "$1/diff.before" "$1/diff.now"
}
# svr_restore DIR: the owner's «Вернуть как до операции» - each list of the operation back to its
# image before it (members, route; a list it created goes), its claim and saved state, and the files
# it wrote. It overrides a change made since, by the owner's explicit choice; Smart DNS rows are not
# moved (said when they are on the wrong side). Checked against the images and saved, else an error.
svr_restore() {
    while IFS= read -r svs_g; do
        valid_group "$svs_g" || return 1
        group_routes "$svs_g" > "$1/routes.now"
        if [ -f "$1/new.$svs_g" ]; then
            while IFS="$(printf '\t')" read -r svs_t svs_o; do
                [ -z "$svs_t" ] || ndm "dns-proxy no route object-group $svs_g $svs_t" || return 1
            done < "$1/routes.now"
            ! grep -qx "object-group fqdn $svs_g" "$RUNCFG" || ndm "no object-group fqdn $svs_g" || return 1
        else
            grep -qx "object-group fqdn $svs_g" "$RUNCFG" || ndm "object-group fqdn $svs_g" || return 1
            svs_desc=$(sed -n 's/^description //p' "$1/group.$svs_g" | head -n 1)
            svs_now=$(service_signature "$svs_g" | sed -n 's/^description //p' | head -n 1)
            svs_canon=$(printf 'description %s\n' "$svs_desc" | service_canonical | sed 's/^description //')
            [ -z "$svs_desc" ] || [ "$svs_canon" = "$svs_now" ] || ndm "object-group fqdn $svs_g description $svs_desc" || return 1
            sed -n 's/^include //p' "$1/group.$svs_g" | tr 'A-Z' 'a-z' | sort -u > "$1/diff.before"
            group_domains "$svs_g" > "$1/diff.now"
            service_difference "$1/diff.now" "$1/diff.before" > "$1/diff.delta" || return 1
            while IFS= read -r svs_d; do
                ndm "no object-group fqdn $svs_g include $svs_d" || exit 1
            done < "$1/diff.delta" || return 1
            service_difference "$1/diff.before" "$1/diff.now" > "$1/diff.delta" || return 1
            while IFS= read -r svs_d; do
                ndm "object-group fqdn $svs_g include $svs_d" || exit 1
            done < "$1/diff.delta" || return 1
            while IFS="$(printf '\t')" read -r svs_t svs_o; do
                [ -n "$svs_t" ] || continue
                awk -F'\t' -v t="$svs_t" '$1 == t {f = 1} END {exit !f}' "$1/route.$svs_g" || ndm "dns-proxy no route object-group $svs_g $svs_t" || return 1
            done < "$1/routes.now"
            while IFS="$(printf '\t')" read -r svs_t svs_o; do
                [ -n "$svs_t" ] || continue
                grep -Fxq "$svs_t$(printf '\t')$svs_o" "$1/routes.now" && continue
                svs_opts=; [ "$svs_o" = - ] || svs_opts=" $svs_o"
                ndm "dns-proxy route object-group $svs_g $svs_t$svs_opts" || return 1
            done < "$1/route.$svs_g"
        fi
        service_txn_restore "$SERVICES_ETC/owned/$svs_g" "claim.$svs_g" || return 1
        service_txn_restore "$LISTS_STATE/$svs_g" "saved.$svs_g" || return 1
    done < "$1/groups"
    for svs_f in "enabled:$SERVICES_STATE" "categories:$SERVICES_CATS" "catalog:$SERVICES_FETCHED"; do
        service_txn_before "${svs_f#*:}" "${svs_f%%:*}" || service_txn_restore "${svs_f#*:}" "${svs_f%%:*}" || return 1
    done
    snapshot
    while IFS= read -r svs_g; do
        if [ -f "$1/new.$svs_g" ]; then
            ! grep -qx "object-group fqdn $svs_g" "$RUNCFG" && [ -z "$(group_routes "$svs_g")" ] || return 1
        else
            service_matches "$svs_g" "$1/group.$svs_g" || return 1
        fi
    done < "$1/groups"
    save_router || return 1
    rm -f "$1/diff.before" "$1/diff.now" "$1/routes.now"
}
# svr_close DIR STATE: the operation is over; its evidence moves to the resolved folder.
svr_close() {
    svr_to="${BACKUP_DIR:?}/service-transactions.resolved"
    mkdir -p "$svr_to" && chmod 0700 "$svr_to" || die backup_failed
    printf 'state=%s\nat=%s\nwhy=%s\n' "$2" "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$SVR_WHY" > "$1/resolved" || die write_failed
    mv "$1" "$svr_to/" || die write_failed
    rm -f "${svr_to:?}/${1##*/}/pending"
    ls -1td "$svr_to"/txn.* 2>/dev/null | tail -n +$((SV_RESOLVED_KEEP + 1)) |
        while IFS= read -r svr_old; do case "$svr_old" in "$svr_to"/txn.?*) rm -rf "${svr_old:?}" ;; esac; done
    audit "service-recover ${1##*/} closed state=$2${SVR_WHY:+ why=$SVR_WHY}"
}
op_service_recover() {
    load_profile_base
    if [ "$1" = status ]; then
        snapshot
        for svr_p in "$BACKUP_DIR"/service-transactions/*/pending; do
            [ -e "$svr_p" ] || continue
            svr_d=${svr_p%/pending}
            svr_at=$(date -r "$svr_p" +%s 2>/dev/null) || svr_at=$(date +%s)
            if svr_live "$svr_d"; then SVR_STATE=running SVR_WHY=
            elif [ -f "$svr_d/ai" ]; then SVR_STATE=partial SVR_WHY=ai:unverified
            else svr_classify "$svr_d"; fi
            printf 'info.txn=%s|%s|%s|%s|%s|%s\n' "${svr_d##*/}" "$({ tr -d '|\n' < "$svr_d/op"; } 2>/dev/null)" "$(( $(date +%s) - svr_at ))" \
                "$SVR_STATE" "$(tr '\n' ' ' < "$svr_d/groups" | sed 's/ $//')" "$SVR_WHY"
            if [ "$SVR_STATE" != running ]; then
                if [ -f "$svr_d/ai" ]; then
                    ai_diff "$svr_d" > "$svr_d/diff.report" || { SV_DIR=; die service_recovery_unverified; }
                else svr_diff "$svr_d" > "$svr_d/diff.report" || { SV_DIR=; die service_recovery_unverified; }; fi
                sed "s/^info.diff=/info.diff=${svr_d##*/}|/" "$svr_d/diff.report"
            fi
        done
        SV_DIR=
        done_ok "service-recover status" checked
    fi
    case "$1" in txn.[A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9]) ;; *) die invalid_value 64 ;; esac
    case "$2" in resolve|accept|restore) ;; *) die invalid_operation 64 ;; esac
    svr_d="${BACKUP_DIR:?}/service-transactions/$1"
    [ -d "$svr_d" ] && [ ! -L "$svr_d" ] && [ -f "$svr_d/pending" ] || die service_recovery_absent 64
    change_lock
    ! svr_live "$svr_d" || die service_recovery_running 75
    if [ -f "$svr_d/ai" ]; then
        if [ "$2" = resolve ]; then
            release_lock
            ai_resume "$svr_d" || die service_recovery_unverified
        elif [ "$2" = accept ]; then
            # An explicit owner decision keeps actual state; it never adopts a
            # group or restores a DNS address. The exact private images remain.
            SVR_WHY=ai:owner_kept_current; svr_close "$svr_d" accepted:partial
        else die service_recovery_unverified; fi
        SV_DIR=
        done_ok "service-recover $1 $2 ai" changed
    fi
    snapshot
    svr_classify "$svr_d"
    printf 'info.state=%s\ninfo.why=%s\n' "$SVR_STATE" "$SVR_WHY"
    svr_diff "$svr_d" || { SV_DIR=; die service_recovery_unverified; }
    if [ "$2" = accept ]; then
        svr_close "$svr_d" "accepted:$SVR_STATE"; SV_DIR=
        done_ok "service-recover $1 accept state=$SVR_STATE" changed
    fi
    if [ "$2" = restore ]; then
        # The owner chose «before»: a copy of the evidence first, then the images back, checked.
        svr_copy="$svr_d.attempt"
        cp -Rp "$svr_d" "$svr_copy" || die backup_failed
        rm -f "${svr_copy:?}/pending"
        SV_DIR=$svr_d
        if ! svr_restore "$svr_d"; then
            rm -rf "${svr_copy:?}"; SV_DIR=
            audit "service-recover $1 restore failed"
            die service_recovery_restore_failed
        fi
        rm -rf "${svr_copy:?}"
        snapshot; svr_classify "$svr_d"
        printf 'info.state=%s\ninfo.why=%s\n' "$SVR_STATE" "$SVR_WHY"
        svr_close "$svr_d" "restored:$SVR_STATE"; SV_DIR=
        done_ok "service-recover $1 restore state=$SVR_STATE" changed
    fi
    if [ "$SVR_STATE" = rolled_back ]; then
        svr_close "$svr_d" rolled_back; SV_DIR=
        done_ok "service-recover $1 rolled_back" changed
    fi
    # Partly done: this operation's own compensation; an owner's edit is never undone.
    case " $SVR_WHY" in *" other-change:"*) RELAY_REASON=$SVR_WHY; SV_DIR=; die service_recovery_unverified ;; esac
    # Only Smart DNS rows on the wrong side: the compensation does not move them (it gives back
    # routes and files), and running it again over lists already as before is not done.
    case " $SVR_WHY" in *" list:"*|*" file:"*) ;; *) RELAY_REASON=$SVR_WHY; SV_DIR=; die service_recovery_unverified ;; esac
    svr_copy="$svr_d.attempt"
    cp -Rp "$svr_d" "$svr_copy" || die backup_failed
    rm -f "${svr_copy:?}/pending"
    SV_DIR=$svr_d
    service_txn_rollback || :
    SV_DIR=
    if [ -d "$svr_d" ]; then
        snapshot; svr_classify "$svr_d"
        printf 'info.state=%s\ninfo.why=%s\n' "$SVR_STATE" "$SVR_WHY"
        rm -rf "${svr_copy:?}"
        if [ "$SVR_STATE" = rolled_back ]; then
            svr_close "$svr_d" rolled_back; SV_DIR=
            done_ok "service-recover $1 rolled_back" changed
        fi
        RELAY_REASON=$SVR_WHY; SV_DIR=; die service_recovery_unverified
    fi
    # The compensation confirmed itself and removed its directory: the copy is the evidence.
    mv "$svr_copy" "$svr_d" || die write_failed
    SVR_WHY=compensated
    svr_close "$svr_d" rolled_back; SV_DIR=
    done_ok "service-recover $1 rolled_back" changed
}

# Categories pinned to a tunnel: CATEGORY<TAB>TUNNEL. A service on «Автоматически» of such a
# category goes through that tunnel; a service pinned itself keeps its own.
SERVICES_CATS="$SERVICES_ETC/categories.tsv"

# service_target PIN ID: the route a list gets. "vpn" is VWARD's tunnel, as in domain-list.
service_target() {
    [ "$1" = auto ] || { echo "$1"; return 0; }
    st_c=$("$JQ" -r --arg i "$2" '.services[] | select(.id == $i) | .category' "$SV_CAT" 2>/dev/null | head -n 1)
    st_t=$(awk -F'\t' -v c="$st_c" '$1 == c {print $2; exit}' "$SERVICES_CATS" 2>/dev/null)
    if [ -n "$st_c" ] && [ -n "$st_t" ] && is_tunnel "$st_t"; then echo "$st_t"; else echo vpn; fi
}

# Route the list through a second helper run: domain-list takes care of Smart DNS
# lines and AdGuard Home rows the same way as for Keenetic's own lists.
service_route() {
    if [ "${SV_TXN:-0}" = 1 ]; then
        sv_target=$2; [ "$sv_target" != vpn ] || sv_target=$VWARD_TUNNEL_INTERFACE
        printf '%s\n' "$sv_target" > "$SV_DIR/target.$1" || die write_failed
        sv_cur=$(group_route "$1"); sv_cur=${sv_cur%%"$(printf '\t')"*}
        if [ "$2" = bypass ]; then
            if [ "${VWARD_SERVICE_DISCARD_DNS:-0}" != 1 ] && grep -Eq '^(doh|agh)=' "$LISTS_STATE/$1" 2>/dev/null; then
                : > "$SV_DIR/dns-risk.$1" || die write_failed
            fi
        elif ! is_tunnel "$sv_cur"; then
            if [ -x "$ADS_CONTROL" ] || [ -n "$(group_doh_lines "$1")" ]; then
                : > "$SV_DIR/dns-risk.$1" || die write_failed
            fi
        fi
    fi
    sr_all=$(VWARD_SERVICE_ID="$sv_id" VWARD_SERVICE_TRANSACTION="${SV_DIR:-}" sh "$0" domain-list "$1" "$2" 2>/dev/null); sr_rc=$?
    sr_out=$(printf '%s\n' "$sr_all" | tail -n 1)
    case "$sr_rc:$sr_out" in 0:result=*)
        if [ "${SV_TXN:-0}" = 1 ] && [ -f "$SV_DIR/dns-risk.$1" ]; then
            service_txn_backup "$LISTS_STATE/$1" "dns-after.$1" || die backup_failed
        fi
        return 0 ;;
    esac
    SR_ERR=${sr_out#error=}
    case "$SR_ERR" in ''|*[!a-z0-9_]*) SR_ERR=router_rejected ;; esac
    if [ "${SV_TXN:-0}" = 1 ] && [ "$SR_ERR" = service_reference_only ]; then
        : > "$SV_DIR/foreign.$1"
    fi
    return 1
}

release_lock() {
    [ "$LOCKED" = 1 ] || return 0
    vward_lock_release "$CHANGE_LOCK"
    LOCKED=0
}

# service-category CATEGORY auto|TUNNEL: pin a catalog category to a tunnel; its services on
# «Автоматически» move there now (auto: back to VWARD's tunnel, the check by tunnels then
# chooses again).
op_service_category() {
    printf '%s\n' "$1" | grep -Eq '^[a-z0-9][a-z0-9_-]{0,31}$' || die invalid_category 64
    case "$2" in auto) ;; ''|*[!A-Za-z0-9_.-]*) die invalid_value 64 ;; esac
    SV_CAT=$(services_catalog) || die services_unavailable
    "$JQ" -e --arg c "$1" 'any(.categories[]?; .id == $c)' "$SV_CAT" >/dev/null 2>&1 || die invalid_category 64
    load_profile_base
    [ "$2" = auto ] || is_tunnel "$2" || die unknown_tunnel 64
    snapshot
    sc_bad=$("$JQ" -r --arg c "$1" '.services[] | select(.category == $c) | .id' "$SV_CAT" |
        while IFS= read -r sc_id; do
            sc_row=$(service_row "$sc_id")
            [ "$(printf '%s' "$sc_row" | cut -f3)" = auto ] || continue
            sc_g=$(printf '%s' "$sc_row" | cut -f2)
            service_owned "$sc_g" || echo "$sc_g"
        done)
    [ -z "$sc_bad" ] || die service_reference_only 64
    sc_cur=$(awk -F'\t' -v c="$1" '$1 == c {print $2; exit}' "$SERVICES_CATS" 2>/dev/null)
    [ "${sc_cur:-auto}" != "$2" ] || done_ok "service-category $1 $2" unchanged
    service_txn_begin
    mkdir -p "$SERVICES_ETC" || die write_failed
    new_tmp "$SERVICES_CATS" || die write_failed
    { [ ! -f "$SERVICES_CATS" ] || awk -F'\t' -v c="$1" '$1 != c' "$SERVICES_CATS"
      [ "$2" = auto ] || printf '%s\t%s\n' "$1" "$2"; } > "$TMPFILE" || die write_failed
    service_txn_intend categories "$SERVICES_CATS"
    install_tmp "$SERVICES_CATS" 0644 || die write_failed
    sc_ids=$(mktemp /tmp/vward-console-category.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    "$JQ" -r --arg c "$1" '.services[] | select(.category == $c) | .id' "$SV_CAT" > "$sc_ids" 2>/dev/null
    sc_n=0
    : > "$sc_ids.on"
    [ ! -f "$SERVICES_STATE" ] || [ ! -s "$sc_ids" ] || awk -F'\t' 'NR == FNR {c[$1] = 1; next} ($1 in c) && $3 == "auto" {print $1 "\t" $2}' "$sc_ids" "$SERVICES_STATE" > "$sc_ids.on"
    while IFS="$(printf '\t')" read -r sv_id G; do
        [ -n "$G" ] || continue
        service_txn_group "$G"
        service_route "$G" "$(service_target auto "$sv_id")" || { rm -f "$sc_ids" "$sc_ids.on"; die "$SR_ERR"; }
        sc_n=$((sc_n + 1))
    done < "$sc_ids.on"
    rm -f "$sc_ids" "$sc_ids.on"
    service_txn_commit
    done_ok "service-category $1 $2 moved=$sc_n" changed
}

# Explicit observation of a manual list is a reference, never an ownership claim.
# It is useful only when the entire catalog is already on the requested route.
service_reference_matches() {
    srm_target=$2; [ "$srm_target" != vpn ] || srm_target=$VWARD_TUNNEL_INTERFACE
    [ "$(group_routes "$1")" = "$srm_target$(printf '\t')auto" ] || return 1
    srm_domains=$("$JQ" -r --arg i "$3" '.services[] | select(.id==$i) | .domains[]' "$SV_CAT") || return 1
    [ -n "$srm_domains" ] || return 1
    for srm_d in $srm_domains; do valid_domain "$srm_d" || return 1; done
    awk -v g="$1" -v ds="$srm_domains" '
        BEGIN {n=split(ds,w,"\n")}
        /^object-group fqdn / {cur=$3; next} /^!/ {cur=""}
        cur==g && NF {if($1=="description") next; if($1=="include") {have[tolower($2)]=1; next}; bad=1}
        END {for(i=1;i<=n;i++) {d=w[i]; found=0; while(d!="") {if(d in have) {found=1; break}; k=index(d,"."); d=k?substr(d,k+1):""}; if(!found) bad=1}; exit bad}
    ' "$RUNCFG" || return 1
    srm_yaml=${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}
    [ ! -e "$srm_yaml" ] || [ -r "$srm_yaml" ] || return 1
    srm_dns=$({ doh_lines | awk '$(NF-1)=="domain" {print tolower($NF)}'; vward_agh_smartdns_domains; })
    awk -v ds="$srm_domains" -v active="$srm_dns" 'BEGIN {
        n=split(ds,w,"\n"); m=split(active,a,"\n")
        for(i=1;i<=n;i++) for(j=1;j<=m;j++) if(a[j]!="" && (w[i]==a[j] || (length(w[i])>length(a[j]) && substr(w[i],length(w[i])-length(a[j]))=="." a[j]))) exit 1
    }'
}
service_reference_token() {
    # Hash the previewed DNS/FQDN scope, excluding generated headers and
    # unrelated interface settings that can change between two readbacks.
    awk '/^[^ \t!]/ {c=($1=="dns-proxy" || ($1=="object-group" && $2=="fqdn"))}
        c {print} /^!/ {c=0}' "$RUNCFG" | sha256sum | cut -d' ' -f1
}

# The switch may extend a managed list, never claim it. Only the shipped
# functional profile can authorize new names, not a downloaded category.
service_conflict() {
    printf 'reason=%s\n' "$1"
    RELAY_REASON=$1
    die service_conflict 64
}

service_required() {
    "$JQ" -er --arg i "$1" '
        [.services[] | select(.id==$i)] as $s |
        if ($s|length)==0 or ($s[0].routing_dependencies // [] | length)==0 then "unbound"
        elif ($s|length)!=1 then error("duplicate service")
        else $s[0] as $x |
            [$x.routing_dependencies[] | select(.required==true)] as $deps |
            if ($deps|length)==0 or any($deps[]; .excluded or
              (.host as $h | ($x.domains|index($h))==null)) then error("bindings")
            else $deps[].host end end' "$SERVICES_BUNDLED" > "$JOURNAL.moves" || die catalog_invalid
    [ "$(cat "$JOURNAL.moves")" != unbound ] || return 1
    while IFS= read -r sc_d; do
        valid_domain "$sc_d" || die catalog_invalid
    done < "$JOURNAL.moves"
    sort -u "$JOURNAL.moves" > "$JOURNAL.doh" || die write_failed
    [ -s "$JOURNAL.doh" ] || die catalog_invalid
}

# Search by required names, independently of titles and list order. Refuse
# overlaps before falling through to the normal new-list path.
service_manual_scope() {
    awk '
        function under(x,d){return x==d || (length(x)>length(d) && substr(x,length(x)-length(d))=="."d)}
        FILENAME==ARGV[1] {want[$1]=1;next}
        /^object-group fqdn / {g=$3; if(seen[g]++) bad=1; next}
        /^!/ {g="";next}
        g!="" && $1=="include" {
            x=tolower($2); own=0
            for(d in want) if(under(x,d)||under(d,x)){
                hit[g]=1; own=1
                if(!under(x,d)) broad[g]=x
            }
            if(!own) other[g]=x
            next
        }
        g!="" && $1=="exclude" {
            for(d in want) if(under(d,tolower($2))) excluded[g]=d
            next
        }
        g!="" && NF && $1!="description" {bad=1}
        END {
            if(bad || g!=""){print "Неполный или неоднозначный снимок групп";exit 1}
            for(g in hit){
                if(found!=""){print "Совпадают две группы "found" и "g;exit 1}
                found=g
            }
            if(found=="") exit
            if(excluded[found]){print "В группе "found" исключён обязательный домен "excluded[found];exit 1}
            if(other[found] || broad[found]){print "Смешанная группа "found" содержит посторонние или более широкие правила";exit 1}
            print found
        }' "$JOURNAL.doh" "$RUNCFG"
}

# A preview is scoped to the selection, route, DNS, list contents and the
# required names. It is not a claim and has no effect on enabled.tsv.
service_choice_digest() {
    {
        printf '%s\n' "$sv_id" "$G" "$sc_target"
        cat "$JOURNAL.doh"
        # Skip generated headers, include all FQDN scopes, DNS and tunnels.
        service_reference_token
        awk '/^ip name-server |^interface / {print}' "$RUNCFG"
        [ ! -f "$SERVICES_STATE" ] || cat "$SERVICES_STATE"
        [ ! -f "$LISTS_CONF" ] || cat "$LISTS_CONF"
    } | sha256sum | cut -d' ' -f1
}

# Only compare addresses already learned by Keenetic. Never create an IP
# rule, probe a domain or infer that the other names on a CDN are related.
service_address_conflicts() {
    awk -v t="$sc_target" '$1=="route" && $2=="object-group" && $4!=t {print $3}' "$RUNCFG" > "$JOURNAL.nets"
    [ -s "$JOURNAL.nets" ] || return 0
    "${VWARD_CURL_BIN:-curl}" -fsS --connect-timeout 2 --max-time 10 \
        "${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}/show/object-group/fqdn" > "$JOURNAL.agh.inc" 2>/dev/null ||
        service_conflict "Не удалось сверить адреса групп с разными маршрутами"
    "$JQ" -r '
        def many: if .==null then [] elif type=="array" then . else [.] end;
        if (.group|type)=="object" or (.group|type)=="array" then
          (.group|many)[] as $g | ($g.entry|many)[] as $e |
          (($e.ipv4|many)+($e.ipv6|many))[] |
          select(.address!=null) | [$g["group-name"],$e.fqdn,.address] | @tsv
        else error("incomplete group data") end' "$JOURNAL.agh.inc" > "$JOURNAL.agh.undo" ||
        service_conflict "Неполный ответ Keenetic об адресах групп"
    sc_overlap=$(awk -F'\t' '
        FILENAME==ARGV[1] {other[$1]=1;next}
        FILENAME==ARGV[2] {need[$1]=1;next}
        NF==3 {
            if ($1 in other) direct[$3]=$1
            x=tolower($2); sub(/[.]$/,"",x)
            while(x!=""){if(x in need) vpn[$3]=x; if(!sub(/^[^.]+[.]/,"",x))break}
        }
        END {for(a in vpn)if(a in direct){print vpn[a]" и группа "direct[a]" используют общий IP при разных маршрутах";exit}}
    ' "$JOURNAL.nets" "$JOURNAL.doh" "$JOURNAL.agh.undo") || die verification_failed
    [ -z "$sc_overlap" ] || service_conflict "$sc_overlap"
}

service_manual_check() {
    valid_group "$G" && [ "$G" != "${VWARD_POLICY_GROUP:-}" ] || service_conflict "Системная группа $G"
    [ ! -e "$SERVICES_ETC/owned/$G" ] && [ ! -L "$SERVICES_ETC/owned/$G" ] ||
        service_conflict "Состав или владелец группы $G изменился"
    [ -n "$sc_target" ] && [ "$sc_target" != ISP ] && [ "$sc_target" != "${VWARD_WAN_INTERFACE:-}" ] ||
        service_conflict "Для сервиса не выбран VPN"
    sc_routes=$(group_routes "$G")
    [ "$sc_routes" = "$sc_target$(printf '\t')auto" ] || {
        case "$sc_routes" in
            "$sc_target$(printf '\t')-") service_conflict "Для $G не подтверждён режим Только VPN (Exclusive) на $sc_target" ;;
            *) service_conflict "Маршрут $G через $(printf '%s' "${sc_routes:-—}" | tr '\t\n' ' '), нужен $sc_target auto" ;;
        esac
    }
    list_managed "$G" || service_conflict "Сначала возьмите список $G под управление в разделе Доменные списки"
    ! grep -qx 'service_adopt=0' "$LISTS_CONF" 2>/dev/null || service_conflict "Подключение к существующим спискам отключено"
    list_dns_inactive "$G"
    if [ -f "$SERVICES_STATE" ]; then
        awk -F'\t' -v i="$sv_id" -v g="$G" 'NF!=3 || seen[$1]++ || ($2==g && $1!=i) {exit 1}' "$SERVICES_STATE" ||
            service_conflict "Группа $G занята или выбор сервисов изменился"
    fi
    grep -Fxq "interface $sc_target" "$RUNCFG" || service_conflict "В снимке нет интерфейса $sc_target"
    group_domains "$G" > "$JOURNAL.moves"
    service_difference "$JOURNAL.doh" "$JOURNAL.moves" > "$JOURNAL.adds" || die write_failed
    sc_n=$(grep -c . "$JOURNAL.adds")
    sc_count=$(service_signature "$G" | grep -Ec '^(include|exclude) ')
    [ $((sc_count + sc_n)) -le "$SERVICE_LIMIT" ] || service_conflict "В $G нет места для $sc_n доменов, лимит $SERVICE_LIMIT"
    # Preserve both native and AdGuard Home DNS decisions.
    sc_yaml=${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}
    [ ! -e "$sc_yaml" ] || [ -r "$sc_yaml" ] || die config_unavailable
    { doh_lines | awk '$(NF-1)=="domain"{print $NF}'
      awk '/^ip name-server / {print $4}' "$RUNCFG"
      vward_agh_smartdns_domains
    } > "$JOURNAL.agh"
    awk 'FILENAME==ARGV[1]{d[$1]=1;next}
        NF {x=tolower($1);for(a in d)if(a==x||substr("."a,length(a)-length(x)+1)=="."x||substr("."x,length(x)-length(a)+1)=="."a)exit 1}' \
        "$JOURNAL.doh" "$JOURNAL.agh" || service_conflict "Домены $G пересекаются с настройками DNS"
}

# Register the exact before image for existing service compensation. No
# route or claim is granted. The receipt covers only this switch's delta.
service_manual_apply() {
    service_txn_begin
    service_txn_snapshot "$G"
    service_txn_backup "$sc_receipt" receipt || die backup_failed
    printf '%s\n' "$sv_id" > "$SV_DIR/receipt-id" || die write_failed
    cp "$SV_DIR/group.$G" "$SV_DIR/expected" || die write_failed
    while IFS= read -r sc_d; do
        valid_domain "$sc_d" || die catalog_invalid
        snapshot
        service_matches "$G" "$SV_DIR/expected" || die reference_preview_changed 75
        if [ "$sv_op" = off ]; then
            printf 'object-group fqdn %s include %s\n' "$G" "$sc_d" >> "$SV_DIR/undo" || die write_failed
            group_set "$G" "$sc_d" remove || die router_rejected
            awk -v d="$sc_d" '!($1=="include" && $2==d)' "$SV_DIR/expected" > "$SV_DIR/next" &&
                mv "$SV_DIR/next" "$SV_DIR/expected" || die write_failed
        else
            printf 'no object-group fqdn %s include %s\n' "$G" "$sc_d" >> "$SV_DIR/undo" || die write_failed
            group_set "$G" "$sc_d" add || die router_rejected
            printf 'include %s\n' "$sc_d" >> "$SV_DIR/expected" || die write_failed
        fi
    done < "$JOURNAL.adds"
    snapshot
    service_matches "$G" "$SV_DIR/expected" || die verification_failed
    if [ -s "$JOURNAL.adds" ]; then
        save_router || die config_save_failed
        snapshot
        service_matches "$G" "$SV_DIR/expected" || die verification_failed
    fi
    mkdir -p "$SERVICES_ETC" || die write_failed
    new_tmp "$sc_receipt" || die write_failed
    if [ "$sv_op" = on ]; then
        { printf '%s\n' "$G"; service_signature "$G" | sha256sum | cut -d' ' -f1; cat "$JOURNAL.adds"; } > "$TMPFILE" || die write_failed
    fi
    service_txn_intend receipt "$sc_receipt"
    install_tmp "$sc_receipt" 0600 || die write_failed
    if [ "$sv_op" = off ]; then
        service_state_set "$sv_id"
        [ -z "$(service_row "$sv_id")" ] || die verification_failed
    else
        service_state_set "$sv_id" "$G" auto
        [ "$(service_row "$sv_id")" = "$sv_id$(printf '\t')$G$(printf '\t')auto" ] || die verification_failed
    fi
    service_txn_commit
    done_ok "service $sv_op $sv_id $G manual delta=$sc_n" changed
}

service_manual_on() {
    sc_target=$(service_target auto "$sv_id")
    [ "$sc_target" != vpn ] || sc_target=$VWARD_TUNNEL_INTERFACE
    service_manual_check
    service_address_conflicts
    [ "$(wc -c < "$JOURNAL.adds")" -le 700 ] || service_conflict "Слишком много доменов для подтверждения в панели"
    sc_sum=$(service_choice_digest)
    [ "${#sc_sum}" -eq 64 ] || die config_unavailable
    if [ -z "$1" ]; then
        printf 'info.complete=%s|%s|%s|%s|%s\n' "$sc_sum" "$G" "$sc_target" "$sc_n" "$(awk '{printf "%s%s", sep, $0;sep=","}' "$JOURNAL.adds")"
        die service_confirmation_required 64
    fi
    [ "$1" = "$sc_sum" ] || die reference_preview_changed 75
    snapshot
    [ "$1" = "$(service_choice_digest)" ] || die reference_preview_changed 75
    service_manual_check
    service_manual_apply
}

op_service() {
    # service on ID auto|TUNNEL | tunnel ID auto|TUNNEL | off ID
    sv_op=$1 sv_id=$2 sv_to=${3:-}
    sc_receipt="$SERVICES_ETC/members.$sv_id"
    if [ "$sv_op" = on ] && [ -n "${4:-}" ]; then
        [ "$sv_to" = auto ] && printf '%s\n' "$4" | grep -Eq '^[0-9a-f]{64}$' || die invalid_value 64
    fi
    printf '%s\n' "$sv_id" | grep -Eq '^[a-z0-9][a-z0-9.@_-]{0,62}$' || die invalid_service 64
    case "$sv_op" in
        on|tunnel)
            case "$sv_to" in auto) ;; ''|*[!A-Za-z0-9_.-]*) die invalid_value 64 ;; esac ;;
        reference)
            valid_group "$sv_to" || die invalid_group 64
            printf '%s\n' "${4:-}" | grep -Eq '^[0-9a-f]{64}$' || die invalid_value 64 ;;
        off) [ -z "$sv_to" ] || die usage 64 ;;
        *) die invalid_operation 64 ;;
    esac
    SV_CAT=$(services_catalog) || die services_unavailable
    # Off for a service that is not on: nothing to do, and nothing of the router is needed (fix.39.2:
    # a Panel showing an old state sent «off» again and got «профиль устройства не определён»).
    sb_off_pending=0
    if [ "$sv_op" = off ]; then
        sb_off_hash=$(printf '%s' "$sv_id" | sha256sum | cut -c1-16)
        sb_off_prefix="service-bootstrap-$sb_off_hash-off-"
        for sb_file in "$CORE_JOURNAL"/"$sb_off_prefix"*/pending; do
            [ -e "$sb_file" ] || [ -L "$sb_file" ] || continue
            sb_pdir=${sb_file%/pending}
            if [ -f "$sb_pdir/done" ] && [ ! -L "$sb_pdir/done" ] &&
                "$JQ" -e '.state == "done" and .saved == true' "$sb_pdir/done" >/dev/null 2>&1; then continue; fi
            sb_off_pending=1
        done
        if [ "$sb_off_pending" = 0 ] && [ -z "$(service_row "$sv_id")" ]; then
            done_ok "service off $sv_id" unchanged
        fi
    fi
    doh_selected_service_guard "$sv_id"
    load_profile_base
    [ "$sv_to" = auto ] || [ "$sv_op" = off ] || [ "$sv_op" = reference ] || is_tunnel "$sv_to" || die unknown_tunnel 64
    service_pending_check
    if [ "$sv_op" = reference ]; then
        change_lock; snapshot
        [ ! -e "$SERVICES_ETC/owned/$sv_to" ] && [ ! -L "$SERVICES_ETC/owned/$sv_to" ] || die service_reference_only 64
        srf_token=$(service_reference_token) || die config_unavailable
        [ "$srf_token" = "$4" ] || die reference_preview_changed 75
        service_reference_matches "$sv_to" "$(service_target auto "$sv_id")" "$sv_id" || die service_reference_only 64
        srf_row=$(service_row "$sv_id")
        [ -z "$srf_row" ] || [ "$srf_row" = "$sv_id$(printf '\t')$sv_to$(printf '\t')auto" ] || die service_reference_only 64
        service_state_set "$sv_id" "$sv_to" auto
        [ "$(service_row "$sv_id")" = "$sv_id$(printf '\t')$sv_to$(printf '\t')auto" ] || die verification_failed
        done_ok "service reference $sv_id $sv_to read-only" changed
    fi
    row=$(service_row "$sv_id")
    G=$(printf '%s' "$row" | cut -f2)
    # The bootstrap-created marker has a matching guarded native OFF path.
    # Do not let the old domain-list helper insert a provider fallback or undo
    # an exclusive route as plain auto. Resume exact pending removal even if
    # the prior run already removed its local selection.
    if [ "$sv_op" = off ]; then
        sb_native_off=$sb_off_pending
        if [ -n "$row" ] && [ "$G" = "VwardService-$sb_off_hash" ]; then
            snapshot
            if service_signature "$G" | grep -q '^description VWARD-service-bootstrap-'; then sb_native_off=1; fi
        fi
        if [ "$sb_native_off" = 1 ]; then
            [ -x "$CORE_BIN" ] && [ ! -e "$CORE_PANEL_OFF" ] || die core_unavailable
            SV_BOOTSTRAP_PREFIX=$sb_off_prefix
            change_lock
            sb_pin=$(printf '%s' "$row" | cut -f3)
            sb_out=$(mktemp /tmp/vward-service-bootstrap-off.XXXXXX) || die temporary_file_unavailable
            if "$CORE_BIN" service-bootstrap-off "$ETC/route-engine" "$CHANGE_LOCK" "$CORE_JOURNAL" "$sv_id" "$sb_pin" > "$sb_out" 2>&1; then
                audit "service exclusive off $sv_id: $(tail -n1 "$sb_out")"
                rm -f "$sb_out"
                done_ok "service off $sv_id native exclusive removal saved" changed
            fi
            RELAY_REASON=$(tail -n1 "$sb_out" | cut -c1-200)
            rm -f "$sb_out"
            die service_bootstrap_held 75
        fi
    fi
    # New explicitly pinned VWARD VPN service: stage the private empty group,
    # exclusive route and members in the native transaction, never the older
    # shell path (which populated members before binding and edited DNS).
    if [ "$sv_op" = on ] && [ "$sv_to" != auto ]; then
        case "$sv_to" in OpkgTun[0-9]) sb_explicit=1 ;; *) sb_explicit=0 ;; esac
        if [ "$sb_explicit" = 1 ]; then
            sb_hash=$(printf '%s' "$sv_id" | sha256sum | cut -c1-16)
            [ "${#sb_hash}" -eq 16 ] || die config_unavailable
            sb_prefix="service-bootstrap-$sb_hash-"
            sb_pending=0
            for sb_file in "$CORE_JOURNAL"/"$sb_prefix"*/pending; do
                [ -e "$sb_file" ] || [ -L "$sb_file" ] || continue
                sb_pdir=${sb_file%/pending}
                if [ -f "$sb_pdir/done" ] && [ ! -L "$sb_pdir/done" ] &&
                    "$JQ" -e '.state == "done" and .saved == true' "$sb_pdir/done" >/dev/null 2>&1; then continue; fi
                sb_pending=1
            done
            if [ -z "$row" ] || [ "$sb_pending" = 1 ]; then
                [ -x "$CORE_BIN" ] && [ ! -e "$CORE_PANEL_OFF" ] || die core_unavailable
                SV_BOOTSTRAP_PREFIX=$sb_prefix
                change_lock
                sb_out=$(mktemp /tmp/vward-service-bootstrap.XXXXXX) || die temporary_file_unavailable
                # Direct child of the lock owner (not a command substitution).
                if "$CORE_BIN" service-bootstrap "$SERVICES_BUNDLED" "$ETC/route-engine" "$CHANGE_LOCK" "$CORE_JOURNAL" "$sv_id" "$sv_to" > "$sb_out" 2>&1; then
                    audit "service bootstrap $sv_id: $(tail -n1 "$sb_out")"
                    rm -f "$sb_out"
                    done_ok "service on $sv_id native exclusive configuration saved; client path unverified" changed
                fi
                RELAY_REASON=$(tail -n1 "$sb_out" | cut -c1-200)
                rm -f "$sb_out"
                die service_bootstrap_held 75
            fi
        fi
    fi
    if [ -n "$row" ]; then
        [ "$sv_op" != on ] || [ -z "${4:-}" ] || die reference_preview_changed 75
        if [ -s "$sc_receipt" ]; then
            change_lock
            snapshot
            valid_group "$G" && [ -f "$sc_receipt" ] && [ ! -L "$sc_receipt" ] && [ -O "$sc_receipt" ] &&
                [ "$(ls -ln "$sc_receipt" | awk '{print $1}')" = -rw------- ] &&
                [ "$(head -n 1 "$sc_receipt")" = "$G" ] &&
                [ "$(service_row "$sv_id")" = "$row" ] &&
                [ "$(service_signature "$G" | sha256sum | cut -d' ' -f1)" = "$(sed -n '2p' "$sc_receipt")" ] ||
                service_conflict "Состав или маршрут $G изменился после включения сервиса"
            JOURNAL=$(mktemp /tmp/vward-console-service.XXXXXX) || die temporary_file_unavailable
            service_required "$sv_id" || die catalog_invalid
            sc_target=$(service_target auto "$sv_id")
            [ "$sc_target" != vpn ] || sc_target=$VWARD_TUNNEL_INTERFACE
            service_manual_check
            if [ "$sv_op" = on ] && [ "$sv_to" = auto ] && [ "$sc_n" = 0 ]; then
                done_ok "service on $sv_id $G verified" unchanged
            fi
            [ "$sv_op" = off ] || die service_reference_only 64
            sed '1,2d' "$sc_receipt" > "$JOURNAL.adds" || die write_failed
            sc_n=$(grep -c . "$JOURNAL.adds")
            service_manual_apply
        fi
        snapshot
        if ! service_owned "$G"; then
            if [ "$sv_op" = off ]; then
                service_state_set "$sv_id"
                done_ok "service off $sv_id reference-only" changed
            fi
            if [ ! -e "$SERVICES_ETC/owned/$G" ] && [ ! -L "$SERVICES_ETC/owned/$G" ] &&
               service_reference_matches "$G" "$(service_target "$sv_to" "$sv_id")" "$sv_id"; then
                done_ok "service $sv_op $sv_id $G observed route unchanged" unchanged
            fi
            die service_reference_only 64
        fi
    fi

    if [ -n "$row" ] && [ "${G#VwardService-}" != "$G" ] && service_signature "$G" | grep -q '^description VWARD-service-bootstrap-'; then
        # A selected exclusive bootstrap route must not be silently changed
        # into the old fallback-capable auto route by another Panel click.
        sb_pin=$(printf '%s\n' "$row" | cut -f3)
        [ "$sv_op" != off ] || die service_bootstrap_held 75
        [ "$sv_to" = "$sb_pin" ] && [ "$(group_routes "$G")" = "$sb_pin$(printf '\t')auto reject" ] ||
            die service_bootstrap_held 75
        done_ok "service $sv_id existing exclusive configuration; client path unverified" unchanged
    fi
    if [ "$sv_op" = tunnel ]; then
        [ -n "$row" ] || die service_not_enabled 64
        service_txn_begin
        service_txn_group "$G"
        service_route "$G" "$(service_target "$sv_to" "$sv_id")" || die "$SR_ERR"
        service_state_set "$sv_id" "$G" "$sv_to"
        service_txn_commit
        done_ok "service tunnel $sv_id $G $sv_to" changed
    fi

    if [ "$sv_op" = off ]; then
        [ -n "$row" ] || done_ok "service off $sv_id" unchanged
        snapshot
        service_txn_begin
        service_txn_group "$G"
        if grep -qx "object-group fqdn $G" "$RUNCFG"; then
            # The route off first (Smart DNS lines come back), then the list goes.
            service_route "$G" bypass || die "$SR_ERR"
            change_lock
            snapshot
            service_owned "$G" || die service_reference_only 64
            t=$(group_route "$G"); t=${t%%"$(printf '\t')"*}
            [ -z "$t" ] || ndm "dns-proxy no route object-group $G $t" || die router_rejected
            # Inverse creation/body commands are durable before deletion.
            awk -v g="$G" '!/^route=/ {a[++n]=$0}
                END {for(i=n;i>0;i--) print "object-group fqdn " g " " a[i];
                     print "object-group fqdn " g}' "$SV_DIR/group.$G" >> "$SV_DIR/undo" || die write_failed
            : > "$SV_DIR/deleted.$G" || die write_failed
            ndm "no object-group fqdn $G" || die router_rejected
            snapshot
            ! grep -qx "object-group fqdn $G" "$RUNCFG" || die verification_failed
            save_router || die config_save_failed
            rm -f "${LISTS_STATE:?}/${G:?}" "$SERVICES_ETC/owned/$G"
        fi
        service_state_set "$sv_id"
        service_txn_commit
        done_ok "service off $sv_id $G" changed
    fi

    # on: already on means a new tunnel.
    if [ -n "$row" ]; then
        service_txn_begin
        service_txn_group "$G"
        service_route "$G" "$(service_target "$sv_to" "$sv_id")" || die "$SR_ERR"
        service_state_set "$sv_id" "$G" "$sv_to"
        service_txn_commit
        done_ok "service on $sv_id $G $sv_to" changed
    fi
    "$JQ" -e --arg i "$sv_id" 'any(.services[]; .id == $i)' "$SV_CAT" >/dev/null 2>&1 || die unknown_service 64
    title=$("$JQ" -r --arg i "$sv_id" '.services[] | select(.id == $i) | .title' "$SV_CAT")
    case "$title" in ''|*'"'*|*"$(printf '\134')"*) die unknown_service 64 ;; esac
    change_lock
    JOURNAL=$(mktemp /tmp/vward-console-service.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    service_domains "$sv_id" "$JOURNAL.doh" || die unknown_service 64
    n=$(grep -c . "$JOURNAL.doh")
    [ "$n" -le "$SERVICE_LIMIT" ] || die service_too_big 64
    snapshot
    sc_bound=0
    if [ "$sv_to" = auto ] && service_required "$sv_id"; then
        sc_bound=1
        n=$(grep -c . "$JOURNAL.doh")
        [ "$n" -le "$SERVICE_LIMIT" ] || die service_too_big 64
    fi
    if [ -n "${4:-}" ]; then
        [ "$sc_bound" = 1 ] && [ -z "$(service_row "$sv_id")" ] || die reference_preview_changed 75
        G=$(service_manual_scope) || service_conflict "$G"
        [ -n "$G" ] || die reference_preview_changed 75
        service_manual_on "$4"
    fi
    sv_proven=$(service_origin "$sv_id" "$(service_target "$sv_to" "$sv_id")")
    if [ -n "$sv_proven" ]; then
        G=$sv_proven
        service_txn_begin
        service_txn_reconnect "$G"
        service_state_set "$sv_id" "$G" "$sv_to"
        release_lock
        service_route "$G" "$(service_target "$sv_to" "$sv_id")" || die "$SR_ERR"
        service_txn_commit
        done_ok "service on $sv_id $G $sv_to reconnected" changed
    fi
    if [ "$sc_bound" = 1 ]; then
        G=$(service_manual_scope) || service_conflict "$G"
        if [ -n "$G" ]; then service_manual_on ""; fi
    fi
    sv_found=$(service_adopt "$title" "$JOURNAL.doh")
    if [ -n "$sv_found" ]; then
        # The list is there already: it is taken, not made again; the others are duplicates.
        G=$(printf '%s\n' "$sv_found" | awk 'NR == 1 {print $2}')
        sv_dups=$(printf '%s\n' "$sv_found" | awk 'NR > 1 {printf "%s%s", c, $2; c = ","}')
        # Do not repoint, refresh or delete a group discovered by similarity.
        # Sandbox (fix.39.4, owner 16.11.2026): what the service would add to that list is said in the
        # Panel and the journal; nothing is written.
        service_cover "$G" "$JOURNAL.doh" "$sv_id"
        die service_reference_only 64
    fi
    if [ "$sc_bound" = 0 ] && [ "$sv_to" = auto ]; then
        # A low-overlap unbound service must not create a shadow group.
        sc_hit=$(service_manual_scope) || service_conflict "$sc_hit"
        [ -z "$sc_hit" ] || service_conflict "Для списка $sc_hit нет подтверждённых обязательных доменов сервиса"
    fi
    G=$(free_list_name) || die no_free_list
    service_txn_begin
    service_txn_new_group "$G" "$title"
    ndm "object-group fqdn $G" || die router_rejected
    ndm "object-group fqdn $G description \"$title\"" || die router_rejected
    while IFS= read -r d; do
        ndm "object-group fqdn $G include $d" || die list_limit
    done < "$JOURNAL.doh"
    snapshot
    group_domains "$G" | cmp -s - "$JOURNAL.doh" || die verification_failed
    save_router || die config_save_failed
    service_claim "$G"
    TXN=0
    service_state_set "$sv_id" "$G" "$sv_to"
    release_lock
    service_route "$G" "$(service_target "$sv_to" "$sv_id")" || die "$SR_ERR"
    service_txn_commit
    done_ok "service on $sv_id $G $sv_to domains=$n" changed
}

# services-refresh: the catalog of the day (iplist, built by VWARD's workflow),
# kept only when it is valid; the lists of services switched on follow it.
op_services_refresh() {
    service_pending_check
    mkdir -p "$(dirname "$SERVICES_FETCHED")" || die write_failed
    new_tmp "$SERVICES_FETCHED" || die write_failed
    # Through vward_fetch of the device profile: when curl crashes on HTTPS, the TLS of
    # uclient-fetch or of the VLESS module's Xray downloads (no crash on every refresh).
    command -v vward_fetch >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    # No -f: the HTTP status tells «not published» (404) from a download that failed.
    if command -v vward_fetch >/dev/null 2>&1; then
        VWARD_CURL_BIN=${VWARD_CURL_BIN:-$(command -v curl)}
        sv_code=$(vward_fetch -sS --connect-timeout 10 --max-time 60 --max-filesize 524288 -o "$TMPFILE" -w '%{http_code}' "$SERVICES_URL" 2>/dev/null)
    else
        sv_code=$("${VWARD_CURL_BIN:-curl}" --http1.1 -sS --connect-timeout 10 --max-time 60 --max-filesize 524288 -o "$TMPFILE" -w '%{http_code}' "$SERVICES_URL" 2>/dev/null)
    fi || die download_failed
    case "$sv_code" in
        200) ;;
        # The daily catalog is not published (its branch or workflow is missing): not an error,
        # the lists keep following the catalog of the package, one line in the journal.
        404) rm -f "${TMPFILE:?}"; TMPFILE=
             done_ok "services-refresh catalog not published, the package catalog is used" unchanged ;;
        *) die download_failed ;;
    esac
    services_valid "$TMPFILE" || die catalog_invalid
    fetched=changed
    [ ! -f "$SERVICES_FETCHED" ] || ! cmp -s "$TMPFILE" "$SERVICES_FETCHED" || fetched=unchanged
    service_txn_begin
    mv "$TMPFILE" "$SV_DIR/catalog.new" || die write_failed
    TMPFILE=
    SV_CAT="$SV_DIR/catalog.new"
    change_lock
    JOURNAL=$(mktemp /tmp/vward-console-service.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    snapshot
    moved=0
    sv_tab=$(printf '\t')
    : > "$JOURNAL.owned"
    if [ -s "$SERVICES_STATE" ]; then
        while IFS="$sv_tab" read -r id grp pin; do
            ds_refresh_rc=0
            vward_doh_intent_presence "$ETC/doh-service-intents.private" "$id" || ds_refresh_rc=$?
            case "$ds_refresh_rc" in
                0) ds_refresh=$(dint_context && dint_show) || die scope_unverified 75
                   vward_doh_selected_service "$ds_refresh" "$id" || die scope_unverified 75
                   continue ;;
                1) ;;
                *) die scope_unverified 75 ;;
            esac
            service_owned "$grp" || continue
            # The grouped writer owns functional coverage on an exclusive
            # tunnel route. A downloaded membership catalog can omit its
            # learned dependencies or include unrelated infrastructure.
            sv_routes=$(group_routes "$grp") || die config_unavailable
            case "$sv_routes" in
                OpkgTun[0-9]"$sv_tab-") continue ;;
            esac
            service_domains "$id" "$JOURNAL.doh" || die catalog_invalid
            if service_required "$id"; then
                # A daily list cannot shrink or broaden the functional profile.
                continue
            fi
            [ "$(grep -c . "$JOURNAL.doh")" -le "$SERVICE_LIMIT" ] || die service_too_big 64
            service_txn_group "$grp"
            group_domains "$grp" > "$JOURNAL.moves"
            # Retire old members first so a valid 300->300 update fits throughout.
            service_difference "$JOURNAL.moves" "$JOURNAL.doh" > "$JOURNAL.dels" || die write_failed
            service_difference "$JOURNAL.doh" "$JOURNAL.moves" > "$JOURNAL.adds" || die write_failed
            while IFS= read -r d; do
                printf 'object-group fqdn %s include %s\n' "$grp" "$d" >> "$SV_DIR/undo" || die write_failed
                ndm "no object-group fqdn $grp include $d" || die router_rejected
            done < "$JOURNAL.dels"
            while IFS= read -r d; do
                printf 'no object-group fqdn %s include %s\n' "$grp" "$d" >> "$SV_DIR/undo" || die write_failed
                ndm "object-group fqdn $grp include $d" || die list_limit
            done < "$JOURNAL.adds"
            if ! cmp -s "$JOURNAL.moves" "$JOURNAL.doh"; then
                moved=$((moved + 1))
                snapshot
                group_domains "$grp" | cmp -s - "$JOURNAL.doh" || die verification_failed
                service_claim "$grp"
            fi
        done < "$SERVICES_STATE"
    fi
    [ "$moved" = 0 ] || save_router || die config_save_failed
    if [ "$fetched" = changed ]; then
        new_tmp "$SERVICES_FETCHED" || die write_failed
        cp "$SV_DIR/catalog.new" "$TMPFILE" || die write_failed
        service_txn_intend catalog "$SERVICES_FETCHED"
        install_tmp "$SERVICES_FETCHED" 0644 || die write_failed
    fi
    rm -f "$JOURNAL.adds" "$JOURNAL.dels"
    service_txn_commit
    [ "$moved" = 0 ] && [ "$fetched" = unchanged ] && done_ok "services-refresh" unchanged
    done_ok "services-refresh catalog=$fetched lists=$moved" changed
}

# ---------- Tunnels: replace a configuration, create, delete, subnets ----------
#
# A WireGuard/AmneziaWG .conf is parsed into a plan of Keenetic commands.  A
# new configuration is always proven first on a temporary interface: only
# after its server answers a handshake is it written into the target tunnel,
# so a bad file never touches a working tunnel.  Keenetic hides the private
# key in its configuration, so VWARD keeps each applied .conf (root-only, the
# last three) to be able to go back.  The running configuration is saved only
# after the tunnel answers; until then a router reboot also restores it.

TUNNEL_STORE="$ETC/tunnels"
TEST_ADDRESS="192.0.2.254 255.255.255.255"
HANDSHAKE_WAIT=${VWARD_TUNNEL_HANDSHAKE_WAIT:-30}

wg_key() { printf '%s\n' "$1" | grep -Eq '^[A-Za-z0-9+/]{42}[AEIMQUYcgkosw048]=$'; }

prefix_mask() {
    awk -v p="$1" 'BEGIN { if (p !~ /^[0-9]+$/ || p > 32) exit 1
        for (i = 0; i < 4; i++) { b = (p >= 8) ? 8 : (p > 0 ? p : 0); p -= b; m = m (i ? "." : "") (256 - 2 ^ (8 - b)) % 256 }
        print m }'
}

conf_get() { sed -n "s/^$1=//p" "$2" | head -n 1; }

conf_parse() {
    # conf_parse FILE PLAN: validated plan lines (key=value) or error=conf_<what>.
    [ -s "$1" ] && [ "$(wc -c < "$1")" -le 16384 ] || die conf_empty 64
    cp_raw="$2.raw"
    awk '
        { sub(/\r$/, ""); line = $0; sub(/^[ \t]+/, "", line); sub(/[ \t]+$/, "", line) }
        line == "" || substr(line, 1, 1) == "#" || substr(line, 1, 1) == ";" { next }
        line ~ /^\[/ { sec = tolower(line); if (sec == "[peer]") peers++; next }
        { i = index(line, "="); if (!i) { print "error=conf_syntax"; exit }
          ko = substr(line, 1, i - 1); v = substr(line, i + 1)
          sub(/[ \t]+$/, "", ko); sub(/^[ \t]+/, "", v); k = tolower(ko)
          if (ko ~ /^[A-Za-z0-9_]+$/) print "name." k "=" ko
          if (sec == "[interface]") print "if." k "=" v
          else if (sec == "[peer]" && peers == 1) print "peer." k "=" v
          else if (sec != "[peer]") { print "error=conf_syntax"; exit } }
        END { if (peers != 1) print "error=conf_peer_count" }' "$1" > "$cp_raw" || die conf_syntax 64
    err=$(sed -n 's/^error=//p' "$cp_raw" | head -n 1)
    [ -z "$err" ] || { rm -f "$cp_raw"; die "$err" 64; }

    priv=$(conf_get if.privatekey "$cp_raw"); wg_key "$priv" || die conf_key_private 64
    pub=$(conf_get peer.publickey "$cp_raw"); wg_key "$pub" || die conf_public_key 64
    psk=$(conf_get peer.presharedkey "$cp_raw"); [ -z "$psk" ] || wg_key "$psk" || die conf_preshared_key 64

    addr=$(conf_get if.address "$cp_raw" | tr ',' '\n' | sed 's/^ *//; s/ *$//' | grep -E '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(/[0-9]+)?$' | head -n 1)
    [ -n "$addr" ] || die conf_address 64
    ip=${addr%/*}; bits=32; [ "$ip" = "$addr" ] || bits=${addr#*/}
    printf '%s\n' "$ip" | awk -F. '{for (i = 1; i <= 4; i++) if ($i > 255) exit 1}' || die conf_address 64
    mask=$(prefix_mask "$bits") || die conf_address 64

    ep=$(conf_get peer.endpoint "$cp_raw")
    host=${ep%:*} port=${ep##*:}
    case "$host" in ''|*[!A-Za-z0-9.-]*) die conf_endpoint 64 ;; esac
    case "$port" in ''|*[!0-9]*) die conf_endpoint 64 ;; esac
    [ "$port" -ge 1 ] && [ "$port" -le 65535 ] || die conf_endpoint 64

    mtu=$(conf_get if.mtu "$cp_raw")
    [ -z "$mtu" ] || valid_int_range "$mtu" 1280 1500 || die conf_mtu 64
    # Newer AmneziaWG gives a range (25-35); Keenetic takes one value, the lower one.
    ka=$(conf_get peer.persistentkeepalive "$cp_raw")
    case "$ka" in *-*) ka_hi=${ka#*-} ka=${ka%%-*}; valid_int_range "$ka_hi" 0 65535 || die conf_keepalive 64 ;; esac
    [ -z "$ka" ] || valid_int_range "$ka" 0 65535 || die conf_keepalive 64
    # Every setting has a home, none is dropped: Keenetic's own commands, VWARD's AmneziaWG
    # engine (vward-awg: AmneziaWG 3.x, KeeneticOS 5.1 has no command for it), or the
    # computer's wg-quick (Table, PostUp...: the router does these itself; named in the Panel).
    # A setting neither Keenetic nor the engine knows stops the import, by name: without it
    # the tunnel would connect differently from the file, or not at all.
    cp_where=$(awk -F= '/^(if|peer)\./ {print $1}' "$cp_raw" | awk '!s[$0]++' | while IFS= read -r k; do
        case "$k" in
            if.privatekey|if.address|if.dns|if.mtu|if.listenport|if.jc|if.jmin|if.jmax|if.s[1-4]|if.h[1-4]|if.i[1-5]) ;;
            peer.publickey|peer.presharedkey|peer.allowedips|peer.endpoint|peer.persistentkeepalive) ;;
            if.headerprotectionkey|if.contentpaddingaddition|if.rekeyaftertime|if.rekeytimeout|if.rejectaftertime|if.keepalivetimeout|if.maxhandshakeattempts|if.randomtrailers|if.disablecookies) echo engine ;;
            if.table|if.preup|if.postup|if.predown|if.postdown|if.saveconfig|if.fwmark) echo "host $k" ;;
            *) echo "unknown $k" ;;
        esac
    done)
    # The file's own spelling of a setting (PostUp, not postup); a name awk could not keep, as is.
    cp_names() {
        printf '%s\n' "$cp_where" | sed -n "s/^$1 [a-z]*\.//p" | while IFS= read -r k; do
            o=$(conf_get "name.$k" "$cp_raw"); printf '%s\n' "${o:-$k}"
        done | tr -cd 'A-Za-z0-9_.\n-' | head -n 20 | tr '\n' ',' | sed 's/,$//'
    }
    unknown=$(cp_names unknown)
    [ -z "$unknown" ] || { rm -f "$cp_raw"; printf 'reason=%s\n' "$unknown"; die conf_unknown_setting 64; }
    hostonly=$(cp_names host)
    allowed=$(conf_get peer.allowedips "$cp_raw"); [ -n "$allowed" ] || allowed=0.0.0.0/0

    {
        echo "private=$priv"; echo "peer=$pub"; [ -z "$psk" ] || echo "psk=$psk"
        echo "address=$ip $mask"; echo "endpoint=$host:$port"
        [ -z "$mtu" ] || echo "mtu=$mtu"
        [ -z "$ka" ] || [ "$ka" = 0 ] || echo "keepalive=$ka"
        [ -z "$hostonly" ] || echo "hostonly=$hostonly"
        ! printf '%s\n' "$cp_where" | grep -qx engine || echo "engine=1"
    } > "$2" || die write_failed
    printf '%s\n' "$allowed" | tr ',' '\n' | sed 's/^ *//; s/ *$//' | while IFS= read -r a; do
        case "$a" in
            ::/0) echo "allow=:: 0" ;;
            *:*|'') ;;
            */*) m=$(prefix_mask "${a#*/}") || exit 1; echo "allow=${a%/*} $m" ;;
            *) echo "allow=$a 255.255.255.255" ;;
        esac
    done >> "$2" || die conf_allowed_ips 64

    # AmneziaWG, in Keenetic's order: jc jmin jmax s1 s2 h1 h2 h3 h4 [s3 s4 [i1..i5]].
    if [ -n "$(conf_get if.jc "$cp_raw")" ]; then
        asc=""
        for k in jc jmin jmax s1 s2; do
            v=$(conf_get "if.$k" "$cp_raw"); [ -n "$v" ] || v=0
            case "$v" in *[!0-9]*) die conf_awg 64 ;; esac
            asc="$asc $v"
        done
        n=1
        for k in h1 h2 h3 h4; do
            v=$(conf_get "if.$k" "$cp_raw"); [ -n "$v" ] || v=$n
            n=$((n + 1))
            printf '%s\n' "$v" | grep -Eq '^[0-9]+(-[0-9]+)?$' || die conf_awg 64
            asc="$asc $v"
        done
        s3=$(conf_get if.s3 "$cp_raw") s4=$(conf_get if.s4 "$cp_raw") ilast=0
        for n in 1 2 3 4 5; do [ -z "$(conf_get "if.i$n" "$cp_raw")" ] || ilast=$n; done
        if [ -n "$s3$s4" ] || [ "$ilast" != 0 ]; then
            for v in "${s3:-0}" "${s4:-0}"; do
                case "$v" in *[!0-9]*) die conf_awg 64 ;; esac
                asc="$asc $v"
            done
            n=1
            while [ "$n" -le "$ilast" ]; do
                v=$(conf_get "if.i$n" "$cp_raw")
                case "$v" in *'"'*|*"$(printf '\134')"*) die conf_awg 64 ;; esac
                [ "${#v}" -le 4096 ] || die conf_awg 64
                asc="$asc \"$v\""
                n=$((n + 1))
            done
        fi
        echo "asc=${asc# }" >> "$2"
    fi
    rm -f "$cp_raw"
}

tunnel_block() {
    # tunnel_block NAME: the interface block of the running configuration.
    awk -v n="interface $1" '$0 == n {on = 1; next} on && /^!/ {exit} on {print}' "$RUNCFG"
}

tunnel_names() {
    { printf '%s\n' "${VWARD_TUNNEL_INTERFACE:-}"
      vward_map_tunnels "$(vward_device_map 2>/dev/null)" | awk '{print $1}'
      # The engine's tunnels (Keenetic «OpkgTun» connections) take lists like any tunnel.
      [ ! -f "$AWG_TUNNELS" ] || awk -F'\t' '{print $2}' "$AWG_TUNNELS"
      [ ! -f "$VLESS_TUNNELS" ] || awk -F'\t' '{print $2}' "$VLESS_TUNNELS"; } | awk 'NF && !s[$0]++'
}
# An engine's tunnel whose settings are gone has no adapter, so no place in the map: Keenetic
# still has it, and it must be deletable (Viva 2026-10-18: «туннель не найден»). Asked only then.
is_tunnel() {
    tunnel_names | grep -qxF -- "$1" && return 0
    case "$1" in OpkgTun[0-9]|OpkgTun[0-9][0-9]) ;; *) return 1 ;; esac
    command -v vward_keenetic_config >/dev/null 2>&1 &&
        vward_keenetic_config 2>/dev/null | grep -qx "interface $1"
}
# engine_tunnel NAME: the tunnel is one of VWARD's engines; ENG is that engine.
engine_tunnel() {
    for et in "$AWG_TUNNELS:$AWG_ENGINE" "$VLESS_TUNNELS:$VLESS_ENGINE"; do
        [ -f "${et%%:*}" ] && awk -F'\t' -v p="$1" '$2 == p {f = 1} END {exit f ? 0 : 1}' "${et%%:*}" && { ENG=${et#*:}; return 0; }
    done
    return 1
}

free_tunnel_name() {
    n=0
    while [ "$n" -lt 32 ]; do
        grep -qx "interface Wireguard$n" "$RUNCFG" || { printf 'Wireguard%s\n' "$n"; return 0; }
        n=$((n + 1))
    done
    return 1
}

# address_taken IFACE ADDRESS: another interface of the running configuration already has
# this IPv4 address (Keenetic refuses two tunnels with one address, and a half-applied
# create would only end in a rollback).
address_taken() {
    awk -v skip="$1" -v a="$2" '
        /^[^ \t!]/ {cur = ($1 == "interface") ? $2 : ""}
        cur != "" && cur != skip && $1 == "ip" && $2 == "address" {ip = $3; sub(/\/.*/, "", ip); if (ip == a) {print cur; f = 1; exit}}
        END {exit f ? 0 : 1}' "$RUNCFG"
}

apply_plan() {
    # apply_plan IFACE PLAN ADDRESS: interface settings and its one peer.
    ndm_secret "interface $1 wireguard private-key $(conf_get private "$2")" || die conf_rejected_key
    ndm "interface $1 ip address $3" || die conf_rejected_address
    m=$(conf_get mtu "$2"); [ -z "$m" ] || ndm "interface $1 ip mtu $m" || die conf_rejected_mtu
    a=$(conf_get asc "$2")
    # AP_AWG_SOFT=1: a refused AmneziaWG line returns 3 (the caller hands the file to
    # VWARD's engine) instead of ending the job.
    if [ -n "$a" ]; then ndm "interface $1 wireguard asc $a" || { [ "${AP_AWG_SOFT:-0}" = 1 ] && return 3; die conf_rejected_awg; }
    else ndm "no interface $1 wireguard asc" || :; fi
    p=$(conf_get peer "$2")
    ndm "interface $1 wireguard peer $p" || die conf_rejected_peer
    ndm "interface $1 wireguard peer $p endpoint $(conf_get endpoint "$2")" || die conf_rejected_endpoint
    k=$(conf_get keepalive "$2")
    ndm "interface $1 wireguard peer $p keepalive-interval ${k:-25}" || die conf_rejected_keepalive
    s=$(conf_get psk "$2"); [ -z "$s" ] || ndm_secret "interface $1 wireguard peer $p preshared-key $s" || die conf_rejected_preshared_key
    sed -n 's/^allow=//p' "$2" | while IFS= read -r al; do
        ndm "interface $1 wireguard peer $p allow-ips $al" || exit 1
    done || die conf_rejected_allowed_ips
    ndm "interface $1 wireguard peer $p connect" || die conf_rejected_connect
    ndm "interface $1 up" || die conf_rejected_up
}

handshake_ok() {
    # handshake_ok IFACE: the server answered within the wait.
    hs_curl=${VWARD_CURL_BIN:-curl} hs_w=0
    while [ "$hs_w" -le "$HANDSHAKE_WAIT" ]; do
        "$hs_curl" -s --max-time 3 "${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}/show/interface?name=$1" 2>/dev/null |
            "$JQ" -e '[.wireguard.peer[]? | select(.online == true and ((.["last-handshake"] // 999999) | tonumber) < 120)] | length > 0' >/dev/null 2>&1 && return 0
        sleep 2
        hs_w=$((hs_w + 2))
    done
    return 1
}

tunnel_test() {
    # tunnel_test PLAN: prove the configuration on a temporary interface, then remove it.
    TMP_IF=$(free_tunnel_name) || die no_free_tunnel
    ndm "interface $TMP_IF" || die router_rejected
    echo "no interface $TMP_IF" >> "$JOURNAL"
    ndm "interface $TMP_IF description \"VWARD test\"" || :
    apply_plan "$TMP_IF" "$1" "$TEST_ADDRESS"
    handshake_ok "$TMP_IF" || die tunnel_no_handshake
    ndm "no interface $TMP_IF" || die router_rejected
    grep -vx "no interface $TMP_IF" "$JOURNAL" > "$JOURNAL.t"; mv -f "$JOURNAL.t" "$JOURNAL"
    snapshot
}

store_conf() {
    # store_conf IFACE FILE: keep the applied .conf, the last three, root-only.
    sc_dir="$TUNNEL_STORE/$1"
    (umask 077; mkdir -p "$sc_dir") || return 1
    if [ -f "$sc_dir/current.conf" ]; then
        [ ! -f "$sc_dir/prev1.conf" ] || mv -f "$sc_dir/prev1.conf" "$sc_dir/prev2.conf"
        mv -f "$sc_dir/current.conf" "$sc_dir/prev1.conf"
    fi
    cp "$2" "$sc_dir/current.conf" && chmod 0600 "$sc_dir/current.conf"
}

# step NAME: where a tunnel job stands; the Panel's progress window reads these lines.
step() { printf 'step=%s\n' "$1"; }

# create_on_engine: the new tunnel goes to VWARD's AmneziaWG engine on a Keenetic «OpkgTun»
# connection (a format the firmware has no command for, or one it refused).
create_on_engine() {
    [ -x "$AWG_ENGINE" ] || die engine_unavailable
    snapshot
    ! address_taken - "$(conf_get address "$PLAN" | awk '{print $1}')" || die tunnel_address_taken 64
    engine_add "$tc_arg" "$tc_file" "$tc_keep"
    case "$(printf '%s\n' "$en_out" | tail -n 1)" in
        result=changed) ;;
        error=*) relay_reason "$en_out"
                 en_err=$(printf '%s\n' "$en_out" | sed -n 's/^error=//p' | tail -n 1)
                 case "$en_err" in ''|*[!a-z0-9_]*) en_err=engine_failed ;; esac
                 die "$en_err" ;;
        *) die engine_failed ;;
    esac
    invalidate_device_map
    printf '%s\n' "$en_out" | grep -E '^info\.(name|handshake)=' | head -n 2
    tunnel_summary "$PLAN"
    done_ok "tunnel-conf create engine $(printf '%s\n' "$en_out" | sed -n 's/^info\.name=//p') endpoint=$(conf_get endpoint "$PLAN")" changed
}

# engine_add DESCRIPTION FILE [keep]: the engine's add; its steps reach the job's output on fd 3.
# «keep»: the owner chose to keep the tunnel although the server did not answer.
engine_add() {
    exec 3>&1
    en_out=$("$AWG_ENGINE" add "$1" "$2" ${3:+"$3"} 2>/dev/null)
    exec 3>&-
}

# tunnel_kind NAME: firmware | awg | vless - who holds the tunnel.
tunnel_kind() {
    if engine_tunnel "$1"; then
        [ "$ENG" = "$VLESS_ENGINE" ] && [ "$VLESS_ENGINE" != "$AWG_ENGINE" ] && echo vless || echo awg
    else echo firmware; fi
}

# tunnel_dups PLAN: «info.same» is the tunnel that already has this server key (the same
# configuration), «info.sameaddr» the interface that already has this address in the tunnel.
# The Panel asks before it replaces or adds; the keys themselves are never printed.
tunnel_dups() {
    td_peer=$(conf_get peer "$1"); td_addr=$(conf_get address "$1" | awk '{print $1}')
    td_same=$(awk -v k="$td_peer" '/^[^ \t!]/ {cur = ($1 == "interface") ? $2 : ""}
        cur != "" && $1 == "wireguard" && $2 == "peer" && $3 == k {print cur; exit}' "$RUNCFG")
    if [ -z "$td_same" ] && [ -f "$AWG_TUNNELS" ]; then
        td_same=$(while IFS="$(printf '\t')" read -r td_n td_name _; do
            tr -d '\r' 2>/dev/null < "${AWG_TUNNELS%/*}/t$td_n.conf" |
                awk -F= -v k="$td_peer" 'tolower($1) ~ /^[ \t]*publickey[ \t]*$/ {v = substr($0, index($0, "=") + 1); gsub(/[ \t]/, "", v); if (v == k) f = 1} END {exit f ? 0 : 1}' &&
                { printf '%s\n' "$td_name"; break; }
        done < "$AWG_TUNNELS")
    fi
    td_have=$(awk -v skip=- -v a="$td_addr" '/^[^ \t!]/ {cur = ($1 == "interface") ? $2 : ""}
        cur != "" && $1 == "ip" && $2 == "address" {ip = $3; sub(/\/.*/, "", ip); if (ip == a) {print cur; exit}}' "$RUNCFG")
    [ -z "$td_same" ] || { printf 'info.same=%s\n' "$td_same"; printf 'info.samekind=%s\n' "$(tunnel_kind "$td_same")"; }
    [ -z "$td_have" ] || {
        printf 'info.sameaddr=%s\n' "$td_have"
        if is_tunnel "$td_have"; then printf 'info.sameaddrkind=%s\n' "$(tunnel_kind "$td_have")"; else printf 'info.sameaddrkind=other\n'; fi
    }
}

tunnel_summary() {
    # Plain facts about a plan for the Panel, never the keys.
    printf 'info.endpoint=%s\n' "$(conf_get endpoint "$1")"
    printf 'info.address=%s\n' "$(conf_get address "$1" | awk '{print $1}')"
    printf 'info.mtu=%s\n' "$(conf_get mtu "$1")"
    printf 'info.keepalive=%s\n' "$(conf_get keepalive "$1")"
    printf 'info.awg=%s\n' "$([ -n "$(conf_get asc "$1")" ] && echo 1 || echo 0)"
    printf 'info.allowed=%s\n' "$(sed -n 's/^allow=//p' "$1" | tr '\n' ',' | sed 's/,$//')"
    printf 'info.hostonly=%s\n' "$(conf_get hostonly "$1")"
    printf 'info.engine=%s\n' "$(conf_get engine "$1")"
}

# op_vless_server servers|select NAME [I]: the servers of a VLESS tunnel's subscription (name,
# address, time to answer, which one now), or the move to server I of a displayed revision.
op_vless_server() {
    [ -x "$VLESS_ENGINE" ] || die engine_unavailable
    case "$2" in OpkgTun[0-9]) ;; *) die invalid_tunnel 64 ;; esac
    case "$1" in
        servers) case "${3:-}" in ""|fresh|probe) ;; *) die invalid_value 64 ;; esac
                vs_out=$("$VLESS_ENGINE" list "$2" ${3:-} 2>/dev/null) ;;
        # A country on or off, or failover between countries (fix.28.2).
        countries) case "$3:$4" in cross:0|cross:1|--:0|--:1|[A-Z][A-Z]:0|[A-Z][A-Z]:1) ;; *) die invalid_value 64 ;; esac
                vs_out=$("$VLESS_ENGINE" countries "$2" "$3" "$4" 2>/dev/null) ;;
        select) case "$3" in ''|*[!0-9]*) die invalid_value 64 ;; esac
                case "${4:-}" in *[!0-9a-f]*) die invalid_value 64 ;; esac
                [ -z "$4" ] || [ "${#4}" = 64 ] || die invalid_value 64
                load_profile_base
                vs_out=$("$VLESS_ENGINE" select "$2" "$3" ${4:+"$4"} 2>/dev/null) ;;
        *) die invalid_operation 64 ;;
    esac
    case "$(printf '%s\n' "$vs_out" | tail -n 1)" in
        result=checked) printf '%s\n' "$vs_out" | grep '^info\.'; done_ok "vless-server servers $2" checked ;;
        result=changed) printf '%s\n' "$vs_out" | grep '^info\.'
                        if [ "$1" = select ]; then done_ok "vless-server $1 $2 $3" changed
                        else done_ok "vless-server $1 $2 $3 ${4:-}" changed; fi ;;
        error=*) relay_reason "$vs_out"
                 vs_err=$(printf '%s\n' "$vs_out" | sed -n 's/^error=//p' | tail -n 1)
                 case "$vs_err" in ''|*[!a-z0-9_]*) vs_err=engine_failed ;; esac
                 die "$vs_err" ;;
        # An answer the Panel does not know: its last line goes with the error to the journal.
        *) RELAY_REASON=$(printf '%s\n' "$vs_out" | tail -n 1 | tr -cd 'A-Za-z0-9=._:/ -' | cut -c1-120)
           die engine_failed ;;
    esac
}

# op_tunnel_vless check|create FILE [DESCRIPTION] [keep]: the servers of the links or subscription
# (never the ids), or a new tunnel of the chosen one («#server=N» in FILE).
op_tunnel_vless() {
    [ -x "$VLESS_ENGINE" ] || die engine_unavailable
    case "$1" in
        check)
            vl_out=$("$VLESS_ENGINE" servers "$2" 2>/dev/null) ;;
        create)
            vl_desc=$3
            case "$vl_desc" in @/*) vl_f=${vl_desc#@}; vl_desc=$(cat "$vl_f" 2>/dev/null); rm -f "$vl_f" ;; esac
            case "$vl_desc" in *'"'*|*"$(printf '\134')"*) die invalid_description 64 ;; esac
            [ "${#vl_desc}" -le 64 ] || die invalid_description 64
            load_profile_base
            exec 3>&1
            vl_out=$("$VLESS_ENGINE" add "$vl_desc" "$2" ${4:+"$4"} 2>/dev/null)
            exec 3>&- ;;
        *) die vless_replace_unsupported 64 ;;
    esac
    case "$(printf '%s\n' "$vl_out" | tail -n 1)" in
        result=checked) printf '%s\n' "$vl_out" | grep '^info\.'; done_ok "tunnel-conf check vless" checked ;;
        result=changed)
            invalidate_device_map
            printf '%s\n' "$vl_out" | grep -E '^info\.(name|handshake)=' | head -n 2
            done_ok "tunnel-conf create vless $(printf '%s\n' "$vl_out" | sed -n 's/^info\.name=//p')" changed ;;
        error=*) relay_reason "$vl_out"
                 vl_err=$(printf '%s\n' "$vl_out" | sed -n 's/^error=//p' | tail -n 1)
                 case "$vl_err" in ''|*[!a-z0-9_]*) vl_err=engine_failed ;; esac
                 die "$vl_err" ;;
        *) die engine_failed ;;
    esac
}


# Limited first-add path for the explicit fresh setup marker. Only firmware
# WireGuard, with one validated peer and a /32 that does not overlap any
# connected subnet. A nontrivial import stays in setup rather than falling
# into the module or the legacy temporary rollback.
first_add_eligible() {
    [ "$tc_mode" = check ] || [ "$tc_mode" = create ] || return 1
    [ -z "$tc_keep" ] && [ -z "$(conf_get engine "$PLAN")" ] &&
        [ -z "$(conf_get asc "$PLAN")" ] && [ -z "$(conf_get hostonly "$PLAN")" ] || return 1
    [ "$(conf_get address "$PLAN" | awk '{print $2}')" = 255.255.255.255 ] || return 1
    # The legacy parser takes the first IPv4 Address. A fresh setup must not
    # silently discard a second address or ambiguous duplicate input.
    LC_ALL=C awk '
        {sub(/\r$/,""); sub(/^[ \t]+/,""); sub(/[ \t]+$/,"")}
        /^\[/ {sec=tolower($0);next}
        NF&&$0!~/^[#;]/ {i=index($0,"="); if(!i){bad=1;next}
          k=tolower(substr($0,1,i-1));gsub(/[ \t]+/,"",k)
          if(seen[sec SUBSEP k]++)bad=1
          if(sec=="[interface]"&&k=="address"){a=substr($0,i+1);gsub(/^[ \t]+|[ \t]+$/,"",a);addr++;if(a!~/^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+(\/32)?$/)bad=1}
          if(sec=="[interface]"&&k=="listenport")bad=1
        }
        END{exit !(addr==1&&!bad)}' "$tc_file" || return 1
    vward_valid_ipv4 "$(conf_get address "$PLAN"|awk '{print $1}')" || return 1
    # The existing parser discards unsupported non-default IPv6 prefixes.
    # Do not let a first tunnel silently import a different policy.
    printf '%s\n' "$allowed" | tr ',' '\n' | awk '
        {gsub(/^[ \t]+|[ \t]+$/,"")}
        /:/ && $0!="::/0" {bad=1}
        END{exit bad?1:0}' || return 1
    sed -n 's/^allow=//p' "$PLAN" | awk '
        function v(a, x,i){if(split(a,x,".")!=4)return 0;for(i=1;i<=4;i++)if(x[i]!~/^[0-9]+$/||x[i]>255)return 0;return 1}
        {n++;if(NF!=2||!(($1=="::"&&$2=="0")||(v($1)&&v($2))))bad=1}
        END{exit !(n>0&&!bad)}' || return 1
    [ ! -s "$AWG_TUNNELS" ] && [ ! -s "$VLESS_TUNNELS" ] &&
        [ ! -s "$PERSIST" ] && [ ! -s "$POLICY_STATE/owned.dynamic.routes" ] || return 1
    if [ -e "$TUNNEL_STORE" ] || [ -L "$TUNNEL_STORE" ]; then
        [ -d "$TUNNEL_STORE" ] && [ ! -L "$TUNNEL_STORE" ] &&
            fa_ls=$(ls -A "$TUNNEL_STORE" 2>/dev/null) && [ -z "$fa_ls" ] || return 1
    fi
    # Don't overlap another assigned IPv4 network (including DHCP-assigned WAN
    # addresses not present in the native config).
    _fa_addr=$(conf_get address "$PLAN"|awk '{print $1}')
    _fa_live=$(ip -o -4 addr show scope global 2>/dev/null) || return 1
    printf '%s\n' "$_fa_live" | awk -v target="$_fa_addr" '
        function n(s,a,i,v){if(split(s,a,".")!=4)return -1;for(i=1;i<=4;i++){if(a[i]!~/^[0-9]+$/||a[i]>255)return -1;v=v*256+a[i]}return v}
        NF {if($3!="inet"||split($4,p,"/")!=2||p[2]!~/^[0-9]+$/||p[2]>32||n(p[1])<0){bad=1;next}
            seen++; step=2^(32-p[2]); if(int(n(target)/step)==int(n(p[1])/step))bad=1}
        END {exit !(seen>0&&!bad&&n(target)>=0)}'
}

first_add_defaults() {
    # The real default paths must stay with the preflight provider; empty IPv6
    # means no observed IPv6 default, not a proof of IPv6 forwarding.
    for fa_f in 4 6; do
        (ulimit -f 32; timeout 3 ip -"$fa_f" route show default) > "$1.$fa_f" 2>"$1.$fa_f.err" || return 1
        [ ! -s "$1.$fa_f.err" ] && [ "$(wc -c < "$1.$fa_f")" -lt 16384 ] || return 1
        awk -v w="$FIRST_WAN" -v own="${2:-}" -v fam="$fa_f" '
            NF {n++; if($1!="default")bad=1; d=0; for(i=1;i<NF;i++)if($i=="dev"){d++;if($(i+1)!=w && (own=="" || $(i+1)!=own))bad=1}
                if(d!=1)bad=1}
            END{exit (bad || (fam==4 && !n))?1:0}' "$1.$fa_f" || return 1
    done
}

first_add_unchanged_defaults() {
    first_add_defaults "$FIRST_DIR/now-default" &&
      cmp -s "$FIRST_DIR/default.4" "$FIRST_DIR/now-default.4" &&
      cmp -s "$FIRST_DIR/default.6" "$FIRST_DIR/now-default.6"
}

# If the only unexpected default belongs to the exact newly created
# adapter, compensating that creation is safe. Never rewrite a provider route.
# Any foreign/changed provider route or missing ownership proof is HOLD.
first_add_rollback_defaults() {
    first_add_unchanged_defaults && return 0
    [ -n "$FIRST_DEV" ] && first_add_defaults "$FIRST_DIR/rollback-default" "$FIRST_DEV" || return 1
    for fa_f in 4 6; do
        awk -v own="$FIRST_DEV" '
            FILENAME==ARGV[1] {old[$0]=1;next}
            NF {mine=0; for(i=1;i<NF;i++)if($i=="dev"&&$(i+1)==own)mine=1
                if(mine)found++; else if(!($0 in old))bad=1}
            END{exit bad?1:0}' "$FIRST_DIR/default.$fa_f" "$FIRST_DIR/rollback-default.$fa_f" || return 1
    done
    # Require positive evidence of an own default, not just disappeared WAN
    # rows. The independent before config and final rollback are also checked.
    awk -v own="$FIRST_DEV" '{for(i=1;i<NF;i++)if($i=="dev"&&$(i+1)==own)ok=1} END{exit !ok}'       "$FIRST_DIR/rollback-default.4" "$FIRST_DIR/rollback-default.6"
}

first_add_split() {
    # Prove everything outside one unambiguous top-level new interface block
    # is byte-identical to the independent pre-create image.
    : > "$FIRST_DIR/outside" && : > "$FIRST_DIR/block" || return 1
    awk -v n="$FIRST_IF" -v o="$FIRST_DIR/outside" -v b="$FIRST_DIR/block" '
        $0=="interface "n {if(on)bad=1;on=1;k++;next}
        on && $0=="!" {on=0;end++;next}
        on {if($0~/^[^ \t]/)bad=1; print >b;next}
        {print >o}
        END{exit !(k==1&&end==1&&!on&&!bad)}' "$1" &&
        cmp -s "$FIRST_DIR/before" "$FIRST_DIR/outside"
}

first_add_native_identity() {
    fa_iv=$(vward_rci_get show/interface 4) || return 1
    printf '%s' "$fa_iv" | "$JQ" -es --arg n "$FIRST_IF" '
        length==1 and (.[0][$n]|type=="object" and ((.id // $n)==$n) and (.type|ascii_downcase)=="wireguard")' >/dev/null 2>&1
}

first_add_identity() {
    first_add_native_identity || return 1
    fa_dev=$(tunnel_live_device "$FIRST_IF") || return 1
    [ "$fa_dev" != "$FIRST_WAN" ] && vward_is_tunnel_sysfs "$fa_dev" || return 1
    [ -z "$FIRST_DEV" ] || [ "$FIRST_DEV" = "$fa_dev" ] || return 1
    FIRST_DEV=$fa_dev
}

first_add_verify_block() {
    # Native readback must represent exactly the intended one peer and usual
    # allowed WireGuard fields; unknown firmware formatting/fields are HOLD.
    # No ip global, route, DNS, policy or second peer is accepted.
    _fa_peer=$(conf_get peer "$PLAN")
    _fa_addr=$(conf_get address "$PLAN")
    _fa_ep=$(conf_get endpoint "$PLAN")
    _fa_ka=$(conf_get keepalive "$PLAN"); _fa_ka=${_fa_ka:-25}
    _fa_mtu=$(conf_get mtu "$PLAN")
    _fa_psk=0; [ -z "$(conf_get psk "$PLAN")" ] || _fa_psk=1
    sed -n 's/^allow=//p' "$PLAN" | LC_ALL=C sort > "$FIRST_DIR/expected-allow"
    : > "$FIRST_DIR/read-allow"
    LC_ALL=C awk -v peer="$_fa_peer" -v addr="$_fa_addr" -v ep="$_fa_ep" -v ka="$_fa_ka" -v mtu="$_fa_mtu" -v psk="$_fa_psk" -v desc="$tc_arg" -v al="$FIRST_DIR/read-allow" '
        {sub(/^[ \t]+/,""); sub(/[ \t]+$/,"")}
        $0=="" || $0=="!" || $0=="up" || $0=="no shutdown" || $0=="no wireguard asc" {next}
        $0=="description \""desc"\"" || $0=="description "desc {de++;next}
        $0=="security-level public" {sec++;next}
        $0=="ip tcp adjust-mss pmtu" {next}
        $0=="ip address "addr {ad++;next}
        mtu!="" && $0=="ip mtu "mtu {mt++;next}
        $1=="wireguard" && $2=="private-key" && (NF==2||NF==3) {priv++;next}
        $0=="wireguard peer "peer {pe++; next}
        $1=="wireguard"&&$2=="peer"&&$3==peer {sub(/^wireguard peer [^ ]+ +/,"")}
        pe && $0=="endpoint "ep {en++;next}
        pe && $0=="keepalive-interval "ka {ke++;next}
        pe && $0=="connect" {co++;next}
        pe && $1=="preshared-key" && psk==1 && (NF==1||NF==2) {ps++; next}
        pe && $1=="allow-ips" && NF==3 {print $2" "$3 >al;next}
        {bad=1}
        END{exit !(de==1&&sec==1&&ad==1&&priv<=1&&pe==1&&en==1&&ke==1&&co==1&&
                    mt==(mtu!=""?1:0)&&ps==psk&&!bad)}' "$FIRST_DIR/block" || return 1
    LC_ALL=C sort "$FIRST_DIR/read-allow" > "$FIRST_DIR/read-allow.sorted" &&
        cmp -s "$FIRST_DIR/expected-allow" "$FIRST_DIR/read-allow.sorted" &&
        first_add_identity || return 1
    fa_peer_raw=$(vward_rci_get "show/interface?name=$FIRST_IF" 4) || return 1
    printf '%s' "$fa_peer_raw" | "$JQ" -es --arg n "$FIRST_IF" --arg p "$_fa_peer" '
        length==1 and (.[0]|.id==$n and (.wireguard.peer|type=="array" and length==1 and .[0]["public-key"]==$p))' >/dev/null 2>&1
}

first_add_handshake() {
    fa_w=0
    while [ "$fa_w" -le "$HANDSHAKE_WAIT" ]; do
        fa_h=$(vward_rci_get "show/interface?name=$FIRST_IF" 3) &&
            printf '%s' "$fa_h" | "$JQ" -es --arg n "$FIRST_IF" --arg p "$(conf_get peer "$PLAN")" '
                length==1 and (.[0]|.id==$n and .state=="up" and .link=="up" and
                    (.wireguard.peer|type=="array" and length==1 and
                    (.[0]|.["public-key"]==$p and .online==true and
                        ((.["last-handshake"]|tonumber) as $h | $h>=0 and $h<120))))' >/dev/null 2>&1 && return 0
        sleep 2
        fa_w=$((fa_w+2))
    done
    return 1
}


first_add_abort() {
    # An unconfirmed step may belong to another actor, or may already be
    # saved. Never blind-delete on a lost response. Only exact before images
    # or the independently observed owned block are compensatable.
    [ -n "$FIRST_DIR" ] && [ -d "$FIRST_DIR" ] && [ ! -L "$FIRST_DIR" ] &&
        [ -f "$FIRST_DIR/before" ] && [ -f "$FIRST_DIR/profile.before" ] ||
        return 1
    cmp -s "$VWARD_DEVICE_CONFIG" "$FIRST_DIR/profile.before" &&
    vward_setup_native_read 'show running-config' "$FIRST_DIR/abort-r" frame &&
    vward_setup_native_read 'more flash:startup-config' "$FIRST_DIR/abort-s" frame &&
    cmp -s "$FIRST_DIR/before" "$FIRST_DIR/abort-s" || return 1
    if ! cmp -s "$FIRST_DIR/before" "$FIRST_DIR/abort-r"; then
        # The candidate/empty receipt is published only after exact independent
        # native observation. Outside and default paths must still match.
        fa_known=0
        for fa_image in empty candidate; do
            [ -f "$FIRST_DIR/$fa_image.ok" ] &&
              cmp -s "$FIRST_DIR/$fa_image" "$FIRST_DIR/abort-r" && fa_known=1
        done
        [ "$fa_known" = 1 ] && first_add_native_identity &&
            { [ -z "$FIRST_DEV" ] || first_add_identity; } &&
            first_add_split "$FIRST_DIR/abort-r" &&
            first_add_rollback_defaults || return 1
        # Check again immediately before destructive compensation. Never save
        # after a failed/ambiguous save; here startup is still the exact before.
        vward_setup_native_read 'show running-config' "$FIRST_DIR/abort-last" frame &&
            vward_setup_native_read 'more flash:startup-config' "$FIRST_DIR/abort-pre-save" zero &&
            vward_setup_native_read 'show running-config' "$FIRST_DIR/abort-again" frame &&
            cmp -s "$FIRST_DIR/abort-last" "$FIRST_DIR/abort-r" &&
            cmp -s "$FIRST_DIR/abort-again" "$FIRST_DIR/abort-r" &&
            cmp -s "$FIRST_DIR/abort-pre-save" "$FIRST_DIR/before" &&
            first_add_rollback_defaults || return 1
        ndm "no interface $FIRST_IF" || return 1
    fi
    vward_setup_native_read 'show running-config' "$FIRST_DIR/abort-last" zero &&
        vward_setup_native_read 'more flash:startup-config' "$FIRST_DIR/abort-s" zero &&
        vward_setup_native_read 'show running-config' "$FIRST_DIR/abort-again" zero &&
        cmp -s "$FIRST_DIR/abort-last" "$FIRST_DIR/before" &&
        cmp -s "$FIRST_DIR/abort-s" "$FIRST_DIR/before" &&
        cmp -s "$FIRST_DIR/abort-again" "$FIRST_DIR/before" &&
        first_add_unchanged_defaults || return 1
    invalidate_device_map
    rm -rf "$FIRST_DIR" || return 1
    FIRST_DIR=
    audit "first tunnel exact rollback"
}

op_first_tunnel() {
    # The setup copy is used only for control-plane proof; it does not export a
    # surrogate tunnel to ordinary operations. A pending journal is a HOLD.
    _fa_pending="${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending"
    [ ! -e "$_fa_pending" ] && [ ! -L "$_fa_pending" ] || die first_tunnel_recovery_required 75
    command -v vward_setup_values >/dev/null 2>&1 &&
        fa_setup=$(vward_setup_values) && vward_setup_native_clear || die profile_unavailable 75
    first_add_eligible || die first_tunnel_config_unverified 75
    if [ "$tc_mode" = check ]; then
        snapshot
        tunnel_summary "$PLAN"
        tunnel_dups "$PLAN"
        done_ok "tunnel-conf first check" checked
    fi
    case "$tc_arg" in @/*) tc_desc_file=${tc_arg#@}; tc_arg=$(cat "$tc_desc_file" 2>/dev/null); rm -f "$tc_desc_file" ;; esac
    case "$tc_arg" in *'"'*|*"$(printf '\134')"*) die invalid_description 64 ;; esac
    [ -n "$tc_arg" ] && [ "${#tc_arg}" -le 64 ] &&
        ! printf '%s' "$tc_arg" | LC_ALL=C grep -q '[[:cntrl:]]' || die invalid_description 64
    change_lock
    fa_setup=$(vward_setup_values) && vward_setup_native_clear &&
        first_add_eligible || die first_tunnel_config_unverified 75
    set -- $fa_setup
    [ "$#" = 4 ] || die profile_unavailable 75
    FIRST_WAN=$4
    (umask 077; mkdir "$_fa_pending") || die first_tunnel_recovery_required 75
    FIRST_DIR=$_fa_pending
    # Unpredictable lifetime ID means a stale confirmation cannot delete a
    # later tunnel reusing the same native name and even the same config.
    dd if=/dev/urandom of="$FIRST_DIR/lifetime" bs=32 count=1 2>/dev/null &&
        [ "$(wc -c < "$FIRST_DIR/lifetime")" = 32 ] || die write_failed
    fa_lifetime=$(sha256sum < "$FIRST_DIR/lifetime"); fa_lifetime=${fa_lifetime%% *}
    # The gate is now visible to every normal profile worker before any write.
    cp -p "$VWARD_DEVICE_CONFIG" "$FIRST_DIR/profile.before" && chmod 0600 "$FIRST_DIR/profile.before" ||
        die backup_failed
    vward_setup_native_read 'show running-config' "$FIRST_DIR/before" zero &&
        vward_setup_native_read 'more flash:startup-config' "$FIRST_DIR/before.saved" zero &&
        vward_setup_native_read 'show running-config' "$FIRST_DIR/before.again" zero &&
        cmp -s "$FIRST_DIR/before" "$FIRST_DIR/before.saved" &&
        cmp -s "$FIRST_DIR/before" "$FIRST_DIR/before.again" || die first_tunnel_config_unverified 75
    first_add_defaults "$FIRST_DIR/default" || die first_tunnel_config_unverified 75
    RUNCFG=$(mktemp /tmp/vward-console-config.XXXXXX) || die temporary_file_unavailable
    cp "$FIRST_DIR/before" "$RUNCFG" || die backup_failed
    ! address_taken - "$(conf_get address "$PLAN" | awk '{print $1}')" || die tunnel_address_taken 64
    FIRST_IF=$(free_tunnel_name) || die no_free_tunnel
    printf '%s\n' "$FIRST_IF" > "$FIRST_DIR/interface" || die write_failed
    # The original setup values and frame are rechecked through a private copy
    # (normal device.conf remains gated). Still no native write yet.
    (
        VWARD_DEVICE_CONFIG=$FIRST_DIR/profile.before
        VWARD_DEVICE_MAP_CACHE=$FIRST_DIR/device-map.tsv
        VWARD_MAP_SHARED_CONFIG=0
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
        [ "$(vward_setup_values)" = "$fa_setup" ] && vward_setup_native_clear
    ) || die first_tunnel_config_unverified 75
    vward_setup_native_read 'show running-config' "$FIRST_DIR/last-before" zero &&
        cmp -s "$FIRST_DIR/last-before" "$FIRST_DIR/before" &&
        cmp -s "$VWARD_DEVICE_CONFIG" "$FIRST_DIR/profile.before" &&
        first_add_unchanged_defaults || die first_tunnel_config_unverified 75
    sync || die write_failed
    step router
    ndm "interface $FIRST_IF" || die router_rejected
    vward_setup_native_read 'show running-config' "$FIRST_DIR/empty" frame &&
        first_add_split "$FIRST_DIR/empty" &&
        awk 'NF&&$0!~/^[ \t]+(security-level public|no shutdown|up)$/ {bad=1} END{exit bad?1:0}' "$FIRST_DIR/block" &&
        first_add_native_identity || die first_tunnel_config_unverified 75
    : > "$FIRST_DIR/empty.ok" && sync || die write_failed
    first_add_unchanged_defaults || die first_tunnel_config_unverified 75
    ndm "interface $FIRST_IF description \"$tc_arg\"" || die invalid_description
    ndm "interface $FIRST_IF security-level public" || die router_rejected
    ndm "interface $FIRST_IF ip tcp adjust-mss pmtu" || :
    AP_AWG_SOFT=0
    apply_plan "$FIRST_IF" "$PLAN" "$(conf_get address "$PLAN")"
    vward_setup_native_read 'show running-config' "$FIRST_DIR/candidate" frame &&
        first_add_split "$FIRST_DIR/candidate" && first_add_verify_block || die first_tunnel_config_unverified 75
    : > "$FIRST_DIR/candidate.ok" && sync || die write_failed
    first_add_unchanged_defaults || die first_tunnel_config_unverified 75
    step handshake
    first_add_handshake || die tunnel_no_handshake
    # No save until candidate, old startup and old default paths are all
    # independently proven again. Force the save even if an old caller sets
    # VWARD_SAVE_LATER. A lost reply is recovery HOLD, not a second save.
    vward_setup_native_read 'show running-config' "$FIRST_DIR/pre-save-r" frame &&
        vward_setup_native_read 'more flash:startup-config' "$FIRST_DIR/pre-save-s" zero &&
        cmp -s "$FIRST_DIR/pre-save-r" "$FIRST_DIR/candidate" &&
        cmp -s "$FIRST_DIR/pre-save-s" "$FIRST_DIR/before" &&
        cmp -s "$VWARD_DEVICE_CONFIG" "$FIRST_DIR/profile.before" &&
        first_add_unchanged_defaults || die first_tunnel_config_unverified 75
    : > "$FIRST_DIR/save-intent" && sync || die write_failed
    step save
    VWARD_SAVE_LATER=0 save_router || die config_save_failed
    vward_setup_native_read 'show running-config' "$FIRST_DIR/committed-r" frame &&
        vward_setup_native_read 'more flash:startup-config' "$FIRST_DIR/committed-s" frame &&
        vward_setup_native_read 'show running-config' "$FIRST_DIR/committed-again" frame &&
        cmp -s "$FIRST_DIR/committed-r" "$FIRST_DIR/candidate" &&
        cmp -s "$FIRST_DIR/committed-s" "$FIRST_DIR/candidate" &&
        cmp -s "$FIRST_DIR/committed-again" "$FIRST_DIR/candidate" &&
        first_add_unchanged_defaults || die first_tunnel_recovery_required 75
    (
        VWARD_DEVICE_CONFIG=$FIRST_DIR/profile.before
        VWARD_DEVICE_MAP_CACHE=$FIRST_DIR/confirmed-map.tsv
        VWARD_MAP_SHARED_CONFIG=0
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
        vward_profile_load >/dev/null 2>&1 &&
            [ "$VWARD_TUNNEL_INTERFACE" = "$FIRST_IF" ] && [ "$VWARD_TUNNEL_DEVICE" = "$FIRST_DEV" ]
    ) || die first_tunnel_recovery_required 75
    [ ! -e "$TUNNEL_STORE/$FIRST_IF" ] && [ ! -L "$TUNNEL_STORE/$FIRST_IF" ] &&
        store_conf "$FIRST_IF" "$tc_file" &&
        cmp -s "$tc_file" "$TUNNEL_STORE/$FIRST_IF/current.conf" || die first_tunnel_recovery_required 75
    fa_digest=$(sha256sum < "$FIRST_DIR/candidate") || die first_tunnel_recovery_required 75
    fa_digest=${fa_digest%% *}
    case "$fa_digest" in ''|*[!0-9a-f]*) die first_tunnel_recovery_required 75 ;; esac
    [ "${#fa_digest}" = 64 ] || die first_tunnel_recovery_required 75
    # This is ownership evidence for this exact creation, not permission to
    # destroy the last tunnel later (complete dependency proof is separate).
    (umask 077; { printf 'interface=%s\ndevice=%s\n' "$FIRST_IF" "$FIRST_DEV";
        printf 'native_sha256=%s\n' "$fa_digest";
        printf 'peer=%s\nlifetime=%s\n' "$(conf_get peer "$PLAN")" "$fa_lifetime";
    } > "$TUNNEL_STORE/$FIRST_IF/first-created") || die first_tunnel_recovery_required 75
    cmp -s "$VWARD_DEVICE_CONFIG" "$FIRST_DIR/profile.before" &&
        first_add_identity && first_add_unchanged_defaults || die first_tunnel_recovery_required 75
    invalidate_device_map
    sync && rm -rf "$FIRST_DIR" || die first_tunnel_recovery_required 75
    FIRST_DIR=
    printf 'info.name=%s\n' "$FIRST_IF"
    tunnel_summary "$PLAN"
    done_ok "tunnel-conf first setup $FIRST_IF" changed
}

op_tunnel_conf() {
    # tunnel-conf check|replace|create FILE [NAME | DESCRIPTION]
    tc_mode=$1 tc_file=$2 tc_arg=${3:-} tc_keep=${4:-}
    case "$tc_keep" in ""|keep) ;; *) die invalid_value 64 ;; esac
    case "$tc_file" in /*) ;; *) die invalid_value 64 ;; esac
    [ -f "$tc_file" ] && [ ! -L "$tc_file" ] || die conf_empty 64
    CONF_FILE=$tc_file
    # vless:// or trojan:// links or a subscription's address: VWARD's VLESS engine.
    if tr -d '\r' < "$tc_file" | grep -v '^#' | awk 'NF {print $1; exit}' | grep -Eq '^(vless|trojan|https?)://'; then
        # A first setup cannot silently dispatch to unverified external tunnel
        # engines, including a subscription preview. Normal VPN mode unchanged.
        fl_cfg=${VWARD_DEVICE_CONFIG:-$ETC/device.conf}
        if grep -qx 'VWARD_SETUP_WAITING_VPN=1' "$fl_cfg" 2>/dev/null; then
            fl_lib=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
            [ -r "$fl_lib" ] || die profile_unavailable
            . "$fl_lib"
            vward_profile_load >/dev/null 2>&1 || die first_tunnel_config_unverified 75
        fi
        op_tunnel_vless "$tc_mode" "$tc_file" "$tc_arg" "$tc_keep"
    fi
    PLAN=$(mktemp /tmp/vward-console-plan.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    TMPFILE=$PLAN
    CONF_FILE=$tc_file
    conf_parse "$tc_file" "$PLAN"
    # Check/create can enter the strictly limited setup path. No replacement,
    # adopt, VLESS/AWG module, route mutation or normal writable profile is
    # granted by a missing VPN. A pending checkpoint always stays HOLD.
    slib=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
    [ -r "$slib" ] || die profile_unavailable
    . "$slib"
    if command -v vward_first_tunnel_pending >/dev/null 2>&1 && vward_first_tunnel_pending; then
        die first_tunnel_recovery_required 75
    fi
    if ! vward_profile_load >/dev/null 2>&1; then
        op_first_tunnel
    fi
    case "$tc_mode" in
        check)
            snapshot
            tunnel_summary "$PLAN"
            tunnel_dups "$PLAN"
            done_ok "tunnel-conf check" checked ;;
        replace)
            vward_valid_ndm_name "$tc_arg" && is_tunnel "$tc_arg" || die unknown_tunnel 64
            # A tunnel of VWARD's AmneziaWG engine: the engine swaps its file and restarts it
            # (the old file comes back when the server does not answer). VLESS: a new tunnel.
            if engine_tunnel "$tc_arg"; then
                [ "$ENG" = "$AWG_ENGINE" ] && [ -x "$AWG_ENGINE" ] || die engine_replace_unsupported 64
                snapshot
                ! address_taken "$tc_arg" "$(conf_get address "$PLAN" | awk '{print $1}')" || die tunnel_address_taken 64
                exec 3>&1
                en_out=$("$AWG_ENGINE" replace "$tc_arg" "$tc_file" ${tc_keep:+"$tc_keep"} 2>/dev/null)
                exec 3>&-
                case "$(printf '%s\n' "$en_out" | tail -n 1)" in
                    result=changed) ;;
                    error=*) relay_reason "$en_out"
                             en_err=$(printf '%s\n' "$en_out" | sed -n 's/^error=//p' | tail -n 1)
                             case "$en_err" in ''|*[!a-z0-9_]*) en_err=engine_failed ;; esac
                             die "$en_err" ;;
                    *) die engine_failed ;;
                esac
                invalidate_device_map
                rm -f "$TUNNEL_HEALTH_STATE"
                printf '%s\n' "$en_out" | grep '^info\.handshake=' | head -n 1
                tunnel_summary "$PLAN"
                done_ok "tunnel-conf replace engine $tc_arg endpoint=$(conf_get endpoint "$PLAN")" changed
            fi
            [ "$(conf_get engine "$PLAN")" != 1 ] || die engine_replace_unsupported 64
            change_lock
            JOURNAL=$(mktemp /tmp/vward-console-tunnel.XXXXXX 2>/dev/null) || die temporary_file_unavailable
            TXN=1
            snapshot
            ! address_taken "$tc_arg" "$(conf_get address "$PLAN" | awk '{print $1}')" || die tunnel_address_taken 64
            # «keep»: the owner chose to keep the configuration though the server may not answer.
            if [ "$tc_keep" != keep ]; then
                step test
                tunnel_test "$PLAN"
            fi
            new_peer=$(conf_get peer "$PLAN")
            # Undo, replayed newest first: the new peer out, then the old lines back.
            tunnel_block "$tc_arg" | awk -v i="$tc_arg" '
                $1 == "wireguard" && $2 == "peer" {peer = $3; print "interface " i " wireguard peer " peer; next}
                peer != "" && /^        [a-z]/ {sub(/^ +/, ""); print "interface " i " wireguard peer " peer " " $0; next}
                /^    !/ {peer = ""; next}
                $1 == "wireguard" && $2 == "asc" {sub(/^ +/, ""); print "interface " i " " $0; next}
                $1 == "ip" && ($2 == "address" || $2 == "mtu") {sub(/^ +/, ""); print "interface " i " " $0}' > "$JOURNAL.old"
            old_peers=$(tunnel_block "$tc_arg" | awk '$1 == "wireguard" && $2 == "peer" {print $3}')
            prev="$TUNNEL_STORE/$tc_arg/current.conf"
            if [ -f "$prev" ]; then
                PREVPLAN=$(mktemp /tmp/vward-console-plan.XXXXXX 2>/dev/null) || die temporary_file_unavailable
                if ( conf_parse "$prev" "$PREVPLAN" ) >/dev/null 2>&1; then
                    echo "interface $tc_arg wireguard private-key $(conf_get private "$PREVPLAN")" >> "$JOURNAL"
                fi
                rm -f "$PREVPLAN"
            fi
            cat "$JOURNAL.old" >> "$JOURNAL"
            echo "no interface $tc_arg wireguard peer $new_peer" >> "$JOURNAL"
            step router
            for op in $old_peers; do
                [ "$op" = "$new_peer" ] || ndm "no interface $tc_arg wireguard peer $op" || die router_rejected
            done
            apply_plan "$tc_arg" "$PLAN" "$(conf_get address "$PLAN")"
            step handshake
            if [ "$tc_keep" = keep ]; then
                handshake_ok "$tc_arg" || printf 'info.handshake=none\n'
            else
                handshake_ok "$tc_arg" || die tunnel_no_handshake
            fi
            step save
            save_router || die config_save_failed
            TXN=0
            store_conf "$tc_arg" "$tc_file" || audit "tunnel $tc_arg conf not stored"
            rm -f "$JOURNAL.old" "$TUNNEL_HEALTH_STATE"
            tunnel_summary "$PLAN"
            done_ok "tunnel-conf replace $tc_arg endpoint=$(conf_get endpoint "$PLAN")" changed ;;
        create)
            case "$tc_arg" in @/*) tc_desc_file=${tc_arg#@}; tc_arg=$(cat "$tc_desc_file" 2>/dev/null); rm -f "$tc_desc_file" ;; esac
            case "$tc_arg" in *'"'*|*"$(printf '\134')"*) die invalid_description 64 ;; esac
            [ -n "$tc_arg" ] && [ "${#tc_arg}" -le 64 ] || die invalid_description 64
            [ "$(conf_get engine "$PLAN")" != 1 ] || create_on_engine
            change_lock
            JOURNAL=$(mktemp /tmp/vward-console-tunnel.XXXXXX 2>/dev/null) || die temporary_file_unavailable
            TXN=1
            snapshot
            ! address_taken - "$(conf_get address "$PLAN" | awk '{print $1}')" || die tunnel_address_taken 64
            NEW_IF=$(free_tunnel_name) || die no_free_tunnel
            step router
            ndm "interface $NEW_IF" || die router_rejected
            echo "no interface $NEW_IF" >> "$JOURNAL"
            ndm "interface $NEW_IF description \"$tc_arg\"" || die invalid_description
            ndm "interface $NEW_IF security-level public" || die router_rejected
            ndm "interface $NEW_IF ip tcp adjust-mss pmtu" || :
            AP_AWG_SOFT=1
            if ! apply_plan "$NEW_IF" "$PLAN" "$(conf_get address "$PLAN")"; then
                # The firmware refused this AmneziaWG format (2.0 ranges, S3/S4, I1-I5 on an
                # older KeeneticOS): its interface is taken back and VWARD's engine holds it.
                TXN=0
                tunnel_undo || die rollback_incomplete
                [ -x "$AWG_ENGINE" ] || die conf_rejected_awg
                audit "tunnel-conf create $NEW_IF: AmneziaWG refused by the firmware, engine instead"
                printf 'info.engine=firmware_refused\n'
                vward_lock_release "$CHANGE_LOCK"; LOCKED=0
                create_on_engine
            fi
            AP_AWG_SOFT=0
            step handshake
            if [ "$tc_keep" = keep ]; then
                handshake_ok "$NEW_IF" || printf 'info.handshake=none\n'
            else
                handshake_ok "$NEW_IF" || die tunnel_no_handshake
            fi
            step save
            save_router || die config_save_failed
            TXN=0
            store_conf "$NEW_IF" "$tc_file" || audit "tunnel $NEW_IF conf not stored"
            invalidate_device_map
            printf 'info.name=%s\n' "$NEW_IF"
            tunnel_summary "$PLAN"
            done_ok "tunnel-conf create $NEW_IF endpoint=$(conf_get endpoint "$PLAN")" changed ;;
        adopt)
            # A tunnel Keenetic took from an AmneziaWG 3.x file without its header
            # protection: the same file (its server key matches) goes to VWARD's engine
            # under the same name, the lists and subnets move over, the dead one goes.
            vward_valid_ndm_name "$tc_arg" || die unknown_tunnel 64
            snapshot
            grep -qx "interface $tc_arg" "$RUNCFG" || die unknown_tunnel 64
            [ "$(conf_get engine "$PLAN")" = 1 ] || die conf_not_awg3 64
            tunnel_block "$tc_arg" | awk -v p="$(conf_get peer "$PLAN")" '$1 == "wireguard" && $2 == "peer" && $3 == p {f = 1} END {exit f ? 0 : 1}' ||
                die conf_other_tunnel 64
            ad_desc=$(tunnel_block "$tc_arg" | sed -n 's/^ *description *//p' | head -n 1 | tr -d '"\\')
            [ -n "$ad_desc" ] || ad_desc=$tc_arg
            [ -x "$AWG_ENGINE" ] || die engine_unavailable
            engine_add "$ad_desc" "$tc_file"
            case "$(printf '%s\n' "$en_out" | tail -n 1)" in
                result=changed) ;;
                error=*) relay_reason "$en_out"
                         en_err=$(printf '%s\n' "$en_out" | sed -n 's/^error=//p' | tail -n 1)
                         case "$en_err" in ''|*[!a-z0-9_]*) en_err=engine_failed ;; esac
                         die "$en_err" ;;
                *) die engine_failed ;;
            esac
            ad_new=$(printf '%s\n' "$en_out" | sed -n 's/^info\.name=//p' | head -n 1)
            invalidate_device_map
            printf 'info.name=%s\n' "$ad_new"
            # The VWARD tunnel itself moves first; then lists and subnets, and the old one goes.
            step move
            if [ "$tc_arg" = "$VWARD_TUNNEL_INTERFACE" ]; then
                ad_r=$(sh "$0" tunnel "$ad_new" 2>/dev/null | tail -n 1)
                case "$ad_r" in result=*) ;; *) die adopt_move_failed ;; esac
            fi
            ad_r=$(sh "$0" tunnel-delete "$tc_arg" "$ad_new" 2>/dev/null | tail -n 1)
            case "$ad_r" in result=*) ;; *) die adopt_move_failed ;; esac
            tunnel_summary "$PLAN"
            done_ok "tunnel-conf adopt $tc_arg -> $ad_new" changed ;;
        *) die invalid_operation 64 ;;
    esac
}

# Profile and the cached tunnel map may still name an interface that was
# removed. They are not evidence that a different, usable VPN will remain.
# Point-in-time interlock for the existing destructive paths, not a proof of
# flow routing, key ownership or permission to delete the default itself.
tunnel_survivor_check() {
    local ts_inv ts_to ts_src ts_dst ts_lost
    ts_to=${2:-$VWARD_TUNNEL_INTERFACE}
    ts_lost=${3:-}
    vward_valid_ndm_name "$ts_to" || return 1
    [ "$1" != "$ts_to" ] && [ "$1" != "${VWARD_WAN_INTERFACE:-}" ] &&
        [ "$ts_to" != "${VWARD_WAN_INTERFACE:-}" ] || return 1
    ts_inv=$(vward_rci_get show/interface 5) || return 1
    printf '%s' "$ts_inv" | "$JQ" -es --arg a "$1" --arg b "$ts_to" --arg lost "$ts_lost" '
        def tunnel($n):
            .[$n] | type=="object" and ((.id // $n)==$n) and
            ((.type|ascii_downcase) as $t |
             ["wireguard","opkgtun","openvpn","sstp","pptp","l2tp","ike","ipsec","proxy"]|index($t)!=null);
        length==1 and (.[0] | type=="object" and
          (tunnel($a) or ($lost=="move-lost" and (has($a)|not))) and tunnel($b) and
          (.[$b] | .state=="up" and .link=="up" and .summary.layer.conf=="running"))' >/dev/null 2>&1 || return 1
    # Positive live identity for both adapters, not two aliases of one link.
    # A pure migration may read a lost source, but never a lost destination.
    ts_src=
    if printf '%s' "$ts_inv" | "$JQ" -e --arg a "$1" 'has($a)' >/dev/null; then
        ts_src=$(tunnel_live_device "$1") || return 1
    elif [ "$ts_lost" != move-lost ]; then return 1
    fi
    ts_dst=$(tunnel_live_device "$ts_to") || return 1
    [ "$ts_src" != "$ts_dst" ] &&
        { [ -z "$ts_src" ] || [ "$ts_src" != "${VWARD_WAN_DEVICE:-}" ]; } &&
        [ "$ts_dst" != "${VWARD_WAN_DEVICE:-}" ] &&
        { [ "$ts_to" != "$VWARD_TUNNEL_INTERFACE" ] || [ "$ts_dst" = "$VWARD_TUNNEL_DEVICE" ]; }
}

tunnel_live_device() {
    local td_out td_name
    td_out=$(vward_rci_get "show/interface/system-name?name=$1" 3) || return 1
    td_name=$(printf '%s' "$td_out" | "$JQ" -ers '
        def ascii_alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
        select(length==1) | .[0] | if type=="object" then .["system-name"] else . end |
        select(type=="string" and length>0 and length<=15 and (explode|.[0]|ascii_alnum) and
            all(explode[]; ascii_alnum or .==95 or .==46 or .==58 or .==45))') || return 1
    printf '%s\n' "$td_name"
}

op_tunnel_state() {
    # tunnel-state up|down|restart NAME: at once, as Keenetic's own switch (owner 2026-10-12: no
    # window, no waiting). The server's answer is not waited for: the tunnel's status shows
    # «подключение» until it comes. «Выключить» stops the engine's program too and saves;
    # «Включить» starts it and saves; «Перезапустить» turns the tunnel off and on, nothing saved.
    # The default tunnel is not switched off.
    load_profile_base
    vward_valid_ndm_name "$2" && is_tunnel "$2" || die unknown_tunnel 64
    case "$1" in restart|up|down) ;; *) die invalid_operation 64 ;; esac
    change_lock
    if [ "$1" = down ]; then
        [ "$2" != "$VWARD_TUNNEL_INTERFACE" ] || die main_tunnel 64
        tunnel_survivor_check "$2" || die tunnel_survivor_unverified 75
        if engine_tunnel "$2"; then
            [ -x "$ENG" ] || die engine_unavailable
            "$ENG" disable "$2" 2>/dev/null | tail -n 1 | grep -q '^result=' || die engine_failed
        fi
        ndm "interface $2 down" || { ! engine_tunnel "$2" || "$ENG" enable "$2" >/dev/null 2>&1; die router_rejected; }
        save_router || die config_save_failed
        invalidate_device_map
        rm -f "$TUNNEL_HEALTH_STATE"
        done_ok "tunnel-state down $2" changed
    fi
    if engine_tunnel "$2"; then
        [ -x "$ENG" ] || die engine_unavailable
        [ "$1" = restart ] || { "$ENG" enable "$2" >/dev/null 2>&1; ndm "interface $2 up" || die router_rejected; }
        "$ENG" start "$2" 2>/dev/null | tail -n 1 | grep -q '^result=' || die engine_start_failed
    else
        if [ "$1" = restart ]; then
            ndm "interface $2 down" || die router_rejected
            sleep 2
        fi
        ndm "interface $2 up" || die router_rejected
    fi
    [ "$1" != up ] || save_router || die config_save_failed
    invalidate_device_map
    rm -f "$TUNNEL_HEALTH_STATE"
    done_ok "tunnel-state $1 $2" changed
}

# dns_on_move OLD NEW: Keenetic's «ip name-server SERVER [DOMAIN] on OLD» (DNS through the tunnel:
# 16 lines for YouTube and Instagram stayed on the dead OpkgTun4 of the owner's Viva, 12.11.2026)
# go with the routes to NEW; NEW «-»: taken out. Journaled for the undo; DNS_MOVED counts them.
dns_on_move() {
    awk -v i="$1" '$1 == "ip" && $2 == "name-server" && $(NF - 1) == "on" && $NF == i' "$RUNCFG" > "$JOURNAL.dnson"
    DNS_MOVED=0
    while IFS= read -r dl; do
        [ -n "$dl" ] || continue
        dm_base=${dl% on *}
        if [ "$2" != - ] && ! grep -Fqx "$dm_base on $2" "$RUNCFG"; then
            ndm "$dm_base on $2" || die router_rejected
            echo "no $dm_base on $2" >> "$JOURNAL"
        fi
        ndm "no $dl" || die router_rejected
        echo "$dl" >> "$JOURNAL"
        DNS_MOVED=$((DNS_MOVED + 1))
    done < "$JOURNAL.dnson"
    rm -f "$JOURNAL.dnson"
}
# dns_on_left OLD: a DNS line still on OLD after the move (the verification).
dns_on_left() {
    awk -v i="$1" '$1 == "ip" && $2 == "name-server" && $(NF - 1) == "on" && $NF == i {f = 1} END {exit f ? 0 : 1}' "$RUNCFG"
}

# The legacy migration below writes all FQDN routes as "auto", including
# rollback. Refuse any policy shape it cannot preserve exactly. This is a
# safety interlock, not a proof of complete dependency/ownership inventory.
tunnel_move_route_policy_check() {
    local tp_dev
    tp_dev=$(tunnel_live_device "$1" 2>/dev/null) || tp_dev=
    LC_ALL=C awk -v n="$1" -v d="$tp_dev" '
        /^[^ \t!]/ {ctx=($1=="dns-proxy" && NF==1)}
        /^!/ {ctx=0}
        $1=="route" && $2=="object-group" {
            all[tolower($3)]++
            if ($4==n || (d!="" && $4==d)) {
                src[tolower($3)]++
                if (!ctx || $4!=n || NF!=5 || $5!="auto" || $3!~/^[A-Za-z0-9._-]+$/) bad=1
            }
        }
        END {for (g in src) if (src[g]!=1 || all[g]!=1) bad=1; exit bad?1:0}' "$RUNCFG"
}

# The first-created receipt only authorizes the exact untouched interface on
# the original fresh setup. Never use a guessed name or an ordinary imported
# tunnel as ownership evidence; a changed native image must be reviewed.
# No protected route intent may be silently dropped on the last VPN. A
# truly fresh first-created tunnel has none; existing active/desired scopes
# must remain unchanged pending an explicit, independently enforced policy.
last_tunnel_local_clear() {
    # Includes service transactions and unresolved legacy DNS/AGH recovery,
    # including on a later same-token retry before touching any process.
    vward_routing_legacy_recovery_gate || return 1
    [ ! -s "$AWG_TUNNELS" ] && { [ "${1:-}" = vless ] || [ ! -s "$VLESS_TUNNELS" ]; } && [ ! -s "$PERSIST" ] && [ ! -s "$ADAPTIVE" ] &&
        [ ! -s "$POLICY_STATE/owned.dynamic.routes" ] && [ ! -s "$SERVICES_STATE" ] || return 1
    if [ -e "$FORCE_FILE" ] || [ -L "$FORCE_FILE" ]; then
        [ -f "$FORCE_FILE" ] && [ ! -L "$FORCE_FILE" ] &&
        awk '{sub(/#.*/,"")} NF {bad=1} END{exit bad?1:0}' "$FORCE_FILE" || return 1
    fi
    if [ -e "$DOH_INTENTS" ] || [ -L "$DOH_INTENTS" ]; then
        [ -f "$DOH_INTENTS" ] && [ ! -L "$DOH_INTENTS" ] &&
        awk 'NR>1 && NF {bad=1} END{exit bad?1:0}' "$DOH_INTENTS" || return 1
    fi
}

# Admission is raised before this scan. Already-running native writers must
# drain; an identified route-engine may be stopped through its existing
# controller (the immutable preflight profile is used only for stopping).
# Never kill a process based on a guessed PID and never stop unrelated jobs.
last_tunnel_writer_state() (
    lw_active=${VWARD_ROOT_PREFIX:-}/tmp/vward-runtime-active
    [ -d "$lw_active" ] && [ ! -L "$lw_active" ] || return 1
    lw_engine=0 lw_other=0
    lw_core_pid=
    if [ -f "$VWARD_CORE_PIDFILE" ] && [ ! -L "$VWARD_CORE_PIDFILE" ] && [ -O "$VWARD_CORE_PIDFILE" ]; then
        lw_core_pid=$(cat "$VWARD_CORE_PIDFILE")
    fi
    # Discover an orphan too. Only the exact installed executable and exact
    # adaptive argv may be recognized; a stale pidfile never authorizes kill.
    for lw_proc in "${VWARD_PROC:-/proc}"/[0-9]*; do
        [ -r "$lw_proc/comm" ] || continue
        [ "$(cat "$lw_proc/comm" 2>/dev/null)" = vward-core ] || continue
        [ "$(readlink "$lw_proc/exe" 2>/dev/null)" = "$CORE_BIN" ] || continue
        tr '\000' '\n' < "$lw_proc/cmdline" 2>/dev/null | awk 'NR==2 && $0=="adaptive"{ok=1} END{exit !ok}' || continue
        lw_p=${lw_proc##*/}
        if [ "$lw_p" = "$lw_core_pid" ]; then
            vward_pid_start_var "$lw_p" || return 1
            lw_engine=$lw_p:$VA_PS
        else
            lw_other=1
        fi
    done
    for lw_slot in "$lw_active"/route-engine.* "$lw_active"/route-reconciler.* "$lw_active"/policy-sync.* "$lw_active"/tunnel-guard.* "$lw_active"/tunnel-health.* "$lw_active"/route-sync.* "$lw_active"/adaptive.* "$lw_active"/console-config.*; do
        [ -e "$lw_slot" ] || [ -L "$lw_slot" ] || continue
        [ "$lw_slot" != "${VWARD_ADMISSION_SLOT:-}" ] || continue
        [ -d "$lw_slot" ] && [ ! -L "$lw_slot" ] && [ -f "$lw_slot/pid" ] && [ ! -L "$lw_slot/pid" ] &&
            [ -f "$lw_slot/pid_start" ] && [ ! -L "$lw_slot/pid_start" ] || return 1
        lw_pid=$(cat "$lw_slot/pid"); lw_start=$(cat "$lw_slot/pid_start")
        case "$lw_pid:$lw_start" in *[!0-9:]*|:*) return 1 ;; esac
        [ -e "${VWARD_PROC:-/proc}/$lw_pid/stat" ] || continue
        vward_pid_start_var "$lw_pid" || return 1
        [ "$VA_PS" = "$lw_start" ] || continue
        case "${lw_slot##*/}" in route-engine.*) lw_other=1 ;; *) lw_other=1 ;; esac
    done
    printf '%s %s\n' "$lw_engine" "$lw_other"
)

last_tunnel_quiesce() (
    lw_state=$(last_tunnel_writer_state) || return 1
    set -- $lw_state "$1"
    [ "$#" = 3 ] || return 1
    if [ "$1" != 0 ]; then
        lw_pid=${1%%:*}; lw_start=${1#*:}
        # Only the independently recognized running Go adaptive owner may
        # receive TERM; never invoke a broad cleanup/kill controller here.
        [ "$(cat "$VWARD_CORE_PIDFILE" 2>/dev/null)" = "$lw_pid" ] &&
            vward_pid_start_var "$lw_pid" && [ "$VA_PS" = "$lw_start" ] &&
            [ "$(readlink "${VWARD_PROC:-/proc}/$lw_pid/exe" 2>/dev/null)" = "$CORE_BIN" ] &&
            tr '\000' '\n' < "${VWARD_PROC:-/proc}/$lw_pid/cmdline" 2>/dev/null | awk 'NR==2 && $0=="adaptive"{ok=1} END{exit !ok}' || return 1
        [ "$2" = 0 ] || return 1
        : > "$3/route-engine.was-running" && sync || return 1
        kill -TERM "$lw_pid" 2>/dev/null || return 1
    fi
    lw_wait=0
    while [ "$lw_wait" -lt 4 ]; do
        [ "$(last_tunnel_writer_state)" != '0 0' ] || return 0
        lw_wait=$((lw_wait+1)); sleep 1
    done
    return 1
)

last_tunnel_defaults() (
    FIRST_WAN=$VWARD_WAN_DEVICE
    FIRST_DIR=$1
    first_add_unchanged_defaults
)

last_tunnel_kernel_clear() (
    # A sole interface may still be a route target in a policy table. Reject
    # any forwarding row to that adapter, except its own kernel local/link IP.
    # Read each family independently; no route writes or shell JSON assumptions.
    for lt_f in inet inet6; do
        (ulimit -f 2048; timeout 5 ip -f "$lt_f" -o route list table all) > "$1/routes.$lt_f" 2> "$1/routes.$lt_f.err" || return 1
        [ ! -s "$1/routes.$lt_f.err" ] && [ "$(wc -c < "$1/routes.$lt_f")" -lt 1048576 ] || return 1
        awk -v d="$2" -v link="${3:-}" -v fam="$lt_f" '
            NF {mine=0; for(i=1;i<NF;i++) if($i=="dev" && $(i+1)==d) mine=1;
                if(mine && !(($1=="local" || $1=="broadcast") && $0~/ proto kernel / && $0~/ scope (host|link)( |$)/) && !(fam=="inet"&&link!=""&&$1==link&&$0~/ proto kernel /&&$0~/ scope link( |$)/)) bad=1}
            END {exit bad?1:0}' "$1/routes.$lt_f" || return 1
        (ulimit -f 32; timeout 4 ip -f "$lt_f" -o rule list) > "$1/rules.$lt_f" 2> "$1/rules.$lt_f.err" || return 1
        [ ! -s "$1/rules.$lt_f.err" ] && [ "$(wc -c < "$1/rules.$lt_f")" -lt 16384 ] || return 1
        awk -v d="$2" '{for(i=1;i<=NF;i++)if($i==d)bad=1} END{exit bad?1:0}' "$1/rules.$lt_f" || return 1
    done
)

last_tunnel_identity() (
    lt_inv=$(vward_rci_get show/interface 4) || return 1
    printf '%s' "$lt_inv" | "$JQ" -es --arg n "$1" '
        length==1 and (.[0]|type=="object" and length>1 and length<=128 and
          has($n) and .[$n].id==$n and (.[$n].type|ascii_downcase)=="wireguard" and
          all(to_entries[]; .key==$n or ((.value.type|ascii_downcase) as $t |
          ["ethernet","gigabitethernet","fastethernet","vlan","bridge","port","wifimaster","accesspoint","pppoe","ppp","usbmodem","modem"]|index($t)!=null)))' >/dev/null 2>&1 || return 1
    [ "$(tunnel_live_device "$1")" = "$2" ] && vward_is_tunnel_sysfs "$2" || return 1
    lt_peer=$(vward_rci_get "show/interface?name=$1" 4) || return 1
    printf '%s' "$lt_peer" | "$JQ" -es --arg n "$1" --arg p "$3" '
        length==1 and (.[0]|.id==$n and (.wireguard.peer|type=="array" and length==1 and .[0]["public-key"]==$p))' >/dev/null 2>&1 || return 1
    for lt_dev in "$VWARD_SYSFS_NET"/*; do
        [ -e "$lt_dev" ] && [ -r "$lt_dev/uevent" ] || return 1
        case "${lt_dev##*/}" in "$2"|"$VWARD_WAN_DEVICE") continue ;; esac
        vward_is_tunnel_sysfs "${lt_dev##*/}" && return 1
    done
    return 0
)

last_tunnel_pause_observed() (
    lp_inv=$(vward_rci_get show/interface 4) || return 1
    printf '%s' "$lp_inv" | "$JQ" -es --arg n "$1" '
      length==1 and (.[0]|type=="object" and length>1 and length<=128 and
      has($n) and .[$n].id==$n and .[$n].state=="down" and (.[$n].type|ascii_downcase)=="wireguard" and
      all(to_entries[]; .key==$n or ((.value.type|ascii_downcase) as $t |
      ["ethernet","gigabitethernet","fastethernet","vlan","bridge","port","wifimaster","accesspoint","pppoe","ppp","usbmodem","modem"]|index($t)!=null)))' >/dev/null 2>&1 || return 1
    lp_peer=$(vward_rci_get "show/interface?name=$1" 4) || return 1
    printf '%s' "$lp_peer" | "$JQ" -es --arg n "$1" --arg p "$3" '
        length==1 and (.[0]|.id==$n and .state=="down" and (.wireguard.peer|type=="array" and length==1 and .[0]["public-key"]==$p))' >/dev/null 2>&1 || return 1
    for lp_dev in "$VWARD_SYSFS_NET"/*; do
        [ -e "$lp_dev" ] && [ -r "$lp_dev/uevent" ] || return 1
        case "${lp_dev##*/}" in "$2"|"$VWARD_WAN_DEVICE") continue ;; esac
        vward_is_tunnel_sysfs "${lp_dev##*/}" && return 1
    done
    return 0
)

# Resume only the explicitly re-confirmed *same* journal. No second delete,
# no reconstruction of private keys, no replay of other mutations. Exact
# current/saved frames decide whether a save is still needed; a foreign
# edit or unverifiable observation leaves the durable interlock in place.
op_last_tunnel_retry() {
    lr_name=$1 lr_token=$2 lr_requested=${3:-delete}
    . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"
    vward_valid_ndm_name "$lr_name" || die invalid_tunnel 64
    case "$lr_token" in ''|*[!0-9a-f]*) die last_tunnel_stale 75 ;; esac
    [ "${#lr_token}" = 64 ] || die last_tunnel_stale 75
    dir_lock "$CHANGE_LOCK" || die route_change_busy 75
    LOCKED=1
    lr_dir=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending
    [ -d "$lr_dir" ] && [ ! -L "$lr_dir" ] && [ -O "$lr_dir" ] || die first_tunnel_recovery_required 75
    for lr_file in last-delete before after receipt current.sha profile.before default.4 default.6 operation; do
        [ -f "$lr_dir/$lr_file" ] && [ ! -L "$lr_dir/$lr_file" ] && [ -O "$lr_dir/$lr_file" ] || die first_tunnel_recovery_required 75
    done
    lr_mode=$(cat "$lr_dir/operation")
    [ "$lr_mode" = "$lr_requested" ] && { [ "$lr_mode" = delete ] || [ "$lr_mode" = pause ]; } || die last_tunnel_stale 75
    [ "$(cat "$lr_dir/last-delete")" = "$lr_name" ] &&
        [ "$(sha256sum < "$lr_dir/receipt" | cut -d' ' -f1)" = "$lr_token" ] || die last_tunnel_stale 75
    [ "$(cat "$lr_dir/profile.before")" = VWARD_SETUP_WAITING_VPN=1 ] &&
        cmp -s "$VWARD_DEVICE_CONFIG" "$lr_dir/profile.before" || die first_tunnel_recovery_required 75
    lr_store=$TUNNEL_STORE/$lr_name; lr_dev=$(sed -n 's/^device=//p' "$lr_dir/receipt")
    vward_valid_ifname "$lr_dev" || die first_tunnel_recovery_required 75
    # No extra actors or owned route state can be admitted while pending.
    last_tunnel_local_clear && last_tunnel_quiesce "$lr_dir" || die first_tunnel_recovery_required 75
    vward_setup_native_read 'show running-config' "$lr_dir/retry-r" frame &&
        vward_setup_native_read 'more flash:startup-config' "$lr_dir/retry-s" frame &&
        vward_setup_native_read 'show running-config' "$lr_dir/retry-again" frame &&
        cmp -s "$lr_dir/retry-r" "$lr_dir/retry-again" || die first_tunnel_recovery_required 75
    if cmp -s "$lr_dir/retry-r" "$lr_dir/before" && cmp -s "$lr_dir/retry-s" "$lr_dir/before"; then
        # No deletion is observed. Keep the own files, clear the gate only
        # after positive identity and return a refusal, not false success.
        (VWARD_DEVICE_CONFIG=$lr_dir/profile.before; VWARD_DEVICE_MAP_CACHE=$lr_dir/map-before.tsv; VWARD_MAP_SHARED_CONFIG=0;
            unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
            vward_profile_load >/dev/null 2>&1 && [ "$VWARD_TUNNEL_INTERFACE" = "$lr_name" ] && [ "$VWARD_TUNNEL_DEVICE" = "$lr_dev" ] &&
            last_tunnel_identity "$lr_name" "$lr_dev" "$(sed -n 's/^peer=//p' "$lr_dir/receipt")" && last_tunnel_defaults "$lr_dir") &&
            [ -d "$lr_store" ] && [ ! -L "$lr_store" ] && cmp -s "$lr_store/first-created" "$lr_dir/receipt" &&
            rm -rf "$lr_dir" || die first_tunnel_recovery_required 75
        die last_tunnel_retry 75
    fi
    cmp -s "$lr_dir/retry-r" "$lr_dir/after" &&
        { cmp -s "$lr_dir/retry-s" "$lr_dir/before" || cmp -s "$lr_dir/retry-s" "$lr_dir/after"; } || die first_tunnel_recovery_required 75
    if [ "$lr_mode" = pause ]; then
        lr_topology=$(VWARD_DEVICE_CONFIG=$lr_dir/profile.before; VWARD_DEVICE_MAP_CACHE=$lr_dir/map-after.tsv; VWARD_MAP_SHARED_CONFIG=0;
            unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
            _vward_profile_load_topology >/dev/null 2>&1 || :
            vward_valid_ifname "${VWARD_WAN_DEVICE:-}" && printf '%s %s %s %s\n' "$VWARD_LAN_ADDRESS" "$VWARD_CONSOLE_PORT" "${VWARD_WAN_INTERFACE:-}" "$VWARD_WAN_DEVICE") || die first_tunnel_recovery_required 75
        lr_frame=frame
    else
    lr_topology=$(VWARD_DEVICE_CONFIG=$lr_dir/profile.before; VWARD_DEVICE_MAP_CACHE=$lr_dir/map-after.tsv; VWARD_MAP_SHARED_CONFIG=0;
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
        vward_setup_values) || die first_tunnel_recovery_required 75
    lr_frame=zero
    fi
    set -- $lr_topology
    [ "$#" = 4 ] || die first_tunnel_recovery_required 75
    VWARD_WAN_DEVICE=$4
    last_tunnel_defaults "$lr_dir" && last_tunnel_kernel_clear "$lr_dir" "$lr_dev" || die first_tunnel_recovery_required 75
    [ "$lr_mode" != pause ] || last_tunnel_pause_observed "$lr_name" "$lr_dev" "$(sed -n 's/^peer=//p' "$lr_dir/receipt")" || die first_tunnel_recovery_required 75
    # In an interrupted cleanup, absence of own files is expected ONLY after
    # a confirmed saved image. Before saving, require the exact receipt.
    if cmp -s "$lr_dir/retry-s" "$lr_dir/before"; then
        [ -d "$lr_store" ] && [ ! -L "$lr_store" ] && cmp -s "$lr_store/first-created" "$lr_dir/receipt" &&
            vward_setup_native_read 'show running-config' "$lr_dir/retry-pre-save" "$lr_frame" && cmp -s "$lr_dir/retry-pre-save" "$lr_dir/after" || die first_tunnel_recovery_required 75
        : > "$lr_dir/save-intent" && sync && VWARD_SAVE_LATER=0 save_router || die first_tunnel_recovery_required 75
    fi
    vward_setup_native_read 'show running-config' "$lr_dir/retry-final-r" "$lr_frame" &&
       vward_setup_native_read 'more flash:startup-config' "$lr_dir/retry-final-s" "$lr_frame" &&
       vward_setup_native_read 'show running-config' "$lr_dir/retry-final-again" "$lr_frame" &&
       cmp -s "$lr_dir/retry-final-r" "$lr_dir/after" && cmp -s "$lr_dir/retry-final-s" "$lr_dir/after" &&
       cmp -s "$lr_dir/retry-final-again" "$lr_dir/after" && last_tunnel_defaults "$lr_dir" && last_tunnel_kernel_clear "$lr_dir" "$lr_dev" || die first_tunnel_recovery_required 75
    if [ "$lr_mode" = pause ]; then
        last_tunnel_pause_observed "$lr_name" "$lr_dev" "$(sed -n 's/^peer=//p' "$lr_dir/receipt")" || die first_tunnel_recovery_required 75
        lp_saved=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused
        [ ! -e "$lp_saved" ] && [ ! -L "$lp_saved" ] && mv "$lr_dir" "$lp_saved" && sync || die first_tunnel_recovery_required 75
        invalidate_device_map
        done_ok "tunnel-state down $lr_name last verified after retry; VPN waiting" changed
    fi
    if [ -e "$lr_store" ] || [ -L "$lr_store" ]; then
        [ -d "$lr_store" ] && [ ! -L "$lr_store" ] && [ -O "$lr_store" ] || die first_tunnel_recovery_required 75
        [ ! -e "$lr_store/first-created" ] || cmp -s "$lr_store/first-created" "$lr_dir/receipt" || die first_tunnel_recovery_required 75
        # No foreign files may appear in the own directory during recovery.
        case "$(ls -A "$lr_store")" in ''|current.conf|first-created|"$(printf 'current.conf\nfirst-created')") ;; *) die first_tunnel_recovery_required 75 ;; esac
        [ ! -e "$lr_store/current.conf" ] || [ "$(sha256sum < "$lr_store/current.conf" | cut -d' ' -f1)" = "$(cat "$lr_dir/current.sha")" ] || die first_tunnel_recovery_required 75
        [ ! -L "$lr_store/current.conf" ] && [ ! -L "$lr_store/first-created" ] && rm -f "$lr_store/current.conf" "$lr_store/first-created" && rmdir "$lr_store" || die first_tunnel_recovery_required 75
    fi
    sync && rm -rf "$lr_dir" || die first_tunnel_recovery_required 75
    invalidate_device_map
    done_ok "tunnel-delete $lr_name last verified after retry; VPN waiting" changed
}

# Reenable only the same owned paused lifetime. Persisted pause and pending
# resume are separate, so the full profile cannot admit protected routing
# until the exact original native image and live interface are proven again.
op_last_tunnel_resume() {
    ru_name=$1 ru_token=$2
    . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"
    vward_valid_ndm_name "$ru_name" || die invalid_tunnel 64
    case "$ru_token" in ''|*[!0-9a-f]*) die last_tunnel_stale 75 ;; esac
    [ "${#ru_token}" = 64 ] || die last_tunnel_stale 75
    dir_lock "$CHANGE_LOCK" || die route_change_busy 75
    LOCKED=1
    ru_pause=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused
    ru_pending=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending
    ru_dir=$ru_pause
    if [ -e "$ru_pending" ] || [ -L "$ru_pending" ]; then
        ru_dir=$ru_pending
    fi
    [ -d "$ru_dir" ] && [ ! -L "$ru_dir" ] && [ -O "$ru_dir" ] || die first_tunnel_recovery_required 75
    for ru_file in operation last-delete before after receipt profile.before default.4 default.6 current.sha; do
        [ -f "$ru_dir/$ru_file" ] && [ ! -L "$ru_dir/$ru_file" ] && [ -O "$ru_dir/$ru_file" ] || die first_tunnel_recovery_required 75
    done
    ru_operation=$(cat "$ru_dir/operation")
    case "$ru_operation:$ru_dir" in "pause:$ru_pause"|"resume:$ru_pause"|"resume:$ru_pending") ;; *) die first_tunnel_recovery_required 75 ;; esac
    [ "$(cat "$ru_dir/last-delete")" = "$ru_name" ] && [ "$(sha256sum < "$ru_dir/receipt" | cut -d' ' -f1)" = "$ru_token" ] || die last_tunnel_stale 75
    ru_dev=$(sed -n 's/^device=//p' "$ru_dir/receipt"); ru_peer=$(sed -n 's/^peer=//p' "$ru_dir/receipt")
    vward_valid_ifname "$ru_dev" || die first_tunnel_recovery_required 75
    ru_store=$TUNNEL_STORE/$ru_name
    [ -d "$ru_store" ] && [ ! -L "$ru_store" ] && cmp -s "$ru_store/first-created" "$ru_dir/receipt" &&
        [ "$(sha256sum < "$ru_store/current.conf" | cut -d' ' -f1)" = "$(cat "$ru_dir/current.sha")" ] &&
        cmp -s "$VWARD_DEVICE_CONFIG" "$ru_dir/profile.before" || die first_tunnel_recovery_required 75
    vward_setup_native_read 'show running-config' "$ru_dir/resume-r" frame &&
        vward_setup_native_read 'more flash:startup-config' "$ru_dir/resume-s" frame &&
        vward_setup_native_read 'show running-config' "$ru_dir/resume-again" frame &&
        cmp -s "$ru_dir/resume-r" "$ru_dir/resume-again" || die first_tunnel_recovery_required 75
    # Discover WAN using the immutable private profile; the public profile
    # remains gated. The owned tunnel may be down or already up after lost ACK.
    ru_top=$(VWARD_DEVICE_CONFIG=$ru_dir/profile.before;VWARD_DEVICE_MAP_CACHE=$ru_dir/map-resume.tsv;VWARD_MAP_SHARED_CONFIG=0;
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
        _vward_profile_load_topology >/dev/null 2>&1 || :
        vward_valid_ifname "${VWARD_WAN_DEVICE:-}" && printf '%s\n' "$VWARD_WAN_DEVICE") || die first_tunnel_recovery_required 75
    VWARD_WAN_DEVICE=$ru_top
    last_tunnel_defaults "$ru_dir" && last_tunnel_kernel_clear "$ru_dir" "$ru_dev" || die first_tunnel_recovery_required 75
    if [ "$ru_dir" = "$ru_pause" ]; then
        cmp -s "$ru_dir/resume-r" "$ru_dir/after" && cmp -s "$ru_dir/resume-s" "$ru_dir/after" &&
            last_tunnel_pause_observed "$ru_name" "$ru_dev" "$ru_peer" || die first_tunnel_recovery_required 75
        # First mark resume in the paused directory, with full route gating
        # still present, then atomically move it to the common pending gate.
        printf 'resume\n' > "$ru_dir/operation.new" && mv "$ru_dir/operation.new" "$ru_dir/operation" && sync &&
            mv "$ru_dir" "$ru_pending" && sync || die first_tunnel_recovery_required 75
        ru_dir=$ru_pending
    fi
    last_tunnel_quiesce "$ru_dir" && last_tunnel_local_clear || die first_tunnel_recovery_required 75
    if cmp -s "$ru_dir/resume-r" "$ru_dir/after" && cmp -s "$ru_dir/resume-s" "$ru_dir/after"; then
        last_tunnel_pause_observed "$ru_name" "$ru_dev" "$ru_peer" || die first_tunnel_recovery_required 75
        ndm "interface $ru_name up" || die first_tunnel_recovery_required 75
    elif ! cmp -s "$ru_dir/resume-r" "$ru_dir/before" ||
         { ! cmp -s "$ru_dir/resume-s" "$ru_dir/before" && ! cmp -s "$ru_dir/resume-s" "$ru_dir/after"; }; then
        die first_tunnel_recovery_required 75
    fi
    invalidate_device_map
    vward_setup_native_read 'show running-config' "$ru_dir/resumed" frame && cmp -s "$ru_dir/resumed" "$ru_dir/before" &&
        vward_setup_native_read 'more flash:startup-config' "$ru_dir/resume-before-save" frame &&
        { cmp -s "$ru_dir/resume-before-save" "$ru_dir/before" || cmp -s "$ru_dir/resume-before-save" "$ru_dir/after"; } &&
        last_tunnel_identity "$ru_name" "$ru_dev" "$ru_peer" && last_tunnel_defaults "$ru_dir" || die first_tunnel_recovery_required 75
    if ! cmp -s "$ru_dir/resume-before-save" "$ru_dir/before"; then
        : > "$ru_dir/resume-save-intent" && sync && VWARD_SAVE_LATER=0 save_router || die first_tunnel_recovery_required 75
    fi
    vward_setup_native_read 'show running-config' "$ru_dir/resume-final" frame &&
        vward_setup_native_read 'more flash:startup-config' "$ru_dir/resume-final-saved" frame &&
        vward_setup_native_read 'show running-config' "$ru_dir/resume-final-again" frame &&
        cmp -s "$ru_dir/resume-final" "$ru_dir/before" && cmp -s "$ru_dir/resume-final-saved" "$ru_dir/before" &&
        cmp -s "$ru_dir/resume-final-again" "$ru_dir/before" && last_tunnel_defaults "$ru_dir" &&
        last_tunnel_identity "$ru_name" "$ru_dev" "$ru_peer" || die first_tunnel_recovery_required 75
    # Re-admit the narrow native full profile only after a real handshake,
    # matching the first-add admission. This is control-plane proof, not a
    # promised client packet path. A silent server remains paused/WAIT.
    (ru_h=$(vward_rci_get "show/interface?name=$ru_name" 4) && printf '%s' "$ru_h" | "$JQ" -es --arg n "$ru_name" --arg p "$ru_peer" '
        length==1 and (.[0]|.id==$n and .state=="up" and .link=="up" and (.wireguard.peer|type=="array" and length==1 and (.[0]|.["public-key"]==$p and .online==true and ((.["last-handshake"]|tonumber) as $h|$h>=0 and $h<120))))' >/dev/null) || die first_tunnel_recovery_required 75
    ru_restart=0
    [ ! -f "$ru_dir/route-engine.was-running" ] || ru_restart=1
    sync && rm -rf "$ru_dir" || die first_tunnel_recovery_required 75
    invalidate_device_map
    if [ "$ru_restart" = 1 ] && [ -x "$ROUTE_ENGINE_INIT" ] && [ -O "$ROUTE_ENGINE_INIT" ] && [ ! -L "$ROUTE_ENGINE_INIT" ]; then
        # Do not keep the change lock over the controller startup.
        vward_lock_release "$CHANGE_LOCK"; LOCKED=0
        "$ROUTE_ENGINE_INIT" start </dev/null >/dev/null 2>&1 || :
    fi
    done_ok "tunnel-state up $ru_name last verified" changed
}

# Historical VLESS ownership is explicit and distinct from WG. Only a sole
# local engine without any native or local protected dependency qualifies.
vless_last_identity() (
    vl_inv=$(vward_rci_get show/interface 4) || return 1
    printf '%s' "$vl_inv" | "$JQ" -es --arg n "$1" --arg state "$2" '
      length==1 and (.[0]|type=="object" and length>1 and length<=128 and
      has($n) and .[$n].id==$n and .[$n].state==$state and (.[$n].type|ascii_downcase)=="opkgtun" and
      all(to_entries[]; .key==$n or ((.value.type|ascii_downcase) as $t |
      ["ethernet","gigabitethernet","fastethernet","vlan","bridge","port","wifimaster","accesspoint","pppoe","ppp","usbmodem","modem"]|index($t)!=null)))' >/dev/null 2>&1 || return 1
    [ "$(tunnel_live_device "$1")" = "$3" ] || return 1
    for vl_dev in "$VWARD_SYSFS_NET"/*; do
        [ -e "$vl_dev" ] && [ -r "$vl_dev/uevent" ] || return 1
        case "${vl_dev##*/}" in "$3"|"$VWARD_WAN_DEVICE") continue ;; esac
        vward_is_tunnel_sysfs "${vl_dev##*/}" && return 1
    done
    return 0
)
vless_last_engine_hashes() (
    vl_n=$(cat "$1/vless-slot")
    case "$vl_n" in [0-4]) ;; *) return 1 ;; esac
    vl_etc=${VLESS_TUNNELS%/*}
    for vl_f in "$VLESS_TUNNELS" "$vl_etc/v$vl_n.json" "$vl_etc/v$vl_n.applied"; do
        [ -f "$vl_f" ] && [ ! -L "$vl_f" ] && [ -O "$vl_f" ] || return 1
    done
    [ "$(sha256sum < "$VLESS_TUNNELS" | cut -d' ' -f1)" = "$(cat "$1/vless-registry.sha")" ] &&
      [ "$(sha256sum < "$vl_etc/v$vl_n.json" | cut -d' ' -f1)" = "$(cat "$1/vless-config.sha")" ] &&
      [ "$(sha256sum < "$vl_etc/v$vl_n.applied" | cut -d' ' -f1)" = "$(cat "$1/vless-applied.sha")" ]
)
vless_last_preview() {
    [ -x "$VLESS_ENGINE" ] || die adoption_unverified 75
    "$VLESS_ENGINE" adoption-preview "$1"
    exit $?
}
vless_last_load_journal() {
    for vl_f in kind operation last-delete token before after profile.before vless-owner vless-slot vless-registry.sha vless-config.sha vless-applied.sha default.4 default.6; do
        [ -f "$1/$vl_f" ] && [ ! -L "$1/$vl_f" ] && [ -O "$1/$vl_f" ] || return 1
    done
    [ "$(cat "$1/kind")" = vless ] && [ "$(cat "$1/last-delete")" = "$2" ] &&
      [ "$(cat "$1/token")" = "$3" ] && cmp -s "$VWARD_DEVICE_CONFIG" "$1/profile.before" &&
      vless_last_engine_hashes "$1"
}
vless_last_topology() {
    # Use the exact untouched pinned profile copy, not the public mutation gate.
    vl_top=$(VWARD_DEVICE_CONFIG=$1/profile.before;VWARD_DEVICE_MAP_CACHE=$1/map.tsv;VWARD_MAP_SHARED_CONFIG=0;
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP;
        _vward_profile_load_topology >/dev/null 2>&1 || :;
        vward_valid_ifname "${VWARD_WAN_DEVICE:-}" && printf '%s\n' "$VWARD_WAN_DEVICE") || return 1
    VWARD_WAN_DEVICE=$vl_top
}
op_vless_last_begin() {
    vl_name=$1 vl_token=$2
    case "$vl_name" in OpkgTun[0-9]) ;; *) die adoption_unverified 75 ;; esac
    [ "${#vl_token}" = 64 ] || die last_tunnel_stale 75
    case "$vl_token" in *[!0-9a-f]*) die last_tunnel_stale 75 ;; esac
    load_profile_base
    [ "$VWARD_TUNNEL_INTERFACE" = "$vl_name" ] && [ "$VWARD_TUNNEL_DEVICE" = "opkgtun${vl_name#OpkgTun}" ] || die adoption_unverified 75
    change_lock
    last_tunnel_local_clear vless || die last_tunnel_unverified 75
    vl_preview=$("$VLESS_ENGINE" adoption-preview "$vl_name") || die adoption_unverified 75
    [ "$(printf '%s\n' "$vl_preview" | sed -n 's/^info.revision=//p')" = "$vl_token" ] || die last_tunnel_stale 75
    for vl_count in groups exclusive nonexclusive other_dependencies; do
        [ "$(printf '%s\n' "$vl_preview" | sed -n "s/^info.$vl_count=//p")" = 0 ] || die last_tunnel_unverified 75
    done
    vl_dir=$(umask 077; mktemp -d "${VWARD_DEVICE_CONFIG%/*}/vless-last-check.XXXXXX") || die backup_failed
    vl_dev=$VWARD_TUNNEL_DEVICE; vl_link=198.18.${vl_name#OpkgTun}.0/30
    if ! (vward_setup_native_read 'show running-config' "$vl_dir/before" frame &&
        vward_setup_native_read 'more flash:startup-config' "$vl_dir/saved" frame &&
        vward_setup_native_read 'show running-config' "$vl_dir/again" frame &&
        cmp -s "$vl_dir/before" "$vl_dir/saved" && cmp -s "$vl_dir/before" "$vl_dir/again" &&
        [ "$(sha256sum < "$vl_dir/before" | cut -d' ' -f1)" = "$(printf '%s\n' "$vl_preview" | sed -n 's/^info.native_sha=//p')" ] &&
        vless_last_identity "$vl_name" up "$vl_dev" &&
        last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" &&
        (FIRST_WAN=$VWARD_WAN_DEVICE; first_add_defaults "$vl_dir/default") &&
        awk -v n="$vl_name" -v d="$vl_dev" '
          $0=="interface "n {on=1;k++;print;next}
          on && /^    (up|no shutdown)$/ {print "    shutdown";m++;next}
          on && $0=="!" {if(!m){print "    shutdown";m++};on=0;e++;print;next}
          !on {if(index(tolower($0),tolower(n))||index(tolower($0),tolower(d)))bad=1;
               if($1=="route"&&$2=="object-group"||($1=="ip"||$1=="ipv6")&&$2=="route"||$1=="object-group"&&$2=="fqdn")bad=1}
          on && /^[^ \t]/ {bad=1}
          {print} END{exit !(k==1&&e==1&&m==1&&!on&&!bad)}' "$vl_dir/before" > "$vl_dir/after" &&
        cp -p "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.before" &&
        printf 'vless\n' > "$vl_dir/kind" &&
        printf 'vless-pause\n' > "$vl_dir/operation" &&
        printf '%s\n' "$vl_name" > "$vl_dir/last-delete" &&
        printf '%s\n' "$vl_token" > "$vl_dir/token" &&
        printf 'device=%s\n' "$vl_dev" > "$vl_dir/receipt" &&
        for vl_meta in owner slot registry_sha config_sha applied_sha; do
            case "$vl_meta" in *_sha) vl_dest=${vl_meta%_sha}.sha ;; *) vl_dest=$vl_meta ;; esac
            printf '%s\n' "$vl_preview" | sed -n "s/^info.$vl_meta=//p" > "$vl_dir/vless-$vl_dest" || exit 1
        done && vless_last_engine_hashes "$vl_dir" && sync); then
        rm -rf "$vl_dir"; die adoption_unverified 75
    fi
    vl_pending=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending
    [ ! -e "$vl_pending" ] && [ ! -L "$vl_pending" ] && mv "$vl_dir" "$vl_pending" && sync || die first_tunnel_recovery_required 75
    op_vless_last_continue "$vl_name" "$vl_token" pause
}
op_vless_last_continue() {
    vl_name=$1 vl_token=$2 vl_action=$3
    . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"
    case "$vl_name" in OpkgTun[0-9]) ;; *) die adoption_unverified 75 ;; esac
    if [ "$LOCKED" != 1 ]; then dir_lock "$CHANGE_LOCK" || die route_change_busy 75; LOCKED=1; fi
    vl_pending=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending
    vl_paused=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused
    vl_dir=$vl_pending
    [ "$vl_action" != resume ] || [ -e "$vl_pending" ] || vl_dir=$vl_paused
    [ -d "$vl_dir" ] && [ ! -L "$vl_dir" ] && [ -O "$vl_dir" ] &&
        vless_last_load_journal "$vl_dir" "$vl_name" "$vl_token" || die last_tunnel_stale 75
    vl_dev=opkgtun${vl_name#OpkgTun}; vl_link=198.18.${vl_name#OpkgTun}.0/30
    last_tunnel_local_clear vless && vless_last_topology "$vl_dir" && last_tunnel_defaults "$vl_dir" &&
      last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" || die first_tunnel_recovery_required 75
    vward_setup_native_read 'show running-config' "$vl_dir/r" frame &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/s" frame &&
      vward_setup_native_read 'show running-config' "$vl_dir/r2" frame &&
      cmp -s "$vl_dir/r" "$vl_dir/r2" || die first_tunnel_recovery_required 75
    if [ "$vl_action" = resume ] && [ "$vl_dir" = "$vl_paused" ]; then
        { [ "$(cat "$vl_dir/operation")" = vless-pause ] || [ "$(cat "$vl_dir/operation")" = vless-resume ]; } &&
          cmp -s "$vl_dir/r" "$vl_dir/after" && cmp -s "$vl_dir/s" "$vl_dir/after" &&
          vless_last_identity "$vl_name" down "$vl_dev" || die first_tunnel_recovery_required 75
        printf 'vless-resume\n' > "$vl_dir/operation.new" && mv "$vl_dir/operation.new" "$vl_dir/operation" && sync &&
          mv "$vl_dir" "$vl_pending" && sync || die first_tunnel_recovery_required 75
        vl_dir=$vl_pending
    fi
    [ "$(cat "$vl_dir/operation")" = "vless-$vl_action" ] || die first_tunnel_recovery_required 75
    last_tunnel_quiesce "$vl_dir" && last_tunnel_local_clear vless || die first_tunnel_recovery_required 75
    # Recheck native bytes and forwarding dependencies immediately before
    # stopping a process, not merely before the later native interface write.
    vward_setup_native_read 'show running-config' "$vl_dir/pre-hold.r" frame &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/pre-hold.s" frame &&
      cmp -s "$vl_dir/pre-hold.r" "$vl_dir/r" && cmp -s "$vl_dir/pre-hold.s" "$vl_dir/s" &&
      last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" && last_tunnel_defaults "$vl_dir" &&
      vless_last_engine_hashes "$vl_dir" || die first_tunnel_recovery_required 75
    case "$vl_action" in
      pause)
        vl_old=before vl_new=after vl_state=down vl_cmd="interface $vl_name down"
        # Durable engine-off before native transition and before stopping the
        # exact application process. A failure at either boundary retains HOLD.
        "$VLESS_ENGINE" adoption-hold "$vl_name" "$vl_token" >/dev/null 2>&1 || die first_tunnel_recovery_required 75 ;;
      resume)
        vl_old=after vl_new=before vl_state=up vl_cmd="interface $vl_name up" ;;
      *) die invalid_arguments 64 ;;
    esac
    vward_setup_native_read 'show running-config' "$vl_dir/pre-action" frame &&
      cmp -s "$vl_dir/pre-action" "$vl_dir/r" &&
      last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" && last_tunnel_defaults "$vl_dir" || die first_tunnel_recovery_required 75
    if cmp -s "$vl_dir/r" "$vl_dir/$vl_old" && cmp -s "$vl_dir/s" "$vl_dir/$vl_old"; then
        : > "$vl_dir/native-intent" && sync && ndm "$vl_cmd" || die first_tunnel_recovery_required 75
    elif ! cmp -s "$vl_dir/r" "$vl_dir/$vl_new" ||
         { ! cmp -s "$vl_dir/s" "$vl_dir/$vl_old" && ! cmp -s "$vl_dir/s" "$vl_dir/$vl_new"; }; then
        die first_tunnel_recovery_required 75
    fi
    invalidate_device_map
    vward_setup_native_read 'show running-config' "$vl_dir/post-action" frame &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/pre-save" frame &&
      cmp -s "$vl_dir/post-action" "$vl_dir/$vl_new" &&
      { cmp -s "$vl_dir/pre-save" "$vl_dir/$vl_old" || cmp -s "$vl_dir/pre-save" "$vl_dir/$vl_new"; } &&
      last_tunnel_defaults "$vl_dir" && last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" || die first_tunnel_recovery_required 75
    if ! cmp -s "$vl_dir/pre-save" "$vl_dir/$vl_new"; then
        : > "$vl_dir/save-intent" && sync && VWARD_SAVE_LATER=0 save_router || die first_tunnel_recovery_required 75
    fi
    vward_setup_native_read 'show running-config' "$vl_dir/final" frame &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/final.saved" frame &&
      vward_setup_native_read 'show running-config' "$vl_dir/final.again" frame &&
      cmp -s "$vl_dir/final" "$vl_dir/$vl_new" && cmp -s "$vl_dir/final.saved" "$vl_dir/$vl_new" &&
      cmp -s "$vl_dir/final.again" "$vl_dir/$vl_new" && vless_last_engine_hashes "$vl_dir" &&
      last_tunnel_defaults "$vl_dir" && last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" || die first_tunnel_recovery_required 75
    if [ "$vl_action" = pause ]; then
        vless_last_identity "$vl_name" down "$vl_dev" || die first_tunnel_recovery_required 75
        [ ! -e "$vl_paused" ] && [ ! -L "$vl_paused" ] && mv "$vl_dir" "$vl_paused" && sync || die first_tunnel_recovery_required 75
        done_ok "tunnel-state down $vl_name last verified; VPN waiting" changed
    fi
    "$VLESS_ENGINE" adoption-resume "$vl_name" "$vl_token" >/dev/null 2>&1 &&
      vless_last_identity "$vl_name" up "$vl_dev" &&
      vward_setup_native_read 'show running-config' "$vl_dir/final-resume" frame &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/final-resume.saved" frame &&
      cmp -s "$vl_dir/final-resume" "$vl_dir/before" && cmp -s "$vl_dir/final-resume.saved" "$vl_dir/before" &&
      last_tunnel_defaults "$vl_dir" || die first_tunnel_recovery_required 75
    vl_restart=0; [ ! -f "$vl_dir/route-engine.was-running" ] || vl_restart=1
    sync && rm -rf "$vl_dir" || die first_tunnel_recovery_required 75
    invalidate_device_map
    if [ "$vl_restart" = 1 ] && [ -x "$ROUTE_ENGINE_INIT" ] && [ -O "$ROUTE_ENGINE_INIT" ] && [ ! -L "$ROUTE_ENGINE_INIT" ]; then
        vward_lock_release "$CHANGE_LOCK"; LOCKED=0
        "$ROUTE_ENGINE_INIT" start </dev/null >/dev/null 2>&1 || :
    fi
    done_ok "tunnel-state up $vl_name last verified" changed
}

# A historical owned VLESS may be retired only after the actual verified pause.
# No active protected group may be moved to another exit, including WAN.
op_vless_last_delete() {
    vl_name=$1 vl_token=$2
    . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"
    case "$vl_name" in OpkgTun[0-9]) ;; *) die adoption_unverified 75 ;; esac
    [ "${#vl_token}" = 64 ] || die last_tunnel_stale 75
    case "$vl_token" in *[!0-9a-f]*) die last_tunnel_stale 75 ;; esac
    dir_lock "$CHANGE_LOCK" || die route_change_busy 75; LOCKED=1
    vl_pending=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending
    vl_paused=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused
    vl_dir=$vl_pending
    [ -e "$vl_pending" ] || [ -L "$vl_pending" ] || vl_dir=$vl_paused
    [ -d "$vl_dir" ] && [ ! -L "$vl_dir" ] && [ -O "$vl_dir" ] || die last_tunnel_unverified 75
    for vl_f in kind operation last-delete token before after profile.before vless-owner vless-slot vless-registry.sha vless-config.sha vless-applied.sha default.4 default.6; do
        [ -f "$vl_dir/$vl_f" ] && [ ! -L "$vl_dir/$vl_f" ] && [ -O "$vl_dir/$vl_f" ] || die first_tunnel_recovery_required 75
    done
    [ "$(cat "$vl_dir/kind")" = vless ] && [ "$(cat "$vl_dir/last-delete")" = "$vl_name" ] &&
      [ "$(cat "$vl_dir/token")" = "$vl_token" ] || die last_tunnel_stale 75
    if ! cmp -s "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.before"; then
        [ -f "$vl_dir/profile.after" ] && [ ! -L "$vl_dir/profile.after" ] &&
          cmp -s "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.after" || die first_tunnel_recovery_required 75
    fi
    [ -e "$vl_dir/retire.inventory" ] || vless_last_engine_hashes "$vl_dir" || die first_tunnel_recovery_required 75
    vl_dev=opkgtun${vl_name#OpkgTun}; vl_link=198.18.${vl_name#OpkgTun}.0/30
    last_tunnel_local_clear vless && vless_last_topology "$vl_dir" && last_tunnel_defaults "$vl_dir" &&
      last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" || die first_tunnel_recovery_required 75
    vward_setup_native_read 'show running-config' "$vl_dir/delete.r" frame &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/delete.s" frame &&
      vward_setup_native_read 'show running-config' "$vl_dir/delete.r2" frame &&
      cmp -s "$vl_dir/delete.r" "$vl_dir/delete.r2" || die first_tunnel_recovery_required 75
    if [ "$vl_dir" = "$vl_paused" ]; then
        case "$(cat "$vl_dir/operation")" in vless-pause|vless-delete) ;; *) die first_tunnel_recovery_required 75 ;; esac
        cmp -s "$vl_dir/delete.r" "$vl_dir/after" && cmp -s "$vl_dir/delete.s" "$vl_dir/after" &&
          vless_last_identity "$vl_name" down "$vl_dev" || die first_tunnel_recovery_required 75
        # For a crash after the operation label was changed but before the
        # rename, the existing owner pause still has the same exact token.
        if [ "$(cat "$vl_dir/operation")" = vless-delete ]; then
            printf 'vless-pause\n' > "$vl_dir/operation.new" && mv "$vl_dir/operation.new" "$vl_dir/operation" && sync || die first_tunnel_recovery_required 75
        fi
        "$VLESS_ENGINE" adoption-observed "$vl_name" "$vl_token" >/dev/null 2>&1 || die first_tunnel_recovery_required 75
        # Strip only explicit old tunnel assignments; preserve existing
        # independent WAN/LAN/DNS/console settings verbatim. Unknown script
        # constructs referencing tunnel/policy keys are not silently rewritten.
        (umask 077; awk '
          /^VWARD_(TUNNEL_(INTERFACE|DEVICE)|POLICY_GROUP|SETUP_WAITING_VPN)=/ {next}
          /VWARD_(TUNNEL_(INTERFACE|DEVICE)|POLICY_GROUP|SETUP_WAITING_VPN)/ {if($0!~/^#/)bad=1}
          {print} END{if(bad)exit 1;print "VWARD_SETUP_WAITING_VPN=1"}' "$vl_dir/profile.before" > "$vl_dir/profile.after") || die first_tunnel_recovery_required 75
        awk -v n="$vl_name" -v d="$vl_dev" '
          $0=="interface "n {on=1;k++;next}
          on && $0=="!" {on=0;e++;next}
          on {if($0~/^[^ \t]/)bad=1;next}
          {if(index(tolower($0),tolower(n))||index(tolower($0),tolower(d)))bad=1;
           if($1=="route"&&$2=="object-group"||($1=="ip"||$1=="ipv6")&&$2=="route"||$1=="object-group"&&$2=="fqdn")bad=1;print}
          END{exit !(k==1&&e==1&&!on&&!bad)}' "$vl_dir/after" > "$vl_dir/deleted" || die first_tunnel_recovery_required 75
        printf 'vless-delete\n' > "$vl_dir/operation.new" && mv "$vl_dir/operation.new" "$vl_dir/operation" && sync &&
          mv "$vl_dir" "$vl_pending" && sync || die first_tunnel_recovery_required 75
        vl_dir=$vl_pending
    fi
    [ "$(cat "$vl_dir/operation")" = vless-delete ] && last_tunnel_quiesce "$vl_dir" && last_tunnel_local_clear vless ||
      die first_tunnel_recovery_required 75
    for vl_f in profile.after deleted; do
        [ -f "$vl_dir/$vl_f" ] && [ ! -L "$vl_dir/$vl_f" ] && [ -O "$vl_dir/$vl_f" ] || die first_tunnel_recovery_required 75
    done
    vward_setup_native_read 'show running-config' "$vl_dir/pre-delete" frame &&
      cmp -s "$vl_dir/pre-delete" "$vl_dir/delete.r" && last_tunnel_defaults "$vl_dir" &&
      last_tunnel_kernel_clear "$vl_dir" "$vl_dev" "$vl_link" || die first_tunnel_recovery_required 75
    if cmp -s "$vl_dir/delete.r" "$vl_dir/after" && cmp -s "$vl_dir/delete.s" "$vl_dir/after"; then
        : > "$vl_dir/delete-intent" && sync && ndm "no interface $vl_name" || die first_tunnel_recovery_required 75
    elif ! cmp -s "$vl_dir/delete.r" "$vl_dir/deleted" ||
         { ! cmp -s "$vl_dir/delete.s" "$vl_dir/deleted" && ! cmp -s "$vl_dir/delete.s" "$vl_dir/after"; }; then
        die first_tunnel_recovery_required 75
    fi
    invalidate_device_map
    vward_setup_native_read 'show running-config' "$vl_dir/post-delete" zero &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/delete-pre-save" frame &&
      cmp -s "$vl_dir/post-delete" "$vl_dir/deleted" &&
      { cmp -s "$vl_dir/delete-pre-save" "$vl_dir/after" || cmp -s "$vl_dir/delete-pre-save" "$vl_dir/deleted"; } &&
      last_tunnel_defaults "$vl_dir" && last_tunnel_kernel_clear "$vl_dir" "$vl_dev" || die first_tunnel_recovery_required 75
    if ! cmp -s "$vl_dir/delete-pre-save" "$vl_dir/deleted"; then
        : > "$vl_dir/delete-save-intent" && sync && VWARD_SAVE_LATER=0 save_router || die first_tunnel_recovery_required 75
    fi
    vward_setup_native_read 'show running-config' "$vl_dir/delete-final" zero &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/delete-final.saved" zero &&
      vward_setup_native_read 'show running-config' "$vl_dir/delete-final.again" zero &&
      cmp -s "$vl_dir/delete-final" "$vl_dir/deleted" && cmp -s "$vl_dir/delete-final.saved" "$vl_dir/deleted" &&
      cmp -s "$vl_dir/delete-final.again" "$vl_dir/deleted" && last_tunnel_defaults "$vl_dir" &&
      last_tunnel_kernel_clear "$vl_dir" "$vl_dev" || die first_tunnel_recovery_required 75
    # Positive zero-tunnel topology through candidate profile, separate from
    # the still-gated production file. This is not a WAN substitution.
    (VWARD_DEVICE_CONFIG=$vl_dir/profile.after;VWARD_DEVICE_MAP_CACHE=$vl_dir/no-vpn-map.tsv;VWARD_MAP_SHARED_CONFIG=0;
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP;
        vward_no_vpn_values >/dev/null) || die first_tunnel_recovery_required 75
    : > "$vl_dir/native-committed" && sync || die first_tunnel_recovery_required 75
    "$VLESS_ENGINE" adoption-retire "$vl_name" "$vl_token" >/dev/null 2>&1 || die first_tunnel_recovery_required 75
    if ! cmp -s "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.after"; then
        cmp -s "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.before" || die first_tunnel_recovery_required 75
        vl_new=$(umask 077; mktemp "$VWARD_DEVICE_CONFIG.revised.XXXXXX") || die first_tunnel_recovery_required 75
        cp "$vl_dir/profile.after" "$vl_new" && chmod 0600 "$vl_new" && cmp -s "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.before" &&
          mv "$vl_new" "$VWARD_DEVICE_CONFIG" && sync || die first_tunnel_recovery_required 75
    fi
    [ ! -s "$VLESS_TUNNELS" ] && cmp -s "$VWARD_DEVICE_CONFIG" "$vl_dir/profile.after" &&
      vward_setup_native_read 'show running-config' "$vl_dir/retired.r" zero &&
      vward_setup_native_read 'more flash:startup-config' "$vl_dir/retired.s" zero &&
      cmp -s "$vl_dir/retired.r" "$vl_dir/deleted" && cmp -s "$vl_dir/retired.s" "$vl_dir/deleted" &&
      last_tunnel_defaults "$vl_dir" && sync && rm -rf "$vl_dir" || die first_tunnel_recovery_required 75
    invalidate_device_map
    done_ok "tunnel-delete $vl_name last verified; VPN waiting" changed
}

op_last_tunnel_delete() {
    lt_mode=${3:-delete}
    case "$lt_mode" in delete|pause) ;; *) die invalid_arguments 64 ;; esac
    # Explicit wait target: no protected migration to ISP. Initial receipt
    # scope is limited to fresh, sole, VWARD-created firmware WireGuard.
    [ "$1" = "$VWARD_TUNNEL_INTERFACE" ] && [ "$1" != "$VWARD_WAN_INTERFACE" ] || die last_tunnel_unverified 75
    change_lock
    [ -f "$VWARD_DEVICE_CONFIG" ] && [ ! -L "$VWARD_DEVICE_CONFIG" ] &&
        [ "$(cat "$VWARD_DEVICE_CONFIG")" = VWARD_SETUP_WAITING_VPN=1 ] || die last_tunnel_unverified 75
    lt_store=$TUNNEL_STORE/$1
    [ -d "$TUNNEL_STORE" ] && [ ! -L "$TUNNEL_STORE" ] && [ "$(ls -A "$TUNNEL_STORE")" = "$1" ] &&
        [ -d "$lt_store" ] && [ ! -L "$lt_store" ] && [ -O "$lt_store" ] &&
        [ "$(ls -A "$lt_store")" = "$(printf 'current.conf\nfirst-created')" ] || die last_tunnel_unverified 75
    for lt_leaf in first-created current.conf; do
        [ -f "$lt_store/$lt_leaf" ] && [ ! -L "$lt_store/$lt_leaf" ] && [ -O "$lt_store/$lt_leaf" ] || die last_tunnel_unverified 75
        case "$(LC_ALL=C ls -ld "$lt_store/$lt_leaf" | cut -c1-10)" in -rw-------|-r--------) ;; *) die last_tunnel_unverified 75 ;; esac
    done
    lt_receipt=$lt_store/first-created
    lt_dev=$(sed -n 's/^device=//p' "$lt_receipt")
    lt_hash=$(sed -n 's/^native_sha256=//p' "$lt_receipt")
    lt_peer=$(sed -n 's/^peer=//p' "$lt_receipt")
    lt_lifetime=$(sed -n 's/^lifetime=//p' "$lt_receipt")
    lt_token=$(sha256sum < "$lt_receipt"); lt_token=${lt_token%% *}
    [ "${#lt_lifetime}" = 64 ] && [ "${#2}" = 64 ] && [ "$2" = "$lt_token" ] || die last_tunnel_stale 75
    case "$lt_lifetime:$2" in *[!0-9a-f:]*) die last_tunnel_stale 75 ;; esac
    [ "$(wc -l < "$lt_receipt")" = 5 ] && [ "$(sed -n 's/^interface=//p' "$lt_receipt")" = "$1" ] &&
        [ "$lt_dev" = "$VWARD_TUNNEL_DEVICE" ] && vward_valid_ifname "$lt_dev" && [ "$lt_dev" != "$VWARD_WAN_DEVICE" ] &&
        [ "${#lt_hash}" = 64 ] && [ "${#lt_peer}" = 44 ] || die last_tunnel_unverified 75
    case "$lt_hash:$lt_peer" in *[!A-Za-z0-9+/=:]*) die last_tunnel_unverified 75 ;; esac
    last_tunnel_local_clear || die last_tunnel_unverified 75
    for lt_p in "$BACKUP_DIR"/service-transactions/*/pending; do
        [ ! -e "$lt_p" ] && [ ! -L "$lt_p" ] || die service_recovery_required 75
    done
    lt_d=$(umask 077; mktemp -d "${VWARD_DEVICE_CONFIG%/*}/last-tunnel-check.XXXXXX") || die backup_failed
    # Keep a private preflight directory until exact complete readback. With
    # no write yet, all refusals are safe. Reserve the existing durable
    # first-tunnel gate only immediately before the native mutation.
    if ! (vward_setup_native_read 'show running-config' "$lt_d/before" frame &&
        vward_setup_native_read 'more flash:startup-config' "$lt_d/saved" frame &&
        vward_setup_native_read 'show running-config' "$lt_d/again" frame &&
        cmp -s "$lt_d/before" "$lt_d/saved" && cmp -s "$lt_d/before" "$lt_d/again" &&
        [ "$(sha256sum < "$lt_d/before" | cut -d' ' -f1)" = "$lt_hash" ] &&
        last_tunnel_identity "$1" "$lt_dev" "$lt_peer" && last_tunnel_kernel_clear "$lt_d" "$lt_dev" &&
        (FIRST_WAN=$VWARD_WAN_DEVICE; first_add_defaults "$lt_d/default") &&
        LC_ALL=C awk -v n="$1" -v d="$lt_dev" '
          $0=="interface "n {if(on)bad=1;on=1;k++;next}
          on && $0=="!" {on=0;end++;next}
          on {if($0~/^[^ \t]/)bad=1;next}
          {if(index(tolower($0),tolower(n)) || index(tolower($0),tolower(d)))bad=1;
             if($1=="route" && $2=="object-group" || ($1=="ip"||$1=="ipv6")&&$2=="route" || $1=="object-group"&&$2=="fqdn")bad=1;print}
          END {exit !(k==1&&end==1&&!on&&!bad)}' "$lt_d/before" > "$lt_d/after" &&
        # For pause, the only permitted replacement is one explicit shutdown
        # in the otherwise byte-identical owned interface. Unknown firmware
        # formatting remains HOLD; don't infer persisted down from a link loss.
        { [ "$lt_mode" = delete ] || LC_ALL=C awk -v n="$1" '
            $0=="interface "n {on=1}
            on && /^    (up|no shutdown)$/ {print "    shutdown"; m++;next}
            on && $0=="!" {if(!m){print "    shutdown";m++};on=0}
            {print}
            END{exit m==1?0:1}' "$lt_d/before" > "$lt_d/after"; } &&
        cp -p "$VWARD_DEVICE_CONFIG" "$lt_d/profile.before" && cp -p "$lt_receipt" "$lt_d/receipt" &&
        sha256sum < "$lt_store/current.conf" | cut -d' ' -f1 > "$lt_d/current.sha" &&
        printf '%s\n' "$1" > "$lt_d/last-delete" && printf '%s\n' "$lt_mode" > "$lt_d/operation" && sync); then
        rm -rf "$lt_d"; die last_tunnel_unverified 75
    fi
    lt_pending=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending
    [ ! -e "$lt_pending" ] && [ ! -L "$lt_pending" ] && mv "$lt_d" "$lt_pending" || { rm -rf "$lt_d"; die first_tunnel_recovery_required 75; }
    lt_d=$lt_pending
    last_tunnel_quiesce "$lt_d" && last_tunnel_local_clear || die first_tunnel_recovery_required 75
    if ! (vward_setup_native_read 'show running-config' "$lt_d/pre-write" frame &&
        cmp -s "$lt_d/before" "$lt_d/pre-write" && cmp -s "$VWARD_DEVICE_CONFIG" "$lt_d/profile.before" &&
        cmp -s "$lt_receipt" "$lt_d/receipt" && last_tunnel_identity "$1" "$lt_dev" "$lt_peer" &&
        last_tunnel_kernel_clear "$lt_d" "$lt_dev" && last_tunnel_defaults "$lt_d" && sync); then
        die first_tunnel_recovery_required 75
    fi
    # A lost ACK is not permission to replay or reconstruct keys. Check exact
    # resulting state and do not save unless all remaining native data is unchanged.
    if [ "$lt_mode" = pause ]; then ndm "interface $1 down" || die first_tunnel_recovery_required 75; lt_frame=frame
    else ndm "no interface $1" || die first_tunnel_recovery_required 75; lt_frame=zero; fi
    invalidate_device_map
    vward_setup_native_read 'show running-config' "$lt_d/deleted" "$lt_frame" &&
        vward_setup_native_read 'more flash:startup-config' "$lt_d/pre-save" frame &&
        cmp -s "$lt_d/after" "$lt_d/deleted" && cmp -s "$lt_d/before" "$lt_d/pre-save" &&
        last_tunnel_kernel_clear "$lt_d" "$lt_dev" && last_tunnel_defaults "$lt_d" || die first_tunnel_recovery_required 75
    # Independently confirm the no-VPN topology through a private profile copy
    # while the original profile remains gated. No spoofed surrogate VPN.
    if [ "$lt_mode" = pause ]; then
        last_tunnel_pause_observed "$1" "$lt_dev" "$lt_peer" || die first_tunnel_recovery_required 75
    else
    (VWARD_DEVICE_CONFIG=$lt_d/profile.before; VWARD_DEVICE_MAP_CACHE=$lt_d/map.tsv; VWARD_MAP_SHARED_CONFIG=0;
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
        vward_setup_values >/dev/null) || die first_tunnel_recovery_required 75
    fi
    : > "$lt_d/save-intent" && sync || die first_tunnel_recovery_required 75
    VWARD_SAVE_LATER=0 save_router || die first_tunnel_recovery_required 75
    vward_setup_native_read 'show running-config' "$lt_d/committed" "$lt_frame" &&
        vward_setup_native_read 'more flash:startup-config' "$lt_d/committed.saved" "$lt_frame" &&
        vward_setup_native_read 'show running-config' "$lt_d/committed.again" "$lt_frame" &&
        cmp -s "$lt_d/after" "$lt_d/committed" && cmp -s "$lt_d/after" "$lt_d/committed.saved" &&
        cmp -s "$lt_d/after" "$lt_d/committed.again" && cmp -s "$VWARD_DEVICE_CONFIG" "$lt_d/profile.before" &&
        last_tunnel_defaults "$lt_d" && last_tunnel_kernel_clear "$lt_d" "$lt_dev" &&
        cmp -s "$lt_receipt" "$lt_d/receipt" && [ "$(sha256sum < "$lt_store/current.conf" | cut -d' ' -f1)" = "$(cat "$lt_d/current.sha")" ] || die first_tunnel_recovery_required 75
    if [ "$lt_mode" = pause ]; then
        last_tunnel_pause_observed "$1" "$lt_dev" "$lt_peer" || die first_tunnel_recovery_required 75
        lp_saved=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused
        [ ! -e "$lp_saved" ] && [ ! -L "$lp_saved" ] && mv "$lt_d" "$lp_saved" && sync || die first_tunnel_recovery_required 75
        invalidate_device_map
        done_ok "tunnel-state down $1 last verified; VPN waiting" changed
    fi
    # Only now remove the exact own receipt/key and reopen the onboarding gate.
    rm -f "$lt_store/current.conf" "$lt_receipt" && rmdir "$lt_store" && sync &&
        rm -rf "$lt_d" || die first_tunnel_recovery_required 75
    invalidate_device_map
    done_ok "tunnel-delete $1 last verified; VPN waiting" changed
}

op_tunnel_delete() {
    # tunnel-delete NAME TARGET [move]: move its lists and subnets to TARGET (bypass, vpn
    # or another tunnel), then remove the interface.  The VWARD tunnel stays.  move: only
    # the lists and subnets, the tunnel stays (a tunnel without settings, fix.32).
    load_profile_base
    case "$2" in
        wait) op_last_tunnel_delete "$1" "${3:-}" delete ;;
        pause) case "$1" in OpkgTun[0-9]) op_vless_last_begin "$1" "${3:-}" ;; *) op_last_tunnel_delete "$1" "${3:-}" pause ;; esac ;;
    esac
    td_live=0
    case "${3:-}" in
        ''|move) ;;
        move-live) [ "$2" = vpn ] || die invalid_arguments 64; td_live=1; set -- "$1" "$2" move ;;
        *) die invalid_arguments 64 ;;
    esac
    [ "${3:-}" != move ] || OP=tunnel-move
    vward_valid_ndm_name "$1" && is_tunnel "$1" || die unknown_tunnel 64
    [ "$1" != "$VWARD_TUNNEL_INTERFACE" ] || die main_tunnel 64
    case "$2" in
        bypass) td_to=- ;;
        vpn) td_to=$VWARD_TUNNEL_INTERFACE ;;
        *) vward_valid_ndm_name "$2" && is_tunnel "$2" && [ "$2" != "$1" ] || die unknown_tunnel 64
           td_to=$2 ;;
    esac
    change_lock
    if [ "${3:-}" = move ]; then
        [ "$td_to" != - ] || die tunnel_survivor_unverified 75
        if [ "$td_live" = 1 ]; then
            tunnel_survivor_check "$1" "$td_to" || die tunnel_survivor_unverified 75
        else
            tunnel_survivor_check "$1" "$td_to" move-lost || die tunnel_survivor_unverified 75
        fi
    else
        tunnel_survivor_check "$1" || die tunnel_survivor_unverified 75
        case "$td_to" in -|"$VWARD_TUNNEL_INTERFACE") ;;
            *) tunnel_survivor_check "$1" "$td_to" || die tunnel_survivor_unverified 75 ;;
        esac
    fi
    JOURNAL=$(mktemp /tmp/vward-console-tunnel.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    TXN=1
    snapshot
    tunnel_move_route_policy_check "$1" || die tunnel_route_policy_unverified 75
    td_wan=$(wan_route_target)
    # dns-proxy lists: the new route first, then the old one out.
    awk -v i="$1" '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" && $4 == i {print $3}' "$RUNCFG" > "$JOURNAL.lists"
    while IFS= read -r g; do
        [ -n "$g" ] || continue
        nt=$td_to; [ "$nt" != - ] || nt=$td_wan
        ndm "dns-proxy route object-group $g $nt auto" || die router_rejected
        echo "dns-proxy no route object-group $g $nt" >> "$JOURNAL"
        ndm "dns-proxy no route object-group $g $1" || die router_rejected
        echo "dns-proxy route object-group $g $1 auto" >> "$JOURNAL"
    done < "$JOURNAL.lists"
    # Static subnets: to another tunnel, or simply out (the default route is the provider).
    # Moving only: the routes of the IP categories belong to policy-sync, which follows the
    # default tunnel itself (--reconcile below); a subnet Keenetic refuses is told, not fatal.
    if [ "${3:-}" = move ]; then
        awk -v i="$1" -v own="$POLICY_STATE/owned.dynamic.routes" "$ROUTE_AWK"'
            function plen(m,   a, n, k, b) {n = split(m, a, "."); b = 0
                for (k = 1; k <= n; k++) {while (a[k] >= 128) {b++; a[k] = (a[k] - 128) * 2} }
                return b}
            BEGIN {while ((getline l < own) > 0) o[l] = 1}
            $1 == "ip" && $2 == "route" && rdev() == i {if (($3 "/" plen(rmask())) in o) print $3 " " rmask() > "/dev/stderr"; else print $3 " " rmask()}' "$RUNCFG" > "$JOURNAL.nets" 2> "$JOURNAL.owned"
    else
        awk -v i="$1" "$ROUTE_AWK"' $1 == "ip" && $2 == "route" && rdev() == i {print $3 " " rmask()}' "$RUNCFG" > "$JOURNAL.nets"
    fi
    : > "$JOURNAL.failed"
    while IFS= read -r net; do
        [ -n "$net" ] || continue
        if [ "${3:-}" = move ]; then
            if [ "$td_to" != - ] && ! subnet_present "${net% *}" "${net#* }" "$td_to"; then
                ndm "ip route $net $td_to auto" || { echo "$net|$NDM_REPLY" >> "$JOURNAL.failed"; continue; }
                echo "no ip route $net $td_to" >> "$JOURNAL"
            fi
            # Keenetic keeps one route per subnet: the new one replaced the old, whose removal is
            # then refused. Told only if the old one is still there after the move (below).
            if ! ndm "no ip route $net $1"; then
                echo "$net|$NDM_REPLY" >> "$JOURNAL.failed"
                continue
            fi
            echo "ip route $net $1 auto" >> "$JOURNAL"
            continue
        fi
        if [ "$td_to" != - ]; then
            ndm "ip route $net $td_to auto" || die router_rejected
            echo "no ip route $net $td_to" >> "$JOURNAL"
        fi
        ndm "no ip route $net $1" || die router_rejected
        echo "ip route $net $1 auto" >> "$JOURNAL"
    done < "$JOURNAL.nets"
    # DNS through the tunnel goes where its routes go.
    dns_on_move "$1" "$td_to"
    snapshot
    ! dns_on_left "$1" || die verification_failed
    while IFS= read -r g; do [ -z "$g" ] || ! route_present "$g" "$1" || die verification_failed; done < "$JOURNAL.lists"
    if [ "${3:-}" = move ]; then
        # Not moved: only what is still on the old tunnel after the move (Viva 2026-10-19: 450
        # «refused», all of them on the default tunnel afterwards). Its new route is taken back.
        : > "$JOURNAL.still"
        while IFS='|' read -r tf_net tf_why; do
            [ -n "$tf_net" ] || continue
            subnet_present "${tf_net% *}" "${tf_net#* }" "$1" || continue
            echo "$tf_net|$tf_why" >> "$JOURNAL.still"
            [ "$td_to" = - ] || ndm "no ip route $tf_net $td_to" || :
        done < "$JOURNAL.failed"
        mv "$JOURNAL.still" "$JOURNAL.failed"
        td_lists=$(grep -c . "$JOURNAL.lists") td_fail=$(grep -c . "$JOURNAL.failed") td_own=$(grep -c . "$JOURNAL.owned")
        td_nets=$(( $(grep -c . "$JOURNAL.nets") - td_fail ))
        # Each refused subnet with Keenetic's own answer (the first 20).
        head -n 20 "$JOURNAL.failed" | while IFS='|' read -r tf_net tf_why; do audit "tunnel-move $1 subnet $tf_net refused: ${tf_why:-no answer}"; done
        [ $((td_lists + td_nets + DNS_MOVED)) -gt 0 ] || { TXN=0; rm -f "$JOURNAL.lists" "$JOURNAL.nets" "$JOURNAL.failed" "$JOURNAL.owned"
            [ "$td_fail" = 0 ] || die router_rejected; done_ok "tunnel-move $1 nothing to move ip_categories=$td_own" unchanged; }
        save_router || die config_save_failed
        TXN=0
        rm -f "$JOURNAL.lists" "$JOURNAL.nets" "$JOURNAL.failed" "$JOURNAL.owned"
        # The IP categories' routes follow the default tunnel through policy-sync.
        if [ "$td_own" != 0 ] && [ -x "$POLICY_SYNC_BIN" ]; then
            (trap '' HUP; exec "$POLICY_SYNC_BIN" --reconcile) </dev/null >/dev/null 2>&1 &
        fi
        echo "info.moved=lists:$td_lists,subnets:$td_nets,failed:$td_fail,ip_categories:$td_own,dns:$DNS_MOVED"
        done_ok "tunnel-move $1 lists=$td_lists subnets=$td_nets dns=$DNS_MOVED failed=$td_fail ip_categories=$td_own to=$2" changed
    fi
    ! awk -v i="$1" "$ROUTE_AWK"' $1 == "ip" && $2 == "route" && rdev() == i {f = 1} END {exit f ? 0 : 1}' "$RUNCFG" || die verification_failed
    # Last step: nothing depends on the interface any more.
    if engine_tunnel "$1"; then
        er_out=$("$ENG" remove "$1" 2>/dev/null)
        # The engine's reason (the refused Keenetic command and its answer) goes to the Panel.
        printf '%s\n' "$er_out" | tail -n 1 | grep -q '^result=' || { relay_reason "$er_out"; die router_rejected; }
    else
        ndm "no interface $1" || die router_rejected
    fi
    snapshot
    ! grep -qx "interface $1" "$RUNCFG" || die verification_failed
    save_router || die config_save_failed
    TXN=0
    td_lists=$(grep -c . "$JOURNAL.lists") td_nets=$(grep -c . "$JOURNAL.nets")
    invalidate_device_map
    rm -f "${TUNNEL_STORE:?}/$1/"*.conf "$JOURNAL.lists" "$JOURNAL.nets"
    rmdir "${TUNNEL_STORE:?}/$1" 2>/dev/null
    # The guard's memory of lists moved off this tunnel: nothing to come back to any more.
    td_gd=${TUNNEL_GUARD_STATE%/*}
    if [ -s "$td_gd/lists-fallback" ]; then
        awk -F '\t' -v t="$1" '$2 != t' "$td_gd/lists-fallback" > "$td_gd/lists-fallback.tmp.$$" &&
            mv -f "$td_gd/lists-fallback.tmp.$$" "$td_gd/lists-fallback"
        [ -s "$td_gd/lists-fallback" ] || rm -f "$td_gd/lists-fallback"
    fi
    grep -qx "FROM=$1" "$td_gd/fallback" 2>/dev/null && rm -f "$td_gd/fallback"
    done_ok "tunnel-delete $1 lists=$td_lists subnets=$td_nets to=$2" changed
}

subnet_present() {
    awk -v n="$1" -v m="$2" -v i="$3" "$ROUTE_AWK"'
        $1 == "ip" && $2 == "route" && $3 == n && rmask() == m && rdev() == i {f = 1} END {exit f ? 0 : 1}' "$RUNCFG"
}

op_tunnel_subnet() {
    # tunnel-subnet NAME add|remove CIDR (IPv4, /8 or narrower).
    load_profile_base
    vward_valid_ndm_name "$1" && is_tunnel "$1" || die unknown_tunnel 64
    ts_net=${3%/*} ts_bits=32
    [ "$ts_net" = "$3" ] || ts_bits=${3#*/}
    printf '%s\n' "$ts_net" | grep -Eq '^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$' || die invalid_subnet 64
    printf '%s\n' "$ts_net" | awk -F. '{for (i = 1; i <= 4; i++) if ($i > 255) exit 1}' || die invalid_subnet 64
    ts_mask=$(prefix_mask "$ts_bits") || die invalid_subnet 64
    [ "$ts_bits" -ge 8 ] || die invalid_subnet 64
    # The home, the provider's shared and reserved ranges never go into a tunnel: the router's
    # own answers there (an SSH session, the Panel, DNS) would follow them.
    [ "$2" = remove ] || ! printf '%s/%s\n' "$ts_net" "$ts_bits" | awk -F'[./]' '
        BEGIN {split("0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.168.0.0/16 198.18.0.0/15 224.0.0.0/3", r, " ")
            for (i in r) {split(r[i], q, "[./]"); rs[i] = ((q[1] * 256 + q[2]) * 256 + q[3]) * 256 + q[4]; re[i] = rs[i] + 2 ^ (32 - q[5]) - 1}}
        {s = ((($1 * 256 + $2) * 256 + $3) * 256 + $4); z = 2 ^ (32 - $5); s = int(s / z) * z; e = s + z - 1
         for (i in r) if (s <= re[i] && e >= rs[i]) exit 0; exit 1}' || die private_subnet 64
    change_lock
    snapshot
    ts_have=0; subnet_present "$ts_net" "$ts_mask" "$1" && ts_have=1
    case "$2" in
        add) [ "$ts_have" = 0 ] || done_ok "tunnel-subnet $1 add $3" unchanged
             ndm "ip route $ts_net $ts_mask $1 auto" || die router_rejected ;;
        remove) [ "$ts_have" = 1 ] || done_ok "tunnel-subnet $1 remove $3" unchanged
             ndm "no ip route $ts_net $ts_mask $1" || die router_rejected ;;
        *) die invalid_value 64 ;;
    esac
    snapshot
    ts_now=0; subnet_present "$ts_net" "$ts_mask" "$1" && ts_now=1
    [ "$ts_now" != "$ts_have" ] || die verification_failed
    save_router || die config_save_failed
    done_ok "tunnel-subnet $1 $2 $ts_net/$ts_bits" changed
}

# ---------- Backups of VWARD's own settings ----------
#
# A snapshot holds /opt/etc/vward (settings, domain lists state, Smart DNS and
# tunnel configurations, AdGuard Home login) without the nightly catalogs, the
# AdaptiveAuto domains, and the router's running configuration as a reference
# copy.  Snapshots are root-only; the newest seven are kept.  A restore puts the
# VWARD files back (after a snapshot of the current state); the router
# configuration is never applied automatically.

SNAPSHOT_DIR=${VWARD_SNAPSHOT_DIR:-${VWARD_ROOT_PREFIX:-}/opt/var/backups/vward/snapshots}
SNAPSHOT_KEEP=7
# The period of the copies by schedule (owner 16.11.2026, «Периодичность»): auto (each hour the
# settings changed), 6, 12 or 24 hours; «Выкл» is the extra «backup» off. No period written: 24.
BACKUP_CONF=${VWARD_BACKUP_CONF:-$ETC/backup.conf}
# The sum of the settings in the newest copy (next to the copies, not among them).
BACKUP_FP=${VWARD_BACKUP_FP:-${SNAPSHOT_DIR%/*}/snapshot.fp}

snapshot_name_ok() { printf '%s\n' "$1" | grep -Eq '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$'; }
backup_period() {
    bp=$(awk -F= '$1 == "period" {print $2; exit}' "$BACKUP_CONF" 2>/dev/null)
    case "$bp" in auto|6|12|24) echo "$bp" ;; *) echo 24 ;; esac
}
# backup_fp: one sum of VWARD's settings (the nightly catalogs and the AdaptiveAuto state aside): a copy
# by schedule is made only when it differs from the newest copy's - seven copies, seven states.
backup_fp() {
    ( cd "$ETC" 2>/dev/null && find . -type f ! -path ./route-engine/hints-catalog.tsv ! -path ./route-engine/hints-includes.tsv ! -path ./backup.conf \
        -exec sha256sum {} \; 2>/dev/null | sort | sha256sum | cut -c1-64 )
}

op_backup_create() {
    # backup-create manual|auto|prerestore|prereset|prelist: auto only when the newest is a day old;
    # prelist (before a change of a domain list) only when there is no copy of the last 24 hours
    # (owner 16.11.2026: not a copy for every list change - 4 in one minute on 13.11).
    case "$1" in manual|auto|prerestore|prereset|prelist) ;; *) die invalid_value 64 ;; esac
    (umask 077; mkdir -p "$SNAPSHOT_DIR") || die write_failed
    # auto: the period less 5 minutes (the hourly run drifts), and only when the settings changed.
    case "$1" in
        auto) case "$(backup_period)" in auto) bc_min=3300 ;; 6) bc_min=21300 ;; 12) bc_min=42900 ;; *) bc_min=86100 ;; esac ;;
        prelist) bc_min=${VWARD_PRELIST_MIN_AGE:-86400} ;;
        *) bc_min= ;;
    esac
    bc_fp=$(backup_fp)
    bc_last=$(ls -1 "$SNAPSHOT_DIR" 2>/dev/null | grep -E '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$' | sort | tail -n 1)
    if [ -n "$bc_min" ] && [ -n "$bc_last" ]; then
        bc_age=$(( $(date +%s) - $(date -r "$SNAPSHOT_DIR/$bc_last" +%s 2>/dev/null || echo 0) ))
        [ "$bc_age" -ge "$bc_min" ] || done_ok "backup-create $1" unchanged
        [ "$1" != auto ] || [ -z "$bc_fp" ] || [ "$bc_fp" != "$(cat "$BACKUP_FP" 2>/dev/null)" ] || done_ok "backup-create auto: settings unchanged" unchanged
    fi
    bc_stage=$(mktemp -d "${VWARD_ROOT_PREFIX:-}/tmp/vward-backup.XXXXXX" 2>/dev/null) || die temporary_file_unavailable
    TMPFILE=$bc_stage.tar.gz
    mkdir -p "$bc_stage/etc" "$bc_stage/state" || die write_failed
    ( cd "$ETC" && tar -cf - . ) | ( cd "$bc_stage/etc" && tar -xf - ) || { rm -rf "${bc_stage:?}"; die backup_failed; }
    # Regenerated every night, and large.
    rm -f "$bc_stage/etc/route-engine/hints-catalog.tsv" "$bc_stage/etc/route-engine/hints-includes.tsv"
    [ ! -f "$PERSIST" ] || cp "$PERSIST" "$bc_stage/state/adaptive-persist.txt"
    "$NDMC" -c "show running-config" > "$bc_stage/router-running-config.txt" 2>/dev/null || rm -f "$bc_stage/router-running-config.txt"
    { echo "created=$(date '+%Y-%m-%dT%H:%M:%S%z')"; echo "kind=$1"
      echo "version=$(sed -n 1p "${VWARD_VERSION_FILE:-${VWARD_ROOT_PREFIX:-}/opt/share/vward/VERSION}" 2>/dev/null)"; } > "$bc_stage/backup.meta"
    bc_name="vward-$(date '+%Y%m%d-%H%M%S')"
    [ "$1" = manual ] || bc_name="$bc_name-$1"
    ( umask 077; cd "$bc_stage" && tar -czf "$TMPFILE" . ) || { rm -rf "${bc_stage:?}"; die backup_failed; }
    rm -rf "${bc_stage:?}"
    tar -tzf "$TMPFILE" >/dev/null 2>&1 || die backup_failed
    chmod 0600 "$TMPFILE" && mv -f "$TMPFILE" "$SNAPSHOT_DIR/$bc_name.tar.gz" || die write_failed
    TMPFILE=
    ls -1 "$SNAPSHOT_DIR" 2>/dev/null | grep -E '^vward-[0-9]{8}-[0-9]{6}.*\.tar\.gz$' | sort -r | awk -v k="$SNAPSHOT_KEEP" 'NR > k' |
        while IFS= read -r old; do rm -f "$SNAPSHOT_DIR/$old"; done
    [ -z "$bc_fp" ] || printf '%s\n' "$bc_fp" > "$BACKUP_FP" 2>/dev/null || :
    printf 'info.name=%s.tar.gz\n' "$bc_name"
    done_ok "backup-create $1 $bc_name" changed
}

# backup-delete NAME|all: one copy, or every copy (owner 16.11.2026: a bin at each copy, «Удалить все»).
op_backup_delete() {
    if [ "$1" = all ]; then
        bd_n=$(ls -1 "$SNAPSHOT_DIR" 2>/dev/null | grep -cE '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$')
        [ "${bd_n:-0}" -gt 0 ] || done_ok "backup-delete all" unchanged
        ls -1 "$SNAPSHOT_DIR" | grep -E '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$' | while IFS= read -r bd_f; do rm -f "$SNAPSHOT_DIR/$bd_f"; done
        rm -f "$BACKUP_FP"
        ! ls -1 "$SNAPSHOT_DIR" 2>/dev/null | grep -qE '^vward-[0-9]{8}-[0-9]{6}' || die write_failed
        done_ok "backup-delete all $bd_n" changed
    fi
    snapshot_name_ok "$1" || die invalid_backup 64
    [ -f "$SNAPSHOT_DIR/$1" ] && [ ! -L "$SNAPSHOT_DIR/$1" ] || die unknown_backup
    rm -f "$SNAPSHOT_DIR/$1" || die write_failed
    # The newest copy gone: its sum no longer stands for a copy.
    ls -1 "$SNAPSHOT_DIR" 2>/dev/null | grep -qE '^vward-[0-9]{8}-[0-9]{6}' || rm -f "$BACKUP_FP"
    done_ok "backup-delete $1" changed
}

# backup-period off|auto|6|12|24: «Периодичность» of the copies by schedule; off switches the extra off.
op_backup_period() {
    case "$1" in off|auto|6|12|24) ;; *) die invalid_value 64 ;; esac
    if [ "$1" = off ]; then
        ( op_extra backup 0 ) >/dev/null || die write_failed
        done_ok "backup-period off" changed
    fi
    bp_rc=0; set_kv "$BACKUP_CONF" period "$1" 0644 || bp_rc=$?
    ( op_extra backup 1 ) >/dev/null || die write_failed
    done_ok "backup-period $1" changed
}

# list clear|delete GROUP: a whole list emptied, or removed from Keenetic with its route and
# exclusions; a copy of VWARD's settings first, every router step undone on a failure.
# AdaptiveAuto belongs to the route engine and a catalog service's list goes with the service
# («Сервисы»); VWARD's own list («Мои домены») is only cleared.
op_list() {
    if [ "$1" = move ]; then
        for lm_name in "$2" "$3"; do printf '%s\n' "$lm_name" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$' || die invalid_group 64; done
        [ "$2" != "$3" ] && valid_domain "$4" || die invalid_value 64
        load_profile_base
        for lm_name in "$2" "$3"; do [ "$lm_name" != "$ADAPTIVE_GROUP" ] && [ "$lm_name" != "${VWARD_POLICY_GROUP:-}" ] || die invalid_group 64; done
        change_lock
        service_pending_check
        list_dns_inactive "$2"
        list_dns_inactive "$3"
        # Two complete independent native/flash transactions are performed by
        # the Go writer. Never fall back to a merge or shell deletion.
        core_list --detached move "$2" "$3" "$4"
        case $? in
            0) done_ok "list move $4 from $2 to $3 by=core" changed ;;
            1) done_ok "list move $4 from $2 to $3 by=core" unchanged ;;
            *) die core_failed ;;
        esac
    fi
    if [ "$1" = create ]; then
        printf '%s\n' "$2" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$' || die invalid_group 64
        [ -z "$3" ] || valid_domain "$3" || die invalid_domain 64
        load_profile_base
        [ "$2" != "$ADAPTIVE_GROUP" ] && [ "$2" != "${VWARD_POLICY_GROUP:-}" ] || die invalid_group 64
        change_lock
        service_pending_check
        # No shell fallback: creation must prove the name is free in the
        # complete running/saved configuration, and verify persisted identity.
        core_list create "$2" "$3"
        case $? in
            0) done_ok "list create $2 by=core" changed ;;
            1) done_ok "list create $2 by=core" unchanged ;;
            *) die core_failed ;;
        esac
    fi
    case "$1" in clear|delete) ;; merge) op_list_merge "$2" "$3" ;; *) die invalid_operation 64 ;; esac
    printf '%s\n' "$2" | grep -Eq '^[A-Za-z0-9._-]{1,64}$' || die invalid_group 64
    load_profile_base
    [ "$2" != "$ADAPTIVE_GROUP" ] || die invalid_group 64
    [ "$1" = clear ] || [ "$2" != "${VWARD_POLICY_GROUP:-}" ] || die invalid_group 64
    ! awk -F '\t' -v g="$2" '$2 == g {f = 1} END {exit f ? 0 : 1}' "$SERVICES_STATE" 2>/dev/null || die service_list 64
    change_lock
    list_dns_inactive "$2"
    snapshot
    grep -qx "object-group fqdn $2" "$RUNCFG" || die list_not_found
    ( op_backup_create prelist ) >/dev/null || die backup_failed
    if [ -z "$(group_routes "$2")" ]; then
        core_list --detached "$1" "$2"; LC_RC=$?
    else
        core_list "$1" "$2"; LC_RC=$?
    fi
    if [ "$LC_RC" = 1 ]; then done_ok "list $1 $2 by=core" unchanged; fi
    if [ "$LC_RC" = 0 ]; then :
    else
    # The native Go path verifies all detached membership/list edits. Never
    # bypass that proof gate with the older shell path when the core is absent.
    [ -n "$(group_routes "$2")" ] || die core_failed
    JOURNAL=$(mktemp /tmp/vward-console-list.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    TXN=1
    if [ "$1" = clear ]; then
        group_domains "$2" > "$JOURNAL.doh"
        [ -s "$JOURNAL.doh" ] || { TXN=0; done_ok "list clear $2" unchanged; }
        while IFS= read -r d; do
            ndm "no object-group fqdn $2 include $d" || die router_rejected
            echo "object-group fqdn $2 include $d" >> "$JOURNAL"
        done < "$JOURNAL.doh"
        snapshot
        [ -z "$(group_domains "$2")" ] || die verification_failed
    else
        lr=$(group_route "$2"); lr_t=${lr%%"$(printf '\t')"*}; lr_o=${lr#*"$(printf '\t')"}
        [ "$lr_o" != - ] || lr_o=
        # The list as it is, to put back: description, domains, exclusions, then its route.
        awk -v g="$2" '/^object-group fqdn / {cur = $3; next} /^!/ {cur = ""}
            cur == g && ($1 == "include" || $1 == "exclude" || $1 == "description") {sub(/^[ \t]+/, ""); print "object-group fqdn " g " " $0}' "$RUNCFG" > "$JOURNAL.moves"
        if [ -n "$lr_t" ]; then
            ndm "dns-proxy no route object-group $2 $lr_t" || die router_rejected
            echo "dns-proxy route object-group $2 $lr_t${lr_o:+ $lr_o}" >> "$JOURNAL"
        fi
        ndm "no object-group fqdn $2" || die router_rejected
        { echo "object-group fqdn $2"; cat "$JOURNAL.moves"; } | awk '{a[NR] = $0} END {for (i = NR; i > 0; i--) print a[i]}' >> "$JOURNAL"
        snapshot
        ! grep -qx "object-group fqdn $2" "$RUNCFG" || die verification_failed
    fi
    save_router || die config_save_failed
    TXN=0
    fi
    if [ "$1" = delete ]; then
        rm -f "${LISTS_STATE:?}/${2:?}"
        [ ! -f "$LISTS_CONF" ] || { grep -v "^[a-z_]*\.$2=" "$LISTS_CONF" > "$LISTS_CONF.$$" && cat "$LISTS_CONF.$$" > "$LISTS_CONF"; rm -f "$LISTS_CONF.$$"; }
    fi
    done_ok "list $1 $2" changed
}

# list merge SRC DST: two lists of one service (Viva 2026-10-19: «Youtube» and «YouTube»).
# SRC's domains go into DST, then SRC goes away with its route; DST keeps its own route.
op_list_merge() {
    for lm in "$1" "$2"; do printf '%s\n' "$lm" | grep -Eq '^[A-Za-z0-9._-]{1,64}$' || die invalid_group 64; done
    [ "$1" != "$2" ] || die invalid_group 64
    load_profile_base
    for lm in "$1" "$2"; do [ "$lm" != "$ADAPTIVE_GROUP" ] || die invalid_group 64; done
    [ "$1" != "${VWARD_POLICY_GROUP:-}" ] || die invalid_group 64
    ! awk -F '\t' -v g="$1" '$2 == g {f = 1} END {exit f ? 0 : 1}' "$SERVICES_STATE" 2>/dev/null || die service_list 64
    change_lock
    list_dns_inactive "$1"
    list_dns_inactive "$2"
    snapshot
    grep -qx "object-group fqdn $1" "$RUNCFG" && grep -qx "object-group fqdn $2" "$RUNCFG" || die list_not_found
    [ -n "$(group_routes "$1")" ] && [ -n "$(group_routes "$2")" ] || die core_failed
    ( op_backup_create prelist ) >/dev/null || die backup_failed
    core_list merge "$1" "$2"
    case $? in
        0) rm -f "${LISTS_STATE:?}/${1:?}"; done_ok "list merge $1 $2 by=core" changed ;;
        1) done_ok "list merge $1 $2 by=core" unchanged ;;
    esac
    JOURNAL=$(mktemp /tmp/vward-console-list.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    TXN=1
    group_domains "$2" > "$JOURNAL.have"
    group_domains "$1" | awk -v f="$JOURNAL.have" 'BEGIN {while ((getline l < f) > 0) h[l] = 1} !($0 in h)' > "$JOURNAL.doh"
    lm_n=$(grep -c . "$JOURNAL.doh")
    [ $(( $(grep -c . "$JOURNAL.have") + lm_n )) -le "$SERVICE_LIMIT" ] || die list_too_long
    while IFS= read -r d; do
        [ -n "$d" ] || continue
        ndm "object-group fqdn $2 include $d" || die router_rejected
        echo "no object-group fqdn $2 include $d" >> "$JOURNAL"
    done < "$JOURNAL.doh"
    lr=$(group_route "$1"); lr_t=${lr%%"$(printf '\t')"*}; lr_o=${lr#*"$(printf '\t')"}
    [ "$lr_o" != - ] || lr_o=
    awk -v g="$1" '/^object-group fqdn / {cur = $3; next} /^!/ {cur = ""}
        cur == g && ($1 == "include" || $1 == "exclude" || $1 == "description") {sub(/^[ \t]+/, ""); print "object-group fqdn " g " " $0}' "$RUNCFG" > "$JOURNAL.moves"
    if [ -n "$lr_t" ]; then
        ndm "dns-proxy no route object-group $1 $lr_t" || die router_rejected
        echo "dns-proxy route object-group $1 $lr_t${lr_o:+ $lr_o}" >> "$JOURNAL"
    fi
    ndm "no object-group fqdn $1" || die router_rejected
    { echo "object-group fqdn $1"; cat "$JOURNAL.moves"; } | awk '{a[NR] = $0} END {for (i = NR; i > 0; i--) print a[i]}' >> "$JOURNAL"
    snapshot
    ! grep -qx "object-group fqdn $1" "$RUNCFG" || die verification_failed
    while IFS= read -r d; do
        [ -z "$d" ] || group_domains "$2" | grep -qxF "$d" || die verification_failed
    done < "$JOURNAL.doh"
    save_router || die config_save_failed
    TXN=0
    rm -f "${LISTS_STATE:?}/${1:?}" "$JOURNAL.have" "$JOURNAL.doh" "$JOURNAL.moves"
    [ ! -f "$LISTS_CONF" ] || { grep -v "^[a-z_]*\.$1=" "$LISTS_CONF" > "$LISTS_CONF.$$" && cat "$LISTS_CONF.$$" > "$LISTS_CONF"; rm -f "$LISTS_CONF.$$"; }
    done_ok "list merge $1 into $2 domains=$lm_n" changed
}

# ---- Очистка ----
# What VWARD may clean, its own files only: ID|DIR|KEEP|PATTERN (the newest KEEP entries
# stay, so the last copy of every kind is never removed). The owner's backups
# («Резервные копии»), settings and tunnel keys are not here.
BACKUPS_ROOT=${VWARD_BACKUPS_ROOT:-/opt/var/backups/vward}
LOG_ROOT=${VWARD_LOG_ROOT:-/opt/var/log}
cleanup_groups() {
    cat <<CG
archive|$LOG_ROOT/vward/archive|0|*.gz
diagnostics|$LOG_ROOT/vward/diagnostics|0|*
forensics|$BACKUPS_ROOT/forensics|1|*
legacy|$BACKUPS_ROOT/legacy-scripts|0|*
packages|$BACKUPS_ROOT/ext-update|1|*
settings|$BACKUP_DIR|1|*
ads|$BACKUPS_ROOT/ads-privacy-guard|1|publish-*
ads|$BACKUPS_ROOT/ads-privacy-guard/manual|1|*
ads|$BACKUPS_ROOT/ads-privacy-guard/settings|1|*
ads|$BACKUPS_ROOT/ads-privacy-guard/source-settings|1|*
CG
}
# cleanup_old DIR KEEP PATTERN: the entries that may go, oldest last.
cleanup_old() {
    [ -d "$1" ] || return 0
    ( cd "$1" && ls -1td -- $3 2>/dev/null ) | tail -n +$(($2 + 1)) | grep -v '/'
}
op_cleanup() {
    case "$1" in sizes|all|archive|diagnostics|forensics|legacy|packages|settings|ads) ;; *) die invalid_value 64 ;; esac
    if [ "$1" = sizes ]; then
        cleanup_groups | while IFS='|' read -r cg_id cg_dir cg_keep cg_pat; do
            cleanup_old "$cg_dir" "$cg_keep" "$cg_pat" | while IFS= read -r cg_n; do
                du -sk "$cg_dir/$cg_n" 2>/dev/null | awk -v id="$cg_id" '{print id, $1}'
            done
        done | awk '{s[$1] += $2} END {for (k in s) printf "size=%s:%d\n", k, s[k]}'
        # The live journals: shown, compressed by «Сжать журналы», never deleted here.
        printf 'size=journals:%s\n' "$(ls -ln "$LOG_ROOT"/vward-*.log "$LOG_ROOT"/vward/*.log 2>/dev/null | awk '{s += $5} END {printf "%d", s / 1024}')"
        printf 'result=unchanged\n'; exit 0
    fi
    cl_n=0 cl_list=$(cleanup_groups)
    set -f
    while IFS='|' read -r cg_id cg_dir cg_keep cg_pat; do
        [ "$1" = all ] || [ "$1" = "$cg_id" ] || continue
        set +f; cg_old=$(cleanup_old "$cg_dir" "$cg_keep" "$cg_pat"); set -f
        for cg_n in $cg_old; do
            rm -rf "${cg_dir:?}/${cg_n:?}" && cl_n=$((cl_n + 1))
        done
    done <<CL
$cl_list
CL
    set +f
    [ "$cl_n" -gt 0 ] || done_ok "cleanup $1" unchanged
    done_ok "cleanup $1 removed=$cl_n" changed
}

# ---- Сброс настроек ----
# reset settings: the switches and parameters as after installation (a copy of the settings
# first); tunnels, lists, subnets, routes, the update channel and the Panel's login stay.
op_reset() {
    [ "$1" = settings ] || die invalid_value 64
    ( op_backup_create prereset ) >/dev/null || die backup_failed
    rs_route=
    [ ! -e "$COMPONENT_STATE/route-engine.disabled" ] || rs_route=1
    rm -f "$TUNNEL_GUARD_FLAG" "$TUNNEL_FALLBACK_FLAG" "$TUNNEL_RETURN_FLAG" "$WAN_GUARD_FLAG" "$ADAPTIVE_FLAG" "$ADAPTIVE_PER_DOMAIN" "$ADAPTIVE_ADS_FLAG" "$ADAPTIVE_ADS_ON" \
        "$ETC/agents.conf" "$TUNNEL_AUTO_CONF" "$JOURNAL_CONF" "$COMPONENT_STATE"/*.disabled 2>/dev/null
    [ ! -f "$LISTS_CONF" ] || set_kv "$LISTS_CONF" smartdns_guard 1 0644 || true
    [ ! -f "$EXT_CONF" ] || { set_kv "$EXT_CONF" AGH_AUTO 0 0600; set_kv "$EXT_CONF" ENTWARE_AUTO 0 0600; } || true
    [ -z "$rs_route" ] || [ ! -x "$ROUTE_ENGINE_INIT" ] || "$ROUTE_ENGINE_INIT" start </dev/null >/dev/null 2>&1 || true
    mkdir -p "$ROUTE_STATE" 2>/dev/null && echo 0 > "$REFRESH_TS" 2>/dev/null
    done_ok "reset settings" changed
}
op_backup_restore() {
    # backup-restore NAME: VWARD files back as they were in the snapshot.
    snapshot_name_ok "$1" || die invalid_backup 64
    br_file="$SNAPSHOT_DIR/$1"
    [ -f "$br_file" ] && [ ! -L "$br_file" ] || die unknown_backup 64
    br_stage=$(mktemp -d /tmp/vward-restore.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    tar -xzf "$br_file" -C "$br_stage" 2>/dev/null || { rm -rf "${br_stage:?}"; die backup_damaged; }
    [ -d "$br_stage/etc" ] && [ -f "$br_stage/backup.meta" ] || { rm -rf "${br_stage:?}"; die backup_damaged; }
    # Nothing outside the snapshot's etc/ and state/ is taken; no links.
    if find "$br_stage" -type l | grep -q .; then rm -rf "${br_stage:?}"; die backup_damaged; fi
    # The current state first, so the restore itself can be undone.
    ( op_backup_create prerestore ) >/dev/null || { rm -rf "${br_stage:?}"; die backup_failed; }
    # The update key stays the installed one: a snapshot must not change who signs updates.
    rm -f "$br_stage/etc/update-public.pem"
    ( cd "$br_stage/etc" && tar -cf - . ) | ( cd "$ETC" && tar -xf - ) || { rm -rf "${br_stage:?}"; die restore_failed; }
    if [ -f "$br_stage/state/adaptive-persist.txt" ]; then
        mkdir -p "$ROUTE_STATE" && cp "$br_stage/state/adaptive-persist.txt" "$PERSIST" || { rm -rf "${br_stage:?}"; die restore_failed; }
    fi
    rm -rf "${br_stage:?}"
    invalidate_device_map
    mkdir -p "$ROUTE_STATE" 2>/dev/null && echo 0 > "$REFRESH_TS" 2>/dev/null
    done_ok "backup-restore $1" changed
}

# ---------- Wi-Fi clients: name and internet access ----------
#
# wifi-host MAC name @FILE      the device's name in Keenetic ("known host"),
#                               which also registers it; the name comes from a
#                               file so it may hold spaces and Cyrillic.
# wifi-host MAC access permit|deny   internet access of the device.
op_wifi_host() {
    wh_mac=$(printf '%s' "$1" | tr 'A-F' 'a-f')
    printf '%s\n' "$wh_mac" | grep -Eq '^([0-9a-f]{2}:){5}[0-9a-f]{2}$' || die invalid_mac 64
    change_lock
    snapshot
    case "$2" in
        name)
            case "$3" in @/*) wh_name=$(cat "${3#@}" 2>/dev/null); rm -f "${3#@}" ;; *) die invalid_value 64 ;; esac
            case "$wh_name" in ''|*'"'*|*"$(printf '\134')"*) die invalid_name 64 ;; esac
            [ "${#wh_name}" -le 64 ] || die invalid_name 64
            if awk -v m="$wh_mac" -v n="$wh_name" '$1 == "known" && $2 == "host" && tolower($NF) == m {l = $0; sub(/^known host "?/, "", l); sub(/"? [^ ]+$/, "", l); if (l == n) f = 1} END {exit f ? 0 : 1}' "$RUNCFG"; then
                done_ok "wifi-host $wh_mac name" unchanged
            fi
            ndm "known host \"$wh_name\" $wh_mac" || die router_rejected
            snapshot
            awk -v m="$wh_mac" '$1 == "known" && $2 == "host" && tolower($NF) == m {f = 1} END {exit f ? 0 : 1}' "$RUNCFG" || die verification_failed ;;
        access)
            case "$3" in permit|deny) ;; *) die invalid_value 64 ;; esac
            wh_now=$(awk -v m="$wh_mac" '$1 == "host" && tolower($2) == m && ($3 == "permit" || $3 == "deny") {print $3}' "$RUNCFG" | tail -n 1)
            [ "$wh_now" != "$3" ] || done_ok "wifi-host $wh_mac access $3" unchanged
            ndm "ip hotspot host $wh_mac $3" || die router_rejected
            snapshot
            [ "$(awk -v m="$wh_mac" '$1 == "host" && tolower($2) == m && ($3 == "permit" || $3 == "deny") {print $3}' "$RUNCFG" | tail -n 1)" = "$3" ] || die verification_failed ;;
        *) die invalid_setting 64 ;;
    esac
    save_router || die config_save_failed
    done_ok "wifi-host $wh_mac $2" changed
}

# Additional DoH endpoints, separate from the pre-existing single-server file.
# Full addresses (which may contain tokens) never leave stdin or private files.
DOH_CATALOG="$ETC/doh-catalog.private"
dcat_url_ok() {
    LC_ALL=C awk '
        length($0) > 480 || $0 !~ /^https:\/\/[A-Za-z0-9.-]+(:[0-9]+)?(\/[A-Za-z0-9._~\/-]*)?$/ {exit 1}
        {u=substr($0,9); sub(/\/.*/, "", u); n=split(u, hp, ":");
         if(n>1 && (length(hp[2])>5 || hp[2]+0<1 || hp[2]+0>65535)) exit 1;
         if(length(hp[1])>253) exit 1;
         l=split(hp[1], h, "."); if(l<2) exit 1;
         for(i=1;i<=l;i++) if(length(h[i])>63 || h[i]!~/^[A-Za-z0-9]([A-Za-z0-9-]*[A-Za-z0-9])?$/) exit 1;
         ok=1} END{if(!ok) exit 1}'
}

dcat_host() {
    LC_ALL=C awk '{u=substr($0,9); sub(/[\/:].*/, "", u); print tolower(u)}'
}

# Keys for comparing addresses only. The original, case-sensitive path is
# preserved. HTTPS host case, default port and absent path are equivalent.
dcat_keys() {
    LC_ALL=C awk '{if (!$0) {print "";next}
        if ($0 !~ /^https:\/\//) {print $0;next}
        rest=substr($0,9); slash=index(rest,"/"); host=(slash?substr(rest,1,slash-1):rest)
        n=split(host,h,":"); port=(n>1 && h[2]+0!=443 ? ":" (h[2]+0) : "")
        print tolower(h[1]) port (slash?substr(rest,slash):"/")}'
}

dcat_load() {
    DC_REV=0; DC_RAW=
    if [ -e "$DOH_CATALOG" ] || [ -L "$DOH_CATALOG" ]; then
        [ ! -L "$DOH_CATALOG" ] && [ -f "$DOH_CATALOG" ] && [ -O "$DOH_CATALOG" ] || return 1
        [ "$(LC_ALL=C ls -ld "$DOH_CATALOG" | cut -c1-10)" = '-rw-------' ] || return 1
        DC_RAW=$(head -c 32769 "$DOH_CATALOG") || return 1
        [ "${#DC_RAW}" -le 32768 ] || return 1
        DC_REV=$(printf '%s\n' "$DC_RAW" | LC_ALL=C awk -F '\t' '
            NR==1 {if(NF!=2 || $1!="VWARD_DOH_CATALOG_V1" || $2!~/^[1-9][0-9]*$/ || length($2)>8) bad=1; v=$2; next}
            NF!=2 || NR>33 || $1!~/^s[1-9][0-9]*$/ || length($1)>9 || substr($1,2)+0>v+0 ||
            id[$1]++ || url[$2]++ || $2!~/^https:\/\/[A-Za-z0-9.-]+(:[0-9]+)?(\/[A-Za-z0-9._~\/-]*)?$/ {bad=1}
            END{if(bad || !v) exit 1; print v}') || return 1
    fi
    DC_LEGACY=
    if [ -e "$SMARTDNS_CONF" ] || [ -L "$SMARTDNS_CONF" ]; then
        [ ! -L "$SMARTDNS_CONF" ] && [ -f "$SMARTDNS_CONF" ] && [ -O "$SMARTDNS_CONF" ] || return 1
        [ "$(wc -c < "$SMARTDNS_CONF")" -le 16384 ] || return 1
        DC_LEGACY=$(awk -F= '$1=="SMARTDNS_URL" {n++; u=substr($0, index($0,"=")+1)} END {if(n>1) exit 1; if(n==1) print u}' "$SMARTDNS_CONF") || return 1
        if [ -n "$DC_LEGACY" ] && ! printf '%s\n' "$DC_LEGACY" | dcat_url_ok; then return 1; fi
    fi
    return 0
}

dcat_show() {
    dcat_load || { printf '%s\n' '{"ok":false,"error":"doh_catalog_unverified"}'; return; }
    {
        [ -z "$DC_LEGACY" ] || printf 'legacy\t%s\n' "$(printf '%s\n' "$DC_LEGACY" | dcat_host)"
        [ -z "$DC_RAW" ] || printf '%s\n' "$DC_RAW" | LC_ALL=C awk -F '\t' 'NR>1 {u=substr($2,9); sub(/[\/:].*/, "", u); print $1 "\t" tolower(u)}'
    } | "$JQ" -Rnc --argjson rev "$DC_REV" '{ok:true,revision:$rev,servers:[inputs|split("\t")|{id:.[0],host:.[1],legacy:(.[0]=="legacy")}]}'
}

# Explicit desired assignments only. Kept apart from every native, legacy and
# lab policy: no router command consumes this file. No pre-DoH route can be
# inferred from a service card, a DNS answer or a fallback choice.
DOH_INTENTS="$ETC/doh-service-intents.private"
dint_raw() {
    DI_GEN=0; DI_RAW=
    if [ -e "$DOH_INTENTS" ] || [ -L "$DOH_INTENTS" ]; then
        [ -f "$DOH_INTENTS" ] && [ ! -L "$DOH_INTENTS" ] && [ -O "$DOH_INTENTS" ] || return 1
        [ "$(LC_ALL=C ls -ld "$DOH_INTENTS" | cut -c1-10)" = '-rw-------' ] || return 1
        di_len=$(wc -c < "$DOH_INTENTS") || return 1
        [ "$di_len" -le 49152 ] && [ "$di_len" -gt 0 ] || return 1
        DI_RAW=$(cat "$DOH_INTENTS") || return 1
        # Reject embedded NUL or stranded/trailing bytes swallowed by a shell variable.
        [ "$(printf '%s\n' "$DI_RAW" | wc -c)" -eq "$di_len" ] || return 1
        DI_GEN=$(printf '%s\n' "$DI_RAW" | LC_ALL=C awk -F '\t' '
          NR==1{if(NF!=2||$1!="VWARD_DOH_INTENT_V1"||$2!~/^[1-9][0-9]*$/||length($2)>8)bad=1; g=$2;next}
          NF!=3||NR>513||length($1)>63||$1!~/^[a-z0-9][a-z0-9.@_-]*$/||seen[$1]++||
          length($2)>9||$2!~/^s[1-9][0-9]*$/||$3!~/^(auto|vpn|isp|wait)$/{bad=1}
          END{if(bad||!g)exit 1;print g}') || return 1
    fi
}
dint_context() {
    dint_raw || return 1
    dcat_load || return 1
    DI_CAT=$(services_catalog) || return 1
    DI_F=$(sha256sum < "$DI_CAT") || return 1
    DI_TOKEN=$(printf '%s\n' 'VWARD_DOH_INTENT_CAS_V1' "$DI_RAW" "$DC_RAW" "$DI_F" | sha256sum | cut -d' ' -f1)
    [ "${#DI_TOKEN}" = 64 ] || return 1
}
dint_show() {
    # Never publish URLs, raw files, client-proof guesses, or coverage claims.
    di_redacted=$(printf '%s\n' "$DC_RAW" | LC_ALL=C awk -F '\t' 'NR>1{h=substr($2,9);sub(/[\/:].*/,"",h); print $1 "\t" tolower(h)}')
    "$JQ" -c --arg raw "$DI_RAW" --arg red "$di_redacted" --arg receipt "$DI_TOKEN" --argjson gen "$DI_GEN" --argjson rev "$DC_REV" '
      .services as $sv |
      ($red|split("\n")|map(split("\t")|select(length==2)|{id:.[0],host:.[1]})) as $eps |
      ($raw|split("\n")|map(split("\t")|select(length==3)|{key:.[0],value:{server:.[1],mode:.[2]}})|from_entries) as $b |
      (reduce $sv[] as $s ({}; reduce ($s.domains[]|ascii_downcase) as $h (.; .[$h]=
          (if .[$h]==null or .[$h]==$s.id then $s.id else "" end)))) as $ownership |
      {ok:true,scope:"product_intent_only",active:false,client_path_verified:false,fallback_applied:false,
       generation:$gen,catalog_revision:$rev,token:$receipt,endpoints:$eps,services:[$sv[].id],
       bindings:$b,domains:([$sv[]|select($b[.id]!=null)|. as $s|
         {key:.id,value:[.domains[]|ascii_downcase|select($ownership[.]==$s.id)]}]|from_entries)}
    ' "$DI_CAT"
}
dint_op() {
    [ "$1" = show ] || change_lock
    dint_context || die doh_intent_unverified 75
    if [ "$1" = show ]; then dint_show;return;fi
    # Mutations share the ordinary settings edit lock with dcat_edit and
    # services-refresh. Catalog revision and actual endpoint bytes are in CAS.
    IFS= read -r di_packet || die invalid_value 64
    ! IFS= read -r more_input || die invalid_value 64
    di_rev=${di_packet%%:*}; di_token=${di_packet#*:}
    [ "$di_rev" = "$DC_REV" ] && [ "$di_token" = "$DI_TOKEN" ] || die stale_doh_intent 75
    di_id=$2; di_ep=$3; di_mode=$4
    case "$di_id" in ''|[!a-z0-9]*|*[!a-z0-9.@_-]*) die invalid_value 64;; esac
    [ "${#di_id}" -le 63 ] || die invalid_value 64
    case "$1" in
      bind)
        case "$di_mode" in auto|vpn|isp|wait) ;; *) die invalid_value 64;; esac
        "$JQ" -e --arg id "$di_id" '[.services[]|select(.id==$id)]|length==1' "$DI_CAT" >/dev/null || die unknown_service 64
        printf '%s\n' "$DC_RAW" | awk -F '\t' -v i="$di_ep" 'NR>1 && $1==i{n++}END{exit n!=1}' || die unknown_doh_server 64
        ;;
      clear) [ -z "$di_ep$di_mode" ] || die invalid_value 64 ;;
      *) die invalid_operation 64 ;;
    esac
    di_current=$(printf '%s\n' "$DI_RAW" | awk -F '\t' -v i="$di_id" 'NR>1 && $1==i {print $2 ":" $3}')
    if { [ "$1" = clear ] && [ -z "$di_current" ]; } || { [ "$1" = bind ] && [ "$di_current" = "$di_ep:$di_mode" ]; }; then
        dint_show;return
    fi
    di_next=$((DI_GEN+1)); [ "$di_next" -le 99999999 ] || die doh_intent_full
    di_body=$({ printf 'VWARD_DOH_INTENT_V1\t%s\n' "$di_next"
        printf '%s\n' "$DI_RAW" | awk -F '\t' -v id="$di_id" 'NR>1 && $1!=id {print}'
        [ "$1" != bind ] || printf '%s\t%s\t%s\n' "$di_id" "$di_ep" "$di_mode"
    })
    [ "$(printf '%s\n' "$di_body" | wc -l)" -le 513 ] || die doh_intent_full
    new_tmp "$DOH_INTENTS" || die write_failed
    printf '%s\n' "$di_body" > "$TMPFILE" && install_tmp "$DOH_INTENTS" 0600 || die write_failed
    dint_context && [ "$DI_RAW" = "$di_body" ] || die doh_intent_unverified 75
    audit "doh-intent $1 pending"; dint_show
}

# Catalog settings do not activate or remove route rules. For active endpoints,
# refuse edit/delete until a separate verified binding migration exists.
dcat_edit() {
    dc_op=$1 dc_expected=$2 dc_id=$3 dc_new= dc_old=
    case "$dc_op" in add|edit|remove) ;; *) die invalid_operation 64 ;; esac
    case "$dc_expected" in ''|*[!0-9]*) die invalid_value 64 ;; esac
    case "$dc_op:$dc_id" in
        add:) ;;
        edit:s*|remove:s*)
            printf '%s\n' "$dc_id" | grep -Eq '^s[1-9][0-9]{0,7}$' || die invalid_value 64 ;;
        *) die invalid_value 64 ;;
    esac
    case "$dc_op" in
        add|edit)
            IFS= read -r dc_new || die invalid_value 64
            ! IFS= read -r dc_more || die invalid_value 64
            printf '%s\n' "$dc_new" | dcat_url_ok || die invalid_value 64 ;;
    esac
    change_lock
    dcat_load || die doh_catalog_unverified
    [ "$dc_expected" = "$DC_REV" ] || die stale_doh_catalog 75
    [ "$DC_REV" -lt 99999999 ] || die doh_catalog_full
    if [ "$dc_op" = add ]; then
        [ "$(printf '%s\n' "$DC_RAW" | awk 'END {print NR-1}')" -lt 32 ] || die doh_catalog_full
    else
        dc_old=$(printf '%s\n' "$DC_RAW" | awk -F '\t' -v i="$dc_id" '$1==i {print $2; exit}')
        [ -n "$dc_old" ] || die unknown_doh_server 64
        [ "$dc_new" != "$dc_old" ] || done_ok "doh-catalog edit" unchanged
        # A complete, independently read DNS section is required. Neither a
        # short/unknown configuration nor legacy external storage authorizes
        # a change when absence from active bindings cannot be demonstrated.
        dint_raw || die doh_intent_unverified 75
        if printf '%s\n' "$DI_RAW" | awk -F '\t' -v id="$dc_id" 'NR>1&&$2==id{found=1}END{exit !found}'; then die doh_server_in_use; fi
        snapshot
        awk '
            /^dns-proxy$/ {n++; active=1; next}
            /^!/ {if(active) ended++; active=0}
            /^[^ \t!]/ {if(active) bad=1}
            END {exit bad || n!=1 || ended!=1}' "$RUNCFG" || die doh_usage_unverified
        if {
            printf '%s\n' "$dc_old" "$DC_LEGACY"
            doh_lines | awk '{print $3}'
        } | dcat_keys | awk 'NR==1 {match_url=$0; next} $0==match_url {found=1} END {exit !found}'; then die doh_server_in_use; fi
        [ ! -e "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" ] || die doh_usage_unverified
    fi
    if [ -n "$dc_new" ]; then
        if { printf '%s\n' "$dc_new" "$DC_LEGACY"; printf '%s\n' "$DC_RAW" | awk -F '\t' -v i="$dc_id" 'NR>1 && $1!=i {print $2}'; } |
            dcat_keys | awk 'NR==1 {match_url=$0; next} $0==match_url {found=1} END {exit !found}'; then die doh_server_duplicate 64; fi
    fi
    dc_next=$((DC_REV + 1))
    new_tmp "$DOH_CATALOG" || die write_failed
    {
        printf 'VWARD_DOH_CATALOG_V1\t%s\n' "$dc_next"
        printf '%s\n' "$DC_RAW" | awk -F '\t' -v i="$dc_id" 'NR>1 && $1!=i {print}'
        case "$dc_op" in add) printf 's%s\t%s\n' "$dc_next" "$dc_new" ;; edit) printf '%s\t%s\n' "$dc_id" "$dc_new" ;; esac
    } > "$TMPFILE" || die write_failed
    install_tmp "$DOH_CATALOG" 0600 || die write_failed
    dcat_load && [ "$DC_REV" = "$dc_next" ] || die doh_catalog_unverified
    done_ok "doh-catalog $dc_op" changed
}

# smartdns-domain add|remove DOMAIN: the domain resolved by Smart DNS in AdGuard Home,
# through the upstream already serving most Smart DNS domains (Aeternia and the like);
# remove takes it and its subdomains out of both stores in one transaction.
# Smart DNS without AdGuard Home (fix.30): the owner's own DoH server (smartdns-server), else the
# server already used by Keenetic's own Smart DNS lines; a line per domain in Keenetic, which
# holds at most 8 of them.
SMARTDNS_CONF=${VWARD_SMARTDNS_CONF:-$ETC/smartdns.conf}
SMARTDNS_KEENETIC_MAX=8
# The owner's switch «Smart DNS» (owner 08.11, off by default): «1» in smartdns.switch.
# Off: no Smart DNS row is written (Keenetic's dns-proxy, AdGuard Home), «DNS» modes are refused;
# removals of VWARD's own rows stay possible.
SMARTDNS_SWITCH=${VWARD_SMARTDNS_SWITCH:-$ETC/smartdns.switch}
smartdns_on() { so_v=; read -r so_v 2>/dev/null < "$SMARTDNS_SWITCH" || :; [ "$so_v" = 1 ]; }
smartdns_need_on() { smartdns_on || die smartdns_off 75; }
smartdns_url() {
    su=$(awk -F= '$1 == "SMARTDNS_URL" {print substr($0, index($0, "=") + 1); exit}' "$SMARTDNS_CONF" 2>/dev/null)
    [ -n "$su" ] || su=$(doh_lines | awk '$(NF-1) == "domain" {n[$3]++} END {for (u in n) if (n[u] > m) {m = n[u]; b = u}; print b}')
    [ -n "$su" ] && printf '%s\n' "$su"
}
# keenetic_smartdns add|remove DOMAIN
keenetic_smartdns() {
    load_profile_base
    change_lock
    snapshot
    ks_have=$(doh_lines | awk -v d="$2" '$(NF-1) == "domain" && tolower($NF) == d')
    if [ "$1" = add ]; then
        smartdns_need_on
        ks_url=$(smartdns_url) || die smartdns_not_configured
        # fix.35.5 (A4): «unchanged» only when the domain already goes to this very server; a line
        # to another server is not rewritten unasked, and it is not reported as done either.
        if [ -n "$ks_have" ]; then
            ks_tmp=$(umask 077; mktemp /tmp/vward-console-ksurl.XXXXXX 2>/dev/null) || die temporary_file_unavailable
            printf '%s\n' "$ks_url" > "$ks_tmp" || die write_failed
            if printf '%s\n' "$ks_have" | awk 'FILENAME == ARGV[1] {u = $0; next} $3 != u {bad = 1} END {exit bad}' "$ks_tmp" -; then
                rm -f "$ks_tmp"
            else
                rm -f "$ks_tmp"; die smartdns_domain_other_server
            fi
            done_ok "smartdns-domain add $2 keenetic" unchanged
        fi
        ks_used=$(doh_lines | awk '$(NF-1) == "domain"' | grep -c .)
        [ "$ks_used" -lt "$SMARTDNS_KEENETIC_MAX" ] || { RELAY_REASON="used $ks_used of $SMARTDNS_KEENETIC_MAX"; die smartdns_keenetic_full; }
        # The form of the lines already there for this server, else the documented one.
        ks_src=same-server
        ks_tpl=$(doh_lines | awk -v u="$ks_url" '$3 == u && $(NF-1) == "domain" {NF -= 1; print; exit}')
        # Another server's lines show the form this router takes («dnsm on ISP»).
        [ -n "$ks_tpl" ] || { ks_src=other-server; ks_tpl=$(doh_lines | awk -v u="$ks_url" '$(NF-1) == "domain" {$3 = u; NF -= 1; print; exit}'); }
        [ -n "$ks_tpl" ] || { ks_src=default; ks_tpl="https upstream $ks_url dnsm on $(wan_route_target) domain"; }
        # Keenetic refused a form (fix.33: the default one, with 0 of 8 used, Viva 2026-10-19):
        # the shorter forms in turn; each refusal goes to the journal with Keenetic's answer.
        ks_line=
        for ks_try in "$ks_tpl $2" "https upstream $ks_url dnsm domain $2" "https upstream $ks_url domain $2"; do
            if ndm "dns-proxy $ks_try"; then ks_line=$ks_try; break; fi
            audit "smartdns-domain add $2 keenetic refused form=$(printf '%s' "$ks_try" | sed 's#\(https://[^/ ]*\)/[^ ]*#\1/…#g') used=$ks_used/$SMARTDNS_KEENETIC_MAX source=$ks_src: ${NDM_REPLY:-no answer}"
            # No «dns-proxy https» at all: Keenetic's DNS-over-HTTPS component is not installed
            # (Viva 2026-10-21) - no other form helps, the owner is told what to install.
            case "$NDM_REPLY" in *"no such command: https"*) RELAY_REASON="no dns-proxy https"; die smartdns_doh_component ;; esac
        done
        [ -n "$ks_line" ] || die router_rejected
        snapshot
        doh_present "$ks_line" || die verification_failed
        audit "smartdns-domain add $2 keenetic accepted form=$(printf '%s' "$ks_line" | sed 's#\(https://[^/ ]*\)/[^ ]*#\1/…#g') used=$((ks_used + 1))/$SMARTDNS_KEENETIC_MAX source=$ks_src"
    else
        [ -n "$ks_have" ] || return 0
        printf '%s\n' "$ks_have" | while IFS= read -r ks_line; do
            doh_remove "$ks_line" || exit 1
        done || die router_rejected
    fi
    save_router || die config_save_failed
}
# smartdns-store auto|keenetic|agh: where new Smart DNS domains go (fix.32) - the owner's
# choice; auto: AdGuard Home while it works, else Keenetic.
smartdns_store() {
    ss_v=$(awk -F= '$1 == "SMARTDNS_STORE" {print $2; exit}' "$SMARTDNS_CONF" 2>/dev/null)
    case "$ss_v" in keenetic|agh) echo "$ss_v" ;; *) echo auto ;; esac
}
# Saved future-write preference only. Its value is never proof of current
# DNS or route state, and an unreadable local file is not a default choice.
smartdns_store_verified() (
    if [ ! -e "$SMARTDNS_CONF" ] && [ ! -L "$SMARTDNS_CONF" ]; then echo auto; exit 0; fi
    [ -f "$SMARTDNS_CONF" ] && [ ! -L "$SMARTDNS_CONF" ] && [ -O "$SMARTDNS_CONF" ] || exit 1
    LC_ALL=C ls -ld "$SMARTDNS_CONF" 2>/dev/null |
        awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}' || exit 1
    bytes=$(wc -c < "$SMARTDNS_CONF") || exit 1
    [ "$bytes" -le 8192 ] || exit 1
    awk -F= '
        $1=="SMARTDNS_STORE" {
            if (++n>1 || NF!=2 || $2 !~ /^(auto|keenetic|agh)$/) bad=1
            v=$2
        }
        END {if (bad) exit 1; print n ? v : "auto"}
    ' "$SMARTDNS_CONF"
)
smartdns_store_show() {
    local_store=$(smartdns_store_verified) || { echo "error=verification_failed"; return 1; }
    printf 'store=%s\n' "$local_store"
}
op_smartdns_store() {
    case "$1" in auto|keenetic|agh) ;; *) die invalid_value 64 ;; esac
    ss_saved=$(smartdns_store_verified) || die verification_failed
    if [ "$ss_saved" = "$1" ]; then
        printf 'store=%s\n' "$ss_saved"
        done_ok "smartdns-store $1" unchanged
    fi
    # This selection never moves existing bindings or sets a live resolver.
    new_tmp "$SMARTDNS_CONF" || die write_failed
    { grep -v '^SMARTDNS_STORE=' "$SMARTDNS_CONF" 2>/dev/null; [ "$1" = auto ] || printf 'SMARTDNS_STORE=%s\n' "$1"; } > "$TMPFILE" || die write_failed
    if [ -s "$TMPFILE" ]; then install_tmp "$SMARTDNS_CONF" 0600 || die write_failed; else rm -f "$SMARTDNS_CONF" || die write_failed; fi
    ss_saved=$(smartdns_store_verified) || die verification_failed
    [ "$ss_saved" = "$1" ] || die verification_failed
    printf 'store=%s\n' "$ss_saved"
    done_ok "smartdns-store $1" changed
}
smartdns_effective_store() {
    ses=$(smartdns_store)
    if [ "$ses" = auto ]; then
        ses=keenetic
        ses_cap=$(vward_smartdns_storage)
        [ "$(printf '%s\n' "$ses_cap" | cut -f3)" != 1 ] || ses=agh
    fi
    printf '%s\n' "$ses"
}
smartdns_write_url() {
    swu=$(awk -F= '$1=="SMARTDNS_URL" {print substr($0,index($0,"=")+1); exit}' "$SMARTDNS_CONF" 2>/dev/null)
    if [ -z "$swu" ]; then
        if [ "$(smartdns_effective_store)" = agh ]; then
            swu=$(vward_agh_smartdns_urls | sort | uniq -c | sort -rn | awk 'NR==1 {print $2}')
        else swu=$(smartdns_url); fi
    fi
    [ -n "$swu" ] && printf '%s\n' "$swu"
}
smartdns_existing_urls() {
    { doh_lines | awk -v d="$1" '$(NF-1)=="domain" && tolower($NF)==d {print $3}'
      agh_domain_urls "$1"; } | sort -u
}
op_smartdns_domain() {
    case "$1" in add|remove) ;; *) die invalid_operation 64 ;; esac
    valid_domain "$2" || die invalid_domain 64
    load_profile_base
    JOURNAL=$(umask 077; mktemp /tmp/vward-console-smartdns.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    if [ "$1" = add ]; then
        smartdns_need_on
        snapshot
        sd_u=$(smartdns_write_url) || die smartdns_not_configured
        sd_existing=$(smartdns_existing_urls "$2") || die config_unavailable
        [ -z "$sd_existing" ] || [ "$sd_existing" = "$sd_u" ] || die smartdns_domain_other_server
        if [ -n "$sd_existing" ]; then
            if [ -n "$(doh_lines | awk -v d="$2" '$(NF-1)=="domain" && tolower($NF)==d')" ]; then
                keenetic_smartdns add "$2"
                done_ok "smartdns-domain add $2 existing keenetic" unchanged
            fi
            printf '%s\t%s\n' "$2" "$sd_u" > "$JOURNAL.agh" || die write_failed
            agh_control smartdns-check "$JOURNAL.agh" && done_ok "smartdns-domain add $2 existing agh" unchanged
            [ "$AGH_ERR" = smartdns_binding_missing ] || die "$AGH_ERR"
        fi
    fi
    if [ "$1" = add ] && [ "$(smartdns_effective_store)" = keenetic ]; then
        keenetic_smartdns add "$2"
        done_ok "smartdns-domain add $2 keenetic" changed
    fi
    if [ "$1" = add ]; then
        # New binding only. Existing bindings keep their actual store; changing
        # the future-write preference is not a migration or a second binding.
        printf '%s\t%s\n' "$2" "$sd_u" > "$JOURNAL.agh" || die write_failed
        agh_recovery_reserve put
        printf 'AGH-UNCERTAIN %s\n' "$SD_RECOVERY_DIR" >> "$JOURNAL" || die write_failed
        TXN=1
        VWARD_AGH_RECOVERY_DIR=$SD_RECOVERY_DIR; export VWARD_AGH_RECOVERY_DIR
        if agh_control smartdns-put "$JOURNAL.agh"; then
            unset VWARD_AGH_RECOVERY_DIR
            TXN=0
            if printf '%s\n' "$AGH_OUT" | grep -qx CHANGED=0; then done_ok "smartdns-domain add $2" unchanged; fi
            done_ok "smartdns-domain add $2" changed
        fi
        unset VWARD_AGH_RECOVERY_DIR
        # This executor records both images BEFORE a POST. With neither image,
        # refusal happened before its first write; otherwise retain uncertainty.
        if [ ! -e "$SD_RECOVERY_DIR/dns.before.json" ] && [ ! -e "$SD_RECOVERY_DIR/dns.planned.json" ]; then
            rm -rf "${SD_RECOVERY_DIR:?}"; SD_RECOVERY_DIR=; TXN=0; : > "$JOURNAL"
        else die "$AGH_ERR"; fi
        # The owner keeps Smart DNS in AdGuard Home: no quiet move to Keenetic.
        [ "$(smartdns_store)" != agh ] || die "$AGH_ERR"
        # No AdGuard Home, or one not connected to VWARD: Keenetic itself. One connected but not
        # set up for Smart DNS says so (the owner chose to keep Smart DNS there).
        case "$AGH_ERR" in smartdns_agh_unavailable|adguard_unavailable|adguard_auth_required) ;; *) die "$AGH_ERR" ;; esac
        keenetic_smartdns add "$2"
        done_ok "smartdns-domain add $2 keenetic" changed
    fi
    smartdns_take_rows domain "$2"
    if [ "$(awk -F= '$1 == "smartdns_clear_rules" {print $2; exit}' "$LISTS_CONF" 2>/dev/null)" != 0 ]; then
        smartdns_prune_saved domain "$2"
    fi
    TXN=0
    done_ok "smartdns-domain remove $2" "$SD_RESULT"
}

# One transaction for both DNS stores. The server selector is an exact URL read from
# the private configuration; it is never guessed from another server's rules.
smartdns_take_rows() {
    load_profile_base
    change_lock
    snapshot
    umask 077
    [ -n "$JOURNAL" ] || JOURNAL=$(mktemp /tmp/vward-console-smartdns.XXXXXX) || die temporary_file_unavailable
    TXN=1 SD_TRANSACTION=1 SD_RESULT=unchanged
    sd_mode=$1 sd_value=$2
    sd_agh_domains=$(vward_agh_smartdns_domains)
    if [ "$sd_mode" = domain ]; then
        sd_agh_domains=$(printf '%s\n' "$sd_agh_domains" | awk -v v="$sd_value" '
            $0 == v || (length($0) > length(v) && substr($0, length($0)-length(v)) == "." v)')
    fi
    if [ -n "$sd_agh_domains" ]; then
        # Reserve durable private undo storage BEFORE any AGH write. This is
        # outside the settings-backup rotation and is removed after success or
        # confirmed rollback, but survives a lost reply followed by an outage.
        [ ! -L "$BACKUP_DIR-recovery" ] || die backup_failed
        mkdir -p "$BACKUP_DIR-recovery" || die backup_failed
        SD_RECOVERY_DIR=$(umask 077; mktemp -d "$BACKUP_DIR-recovery/smartdns.XXXXXX") || die backup_failed
        sd_agh_pairs="$SD_RECOVERY_DIR/pairs.tsv"
        # The API can apply a POST and then lose the reply. Register undo before it.
        printf 'AGH-RESTORE %s\n' "$sd_agh_pairs" >> "$JOURNAL" || die write_failed
        VWARD_AGH_RECOVERY_DIR=$SD_RECOVERY_DIR; export VWARD_AGH_RECOVERY_DIR
        if [ "$sd_mode" = server ]; then
            agh_control smartdns-take-server "$SMARTDNS_CONF" "$sd_agh_pairs" || die "$AGH_ERR"
        else
            printf '%s\n' "$sd_value" > "$JOURNAL.agh.inc" || die write_failed
            agh_control smartdns-take "$JOURNAL.agh.inc" "$sd_agh_pairs" || die "$AGH_ERR"
        fi
        unset VWARD_AGH_RECOVERY_DIR
        if [ -s "$sd_agh_pairs" ]; then
            SD_RESULT=changed
        fi
    fi
    # Do not put a subscription URL into awk's process arguments.
    sd_domain=; [ "$sd_mode" != domain ] || sd_domain=$sd_value
    doh_lines | awk -v mode="$sd_mode" -v v="$sd_domain" -v conf="$SMARTDNS_CONF" '
        BEGIN {if (mode == "server") {while ((getline line < conf) > 0)
            if (index(line, "SMARTDNS_URL=") == 1) {v=substr(line, 14); break}; close(conf)}}
        $(NF-1) == "domain" {
            d=tolower($NF)
            if ((mode == "server" && $3 == v) || (mode == "domain" &&
                (d == v || (length(d) > length(v) && substr(d, length(d)-length(v)) == "." v)))) print
        }' > "$JOURNAL.doh" || die write_failed
    # One removal by server may take several lines of this operation at once (doh_remove_url).
    DOH_ALLOWED="$JOURNAL.doh"
    while IFS= read -r sd_line; do
        [ -n "$sd_line" ] || continue
        # Record first: a command may change the router even when verification fails.
        printf 'dns-proxy %s\n' "$sd_line" >> "$JOURNAL" || die write_failed
        doh_present "$sd_line" || { SD_RESULT=changed; continue; }
        doh_remove "$sd_line"; sd_rc=$?
        case "$sd_rc" in 0) ;; 2) die doh_remove_unsafe ;; *) die doh_remove_failed ;; esac
        SD_RESULT=changed
    done < "$JOURNAL.doh"
    snapshot
    while IFS= read -r sd_line; do
        [ -z "$sd_line" ] || ! doh_present "$sd_line" || die verification_failed
    done < "$JOURNAL.doh"
    [ "$SD_RESULT" != changed ] || save_router || die config_save_failed
}

# Drop the chosen server's or domain's deferred DNS rows, so a later bypass
# cannot resurrect an explicit removal. No routing state is changed.
# fix.35.5 (A5): the DNS-mode proofs of managed lists (domain-lists.dns/GROUP, «D <line>») name the
# rows that list owns; a removed server's or domain's row is taken out of them in the same journal,
# else the list's next move found its proof row gone and refused (list_dns_reference_only).
smartdns_prune_saved() {
    sd_prune_mode=${1:-server} sd_prune_domain=${2:-}
    sd_saved_n=0
    [ ! -L "$LISTS_STATE.dns" ] || die unsafe_saved_state
    for sd_file in "$LISTS_STATE"/* "$LISTS_STATE.dns"/*; do
        [ -f "$sd_file" ] || continue
        [ ! -L "$sd_file" ] || die unsafe_saved_state
        valid_group "${sd_file##*/}" || continue
        if [ "${sd_file%/*}" = "$LISTS_STATE" ]; then
            grep -q '^route=' "$sd_file"; sd_header_rc=$?
        else
            grep -q '^D ' "$sd_file"; sd_header_rc=$?
        fi
        case "$sd_header_rc" in 0) ;; 1) continue ;; *) die saved_state_read_failed ;; esac
        new_tmp "$sd_file" || die write_failed
        awk -v conf="$SMARTDNS_CONF" -v mode="$sd_prune_mode" -v v="$sd_prune_domain" '
            function selected(d,url) {
                if (mode == "server") return u!="" && url==u
                d=tolower(d)
                return d==v || (length(d)>length(v) && substr(d,length(d)-length(v))=="." v)
            }
            BEGIN {if (mode == "server") {while ((getline line < conf) > 0)
                if (index(line,"SMARTDNS_URL=")==1) {u=substr(line,14); break}; close(conf)}
            }
            /^doh=/ {n=split(substr($0,5),a," ")
                if (a[1]=="https" && a[2]=="upstream" && a[n-1]=="domain" && selected(a[n],a[3])) next}
            /^D / {n=split(substr($0,3),a," ")
                if (a[1]=="https" && a[2]=="upstream" && a[n-1]=="domain" && selected(a[n],a[3])) next}
            /^agh=/ {line=substr($0,5); t=index(line,"\t")
                if (t && selected(substr(line,1,t-1),substr(line,t+1))) next}
            {print}' "$sd_file" > "$TMPFILE" || die write_failed
        if cmp -s "$TMPFILE" "$sd_file"; then
            rm -f "$TMPFILE"; TMPFILE=; continue
        fi
        [ -d "$JOURNAL.saved" ] || mkdir -m 700 "$JOURNAL.saved" || die backup_failed
        sd_saved_n=$((sd_saved_n+1))
        sd_before="$JOURNAL.saved/$sd_saved_n"
        cp -p "$sd_file" "$sd_before" || die backup_failed
        printf 'SD-FILE-RESTORE %s\t%s\n' "$sd_file" "$sd_before" >> "$JOURNAL" || die write_failed
        backup_file "$sd_file" || die backup_failed
        install_tmp "$sd_file" 0600 || die write_failed
        SD_RESULT=changed
    done
}

# smartdns-server set|clear: the owner's own Smart DNS server, a DoH address. It comes on stdin
# (it may hold a personal token). Clear removes its active domain rules from both stores;
# selectors read the address from the private file rather than exposing it in argv.
# clear takes an optional selector on stdin (fix.35.3): empty - the owner's own server
# (SMARTDNS_URL); «host:NAME» - a server the stores still use, chosen by the owner in the Panel;
# an exact https:// address the owner pasted. 02.11.2026: the subscription had ended, the own
# address was already gone while Keenetic and AdGuard Home still held its rows, and clear said
# «unchanged» - an empty own address proves nothing about the rows. A host with several
# addresses (tokens) is not guessed: the owner pastes the exact one.
op_smartdns_server() {
    case "$1" in
        set) IFS= read -r ss_url || die invalid_value 64
             printf '%s\n' "$ss_url" | grep -Eq '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]{0,200})?$' || die invalid_value 64
             change_lock
             new_tmp "$SMARTDNS_CONF" || die write_failed
             { grep -v '^SMARTDNS_URL=' "$SMARTDNS_CONF" 2>/dev/null; printf 'SMARTDNS_URL=%s\n' "$ss_url"; } > "$TMPFILE" || die write_failed
             cmp -s "$TMPFILE" "$SMARTDNS_CONF" && done_ok "smartdns-server set" unchanged
             install_tmp "$SMARTDNS_CONF" 0600 || die write_failed
             done_ok "smartdns-server set" changed ;;
        clear)
             # The owner's own server (smartdns.conf) in both stores, with a Panel report of what was
             # cleared (01.11.2026: the button cleared the address only, Keenetic's lines and the 36
             # AdGuard Home rows stayed on the dead server).
             ss_own=$(awk -F= '$1 == "SMARTDNS_URL" {print substr($0, index($0, "=")+1); exit}' "$SMARTDNS_CONF" 2>/dev/null)
             # The selector comes on stdin only when the caller says it sends one (fix.35.5: a caller
             # with an open, silent stdin - a test runner, a job - waited here for ever).
             ss_sel=; [ "${VWARD_SMARTDNS_SELECTOR:-0}" != 1 ] || IFS= read -r ss_sel || :
             case "$ss_sel" in
                 '') ;;
                 host:*) ss_sel=host:$(printf '%s' "${ss_sel#host:}" | tr 'A-Z' 'a-z')
                         printf '%s\n' "${ss_sel#host:}" | grep -Eq '^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$' || die invalid_value 64 ;;
                 *) printf '%s\n' "$ss_sel" | grep -Eq '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?(/[A-Za-z0-9._~/-]{0,200})?$' || die invalid_value 64 ;;
             esac
             # No own address and no choice: the own server has nothing left; another server is never
             # taken unasked - the Panel lists the servers still in use, each with its own button.
             [ -n "$ss_sel" ] || [ -n "$ss_own" ] || done_ok "smartdns-server clear" unchanged
             ss_conf=$SMARTDNS_CONF
             load_profile_base; snapshot
             # Every server the two stores use, in a private file (addresses may hold tokens).
             SD_TMPCONF=$(umask 077; mktemp /tmp/vward-console-sdconf.XXXXXX) || die temporary_file_unavailable
             { doh_lines | awk '$(NF-1) == "domain" {print $3}'; vward_agh_smartdns_urls; } | sort -u > "$SD_TMPCONF.all" || die write_failed
             # The address to look for: the owner's own one, or the pasted one; a host - its one address.
             ss_want=${ss_sel:-$ss_own}
             ss_old=
             case "$ss_want" in
                 host:*)
                     ss_same=$(SS_H=${ss_want#host:} awk 'function host(u) {sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); return tolower(u)}
                         host($0) == ENVIRON["SS_H"]' "$SD_TMPCONF.all")
                     case "$(printf '%s\n' "$ss_same" | grep -c .)" in
                         0) ;;
                         1) ss_old=$ss_same ;;
                         *) rm -f "$SD_TMPCONF.all"; die smartdns_server_ambiguous ;;
                     esac ;;
                 *)
                     if grep -qxF -- "$ss_want" "$SD_TMPCONF.all"; then
                         ss_old=$ss_want
                     else
                         # The rows use another address of the same server (another token or path, 01.11: the
                         # Panel's button cleared the address only): the same host, and only one such
                         # address - else only the address asked for, as before.
                         ss_same=$(SS_OWN=$ss_want awk 'function host(u) {sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); return tolower(u)}
                             BEGIN {h = host(ENVIRON["SS_OWN"])} host($0) == h' "$SD_TMPCONF.all")
                         if [ "$(printf '%s\n' "$ss_same" | grep -c .)" = 1 ]; then ss_old=$ss_same; else ss_old=$ss_want; fi
                     fi ;;
             esac
             rm -f "$SD_TMPCONF.all"
             # The owner's own address goes only with its own server (no selector, or the same host).
             ss_drop_own=0
             # The «Smart DNS» switch going off keeps the address for a later «on».
             if [ -n "$ss_own" ] && [ "${VWARD_SMARTDNS_KEEP_URL:-0}" != 1 ]; then
                 if [ -z "$ss_sel" ]; then ss_drop_own=1
                 elif [ -n "$ss_old" ] && SS_A=$ss_own SS_B=$ss_old awk 'function host(u) {sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); return tolower(u)}
                         BEGIN {exit !(host(ENVIRON["SS_A"]) == host(ENVIRON["SS_B"]))}'; then ss_drop_own=1
                 elif [ "${ss_sel#host:}" != "$ss_sel" ] && SS_A=$ss_own SS_H=${ss_sel#host:} awk 'function host(u) {sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); return tolower(u)}
                         BEGIN {exit !(host(ENVIRON["SS_A"]) == ENVIRON["SS_H"])}'; then ss_drop_own=1; [ -n "$ss_old" ] || ss_old=$ss_own
                 fi
             fi
             # A chosen server no store uses any more, and not the own one: nothing to clear.
             [ -n "$ss_old" ] || done_ok "smartdns-server clear" unchanged
             backup_file "$SMARTDNS_CONF" || die backup_failed
             # The selectors read the address from a file, never from a command line.
             SMARTDNS_CONF=$SD_TMPCONF
             { grep -v '^SMARTDNS_URL=' "$ss_conf" 2>/dev/null; printf 'SMARTDNS_URL=%s\n' "$ss_old"; } > "$SMARTDNS_CONF" || die write_failed
             SD_DOH_N=0 SD_AGH_N=0 sd_saved_n=0 SD_RESULT=unchanged
             # Keep the address until both stores and the router save have succeeded.
             if [ "$(awk -F= '$1 == "smartdns_clear_rules" {print $2; exit}' "$LISTS_CONF" 2>/dev/null)" != 0 ]; then
                 smartdns_take_rows server "$ss_old"
                 SD_DOH_N=$(grep -c . "$JOURNAL.doh" 2>/dev/null); SD_AGH_N=$(grep -c . "${sd_agh_pairs:-/dev/null}" 2>/dev/null)
                 smartdns_prune_saved server
             fi
             rm -f "$SMARTDNS_CONF"; SMARTDNS_CONF=$ss_conf
             if [ "$ss_drop_own" = 1 ]; then
                 new_tmp "$SMARTDNS_CONF" || die write_failed
                 grep -v '^SMARTDNS_URL=' "$SMARTDNS_CONF" > "$TMPFILE"
                 if [ -s "$TMPFILE" ]; then install_tmp "$SMARTDNS_CONF" 0600 || die write_failed; else rm -f "$SMARTDNS_CONF" || die write_failed; fi
                 SD_RESULT=changed
             fi
             TXN=0
             # What was cleared, for the Panel (no address): lines in Keenetic, rows in AdGuard Home,
             # saved list states that would have brought them back.
             printf 'cleared=keenetic:%s,agh:%s,saved:%s\n' "${SD_DOH_N:-0}" "${SD_AGH_N:-0}" "${sd_saved_n:-0}"
             done_ok "smartdns-server clear keenetic=${SD_DOH_N:-0} agh=${SD_AGH_N:-0} saved=${sd_saved_n:-0}" "${SD_RESULT:-unchanged}" ;;
        *) die invalid_operation 64 ;;
    esac
}

# ai ID|all vpn|vpn:TUNNEL|dns|isp: the way of an AI service of the catalog (owner 2026-10-17):
# VPN - the service's list through a tunnel («Сервисы»); Smart DNS - no list, its main domains
# answered by Smart DNS; provider - neither. Each step is a run of this helper that checks itself.
# ai_main ID: the service's own main domains for Smart DNS, as the catalog names them - never
# cut to the second level (aistudio.google.com gave google.com: all of Google through Smart
# DNS, fix.30). The service's own name first, then the names with its brand, then its own
# short domains; the hosts of shared platforms (CDN, telemetry, a big company's other
# services) only when they carry the brand; a name inside one already taken is left out; at
# most 4 (Keenetic holds 8 Smart DNS domains in all).
AI_SHARED=" google.com googleapis.com gstatic.com microsoft.com microsoftapp.net live.net msedge.net a-msedge.net azureedge.net github.com githubusercontent.com amazonaws.com cloudfront.net cloudflare.com cloudflareaccess.com facebook.com fbcdn.net apple.com akamaized.net fastly.net fastly-edge.com datadoghq.com auth0.com adjust.com cloudinary.com appspot.com cloudfunctions.net todesktop.com "
ai_main() {
    "$JQ" -r --arg i "$1" '.services[] | select(.id == $i) | ([$i] + .domains)[]' "$SV_CAT" 2>/dev/null |
        awk -v id="$1" -v shared="$AI_SHARED" '
            BEGIN {brand = id; sub(/[.].*/, "", brand); if (length(brand) < 4) brand = ""}
            {d = tolower($0)} d !~ /^[a-z0-9-]+([.][a-z0-9-]+)+$/ {next}
            seen[d]++ {next}
            {n = split(d, l, "."); root = l[n - 1] "." l[n]; own = brand != "" && index(d, brand)}
            d != id && !own && index(shared, " " root " ") && index(id, root) == 0 {next}
            {print (d == id ? 0 : own ? 1 : n == 2 ? 2 : 3) "\t" n "\t" d}' |
        sort -k1,1n -k2,2n -k3,3 | cut -f3 |
        awk '{for (k in got) if (length($0) > length(k) && substr($0, length($0) - length(k)) == "." k) next; got[$0] = 1; print}' | head -n 4
}
ai_step() {
    as_discard=0
    [ "${1:-}:${2:-}" != service:off ] || as_discard=1
    if [ "$AI_TXN" = 1 ]; then
        printf '%s\n' "$*" > "$AI_DIR/inflight" || die write_failed
        as_start=$(vward_admission_pid_start $$) || die write_failed
    fi
    if [ "$AI_TXN" = 1 ]; then
        # A file, not a pipe to the AI parent: after its SIGKILL the child can
        # still finish its own checked write/cleanup without dying of SIGPIPE.
        (umask 077; : > "$AI_DIR/step.output") || die write_failed
        VWARD_SERVICE_DISCARD_DNS="$as_discard" VWARD_AI_PARENT_PID="$$" VWARD_AI_PARENT_START="${as_start:-}" VWARD_AI_CHILD_DIR="$AI_DIR" VWARD_AI_TRANSACTION="$AI_DIR" VWARD_SERVICE_TRANSACTION="$AI_DIR" sh "$0" "$@" > "$AI_DIR/step.output" </dev/null 2>/dev/null
        as_rc=$?; as_all=$(cat "$AI_DIR/step.output")
    else
        as_all=$(sh "$0" "$@" </dev/null 2>/dev/null); as_rc=$?
    fi
    as_out=$(printf '%s\n' "$as_all" | tail -n 1)
    case "$as_rc:$as_out" in 0:result=*)
        AI_RES=${as_out#result=}; ai_checkpoint
        [ "$AI_TXN" != 1 ] || rm -f "$AI_DIR/inflight" || die write_failed
        return 0 ;; esac
    if [ "$AI_TXN" = 1 ] && [ "$as_rc" -lt 128 ] &&
       ! printf '%s\n' "$as_all" | grep -q '^recovery=' && ! ai_writers_live &&
       ai_scope > "$AI_DIR/current" && cmp -s "$AI_DIR/current" "$AI_DIR/checkpoint"; then
        rm -f "$AI_DIR/inflight" || die write_failed
    fi
    AI_ERR=${as_out#error=}; case "$AI_ERR" in ''|*[!a-z0-9_]*) AI_ERR=helper_failed ;; esac
    # Keenetic's own answer goes on to the Panel and the journal (fix.30 showed only «отклонил»).
    relay_reason "$as_all"
    return 1
}

# A composite AI move has a durable boundary, in addition to each existing
# writer's own rollback. No new worker or routing executor is introduced.
# The checkpoint includes DNS/FQDN and local return/ownership data, never public.
ai_scope() {
    [ -n "$RUNCFG" ] || RUNCFG=$(mktemp /tmp/vward-console-config.XXXXXX 2>/dev/null) || return 1
    "$NDMC" -c 'show running-config' > "$RUNCFG" 2>/dev/null && config_snapshot_valid "$RUNCFG" || return 1
    awk '/^[^ \t!]/ {c=($1=="dns-proxy" || ($1=="object-group" && $2=="fqdn"))}
        c {print} /^!/ {c=0}' "$RUNCFG" || return 1
    for ais_f in "$SERVICES_STATE" "$SERVICES_CATS" "$SMARTDNS_CONF" "$AI_WAIT" \
        "$SERVICES_ETC"/owned/* "$LISTS_STATE"/* "$LISTS_STATE.dns"/*; do
        [ -e "$ais_f" ] || continue
        [ -f "$ais_f" ] && [ ! -L "$ais_f" ] && [ -r "$ais_f" ] || return 1
        printf '\nFILE %s\n' "$ais_f"
        cat "$ais_f" || return 1
    done
    # AGH rows must be included too; an unreadable configured store is unknown.
    ais_yaml=${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}
    if [ -e "$ais_yaml" ]; then
        [ -f "$ais_yaml" ] && [ ! -L "$ais_yaml" ] && [ -r "$ais_yaml" ] || return 1
        printf '\nAGH\n'; cat "$ais_yaml" || return 1
    fi
}
ai_checkpoint() {
    [ "$AI_TXN" = 1 ] || return 0
    ai_scope > "$AI_DIR/checkpoint.next" && mv -f "$AI_DIR/checkpoint.next" "$AI_DIR/checkpoint" || die write_failed
    AI_STEP_SNAP=1
}
ai_inventory() {
    doh_lines | awk '$(NF-1)=="domain" {print tolower($NF) "\tkeenetic"}'
    vward_agh_smartdns_domains | awk 'NF {print $0 "\tagh"}'
}
# Action-scoped preview, computed from private before images. No settings or
# original evidence is changed. Includes DNS storage deltas as well as lists.
ai_diff() {
    aid_dir=$1
    aid_tmp=$(umask 077; mktemp -d /tmp/vward-ai-diff.XXXXXX) || return 1
    cp -Rp "$aid_dir/." "$aid_tmp/" || { rm -rf "${aid_tmp:?}"; return 1; }
    awk '/^object-group fqdn / {print $3}' "$RUNCFG" > "$aid_tmp/now.groups"
    while IFS= read -r aid_g; do
        valid_group "$aid_g" || { rm -rf "${aid_tmp:?}"; return 1; }
        if ! grep -Fxq "$aid_g" "$aid_tmp/groups"; then
            printf '%s\n' "$aid_g" >> "$aid_tmp/groups"
            : > "$aid_tmp/group.$aid_g"; : > "$aid_tmp/route.$aid_g"; : > "$aid_tmp/new.$aid_g"
        fi
    done < "$aid_tmp/now.groups"
    svr_diff "$aid_tmp" || { rm -rf "${aid_tmp:?}"; return 1; }
    ai_inventory | sort -u > "$aid_tmp/now.dns"
    service_difference "$aid_tmp/now.dns" "$aid_tmp/before.dns" > "$aid_tmp/add.dns" &&
        service_difference "$aid_tmp/before.dns" "$aid_tmp/now.dns" > "$aid_tmp/del.dns" || { rm -rf "${aid_tmp:?}"; return 1; }
    while IFS="$(printf '\t')" read -r aid_domain aid_store; do
        printf 'info.dns=%s|add|%s|%s\n' "${aid_dir##*/}" "$aid_domain" "$aid_store"
    done < "$aid_tmp/add.dns"
    while IFS="$(printf '\t')" read -r aid_domain aid_store; do
        printf 'info.dns=%s|remove|%s|%s\n' "${aid_dir##*/}" "$aid_domain" "$aid_store"
    done < "$aid_tmp/del.dns"
    rm -rf "${aid_tmp:?}"
}
ai_journal_begin() {
    if [ -n "${VWARD_AI_RESUME:-}" ]; then
        AI_DIR=$VWARD_AI_RESUME
        [ -f "$AI_DIR/ai" ] && [ -f "$AI_DIR/pending" ] || die service_recovery_unverified
    else
        edit_lock
        for aij_pending in "$BACKUP_DIR"/service-transactions/*/pending; do
            [ ! -e "$aij_pending" ] || die service_recovery_required 75
        done
        mkdir -p "$BACKUP_DIR/service-transactions" && chmod 0700 "$BACKUP_DIR/service-transactions" || die backup_failed
        AI_DIR=$(umask 077; mktemp -d "$BACKUP_DIR/service-transactions/txn.XXXXXX") || die backup_failed
        (umask 077
         printf '%s\n' "$1" "$2" "${3:-}" > "$AI_DIR/ai" &&
         printf 'ai %s %s\n' "$1" "$2" > "$AI_DIR/op" &&
         echo $$ > "$AI_DIR/pid" && vward_admission_pid_start $$ > "$AI_DIR/pid_start" &&
         ai_scope > "$AI_DIR/before" && cp "$AI_DIR/before" "$AI_DIR/checkpoint" &&
         ai_inventory | sort -u > "$AI_DIR/before.dns" &&
         cp "$SV_CAT" "$AI_DIR/catalog" && awk '/^object-group fqdn / {print $3}' "$RUNCFG" > "$AI_DIR/groups" &&
         while IFS= read -r aij_g; do
             service_signature "$aij_g" > "$AI_DIR/group.$aij_g" && group_routes "$aij_g" > "$AI_DIR/route.$aij_g" || exit 1
         done < "$AI_DIR/groups" && : > "$AI_DIR/pending") || die backup_failed
        vward_lock_release "$EDIT_LOCK"; EDIT_LOCKED=0
    fi
    printf '%s\n' "$$" > "$AI_DIR/pid" && vward_admission_pid_start $$ > "$AI_DIR/pid_start" || die write_failed
    AI_TXN=1
}
ai_resume() {
    air_dir=$1
    # A read can still equal the old checkpoint while an orphaned external
    # writer has not applied yet. Never automatically replay an inflight step.
    [ ! -f "$air_dir/inflight" ] || return 1
    dir_lock "$air_dir/resume.lock" || return 1
    if [ ! -f "$air_dir/pending" ]; then rm -rf "${air_dir:?}/resume.lock"; return 0; fi
    load_profile_base
    # Snapshot equality is required before an automatic replay of the same
    # idempotent action. A child applied without a checkpoint is ambiguous.
    if ! { ai_scope > "$air_dir/current" && cmp -s "$air_dir/current" "$air_dir/checkpoint" &&
           air_cat=$(services_catalog) && cmp -s "$air_cat" "$air_dir/catalog"; }; then
        rm -rf "${air_dir:?}/resume.lock"; return 1
    fi
    air_id=$(sed -n '1p' "$air_dir/ai") air_way=$(sed -n '2p' "$air_dir/ai") air_keep=$(sed -n '3p' "$air_dir/ai")
    air_out=$(VWARD_AI_RESUME="$air_dir" VWARD_SERVICE_TRANSACTION="$air_dir" sh "$0" ai "$air_id" "$air_way" "$air_keep" </dev/null 2>/dev/null)
    rm -rf "${air_dir:?}/resume.lock"
    [ "$(printf '%s\n' "$air_out" | tail -n 1)" = result=changed ] && [ ! -f "$air_dir/pending" ]
}
# ai_undo "DOMAINS": a failed move to Smart DNS takes back the rows it added itself (fix.35.5, A2:
# before only the «no room» case did, a refused second row left the first one). A row that cannot be
# taken back is named in the journal and the error says the move is incomplete.
ai_undo() {
    [ -n "$1" ] || return 0
    # Removing a domain is broader than removing one URI row. Never compensate
    # over an owner edit or a child whose external request is still applying.
    if ai_writers_live || ! ai_scope > "$AI_DIR/current" || ! cmp -s "$AI_DIR/current" "$AI_DIR/checkpoint"; then
        RELAY_REASON='DNS compensation not proven; private evidence retained'
        return 1
    fi
    ai_inventory > "$AI_DIR/undo.inventory" || return 1
    for au_d in $1; do
        # The existing remove executor removes the whole subtree. It is a safe
        # inverse only for one newly-created row, with no earlier/foreign rows.
        awk -v d="$au_d" '$1==d || (length($1)>length(d) && substr($1,length($1)-length(d))=="." d) {bad=1} END {exit bad}' "$AI_DIR/before.dns" || return 1
        awk -v d="$au_d" '$1==d {n++; next}
            length($1)>length(d) && substr($1,length($1)-length(d))=="." d {bad=1}
            END {exit bad || n!=1}' "$AI_DIR/undo.inventory" || return 1
        [ "$(smartdns_existing_urls "$au_d")" = "${ai_url:-}" ] || return 1
    done
    au_bad=
    for au_d in $1; do ai_step smartdns-domain remove "$au_d" || au_bad="$au_bad $au_d"; done
    [ -z "$au_bad" ] || { audit "ai undo incomplete:$au_bad"; RELAY_REASON="smartdns rows left:$au_bad"; return 1; }
}
ai_fail() {
    # A group may have completed earlier services before a safe refusal. A
    # verified terminal partial result is not an unfinished external write.
    if [ "$AI_TXN" = 1 ] && [ ! -f "$AI_DIR/inflight" ] && ! ai_writers_live &&
       ai_scope > "$AI_DIR/current" && cmp -s "$AI_DIR/current" "$AI_DIR/checkpoint"; then
        AI_TXN=0; SVR_WHY="partial:$1"; svr_close "$AI_DIR" partial_verified
    fi
    die "$1"
}
ai_verify_service() {
    av_row=$(service_row "$1")
    case "$2" in
        vpn*)
            av_g=$(printf '%s' "$av_row" | cut -f2)
            [ -n "$av_g" ] || return 1
            if [ -e "$SERVICES_ETC/owned/$av_g" ]; then
                service_owned "$av_g" || return 1
                av_target=$(service_target "$ai_to" "$1"); [ "$av_target" != vpn ] || av_target=$VWARD_TUNNEL_INTERFACE
                [ "$(group_routes "$av_g")" = "$av_target$(printf '\t')auto" ] || return 1
                for av_d in $(group_domains "$av_g"); do [ -z "$(smartdns_existing_urls "$av_d")" ] || return 1; done
            else service_reference_matches "$av_g" "$(service_target "$ai_to" "$1")" "$1" || return 1; fi ;;
        dns|isp)
            [ -z "$av_row" ] || return 1
            for av_d in $(ai_main "$1"); do
                av_urls=$(smartdns_existing_urls "$av_d") || return 1
                if [ "$2" = dns ]; then [ "$av_urls" = "$ai_url" ] || return 1
                else [ -z "$av_urls" ] || return 1; fi
            done ;;
    esac
}
# The AI services the owner sent to Smart DNS when Keenetic had no room (8 of 8): the Panel
# says when room frees up («Перевести»). One id a line.
AI_WAIT=${VWARD_AI_WAIT:-$ETC/smartdns-wait}
ai_wait() {
    [ -f "$AI_WAIT" ] || [ "$1" = add ] || return 0
    { [ ! -f "$AI_WAIT" ] || grep -vxF -- "$2" "$AI_WAIT"; [ "$1" != add ] || printf '%s\n' "$2"; } > "$AI_WAIT.$$" 2>/dev/null &&
        mv -f "$AI_WAIT.$$" "$AI_WAIT" || die write_failed
    [ -s "$AI_WAIT" ] || rm -f "$AI_WAIT" || die write_failed
    ai_checkpoint
}
# ai ID|all WAY [keep]: keep - the owner's answer to «no room in Smart DNS»: the service still
# waits for Smart DNS.
op_ai() {
    SV_CAT=$(services_catalog) || die services_unavailable
    load_profile_base
    case "$2" in vpn|dns|isp) ai_to=auto ;; vpn:*) ai_to=${2#vpn:}; vward_valid_ndm_name "$ai_to" || die invalid_value 64 ;; *) die invalid_value 64 ;; esac
    case "${3:-}" in ''|keep) ;; *) die invalid_value 64 ;; esac
    if [ "$1" = all ]; then
        ai_ids=$("$JQ" -r '.services[] | select(.category == "ai") | .id' "$SV_CAT")
    else
        printf '%s\n' "$1" | grep -Eq '^[a-z0-9][a-z0-9.@_-]{0,62}$' || die invalid_service 64
        "$JQ" -e --arg i "$1" 'any(.services[]; .id == $i and .category == "ai")' "$SV_CAT" >/dev/null 2>&1 || die unknown_service 64
        ai_ids=$1
    fi
    # fix.35.5 (A3, A8): everything that can refuse the whole move is asked BEFORE the first write -
    # an unfinished service operation or routing recovery (before: two Smart DNS rows were written,
    # then «service off» refused with service_recovery_required and the rows stayed), and for Smart
    # DNS a server to write to at all (AdGuard Home being installed is not a server).
    service_pending_check
    routing_recovery_check
    if [ "$2" = dns ]; then
        smartdns_need_on
        load_profile_base; snapshot
        ai_url=$(smartdns_write_url) || die smartdns_not_configured
        vward_doh_alive "$ai_url"; ai_alive=$?
        case "$ai_alive" in 0) ;; 1) die smartdns_dead ;; *) die smartdns_unknown ;; esac
    fi
    ai_journal_begin "$1" "$2" "${3:-}"
    ai_n=0 ai_left=
    for ai_id in $ai_ids; do
        AI_STEP_SNAP=0
        ai_on=$(service_row "$ai_id")
        case "$2" in
            vpn*) if [ -n "$ai_on" ]; then ai_step service tunnel "$ai_id" "$ai_to" || ai_fail "$AI_ERR"
                  else ai_step service on "$ai_id" "$ai_to" || ai_fail "$AI_ERR"; fi
                  [ "${3:-}" = keep ] || ai_wait del "$ai_id" ;;
            dns)
                # The domains first, the VPN list after: with no room (Keenetic's 8 Smart DNS
                # lines taken, fix.31) the service stays as it was and its new lines go again.
                ai_added= ai_full=0
                # Keenetic's 8 lines are counted for the whole service before the first one goes
                # (fix.35.5): no half of a service on Smart DNS.
                if [ "$(smartdns_effective_store)" = keenetic ]; then
                    [ -n "${RUNCFG:-}" ] && [ -s "$RUNCFG" ] || { load_profile_base; snapshot; }
                    ai_need=0
                    for ai_d in $(ai_main "$ai_id"); do
                        [ -n "$(doh_lines | awk -v d="$ai_d" '$(NF-1) == "domain" && tolower($NF) == d')" ] || ai_need=$((ai_need + 1))
                    done
                    [ $(( $(doh_lines | awk '$(NF-1) == "domain"' | grep -c .) + ai_need )) -le "$SMARTDNS_KEENETIC_MAX" ] || ai_full=1
                fi
                [ "$ai_full" = 1 ] || for ai_d in $(ai_main "$ai_id"); do
                    if ai_step smartdns-domain add "$ai_d"; then
                        [ "$AI_RES" != changed ] || ai_added="$ai_added $ai_d"
                    elif [ "$AI_ERR" = smartdns_keenetic_full ]; then ai_full=1; break
                    else
                        # Any other refusal: this move's own rows go again, the service stays as it was.
                        ai_e=$AI_ERR; ai_undo "$ai_added" || die rollback_incomplete; ai_fail "$ai_e"
                    fi
                done
                if [ "$ai_full" = 1 ]; then
                    ai_undo "$ai_added" || die rollback_incomplete
                    ai_wait add "$ai_id"
                    ai_left="$ai_left${ai_left:+,}$ai_id"
                    [ "$1" != all ] || printf 'info.ai-member=%s|waiting\n' "$ai_id"
                    continue
                fi
                if [ -n "$ai_on" ] && ! ai_step service off "$ai_id"; then
                    ai_e=$AI_ERR; ai_undo "$ai_added" || die rollback_incomplete; ai_fail "$ai_e"
                fi
                ai_wait del "$ai_id" ;;
            *) [ -z "$ai_on" ] || ai_step service off "$ai_id" || ai_fail "$AI_ERR"
               for ai_d in $(ai_main "$ai_id"); do ai_step smartdns-domain remove "$ai_d" || ai_fail "$AI_ERR"; done
               [ "${3:-}" = keep ] || ai_wait del "$ai_id" ;;
        esac
        # The checked postimage was acquired after the last child completed
        # and already contains the native data needed for this per-service check.
        # Do not reuse it across services; the unconditional closing reads below
        # still detect any intervening owner change before composite success.
        [ "$AI_STEP_SNAP" = 1 ] || snapshot
        ai_verify_service "$ai_id" "$2" || ai_fail ai_verification_failed
        [ "$1" != all ] || printf 'info.ai-member=%s|verified\n' "$ai_id"
        ai_n=$((ai_n + 1))
    done
    if [ -n "$ai_left" ]; then
        # One service: the Panel asks which way instead; several: the rest is asked about.
        printf 'info.left=%s\n' "$ai_left"
        if [ "$1" != all ] || [ "$ai_n" = 0 ]; then
            # A verified capacity refusal (plus the requested wait entry) is
            # terminal, not an unknown write that should block a later VPN choice.
            AI_TXN=0; SVR_WHY=waiting_capacity; svr_close "$AI_DIR" committed
            die smartdns_keenetic_full
        fi
    fi
    # A later group step may observe an owner edit to an earlier service.
    # Recheck every completed member before promising composite success.
    ai_scope > "$AI_DIR/final" || ai_fail router_config_unavailable
    for ai_id in $ai_ids; do
        case ",$ai_left," in *",$ai_id,"*) continue ;; esac
        ai_verify_service "$ai_id" "$2" || ai_fail ai_verification_failed
    done
    ai_scope > "$AI_DIR/final.next" || ai_fail router_config_unavailable
    cmp -s "$AI_DIR/final" "$AI_DIR/final.next" || ai_fail ai_verification_failed
    mv -f "$AI_DIR/final.next" "$AI_DIR/checkpoint" || die write_failed
    AI_TXN=0
    SVR_WHY=composite_verified
    svr_close "$AI_DIR" committed
    done_ok "ai $1 $2 services=$ai_n${ai_left:+ left=$ai_left}" changed
}

# smartdns-guard 0|1: 0 lets AdaptiveAuto take Smart DNS domains again.
op_smartdns_guard() {
    case "$1" in 0|1) ;; *) die invalid_value 64 ;; esac
    set_kv "$LISTS_CONF" smartdns_guard "$1" 0644 || done_ok "smartdns-guard $1" unchanged
    mkdir -p "$ROUTE_STATE" 2>/dev/null && echo 0 > "$REFRESH_TS" 2>/dev/null
    done_ok "smartdns-guard $1" changed
}

# journal keep DAYS | size MB: how long and how much of the technical journals is kept
# (housekeeping applies it every hour; MB 0: no limit but the USB drive).
# journal_file NAME: a «Журналы» source's live file (the same names as api.cgi's log_file;
# check-console-logs-all compares them).
journal_file() {
    case "$1" in
        wan) echo /opt/var/log/vward-wan-guard.log ;;
        recovery) echo /opt/var/log/vward-wan-guard-recovery.log ;;
        cron) echo /opt/var/log/crond.log ;;
        routing) echo /tmp/vward-route-reconciler-maint.cron.out ;;
        adaptive) echo /opt/var/log/vward-route-engine-events.log ;;
        core) echo /opt/var/log/vward-core-adaptive.log ;;
        updater) echo /opt/var/log/vward/updater.log ;;
        tunnel) echo /opt/var/log/vward-tunnel-guard.log ;;
        dnsrules) echo /opt/var/log/vward-tunnel-health.log ;;
        policy) echo /opt/var/log/vward-policy-audit-summary.log ;;
        policyrun) echo /opt/var/log/vward-policy-audit-chain.log ;;
        policysync) echo /opt/var/log/vward-policy-sync-sync.log ;;
        console) echo /opt/var/log/vward/console-audit.log ;;
        wifi) echo /opt/var/log/vward-wifi-client-guard.log ;;
        ads) echo /opt/var/log/vward-ads-privacy-guard.log ;;
        awg) echo /opt/var/log/vward-awg-engine.log ;;
        vless) echo /opt/var/log/vward-vless-engine.log ;;
        sentinel) echo /opt/var/log/vward-sentinel.log ;;
        supervisor) echo /opt/var/log/vward-cron-supervisor.log ;;
        housekeeping) echo /opt/var/log/vward-housekeeping.log ;;
        integrity) echo /opt/var/log/vward-integrity.log ;;
        off) echo /opt/var/log/vward-off.log ;;
        *) return 1 ;;
    esac
}

# op_journal_clear NAME|all: «Очистить» in «Журналы» (owner 12.11.2026). The live journal is
# emptied in place (a program writing it keeps its handle); the archives stay. «all» is every
# source of «Все» (crond's own record is not one). The audit line is written after, so the
# cleared console journal starts with who cleared it.
op_journal_clear() {
    case "$1" in
        all) jc_names="wan recovery tunnel dnsrules adaptive core routing policy policyrun ads updater console awg vless supervisor housekeeping integrity off" ;;
        *) journal_file "$1" >/dev/null || die invalid_value 64; jc_names=$1 ;;
    esac
    jc_done=0
    for jc_n in $jc_names; do
        jc_f="${VWARD_ROOT_PREFIX:-}$(journal_file "$jc_n")"
        [ -f "$jc_f" ] && [ ! -L "$jc_f" ] && [ -s "$jc_f" ] || continue
        printf '' > "$jc_f" 2>/dev/null || die write_failed
        jc_done=$((jc_done + 1))
    done
    [ "$jc_done" -gt 0 ] || done_ok "journal clear $1" unchanged
    done_ok "journal clear $1 files=$jc_done" changed
}

op_journal() {
    [ "$1" != clear ] || op_journal_clear "$2"
    case "$1:$2" in
        # 0: no term / no limit (owner 13.11.2026: «Без ограничений» for both); the older terms and
        # sizes stay valid until the owner picks another.
        keep:0|keep:1|keep:3|keep:7|keep:30|keep:180|keep:365) jk=KEEP_DAYS ;;
        size:0|size:1|size:5|size:10|size:30|size:100) jk=MAX_MB ;;
        *) die invalid_value 64 ;;
    esac
    set_kv "$JOURNAL_CONF" "$jk" "$2" 0644 || done_ok "journal $1=$2" unchanged
    done_ok "journal $1=$2" changed
}

# The parts' registry (fix.38): the one list of VWARD's parts, their names and switches; it comes
# with every release, next to the Panel. reg_has QUERY NAME: NAME is one of the ids QUERY gives.
SETTINGS_REG=${VWARD_SETTINGS_REGISTRY:-/opt/share/vward/settings-registry.json}
reg_has() {
    case "$2" in ''|*[!a-z0-9-]*) return 1 ;; esac
    "$JQ" -e --arg n "$2" "[$1] | index(\$n) != null" "$SETTINGS_REG" >/dev/null 2>&1
}

# op_extra NAME 0|1: an optional part of the lightened VWARD (owner 11.11.2026: switched on one by
# one) - NAME.on next to the components' state; vward_extra (the admission library) reads it.
op_extra() {
    reg_has '.parts[] | select(.switch == "extra") | .id' "$1" || die invalid_value 64
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    # A frozen part (owner 13.11.2026, fix.39) is hidden and off for good: it is not switched on.
    [ "$2" = 0 ] || ! reg_has '.parts_hidden[]?' "$1" || die retired_part 64
    # NAME.on switches a part on; NAME.off keeps it off even with every part on (all.on).
    ex_f="$COMPONENT_STATE/$1.on" ex_o="$COMPONENT_STATE/$1.off"
    if [ "$2" = 1 ]; then
        [ -e "$ex_o" ] || [ ! -e "$ex_f" ] || done_ok "extra $1=1" unchanged
        mkdir -p "$COMPONENT_STATE" && rm -f "$ex_o" && printf '' > "$ex_f" 2>/dev/null || die write_failed
    else
        [ ! -e "$ex_f" ] && { [ -e "$ex_o" ] || [ ! -e "$COMPONENT_STATE/all.on" ]; } && done_ok "extra $1=0" unchanged
        rm -f "$ex_f" || die write_failed
        [ ! -e "$COMPONENT_STATE/all.on" ] || printf '' > "$ex_o" 2>/dev/null || die write_failed
    fi
    done_ok "extra $1=$2" changed
}

# op_agents_mode AGENT MODE: «Наблюдение | Действие» (fix.28.6). all sets every agent (their own
# choices go); one agent: its own choice. Read by vward_agent_mode (the admission library).
op_agents_mode() {
    case "$2" in act|watch) ;; *) die invalid_value 64 ;; esac
    [ "$1" = all ] || reg_has '.parts_agents | keys[]' "$1" || die invalid_value 64
    am_conf=${VWARD_AGENTS_CONF:-$ETC/agents.conf}
    if [ "$1" = all ]; then
        am_old=$(cat "$am_conf" 2>/dev/null)
        [ "$am_old" != "all=$2" ] || done_ok "agents-mode all=$2" unchanged
        [ ! -f "$am_conf" ] || backup_file "$am_conf" || die backup_failed
        new_tmp "$am_conf" || die write_failed
        printf 'all=%s\n' "$2" > "$TMPFILE" || die write_failed
        install_tmp "$am_conf" 0644 || die write_failed
        done_ok "agents-mode all=$2" changed
    fi
    set_kv "$am_conf" "$1" "$2" 0644 || done_ok "agents-mode $1=$2" unchanged
    done_ok "agents-mode $1=$2" changed
}

# ---------- Components ----------
#
# Disabling a component also disables everything that requires it running
# (requires_running, transitively); enabling one also enables what it requires.
# Core components are never disabled.  Files stay installed; entry points check
# <id>.disabled through vward_component_gate.

component_closure() {
    # component_closure ID 0|1: the affected component ids, one per line.
    "$JQ" -r --arg id "$1" --arg mode "$2" '
        . as $r
        | def step($s):
            if $mode == "0" then [$r.components[] | select(any(.requires_running[]?; IN($s[]))) | .id]
            else [$r.components[] | select(.id | IN($s[])) | .requires_running[]?] end;
        [$id] | until((step(.) - .) == []; . + (step(.) - .) | unique) | .[]' "$COMPONENT_REGISTRY"
}

op_component() {
    case "$1" in ''|*[!a-z0-9-]*) die invalid_component 64 ;; esac
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    [ -r "$COMPONENT_REGISTRY" ] || die registry_unavailable
    "$JQ" -e --arg id "$1" 'any(.components[]; .id == $id)' "$COMPONENT_REGISTRY" >/dev/null 2>&1 || die invalid_component 64
    [ "$2" = 0 ] || ! reg_has '.parts_hidden[]?' "$1" || die retired_part 64
    set_ids=$(component_closure "$1" "$2") || die registry_unavailable
    # Back on: the components that went off with it (their flag says «with ID») come back
    # too, with what they need; one the owner switched off by itself stays off.
    if [ "$2" = 1 ] && [ -d "$COMPONENT_STATE" ]; then
        for f in "$COMPONENT_STATE"/*.disabled; do
            [ -f "$f" ] || continue
            c=${f##*/}; c=${c%.disabled}
            [ "$c" != "$1" ] && grep -q "(with $1)\$" "$f" 2>/dev/null || continue
            set_ids="$set_ids
$(component_closure "$c" 1)" || die registry_unavailable
        done
        set_ids=$(printf '%s\n' "$set_ids" | awk 'NF && !seen[$0]++')
    fi
    if [ "$2" = 0 ]; then
        for c in $set_ids; do
            "$JQ" -e --arg id "$c" 'any(.components[]; .id == $id and .core == true)' "$COMPONENT_REGISTRY" >/dev/null &&
                die core_component 64
        done
        # A guard that holds the tunnel down must restore it before it stops.
        case " $(echo $set_ids) " in *" tunnel-guard "*)
            [ "$(awk -F= '$1=="FAILOPEN_ACTIVE"{print $2}' "$TUNNEL_GUARD_STATE" 2>/dev/null)" != 1 ] || die failopen_active ;;
        esac
    fi
    changed=
    mkdir -p "$COMPONENT_STATE" || die write_failed
    for c in $set_ids; do
        flag="$COMPONENT_STATE/$c.disabled"
        if [ "$2" = 0 ] && [ ! -e "$flag" ]; then
            printf 'disabled from VWARD Panel %s (with %s)\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$1" > "$flag" || die write_failed
            changed="$changed $c"
        elif [ "$2" = 1 ] && [ -e "$flag" ]; then
            rm -f "$flag" || die write_failed
            changed="$changed $c"
        fi
    done
    [ -n "$changed" ] || done_ok "component $1 enabled=$2" unchanged
    # The route engine is a daemon; the other components are driven by cron.
    case " $changed " in *" route-engine "*)
        if [ -x "$ROUTE_ENGINE_INIT" ]; then
            if [ "$2" = 0 ]; then "$ROUTE_ENGINE_INIT" stop; else "$ROUTE_ENGINE_INIT" start; fi </dev/null >/dev/null 2>&1 || true
        fi ;;
    esac
    echo "affected=$(echo $changed | tr ' ' ',')"
    done_ok "component $1 enabled=$2 affected=$(echo $changed | tr ' ' ',')" changed
}

# ---------- Updates of other software ----------
# Entware packages (AdGuard Home among them) and the Keenetic firmware.  A
# package is installed only from the list the last check found, after a copy
# of its files and of the opkg database; if a check that passed before fails
# after, the copy goes back.  The firmware is only switched between automatic
# and manual and between channels: installing it reboots the router.

EXT_CONF=${VWARD_EXT_UPDATE_CONF:-$ETC/ext-update.conf}
EXT_STATE=${VWARD_EXT_UPDATE_STATE:-/opt/var/lib/vward/ext-update}
EXT_BACKUP=${VWARD_EXT_UPDATE_BACKUP:-/opt/var/backups/vward/ext-update}
OPKG=${VWARD_OPKG:-opkg}
# Package files are named as opkg lists them (/opt/...); EXT_R is where that tree lives.
EXT_R=${VWARD_EXT_ROOT:-}
# Their failure takes the shell, the package manager or SSH with them: never
# automatic, by hand only with a second confirmation.
EXT_CRITICAL=" libc libgcc libpthread librt libssp libstdcpp busybox opkg entware-opt entware-release entware-upgrade dropbear "
EXT_MIN_FREE_KB=20480
# opt_free_kb: free KiB of the USB drive (/opt). -P keeps one line per file system: without it
# BusyBox df puts a long device name on a line of its own and the number was read as empty -
# «нет места» on a drive with room (owner 12.11.2026). An answer that is not a number is
# «unknown» (rc 1), never «full».
opt_free_kb() {
    ofk=$(df -Pk "${EXT_R:-}/opt" 2>/dev/null | awk 'NR == 2 {print $4}')
    case "$ofk" in ''|*[!0-9]*) return 1 ;; esac
    printf '%s\n' "$ofk"
}
OPKG_STATUS=/opt/lib/opkg/status
OPKG_INFO=/opt/lib/opkg/info

EXT_LOCKED=0
DNS_GUARD=${VWARD_ADS_DNS_GUARD_BIN:-/opt/bin/vward-ads-privacy-dns-guard.sh}
AGH_PLANNED=
# One package operation at a time, whoever started it (the console or the daily run).
ext_lock() {
    [ "$EXT_LOCKED" = 1 ] && return 0
    mkdir -p "$EXT_STATE" && vward_lock_take "$EXT_STATE/lock" || die ext_update_busy 75
    EXT_LOCKED=1
    [ ! -e "${EXT_R:-}/opt/var/lib/vward/entware/busybox.pending" ] &&
        [ ! -L "${EXT_R:-}/opt/var/lib/vward/entware/busybox.pending" ] || die busybox_recovery_pending 75
}

ext_critical() { case "$EXT_CRITICAL" in *" $1 "*) return 0 ;; esac; return 1; }
valid_pkg() { printf '%s\n' "$1" | grep -Eq '^[a-z0-9][a-z0-9+._-]{0,63}$'; }

# ext_firmware_refresh: the firmware's version, channel and update state.
# Keenetic may answer the first check-update with empty fields while it checks
# in the background: asked again a few times, then the installed version alone
# (show version) rather than nothing.
ext_firmware_refresh() {
    mkdir -p "$EXT_STATE" || return 1
    fr_rci=${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}
    fr_try=0
    while :; do
        "${VWARD_CURL_BIN:-curl}" --fail --silent --connect-timeout 3 --max-time 30 -X POST \
            -H 'Content-Type: application/json' -d '[{"parse":"components check-update"}]' \
            "$fr_rci/" > "$EXT_STATE/firmware.raw" 2>/dev/null
        "$JQ" -e '.[0].parse | (.release | type) == "string" and .release != ""' "$EXT_STATE/firmware.raw" >/dev/null 2>&1 && break
        fr_try=$((fr_try + 1))
        [ "$fr_try" -lt "${VWARD_FW_TRIES:-6}" ] || break
        sleep "${VWARD_FW_TRY_DELAY:-5}"
    done
    if "$JQ" -e '.[0].parse | (.release | type) == "string" and .release != ""' "$EXT_STATE/firmware.raw" >/dev/null 2>&1; then
        # check-update names the release on offer, not the one installed (the Panel said «5.1.7
        # installed» on a router with 5.1.6, a Viva 2026-10-12): installed from show version.
        fr_ver=$("${VWARD_CURL_BIN:-curl}" --fail --silent --connect-timeout 3 --max-time 15 "$fr_rci/show/version" 2>/dev/null |
            "$JQ" -c 'select((.release | type) == "string" and .release != "") | {release, title}' 2>/dev/null)
        "$JQ" --argjson v "${fr_ver:-null}" '.[0].parse |
            (.["update-available"] == true) as $up |
            {release: ($v.release // (if $up then null else .release end)), title: ($v.title // (if $up then null else .title end)),
             available: (if $up then {release, title} else null end),
             channel: (.sandbox // ""), update_available: $up,
             auto_update: (.["auto-update-enabled"] == true), checked: (.timestamp // ""),
             channels: [.sandboxes[]? | select(type == "object") | {name, version}]}' "$EXT_STATE/firmware.raw"
    else
        "${VWARD_CURL_BIN:-curl}" --fail --silent --connect-timeout 3 --max-time 15 "$fr_rci/show/version" 2>/dev/null |
        "$JQ" -e 'select((.release | type) == "string" and .release != "") |
            {release, title, channel: (.sandbox // ""), update_available: null, auto_update: null, checked: "", channels: []}'
    fi > "$EXT_STATE/firmware.json.tmp" 2>/dev/null && [ -s "$EXT_STATE/firmware.json.tmp" ] &&
    mv -f "$EXT_STATE/firmware.json.tmp" "$EXT_STATE/firmware.json" || { rm -f "$EXT_STATE/firmware.json.tmp"; return 1; }
    rm -f "$EXT_STATE/firmware.raw"
}

# ext_upgradable: refresh the list of packages with a newer version (name, installed, new).
# On the official build of AdGuard Home (ext-agh-official) its Entware package is not offered:
# opkg would bring back the build that cannot run here.
ext_upgradable() {
    agh_official_adopt
    eu_hold=; [ ! -s "$EXT_STATE/agh-official" ] || eu_hold=adguardhome-go
    "$OPKG" list-upgradable 2>/dev/null |
        awk -F' - ' -v hold="$eu_hold" 'NF >= 3 && $1 ~ /^[a-z0-9][a-z0-9+._-]*$/ && $1 != hold {print $1 "\t" $2 "\t" $3}' > "$EXT_STATE/upgradable.tsv.tmp" &&
        mv -f "$EXT_STATE/upgradable.tsv.tmp" "$EXT_STATE/upgradable.tsv"
}

# ---------- AdGuard Home: the official build ----------
# Entware's AdGuard Home for mipsel is built for a processor with an FPU: on the MIPS 1004Kc of
# Keenetic Viva it dies at once on an illegal instruction (exit 132; v0.107.73, 2026-10-16), and
# DNS went past AdGuard Home for a day. AdGuard's own «softfloat» build runs. VWARD installs that
# build, pinned to a version and checksums it knows, after a copy of the old file; a build that
# does not start is taken back. Newer pins come with VWARD releases.
AGH_OFFICIAL_VERSION=v0.107.73
AGH_OFFICIAL_BASE=${VWARD_AGH_OFFICIAL_BASE:-https://github.com/AdguardTeam/AdGuardHome/releases/download}
AGH_OFFICIAL_MIN_FREE_KB=81920

# agh_official_arch: the build for this router (AdGuard's name), or nothing.
agh_official_arch() {
    [ -z "${VWARD_AGH_ARCH:-}" ] || { printf '%s\n' "$VWARD_AGH_ARCH"; return 0; }
    # The same test as the tunnel engines and sentinel (fix.33: «mips» only and a byte order
    # that had to be read gave «нет сборки» on a Viva the engines found mipsle on).
    oa_m=$(uname -m 2>/dev/null)
    case "$oa_m" in
        mips*) ;;
        *) audit "ext-agh-official arch: uname=${oa_m:-none}"; return 1 ;;
    esac
    # Byte order from an ELF header (byte 5: 1 little, 2 big); unreadable - little (the MIPS
    # routers Keenetic makes are little-endian).
    # Byte 5 of the ELF header without od (Keenetic's BusyBox od has no -A).
    oa_e=1; [ "$(dd if="${VWARD_ELF_PROBE:-/bin/sh}" bs=1 skip=5 count=1 2>/dev/null)" != "$(printf '\002')" ] || oa_e=2
    case "$oa_m:$oa_e" in
        mipsel*|mipsle*|*:1|*:) echo mipsle_softfloat ;;
        *) audit "ext-agh-official arch: uname=$oa_m byte_order=$oa_e (big-endian, no build)"; return 1 ;;
    esac
}

# agh_official_pin ARCH: «archive-sha256 binary-sha256» of the pinned version.
agh_official_pin() {
    case "$1" in
        mipsle_softfloat) echo "${VWARD_AGH_OFFICIAL_PIN:-b56692f9f85676693116c3f4e4922210b6a96c072b8dfa81711185bbabf49bd9 8f316aebdd65aac0090edf005fdb007b9c1bffb28f316f549f79c26a2c479311}" ;;
        *) return 1 ;;
    esac
}

agh_official_bin() { vward_agh_binary 2>/dev/null || echo "$EXT_R/opt/sbin/AdGuardHome"; }

# agh_official_adopt: AdGuard Home already is the pinned official file (put by hand): recorded,
# so its Entware package is no longer offered.
agh_official_adopt() {
    [ ! -s "$EXT_STATE/agh-official" ] || return 0
    command -v vward_agh_binary >/dev/null 2>&1 || return 0
    oo_arch=$(agh_official_arch) && oo_pin=$(agh_official_pin "$oo_arch") || return 0
    oo_bin=$(vward_agh_binary) || return 0
    [ "$(sha256sum "$oo_bin" 2>/dev/null | cut -d' ' -f1)" = "${oo_pin#* }" ] || return 0
    printf 'version=%s\narch=%s\nat=%s\nby=found\n' "$AGH_OFFICIAL_VERSION" "$oo_arch" "$(date +%s)" > "$EXT_STATE/agh-official"
}

ao_note() {
    command -v vward_note >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    command -v vward_note >/dev/null 2>&1 || return 0
    vward_note "$1" "$2" "$3" d-agh
}

# ao_up: AdGuard Home running a minute after its start (it loads its lists first).
ao_up() {
    ao_w=0
    while :; do
        "${VWARD_PIDOF_BIN:-pidof}" AdGuardHome >/dev/null 2>&1 && return 0
        [ "$ao_w" -lt "${VWARD_AGH_START_WAIT:-60}" ] || return 1
        sleep 5; ao_w=$((ao_w + 5))
    done
}

# op_ext_agh_official repair|install|status
#   repair   (the components agent) only when the installed program cannot run;
#   install  (the Panel, the daily run) the pinned version when another one is installed.
op_ext_agh_official() {
    case "$1" in repair|install|status) ;; *) die invalid_value 64 ;; esac
    mkdir -p "$EXT_STATE" || die write_failed
    ao_arch=$(agh_official_arch) || ao_arch=
    ao_pin=; [ -z "$ao_arch" ] || ao_pin=$(agh_official_pin "$ao_arch") || ao_pin=
    if [ "$1" = status ]; then
        ao_cur=; [ ! -r "$EXT_STATE/agh-official" ] || ao_cur=$(sed -n 's/^version=//p' "$EXT_STATE/agh-official")
        printf 'arch=%s\npinned=%s\ninstalled=%s\n' "${ao_arch:-none}" "$([ -n "$ao_pin" ] && echo "$AGH_OFFICIAL_VERSION")" "$ao_cur"
        exit 0
    fi
    ext_lock
    if [ -z "$ao_pin" ]; then
        audit "ext-agh-official no build for ${ao_arch:-$(uname -m 2>/dev/null)}"
        [ "$1" != repair ] || ao_note err "AdGuard Home: нет подходящей сборки" \
            "Программа AdGuard Home не запускается на этом роутере, а официальной сборки для его процессора VWARD не знает. Установите AdGuard Home вручную."
        die agh_no_build
    fi
    ao_bin=$(agh_official_bin)
    ao_old=; [ ! -x "$ao_bin" ] || ao_old=$("$ao_bin" --version 2>/dev/null | sed -n 's/.*version //p' | head -n 1)
    if [ "$1" = repair ] && [ -n "$ao_old" ]; then
        done_ok "ext-agh-official not needed: $ao_old runs" unchanged
    fi
    if [ "$1" = install ] && [ "$ao_old" = "$AGH_OFFICIAL_VERSION" ] &&
       [ "$(sha256sum "$ao_bin" 2>/dev/null | cut -d' ' -f1)" = "${ao_pin#* }" ]; then
        agh_official_adopt
        done_ok "ext-agh-official $AGH_OFFICIAL_VERSION installed already" unchanged
    fi
    free=$(opt_free_kb) || die space_unknown
    [ "$free" -ge "$AGH_OFFICIAL_MIN_FREE_KB" ] || die no_space

    echo "Загрузка AdGuard Home $AGH_OFFICIAL_VERSION ($ao_arch)..."
    AO_TMP=$(mktemp -d "$EXT_R/opt/tmp/vward-agh.XXXXXX" 2>/dev/null) || { mkdir -p "$EXT_R/opt/tmp" && AO_TMP=$(mktemp -d "$EXT_R/opt/tmp/vward-agh.XXXXXX"); } || die write_failed
    ao_url="$AGH_OFFICIAL_BASE/$AGH_OFFICIAL_VERSION/AdGuardHome_linux_$ao_arch.tar.gz"
    if ! "${VWARD_CURL_BIN:-curl}" --fail --silent --show-error --location --connect-timeout 15 --max-time 900 \
            -o "$AO_TMP/agh.tar.gz" "$ao_url" 2>"$AO_TMP/curl.err"; then
        audit "ext-agh-official download failed: $(tail -n 1 "$AO_TMP/curl.err" | cut -c1-160)"
        [ "$1" != repair ] || ao_note err "AdGuard Home не запускается" \
            "VWARD не смог скачать официальную сборку AdGuard Home (нет связи с GitHub). Попробует снова через сутки, или нажмите «Установить» на странице AdGuard Home."
        die download_failed
    fi
    [ "$(sha256sum "$AO_TMP/agh.tar.gz" | cut -d' ' -f1)" = "${ao_pin% *}" ] || { audit "ext-agh-official archive checksum mismatch"; die checksum_mismatch; }
    tar -xzf "$AO_TMP/agh.tar.gz" -C "$AO_TMP" 2>/dev/null || die unpack_failed
    rm -f "$AO_TMP/agh.tar.gz"
    ao_new=$(find "$AO_TMP" -type f -name AdGuardHome | head -n 1)
    [ -n "$ao_new" ] && [ "$(sha256sum "$ao_new" | cut -d' ' -f1)" = "${ao_pin#* }" ] || { audit "ext-agh-official binary checksum mismatch"; die checksum_mismatch; }
    chmod 0755 "$ao_new"
    "$ao_new" --version >/dev/null 2>&1 || { audit "ext-agh-official $AGH_OFFICIAL_VERSION does not run here"; die agh_build_broken; }
    echo "Контрольные суммы совпали, сборка запускается."

    dir="$EXT_BACKUP/$(date '+%Y%m%d-%H%M%S')-agh-official"
    mkdir -p "$dir" || die backup_failed
    [ ! -f "$ao_bin" ] || cp -a "$ao_bin" "$dir/AdGuardHome" || { rm -rf "${dir:?}"; die backup_failed; }
    audit "ext-agh-official ${ao_old:-broken} -> $AGH_OFFICIAL_VERSION backup=$dir"
    ao_init=${VWARD_AGH_INIT:-/opt/etc/init.d/S99adguardhome}
    # A first installation from «Компоненты» (fix.32): only the file; agh-component sets it up
    # and starts it itself.
    if [ "${VWARD_AGH_NOSTART:-0}" = 1 ] && [ -z "$ao_old" ]; then
        mkdir -p "$(dirname "$ao_bin")" && cp "$ao_new" "$ao_bin.vward-new" && mv -f "$ao_bin.vward-new" "$ao_bin" ||
            { rm -f "$ao_bin.vward-new"; die write_failed; }
        printf 'version=%s\narch=%s\nat=%s\nby=%s\n' "$AGH_OFFICIAL_VERSION" "$ao_arch" "$(date +%s)" "$1" > "$EXT_STATE/agh-official"
        ext_record adguardhome none "$AGH_OFFICIAL_VERSION" ok
        done_ok "ext-agh-official none -> $AGH_OFFICIAL_VERSION" changed
    fi
    AGH_PLANNED=1
    "$DNS_GUARD" planned 600 >/dev/null 2>&1 || :
    [ ! -x "$ao_init" ] || "$ao_init" stop </dev/null >/dev/null 2>&1 || :
    # Beside the target first, then renamed: a running file is never rewritten.
    mkdir -p "$(dirname "$ao_bin")" && cp "$ao_new" "$ao_bin.vward-new" && mv -f "$ao_bin.vward-new" "$ao_bin" ||
        { rm -f "$ao_bin.vward-new"; die write_failed; }
    [ ! -x "$ao_init" ] || "$ao_init" start </dev/null >/dev/null 2>&1 || :
    if ao_up; then
        printf 'version=%s\narch=%s\nat=%s\nby=%s\n' "$AGH_OFFICIAL_VERSION" "$ao_arch" "$(date +%s)" "$1" > "$EXT_STATE/agh-official"
        ext_upgradable || :
        ext_record adguardhome "${ao_old:-broken}" "$AGH_OFFICIAL_VERSION" ok
        [ "$1" != repair ] || ao_note ok "AdGuard Home снова работает" \
            "Установлена официальная сборка AdGuard Home $AGH_OFFICIAL_VERSION для процессора этого роутера; настройки и списки прежние. Прежний файл сохранён."
        echo "Установлено: AdGuard Home $AGH_OFFICIAL_VERSION"
        done_ok "ext-agh-official ${ao_old:-broken} -> $AGH_OFFICIAL_VERSION" changed
    fi
    # The new build does not stay up: a working old file goes back, a broken one is pointless.
    echo "AdGuard Home не запустился"
    if [ -n "$ao_old" ] && [ -f "$dir/AdGuardHome" ]; then
        cp -a "$dir/AdGuardHome" "$ao_bin.vward-new" && mv -f "$ao_bin.vward-new" "$ao_bin"
        [ ! -x "$ao_init" ] || "$ao_init" restart </dev/null >/dev/null 2>&1 || :
        ext_record adguardhome "$ao_old" "$AGH_OFFICIAL_VERSION" rolled_back
        die upgrade_rolled_back
    fi
    ext_record adguardhome broken "$AGH_OFFICIAL_VERSION" failed
    [ "$1" != repair ] || ao_note err "AdGuard Home не запускается" \
        "Официальная сборка AdGuard Home $AGH_OFFICIAL_VERSION установлена, но не запускается: вероятно, повреждены настройки AdGuard Home. Журнал: Система → Журналы."
    die agh_start_failed
}

op_ext_check() {
    ext_lock
    echo "Проверка пакетов Entware..."
    orc=0
    "$OPKG" update > "$EXT_STATE/opkg-update.log" 2>&1 || orc=$?
    ext_upgradable || die write_failed
    n=$(wc -l < "$EXT_STATE/upgradable.tsv" | tr -d ' ')
    if [ "$orc" -eq 0 ]; then echo "Пакеты: обновлений $n"; else echo "Пакеты: список скачан не полностью (opkg $orc), обновлений $n"; fi
    echo "Проверка прошивки Keenetic..."
    frc=0
    ext_firmware_refresh || frc=1
    if [ "$frc" -eq 0 ]; then
        "$JQ" -r '"Прошивка: " + .title + (if .update_available then ", есть обновление" else ", обновлений нет" end)' "$EXT_STATE/firmware.json"
    else
        echo "Прошивка: роутер не ответил"
    fi
    printf 'checked_at=%s\nopkg_rc=%s\nfirmware_ok=%s\n' "$(date +%s)" "$orc" "$((1 - frc))" > "$EXT_STATE/check.state"
    [ "$orc" -eq 0 ] || die feed_unavailable
    done_ok "ext-check upgradable=$n" changed
}

# ext_health: one line per check that passes now.
ext_health() {
    "$JQ" -n 1 >/dev/null 2>&1 && echo jq
    # The update engine checks VWARD's signatures with openssl (Ed25519): an Entware openssl
    # that crashes on it (3.5.5 on MIPS, Viva 2026-10-04) is taken back like any other failure.
    eh_t=$(mktemp -d /tmp/vward-ext-ossl.XXXXXX 2>/dev/null) && {
        printf 'vward' > "$eh_t/m"
        "${VWARD_OPENSSL_BIN:-openssl}" genpkey -algorithm ED25519 -out "$eh_t/k" >/dev/null 2>&1 &&
            "${VWARD_OPENSSL_BIN:-openssl}" pkeyutl -sign -inkey "$eh_t/k" -rawin -in "$eh_t/m" -out "$eh_t/s" >/dev/null 2>&1 &&
            "${VWARD_OPENSSL_BIN:-openssl}" pkeyutl -verify -inkey "$eh_t/k" -rawin -in "$eh_t/m" -sigfile "$eh_t/s" >/dev/null 2>&1 && echo openssl
        rm -rf "${eh_t:?}"
    }
    "${VWARD_CURL_BIN:-curl}" --version >/dev/null 2>&1 && echo curl
    [ -n "${VWARD_DNS_SERVER:-}" ] && "${VWARD_NSLOOKUP_BIN:-nslookup}" "${VWARD_HEALTH_HOST:-keenetic.com}" "$VWARD_DNS_SERVER" >/dev/null 2>&1 && echo dns
    [ -n "${VWARD_CONSOLE_PORT:-}" ] && "${VWARD_CURL_BIN:-curl}" --fail --silent --max-time 5 \
        "http://127.0.0.1:$VWARD_CONSOLE_PORT/cgi-bin/api.cgi?action=ping" 2>/dev/null | grep -q '"ok":true' && echo console
    return 0
}

# ext_restart PLAN_FILE: restart the enabled services of the packages in the plan.
ext_restart() {
    while IFS="$(printf '\t')" read -r rp_pkg rp_rest; do
        "$OPKG" files "$rp_pkg" 2>/dev/null
    done < "$1" | awk 'index($0, "/opt/etc/init.d/S") == 1 && substr($0, 17) ~ /^S[0-9][0-9]/' | sort -u |
    while IFS= read -r rp_init; do
        [ -x "$EXT_R$rp_init" ] && grep -q '^ENABLED=yes' "$EXT_R$rp_init" 2>/dev/null || continue
        echo "Перезапуск $(basename "$rp_init")"
        "$EXT_R$rp_init" restart </dev/null >/dev/null 2>&1 || true
    done
}

# ext_restore DIR: put the copied files back.  Copied beside the target first
# and renamed into place, so a running program (busybox itself) is never rewritten.
ext_restore() {
    rs_fail=0
    while IFS= read -r rs_f; do
        [ -e "$1/files/$rs_f" ] || [ -L "$1/files/$rs_f" ] || continue
        rs_tmp="$EXT_R/$rs_f.vward-restore.$$"
        mkdir -p "$(dirname "$EXT_R/$rs_f")" && cp -a "$1/files/$rs_f" "$rs_tmp" && mv -f "$rs_tmp" "$EXT_R/$rs_f" ||
            { rm -f "$rs_tmp"; rs_fail=1; }
    done < "$1/files.list"
    return "$rs_fail"
}

ext_record() {
    printf '%s\t%s\t%s\t%s\t%s\n' "$(date +%s)" "$1" "$2" "$3" "$4" >> "$EXT_STATE/history.tsv"
    tail -n 50 "$EXT_STATE/history.tsv" > "$EXT_STATE/history.tsv.tmp" && mv -f "$EXT_STATE/history.tsv.tmp" "$EXT_STATE/history.tsv"
}

# op_ext_upgrade PACKAGE CONFIRM
op_ext_upgrade() {
    valid_pkg "$1" || die invalid_value 64
    ext_lock
    line=$(awk -F'\t' -v p="$1" '$1 == p {print; exit}' "$EXT_STATE/upgradable.tsv" 2>/dev/null)
    [ -n "$line" ] || die not_upgradable
    from=$(printf '%s\n' "$line" | cut -f2); to=$(printf '%s\n' "$line" | cut -f3)
    ! ext_critical "$1" || [ "$2" = critical ] || die confirmation_required
    [ "$1" != busybox ] || die busybox_recovery_required 75
    free=$(opt_free_kb) || die space_unknown
    [ "$free" -ge "$EXT_MIN_FREE_KB" ] || die no_space
    load_profile_base

    dir="$EXT_BACKUP/$(date '+%Y%m%d-%H%M%S')-$1"
    mkdir -p "$dir" || die backup_failed
    # What opkg would change: the package and the dependencies it pulls up.
    # A failed dry-run must not be hidden by the awk/sed exit status.
    "$OPKG" upgrade --noaction "$1" > "$dir/plan.raw" 2>/dev/null || die package_plan_unverified 75
    awk '$1 == "Upgrading" && $3 == "on" {print $2 "\t" $6 "\t" $8}
         $1 == "Installing" {n = $2; v = $3; gsub(/[()]/, "", v); print n "\tnew\t" v}' "$dir/plan.raw" |
        sed 's/\.\.\.$//' > "$dir/plan.tsv"
    rm -f "$dir/plan.raw"
    awk -F'\t' -v p="$1" '$1 == p {f = 1} END {exit !f}' "$dir/plan.tsv" || die package_plan_unverified 75
    # Do not let a non-critical package pull an unprotected BusyBox upgrade.
    if awk -F'\t' '$1=="busybox" {f=1} END {exit !f}' "$dir/plan.tsv"; then
        die busybox_recovery_required 75
    fi
    echo "Будет обновлено:"; awk -F'\t' '{print "  " $1 ": " $2 " -> " $3}' "$dir/plan.tsv"
    while IFS="$(printf '\t')" read -r bp_pkg bp_rest; do
        valid_pkg "$bp_pkg" || continue
        "$OPKG" files "$bp_pkg" 2>/dev/null | grep '^/'
        for bp_info in "$EXT_R$OPKG_INFO/$bp_pkg".*; do [ -e "$bp_info" ] && echo "${bp_info#"$EXT_R"}"; done
    done < "$dir/plan.tsv" > "$dir/files.all"
    echo "$OPKG_STATUS" >> "$dir/files.all"
    while IFS= read -r bp_f; do [ -f "$EXT_R$bp_f" ] || [ -L "$EXT_R$bp_f" ] && printf '%s\n' "${bp_f#/}"; done < "$dir/files.all" | sort -u > "$dir/files.list"
    # A plain copy: BusyBox tar may be built without -T.
    while IFS= read -r bp_f; do
        mkdir -p "$dir/files/$(dirname "$bp_f")" && cp -a "$EXT_R/$bp_f" "$dir/files/$bp_f" || { rm -rf "${dir:?}"; die backup_failed; }
    done < "$dir/files.list"
    echo "Копия файлов: $(wc -l < "$dir/files.list" | tr -d ' ') шт."
    ext_health > "$dir/health.before"
    audit "ext-upgrade $1 $from -> $to backup=$dir"

    # AdGuard Home is about to be replaced: out of the DNS chain first, back at once after
    # (cleanup does it at any exit), nobody waits on a DNS being restarted.
    if grep -q '^adguardhome' "$dir/plan.tsv"; then
        AGH_PLANNED=1
        "$DNS_GUARD" planned 600 >/dev/null 2>&1 || :
    fi
    # AdGuard Home's settings (its rules, lists, clients and login) never go with an update:
    # a copy before, put back when the package replaced or dropped them (fix.32).
    eu_yaml=${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}
    eu_keep=
    if grep -q '^adguardhome' "$dir/plan.tsv" && [ -s "$EXT_R$eu_yaml" ]; then
        cp -a "$EXT_R$eu_yaml" "$dir/AdGuardHome.yaml.keep" && chmod 0600 "$dir/AdGuardHome.yaml.keep" && eu_keep=1
    fi
    urc=0
    "$OPKG" upgrade "$1" > "$dir/opkg.log" 2>&1 || urc=$?
    tail -n 5 "$dir/opkg.log"
    if [ -n "$eu_keep" ] && ! cmp -s "$dir/AdGuardHome.yaml.keep" "$EXT_R$eu_yaml"; then
        cp -a "$dir/AdGuardHome.yaml.keep" "$EXT_R$eu_yaml" && echo "Настройки AdGuard Home сохранены"
        audit "ext-upgrade $1 AdGuard Home settings put back after the package"
    fi
    ext_restart "$dir/plan.tsv"
    # Services need a moment after a restart.
    hw=0; while :; do
        ext_health > "$dir/health.after"
        missing=$(grep -vxF -f "$dir/health.after" "$dir/health.before" | tr '\n' ' ')
        [ -n "$missing" ] && [ "$hw" -lt "${VWARD_EXT_HEALTH_WAIT:-30}" ] || break
        sleep 5; hw=$((hw + 5))
    done
    if [ "$urc" -eq 0 ] && [ -z "$missing" ]; then
        ext_upgradable || true
        ext_record "$1" "$from" "$to" ok
        echo "Установлено: $1 $to"
        done_ok "ext-upgrade $1 $from -> $to" changed
    fi

    echo "Проверка не прошла (${missing:-opkg $urc}), возвращаю прежнюю версию"
    ext_restore "$dir" || { ext_record "$1" "$from" "$to" rollback_failed; die rollback_failed; }
    ext_restart "$dir/plan.tsv"
    ext_upgradable || true
    ext_record "$1" "$from" "$to" rolled_back
    die upgrade_rolled_back
}

# op_ext_auto agh|entware 0|1: install found updates automatically.
op_ext_auto() {
    case "$1" in agh) k=AGH_AUTO ;; entware) k=ENTWARE_AUTO ;; *) die invalid_value 64 ;; esac
    case "$2" in 0|1) ;; *) die invalid_value 64 ;; esac
    set_kv "$EXT_CONF" "$k" "$2" 0600 || done_ok "ext-auto $1=$2" unchanged
    done_ok "ext-auto $1=$2" changed
}

# op_firmware auto 0|1 | channel stable|preview|draft: Keenetic's own settings.
op_firmware() {
    ext_firmware_refresh || die router_unavailable
    case "$1" in
        auto)
            case "$2" in 0) cmd=disable; want=false ;; 1) cmd=enable; want=true ;; *) die invalid_value 64 ;; esac
            [ "$("$JQ" -r .auto_update "$EXT_STATE/firmware.json")" != "$want" ] || done_ok "firmware auto=$2" unchanged
            ndm "components auto-update $cmd" || die router_rejected ;;
        channel)
            case "$2" in stable|preview|draft) ;; *) die invalid_value 64 ;; esac
            [ "$("$JQ" -r .channel "$EXT_STATE/firmware.json")" != "$2" ] || done_ok "firmware channel=$2" unchanged
            ndm "components auto-update channel $2" || die router_rejected ;;
        *) die invalid_value 64 ;;
    esac
    save_router || die router_save_failed
    ext_firmware_refresh || true
    done_ok "firmware $1=$2" changed
}

# op_ext_daily: the daily check, then the updates the user left to VWARD.
op_ext_daily() {
    ext_lock
    ( trap - EXIT; op_ext_check ) || true
    cp -f "$EXT_STATE/upgradable.tsv" "$EXT_STATE/upgradable.tsv.daily" 2>/dev/null || : > "$EXT_STATE/upgradable.tsv.daily"
    kv_agh=0; kv_ent=0
    [ -r "$EXT_CONF" ] && {
        kv_agh=$(sed -n 's/^AGH_AUTO=//p' "$EXT_CONF" | tail -n 1)
        kv_ent=$(sed -n 's/^ENTWARE_AUTO=//p' "$EXT_CONF" | tail -n 1)
    }
    n=0
    while IFS="$(printf '\t')" read -r dp_pkg dp_from dp_to; do
        ext_critical "$dp_pkg" && continue
        case "$dp_pkg" in adguardhome-go) [ "$kv_agh" = 1 ] || continue ;; *) [ "$kv_ent" = 1 ] || continue ;; esac
        # Observation mode of the updates agent (fix.28.6): proposed, not installed.
        vward_agent_acts updates "ext-upgrade:$dp_pkg" "Установить обновление $dp_pkg $dp_from → $dp_to" || continue
        echo "Автоматически: $dp_pkg"
        ( trap - EXIT; op_ext_upgrade "$dp_pkg" auto ) || true
        n=$((n + 1))
    done 2>/dev/null < "$EXT_STATE/upgradable.tsv.daily"
    # The official AdGuard Home build: a newer pin from a VWARD release, when updates are automatic.
    if [ "$kv_agh" = 1 ] && [ -s "$EXT_STATE/agh-official" ] &&
       [ "$(sed -n 's/^version=//p' "$EXT_STATE/agh-official")" != "$AGH_OFFICIAL_VERSION" ] &&
       vward_agent_acts updates agh-official "Обновить AdGuard Home до $AGH_OFFICIAL_VERSION (официальная сборка)"; then
        echo "Автоматически: AdGuard Home $AGH_OFFICIAL_VERSION"
        ( trap - EXIT; op_ext_agh_official install ) || true
        n=$((n + 1))
    fi
    done_ok "ext-daily automatic=$n" changed
}

# ---------- Компоненты (fix.32) ----------
# One operation on a component at a time (COMP_LOCK). Its mark on the flash (COMP_PENDING) says
# what was being done; a power loss in the middle leaves it, and «component-recover» (the
# components agent after a reboot) finishes the same operation - each step can be repeated.
# A failed step undoes what this operation made and the reason goes to the journal.
COMP_ETC="$ETC/component-ops"
COMP_PENDING="$COMP_ETC/pending"
COMP_LOCK=${VWARD_COMPONENT_OP_LOCK:-/tmp/vward-component-op.lock}
COMP_LOCKED=0
COMP_UNDO=
AGH_DIR=${VWARD_AGH_DIR:-/opt/etc/AdGuardHome}
AGH_YAML=${VWARD_ADGUARD_CONFIG:-$AGH_DIR/AdGuardHome.yaml}
AGH_INIT_FILE=${VWARD_AGH_INIT:-/opt/etc/init.d/S99adguardhome}
AGH_OFF_FLAG=${VWARD_AGH_DISABLED:-$COMPONENT_STATE/adguardhome.disabled}
AGH_AUTH_FILE=${VWARD_ADS_AGH_AUTH_FILE:-/opt/etc/vward/ads-privacy-guard/agh-api.auth}
AGH_BACKUPS=${VWARD_AGH_BACKUPS:-/opt/var/backups/vward/adguardhome}
AGH_WEB_PORT=${VWARD_AGH_WEB_PORT:-3000}
AGH_DNS_PORT=${VWARD_AGH_DNS_PORT:-65053}

comp_begin() {
    mkdir -p "$COMP_ETC" || die write_failed
    dir_lock "$COMP_LOCK" || die component_busy 75
    echo $$ > "$COMP_LOCK/pid" 2>/dev/null
    COMP_LOCKED=1
    printf 'op=%s\nat=%s\n' "$1" "$(date +%s)" > "$COMP_PENDING.tmp" && mv -f "$COMP_PENDING.tmp" "$COMP_PENDING" || die write_failed
    audit "component-op $1 started"
}
# comp_end: done, the mark goes.
comp_end() { rm -f "$COMP_PENDING"; COMP_UNDO=; }
# comp_undo: run at exit of a failed operation - the steps registered by comp_will, newest first.
comp_undo() {
    [ -n "$COMP_UNDO" ] || return 0
    printf '%s\n' "$COMP_UNDO" | awk 'NF {a[++n] = $0} END {for (i = n; i > 0; i--) print a[i]}' |
        while IFS= read -r cu_cmd; do eval "$cu_cmd" >/dev/null 2>&1 || :; done
    audit "component-op rolled back"
    COMP_UNDO=
    rm -f "$COMP_PENDING"
}
comp_will() { COMP_UNDO="$COMP_UNDO
$1"; }

# port_free PORT: nobody listens on it (TCP or UDP, v4 or v6).
port_free() {
    pf_hex=$(printf '%04X' "$1")
    ! awk -v h=":$pf_hex" 'FNR > 1 && $2 ~ h "$" {f = 1} END {exit !f}' \
        "${VWARD_PROC_NET:-/proc/net}/tcp" "${VWARD_PROC_NET:-/proc/net}/tcp6" \
        "${VWARD_PROC_NET:-/proc/net}/udp" "${VWARD_PROC_NET:-/proc/net}/udp6" 2>/dev/null
}
# port_pick FROM: the first free port from FROM on (20 tries).
port_pick() {
    pp=$1
    while [ "$pp" -lt $(($1 + 20)) ]; do port_free "$pp" && { echo "$pp"; return 0; }; pp=$((pp + 1)); done
    return 1
}

agh_bin_now() { command -v vward_agh_binary >/dev/null 2>&1 && vward_agh_binary 2>/dev/null || { [ -x "$EXT_R/opt/sbin/AdGuardHome" ] && echo "$EXT_R/opt/sbin/AdGuardHome"; }; }
agh_running() { "${VWARD_PIDOF_BIN:-pidof}" AdGuardHome >/dev/null 2>&1; }
agh_wait() {
    aw=0
    while :; do
        "$@" && return 0
        [ "$aw" -lt "${VWARD_AGH_START_WAIT:-60}" ] || return 1
        sleep 2; aw=$((aw + 2))
    done
}
agh_stopped() { ! agh_running; }

# agh_init_write: Entware's own form of a start script, when the program came without one.
agh_init_write() {
    [ -f "$AGH_INIT_FILE" ] && return 0
    mkdir -p "$(dirname "$AGH_INIT_FILE")" || return 1
    cat > "$AGH_INIT_FILE.tmp" <<AGHINIT || return 1
#!/bin/sh
# Written by VWARD (Компоненты → AdGuard Home).
ENABLED=yes
PROCS=AdGuardHome
ARGS="--no-check-update -c $AGH_YAML -w $AGH_DIR"
PREARGS=""
DESC=\$PROCS
PATH=/opt/sbin:/opt/bin:/opt/usr/sbin:/opt/usr/bin:/usr/sbin:/usr/bin:/sbin:/bin
. /opt/etc/init.d/rc.func
AGHINIT
    chmod 0755 "$AGH_INIT_FILE.tmp" && mv -f "$AGH_INIT_FILE.tmp" "$AGH_INIT_FILE"
}

# agh_creds: the login VWARD keeps for AdGuard Home, else one the Panel passed in a file
# (VWARD_AGH_CRED_FILE, 0600, removed by the caller). VWARD never makes up an account.
agh_creds() {
    for ac in "${VWARD_AGH_CRED_FILE:-}" "$AGH_AUTH_FILE"; do
        [ -n "$ac" ] && [ -s "$ac" ] && [ ! -L "$ac" ] || continue
        ac_line=$(head -n 1 "$ac")
        case "$ac_line" in ?*:?*) printf '%s\n' "$ac_line"; return 0 ;; esac
    done
    return 1
}

# agh_wizard WEB DNS: the first-run setup of a fresh AdGuard Home with the owner's login,
# through its own setup API; the password goes by stdin, never argv.
agh_wizard() {
    aw_bin=$(agh_bin_now) || die agh_not_installed
    mkdir -p "$AGH_DIR" || die write_failed
    "$aw_bin" --no-check-update -c "$AGH_YAML" -w "$AGH_DIR" -p "$1" </dev/null >/dev/null 2>&1 &
    aw_pid=$!
    comp_will "kill $aw_pid"
    aw_base="http://127.0.0.1:$1/control/install"
    agh_wait "${VWARD_CURL_BIN:-curl}" --fail --silent --max-time 3 -o /dev/null "$aw_base/get_addresses" || { kill "$aw_pid" 2>/dev/null; die agh_start_failed; }
    aw_code=$(agh_creds | "$JQ" -Rc --argjson w "$1" --argjson d "$2" '
        (index(":")) as $i | {web: {ip: "0.0.0.0", port: $w}, dns: {ip: "0.0.0.0", port: $d},
         username: .[:$i], password: .[$i + 1:]}' |
        "${VWARD_CURL_BIN:-curl}" --silent --max-time 30 -o /dev/null -w '%{http_code}' -H 'Content-Type: application/json' --data-binary @- "$aw_base/configure" 2>/dev/null)
    [ "$aw_code" = 200 ] || { kill "$aw_pid" 2>/dev/null; audit "agh-component wizard http=$aw_code"; die agh_setup_failed; }
    agh_wait test -s "$AGH_YAML" || { kill "$aw_pid" 2>/dev/null; die agh_setup_failed; }
    kill "$aw_pid" 2>/dev/null; agh_wait agh_stopped || kill -9 "$aw_pid" 2>/dev/null
    wait "$aw_pid" 2>/dev/null || :
}

# agh_backup: a copy of AdGuard Home's settings (its rules, lists and clients live there).
agh_backup() {
    [ -s "$AGH_YAML" ] || return 0
    ab_dir="$AGH_BACKUPS/$(date '+%Y%m%d-%H%M%S')"
    mkdir -p "$ab_dir" && cp -a "$AGH_YAML" "$ab_dir/AdGuardHome.yaml" || die backup_failed
    chmod 0600 "$ab_dir/AdGuardHome.yaml"
    ls -1d "$AGH_BACKUPS"/*/ 2>/dev/null | sort | head -n -5 | while IFS= read -r ab_old; do rm -rf "${ab_old:?}"; done
    echo "Копия настроек AdGuard Home: $ab_dir"
    audit "agh-component backup $ab_dir"
}

# Smart DNS domains held by AdGuard Home go to Keenetic's own Smart DNS while it is off
# (8 lines at most there): the list is kept to take them back.
AGH_SDNS_MOVED="$COMP_ETC/agh-smartdns.moved"
agh_smartdns_out() {
    command -v vward_agh_smartdns_domains >/dev/null 2>&1 || return 0
    vward_agh_smartdns_domains | awk '!s[$0]++' > "$COMP_ETC/agh-smartdns.all" || return 0
    : > "$AGH_SDNS_MOVED.tmp"
    so_n=0 so_left=0
    while IFS= read -r so_d; do
        [ -n "$so_d" ] || continue
        if [ "$(sh "$0" smartdns-keenetic add "$so_d" 2>/dev/null | tail -n 1)" = result=changed ]; then
            echo "$so_d" >> "$AGH_SDNS_MOVED.tmp"; so_n=$((so_n + 1))
        else
            so_left=$((so_left + 1))
        fi
    done < "$COMP_ETC/agh-smartdns.all"
    mv -f "$AGH_SDNS_MOVED.tmp" "$AGH_SDNS_MOVED"
    rm -f "$COMP_ETC/agh-smartdns.all"
    echo "smartdns_moved=$so_n smartdns_left=$so_left"
}
agh_smartdns_back() {
    [ -s "$AGH_SDNS_MOVED" ] || return 0
    while IFS= read -r sb_d; do
        [ -z "$sb_d" ] || sh "$0" smartdns-keenetic remove "$sb_d" >/dev/null 2>&1 || :
    done < "$AGH_SDNS_MOVED"
    rm -f "$AGH_SDNS_MOVED"
}

agh_off_steps() {
    # DNS first: Keenetic must not point at a program that stops.
    [ ! -x "$DNS_GUARD" ] || "$DNS_GUARD" release >/dev/null 2>&1 || die dns_release_failed
    comp_will "[ ! -x '$DNS_GUARD' ] || '$DNS_GUARD' apply"
    : > "$AGH_OFF_FLAG"
    comp_will "rm -f '$AGH_OFF_FLAG'; [ ! -f '$AGH_INIT_FILE' ] || { chmod 0755 '$AGH_INIT_FILE'; '$AGH_INIT_FILE' start; }"
    [ ! -x "$AGH_INIT_FILE" ] || "$AGH_INIT_FILE" stop </dev/null >/dev/null 2>&1 || :
    agh_wait agh_stopped || { "${VWARD_KILLALL_BIN:-killall}" AdGuardHome 2>/dev/null; agh_wait agh_stopped || die agh_stop_failed; }
    # Not started at boot either: Entware skips a start script that is not executable.
    [ ! -f "$AGH_INIT_FILE" ] || chmod 0644 "$AGH_INIT_FILE"
    agh_smartdns_out
}
agh_on_steps() {
    [ -f "$AGH_INIT_FILE" ] || agh_init_write || die write_failed
    chmod 0755 "$AGH_INIT_FILE"
    rm -f "$AGH_OFF_FLAG"
    agh_running || "$AGH_INIT_FILE" start </dev/null >/dev/null 2>&1 || :
    agh_wait agh_running || die agh_start_failed
    agh_smartdns_back
    # Back into Keenetic's DNS chain on the guard's next look once it answers.
    [ ! -x "$DNS_GUARD" ] || "$DNS_GUARD" apply >/dev/null 2>&1 || :
}

# agh-component install|enable|disable|remove|reset|reinstall [backup]
op_agh_component() {
    case "$1" in install|enable|disable|remove|reset|reinstall) ;; *) die invalid_operation 64 ;; esac
    case "${2:-}" in ''|backup|nobackup) ;; *) die invalid_value 64 ;; esac
    load_profile_base
    comp_begin "agh-$1${2:+ $2}"
    case "$1" in
        disable)
            agh_bin_now >/dev/null || die agh_not_installed
            agh_off_steps
            comp_end
            vward_note info "AdGuard Home выключен" "DNS роутера идёт без AdGuard Home, реклама не блокируется. Домены Smart DNS перенесены в Keenetic, сколько поместилось (до 8)." d-agh 2>/dev/null || :
            done_ok "agh-component disable" changed ;;
        enable)
            agh_bin_now >/dev/null || die agh_not_installed
            agh_on_steps
            comp_end
            done_ok "agh-component enable" changed ;;
        install|reinstall|reset)
            # Checks before anything is changed: the build for this processor, the space, the ports.
            ai_arch=$(agh_official_arch) && [ -n "$(agh_official_pin "$ai_arch")" ] ||
                { RELAY_REASON="uname=$(uname -m 2>/dev/null) arch=${ai_arch:-none}"; die agh_no_build; }
            ai_had=$(agh_bin_now) || ai_had=
            [ "$1" = install ] || [ -n "$ai_had" ] || die agh_not_installed
            [ "$1" != install ] || [ -z "$ai_had" ] || [ ! -s "$AGH_YAML" ] || { comp_end; done_ok "agh-component install: installed already" unchanged; }
            if [ -z "$ai_had" ]; then free=$(opt_free_kb) || die space_unknown; [ "$free" -ge "$AGH_OFFICIAL_MIN_FREE_KB" ] || die no_space; fi
            # A new setup of AdGuard Home needs the owner's login: kept by VWARD or given now.
            ai_need=1; [ ! -s "$AGH_YAML" ] || [ "$1" = reset ] || ai_need=0
            [ "$ai_need" = 0 ] || agh_creds >/dev/null || die agh_credentials_required
            [ "${2:-}" != backup ] || agh_backup
            if [ "$1" = reinstall ] || [ "$1" = reset ]; then
                [ ! -x "$DNS_GUARD" ] || "$DNS_GUARD" release >/dev/null 2>&1 || :
                [ ! -x "$AGH_INIT_FILE" ] || "$AGH_INIT_FILE" stop </dev/null >/dev/null 2>&1 || :
                agh_wait agh_stopped || "${VWARD_KILLALL_BIN:-killall}" AdGuardHome 2>/dev/null || :
            fi
            if [ "$1" = reset ] && [ -s "$AGH_YAML" ]; then
                # Settings out of the way (kept beside, put back if the new setup fails).
                mv -f "$AGH_YAML" "$AGH_YAML.vward-reset" || die write_failed
                comp_will "mv -f '$AGH_YAML.vward-reset' '$AGH_YAML'"
            fi
            if [ -z "$ai_had" ] || [ "$1" = reinstall ]; then
                [ -n "$ai_had" ] || comp_will "rm -f '$EXT_R/opt/sbin/AdGuardHome'"
                ai_out=$(VWARD_AGH_NOSTART=$([ -z "$ai_had" ] && echo 1 || echo 0) sh "$0" ext-agh-official install 2>/dev/null | tail -n 1)
                case "$ai_out" in result=*) ;; *) RELAY_REASON=${ai_out#error=}; die "${ai_out#error=}" ;; esac
            fi
            if [ ! -f "$AGH_INIT_FILE" ]; then comp_will "rm -f '$AGH_INIT_FILE'"; agh_init_write || die write_failed; fi
            if [ ! -s "$AGH_YAML" ]; then
                ai_web=$(port_pick "$AGH_WEB_PORT") || die no_free_port
                ai_dns=$(port_pick "$AGH_DNS_PORT") || die no_free_port
                comp_will "rm -f '$AGH_YAML'"
                agh_wizard "$ai_web" "$ai_dns"
                # The login the owner gave is the one VWARD keeps (as «Подключить VWARD»).
                if [ -n "${VWARD_AGH_CRED_FILE:-}" ] && [ -s "$VWARD_AGH_CRED_FILE" ]; then
                    mkdir -p "$(dirname "$AGH_AUTH_FILE")" && (umask 077; head -n 1 "$VWARD_AGH_CRED_FILE" > "$AGH_AUTH_FILE.tmp") &&
                        chmod 0600 "$AGH_AUTH_FILE.tmp" && mv -f "$AGH_AUTH_FILE.tmp" "$AGH_AUTH_FILE" || die write_failed
                fi
                echo "Веб-интерфейс AdGuard Home: порт $ai_web, DNS: порт $ai_dns"
            fi
            agh_on_steps
            rm -f "$AGH_YAML.vward-reset"
            # Ad blocking back on when VWARD switched it off with the program.
            if grep -q "(with adguardhome)\$" "$COMPONENT_STATE/ads-privacy-guard.disabled" 2>/dev/null; then sh "$0" component ads-privacy-guard 1 >/dev/null 2>&1 || :; fi
            comp_end
            vward_note ok "AdGuard Home работает" "Программа установлена и подключена к VWARD: Keenetic начнёт отправлять в неё DNS-запросы в течение нескольких минут." d-agh 2>/dev/null || :
            done_ok "agh-component $1" changed ;;
        remove)
            agh_bin_now >/dev/null || [ -f "$AGH_INIT_FILE" ] || die agh_not_installed
            [ "${2:-}" != backup ] || agh_backup
            agh_off_steps
            for ar_b in $(agh_bin_now) "$EXT_R/opt/sbin/AdGuardHome" "$EXT_R/opt/bin/AdGuardHome"; do rm -f "$ar_b"; done
            rm -f "$AGH_INIT_FILE" "$AGH_OFF_FLAG" "$EXT_STATE/agh-official"
            [ ! -d "$AGH_DIR" ] || rm -rf "${AGH_DIR:?}"
            # Ad blocking has nothing to work with: off, with a note it went with the program.
            if [ ! -e "$COMPONENT_STATE/ads-privacy-guard.disabled" ]; then
                sh "$0" component ads-privacy-guard 0 >/dev/null 2>&1 &&
                    printf 'disabled from VWARD Panel %s (with adguardhome)\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$COMPONENT_STATE/ads-privacy-guard.disabled" 2>/dev/null || :
            fi
            comp_end
            vward_note warn "AdGuard Home удалён" "Реклама выключена: ей нужен AdGuard Home. Домены Smart DNS перенесены в Keenetic, сколько поместилось (до 8). Установить снова: Компоненты → AdGuard Home." d-agh 2>/dev/null || :
            done_ok "agh-component remove" changed ;;
    esac
}

# smartdns-keenetic add|remove DOMAIN: only Keenetic's own Smart DNS line (AdGuard Home off).
# smartdns-feature 1|0: the owner's switch «Smart DNS». On: only with a server set that answers
# (the reason otherwise); the Keenetic limit of 8 rows stays with each write. Off: the switch first
# (nothing new is written from then on), then VWARD's own rows of its server go from Keenetic and
# AdGuard Home by its address, with the rollback of «smartdns-server clear»; the server address stays
# for a later «on»; rows of other servers, NextDNS, the owner's name servers are not touched.
op_smartdns_feature() {
    case "$1" in 0|1) ;; *) die invalid_value 64 ;; esac
    sf_url=$(awk -F= '$1 == "SMARTDNS_URL" {print substr($0, index($0, "=") + 1); exit}' "$SMARTDNS_CONF" 2>/dev/null)
    if [ "$1" = 1 ]; then
        smartdns_on && done_ok "smartdns-feature 1" unchanged
        [ -n "$sf_url" ] || die smartdns_not_configured
        load_profile_base
        VWARD_DOH_ALIVE_FORCE=1 vward_doh_alive "$sf_url"; sf_alive=$?
        case "$sf_alive" in 0) ;; 1) die smartdns_dead ;; *) die smartdns_unknown ;; esac
    else
        smartdns_on || [ -n "$(sf_rows_left)" ] || done_ok "smartdns-feature 0" unchanged
    fi
    new_tmp "$SMARTDNS_SWITCH" || die write_failed
    printf '%s\n' "$1" > "$TMPFILE" || die write_failed
    install_tmp "$SMARTDNS_SWITCH" 0644 || die write_failed
    [ "$1" = 0 ] || done_ok "smartdns-feature 1" changed
    # Off: VWARD's own rows of its server, by its address (the same journal and rollback as the
    # Panel's «clear»), the address kept.
    [ -n "$sf_url" ] || done_ok "smartdns-feature 0" changed
    sf_out=$(printf '%s\n' "$sf_url" | VWARD_SMARTDNS_SELECTOR=1 VWARD_SMARTDNS_KEEP_URL=1 sh "$0" smartdns-server clear 2>/dev/null); sf_rc=$?
    printf '%s\n' "$sf_out" | grep '^cleared=' || :
    [ "$sf_rc" = 0 ] || die "$(printf '%s\n' "$sf_out" | sed -n 's/^error=//p' | tail -n 1 | tr -cd 'a-z0-9_')" "$sf_rc"
    done_ok "smartdns-feature 0" changed
}
# sf_rows_left: VWARD's server still has rows in Keenetic (a switch already off with rows left).
sf_rows_left() {
    sl_url=$(awk -F= '$1 == "SMARTDNS_URL" {print substr($0, index($0, "=") + 1); exit}' "$SMARTDNS_CONF" 2>/dev/null)
    [ -n "$sl_url" ] || return 0
    load_profile_base; snapshot
    doh_lines | awk -v u="$sl_url" '$3 == u && $(NF-1) == "domain"' | head -n 1
}

op_smartdns_keenetic() {
    case "$1" in add|remove) ;; *) die invalid_operation 64 ;; esac
    valid_domain "$2" || die invalid_domain 64
    keenetic_smartdns "$1" "$2"
    done_ok "smartdns-keenetic $1 $2" changed
}

# ---- Modules: AmneziaWG, VLESS ----
# module-component awg|vless disable [TUNNEL] | enable: the module's tunnels off (the
# agent leaves them off), their lists and subnets to the default tunnel and back on enable.
# The default tunnel itself in the module: TUNNEL takes over as the default (with all its
# routes). A module toggle alone cannot authorize bypass of VPN routes.
MOD_FLAG() { echo "$COMPONENT_STATE/module-$1.disabled"; }
mod_tunnels() {
    case "$1" in awg) mt_f=$AWG_TUNNELS ;; vless) mt_f=$VLESS_TUNNELS ;; *) return 1 ;; esac
    [ -f "$mt_f" ] && awk -F '\t' '$2 ~ /^[A-Za-z0-9_.-]+$/ {print $2}' "$mt_f"
}
op_package_install() {
    case "$1:$2" in dnsmasq-full:install|sing-box-go:install) ;; *) die invalid_operation 64 ;; esac
    pi_lib=${VWARD_ENTWARE_LIB:-/opt/lib/vward/vward-entware-pkg.sh}
    [ -r "$pi_lib" ] || die package_manager_unavailable
    . "$pi_lib"
    pi_out=$(vward_entware_install_manual "$1" 2>/dev/null); pi_rc=$?
    pi_last=$(printf '%s\n' "$pi_out" | tail -n 1)
    if [ "$pi_rc" = 0 ]; then
        case "$pi_last" in *"$(printf '\t')done"*) done_ok "package-install $1 disabled" changed ;;
            *"$(printf '\t')unchanged"*) done_ok "package-install $1" unchanged ;; esac
    fi
    RELAY_REASON=$(printf '%s\n' "$pi_last" | cut -f3 | tr -cd 'A-Za-z0-9_.:-')
    [ "$pi_rc" != 3 ] || die package_recovery_required 75
    die package_install_refused 75
}

op_module_component() {
    case "$1" in awg|vless) ;; *) die invalid_component 64 ;; esac
    # Install (owner 02.11, «Управление»): the AmneziaWG program, the same download the engine does
    # by itself for the first tunnel (signed sums, checked); tunnels and routes are not touched.
    case "$1:$2" in
      awg:update-pinned|vless:update-pinned)
        case "${3:-}" in ''|*[!0-9a-f]*) die invalid_candidate 64 ;; esac
        [ "${#3}" -eq 64 ] || die invalid_candidate 64
        mi_engine=$AWG_ENGINE
        if [ "$1" = vless ]; then
            mi_engine=$VLESS_ENGINE
            [ ! -s "$VLESS_TUNNELS" ] || die engine_in_use 75
            command -v unzip >/dev/null 2>&1 || command -v busybox >/dev/null 2>&1 || die unzip_unavailable
        else
            [ ! -s "$AWG_TUNNELS" ] || die engine_in_use 75
        fi
        [ -x "$mi_engine" ] || die engine_unavailable
        mi_out=$("$mi_engine" install-pinned "$3" 2>/dev/null | tail -n 1)
        case "$mi_out" in result=changed) done_ok "module-component $1 update-pinned" changed ;; esac
        mi_err=${mi_out#error=}; case "$mi_err" in ''|*[!a-z0-9_]*) mi_err=helper_failed ;; esac
        die "$mi_err"
        ;;
      awg:install|vless:install)
        mi_engine=$AWG_ENGINE
        if [ "$1" = vless ]; then
            mi_engine=$VLESS_ENGINE
            [ ! -s "$VLESS_TUNNELS" ] || die engine_in_use 75
            [ ! -x "${VWARD_VLESS_SHARE:-/opt/share/vward/vless-engine}/xray" ] || done_ok "module-component vless install" unchanged
            command -v unzip >/dev/null 2>&1 || command -v busybox >/dev/null 2>&1 || die unzip_unavailable
        fi
        [ -x "$mi_engine" ] || die engine_unavailable
        mi_action=install-fresh; [ "$1" != vless ] || mi_action=install
        mi_out=$("$mi_engine" "$mi_action" 2>/dev/null | tail -n 1)
        case "$mi_out" in result=changed|result=unchanged) done_ok "module-component $1 install" "${mi_out#result=}" ;; esac
        mi_err=${mi_out#error=}; case "$mi_err" in ''|*[!a-z0-9_]*) mi_err=helper_failed ;; esac
        die "$mi_err"
        ;;
    esac
    case "$2" in enable|disable) ;; *) die invalid_operation 64 ;; esac
    # This also covers old clients calling the helper directly. Do not create
    # a new pending operation or migrate any route for a rejected request.
    [ "$2:${3:-}" != disable:direct ] || die default_tunnel_in_module 64
    load_profile_base
    mc_flag=$(MOD_FLAG "$1") mc_saved="$COMP_ETC/module-$1.routes"
    if [ "$2" = disable ]; then
        mc_list=$(mod_tunnels "$1")
        mc_to=$VWARD_TUNNEL_INTERFACE
        case " $(echo $mc_list) " in *" $VWARD_TUNNEL_INTERFACE "*)
            vward_valid_ndm_name "${3:-}" || die default_tunnel_in_module 64
            mc_to=$3
            case " $(echo $mc_list) " in *" $mc_to "*) die invalid_tunnel 64 ;; esac ;;
        esac
        # The old sequence moved lists/DNS before the later down check.
        # Check the whole planned set first; each live move checks again while
        # holding its route lock. Unknown protection/flags are not rewritten.
        for mc_t in $mc_list; do
            tunnel_survivor_check "$mc_t" "$mc_to" || die tunnel_survivor_unverified 75
        done
        if [ -n "$mc_list" ]; then
            snapshot
            for mc_t in $mc_list; do
                tunnel_move_route_policy_check "$mc_t" || die tunnel_route_policy_unverified 75
            done
        fi
    fi
    comp_begin "module-$1-$2${3:+ $3}"
    if [ "$2" = disable ]; then
        case " $(echo $mc_list) " in
            *" $VWARD_TUNNEL_INTERFACE "*)
                case "${3:-}" in
                    ''|*[!A-Za-z0-9_.-]*) die default_tunnel_in_module 64 ;;
                    *) case " $(echo $mc_list) " in *" $3 "*) die invalid_tunnel 64 ;; esac
                       mc_out=$(sh "$0" tunnel "$3" all 2>/dev/null | tail -n 1)
                       case "$mc_out" in result=*) ;; *) die "${mc_out#error=}" ;; esac
                       load_profile_base ;;
                esac ;;
        esac
        # Where each list and subnet of the module's tunnels was: kept to bring it back.
        snapshot
        : > "$mc_saved.tmp"
        for mc_t in $mc_list; do
            awk -v i="$mc_t" '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
                ctx && $1 == "route" && $2 == "object-group" && $4 == i {print "list\t" $3 "\t" i}' "$RUNCFG" >> "$mc_saved.tmp"
            awk -v i="$mc_t" "$ROUTE_AWK"' $1 == "ip" && $2 == "route" && rdev() == i {print "net\t" $3 " " rmask() "\t" i}' "$RUNCFG" >> "$mc_saved.tmp"
        done
        [ -s "$mc_saved" ] && [ ! -s "$mc_saved.tmp" ] && rm -f "$mc_saved.tmp" || mv -f "$mc_saved.tmp" "$mc_saved"
        mc_moved=0
        for mc_t in $mc_list; do
            [ "$mc_t" != "$VWARD_TUNNEL_INTERFACE" ] || continue
            mc_out=$(sh "$0" tunnel-delete "$mc_t" vpn move-live 2>/dev/null | tail -n 1)
            case "$mc_out" in result=changed) mc_moved=$((mc_moved + 1)) ;; result=*) ;; *) die "${mc_out#error=}" ;; esac
            mc_out=$(sh "$0" tunnel-state down "$mc_t" 2>/dev/null | tail -n 1)
            case "$mc_out" in result=*) ;; *) die "${mc_out#error=}" ;; esac
        done
        : > "$mc_flag"
        comp_end
        done_ok "module-component $1 disable tunnels=$(echo $mc_list | wc -w) moved=$mc_moved" changed
    fi
    rm -f "$mc_flag"
    for mc_t in $(mod_tunnels "$1"); do
        [ "$mc_t" != "$VWARD_TUNNEL_INTERFACE" ] || continue
        mc_out=$(sh "$0" tunnel-state up "$mc_t" 2>/dev/null | tail -n 1)
        case "$mc_out" in result=*) ;; *) die "${mc_out#error=}" ;; esac
    done
    # The lists and subnets go back where they were, while they are still on the default tunnel.
    if [ -s "$mc_saved" ]; then
        snapshot
        mc_tab=$(printf '\t')
        while IFS="$mc_tab" read -r mc_k mc_v mc_t; do
            case "$mc_k" in
                list) [ "$(group_route "$mc_v" | cut -f1)" = "$VWARD_TUNNEL_INTERFACE" ] || continue
                      sh "$0" domain-list "$mc_v" "$mc_t" >/dev/null 2>&1 || : ;;
                net) mc_net=${mc_v% *} mc_mask=${mc_v#* }
                     subnet_present "$mc_net" "$mc_mask" "$VWARD_TUNNEL_INTERFACE" || continue
                     mc_len=$(echo "$mc_mask" | awk -F. '{b = 0; for (i = 1; i <= 4; i++) {x = $i; while (x >= 128) {b++; x = (x - 128) * 2}} print b}')
                     sh "$0" tunnel-subnet "$VWARD_TUNNEL_INTERFACE" remove "$mc_net/$mc_len" >/dev/null 2>&1 &&
                         sh "$0" tunnel-subnet "$mc_t" add "$mc_net/$mc_len" >/dev/null 2>&1 || : ;;
            esac
        done < "$mc_saved"
        rm -f "$mc_saved"
    fi
    comp_end
    done_ok "module-component $1 enable" changed
}

# component-recover now: after a reboot, an operation the power cut in the middle is done again.
op_component_recover() {
    [ -s "$COMP_PENDING" ] || done_ok "component-recover nothing" unchanged
    cr_op=$(sed -n 's/^op=//p' "$COMP_PENDING")
    # Keep unresolved historical requests as evidence. Do not replay an old
    # module disable that would have used WAN, or erase its recovery record.
    case "$cr_op" in 'module-awg-disable direct'|'module-vless-disable direct') die default_tunnel_in_module 64 ;; esac
    rm -f "$COMP_PENDING"
    audit "component-recover $cr_op"
    # The operation runs as a helper of its own: this one lets go of its admission first.
    command -v vward_admission_leave >/dev/null 2>&1 && vward_admission_leave 2>/dev/null
    case "$cr_op" in
        agh-disable|agh-enable|agh-remove) exec sh "$0" agh-component "${cr_op#agh-}" nobackup ;;
        agh-install*|agh-reinstall*|agh-reset*) cr_a=${cr_op#agh-}; exec sh "$0" agh-component "${cr_a%% *}" nobackup ;;
        module-awg-*|module-vless-*) cr_m=${cr_op#module-}; cr_w=${cr_m#*-}; exec sh "$0" module-component "${cr_m%%-*}" ${cr_w} ;;
    esac
    done_ok "component-recover unknown" unchanged
}

# ---------- Entry ----------

# An uploaded .conf goes away with the helper whatever happens next, a refused
# or failed call included: it holds the tunnel's private key.
if [ "${1:-}" = tunnel-conf ]; then
    case "${3:-}" in /*) [ ! -f "$3" ] || [ -L "$3" ] || CONF_FILE=$3 ;; esac
fi
[ "$#" -ge 2 ] && [ "$#" -le 5 ] || die usage 64
OP=$1; shift
case "$OP" in
    tunnel-guard|tunnel-fallback|tunnel-return|wan-guard|update-feed|adaptive-mode|adaptive-ads|adaptive-dnsblock|adaptive-dns-auto|classifier|console-auth|console-devices|smartdns-guard|backup-create|backup-restore|backup-delete|backup-period|ext-check|ext-daily|ext-agh-official|policy-group|services-refresh|cleanup|reset|smartdns-server|smartdns-store|smartdns-feature|routing-root) [ "$#" -eq 1 ] || die usage 64 ;;
    portable-list-plan) [ "$#" -eq 1 ] || die usage 64 ;;
    tunnel) [ "$#" -ge 1 ] && [ "$#" -le 2 ] || die usage 64 ;;
    console-keendns) [ "$#" -ge 1 ] && [ "$#" -le 2 ] || die usage 64 ;;
    tunnel-conf) [ "$#" -ge 2 ] && [ "$#" -le 4 ] || die usage 64 ;;
    tunnel-subnet|list-domain) [ "$#" -eq 3 ] || die usage 64 ;;
    tunnel-delete) [ "$#" -eq 2 ] || [ "$#" -eq 3 ] || die usage 64 ;;
    vless-last-preview) [ "$#" -eq 1 ] || die usage 64 ;;
    vless-server) [ "$#" -ge 2 ] && [ "$#" -le 4 ] || die usage 64 ;;
    service) [ "$#" -eq 2 ] || [ "$#" -eq 3 ] || { [ "$#" -eq 4 ] && { [ "$1" = reference ] || [ "$1" = on ]; }; } || die usage 64 ;;
    ai) [ "$#" -eq 2 ] || [ "$#" -eq 3 ] || die usage 64 ;;
    wifi-host) [ "$#" -eq 3 ] || die usage 64 ;;
    list) [ "$#" -eq 2 ] || [ "$#" -eq 3 ] || { [ "$#" -eq 4 ] && [ "$1" = move ]; } || die usage 64 ;;
    agh-component|module-component) [ "$#" -ge 1 ] && [ "$#" -le 3 ] || die usage 64 ;;
    doh-intent) case "$1:$#" in show:1|bind:4|clear:4) ;; *) die usage 64;; esac ;;
    doh-catalog) [ "$#" -eq 3 ] || { [ "$#" -eq 1 ] && [ "$1" = show ]; } || die usage 64 ;;
    smartdns-keenetic) [ "$#" -eq 2 ] || die usage 64 ;;
    component-recover) [ "$#" -eq 1 ] || die usage 64 ;;
    service-recover) [ "$#" -ge 1 ] && [ "$#" -le 2 ] || die usage 64 ;;
    *) [ "$#" -eq 2 ] || die usage 64 ;;
esac
ARG1=$(printf '%s' "$1" | tr 'A-Z' 'a-z')
ARG2=${2:-}
case "$OP" in portable-import|wifi|update|wan-param|tunnel|policy-group|domain-list|domain-list-watch|list-adopt|list-mode|tunnel-conf|tunnel-delete|vless-last-preview|tunnel-subnet|backup-restore|wifi-host|service-recover) ARG1=$1 ;; esac
case "$OP" in ext-upgrade|ext-auto|firmware) ARG2=$(printf '%s' "$ARG2" | tr 'A-Z' 'a-z') ;; esac
ARG3=${3:-}
ARG4=${4:-}
case "$OP" in route-domain|force-vpn|adaptive|smartdns-domain) ARG2=$(printf '%s' "$ARG2" | tr 'A-Z' 'a-z') ;; esac
case "$OP" in list-domain) ARG3=$(printf '%s' "$ARG3" | tr 'A-Z' 'a-z') ;; esac

[ "$OP:$ARG1" != doh-intent:show ] || { dint_op show; exit $?; }
[ "$OP:$ARG1" != doh-catalog:show ] || { dcat_show; exit $?; }
[ "$OP:$ARG1" != smartdns-store:show ] || { smartdns_store_show; exit $?; }
# Pure computation for an authenticated CGI's advisory preview. Deliberately
# before runtime locks/admission: the command has no native reader or writer.
if [ "$OP" = portable-list-plan ]; then
    [ "$#" -eq 1 ] && [ "$ARG1" = preview ] || die usage 64
    portable_list_plan_json
    exit $?
fi


# VWARD switched off as a whole («Отключить VWARD»): nothing changes until it is on again
# (a copy of the settings and a look for updates of other software are no change).
case "$OP" in backup-create|ext-check|journal|cleanup) ;; *) [ ! -e "$COMPONENT_STATE/vward.off" ] || die vward_off 75 ;; esac

ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$ADMISSION_LIB" ] || die admission_unavailable
. "$ADMISSION_LIB"
command -v vward_agent_acts >/dev/null 2>&1 || vward_agent_acts() { return 0; }
vward_admission_enter console-config || die updater_busy 75
routing_live_dispatch
routing_root0_dispatch
routing_operation_check
if [ "$OP" = vless-last-preview ]; then vless_last_preview "$ARG1"; fi
if [ "$OP" = tunnel-delete ] && [ "$ARG2" = wait ]; then
    case "$ARG1" in OpkgTun[0-9]) op_vless_last_delete "$ARG1" "$ARG3" ;; esac
fi
if [ "$OP" = tunnel-delete ] && [ "$ARG2" = resume ]; then
    case "$ARG1" in OpkgTun[0-9]) op_vless_last_continue "$ARG1" "$ARG3" resume ;; *) op_last_tunnel_resume "$ARG1" "$ARG3" ;; esac
fi
# The retry is a distinct, same-token action under the shared native lock;
# only it may examine its own first-tunnel pending journal. Every other
# native writer still encounters the existing recovery gate.
if [ "$OP" = tunnel-delete ] && { [ "$ARG2" = wait ] || [ "$ARG2" = pause ]; } &&
    [ -f "${VWARD_DEVICE_CONFIG:-$ETC/device.conf}" ]; then
    lr_pc=${VWARD_DEVICE_CONFIG:-$ETC/device.conf}
    if [ -f "${lr_pc%/*}/first-tunnel.pending/last-delete" ]; then
        lr_op=delete; [ "$ARG2" != pause ] || lr_op=pause
        if [ "$lr_op" = pause ] && [ "$(cat "${lr_pc%/*}/first-tunnel.pending/kind" 2>/dev/null)" = vless ]; then
            op_vless_last_continue "$ARG1" "$ARG3" pause
        fi
        op_last_tunnel_retry "$ARG1" "$ARG3" "$lr_op"
    fi
fi

# Register every descendant before it can write. If its original AI parent died
# before registration, refuse even when a retry has already acquired the intent.
if [ -n "${VWARD_AI_CHILD_DIR:-}" ]; then
    case "$VWARD_AI_CHILD_DIR" in "$BACKUP_DIR"/service-transactions/txn.??????) ;; *) die service_recovery_required 75 ;; esac
    [ -f "$VWARD_AI_CHILD_DIR/ai" ] && [ -f "$VWARD_AI_CHILD_DIR/pending" ] || die service_recovery_required 75
    mkdir -p "$VWARD_AI_CHILD_DIR/children" && chmod 0700 "$VWARD_AI_CHILD_DIR/children" || die write_failed
    AI_CHILD_SLOT="$VWARD_AI_CHILD_DIR/children/$$"
    (umask 077; vward_admission_pid_start $$ > "$AI_CHILD_SLOT") || die write_failed
    vward_pid_start_var "${VWARD_AI_PARENT_PID:-}" && [ "$VA_PS" = "${VWARD_AI_PARENT_START:-}" ] || die service_recovery_required 75
fi

case "$OP" in
    adaptive-dns-auto) change_lock ;;
    force-vpn|domain-category|tunnel-guard|tunnel-fallback|tunnel-return|tunnel-auto|component|\
    adaptive-mode|classifier|ip-category|domain-list-watch|list-adopt|\
    smartdns-guard|smartdns-domain|smartdns-server|smartdns-store|doh-catalog|doh-intent|wifi|update|wan-param|wifi-host|service|service-category|services-refresh|firmware|cleanup|reset|package-install)
        edit_lock ;;
    # Settings no routing step reads (owner 08.11: a switch does not wait for a long routing change):
    # their own short lock, not the routing edit lock.
    wan-guard|console-auth|console-devices|console-keendns|update-feed|ext-auto|journal|agents-mode|adaptive-ads|adaptive-dnsblock)
        dir_lock "$SETTINGS_LOCK" || die settings_busy 75
        SETTINGS_LOCKED=1 ;;
esac

# Check before any file-only/AGH-only dispatch, then again under CHANGE for
# router mutations, closing the wait-for-lock window.
case "$OP" in
    route-domain|force-vpn|adaptive|domain-category|domain-list|domain-list-watch|list-mode|list|list-domain|service|service-category|services-refresh|tunnel|tunnel-delete|tunnel-subnet|policy-group|smartdns-domain|smartdns-server|smartdns-store|doh-catalog|smartdns-keenetic|smartdns-guard|backup-restore|reset|agh-component|module-component|component|component-recover|tunnel-conf|vless-server|tunnel-guard|tunnel-auto|tunnel-return|tunnel-fallback|wan-guard|adaptive-mode|classifier|ip-category|ai)
        routing_recovery_check ;;
esac
case "$OP" in
    domain-list|list-mode|smartdns-domain|smartdns-server|smartdns-store|doh-catalog|smartdns-keenetic)
        service_pending_check ;;
esac

case "$OP" in
    route-domain) op_route_domain "$ARG1" "$ARG2" ;;
    force-vpn) op_force_vpn "$ARG1" "$ARG2" ;;
    adaptive) op_adaptive "$ARG1" "$ARG2" ;;
    domain-category) op_domain_category "$ARG1" "$ARG2" ;;
    tunnel-guard) op_guard_flag tunnel-guard "$TUNNEL_GUARD_FLAG" "$ARG1" ;;
    tunnel-fallback) op_guard_flag tunnel-fallback "$TUNNEL_FALLBACK_FLAG" "$ARG1" ;;
    tunnel-return) op_guard_flag tunnel-return "$TUNNEL_RETURN_FLAG" "$ARG1" ;;
    tunnel-auto) op_tunnel_auto "$ARG1" "$ARG2" ;;
    wan-guard) op_guard_flag wan-guard "$WAN_GUARD_FLAG" "$ARG1" ;;
    component) op_component "$ARG1" "$ARG2" ;;
    adaptive-mode) op_adaptive_mode "$ARG1" ;;
    adaptive-ads) op_adaptive_ads "$ARG1" ;;
    adaptive-dnsblock) op_adaptive_dnsblock "$ARG1" ;;
    adaptive-dns-auto) op_guard_flag adaptive-dns-auto "$ADAPTIVE_DNS_AUTO_OFF" "$ARG1" ;;
    classifier) case "$ARG1" in 0|1) ;; *) die invalid_value 64 ;; esac
        set_kv "$CLASSIFIER_FILE" CLASSIFIER_ENABLED "$ARG1" 0600 || done_ok "classifier enabled=$ARG1" unchanged
        done_ok "classifier enabled=$ARG1" changed ;;
    ip-category) op_ip_category "$ARG1" "$ARG2" ;;
    console-keendns) op_console_keendns "$ARG1" "$ARG2" ;;
    console-auth) case "$ARG1" in 0|1) ;; *) die invalid_value 64 ;; esac
        [ "$ARG1" != 0 ] || [ -z "$(panel_setting KEENDNS_HOST)" ] || die disable_keendns_first
        set_kv "$AUTH_CONF" AUTH_ENABLED "$ARG1" 0600 || done_ok "console-auth enabled=$ARG1" unchanged
        done_ok "console-auth enabled=$ARG1" changed ;;
    # Only devices registered in Keenetic may open VWARD.  Recovery over SSH:
    # vward-console-config.sh console-devices 0
    console-devices) case "$ARG1" in 0|1) ;; *) die invalid_value 64 ;; esac
        set_kv "$AUTH_CONF" DEVICES_ONLY "$ARG1" 0600 || done_ok "console-devices only_registered=$ARG1" unchanged
        done_ok "console-devices only_registered=$ARG1" changed ;;
    update-feed) op_update_feed "$ARG1" ;;
    tunnel) op_tunnel "$ARG1" "$ARG2" ;;
    policy-group) op_policy_group "$ARG1" ;;
    domain-list) op_domain_list "$ARG1" "$ARG2" ;;
    domain-list-watch) op_domain_list_watch "$ARG1" "$ARG2" ;;
    list-adopt) op_list_adopt "$ARG1" "$ARG2" ;;
    list-mode) op_list_mode "$ARG1" "$ARG2" ;;
    smartdns-guard) op_smartdns_guard "$ARG1" ;;
    smartdns-domain) op_smartdns_domain "$ARG1" "$ARG2" ;;
    package-install) op_package_install "$ARG1" "$ARG2" ;;
    wifi) op_wifi "$ARG1" "$ARG2" ;;
    update) op_update "$ARG1" "$ARG2" ;;
    wan-param) op_wan_param "$ARG1" "$ARG2" ;;
    tunnel-conf) op_tunnel_conf "$ARG1" "$ARG2" "$ARG3" "$ARG4" ;;
    vless-server) op_vless_server "$ARG1" "$ARG2" "$ARG3" "$ARG4" ;;
    backup-create) op_backup_create "$ARG1" ;;
    backup-delete) op_backup_delete "$ARG1" ;;
    backup-period) op_backup_period "$ARG1" ;;
    wifi-host) op_wifi_host "$ARG1" "$ARG2" "$ARG3" ;;
    backup-restore) op_backup_restore "$ARG1" ;;
    cleanup) op_cleanup "$ARG1" ;;
    smartdns-server) op_smartdns_server "$ARG1" ;;
    doh-intent) dint_op "$ARG1" "$ARG2" "$ARG3" "$ARG4" ;;
    doh-catalog) dcat_edit "$ARG1" "$ARG2" "$ARG3" ;;
    smartdns-feature) op_smartdns_feature "$ARG1" ;;
    ai) op_ai "$ARG1" "$ARG2" "$ARG3" ;;
    list) op_list "$ARG1" "$ARG2" "$ARG3" "$ARG4" ;;
    agh-component) op_agh_component "$ARG1" "$ARG2" ;;
    module-component) op_module_component "$ARG1" "$ARG2" "$ARG3" ;;
    smartdns-keenetic) op_smartdns_keenetic "$ARG1" "$ARG2" ;;
    smartdns-store) op_smartdns_store "$ARG1" ;;
    component-recover) op_component_recover ;;
    service-recover) op_service_recover "$ARG1" "$ARG2" ;;
    reset) op_reset "$ARG1" ;;
    tunnel-delete) op_tunnel_delete "$ARG1" "$ARG2" "$ARG3" ;;
    tunnel-state) op_tunnel_state "$ARG1" "$ARG2" ;;
    tunnel-subnet) op_tunnel_subnet "$ARG1" "$ARG2" "$ARG3" ;;
    list-domain) op_list_domain "$ARG1" "$ARG2" "$ARG3" ;;
    portable-settings) op_portable_settings "$ARG1" "$ARG2" ;;
    portable-import) op_portable_import "$ARG1" "$ARG2" ;;
    service) op_service "$ARG1" "$ARG2" "$ARG3" "$ARG4" ;;
    service-category) op_service_category "$ARG1" "$ARG2" ;;
    services-refresh) op_services_refresh ;;
    ext-check) op_ext_check ;;
    ext-daily) op_ext_daily ;;
    ext-upgrade) op_ext_upgrade "$ARG1" "$ARG2" ;;
    ext-auto) op_ext_auto "$ARG1" "$ARG2" ;;
    ext-agh-official) op_ext_agh_official "$ARG1" ;;
    journal) op_journal "$ARG1" "$ARG2" ;;
    agents-mode) op_agents_mode "$ARG1" "$ARG2" ;;
    extra) op_extra "$ARG1" "$ARG2" ;;
    firmware) op_firmware "$ARG1" "$ARG2" ;;
    *) die invalid_operation 64 ;;
esac
