#!/bin/sh
# Legacy reverse relay cleanup, not a DNS writer for new routes.
# fix.16 introduced AGH -> Keenetic LAN:53 -> AGH. Even when the dedicated
# AGH client had a separate upstream list, Keenetic could reject this as a
# proxy loop. test_upstream_dns before publishing the reverse row proved
# nothing about the path after publication. Never recreate the reverse row.
# Keep saved owner intent separately; the historical enabled flag suppresses
# legacy native DNS-binding fallback until reverse row absence is observed.
# Only an exact old generated row, corroborated by the dedicated client and
# complete current native inventory, may be withdrawn. Foreign rows stay.

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
case "$0" in */*) SELF_DIR=${0%/*} ;; *) SELF_DIR=. ;; esac
LIB="${VWARD_ADS_LIB:-/opt/share/vward/ads-privacy-guard/vward-ads-privacy-common.sh}"
[ -r "$LIB" ] || LIB="$SELF_DIR/../lib/vward-ads-privacy-common.sh"
[ -r "$LIB" ] || { echo "FAIL: common library not found" >&2; exit 1; }
. "$LIB"
STATUS="${VWARD_ROUTE_DNS_STATUS:-/tmp/vward-route-dns.status}"
ENABLED_FLAG="${VWARD_ROUTE_DNS_ENABLED:-$ADS_ETC/route-dns.enabled}"
DISABLED_FLAG="${VWARD_ROUTE_DNS_DISABLED:-$ADS_ETC/route-dns.disabled}"
REQUESTED_FLAG="${VWARD_ROUTE_DNS_REQUESTED:-$ADS_ETC/route-dns.requested}"
LOCK="${VWARD_ROUTE_DNS_LOCK:-/tmp/vward-route-dns.lock}"
CONTROL_LOCK="${VWARD_ADS_CONTROL_LOCK:-/tmp/vward-ads-control.lock}"
EVERY="${VWARD_ROUTE_DNS_EVERY_SEC:-300}"
CLIENT_NAME="Keenetic DNS (VWARD)"
OP="${1:-tick}"
status_value() { [ -r "$STATUS" ] && awk -F= -v k="$1" '$1 == k {print substr($0, length(k) + 2); exit}' "$STATUS"; }
legacy_pending() { if [ -e "$ENABLED_FLAG" ] || [ -L "$ENABLED_FLAG" ]; then echo 1; else echo 0; fi; }
requested()
{
    if [ ! -e "$REQUESTED_FLAG" ] && [ ! -L "$REQUESTED_FLAG" ]; then legacy_pending; return; fi
    [ -f "$REQUESTED_FLAG" ] && [ ! -L "$REQUESTED_FLAG" ] && [ "$(wc -c < "$REQUESTED_FLAG" 2>/dev/null)" = 2 ] || { echo unknown; return; }
    case "$(cat "$REQUESTED_FLAG" 2>/dev/null)" in 0) echo 0 ;; 1) echo 1 ;; *) echo unknown ;; esac
}
requested_write()
{
    case "$1" in 0|1) ;; *) return 1 ;; esac
    mkdir -p "$(dirname "$REQUESTED_FLAG")" || return 1
    rq_tmp=$(umask 077; mktemp "$REQUESTED_FLAG.XXXXXX") || return 1
    if printf '%s\n' "$1" > "$rq_tmp" && chmod 0644 "$rq_tmp" && mv -f "$rq_tmp" "$REQUESTED_FLAG"; then return 0; fi
    rm -f "$rq_tmp"; return 1
}
status_write()
{
    sw_tmp=$(umask 077; mktemp "$STATUS.XXXXXX") || return 1
    if { echo "ts=$(ads_epoch)"; echo "result=$1"; echo 'domains=0'; echo 'skipped=0'; echo "changed_ts=${CHANGED_TS:-}"; } > "$sw_tmp" && chmod 0644 "$sw_tmp" && mv -f "$sw_tmp" "$STATUS"; then return 0; fi
    rm -f "$sw_tmp"; return 1
}
case "$OP" in
    status)
        echo 'enabled=0'; echo "requested=$(requested)"; echo "legacy_pending=$(legacy_pending)"
        sr=$(status_value result)
        case "$sr" in off|legacy_loop_retired|legacy_cleanup_hold|legacy_cleanup_busy|not_connected|agh_unavailable|profile_unavailable) ;;
          *) sr=legacy_cleanup_pending ;; esac
        [ "$(requested)" != unknown ] || sr=legacy_cleanup_hold
        if [ "$(legacy_pending)" = 1 ]; then
            case "$sr" in off|legacy_loop_retired) sr=legacy_cleanup_pending ;; esac
        fi
        echo "result=$sr"
        echo 'domains=0'; echo 'skipped=0'
        [ -r "$STATUS" ] && grep -E '^(ts|changed_ts)=' "$STATUS"
        exit 0 ;;
    on|off|apply|tick) ;;
    *) echo "usage: $0 status|on|off|apply|tick" >&2; exit 64 ;;
esac
if [ "$OP" = tick ]; then
    case "$(status_value result)" in off|legacy_loop_retired) [ "$(legacy_pending)" = 1 ] || exit 0 ;; esac
    LAST=$(ads_num "$(status_value ts)" 0)
    [ $(($(ads_epoch) - LAST)) -ge "$EVERY" ] || exit 0
fi
ads_admission_enter ads-route-dns
WORK=; LD_HELD=0; CL_HELD=0
cleanup()
{
    [ -z "$WORK" ] || rm -rf "${WORK:?}"
    [ "$CL_HELD" != 1 ] || ads_lock_release "$CONTROL_LOCK" 2>/dev/null || true
    [ "$LD_HELD" != 1 ] || ads_lock_release "$LOCK" 2>/dev/null || true
    ads_admission_leave
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
ads_lock_acquire "$LOCK" 120 || { echo "ROUTE_DNS=BUSY"; exit 75; }; LD_HELD=1
CHANGED_TS=$(status_value changed_ts)
finish()
{
    status_write "$1" || exit 1
    echo "ROUTE_DNS=$(printf '%s' "$1" | tr 'a-z' 'A-Z')"
    case "$1:$OP" in
      off:*|legacy_loop_retired:tick|legacy_loop_retired:apply|not_connected:tick|not_connected:apply) exit 0 ;;
      not_connected:off) [ "$(legacy_pending)" = 1 ] || exit 0 ;;
    esac
    echo "ERROR=$1"; exit 1
}
# Persist prior requested intent BEFORE clearing the old effective guard. An
# explicit off is durable even if cleanup failed, so a later retry cannot
# resurrect the old request. Unknown legacy state keeps the old guard intact.
case "$OP" in
    on) requested_write 1 || finish legacy_cleanup_hold; rm -f "$DISABLED_FLAG" ;;
    off) requested_write 0 || finish legacy_cleanup_hold ;;
    apply|tick)
        if [ "$(legacy_pending)" = 1 ] && [ ! -e "$REQUESTED_FLAG" ] && [ ! -L "$REQUESTED_FLAG" ]; then
            requested_write 1 || finish legacy_cleanup_hold
        fi ;;
esac
[ "$(requested)" != unknown ] || finish legacy_cleanup_hold
finished_clean()
{
    # The existing fallback checks this legacy effective flag, not the new
    # intent. Allow its existing policy only after the reverse relay is absent.
    if [ "$(legacy_pending)" = 1 ]; then rm -f "$ENABLED_FLAG" || finish legacy_cleanup_hold; fi
    if [ "$(requested)" = 1 ]; then finish legacy_loop_retired; else finish off; fi
}
[ -s "$ADS_AGH_AUTH_FILE" ] || [ -n "${AGH_API_BASE:-}" ] || finish not_connected
ads_lock_acquire "$CONTROL_LOCK" 30 || finish legacy_cleanup_busy
CL_HELD=1
WORK="$(umask 077; mktemp -d /tmp/vward-route-dns.XXXXXX)" || ads_die "temporary directory unavailable"
pl_out=$(
    VWARD_DEVICE_CONFIG="$ADS_DEVICE_CONFIG"; export VWARD_DEVICE_CONFIG
    . "$ADS_DEVICE_PROFILE_LIB" >/dev/null 2>&1 || exit 1
    vward_profile_load >/dev/null 2>&1 || exit 1
    printf '%s\n' "${VWARD_LAN_ADDRESS:-}"
) || finish profile_unavailable
LAN=$pl_out
printf '%s\n' "$LAN" | LC_ALL=C awk -F. 'NF==4 {for(i=1;i<=4;i++)if($i !~ /^[0-9]+$/ || $i>255)exit 1;ok=1} END{if(!ok)exit 1}' || finish profile_unavailable
SRV="$LAN:53"
JQ=$ADS_JQ
get() { ads_agh_api_get "$1" "$WORK/$2" >/dev/null 2>&1; }
get dns_info info.json || finish agh_unavailable
# An upstream file or malformed/partial API image is not a writable snapshot.
"$JQ" -es 'length==1 and (.[0] | type=="object" and (.upstream_dns | type)=="array" and all(.upstream_dns[];type=="string") and (.upstream_dns_file // "")=="")' "$WORK/info.json" >/dev/null 2>&1 || finish legacy_cleanup_hold
# Exactly one old generated row was ever emitted. More rows or nonmatching
# rows are not proof of our ownership; preserve them, never infer from suffix.
"$JQ" -n --slurpfile i "$WORK/info.json" --arg srv "$SRV" '
    $i[0].upstream_dns as $all |
    def candidate: startswith("[/") and endswith("]"+$srv);
    {all:$all, candidates:[$all[]|select(candidate)], base:[$all[]|select(candidate|not)]} |
    .client_up=[.base[]|select(length>0 and (startswith("#")|not))]' > "$WORK/plan.json" || finish legacy_cleanup_hold
N=$("$JQ" '.candidates|length' "$WORK/plan.json") || finish legacy_cleanup_hold
case "$N" in
    0) finished_clean ;;
    1) ;;
    *) finish legacy_cleanup_hold ;;
esac
get clients clients.json || finish agh_unavailable
"$JQ" -es 'length==1 and (.[0] | type=="object" and has("clients") and ((.clients==null) or ((.clients|type)=="array" and all(.clients[];type=="object" and (.name|type)=="string" and (.ids|type)=="array"))))' "$WORK/clients.json" >/dev/null 2>&1 || finish legacy_cleanup_hold
# The dedicated client must match the old generated signature and exact base
# list. Its name alone, a look-alike user client or stale list is not proof.
"$JQ" -e --slurpfile p "$WORK/plan.json" --arg n "$CLIENT_NAME" --arg a "$LAN" '
    ([.clients[]?|select(.name==$n)]) as $c |
    ($c|length)==1 and ($c[0].ids|sort)==([$a,"127.0.0.1"]|sort) and
    $c[0].upstreams==$p[0].client_up and ($c[0].upstreams|length)>0 and
    $c[0].use_global_settings==true and $c[0].upstreams_cache_enabled==true and
    ($c[0].upstreams_cache_size|type)=="number" and $c[0].upstreams_cache_size>0 and
    all(.clients[]?|select(.name!=$n); all(.ids[]; .!=$a and .!="127.0.0.1"))' "$WORK/clients.json" >/dev/null 2>&1 || finish legacy_cleanup_hold
native_read()
(
    . "$ADS_DEVICE_PROFILE_LIB" >/dev/null 2>&1 || exit 1
    command -v vward_setup_native_read >/dev/null 2>&1 || exit 1
    vward_setup_native_read 'show running-config' "$1" frame
)
native_read "$WORK/rc.txt" || finish legacy_cleanup_hold
# Reconstruct the exact old generation: sorted routed FQDN list members minus
# existing domain-specific upstreams. No need to see the old native->AGH row:
# Keenetic may already have rejected it, while the reverse row is still unsafe.
LC_ALL=C awk '$1=="route" && $2=="object-group" && NF>=4 {print $3}' "$WORK/rc.txt" | LC_ALL=C sort -u > "$WORK/groups.txt" || finish legacy_cleanup_hold
[ -s "$WORK/groups.txt" ] || finish legacy_cleanup_hold
LC_ALL=C awk 'NR==FNR {g[$1]=1;next} $1=="object-group" && $2=="fqdn" {f=($3 in g);next} /^[^ \t]/ {f=0} f && $1=="include" {print tolower($2)}' "$WORK/groups.txt" "$WORK/rc.txt" |
    sed 's/^\*\.//' | LC_ALL=C awk 'length($0)<=253 && /^[a-z0-9][a-z0-9.-]*[a-z0-9]$/ && index($0,".") && $0 !~ /\.\./ && $0 !~ /^[0-9.]+$/' | LC_ALL=C sort -u > "$WORK/domains.txt" || finish legacy_cleanup_hold
"$JQ" -e --rawfile d "$WORK/domains.txt" --arg srv "$SRV" '
    [.base[] | select(startswith("[/")) | ltrimstr("[/") | split("]")[0] | split("/")[]|select(length>0)] as $owned |
    [$d | split("\n")[] | select(length>0) | . as $x | select(any($owned[]; .==$x)|not)] as $keep |
    ($keep|length)>0 and .candidates==["[/"+($keep|join("/"))+"/]"+$srv]' "$WORK/plan.json" >/dev/null 2>&1 || finish legacy_cleanup_hold
# Prior off removed its guard before POST, so a failed historical off could
# leave a reverse row but no guard. Keep existing native-binding fallback
# suppressed while the corroborated old row remains; do not turn that into owner intent.
if [ "$(legacy_pending)" = 0 ]; then
    if [ ! -e "$REQUESTED_FLAG" ] && [ ! -L "$REQUESTED_FLAG" ]; then requested_write 0 || finish legacy_cleanup_hold; fi
    mkdir -p "$(dirname "$ENABLED_FLAG")" || finish legacy_cleanup_hold
    lg_tmp=$(umask 077; mktemp "$ENABLED_FLAG.XXXXXX") || finish legacy_cleanup_hold
    chmod 0644 "$lg_tmp" && mv -f "$lg_tmp" "$ENABLED_FLAG" || { rm -f "$lg_tmp"; finish legacy_cleanup_hold; }
fi
# Never knowingly overwrite a divergent API image. Shared lock serializes
# VWARD workers, NOT changes through the separate AGH UI/API. Compare a fresh
# native/AGH observation immediately before POST; AGH has no conditional PUT.
native_read "$WORK/rc2.txt" && cmp -s "$WORK/rc.txt" "$WORK/rc2.txt" || finish legacy_cleanup_hold
get dns_info pre.json && get clients clients-pre.json || finish agh_unavailable
"$JQ" -es --slurpfile p "$WORK/plan.json" 'length==1 and (.[0] | .upstream_dns==$p[0].all and (.upstream_dns_file // "")=="")' "$WORK/pre.json" >/dev/null 2>&1 &&
"$JQ" -es --slurpfile c "$WORK/clients.json" 'length==1 and .[0].clients==$c[0].clients' "$WORK/clients-pre.json" >/dev/null 2>&1 || finish legacy_cleanup_hold
"$JQ" -c '{upstream_dns:.base}' "$WORK/plan.json" > "$WORK/rows.json" || finish legacy_cleanup_hold
# ACK alone is not success; a lost ACK may nevertheless have removed the loop.
# Never roll back by reinstalling the dangerous row.
ads_agh_api_post dns_config "$WORK/rows.json" "$WORK/rows.out" >/dev/null 2>&1 || :
get dns_info after.json && "$JQ" -es --slurpfile p "$WORK/plan.json" 'length==1 and (.[0] | .upstream_dns==$p[0].base and (.upstream_dns_file // "")=="")' "$WORK/after.json" >/dev/null 2>&1 || finish legacy_cleanup_hold
CHANGED_TS=$(ads_epoch)
ads_log 'ROUTE_DNS|rows_removed|legacy_loop_retired'
echo '{}' > "$WORK/empty.json"
ads_agh_api_post cache_clear "$WORK/empty.json" "$WORK/cc.out" >/dev/null 2>&1 || :
# Do not delete the dedicated client by name. It may now contain the owner's
# policy; withdrawal of the reverse row is sufficient to stop this loop.
finished_clean
