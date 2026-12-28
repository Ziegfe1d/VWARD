#!/opt/bin/sh
PATH="/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"
export PATH

# The owner is waiting for these: they keep the normal priority (vward_background).
VWARD_FOREGROUND=1
export VWARD_FOREGROUND

JQ=${JQ:-/opt/bin/jq}
CURL=${CURL:-/opt/bin/curl}

# Prepared common-outcome consumer. No endpoint/caller is connected to the
# OFF pipeline; normal AI actions continue to use the existing routes.
routing_b_outcome_json() {
    [ "$#" -eq 1 ] && [ -f "$1" ] && [ ! -L "$1" ] && [ -O "$1" ] &&
        [ "$(wc -c < "$1")" -le 1048576 ] || return 75
    [ -f "$1.sha" ] && [ ! -L "$1.sha" ] && [ -O "$1.sha" ] || return 75
    routing_b_body=$(cat "$1") || return 75
    [ "${#routing_b_body}" -le 1048576 ] || return 75
    routing_b_sum=$(printf '%s\n' "$routing_b_body" | sha256sum) || return 75
    [ "${routing_b_sum%% *}" = "$(cat "$1.sha")" ] || return 75
    # URL/token/raw native inputs are never presentation fields. An unsupported
    # activation or a claimed packet proof refuses, rather than becoming green.
    printf '%s\n' "$routing_b_body" | "$JQ" -ce '
      select(.schema==2 and .activation=="off" and .evidence=="configuration" and .client_verified==false and
        (.client_path_verified // false)==false) |
      select(.configured.state|IN("verified","observed","partial","mixed","unknown")) |
      select(.desired.mode|IN("auto","vpn","dns","isp","server-policy")) |
      select(.coverage.total>=0 and .coverage.total<=1024 and .coverage.known>=0 and .coverage.unknown>=0 and
        .coverage.known+.coverage.unknown==.coverage.total) |
      select((.sources|type)=="array" and (.sources|length)<=4096 and all(.sources[];.source|IN("M","S","A"))) |
      select(all(..|strings;contains("://")|not)) |
      {schema,activation,evidence,client_verified,client_path_verified:false,scope,source_switches:{M:.source_switches.M,S:.source_switches.S,A:.source_switches.A},service,operation:{state:.operation.state},
       desired:{mode:.desired.mode,target:.desired.target,policy:.desired.policy,revision:.desired.revision,generation:.desired.generation,
         resources:[.desired.resources[]|{id,domain,scope,target,policy,consumers}]},
       configured:{state:.configured.state,persisted:.configured.persisted,generation:.configured.generation,
         matched_steps:.configured.matched_steps,total_steps:.configured.total_steps},
       sources:[.sources[]|{domain,source,id,target,policy,state,reason}],coverage:{total:.coverage.total,known:.coverage.known,unknown:.coverage.unknown}}
    ' 2>/dev/null || return 75
}


header_json()
{
    echo 'Content-Type: application/json; charset=utf-8'
    echo 'Cache-Control: no-store'
    echo 'X-Content-Type-Options: nosniff'
    echo 'X-Frame-Options: DENY'
    echo 'Referrer-Policy: no-referrer'
    echo 'Permissions-Policy: camera=(), geolocation=(), microphone=()'
    echo "Content-Security-Policy: default-src 'none'; frame-ancestors 'none'"
    echo
}

header_text()
{
    echo 'Content-Type: text/plain; charset=utf-8'
    echo 'Cache-Control: no-store'
    echo 'X-Content-Type-Options: nosniff'
    echo 'X-Frame-Options: DENY'
    echo 'Referrer-Policy: no-referrer'
    echo 'Permissions-Policy: camera=(), geolocation=(), microphone=()'
    echo
}

case "${REQUEST_METHOD:-GET}" in
    GET|POST) ;;
    *)
        echo 'Status: 405 Method Not Allowed'
        header_json
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
        ;;
esac

# Every answer is built with jq. A broken jq (it happened: Segmentation fault on any
# input) gave empty answers and the Panel said «нет связи»; say what is wrong instead.
if ! "$JQ" -n 1 >/dev/null 2>&1; then
    header_json
    echo '{"ok":false,"error":"jq_broken"}'
    exit 0
fi

qget()
{
    echo "$QUERY_STRING" |
    tr '&' '\n' |
    awk -F= -v k="$1" '$1==k {
        print substr($0,index($0,"=")+1)
        exit
    }'
}

fetch_json()
{
    DATA="$("$CURL" --fail --silent --show-error \
        --connect-timeout 2 --max-time "${2:-3}" "$1" 2>/dev/null)" || DATA=

    FETCH_OUT="$(printf '%s\n' "$DATA" |
        "$JQ" -cs 'if length == 1 and (.[0] | type) == "object" then .[0] else {} end' 2>/dev/null)"
    [ -n "$FETCH_OUT" ] || FETCH_OUT='{}'
    printf '%s\n' "$FETCH_OUT"
}

# Keenetic's model and firmware are stable between boots. Keep them apart from
# the live WAN/VPN state so each tab can share the same version answer.
router_version()
{
    rv_file=${VWARD_CONSOLE_VERSION_CACHE:-/tmp/vward-console-version.json}
    if [ -s "$rv_file" ]; then
        rv_at=$(date -r "$rv_file" +%s 2>/dev/null) || rv_at=0
        rv_age=$(( $(date +%s) - rv_at ))
        if [ "$rv_age" -ge 0 ] && [ "$rv_age" -lt 300 ] && cat "$rv_file" 2>/dev/null; then
            return 0
        fi
    fi
    rv_json=$(fetch_json "$VWARD_RCI_BASE/show/version")
    if [ "$rv_json" != '{}' ]; then
        (umask 077; printf '%s\n' "$rv_json" > "$rv_file.$$" && mv -f "$rv_file.$$" "$rv_file") 2>/dev/null
    fi
    printf '%s\n' "$rv_json"
}

# ndm_cached NAME TTL COMMAND [FILTER]: a Keenetic "show" answer (passed through
# the FILTER function, when given, so only the small result is kept) held TTL seconds in RAM
# (root-only), so a console refreshing every few seconds does not make the
# router serialize its whole configuration each time. Router changes drop the
# relevant cache so the next detailed view can read the applied state. With ndmc
# replaced (tests) the cache is off unless VWARD_CONSOLE_CACHE_TTL says otherwise.
NDM_CACHE_DIR=${VWARD_CONSOLE_CACHE_DIR:-/tmp/vward-console-cache}
# Keenetic's whole configuration: 3.9-7.5 s a read on a busy router (Viva 25.10, keenetic-slow.log,
# 26 reads by the Panel), and the overview asks it every few seconds. The shared copy is dropped by
# every change VWARD makes (ndmc and vward-console-config.sh), so it may be a minute old; a change
# made in Keenetic's own web page shows within that minute.
CONFIG_TTL=${VWARD_CONSOLE_CONFIG_TTL:-60}
case "$CONFIG_TTL" in ''|*[!0-9]*) CONFIG_TTL=60 ;; esac
ndm_cached()
{
    nc_file="$NDM_CACHE_DIR/$1" nc_ttl="$2"
    [ -z "${VWARD_NDMC:-}" ] || nc_ttl=${VWARD_CONSOLE_CACHE_TTL:-0}
    [ -z "${VWARD_CONSOLE_CACHE_TTL:-}" ] || nc_ttl=$VWARD_CONSOLE_CACHE_TTL
    # Keenetic's configuration: the copy every VWARD agent shares (one read, not one per reader).
    if [ "$1" = running ] && [ -z "${4:-}" ] && [ "$nc_ttl" -gt 0 ] 2>/dev/null && command -v vward_keenetic_config >/dev/null 2>&1; then
        # A page (GET) opens at once (owner 08.11): a copy older than the TTL but younger than
        # CONFIG_STALE (24 h; the copy lives in RAM, so never from before a reboot) is shown now and
        # renewed in the background for the page's next refresh (15 s). Every change VWARD makes
        # drops the copy, so after a change only a fresh read is ever shown.
        if [ "${REQUEST_METHOD:-GET}" = GET ] && command -v _vward_kc_fresh >/dev/null 2>&1 &&
           ! _vward_kc_fresh "$nc_ttl" && _vward_kc_fresh "${VWARD_CONSOLE_CONFIG_STALE:-86400}" &&
           cat "$VWARD_KCACHE/running-config" 2>/dev/null; then
            (umask 077; mkdir -p "$NDM_CACHE_DIR") 2>/dev/null
            [ -z "$(find "$NDM_CACHE_DIR/running-refresh.lock" -maxdepth 0 -mmin +1 2>/dev/null)" ] || rmdir "$NDM_CACHE_DIR/running-refresh.lock" 2>/dev/null
            if mkdir "$NDM_CACHE_DIR/running-refresh.lock" 2>/dev/null; then
                ( vward_keenetic_config "$nc_ttl" >/dev/null 2>&1; rmdir "$NDM_CACHE_DIR/running-refresh.lock" ) </dev/null >/dev/null 2>&1 &
            fi
            return 0
        fi
        vward_keenetic_config "$nc_ttl"; return
    fi
    if [ "$nc_ttl" -gt 0 ] 2>/dev/null && [ -r "$nc_file" ]; then
        nc_at=0; read -r nc_at < "$nc_file" || nc_at=0
        case "$nc_at" in ''|*[!0-9]*) nc_at=0 ;; esac
        if [ $(( $(date +%s) - nc_at )) -lt "$nc_ttl" ]; then sed 1d "$nc_file"; return 0; fi
    fi
    nc_out="$("${VWARD_NDMC:-ndmc}" -c "$3" 2>/dev/null | tr -d '\r' | ${4:-cat})"
    [ -n "$nc_out" ] || return 1
    if [ "$nc_ttl" -gt 0 ] 2>/dev/null; then
        (umask 077; mkdir -p "$NDM_CACHE_DIR" && { date +%s; printf '%s\n' "$nc_out"; } > "$nc_file.$$" && mv -f "$nc_file.$$" "$nc_file") 2>/dev/null
    fi
    printf '%s\n' "$nc_out"
}

# Only use already verified sections here. A page view must not trigger a full
# read to establish parity or fall back to one when RCI does not answer.
overview_verified_sections()
{
    command -v vward_keenetic_part >/dev/null 2>&1 || return 1
    for osp in groups dnsproxy iproutes; do
        [ -f "$VWARD_KPART/$osp.ok" ] && [ ! -e "$VWARD_KPART/$osp.bad" ] || return 1
    done
    for osp in groups dnsproxy iproutes; do
        vward_keenetic_part "$osp" verified || return 1
    done
}

overview_router_sections()
{
    if command -v _vward_kc_fresh >/dev/null 2>&1 &&
       _vward_kc_fresh "$CONFIG_TTL" && cat "$VWARD_KCACHE/running-config" 2>/dev/null; then
        return 0
    fi
    if ors_data=$(overview_verified_sections) && [ -n "$ors_data" ]; then
        printf '%s\n' "$ors_data"
        return 0
    fi
    command -v _vward_kc_fresh >/dev/null 2>&1 &&
        _vward_kc_fresh "${VWARD_CONSOLE_CONFIG_STALE:-86400}" || return 1
    ors_at=$(date -r "$VWARD_KCACHE/running-config" +%s 2>/dev/null) || return 1
    printf 'vward-snapshot-at %s\n' "$ors_at"
    cat "$VWARD_KCACHE/running-config" 2>/dev/null
}

# ndm_cached_bg NAME TTL COMMAND [FILTER]: for slow answers whose exact value may
# lag (learned address counts).  An answer up to ten TTLs old is shown at once
# while a fresh one is fetched in the background; with none at all, nothing is
# shown now (the caller shows "unknown") and the next request has it.
ndm_cached_bg()
{
    nb_file="$NDM_CACHE_DIR/$1" nb_ttl=${VWARD_CONSOLE_CACHE_TTL:-$2}
    [ -z "${VWARD_NDMC:-}" ] || nb_ttl=${VWARD_CONSOLE_CACHE_TTL:-0}
    [ "$nb_ttl" -gt 0 ] 2>/dev/null || { ndm_cached "$@"; return; }
    nb_age=-1
    if [ -r "$nb_file" ]; then
        nb_at=0; read -r nb_at < "$nb_file" || nb_at=0
        case "$nb_at" in ''|*[!0-9]*) nb_at=0 ;; esac
        nb_age=$(( $(date +%s) - nb_at ))
        [ "$nb_age" -lt $(( nb_ttl * 10 )) ] || nb_age=-1
    fi
    # A lock left by a refresh that died goes after a minute.
    [ -z "$(find "$nb_file.lock" -maxdepth 0 -mmin +1 2>/dev/null)" ] || rmdir "$nb_file.lock" 2>/dev/null
    if { [ "$nb_age" -lt 0 ] || [ "$nb_age" -ge "$nb_ttl" ]; } && (umask 077; mkdir -p "$NDM_CACHE_DIR") 2>/dev/null &&
       mkdir "$nb_file.lock" 2>/dev/null; then
        ( VWARD_CONSOLE_CACHE_TTL=1; ndm_cached "$@"; rmdir "$nb_file.lock" ) </dev/null >/dev/null 2>&1 &
    fi
    [ "$nb_age" -ge 0 ] || return 1
    sed 1d "$nb_file"
}

# kv_file FILE KEY=VAR...: sets each VAR to the last value of KEY in a
# KEY=VALUE file without starting a process. Variable names come from this
# script only; values are assigned, never evaluated.
kv_file()
{
    kv_f=$1
    shift
    for kv_p; do eval "${kv_p#*=}="; done
    [ -r "$kv_f" ] || return 0
    while IFS= read -r kv_line || [ -n "$kv_line" ]; do
        kv_k=${kv_line%%=*}
        [ "$kv_k" != "$kv_line" ] || continue
        kv_v=${kv_line#*=}
        for kv_p; do
            [ "$kv_k" = "${kv_p%%=*}" ] && eval "${kv_p#*=}=\$kv_v"
        done
    done < "$kv_f"
}

# read_first FILE VAR: first line of FILE into VAR, empty when unreadable.
read_first()
{
    eval "$2="
    [ -r "$1" ] || return 0
    IFS= read -r rf_line < "$1" || [ -n "$rf_line" ] || return 0
    eval "$2=\$rf_line"
}

# ---------- Request body (POST, application/x-www-form-urlencoded) ----------

# read_body MAX [header]: the request body into BODY; a missing or longer one
# is refused (with the JSON header first when asked: it is not out yet).
read_body()
{
    rb_len=${CONTENT_LENGTH:-0}
    case "$rb_len" in ''|*[!0-9]*) rb_len=0 ;; esac
    if [ "$rb_len" -le 0 ] || [ "$rb_len" -gt "$1" ]; then
        [ "${2:-}" != header ] || header_json
        echo '{"ok":false,"error":"invalid_body"}'
        exit 0
    fi
    BODY=$(head -c "$rb_len")
}

# form_value KEY: the raw (still encoded) value of KEY, the first one when repeated.
form_value()
{
    fv_rest="&$BODY"
    case "$fv_rest" in *"&$1="*) ;; *) return 0 ;; esac
    fv_rest=${fv_rest#*"&$1="}
    fv_rest=${fv_rest%%&*}
    printf '%s\n' "${fv_rest%%"$NL"*}"
}
NL='
'

# form_only KEY...: fails when the body holds a parameter not listed.
form_only()
{
    fo_rest=$BODY
    while [ -n "$fo_rest" ]; do
        fo_key=${fo_rest%%&*}; fo_key=${fo_key%%=*}
        case "$fo_rest" in *\&*) fo_rest=${fo_rest#*&} ;; *) fo_rest= ;; esac
        [ -n "$fo_key" ] || continue
        fo_ok=1
        for fo_k; do [ "$fo_key" = "$fo_k" ] && { fo_ok=0; break; }; done
        [ "$fo_ok" = 0 ] || return 1
    done
    return 0
}

# form_decode KEY MODE: the percent-decoded value of KEY, without a newline.
#   text   printable ASCII, tabs and line breaks (a tunnel .conf)
#   name   UTF-8 text without control characters, quotes or backslashes
#   ascii  printable ASCII (a password VWARD keeps)
#   url    printable ASCII without spaces; "+" stays "+"
#   raw    any byte (a password that is only hashed)
# Fails when the value holds a character its mode refuses.  Values travel on a
# pipe, never in a process's arguments.
form_decode()
{
    form_value "$1" | LC_ALL=C awk -v mode="$2" '
        BEGIN {h = "0123456789abcdef"}
        {
            v = $0; o = ""
            if (mode != "url") gsub(/\+/, " ", v)
            while (match(tolower(v), /%[0-9a-f][0-9a-f]/)) {
                c = (index(h, tolower(substr(v, RSTART + 1, 1))) - 1) * 16 + index(h, tolower(substr(v, RSTART + 2, 1))) - 1
                if (mode == "text" && (c < 32 && c != 9 && c != 10 && c != 13 || c > 126)) exit 1
                if (mode == "name" && (c < 32 || c == 34 || c == 92 || c == 127)) exit 1
                if (mode == "ascii" && (c < 32 || c > 126)) exit 1
                if (mode == "url" && (c < 33 || c > 126)) exit 1
                o = o substr(v, 1, RSTART - 1) sprintf("%c", c); v = substr(v, RSTART + 3)
            }
            printf "%s", o v; exit
        }'
}

# secret_path PATH: a secret by place or name, PATH relative to a VWARD folder:
# the tunnel store, the HTTPS filter's CA, keys, logins, sessions.
secret_path()
{
    case "/$1" in
        /tunnels|/tunnels/*|*/https/ca|*/https/ca/*) return 0 ;;
        *.key|*.auth|*private*|*secret*|*password*|*token*|*session*) return 0 ;;
    esac
    return 1
}

ACTION="$(qget action)"
[ -n "$ACTION" ] || ACTION=status

VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
VWARD_RCI_BASE=http://127.0.0.1:79/rci
PROFILE_READY=false
# Ping tests the local CGI API, not discovery of the routing topology. In
# particular, the updater has already loaded the device profile and a second
# blocking profile read here can outlive its five-second health request.
# GET auth view=gate reads only local authentication settings (and, when
# required, the registered-device list). Full auth/settings and all POSTs
# retain topology discovery; host, session and method guards below still apply.
PROFILE_GATE=0
if [ "$ACTION:${REQUEST_METHOD:-GET}" = auth:GET ] && [ "$(qget view)" = gate ]; then
    PROFILE_GATE=1
fi
if [ "$ACTION" != diagnostic-report ] && [ "$ACTION" != ping ] &&
   [ "$ACTION:${REQUEST_METHOD:-GET}" != smartdns-server:GET ] && [ -r "$VWARD_PROFILE_LIB" ]; then
    # The library declarations and environment sanitization are cheap; keep
    # them for the local readers. Skip only discovery of live topology.
    . "$VWARD_PROFILE_LIB"
    if [ "$PROFILE_GATE" = 0 ]; then
        case "$ACTION:${REQUEST_METHOD:-GET}" in
            entware-check:GET|component-versions:GET|control-data:GET|log:GET) ;;
            *) vward_profile_load >/dev/null 2>&1 && PROFILE_READY=true ;;
        esac
    fi
fi
# No policy group is fine: only the domain operations need one, and
# vward-console-config.sh refuses those itself.
[ -n "${VWARD_WAN_INTERFACE:-}" ] || PROFILE_READY=false

case "$ACTION" in
    status|ping|component-versions|entware-check|log|settings|security-data|route-data|lists-data|list-addrs|diagnostics|diagnostic-report|route-probe|tunnel-probe|update-data|control-data|control|update-control|config-data|config|cron-data|auth|wifi-data|wifi-control|ads-data|ads-view|ads-https-data|ads-settings|ads-control|ads-https-control|agh-auth|tunnel-conf|backup-data|backup-control|backup-download|wifi-host|files|release-notes|ext-update-data|ext-update-control|list-data|portable-list|services-data|services|awg-data|site-test|tunnel-quality|stability|vward-off|notes|journal-data|log-archive|cleanup-data|ai-data|doh-catalog|doh-intent|doh-service|smartdns-server|portable-import|portable-list-plan|portable-settings) ;;
    *)
        header_json
        echo '{"ok":false,"error":"unknown_action"}'
        exit 0
        ;;
esac

# Panel access settings.  One pass over the file, no process: this runs on
# every request.
AUTH_CONF=${VWARD_CONSOLE_AUTH_CONF:-/opt/etc/vward/console/auth.conf}
kv_file "$AUTH_CONF" AUTH_ENABLED=AUTH_ENABLED SESSION_HOURS=AUTH_HOURS DEVICES_ONLY=DEVICES_ONLY \
    ALLOWED_HOSTS=ALLOWED_HOSTS HOST_CHECK=HOST_CHECK KEENDNS_HOST=KEENDNS_HOST KEENDNS_PROXY=KEENDNS_PROXY KEENDNS_EPOCH=KEENDNS_EPOCH
[ "$AUTH_ENABLED" = 1 ] || AUTH_ENABLED=0
[ "$DEVICES_ONLY" = 1 ] || DEVICES_ONLY=0
case "$AUTH_HOURS" in ''|*[!0-9]*) AUTH_HOURS=12 ;; esac
[ "$AUTH_HOURS" -ge 1 ] && [ "$AUTH_HOURS" -le 168 ] || AUTH_HOURS=12

# A KeenDNS name is an additional origin, not a rewrite of the LAN address.
# Proxy trust is explicit and confined to a terminating proxy on this router.
# No forwarded host, client address, or protocol from a network peer is trusted.
PANEL_HTTPS=0
PANEL_COOKIE=vward_session
PANEL_COOKIE_ATTR=
PANEL_NAME_ACTIVE=0
case "$KEENDNS_HOST" in
    *.keenetic.pro|*.keenetic.link|*.keenetic.name|*.keenetic.io|*.netcraze.pro|*.netcraze.link|*.netcraze.io)
        PANEL_NAME_ACTIVE=1
        # A proxy sending an unexpected Host must never expose an open local API.
        AUTH_ENABLED=1
        ;;
esac
panel_host=$(printf '%s' "${HTTP_HOST:-}" | tr '[:upper:]' '[:lower:]')
panel_host_name=${panel_host%%:*}
panel_host_name=${panel_host_name%.}
case "$panel_host_name" in
    *.keenetic.pro|*.keenetic.link|*.keenetic.name|*.keenetic.io|*.netcraze.pro|*.netcraze.link|*.netcraze.io)
        if [ -z "$KEENDNS_HOST" ] || [ "$panel_host_name" != "$KEENDNS_HOST" ] ||
           { [ "$panel_host" != "$KEENDNS_HOST" ] && [ "$panel_host" != "$KEENDNS_HOST:443" ]; }; then
            echo 'Status: 403 Forbidden'
            header_json
            echo '{"ok":false,"error":"host_not_allowed"}'
            exit 0
        fi
        if [ "${HTTPS:-}" != on ]; then
            case "${KEENDNS_PROXY}:${REMOTE_ADDR:-}:${HTTP_X_FORWARDED_PROTO:-}" in
                loopback:127.0.0.1:https|loopback:::1:https) ;;
                *)
                    echo 'Status: 403 Forbidden'
                    header_json
                    echo '{"ok":false,"error":"https_required"}'
                    exit 0
                    ;;
            esac
        fi
        if [ "${REQUEST_METHOD:-GET}" = POST ] && [ -n "${HTTP_ORIGIN:-}" ] &&
           [ "$HTTP_ORIGIN" != "https://$KEENDNS_HOST" ]; then
            echo 'Status: 403 Forbidden'
            header_json
            echo '{"ok":false,"error":"request_guard_failed"}'
            exit 0
        fi
        PANEL_HTTPS=1
        AUTH_ENABLED=1
        [ "$AUTH_HOURS" -le 12 ] || AUTH_HOURS=12
        PANEL_COOKIE=__Host-vward_session
        PANEL_COOKIE_ATTR='; Secure'
        ;;
esac

# ---------- Only the names the router answers to ----------
# DNS rebinding: a web page on a foreign name that the attacker points at the
# router would otherwise be "the same site" as VWARD to the browser and could
# drive every action.  IP addresses, localhost, one-word and local names pass;
# more names go into auth.conf as ALLOWED_HOSTS="name1 name2", and HOST_CHECK=0
# turns the check off.
host_allowed()
{
    [ "$HOST_CHECK" != 0 ] || return 0
    ha_host=${HTTP_HOST:-}
    case "$ha_host" in ''|\[*) return 0 ;; esac
    ha_host=${ha_host%%:*}
    case "$ha_host" in *[!0-9.]*) ;; *) return 0 ;; esac
    case "$ha_host" in *[A-Z]*) ha_host=$(printf '%s' "$ha_host" | tr 'A-Z' 'a-z') ;; esac
    ha_host=${ha_host%.}
    case "$ha_host" in
        *[!a-z0-9.-]*) return 1 ;;
        localhost|*.localhost|*.local|*.lan|*.home|*.home.arpa|*.internal|*.localdomain) return 0 ;;
        my.keenetic.net) return 0 ;;
        *.keenetic.pro|*.keenetic.link|*.keenetic.name|*.keenetic.io|*.netcraze.pro|*.netcraze.link|*.netcraze.io) [ "$PANEL_HTTPS" = 1 ]; return ;;
        *.*) ;;
        *) return 0 ;;
    esac
    ha_list=${ALLOWED_HOSTS#\"}; ha_list=${ha_list%\"}
    set -f
    for ha_name in $ha_list; do
        [ "$ha_host" = "$ha_name" ] && { set +f; return 0; }
    done
    set +f
    return 1
}
if ! host_allowed; then
    echo 'Status: 403 Forbidden'
    header_json
    echo '{"ok":false,"error":"host_not_allowed"}'
    exit 0
fi

if [ "${REQUEST_METHOD:-GET}" = POST ]; then
    [ "${HTTP_X_VWARD_REQUEST:-}" = console ] || {
        echo 'Status: 403 Forbidden'
        header_json
        echo '{"ok":false,"error":"request_guard_failed"}'
        exit 0
    }
    case "$ACTION:${CONTENT_TYPE:-}" in
        portable-import:application/json|portable-import:application/json\;*|portable-list-plan:application/json|portable-list-plan:application/json\;*) ;;
        *:application/x-www-form-urlencoded|*:application/x-www-form-urlencoded\;*) ;;
        *)
            echo 'Status: 415 Unsupported Media Type'
            header_json
            echo '{"ok":false,"error":"unsupported_media_type"}'
            exit 0
            ;;
    esac
    case "$ACTION" in
        settings|control|update-control|config|auth|wifi-control|ads-settings|ads-control|ads-https-control|agh-auth|tunnel-conf|backup-control|wifi-host|ext-update-control|services|tunnel-quality|vward-off|notes|doh-intent|doh-service|smartdns-server|portable-import|portable-list-plan) ;;
        *)
            echo 'Status: 405 Method Not Allowed'
            header_json
            echo '{"ok":false,"error":"method_not_allowed"}'
            exit 0
            ;;
    esac
fi

ads_valid_domain(){ printf '%s\n' "$1" | awk 'length($0)>0&&length($0)<=253&&index($0,".")>0&&$0!~/\.\./ {n=split($0,a,".");for(i=1;i<=n;i++)if(length(a[i])<1||length(a[i])>63||a[i]!~/^[a-z0-9]([a-z0-9-]*[a-z0-9])?$/)exit 1;exit 0}{exit 1}'; }
ads_valid_source_id(){ printf '%s\n' "$1" | awk 'length($0)>=1&&length($0)<=64&&$0~/^[a-z0-9][a-z0-9._-]*$/{exit 0}{exit 1}'; }
ads_console_tmp(){ umask 077; mktemp "/tmp/vward-console-${1}.XXXXXX"; }
updater_mutation_busy(){ [ -e /opt/var/run/vward/updater.lock ] || [ -L /opt/var/run/vward/updater.lock ] || [ -e /tmp/vward-update-requested ] || [ -L /tmp/vward-update-requested ] || [ -e /tmp/vward-update.lock ] || [ -L /tmp/vward-update.lock ]; }
console_mutation_enter(){
  VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
  [ -r "$VWARD_ADMISSION_LIB" ] || return 1
  . "$VWARD_ADMISSION_LIB"
  vward_admission_enter console-mutation
}
COMPONENT_STATE=${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}
component_disabled(){ [ -e "$COMPONENT_STATE/$1.disabled" ]; }
# Exact installer-owned legacy marker, not a generic owner disable flag.
# Never delete or rewrite the marker: the old workers must stay disabled.
ads_legacy_bootstrap_only() {
  marker="$COMPONENT_STATE/ads-privacy-guard.disabled"
  [ -f "$marker" ] && [ ! -L "$marker" ] && [ -O "$marker" ] &&
    [ "$(wc -c <"$marker")" -le 128 ] && [ "$(wc -l <"$marker")" -eq 1 ] &&
    LC_ALL=C awk 'NR==1 && /^disabled by install[.]sh [0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9][+-][0-9][0-9][0-9][0-9]: (legacy )?AdGuard Home not found$/ {ok=1} END{exit !(NR==1 && ok)}' "$marker"
}
ads_native_enabled() {
  marker="$COMPONENT_STATE/ads-privacy-guard.disabled"
  { [ ! -e "$marker" ] && [ ! -L "$marker" ]; } || ads_legacy_bootstrap_only
}

console_mutation_leave(){ command -v vward_admission_leave >/dev/null 2>&1 && vward_admission_leave 2>/dev/null || true; }
UPDATE_RUN_DIR=${VWARD_CONSOLE_UPDATE_RUN:-/opt/var/run/vward/console-update}
EXT_RUN_DIR=${VWARD_CONSOLE_EXT_RUN:-/opt/var/run/vward/console-ext-update}
CONTROL_RUN_DIR=${VWARD_CONSOLE_CONTROL_RUN:-/opt/var/run/vward/console-control}
# Long operations outlast the browser's 10-second request, so they run
# detached; update-data and control-data report the output and exit code.
# detached_running DIR: a run started from DIR is still going.
detached_pid_start(){
  case "$1" in ''|*[!0-9]*) return 1 ;; esac
  awk '{sub(/^.*\) /,""); if ($1 != "Z") print $20}' "/proc/$1/stat" 2>/dev/null
}
detached_identity_live(){
  case "$1" in ''|*[!0-9]*) return 1 ;; esac
  case "$2" in
    '') kill -0 "$1" 2>/dev/null ;; # legacy receipt (already running before update)
    *[!0-9]*) return 1 ;;
    *) [ "$(detached_pid_start "$1")" = "$2" ] ;;
  esac
}
detached_any_live(){
  dal_file="$1/run.meta"
  dal_boot="$(sed -n 's/^boot=//p' "$dal_file" 2>/dev/null)"
  if [ -n "$dal_boot" ]; then
    IFS= read -r dal_current_boot < /proc/sys/kernel/random/boot_id &&
      [ "$dal_current_boot" = "$dal_boot" ] || return 1
  fi
  dal_pid="$(sed -n 's/^pid=//p' "$dal_file" 2>/dev/null)"
  dal_start="$(sed -n 's/^pid_start=//p' "$dal_file" 2>/dev/null)"
  detached_identity_live "$dal_pid" "$dal_start" && return 0
  dal_pid="$(sed -n 's/^worker_pid=//p' "$dal_file" 2>/dev/null)"
  dal_start="$(sed -n 's/^worker_start=//p' "$dal_file" 2>/dev/null)"
  detached_identity_live "$dal_pid" "$dal_start"
}
detached_running(){
  ! grep -q '^rc=' "$1/run.meta" 2>/dev/null && detached_any_live "$1"
}
detached_receipt_label(){
  case "$1" in service-ai-all|service-on|service-off|service-tunnel) return 0 ;; esac
  return 1
}
# run_detached DIR BUSY_ERROR [FILE...]: start $CMD; the FILEs go when it cannot start.
run_detached(){
  rd_dir=$1 rd_busy=$2; shift 2
  (umask 077; mkdir -p "$rd_dir") || { rm -f "$@"; echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  [ -d "$rd_dir" ] && [ ! -L "$rd_dir" ] && [ -O "$rd_dir" ] || { rm -f "$@"; echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  if [ "$rd_dir" = "$CONTROL_RUN_DIR" ] || [ "$rd_dir" = "$UPDATE_RUN_DIR" ]; then
    # All control and update launchers share the lease: old PID check and new PID
    # publication is one election, even for simultaneous browser requests.
    rd_lib=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
    if [ ! -r "$rd_lib" ]; then rm -f "$@"; echo '{"ok":false,"error":"action_unavailable"}'; exit 0; fi
    . "$rd_lib"
    rd_lease="$rd_dir/start.lock"
    if ! vward_lock_take "$rd_lease"; then rm -f "$@"; printf '{"ok":false,"error":"%s"}\n' "$rd_busy"; exit 0; fi
    trap 'vward_lock_release "$rd_lease" >/dev/null 2>&1 || :' EXIT
  fi
  if detached_running "$rd_dir"; then
    rm -f "$@"
    printf '{"ok":false,"error":"%s"}\n' "$rd_busy"; exit 0
  fi
  rd_meta="$rd_dir/run.meta" rd_log="$rd_dir/run.log" rd_receipt= rd_boot=
  if [ "$rd_dir" = "$CONTROL_RUN_DIR" ] && detached_receipt_label "$LABEL"; then
    if ! { IFS= read -r rd_boot < /proc/sys/kernel/random/boot_id && [ -n "$rd_boot" ]; }; then
      rm -f "$@"
      echo '{"ok":false,"error":"action_unavailable"}'
      exit 0
    fi
    # Keep the existing private path for compatibility with prior receipts.
    rd_history="$rd_dir/bulk"
    (umask 077; mkdir -p "$rd_history") && [ -d "$rd_history" ] && [ ! -L "$rd_history" ] &&
      [ -O "$rd_history" ] && [ "$(ls -ldn "$rd_history" | awk 'NR==1 {print $1}')" = drwx------ ] ||
      { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    # Job directories are private, bounded by retention, and survive later jobs.
    find "$rd_history" -mindepth 1 -maxdepth 1 -type d -mmin +1440 -exec rm -rf {} \; 2>/dev/null || :
    rd_job="$(umask 077; mktemp -d "$rd_history/XXXXXXXXXXXX")" || { echo '{"ok":false,"error":"write_failed"}'; exit 0; }
    rd_receipt=${rd_job##*/}
    rd_meta="$rd_job/run.meta" rd_log="$rd_job/run.log"
    # Preserve the shared control view without moving the receipt's own files.
    (umask 077; : > "$rd_meta" && : > "$rd_log") &&
      rm -f "$rd_dir/run.meta" "$rd_dir/run.log" &&
      ln "$rd_meta" "$rd_dir/run.meta" && ln "$rd_log" "$rd_dir/run.log" ||
      { echo '{"ok":false,"error":"write_failed"}'; exit 0; }
  elif [ -n "${rd_lease:-}" ]; then
    # A previous bulk receipt may be hard-linked as the current control view.
    rm -f "$rd_meta" "$rd_log" || { rm -f "$@"; echo '{"ok":false,"error":"write_failed"}'; exit 0; }
  fi
  (umask 077; printf 'label=%s\nstarted=%s\nreceipt=%s\nboot=%s\n' "$LABEL" "$START" "$rd_receipt" "$rd_boot" > "$rd_meta") ||
    { rm -f "$@"; echo '{"ok":false,"error":"write_failed"}'; exit 0; }
  (
    umask 077
    if [ -n "$rd_receipt" ]; then
        set -f
        "$CMD" $ARGS > "$rd_log" 2>&1 &
        rd_worker=$!
        rd_worker_start="$(detached_pid_start "$rd_worker")"
        printf 'worker_pid=%s\nworker_start=%s\n' "$rd_worker" "$rd_worker_start" >> "$rd_meta"
        wait "$rd_worker"
    elif [ -n "$ARGS" ]; then
        set -f; "$CMD" $ARGS > "$rd_log" 2>&1
    elif [ -n "$ARG" ]; then
        "$CMD" "$ARG" > "$rd_log" 2>&1
    else
        "$CMD" > "$rd_log" 2>&1
    fi
    rd_rc=$?
    printf 'rc=%s\n' "$rd_rc" >> "$rd_meta"
    printf '%s|CONSOLE_ACTION|action=%s rc=%s\n' "$START" "$LABEL" "$rd_rc" >> /opt/var/log/vward/console-audit.log
  ) </dev/null >/dev/null 2>&1 &
  rd_pid=$!
  rd_pid_start="$(detached_pid_start "$rd_pid")"
  printf 'pid=%s\npid_start=%s\n' "$rd_pid" "$rd_pid_start" >> "$rd_meta"
  if [ -z "$rd_receipt" ]; then
    if [ "$rd_dir" = "$UPDATE_RUN_DIR" ]; then
        printf '{"ok":true,"action":"%s","started":true,"run_id":"%s/%s"}\n' "$LABEL" "$START" "$rd_pid"
    else
        printf '{"ok":true,"action":"%s","started":true}\n' "$LABEL"
    fi
  else
    printf '{"ok":true,"action":"%s","receipt":"%s","started":true}\n' "$LABEL" "$rd_receipt"
  fi
  exit 0
}
run_json(){
  # Read the job's identity and exit code together; an updater launch can
  # replace the current job while the browser is polling. Do not mix receipts.
  rj_pid= rj_label= rj_receipt= rj_rc= rj_started=
  while IFS='=' read -r rj_key rj_value; do
    case "$rj_key" in
      rc) rj_rc=$rj_value ;; pid) rj_pid=$rj_value ;; label) rj_label=$rj_value ;;
      receipt) rj_receipt=$rj_value ;; started) rj_started=$rj_value ;;
    esac
  done 2>/dev/null < "$1/run.meta" || :
  case "$rj_rc" in ''|*[!0-9]*) rj_rc=null ;; esac
  rj_active=false rj_interrupted=false rj_members='[]'
  [ "$rj_rc" = null ] && detached_any_live "$1" && rj_active=true
  if [ -n "$rj_receipt" ]; then
    if [ "$rj_rc" = null ] && [ "$rj_active" = false ] && [ -n "$rj_pid" ]; then
      # The worker may finish between reading rc and probing its PID.
      rj_last_rc="$(sed -n 's/^rc=//p' "$1/run.meta" 2>/dev/null)"
      case "$rj_last_rc" in ''|*[!0-9]*) rj_interrupted=true ;; *) rj_rc="$rj_last_rc" ;; esac
    fi
    if [ "$rj_label" = service-ai-all ]; then
      rj_members="$(grep -E '^info\.ai-member=[a-z0-9][a-z0-9.@_-]{0,62}\|(verified|waiting)$' "$1/run.log" 2>/dev/null |
        tail -n 300 | "$JQ" -Rn '[inputs | ltrimstr("info.ai-member=") | split("|") | {id:.[0],state:.[1]}] | unique_by(.id)')"
    fi
  fi
  "$JQ" -nc --arg label "$rj_label" \
    --arg started "$rj_started" \
    --arg pid "$rj_pid" --argjson running "$rj_active" --argjson rc "$rj_rc" --arg receipt "$rj_receipt" \
    --argjson interrupted "$rj_interrupted" --argjson members "${rj_members:-[]}" \
    --arg output "$(tail -n 40 "$1/run.log" 2>/dev/null | grep -v '^  \[')" \
    '{label:$label,started:$started,running:$running,finished:($rc != null),rc:$rc,output:$output}
      + (if ($label | startswith("update-")) and $started != "" and $pid != "" then {run_id:($started + "/" + $pid)} else {} end)
      + (if $receipt == "" then {} else {receipt:$receipt,interrupted:$interrupted,members:$members} end)'
}

CONFIG_ETC=${VWARD_CONSOLE_ETC:-/opt/etc/vward}
CONFIG_ROUTE_STATE=${VWARD_ROUTE_STATE:-/opt/var/lib/vward/route-engine}
CONFIG_HELPER=${VWARD_CONSOLE_CONFIG_BIN:-/opt/bin/vward-console-config.sh}

# ---------- Panel login with the Keenetic account ----------
# Off by default.  The router checks the password (challenge-response on its
# own /auth); VWARD keeps only a hash of the session token with an expiry.
AUTH_SESSIONS=${VWARD_CONSOLE_SESSIONS:-/tmp/vward-console-sessions}
if [ "$PANEL_HTTPS" = 1 ]; then
    AUTH_SESSIONS=${VWARD_CONSOLE_HTTPS_SESSIONS:-/opt/var/lib/vward/console-https-sessions}
fi
auth_https_store_safe(){
    [ -d "$AUTH_SESSIONS" ] && [ ! -L "$AUTH_SESSIONS" ] && [ -O "$AUTH_SESSIONS" ] &&
        [ "$(ls -ldn "$AUTH_SESSIONS" | awk 'NR==1 {print $1}')" = drwx------ ]
}
AUTH_URL=${VWARD_KEENETIC_AUTH_URL:-http://${VWARD_LAN_ADDRESS:-127.0.0.1}/auth}
AUTH_LOGIN=""

auth_cookie_token(){ printf '%s\n' "${HTTP_COOKIE:-}" | tr ';' '\n' | sed 's/^ *//' | awk -F= -v key="$PANEL_COOKIE" '$1==key{print $2; exit}'; }
auth_token_id(){ printf '%s' "$1" | sha256sum | cut -c1-64; }
auth_session_valid(){
    at="$(auth_cookie_token)"
    case "$at" in ''|*[!0-9a-f]*) return 1 ;; esac
    [ "${#at}" -eq 64 ] || return 1
    af="$AUTH_SESSIONS/$(auth_token_id "$at")"
    [ -f "$af" ] && [ ! -L "$af" ] || return 1
    anow="$(date +%s)"
    aexp="$(awk -F= '$1=="expires"{print $2; exit}' "$af")"
    case "$aexp" in ''|*[!0-9]*) return 1 ;; esac
    if [ "$PANEL_HTTPS" = 1 ]; then
        auth_https_store_safe && [ -O "$af" ] &&
            [ "$(ls -ldn "$af" | awk 'NR==1 {print $1}')" = -rw------- ] || return 1
        [ "$(awk -F= '$1=="host"{print $2; exit}' "$af")" = "$KEENDNS_HOST" ] &&
            [ "$(awk -F= '$1=="epoch"{print $2; exit}' "$af")" = "${KEENDNS_EPOCH:-0}" ] || return 1
        aissued="$(awk -F= '$1=="issued"{print $2; exit}' "$af")"
        case "$aissued" in ''|*[!0-9]*) return 1 ;; esac
        [ "$anow" -ge "$aissued" ] && [ "$aexp" -gt "$aissued" ] &&
            [ "$((aexp - aissued))" -le 43200 ] || return 1
    fi
    [ "$anow" -lt "$aexp" ] || { [ "$ACTION" = diagnostic-report ] || rm -f "$af"; return 1; }
    AUTH_LOGIN="$(awk -F= '$1=="login"{print $2; exit}' "$af")"
}

# ---------- Only devices registered in Keenetic ----------
# Off by default.  The caller's address must belong to a registered host in the
# router's host list (kept 30 s in RAM, re-read at once for an unknown address).
# The router itself always passes; when the host list cannot be read at all the
# request passes too, so a router hiccup never locks the owner out.
DEVICES_CACHE=${VWARD_CONSOLE_DEVICES_CACHE:-/tmp/vward-console-devices}
CLIENT_IP=${REMOTE_ADDR:-}; CLIENT_IP=${CLIENT_IP#::ffff:}
devices_refresh(){
    dr_tmp="$DEVICES_CACHE.$$"
    fetch_json "$VWARD_RCI_BASE/show/ip/hotspot" | "$JQ" -r '(.host // .hosts // []) | (if type == "object" then [.[]] else . end)
        | if length == 0 then error("empty") else . end
        | .[] | select(type == "object" and .registered == true and (.ip // "") != "" and .ip != "0.0.0.0") | .ip' > "$dr_tmp" 2>/dev/null ||
        { rm -f "$dr_tmp"; return 1; }
    { date +%s; cat "$dr_tmp"; } > "$dr_tmp.c" && mv -f "$dr_tmp.c" "$DEVICES_CACHE"; rm -f "$dr_tmp"
}
# device_state: registered | unregistered | unknown
device_state(){
    case "$CLIENT_IP" in 127.0.0.1|::1) echo registered; return ;; '') echo unregistered; return ;; esac
    ds_now="$(date +%s)"; ds_at=0
    [ ! -r "$DEVICES_CACHE" ] || read -r ds_at < "$DEVICES_CACHE"
    case "$ds_at" in ''|*[!0-9]*) ds_at=0 ;; esac
    if [ $((ds_now - ds_at)) -ge 30 ]; then devices_refresh || { echo unknown; return; }; ds_at=$ds_now; fi
    if grep -qxF "$CLIENT_IP" "$DEVICES_CACHE" 2>/dev/null; then echo registered; return; fi
    # A device registered a moment ago: one fresh look before saying no.
    if [ $((ds_now - ds_at)) -ge 5 ]; then
        devices_refresh || { echo unknown; return; }
        grep -qxF "$CLIENT_IP" "$DEVICES_CACHE" 2>/dev/null && { echo registered; return; }
    fi
    echo unregistered
}
# Local export: do not discover profile, refresh a device cache, or run probes.
if [ "$ACTION" = diagnostic-report ]; then
    [ "${REQUEST_METHOD:-GET}" = GET ] || {
        echo 'Status: 405 Method Not Allowed'
        echo 'Allow: GET'
        header_json
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }
    if [ "$DEVICES_ONLY" = 1 ] && ! auth_session_valid; then
        lr_registered=0
        case "$CLIENT_IP" in
            127.0.0.1|::1) lr_registered=1 ;;
            '') ;;
            *) if [ -f "$DEVICES_CACHE" ] && [ ! -L "$DEVICES_CACHE" ]; then
                   read -r lr_seen < "$DEVICES_CACHE"
                   case "$lr_seen" in
                       ''|*[!0-9]*) ;;
                       *) if [ "${#lr_seen}" -le 12 ]; then
                              lr_age=$(( $(date +%s) - lr_seen ))
                              if [ "$lr_age" -ge 0 ] && [ "$lr_age" -lt 30 ] &&
                                 tail -n +2 "$DEVICES_CACHE" | grep -Fxq -- "$CLIENT_IP"; then
                                  lr_registered=1
                              fi
                          fi ;;
                   esac
               fi ;;
        esac
        if [ "$lr_registered" != 1 ]; then
            echo 'Status: 403 Forbidden'
            header_json
            echo '{"ok":false,"error":"device_not_registered","login":true}'
            exit 0
        fi
    fi
    if [ "$AUTH_ENABLED" = 1 ] && ! auth_session_valid; then
        echo 'Status: 401 Unauthorized'
        header_json
        echo '{"ok":false,"error":"auth_required"}'
        exit 0
    fi

    # Bounded reads of local health markers; never read diaries/configurations.
    report_read() {
        [ -f "$1" ] && [ ! -L "$1" ] || return 1
        head -c "$2" "$1"
    }
    lr_router=$(report_read "${VWARD_CONSOLE_VERSION_CACHE:-/tmp/vward-console-version.json}" 16384) || lr_router=
    lr_version=$(report_read "${VWARD_LOCAL_REPORT_VERSION:-/opt/share/vward/VERSION}" 128 | head -n 1)
    lr_up=$(head -c 128 "${VWARD_LOCAL_REPORT_UPTIME:-/proc/uptime}" 2>/dev/null | awk 'NR == 1 {print $1}')
    lr_mem=$(head -c 4096 "${VWARD_LOCAL_REPORT_MEMINFO:-/proc/meminfo}" 2>/dev/null |
        awk '/^MemTotal:[ \t]/ && $2 ~ /^[0-9]+$/ {t=$2} /^MemAvailable:[ \t]/ && $2 ~ /^[0-9]+$/ {a=$2}
             END {printf "%s:%s",t,a}')
    lr_state=${VWARD_LOCAL_REPORT_STATE:-/tmp}
    lr_events=
    for lr_job in 'vward-wan-guard:WAN_GUARD_FAILED' \
                  'vward-tunnel-health-chain:TUNNEL_HEALTH_FAILED' \
                  'vward-route-reconciler-maint:ROUTE_RECONCILER_FAILED'; do
        lr_rc=$(report_read "$lr_state/${lr_job%%:*}.cron.rc" 16 | head -n 1)
        case "$lr_rc" in
            [1-9]|[1-9][0-9]|1[0-9][0-9]|2[0-4][0-9]|25[0-5])
                lr_events="$lr_events ${lr_job#*:}" ;;
        esac
    done
    header_json
    "$JQ" -cn --arg router "$lr_router" --arg version "$lr_version" \
        --arg up "$lr_up" --arg mem "$lr_mem" --arg events "$lr_events" '
        # Router jq has no regex support; validate the same narrow allowlists.
        def chars($lo; $hi): all(explode[]; . >= $lo and . <= $hi);
        def digits($max): type == "string" and length >= 1 and length <= $max and chars(48; 57);
        def version_suffix:
            split(".") as $s |
            (["dev","beta","alpha","rp","rc","preview"] | index($s[0])) != null and
            ($s[1:] | if length > 0 and (.[0] | digits(4)) then .[1:] else . end |
             length == 0 or
             ((length == 2 or length == 3) and .[0] == "fix" and all(.[1:][]; digits(4))));
        def vward_version: if type=="string" and length<=48 and
            (split("-") | (length == 1 or length == 2) and
             (.[0] | split(".") | (length == 2 or length == 3) and all(.[]; digits(4))) and
             (length == 1 or (.[1] | version_suffix)))
            then . else null end;
        def firmware: if type=="string" and length<=32 and
            (split(".") as $p | ($p[0] | digits(3)) and ($p[1] | digits(3)) and
             (($p | length) == 3 and ($p[2] | digits(4)) or
              ($p | length) == 5 and ($p[2] | length == 1 and chars(65; 90)) and
              ($p[3] | digits(4)) and
              ($p[4] | split("-") | length == 2 and all(.[]; digits(4)))))
            then . else null end;
        def model_id: type == "string" and startswith("KN-") and length == 7 and (.[3:] | digits(4));
        def model: if type=="string" then
                if startswith("Keenetic ") then .[9:]
                elif startswith("Netcraze ") then .[9:] else . end
            else "" end
            | . as $m | split(" (") as $p
            | if (($p[0] | model_id) or
                  (["Viva","Ultra","Giga","Hero","Speedster","Hopper","Extra","Start","Lite","Air","City","Runner","Sprinter","Peak","Titan","Giant","Voyager","Explorer","Skipper","Omni","Buddy"] | index($p[0])) != null) and
                 (($p | length) == 1 or
                  (($p | length) == 2 and ($p[1] | endswith(")") and (.[0:-1] | model_id))))
              then $m else null end;
        def metric($max): if (split(".") | (length == 1 or length == 2) and
                                  (.[0] | digits(12)) and (length == 1 or (.[1] | digits(6))))
            then tonumber | floor | if . <= $max then . else null end else null end;
        ($router | fromjson? // {} | if type=="object" then . else {} end) as $r |
        ($mem | split(":")) as $m |
        {ok:true,report:{schema:1,router:{model:(($r.model | model) // ($r.device | model)),
            firmware:(($r.title | firmware) // ($r.release | firmware))},vward_version:($version | vward_version),
            metrics:{uptime_seconds:($up | metric(315360000)),
                     memory_total_kb:(($m[0] // "") | metric(16777216)),
                     memory_available_kb:(($m[1] // "") | metric(16777216))},
            events:($events | split(" ") | map(select(length>0)))}}'
    exit 0
fi

# A device Keenetic does not know by address (a phone on the router's own VPN gets an address from the
# VPN pool, not its host entry) may sign in with the Keenetic account: only the login itself (and
# the state, and the logout) is open to it, everything else needs the session the login gives.
UNREG_AUTH=0
if [ "$DEVICES_ONLY" = 1 ] && [ "$ACTION" != ping ] && [ "$(device_state)" = unregistered ] && ! auth_session_valid; then
    if [ "$ACTION" = auth ]; then
        UNREG_AUTH=1
    else
        echo 'Status: 403 Forbidden'
        header_json
        echo '{"ok":false,"error":"device_not_registered","login":true}'
        exit 0
    fi
fi

if [ "$AUTH_ENABLED" = 1 ] && [ "$ACTION" != auth ] && [ "$ACTION" != ping ] && ! auth_session_valid; then
    echo 'Status: 401 Unauthorized'
    header_json
    echo '{"ok":false,"error":"auth_required"}'
    exit 0
fi

# The config handler invalidates after validation and keeps the cache for journal
# operations. Notes only update the bell's history.
if [ "${REQUEST_METHOD:-GET}" = POST ]; then
    case "$ACTION" in notes|config|doh-intent|doh-service|smartdns-server) ;; *) rm -rf "${NDM_CACHE_DIR:?}" 2>/dev/null ;; esac
fi

# vward-off: the emergency switch («Отключить VWARD», vward-off.sh). GET: its state. POST
# op=off (confirm=VWARD_OFF) or op=on: detached, thousands of routes take minutes; the Panel
# asks again until state is no longer «working». Never held back by a busy updater: it is the
# way out. Behind the login like every other action (until fix.26 it was ahead of it).
if [ "$ACTION" = vward-off ]; then
  header_json
  OFF_BIN=${VWARD_OFF_BIN:-/opt/bin/vward-off.sh}
  [ -x "$OFF_BIN" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  if [ "${REQUEST_METHOD:-GET}" = POST ]; then
    read_body 256
    VO_OP="$(form_value op)"
    case "$VO_OP" in
      off) [ "$(form_value confirm)" = VWARD_OFF ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; } ;;
      on) ;;
      *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
    esac
    printf '%s|CONSOLE_ACTION|action=vward-%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$VO_OP" >> /opt/var/log/vward/console-audit.log 2>/dev/null
    ( VWARD_OFF_BY=panel "$OFF_BIN" "$VO_OP" </dev/null >/dev/null 2>&1 & )
    # The switch writes «working» at once; a moment for it, so the answer already says so.
    vo_n=0; while [ "$vo_n" -lt 10 ] && ! grep -q '^state=working' "${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}/vward.off.status" 2>/dev/null; do
      vo_n=$((vo_n + 1)); sleep 0.2 2>/dev/null || { sleep 1; vo_n=10; }; done
  fi
  "$OFF_BIN" status 2>/dev/null | "$JQ" -cRn '[inputs | select(index("=") != null) | {key: .[:index("=")], value: .[index("=") + 1:]}] | from_entries
    | {ok: true, state: (.state // "on"), op: (.op // null), since: ((.since // "") | tonumber? // null),
       lists: ((.lists // "0") | tonumber? // 0), subnets: ((.subnets // "0") | tonumber? // 0),
       dns: ((.dns // "0") | tonumber? // 0), dns_kept: (.dns_kept == "1"),
       refused: ((.refused // "0") | tonumber? // 0), saved: ((.saved // "0") | tonumber? // 0),
       error: (.error // null)}'
  exit 0
fi

# notes: the bell's history, kept on the router (fix.26): the last 200 pop-ups the Panel showed.
# GET: newest first and when they were last read. POST op=add (sev, title, text, to, key: one
# key is taken once in 6 hours, so several open Panels write a warning once), op=read
# («Прочитать все») or op=resolve (key: the errors of an action that later succeeded). One line a note: id, time, sev, key, to, title, text, tab-separated.
if [ "$ACTION" = notes ]; then
  header_json
  NOTES_DIR=${VWARD_CONSOLE_NOTES:-/opt/var/lib/vward/console}
  NOTES=$NOTES_DIR/notes.tsv
  if [ "${REQUEST_METHOD:-GET}" = POST ]; then
    read_body 2048
    form_only op sev title text to key || { echo '{"ok":false,"error":"invalid_body"}'; exit 0; }
    (umask 077; mkdir -p "$NOTES_DIR") 2>/dev/null || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    NO_NOW="$(date +%s)"
    case "$(form_value op)" in
      read)
        printf '%s\n' "$NO_NOW" > "$NOTES_DIR/notes.read.$$" && mv -f "$NOTES_DIR/notes.read.$$" "$NOTES_DIR/notes.read" ;;
      # clear: the history goes for every device (owner 13.11.2026); what is wrong now is not
      # history - the Panel shows it from the router's state and it goes by itself.
      clear)
        (umask 077; : > "$NOTES.$$") && mv -f "$NOTES.$$" "$NOTES" || { rm -f "$NOTES.$$"; echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
        printf '%s\n' "$NO_NOW" > "$NOTES_DIR/notes.read.$$" && mv -f "$NOTES_DIR/notes.read.$$" "$NOTES_DIR/notes.read" ;;
      add)
        NO_SEV="$(form_value sev)"; NO_TO="$(form_value to)"; NO_KEY="$(form_value key)"
        case "$NO_SEV" in ok|err|info|warn|crit|news) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        case "$NO_TO" in *[!a-z0-9-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        case "$NO_KEY" in *[!A-Za-z0-9_-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        [ "${#NO_TO}" -le 64 ] && [ "${#NO_KEY}" -le 64 ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        # Tabs, line breaks and other control characters become spaces: one note is one line.
        NO_TITLE="$(form_decode title raw | tr '\000-\037\177' ' ')"
        NO_TEXT="$(form_decode text raw | tr '\000-\037\177' ' ')"
        [ -n "$NO_TITLE" ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        if [ -n "$NO_KEY" ] && tail -n 40 "$NOTES" 2>/dev/null |
            awk -F '\t' -v k="$NO_KEY" -v since=$((NO_NOW - 21600)) '$4 == k && $2 + 0 >= since {f = 1} END {exit !f}'; then
          echo '{"ok":true,"result":"unchanged"}'; exit 0
        fi
        (umask 077; printf '%s-%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$NO_NOW" "$$" "$NO_NOW" "$NO_SEV" "$NO_KEY" "$NO_TO" "$NO_TITLE" "$NO_TEXT" >> "$NOTES") ||
          { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
        if [ "$(wc -l < "$NOTES")" -gt 220 ]; then
          tail -n 200 "$NOTES" > "$NOTES.$$" && mv -f "$NOTES.$$" "$NOTES"; rm -f "$NOTES.$$"
        fi ;;
      # resolve KEY: the action succeeded later, its earlier errors leave the history (fix.31).
      # An error is kept as KEY_CODE, so every error of that action goes.
      resolve)
        NO_KEY="$(form_value key)"
        case "$NO_KEY" in ''|*[!A-Za-z0-9-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        [ "${#NO_KEY}" -le 64 ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        if [ -s "$NOTES" ]; then
          (umask 077; awk -F '\t' -v k="$NO_KEY" '!(($3 == "err" || $3 == "crit") && ($4 == k || index($4, k "_") == 1))' "$NOTES" > "$NOTES.$$") &&
            mv -f "$NOTES.$$" "$NOTES"; rm -f "$NOTES.$$"
        fi ;;
      *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
    esac
  fi
  read_first "$NOTES_DIR/notes.read" NO_READ
  case "$NO_READ" in ''|*[!0-9]*) NO_READ=0 ;; esac
  tail -n 200 "$NOTES" 2>/dev/null | "$JQ" -cRn --argjson read "$NO_READ" '{ok: true, read_at: $read,
    items: ([inputs | split("\t") | select(length == 7)
      | {id: .[0], at: (.[1] | tonumber? // 0), sev: .[2], key: .[3], to: .[4], title: .[5], text: .[6]}] | reverse)}'
  exit 0
fi

# Only an authenticated direct IPv4 LAN origin may configure the optional name.
# The HTTPS access guard above is unchanged; forwarded metadata is not authority.
panel_name_local() {
    [ "$PANEL_HTTPS" = 0 ] && [ "$PROFILE_READY" = true ] || return 1
    [ "${HTTP_X_FORWARDED_PROTO:-}" = "" ] && [ "${HTTP_FORWARDED:-}" = "" ] &&
        [ "${HTTP_X_FORWARDED_FOR:-}" = "" ] && [ "${HTTP_X_FORWARDED_HOST:-}" = "" ] || return 1
    case "${HTTP_HOST:-}" in
      "$VWARD_LAN_ADDRESS") ;;
      "$VWARD_LAN_ADDRESS":*) pn_port=${HTTP_HOST##*:}; case "$pn_port" in ''|*[!0-9]*) return 1;; esac
          [ "${#pn_port}" -le 5 ] && [ "$pn_port" -gt 0 ] && [ "$pn_port" -le 65535 ] || return 1 ;;
      *) return 1;;
    esac
    [ "$CLIENT_IP" != "$VWARD_LAN_ADDRESS" ] || return 1
    awk -v peer="$CLIENT_IP" -v lan="$VWARD_LAN_ADDRESS" -v subnet="$VWARD_LAN_SUBNET" '
      function ipv4(s, a,n,i,v) {
        n=split(s,a,"."); if(n!=4)return -1;
        v=0; for(i=1;i<=4;i++) {if(a[i]!~/^[0-9]+$/ || length(a[i])>3 || a[i]+0>255)return -1; v=v*256+a[i]}
        return v
      }
      BEGIN {
        if(split(subnet,b,"/")!=2 || b[2]!~/^[0-9]+$/ || b[2]+0<1 || b[2]+0>32)exit 1;
        p=ipv4(peer); l=ipv4(lan); n=ipv4(b[1]); if(p<0||l<0||n<0||p==l||p==0||int(p/16777216)==127)exit 1;
        w=2^(32-b[2]); exit !(int(p/w)==int(n/w)&&int(l/w)==int(n/w))
      }' </dev/null
}


if [ "$ACTION" = auth ]; then
    if [ "${REQUEST_METHOD:-GET}" = GET ]; then
        header_json
        LOGGED=false; auth_session_valid && LOGGED=true
        # The login gate only needs the host list when it must enforce it.
        auth_device=unknown
        if [ "$DEVICES_ONLY" = 1 ] || [ "$(qget view)" != gate ]; then
            auth_device=$(device_state)
        fi
        PN_EDIT=0
        PN_EPOCH=${KEENDNS_EPOCH:-0}
        case "$PN_EPOCH" in *[!0-9]*|0[0-9]*) PN_EPOCH=invalid;; esac
        if [ "$LOGGED" = true ] && [ "$AUTH_ENABLED" = 1 ] && [ "$(qget view)" != gate ] &&
           [ "$PN_EPOCH" != invalid ] && [ "${#PN_EPOCH}" -le 9 ] && panel_name_local; then PN_EDIT=1; fi
        "$JQ" -cn --argjson enabled "$([ "$AUTH_ENABLED" = 1 ] && echo true || echo false)" --argjson logged "$LOGGED" --arg login "$AUTH_LOGIN" --argjson hours "$AUTH_HOURS" \
            --argjson devices_only "$([ "$DEVICES_ONLY" = 1 ] && echo true || echo false)" --argjson https "$PANEL_HTTPS" --argjson named "$PANEL_NAME_ACTIVE" --arg ip "$CLIENT_IP" --arg state "$auth_device" --argjson pn_edit "$PN_EDIT" --arg pn_host "$KEENDNS_HOST" --arg pn_proxy "$KEENDNS_PROXY" --arg pn_epoch "$PN_EPOCH" \
            '{ok:true,enabled:$enabled,logged_in:$logged,login:$login,session_hours:$hours,devices_only:$devices_only,device:{ip:$ip,state:$state}} + (if $https==1 then {https_required:true} else {} end)  + (if $named==1 then {keendns_enabled:true} else {} end) + (if $pn_edit==1 then {keendns_editable:true,keendns_host:$pn_host,keendns_proxy:$pn_proxy,keendns_epoch:$pn_epoch} else {} end)'
        exit 0
    fi
    read_body 1024 header
    AOP="$(form_value op)"
    if [ "$PANEL_HTTPS" = 1 ]; then
        case "$AOP" in login|logout) ;; *)
            echo 'Status: 403 Forbidden'
            header_json
            echo '{"ok":false,"error":"local_access_settings_only"}'
            exit 0
            ;;
        esac
    fi
    if [ "$UNREG_AUTH" = 1 ]; then
        case "$AOP" in login|logout) ;; *) echo 'Status: 403 Forbidden'; header_json; echo '{"ok":false,"error":"device_not_registered","login":true}'; exit 0 ;; esac
    fi
    umask 077
    if [ "$PANEL_HTTPS" = 1 ]; then
        if [ ! -e "$AUTH_SESSIONS" ] && [ ! -L "$AUTH_SESSIONS" ]; then
            mkdir -p -m 0700 "$AUTH_SESSIONS" 2>/dev/null
        fi
        auth_https_store_safe || { header_json; echo '{"ok":false,"error":"session_failed"}'; exit 0; }
        # Keep login attempts in a separate private, volatile directory.
        AUTH_RATE_DIR=${VWARD_CONSOLE_HTTPS_RATE_DIR:-/tmp/vward-console-https-rate}
        if [ ! -e "$AUTH_RATE_DIR" ] && [ ! -L "$AUTH_RATE_DIR" ]; then
            mkdir -m 0700 "$AUTH_RATE_DIR" 2>/dev/null
        fi
        [ -d "$AUTH_RATE_DIR" ] && [ ! -L "$AUTH_RATE_DIR" ] && [ -O "$AUTH_RATE_DIR" ] &&
            [ "$(ls -ldn "$AUTH_RATE_DIR" | awk 'NR==1 {print $1}')" = drwx------ ] || {
                header_json; echo '{"ok":false,"error":"session_failed"}'; exit 0;
            }
        FAILS="$AUTH_RATE_DIR/.failures"
    else
        mkdir -p "$AUTH_SESSIONS" 2>/dev/null; chmod 0700 "$AUTH_SESSIONS" 2>/dev/null
        FAILS="$AUTH_SESSIONS/.failures"
    fi


    # Challenge-response against the router: never sends or stores the password.
    auth_keenetic(){
        ak_login="$1"; ak_jar="$(mktemp /tmp/vward-console-auth.XXXXXX)" || return 2; ak_hdr="$ak_jar.h"; ak_body="$ak_jar.b"
        ak_code="$("$CURL" -s -o /dev/null -D "$ak_hdr" -c "$ak_jar" --connect-timeout 3 --max-time 6 -w '%{http_code}' "$AUTH_URL" 2>/dev/null)"
        if [ "$ak_code" != 401 ]; then rm -f "$ak_jar" "$ak_hdr" "$ak_body"; return 2; fi
        ak_realm="$(tr -d '\r' < "$ak_hdr" | awk -F': ' 'tolower($1)=="x-ndm-realm"{print $2; exit}')"
        ak_chal="$(tr -d '\r' < "$ak_hdr" | awk -F': ' 'tolower($1)=="x-ndm-challenge"{print $2; exit}')"
        case "$ak_realm$ak_chal" in *[!A-Za-z0-9._\ -]*|'') rm -f "$ak_jar" "$ak_hdr" "$ak_body"; return 2 ;; esac
        # The password is decoded on a pipe into the hash, never into argv.
        ak_md5="$({ printf '%s:%s:' "$ak_login" "$ak_realm"; form_decode password raw; } | md5sum | cut -c1-32)"
        ak_sha="$(printf '%s%s' "$ak_chal" "$ak_md5" | sha256sum | cut -c1-64)"
        printf '{"login":"%s","password":"%s"}' "$ak_login" "$ak_sha" > "$ak_body"
        ak_code="$("$CURL" -s -o /dev/null -b "$ak_jar" -c "$ak_jar" -H 'Content-Type: application/json' --data-binary "@$ak_body" --connect-timeout 3 --max-time 6 -w '%{http_code}' "$AUTH_URL" 2>/dev/null)"
        rm -f "$ak_jar" "$ak_hdr" "$ak_body"
        [ "$ak_code" = 200 ] && return 0
        return 1
    }

    auth_new_session(){
        find "$AUTH_SESSIONS" -type f ! -name '.*' -mmin +$((AUTH_HOURS * 60)) -exec rm -f {} + 2>/dev/null
        an_token="$(head -c 32 /dev/urandom | od -An -tx1 | tr -d ' \n')"
        [ "${#an_token}" -eq 64 ] || return 1
        an_issued=$(date +%s)
        if [ "$PANEL_HTTPS" = 1 ]; then
            # A router without a synchronized clock must not mint a durable session.
            [ "$an_issued" -ge 1704067200 ] 2>/dev/null || return 1
        fi
        an_file=$(mktemp "$AUTH_SESSIONS/.new.XXXXXX") || return 1
        { printf 'login=%s\nexpires=%s\n' "$1" $((an_issued + AUTH_HOURS * 3600))
          if [ "$PANEL_HTTPS" = 1 ]; then printf 'issued=%s\nhost=%s\nepoch=%s\n' "$an_issued" "$KEENDNS_HOST" "${KEENDNS_EPOCH:-0}"; fi
        } > "$an_file" && mv -f "$an_file" "$AUTH_SESSIONS/$(auth_token_id "$an_token")" ||
            { rm -f "$an_file"; return 1; }
        AUTH_COOKIE="$PANEL_COOKIE=$an_token; Path=/; HttpOnly; SameSite=Strict; Max-Age=$((AUTH_HOURS * 3600))$PANEL_COOKIE_ATTR"
    }

    auth_login_checked(){
        # Brute force: 5 failures within 5 minutes block further attempts for 5 minutes.
        now="$(date +%s)"
        recent="$(awk -v n="$now" '$1+0 > n-300 {c++} END{print c+0}' "$FAILS" 2>/dev/null)"
        [ "${recent:-0}" -lt 5 ] || { header_json; echo '{"ok":false,"error":"too_many_attempts"}'; exit 0; }
        ALOGIN="$(form_value login)"
        printf '%s\n' "$ALOGIN" | grep -Eq '^[A-Za-z0-9._@-]{1,64}$' || { header_json; echo '{"ok":false,"error":"invalid_login"}'; exit 0; }
        auth_keenetic "$ALOGIN"; arc=$?
        if [ "$arc" = 2 ]; then header_json; echo '{"ok":false,"error":"router_auth_unavailable"}'; exit 0; fi
        if [ "$arc" != 0 ]; then
            echo "$now" >> "$FAILS"; tail -n 20 "$FAILS" > "$FAILS.t" 2>/dev/null && mv "$FAILS.t" "$FAILS"
            printf '%s|CONSOLE_AUTH|login_failed login=%s ip=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$ALOGIN" "$CLIENT_IP" >> /opt/var/log/vward/console-audit.log 2>/dev/null
            header_json; echo '{"ok":false,"error":"wrong_credentials"}'; exit 0
        fi
        : > "$FAILS"
    }

    case "$AOP" in
        login|enable)
            auth_login_checked
            if [ "$AOP" = enable ]; then
                [ -x "$CONFIG_HELPER" ] || { header_json; echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
                AOUT="$("$CONFIG_HELPER" console-auth 1 2>/dev/null | tail -n 1)"
                case "$AOUT" in result=*) ;; *) header_json; "$JQ" -cn --arg e "${AOUT#error=}" '{ok:false,error:$e}'; exit 0 ;; esac
            fi
            auth_new_session "$ALOGIN" || { header_json; echo '{"ok":false,"error":"session_failed"}'; exit 0; }
            printf '%s|CONSOLE_AUTH|%s login=%s ip=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$AOP" "$ALOGIN" "$CLIENT_IP" >> /opt/var/log/vward/console-audit.log 2>/dev/null
            echo "Set-Cookie: $AUTH_COOKIE"; header_json; echo '{"ok":true}'
            ;;
        logout)
            at="$(auth_cookie_token)"; case "$at" in ''|*[!0-9a-f]*) ;; *) rm -f "$AUTH_SESSIONS/$(auth_token_id "$at")" ;; esac
            echo "Set-Cookie: $PANEL_COOKIE=; Path=/; HttpOnly; SameSite=Strict; Max-Age=0$PANEL_COOKIE_ATTR"; header_json; echo '{"ok":true}'
            ;;
        disable)
            header_json
            [ "$AUTH_ENABLED" = 0 ] || auth_session_valid || { echo '{"ok":false,"error":"auth_required"}'; exit 0; }
            [ "$PANEL_NAME_ACTIVE" = 0 ] || { echo '{"ok":false,"error":"disable_keendns_first"}'; exit 0; }
            [ "$(form_value confirm)" = CONSOLE_AUTH_DISABLE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
            [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
            AOUT="$("$CONFIG_HELPER" console-auth 0 2>/dev/null | tail -n 1)"
            case "$AOUT" in result=*) echo '{"ok":true}' ;; *) "$JQ" -cn --arg e "${AOUT#error=}" '{ok:false,error:$e}' ;; esac
            ;;
        keendns-set|keendns-off)
            header_json
            [ "$AUTH_ENABLED" = 1 ] && auth_session_valid || { echo '{"ok":false,"error":"auth_required"}'; exit 0; }
            panel_name_local || { echo '{"ok":false,"error":"local_access_settings_only"}'; exit 0; }
            [ "${HTTP_ORIGIN:-}" = "http://$HTTP_HOST" ] || { echo '{"ok":false,"error":"request_guard_failed"}'; exit 0; }
            [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
            if [ "$AOP" = keendns-set ]; then
                form_only op confirm name epoch || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
                [ "$(form_value confirm)" = CONSOLE_KEENDNS_SET ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
                PN_EPOCH=$(form_value epoch)
                case "$PN_EPOCH" in ''|*[!0-9]*|0[0-9]*) echo '{"ok":false,"error":"keendns_conflict"}'; exit 0;; esac
                [ "${#PN_EPOCH}" -le 9 ] || { echo '{"ok":false,"error":"keendns_conflict"}'; exit 0; }
                PN_NAME=$(form_value name)
                ads_valid_domain "$PN_NAME" || { echo '{"ok":false,"error":"invalid_domain"}'; exit 0; }
                # UI cannot authorize an unverified terminating proxy. Retain the CLI-only
                # loopback admission workflow and refuse implicit conversion of that mode.
                [ "$KEENDNS_PROXY" != loopback ] || { echo '{"ok":false,"error":"local_access_settings_only"}'; exit 0; }
                PN_OUT=$(VWARD_KEENDNS_EXPECT_EPOCH="$PN_EPOCH" "$CONFIG_HELPER" console-keendns "$PN_NAME" tls 2>/dev/null); PN_RC=$?
            else
                form_only op confirm epoch || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
                [ "$(form_value confirm)" = CONSOLE_KEENDNS_OFF ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
                PN_EPOCH=$(form_value epoch)
                case "$PN_EPOCH" in ''|*[!0-9]*|0[0-9]*) echo '{"ok":false,"error":"keendns_conflict"}'; exit 0;; esac
                [ "${#PN_EPOCH}" -le 9 ] || { echo '{"ok":false,"error":"keendns_conflict"}'; exit 0; }
                PN_OUT=$(VWARD_KEENDNS_EXPECT_EPOCH="$PN_EPOCH" "$CONFIG_HELPER" console-keendns off 2>/dev/null); PN_RC=$?
            fi
            PN_LAST=$(printf '%s\n' "$PN_OUT" | tail -n 1)
            case "$PN_RC:$PN_LAST" in
                0:result=changed|0:result=unchanged) echo '{"ok":true}' ;;
                *) case "$PN_LAST" in error=*) ;; *) PN_LAST=error=action_unavailable;; esac
                    "$JQ" -cn --arg e "${PN_LAST#error=}" '{ok:false,error:$e}' ;;
            esac ;;
        devices)
            header_json
            [ "$AUTH_ENABLED" = 0 ] || auth_session_valid || { echo '{"ok":false,"error":"auth_required"}'; exit 0; }
            DV="$(form_value value)"; case "$DV" in 0|1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
            # Turning it on from a device that would be shut out is refused.
            if [ "$DV" = 1 ]; then
                case "$(device_state)" in registered) ;; unknown) echo '{"ok":false,"error":"devices_unavailable"}'; exit 0 ;; *) echo '{"ok":false,"error":"this_device_not_registered"}'; exit 0 ;; esac
            fi
            [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
            AOUT="$("$CONFIG_HELPER" console-devices "$DV" 2>/dev/null | tail -n 1)"
            printf '%s|CONSOLE_DEVICES|only_registered=%s ip=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$DV" "$CLIENT_IP" >> /opt/var/log/vward/console-audit.log 2>/dev/null
            case "$AOUT" in result=*) echo '{"ok":true}' ;; *) "$JQ" -cn --arg e "${AOUT#error=}" '{ok:false,error:$e}' ;; esac
            ;;
        *) header_json; echo '{"ok":false,"error":"invalid_operation"}' ;;
    esac
    exit 0
fi

# Explicit Entware reference comparison, never called by background polling.
# Reference bytes: official HTTPS mipselsf-k3.4 Packages.gz and exact IPKs,
# checked against the index on 2026-12-27; not an authenticated historic
# installation record. A same-version rebuild is possible. No install,
# package execution, network request or repair is performed here.
entware_ref_rows() {
    cat <<'EOF'
curl|8.23.0-1|bin/curl|bin/curl|9e68a80cbac519f77d4a0d2f9f01fa12b90c236324809989320580b150dfdaf9|c574651cac742b5e291a001c7c246e3cdb98a580f210b8bd3874d8868b99be5a
libcurl|8.23.0-1|lib/libcurl.so.4|lib/libcurl.so.4.8.0|48d613add1c926817438ce9f15f645a1a6c688b186fd19337e9d39a8dbe6c205|d9388bd8c7f74178ed8615c2669f79ce16142de7096ae7a8c587f6a453dc592d
jq|1.8.2-1|bin/jq|bin/jq|0e470fc9b4dd48dac4d8b41f48bb95714cde6ebd0b42be39f245a3ddceb881c2|ddc64a738e64776beb1886a23db527c40862c92a1354ec017726593f942dbdb8
jq|1.8.2-1|lib/libjq.so.1|lib/libjq.so.1.0.4|f274a97b967acede33e2c26b4f9869d2cf4dd9cd01c54e021bd680738d8a9081|ddc64a738e64776beb1886a23db527c40862c92a1354ec017726593f942dbdb8
libc|2.27-12|lib/ld-2.27.so|lib/ld-2.27.so|1dd45b0bcd13aa1b175aaa2a8884febfe93893fd649fdbd60b6644bd59fd23c5|45c7ef0bda2acb4475a75efee9734e83f69f54e128971b7a196d88c8b048a222
libc|2.27-12|lib/libc.so.6|lib/libc-2.27.so|2ec27563529ca8afd7380500bf9eb87a4831c176446d1012d870bd8abddbe981|45c7ef0bda2acb4475a75efee9734e83f69f54e128971b7a196d88c8b048a222
libgcc|8.4.0-12|lib/libgcc_s.so.1|lib/libgcc_s.so.1|0f43a1629f5414c7b7f38ded75198c06ee46ccff07893b98d70489c635985abd|bbecc26b579470d52053b72e41dddb70415963eac9f74baf1747b9d2ecdcaaa3
libpthread|2.27-12|lib/libpthread.so.0|lib/libpthread-2.27.so|f7b578dc32a2a706a9d98a997a1fc5187254884569dcfd9605bcf9daa0b2af15|8f50a9f331ad7b2bf6125c8826f71b643db62a113f09a93a3827ef3520bb3d34
libopenssl|3.5.9-3|lib/libssl.so.3|lib/libssl.so.3|e8f4975eb5b5b983a461a43961015395fb3d82cbdee787904898480de1cb3938|f9fa18a15c0e8683c92ec00831fdc25ae0b71fca2652597c83492ea950502061
libopenssl|3.5.9-3|lib/libcrypto.so.3|lib/libcrypto.so.3|eeb84105cbb25c7e1d4729bda5cbc11bf12f4bbb1949b223a0bf18bd05df0426|f9fa18a15c0e8683c92ec00831fdc25ae0b71fca2652597c83492ea950502061
libnghttp2|1.70.0-1|lib/libnghttp2.so.14|lib/libnghttp2.so.14.29.5|f682ff5af5a030dabc377827ca382d4b1356abd133a3ac1039a6b7bd5dc4d8d4|cd0a37d8a31b79b5382448b3b00c25e9ca45e01c61cf911f5aee3c353e9da4f0
zlib|2.3.3-2|lib/libz.so.1|lib/libz.so.1.3.1.zlib-ng|08aa29ae35ad6bd3ea59b4666a0da1493de2e634ceac1822a174f759adc4fa4d|e0a35204c1bea9e8ee024fce28eb318735ca0f7dbd4d4f81488cce02fcc3f6f3
libatomic|8.4.0-12|lib/libatomic.so.1|lib/libatomic.so.1.2.0|be11f02836b1ff73fd4b524c9ec487ce9c778c861d2f4e1f9a1a34ce7af85aea|acaf79117b6195761f01b7188ed69bd3253580060b0bd5e4062a476290a26a5b
EOF
}
console_uptime() {
    IFS=' ' read -r eu_rest _ < /proc/uptime || return 1
    eu_rest=${eu_rest%%.*}
    case "$eu_rest" in ''|*[!0-9]*) return 1 ;; esac
    printf '%s\n' "$eu_rest"
}
entware_sha() {
    es_sum=$(timeout -s KILL 2 "$ed_sha" "$1" 2>/dev/null) || return 1
    es_sum=${es_sum%% *}
    case "$es_sum" in ''|*[!0-9a-f]*) return 1 ;; esac
    [ "${#es_sum}" -eq 64 ] || return 1
    printf '%s\n' "$es_sum"
}
entware_check() (
    umask 077
    ed_sha=$(command -v sha256sum) && command -v timeout >/dev/null 2>&1 &&
        [ "$(printf abc | timeout -s KILL 2 "$ed_sha" 2>/dev/null | awk 'NR==1{print $1}')" = ba7816bf8f01cfea414140de5dae2223b00361a396177a9cb410ff61f20015ad ] ||
        { echo '{"ok":false,"error":"entware_check_tool_unavailable"}'; exit; }
    ed_dir=${VWARD_ENTWARE_DIAG_DIR:-/tmp/vward-entware-diag}
    mkdir -m 0700 "$ed_dir" 2>/dev/null || :
    [ -d "$ed_dir" ] && [ ! -L "$ed_dir" ] && [ -O "$ed_dir" ] &&
      [ "$(ls -ldn "$ed_dir" | awk 'NR==1{print $1}')" = drwx------ ] ||
        { echo '{"ok":false,"error":"entware_check_unavailable"}'; exit; }
    mkdir "$ed_dir/lock" 2>/dev/null ||
        { echo '{"ok":false,"error":"entware_check_busy"}'; exit; }
    trap 'rmdir "$ed_dir/lock" 2>/dev/null || :' EXIT
    trap 'exit 130' HUP INT TERM
    ed_start=$(console_uptime) || { echo '{"ok":false,"error":"entware_check_unavailable"}'; exit; }
    ed_last=
    if [ -f "$ed_dir/last" ] && [ ! -L "$ed_dir/last" ]; then read -r ed_last < "$ed_dir/last"; fi
    case "$ed_last" in ''|*[!0-9]*) ;; *)
        if [ "${#ed_last}" -le 12 ] && [ "$ed_start" -ge "$ed_last" ] && [ "$((ed_start-ed_last))" -lt 60 ]; then
            echo '{"ok":false,"error":"entware_check_rate_limited"}'; exit
        fi ;;
    esac
    [ ! -L "$ed_dir/last" ] && printf '%s\n' "$ed_start" > "$ed_dir/last" ||
        { echo '{"ok":false,"error":"entware_check_unavailable"}'; exit; }
    ed_db=${VWARD_OPKG_STATUS:-/opt/lib/opkg/status}
    ed_meta=
    if [ -f "$ed_db" ] && [ ! -L "$ed_db" ] && [ -O "$ed_db" ]; then
        ed_size=$(ls -ldn "$ed_db" | awk 'NR==1{print $5}')
        case "$ed_size" in ''|*[!0-9]*) ;; *)
            if [ "$ed_size" -le 1048576 ]; then
                ed_meta=$(timeout -s KILL 2 awk '
                    BEGIN {RS="";FS="\n"}
                    {
                        p=v=a=st=""; np=nv=na=ns=0
                        for(i=1;i<=NF;i++) {
                            if($i~/^Package: /){p=substr($i,10);np++}
                            if($i~/^Version: /){v=substr($i,10);nv++}
                            if($i~/^Architecture: /){a=substr($i,15);na++}
                            if($i~/^Status: /){st=substr($i,9);ns++}
                        }
                        if(p~/^(curl|libcurl|jq|libc|libgcc|libpthread|libopenssl|libnghttp2|zlib|libatomic)$/){
                            seen[p]++
                            if(np==1&&nv==1&&na==1&&ns==1&&st~/ installed$/&&v~/^[A-Za-z0-9.+~-]+$/&&length(v)<=64&&a~/^[A-Za-z0-9_.-]+$/&&length(a)<=64){ver[p]=v;arch[p]=a}
                        }
                    }
                    END{for(p in seen)if(seen[p]==1&&ver[p]!=""&&arch[p]!="")print p "|" ver[p] "|" arch[p]}
                ' "$ed_db" 2>/dev/null) || ed_meta=
            fi ;;
        esac
    fi
    ed_prefix=$(readlink -f "${VWARD_ROOT_PREFIX:-}/opt" 2>/dev/null) || ed_prefix=
    entware_ref_rows | while IFS='|' read -r ed_pkg ed_version ed_alias ed_target ed_expected ed_ipk; do
        ed_installed=$(printf '%s\n' "$ed_meta" | awk -F'|' -v p="$ed_pkg" '$1==p{print $2 "|" $3}')
        ed_v=${ed_installed%%|*}; ed_a=${ed_installed#*|}
        ed_state=reference_unknown ed_first= ed_second=
        if [ "$ed_v" = "$ed_version" ] && [ "$ed_a" = mipsel-3.4 ]; then
            ed_now=$(console_uptime) || ed_now=$((ed_start+12))
            ed_file="$ed_prefix/$ed_alias"
            ed_real=$(readlink -f "$ed_file" 2>/dev/null)
            if [ "$((ed_now-ed_start))" -ge 12 ]; then ed_state=budget_exhausted
            elif [ -z "$ed_prefix" ] || [ "$ed_real" != "$ed_prefix/$ed_target" ] || [ ! -f "$ed_real" ] || [ -L "$ed_real" ] || [ ! -O "$ed_real" ]; then
                ed_state=path_unverified
            else
                ed_before=$(LC_ALL=C ls -ldni "$ed_real" 2>/dev/null)
                ed_safe=$(printf '%s\n' "$ed_before" | awk 'NR==1&&substr($2,1,1)=="-"&&substr($2,6,1)!="w"&&substr($2,9,1)!="w"&&$6~/^[0-9]+$/&&$6<=8388608{print "yes"}')
                if [ "$ed_safe" != yes ]; then ed_state=path_unverified
                else
                    ed_state=read_unverified
                    ed_first=$(entware_sha "$ed_real") || ed_first=
                    ed_now=$(console_uptime) || ed_now=$((ed_start+12))
                    if [ -n "$ed_first" ] && [ "$((ed_now-ed_start))" -lt 12 ]; then
                        ed_second=$(entware_sha "$ed_real") || ed_second=
                        ed_after=$(LC_ALL=C ls -ldni "$ed_real" 2>/dev/null)
                        if [ "$(readlink -f "$ed_file" 2>/dev/null)" != "$ed_real" ] || [ "$ed_before" != "$ed_after" ]; then
                            ed_state=unstable_read
                        elif [ -n "$ed_second" ]; then
                            if [ "$ed_first" != "$ed_second" ]; then ed_state=unstable_read
                            elif [ "$ed_first" = "$ed_expected" ]; then ed_state=matches_reference
                            else ed_state=different_reference
                            fi
                        fi
                    fi
                fi
            fi
        fi
        printf '%s|%s|%s|%s|%s|%s|%s|%s|%s|%s\n' "$ed_pkg" "$ed_alias" "$ed_v" "$ed_a" "$ed_version" "$ed_state" "$ed_expected" "$ed_ipk" "$ed_first" "$ed_second"
    done | "$JQ" -Rn '
        def optional: if .=="" then null else . end;
        {ok:true, reference:{date:"2026-12-27",feed:"https://bin.entware.net/mipselsf-k3.4/",architecture:"mipsel-3.4",signature_verified:false},
         files:[inputs|split("|")|{package:.[0],file:.[1],installed_version:(.[2]|optional),installed_arch:(.[3]|optional),
            reference_version:.[4],state:.[5],reference_sha256:.[6],package_sha256:.[7],sha256_first:(.[8]|optional),sha256_second:(.[9]|optional)}]}'
)
if [ "$ACTION" = entware-check ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    entware_check
    exit 0
fi

part_binary_version() (
    [ ! -L "$1" ] && [ -f "$1" ] && [ -O "$1" ] && [ -x "$1" ] || exit 1
    # The bytes of an executable that another account can replace are not an
    # installed-version authority. Report unknown without starting it.
    LC_ALL=C ls -ld "$1" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}' || exit 1
    command -v timeout >/dev/null 2>&1 || exit 1
    umask 077
    pbv_tmp=$(mktemp "${TMPDIR:-/tmp}/vward-part-version.XXXXXX") || exit 1
    trap 'rm -f "$pbv_tmp"' EXIT
    # timeout supervises the invoked child rather than a delayed kill of a PID
    # that could have already exited. No support on the device means unknown.
    ( ulimit -f 1 && exec timeout -s KILL 1 "$1" version ) >"$pbv_tmp" 2>/dev/null || exit 1
    LC_ALL=C awk -v component="$2" '
        NR == 1 && $1 == component && length($2) <= 64 &&
          ($2 ~ /^v?[0-9]+\.[0-9]+\.[0-9]+[-+.A-Za-z0-9]*$/ ||
            (component == "vward-core" && $2 == "proto-5")) { ver=$2 }
        END {if ((NR == 1 || component == "Xray") && ver != "") print ver; else exit 1}
    ' "$pbv_tmp"
)
part_dns_binary() {
    if [ -n "${VWARD_DNS_BIN:-}" ]; then printf '%s\n' "$VWARD_DNS_BIN"; return; fi
    case "$(uname -m)" in
        aarch64|arm64) pda=arm64 ;;
        x86_64|amd64) pda=amd64 ;;
        mips*)
            if [ "$(dd if=/bin/sh bs=1 skip=5 count=1 2>/dev/null)" = "$(printf '\002')" ]; then pda=mips
            else pda=mipsle; fi ;;
        *) return 1 ;;
    esac
    printf '%s\n' "${VWARD_ROOT_PREFIX:-}/opt/share/vward/dns-media/vward-dns-linux-$pda"
}
# Independent versions are requested only when the Components page is open.
# General status and routing do not execute either installed binary.
PART_CORE_BINARY=${VWARD_CORE_BIN:-${VWARD_ROOT_PREFIX:-}/opt/share/vward/core/vward-core}
if [ "$ACTION" = component-versions ] || [ "$ACTION" = status ]; then
    PART_DNS_BINARY=$(part_dns_binary) || PART_DNS_BINARY=
fi
if [ "$ACTION" = component-versions ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    part_core_ver=$(part_binary_version "$PART_CORE_BINARY" vward-core) || part_core_ver=
    part_dns_ver=$(part_binary_version "$PART_DNS_BINARY" vward-dns) || part_dns_ver=
    part_xray_ver=$(part_binary_version "${VWARD_XRAY_BIN:-${VWARD_ROOT_PREFIX:-}/opt/share/vward/vless-engine/xray}" Xray) || part_xray_ver=
    part_candidate=null
    part_updater=${VWARD_UPDATER_BIN:-/opt/share/vward/updater/current/vward-update.sh}
    if [ -x "$part_updater" ] && [ -n "$part_dns_ver" ]; then
        part_candidate=$("$part_updater" --status-dns-candidate 2>/dev/null) || part_candidate=null
    fi
    part_xray_candidate=null
    part_xray_engine=${VWARD_VLESS_ENGINE_BIN:-/opt/bin/vward-vless-engine.sh}
    if [ -x "$part_xray_engine" ] && [ -n "$part_xray_ver" ]; then
        part_xray_candidate=$("$part_xray_engine" pinned-update 2>/dev/null | "$JQ" -Rn '
          reduce inputs as $l ({}; ($l | split("=")) as $p |
            if ($p | length) == 2 and ($p[0] | IN("installed","candidate","arch","token")) then .[$p[0]] = $p[1] else . end) |
          if keys == ["arch","candidate","installed","token"] then . else null end') || part_xray_candidate=null
    fi
    part_core_candidate=null
    part_route_engine=${VWARD_ROUTE_ENGINE_INIT:-/opt/etc/init.d/S91vward-route-engine}
    if [ -x "$part_route_engine" ] && [ -n "$part_core_ver" ]; then
        part_core_candidate=$("$part_route_engine" core-pinned-update 2>/dev/null | "$JQ" -Rn '
          reduce inputs as $l ({}; ($l | split("=")) as $p |
            if ($p | length) == 2 and ($p[0] | IN("installed","candidate","arch","token")) then .[$p[0]] = $p[1] else . end) |
          if keys == ["arch","candidate","installed","token"] then . else null end') || part_core_candidate=null
    fi
    part_awg_candidate=null
    part_awg_engine=${VWARD_AWG_ENGINE_BIN:-/opt/bin/vward-awg-engine.sh}
    if [ -x "$part_awg_engine" ]; then
        part_awg_candidate=$("$part_awg_engine" pinned-update 2>/dev/null | "$JQ" -Rn '
          reduce inputs as $l ({}; ($l | split("=")) as $p |
            if ($p | length) == 2 and ($p[0] | IN("installed","candidate","os","arch","token")) then .[$p[0]] = $p[1] else . end) |
          if keys == ["arch","candidate","installed","os","token"] then . else null end') || part_awg_candidate=null
    fi
    "$JQ" -n --argjson core_candidate "$part_core_candidate" --argjson awg_candidate "$part_awg_candidate" --arg core "$part_core_ver" --arg dns "$part_dns_ver" --arg xray "$part_xray_ver" --argjson candidate "$part_candidate" --argjson xray_candidate "$part_xray_candidate" '
        {ok: true, installed_versions: {
            "routing-core": ($core | if . == "" then null else . end),
            "vward-dns": ($dns | if . == "" then null else . end),
            vless: ($xray | if . == "" then null else . end)
        }, dns_update_candidate: $candidate, xray_update_candidate: $xray_candidate, core_update_candidate: $core_candidate, awg_update_candidate: $awg_candidate}'
    exit 0
fi

if [ "$ACTION" = wifi-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    WCONF=/opt/etc/vward/wifi-client-guard.conf
    WSTATE=/opt/var/lib/vward/wifi-client-guard
    wconf(){ awk -F= -v k="$1" '$1==k{print substr($0,index($0,"=")+1);exit}' "$WCONF" 2>/dev/null; }
    ENABLED="$(wconf ENABLED)"; [ "$ENABLED" = 1 ] || ENABLED=0
    CONTROL_ENABLED="$(wconf CONTROL_ENABLED)"; [ "$CONTROL_ENABLED" = 1 ] || CONTROL_ENABLED=0
    AUTO_APPLY="$(wconf AUTO_APPLY)"; [ "$AUTO_APPLY" = 1 ] || AUTO_APPLY=0
    CLIENTS="$(awk -F '\t' 'NF>=9 && $2 ~ /^([0-9a-fA-F][0-9a-fA-F]:){5}[0-9a-fA-F][0-9a-fA-F]$/ {print $2 "\t" $3 "\t" $4 "\t" $5 "\t" $6 "\t" $7 "\t" $8 "\t" $9}' "$WSTATE/analysis.tsv" 2>/dev/null | head -n 100 | "$JQ" -Rn '[inputs|split("\t")|{mac:.[0],band:.[1],health:.[2],recommendation:.[3],reason:.[4],switches:(.[5]|(tonumber? // 0)),weak_5g:(.[6]|(tonumber? // 0)),min_5g_rssi:.[7]}]')"
    [ -n "$CLIENTS" ] || CLIENTS='[]'
    RC="$(cat /tmp/vward-wifi-client-guard.cron.rc 2>/dev/null)"; case "$RC" in ''|*[!0-9]*) RC=-1;; esac
    LAST="$(cat /tmp/vward-wifi-client-guard.cron.last 2>/dev/null | tr '\n' ' ' | cut -c1-80)"
    COUNT="$(printf '%s' "$CLIENTS" | "$JQ" 'length' 2>/dev/null)"; case "$COUNT" in ''|*[!0-9]*) COUNT=0;; esac
    # Names, addresses and access from the router's host list, by MAC.
    HOSTS="$(fetch_json "$VWARD_RCI_BASE/show/ip/hotspot" | "$JQ" -c '(.host // .hosts // []) | (if type == "object" then [.[]] else . end)
        | map(select(type == "object" and (.mac // "") != "") | {key: (.mac | ascii_downcase), value: {name: (.name // ""), hostname: (.hostname // ""), ip: (.ip // ""),
            registered: (.registered == true), access: (.access // ""), active: (.active == true), uptime: (.uptime // null),
            rx: (.rxbytes // null), tx: (.txbytes // null), rssi: (.rssi // null), txrate: (.txrate // null), ssid: (.ssid // "")}}) | from_entries' 2>/dev/null)"
    [ -n "$HOSTS" ] || HOSTS='{}'
    CLIENTS="$(printf '%s' "$CLIENTS" | "$JQ" -c --argjson h "$HOSTS" 'map(. + {host: ($h[.mac | ascii_downcase] // null)})')"
    # Why the list is empty while collecting (fix.32): the Panel says it instead of «0».
    WEMPTY=
    if [ "$ENABLED" = 1 ] && [ "$COUNT" = 0 ]; then
        if [ ! -e "$WSTATE/analysis.tsv" ]; then WEMPTY=not_collected
        elif [ "$RC" != 0 ] && [ "$RC" != -1 ]; then WEMPTY=collect_failed
        elif [ "$HOSTS" = '{}' ]; then WEMPTY=keenetic_empty
        else WEMPTY=no_wifi; fi
    fi
    # Band pinned in Keenetic ("interface <bridge> mac band <mac> 0|1"): 0 is 2.4 GHz, 1 is 5 GHz.
    BINDS="$(ndm_cached running "$CONFIG_TTL" "show running-config" | awk '$1 == "mac" && $2 == "band" && ($4 == "0" || $4 == "1") && $3 ~ /^([0-9a-fA-F][0-9a-fA-F]:){5}[0-9a-fA-F][0-9a-fA-F]$/ {print tolower($3) "\t" ($4 == "0" ? "2g" : "5g")}' |
        "$JQ" -Rn '[inputs | split("\t") | {key: .[0], value: .[1]}] | from_entries' 2>/dev/null)"
    [ -n "$BINDS" ] || BINDS='{}'
    "$JQ" -n --argjson binds "$BINDS" --argjson enabled "$([ "$ENABLED" = 1 ] && echo true || echo false)" --argjson control_enabled "$([ "$CONTROL_ENABLED" = 1 ] && echo true || echo false)" --argjson auto_apply "$([ "$AUTO_APPLY" = 1 ] && echo true || echo false)" --argjson clients "$CLIENTS" --arg last "$LAST" --argjson rc "$RC" --argjson count "$COUNT" --arg empty "$WEMPTY" '{ok:true,component:"wifi-client-guard",empty_reason:$empty,enabled:$enabled,control_enabled:$control_enabled,auto_apply:$auto_apply,clients:$clients,count:$count,binds:$binds,scheduler:{last:$last,rc:$rc}}'
    exit 0
fi

if [ "$ACTION" = wifi-control ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    trap console_mutation_leave EXIT
    read_body 256
    form_only op mac confirm || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
    OP="$(form_value op)"; MAC="$(form_value mac | tr 'A-F' 'a-f')"; CONFIRM="$(form_value confirm)"
    case "$OP" in bind-2g) REQUIRED=WIFI_BIND_2G;; bind-5g) REQUIRED=WIFI_BIND_5G;; auto) REQUIRED=WIFI_BAND_AUTO;; *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0;; esac
    printf '%s\n' "$MAC" | grep -Eiq '^([0-9a-f]{2}:){5}[0-9a-f]{2}$' || { echo '{"ok":false,"error":"invalid_mac"}'; exit 0; }
    [ "$CONFIRM" = "$REQUIRED" ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
    ! component_disabled wifi-client-guard || { echo '{"ok":false,"error":"component_disabled"}'; exit 0; }
    WCTL=/opt/bin/vward-wifi-client-control.sh; [ -x "$WCTL" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    OUT="$("$WCTL" "$OP" "$MAC" "$CONFIRM" 2>&1)"; RC=$?
    printf '%s|CONSOLE_ACTION|action=wifi-%s mac=%s rc=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$OP" "$MAC" "$RC" >> /opt/var/log/vward/console-audit.log
    OUT_JSON="$(printf '%s' "$OUT" | tail -n 80 | "$JQ" -Rs .)"
    [ "$RC" -eq 0 ] && OK=true || OK=false
    printf '{"ok":%s,"action":"wifi-%s","rc":%s,"output":%s}\n' "$OK" "$OP" "$RC" "$OUT_JSON"
    exit 0
fi


if [ "$ACTION" = config-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    list_json(){ "$JQ" -Rn '[inputs|select(length>0)]'; }
    ROUTER=false; ROUTE_DOMAINS='[]'; TGROUPS='[]'; LAST_VPN_TOKEN=''; NO_VPN=false; LAST_VPN_PENDING=''; LAST_VPN_RETRY=''; LAST_VPN_OPERATION=''; LAST_VPN_PAUSED=''; LAST_VPN_RESUME=''; LAST_VPN_KIND=''
    LP="$CONFIG_ETC/first-tunnel.pending"
    if [ -d "$LP" ] && [ ! -L "$LP" ] && [ -O "$LP" ] && [ -f "$LP/last-delete" ] && [ ! -L "$LP/last-delete" ] &&
        [ -f "$LP/receipt" ] && [ ! -L "$LP/receipt" ]; then
        LAST_VPN_PENDING=$(cat "$LP/last-delete"); case "$LAST_VPN_PENDING" in ''|*[!A-Za-z0-9_.-]*) LAST_VPN_PENDING='' ;; esac
        if [ -n "$LAST_VPN_PENDING" ]; then
            LAST_VPN_RETRY=$(sha256sum < "$LP/receipt"); LAST_VPN_RETRY=${LAST_VPN_RETRY%% *}
            LAST_VPN_OPERATION=$(cat "$LP/operation" 2>/dev/null)
            if [ "$(cat "$LP/kind" 2>/dev/null)" = vless ] && [ -f "$LP/token" ] && [ ! -L "$LP/token" ] && [ -O "$LP/token" ]; then
                LAST_VPN_KIND=vless; LAST_VPN_RETRY=$(cat "$LP/token")
                case "$LAST_VPN_OPERATION" in vless-delete|vless-pause|vless-resume) LAST_VPN_OPERATION=${LAST_VPN_OPERATION#vless-} ;; *) LAST_VPN_OPERATION='' ;; esac
            else
                case "$LAST_VPN_OPERATION" in delete|pause|resume) ;; *) LAST_VPN_OPERATION='' ;; esac
            fi
            case "$LAST_VPN_RETRY" in ''|*[!0-9a-f]*) LAST_VPN_RETRY='' ;; esac
            [ "${#LAST_VPN_RETRY}" = 64 ] || LAST_VPN_RETRY=''
        fi
    fi
    LPS="$CONFIG_ETC/first-tunnel.paused"
    if [ -d "$LPS" ] && [ ! -L "$LPS" ] && [ -O "$LPS" ] && [ -f "$LPS/last-delete" ] && [ ! -L "$LPS/last-delete" ] &&
       [ -f "$LPS/receipt" ] && [ ! -L "$LPS/receipt" ]; then
        LAST_VPN_PAUSED=$(cat "$LPS/last-delete"); case "$LAST_VPN_PAUSED" in ''|*[!A-Za-z0-9_.-]*) LAST_VPN_PAUSED='' ;; esac
        if [ -n "$LAST_VPN_PAUSED" ]; then
            LAST_VPN_RESUME=$(sha256sum < "$LPS/receipt"); LAST_VPN_RESUME=${LAST_VPN_RESUME%% *}
            if [ "$(cat "$LPS/kind" 2>/dev/null)" = vless ] && [ -f "$LPS/token" ] && [ ! -L "$LPS/token" ] && [ -O "$LPS/token" ]; then
                LAST_VPN_KIND=vless; LAST_VPN_RESUME=$(cat "$LPS/token")
            fi
            case "$LAST_VPN_RESUME" in ''|*[!0-9a-f]*) LAST_VPN_RESUME='' ;; esac
            [ "${#LAST_VPN_RESUME}" = 64 ] || LAST_VPN_RESUME=''
        fi
    fi
    # Metadata alone is not admission. The mutator verifies a fresh complete
    # native image under its lock; the opaque digest only binds confirmation.
    if [ "$PROFILE_READY" = true ]; then
        case "${VWARD_TUNNEL_INTERFACE:-}" in ''|*[!A-Za-z0-9_.-]*) ;; *)
            LR="$CONFIG_ETC/tunnels/$VWARD_TUNNEL_INTERFACE/first-created"
            if [ -f "$LR" ] && [ ! -L "$LR" ] && [ -O "$LR" ] && [ "$(wc -l < "$LR")" = 5 ] &&
                grep -Eq '^lifetime=[0-9a-f]{64}$' "$LR"; then
                LAST_VPN_TOKEN=$(sha256sum < "$LR"); LAST_VPN_TOKEN=${LAST_VPN_TOKEN%% *}
            fi ;;
        esac
    else
        # An empty/missing profile is not proof of no VPN. This observation
        # is topology-only and separate from PROFILE_READY and route permissions.
        if command -v vward_setup_values >/dev/null 2>&1 && vward_setup_values >/dev/null 2>&1; then NO_VPN=true; fi
    fi
    if [ "$PROFILE_READY" = true ]; then
        RUNNING="$(ndm_cached running "$CONFIG_TTL" "show running-config")"
        if [ -n "$RUNNING" ]; then
            ROUTER=true
            # No group chosen: no domains (an empty name would match lines outside any group).
            [ -z "${VWARD_POLICY_GROUP:-}" ] || ROUTE_DOMAINS="$(printf '%s\n' "$RUNNING" | awk -v g="$VWARD_POLICY_GROUP" '
                /^object-group fqdn / {cur=$3; next}
                /^!/ {cur=""; next}
                cur==g && $1=="include" {print tolower($2)}' | head -n 500 | list_json)"
            # Groups routed to the tunnel, for choosing where "my domains" go.
            TGROUPS="$(printf '%s\n' "$RUNNING" | awk -v i="${VWARD_TUNNEL_INTERFACE:-}" -v d="${VWARD_TUNNEL_DEVICE:-}" -v a="${VWARD_OWNED_GROUPS:-AdaptiveAuto}" '
                /^object-group fqdn / {cur=$3; next}
                /^!/ {cur=""; next}
                cur != "" && $1=="description" {sub(/^[ \t]*description[ \t]+/, ""); gsub(/"/, ""); desc[cur]=$0; next}
                $1=="route" && $2=="object-group" && ($4==i || $4==d) && index(" " a " ", " " $3 " ")==0 && !s[$3]++ {order[++n]=$3}
                END {for (k=1; k<=n; k++) print order[k] "\t" desc[order[k]]}' | head -n 50 |
                "$JQ" -Rn '[inputs|split("\t")|{name:.[0],description:(.[1] // "")}]')"
        fi
    fi
    FORCE="$(sed 's/#.*//' "$CONFIG_ETC/route-engine/force-vpn.conf" 2>/dev/null | awk 'NF{print tolower($1)}' | head -n 500 | list_json)"
    # Autopick's domains: the AdaptiveAuto group in Keenetic itself (the Go core keeps no
    # adaptive-persist.txt: the Panel showed «0 доменов» with 60 in the group, owner 12.11.2026);
    # the shell engine's file only when the router's configuration is not at hand.
    ADAPT=
    [ -z "${RUNNING:-}" ] || ADAPT="$(printf '%s\n' "$RUNNING" | awk -v g="${ADAPTIVE_GROUP:-AdaptiveAuto}" '
        /^object-group fqdn / {cur=$3; next}
        /^!/ {cur=""; next}
        cur==g && $1=="include" {print tolower($2)}' | head -n 500 | list_json)"
    [ -n "$ADAPT" ] && [ "$ADAPT" != "[]" ] ||
        ADAPT="$(awk '{sub(/\r$/, "")} NF {print tolower($1)}' "$CONFIG_ROUTE_STATE/adaptive-persist.txt" 2>/dev/null | head -n 500 | list_json)"
    CATS="$(awk -F'|' 'NF>=5 && $1!~/^[[:space:]]*#/ {print $1 "\t" $2 "\t" $5}' "$CONFIG_ETC/route-engine/categories.tsv" 2>/dev/null | head -n 100 |
        "$JQ" -Rn '[inputs|split("\t")|{id:.[0],title:.[1],enabled:(.[2]=="1")}]')"
    TG=true; [ -e "$CONFIG_ETC/tunnel-guard.disabled" ] && TG=false
    WG_ON=true; [ -e "$CONFIG_ETC/wan-guard.disabled" ] && WG_ON=false
    AD_ON=true; [ -e "$CONFIG_ETC/route-engine/adaptive.disabled" ] && AD_ON=false
    AD_PER_DOMAIN=false; [ ! -e "$CONFIG_ETC/route-engine/adaptive-per-domain.on" ] || AD_PER_DOMAIN=true
    # «Реклама и счётчики» of Autopodbor (fix.39): off | sandbox.
    AD_ADS=off; [ ! -e "$CONFIG_ETC/route-engine/ads.sandbox" ] || AD_ADS=sandbox; [ ! -e "$CONFIG_ETC/route-engine/ads.on" ] || AD_ADS=on
    AD_DNS=sandbox; [ ! -e "$CONFIG_ETC/route-engine/dnsblock.off" ] || AD_DNS=off
    AD_DNS_AUTO=true; [ ! -e "$CONFIG_ETC/route-engine/dns-auto.off" ] || AD_DNS_AUTO=false
    kv_file "$CONFIG_ETC/route-engine/domain-classifier.conf" CLASSIFIER_ENABLED=CL_FLAG
    CL_ON=true; [ "$CL_FLAG" = 0 ] && CL_ON=false
    IPX="$(awk 'NF{print $1}' "${VWARD_POLICY_EXCLUDED:-$CONFIG_ETC/policy-sync/excluded.categories}" 2>/dev/null | head -n 500 | list_json)"
    WCONF=${VWARD_WIFI_CLIENT_GUARD_CONF:-$CONFIG_ETC/wifi-client-guard.conf}
    UCONF=${VWARD_UPDATE_CONFIG:-$CONFIG_ETC/update.conf}
    GCONF=${VWARD_WAN_GUARD_CONF:-$CONFIG_ETC/wan-guard.conf}
    kv_file "$GCONF" CHECK_INTERVAL_MIN=G_CI CONFIRM_FAILURES=G_CF RENEW_COOLDOWN=G_RC BOUNCE_COOLDOWN=G_BC MAX_RENEW_HOUR=G_MRH MAX_BOUNCE_HOUR=G_MBH MAX_BOUNCE_DAY=G_MBD
    gnum(){ case "$1" in ''|*[!0-9]*) printf '%s' "$2" ;; *) printf '%s' "$1" ;; esac; }
    WAN_PARAMS="$("$JQ" -cn --arg a "$(gnum "$G_CF" 3)" --arg b "$(gnum "$G_RC" 600)" --arg c "$(gnum "$G_BC" 1800)" \
        --arg d "$(gnum "$G_MRH" 3)" --arg e "$(gnum "$G_MBH" 2)" --arg f "$(gnum "$G_MBD" 6)" \
        --arg ci "$(gnum "$G_CI" 1)" '{CHECK_INTERVAL_MIN:($ci|tonumber),CONFIRM_FAILURES:($a|tonumber),RENEW_COOLDOWN:($b|tonumber),BOUNCE_COOLDOWN:($c|tonumber),MAX_RENEW_HOUR:($d|tonumber),MAX_BOUNCE_HOUR:($e|tonumber),MAX_BOUNCE_DAY:($f|tonumber)}')"
    [ -n "$WAN_PARAMS" ] || WAN_PARAMS='{}'
    kv_file "$WCONF" ENABLED=W_EN CONTROL_ENABLED=W_CTL WINDOW_SEC=W_WIN BAND_SWITCH_WARN=W_SW WEAK_5G_SAMPLE_WARN=W_WEAK WEAK_5G_RSSI=W_RSSI
    wnum(){ case "$1" in ''|*[!0-9-]*) printf '%s' "$2" ;; *) printf '%s' "$1" ;; esac; }
    kv_file "$UCONF" safe_window_start=U_START safe_window_end=U_END check_interval_seconds=U_INTERVAL apply_window=U_WINDOW update_method=U_METHOD manifest_url=U_URL
    COMPONENT_REGISTRY=${VWARD_COMPONENT_REGISTRY:-/opt/share/vward/updater/current/component-registry.json}
    DISABLED="$(for F in "$COMPONENT_STATE"/*.disabled; do [ -e "$F" ] && basename "$F" .disabled; done | list_json)"
    # Which component a switched-off one went off with (its flag ends «(with ID)»): it comes back with it;
    # «install»: the installer left it off (Ads without AdGuard Home), not news for the bell.
    OFF_WITH="$(for F in "$COMPONENT_STATE"/*.disabled; do [ -e "$F" ] && printf '%s\t%s\n' "$(basename "$F" .disabled)" "$(sed -n 's/.*(with \([a-z0-9-]*\))$/\1/p;s/^disabled by install\.sh.*/install/p;s/^disabled by default .*(lightened VWARD)$/default/p' "$F" | head -n 1)"; done |
        "$JQ" -Rsc '[split("\n")[] | select(length > 0) | split("\t") | {(.[0]): (.[1] // "")}] | add // {}' 2>/dev/null)"
    [ -n "$OFF_WITH" ] || OFF_WITH='{}'
    # Frozen parts (owner 13.11.2026, fix.39): hidden in the Panel, their code and files are kept.
    HIDDEN_PARTS="$("$JQ" -c '.parts_hidden // []' "${VWARD_SETTINGS_REGISTRY:-/opt/share/vward/settings-registry.json}" 2>/dev/null)"
    COMPONENTS="$("$JQ" -c --argjson off "${DISABLED:-[]}" --argjson with "$OFF_WITH" --argjson hidden "${HIDDEN_PARTS:-[]}" '[.components[] | select(.id | IN($hidden[]) | not) | {id, core:(.core == true), depends_on:(.depends_on // []), requires_running:(.requires_running // []), uses:(.uses // []), enabled:((.id | IN($off[])) | not), off_with:($with[.id] // "")}]' "$COMPONENT_REGISTRY" 2>/dev/null)"
    [ -n "$COMPONENTS" ] || COMPONENTS='[]'
    [ "$W_EN" = 1 ] || W_EN=0
    [ "$W_CTL" = 1 ] || W_CTL=0
    # Observation mode of the agents and what they proposed (the newest 100 first).
    AGENTS_MODE="$(awk -F= '$1 ~ /^(all|network|components|updates|maintenance)$/ && $2 ~ /^(act|watch)$/ {printf "%s\t%s\n", $1, $2}' "${VWARD_AGENTS_CONF:-$CONFIG_ETC/agents.conf}" 2>/dev/null |
        "$JQ" -Rsc '[split("\n")[] | select(length > 0) | split("\t") | {(.[0]): .[1]}] | add // {}' 2>/dev/null)"
    [ -n "$AGENTS_MODE" ] || AGENTS_MODE='{}'
    PROPOSED="$(tail -n 100 "${VWARD_PROPOSED:-/opt/var/lib/vward/agents/proposed.tsv}" 2>/dev/null |
        "$JQ" -Rn '[inputs | split("\t") | select(length == 4) | {at: (.[0] | tonumber? // 0), agent: .[1], action: .[2], text: .[3]}] | reverse' 2>/dev/null)"
    [ -n "$PROPOSED" ] || PROPOSED='[]'
    "$JQ" -n \
      --arg group "${VWARD_POLICY_GROUP:-}" --argjson groups "${TGROUPS:-[]}" --argjson router "$ROUTER" \
      --argjson route_domains "${ROUTE_DOMAINS:-[]}" --argjson force "${FORCE:-[]}" --argjson adaptive "${ADAPT:-[]}" \
      --argjson categories "${CATS:-[]}" --argjson tunnel_guard "$TG" --argjson wan_guard "$WG_ON" --argjson components "$COMPONENTS" \
      --argjson adaptive_on "$AD_ON" --argjson adaptive_per_domain "$AD_PER_DOMAIN" --arg adaptive_ads "$AD_ADS" --arg adaptive_dnsblock "$AD_DNS" --argjson adaptive_dns_auto "$AD_DNS_AUTO" --argjson classifier_on "$CL_ON" --argjson ip_excluded "${IPX:-[]}" \
      --argjson w_en "$W_EN" --argjson w_ctl "$W_CTL" \
      --argjson wan_params "$WAN_PARAMS" --argjson agents_mode "$AGENTS_MODE" --argjson proposed "$PROPOSED" \
      --arg w_window "$(wnum "$W_WIN" 86400)" --arg w_switch "$(wnum "$W_SW" 20)" \
      --arg w_weak "$(wnum "$W_WEAK" 5)" --arg w_rssi "$(wnum "$W_RSSI" -75)" \
      --arg u_start "$U_START" --arg u_end "$U_END" --arg u_interval "$U_INTERVAL" --arg u_window "$U_WINDOW" --arg u_method "$U_METHOD" \
      --arg u_feed "$(printf '%s\n' "$U_URL" | sed -n -E 's#^https://raw[.]githubusercontent[.]com/[^/]+/[^/]+/(main|beta|dev)/updates/[a-z0-9-]+/update-manifest[.]json$#\1#p')" \
      --argjson writable "$([ -x "$CONFIG_HELPER" ] && echo true || echo false)" --arg last_vpn_token "$LAST_VPN_TOKEN" --argjson no_vpn "$NO_VPN" --arg last_vpn_pending "$LAST_VPN_PENDING" --arg last_vpn_retry "$LAST_VPN_RETRY" --arg last_vpn_operation "$LAST_VPN_OPERATION" --arg last_vpn_paused "$LAST_VPN_PAUSED" --arg last_vpn_resume "$LAST_VPN_RESUME" --arg last_vpn_kind "$LAST_VPN_KIND" \
      '{ok:true,writable:$writable,last_vpn_token:$last_vpn_token,no_vpn_verified:$no_vpn,last_vpn_pending:$last_vpn_pending,last_vpn_retry:$last_vpn_retry,last_vpn_operation:$last_vpn_operation,last_vpn_paused:$last_vpn_paused,last_vpn_resume:$last_vpn_resume,last_vpn_kind:$last_vpn_kind,
        route:{group:$group,groups:$groups,router_available:$router,domains:$route_domains,force_vpn:$force,adaptive:$adaptive,categories:$categories,adaptive_enabled:$adaptive_on,adaptive_per_domain:$adaptive_per_domain,adaptive_ads:$adaptive_ads,adaptive_dnsblock:$adaptive_dnsblock,adaptive_dns_auto:$adaptive_dns_auto,classifier_enabled:$classifier_on,ip_excluded:$ip_excluded},
        agents:{mode:$agents_mode,proposed:$proposed},
        tunnel_guard:{enabled:$tunnel_guard},wan_guard:{enabled:$wan_guard,params:$wan_params},components:$components,
        wifi:{ENABLED:($w_en==1),CONTROL_ENABLED:($w_ctl==1),WINDOW_SEC:($w_window|(tonumber? // null)),BAND_SWITCH_WARN:($w_switch|(tonumber? // null)),WEAK_5G_SAMPLE_WARN:($w_weak|(tonumber? // null)),WEAK_5G_RSSI:($w_rssi|(tonumber? // null))},
        update:{safe_window_start:$u_start,safe_window_end:$u_end,check_interval_seconds:($u_interval|(tonumber? // null)),apply_window:(if $u_window == "any" then "any" else "window" end),update_method:(if $u_method == "files" then "files" else "full" end),feed:(if $u_feed == "" then "custom" else $u_feed end)}}'
    exit 0
fi

if [ "$ACTION" = config ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    trap console_mutation_leave EXIT
    read_body 512
    form_only op action target value confirm || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
    # Only the characters the helper accepts; ':' and '-' may arrive percent-encoded.
    fval(){ form_value "$1" | sed 's/%3[Aa]/:/g;s/%2[Dd]/-/g'; }
    OP="$(fval op)"; ACT="$(fval action)"; TARGET="$(fval target)"; VALUE="$(fval value)"; CONFIRM="$(fval confirm)"
    for F in "$OP" "$ACT" "$TARGET" "$VALUE" "$CONFIRM"; do
        case "$F" in *[!A-Za-z0-9._:-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        [ "${#F}" -le 253 ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
    done
    REQUIRED=
    case "$OP" in
        route-domain|force-vpn|adaptive|smartdns-domain) set -- "$OP" "$ACT" "$TARGET" ;;
        domain-category|wifi|update|wan-param|tunnel-auto) set -- "$OP" "$TARGET" "$VALUE" ;;
        tunnel-guard) set -- "$OP" "$VALUE"; [ "$VALUE" != 0 ] || REQUIRED=TUNNEL_GUARD_DISABLE ;;
        wan-guard) set -- "$OP" "$VALUE"; [ "$VALUE" != 0 ] || REQUIRED=WAN_GUARD_DISABLE ;;
        component) set -- "$OP" "$TARGET" "$VALUE"; [ "$VALUE" != 0 ] || REQUIRED=COMPONENT_DISABLE ;;
        adaptive-mode|adaptive-ads|adaptive-dnsblock|adaptive-dns-auto|classifier|smartdns-guard|tunnel-fallback|tunnel-return) set -- "$OP" "$VALUE" ;;
        # «Smart DNS» on/off (owner 08.11); off takes VWARD's own rows away: confirmed.
        smartdns-feature) set -- "$OP" "$VALUE"; [ "$VALUE" != 0 ] || REQUIRED=SMARTDNS_OFF ;;
        extra) set -- "$OP" "$TARGET" "$VALUE" ;;
        journal|agents-mode) set -- "$OP" "$TARGET" "$VALUE"
            # «Очистить» in «Журналы» (owner 12.11.2026): the live journal is emptied, archives stay.
            [ "$OP:$TARGET" != journal:clear ] || REQUIRED=LOG_CLEAR ;;
        cleanup) set -- "$OP" "$TARGET"; [ "$TARGET" != sizes ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; } ;;
        reset) set -- "$OP" "$TARGET"; REQUIRED=RESET_SETTINGS ;;
        list) set -- "$OP" "$ACT" "$TARGET"; case "$ACT" in create) [ -z "$VALUE" ] || set -- "$OP" "$ACT" "$TARGET" "$VALUE" ;; move) MOVE_SRC=${TARGET%%:*}; MOVE_DST=${TARGET#*:}; [ "$MOVE_SRC" != "$TARGET" ] && [ -n "$MOVE_SRC" ] && [ -n "$MOVE_DST" ] && [ -n "$VALUE" ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }; set -- "$OP" "$ACT" "$MOVE_SRC" "$MOVE_DST" "$VALUE"; REQUIRED=LIST_MOVE ;; clear) REQUIRED=LIST_CLEAR ;; merge) set -- "$OP" "$ACT" "$TARGET" "$VALUE"; REQUIRED=LIST_MERGE ;; *) REQUIRED=LIST_DELETE ;; esac ;;
        ip-category) set -- "$OP" "$TARGET" "$VALUE" ;;
        tunnel) set -- "$OP" "$TARGET"; REQUIRED=TUNNEL_SWITCH ;;
        policy-group) set -- "$OP" "$TARGET" ;;
        domain-list|domain-list-watch) set -- "$OP" "$TARGET" "$VALUE" ;;
        # r-lists: a list's way (Авто / Через VPN / Напрямую); taking a list under VWARD's
        # management is the owner's explicit, confirmed decision.
        list-mode) set -- "$OP" "$TARGET" "$VALUE" ;;
        list-adopt) set -- "$OP" "$TARGET" "$VALUE"; [ "$VALUE" != 1 ] || REQUIRED=LIST_ADOPT ;;
        update-feed) set -- "$OP" "$TARGET"; [ "$TARGET" != dev ] || REQUIRED=UPDATE_FEED_DEV ;;
        ext-auto) set -- "$OP" "$TARGET" "$VALUE" ;;
        list-domain) set -- "$OP" "$ACT" "$TARGET" "$VALUE" ;;
        firmware) set -- "$OP" "$TARGET" "$VALUE"
            [ "$TARGET:$VALUE" = channel:preview ] || [ "$TARGET:$VALUE" = channel:draft ] && REQUIRED=FIRMWARE_CHANNEL_TEST ;;
        *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
    esac
    [ "$OP:$TARGET:$VALUE" != wifi:CONTROL_ENABLED:1 ] || REQUIRED=WIFI_CONTROL_ENABLE
    [ -z "$REQUIRED" ] || [ "$CONFIRM" = "$REQUIRED" ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    [ "$OP" = journal ] || rm -rf "${NDM_CACHE_DIR:?}" 2>/dev/null
    OALL="$("$CONFIG_HELPER" "$@" 2>/dev/null)"
    OUT="$(printf '%s\n' "$OALL" | tail -n 1)"
    # A refusal of Keenetic carries the command and its answer (reason=): shown in the Panel.
    OWHY="$(printf '%s\n' "$OALL" | sed -n 's/^reason=//p' | tail -n 1)"
    case "$OUT" in
        result=changed|result=unchanged) "$JQ" -cn --arg op "$OP" --arg r "${OUT#result=}" '{ok:true,op:$op,result:$r}' ;;
        error=*) E="${OUT#error=}"; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac
                 "$JQ" -cn --arg op "$OP" --arg e "$E" --arg w "$OWHY" '{ok:false,op:$op,error:$e} + (if $w == "" then {} else {reason:$w} end)' ;;
        *) "$JQ" -cn --arg op "$OP" '{ok:false,op:$op,error:"helper_failed"}' ;;
    esac
    exit 0
fi

# Technical journals: the live ones next to the programs, the older ones compressed in the
# archive (housekeeping); how long and how much is kept (journal.conf).
LOG_ROOT=${VWARD_LOG_ROOT:-/opt/var/log}
journal_files() {
    # Every journal file of VWARD, relative to LOG_ROOT: live ones and archived ones.
    ( cd "$LOG_ROOT" 2>/dev/null && for F in crond.log vward*.log vward/*.log vward/archive/*.gz; do [ -f "$F" ] && [ ! -L "$F" ] && echo "$F"; done )
}
if [ "$ACTION" = journal-data ]; then
    header_json
    JC=${VWARD_JOURNAL_CONF:-/opt/etc/vward/journal.conf}
    KEEP="$(sed -n 's/^KEEP_DAYS=//p' "$JC" 2>/dev/null | tail -n 1)"; case "$KEEP" in 0|1|3|7|30|180|365) ;; *) KEEP=30 ;; esac
    MAXMB="$(sed -n 's/^MAX_MB=//p' "$JC" 2>/dev/null | tail -n 1)"; case "$MAXMB" in 0|1|5|10|30|100) ;; *) MAXMB=30 ;; esac
    journal_files | ( cd "$LOG_ROOT" 2>/dev/null && while IFS= read -r F; do ls -ln "$F"; done ) | awk -v now="$(date +%s)" '
        {name = $0; for (i = 1; i <= 8; i++) sub(/^[^ ]+ +/, "", name)
         if (name ~ /^vward\/archive\//) {an++; ab += $5; s = name; sub(/.*\.log\./, "", s); sub(/(-[0-9]+)?\.gz$/, "", s)
             if (s ~ /^[0-9]{8}-[0-9]{6}$/ && (old == "" || s < old)) old = s}
         else {ln++; lb += $5}}
        END {printf "%d %d %d %d %s\n", an, ab, ln, lb, old}' | {
        read -r AN AB LN LB OLD
        "$JQ" -cn --argjson keep "$KEEP" --argjson max "$MAXMB" --argjson an "${AN:-0}" --argjson ab "${AB:-0}" --argjson ln "${LN:-0}" --argjson lb "${LB:-0}" --arg old "${OLD:-}" \
            '{ok: true, keep_days: $keep, max_mb: $max, archived: {files: $an, bytes: $ab, oldest: (if $old == "" then null else ($old[0:4] + "-" + $old[4:6] + "-" + $old[6:8] + "T" + $old[9:11] + ":" + $old[11:13] + ":" + $old[13:15]) end)}, live: {files: $ln, bytes: $lb}}'
    }
    exit 0
fi
# log-archive: every journal, the archived ones included, in one .tar.gz, streamed as it is
# made (nothing is gathered in the router's memory first).
if [ "$ACTION" = log-archive ]; then
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo 'Status: 405 Method Not Allowed'; echo 'Allow: GET'; header_json; echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    LA_LIST="$(umask 077; mktemp /tmp/vward-console-journals.XXXXXX 2>/dev/null)" || { echo 'Status: 503 Service Unavailable'; header_json; echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
    trap 'rm -f "$LA_LIST"' EXIT
    journal_files > "$LA_LIST"
    [ -s "$LA_LIST" ] || { echo 'Status: 404 Not Found'; header_json; echo '{"ok":false,"error":"not_found"}'; exit 0; }
    echo 'Content-Type: application/gzip'
    echo "Content-Disposition: attachment; filename=\"vward-journals-$(date '+%Y%m%d-%H%M').tar.gz\""
    echo 'Cache-Control: no-store'
    echo 'X-Content-Type-Options: nosniff'
    echo
    # Names are VWARD's own (no spaces): as arguments, for every tar (BusyBox may lack -T).
    ( cd "$LOG_ROOT" && renice -n 19 -p $$ >/dev/null 2>&1; set -f; tar -czf - $(cat "$LA_LIST") 2>/dev/null )
    exit 0
fi

if [ "$ACTION" = cron-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    CRONTAB=${VWARD_CRONTAB:-/opt/var/spool/cron/crontabs/root}
    [ -r "$CRONTAB" ] || CRONTAB=${VWARD_CRONTAB_SHIPPED:-/opt/etc/vward/cron/root.crontab}
    COMPONENT_REGISTRY=${VWARD_COMPONENT_REGISTRY:-/opt/share/vward/updater/current/component-registry.json}
    OWNERS="$("$JQ" -c '[.components[] | .id as $id | .runtime_targets[] | {(.): $id}] | add // {}' "$COMPONENT_REGISTRY" 2>/dev/null)"
    [ -n "$OWNERS" ] || OWNERS='{}'
    # One row per job: the 5 schedule fields, the entry point and its status file prefix.
    JOBS="$(awk '$1 !~ /^#/ && NF >= 6 {
            match($0, /\/opt\/(bin|etc\/init\.d)\/[A-Za-z0-9_.-]+/); script = (RSTART ? substr($0, RSTART, RLENGTH) : "")
            match($0, /date > \/tmp\/[A-Za-z0-9_.-]+\.cron\.last/); tag = (RSTART ? substr($0, RSTART + 12, RLENGTH - 22) : "")
            if (script != "") print $1 " " $2 " " $3 " " $4 " " $5 "\t" script "\t" tag
        }' "$CRONTAB" 2>/dev/null | head -n 40 |
        while IFS="$(printf '\t')" read -r SCHED SCRIPT TAG; do
            case "$TAG" in ''|*[!A-Za-z0-9_.-]*) LASTV=""; RCV="" ;; *)
                LASTV="$(head -n 1 "/tmp/$TAG.cron.last" 2>/dev/null | cut -c1-60)"; RCV="$(head -n 1 "/tmp/$TAG.cron.rc" 2>/dev/null)" ;; esac
            case "$RCV" in *[!0-9]*) RCV="" ;; esac
            printf '%s\t%s\t%s\t%s\t%s\n' "$SCHED" "$SCRIPT" "$LASTV" "$RCV" "$TAG"
        done | "$JQ" -Rn --argjson owners "$OWNERS" '[inputs | split("\t") | {schedule: .[0], script: .[1], name: (.[1] | split("/") | last), component: ($owners[.[1]] // ""), last: .[2], rc: (.[3] | tonumber? // null), tag: (.[4] // "")}]')"
    [ -n "$JOBS" ] || JOBS='[]'
    CRON_UP=false; pidof crond >/dev/null 2>&1 && CRON_UP=true
    "$JQ" -cn --argjson jobs "$JOBS" --argjson up "$CRON_UP" '{ok: true, crond: $up, jobs: $jobs}'
    exit 0
fi

if [ "$ACTION" = ads-view ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  V="$(qget view)"; F="$(qget filter)"; Q="$(qget search | tr '[:upper:]' '[:lower:]')"; K="$(qget kind)"
  for X in "$V" "$F" "$Q" "$K"; do case "$X" in *[!a-z0-9.-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac; done
  case "$V" in querylog|stats|list|publish-status|agh|check) ;; *) echo '{"ok":false,"error":"invalid_view"}'; exit 0 ;; esac
  VIEW_BIN=${VWARD_ADS_VIEW_BIN:-/opt/bin/vward-ads-privacy-view.sh}; [ -x "$VIEW_BIN" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  case "$V" in
    querylog) OUTV="$("$VIEW_BIN" querylog "${F:-all}" "$Q" 2>/dev/null)" ;;
    stats) OUTV="$("$VIEW_BIN" stats 2>/dev/null)" ;;
    list) OUTV="$("$VIEW_BIN" list "$K" "$Q" 2>/dev/null)" ;;
    publish-status) OUTV="$("$VIEW_BIN" publish-status 2>/dev/null)" ;;
    agh) OUTV="$("$VIEW_BIN" agh 2>/dev/null)" ;;
    check) OUTV="$("$VIEW_BIN" check "$Q" 2>/dev/null)" ;;
    *) echo '{"ok":false,"error":"invalid_view"}'; exit 0 ;;
  esac
  printf '%s\n' "$OUTV" | "$JQ" -ce 'if type == "object" then . else error end' 2>/dev/null || echo '{"ok":false,"error":"view_failed"}'
  exit 0
fi

# No discovery, no network configuration, no fallback to another DNS process. Only
# the explicitly registered local VWARD listener can answer its private challenge.
ads_filter_metrics_one() (
  fm_dir=$1
  [ -f "$fm_dir/filter-receipt" ] && [ ! -L "$fm_dir/filter-receipt" ] || { echo null; return; }
  fm_bin=$(part_dns_binary) || { echo null; return; }
  [ -f "$fm_bin" ] && [ -x "$fm_bin" ] && [ -O "$fm_bin" ] && [ ! -L "$fm_bin" ] &&
    LC_ALL=C ls -ld "$fm_bin" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}' || { echo null; return; }
  command -v timeout >/dev/null 2>&1 || { echo null; return; }
  fm_tmp=$(mktemp "${TMPDIR:-/tmp}/vward-filter-report.XXXXXX") || { echo null; return; }
  trap 'rm -f "$fm_tmp"' EXIT
  (ulimit -f 16 && exec timeout -s KILL 2 "$fm_bin" filter-report -stats-dir "$fm_dir") > "$fm_tmp" 2>/dev/null || { echo null; return; }
  [ "$(wc -c < "$fm_tmp")" -le 8192 ] || { echo null; return; }
  value=$("$JQ" -sce '
    def count: type=="number" and .>=0 and .<=9007199254740991 and floor==.;
    select(length==1) | .[0] | select((.enabled|type)=="boolean" and (.total|count) and (.blocked|count) and .blocked<=.total
      and (.unknown_total|count) and (.unknown_blocked|count) and .unknown_total<=.total and .unknown_blocked<=.unknown_total and .unknown_blocked<=.blocked)
    | select(.scope!="global_listener" or ((.generation|type)=="string" and ((.enabled and (.generation|length==64 and (explode|all(.[]; (.>=48 and .<=57) or (.>=97 and .<=102))))) or ((.enabled|not) and (.generation=="off" or (.generation=="hold" and .identity=="unverified"))))))
    | (if .scope=="global_listener" then {generation} else {} end) as $generation
    | if (.scope=="scoped_listener" or .scope=="global_listener") and .identity=="unverified" and .total==.unknown_total and .blocked==.unknown_blocked then
        {scope,enabled,identity,total,blocked,unknown_total,unknown_blocked} + $generation + {coverage:"listener_only"}
      elif (.scope=="direct_scoped_listener" or .scope=="global_listener") and .identity=="direct_binding_partial" then
        (.devices // []) as $d | select(($d|type)=="array" and ($d|length)<=64 and all($d[]; (.id|count) and .id>0 and .id<=4294967295 and (.total|count) and .total>0 and (.blocked|count) and .blocked<=.total)
         and ($d|map(.id)|unique|length)==($d|length) and (([$d[].total]|add)//0)==.total-.unknown_total and (([$d[].blocked]|add)//0)==.blocked-.unknown_blocked)
        | {scope,enabled,identity,total,blocked,unknown_total,unknown_blocked,devices:[$d[]|{id,total,blocked}]} + $generation + {coverage:"listener_only"}
      else error end' "$fm_tmp" 2>/dev/null) || { echo null; return; }
  printf '%s\n' "$value"
)

# A scoped receipt is current only when it matches the controller's own
# runtime PID/start record and exact role port. The report command separately
# authenticates that process/executable and its private DNS challenge. Never
# export the receipt identity or token in the panel.
ads_filter_receipt_key() (
  role=$1; dir=$2; r="$dir/filter-receipt"
  [ -f "$r" ] && [ ! -L "$r" ] && [ -O "$r" ] &&
      [ "$(wc -c < "$r" 2>/dev/null)" -le 512 ] || return 1
  key=$("$JQ" -er 'select((.PID|type)=="number" and .PID>=2 and .PID<=2147483647 and (.PID|floor)==.PID
      and (.Start|type=="string" and length>=1 and length<=20 and all(explode[];.>=48 and .<=57))
      and (.Endpoint|type=="string" and (split(":")|length==2 and (.[0]|length>=7 and length<=15 and all(explode[];(.>=48 and .<=57) or .==46)) and (.[1]|length>=1 and length<=5 and all(explode[];.>=48 and .<=57)))))
      | "\(.PID) \(.Start) \(.Endpoint)"' "$r" 2>/dev/null) || return 1
  # The fields are bounded numeric values and an IPv4 address:port above.
  set -- $key; [ "$#" -eq 3 ] || return 1
  case "$role" in
    media|auto)
      case "$role:$3" in media:*:65153|auto:*:65154) ;; *) return 1 ;; esac
      pidfile="${dir%/filter-metrics}/pid"
      [ -f "$pidfile" ] && [ ! -L "$pidfile" ] && [ -O "$pidfile" ] &&
          LC_ALL=C ls -ld "$pidfile" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w"{ok=1} END{exit !ok}' &&
          [ "$(wc -c < "$pidfile" 2>/dev/null)" -le 64 ] &&
          read -r pid start extra < "$pidfile" &&
          [ -z "$extra" ] && [ "$pid $start" = "$1 $2" ] || return 1 ;;
  esac
  printf '%s\n' "$key"
)

ads_filter_metrics() (
  # Explicit single receipt override is also used for isolated direct
  # listener diagnostics. The normal panel knows exactly three runtime paths.
  if [ -n "${VWARD_FILTER_STATS_DIR:-}" ]; then
    ads_filter_metrics_one "$VWARD_FILTER_STATS_DIR"; return
  fi
  fm_root=${VWARD_ROOT_PREFIX:-}
  umask 077
  reports=$(mktemp -d "${TMPDIR:-/tmp}/vward-filter-reports.XXXXXX") || { echo null; return; }
  trap 'rm -rf "${reports:?}"' EXIT
  expected=0
  for role in stock media auto; do
    case "$role" in
      stock) dir="$fm_root/tmp/vward-filter-metrics" ;;
      *) dir="$fm_root/tmp/vward-dns-$role/filter-metrics" ;;
    esac
    [ -e "$dir/filter-receipt" ] || [ -L "$dir/filter-receipt" ] || continue
    expected=$((expected + 1))
    (
      before=$(ads_filter_receipt_key "$role" "$dir") || exit 0
      report=$(ads_filter_metrics_one "$dir")
      after=$(ads_filter_receipt_key "$role" "$dir") || exit 0
      [ "$before" = "$after" ] || exit 0
      set -- $before
      # PID+start identifies one process even if it has several sockets.
      # Do not expose this key outside the private temporary aggregation.
      "$JQ" -cn --arg role "$role" --arg process "$1 $2" --argjson report "$report" '
        select($report!=null and (if $role=="stock" then $report.scope=="global_listener" else $report.scope=="scoped_listener" end))
        | {role:$role,process:$process,report:$report}' 2>/dev/null
    ) > "$reports/$role" &
  done
  [ "$expected" -gt 0 ] || { echo null; return; }
  # At most three independent two-second local challenges, in parallel.
  wait
  "$JQ" -cs --argjson expected "$expected" '
    def count: type=="number" and .>=0 and .<=9007199254740991 and floor==.;
    # Scoped endpoints are leaf resolvers, never another scoped endpoint as upstream.
    # Do NOT aggregate a potentially overlapping stock/general path with
    # either scoped path. Prefer current verified scoped role reports, and
    # show the reduced coverage explicitly rather than double count.
    (map(select(.role!="stock"))) as $scoped
    | (if ($scoped|length)>0 then $scoped else . end | unique_by(.process)) as $r
    | if ($r|length)==0 then null
      elif $expected==1 then $r[0].report
      else
        ($r|map(.report|select(.enabled==true))) as $a
        | (($a|map(.total)|add)//0) as $total
        | (($a|map(.blocked)|add)//0) as $blocked
        | if ($total|count) and ($blocked|count) and $blocked<=$total then
          {scope:"multiple_listeners",coverage:"listener_only",identity:"unverified",enabled:(($a|length)>0),
           total:$total,blocked:$blocked,unknown_total:$total,unknown_blocked:$blocked,
           sources_expected:$expected,sources_observed:($r|length),active_sources:($a|length),
           held_sources:($r|map(.report|select(.generation=="hold"))|length)}
          else null end
      end' "$reports"/* 2>/dev/null || echo null
)

# On demand on the existing sources screen only. Bounded ephemeral input.
ads_profile_bin() {
  fp_bin=$(part_dns_binary) && [ -f "$fp_bin" ] && [ -x "$fp_bin" ] &&
    [ -O "$fp_bin" ] && [ ! -L "$fp_bin" ] && command -v timeout >/dev/null 2>&1 &&
    LC_ALL=C ls -ld "$fp_bin" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w"{ok=1} END{exit !ok}' || return 1
  printf '%s\n' "$fp_bin"
}
ads_profile_dir() {
  printf '%s\n' "${VWARD_FILTER_PROFILE_ETC:-/opt/etc/vward/ads-privacy-guard}"
}
ads_filter_intent_store() { printf '%s/filter-generations\n' "${VWARD_ADS_STATE:-/opt/var/lib/vward/ads-privacy-guard}"; }
ads_filter_intent() (
  bin="$(ads_profile_bin)" || { echo null; return; }
  # Read-only: missing or damaged private storage never implies an enabled filter.
  snapshot="$(timeout -s KILL 2 "$bin" filter-intent-show "$(ads_filter_intent_store)" </dev/null 2>/dev/null)" || { echo null; return; }
  printf '%s\n' "$snapshot" | "$JQ" -ce 'select(.effective_state=="not_admitted" and .write_authorized==false and (.mode=="on" or .mode=="off")) | {revision,mode,prepared_generation,requested_generation,effective_state,write_authorized}' 2>/dev/null || echo null
)
ads_profile_offer() (
  dir="$(ads_profile_dir)/filter-approvals"; [ -f "$dir/PENDING" ] && [ ! -L "$dir/PENDING" ] || { echo null; return; }
  bin="$(ads_profile_bin)" || { echo null; return; }
  p=$(mktemp "${TMPDIR:-/tmp}/vward-filter-offer.XXXXXX") || { echo null; return; }; trap 'rm -f "$p"' EXIT
  if (ulimit -f 24 && exec timeout -s KILL 2 "$bin" filter-source-offer -dir "$dir") </dev/null >"$p" 2>/dev/null &&
    [ "$(wc -c <"$p")" -le 16384 ]; then
    "$JQ" -cse 'select(length==1) | .[0] | select((.approval|type=="string" and length==64 and all(explode[]; (.>=48 and .<=57) or (.>=97 and .<=102))) and (.sources|type=="array" and length>=1 and length<=16))
      | {approval,sources:[.sources[] | {id,snapshot_date,bytes,url,license}]}' "$p" 2>/dev/null && exit 0
  fi
  echo null
)
ads_profile_plan() (
  umask 077; bin="$(ads_profile_bin)" || { echo null; return; }
  d=$(mktemp -d "${TMPDIR:-/tmp}/vward-filter-plan.XXXXXX") || { echo null; return; }
  trap 'rm -rf "${d:?}"' EXIT
  if ! (ulimit -f 512 && exec "$CURL" --fail --silent --connect-timeout 1 --max-time 2 --max-filesize 262144 "$VWARD_RCI_BASE/show/ip/hotspot") >"$d/in" 2>/dev/null ||
      [ "$(wc -c <"$d/in")" -gt 262144 ]; then printf '{}\n' >"$d/in"; fi
  set -- filter-inventory-plan
  ann="$(ads_profile_dir)/filter-owners.json"; if [ -e "$ann" ] || [ -L "$ann" ]; then set -- "$@" -annotations "$ann"; fi
  if (ulimit -f 32 && exec timeout -s KILL 2 "$bin" "$@") <"$d/in" >"$d/out" 2>/dev/null &&
    [ "$(wc -c <"$d/out")" -le 16384 ]; then
    "$JQ" -cse 'select(length==1) | .[0] | select(.identity=="unverified" and (.inventory_available|type=="boolean") and (.recommendations|type=="array" and length<=16))
      | {identity,inventory_available,ram_mib,base,base_mode,online_devices,unknown_devices,recommendations:[.recommendations[]|{source,manufacturer,devices,coverage,evidence,activation}]}' "$d/out" 2>/dev/null && exit 0
  fi
  echo null
)
if [ "$ACTION" = ads-data ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  if [ "$(qget view)" = filter-profiles ]; then
    printf '{"ok":true,"native_filter_enabled":%s,"plan":%s,"offer":%s,"intent":%s}\n' "$(ads_native_enabled && echo true || echo false)" "$(ads_profile_plan)" "$(ads_profile_offer)" "$(ads_filter_intent)"; exit 0
  fi
  if [ "$(qget view)" = filter-metrics ]; then
    printf '{"ok":true,"filter_metrics":%s}\n' "$(ads_filter_metrics)"; exit 0
  fi
  if [ "$(qget view)" = resolver ]; then
    # Capability only, requested explicitly. No DNS probe, port, listener,
    # legacy service, configuration update, or user-supplied executable.
    AF_BIN=$(part_dns_binary) || AF_BIN=
    AF_CAP=
    if [ -f "$AF_BIN" ] && [ -x "$AF_BIN" ] && [ -O "$AF_BIN" ] && [ ! -L "$AF_BIN" ] &&
      LC_ALL=C ls -ld "$AF_BIN" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}' &&
      command -v timeout >/dev/null 2>&1; then
      AF_TMP=$(mktemp "${TMPDIR:-/tmp}/vward-filter-capability.XXXXXX") || AF_TMP=
      if [ -n "$AF_TMP" ]; then
        trap 'rm -f "$AF_TMP"' EXIT
        if (ulimit -f 1 && exec timeout -s KILL 1 "$AF_BIN" filter-capability) > "$AF_TMP" 2>/dev/null; then
          AF_CAP=$(awk 'NR==1 && $0=="domain_rules_v1" {cap=$0} END{if (NR==1 && cap!="") print cap}' "$AF_TMP")
        fi
      fi
    fi
    if [ "$AF_CAP" = domain_rules_v1 ]; then
      echo '{"ok":true,"resolver":"vward-dns","rules_engine":"domain_rules_v1","available":true,"client_path_verified":false,"state":"not_admitted"}'
    else
      echo '{"ok":true,"resolver":"vward-dns","rules_engine":null,"available":false,"client_path_verified":false,"state":"unavailable"}'
    fi
    exit 0
  fi
  AETC=/opt/etc/vward/ads-privacy-guard; AST=/opt/var/lib/vward/ads-privacy-guard
  kv_file "${VWARD_ADS_CONTROL_STATE:-$AST/control.state}" paused=PAUSED
  ADS_PAUSED=false; [ "$PAUSED" != 1 ] || ADS_PAUSED=true
  ADS_ENABLED=true; [ ! -e "$COMPONENT_STATE/ads-privacy-guard.disabled" ] || ADS_ENABLED=false
  ADS_NATIVE_ENABLED=false; ads_native_enabled && ADS_NATIVE_ENABLED=true
  if [ "$(qget view)" = summary ]; then
    # The guard publishes this state. The Overview does not need its live probes.
    CH_DIR=${VWARD_DNS_CHAIN_STATE:-/tmp/vward-dns-chain}
    read_first "$CH_DIR/state" CH_STATE
    if [ "$CH_STATE" = out ]; then
      read_first "$CH_DIR/reason" CH_REASON
      read_first "$CH_DIR/since" CH_SINCE
      # Published state contains only a public, fixed reason and epoch.
      case "$CH_REASON" in update|loop|silent|fast|loop_upstream|silent_10min|absent|released|legacy_restore_unverified) ;; *) CH_REASON=unknown ;; esac
      case "$CH_SINCE" in ''|*[!0-9]*) CH_SINCE= ;; esac
      [ "${#CH_SINCE}" -le 12 ] || CH_SINCE=
    fi
    "$JQ" -cn --argjson enabled "$ADS_ENABLED" --argjson native_enabled "$ADS_NATIVE_ENABLED" --argjson paused "$ADS_PAUSED" \
      --arg state "$CH_STATE" --arg reason "${CH_REASON:-}" --arg since "${CH_SINCE:-}" \
      '{ok:true,component:"ads-privacy-guard",component_enabled:$enabled,native_filter_enabled:$native_enabled,paused:$paused,
        dns_guard:(if $state == "out" then {chain_state:$state,chain_reason:$reason,chain_since:$since} else {} end)}'
    exit 0
  fi
  ADS_LEGACY=true
  [ "$(qget view)" != native ] || ADS_LEGACY=false
  SETTINGS=/opt/bin/vward-ads-privacy-settings.sh; SRCCTL=/opt/bin/vward-ads-privacy-source-control.sh; JOB=/opt/bin/vward-ads-privacy-job.sh
  CLIENTS_BIN=${VWARD_ADS_CLIENTS_BIN:-/opt/bin/vward-ads-privacy-clients.sh}
  GUARD_BIN=${VWARD_ADS_DNS_GUARD_BIN:-/opt/bin/vward-ads-privacy-dns-guard.sh}
  ROUTE_DNS_BIN=${VWARD_ADS_ROUTE_DNS_BIN:-/opt/bin/vward-ads-privacy-route-dns.sh}
  # The component's own answers side by side: one after another they took most of the
  # time the Panel waits for this page on the router (seven programs, each loading its library).
  PD="$(mktemp -d /tmp/vward-ads-data.XXXXXX 2>/dev/null)" || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
  trap 'rm -rf "${PD:?}"' EXIT
  ( [ -x "$SETTINGS" ] && "$SETTINGS" show 2>/dev/null | awk -F= '$1!="PAUSED"&&$1!="ERROR"&&NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}' || echo '{}' ) > "$PD/SETJSON" &
  ( [ -x "$SRCCTL" ] && "$SRCCTL" list 2>/dev/null | "$JQ" -Rn --arg state "$AST/sources" '[inputs|split("|")|{id:.[0],mode:.[1],name:.[2],cached:(.[3]=="1"),purpose:.[4],custom:(.[5]=="1")}]' || echo '[]' ) > "$PD/SOURCES" &
  ( [ -x "$JOB" ] && "$JOB" status 2>/dev/null | awk -F= 'NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}' || echo '{}' ) > "$PD/JOBS" &
  if [ "$ADS_LEGACY" = true ]; then
  ( [ -x "$GUARD_BIN" ] && "$GUARD_BIN" status 2>/dev/null | awk -F= 'NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}' 2>/dev/null ) > "$PD/GUARD" &
  ( curl -fsS --connect-timeout 2 --max-time 5 "${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}/show/ip/hotspot" 2>/dev/null | "$JQ" -c '[(.host // [])[] | select((.mac // "") != "") | {name: (.name // .hostname // ""), mac: (.mac | ascii_downcase), online: (.active == true)}] | sort_by(.name == "", .name)' 2>/dev/null ) > "$PD/GHOSTS" &
  ( [ -x "$CLIENTS_BIN" ] && "$CLIENTS_BIN" status 2>/dev/null | awk -F= 'NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}' 2>/dev/null ) > "$PD/CLIENTS" &
  ( [ -x "$ROUTE_DNS_BIN" ] && "$ROUTE_DNS_BIN" status 2>/dev/null | awk -F= 'NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}' 2>/dev/null ) > "$PD/ROUTEDNS" &
  else
    printf '{}\n' > "$PD/GUARD"; printf '[]\n' > "$PD/GHOSTS"
    printf '{}\n' > "$PD/CLIENTS"; printf '{}\n' > "$PD/ROUTEDNS"
  fi
  wait
  SETJSON="$(cat "$PD/SETJSON")"; [ -n "$SETJSON" ] || SETJSON='{}'
  SOURCES="$(cat "$PD/SOURCES")"; [ -n "$SOURCES" ] || SOURCES='[]'
  JOBS="$(cat "$PD/JOBS")"; [ -n "$JOBS" ] || JOBS='{}'
  GUARD="$(cat "$PD/GUARD")"; [ -n "$GUARD" ] || GUARD='{}'
  GHOSTS="$(cat "$PD/GHOSTS")"; [ -n "$GHOSTS" ] || GHOSTS='[]'
  CLIENTS="$(cat "$PD/CLIENTS")"; [ -n "$CLIENTS" ] || CLIENTS='{}'
  ROUTEDNS="$(cat "$PD/ROUTEDNS")"; [ -n "$ROUTEDNS" ] || ROUTEDNS='{}'
  # One pass over the verdicts: the ten newest judged (not trusted) domains, then
  # the four counts on the last line.  Memory stays small on a long file.
  VPASS="$(awk -F'|' '$3=="BLOCK"{b++} $2=="SUSPECT"{r++} $2=="ALLOW"{a++} $2=="TRUST"{t++}
    NF>=8&&$2!="TRUST"{row=$5 "\t" $1 "\t" $2 "\t" $3 "\t" $8; if(n<10){k[++n]=row; next}
      m=1; for(i=2;i<=n;i++) if(k[i]<k[m]) m=i; if(row>k[m]) k[m]=row}
    END{for(i=1;i<=n;i++) print k[i]; print "#", b+0, r+0, a+0, t+0}' "$AST/verdicts.tsv" 2>/dev/null)"
  read -r _ BLOCKED REVIEW ALLOW TRUST <<EOF_COUNTS
${VPASS##*
}
EOF_COUNTS
  MANUAL="$({ awk -F'|' 'NF>=2&&$1!~/^[[:space:]]*#/{print "allow|"$1"|"$2"|"$3}' "$AETC/allowlist.tsv" 2>/dev/null; awk -F'|' 'NF>=2&&$1!~/^[[:space:]]*#/{print "block|"$1"|"$2"|"$3}' "$AETC/denylist.tsv" 2>/dev/null; } | head -n 300 | "$JQ" -Rn '[inputs|split("|")|{type:.[0],domain:.[1],scope:.[2],note:(.[3:]|join("|"))}]')"
  LAST_OUTPUT_PATH="$(printf '%s' "$JOBS" | "$JQ" -r '.LAST_output // ""' 2>/dev/null)"; LAST_OUTPUT=""
  if [ "$ADS_LEGACY" = true ]; then
    case "$LAST_OUTPUT_PATH" in "$AST/jobs/"*.out) [ -r "$LAST_OUTPUT_PATH" ] && LAST_OUTPUT="$(head -c 20000 "$LAST_OUTPUT_PATH" 2>/dev/null)" ;; esac
  fi
  AGH_ON=false; [ "$ADS_LEGACY" = true ] && [ -s "${VWARD_ADS_AGH_AUTH_FILE:-$AETC/agh-api.auth}" ] && AGH_ON=true
  # Devices Keenetic knows, for the exclusion list: name and MAC only.
  # The last scan and the newest domains it judged (the built-in trusted ones are left out).
  SCAN="$([ -r "$AST/last-run.status" ] && awk -F= 'NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' "$AST/last-run.status" | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}' 2>/dev/null)"; [ -n "$SCAN" ] || SCAN='{}'
  RECENT="$(printf '%s\n' "$VPASS" | sed '$d' | sort -r | "$JQ" -Rn '[inputs|split("\t")|{first_seen:.[0],domain:.[1],verdict:.[2],action:.[3],reason:.[4]}]' 2>/dev/null)"; [ -n "$RECENT" ] || RECENT='[]'
  if [ "$ADS_LEGACY" = false ]; then
    SCAN='{}'; RECENT='[]'; BLOCKED=0; REVIEW=0; ALLOW=0; TRUST=0
  fi
  "$JQ" -n --argjson filter_metrics "$(ads_filter_metrics)" --argjson scan "$SCAN" --argjson recent "$RECENT" --argjson agh "$AGH_ON" --argjson paused "$ADS_PAUSED" --argjson settings "$SETJSON" --argjson sources "$SOURCES" --argjson manual "$MANUAL" --argjson jobsraw "$JOBS" --arg job_output "$LAST_OUTPUT" --argjson b "${BLOCKED:-0}" --argjson r "${REVIEW:-0}" --argjson a "${ALLOW:-0}" --argjson t "${TRUST:-0}" --argjson clients "$CLIENTS" --argjson routedns "$ROUTEDNS" --argjson guard "$GUARD" --argjson ghosts "$GHOSTS" --argjson compon "$ADS_ENABLED" --argjson native_enabled "$ADS_NATIVE_ENABLED" '{ok:true,component:"ads-privacy-guard",component_enabled:$compon,native_filter_enabled:$native_enabled,filter_metrics:$filter_metrics,agh_connected:$agh,clients:$clients,route_dns:$routedns,dns_guard:($guard + {hosts:$ghosts}),scan:$scan,recent:$recent,paused:$paused,settings:$settings,sources:$sources,manual_rules:$manual,counts:{blocked:$b,review:$r,allow:$a,trust:$t},categories:($sources | group_by(.purpose) | map({id:.[0].purpose, total:length, active:(map(select(.mode != "off")) | length)})),jobs:{queued:($jobsraw.JOB_QUEUE//"0"|(tonumber? // 0)),queue:[$jobsraw | to_entries[] | select(.key | startswith("QUEUED_")) | .value | split("|") | {id:.[0],type:.[1],arg:(.[2] // ""),created:(.[3] // "" | tonumber? // null)}],current:{state:($jobsraw.CURRENT_state//"IDLE"),type:($jobsraw.CURRENT_type//""),arg:($jobsraw.CURRENT_arg//""),since:($jobsraw.CURRENT_created_epoch//"" | tonumber? // null),ts:($jobsraw.CURRENT_ts//"")},last:{id:($jobsraw.LAST_id//""),state:($jobsraw.LAST_state//"NONE"),type:($jobsraw.LAST_type//""),arg:($jobsraw.LAST_arg//""),ts:($jobsraw.LAST_ts//""),output:$job_output}}}'
  exit 0
fi


if [ "$ACTION" = ads-https-data ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  HTTPSCTL=/opt/bin/vward-ads-privacy-https.sh
  [ -x "$HTTPSCTL" ] || { echo '{"ok":false,"error":"https_backend_missing"}'; exit 0; }
  OUT="$(ads_console_tmp ads-https-data)" || { echo '{"ok":false,"error":"temporary_file_failed"}'; exit 0; }; "$HTTPSCTL" status >"$OUT" 2>&1; RC=$?
  if [ "$RC" -ne 0 ]; then RES="$(head -c 12000 "$OUT")"; rm -f "$OUT"; "$JQ" -n --arg output "$RES" --argjson rc "$RC" '{ok:false,error:"https_status_failed",rc:$rc,output:$output}'; exit 0; fi
  STATUS="$(awk -F= 'NF>=2{k=$1;sub(/^[^=]*=/,"",$0);print k "\t" $0}' "$OUT" | "$JQ" -Rn '[inputs|split("\t")|{(.[0]):.[1]}]|add//{}')"; rm -f "$OUT"
  "$JQ" -n --argjson status "$STATUS" '{ok:true,status:$status}'
  exit 0
fi

if [ "$ACTION" = ads-https-control ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }; ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; trap console_mutation_leave EXIT
  ! component_disabled ads-privacy-guard || { echo '{"ok":false,"error":"component_disabled"}'; exit 0; }
  read_body 512
  OP="$(form_value op)"; CONFIRM="$(form_value confirm)"; case "$OP" in validate|render|pac|stop) ;; ca-init) [ "$CONFIRM" = HTTPS_CA_INIT ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; } ;; start|restart) [ "$CONFIRM" = HTTPS_START ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; } ;; *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0;; esac
  HTTPSCTL=/opt/bin/vward-ads-privacy-https.sh; [ -x "$HTTPSCTL" ] || { echo '{"ok":false,"error":"https_backend_missing"}'; exit 0; }
  OUT="$(ads_console_tmp ads-https-control)" || { echo '{"ok":false,"error":"temporary_file_failed"}'; exit 0; }; RC=0
  case "$OP" in ca-init) "$HTTPSCTL" ca-init --confirm >"$OUT" 2>&1||RC=$? ;; start) "$HTTPSCTL" start --confirm >"$OUT" 2>&1||RC=$? ;; restart) "$HTTPSCTL" restart --confirm >"$OUT" 2>&1||RC=$? ;; *) "$HTTPSCTL" "$OP" >"$OUT" 2>&1||RC=$? ;; esac
  RES="$(head -c 12000 "$OUT" 2>/dev/null)"; rm -f "$OUT"; printf '%s|ADS_HTTPS|op=%s rc=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$OP" "$RC" >>/opt/var/log/vward/console-audit.log
  "$JQ" -n --argjson ok "$([ "$RC" -eq 0 ]&&echo true||echo false)" --argjson rc "$RC" --arg output "$RES" '{ok:$ok,rc:$rc,output:$output}'
  exit 0
fi

# tunnel-conf: a WireGuard/AmneziaWG .conf from the browser.  check parses it;
# replace and create prove it on the router and run in the background
# (control-data reports them); delete and subnet-add/-remove are quick.
if [ "$ACTION" = tunnel-conf ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
  [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  read_body 49152
  TOP="$(form_value op)"; TNAME="$(form_value name)"; TCONF="$(form_value confirm)"
  case "$TNAME" in *[!A-Za-z0-9_.-]*) echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0 ;; esac
  # keep=1: the owner answered «add anyway» after the server did not answer the first time.
  TKEEP=""; [ "$(form_value keep)" != 1 ] || TKEEP=" keep"
  case "$TOP" in
    check|replace|create|adopt)
      # The upload holds the tunnel's private key: in RAM, root-only, and gone
      # with the helper whatever happens (uploads a crash left behind go too).
      TUNNEL_TMP=${VWARD_CONSOLE_TUNNEL_TMP:-/tmp/vward-console-tunnel}
      (umask 077; mkdir -p "$TUNNEL_TMP") || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
      find "$TUNNEL_TMP" -type f -mmin +30 -exec rm -f {} \; 2>/dev/null
      [ "$TOP" = check ] || ! detached_running "$CONTROL_RUN_DIR" || { echo '{"ok":false,"error":"control_busy"}'; exit 0; }
      TFILE="$(umask 077; mktemp "$TUNNEL_TMP/upload.XXXXXX" 2>/dev/null)" || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
      form_decode conf text > "$TFILE" || { rm -f "$TFILE"; echo '{"ok":false,"error":"conf_syntax"}'; exit 0; }
      [ -s "$TFILE" ] || { rm -f "$TFILE"; echo '{"ok":false,"error":"conf_empty"}'; exit 0; }
      if [ "$TOP" = check ]; then
        TOUT="$("$CONFIG_HELPER" tunnel-conf check "$TFILE" 2>/dev/null)"; rm -f "$TFILE"
        case "$(printf '%s\n' "$TOUT" | tail -n 1)" in
          result=checked) printf '%s\n' "$TOUT" | sed -n 's/^info\.//p' | "$JQ" -Rn '[inputs | split("=") | {(.[0]): (.[1:] | join("="))}] | add + {ok: true}' ;;
          error=*) E="$(printf '%s\n' "$TOUT" | tail -n 1)"; E=${E#error=}; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac; printf '{"ok":false,"error":"%s"}\n' "$E" ;;
          *) echo '{"ok":false,"error":"helper_failed"}' ;;
        esac
        exit 0
      fi
      if [ "$TOP" = adopt ]; then
        [ -n "$TNAME" ] || { rm -f "$TFILE"; echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0; }
        ARGS="tunnel-conf adopt $TFILE $TNAME"
      elif [ "$TOP" = replace ]; then
        [ -n "$TNAME" ] || { rm -f "$TFILE"; echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0; }
        [ "$TCONF" = TUNNEL_REPLACE ] || { rm -f "$TFILE"; echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
        ARGS="tunnel-conf replace $TFILE $TNAME$TKEEP"
      else
        TDESC="$(form_decode description name | tr -d '\t\r\n')" || TDESC=""
        case "$TDESC" in ''|*'"'*|*"$(printf '\134')"*) rm -f "$TFILE"; echo '{"ok":false,"error":"invalid_description"}'; exit 0 ;; esac
        [ "${#TDESC}" -le 64 ] || { rm -f "$TFILE"; echo '{"ok":false,"error":"invalid_description"}'; exit 0; }
        # The description may hold spaces: it goes through a file, not the argument list.
        printf '%s' "$TDESC" > "$TFILE.desc"
        ARGS="tunnel-conf create $TFILE @$TFILE.desc$TKEEP"
      fi
      CMD="$CONFIG_HELPER" LABEL="tunnel-$TOP" START="$(date '+%Y-%m-%dT%H:%M:%S%z')" ARG=""
      run_detached "$CONTROL_RUN_DIR" control_busy "$TFILE" "$TFILE.desc" ;;
    adoption-preview)
      # Explicit one-shot historical VLESS ownership proof. No registration,
      # mutation or periodic full running-config polling. Only nonsecret
      # fields required for the owner's confirmation cross the CGI boundary.
      case "$TNAME" in OpkgTun[0-9]) ;; *) echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0 ;; esac
      TOUT="$("$CONFIG_HELPER" vless-last-preview "$TNAME" 2>/dev/null)"
      case "$(printf '%s\n' "$TOUT" | tail -n 1)" in
        result=adoption_preview)
          printf '%s\n' "$TOUT" | sed -n 's/^info\.//p' | "$JQ" -Rn '
            [inputs|split("=")|{(.[0]):(.[1:]|join("="))}]|add as $a |
            if ($a.revision|type=="string" and length==64 and all(explode[]; (.>=48 and .<=57) or (.>=97 and .<=102))) then
            {ok:true,revision:$a.revision,groups:($a.groups|tonumber? // -1),exclusive:($a.exclusive|tonumber? // -1),nonexclusive:($a.nonexclusive|tonumber? // -1),other_dependencies:($a.other_dependencies|tonumber? // -1)}
            else {ok:false,error:"adoption_unverified"} end' ;;
        error=*) E="$(printf '%s\n' "$TOUT" | tail -n 1)"; E=${E#error=}; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac; printf '{"ok":false,"error":"%s"}\n' "$E" ;;
        *) echo '{"ok":false,"error":"helper_failed"}' ;;
      esac ;;
    servers)
      # The servers of a VLESS tunnel's subscription with the time each takes to answer.
      [ -n "$TNAME" ] || { echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0; }
      # «Обновить» (fresh=1) fetches the subscription again; a look reads the copy of 6 hours.
      TFRESH=; [ "$(form_value probe)" != 1 ] || TFRESH=probe
      [ "$(form_value fresh)" != 1 ] || TFRESH=fresh
      TOUT="$("$CONFIG_HELPER" vless-server servers "$TNAME" $TFRESH 2>/dev/null)"
      case "$(printf '%s\n' "$TOUT" | tail -n 1)" in
        result=checked)
          printf '%s\n' "$TOUT" | sed -n 's/^info\.server\.\([0-9]*\)=/\1|/p' | "$JQ" -Rn --argjson cur "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.current=\([0-9]*\)$/\1/p' | head -n 1 | grep . || echo 0)" \
              --arg stale "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.subscription_stale=//p' | head -n 1)" \
              --arg available "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.available=\([0-9][0-9]*\)$/\1/p' | head -n 1)" \
              --arg sub "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.subscription=//p' | head -n 1)" \
              --arg revision "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.revision=\([0-9a-f]*\)$/\1/p' | head -n 1)" \
              --arg off "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.countries\.off=//p' | head -n 1)" --arg cross "$(printf '%s\n' "$TOUT" | sed -n 's/^info\.countries\.cross=//p' | head -n 1)" '
            {ok: true, current: $cur, revision: $revision, subscription: (try ($sub|fromjson) catch null), subscription_stale: ($stale=="1"), available: (try ($available|tonumber) catch null), countries: {off: ($off | split(" ") | map(select(length == 2))), cross: ($cross == "1")}, servers: [inputs | split("|") | {n: (.[0] | tonumber), name: .[1], host: .[2], port: (.[3] | tonumber? // null), ms: (.[4] | tonumber? // null), current: (.[5] == "1"), why: (.[6] // "")}]}' ;;
        error=*) E="$(printf '%s\n' "$TOUT" | tail -n 1)"; E=${E#error=}; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac; printf '{"ok":false,"error":"%s"}\n' "$E" ;;
        *) echo '{"ok":false,"error":"helper_failed"}' ;;
      esac ;;
    countries)
      # A country of a VLESS tunnel's servers on or off, or failover between countries.
      [ -n "$TNAME" ] || { echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0; }
      TCC="$(form_value target)" TCV="$(form_value value)"
      case "$TCC:$TCV" in cross:0|cross:1|--:0|--:1|[A-Z][A-Z]:0|[A-Z][A-Z]:1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
      TOUT="$("$CONFIG_HELPER" vless-server countries "$TNAME" "$TCC" "$TCV" 2>/dev/null)"
      case "$(printf '%s\n' "$TOUT" | tail -n 1)" in
        result=changed|result=unchanged) echo '{"ok":true}' ;;
        error=*) E="$(printf '%s\n' "$TOUT" | tail -n 1)"; E=${E#error=}; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac; printf '{"ok":false,"error":"%s"}\n' "$E" ;;
        *) echo '{"ok":false,"error":"helper_failed"}' ;;
      esac ;;
    server)
      # Moving the tunnel to the chosen server waits for it to answer: in the background.
      [ -n "$TNAME" ] || { echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0; }
      TIDX="$(form_value server)"; case "$TIDX" in ''|*[!0-9]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
      TREV="$(form_value revision)"
      case "$TREV" in ''|*[!0-9a-f]*) echo '{"ok":false,"error":"server_list_changed"}'; exit 0 ;; esac
      [ "${#TREV}" = 64 ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
      ! detached_running "$CONTROL_RUN_DIR" || { echo '{"ok":false,"error":"control_busy"}'; exit 0; }
      ARGS="vless-server select $TNAME $TIDX $TREV"
      CMD="$CONFIG_HELPER" LABEL="tunnel-server" START="$(date '+%Y-%m-%dT%H:%M:%S%z')" ARG=""
      run_detached "$CONTROL_RUN_DIR" control_busy ;;
    restart|up|down|delete|move|subnet-add|subnet-remove)
      # On, off and restart at once, as Keenetic's own switch (the server's answer shows in the
      # tunnel's status): in the request, like a deletion. Not while a tunnel job runs.
      [ -n "$TNAME" ] || { echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0; }
      ! detached_running "$CONTROL_RUN_DIR" || { echo '{"ok":false,"error":"control_busy"}'; exit 0; }
      console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; trap console_mutation_leave EXIT
      if [ "$TOP" = restart ] || [ "$TOP" = up ] || [ "$TOP" = down ]; then
        set -- tunnel-state "$TOP" "$TNAME"
      elif [ "$TOP" = delete ]; then
        [ "$TCONF" = TUNNEL_DELETE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
        TTO="$(form_value target)"; case "$TTO" in ''|*[!A-Za-z0-9_.-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        if [ "$TTO" = wait ] || [ "$TTO" = pause ] || [ "$TTO" = resume ]; then
            TREV=$(form_value revision); case "$TREV" in ''|*[!0-9a-f]*) echo '{"ok":false,"error":"last_tunnel_stale"}'; exit 0 ;; esac
            [ "${#TREV}" = 64 ] || { echo '{"ok":false,"error":"last_tunnel_stale"}'; exit 0; }
            set -- tunnel-delete "$TNAME" "$TTO" "$TREV"
        else set -- tunnel-delete "$TNAME" "$TTO"; fi
      elif [ "$TOP" = move ]; then
        # The lists and subnets of a tunnel without settings to the default tunnel; it stays.
        set -- tunnel-delete "$TNAME" vpn move
      else
        TNET="$(form_decode subnet text)" || TNET=""
        case "$TNET" in ''|*[!0-9./]*) echo '{"ok":false,"error":"invalid_subnet"}'; exit 0 ;; esac
        set -- tunnel-subnet "$TNAME" "${TOP#subnet-}" "$TNET"
      fi
      TALL="$("$CONFIG_HELPER" "$@" 2>/dev/null | tail -n 3)"
      TOUT="$(printf '%s\n' "$TALL" | tail -n 1)"
      # The router's own reply to a rejected command, shown next to the error.
      TWHY="$(printf '%s\n' "$TALL" | sed -n 's/^reason=//p' | tail -n 1)"
      case "$TOUT" in
        result=changed|result=unchanged) "$JQ" -cn --arg r "${TOUT#result=}" '{ok:true,result:$r}' ;;
        error=*) E="${TOUT#error=}"; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac
                 "$JQ" -cn --arg e "$E" --arg w "$TWHY" '{ok:false,error:$e} + (if $w == "" then {} else {reason:$w} end)' ;;
        *) echo '{"ok":false,"error":"helper_failed"}' ;;
      esac ;;
    *) echo '{"ok":false,"error":"invalid_operation"}' ;;
  esac
  exit 0
fi

# wifi-host: a Wi-Fi client's name in Keenetic and its internet access.
if [ "$ACTION" = wifi-host ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
  [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  read_body 1024
  WMAC="$(form_value mac | sed 's/%3[Aa]/:/g')"
  printf '%s\n' "$WMAC" | grep -Eq '^([0-9a-fA-F]{2}:){5}[0-9a-fA-F]{2}$' || { echo '{"ok":false,"error":"invalid_mac"}'; exit 0; }
  case "$(form_value op)" in
    name)
      # The name as UTF-8 text: no control characters, quotes or backslashes.
      WNAME="$(form_decode name name)" || { echo '{"ok":false,"error":"invalid_name"}'; exit 0; }
      [ -n "$WNAME" ] && [ "${#WNAME}" -le 64 ] || { echo '{"ok":false,"error":"invalid_name"}'; exit 0; }
      WFILE="$(umask 077; mktemp /tmp/vward-console-name.XXXXXX 2>/dev/null)" || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
      printf '%s' "$WNAME" > "$WFILE"
      set -- wifi-host "$WMAC" name "@$WFILE" ;;
    access)
      WV="$(form_value value)"; case "$WV" in permit|deny) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
      [ "$WV" = permit ] || [ "$(form_value confirm)" = WIFI_ACCESS_DENY ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
      set -- wifi-host "$WMAC" access "$WV" ;;
    *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
  esac
  WOUT="$("$CONFIG_HELPER" "$@" 2>/dev/null | tail -n 1)"
  [ -z "${WFILE:-}" ] || rm -f "$WFILE"
  case "$WOUT" in
    result=changed|result=unchanged) "$JQ" -cn --arg r "${WOUT#result=}" '{ok:true,result:$r}' ;;
    error=*) E="${WOUT#error=}"; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac; printf '{"ok":false,"error":"%s"}\n' "$E" ;;
    *) echo '{"ok":false,"error":"helper_failed"}' ;;
  esac
  exit 0
fi

# «Очистка»: what each group would free, in KB (the helper knows the groups).
if [ "$ACTION" = cleanup-data ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  "$CONFIG_HELPER" cleanup sizes 2>/dev/null | sed -n 's/^size=\([a-z]*\):\([0-9]*\)$/\1\t\2/p' |
    "$JQ" -Rn '[inputs | split("\t") | {key: .[0], value: (.[1] | tonumber)}] | {ok: true, kb: from_entries}'
  exit 0
fi
# Backups of VWARD's settings: list, create, restore, download.
SNAPSHOT_DIR=${VWARD_SNAPSHOT_DIR:-/opt/var/backups/vward/snapshots}
if [ "$ACTION" = backup-data ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  ls -ln "$SNAPSHOT_DIR" 2>/dev/null | awk '$9 ~ /^vward-[0-9]+-[0-9]+(-[a-z]+)?[.]tar[.]gz$/ {print $9 "\t" $5}' | sort -r |
    "$JQ" -Rn '[inputs | split("\t") | {name: .[0], size: (.[1] | tonumber? // 0),
      kind: (.[0] | ltrimstr("vward-") | rtrimstr(".tar.gz") | split("-") | if length > 2 then .[2] else "manual" end),
      created: (.[0] | ltrimstr("vward-") | .[0:4] + "-" + .[4:6] + "-" + .[6:8] + "T" + .[9:11] + ":" + .[11:13] + ":" + .[13:15])}] | {ok: true, backups: ., period: $period}' --arg period "$(
    # «Периодичность»: off unless the extra «backup» is on (NAME.on, or all.on without NAME.off).
    if { [ -e "$COMPONENT_STATE/backup.on" ] || [ -e "$COMPONENT_STATE/all.on" ]; } && [ ! -e "$COMPONENT_STATE/backup.off" ]; then
      BPV="$(awk -F= '$1 == "period" {print $2; exit}' "${VWARD_BACKUP_CONF:-${CONFIG_ETC:-/opt/etc/vward}/backup.conf}" 2>/dev/null)"
      case "$BPV" in auto|6|12|24) echo "$BPV" ;; *) echo 24 ;; esac
    else echo off; fi)"
  exit 0
fi
# The copy that leaves the router holds no secrets: tunnel keys, the AdGuard Home
# login, the HTTPS filter's CA and the router's own configuration stay in the
# snapshot on the router, which a restore uses.
if [ "$ACTION" = backup-download ]; then
  BN="$(qget name)"
  printf '%s\n' "$BN" | grep -Eq '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$' && [ -f "$SNAPSHOT_DIR/$BN" ] && [ ! -L "$SNAPSHOT_DIR/$BN" ] || { header_json; echo '{"ok":false,"error":"unknown_backup"}'; exit 0; }
  BD="$(umask 077; mktemp -d /tmp/vward-console-backup.XXXXXX 2>/dev/null)" || { header_json; echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
  trap 'rm -rf "${BD:?}"' EXIT
  mkdir "$BD/copy" && tar -xzf "$SNAPSHOT_DIR/$BN" -C "$BD/copy" 2>/dev/null || { header_json; echo '{"ok":false,"error":"backup_damaged"}'; exit 0; }
  rm -rf "$BD/copy/router-running-config.txt" "$BD/copy/etc/tunnels"
  ( cd "$BD/copy" && find . -type f -o -type l ) | while IFS= read -r BF; do
    BF=${BF#./}
    if [ -L "$BD/copy/$BF" ] || secret_path "${BF#etc/}"; then rm -f "$BD/copy/$BF"; fi
  done
  echo "secrets_removed=1" >> "$BD/copy/backup.meta"
  ( cd "$BD/copy" && tar -czf "$BD/out.tar.gz" . ) 2>/dev/null || { header_json; echo '{"ok":false,"error":"backup_failed"}'; exit 0; }
  echo 'Content-Type: application/gzip'
  echo "Content-Disposition: attachment; filename=\"$BN\""
  echo 'Cache-Control: no-store'
  echo 'X-Content-Type-Options: nosniff'
  echo "Content-Length: $(wc -c < "$BD/out.tar.gz" | tr -d ' ')"
  echo
  cat "$BD/out.tar.gz"
  exit 0
fi
# release-notes VERSION: what is new in a version, from the CHANGELOG next to the
# update feed (the branch the update itself comes from; it holds every version),
# kept an hour in RAM.  A CHANGELOG on the router is read first when present.
if [ "$ACTION" = release-notes ]; then
  header_json
  RV="$(qget version)"
  case "$RV" in ''|*[!0-9A-Za-z.+-]*) echo '{"ok":false,"error":"invalid_version"}'; exit 0 ;; esac
  [ "${#RV}" -le 40 ] || { echo '{"ok":false,"error":"invalid_version"}'; exit 0; }
  notes_of() { awk -v v="## $RV" 'f && /^## / {exit} f {print; next} $0 == v || index($0, v ":") == 1 {sub(/^## [^:]*:? */, ""); print "#title " $0; f = 1}' "$1" 2>/dev/null | head -n 120; }
  RN_SRC=installed RN_TEXT="$(notes_of "${VWARD_ROOT_PREFIX:-}/opt/share/vward/CHANGELOG.md")"
  if [ -z "$RN_TEXT" ]; then
    RN_SRC=feed
    RN_URL="$(awk -F= '$1 == "manifest_url" {print substr($0, index($0, "=") + 1); exit}' "${VWARD_ROOT_PREFIX:-}/opt/etc/vward/update.conf" 2>/dev/null |
      sed -n -E 's#^(https://raw[.]githubusercontent[.]com/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+)/updates/[a-z0-9-]+/update-manifest[.]json$#\1/CHANGELOG.md#p')"
    [ -n "$RN_URL" ] || { echo '{"ok":false,"error":"notes_unavailable"}'; exit 0; }
    RN_FILE="$NDM_CACHE_DIR/changelog"
    if [ ! -s "$RN_FILE" ] || [ -n "$(find "$RN_FILE" -mmin +60 2>/dev/null)" ]; then
      (umask 077; mkdir -p "$NDM_CACHE_DIR") 2>/dev/null
      # A dead VPN tunnel the feed host is routed through: once more straight through the provider.
      if vward_curl_strict "$CURL" 1 --http1.1 -fsS --connect-timeout 5 --max-time 12 --max-filesize 400000 "$RN_URL" -o "$RN_FILE.$$" 2>/dev/null ||
         { RN_DEV="$("${VWARD_IP:-ip}" -4 route show default 2>/dev/null | awk '{for (i = 1; i < NF; i++) if ($i == "dev") { print $(i + 1); exit }}')"
           [ -n "$RN_DEV" ] && vward_curl_strict "$CURL" 1 --http1.1 -fsS --interface "$RN_DEV" --connect-timeout 5 --max-time 12 --max-filesize 400000 "$RN_URL" -o "$RN_FILE.$$" 2>/dev/null; }; then
        mv -f "$RN_FILE.$$" "$RN_FILE"
      else
        rm -f "$RN_FILE.$$"
      fi
    fi
    RN_TEXT="$(notes_of "$RN_FILE")"
  fi
  [ -n "$RN_TEXT" ] || { echo '{"ok":false,"error":"notes_unavailable"}'; exit 0; }
  printf '%s\n' "$RN_TEXT" | "$JQ" -Rs --arg v "$RV" --arg src "$RN_SRC" '{ok: true, version: $v, source: $src, text: .}'
  exit 0
fi

# Files: VWARD's own folders, read only.  Secrets never leave the router: the
# tunnel store, keys, logins and every file only root may read are listed as
# closed and are neither shown nor downloaded.  Links are not followed.
if [ "$ACTION" = files ]; then
  FOP="$(qget op)"; FROOT="$(qget root)"; FPATH="$(qget path | sed 's/%2[Ff]/\//g; s/%40/@/g; s/%2[Bb]/+/g')"
  fdie() { header_json; printf '{"ok":false,"error":"%s"}\n' "$1"; exit 0; }
  case "$FROOT" in
    etc) FBASE=/opt/etc/vward ;; state) FBASE=/opt/var/lib/vward ;; logs) FBASE=/opt/var/log/vward ;; share) FBASE=/opt/share/vward ;;
    *) fdie invalid_root ;;
  esac
  FBASE="${VWARD_ROOT_PREFIX:-}$FBASE"
  [ "${#FPATH}" -le 300 ] || fdie invalid_path
  case "/$FPATH/" in */../*|*/./*|//*) [ -z "$FPATH" ] || fdie invalid_path ;; esac
  printf '%s' "$FPATH" | grep -q '[^A-Za-z0-9._@+/-]' && fdie invalid_path
  FPATH="${FPATH%/}"
  FFULL="$FBASE${FPATH:+/$FPATH}"
  [ -d "$FBASE" ] || fdie folder_missing
  # A closed path: secrets by place or name.
  file_closed() { secret_path "$1"; }
  # Every part of the path must be a real folder or file, not a link.
  FCHK="$FBASE"; FREST="$FPATH"
  while [ -n "$FREST" ]; do
    FPART="${FREST%%/*}"; FCHK="$FCHK/$FPART"
    [ "$FREST" = "$FPART" ] && FREST="" || FREST="${FREST#*/}"
    [ ! -L "$FCHK" ] || fdie not_found
  done
  [ -e "$FFULL" ] || fdie not_found
  case "$FOP" in
    list)
      [ -d "$FFULL" ] || fdie not_a_folder
      [ -z "$FPATH" ] || ! file_closed "$FPATH" || fdie file_closed
      header_json
      ls -lnA "$FFULL" 2>/dev/null | awk -v pre="$FPATH" '
        NR == 1 && /^total/ { next }
        {
          mode = $1; size = $5; line = $0
          for (i = 1; i <= 8; i++) sub(/^[^ ]+ +/, "", line)
          t = substr(mode, 1, 1)
          if (t == "l") next
          kind = t == "d" ? "dir" : t == "-" ? "file" : "other"
          # Private: others may not read it.
          priv = substr(mode, 8, 1) != "r" ? 1 : 0
          print kind "\t" size "\t" priv "\t" $6 " " $7 " " $8 "\t" line
          if (++n >= 500) exit
        }' | while IFS='	' read -r FK FS FP FT FN; do
          FREL="${FPATH:+$FPATH/}$FN"; FC=0
          if [ "$FP" = 1 ] && [ "$FK" = file ]; then FC=1; fi
          file_closed "$FREL" && FC=1
          printf '%s\t%s\t%s\t%s\t%s\n' "$FK" "$FS" "$FC" "$FT" "$FN"
        done | "$JQ" -Rn --arg root "$FROOT" --arg path "$FPATH" '[inputs | split("\t") | {kind: .[0], size: (.[1] | tonumber? // null), closed: (.[2] == "1"), time: .[3], name: .[4]}]
          | {ok: true, root: $root, path: $path, entries: (sort_by(.kind != "dir", .name))}'
      exit 0 ;;
    read|download)
      [ -f "$FFULL" ] || fdie not_a_file
      file_closed "$FPATH" && fdie file_closed
      [ "$(ls -ln "$FFULL" 2>/dev/null | cut -c8)" = r ] || fdie file_closed
      FSIZE="$(wc -c < "$FFULL" | tr -d ' ')"
      if [ "$FOP" = download ]; then
        FNAME="$(basename "$FFULL")"
        echo 'Content-Type: application/octet-stream'
        echo "Content-Disposition: attachment; filename=\"$FNAME\""
        echo 'Cache-Control: no-store'
        echo 'X-Content-Type-Options: nosniff'
        echo "Content-Length: $FSIZE"
        echo
        cat "$FFULL"
        exit 0
      fi
      FLIM=65536
      # Logs are read from the end: the newest lines matter.
      if [ "$FROOT" = logs ] && [ "$FSIZE" -gt "$FLIM" ]; then FCUT=tail; else FCUT=head; fi
      FBIN="$($FCUT -c 4096 "$FFULL" | tr -d '\000' | wc -c | tr -d ' ')"
      FHEAD="$($FCUT -c 4096 "$FFULL" | wc -c | tr -d ' ')"
      header_json
      if [ "$FBIN" != "$FHEAD" ] || case "$FFULL" in *.gz|*.tar|*.tgz|*.bin) true ;; *) false ;; esac; then
        "$JQ" -n --argjson size "$FSIZE" --arg path "$FPATH" '{ok: true, path: $path, size: $size, binary: true}'
      else
        $FCUT -c "$FLIM" "$FFULL" | "$JQ" -Rs --argjson size "$FSIZE" --argjson lim "$FLIM" --arg path "$FPATH" --arg cut "$FCUT" \
          '{ok: true, path: $path, size: $size, binary: false, truncated: ($size > $lim), from_end: ($cut == "tail" and $size > $lim), text: .}'
      fi
      exit 0 ;;
    *) fdie invalid_operation ;;
  esac
fi
if [ "$ACTION" = backup-control ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
  [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
  read_body 512
  case "$(form_value op)" in
    create) set -- backup-create manual ;;
    restore) [ "$(form_value confirm)" = BACKUP_RESTORE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
      BN="$(form_value name)"; printf '%s\n' "$BN" | grep -Eq '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$' || { echo '{"ok":false,"error":"invalid_backup"}'; exit 0; }
      set -- backup-restore "$BN" ;;
    delete) [ "$(form_value confirm)" = BACKUP_DELETE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
      BN="$(form_value name)"; printf '%s\n' "$BN" | grep -Eq '^vward-[0-9]{8}-[0-9]{6}(-[a-z]+)?\.tar\.gz$' || { echo '{"ok":false,"error":"invalid_backup"}'; exit 0; }
      set -- backup-delete "$BN" ;;
    delete_all) [ "$(form_value confirm)" = BACKUP_DELETE_ALL ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
      set -- backup-delete all ;;
    period) BP="$(form_value value)"; case "$BP" in off|auto|6|12|24) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
      set -- backup-period "$BP" ;;
    *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
  esac
  BOUT="$("$CONFIG_HELPER" "$@" 2>/dev/null)"; BLAST="$(printf '%s\n' "$BOUT" | tail -n 1)"
  case "$BLAST" in
    result=changed|result=unchanged) "$JQ" -cn --arg n "$(printf '%s\n' "$BOUT" | sed -n 's/^info\.name=//p')" '{ok: true, name: $n}' ;;
    error=*) E="${BLAST#error=}"; case "$E" in *[!a-z0-9_]*) E=helper_failed;; esac; printf '{"ok":false,"error":"%s"}\n' "$E" ;;
    *) echo '{"ok":false,"error":"helper_failed"}' ;;
  esac
  exit 0
fi

# agh-auth: connect VWARD to AdGuard Home's API.  The login is checked against
# AdGuard Home itself before it is kept; the password never reaches argv or a log.
if [ "$ACTION" = agh-auth ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
  ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
  console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; trap console_mutation_leave EXIT
  read_body 1024
  AGH_AUTH=${VWARD_ADS_AGH_AUTH_FILE:-/opt/etc/vward/ads-privacy-guard/agh-api.auth}
  AGH_BASE="http://${VWARD_ADGUARD_ADDRESS:-127.0.0.1}:${VWARD_ADGUARD_PORT:-3000}/control"
  case "$(form_value op)" in
    connect)
      ALOGIN="$(form_value login)"
      printf '%s\n' "$ALOGIN" | grep -Eq '^[A-Za-z0-9._@-]{1,64}$' || { echo '{"ok":false,"error":"invalid_login"}'; exit 0; }
      # Decoded password, printable ASCII only; kept in a variable, never in argv.
      APASS="$(form_decode password ascii)" || { echo '{"ok":false,"error":"invalid_password"}'; exit 0; }
      [ -n "$APASS" ] && [ "${#APASS}" -le 128 ] || { echo '{"ok":false,"error":"invalid_password"}'; exit 0; }
      # curl reads the credentials from a config on stdin: "user" with \ and " escaped.
      AESC="$(printf '%s:%s' "$ALOGIN" "$APASS" | awk 'BEGIN {b = sprintf("%c", 92); q = sprintf("%c", 34)}
        {for (i = 1; i <= length($0); i++) {c = substr($0, i, 1); printf "%s", ((c == b || c == q) ? b : "") c}}')"
      ACODE="$(printf 'user = "%s"\n' "$AESC" | "$CURL" -K - -s -o /dev/null -w '%{http_code}' --connect-timeout 3 --max-time 6 "$AGH_BASE/status" 2>/dev/null)"
      case "$ACODE" in
        200) ;;
        401|403) echo '{"ok":false,"error":"wrong_credentials"}'; exit 0 ;;
        *) echo '{"ok":false,"error":"adguard_unavailable"}'; exit 0 ;;
      esac
      umask 077; mkdir -p "$(dirname "$AGH_AUTH")" || { echo '{"ok":false,"error":"write_failed"}'; exit 0; }
      ATMP="$(mktemp "$AGH_AUTH.XXXXXX" 2>/dev/null)" || { echo '{"ok":false,"error":"write_failed"}'; exit 0; }
      printf '%s:%s\n' "$ALOGIN" "$APASS" > "$ATMP" && chmod 0600 "$ATMP" && mv -f "$ATMP" "$AGH_AUTH" || { rm -f "$ATMP"; echo '{"ok":false,"error":"write_failed"}'; exit 0; }
      printf '%s|CONSOLE_ACTION|action=agh-connect login=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$ALOGIN" >> /opt/var/log/vward/console-audit.log 2>/dev/null
      echo '{"ok":true,"connected":true}' ;;
    disconnect)
      [ "$(form_value confirm)" = AGH_DISCONNECT ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
      rm -f "$AGH_AUTH" || { echo '{"ok":false,"error":"write_failed"}'; exit 0; }
      printf '%s|CONSOLE_ACTION|action=agh-disconnect\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" >> /opt/var/log/vward/console-audit.log 2>/dev/null
      echo '{"ok":true,"connected":false}' ;;
    *) echo '{"ok":false,"error":"invalid_operation"}' ;;
  esac
  exit 0
fi

if [ "$ACTION" = ads-settings ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }; ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; trap console_mutation_leave EXIT
  read_body 3072
  ADS_KEYS="ENABLED RUN_MODE SCHEDULE_INTERVAL_MIN DYNAMIC_MIN_INTERVAL_SEC DYNAMIC_MAX_LOAD_PER_CPU_X100 DYNAMIC_MIN_MEM_AVAILABLE_KB DYNAMIC_MIN_OPT_FREE_KB DYNAMIC_MAX_CANDIDATES_PER_RUN AUTO_SOURCE_UPDATE SOURCE_UPDATE_INTERVAL_HOURS QUERY_SOURCE AUTO_RULE_SCOPE PUBLISH_MODE AUTO_PUBLISH"
  form_only $ADS_KEYS confirm || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
  set -- set; for K in $ADS_KEYS; do V="$(form_value "$K")"; [ -z "$V" ] || set -- "$@" "$K" "$V"; done
  [ "$(form_value AUTO_PUBLISH)" != 1 ] || [ "$(form_value confirm)" = ADS_AUTO_PUBLISH ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
  SETTINGSCTL=/opt/bin/vward-ads-privacy-settings.sh; [ -x "$SETTINGSCTL" ] || { echo '{"ok":false,"error":"settings_backend_missing"}'; exit 0; }
  OUT="$(ads_console_tmp ads-settings)" || { echo '{"ok":false,"error":"temporary_file_failed"}'; exit 0; }; "$SETTINGSCTL" "$@" >"$OUT" 2>&1; RC=$?; RES="$(head -c 12000 "$OUT")"; rm -f "$OUT"; "$JQ" -n --argjson ok "$([ "$RC" -eq 0 ]&&echo true||echo false)" --argjson rc "$RC" --arg output "$RES" '{ok:$ok,rc:$rc,output:$output}'; exit 0
fi

if [ "$ACTION" = ads-control ]; then
  header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }; ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }; trap console_mutation_leave EXIT
  read_body 1024
  val(){ form_value "$1"; }
  OP="$(val op)"; DOMAIN="$(val domain|tr '[:upper:]' '[:lower:]')"; SCOPE="$(val scope)"; [ -n "$SCOPE" ]||SCOPE=exact
  NATIVE_OP=false
  if [ "$OP" = filter-intent ] || { [ "$OP" = enqueue ] && [ "$(val job)" = filter-sources-update ]; }; then
    NATIVE_OP=true
    ads_native_enabled || { echo '{"ok":false,"error":"component_disabled"}'; exit 0; }
  else
    ! component_disabled ads-privacy-guard || { echo '{"ok":false,"error":"component_disabled"}'; exit 0; }
  fi
  if [ "$OP" = filter-intent ]; then
    form_only op confirm mode generation revision && printf '%s\n' "$BODY" | LC_ALL=C awk -F'&' 'NR!=1 || NF!=5 {bad=1} {for(i=1;i<=NF;i++){k=$i;sub(/=.*/,"",k);if(k=="" || seen[k]++ || $i !~ /^[A-Za-z_]+=[A-Za-z_0-9-]+$/)bad=1}} END{exit bad?1:0}' || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
    MODE="$(val mode)"; REV="$(val revision)"; GEN="$(val generation)"
    case "$MODE:$(val confirm)" in on:FILTER_INTENT_ON|off:FILTER_INTENT_OFF) ;; *) echo '{"ok":false,"error":"confirmation_required"}'; exit 0;; esac
    intent_hash() { [ "${#1}" = 64 ] && case "$1" in *[!0-9a-f]*) false;; *) true;; esac; }
    { [ "$REV" = none ] || intent_hash "$REV"; } && { { [ "$MODE" = off ] && [ "$GEN" = none ]; } || { [ "$MODE" = on ] && intent_hash "$GEN"; }; } || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
    BIN="$(ads_profile_bin)" || { echo '{"ok":false,"error":"component_unavailable"}'; exit 0; }
    if timeout -s KILL 5 "$BIN" filter-intent-set "$(ads_filter_intent_store)" "$REV" "$MODE" "$GEN" </dev/null >/dev/null 2>&1; then
      echo '{"ok":true,"effective_state":"not_admitted","write_authorized":false}'
    else
      echo '{"ok":false,"error":"intent_not_confirmed_refresh"}'
    fi
    exit 0
  fi
  case "$OP" in pause|resume|allow|block|remove-override|source-mode|source-add|source-delete|source-category|enqueue|job-run|job-cancel|agh|clients|dns-guard|route-dns) ;; *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0;; esac
  case "$OP" in
    allow|block|remove-override) ads_valid_domain "$DOMAIN" || { echo '{"ok":false,"error":"invalid_domain"}'; exit 0; }; case "$SCOPE" in exact|suffix) ;; *) echo '{"ok":false,"error":"invalid_scope"}'; exit 0 ;; esac ;;
    source-mode) SID="$(val source)"; MODE="$(val mode)"; ads_valid_source_id "$SID" || { echo '{"ok":false,"error":"invalid_source"}'; exit 0; }; case "$MODE" in off|check|active) ;; *) echo '{"ok":false,"error":"invalid_source_mode"}'; exit 0 ;; esac ;;
    source-add) SURL="$(form_decode url url)" || { echo '{"ok":false,"error":"invalid_url"}'; exit 0; }; SFMT="$(val format)"
      printf '%s\n' "$SURL" | grep -Eq '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?/[A-Za-z0-9._~/%+=&?-]*$' && [ "${#SURL}" -le 300 ] || { echo '{"ok":false,"error":"invalid_url"}'; exit 0; }
      case "$SFMT" in adblock|hosts|domains) ;; *) echo '{"ok":false,"error":"invalid_format"}'; exit 0 ;; esac ;;
    source-delete) SID="$(val source)"; case "$SID" in custom-*) ads_valid_source_id "$SID" || { echo '{"ok":false,"error":"invalid_source"}'; exit 0; } ;; *) echo '{"ok":false,"error":"invalid_source"}'; exit 0 ;; esac ;;
    source-category) SPUR="$(val category)"; SST="$(val state)"; case "$SPUR" in ''|*[!a-z-]*) echo '{"ok":false,"error":"invalid_category"}'; exit 0 ;; esac; case "$SST" in on|off) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac ;;
    agh) AGS="$(val setting)"; AGV="$(val value)"
      case "$AGS" in
        protection|filtering|safebrowsing|parental|safesearch) case "$AGV" in 0|1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
          [ "$AGS:$AGV" != protection:0 ] || [ "$(val confirm)" = AGH_PROTECTION_OFF ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
          set -- "$AGS" "$AGV" ;;
        interval) case "$AGV" in 0|1|12|24|72|168) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac; set -- interval "$AGV" ;;
        filters-refresh) set -- filters-refresh ;;
        user-rule) case "$AGV" in add|remove) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
          AGD="$(val domain | tr 'A-Z' 'a-z')"; ads_valid_domain "$AGD" || { echo '{"ok":false,"error":"invalid_domain"}'; exit 0; }
          case "$(val kind)" in block) AGR="||$AGD^" ;; allow) AGR="@@||$AGD^" ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
          set -- user-rule "$AGV" "$AGR" ;;
        filter-enable|filter-add|filter-remove)
          AGU="$(form_decode url url)" || { echo '{"ok":false,"error":"invalid_url"}'; exit 0; }
          printf '%s\n' "$AGU" | grep -Eq '^https://[A-Za-z0-9.-]+(:[0-9]{1,5})?/[A-Za-z0-9._~/%+=&?-]*$' && [ "${#AGU}" -le 300 ] || { echo '{"ok":false,"error":"invalid_url"}'; exit 0; }
          case "$AGS" in
            filter-enable) case "$AGV" in 0|1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac; set -- filter-enable "$AGU" "$AGV" ;;
            filter-add) AGN="$(val name | sed 's/+/ /g; s/%20/ /g')"
              case "$AGN" in ''|*[!A-Za-z0-9\ ._-]*) echo '{"ok":false,"error":"invalid_name"}'; exit 0 ;; esac
              set -- filter-add "$AGU" "$AGN" ;;
            filter-remove) [ "$(val confirm)" = AGH_FILTER_REMOVE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }; set -- filter-remove "$AGU" ;;
          esac ;;
        service) AGI="$(val service)"; case "$AGI" in ''|*[!a-z0-9_]*) echo '{"ok":false,"error":"invalid_service"}'; exit 0 ;; esac
          case "$AGV" in 0|1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac; set -- service "$AGI" "$AGV" ;;
        *) echo '{"ok":false,"error":"invalid_setting"}'; exit 0 ;;
      esac ;;
    clients) CLV="$(val value)"; case "$CLV" in on|off|sync) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac ;;
    job-cancel) JID="$(val id)"; case "$JID" in ''|*[!0-9-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac; [ "${#JID}" -le 40 ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; } ;;
    route-dns) RDV="$(val value)"; case "$RDV" in on|off) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac ;;
    dns-guard) DGS="$(val setting)"; DGV="$(form_decode value url | tr 'A-F' 'a-f')"
      case "$DGS" in
        enforce|bypass|chain) case "$DGV" in 0|1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac ;;
        exclude) case "$DGV" in -|[0-9a-f]*) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
          case "$DGV" in *[!0-9a-f:,-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac ;;
        *) echo '{"ok":false,"error":"invalid_setting"}'; exit 0 ;;
      esac ;;
    enqueue) JOB="$(val job)"; case "$JOB" in scan|sources-update|rules-rebuild) ;; filter-sources-update)
      form_only op job approval confirm && printf '%s\n' "$BODY" | awk -F'&' '{if(NF!=4)exit 1;for(i=1;i<=NF;i++){split($i,k,"=");if(++seen[k[1]]!=1)exit 1}}' || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
      [ "$(val confirm)" = FILTER_SOURCES_PREPARE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
      APPROVAL="$(val approval)"; case "$APPROVAL" in *[!0-9a-f]*|'') echo '{"ok":false,"error":"invalid_approval"}'; exit 0;; esac
      [ "${#APPROVAL}" -eq 64 ] && [ "$APPROVAL" = "$(ads_profile_offer | "$JQ" -r '.approval // empty')" ] || { echo '{"ok":false,"error":"offer_changed"}'; exit 0; } ;;
      publish) [ "$(val confirm)" = ADS_PUBLISH ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; } ;; probe) ads_valid_domain "$DOMAIN" || { echo '{"ok":false,"error":"invalid_domain"}'; exit 0; } ;; *) echo '{"ok":false,"error":"invalid_job"}'; exit 0 ;; esac ;;
  esac
  RC=0; OUT="$(ads_console_tmp ads-control)" || { echo '{"ok":false,"error":"temporary_file_failed"}'; exit 0; }
  case "$OP" in
    pause|resume) /opt/bin/vward-ads-privacy-control.sh "$OP" >"$OUT" 2>&1||RC=$? ;;
    allow|block|remove-override) C="$OP"; [ "$OP" = remove-override ]&&C=remove; /opt/bin/vward-ads-privacy-control.sh "$C" "$DOMAIN" "$SCOPE" >"$OUT" 2>&1||RC=$? ;;
    source-mode) /opt/bin/vward-ads-privacy-source-control.sh set "$SID" "$MODE" >"$OUT" 2>&1||RC=$? ;;
    source-add) /opt/bin/vward-ads-privacy-source-control.sh add "$SURL" "$SFMT" >"$OUT" 2>&1||RC=$? ;;
    source-delete) /opt/bin/vward-ads-privacy-source-control.sh delete "$SID" >"$OUT" 2>&1||RC=$? ;;
    source-category) /opt/bin/vward-ads-privacy-source-control.sh category "$SPUR" "$SST" >"$OUT" 2>&1||RC=$? ;;
    # The queue is worked at once, in the background (owner 08.11: by the event, not by the
    # scheduler's next round, which runs every 5 minutes now).
    enqueue) case "$JOB" in filter-sources-update) DOMAIN=$APPROVAL;; probe) :;; *) DOMAIN="";; esac; "${VWARD_ADS_JOB_BIN:-/opt/bin/vward-ads-privacy-job.sh}" enqueue "$JOB" "$DOMAIN" >"$OUT" 2>&1||RC=$?
        [ "$RC" != 0 ] || {
          if [ "$NATIVE_OP" = true ]; then
            ( "${VWARD_ADS_JOB_BIN:-/opt/bin/vward-ads-privacy-job.sh}" drain-native </dev/null >/dev/null 2>&1 & )
          else
            ( "${VWARD_ADS_JOB_BIN:-/opt/bin/vward-ads-privacy-job.sh}" drain </dev/null >/dev/null 2>&1 & )
          fi
        } ;;
    # «Выполнить очередь»: the queue now, detached (a scan takes minutes); the page follows it.
    job-run) ( "${VWARD_ADS_JOB_BIN:-/opt/bin/vward-ads-privacy-job.sh}" drain </dev/null >/dev/null 2>&1 & ) ; echo "JOB=DRAIN_STARTED" > "$OUT" ;;
    job-cancel) "${VWARD_ADS_JOB_BIN:-/opt/bin/vward-ads-privacy-job.sh}" cancel "$JID" >"$OUT" 2>&1||RC=$? ;;
    agh) "${VWARD_ADS_CONTROL_BIN:-/opt/bin/vward-ads-privacy-control.sh}" agh "$@" >"$OUT" 2>&1||RC=$? ;;
    clients) "${VWARD_ADS_CLIENTS_BIN:-/opt/bin/vward-ads-privacy-clients.sh}" "$CLV" >"$OUT" 2>&1||RC=$? ;;
    route-dns) "${VWARD_ADS_ROUTE_DNS_BIN:-/opt/bin/vward-ads-privacy-route-dns.sh}" "$RDV" >"$OUT" 2>&1||RC=$? ;;
    dns-guard) "${VWARD_ADS_DNS_GUARD_BIN:-/opt/bin/vward-ads-privacy-dns-guard.sh}" set "$DGS" "$DGV" >"$OUT" 2>&1||RC=$? ;;
  esac
  RES="$(head -c 12000 "$OUT" 2>/dev/null)"; rm -f "$OUT"; printf '%s|ADS_CONTROL|op=%s rc=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$OP" "$RC" >>/opt/var/log/vward/console-audit.log; "$JQ" -n --argjson ok "$([ "$RC" -eq 0 ]&&echo true||echo false)" --argjson rc "$RC" --arg result "$RES" '{ok:$ok,rc:$rc,result:$result}'; exit 0
fi

if [ "$ACTION" = "security-data" ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }
    CONSOLE_RUNTIME_CONFIG=${VWARD_CONSOLE_RUNTIME_CONFIG:-/opt/var/run/vward/console-lighttpd.conf}
    LISTENER_ADDRESS=
    LISTENER_PORT=
    LISTENER_SCOPE=unknown
    LISTENER_WILDCARD=null
    SOCKET_STATE=unknown
    CONFIG_TEST=unknown
    MOD_SETENV=unknown

    if [ -r "$CONSOLE_RUNTIME_CONFIG" ]; then
        LISTENER_ADDRESS=$(awk -F'"' '/^[[:space:]]*server\.bind[[:space:]]*=/{print $2; exit}' "$CONSOLE_RUNTIME_CONFIG")
        LISTENER_PORT=$(awk -F= '/^[[:space:]]*server\.port[[:space:]]*=/{gsub(/[[:space:]]/,"",$2); print $2; exit}' "$CONSOLE_RUNTIME_CONFIG")
        case "$LISTENER_ADDRESS" in
            0.0.0.0|::|'') LISTENER_SCOPE=all; LISTENER_WILDCARD=true ;;
            "$VWARD_LAN_ADDRESS") LISTENER_SCOPE=lan; LISTENER_WILDCARD=false ;;
            *) LISTENER_SCOPE=custom; LISTENER_WILDCARD=false ;;
        esac
        grep -q '"mod_setenv"' "$CONSOLE_RUNTIME_CONFIG" && MOD_SETENV=enabled || MOD_SETENV=disabled
        if [ -x /opt/sbin/lighttpd ]; then
            /opt/sbin/lighttpd -tt -f "$CONSOLE_RUNTIME_CONFIG" >/dev/null 2>&1 && CONFIG_TEST=pass || CONFIG_TEST=fail
        fi
    fi

    if [ -n "$LISTENER_PORT" ]; then
        if command -v ss >/dev/null 2>&1; then
            ss -ltn 2>/dev/null | awk -v p=":$LISTENER_PORT" 'NR>1 && index($4,p)==length($4)-length(p)+1{found=1} END{exit !found}' && SOCKET_STATE=listening || SOCKET_STATE=not_listening
        elif command -v netstat >/dev/null 2>&1; then
            netstat -ltn 2>/dev/null | awk -v p=":$LISTENER_PORT" 'NR>2 && index($4,p)==length($4)-length(p)+1{found=1} END{exit !found}' && SOCKET_STATE=listening || SOCKET_STATE=not_listening
        fi
    fi

    "$JQ" -n \
      --argjson ready "$PROFILE_READY" \
      --arg lan_address "${VWARD_LAN_ADDRESS:-}" \
      --arg lan_subnet "${VWARD_LAN_SUBNET:-}" \
      --arg dns_server "${VWARD_DNS_SERVER:-}" \
      --arg wan_device "${VWARD_WAN_DEVICE:-}" \
      --arg wan_interface "${VWARD_WAN_INTERFACE:-}" \
      --arg tunnel_device "${VWARD_TUNNEL_DEVICE:-}" \
      --arg tunnel_interface "${VWARD_TUNNEL_INTERFACE:-}" \
      --arg policy_group "${VWARD_POLICY_GROUP:-}" \
      --arg console_port "${VWARD_CONSOLE_PORT:-}" \
      --arg adguard_address "${VWARD_ADGUARD_ADDRESS:-}" \
      --arg adguard_port "${VWARD_ADGUARD_PORT:-}" \
      --arg listener_address "$LISTENER_ADDRESS" \
      --arg listener_port "$LISTENER_PORT" \
      --arg listener_scope "$LISTENER_SCOPE" \
      --argjson listener_wildcard "$LISTENER_WILDCARD" \
      --arg socket_state "$SOCKET_STATE" \
      --arg config_test "$CONFIG_TEST" \
      --arg mod_setenv "$MOD_SETENV" \
      --argjson authentication "$([ "$AUTH_ENABLED" = 1 ] && echo true || echo false)" \
      '{ok:true,profile_ready:$ready,listener:{scope:$listener_scope,address:$listener_address,port:$listener_port,wildcard:$listener_wildcard,socket_state:$socket_state,source:"generated_config"},profile:{lan_address:$lan_address,lan_subnet:$lan_subnet,dns_server:$dns_server,wan_device:$wan_device,wan_interface:$wan_interface,tunnel_device:$tunnel_device,tunnel_interface:$tunnel_interface,policy_group:$policy_group,console_port:$console_port,adguard_address:$adguard_address,adguard_port:$adguard_port},external_services:{adguard:{address:$adguard_address,port:$adguard_port}},server:{config_test:$config_test,mod_setenv:$mod_setenv},api:{mutation_guard:true,cors:false,directory_listing:false,authentication:$authentication}}'
    exit 0
fi

if [ "$ACTION" = "settings" ]; then
    header_json

    [ "${REQUEST_METHOD:-GET}" = POST ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }
    ! updater_mutation_busy || {
        echo '{"ok":false,"error":"updater_busy"}'
        exit 0
    }
    console_mutation_enter || {
        echo '{"ok":false,"error":"updater_busy"}'
        exit 0
    }
    trap console_mutation_leave EXIT

    read_body 256
    form_only auto_apply auto_critical auto_important auto_routine || {
        echo '{"ok":false,"error":"unknown_parameter"}'
        exit 0
    }

    AUTO_APPLY=$(form_value auto_apply)
    AUTO_CRITICAL=$(form_value auto_critical)
    AUTO_IMPORTANT=$(form_value auto_important)
    AUTO_ROUTINE=$(form_value auto_routine)
    for FLAG in "$AUTO_APPLY" "$AUTO_CRITICAL" "$AUTO_IMPORTANT" "$AUTO_ROUTINE"; do
        case "$FLAG" in 0|1) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
    done

    CONFIG=/opt/etc/vward/update.conf
    [ -r "$CONFIG" ] && [ -w "$CONFIG" ] || {
        echo '{"ok":false,"error":"config_unavailable"}'
        exit 0
    }
    STAMP=$(date '+%Y%m%d-%H%M%S')
    BACKUP=/opt/var/backups/vward/update.conf.console-$STAMP
    mkdir -p /opt/var/backups/vward || {
        echo '{"ok":false,"error":"backup_failed"}'
        exit 0
    }
    cp -p "$CONFIG" "$BACKUP" || {
        echo '{"ok":false,"error":"backup_failed"}'
        exit 0
    }
    TMP=$CONFIG.new.$$
    sed \
        -e "s/^auto_apply=.*/auto_apply=$AUTO_APPLY/" \
        -e "s/^auto_critical=.*/auto_critical=$AUTO_CRITICAL/" \
        -e "s/^auto_important=.*/auto_important=$AUTO_IMPORTANT/" \
        -e "s/^auto_routine=.*/auto_routine=$AUTO_ROUTINE/" \
        "$CONFIG" > "$TMP" && chmod 0600 "$TMP" && mv "$TMP" "$CONFIG" || {
            cp -p "$BACKUP" "$CONFIG" 2>/dev/null
            rm -f "$TMP"
            echo '{"ok":false,"error":"write_failed"}'
            exit 0
        }
    grep -q "^auto_apply=$AUTO_APPLY$" "$CONFIG" &&
    grep -q "^auto_critical=$AUTO_CRITICAL$" "$CONFIG" &&
    grep -q "^auto_important=$AUTO_IMPORTANT$" "$CONFIG" &&
    grep -q "^auto_routine=$AUTO_ROUTINE$" "$CONFIG" || {
        cp -p "$BACKUP" "$CONFIG" 2>/dev/null
        echo '{"ok":false,"error":"verification_failed"}'
        exit 0
    }
    printf '%s|CONSOLE_SETTINGS|auto_apply=%s critical=%s important=%s routine=%s\n' \
        "$(date '+%Y-%m-%dT%H:%M:%S%z')" "$AUTO_APPLY" "$AUTO_CRITICAL" "$AUTO_IMPORTANT" "$AUTO_ROUTINE" \
        >> /opt/var/log/vward/console-audit.log
    echo '{"ok":true,"result":"saved","verified":true,"backup_created":true,"requires_restart":false}'
    exit 0
fi

if [ "$ACTION" = "route-data" ]; then
    header_json

    [ "${REQUEST_METHOD:-GET}" = GET ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }

    HINT_CATALOG=/opt/etc/vward/route-engine/hints-catalog.tsv
    ADAPTIVE_PERSIST=/opt/var/lib/vward/route-engine/adaptive-persist.txt
    IP_INDEX=/opt/var/lib/vward/policy-sync/catalog.index
    IP_ACTIVE=/opt/var/lib/vward/policy-sync/active.categories
    IP_OWNED=/opt/var/lib/vward/policy-sync/owned.dynamic.routes
    IP_ITDOG=/opt/var/lib/vward/policy-sync/source-catalog/itdog
    IP_LOYAL=/opt/var/lib/vward/policy-sync/source-catalog/loyalsoldier

    DOMAIN_ROWS=0
    DOMAIN_UNIQUE=0
    DOMAIN_CATEGORIES=0
    DOMAIN_ITDOG=0
    DOMAIN_V2FLY=0

    # The catalog holds tens of thousands of rows: its counts are kept until it changes.
    HSTATS_CACHE="$NDM_CACHE_DIR/hint-stats"
    if [ -r "$HINT_CATALOG" ] && [ -s "$HSTATS_CACHE" ] && [ ! "$HINT_CATALOG" -nt "$HSTATS_CACHE" ]; then
        IFS='|' read -r DOMAIN_ROWS DOMAIN_UNIQUE DOMAIN_CATEGORIES DOMAIN_ITDOG DOMAIN_V2FLY < "$HSTATS_CACHE"
    elif [ -r "$HINT_CATALOG" ]; then
        HSTATS="$(awk -F'|' '
            NF>=3 {
                rows++
                domains[$1]=1
                categories[$3]=1
                sources[$2]++
            }
            END {
                dc=0; cc=0
                for (x in domains) dc++
                for (x in categories) cc++
                printf "%d|%d|%d|%d|%d", rows+0,dc+0,cc+0,sources["itdog"]+0,sources["v2fly"]+0
            }
        ' "$HINT_CATALOG" 2>/dev/null)"
        IFS='|' read -r DOMAIN_ROWS DOMAIN_UNIQUE DOMAIN_CATEGORIES DOMAIN_ITDOG DOMAIN_V2FLY <<EOF_HSTATS
$HSTATS
EOF_HSTATS
        [ -z "$HSTATS" ] || (umask 077; mkdir -p "$NDM_CACHE_DIR" && printf '%s\n' "$HSTATS" > "$HSTATS_CACHE.$$" && mv -f "$HSTATS_CACHE.$$" "$HSTATS_CACHE") 2>/dev/null
    fi
    case "$DOMAIN_ROWS$DOMAIN_UNIQUE$DOMAIN_CATEGORIES$DOMAIN_ITDOG$DOMAIN_V2FLY" in
        *[!0-9]*|'') DOMAIN_ROWS=0 DOMAIN_UNIQUE=0 DOMAIN_CATEGORIES=0 DOMAIN_ITDOG=0 DOMAIN_V2FLY=0 ;;
    esac
    for v in "$DOMAIN_ROWS" "$DOMAIN_UNIQUE" "$DOMAIN_CATEGORIES" "$DOMAIN_ITDOG" "$DOMAIN_V2FLY"; do
        [ -n "$v" ] || { DOMAIN_ROWS=0 DOMAIN_UNIQUE=0 DOMAIN_CATEGORIES=0 DOMAIN_ITDOG=0 DOMAIN_V2FLY=0; break; }
    done

    # Autopick on Go keeps its names in owned.json, not in the shell engine's file (the Panel
    # showed «0 доменов» with 60 in the group, owner 12.11.2026): that list first.
    CORE_OWNED=${VWARD_CORE_OWNED:-/opt/var/lib/vward/core-adaptive/owned.json}
    ADAPTIVE_COUNT= ADAPTIVE_RECENT= ADAPTIVE_NAMES=
    if [ -r "$CORE_OWNED" ]; then
        ADAPTIVE_COUNT="$("$JQ" -r '.names // {} | length' "$CORE_OWNED" 2>/dev/null)"
        ADAPTIVE_RECENT="$("$JQ" -c '[.names // {} | to_entries | sort_by(.value.added) | .[-20:][] | .key]' "$CORE_OWNED" 2>/dev/null)"
        # Each name with when it came and its direct checks (the autopick page, fix.38).
        ADAPTIVE_NAMES="$("$JQ" -c '[.names // {} | to_entries | sort_by(.value.added) | reverse | .[:500][] |
            ({d: .key, added: (.value.added // ""), streak: (.value.streak // 0), checked: (.value.checked // "")} +
             # fix.39: why it did not open directly, checks failed through the VPN too, the marks of the core.
             ((.value | {why, vpn_fail, cdn, ad}) | with_entries(select(.value != null and .value != "" and .value != 0))))]' "$CORE_OWNED" 2>/dev/null)"
    fi
    [ -n "${ADAPTIVE_NAMES:-}" ] || ADAPTIVE_NAMES='[]'
    case "$ADAPTIVE_COUNT" in ''|*[!0-9]*) ADAPTIVE_COUNT="$(wc -l 2>/dev/null < "$ADAPTIVE_PERSIST")" ADAPTIVE_RECENT= ;; esac
    [ -n "$ADAPTIVE_COUNT" ] || ADAPTIVE_COUNT=0
    [ -n "$ADAPTIVE_RECENT" ] || ADAPTIVE_RECENT="$(
        if [ -r "$ADAPTIVE_PERSIST" ]; then
            tail -n 20 "$ADAPTIVE_PERSIST" 2>/dev/null |
            "$JQ" -Rsc 'split("\n") | map(select(length>0))'
        else
            echo '[]'
        fi
    )"

    IP_CATEGORIES=0
    IP_CIDR_TOTAL=0
    if [ -r "$IP_INDEX" ]; then
        ISTATS="$(awk -F'|' 'NF>=2 {c++; n+=$2} END {printf "%d|%d",c+0,n+0}' "$IP_INDEX" 2>/dev/null)"
        IFS='|' read -r IP_CATEGORIES IP_CIDR_TOTAL <<EOF_ISTATS
$ISTATS
EOF_ISTATS
        [ -n "$IP_CATEGORIES" ] || IP_CATEGORIES=0
        [ -n "$IP_CIDR_TOTAL" ] || IP_CIDR_TOTAL=0
    fi

    ACTIVE_COUNT="$(wc -l 2>/dev/null < "$IP_ACTIVE")"
    MANAGED_ROUTES="$(wc -l 2>/dev/null < "$IP_OWNED")"
    [ -n "$ACTIVE_COUNT" ] || ACTIVE_COUNT=0
    [ -n "$MANAGED_ROUTES" ] || MANAGED_ROUTES=0

    ACTIVE_CATEGORIES="$(
        if [ -r "$IP_ACTIVE" ]; then
            head -n 40 "$IP_ACTIVE" 2>/dev/null |
            "$JQ" -Rsc 'split("\n") | map(select(length>0))'
        else
            echo '[]'
        fi
    )"

    # Categories left off because they would take a Smart DNS domain into the tunnel.
    SD_HELD_JSON="$(awk -F'|' 'NF == 2 && $1 ~ /^[a-z0-9][a-z0-9._-]*$/ && $2 ~ /^[a-z0-9.-]+$/ {print $1 "\t" $2}' "${IP_ACTIVE%/*}/smartdns.categories" 2>/dev/null | head -n 40 |
        "$JQ" -Rn '[inputs | split("\t") | {category: .[0], domain: .[1]}]' 2>/dev/null)"
    [ -n "$SD_HELD_JSON" ] || SD_HELD_JSON='[]'
    IP_INDEX_JSON="$(awk -F'|' 'NF>=2 && $1 ~ /^[a-z0-9][a-z0-9._-]*$/ {print $1 "\t" $2}' "$IP_INDEX" 2>/dev/null | head -n 300 | "$JQ" -Rn '[inputs | split("\t") | {name: .[0], cidr: (.[1] | tonumber? // 0)}]')"
    [ -n "$IP_INDEX_JSON" ] || IP_INDEX_JSON='[]'
    SERVICES_JSON="$(awk -F'|' 'NF>=3 && $1 !~ /^[[:space:]]*#/ && $2 ~ /^[A-Za-z0-9.-]+$/ {print $1 "\t" $2}' /opt/etc/vward/route-engine/services.conf 2>/dev/null | head -n 50 |
        while IFS="$(printf '\t')" read -r SNAME SHOST; do
            kv_file "/opt/var/lib/vward/route-tools/$SHOST.state" FAILS=SF OKS=SO
            printf '%s\t%s\t%s\t%s\n' "$SNAME" "$SHOST" "${SF:-}" "${SO:-}"
        done | "$JQ" -Rn '[inputs | split("\t") | {name: .[0], host: .[1], fails: (.[2] | tonumber? // null), oks: (.[3] | tonumber? // null)}]')"
    [ -n "$SERVICES_JSON" ] || SERVICES_JSON='[]'
    ITDOG_IP_CATEGORIES="$(find "$IP_ITDOG" -type f -name '*.cidr' 2>/dev/null | wc -l)"
    LOYAL_IP_CATEGORIES="$(find "$IP_LOYAL" -type f -name '*.cidr' 2>/dev/null | wc -l)"
    [ -n "$ITDOG_IP_CATEGORIES" ] || ITDOG_IP_CATEGORIES=0
    [ -n "$LOYAL_IP_CATEGORIES" ] || LOYAL_IP_CATEGORIES=0

    HINT_LAST="$(tail -n 1 /opt/var/log/vward-route-hints.log 2>/dev/null)"
    IP_LAST="$(tail -n 1 /opt/var/log/vward-policy-sync-sync.log 2>/dev/null)"
    MEDIA_DNS_STATE=${VWARD_DNS_PILOT_STATE:-/opt/var/lib/vward/dns-pilot}
    MEDIA_DNS_HELPER=${VWARD_DNS_MEDIA_BIN:-/opt/bin/vward-dns-media.sh}
    MEDIA_DNS=off
    if [ -e "$MEDIA_DNS_STATE/media-owned" ] || [ -L "$MEDIA_DNS_STATE/media-owned" ] ||
       [ -e "$MEDIA_DNS_STATE/media-enabled" ] || [ -L "$MEDIA_DNS_STATE/media-enabled" ]; then
        MEDIA_DNS_RESULT="$("$MEDIA_DNS_HELPER" media-status 2>/dev/null)"
        case "$MEDIA_DNS_RESULT" in
            state=ready|state=preserved|state=migration_required|state=waiting_vpn|state=waiting_doh|state=policy_blocked|state=recovering|state=recovery_required|state=route_unverified|state=snapshot_changed|state=resolver_unavailable)
                MEDIA_DNS=${MEDIA_DNS_RESULT#state=} ;;
            *) MEDIA_DNS=unverified ;;
        esac
    fi
    AUTO_DNS=unverified
    AUTO_DNS_RESULT="$("$MEDIA_DNS_HELPER" auto-status 2>/dev/null)"
    case "$AUTO_DNS_RESULT" in
        state=off|state=idle|state=ready|state=preserved|state=migration_required|state=waiting_vpn|state=waiting_doh|state=policy_blocked|state=recovering|state=recovery_required|state=route_unverified|state=snapshot_changed|state=resolver_unavailable)
            AUTO_DNS=${AUTO_DNS_RESULT#state=} ;;
    esac
    ROUTE_CORE_INIT=${VWARD_ROUTE_INIT:-${VWARD_ROOT_PREFIX:-}/opt/etc/init.d/S91vward-route-engine}
    ROUTE_CORE_INSTALLED=unknown ROUTE_CORE_RUNNING=unknown ROUTE_CORE_DELIVERY=none
    if [ -x "$ROUTE_CORE_INIT" ]; then
        CORE_RESULT="$("$ROUTE_CORE_INIT" core-status 2>/dev/null)"
        while IFS='=' read -r CORE_KEY CORE_VALUE; do
            case "$CORE_KEY=$CORE_VALUE" in
                installed=current|installed=outdated|installed=missing) ROUTE_CORE_INSTALLED=$CORE_VALUE ;;
                running=current|running=outdated|running=not_running) ROUTE_CORE_RUNNING=$CORE_VALUE ;;
                delivery=none|delivery=staged_unverified|delivery=activated) ROUTE_CORE_DELIVERY=$CORE_VALUE ;;
            esac
        done <<EOF
$CORE_RESULT
EOF
    fi

    "$JQ" -n \
      --arg ts "$(date '+%Y-%m-%dT%H:%M:%S%z')" \
      --arg hint_last "$HINT_LAST" \
      --arg ip_last "$IP_LAST" \
      --arg media_dns "$MEDIA_DNS" \
      --arg auto_dns "$AUTO_DNS" \
      --arg core_installed "$ROUTE_CORE_INSTALLED" \
      --arg core_running "$ROUTE_CORE_RUNNING" \
      --arg core_delivery "$ROUTE_CORE_DELIVERY" \
      --argjson domain_rows "$DOMAIN_ROWS" \
      --argjson domain_unique "$DOMAIN_UNIQUE" \
      --argjson domain_categories "$DOMAIN_CATEGORIES" \
      --argjson domain_itdog "$DOMAIN_ITDOG" \
      --argjson domain_v2fly "$DOMAIN_V2FLY" \
      --argjson adaptive_count "$ADAPTIVE_COUNT" \
      --argjson adaptive_recent "$ADAPTIVE_RECENT" \
      --argjson adaptive_names "$ADAPTIVE_NAMES" \
      --argjson ip_categories "$IP_CATEGORIES" \
      --argjson ip_cidr_total "$IP_CIDR_TOTAL" \
      --argjson active_count "$ACTIVE_COUNT" \
      --argjson managed_routes "$MANAGED_ROUTES" \
      --argjson active_categories "$ACTIVE_CATEGORIES" \
      --argjson itdog_ip_categories "$ITDOG_IP_CATEGORIES" \
      --argjson loyal_ip_categories "$LOYAL_IP_CATEGORIES" \
      --argjson ip_index "$IP_INDEX_JSON" --argjson smartdns_held "$SD_HELD_JSON" --argjson services "$SERVICES_JSON" \
      --argjson route_sources "$(awk -F'|' 'NF >= 4 && $1 ~ /^[a-z0-9-]+$/ {print}' "${VWARD_ROUTE_SOURCES_STATUS:-/opt/var/lib/vward/route-sources.status}" 2>/dev/null |
          "$JQ" -Rn '[inputs | split("|") | (.[1] | tonumber? // 0) as $ts |
            {id: .[0], ts: $ts, ok: (.[2] == "ok"), count: (.[3] | tonumber? // 0),
             status: (if .[2] == "fail" then "fail" elif .[2] == "ok" then (if .[6] == "unchanged" then "unchanged" else "ok" end) else "unknown" end),
             last_success: ((.[4] | tonumber?) // (if .[2] == "ok" and $ts > 0 then $ts else null end)),
             copy: (if .[5] == "catalog" or .[5] == "retained" or .[5] == "missing" then .[5] else null end)}]' 2>/dev/null || echo '[]')" \
      '{
        ok:true,
        ts:$ts,
        domains:{
            rows:$domain_rows,
            unique:$domain_unique,
            categories:$domain_categories,
            sources:{itdog:$domain_itdog,v2fly:$domain_v2fly},
            last_update:$hint_last
        },
        adaptive:{count:$adaptive_count,recent:$adaptive_recent,names:$adaptive_names},
        media_dns:{state:$media_dns},
        auto_dns:{state:$auto_dns},
        core:{installed:$core_installed,running:$core_running,delivery:$core_delivery},
        ip:{
            categories:$ip_categories,
            cidr_total:$ip_cidr_total,
            active_count:$active_count,
            managed_routes:$managed_routes,
            source_categories:{itdog:$itdog_ip_categories,loyalsoldier:$loyal_ip_categories},
            active:$active_categories,
            smartdns_held:$smartdns_held,
            index:$ip_index,
            last_sync:$ip_last
        },
        services:$services,
        sources:$route_sources
      }'
    exit 0
fi


if [ "$ACTION" = "diagnostics" ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }

    diag_status()
    {
        if "$@" >/dev/null 2>&1; then echo PASS; else echo FAIL; fi
    }

    OPT_STATUS="$(diag_status df -Pk /opt)"
    JQ_STATUS="$(diag_status command -v "$JQ")"
    # A real HTTPS request, not only a start: Entware's OpenSSL 3.5.5 lets curl start and then
    # crashes on the first TLS handshake on some routers («Illegal instruction», a Viva).
    CURL_RC=0
    CURL_HTTP=$(vward_curl_strict "$CURL" 1 --http1.1 -s -o /dev/null --connect-timeout 4 --max-time 8 \
        -w '%{http_code}' https://1.1.1.1/cdn-cgi/trace 2>/dev/null) || CURL_RC=$?
    CURL_STATUS=WARN
    case "$CURL_RC:$CURL_HTTP" in
        0:200) CURL_STATUS=PASS CURL_DETAIL="HTTPS-запрос выполнен" ;;
        125:*) CURL_DETAIL="Проверка HTTPS отложена: действует защита curl или другая проверка ещё идёт" ;;
        126:*|127:*) CURL_STATUS=FAIL CURL_DETAIL="Не удалось запустить проверку curl" ;;
        132:*|134:*|135:*|136:*|138:*|139:*) CURL_DETAIL="curl аварийно завершился (код $CURL_RC); новые HTTPS-пробы временно приостановлены" ;;
        *) CURL_DETAIL="HTTPS не подтверждён: код curl $CURL_RC, HTTP ${CURL_HTTP:-000}" ;;
    esac
    # Entware starts at boot only through rc.unslung: a stub there leaves the router after the
    # next reboot without VWARD, SSH and AdGuard Home (seen on a router).
    BOOT_STATUS=FAIL
    RC_UNSLUNG=${VWARD_RC_UNSLUNG:-/opt/etc/init.d/rc.unslung}
    if grep -q '/opt/etc/init.d' "$RC_UNSLUNG" 2>/dev/null && ! grep -q 'STARTUP DISABLED' "$RC_UNSLUNG" 2>/dev/null; then BOOT_STATUS=PASS; fi
    # The route engine's DNS capture: VWARD's own program, or a tcpdump that starts.
    # tcpdump --version is waited for 3 s at most (as the route engine's starter does): a
    # tcpdump that hangs must not hold the whole answer; still running then = it started.
    TCPDUMP_STATUS=FAIL
    if [ -x "${VWARD_DNSCAP_BIN:-/opt/share/vward/dnscap/vward-dnscap}" ]; then
        TCPDUMP_STATUS=PASS
    elif command -v tcpdump >/dev/null 2>&1; then
        tcpdump --version </dev/null >/dev/null 2>&1 &
        TD_PID=$! TD_N=0
        while kill -0 "$TD_PID" 2>/dev/null && [ "$TD_N" -lt 3 ]; do sleep 1; TD_N=$((TD_N + 1)); done
        if kill -0 "$TD_PID" 2>/dev/null; then
            kill "$TD_PID" 2>/dev/null; wait "$TD_PID" 2>/dev/null; TCPDUMP_STATUS=PASS
        elif wait "$TD_PID"; then
            TCPDUMP_STATUS=PASS
        fi
    fi
    LIGHTTPD_STATUS="$(diag_status command -v lighttpd)"
    CROND_STATUS=FAIL
    SUPERVISOR_STATUS=FAIL
    ADGUARD_STATUS=FAIL
    ADAPTIVE_STATUS=FAIL
    # diag_running REGEX: a process whose command line matches (one grep over /proc; «[v]ward»
    # does not match grep's own line). Not through ps: the Panel's ps did not show running VWARD
    # scripts (a Viva, 2026-10-11: «Агент компонентов FAIL» with the agent running). The NULs
    # between the arguments become new lines first: the router's BusyBox grep stops at the first
    # NUL and never saw a script after «/bin/sh» (11.11.2026).
    diag_running() { cat /proc/[0-9]*/cmdline 2>/dev/null | tr '\000' '\n' | grep -qs -- "$1"; }
    diag_running '[c]rond' && CROND_STATUS=PASS
    diag_running '[v]ward-cron-supervisor[.]sh' && SUPERVISOR_STATUS=PASS
    diag_running '[A]dGuardHome' && ADGUARD_STATUS=PASS
    # AdGuard Home is optional (owner 12.11.2026): not installed is not a failure, the row is left out.
    ADGUARD_HAVE=0
    for AGH_D in ${VWARD_AGH_BIN_DIRS:-/opt/sbin /opt/bin}; do
        [ ! -f "$AGH_D/AdGuardHome" ] || [ ! -x "$AGH_D/AdGuardHome" ] || ADGUARD_HAVE=1
    done
    # Autopodbor is the routing core («vward-core adaptive», owner 11.11.2026) or the shell engine.
    diag_running '[v]ward-route-engine[.]sh' && ADAPTIVE_STATUS=PASS
    diag_running '[v]ward-core.adaptive' && ADAPTIVE_STATUS=PASS

    UPDATE_STATUS=FAIL
    [ -x /opt/share/vward/updater/current/vward-update.sh ] && UPDATE_STATUS=PASS
    CONFIG_STATUS=FAIL
    [ -r /opt/etc/vward/update.conf ] && CONFIG_STATUS=PASS
    CGI_STATUS=PASS

    # DNS chain, asked for real: one query to AdGuard Home on its port and one to the router
    # (port 53, what the devices ask). Started now, read after the slow Keenetic requests below.
    DQ_DIR="$(umask 077; mktemp -d /tmp/vward-console-dnsq.XXXXXX 2>/dev/null)"
    DQ_HOST="${VWARD_DNS_PROBE_HOST:-example.com}" DQ_LAN="${VWARD_LAN_ADDRESS:-127.0.0.1}" DQ_PIDS=""
    DQ_AGH_PORT=""
    if [ "$ADGUARD_HAVE" = 1 ]; then
        DQ_AGH_PORT="$(awk '/^[^ #]/ {d = ($1 == "dns:")} d && $1 == "port:" {print $2; exit}' "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" 2>/dev/null)"
    fi
    case "$DQ_AGH_PORT" in ''|*[!0-9]*|53) DQ_AGH_PORT="" ;; esac
    if [ -n "$DQ_DIR" ]; then
        "${VWARD_NSLOOKUP:-nslookup}" "$DQ_HOST" "$DQ_LAN" > "$DQ_DIR/router" 2>&1 </dev/null & DQ_PIDS="$!"
        [ -z "$DQ_AGH_PORT" ] || { "${VWARD_NSLOOKUP:-nslookup}" "$DQ_HOST" "$DQ_LAN:$DQ_AGH_PORT" > "$DQ_DIR/agh" 2>&1 </dev/null & DQ_PIDS="$DQ_PIDS $!"; }
    fi
    # dq_answered NAME: that query got an address (BusyBox and glibc nslookup alike).
    dq_answered() { [ -n "$DQ_DIR" ] && awk '/^Name:/ {f = 1} f && /^Address/ {n++} END {exit !n}' "$DQ_DIR/$1" 2>/dev/null; }

    # Keenetic answers slowly while busy: 3 s gave an empty answer, read as «туннелей нет» and
    # no internet (a Viva, 2026-10-11). An empty answer is said as such.
    WAN_JSON="$(fetch_json "$VWARD_RCI_BASE/show/internet/status" 8)"
    WAN_STATUS="$(printf '%s\n' "$WAN_JSON" | "$JQ" -r 'if . == {} then "UNKNOWN" elif (.internet // .connected // false) == true then "PASS" else "WARN" end' 2>/dev/null)"
    case "$WAN_STATUS" in PASS|WARN) ;; *) WAN_STATUS=UNKNOWN ;; esac

    IF_JSON="$(fetch_json "$VWARD_RCI_BASE/show/interface" 8)"
    WG_COUNT="$(printf '%s\n' "$IF_JSON" | "$JQ" -r --arg types "${VWARD_VPN_TYPES:-wireguard openvpn sstp pptp l2tp ike ipsec proxy opkgtun}" --arg wan "${VWARD_WAN_INTERFACE:-}" '
        ($types | split(" ")) as $vpn |
        [to_entries[] | select((.value | type) == "object" and .key != $wan and (((.value.type // "") | tostring | ascii_downcase) as $t | $vpn | index($t)))] | length' 2>/dev/null)"
    case "$WG_COUNT" in ''|*[!0-9]*) WG_COUNT=0 ;; esac
    # Each tunnel on its own: switched on but not connected is named (a count alone said «Норма»
    # with one of two tunnels dead).
    WG_DOWN="$(printf '%s\n' "$IF_JSON" | "$JQ" -r --arg types "${VWARD_VPN_TYPES:-wireguard openvpn sstp pptp l2tp ike ipsec proxy opkgtun}" --arg wan "${VWARD_WAN_INTERFACE:-}" '
        ($types | split(" ")) as $vpn |
        [to_entries[] | select((.value | type) == "object" and .key != $wan and (((.value.type // "") | tostring | ascii_downcase) as $t | $vpn | index($t))) |
         select((if ((.value.summary.layer.conf // "") | tostring) == "disabled" then "down" else ((.value.state // "") | tostring) end) != "down") |
         select(((.value.connected // "") | tostring | ascii_downcase) as $c | ["yes", "true", "1"] | index($c) | not) |
         (.value.description // "" | if . == "" then null else . end) // .key] | join(", ")' 2>/dev/null)"
    WG_OFF="$(printf '%s\n' "$IF_JSON" | "$JQ" -r --arg types "${VWARD_VPN_TYPES:-wireguard openvpn sstp pptp l2tp ike ipsec proxy opkgtun}" --arg wan "${VWARD_WAN_INTERFACE:-}" '
        ($types | split(" ")) as $vpn |
        [to_entries[] | select((.value | type) == "object" and .key != $wan and (((.value.type // "") | tostring | ascii_downcase) as $t | $vpn | index($t))) |
         select((if ((.value.summary.layer.conf // "") | tostring) == "disabled" then "down" else ((.value.state // "") | tostring) end) == "down")] | length' 2>/dev/null)"
    case "$WG_OFF" in ''|*[!0-9]*) WG_OFF=0 ;; esac
    if [ "$IF_JSON" = '{}' ]; then WG_STATUS=UNKNOWN WG_DETAIL="Keenetic не ответил за 8 с"
    elif [ "$WG_COUNT" -eq 0 ]; then WG_STATUS=WARN WG_DETAIL="туннелей нет"
    elif [ -n "$WG_DOWN" ]; then WG_STATUS=WARN WG_DETAIL="туннелей: $WG_COUNT; не на связи: $WG_DOWN"
    else WG_STATUS=PASS WG_DETAIL="туннелей: $WG_COUNT; все включённые на связи"; fi
    [ "$WG_OFF" -eq 0 ] || WG_DETAIL="$WG_DETAIL; выключено: $WG_OFF"

    # Smart DNS: each domain bound to a DNS-over-HTTPS server must resolve to an
    # address that leaves through the provider, never through a tunnel.
    SMARTDNS_STATUS=PASS SMARTDNS_DETAIL="Smart DNS не используется"
    DIAG_RC="$(ndm_cached running "$CONFIG_TTL" "show running-config")"
    # Smart DNS rows in Keenetic and in AdGuard Home ([/domain/]https://...).
    SD_DOMAINS="$({ printf '%s\n' "$DIAG_RC" | awk '
        /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)}
        ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {print tolower($NF)}'
        [ "$ADGUARD_HAVE" = 1 ] && command -v vward_agh_smartdns_domains >/dev/null 2>&1 && vward_agh_smartdns_domains; } | sort -u | head -n 16)"
    if [ -n "$SD_DOMAINS" ]; then
        SD_BAD=""; SD_PEND=""; SD_FOREIGN=""; SD_N=0
        for SD in $SD_DOMAINS; do
            case "$SD" in *[!a-z0-9.-]*) continue ;; esac
            SD_IP="$("${VWARD_NSLOOKUP:-nslookup}" "$SD" "${VWARD_DNS_SERVER:-127.0.0.1}" 2>/dev/null | awk '/^Name:/ {n = 1; next} n {for (i = 1; i <= NF; i++) if ($i ~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$/) {print $i; exit}}')"
            [ -n "$SD_IP" ] || continue
            SD_N=$((SD_N + 1))
            SD_DEV="$("${VWARD_IP:-ip}" route get "$SD_IP" 2>/dev/null | awk '{for (i = 1; i <= NF; i++) if ($i == "dev") {print $(i + 1); exit}}')"
            if [ -n "$SD_DEV" ] && { [ "$SD_DEV" = "${VWARD_TUNNEL_DEVICE:-}" ] || [ -d "/sys/class/net/$SD_DEV/wireguard" ] || [ "$(cat "/sys/class/net/$SD_DEV/type" 2>/dev/null)" = 65534 ]; }; then
                # Which IP category takes the address, if one does.
                SD_CAT=""
                for SD_C in $(cat "${VWARD_POLICY_STATE:-/opt/var/lib/vward/policy-sync}/active.categories" 2>/dev/null); do
                    awk -F'[./]' -v ip="$SD_IP" 'BEGIN {split(ip, q, "."); a = ((q[1] * 256 + q[2]) * 256 + q[3]) * 256 + q[4]}
                        NF == 5 {z = 2 ^ (32 - $5); s = int(((($1 * 256 + $2) * 256 + $3) * 256 + $4) / z) * z; if (a >= s && a < s + z) {f = 1; exit}}
                        END {exit !f}' "${VWARD_POLICY_STATE:-/opt/var/lib/vward/policy-sync}/catalog/$SD_C.cidr" 2>/dev/null && { SD_CAT=$SD_C; break; }
                done
                # Who owns the route that takes the address: a catalog subnet covering it that VWARD
                # added (owned.dynamic.routes), or only subnets that were there before (Keenetic's
                # own, another list): policy-sync never removes those, so the /24 cannot be cut out.
                SD_OWN=""
                [ -z "$SD_CAT" ] || SD_OWN="$(awk -F'[./]' -v ip="$SD_IP" 'FILENAME == ARGV[1] {o[$0] = 1; next}
                    BEGIN {split(ip, q, "."); a = ((q[1] * 256 + q[2]) * 256 + q[3]) * 256 + q[4]}
                    NF == 5 {z = 1; for (i = $5 + 0; i < 32; i++) z *= 2
                        s = int(((($1 * 256 + $2) * 256 + $3) * 256 + $4) / z) * z
                        if (a >= s && a < s + z) {if ($0 in o) own = 1; else cov = 1}}
                    END {print own ? "own" : cov ? "foreign" : ""}' "${VWARD_POLICY_STATE:-/opt/var/lib/vward/policy-sync}/owned.dynamic.routes" \
                    "${VWARD_POLICY_STATE:-/opt/var/lib/vward/policy-sync}/catalog/$SD_CAT.cidr" 2>/dev/null)"
                # The address sits in a block policy-sync holds out of the tunnel.
                SD_HOLD=""
                awk -F'|' -v ip="$SD_IP" 'BEGIN {split(ip, q, "."); a = ((q[1] * 256 + q[2]) * 256 + q[3]) * 256 + q[4]}
                    {split($1, b, "[./]"); if (b[5] !~ /^[0-9]+$/) next; z = 1; for (i = b[5] + 0; i < 32; i++) z *= 2
                     s = int((((b[1] * 256 + b[2]) * 256 + b[3]) * 256 + b[4]) / z) * z; if (a >= s && a < s + z) {f = 1; exit}}
                    END {exit !f}' "${VWARD_POLICY_STATE:-/opt/var/lib/vward/policy-sync}/smartdns.addresses" 2>/dev/null && SD_HOLD=1
                if [ "$SD_OWN" = foreign ]; then
                    SD_FOREIGN="$SD_FOREIGN${SD_FOREIGN:+, }$SD (IP-категория $SD_CAT)"
                elif [ "$SD_OWN" = own ] && [ -n "$SD_HOLD" ]; then
                    SD_PEND="$SD_PEND${SD_PEND:+, }$SD"
                else
                    SD_BAD="$SD_BAD${SD_BAD:+, }$SD${SD_CAT:+ (IP-категория $SD_CAT)}"
                fi
            fi
        done
        # The server itself answers (01.11.2026: the subscription ended; every client got «Temporary
        # failure in name resolution» for the bound domains). Every server of the rows, at most 3.
        SD_DEAD=0 SD_SRV=0
        for SD_U in $({ printf '%s\n' "$DIAG_RC" | awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)}
                ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {print $3}'
                command -v vward_agh_smartdns_urls >/dev/null 2>&1 && vward_agh_smartdns_urls; } | sort -u | head -n 3); do
            command -v vward_doh_alive >/dev/null 2>&1 || break
            SD_SRV=$((SD_SRV + 1))
            VWARD_DOH_ALIVE_MT=${VWARD_DOH_ALIVE_MT:-4} vward_doh_alive "$SD_U"; [ $? != 1 ] || SD_DEAD=$((SD_DEAD + 1))
        done
        SD_U=
        # Smart DNS rows inside AdGuard Home do nothing while Keenetic does not hand it the queries.
        SD_KN="$(printf '%s\n' "$DIAG_RC" | awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {n++} END {print n + 0}')"
        SD_AGH_PORT="$(awk '/^[^ #]/ {d = ($1 == "dns:")} d && $1 == "port:" {print $2; exit}' "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" 2>/dev/null)"
        if [ "$SD_DEAD" -gt 0 ]; then
            SMARTDNS_STATUS=FAIL SMARTDNS_DETAIL="Smart DNS не отвечает: сервер ($SD_DEAD из $SD_SRV) не отвечает на запросы, привязанные к нему домены ($(printf '%s\n' "$SD_DOMAINS" | grep -c .)) не открываются. Уберите сервер в «ИИ → Smart DNS» или переведите сервисы на VPN"
        elif [ "$SD_KN" = 0 ] && [ -n "$SD_AGH_PORT" ] && [ "$SD_AGH_PORT" != 53 ] &&
           ! printf '%s\n' "$DIAG_RC" | awk -v p=":$SD_AGH_PORT" '$1 == "ip" && $2 == "name-server" && index($3, p) && (NF == 3 || $4 == "\"\"" || $4 == "on") {f = 1} END {exit !f}'; then
            SMARTDNS_STATUS=WARN SMARTDNS_DETAIL="Не действует: Smart DNS настроен в AdGuard Home, а AdGuard Home сейчас не в цепочке DNS (см. «Цепочка DNS»)"
        elif [ -n "$SD_BAD" ]; then
            SMARTDNS_STATUS=FAIL SMARTDNS_DETAIL="Идут через VPN, Smart DNS для них не действует: $SD_BAD"
        elif [ -n "$SD_FOREIGN" ]; then
            SMARTDNS_STATUS=FOREIGN SMARTDNS_DETAIL="Маршрут не принадлежит VWARD, вырезать исключённый блок невозможно (VWARD чужие маршруты не снимает): $SD_FOREIGN"
        elif [ -n "$SD_PEND" ]; then
            SMARTDNS_STATUS=WARN SMARTDNS_DETAIL="Адрес уже в исключённом блоке, но маршрут в туннеле ещё не снят (ждёт сверки, обычно до минуты; домен мог получить новый адрес): $SD_PEND"
        else
            SMARTDNS_DETAIL="Доменов: $(printf '%s\n' "$SD_DOMAINS" | wc -l | tr -d ' '), проверено адресов: $SD_N, все идут через провайдера"
        fi
    fi

    # Lampa TV (01.11.2026: «не грузится», no data in the diagnostics): its own sites and the movie
    # database it reads (TMDB, blocked in Russia) - does each resolve, and does it go through a
    # tunnel or the provider (the router's own route; a TV with its own DNS is not seen here).
    LAMPA_STATUS=PASS LAMPA_DETAIL=""
    for LD in ${VWARD_LAMPA_DOMAINS:-lampa.mx cub.red api.themoviedb.org image.tmdb.org}; do
        LD_IP="$("${VWARD_NSLOOKUP:-nslookup}" "$LD" "${VWARD_DNS_SERVER:-127.0.0.1}" 2>/dev/null | awk '/^Name:/ {n = 1; next} n {for (i = 1; i <= NF; i++) if ($i ~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$/) {print $i; exit}}')"
        if [ -z "$LD_IP" ]; then LAMPA_STATUS=WARN LD_WAY="нет адреса"
        else
            LD_DEV="$("${VWARD_IP:-ip}" route get "$LD_IP" 2>/dev/null | awk '{for (i = 1; i <= NF; i++) if ($i == "dev") {print $(i + 1); exit}}')"
            if [ -n "$LD_DEV" ] && { [ "$LD_DEV" = "${VWARD_TUNNEL_DEVICE:-}" ] || [ -d "/sys/class/net/$LD_DEV/wireguard" ] || [ "$(cat "/sys/class/net/$LD_DEV/type" 2>/dev/null)" = 65534 ]; }; then LD_WAY="VPN"
            else LD_WAY="провайдер"; case "$LD" in *themoviedb.org|*tmdb.org) LAMPA_STATUS=WARN; LD_WAY="провайдер (в России блокируется)" ;; esac; fi
        fi
        LAMPA_DETAIL="$LAMPA_DETAIL${LAMPA_DETAIL:+; }$LD: $LD_WAY"
    done

    # DNS chain: Keenetic hands queries to AdGuard Home, and AdGuard Home must not
    # hand them back to the router (a loop Keenetic answers by dropping requests).
    DNS_STATUS=PASS DNS_DETAIL=""
    AGH_Y="${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}"
    if [ "$ADGUARD_HAVE" = 1 ] && [ -r "$AGH_Y" ]; then
        AGH_DNS_PORT="$(awk '/^[^ #]/ {d = ($1 == "dns:")} d && $1 == "port:" {print $2; exit}' "$AGH_Y" 2>/dev/null)"
        AGH_MAIN_UP="$(awk '/^[^ #]/ {d = ($1 == "dns:"); u = 0; next} /^  [a-z_]+:/ {u = d && ($1 == "upstream_dns:"); next}
            u && $1 == "-" {sub(/^[ \t]*-[ \t]*/, ""); gsub(/["\047]/, ""); if ($0 !~ /^\[/) print}' "$AGH_Y" 2>/dev/null)"
        KN_TO_AGH="$(printf '%s\n' "$DIAG_RC" | awk -v p=":${AGH_DNS_PORT:-x}" '$1 == "ip" && $2 == "name-server" && index($3, p) && (NF == 3 || $4 == "\"\"" || $4 == "on") {print $3; exit}')"
        # The router: its LAN address from the profile, or loopback.
        LAN_IP="${VWARD_LAN_ADDRESS:-127.0.0.1}"
        # AdGuard Home settings that hand a query back to the router, by the rule the DNS guard
        # uses too (vward_agh_dns_loops, fix.37). Settings, not observed events: «main» loops
        # every query (FAIL); the others only under a condition and only while Keenetic hands
        # queries to AdGuard Home (below). Read only: nothing is changed.
        AGH_LOOPS=" "
        if command -v vward_agh_dns_loops >/dev/null 2>&1; then
            AGH_LOOPS=" $(vward_agh_dns_loops "$AGH_Y" "$(VWARD_LAN_ADDRESS=$LAN_IP; vward_router_addresses)" | tr '\n' ' ')"
        elif printf '%s\n' "$AGH_MAIN_UP" | grep -Eq "^(udp://|tcp://)?($LAN_IP|127\.0\.0\.1|localhost)(:53)?$"; then
            AGH_LOOPS=" main "
        fi
        case "$AGH_LOOPS" in
            *" main "*) DNS_STATUS=FAIL DNS_DETAIL="AdGuard Home отправляет запросы обратно роутеру ($LAN_IP) - петля: Keenetic будет отбрасывать запросы. Укажите в AdGuard Home внешние серверы." ;;
        esac
        if [ "$DNS_STATUS" = FAIL ]; then :
        elif [ -n "$KN_TO_AGH" ]; then
            DNS_DETAIL="Keenetic → AdGuard Home ($KN_TO_AGH) → $(printf '%s\n' "$AGH_MAIN_UP" | head -n 2 | tr '\n' ' ')"
        elif [ "${AGH_DNS_PORT:-}" = 53 ]; then
            DNS_STATUS=WARN DNS_DETAIL="AdGuard Home сам отвечает на порту 53: Keenetic не видит DNS-ответов, маршрутизация по доменам может не узнавать адреса"
        else
            # Out of the chain: what the DNS guard knows (it takes AdGuard Home out and puts it back).
            CH_DIR="${VWARD_DNS_CHAIN_STATE:-/tmp/vward-dns-chain}"
            CH_REASON="$(cat "$CH_DIR/reason" 2>/dev/null)"; CH_SINCE="$(cat "$CH_DIR/since" 2>/dev/null)"
            CH_AT=""; case "$CH_SINCE" in ''|*[!0-9]*) ;; *) CH_AT=" в $(date -d "@$CH_SINCE" '+%H:%M' 2>/dev/null)" ;; esac
            CH_OFF="$(awk -F= '$1 == "CHAIN" {print $2}' "${VWARD_DNS_GUARD_CONF:-/opt/etc/vward/ads-privacy-guard/dns-guard.conf}" 2>/dev/null)"
            DNS_STATUS=WARN
            case "$CH_OFF:$CH_REASON" in
                0:*) DNS_DETAIL="AdGuard Home не в цепочке: возврат выключен в настройках. Реклама и Smart DNS не работают" ;;
                *:loop) DNS_DETAIL="AdGuard Home выведен из цепочки$CH_AT: перезапускался по кругу. Реклама и Smart DNS не работают; вернётся сам, когда заработает" ;;
                *:silent|*:fast) DNS_DETAIL="AdGuard Home выведен из цепочки$CH_AT: не отвечал. Реклама и Smart DNS не работают; вернётся сам, когда заработает" ;;
                *:loop_upstream) DNS_STATUS=FAIL DNS_DETAIL="AdGuard Home не возвращается в цепочку: он отправляет запросы обратно роутеру (петля). Укажите в AdGuard Home внешние серверы" ;;
                *:legacy_restore_unverified) DNS_DETAIL="Не удалось подтвердить безопасный возврат старого DNS-компонента. Автоматический возврат приостановлен" ;;
                *) DNS_DETAIL="AdGuard Home не в цепочке: VWARD вернёт его, когда он ответит 3 раза подряд (до 3 минут). Пока реклама и Smart DNS не работают" ;;
            esac
        fi
        # Conditional loops: a setting that sends some queries back, a loop only while Keenetic
        # forwards them to AdGuard Home (in its chain). Out of the chain they resolve on the
        # router and are not named. No warning only with proof that nothing comes back: bootstrap
        # unused (every server an address), private resolvers off. The dedicated client
        # did not prevent the historic reverse relay failure; report domain_client as a risk.
        AGH_SHORT=""
        if [ -n "$KN_TO_AGH" ]; then
            AGH_SET="Это настройка, а не замеченный сбой"
            case "$AGH_LOOPS" in *" fallback "*) AGH_SHORT="резервные серверы AdGuard Home (fallback_dns) ведут на роутер: если основные не ответят, запросы пойдут по кругу и Keenetic их отбросит. $AGH_SET; укажите внешние резервные серверы" ;; esac
            case "$AGH_LOOPS" in *" bootstrap "*) AGH_SHORT="$AGH_SHORT${AGH_SHORT:+; }bootstrap-серверы AdGuard Home ведут на роутер, а его серверы заданы именами: пока AdGuard Home узнаёт их адреса, возможна петля. $AGH_SET; укажите внешние bootstrap-серверы" ;; esac
            case "$AGH_LOOPS" in *" private "*) AGH_SHORT="$AGH_SHORT${AGH_SHORT:+; }обратные (PTR) запросы домашней сети AdGuard Home задаёт роутеру: для адресов, которых Keenetic не знает, запрос может вернуться в AdGuard Home. $AGH_SET" ;; esac
            case "$AGH_LOOPS" in *" domain "*) AGH_SHORT="$AGH_SHORT${AGH_SHORT:+; }строки для отдельных доменов в AdGuard Home ведут на роутер, а запросы самого роутера не выделены в AdGuard Home отдельным клиентом: запросы этих доменов пойдут по кругу" ;; esac
            case "$AGH_LOOPS" in *" domain_client "*) AGH_SHORT="$AGH_SHORT${AGH_SHORT:+; }обратная DNS-связь сохраняется даже при настройке отдельного клиента; отдельный клиент не гарантирует защиту от петли. $AGH_SET" ;; esac
            case "$AGH_LOOPS" in *" domain_local "*) AGH_SHORT="$AGH_SHORT${AGH_SHORT:+; }локальные зоны (lan, local, обратные зоны) AdGuard Home отправляет роутеру: имена, которых Keenetic не знает, могут вернуться в AdGuard Home. $AGH_SET" ;; esac
        fi
        if [ -n "$AGH_SHORT" ] && [ "$DNS_STATUS" != FAIL ]; then
            DNS_STATUS=WARN DNS_DETAIL="$DNS_DETAIL${DNS_DETAIL:+; }$AGH_SHORT"
        fi
        # fix.35.3 (self-test 02.11 23:11): the live ndnproxymain.conf held two provider DNS servers
        # for every name («.») next to AdGuard Home: Keenetic may send any query past AdGuard Home,
        # so its Smart DNS rows and filtering do not cover every query. «Keenetic → AdGuard Home» in
        # the settings is then not the whole chain. Read only; a file that cannot be read says nothing.
        if [ -n "$KN_TO_AGH" ] && [ "$DNS_STATUS" != FAIL ]; then
            for NDP in ${VWARD_NDNPROXY_CONF:-/var/ndnproxymain.conf /tmp/ndnproxymain.conf}; do
                [ -r "$NDP" ] || continue
                NDP_OTHER="$(awk -v agh="$KN_TO_AGH" '/dns_server/ {
                        n = split($0, a, /[ \t=]+/); srv = ""; scope = a[n]
                        for (i = 1; i <= n; i++) if (a[i] ~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+(:[0-9]+)?$/ || a[i] ~ /^[0-9a-fA-F]*:[0-9a-fA-F:.]+$/) {srv = a[i]; break}
                        if (srv == "" || scope != ".") next
                        s = srv; sub(/:53$/, "", s); if (srv == agh || s == agh) next
                        if (!(s in seen)) {seen[s] = 1; print s}
                    }' "$NDP" 2>/dev/null | head -n 4)"
                if [ -n "$NDP_OTHER" ]; then
                    DNS_STATUS=WARN
                    DNS_DETAIL="$DNS_DETAIL; Keenetic спрашивает для всех имён ещё и $(printf '%s\n' "$NDP_OTHER" | tr '\n' ' ' | sed 's/ $//') (DNS провайдера или резерв): часть запросов может идти мимо AdGuard Home - его Smart DNS и фильтрация применяются не ко всем запросам"
                fi
                break
            done
        fi
    elif [ -r "$AGH_Y" ]; then
        DNS_STATUS=WARN DNS_DETAIL="Остались старые настройки DNS; действующий обработчик по ним не подтверждён"
    else
        DNS_DETAIL="DNS обслуживает Keenetic"
    fi
    # The queries: at most 3 s more (most of the time they finished during the Keenetic requests).
    DQ_I=0
    for DQ_P in $DQ_PIDS; do
        while kill -0 "$DQ_P" 2>/dev/null && [ "$DQ_I" -lt 3 ]; do sleep 1; DQ_I=$((DQ_I + 1)); done
        kill "$DQ_P" 2>/dev/null
    done
    if [ -n "$DQ_DIR" ]; then
        DQ_RT=0; dq_answered router && DQ_RT=1
        DQ_AG=-; [ -z "$DQ_AGH_PORT" ] || { DQ_AG=0; dq_answered agh && DQ_AG=1; }
        DQ_WAN=""; [ "$WAN_STATUS" != WARN ] || DQ_WAN=" Интернет у провайдера сейчас не работает."
        case "$DNS_STATUS:$DQ_RT:$DQ_AG:${KN_TO_AGH:+in}" in
            FAIL:*) ;;
            *:1:1:in) DNS_DETAIL="$DNS_DETAIL; запрос $DQ_HOST: ответили роутер и AdGuard Home" ;;
            *:0:1:in) DNS_STATUS=FAIL DNS_DETAIL="Роутер не ответил на DNS-запрос ($DQ_HOST), а AdGuard Home ответил: Keenetic не получает от него ответы. $DNS_DETAIL" ;;
            *:1:0:in) DNS_STATUS=FAIL DNS_DETAIL="AdGuard Home в цепочке, но не ответил на запрос $DQ_HOST за 3 с; роутер ответил (из кэша или через другой DNS). VWARD выведет AdGuard Home из цепочки, если он молчит 15 с.$DQ_WAN" ;;
            *:0:0:in) DNS_STATUS=FAIL DNS_DETAIL="Ни роутер, ни AdGuard Home не ответили на запрос $DQ_HOST: сайты по именам не открываются.$DQ_WAN" ;;
            *:1:1) DNS_DETAIL="$DNS_DETAIL; роутер ответил на запрос $DQ_HOST, AdGuard Home тоже отвечает" ;;
            *:1:0) DNS_DETAIL="$DNS_DETAIL; роутер ответил на запрос $DQ_HOST, AdGuard Home молчит" ;;
            *:1:*) DNS_DETAIL="$DNS_DETAIL; роутер ответил на запрос $DQ_HOST" ;;
            *:0:*) DNS_STATUS=FAIL DNS_DETAIL="Роутер не ответил на DNS-запрос ($DQ_HOST): сайты по именам не открываются.$DQ_WAN $DNS_DETAIL" ;;
        esac
        rm -rf "${DQ_DIR:?}"
    else
        DNS_DETAIL="$DNS_DETAIL; проверочный запрос не сделан (нет места в /tmp)"
    fi

    # Files as installed: every file the updater recorded, one sha256sum pass.
    FILES_STATUS=PASS FILES_DETAIL=""
    COMP_JSON="${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/updater/components.json"
    if [ -r "$COMP_JSON" ]; then
        FILES_LIST="$("$JQ" -r '[.components[].files // {} | to_entries[]] | .[] | .value + "  " + .key' "$COMP_JSON" 2>/dev/null)"
        FILES_TOTAL="$(printf '%s\n' "$FILES_LIST" | grep -c .)"
        FILES_BAD="$(printf '%s\n' "$FILES_LIST" | awk 'NF == 2 {print $2 "\t" $1}' | while IFS="$(printf '\t')" read -r F H; do
            [ -f "${VWARD_ROOT_PREFIX:-}$F" ] || { echo "нет:$F"; continue; }
            A="$(sha256sum "${VWARD_ROOT_PREFIX:-}$F" | cut -d' ' -f1)"; [ "$A" = "$H" ] || echo "изменён:$F"
          done)"
        if [ -n "$FILES_BAD" ]; then
            FILES_STATUS=WARN
            printf '%s\n' "$FILES_BAD" | grep -q '^нет:' && FILES_STATUS=FAIL
            FILES_DETAIL="$(printf '%s\n' "$FILES_BAD" | grep -c .) из $FILES_TOTAL отличаются от установленных: $(printf '%s\n' "$FILES_BAD" | head -n 5 | sed 's#:.*/#: #' | tr '\n' ' ')- обновление VWARD заменит ручные правки"
        else
            FILES_DETAIL="Все $FILES_TOTAL файлов как при установке"
        fi
    else
        FILES_STATUS=WARN FILES_DETAIL="Нет сведений об установленных файлах"
    fi

    OPT_FREE="$(df -Pk /opt 2>/dev/null | awk 'NR==2 {print $4+0}')"
    [ -n "$OPT_FREE" ] || OPT_FREE=0
    LAST_WAN_RC="$(cat /tmp/vward-wan-guard.cron.rc 2>/dev/null)"
    LAST_WG_RC="$(cat /tmp/vward-tunnel-health-chain.cron.rc 2>/dev/null)"
    LAST_ROUTE_RC="$(cat /tmp/vward-route-reconciler-maint.cron.rc 2>/dev/null)"

    # Whose ndmc sessions fill Keenetic's journal (fix.39): by program - this hour, the hour before,
    # the last 24 hours of uptime - and every request to Keenetic (RCI and ndmc) of those 24 hours.
    NDMC_BY='[]' KCALLS_DAY=0
    if command -v vward_ndmc_calls_report >/dev/null 2>&1; then
        NDMC_BY="$(vward_ndmc_calls_report 2>/dev/null | "$JQ" -Rnc '[inputs | split(" ") | select(length == 4) |
            {p: .[0], now: (.[1] | tonumber), last: (.[2] | tonumber), day: (.[3] | tonumber)}] | sort_by(-.day)' 2>/dev/null)"
        KC_UP=; read -r KC_UP _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"; KC_UP=${KC_UP%%.*}
        vward_hour_sum "${VWARD_KEENETIC_CALLS:-/tmp/vward-keenetic-calls}" $((${KC_UP:-0} / 3600 - 23)) $((${KC_UP:-0} / 3600)); KCALLS_DAY=$_VHS
    fi
    case "$NDMC_BY" in '['*) ;; *) NDMC_BY='[]' ;; esac
    case "$KCALLS_DAY" in ''|*[!0-9]*) KCALLS_DAY=0 ;; esac
    "$JQ" -n --argjson ndmc_by "$NDMC_BY" --argjson kcalls_day "$KCALLS_DAY" \
      --arg opt "$OPT_STATUS" --arg jq "$JQ_STATUS" --arg curl "$CURL_STATUS" --arg curl_detail "$CURL_DETAIL" --arg boot "$BOOT_STATUS" \
      --arg tcpdump "$TCPDUMP_STATUS" --arg lighttpd "$LIGHTTPD_STATUS" \
      --arg crond "$CROND_STATUS" --arg supervisor "$SUPERVISOR_STATUS" \
      --arg adguard "$ADGUARD_STATUS" --arg adguard_have "$ADGUARD_HAVE" --arg adaptive "$ADAPTIVE_STATUS" \
      --arg updater "$UPDATE_STATUS" --arg config "$CONFIG_STATUS" --arg cgi "$CGI_STATUS" \
      --arg wan "$WAN_STATUS" --arg wg "$WG_STATUS" --arg wg_detail "$WG_DETAIL" \
      --arg smartdns "$SMARTDNS_STATUS" --arg smartdns_detail "$SMARTDNS_DETAIL" --arg lampa "$LAMPA_STATUS" --arg lampa_detail "$LAMPA_DETAIL" \
      --arg dns "$DNS_STATUS" --arg dns_detail "$DNS_DETAIL" --arg files "$FILES_STATUS" --arg files_detail "$FILES_DETAIL" \
      --arg wan_rc "$LAST_WAN_RC" --arg wg_rc "$LAST_WG_RC" --arg route_rc "$LAST_ROUTE_RC" \
      --argjson wg_count "$WG_COUNT" --argjson opt_free "$OPT_FREE" \
      '{ok:true,checks:[
        {id:"console-api",component:"console",label:"Панель VWARD",status:$cgi,detail:"интерфейс данных (api.cgi) отвечает"},
        {id:"opt",component:"runtime",label:"Флешка Entware (/opt)",status:$opt,detail:("свободно "+(if $opt_free >= 1024 then (($opt_free/1024|floor)|tostring)+" МБ" else ($opt_free|tostring)+" КБ" end))},
        {id:"boot",component:"runtime",label:"Запуск после перезагрузки",status:$boot,detail:(if $boot == "PASS" then "программы Entware запустятся сами" else "запуск Entware отключён (rc.unslung): после перезагрузки VWARD и SSH" + (if $adguard_have == "1" then ", AdGuard Home" else "" end) + " не запустятся" end)},
        {id:"jq",component:"runtime",label:"Разбор данных (jq)",status:$jq,detail:"нужен всем разделам Панели"},
        {id:"curl",component:"runtime",label:"HTTPS-запросы (curl)",status:$curl,detail:$curl_detail},
        {id:"tcpdump",component:"route-engine",label:"Наблюдение DNS (vward-dnscap или tcpdump)",status:$tcpdump,detail:"автоподбор узнаёт новые домены"},
        {id:"lighttpd",component:"console",label:"Веб-сервер Панели (lighttpd)",status:$lighttpd,detail:"отдаёт страницы Панели VWARD"},
        {id:"crond",component:"runtime",label:"Планировщик заданий (crond)",status:$crond,detail:(if $wan_rc == "" then "задания ещё не запускались" else "код последнего задания интернета: "+$wan_rc end)},
        {id:"supervisor",component:"runtime",label:"Агент компонентов",status:$supervisor,detail:"держит работающими программы VWARD и следит за другими агентами"},
        {id:"adguard",component:"route-engine",label:"AdGuard Home",status:$adguard,detail:"DNS-сервер с блокировкой рекламы"},
        {id:"adaptive",component:"route-engine",label:"Автоподбор доменов",status:$adaptive,detail:(if $route_rc == "" then "сверка маршрутов ещё не запускалась" else "код последней сверки маршрутов: "+$route_rc end)},
        {id:"wan",component:"wan-guard",label:"Интернет",status:$wan,detail:"состояние подключения провайдера в Keenetic"},
        {id:"wg",component:"tunnel-guard",label:"VPN-туннели",status:$wg,detail:$wg_detail},
        {id:"smartdns",component:"route-engine",label:"Smart DNS мимо VPN",status:$smartdns,detail:$smartdns_detail},
        {id:"dns-chain",component:"route-engine",label:"Цепочка DNS",status:$dns,detail:$dns_detail},
        {id:"lampa",component:"route-engine",label:"Lampa TV",status:$lampa,detail:$lampa_detail},
        {id:"files",component:"update-engine",label:"Файлы VWARD",status:$files,detail:$files_detail},
        {id:"updater",component:"update-engine",label:"Движок обновлений",status:$updater,detail:"рабочая копия движка на месте"},
        {id:"update-config",component:"update-engine",label:"Настройки обновлений",status:$config,detail:"файл настроек читается"}
      ]} | if $adguard_have == "1" then . else .checks |= map(select(.id != "adguard")) end
         | .keenetic = {ndmc: $ndmc_by, calls_day: $kcalls_day}'
    exit 0
fi

# tunnel-probe NAME: on demand only - exit address and its location through the
# tunnel, ping and loss inside it, and the peer settings from the router config.
if [ "$ACTION" = tunnel-probe ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    PROBE_REQUEST="$(qget method)"
    PROBE_TIMEOUT="$(qget timeout)"
    PROBE_OPTIONS=false
    [ -z "$PROBE_REQUEST$PROBE_TIMEOUT" ] || PROBE_OPTIONS=true
    PROBE_REQUEST="${PROBE_REQUEST:-auto}"
    PROBE_TIMEOUT="${PROBE_TIMEOUT:-8}"
    case "$PROBE_REQUEST" in auto|get|icmp) ;; *) echo '{"ok":false,"error":"invalid_probe_method"}'; exit 0 ;; esac
    case "$PROBE_TIMEOUT" in [5-9]|1[0-5]) ;; *) echo '{"ok":false,"error":"invalid_probe_timeout"}'; exit 0 ;; esac
    PROBE_METHOD="$PROBE_REQUEST"
    NAME="$(qget name)"
    case "$NAME" in ''|*[!A-Za-z0-9]*) echo '{"ok":false,"error":"invalid_tunnel"}'; exit 0 ;; esac
    # Only a VPN interface the device map knows; its kernel device comes from the map too.
    command -v vward_map_vpns >/dev/null 2>&1 || { echo '{"ok":false,"error":"profile_unavailable"}'; exit 0; }
    DEV="$(vward_map_vpns "$(vward_device_map 2>/dev/null)" "${VWARD_WAN_DEVICE:-}" | awk -v n="$NAME" '$1 == n {print $2; exit}')"
    [ -n "$DEV" ] && vward_valid_ifname "$DEV" && [ -e "${VWARD_SYSFS_NET:-/sys/class/net}/$DEV" ] || { echo '{"ok":false,"error":"tunnel_device_missing"}'; exit 0; }
    PROBE_DIR="$(mktemp -d /tmp/vward-console-tunnel.XXXXXX 2>/dev/null)" || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
    trap 'rm -rf "${PROBE_DIR:?}"' EXIT
    PING_TARGET=1.1.1.1
    # Auto uses HTTP on userspace adapters, which may answer ICMP locally.
    if [ "$PROBE_METHOD" = auto ]; then
        PROBE_METHOD=icmp
        if awk -F '\t' -v n="$NAME" '$2 == n {f = 1} END {exit !f}' "${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}/tunnels.tsv" 2>/dev/null; then
            PROBE_METHOD=get
        fi
    fi
    if [ "$PROBE_METHOD" = get ]; then
        PING_TARGET="http://1.1.1.1/cdn-cgi/trace"
        # Independent samples share the chosen deadline instead of adding it three times.
        (
            # Three transfers, one local curl startup. Use an HTTP-only turn;
            # a TLS failure does not invalidate this explicitly bound interface.
            grc=0
            VWARD_TLS_BROKEN_FLAG="${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}.http-probe.broken" \
                vward_curl_strict "$CURL" 0 -q --parallel --parallel-max 3 --http1.1 -4 -s \
                -H 'Connection: close' --noproxy '*' --interface "if!$DEV" --max-time "$PROBE_TIMEOUT" \
                -w '%{urlnum} %{exitcode} %{http_code} %{time_starttransfer}\n' \
                -o /dev/null "$PING_TARGET" -o /dev/null "$PING_TARGET" -o /dev/null "$PING_TARGET" \
                > "$PROBE_DIR/http" 2>/dev/null || grc=$?
            [ "$grc" -lt 125 ] || exit 0
            awk 'NF != 4 || $1 !~ /^[012]$/ || seen[$1]++ { unknown=1; next }
                { count++; if($2 == 0 && $3 ~ /^2[0-9][0-9]$/ && $4 ~ /^[0-9]+([.][0-9]+)?$/) {n++; s += $4 * 1000}
                  else if($2 !~ /^(0|6|7|28|52|55|56)$/) unknown=1 }
                END {
                    if(count != 3 || unknown) exit
                    printf "3 checks, %d received, %d%% packet loss\n", n, int((3 - n) * 100 / 3 + 0.5)
                    if (n) printf "rtt min/avg/max/mdev = 0/%.1f/0/0 ms\n", s / n
                }' "$PROBE_DIR/http"
        ) > "$PROBE_DIR/ping" 2>&1 &
    else
        "${VWARD_PING:-ping}" -I "$DEV" -c 4 -W 2 -w "$PROBE_TIMEOUT" "$PING_TARGET" > "$PROBE_DIR/ping" 2>&1 &
    fi
    PING_PID=$!
    vward_curl_strict "$CURL" 1 -q --http1.1 --noproxy '*' --interface "if!$DEV" --silent --max-time 5 https://ipinfo.io/json > "$PROBE_DIR/exit" 2>/dev/null &
    EXIT_PID=$!
    PEER="$(ndm_cached running "$CONFIG_TTL" "show running-config" |
        awk -v n="interface $NAME" '$0 == n {on = 1; next} on && /^!/ {exit} on {sub(/^ +/, ""); print}')"
    wait "$PING_PID" 2>/dev/null || :
    wait "$EXIT_PID" 2>/dev/null || : > "$PROBE_DIR/exit"
    ENDPOINT="$(printf '%s\n' "$PEER" | awk '$1 == "endpoint" {print $2; exit}')"
    KEEPALIVE="$(printf '%s\n' "$PEER" | awk '$1 == "keepalive-interval" {print $2; exit}')"
    AWG=false; printf '%s\n' "$PEER" | grep -q '^wireguard asc ' && AWG=true
    PING_STATS="$(awk '/packet loss/ {for (i = 1; i <= NF; i++) if ($i ~ /%$/) {loss = $i; sub(/%/, "", loss)}}
        /min\/avg\/max/ {split($0, a, "= "); split(a[2], b, "/"); avg = b[2]}
        END {print (loss == "" ? "-" : loss), (avg == "" ? "-" : avg)}' "$PROBE_DIR/ping")"
    EXIT_JSON="$("$JQ" -c 'if type == "object" and (.ip // "") != "" then {ip, city: (.city // ""), region: (.region // ""), country: (.country // ""), org: (.org // "")} else null end' "$PROBE_DIR/exit" 2>/dev/null)"
    [ -n "$EXIT_JSON" ] || EXIT_JSON=null
    "$JQ" -cn --arg name "$NAME" --arg dev "$DEV" --arg endpoint "$ENDPOINT" --arg keepalive "$KEEPALIVE" \
        --argjson awg "$AWG" --argjson exit "$EXIT_JSON" --arg target "$PING_TARGET" \
        --arg loss "${PING_STATS% *}" --arg avg "${PING_STATS#* }" \
        --arg method "$PROBE_METHOD" --arg request "$PROBE_REQUEST" --argjson timeout "$PROBE_TIMEOUT" --argjson options "$PROBE_OPTIONS" \
        '{ok: true, name: $name, device: $dev,
          server: {host: ($endpoint | if . == "" then null else (split(":") | .[0:-1] | join(":")) end),
                   port: ($endpoint | if . == "" then null else (split(":") | last | tonumber? // null) end),
                   keepalive: ($keepalive | tonumber? // null), awg: $awg},
          exit: $exit,
          ping: ({target: $target, loss: ($loss | tonumber? // null), avg_ms: ($avg | tonumber? // null)}
                 + if $options then {method: $method, requested_method: $request, timeout_s: $timeout} else {} end)}'
    exit 0
fi

# tunnel-quality: every tunnel over the last 30 minutes (one ping sample a minute from the
# tunnel health check), and what the guard did with them.  Read only.
# POST op=speed: the speed through every tunnel now (10 MB each, one after another, in the
# background; speed_running says it is still going).
if [ "$ACTION" = tunnel-quality ]; then
    header_json
    QBIN=${VWARD_TUNNEL_QUALITY_BIN:-/opt/bin/vward-tunnel-quality.sh}
    [ -x "$QBIN" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    Q_LOCK=${VWARD_TUNNEL_SPEED_LOCK:-/tmp/vward-tunnel-speed.lock}
    if [ "${REQUEST_METHOD:-GET}" = POST ]; then
        read_body 64
        [ "$(form_value op)" = speed ] || { echo '{"ok":false,"error":"invalid_operation"}'; exit 0; }
        # The lock taken here, at once: two taps a moment apart started two measurements (the
        # background job took it only later, Viva 2026-10-16).
        mkdir "$Q_LOCK" 2>/dev/null || { echo '{"ok":false,"error":"speed_busy"}'; exit 0; }
        VWARD_SPEED_LOCK_TAKEN=1 sh "$QBIN" speed </dev/null >/dev/null 2>&1 &
        echo '{"ok":true,"started":true}'
        exit 0
    fi
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    kv_file "${VWARD_TUNNEL_AUTO_STATE:-/tmp/vward-tunnel-auto}" BETTER=QA_BETTER SINCE=QA_SINCE LAST=QA_LAST FROM=QA_FROM TO=QA_TO
    kv_file "$CONFIG_ETC/tunnel-auto.conf" ENABLED=QA_ON CRITERION=QA_CRIT SPEED=QA_SPEED
    kv_file "${VWARD_TUNNEL_FALLBACK_STATE:-/opt/var/lib/vward/tunnel-guard/fallback}" FROM=Q_FROM AT=Q_AT
    case "$Q_FROM" in *[!A-Za-z0-9_.-]*) Q_FROM= ;; esac
    case "$Q_AT" in ''|*[!0-9]*) Q_AT=0 ;; esac
    # Keenetic's lists the guard moved: list, first tunnel, now on, since.
    Q_LISTS="$(cat "${VWARD_TUNNEL_LISTS_FALLBACK_STATE:-/opt/var/lib/vward/tunnel-guard/lists-fallback}" 2>/dev/null)"
    "$QBIN" summary 2>/dev/null | "$JQ" -Rn --arg from "$Q_FROM" --argjson at "$Q_AT" --arg lists "$Q_LISTS" \
        --arg qon "$QA_ON" --arg qcrit "$QA_CRIT" --arg qspeed "$QA_SPEED" --arg qbetter "$QA_BETTER" --arg qsince "$QA_SINCE" \
        --arg qlast "$QA_LAST" --arg qfrom "$QA_FROM" --arg qto "$QA_TO" --arg srun "$([ -d "$Q_LOCK" ] && echo 1 || echo 0)" --arg fb "$([ -e "$CONFIG_ETC/tunnel-fallback.disabled" ] && echo 0 || echo 1)" \
        --arg ret "$([ -e "$CONFIG_ETC/tunnel-return.disabled" ] && echo 0 || echo 1)" '
        def n: tonumber? // null;
        def okname: length > 0 and length <= 64 and (explode | all(.[]; (. >= 48 and . <= 57) or (. >= 65 and . <= 90) or (. >= 97 and . <= 122) or . == 45 or . == 46 or . == 95));
        def nm: if okname then . else null end;
        def t0: n | if . == 0 then null else . end;
        {ok: true, window_min: 30, fallback: ($fb == "1"), return_home: ($ret == "1"),
         auto: {enabled: ($qon == "1"), criterion: (if $qcrit == "speed" or $qcrit == "ping" then $qcrit else "balanced" end),
                speed: (if $qspeed == "off" or $qspeed == "6h" then $qspeed else "night" end), speed_running: ($srun == "1"),
                better: ($qbetter | nm), better_since: ($qsince | t0), last_at: ($qlast | t0), last_from: ($qfrom | nm), last_to: ($qto | nm)},
         fallback_from: (if $from == "" then null else $from end), fallback_at: (if $at > 0 then $at else null end),
         lists_moved: [$lists | split("\n")[] | split("\t") | select(length == 4 and all(.[0:3][]; okname)) |
           {name: .[0], from: .[1], to: .[2], at: (.[3] | n)}],
         tunnels: [inputs | split("\t") | select(length >= 10) |
           {name: .[0], device: .[1], last_loss: (.[2] | n), last_ms: (.[3] | n), ok_streak: (.[4] | n), samples: (.[5] | n),
            loss_pct: (.[6] | n), avg_ms: (.[7] | n), jitter_ms: (.[8] | n), up_pct: (.[9] | n), fail_streak: (.[10] // "0" | n),
            speed_mbps: (.[11] // "-" | n), speed_at: (.[12] // "-" | n)}]}'
    exit 0
fi

# site-test DOMAIN: https://DOMAIN/ opened at once through the provider and through every
# VPN connection, all to the same address; each answer: opens (with the time), blocked (451
# or a redirect to an «unavailable/region» page), or no answer.  Nothing is changed.
if [ "$ACTION" = site-test ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    SD="$(qget domain | tr 'A-Z' 'a-z')"
    case "$SD" in ''|*[!a-z0-9.-]*|.*|*.|*..*|-*) echo '{"ok":false,"error":"invalid_domain"}'; exit 0 ;; esac
    [ "${#SD}" -le 253 ] || { echo '{"ok":false,"error":"invalid_domain"}'; exit 0; }
    command -v vward_map_vpns >/dev/null 2>&1 || { echo '{"ok":false,"error":"profile_unavailable"}'; exit 0; }
    SITE_PROVIDER=0
    if [ "$PROFILE_READY" != true ] && { [ "${VWARD_SETUP_WAITING_VPN:-0}" = 1 ] || [ -d "$CONFIG_ETC/first-tunnel.paused" ]; }; then
        command -v vward_provider_profile_load >/dev/null 2>&1 && vward_provider_profile_load || { echo '{"ok":false,"error":"vpn_waiting"}'; exit 0; }
        SITE_PROVIDER=1
    fi
    SRES="$(VWARD_EXPLICIT_PROVIDER_TEST=$SITE_PROVIDER "${VWARD_RESOLVE4_BIN:-/opt/bin/vward-route-resolve4.sh}" "$SD" 2>/dev/null)"
    SIP="$(printf '%s\n' "$SRES" | awk '/^Address [0-9]+:/ && $3 ~ /^[0-9]+\./ {ip = $3} END {print ip}')"
    vward_valid_ipv4 "$SIP" 2>/dev/null || { printf '{"ok":false,"error":"domain_not_resolved","domain":"%s"}\n' "$SD"; exit 0; }
    if [ "$SITE_PROVIDER" = 1 ]; then
        vward_provider_route_get "$SIP" >/dev/null || { echo '{"ok":false,"error":"provider_path_unverified"}'; exit 0; }
    fi
    # Where the address came from (fix.35.3, 02.11: «Провайдер · открывается» for a service the owner
    # cannot open directly). The DNS server that answered, and whether the name is a Smart DNS domain
    # (Keenetic's lines, AdGuard Home's rows): then the address may be the Smart DNS proxy's, and a
    # direct answer from it proves nothing about the provider's own path.
    SDNS="$(printf '%s\n' "$SRES" | awk '$1 == "Server:" {print $2; exit}' | tr -cd '0-9A-Fa-f.:')"
    SSMART=false
    { printf '%s\n' "$(ndm_cached running "$CONFIG_TTL" "show running-config" 2>/dev/null)" | awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
          ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {print tolower($NF)}'
      command -v vward_agh_smartdns_domains >/dev/null 2>&1 && vward_agh_smartdns_domains; } |
        awk -v d="$SD" '$0 != "" && (d == $0 || (length(d) > length($0) && substr(d, length(d) - length($0)) == "." $0)) {f = 1} END {exit !f}' && SSMART=true
    ST_DIR="$(mktemp -d /tmp/vward-console-site.XXXXXX 2>/dev/null)" || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
    trap 'rm -rf "${ST_DIR:?}"' EXIT
    { printf 'direct %s\n' "${VWARD_WAN_DEVICE:-}"
      [ "$SITE_PROVIDER" = 1 ] || vward_map_vpns "$(vward_device_map 2>/dev/null)" "${VWARD_WAN_DEVICE:-}"; } > "$ST_DIR/targets"
    sn=0
    while read -r sname sdev; do
        vward_valid_ifname "$sdev" 2>/dev/null && [ -e "${VWARD_SYSFS_NET:-/sys/class/net}/$sdev" ] || continue
        sn=$((sn + 1))
        printf '%s\t%s\n' "$sname" "$sdev" > "$ST_DIR/t.$sn"
        ( sr=0
          vward_curl_strict "$CURL" 6 --http1.1 -4 --noproxy '*' --interface "$sdev" --resolve "$SD:443:$SIP" --connect-timeout 3 --max-time 6 \
            -A "Mozilla/5.0" -s -o /dev/null -w '%{http_code} %{time_total} %{redirect_url}' "https://$SD/" > "$ST_DIR/r.$sn" 2>/dev/null || sr=$?
          printf '%s\n' "$sr" > "$ST_DIR/rc.$sn" ) &
    done < "$ST_DIR/targets"
    wait
    k=0
    while [ "$k" -lt "$sn" ]; do
        k=$((k + 1))
        IFS="$(printf '\t')" read -r sname sdev < "$ST_DIR/t.$k"
        read -r scode stime sloc 2>/dev/null < "$ST_DIR/r.$k" || :
        # Only a page or a redirect is «opens»; 403/404 or a server error answer from the address
        # but do not show the service works (02.11: any answer counted as «открывается»).
        case "${scode:-000}:$(printf '%s' "$sloc" | tr 'A-Z' 'a-z')" in
            000:*) sv=none ;;
            451:*|*unavailable*|*region*|*restricted*|*not-available*|*blocked*) sv=blocked ;;
            2[0-9][0-9]:*|3[0-9][0-9]:*) sv=open ;;
            403:*) sv=denied ;;
            5[0-9][0-9]:*) sv=error ;;
            *) sv=answer ;;
        esac
        sr=; read -r sr < "$ST_DIR/rc.$k" || :
        case "$sr" in
            0) : ;;
            6|7|28|52|55|56) sv=none scode=000 ;;
            *) sv=unknown scode=000 stime=unknown ;;
        esac
        printf '%s\t%s\t%s\t%s\t%s\n' "$sname" "$sdev" "${scode:-000}" "$(awk -v t="${stime:-0}" 'BEGIN {if(t=="unknown") printf "-"; else printf "%d", t * 1000}')" "$sv"
    done | "$JQ" -Rn --arg domain "$SD" --arg ip "$SIP" --arg dns "$SDNS" --argjson smartdns "$SSMART" \
        '{ok: true, domain: $domain, ip: $ip, dns: $dns, smartdns: $smartdns, results: [inputs | split("\t") | {via: .[0], device: .[1], code: (.[2] | tonumber? // 0), ms: (.[3] | tonumber? // null), verdict: .[4]}]}'
    exit 0
fi

if [ "$ACTION" = "route-probe" ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }

    TYPE="$(qget type)"
    RAW_VALUE="$(qget value)"
    VALUE="$RAW_VALUE"
    [ "$TYPE" = group ] || VALUE="$(printf '%s' "$VALUE" | tr '[:upper:]' '[:lower:]')"
    [ "${#VALUE}" -le 253 ] || {
        echo '{"ok":false,"error":"value_too_long"}'
        exit 0
    }

    HINT_CATALOG=/opt/etc/vward/route-engine/hints-catalog.tsv
    ADAPTIVE_PERSIST=/opt/var/lib/vward/route-engine/adaptive-persist.txt
    IP_CATALOG=/opt/var/lib/vward/policy-sync/catalog
    IP_ACTIVE=/opt/var/lib/vward/policy-sync/active.categories
    IP_OWNED=/opt/var/lib/vward/policy-sync/owned.dynamic.routes
    umask 077
    RUNCFG="$(mktemp /tmp/vward-console-route-probe.XXXXXX 2>/dev/null)" || {
        echo '{"ok":false,"error":"temporary_file_unavailable"}'
        exit 0
    }
    MATCHES_FILE=""

    route_probe_cleanup()
    {
        rm -f "$RUNCFG"
        [ -z "$MATCHES_FILE" ] || rm -f "$MATCHES_FILE"
    }
    trap route_probe_cleanup EXIT
    trap 'exit 1' HUP INT TERM

    # A look that changes nothing: the shared copy too.
    RP_CONFIG_READ=false
    ndm_cached running "$CONFIG_TTL" "show running-config" > "$RUNCFG" 2>/dev/null && RP_CONFIG_READ=true

    valid_ipv4()
    {
        printf '%s\n' "$1" | awk -F. 'NF==4 {for(i=1;i<=4;i++){if($i !~ /^[0-9]+$/ || $i<0 || $i>255) exit 1} exit 0} {exit 1}'
    }

    ip_matches_file()
    {
        IP="$1" awk '
        function ipn(s,a){split(s,a,"."); return ((a[1]*256+a[2])*256+a[3])*256+a[4]}
        BEGIN{target=ipn(ENVIRON["IP"])}
        {n=split($0,b,"/"); if(n!=2) next; net=ipn(b[1]); p=b[2]+0; if(p<0||p>32) next; size=2^(32-p); base=int(net/size)*size; if(target>=base && target<base+size){print $0; exit}}
        ' "$2" 2>/dev/null
    }

    prefix_mask()
    {
        P="$1"
        awk -v p="$P" 'BEGIN{for(i=1;i<=4;i++){bits=p-(i-1)*8;if(bits>=8)o=255;else if(bits<=0)o=0;else o=256-2^(8-bits);printf "%s%d",(i>1?".":""),o}print ""}'
    }

    # The router's own IPv4 route is separate evidence from a configured FQDN list.
    # It cannot establish a client's policy, UDP or IPv6 path.
    router_routes_json()
    {
        if [ "${VWARD_ROUTE_PROBE_KERNEL:-1}" = 0 ]; then echo '[]'; return; fi
        printf '%s\n' "$1" | while IFS= read -r RP_IP; do
            valid_ipv4 "$RP_IP" || continue
            RP_OUT=$("${VWARD_IP_BIN:-ip}" route get "$RP_IP" 2>/dev/null); RP_RC=$?
            printf '%s\n' "$RP_OUT" | awk -v ip="$RP_IP" -v rc="$RP_RC" '
                NR == 1 && rc == 0 {for (i=1;i<NF;i++) {
                    if ($i == "dev") dev=$(i+1)
                    if ($i == "via") gateway=$(i+1)
                    if ($i == "src") source=$(i+1)
                }}
                END {printf "%s\t%s\t%s\t%s\n",ip,dev,gateway,source}'
        done | "$JQ" -Rn '[inputs | split("\t") | {ip:.[0],known:(.[1] != ""),device:.[1],gateway:.[2],source:.[3]}]'
    }

    case "$TYPE" in
        domain)
            case "$VALUE" in
                ''|.*|*.|*..*|*[!a-z0-9.-]*)
                    echo '{"ok":false,"error":"invalid_domain"}'
                    exit 0
                    ;;
            esac

            DNS_OUT="$("${VWARD_RESOLVE4_BIN:-/opt/bin/vward-route-resolve4.sh}" "$VALUE" 2>/dev/null)"
            IPS="$(printf '%s\n' "$DNS_OUT" | awk '/^Address [0-9]+:/ && $3 ~ /^[0-9]+\./ {print $3}' | sort -u | head -n 12)"
            IPS_JSON="$(printf '%s\n' "$IPS" | "$JQ" -Rsc 'split("\n")|map(select(length>0))')"

            ROUTER_ROUTES_JSON=$(router_routes_json "$IPS")
            HINTS_JSON="$(
                if [ -r "$HINT_CATALOG" ]; then
                    awk -F'|' -v h="$VALUE" '
                    NF>=3 {d=tolower($1); if(h==d || (length(h)>length(d) && substr(h,length(h)-length(d))=="." d)) print $2 "|" $3 "|" $1}' "$HINT_CATALOG" |
                    sort -u | head -n 40 | "$JQ" -Rsc 'split("\n")|map(select(length>0)|split("|")|{source:.[0],category:.[1],match:.[2]})'
                else echo '[]'; fi
            )"

            ADAPTIVE=false
            [ -r "$ADAPTIVE_PERSIST" ] && grep -Fxiq "$VALUE" "$ADAPTIVE_PERSIST" && ADAPTIVE=true

            # A list takes a domain with its subdomains, unless an exclude takes it out.
            if [ "$RP_CONFIG_READ" = true ] && GROUPS="$(awk -v h="$VALUE" '
                function under(d) {d = tolower(d); return h == d || (length(h) > length(d) && substr(h, length(h) - length(d)) == "." d)}
                /^([[:alnum:]_]+::)+[[:alnum:]_]+[[:space:]]+error([^[:alnum:]_]|$)/ {failed=1;next}
                /^(interface[[:space:]]|dns-proxy[[:space:]]*$)/ {section=1}
                /^object-group fqdn /{g=$3;section=1;next}
                /^![[:space:]]*$/{g="";separator=1;next}
                g!="" && $1=="include" && under($2) {inc[g]=1}
                g!="" && $1=="exclude" && under($2) {exc[g]=1}
                END {
                    if (!section || !separator || failed) exit 1
                    for (g in inc) if (!(g in exc)) print g
                }
            ' "$RUNCFG")"; then
                GROUPS="$(printf '%s\n' "$GROUPS" | sort -u)"
            else
                RP_CONFIG_READ=false
                GROUPS=""
            fi
            GROUPS_JSON="$(printf '%s\n' "$GROUPS" | "$JQ" -Rsc 'split("\n")|map(select(length>0))')"
            ROUTES_JSON="$(
                printf '%s\n' "$GROUPS" | while IFS= read -r G; do
                    [ -n "$G" ] || continue
                    awk -v g="$G" '$1=="route" && $2=="object-group" && $3==g {print g "|" $4}' "$RUNCFG"
                    awk -v g="$G" '$1=="object-group" && $2=="fqdn" && $3==g {on=1; next} /^!/ {on=0} on && $1=="description" {sub(/^[ \t]*description[ \t]*/, ""); gsub(/"/, ""); print "#" g "|" $0; exit}' "$RUNCFG"
                done | sort -u > "$RUNCFG.routes"
                grep -v '^#' "$RUNCFG.routes" | "$JQ" -Rsc 'split("\n")|map(select(length>0)|split("|")|{group:.[0],interface:.[1]})'
            )"
            NAMES_JSON="$(sed -n 's/^#//p' "$RUNCFG.routes" 2>/dev/null | "$JQ" -Rsc 'split("\n")|map(select(length>0)|split("|")|{(.[0]):.[1]})|add // {}')"
            rm -f "$RUNCFG.routes"
            [ -n "$NAMES_JSON" ] || NAMES_JSON='{}'

            "$JQ" -n --arg type domain --arg value "$VALUE" --argjson config_read "$RP_CONFIG_READ" \
              --argjson ips "$IPS_JSON" --argjson hints "$HINTS_JSON" \
              --argjson adaptive "$ADAPTIVE" --argjson groups "$GROUPS_JSON" --argjson routes "$ROUTES_JSON" --argjson names "$NAMES_JSON" --argjson router_routes "$ROUTER_ROUTES_JSON" \
              '{ok:true,type:$type,value:$value,config_read:$config_read,dns:{ipv4:$ips,source:"probe_dns"},hints:$hints,adaptive_auto:$adaptive,groups:$groups,routes:$routes,names:$names,router_routes:$router_routes,client_path_verified:false}'
            ;;
        ip)
            valid_ipv4 "$VALUE" || {
                echo '{"ok":false,"error":"invalid_ipv4"}'
                exit 0
            }

            MATCHES_FILE="$(mktemp /tmp/vward-console-ip-matches.XXXXXX 2>/dev/null)" || {
                echo '{"ok":false,"error":"temporary_file_unavailable"}'
                exit 0
            }
            if [ -r "$IP_ACTIVE" ]; then
                while IFS= read -r CAT; do
                    [ -n "$CAT" ] || continue
                    FILE="$IP_CATALOG/$CAT.cidr"
                    [ -r "$FILE" ] || continue
                    CIDR="$(ip_matches_file "$VALUE" "$FILE")"
                    [ -n "$CIDR" ] && printf '%s|%s\n' "$CAT" "$CIDR" >> "$MATCHES_FILE"
                done < "$IP_ACTIVE"
            fi
            MATCHES_JSON="$(head -n 40 "$MATCHES_FILE" | "$JQ" -Rsc 'split("\n")|map(select(length>0)|split("|")|{category:.[0],cidr:.[1]})')"

            OWNED_CIDR=""
            if [ -r "$IP_OWNED" ]; then OWNED_CIDR="$(ip_matches_file "$VALUE" "$IP_OWNED")"; fi
            CONFIGURED=false
            ROUTE_INTERFACE=""
            if [ -n "$OWNED_CIDR" ]; then
                NET="${OWNED_CIDR%/*}"; PREFIX="${OWNED_CIDR#*/}"; MASK="$(prefix_mask "$PREFIX")"
                if [ -n "${VWARD_TUNNEL_DEVICE:-}" ] && grep -Fqx "ip route $NET $MASK $VWARD_TUNNEL_DEVICE auto" "$RUNCFG"; then
                    CONFIGURED=true
                    ROUTE_INTERFACE=$VWARD_TUNNEL_DEVICE
                fi
            fi
            rm -f "$MATCHES_FILE"
            MATCHES_FILE=""

            ROUTER_ROUTES_JSON=$(router_routes_json "$VALUE")
            "$JQ" -n --arg type ip --arg value "$VALUE" --arg owned "$OWNED_CIDR" --arg iface "$ROUTE_INTERFACE" \
              --argjson matches "$MATCHES_JSON" --argjson configured "$CONFIGURED" --argjson router_routes "$ROUTER_ROUTES_JSON" \
              '{ok:true,type:$type,value:$value,policy_matches:$matches,owned_cidr:$owned,configured_route:$configured,interface:$iface,router_routes:$router_routes,client_path_verified:false}'
            ;;
        group)
            case "$VALUE" in
                ''|*[!A-Za-z0-9._-]*)
                    echo '{"ok":false,"error":"invalid_group"}'
                    exit 0
                    ;;
            esac
            GROUP_NAME="$(awk -v wanted="$VALUE" '$1=="object-group" && $2=="fqdn" && tolower($3)==tolower(wanted){print $3; exit}' "$RUNCFG")"
            [ -n "$GROUP_NAME" ] || {
                echo '{"ok":false,"error":"group_not_found"}'
                exit 0
            }
            MEMBER_COUNT="$(awk -v wanted="$GROUP_NAME" '
                $1=="object-group" && $2=="fqdn" {g=$3; next}
                $1=="!" {g=""; next}
                g==wanted && $1=="include" {n++}
                END{print n+0}
            ' "$RUNCFG")"
            MEMBERS_JSON="$(awk -v wanted="$GROUP_NAME" '
                $1=="object-group" && $2=="fqdn" {g=$3; next}
                $1=="!" {g=""; next}
                g==wanted && $1=="include" {print $2}
            ' "$RUNCFG" | sort -u | head -n 100 | "$JQ" -Rsc 'split("\n")|map(select(length>0))')"
            ROUTES_JSON="$(awk -v g="$GROUP_NAME" '$1=="route" && $2=="object-group" && $3==g {print $4}' "$RUNCFG" | sort -u | "$JQ" -Rsc 'split("\n")|map(select(length>0))')"
            "$JQ" -n --arg type group --arg value "$VALUE" --arg group "$GROUP_NAME" \
              --argjson member_count "$MEMBER_COUNT" --argjson members "$MEMBERS_JSON" --argjson routes "$ROUTES_JSON" \
              '{ok:true,type:$type,value:$value,group:$group,member_count:$member_count,members:$members,routes:$routes}'
            ;;
        *)
            echo '{"ok":false,"error":"invalid_probe_type"}'
            ;;
    esac
    exit 0
fi


if [ "$ACTION" = lists-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    SUMMARY=false
    if [ "$(qget view)" = summary ]; then
        SUMMARY=true
        RUNNING="$(overview_router_sections)" || { echo '{"ok":false,"error":"router_config_unavailable"}'; exit 0; }
    else
        RUNNING="$(ndm_cached running "$CONFIG_TTL" "show running-config")"
    fi
    [ -n "$RUNNING" ] || { echo '{"ok":false,"error":"router_config_unavailable"}'; exit 0; }
    LISTS_CONF=${VWARD_DOMAIN_LISTS_CONF:-$CONFIG_ETC/route-engine/domain-lists.conf}
    LISTS_STATE=$CONFIG_ETC/route-engine/domain-lists
    LD_LISTS=$(find "$LISTS_STATE.dns" -maxdepth 1 -type f 2>/dev/null | sed 's#.*/##' | "$JQ" -Rn '[inputs | select(length > 0)]')
    [ -n "$LD_LISTS" ] || LD_LISTS='[]'
    LD_STATE=not_configured
    LD_URL=$(awk -F= '$1=="SMARTDNS_URL" {print substr($0,index($0,"=")+1); exit}' "$CONFIG_ETC/smartdns.conf" 2>/dev/null)
    # The owner's switch «Smart DNS» off (owner 08.11): the «DNS» mode is not offered, the server is not asked.
    LD_SW=; read -r LD_SW 2>/dev/null < "${VWARD_SMARTDNS_SWITCH:-$CONFIG_ETC/smartdns.switch}" || :
    if [ "$LD_SW" != 1 ]; then
        LD_STATE=off
    elif [ -n "$LD_URL" ]; then
        LD_STATE=unknown
        if [ "$SUMMARY" = false ] && command -v vward_doh_alive >/dev/null 2>&1; then
            VWARD_DOH_ALIVE_MT=4 vward_doh_alive "$LD_URL"; LD_RC=$?
            case "$LD_RC" in 0) LD_STATE=ready ;; 1) LD_STATE=dead ;; esac
        fi
    fi
    LD_URL=
    WATCHED="$(awk -F= '$1 ~ /^watch\./ && $2 == "1" {print substr($1, 7)}' "$LISTS_CONF" 2>/dev/null | "$JQ" -Rn '[inputs | select(length > 0)]')"
    RETURNS="$(ls "$LISTS_STATE" 2>/dev/null | "$JQ" -Rn '[inputs | select(length > 0)]')"
    # Lists VWARD manages (r-lists, owner 2026-11-01): taken under management by the owner
    # (managed.G=1), or already switched by the owner through VWARD (a watch key or a saved
    # route). Neither a number nor a name proves it; every other list is not VWARD's.
    MANAGED="$({ awk -F= '($1 ~ /^managed\./ && $2 == "1") {print substr($1, 9)} ($1 ~ /^watch\./) {print substr($1, 7)}' "$LISTS_CONF" 2>/dev/null
        ls "$LISTS_STATE" 2>/dev/null; } | sort -u | "$JQ" -Rn '[inputs | select(length > 0)]')"
    UNMANAGED="$(awk -F= '$1 ~ /^managed\./ && $2 == "0" {print substr($1, 9)}' "$LISTS_CONF" 2>/dev/null | "$JQ" -Rn '[inputs | select(length > 0)]')"
    [ -n "$MANAGED" ] || MANAGED='[]'
    [ -n "$UNMANAGED" ] || UNMANAGED='[]'
    AUTO="$(grep -h '|LIST_AUTO_VPN|' "${VWARD_ROUTE_EVENTS_LOG:-/opt/var/log/vward-route-engine-events.log}" 2>/dev/null | tail -n 50 |
        awk -F'|' 'NF >= 4 {print $4 "\t" $1 "\t" $3}' | "$JQ" -Rn '[inputs | split("\t") | {(.[0]): {at: .[1], host: .[2]}}] | add // {}')"
    [ -n "$WATCHED" ] || WATCHED='[]'
    [ -n "$RETURNS" ] || RETURNS='[]'
    [ -n "$AUTO" ] || AUTO='{}'
    # Addresses Keenetic learned for each group from DNS answers: 0 on a used list
    # means its domains' queries do not pass the router's DNS.
    # The answer lists every learned address (hundreds of KB on a busy router):
    # only the per-group counts are kept.
    fqdn_counts() { awk '$1 == "group-name:" {g = $2} $1 == "ipv4-addresses-count:" && g != "" {print g "\t" $2; g = ""}'; }
    if [ "$SUMMARY" = false ]; then
        ADDRS="$(ndm_cached_bg fqdn-counts 120 "show object-group fqdn" fqdn_counts |
            "$JQ" -Rn '[inputs | split("\t") | {(.[0]): (.[1] | tonumber? // null)}] | add // {}' 2>/dev/null)"
    fi
    [ -n "$ADDRS" ] || ADDRS='{}'
    # G name / N name description / I name domain / R name target / D domain (Smart DNS)
    printf '%s\n' "$RUNNING" | awk '
        /^vward-snapshot-at [0-9]+$/ {print "T\t" $2; next}
        /^object-group fqdn / {cur = $3; print "G\t" cur "\t"; next}
        /^!/ {cur = ""; ctx = 0}
        /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)}
        cur != "" && $1 == "description" {d = $0; sub(/^[ \t]*description[ \t]*/, "", d); gsub(/"/, "", d); print "N\t" cur "\t" d}
        cur != "" && $1 == "include" {print "I\t" cur "\t" tolower($2)}
        ctx && $1 == "route" && $2 == "object-group" {print "R\t" $3 "\t" $4}
        ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {print "D\t" tolower($NF)}
        # A one-address route has no mask in Keenetic («ip route 1.2.3.4 OpkgTun2 auto»): it fell
        # under «auto» and the tunnel page showed one subnet fewer than the Overview (199 / 200).
        /^ip route [0-9]/ && $4 ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$/ && NF >= 5 {print "S\t" $5 "\t" $3 "\t" $4; next}
        /^ip route [0-9]/ && NF >= 4 {print "S\t" $4 "\t" $3 "\t255.255.255.255"}
    ' | { cat; command -v vward_agh_smartdns_domains >/dev/null 2>&1 && vward_agh_smartdns_domains | sed 's/^/A\t/'; } | "$JQ" -Rn --argjson summary "$SUMMARY" --arg tun "${VWARD_TUNNEL_INTERFACE:-}" --arg dev "${VWARD_TUNNEL_DEVICE:-}" --arg wan "${VWARD_WAN_INTERFACE:-}" \
        --argjson guard "$([ "$(awk -F= '$1 == "smartdns_guard" {print $2; exit}' "$LISTS_CONF" 2>/dev/null)" = 0 ] && echo false || echo true)" \
        --arg dns_state "$LD_STATE" --argjson dns_lists "$LD_LISTS" \
        --argjson watched "$WATCHED" --argjson managed "$MANAGED" --argjson unmanaged "$UNMANAGED" --argjson returns "$RETURNS" --argjson auto "$AUTO" --argjson addrs "$ADDRS" '
        def bits: {"255":8,"254":7,"252":6,"248":5,"240":4,"224":3,"192":2,"128":1,"0":0}[.] // 0;
        reduce (inputs | split("\t")) as $r ({g: {}, order: [], r: {}, doh: [], agh: [], s: {}, stale_at: null};
            if $r[0] == "T" then .stale_at = ($r[1] | tonumber)
            elif $r[0] == "G" then (if .g[$r[1]] then . else .g[$r[1]] = {description: "", domains: []} | .order += [$r[1]] end)
            elif $r[0] == "N" then .g[$r[1]].description = $r[2]
            elif $r[0] == "I" then .g[$r[1]].domains += [$r[2]]
            elif $r[0] == "R" then .r[$r[1]] = (.r[$r[1]] // $r[2])
            elif $r[0] == "D" then .doh += [$r[1]]
            elif $r[0] == "A" then .agh += [$r[1]]
            elif $r[0] == "S" then .s[$r[1]] += [$r[2] + "/" + ($r[3] | split(".") | map(bits) | add | tostring)]
            else . end)
        # Keenetic keeps at most 8 DoH rows; AdGuard Home has no such limit.
        | .keenetic = .doh | .doh = (reduce (.doh + .agh)[] as $d ([]; if index([$d]) then . else . + [$d] end))
        | . as $s
        | {ok: true, tunnel: $tun, doh_used: ($s.keenetic | length), doh_limit: 8, smartdns_domains: $s.doh, smartdns_guard: $guard, smartdns_state: $dns_state,
           smartdns_sources: {keenetic: $s.keenetic, adguard: ($s.agh | unique)},
           subnets: ($s.s | with_entries(.value |= .[:300])), subnet_counts: ($s.s | with_entries(.value |= length)),
           lists: [$s.order[] | select(. != "AdaptiveAuto") | . as $n | $s.g[$n] as $l | ($s.r[$n] // "") as $t |
             {name: $n, description: $l.description, count: ($l.domains | length), domains: $l.domains[:200], route: $t,
              via: (if $t == "" then "none" elif $t == $tun or $t == $dev then "vpn" elif $t == "ISP" or $t == $wan then "bypass" else "other" end),
              doh: [$s.doh[] as $d | select(any($l.domains[] as $i | $d == $i or ($d | endswith("." + $i)); .)) | $d],
              # Smart DNS answers every domain with one proxy address: one such domain in a
              # tunnel list sends that address - and every Smart DNS service - into the tunnel.
              smartdns_conflict: ((($t == $tun or $t == $dev) and $t != "") and
                any($s.doh[] as $d | $l.domains[] as $i | $d == $i or ($d | endswith("." + $i)) or ($i | endswith("." + $d)); .)),
              watch: ($watched | index([$n]) != null), returnable: ($returns | index([$n]) != null), dns_mode: ($dns_lists | index([$n]) != null),
              managed: (($managed | index([$n]) != null) and ($unmanaged | index([$n]) == null)),
              auto: ($auto[$n] // null), addresses: ($addrs[$n] // null)}]}
        | if $summary then {ok, stale_at: $s.stale_at, subnet_counts, lists: [.lists[] | {name, description, count, route, via, auto, smartdns_conflict}]} else . end'
    exit 0
fi

# services-data: the services catalog (iplist) without its domains - one service's
# domains with ?id= - and the services switched on.
# Unfinished service operations (fix.35.4): what blocks every service change with
# service_recovery_required, read from the files (no helper run): id, what it was, since when, its
# lists, whether it still runs, and whether Smart DNS rows or an owner's edit are involved. The
# Panel's «Проверить и завершить» asks the helper (service-recover), which compares the router.
svc_recovery_json() {
    SR_ROOT="${VWARD_CONSOLE_BACKUP_DIR:-/opt/var/backups/vward/console-config}/service-transactions"
    for SR_P in "$SR_ROOT"/txn.*/pending; do
        [ -f "$SR_P" ] || continue
        SR_D=${SR_P%/pending}; SR_ID=${SR_D##*/}
        case "$SR_ID" in txn.[A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9]) ;; *) continue ;; esac
        SR_PID="$(cat "$SR_D/pid" 2>/dev/null)"; SR_LIVE=0
        case "$SR_PID" in ''|*[!0-9]*) ;; *) ! kill -0 "$SR_PID" 2>/dev/null || SR_LIVE=1 ;; esac
        SR_AT="$(date -r "$SR_P" '+%Y-%m-%dT%H:%M:%S%z' 2>/dev/null)"
        SR_OP="$(head -n 1 "$SR_D/op" 2>/dev/null | tr -cd 'A-Za-z0-9 ._@:-' | cut -c1-80)"
        SR_G="$(grep -E '^[A-Za-z0-9_.-]{1,64}$' "$SR_D/groups" 2>/dev/null | head -n 10 | tr '\n' ' ')"
        SR_DNS=0; for SR_F in "$SR_D"/dns-risk.*; do [ ! -f "$SR_F" ] || SR_DNS=$((SR_DNS + 1)); done
        SR_FOR=0; for SR_F in "$SR_D"/foreign.*; do [ ! -f "$SR_F" ] || SR_FOR=$((SR_FOR + 1)); done
        printf '%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$SR_ID" "$SR_OP" "$SR_AT" "$SR_G" "$SR_LIVE" "$SR_DNS" "$SR_FOR"
    done > "${SR_TMP:=$(mktemp /tmp/vward-console-svrec.XXXXXX 2>/dev/null || echo /dev/null)}"
    # What differs from before each one (fix.35.5): only when one is pending, from the helper,
    # which compares the router - lists, domains added/removed, routes, titles; no addresses.
    SR_DET=
    if [ -s "$SR_TMP" ] && [ -x "$CONFIG_HELPER" ]; then
        SR_DET="$("$CONFIG_HELPER" service-recover status 2>/dev/null | grep -E '^info\.(txn|diff|dns)=' | head -n 120)"
    fi
    "$JQ" -Rnc --arg det "$SR_DET" '
        ($det | split("\n") | map(select(startswith("info.txn=")) | ltrimstr("info.txn=") | split("|")
            | {key: .[0], value: {state: .[3], why: (.[5] // "")}}) | from_entries) as $st
        | ($det | split("\n") | map(select(startswith("info.diff=")) | ltrimstr("info.diff=") | split("|")
            | {id: .[0], group: .[1], added: (.[2] | tonumber? // 0), removed: (.[3] | tonumber? // 0),
               route_before: .[4], route_now: .[5], title: (.[6] // "")})) as $diff
        | [inputs | split("\t") | select(length == 7) | . as $r | {id: .[0], op: .[1], since: .[2],
        groups: (.[3] | split(" ") | map(select(length > 0))), running: (.[4] == "1"), dns: (.[5] | tonumber), other_change: (.[6] | tonumber),
        state: ($st[$r[0]].state // null), why: ($st[$r[0]].why // null),
        diff: [$diff[] | select(.id == $r[0]) | del(.id)]}
        + (if ($r[1] | startswith("ai ")) then {dns_diff: [$det | split("\n")[] | select(startswith("info.dns=")) | ltrimstr("info.dns=") | split("|") | select(.[0] == $r[0]) | {action: .[1], domain: .[2], store: .[3]}]} else {} end)]' "$SR_TMP"
    [ "$SR_TMP" = /dev/null ] || rm -f "$SR_TMP"
    SR_TMP=
}
if [ "$ACTION" = services-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    SV_FETCHED=${VWARD_SERVICES_FETCHED:-/opt/var/lib/vward/services/catalog.json}
    SV_BUNDLED=${VWARD_SERVICES_BUNDLED:-/opt/share/vward/console/services-catalog.json}
    SV_FROM=daily SV_CAT=$SV_FETCHED
    "$JQ" -e '.schema == 1 and (.services | length) > 0' "$SV_CAT" >/dev/null 2>&1 || { SV_FROM=bundled SV_CAT=$SV_BUNDLED; }
    "$JQ" -e '.schema == 1' "$SV_CAT" >/dev/null 2>&1 || { echo '{"ok":false,"error":"services_unavailable"}'; exit 0; }
    SV_ID="$(qget id)"
    if [ -n "$SV_ID" ]; then
        printf '%s\n' "$SV_ID" | grep -Eq '^[a-z0-9][a-z0-9.@_-]{0,62}$' || { echo '{"ok":false,"error":"invalid_service"}'; exit 0; }
        "$JQ" -c --arg i "$SV_ID" '[.services[] | select(.id == $i)][0] as $s | if $s then {ok: true, id: $s.id, title: $s.title, domains: $s.domains} else {ok: false, error: "unknown_service"} end' "$SV_CAT"
        exit 0
    fi
    SV_ON="$(awk -F'\t' 'NF >= 3 {print $1 "\t" $2 "\t" $3}' "$CONFIG_ETC/services/enabled.tsv" 2>/dev/null |
        "$JQ" -Rn '[inputs | split("\t") | {id: .[0], group: .[1], tunnel: .[2]}]')"
    [ -n "$SV_ON" ] || SV_ON='[]'
    SV_CHECKED="$(date -r "$SV_FETCHED" '+%Y-%m-%dT%H:%M:%S%z' 2>/dev/null)"
    # Categories pinned to a tunnel, and the last check of the services on «Автоматически».
    SV_PINS="$(cat "$CONFIG_ETC/services/categories.tsv" 2>/dev/null)"
    SV_PROBE="$(cat "${VWARD_TUNNEL_SERVICES_DIR:-/tmp/vward-tunnel-services}/state.tsv" 2>/dev/null)"
    SV_REC="$(svc_recovery_json)"; [ -n "$SV_REC" ] || SV_REC='[]'
    "$JQ" -c --arg from "$SV_FROM" --arg checked "$SV_CHECKED" --argjson on "$SV_ON" --arg pins "$SV_PINS" --arg probe "$SV_PROBE" --argjson recovery "$SV_REC" '
        {ok: true, from: $from, checked: $checked, source: .source, source_url: .source_url, license: .license,
         revision: .revision, updated: .updated, limit: .limit, categories: .categories,
         services: [.services[] | {id, title, category, count: (.domains | length), too_big: (.too_big // false)}],
         enabled: $on, recovery: $recovery,
         category_tunnels: [$pins | split("\n")[] | split("\t") | select(length == 2 and (.[1] | length) > 0) | {category: .[0], tunnel: .[1]}],
         probe: [$probe | split("\n")[] | split("\t") | select(length == 6) |
           {id: .[0], group: .[1], tunnel: .[2], at: (.[4] | tonumber? // null), action: .[5],
            results: [.[3] | split(",")[] | split(":") | select(length == 3) | {via: .[0], verdict: .[1], ms: (.[2] | tonumber? // null)}]}]}' "$SV_CAT"
    exit 0
fi

# ai-data: the AI services of the catalog and each one's way - VPN (its list goes through a
# tunnel), Smart DNS (its main domain answered by Smart DNS) or the provider; and Smart DNS
# itself: where it is kept and the server's host. A server's path (it may hold a personal
# token) never leaves the router.
# The hosts of shared platforms (the same list as in vward-console-config.sh, a test keeps them equal).
AI_SHARED=" google.com googleapis.com gstatic.com microsoft.com microsoftapp.net live.net msedge.net a-msedge.net azureedge.net github.com githubusercontent.com amazonaws.com cloudfront.net cloudflare.com cloudflareaccess.com facebook.com fbcdn.net apple.com akamaized.net fastly.net fastly-edge.com datadoghq.com auth0.com adjust.com cloudinary.com appspot.com cloudfunctions.net todesktop.com "
if [ "$ACTION" = ai-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    SV_CAT=${VWARD_SERVICES_FETCHED:-/opt/var/lib/vward/services/catalog.json}
    "$JQ" -e '.schema == 1 and (.services | length) > 0' "$SV_CAT" >/dev/null 2>&1 || SV_CAT=${VWARD_SERVICES_BUNDLED:-/opt/share/vward/console/services-catalog.json}
    "$JQ" -e '.schema == 1' "$SV_CAT" >/dev/null 2>&1 || { echo '{"ok":false,"error":"services_unavailable"}'; exit 0; }
    AI_RUN="$(ndm_cached running "$CONFIG_TTL" "show running-config")"
    AI_REFERENCE_TOKEN="$(printf '%s\n' "$AI_RUN" | awk '/^[^ \t!]/ {c=($1=="dns-proxy" || ($1=="object-group" && $2=="fqdn"))} c {print} /^!/ {c=0}' | sha256sum | cut -d' ' -f1)"
    AI_CLAIMS=
    for AI_CLAIM in "$CONFIG_ETC"/services/owned/*; do
        [ ! -e "$AI_CLAIM" ] && [ ! -L "$AI_CLAIM" ] || AI_CLAIMS="$AI_CLAIMS ${AI_CLAIM##*/}"
    done
    # Smart DNS domains: Keenetic's own lines (domain, server host) and AdGuard Home's.
    AI_DOH="$(printf '%s\n' "$AI_RUN" | awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {h = $3; sub(/^https:\/\//, "", h); sub(/[\/:].*$/, "", h); print tolower($NF) "\t" h}')"
    AI_AGH="$(command -v vward_agh_smartdns_domains >/dev/null 2>&1 && vward_agh_smartdns_domains | head -n 400)"
    # Where Smart DNS domains go (fix.32): auto (AdGuard Home when it works), keenetic, agh.
    AI_CONF=${VWARD_SMARTDNS_CONF:-$CONFIG_ETC/smartdns.conf}
    AI_STORE="$(awk -F= '$1 == "SMARTDNS_STORE" {print $2; exit}' "$AI_CONF" 2>/dev/null)"
    case "$AI_STORE" in keenetic|agh) ;; *) AI_STORE=auto ;; esac
    AI_OWN="$(awk -F= '$1 == "SMARTDNS_URL" {u = substr($0, index($0, "=") + 1); sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); print u; exit}' "$AI_CONF" 2>/dev/null)"
    # Does the server answer (01.11.2026: the subscription ended, the domains stopped resolving): the
    # owner's own server, else the one Keenetic's lines and AdGuard Home's rows use most. 5 min cache.
    AI_ALIVE=""
    AI_SD_ON=false
    AI_SW=; read -r AI_SW 2>/dev/null < "${VWARD_SMARTDNS_SWITCH:-$CONFIG_ETC/smartdns.switch}" || :
    [ "$AI_SW" != 1 ] || AI_SD_ON=true
    AI_URL="$(awk -F= '$1 == "SMARTDNS_URL" {print substr($0, index($0, "=") + 1); exit}' "$AI_CONF" 2>/dev/null)"
    [ -n "$AI_URL" ] || AI_URL="$({ printf '%s\n' "$AI_RUN" | awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "https" && $2 == "upstream" && $(NF-1) == "domain" {print $3}'
        command -v vward_agh_smartdns_urls >/dev/null 2>&1 && vward_agh_smartdns_urls; } | sort | uniq -c | sort -rn | awk 'NR == 1 {print $2}')"
    if [ "$AI_SD_ON" != true ]; then
        AI_ALIVE=off
    elif [ -n "$AI_URL" ] && command -v vward_doh_alive >/dev/null 2>&1; then
        VWARD_DOH_ALIVE_MT=${VWARD_DOH_ALIVE_MT:-4} vward_doh_alive "$AI_URL"
        case $? in 0) AI_ALIVE=yes ;; 1) AI_ALIVE=no ;; *) AI_ALIVE=unknown ;; esac
    fi
    # Why it does not answer, in words of the probe (curl:N, http:N, dns:...; never the address).
    AI_ALIVE_WHY="$(printf '%s' "${VWARD_DOH_ALIVE_WHY:-}" | tr -cd 'a-z0-9:')"
    # Which server that answer is about (its host only), and the host of every AdGuard Home row:
    # the Panel lists each server still in use with its own «Убрать» (fix.35.3: rows of an expired
    # server stayed after its own address was gone, and no button was left to take them out).
    AI_ALIVE_HOST="$(printf '%s\n' "$AI_URL" | awk '{u = $0; sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); print tolower(u); exit}')"
    AI_AGH_HOSTS="$(command -v vward_agh_smartdns_urls >/dev/null 2>&1 && vward_agh_smartdns_urls | head -n 400 | awk '{u = $0; sub(/^https:\/\//, "", u); sub(/[\/:].*$/, "", u); print tolower(u)}')"
    AI_URL=
    AI_ON="$(awk -F'\t' 'NF >= 3 {print $1 "\t" $2 "\t" $3}' "$CONFIG_ETC/services/enabled.tsv" 2>/dev/null)"
    # The services waiting for room in Smart DNS (op_ai), and whether AdGuard Home runs.
    AI_WAIT="$(grep -E '^[a-z0-9][a-z0-9.@_-]{0,62}$' "${VWARD_AI_WAIT:-$CONFIG_ETC/smartdns-wait}" 2>/dev/null | head -n 50)"
    AI_AGH_RUN=false; "${VWARD_PIDOF_BIN:-pidof}" AdGuardHome >/dev/null 2>&1 && AI_AGH_RUN=true
    AI_CAP='AdGuard Home	0	0	not_installed	unknown'
    if command -v vward_smartdns_storage >/dev/null 2>&1; then AI_CAP="$(vward_smartdns_storage)"; fi
    AI_CAP_SUPPORTED="$(printf '%s\n' "$AI_CAP" | cut -f2)"
    AI_CAP_AVAILABLE="$(printf '%s\n' "$AI_CAP" | cut -f3)"
    AI_CAP_WHY="$(printf '%s\n' "$AI_CAP" | cut -f4)"
    AI_HANDLER="$(printf '%s\n' "$AI_CAP" | cut -f5)"
    AI_STORE_TARGET=$AI_STORE
    if [ "$AI_STORE" = auto ]; then
        AI_STORE_TARGET=keenetic; [ "$AI_CAP_AVAILABLE" != 1 ] || AI_STORE_TARGET=agh
    elif [ "$AI_STORE" = agh ] && [ "$AI_CAP_AVAILABLE" != 1 ]; then AI_STORE_TARGET=unavailable; fi
    AI_SNAPSHOT_OK=false; printf '%s\n' "$AI_RUN" | grep -qx 'dns-proxy' && AI_SNAPSHOT_OK=true
    AI_DOH_CATALOG=$({ [ ! -x "$CONFIG_HELPER" ] || "$CONFIG_HELPER" doh-catalog show 2>/dev/null; } |
        "$JQ" -cs 'if length == 1 and (.[0].ok == true) and (.[0].servers | type) == "array" then .[0] else null end' 2>/dev/null)
    [ -n "$AI_DOH_CATALOG" ] || AI_DOH_CATALOG=null
    AI_ROUTES="$(printf '%s\n' "$AI_RUN" | awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" {print $3 "\t" $4}')"
    # Every domain list with its includes and title (fix.35.3): a service's domains may be sent by
    # another list (a manual one, «ChatGPT OpenAI (ISP)» through VPN 02.11) - the page shows it.
    AI_INC="$(printf '%s\n' "$AI_RUN" | awk '/^object-group fqdn / {g = $3; next} /^!/ {g = ""}
        g != "" && $1 == "include" {print g "\t" tolower($2)}
        g != "" && $1 == "exclude" {print g "\t!" tolower($2)}
        g != "" && $1 == "description" {sub(/^[ \t]*description[ \t]+/, ""); gsub(/["\t]/, ""); print g "\t#" $0}' | head -n 4000)"
    "$JQ" -c --arg doh "$AI_DOH" --arg agh "$AI_AGH" --arg own "$AI_OWN" --arg on "$AI_ON" --arg routes "$AI_ROUTES" --arg wait "$AI_WAIT" --arg inc "$AI_INC" --arg wan "${VWARD_WAN_INTERFACE:-}" \
        --argjson recovery "$(svc_recovery_json || echo '[]')" \
        --argjson agh_run "$AI_AGH_RUN" --arg shared "$AI_SHARED" --arg store "$AI_STORE" --arg alive "$AI_ALIVE" \
        --arg alive_host "$AI_ALIVE_HOST" --arg agh_hosts "$AI_AGH_HOSTS" --arg alive_why "$AI_ALIVE_WHY" \
        --arg cap_supported "$AI_CAP_SUPPORTED" --arg cap_available "$AI_CAP_AVAILABLE" --arg cap_why "$AI_CAP_WHY" --arg handler "$AI_HANDLER" --arg store_target "$AI_STORE_TARGET" --argjson snapshot_ok "$AI_SNAPSHOT_OK" \
        --arg reference_token "$AI_REFERENCE_TOKEN" --arg claims "$AI_CLAIMS" --arg default_tunnel "${VWARD_TUNNEL_INTERFACE:-}" \
        --argjson smartdns_on "$AI_SD_ON" --argjson doh_catalog "$AI_DOH_CATALOG" \
        --argjson domain_guard "$([ "$(awk -F= '$1 == "smartdns_guard" {print $2; exit}' "${VWARD_DOMAIN_LISTS_CONF:-$CONFIG_ETC/route-engine/domain-lists.conf}" 2>/dev/null)" = 0 ] && echo false || echo true)" \
        --argjson agh_on "$([ -r "${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}" ] && echo true || echo false)" '
        ($doh | split("\n") | map(select(length > 0) | split("\t"))) as $k
        | ($agh | split("\n") | map(select(length > 0))) as $a
        | ($on | split("\n") | map(select(length > 0) | split("\t") | {key: .[0], value: .[1]}) | from_entries) as $groups
        | ($routes | split("\n") | map(select(length > 0) | split("\t") | {key: .[0], value: .[1]}) | from_entries) as $route
        | ($agh_hosts | split("\n") | map(select(length > 0))) as $ah
        | ($inc | split("\n") | map(select(length > 0) | split("\t"))) as $gi
        | ([$gi[] | select(.[1] | startswith("#")) | {key: .[0], value: (.[1] | ltrimstr("#"))}] | from_entries) as $title
        | ([$gi[] | select(.[1] | startswith("!") ) | [.[0], (.[1] | ltrimstr("!"))]]) as $excl
        | ([$gi[] | select((.[1] | startswith("#") or startswith("!")) | not)]) as $incl
        | ([$k[] | .[0]] + $a) as $sd
        | def under($d; $p): $d == $p or ($d | endswith("." + $p));
          def group_covers($g; $d): any($incl[]; .[0] == $g and under($d; .[1]))
            and all($excl[]; .[0] != $g or ((under($d; .[1]) or under(.[1]; $d)) | not));
          def covered($d): any($sd[]; . as $s | $d == $s or ($d | endswith("." + $s)));
          # The own main domains of a service: the same rule as ai_main in vward-console-config.sh.
          def main($id; $ds): ($id | split(".")[0]) as $b0 | (if ($b0 | length) >= 4 then $b0 else "" end) as $brand
            | [([$id] + $ds)[] | ascii_downcase | select((explode | all(. == 45 or . == 46 or (. >= 48 and . <= 57) or (. >= 97 and . <= 122))) and (split(".") | length >= 2 and all(length > 0)))] | unique
            | [.[] | . as $d | ($d | split(".")) as $l | ($l[-2:] | join(".")) as $root | ($brand != "" and ($d | contains($brand))) as $own
               | select($d == $id or $own or ($shared | contains(" " + $root + " ") | not) or ($id | contains($root)))
               | {d: $d, k: (if $d == $id then 0 elif $own then 1 elif ($l | length) == 2 then 2 else 3 end), n: ($l | length)}]
            | sort_by(.k, .n, .d) | map(.d)
            | reduce .[] as $d ([]; if any(.[]; . as $k | $d | endswith("." + $k)) then . else . + [$d] end) | .[:4];
        {ok: true, smartdns_enabled: $smartdns_on, evidence: "configuration", client_path_verified: false, recovery: $recovery, reference_token: $reference_token,
         smartdns: {store: $store, catalog: $doh_catalog, keenetic: ($k | length), keenetic_max: 8, agh: $agh_on, agh_running: $agh_run, agh_domains: ($a | length),
                    domain_inventory: {observed: $snapshot_ok, guard: $domain_guard, domains: ($sd | unique), sources: {keenetic: ([$k[] | .[0]] | unique), adguard: ($a | unique)}, legacy_limit_possible: (($a | length) >= 400)},
                    storage: {component: "AdGuard Home", supported: ($cap_supported == "1"), available: ($cap_available == "1"), reason: $cap_why, handler: $handler, target: $store_target},
                    waiting: ($wait | split("\n") | map(select(length > 0))),
                    servers: ([$k[] | .[1]] + $ah + (if $own == "" then [] else [$own] end) | unique), own: $own, alive: $alive,
                    alive_host: $alive_host, alive_why: $alive_why,
                    server_rows: ([$k[] | .[1]] + $ah + (if $own == "" then [] else [$own] end) | unique
                      | map(. as $h | {host: $h, own: ($h == $own), keenetic: ([$k[] | select(.[1] == $h)] | length),
                                       agh: ([$ah[] | select(. == $h)] | length)}))},
         services: [.services[] | select(.category == "ai") | . as $s
           | main($s.id; $s.domains) as $roots
           | ($groups[$s.id] // "") as $g
           | ([$incl[] | . as $i | select(($route[$i[0]] // "") != "")
               | select(any($s.domains[]; . as $d | select(under($d; $i[1]) or under($i[1]; $d))
                   | (if under($d; $i[1]) then $d else $i[1] end) as $part
                   | all($excl[]; .[0] != $i[0] or (under($part; .[1]) | not)))) | .[0]] | unique
               | map(. as $pg | {group: ., title: ($title[.] // ""), route: (if $route[.] == "ISP" or ($wan != "" and $route[.] == $wan) then "ISP" else $route[.] end),
                    members: [$incl[] | select(.[0] == $pg) | .[1]],
                    excluded: [$excl[] | select(.[0] == $pg) | .[1]],
                    reference: ($g == "" and $pg != "AdaptiveAuto" and $route[$pg] == $default_tunnel and ($claims | split(" ") | index($pg)) == null
                      and all($excl[]; .[0] != $pg) and all($s.domains[]; group_covers($pg; .))
                      and all($s.domains[]; covered(.) | not))})) as $paths
           | (any($paths[]; .route != "ISP")) as $vpn
           | (any($paths[]; .route == "ISP")) as $isp
           | (any($roots[]; covered(.))) as $some_dns
           | ([$s.domains[] | . as $d | select(any($paths[]; group_covers(.group; $d)))] | length) as $routed
           | (if ($snapshot_ok | not) then "unknown" elif ([$paths[].route] | unique | length) > 1 then "mixed" elif $vpn and ($isp or $some_dns or $routed < ($s.domains | length)) then "mixed" elif $vpn then "vpn"
              elif ($roots | length) > 0 and all($roots[]; covered(.)) then "dns" elif $some_dns then "mixed" else "isp" end) as $effective
           | {id: $s.id, title: $s.title, domain: ($s.domains[0] // $s.id), roots: $roots,
              via: (if $g != "" then "vpn" elif ($roots | length) > 0 and all($roots[]; covered(.)) then "dns" else "isp" end),
              selected: (if $g != "" then "vpn" elif ($roots | length) > 0 and all($roots[]; covered(.)) then "dns" elif $effective == "isp" then "isp" else null end),
              effective: $effective, paths: $paths, coverage: {routed: $routed, catalog: ($s.domains | length)},
              tunnel: (if $g != "" then ($route[$g] // "") else "" end),
              lists: [$paths[] | select(.group != $g)]}]}' "$SV_CAT"
    exit 0
fi
# Redacted additional endpoints. The legacy one-server path remains compatible.
if [ "$ACTION" = doh-catalog ]; then
    header_json
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    "$CONFIG_HELPER" doh-catalog show 2>/dev/null || echo '{"ok":false,"error":"helper_failed"}'
    exit 0
fi

# Product intent is independent of the tagged Linux lab or native client admission.
if [ "$ACTION" = doh-intent ]; then
    header_json
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    case "${REQUEST_METHOD:-GET}" in
      GET)
        di_reply=$("$CONFIG_HELPER" doh-intent show 2>/dev/null)
        # Read only the existing stock auto-scoped DNS receipt. No ndmc, TLS,
        # DNS probes, profile writes or device routing changes from the panel.
        di_root=${VWARD_ROOT_PREFIX:-}; di_dir=$di_root/tmp/vward-dns-auto
        di_front=$di_root/tmp/vward-dns-front/doh-observation
        if { [ -f "$di_dir/doh-dns-fallback" ] || [ -f "$di_front" ]; } && di_bin=$(part_dns_binary) && [ -x "$di_bin" ]; then
            di_obs=; di_count=0
            # Atomic producer renames must not slip through between the two
            # independent reads. Compare inode and bounded content without
            # parsing or exposing receipt fields. Firmware BusyBox supports
            # ls/wc/sha256sum; do not assume GNU stat formatting.
            di_stamp() {
                for f in "$di_dir/doh-dns-fallback" "$di_front"; do
                    if [ -e "$f" ] || [ -L "$f" ]; then
                        [ -f "$f" ] && [ ! -L "$f" ] && [ -O "$f" ] || return 1
                        dparent=${f%/*}
                        [ -d "$dparent" ] && [ ! -L "$dparent" ] && [ -O "$dparent" ] || return 1
                        dmeta=$(LC_ALL=C ls -dln "$dparent" 2>/dev/null) || return 1
                        case "${dmeta%% *}" in d????w????|d???????w?) return 1;; esac
                        fmeta=$(LC_ALL=C ls -dln "$f" 2>/dev/null) || return 1
                        case "${fmeta%% *}" in -????w????|-???????w?) return 1;; esac
                        dsize=$(wc -c < "$f") || return 1
                        [ "$dsize" -le 16384 ] || return 1
                        dinode=$(LC_ALL=C ls -id "$f" 2>/dev/null | awk '{print $1}') || return 1
                        case "$dinode" in ''|*[!0-9]*) return 1;; esac
                        dhash=$(sha256sum < "$f") || return 1
                        printf '%s:%s:%s\n' "$dinode" "$dsize" "${dhash%% *}"
                    else printf 'missing\n'; fi
                done
            }
            di_before=$(di_stamp) || di_before=
            di_inv=$di_root/opt/share/vward/console/services-catalog.json
            di_fetch=$di_root/opt/var/lib/vward/services/catalog.json
            if [ -e "$di_fetch" ] || [ -L "$di_fetch" ]; then di_inv=$di_fetch; fi
            if [ -f "$di_dir/doh-dns-fallback" ]; then
                di_pilot=$(timeout -s KILL 2 "$di_bin" doh-fallback-status -approval-dir "$di_dir" \
                    -service-intents "$di_root/opt/etc/vward/doh-service-intents.private" \
                    -service-catalog "$di_root/opt/etc/vward/doh-catalog.private" -service-inventory "$di_inv" 2>/dev/null) || di_pilot=
                if [ -n "$di_pilot" ] && [ "${#di_pilot}" -le 8192 ] && \
                   printf '%s' "$di_pilot" | "$JQ" -e '.observed==true and .scope=="existing_bound_vpn_dns_only" and .native_route_changed==false and (.ttl_seconds|type=="number") and (.states|type=="object")' >/dev/null 2>&1; then
                    di_obs=$di_pilot; di_count=1
                elif ! printf '%s' "$di_pilot" | "$JQ" -e '.observed==false and .scope=="existing_bound_vpn_dns_only"' >/dev/null 2>&1; then
                    di_count=2
                fi
            fi
            if [ -f "$di_front" ]; then
                di_local=$(timeout -s KILL 2 "$di_bin" front-doh-status 2>/dev/null) || di_local=
                if [ -n "$di_local" ] && [ "${#di_local}" -le 8192 ] && \
                   printf '%s' "$di_local" | "$JQ" -e '.observed==true and .scope=="existing_bound_front_dns_only" and (.scope_exit=="vpn" or .scope_exit=="isp" or (.scope_exit=="mixed" and (.scope_exits|type=="object") and (.states|type=="object") and ((.scope_exits|keys)==(.states|keys)) and all(.scope_exits[]; .=="vpn" or .=="isp"))) and .native_route_changed==false and (.ttl_seconds|type=="number") and (.states|type=="object")' >/dev/null 2>&1; then
                    di_obs=$di_local; di_count=$((di_count+1))
                elif ! printf '%s' "$di_local" | "$JQ" -e '.observed==false and .scope=="existing_bound_front_dns_only"' >/dev/null 2>&1; then
                    di_count=2
                fi
            fi
            # Two fresh producers cannot be combined, even when their reported
            # names match. A fresh exact source is required, not a saved intent.
            if [ "$di_count" = 1 ] && [ -n "$di_before" ] && [ "$di_reply" = "$("$CONFIG_HELPER" doh-intent show 2>/dev/null)" ] && [ "$di_before" = "$(di_stamp)" ]; then
                di_enriched=$(printf '%s' "$di_reply" | "$JQ" -c --argjson obs "$di_obs" 'if .ok and $obs.ttl_seconds > 3 then . + {dns_observation:($obs | .ttl_seconds -= 3)} else . end') && di_reply=$di_enriched
            fi
        fi
        ;;
      POST)
        ! updater_mutation_busy && console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
        trap console_mutation_leave EXIT
        read_body 768
        form_only op service server mode revision token &&
            printf '%s' "$BODY" | awk -F '&' '{for (i=1;i<=NF;i++){k=$i;sub(/=.*/,"",k);if(!k||seen[k]++)exit 1}}' ||
            { echo '{"ok":false,"error":"invalid_request"}'; exit 0; }
        di_op=$(form_value op); di_s=$(form_value service); di_up=$(form_value server); di_m=$(form_value mode)
        di_r=$(form_value revision); di_t=$(form_value token)
        case "$di_op" in bind|clear) ;; *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0;; esac
        case "$di_r" in ''|*[!0-9]*) echo '{"ok":false,"error":"invalid_request"}'; exit 0;; esac
        case "$di_t" in *[!0-9a-f]*) echo '{"ok":false,"error":"invalid_request"}'; exit 0;; esac
        [ "${#di_t}" = 64 ] && [ "${#di_r}" -le 8 ] || { echo '{"ok":false,"error":"invalid_request"}'; exit 0; }
        case "$di_up:$di_m" in *[!a-z0-9:]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0;; esac
        di_reply=$(printf '%s:%s\n' "$di_r" "$di_t" | "$CONFIG_HELPER" doh-intent "$di_op" "$di_s" "$di_up" "$di_m" 2>/dev/null)
        ;;
      *) echo '{"ok":false,"error":"method_not_allowed"}'; exit 0;;
    esac
    case "$di_reply" in
       '{'*) printf '%s\n' "$di_reply" ;;
       *) di_e=$(printf '%s\n' "$di_reply" | tail -n 1)
          case "$di_e" in error=* ) di_e=${di_e#error=} ;; *) di_e=helper_failed;; esac
          case "$di_e" in ''|*[!a-z0-9_]*) di_e=helper_failed;; esac
          "$JQ" -cn --arg e "$di_e" '{ok:false,error:$e}' ;;
    esac
    exit 0
fi

# Only the separately built Linux lab binary can serve this API. A stock
# package always refuses activation; it never falls back to native/legacy DNS.
if [ "$ACTION" = doh-service ]; then
    header_json
    case "${REQUEST_METHOD:-GET}" in GET|POST) ;; *) echo '{"ok":false,"error":"method_not_allowed"}'; exit 0 ;; esac
    dsl_bin=${VWARD_DOH_LAB_BIN:-}; dsl_dir=${VWARD_DOH_LAB_DIR:-}
    case "$dsl_bin:$dsl_dir" in /*:/*) ;; *) echo '{"ok":false,"error":"native_admission_required"}'; exit 0 ;; esac
    [ -x "$dsl_bin" ] || { echo '{"ok":false,"error":"controller_unavailable"}'; exit 0; }
    dsl_cmd='{"op":"status"}'
    if [ "${REQUEST_METHOD:-GET}" = POST ]; then
        ! updater_mutation_busy && console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
        trap console_mutation_leave EXIT
        read_body 1024
        form_only op service server mode token revision confirm &&
            printf '%s' "$BODY" | awk -F '&' '{for (i=1;i<=NF;i++) {k=$i; sub(/=.*/,"",k); if (!k || seen[k]++) exit 1}}' ||
            { echo '{"ok":false,"error":"invalid_request"}'; exit 0; }
        dsl_op=$(form_value op); dsl_svc=$(form_value service); dsl_server=$(form_value server)
        dsl_mode=$(form_value mode); dsl_token=$(form_value token); dsl_rev=$(form_value revision)
        dsl_confirm=$(form_value confirm); dsl_ok=false
        case "$dsl_token:$dsl_rev" in *[!0-9a-f:]*) echo '{"ok":false,"error":"invalid_request"}'; exit 0 ;; esac
        case "$dsl_rev" in 0|[1-9]*) ;; *) echo '{"ok":false,"error":"invalid_request"}'; exit 0 ;; esac
        case "$dsl_rev" in *[!0-9]*) echo '{"ok":false,"error":"invalid_request"}'; exit 0 ;; esac
        [ "${#dsl_token}" -eq 64 ] && [ "${#dsl_rev}" -le 8 ] || { echo '{"ok":false,"error":"invalid_request"}'; exit 0; }
        case "$dsl_op:$dsl_confirm" in
            bind:|clear:) ;;
            bind-all:DOH_BIND_ALL) dsl_ok=true ;;
            bind-all:) echo '{"ok":false,"error":"confirmation_required"}'; exit 0 ;;
            *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
        esac
        dsl_cmd=$("$JQ" -cn --arg op "$dsl_op" --arg s "$dsl_svc" --arg upstream "$dsl_server" --arg mode "$dsl_mode" \
            --arg token "$dsl_token" --argjson rev "$dsl_rev" --argjson confirm "$dsl_ok" \
            '{op:$op,service:$s,server:$upstream,mode:$mode,token:$token,catalog_revision:$rev,confirm:$confirm}') ||
            { echo '{"ok":false,"error":"invalid_request"}'; exit 0; }
    fi
    printf '%s\n' "$dsl_cmd" | "$dsl_bin" lab-service -dir "$dsl_dir" 2>/dev/null ||
        echo '{"ok":false,"error":"controller_unavailable"}'
    exit 0
fi

# smartdns-server: the owner's own DoH server for Smart DNS without AdGuard Home. The address
# goes to the helper on stdin, never in a command line or a journal.
if [ "$ACTION" = smartdns-server ]; then
    header_json
    if [ "${REQUEST_METHOD:-GET}" = GET ]; then
        [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
        SSREAD=$("$CONFIG_HELPER" smartdns-store show 2>/dev/null) ||
            { echo '{"ok":false,"error":"verification_failed"}'; exit 0; }
        case "$SSREAD" in store=auto|store=keenetic|store=agh) ;;
            *) echo '{"ok":false,"error":"verification_failed"}'; exit 0 ;;
        esac
        "$JQ" -cn --arg store "${SSREAD#store=}" '{ok:true,store:$store}'
        exit 0
    fi
    ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    read_body 1450
    SSOP="$(form_value op)"
    case "$SSOP" in
        catalog-add|catalog-edit|catalog-remove)
            form_only op url id revision || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
            SSCID=$(form_value id); SSCREV=$(form_value revision)
            SSURL=$(form_decode url url) || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
            if [ "$SSOP" = catalog-remove ] && [ -n "$SSURL" ]; then echo '{"ok":false,"error":"invalid_value"}'; exit 0; fi
            rm -rf "${NDM_CACHE_DIR:?}" 2>/dev/null
            SSOUT="$(printf '%s\n' "$SSURL" | "$CONFIG_HELPER" doh-catalog "${SSOP#catalog-}" "$SSCREV" "$SSCID" 2>/dev/null | tail -n 1)"
            unset SSURL BODY
            case "$SSOUT" in
                result=*) "$JQ" -cn --arg r "${SSOUT#result=}" '{ok:true,result:$r}' ;;
                error=*) SSE="${SSOUT#error=}"; case "$SSE" in *[!a-z0-9_]*) SSE=helper_failed ;; esac
                         "$JQ" -cn --arg e "$SSE" '{ok:false,error:$e}' ;;
                *) echo '{"ok":false,"error":"helper_failed"}' ;;
            esac
            exit 0 ;;
    esac
    [ "${CONTENT_LENGTH:-0}" -le 512 ] || { echo '{"ok":false,"error":"invalid_body"}'; exit 0; }
    form_only op url store host || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
    if [ "$SSOP" = store ]; then
        SST="$(form_value store)"; case "$SST" in auto|keenetic|agh) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        form_only op store || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
        SSALL="$("$CONFIG_HELPER" smartdns-store "$SST" 2>/dev/null)"; SSRC=$?
        SSOUT="$(printf '%s\n' "$SSALL" | tail -n 1)"
        case "$SSOUT" in
            result=changed|result=unchanged)
                if [ "$SSRC" -eq 0 ] && [ "$(printf '%s\n' "$SSALL" | grep '^store=')" = "store=$SST" ]; then
                    "$JQ" -cn --arg r "${SSOUT#result=}" --arg store "$SST" '{ok:true,result:$r,store:$store}'
                else echo '{"ok":false,"error":"verification_failed"}'; fi ;;
            error=*) E="${SSOUT#error=}"; case "$E" in *[!a-z0-9_]*) E=helper_failed ;; esac; "$JQ" -cn --arg e "$E" '{ok: false, error: $e}' ;;
            *) echo '{"ok":false,"error":"helper_failed"}' ;;
        esac
        exit 0
    fi
    SSURL="$(form_value url | sed 's/%3[Aa]/:/g;s/%2[Ff]/\//g;s/%2[Dd]/-/g;s/%2[Ee]/./g;s/%5[Ff]/_/g;s/%7[Ee]/~/g')"
    case "$SSOP" in set|clear) ;; *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;; esac
    # clear of a server the stores still use, chosen by its host in the Panel (fix.35.3): the helper
    # finds its one address in Keenetic and AdGuard Home; the Panel never holds the address itself.
    SSHOST="$(form_value host | tr 'A-Z' 'a-z')"
    if [ -n "$SSHOST" ]; then
        [ "$SSOP" = clear ] && [ -z "$SSURL" ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        printf '%s\n' "$SSHOST" | grep -Eq '^[a-z0-9]([a-z0-9.-]{0,251}[a-z0-9])?$' || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        SSURL="host:$SSHOST"
    fi
    rm -rf "${NDM_CACHE_DIR:?}" 2>/dev/null
    SSALL="$(printf '%s\n' "$SSURL" | VWARD_SMARTDNS_SELECTOR=1 "$CONFIG_HELPER" smartdns-server "$SSOP" 2>/dev/null)"
    unset SSURL BODY
    SSOUT="$(printf '%s\n' "$SSALL" | tail -n 1)"
    # What «clear» took out of the router (counts only): keenetic:N,agh:N,saved:N.
    SSCLR="$(printf '%s\n' "$SSALL" | sed -n 's/^cleared=//p' | grep -E '^keenetic:[0-9]+,agh:[0-9]+,saved:[0-9]+$' | tail -n 1)"
    case "$SSOUT" in
        result=*) "$JQ" -cn --arg r "${SSOUT#result=}" --arg c "$SSCLR" '{ok: true, result: $r}
            + (if $c == "" then {} else {cleared: ($c | split(",") | map(split(":") | {key: .[0], value: (.[1] | tonumber)}) | from_entries)} end)' ;;
        error=*) E="${SSOUT#error=}"; case "$E" in *[!a-z0-9_]*) E=helper_failed ;; esac; "$JQ" -cn --arg e "$E" '{ok: false, error: $e}' ;;
        *) echo '{"ok":false,"error":"helper_failed"}' ;;
    esac
    exit 0
fi

# services: switch a service on (auto or a tunnel), move it to a tunnel, or off.
# Switching on writes up to 300 domains into Keenetic: it runs in the background
# like the tunnel jobs (control-data reports it).
if [ "$ACTION" = services ]; then
    header_json; [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    read_body 1024
    SOP="$(form_value op)"; SID="$(form_value id)"; STO="$(form_value tunnel)"
    # An unfinished service operation (fix.35.4): «resolve» - the helper compares the router and
    # closes it or gives back its own change; «accept» - the owner keeps the router as it is now.
    if [ "$SOP" = recover ]; then
        case "$SID" in txn.[A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9]) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
        SRM="$(form_value mode)"
        case "$SRM" in
            resolve) ;;
            accept) [ "$(form_value confirm)" = SERVICE_RECOVER_ACCEPT ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; } ;;
            restore) [ "$(form_value confirm)" = SERVICE_RECOVER_RESTORE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; } ;;
            *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
        esac
        CMD="$CONFIG_HELPER" LABEL="service-recover" START="$(date '+%Y-%m-%dT%H:%M:%S%z')" ARG="" ARGS="service-recover $SID $SRM"
        run_detached "$CONTROL_RUN_DIR" control_busy
    fi
    if [ "$SOP" = on ] && { [ -n "$(form_value token)" ] || [ -n "$(form_value confirm)" ]; }; then
        SRT="$(form_value token)"
        case "$SID" in ''|*[!a-z0-9.@_-]*) echo '{"ok":false,"error":"invalid_service"}'; exit 0 ;; esac
        case "$SRT" in ''|*[!0-9a-f]*) echo '{"ok":false,"error":"confirmation_required"}'; exit 0 ;; esac
        [ "$STO" = auto ] && [ "$(form_value confirm)" = SERVICE_COMPLETE ] &&
        printf '%s\n' "$SID" | grep -Eq '^[a-z0-9][a-z0-9.@_-]{0,62}$' &&
        [ "${#SRT}" -eq 64 ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
        CMD="$CONFIG_HELPER" LABEL="service-on" START="$(date '+%Y-%m-%dT%H:%M:%S%z')" ARG="" ARGS="service on $SID auto $SRT"
        run_detached "$CONTROL_RUN_DIR" control_busy
    fi
    if [ "$SOP" = reference ]; then
        [ "$(form_value confirm)" = SERVICE_REFERENCE_ONLY ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
        printf '%s\n' "$SID" | grep -Eq '^[a-z0-9][a-z0-9.@_-]{0,62}$' &&
        printf '%s\n' "$STO" | grep -Eq '^[A-Za-z0-9_.-]{1,64}$' || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        SRT="$(form_value token)"
        printf '%s\n' "$SRT" | grep -Eq '^[0-9a-f]{64}$' || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
        CMD="$CONFIG_HELPER" LABEL="service-reference" START="$(date '+%Y-%m-%dT%H:%M:%S%z')" ARG="" ARGS="service reference $SID $STO $SRT"
        run_detached "$CONTROL_RUN_DIR" control_busy
    fi
    if [ "$SOP" = list-mode ]; then
        printf '%s\n' "$SID" | grep -Eq '^[A-Za-z0-9_.-]{1,64}$' || { echo '{"ok":false,"error":"invalid_group"}'; exit 0; }
    else
        printf '%s\n' "$SID" | grep -Eq '^[a-z0-9][a-z0-9.@_-]{0,62}$' || { echo '{"ok":false,"error":"invalid_service"}'; exit 0; }
    fi
    case "$STO" in *[!A-Za-z0-9_.-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
    case "$SOP" in
        list-mode) case "$STO" in dns|auto|vpn|bypass) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
            ARGS="list-mode $SID $STO" ;;
        on|tunnel) [ -n "$STO" ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }; ARGS="service $SOP $SID $STO" ;;
        category) [ -n "$STO" ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }; ARGS="service-category $SID $STO" ;;
        off) ARGS="service off $SID" ;;
        # An AI service's way (or «all» of them): auto|TUNNEL = VPN, dns = Smart DNS, isp = provider.
        # keep=1: the answer to «no room in Smart DNS» - the service still waits for Smart DNS.
        ai) if [ "$SID" = all ] && [ "$(form_value confirm)" != AI_BULK_CHANGE ]; then
                echo '{"ok":false,"error":"confirmation_required"}'; exit 0
            fi
            case "$STO" in dns|isp) ARGS="ai $SID $STO" ;; auto) ARGS="ai $SID vpn" ;; ?*) ARGS="ai $SID vpn:$STO" ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
            [ "$(form_value keep)" != 1 ] || ARGS="$ARGS keep" ;;
        # The default tunnel in the background (it moves every list and can take a minute):
        # id = all|own (own: only VWARD's groups), tunnel = the new one.
        use) [ "$(form_value confirm)" = TUNNEL_SWITCH ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
            case "$SID" in all|own) ;; *) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
            [ -n "$STO" ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }; ARGS="tunnel $STO $SID" ;;
        # «Компоненты» (fix.32): AdGuard Home and the tunnels' modules, one operation at a time
        # (id = agh|awg|vless, action, backup = 1 for a copy of the settings first). Installing
        # AdGuard Home without a kept login takes the owner's login and password: into a 0600
        # file for the helper, never argv; the helper removes it.
        comp) CACT="$(form_value action)"
            case "$SID:$CACT" in
                routing-core:update-pinned)
                    form_only op id action confirm candidate || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
                    [ "$(form_value confirm)" = UPDATE_PINNED_CORE ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
                    STO="$(form_value candidate)"
                    case "$STO" in ''|*[!0-9a-f]*) echo '{"ok":false,"error":"invalid_candidate"}'; exit 0 ;; esac
                    [ "${#STO}" -eq 64 ] || { echo '{"ok":false,"error":"invalid_candidate"}'; exit 0; }
                    ;;
                awg:update-pinned|vless:update-pinned)
                    form_only op id action confirm candidate || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
                    c_required=UPDATE_PINNED_XRAY; [ "$SID" != awg ] || c_required=UPDATE_PINNED_AWG
                    [ "$(form_value confirm)" = "$c_required" ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
                    STO="$(form_value candidate)"
                    case "$STO" in ''|*[!0-9a-f]*) echo '{"ok":false,"error":"invalid_candidate"}'; exit 0 ;; esac
                    [ "${#STO}" -eq 64 ] || { echo '{"ok":false,"error":"invalid_candidate"}'; exit 0; }
                    ;;
                agh:install|agh:enable) ;;
                agh:disable|agh:remove|agh:reset|agh:reinstall|awg:disable|vless:disable)
                    [ "$(form_value confirm)" = COMPONENT_OP ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
                    case "$SID:$STO" in awg:direct|vless:direct) echo '{"ok":false,"error":"default_tunnel_in_module"}'; exit 0 ;; esac ;;
                awg:enable|vless:enable|awg:install|vless:install|dnsmasq:install|singbox:install) ;;
                *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
            esac
            if [ "$SID" = agh ]; then
                CBK=nobackup; [ "$(form_value backup)" != 1 ] || CBK=backup
                ARGS="agh-component $CACT $CBK"
                CLOGIN="$(form_value login)"
                if [ -n "$CLOGIN" ]; then
                    printf '%s\n' "$CLOGIN" | grep -Eq '^[A-Za-z0-9._@-]{1,64}$' || { echo '{"ok":false,"error":"invalid_login"}'; exit 0; }
                    CPASS="$(form_decode password ascii)" || { echo '{"ok":false,"error":"invalid_password"}'; exit 0; }
                    [ "${#CPASS}" -ge 8 ] && [ "${#CPASS}" -le 128 ] || { echo '{"ok":false,"error":"invalid_password"}'; exit 0; }
                    VWARD_AGH_CRED_FILE="$(umask 077; mktemp /tmp/vward-agh-cred.XXXXXX 2>/dev/null)" || { echo '{"ok":false,"error":"write_failed"}'; exit 0; }
                    printf '%s:%s\n' "$CLOGIN" "$CPASS" > "$VWARD_AGH_CRED_FILE" || { rm -f "$VWARD_AGH_CRED_FILE"; echo '{"ok":false,"error":"write_failed"}'; exit 0; }
                    CPASS=; export VWARD_AGH_CRED_FILE
                fi
            elif [ "$SID" = dnsmasq ] || [ "$SID" = singbox ]; then
                CPKG=dnsmasq-full; [ "$SID" != singbox ] || CPKG=sing-box-go
                ARGS="package-install $CPKG install"
            else
                ARGS="module-component $SID $CACT${STO:+ $STO}"
            fi ;;
        *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0 ;;
    esac
    CMD="$CONFIG_HELPER" LABEL="service-$SOP" START="$(date '+%Y-%m-%dT%H:%M:%S%z')" ARG=""
    [ "$SOP" != comp ] || LABEL="component-$SID-$CACT"
    [ "$SOP:$SID" != ai:all ] || LABEL=service-ai-all
    if [ "$SOP" = comp ] && [ "$SID:$CACT" = routing-core:update-pinned ]; then
        CMD=${VWARD_ROUTE_ENGINE_INIT:-/opt/etc/init.d/S91vward-route-engine}
        ARGS="core-update-pinned $STO"
    fi
    run_detached "$CONTROL_RUN_DIR" control_busy ${VWARD_AGH_CRED_FILE:-}
fi

# awg-data: VWARD's tunnel engine (AmneziaWG the firmware cannot) - facts, no keys.
if [ "$ACTION" = awg-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    AWG_BIN=${VWARD_AWG_ENGINE_BIN:-/opt/bin/vward-awg-engine.sh}
    # Keenetic's own WireGuard tunnels that came from an AmneziaWG 3.x file: its import
    # keeps H1-H4 = 1 2 3 4 with S3/S4 but drops the header protection key, so they
    # never connect.  The engine can take them over once it has the file.
    AWG_LOST='[]'
    if [ "$(qget view)" != summary ]; then
        AWG_LOST="$(ndm_cached running "$CONFIG_TTL" "show running-config" | awk '
        /^interface [^ ]+$/ {cur = $2; desc = ""; asc = ""; peer = ""; next}
        cur != "" && $1 == "description" {d = $0; sub(/^[ \t]*description[ \t]*/, "", d); gsub(/"/, "", d); desc = d}
        cur != "" && $1 == "wireguard" && $2 == "asc" {asc = $0}
        cur != "" && $1 == "wireguard" && $2 == "peer" && peer == "" {peer = $3}
        $0 == "!" && cur != "" {
            n = split(asc, a, /[ \t]+/)
            # "    wireguard asc jc jmin jmax s1 s2 h1 h2 h3 h4 s3 s4 [i1...]": a[1] is empty.
            if (n >= 14 && a[9] == "1" && a[10] == "2" && a[11] == "3" && a[12] == "4") print cur "\t" desc "\t" peer
            cur = ""
        }' | "$JQ" -Rn '[inputs | split("\t") | {name: .[0], description: .[1], peer: .[2]}]' 2>/dev/null)"
        [ -n "$AWG_LOST" ] || AWG_LOST='[]'
    fi
    # VLESS servers held by Xray on OpkgTun connections (the VLESS engine), never the ids.
    VLESS_BIN=${VWARD_VLESS_ENGINE_BIN:-/opt/bin/vward-vless-engine.sh}
    AWG_VLESS='{"installed":false,"version":"","tunnels":[]}'
    [ ! -x "$VLESS_BIN" ] || AWG_VLESS="$("$VLESS_BIN" status 2>/dev/null | "$JQ" -Rn '
        reduce (inputs) as $l ({installed: false, version: "", tunnels: []};
            if ($l | startswith("info.installed=")) then .installed = ($l | endswith("=1"))
            elif ($l | startswith("info.version=")) then .version = ($l | ltrimstr("info.version="))
            elif ($l | startswith("tunnel=")) then ($l | ltrimstr("tunnel=") | split("\t")) as $t |
                .tunnels += [{name: $t[0], running: ($t[1] == "1"), rss_kb: ($t[2] | tonumber? // null), server: $t[3], description: $t[4], off: ($t[5] == "1"), server_name: ($t[6] // "")}]
            else . end)' 2>/dev/null)"
    [ -n "$AWG_VLESS" ] || AWG_VLESS='{"installed":false,"version":"","tunnels":[]}'
    [ -x "$AWG_BIN" ] || { printf '{"ok":true,"available":false,"installed":false,"tunnels":[],"lost":%s,"vless":%s}\n' "$AWG_LOST" "$AWG_VLESS"; exit 0; }
    "$AWG_BIN" status 2>/dev/null | "$JQ" -Rn --argjson lost "$AWG_LOST" --argjson vless "$AWG_VLESS" '
        reduce (inputs) as $l ({ok: true, available: true, installed: false, version: "", arch: "", tunnels: [], lost: $lost, vless: $vless};
            if ($l | startswith("info.installed=")) then .installed = ($l | endswith("=1"))
            elif ($l | startswith("info.version=")) then .version = ($l | ltrimstr("info.version="))
            elif ($l | startswith("info.arch=")) then .arch = ($l | ltrimstr("info.arch="))
            elif ($l | startswith("tunnel=")) then ($l | ltrimstr("tunnel=") | split("\t")) as $t |
                .tunnels += [{name: $t[0], running: ($t[1] == "1"), handshake: ($t[2] | tonumber? // null),
                              rss_kb: ($t[3] | tonumber? // null), endpoint: $t[4], description: $t[5],
                              rx: ($t[6] // "" | tonumber? // null), tx: ($t[7] // "" | tonumber? // null), off: ($t[8] == "1")}]
            else . end)'
    exit 0
fi

if [ "$ACTION" = "control-data" ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    CRUN="$CONTROL_RUN_DIR"
    CRECEIPT="$(qget receipt)"
    if [ -n "$CRECEIPT" ]; then
        case "$CRECEIPT" in *[!A-Za-z0-9]*) echo '{"ok":false,"error":"receipt_not_found"}'; exit 0 ;; esac
        CRUN="$CONTROL_RUN_DIR/bulk/$CRECEIPT"
        [ "${#CRECEIPT}" = 12 ] && [ -d "$CRUN" ] && [ ! -L "$CRUN" ] && [ -O "$CRUN" ] &&
          [ "$(sed -n 's/^receipt=//p' "$CRUN/run.meta" 2>/dev/null)" = "$CRECEIPT" ] ||
          { echo '{"ok":false,"error":"receipt_not_found"}'; exit 0; }
    fi
    printf '{"ok":true,"run":%s}\n' "$(run_json "$CRUN")"
    exit 0
fi

if [ "$ACTION" = "update-data" ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }

    STATE=/opt/var/lib/vward/updater
    JOURNAL=$STATE/journal.state
    PENDING_DIR=$STATE/pending
    RUN_LOCK=/opt/var/run/vward/updater.lock
    PHASE="$(sed -n 's/^phase=//p' "$JOURNAL" 2>/dev/null | tail -n 1)"
    [ -n "$PHASE" ] || PHASE=IDLE

    BUSY=false
    OWNER="$(sed -n '1p' "$RUN_LOCK/owner" 2>/dev/null)"
    PID="${OWNER%%:*}"
    case "$PID" in
        ''|*[!0-9]*) ;;
        *)
            if kill -0 "$PID" 2>/dev/null && [ -r "/proc/$PID/cmdline" ] &&
               tr '\000' ' ' < "/proc/$PID/cmdline" | grep -q 'vward-update'; then
                BUSY=true
            fi
            ;;
    esac

    PENDING=false
    PENDING_VERSION=""
    PENDING_PRIORITY=""
    PENDING_SEQUENCE=""
    if [ -r "$PENDING_DIR/manifest.json" ] && [ -r "$PENDING_DIR/pending.state" ]; then
        # Read the three small identity fields in one jq invocation, not four
        # separate parses of a potentially large v2 manifest.
        PENDING_META="$("$JQ" -er 'select(.signed.version and .signed.priority and .signed.sequence) | [.signed.version,.signed.priority,.signed.sequence] | @tsv' "$PENDING_DIR/manifest.json" 2>/dev/null)" &&
        IFS="$(printf '\t')" read -r PENDING_VERSION PENDING_PRIORITY PENDING_SEQUENCE <<EOF
$PENDING_META
EOF
        [ -n "$PENDING_VERSION" ] && [ -n "$PENDING_PRIORITY" ] && [ -n "$PENDING_SEQUENCE" ] && PENDING=true
    fi
    # The channel the pending update was found on against the one update.conf names now
    # (owner 2026-11-01): another one - the updater will not install it; neither does «Установить».
    PENDING_FEED=null
    if [ "$PENDING" = true ]; then
        PF="$(sed -n 's/^feed=//p' "$PENDING_DIR/pending.state" 2>/dev/null | tail -n 1 | tr '\001' '\t')"
        UC="${VWARD_UPDATE_CONFIG:-$CONFIG_ETC/update.conf}"
        PN="$(awk '{k=$0; sub(/=.*/,"",k); gsub(/[ \t\r]/,"",k)} k=="manifest_url"{u=substr($0,index($0,"=")+1); gsub(/^[ \t]+|[ \t\r]+$/,"",u)} k=="manifest_v2_url"{v=substr($0,index($0,"=")+1); gsub(/^[ \t]+|[ \t\r]+$/,"",v)} END{printf "%s\t%s", u, v}' "$UC" 2>/dev/null)"
        if [ -z "$PF" ]; then PENDING_FEED='"unbound"'
        elif [ "$PF" = "$PN" ]; then PENDING_FEED='"current"'
        else PENDING_FEED='"other"'; fi
    fi

    ACTIVE_BACKUP="$(sed -n 's/^active_backup=//p' "$JOURNAL" 2>/dev/null | tail -n 1)"
    ROLLBACK=false
    case "$ACTIVE_BACKUP" in
        /opt/var/backups/vward/*)
            [ -r "$ACTIVE_BACKUP/files.tsv" ] && [ -r "$ACTIVE_BACKUP/backup.meta" ] && ROLLBACK=true
            ;;
    esac

    RUN_JSON="$(run_json "$UPDATE_RUN_DIR")"
    printf '%s' "$RUN_JSON" | "$JQ" -e .running >/dev/null 2>&1 && BUSY=true

    UPDATE_ENABLED="$(sed -n 's/^update_enabled=//p' /opt/etc/vward/update.conf 2>/dev/null | tail -n 1)"
    [ "$UPDATE_ENABLED" = 1 ] || UPDATE_ENABLED=0

    CHECK_ALLOWED=false
    APPLY_ALLOWED=false
    RETRY_ALLOWED=false
    ROLLBACK_ALLOWED=false
    RECOVER_ALLOWED=false

    if [ "$BUSY" = false ] && [ "$UPDATE_ENABLED" = 1 ]; then
        CHECK_ALLOWED=true
        if [ "$PENDING" = true ]; then
            case "$PHASE" in
                AVAILABLE|VERIFIED|IDLE|COMMITTED) [ "$PENDING_FEED" = '"other"' ] || APPLY_ALLOWED=true ;;
                FAILED) [ "$PENDING_FEED" = '"other"' ] || RETRY_ALLOWED=true ;;
            esac
        fi
        [ "$ROLLBACK" = true ] && ROLLBACK_ALLOWED=true
        case "$PHASE" in
            INSTALLING|VERIFYING|ROLLING_BACK|RECOVERY_REQUIRED|COMMIT_PREPARED|CHECKING|VERIFIED|BACKING_UP)
                RECOVER_ALLOWED=true
                ;;
        esac
    fi

    # Only the updater's local, previously admitted pending snapshot may open
    # a notice. Bind the exact signed payload to its recorded hash/identity;
    # never fetch a feed or run NDM from this display projection. Installation
    # still performs the normal full signature and policy checks in the updater.
    PENDING_PREVIEW=null
    if [ "$APPLY_ALLOWED" = true ] && [ "$PENDING_FEED" = '"current"' ] &&
       [ -f "$PENDING_DIR/manifest.json" ] && [ ! -L "$PENDING_DIR/manifest.json" ] &&
       [ -f "$PENDING_DIR/pending.state" ] && [ ! -L "$PENDING_DIR/pending.state" ] &&
       [ "$(wc -c < "$PENDING_DIR/manifest.json")" -le 262144 ] &&
       [ "$(wc -c < "$PENDING_DIR/pending.state")" -le 8192 ]; then
        PENDING_CANON="$("$JQ" -sceS '
            def ascii_alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
            select(length == 1) | .[0] | select(.signature | type == "string" and length==88 and .[86:]=="==" and
                all(.[0:86]|explode[]; ascii_alnum or .==43 or .==47)) | .signed' "$PENDING_DIR/manifest.json" 2>/dev/null)"
        PENDING_HASH="$(printf '%s\n' "$PENDING_CANON" | sha256sum)"
        PENDING_HASH="${PENDING_HASH%% *}"
        # Match each identity field and the currently selected feed, including
        # the two manifest URLs, in one bounded state-file read. Duplicate or
        # mismatched values suppress the notice.
        PENDING_ID="$(PP_HASH="$PENDING_HASH" PP_FEED="$PN" PP_VERSION="$PENDING_VERSION" \
          PP_SEQUENCE="$PENDING_SEQUENCE" PP_PRIORITY="$PENDING_PRIORITY" awk '
          BEGIN {want["manifest_hash"]=ENVIRON["PP_HASH"]; want["feed"]=ENVIRON["PP_FEED"];
                 want["version"]=ENVIRON["PP_VERSION"]; want["sequence"]=ENVIRON["PP_SEQUENCE"];
                 want["priority"]=ENVIRON["PP_PRIORITY"]}
          {k=$0; sub(/=.*/,"",k); v=substr($0,index($0,"=")+1);
           if (k in want) {if (++seen[k] != 1) bad=1; if (k=="feed") gsub(sprintf("%c",1),"\t",v);
                           if(v!=want[k]) bad=1}
           if(k=="update_id"){if(++id_count!=1) bad=1; id=v}}
          END {for(k in want) if(seen[k]!=1) bad=1;
               if(!bad && id_count==1 && length(id)>0) print id}
          ' "$PENDING_DIR/pending.state" 2>/dev/null)"
        if [ -n "$PENDING_CANON" ] && [ -n "$PENDING_ID" ]; then
            PENDING_PREVIEW="$(printf '%s\n' "$PENDING_CANON" | "$JQ" -ce \
              --arg hash "$PENDING_HASH" --arg id "$PENDING_ID" --arg v "$PENDING_VERSION" \
              --arg seq "$PENDING_SEQUENCE" --arg priority "$PENDING_PRIORITY" '
              def ascii_alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
              def ascii_id($limit): type=="string" and length>0 and length<=$limit and
                all(explode[]; ascii_alnum or .==46 or .==95 or .==45);
              def ascii_version: type=="string" and length>0 and length<=40 and
                all(explode[]; ascii_alnum or .==46 or .==43 or .==45);
              select(.update_id == $id and ($id | ascii_id(128)) and
                .version == $v and ($v | ascii_version) and
                (.sequence | type == "number" and . > 0 and . == floor and . <= 9007199254740991) and
                (.sequence | tostring) == $seq and .priority == $priority and
                (.priority | IN("ROUTINE","IMPORTANT","CRITICAL")) and
                .requires_reboot == false and .signature.algorithm == "Ed25519" and
                (.schema | IN(1,2)) and
                (if .schema == 1 then (.package.size | type == "number" and . > 0 and . == floor and . <= 9007199254740991) else true end))
              | {manifest_hash:$hash, schema, package_bytes:(if .schema == 1 then .package.size else null end),
                 components:([.affected_components[]? | select(ascii_id(64))][:12]),
                 release_notes:([.release_notes[]? | select(type == "string" and length > 0 and length <= 320)][:3])}' 2>/dev/null)" || PENDING_PREVIEW=null
        fi
    fi

    # Engine 1.x has no version line; the last apply is written by engine 2.
    ENGINE_VERSION="$(sed -n 's/^VU_ENGINE_VERSION=//p' /opt/share/vward/updater/current/vward-update-common-base.sh 2>/dev/null | head -n 1)"
    case "$ENGINE_VERSION" in [0-9]*.[0-9]*.[0-9]*) ;; *) ENGINE_VERSION=1 ;; esac
    kv_file "$STATE/last-apply.state" version=LA_VERSION changed_files=LA_CHANGED \
        fetched_bytes=LA_BYTES applied_at=LA_AT
    case "$LA_CHANGED" in ''|*[!0-9]*) LA_CHANGED=-1 ;; esac
    case "$LA_BYTES" in ''|*[!0-9]*) LA_BYTES=-1 ;; esac
    # How the last update came: whole package or changed files (engine 2.0.8+).
    kv_file "$STATE/method.state" last_method=LM_METHOD last_at=LM_AT
    case "$LM_METHOD" in full|files) ;; *) LM_METHOD= ;; esac
    case "$LM_AT" in ''|*[!0-9]*) LM_AT=0 ;; esac

    "$JQ" -n \
      --arg phase "$PHASE" \
      --arg engine "$ENGINE_VERSION" \
      --arg la_version "$LA_VERSION" \
      --arg la_at "$LA_AT" \
      --argjson la_changed "$LA_CHANGED" \
      --argjson la_bytes "$LA_BYTES" \
      --arg lm_method "$LM_METHOD" \
      --argjson lm_at "$LM_AT" \
      --arg version "$PENDING_VERSION" \
      --arg priority "$PENDING_PRIORITY" \
      --arg sequence "$PENDING_SEQUENCE" \
      --argjson busy "$BUSY" \
      --argjson pending "$PENDING" \
      --argjson pending_feed "$PENDING_FEED" \
      --argjson pending_preview "$PENDING_PREVIEW" \
      --argjson rollback "$ROLLBACK" \
      --argjson check_allowed "$CHECK_ALLOWED" \
      --argjson apply_allowed "$APPLY_ALLOWED" \
      --argjson retry_allowed "$RETRY_ALLOWED" \
      --argjson rollback_allowed "$ROLLBACK_ALLOWED" \
      --argjson recover_allowed "$RECOVER_ALLOWED" \
      --argjson run "$RUN_JSON" \
      '{ok:true,phase:$phase,busy:$busy,pending:{present:$pending,version:$version,priority:$priority,sequence:$sequence,feed:$pending_feed,preview:$pending_preview},rollback_available:$rollback,allowed:{check:$check_allowed,apply:$apply_allowed,retry:$retry_allowed,rollback:$rollback_allowed,recover:$recover_allowed},
        run:$run,engine:{version:$engine},
        last_apply:(if $la_changed < 0 then null else {version:$la_version,changed_files:$la_changed,fetched_bytes:$la_bytes,applied_at:$la_at} end),
        last_method:(if $lm_method == "" then null else {method:$lm_method,at:$lm_at} end)}'
    exit 0
fi

# ---------- One Keenetic domain list: its domains and exclusions ----------
if [ "$ACTION" = list-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    NAME="$(qget name)"
    # Keenetic's web interface names its lists domain-listN; lists made in its command line
    # (and VWARD's own group) may have any name of these characters.
    printf '%s\n' "$NAME" | grep -Eq '^[A-Za-z0-9._-]{1,64}$' || { echo '{"ok":false,"error":"invalid_group"}'; exit 0; }
    # The route engine's list has its own page («Автоподбор доменов»).
    [ "$NAME" != AdaptiveAuto ] || { echo '{"ok":false,"error":"invalid_group"}'; exit 0; }
    RUNNING="$(ndm_cached running "$CONFIG_TTL" "show running-config")"
    [ -n "$RUNNING" ] || { echo '{"ok":false,"error":"router_config_unavailable"}'; exit 0; }
    printf '%s\n' "$RUNNING" | awk -v g="$NAME" '
        /^object-group fqdn / {cur=$3; if (cur == g) print "F\t"; next}
        /^!/ {cur=""; next}
        cur != g {next}
        $1 == "description" {sub(/^[ \t]*description[ \t]+/, ""); gsub(/"/, ""); print "D\t" $0; next}
        $1 == "include" {print "I\t" tolower($2); next}
        $1 == "exclude" {print "E\t" tolower($2)}' |
    "$JQ" -Rn --arg name "$NAME" '[inputs | split("\t")] as $r |
        if ($r | map(select(.[0] == "F")) | length) == 0 then {ok:false, error:"list_not_found"}
        else {ok:true, name:$name, description:([$r[] | select(.[0] == "D") | .[1]][0] // ""),
              include:[$r[] | select(.[0] == "I") | .[1]], exclude:[$r[] | select(.[0] == "E") | .[1]]} end'
    exit 0
fi

# Portable sections are read from the same locked writer, never raw config.
if [ "$ACTION" = portable-settings ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    PS_SECTION=$(qget section)
    case "$PS_SECTION" in force-vpn|categories|ip-exclusions|auto-mode) ;; *) echo '{"ok":false,"error":"invalid_operation"}'; exit 0;; esac
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    "$CONFIG_HELPER" portable-settings "$PS_SECTION" export 2>/dev/null | tail -n 1 | "$JQ" -ce 'select(.ok == true and (.document|type)=="object")' || echo '{"ok":false,"error":"portable_provenance_unavailable"}'
    exit 0
fi

# Explicit adoption is required; names, route/watch state, and unknown groups are not proof.
if [ "$ACTION" = portable-import ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    case "${CONTENT_TYPE:-}" in application/json|application/json\;*) ;; *) echo '{"ok":false,"error":"unsupported_media_type"}'; exit 0 ;; esac
            PL_SCHEME=http
            if [ "${HTTPS:-}" = on ] || [ "$PANEL_HTTPS" = 1 ]; then PL_SCHEME=https; fi
            PL_HOST=$panel_host
            case "$PL_SCHEME:$PL_HOST" in
                http:*:80) PL_HOST=${PL_HOST%:80} ;;
                https:*:443) PL_HOST=${PL_HOST%:443} ;;
            esac
            if [ -n "${HTTP_ORIGIN:-}" ] &&
               { [ -z "$PL_HOST" ] || [ "$HTTP_ORIGIN" != "$PL_SCHEME://$PL_HOST" ]; }; then
                echo '{"ok":false,"error":"request_guard_failed"}'; exit 0
            fi
    ! updater_mutation_busy && console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    trap console_mutation_leave EXIT
    read_body 132096
    [ "${#BODY}" -eq "$CONTENT_LENGTH" ] || { echo '{"ok":false,"error":"invalid_body"}'; exit 0; }
    # The browser posts compact, bounded ASCII JSON. Canonical roundtrip
    # excludes repeated fields and ambiguous encodings at this boundary.
    PI_REQ=$(printf '%s' "$BODY" | "$JQ" -ces '
        if length == 1 then first else error("invalid request") end |
        if (keys == ["confirm","source","target"]) and
           all(.[];type=="string") then . else error("invalid request") end') ||
        { echo '{"ok":false,"error":"invalid_body"}'; exit 0; }
    [ "$BODY" = "$PI_REQ" ] || { echo '{"ok":false,"error":"invalid_body"}'; exit 0; }
    PI_TARGET=$(printf '%s' "$PI_REQ" | "$JQ" -r .target)
    PI_CONFIRM=$(printf '%s' "$PI_REQ" | "$JQ" -r .confirm)
    [ -z "$PI_CONFIRM" ] || printf '%s\n' "$PI_CONFIRM" | grep -Eq '^[a-f0-9]{64}$' ||
        { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    case "$PI_TARGET" in settings:force-vpn|settings:categories|settings:ip-exclusions|settings:auto-mode) PI_OPERATION=portable-settings; PI_TARGET=${PI_TARGET#settings:};; *) PI_OPERATION=portable-import;; esac
    PI_OUT=$(printf '%s' "$PI_REQ" | "$JQ" -rj .source | "$CONFIG_HELPER" "$PI_OPERATION" "$PI_TARGET" "$PI_CONFIRM" 2>/dev/null)
    PI_LAST=$(printf '%s\n' "$PI_OUT" | tail -n 1)
    case "$PI_LAST" in
      error=*) PI_ERR=${PI_LAST#error=}; case "$PI_ERR" in ''|*[!a-z0-9_]*) PI_ERR=helper_failed ;; esac
               "$JQ" -cn --arg e "$PI_ERR" '{ok:false,error:$e}' ;;
      *) printf '%s\n' "$PI_LAST" | "$JQ" -ce 'select(type=="object" and (.ok|type)=="boolean")' ||
             echo '{"ok":false,"error":"helper_failed"}' ;;
    esac
    exit 0
fi

if [ "$ACTION" = portable-list ] || [ "$ACTION" = portable-list-plan ]; then
    header_json
    PL_PLANNING=0
    case "$ACTION:${REQUEST_METHOD:-GET}" in
        portable-list:GET) NAME="$(qget name)" ;;
        portable-list-plan:POST)
            PL_SCHEME=http
            if [ "${HTTPS:-}" = on ] || [ "$PANEL_HTTPS" = 1 ]; then PL_SCHEME=https; fi
            PL_HOST=$panel_host
            case "$PL_SCHEME:$PL_HOST" in
                http:*:80) PL_HOST=${PL_HOST%:80} ;;
                https:*:443) PL_HOST=${PL_HOST%:443} ;;
            esac
            if [ -n "${HTTP_ORIGIN:-}" ] &&
               { [ -z "$PL_HOST" ] || [ "$HTTP_ORIGIN" != "$PL_SCHEME://$PL_HOST" ]; }; then
                echo '{"ok":false,"error":"request_guard_failed"}'; exit 0
            fi
            case "${CONTENT_TYPE:-}" in
                application/json|application/json\;*) ;;
                *) echo '{"ok":false,"error":"unsupported_media_type"}'; exit 0 ;;
            esac
            read_body 138240
            # Compact JSON from the panel is canonical. Reject duplicate keys,
            # trailing values and any client-supplied eligibility/confirmation.
            PL_REQUEST=$(printf '%s' "$BODY" | "$JQ" -ces '
                if length == 1 and (.[0] | type=="object" and keys==["source","target"]
                    and (.source | type=="string" and utf8bytelength<=131072)
                    and (.target | type=="string" and length>0 and length<=64))
                then first else error("invalid preview request") end' 2>/dev/null) &&
                [ "$PL_REQUEST" = "$BODY" ] ||
                { echo '{"ok":false,"error":"portable_plan_invalid"}'; exit 0; }
            NAME=$(printf '%s' "$PL_REQUEST" | "$JQ" -r '.target')
            PL_SOURCE=$(printf '%s' "$PL_REQUEST" | "$JQ" -c '.source')
            PL_PLANNING=1 ;;
        *) echo '{"ok":false,"error":"method_not_allowed"}'; exit 0 ;;
    esac
    portable_inventory() {
        p_conf=${VWARD_DOMAIN_LISTS_CONF:-$CONFIG_ETC/route-engine/domain-lists.conf}
        p_links="$CONFIG_ETC/services/enabled.tsv"
        p_txn=${VWARD_CONSOLE_BACKUP_DIR:-/opt/var/backups/vward/console-config}/service-transactions
        for p_pending in "$p_txn"/txn.*/pending; do
            [ ! -e "$p_pending" ] && [ ! -L "$p_pending" ] || return 1
        done
        [ -f "$p_conf" ] && [ ! -L "$p_conf" ] || return 1
        p_m=$(awk -F= '$1 ~ /^managed\./ {print "M\t" substr($1,9) "\t" (NF==2 ? $2 : "?")}' "$p_conf") || return 1
        p_s=
        if [ -e "$p_links" ] || [ -L "$p_links" ]; then
            [ -f "$p_links" ] && [ ! -L "$p_links" ] || return 1
            p_s=$(awk -F '\t' 'NF>=3 && $2!="" {print "S\t" $2; next} NF {bad=1} END {exit bad}' "$p_links") || return 1
        fi
        printf '%s\n%s\n' "$p_m" "$p_s" | LC_ALL=C awk -F '\t' -v own="$VWARD_POLICY_GROUP" '
            $1=="M" { m[$2]=$3; claims[$2]++ } $1=="S" { s[$2]=1 }
            END {for (g in m) if (claims[g]==1 && m[g]=="1" && !(g in s) && g!=own && tolower(g)!="adaptiveauto" &&
                length(g)<=64 && g ~ /^[a-zA-Z0-9][a-zA-Z0-9_.-]*$/) print g}' | LC_ALL=C sort
    }
    [ "$PROFILE_READY" = true ] && [ -n "${VWARD_POLICY_GROUP:-}" ] && PL_OWN="$(portable_inventory)" ||
        { echo '{"ok":false,"error":"portable_provenance_unavailable"}'; exit 0; }
    if [ -n "$NAME" ]; then
        printf '%s\n' "$NAME" | grep -Eq '^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$' &&
        printf '%s\n' "$PL_OWN" | grep -Fqx -- "$NAME" ||
            { echo '{"ok":false,"error":"portable_list_not_manual"}'; exit 0; }
    fi
    if [ "$PL_PLANNING" = 1 ]; then
        for PL_BOUND in "$CONFIG_ETC/services/owned/$NAME" "$CONFIG_ETC/route-engine/domain-lists/$NAME"; do
            [ ! -e "$PL_BOUND" ] && [ ! -L "$PL_BOUND" ] ||
                { echo '{"ok":false,"error":"portable_list_bound"}'; exit 0; }
        done
    fi
    # Fresh and uncached, only in response to a picker/export action.
    if [ -z "${VWARD_NDMC:-}" ] && command -v vward_rci_get >/dev/null 2>&1; then
        PL_RCI="$(vward_rci_get show/running-config 12)" &&
            PL_RAW="$(printf '%s\n' "$PL_RCI" | "$JQ" -er '.message |
               if type=="array" and length>0 and all(.[];type=="string") then .[] else error("invalid configuration") end' 2>/dev/null)" ||
            PL_RAW=
    elif command -v timeout >/dev/null 2>&1; then
        PL_RAW="$(timeout -k 2 12 "${VWARD_NDMC:-ndmc}" -c 'show running-config' 2>/dev/null)" || PL_RAW=
    else
        PL_RAW=
    fi
    [ -n "$PL_RAW" ] || { echo '{"ok":false,"error":"router_config_unavailable"}'; exit 0; }
    [ "$PL_PLANNING" = 0 ] || [ "${#PL_RAW}" -le 524288 ] ||
        { echo '{"ok":false,"error":"router_config_unavailable"}'; exit 0; }
    PL_AFTER="$(portable_inventory)" && [ "$PL_AFTER" = "$PL_OWN" ] ||
        { echo '{"ok":false,"error":"portable_provenance_changed"}'; exit 0; }
    PL_ROWS=$(printf '%s\n' "$PL_RAW" | tr -d '\r' | LC_ALL=C awk -v names="$PL_OWN" -v wanted="$NAME" -v planning="$PL_PLANNING" '
        BEGIN {n=split(names,a,"\n"); for(i=1;i<=n;i++) manual[a[i]]=1; target=tolower(wanted)}
        /^[[:space:]]*(Command::|[Ee][Rr][Rr][Oo][Rr][: ]|[Ff]ailed[: ])/ {bad=1}
        /^object-group fqdn / {
            if (g!="" || (planning && tolower($3)==target && (NF!=3 || $3!=wanted))) bad=1
            g=$3; seen=1; next
        }
        /^(dns-proxy$|interface |ip |system$)/ {seen=1}
        /^!/ {if (g!="" && (g in manual) && (g==wanted || (wanted=="" && ++listed<=129))) print "G\t" g; g=""; next}
        g!="" && g==wanted && ($1=="include" || $1=="exclude") {
            if (NF!=2) {if (!unsupported++) print "U\t" g; next}
            if (++rules<=1001) print ($1=="include"?"I":"E") "\t" tolower($2)
            next
        }
        planning && g==wanted && NF && $1!="description" {if (!unsupported++) print "U\t" g; next}
        planning && g!=wanted {
            for (i=1;i<=NF;i++) {
                token=tolower($i); gsub(/^"|"$/, "", token)
                if (token==target) bound=1
            }
        }
        END {if (bound) print "R\t" wanted; exit bad || !seen || g!=""}') ||
        { echo '{"ok":false,"error":"router_config_unavailable"}'; exit 0; }
    PL_JSON=$(printf '%s\n' "$PL_ROWS" | "$JQ" -Rnc --arg name "$NAME" '
      [inputs | split("\t") | select(length==2)] as $r |
      if $name=="" then {ok:true,names:[$r[] | select(.[0]=="G") | .[1]]}
      elif ($r | map(select(.[0]=="G")) | length)!=1 then {ok:false,error:"list_not_found"}
      elif any($r[]; .[0]=="U") then {ok:false,error:"portable_rule_unsupported"}
      elif any($r[]; .[0]=="R") then {ok:false,error:"portable_list_bound"}
      elif ($r | length)>1001 then {ok:false,error:"portable_list_too_large"}
      else {ok:true,name:$name,include:[$r[] | select(.[0]=="I") | .[1]],exclude:[$r[] | select(.[0]=="E") | .[1]]}
      end') && [ -n "$PL_JSON" ] || PL_JSON='{"ok":false,"error":"router_config_unavailable"}'
    if [ "$PL_PLANNING" = 1 ] && printf '%s' "$PL_JSON" | "$JQ" -e '.ok==true' >/dev/null; then
        # This calculation is advice from the observed running snapshot. It
        # cannot assert no external references or grant native write authority.
        PL_ENVELOPE=$(printf '%s' "$PL_JSON" | "$JQ" -c --argjson source "$PL_SOURCE" '
            {source:$source,target:{name,include,exclude,eligible:true,route:""}}') &&
            PL_OUT=$(printf '%s\n' "$PL_ENVELOPE" | "$CONFIG_HELPER" portable-list-plan preview 2>/dev/null) &&
            PL_JSON=$(printf '%s' "$PL_OUT" | "$JQ" -ces --arg wanted "$NAME" '
                if length==1 then first else error("invalid preview result") end |
                select(.version==1 and .target==$wanted and (.add.include|type=="array") and (.add.exclude|type=="array")) |
                {ok:true,target,add:{include:.add.include,exclude:.add.exclude},write_authorized:false}') ||
            PL_JSON='{"ok":false,"error":"portable_plan_invalid"}'
    fi
    printf '%s\n' "$PL_JSON"
    exit 0
fi

# list-addrs NAME: the addresses Keenetic learned for one domain list, by domain.
# Only on demand (the page «IP-адреса»): the router's answer covers every list.
if [ "$ACTION" = list-addrs ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    NAME="$(qget name)"
    printf '%s\n' "$NAME" | grep -Eq '^[A-Za-z0-9._-]{1,64}$' || { echo '{"ok":false,"error":"invalid_group"}'; exit 0; }
    # One element comes as an object, several as an array: both read as a list.
    OUT="$("$CURL" --fail --silent --connect-timeout 2 --max-time 10 "$VWARD_RCI_BASE/show/object-group/fqdn" 2>/dev/null |
        "$JQ" -c --arg g "$NAME" '
            def many: if . == null then [] elif type == "array" then . else [.] end;
            [(.group | many)[] | select(.["group-name"] == $g)][0] as $x |
            if $x == null then {ok: false, error: "list_not_found"} else
            {ok: true, name: $g, v4: ($x["ipv4-addresses-count"] // null), v6: ($x["ipv6-addresses-count"] // null),
             entries: [($x.entry | many)[] | {fqdn: (.fqdn // ""),
                 v4: [(.ipv4 | many)[] | .address? // empty][:100],
                 v6: [(.ipv6 | many)[] | .address? // empty][:50]}]} end' 2>/dev/null)"
    [ -n "$OUT" ] || OUT='{"ok":false,"error":"router_unavailable"}'
    printf '%s\n' "$OUT"
    exit 0
fi

# ---------- Updates of other software: Entware packages, Keenetic firmware ----------
EXT_STATE=${VWARD_EXT_UPDATE_STATE:-/opt/var/lib/vward/ext-update}

# #179: read the actual Entware BusyBox separately from its package record.
# Never infer the installed revision from the login banner; never repair or upgrade here.
ext_busybox_readback() (
    bb_root=${VWARD_ROOT_PREFIX:-}
    bb_bin="$bb_root/opt/bin/busybox"
    bb_db=${VWARD_OPKG_STATUS:-/opt/lib/opkg/status}
    bb_pkg= bb_held=null bb_ver= bb_hash= bb_shell=null bb_state=unverified
    if [ -f "$bb_db" ] && [ ! -L "$bb_db" ]; then
        bb_row=$(LC_ALL=C awk '
            /^Package: / {cur=($2=="busybox"); if(cur)n++}
            cur && /^Version: / {v=$2; nv++}
            cur && /^Status: / {if(NF==4 && $2=="install" && ($3=="hold" || $3=="ok") && $4=="installed") {h=($3=="hold"?"true":"false"); ns++}}
            /^$/ {cur=0}
            END {if(n==1 && nv==1 && ns==1 && v ~ /^[0-9]+\.[0-9]+\.[0-9]+-[0-9]+$/ && length(v)<=32) print v, h}
        ' "$bb_db" 2>/dev/null)
        if [ -n "$bb_row" ]; then bb_pkg=${bb_row% *}; bb_held=${bb_row##* }; fi
    fi
    if [ ! -L "$bb_bin" ] && [ -f "$bb_bin" ] && [ -O "$bb_bin" ] && [ -x "$bb_bin" ] &&
        LC_ALL=C ls -ld "$bb_bin" | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}' &&
        command -v timeout >/dev/null 2>&1; then
        umask 077
        bb_tmp=$(mktemp "${TMPDIR:-/tmp}/vward-busybox-version.XXXXXX") || exit 1
        trap 'rm -f "$bb_tmp"' EXIT
        bb_before=$(sha256sum "$bb_bin" 2>/dev/null | cut -d' ' -f1)
        if (ulimit -c 0; ulimit -f 64; exec timeout -s KILL 2 "$bb_bin" --help) >"$bb_tmp" 2>/dev/null; then
            bb_ver=$(LC_ALL=C awk 'NR==1 && $1=="BusyBox" && $2 ~ /^v[0-9]+\.[0-9]+\.[0-9]+$/ && length($2)<=24 {print substr($2,2)}' "$bb_tmp")
        fi
        if [ -n "$bb_ver" ] && [ "$(readlink -f "$bb_root/opt/bin/sh" 2>/dev/null)" = "$bb_bin" ]; then
            (ulimit -c 0; ulimit -f 1; exec timeout -s KILL 2 "$bb_root/opt/bin/sh" -c 'printf "%s\n" SHELL_OK') >"$bb_tmp" 2>/dev/null &&
                [ "$(cat "$bb_tmp")" = SHELL_OK ] && bb_shell=true || bb_shell=false
        fi
        bb_after=$(sha256sum "$bb_bin" 2>/dev/null | cut -d' ' -f1)
        case "$bb_before" in ''|*[!0-9a-f]*) bb_before= ;; esac
        if [ "${#bb_before}" = 64 ] && [ "$bb_before" = "$bb_after" ] && [ ! -L "$bb_bin" ]; then
            bb_hash=$bb_before
            if [ -n "$bb_ver" ] && [ -n "$bb_pkg" ]; then
                if [ "$bb_ver" != "${bb_pkg%-*}" ]; then bb_state=mismatch
                elif [ "$bb_shell" = true ]; then bb_state=version_match; fi
            fi
        else
            bb_ver= bb_hash= bb_shell=null
        fi
    fi
    "$JQ" -cn --arg actual "$bb_ver" --arg package "$bb_pkg" --arg sha "$bb_hash" --arg state "$bb_state" --argjson held "$bb_held" --argjson shell "$bb_shell" '
      {actual:(if $actual=="" then null else $actual end),package:(if $package=="" then null else $package end),
       sha256:(if $sha=="" then null else $sha end),held:$held,shell_ok:$shell,state:$state,upgrade_guard:"recovery_required"}'
)

if [ "$ACTION" = ext-update-data ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = GET ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    kv_file "$EXT_STATE/check.state" checked_at=X_AT opkg_rc=X_ORC
    kv_file "${VWARD_EXT_UPDATE_CONF:-$CONFIG_ETC/ext-update.conf}" AGH_AUTO=X_AGH ENTWARE_AUTO=X_ENT
    case "$X_AT" in ''|*[!0-9]*) X_AT=0 ;; esac
    case "$X_ORC" in ''|*[!0-9]*) X_ORC=-1 ;; esac
    [ "$X_AGH" = 1 ] || X_AGH=0
    [ "$X_ENT" = 1 ] || X_ENT=0
    # Installed versions straight from the opkg database: one pass, no opkg process.
    X_INST="$(awk '/^Package: /{p=$2} /^Version: /{if (p != "") print p "\t" $2; p=""}' "${VWARD_OPKG_STATUS:-/opt/lib/opkg/status}" 2>/dev/null |
        "$JQ" -Rn '[inputs | split("\t") | select(length == 2) | {key: .[0], value: .[1]}] | from_entries' 2>/dev/null)"
    [ -n "$X_INST" ] || X_INST='{}'
    X_UP="$("$JQ" -Rn '[inputs | split("\t") | select(length == 3) | {name: .[0], installed: .[1], available: .[2]}]' "$EXT_STATE/upgradable.tsv" 2>/dev/null)"
    [ -n "$X_UP" ] || X_UP='[]'
    X_FW="$("$JQ" -c . "$EXT_STATE/firmware.json" 2>/dev/null)"
    [ -n "$X_FW" ] || X_FW=null
    # The official AdGuard Home build VWARD installed (or found) and the version it pins.
    X_AOV=; [ ! -r "$EXT_STATE/agh-official" ] || X_AOV="$(sed -n 's/^version=//p' "$EXT_STATE/agh-official" | head -n 1)"
    X_AOP="$(sed -n 's/^AGH_OFFICIAL_VERSION=//p' "$CONFIG_HELPER" 2>/dev/null | head -n 1)"
    X_HIST="$(tail -n 10 "$EXT_STATE/history.tsv" 2>/dev/null |
        "$JQ" -Rn '[inputs | split("\t") | select(length == 5) | {at: (.[0] | tonumber? // 0), name: .[1], from: .[2], to: .[3], result: .[4]}] | reverse' 2>/dev/null)"
    [ -n "$X_HIST" ] || X_HIST='[]'
    "$JQ" -n --argjson at "$X_AT" --argjson orc "$X_ORC" --argjson inst "$X_INST" --argjson up "$X_UP" \
        --argjson fw "$X_FW" --argjson hist "$X_HIST" --argjson run "$(run_json "$EXT_RUN_DIR")" \
        --argjson busybox "$(ext_busybox_readback || echo null)" \
        --argjson agh_auto "$X_AGH" --argjson ent_auto "$X_ENT" --arg aov "$X_AOV" --arg aop "$X_AOP" \
        --arg critical " libc libgcc libpthread librt libssp libstdcpp busybox opkg entware-opt entware-release entware-upgrade dropbear " \
        --arg vward_pkgs "curl jq tcpdump openssl-util ca-bundle lighttpd lighttpd-mod-cgi lighttpd-mod-setenv cron" \
        '{ok: true, checked_at: $at, feed_ok: ($orc == 0), installed_count: ($inst | length),
          auto: {agh: ($agh_auto == 1), entware: ($ent_auto == 1)},
          agh: {installed: ($inst["adguardhome-go"] // null), available: ([$up[] | select(.name == "adguardhome-go") | .available][0] // null),
            official: {installed: (if $aov == "" then null else $aov end), pinned: (if $aop == "" then null else $aop end)}},
          packages: [$up[] | select(.name != "adguardhome-go") | . + {critical: ($critical | contains(" " + .name + " "))}],
          # The packages VWARD itself needs (install.sh PACKAGES), with what is installed (owner 13.11.2026).
          vward: [$vward_pkgs | split(" ")[] | {name: ., installed: ($inst[.] // null)}],
          firmware: $fw, history: $hist, run: $run, busybox:$busybox}'
    exit 0
fi

if [ "$ACTION" = ext-update-control ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = POST ] || { echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
    ! updater_mutation_busy || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    read_body 256
    form_only op pkg confirm || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
    OP="$(form_value op)"; PKG="$(form_value pkg)"; CONFIRM="$(form_value confirm)"
    [ -x "$CONFIG_HELPER" ] || { echo '{"ok":false,"error":"action_unavailable"}'; exit 0; }
    CMD="$CONFIG_HELPER" ARG="" START="$(date '+%Y-%m-%dT%H:%M:%S%z')"
    case "$OP" in
        check) ARGS="ext-check now" LABEL=ext-check ;;
        upgrade)
            case "$PKG" in ''|*[!a-z0-9+._-]*) echo '{"ok":false,"error":"invalid_value"}'; exit 0 ;; esac
            [ "${#PKG}" -le 64 ] || { echo '{"ok":false,"error":"invalid_value"}'; exit 0; }
            [ "$PKG" != busybox ] || { echo '{"ok":false,"error":"busybox_recovery_required"}'; exit 0; }
            awk -F'\t' -v p="$PKG" '$1 == p {f = 1} END {exit !f}' "$EXT_STATE/upgradable.tsv" 2>/dev/null ||
                { echo '{"ok":false,"error":"not_upgradable"}'; exit 0; }
            [ "$CONFIRM" = EXT_UPGRADE ] || [ "$CONFIRM" = EXT_UPGRADE_CRITICAL ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
            MODE=manual; [ "$CONFIRM" = EXT_UPGRADE_CRITICAL ] && MODE=critical
            ARGS="ext-upgrade $PKG $MODE" LABEL="ext-upgrade-$PKG" ;;
        # AdGuard's own build for this processor, pinned by VWARD (a broken or an older one replaced).
        agh-official)
            [ "$CONFIRM" = AGH_OFFICIAL ] || { echo '{"ok":false,"error":"confirmation_required"}'; exit 0; }
            ARGS="ext-agh-official install" LABEL="ext-upgrade-adguardhome-go" ;;
        *) echo '{"ok":false,"error":"unknown_action"}'; exit 0 ;;
    esac
    run_detached "$EXT_RUN_DIR" ext_update_busy
fi

if [ "$ACTION" = "control" ] || [ "$ACTION" = "update-control" ]; then
    header_json
    [ "${REQUEST_METHOD:-GET}" = POST ] || {
        echo '{"ok":false,"error":"method_not_allowed"}'
        exit 0
    }

    read_body 256
    OP="$(form_value op)"
    if [ "$ACTION" = update-control ] && [ "$OP" = apply-dns-candidate ]; then
        form_only op confirm candidate || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
        CANDIDATE="$(form_value candidate)"
        case "$CANDIDATE" in ''|*[!0-9a-f]*) echo '{"ok":false,"error":"invalid_candidate"}'; exit 0 ;; esac
        [ "${#CANDIDATE}" -eq 64 ] || { echo '{"ok":false,"error":"invalid_candidate"}'; exit 0; }
    else
        form_only op confirm || { echo '{"ok":false,"error":"unknown_parameter"}'; exit 0; }
    fi
    CONFIRM="$(form_value confirm)"

    # One control action at a time; a lock whose owner is gone (killed with the
    # request) is taken over instead of blocking every later action.
    LOCK=${VWARD_CONSOLE_CONTROL_LOCK:-/tmp/vward-console-control.lock}
    if ! mkdir "$LOCK" 2>/dev/null; then
        read_first "$LOCK/pid" LOCK_PID
        LOCK_LIVE=1
        case "$LOCK_PID" in
            ''|*[!0-9]*) [ -n "$(find "$LOCK" -maxdepth 0 -mmin +2 2>/dev/null)" ] && LOCK_LIVE=0 ;;
            *) kill -0 "$LOCK_PID" 2>/dev/null || LOCK_LIVE=0 ;;
        esac
        if [ "$LOCK_LIVE" = 1 ] || ! { rm -rf "${LOCK:?}" && mkdir "$LOCK" 2>/dev/null; }; then
            echo '{"ok":false,"error":"control_busy"}'
            exit 0
        fi
    fi
    echo $$ > "$LOCK/pid"
    trap 'rm -rf "${LOCK:?}"; console_mutation_leave' EXIT
    trap 'exit 1' HUP INT TERM

    if [ "$ACTION" = control ] && updater_mutation_busy; then
        echo '{"ok":false,"error":"updater_busy"}'
        exit 0
    fi
    if [ "$ACTION" = control ]; then
        console_mutation_enter || { echo '{"ok":false,"error":"updater_busy"}'; exit 0; }
    fi

    CMD=""; ARG=""; REQUIRED=""; LABEL=""; COMP=""
    if [ "$ACTION" = control ]; then
        case "$OP" in
            refresh-hints) COMP=route-tools; CMD=/opt/bin/vward-route-hints-update.sh; LABEL=refresh-hints ;;
            route-reconcile) COMP=route-reconciler; CMD=/opt/bin/vward-route-reconciler.sh; REQUIRED=ROUTE_RECONCILE; LABEL=route-reconcile ;;
            policy-refresh) COMP=policy-sync; CMD=/opt/bin/vward-policy-sync.sh; ARG=sync; REQUIRED=POLICY_REFRESH; LABEL=policy-refresh ;;
            policy-reconcile) COMP=policy-sync; CMD=/opt/bin/vward-policy-sync.sh; ARG=--reconcile; REQUIRED=POLICY_RECONCILE; LABEL=policy-reconcile ;;
            tunnel-health) COMP=tunnel-guard; CMD=/opt/bin/vward-tunnel-health.sh; LABEL=tunnel-health ;;
            housekeeping) CMD=/opt/bin/vward-housekeeping.sh; LABEL=housekeeping ;;
            wan-renew) COMP=wan-guard; CMD=/opt/bin/vward-wan-recovery.sh; ARG=dhcp-renew; REQUIRED=WAN_RENEW; LABEL=wan-renew ;;
            wan-bounce) COMP=wan-guard; CMD=/opt/bin/vward-wan-recovery.sh; ARG=wan-bounce; REQUIRED=WAN_BOUNCE; LABEL=wan-bounce ;;
            *) echo '{"ok":false,"error":"unknown_control_action"}'; exit 0 ;;
        esac
    else
        CMD=${VWARD_UPDATER_BIN:-/opt/share/vward/updater/current/vward-update.sh}
        USTATE=/opt/var/lib/vward/updater
        UPHASE="$(sed -n 's/^phase=//p' "$USTATE/journal.state" 2>/dev/null | tail -n 1)"
        [ -n "$UPHASE" ] || UPHASE=IDLE
        UPENDING=0
        [ -r "$USTATE/pending/manifest.json" ] && [ -r "$USTATE/pending/pending.state" ] && UPENDING=1
        UBACKUP="$(sed -n 's/^active_backup=//p' "$USTATE/journal.state" 2>/dev/null | tail -n 1)"
        UROLLBACK=0
        case "$UBACKUP" in /opt/var/backups/vward/*) [ -r "$UBACKUP/files.tsv" ] && [ -r "$UBACKUP/backup.meta" ] && UROLLBACK=1 ;; esac
        case "$OP" in
            check) ARG=--check; LABEL=update-check ;;
            apply)
                [ "$UPENDING" -eq 1 ] || { echo '{"ok":false,"error":"no_pending_update"}'; exit 0; }
                case "$UPHASE" in AVAILABLE|VERIFIED|IDLE|COMMITTED) ;; *) echo '{"ok":false,"error":"state_action_not_allowed"}'; exit 0 ;; esac
                ARG=--apply-pending; REQUIRED=APPLY_UPDATE; LABEL=update-apply
                ;;
            apply-dns-candidate)
                [ "$UPENDING" -eq 1 ] || { echo '{"ok":false,"error":"no_pending_update"}'; exit 0; }
                case "$UPHASE" in AVAILABLE|VERIFIED|IDLE|COMMITTED) ;; *) echo '{"ok":false,"error":"state_action_not_allowed"}'; exit 0 ;; esac
                ARGS="--apply-pending-dns $CANDIDATE"; REQUIRED=APPLY_DNS_VWARD_UPDATE; LABEL=update-apply
                ;;
            retry)
                [ "$UPENDING" -eq 1 ] && [ "$UPHASE" = FAILED ] || { echo '{"ok":false,"error":"state_action_not_allowed"}'; exit 0; }
                ARG=--apply-pending; REQUIRED=RETRY_UPDATE; LABEL=update-retry
                ;;
            rollback)
                [ "$UROLLBACK" -eq 1 ] || { echo '{"ok":false,"error":"rollback_unavailable"}'; exit 0; }
                ARG=--rollback; REQUIRED=ROLLBACK_UPDATE; LABEL=update-rollback
                ;;
            recover)
                case "$UPHASE" in INSTALLING|VERIFYING|ROLLING_BACK|RECOVERY_REQUIRED|COMMIT_PREPARED|CHECKING|VERIFIED|BACKING_UP) ;; *) echo '{"ok":false,"error":"recovery_not_required"}'; exit 0 ;; esac
                ARG=--recover; REQUIRED=RECOVER_UPDATE; LABEL=update-recover
                ;;
            *) echo '{"ok":false,"error":"unknown_update_action"}'; exit 0 ;;
        esac
    fi

    [ -z "$COMP" ] || ! component_disabled "$COMP" || {
        echo '{"ok":false,"error":"component_disabled"}'
        exit 0
    }
    [ -x "$CMD" ] || {
        echo '{"ok":false,"error":"action_unavailable"}'
        exit 0
    }
    [ -z "$REQUIRED" ] || [ "$CONFIRM" = "$REQUIRED" ] || {
        echo '{"ok":false,"error":"confirmation_required"}'
        exit 0
    }

    START="$(date '+%Y-%m-%dT%H:%M:%S%z')"
    # A confirmed «Установить» or «Повторить» from VWARD installs now, not at the scheduled time.
    case "$LABEL" in update-apply|update-retry) VWARD_UPDATE_MANUAL=1; export VWARD_UPDATE_MANUAL ;; esac
    [ "$ACTION" = update-control ] && run_detached "$UPDATE_RUN_DIR" updater_busy
    case "$LABEL" in
        refresh-hints|route-reconcile|policy-refresh|policy-reconcile|housekeeping) run_detached "$CONTROL_RUN_DIR" control_busy ;;
    esac
    if [ -n "$ARG" ]; then OUT="$("$CMD" "$ARG" 2>&1)"; else OUT="$("$CMD" 2>&1)"; fi
    RC=$?
    SAFE_OUT="$(printf '%s\n' "$OUT" | tail -n 120)"
    printf '%s|CONSOLE_ACTION|action=%s rc=%s\n' "$START" "$LABEL" "$RC" >> /opt/var/log/vward/console-audit.log
    OUT_JSON="$(printf '%s' "$SAFE_OUT" | "$JQ" -Rs .)"
    if [ "$RC" -eq 0 ]; then OK=true; else OK=false; fi
    printf '{"ok":%s,"action":"%s","rc":%s,"output":%s}\n' "$OK" "$LABEL" "$RC" "$OUT_JSON"
    exit 0
fi

# «Система → Стабильность»: what the real-time watcher (vward-sentinel) saw - its state now,
# an hourly line for 7 days, the CPU of each component since boot, the latest events of
# the watcher's actions and of the cron supervisor. The Panel computes the index.
if [ "$ACTION" = stability ]; then
    header_json
    SN_STATE=${VWARD_SENTINEL_STATE:-/tmp/vward-sentinel}
    SN_PID=${VWARD_SENTINEL_PIDFILE:-/opt/var/run/vward/sentinel.pid}
    SN_HOURS=${VWARD_SENTINEL_HOURS:-/opt/var/lib/vward/sentinel/hours.tsv}
    SN_BIN=${VWARD_SENTINEL_BIN:-/opt/share/vward/sentinel/vward-sentinel}
    SN_LOG=${VWARD_SENTINEL_LOG:-/opt/var/log/vward-sentinel.log}
    SUP_LOG=${VWARD_SUPERVISOR_LOG:-/opt/var/log/vward-cron-supervisor.log}
    CPU_DIR=${VWARD_CPU_DIR:-/tmp/vward-cpu}
    RUNNING=false
    SP=
    [ -r "$SN_PID" ] && read -r SP < "$SN_PID"
    case "$SP" in ''|*[!0-9]*) ;; *) ! kill -0 "$SP" 2>/dev/null || RUNNING=true ;; esac
    INSTALLED=false
    [ ! -x "$SN_BIN" ] || INSTALLED=true
    SD=$(umask 077; mktemp -d /tmp/vward-stability.XXXXXX 2>/dev/null) || { echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
    trap 'rm -rf "${SD:?}"' EXIT
    {
        # State: numbers as numbers; watch=name|pid|rss|base|max|limit|cpu_x100|downs|leaks.
        awk -F= 'BEGIN {printf "{"}
            $1 == "watch" {split($2, w, "|"); if (w[1] !~ /^[A-Za-z0-9_.-]+$/) next; ws = ws (ws ? "," : "") sprintf("{\"name\":\"%s\",\"pid\":%d,\"rss_kb\":%d,\"base_kb\":%d,\"max_kb\":%d,\"limit_kb\":%d,\"cpu_x100\":%d,\"downs\":%d,\"leaks\":%d}", w[1], w[2], w[3], w[4], w[5], w[6], w[7], w[8], w[9]); next}
            $1 ~ /^[a-z_0-9]+$/ && $2 ~ /^-?[0-9]+$/ {printf "%s\"%s\":%s", (n++ ? "," : ""), $1, $2 + 0}
            END {printf "%s\"watch\":[%s]}", (n ? "," : ""), ws}' "$SN_STATE/state" 2>/dev/null || printf '{}'
    } > "$SD/state"
    {
        awk -F'\t' 'BEGIN {printf "["} NF >= 10 && $1 ~ /^[0-9]+$/ {printf "%s[%d,%d,%d,%d,%d,%d,%d,%d,%d,%d]", (n++ ? "," : ""), $1, $2, $3, $4, $5, $6, $7, $8, $9, $10} END {printf "]"}' "$SN_HOURS" 2>/dev/null || printf '[]'
    } > "$SD/hours"
    {
        printf '['
        n=0
        for f in "$CPU_DIR"/*; do
            [ -f "$f" ] || continue
            c=${f##*/}
            case "$c" in ''|.*|*[!A-Za-z0-9_.-]*) continue ;; esac
            r= cs=
            read -r r cs 2>/dev/null < "$f"
            case "$r$cs" in ''|*[!0-9]*) continue ;; esac
            [ "$n" = 0 ] || printf ','
            printf '{"component":"%s","runs":%s,"cs":%s}' "$c" "$r" "$cs"
            n=1
        done
        printf ']'
    } > "$SD/cpu"
    # The latest events: the watcher's actions and the supervisor's restarts, newest first.
    { tail -n 40 "$SN_LOG" 2>/dev/null
      tail -n 200 "$SUP_LOG" 2>/dev/null | grep -E '\|(MEM_|PANEL_|AGH_|CROND_|SENTINEL_)'; } |
        awk -F'|' 'NF >= 2 && $1 ~ /^[0-9-]+ [0-9:]+$/ {print}' | sort -r | head -n 30 |
        "$JQ" -R -s -c 'split("\n") | map(select(length > 0) | split("|") | {at: .[0], what: (.[1:] | join("|"))})' > "$SD/events" 2>/dev/null || echo '[]' > "$SD/events"
    # What the watcher does not see (ROADMAP 4.5): the tunnels passed traffic (the quality
    # agent's checks of the last hour), the update feed answered, curl did not crash on HTTPS,
    # Keenetic answered in time. Nothing known - null, «не проверено» in the Panel.
    NOW=$(date +%s)
    {
        awk -F'\t' -v cut="$((NOW - 3600))" 'BEGIN {printf "["}
            $1 ~ /^[0-9]+$/ && $1 >= cut && $2 ~ /^[A-Za-z0-9_.-]+$/ && $4 ~ /^[0-9]+$/ {n[$2]++; if ($4 + 0 < 100) ok[$2]++}
            END {for (k in n) printf "%s{\"name\":\"%s\",\"n\":%d,\"ok\":%d}", (c++ ? "," : ""), k, n[k], ok[k]; printf "]"}' \
            "${VWARD_TUNNEL_QUALITY_DIR:-/tmp/vward-tunnel-quality}/samples.tsv" 2>/dev/null || printf '[]'
    } > "$SD/tunnels"
    FEED_OK= FEED_FAIL= FEED_RC=
    # The feed's last look lives in RAM since 08.11; the old file after a reboot, until the next check.
    UFEED_FILE=${VWARD_UPDATE_FEED_STATE:-/tmp/vward-update-feed.state}
    [ -r "$UFEED_FILE" ] || UFEED_FILE="${VWARD_UPDATE_STATE_DIR:-/opt/var/lib/vward/updater}/feed.state"
    kv_file "$UFEED_FILE" ok_at=FEED_OK fail_at=FEED_FAIL fail_rc=FEED_RC
    TLS_AT=
    TLS_FLAG=${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}
    [ -z "$(find "$TLS_FLAG" -mmin -60 2>/dev/null)" ] || TLS_AT=$(date -r "$TLS_FLAG" +%s 2>/dev/null)
    RCI_DAY=$(awk -F'\t' -v cut="$((NOW - 86400))" '$1 ~ /^[0-9]+$/ && $1 >= cut {n++; l = $1} END {printf "%d %d", n, l}' "${VWARD_RCI_FAIL_LOG:-/tmp/vward-rci-fail.log}" 2>/dev/null)
    # All of Keenetic's requests of the last 24 hours of uptime (25 files by the hour, the hour
    # on the first line, a dot a request).
    RCI_CD=${VWARD_RCI_CALLS:-/tmp/vward-rci-calls} RCI_UP=
    read -r RCI_UP _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    RCI_UP=${RCI_UP%%.*}
    # Each hour's file by itself (fix.39): read together, the files glued the next hour to the dots
    # before it, and every hour counted as the first file's - all of them, or none.
    RCI_CALLS=0
    if command -v vward_hour_sum >/dev/null 2>&1; then
        vward_hour_sum "$RCI_CD" $((${RCI_UP:-0} / 3600 - 23)) $((${RCI_UP:-0} / 3600)); RCI_CALLS=$_VHS
    fi
    # Memory of the router and of every running program of VWARD and AdGuard Home (owner 02.11:
    # the list was partial, AdGuard Home the largest): resident and swapped out, one way for all
    # (/proc/PID/status VmRSS/VmSwap).
    MEM="$(awk '$1 ~ /^(MemTotal|MemAvailable|SwapTotal|SwapFree):$/ {sub(":", "", $1); printf "%s\"%s\":%d", (n++ ? "," : ""), $1, $2}' "${VWARD_PROC:-/proc}/meminfo" 2>/dev/null)"
    {
        printf '['; pn=0
        ps w 2>/dev/null | awk '{for (i = 5; i <= NF; i++) {b = $i; sub(/.*\//, "", b)
            if (b ~ /^(vward-route-engine\.sh|vward-sentinel|vward-cron-supervisor\.sh|vward-dnscap|vward-awg|xray|lighttpd|AdGuardHome|https_dns_proxy|sing-box|dnsmasq)$/) {print $1 "\t" b; next}}}' |
        while IFS="$(printf '\t')" read -r PP PN; do
            PR=$(awk '$1 == "VmRSS:" {r = $2} $1 == "VmSwap:" {w = $2} $1 == "PPid:" {pp = $2} END {printf "%d %d %d", r, w, pp}' "${VWARD_PROC:-/proc}/$PP/status" 2>/dev/null)
            set -- $PR
            [ "${1:-0}" -gt 0 ] || continue
            [ "$pn" = 0 ] || printf ','
            printf '{"name":"%s","pid":%s,"rss_kb":%s,"swap_kb":%s,"ppid":%s}' "$PN" "$PP" "$1" "$2" "$3"; pn=1
        done
        printf ']'
    } > "$SD/progs"
    "$JQ" -e 'type == "array"' "$SD/progs" >/dev/null 2>&1 || echo '[]' > "$SD/progs"
    "$JQ" -n -c --argjson running "$RUNNING" --argjson installed "$INSTALLED" \
        --argjson mem "{${MEM}}" --slurpfile progs "$SD/progs" \
        --slurpfile state "$SD/state" --slurpfile hours "$SD/hours" \
        --slurpfile cpu "$SD/cpu" --slurpfile events "$SD/events" --slurpfile tunnels "$SD/tunnels" \
        --arg now "$NOW" --arg fok "$FEED_OK" --arg ffail "$FEED_FAIL" --arg frc "$FEED_RC" --arg tls "$TLS_AT" --arg rci "${RCI_DAY:-0 0}" --arg rcalls "${RCI_CALLS:-0}" \
        'def num: tonumber? // null;
         {ok: true, sentinel: {running: $running, installed: $installed}, state: $state[0], hours: $hours[0], cpu: $cpu[0], events: $events[0],
          mem: $mem, progs: ($progs[0] | map(select(.name as $n | . as $p | ($progs[0] | any(.pid == $p.ppid and .name == $n)) | not))),
          checks: {now: ($now | num), tunnels: $tunnels[0], feed_ok_at: ($fok | num), feed_fail_at: ($ffail | num), feed_fail_rc: ($frc | num),
                   https_crash_at: ($tls | num), rci_fails_day: ($rci | split(" ")[0] | num), rci_calls_day: ($rcalls | num), rci_fail_at: ($rci | split(" ")[1] | num | if . == 0 then null else . end)}}' 2>/dev/null ||
        echo '{"ok":false,"error":"stability_unavailable"}'
    exit 0
fi

if [ "$ACTION" = "ping" ]; then
    header_json
    echo '{"ok":true,"service":"vward-console"}'
    exit 0
fi

# log_file NAME: the journal file a «Журналы» source reads (nothing: unknown). The same names as
# vward-console-config.sh's op_journal clear (check-console-logs-all compares them).
log_file() {
    case "$1" in
        wan)
            echo /opt/var/log/vward-wan-guard.log
            ;;
        recovery)
            echo /opt/var/log/vward-wan-guard-recovery.log
            ;;
        cron)
            echo /opt/var/log/crond.log
            ;;
        routing)
            echo /tmp/vward-route-reconciler-maint.cron.out
            ;;
        adaptive)
            echo /opt/var/log/vward-route-engine-events.log
            ;;
        core)
            # Autopodbor in Go (vward-core adaptive, owner 11.11.2026): its own journal.
            echo /opt/var/log/vward-core-adaptive.log
            ;;
        updater)
            # Every engine run, from the hourly watch and from the Panel alike.
            echo /opt/var/log/vward/updater.log
            ;;
        tunnel)
            echo /opt/var/log/vward-tunnel-guard.log
            ;;
        dnsrules)
            echo /opt/var/log/vward-tunnel-health.log
            ;;
        policy)
            echo /opt/var/log/vward-policy-audit-summary.log
            ;;
        policyrun)
            echo /opt/var/log/vward-policy-audit-chain.log
            ;;
        policysync)
            echo /opt/var/log/vward-policy-sync-sync.log
            ;;
        console)
            echo /opt/var/log/vward/console-audit.log
            ;;
        wifi)
            echo /opt/var/log/vward-wifi-client-guard.log
            ;;
        ads)
            echo /opt/var/log/vward-ads-privacy-guard.log
            ;;
        awg)
            echo /opt/var/log/vward-awg-engine.log
            ;;
        vless)
            echo /opt/var/log/vward-vless-engine.log
            ;;
        sentinel)
            echo /opt/var/log/vward-sentinel.log
            ;;
        supervisor)
            echo /opt/var/log/vward-cron-supervisor.log
            ;;
        housekeeping)
            echo /opt/var/log/vward-housekeeping.log
            ;;
        integrity)
            echo /opt/var/log/vward-integrity.log
            ;;
        off)
            echo /opt/var/log/vward-off.log
            ;;
        *)
            return 1
            ;;
    esac
}
# «Все» in one answer (owner 12.11.2026: one request instead of one per journal): every source
# but crond's own record, each after a «@@VWARD-LOG name» line; the Panel merges them.
LOG_ALL_NAMES="wan recovery tunnel dnsrules adaptive core routing policy policyrun ads updater console awg vless supervisor housekeeping integrity off"

if [ "$ACTION" = "log" ]; then

    NAME="$(qget name)"
    COUNT="$(qget count)"
    case "$COUNT" in ''|*[!0-9]*) COUNT=200 ;; esac
    # Up to 1000 lines: a section's own page keeps the few events worth showing.
    [ "$COUNT" -ge 20 ] 2>/dev/null && [ "$COUNT" -le 1000 ] 2>/dev/null || COUNT=200
    # hours=N (1-168): only the entries of the last N hours (owner 02.11: «Журналы» load the
    # last 24 hours, cut here, not in the browser). Older entries stay in the file and its
    # archives. No hours: as before (a section's own page shows its last events, however old).
    HOURS="$(qget hours)"
    case "$HOURS" in ''|*[!0-9]*) HOURS="" ;; esac
    [ -z "$HOURS" ] || { [ "$HOURS" -ge 1 ] && [ "$HOURS" -le 168 ]; } || HOURS=24
    # full=1: the whole live journal, for «Скачать» (owner 13.11.2026: it saved only the entries shown).
    # The archives of earlier days come with «Архивировать».
    FULL="$(qget full)"; [ "$FULL" = 1 ] || FULL=
    TIMELINE="$(qget timeline)"
    HISTORY="$(qget history)"
    [ "$NAME" != keenetic ] || TIMELINE=1

    # The two technical files also contain unrelated state and command output.
    # Only these timestamped diagnostics and their known fields reach the Panel.
    log_rows() {
        case "$2" in
            dnsrules|policyrun)
                awk -v source="$2" '
                    substr($0, 1, 19) !~ /^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9] [0-9][0-9]:[0-9][0-9]:[0-9][0-9]$/ {next}
                    source == "dnsrules" && /^[^|]*\|DNS_RULES result=(ok|mismatch|mismatch_observed|gave_up|unknown|no_live_file)( |$)/ {
                        printf "%s|DNS_RULES|%s", substr($0, 1, 19), $3
                        for (i = 4; i <= NF; i++)
                            if ($i ~ /^(config|live|reapplied|would_reapply|try|tries)=[0-9]+$/ || $i ~ /^resolves=(yes|no|skipped)$/)
                                printf "|%s", $i
                        printf "\n"
                    }
                    source == "policyrun" {
                        stamp = substr($0, 1, 19)
                        event = substr($0, 21)
                        if (event == "===== AUDIT_CHAIN_START =====")
                            print stamp "|POLICY_SCAN_START"
                        else if (event ~ /^CHAIN_ABORT audit_rc=[0-9]+$/)
                            print stamp "|POLICY_SCAN_ABORT|" $4
                        else if (event ~ /^CHAIN_ABORT signal=(HUP|INT|TERM)$/)
                            print stamp "|POLICY_SCAN_ABORT|" $4
                        else if (event == "CHAIN_ABORT audit_summary_not_confirmed")
                            print stamp "|POLICY_SCAN_ABORT|reason=summary_unconfirmed"
                        else if (event == "SUBNET_SYNC_START")
                            print stamp "|POLICY_SYNC_START"
                        else if (event ~ /^SUBNET_SYNC_FINISHED rc=[0-9]+$/)
                            print stamp "|POLICY_SYNC_RESULT|" $4
                    }' "$1" 2>/dev/null
                ;;
            *)
                if [ "$3" -gt 0 ]; then tail -n "$3" "$1" 2>/dev/null; else cat "$1" 2>/dev/null; fi
                ;;
        esac
    }

    # Read bounded diagnostic history only, at export time. Success here does
    # not attest ordinary DNS queries, and failure does not prove DNS is down.
    log_dns_listener_history() {
        DNS_PILOT="${VWARD_ROOT_PREFIX:-}/opt/bin/vward-dns-media.sh"
        [ -x "$DNS_PILOT" ] || return 0
        for DNS_ROLE in 0 1; do
            DNS_REASON=
            if [ "$DNS_ROLE" = 0 ]; then DNS_NAME=media; else DNS_NAME=auto; fi
            if DNS_RECORDS="$(VWARD_DNS_AUTO_ROLE="$DNS_ROLE" "$DNS_PILOT" faults 2>&1)"; then
                printf '%s\n' "$DNS_RECORDS" | LC_ALL=C awk -v role="$DNS_NAME" '
                    $1 ~ /^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9]T[0-9][0-9]:[0-9][0-9]:[0-9][0-9]Z$/ &&
                    $2 ~ /^reason=[a-z_]+$/ && NF<=12 && length($0)<=255 && $0 !~ /[^a-zA-Z0-9: .,_=-]/ {
                        print $1 "|DNS_LISTENER|role=" role "|" substr($0,length($1)+2)
                    }'
                DNS_STATE=read_ok
            else
                DNS_STATE=unavailable
                # Classify only an exact, known helper error; never export its raw stderr.
                case "$DNS_RECORDS" in
                    error=binary_missing|error=profile_missing|error=profile_unavailable|error=invalid_pilot_address)
                        DNS_REASON=" reason=${DNS_RECORDS#error=}" ;;
                    *) DNS_REASON=' reason=unclassified' ;;
                esac
            fi
            printf '%s|DNS_LISTENER_HISTORY|role=%s result=%s%s\n' "$(date -u +%Y-%m-%dT%H:%M:%SZ)" "$DNS_NAME" "$DNS_STATE" "$DNS_REASON"
        done
    }

    # log_show FILE SOURCE: live records, with the same limits applied after projection.
    log_show() {
        FILE="$1"

        # Empty, not created yet and unreadable are different states (owner 2026-11-01): the
        # Panel shows which source has nothing and which cannot be read.
        if [ -z "$FILE" ]; then
            echo "Журнал недоступен: неизвестный журнал."
        elif [ -n "$FULL" ] && [ -r "$FILE" ] && [ -s "$FILE" ]; then
            case "$2" in
                dnsrules|policyrun)
                    LOG_OUT="$(log_rows "$FILE" "$2" 0)"
                    if [ -n "$LOG_OUT" ]; then printf '%s\n' "$LOG_OUT"; else echo "Журнал пуст: записей пока нет."; fi
                    ;;
                *) log_rows "$FILE" "$2" 0 ;;
            esac
        elif [ -r "$FILE" ] && [ -s "$FILE" ] && [ -n "$HOURS" ]; then
            # An entry starts with its time («2026-11-02 10:51:03», «…T…», with «Z»/«+0300» or
            # without - then the router's own time); lines without a time belong to the entry above.
            # A journal without times at all (a program's raw output) is shown as it is.
            LOG_NOW="$(date +%s)" LOG_TZ="$(date +%z)"
            LOG_OUT="$(log_rows "$FILE" "$2" "$((COUNT * 5))" | awk -v now="$LOG_NOW" -v tz="$LOG_TZ" -v h="$HOURS" '
                function ep(t, z,    y, m, d, o) {
                    y = substr(t, 1, 4) + 0; m = substr(t, 6, 2) + 0; d = substr(t, 9, 2) + 0
                    if (m <= 2) { y--; m += 9 } else m -= 3
                    d = 365 * y + int(y / 4) - int(y / 100) + int(y / 400) + int((153 * m + 2) / 5) + d - 719469
                    if (z == "") z = tz
                    o = 0; if (z != "Z") { gsub(/:/, "", z); o = (substr(z, 1, 1) == "-" ? -1 : 1) * (substr(z, 2, 2) * 3600 + substr(z, 4, 2) * 60) }
                    return d * 86400 + substr(t, 12, 2) * 3600 + substr(t, 15, 2) * 60 + substr(t, 18, 2) - o
                }
                {
                    if (match($0, /^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9][ T][0-9][0-9]:[0-9][0-9]:[0-9][0-9]/)) {
                        dated++; z = substr($0, 20); sub(/^\.[0-9]+/, "", z); sub(/^ +/, "", z)
                        if (z ~ /^Z/) z = "Z"; else if (z ~ /^[+-][0-9][0-9]:?[0-9][0-9]/) { z = substr(z, 1, 6); sub(/[^0-9]$/, "", z) } else z = ""
                        keep = (ep($0, z) >= now - h * 3600)
                    }
                    if (keep) print; else if (!dated) raw[++nr] = $0
                }
                END { if (!dated) for (i = 1; i <= nr; i++) print raw[i] }')"
            if [ -n "$LOG_OUT" ]; then
                printf '%s\n' "$LOG_OUT" | tail -n "$COUNT"
            else
                echo "За последние $HOURS ч записей нет: старые записи остаются в файле журнала и в архиве."
            fi
        elif [ -r "$FILE" ] && [ -s "$FILE" ]; then
            case "$2" in
                dnsrules|policyrun)
                    LOG_OUT="$(log_rows "$FILE" "$2" 0 | tail -n "$COUNT")"
                    if [ -n "$LOG_OUT" ]; then printf '%s\n' "$LOG_OUT"; else echo "Журнал пуст: записей пока нет."; fi
                    ;;
                *) log_rows "$FILE" "$2" "$COUNT" ;;
            esac
        elif [ -r "$FILE" ]; then
            echo "Журнал пуст: записей пока нет."
        elif [ -e "$FILE" ]; then
            echo "Журнал недоступен: нет прав на чтение."
        else
            echo "Журнал ещё не создан: программа пока ничего не записала."
        fi
        if [ "$2" = dnsrules ] && { [ "$NAME" = dnsrules ] || [ -n "$FULL" ]; }; then log_dns_listener_history; fi
    }

    # The unified journal uses bounded snapshots. Legacy callers keep their original response.
    if [ "$TIMELINE" = 1 ]; then
        [ "${REQUEST_METHOD:-GET}" = GET ] || { header_json; echo '{"ok":false,"error":"method_not_allowed"}'; exit 0; }
        HOURS=${HOURS:-24}
        LOG_NOW=$(date +%s)
        LOG_TZ=$(date +%z)
        LOG_CUTOFF=$((LOG_NOW - HOURS * 3600))
        LOG_ARCHIVE_FROM=$(date -d "@$LOG_CUTOFF" '+%Y%m%d-%H%M%S' 2>/dev/null) || LOG_ARCHIVE_FROM=
        LOG_WORK="$(umask 077; mktemp -d /tmp/vward-console-timeline.XXXXXX)" || { header_json; echo '{"ok":false,"error":"temporary_file_unavailable"}'; exit 0; }
        trap 'rm -rf "$LOG_WORK"' EXIT

        log_filter_entries() {
            awk -v cutoff="$LOG_CUTOFF" -v now="$LOG_NOW" -v tz="$LOG_TZ" -v cap="$1" -v native="$2" -v h="$HOURS" '
                function epoch(t, z,    y,m,d,o) {
                    y=substr(t,1,4)+0; m=substr(t,6,2)+0; d=substr(t,9,2)+0
                    if (m<=2) {y--; m+=9} else m-=3
                    d=365*y+int(y/4)-int(y/100)+int(y/400)+int((153*m+2)/5)+d-719469
                    if (z=="") z=tz
                    gsub(/:/,"",z); o=(z=="Z" ? 0 : (substr(z,1,1)=="-" ? -1 : 1)*(substr(z,2,2)*3600+substr(z,4,2)*60))
                    return d*86400+substr(t,12,2)*3600+substr(t,15,2)*60+substr(t,18,2)-o
                }
                function safe(s, prefix,    low) {
                    low=tolower(s)
                    if (low ~ /begin [a-z ]*private key/) pem=1
                    if (pem || low ~ /(^|[^a-z])(authorization|cookie|set-cookie|password|passwd|passphrase|[a-z_-]*token|[a-z_-]*secret|[a-z_-]*api[-_ ]?key|private[-_ ]?key|preshared[-_ ]?key|psk|client[-_ ]?id)"?[[:space:]]*[:=]/ ||
                        low ~ /(bearer[[:space:]]|basic[[:space:]][a-z0-9+\/=]{8}|(vless|vmess|trojan|ss|hysteria2|tuic|https?):\/\/)/) {
                        if (low ~ /end [a-z ]*private key/) pem=0
                        return prefix " [скрыто]"
                    }
                    return s
                }
                function save() {
                    if (entry=="") return
                    if (cap) rows[n++ % cap]=entry
                    else print entry
                    entry=""
                }
                {
                    sub(/\r$/, "")
                    if ($0 ~ /^[0-9][0-9][0-9][0-9]-[0-9][0-9]-[0-9][0-9][ T][0-9][0-9]:[0-9][0-9]:[0-9][0-9]/) {
                        save(); dated++
                        z=substr($0,20); sub(/^\.[0-9]+/,"",z); sub(/^ +/,"",z)
                        if (match(z,/^([+-][0-9][0-9]:?[0-9][0-9]|Z)/)) z=substr(z,1,RLENGTH)
                        else z=""
                        at=epoch($0,z); if (!oldest || at<oldest) oldest=at
                        keep=(at>=cutoff && at<=now)
                        stamp=substr($0,1,19); if (z!="") stamp=stamp z
                        prefix=stamp
                        if (native && match($0,/\|KEENETIC\|[a-z]+\|[^|]*\|/)) prefix=substr($0,1,RSTART+RLENGTH-1)
                        redacted=safe($0,prefix)
                        if (keep) entry=redacted
                    } else {
                        line=safe($0,"")
                        if (entry!="") entry=entry "\n    " line
                        else if (!dated && line!="") print "@@VWARD-UNTIMED " line
                    }
                }
                END {
                    save()
                    for (i=(n>cap ? n-cap : 0); i<n; i++) print rows[i % cap]
                    if (cap && n>cap) print "@@VWARD-NOTE Показаны последние записи. Остальные доступны в выгрузке с учётом срока хранения."
                    if (native && (!oldest || oldest>cutoff)) print "@@VWARD-NOTE Начало интервала не покрыто буфером Keenetic. Более ранние записи могли быть вытеснены."
                    if (!native && !cap && oldest>cutoff) print "@@VWARD-NOTE Доступные файлы начинаются позже выбранного интервала. Более ранние записи могли быть удалены при ротации."
                    if (!native && !n && cap && dated && !keep) print "За последние " h " ч записей нет."
                }'
        }

        keenetic_snapshot() (
            umask 077
            dir="$NDM_CACHE_DIR/keenetic-log"; cache="$dir/current"
            mkdir -p "$dir" || exit 1
            cache_good() { [ -f "$cache" ] && ! grep -q '^Журнал недоступен' "$cache"; }
            recent() {
                [ -f "$1" ] || return 1
                at=$(date -r "$1" +%s 2>/dev/null) || return 1
                [ "$LOG_NOW" -ge "$at" ] && [ "$((LOG_NOW-at))" -lt 30 ]
            }
            # Snapshot metadata is committed in the same file as the native rows.
            # Read that file once: a concurrent refresh cannot substitute a new
            # file between a timestamp lookup and reading its corresponding rows.
            emit_snapshot() {
                mode="$1"; at=0; stamp='неизвестно'; legacy=1
                IFS= read -r first || return 1
                case "$first" in
                    '@@VWARD-SNAPSHOT fresh '*)
                        legacy=0; value=${first#'@@VWARD-SNAPSHOT fresh '}
                        case "$value" in ''|0*|*[!0-9]*) :;; *) [ "${#value}" -le 10 ] && at=$value;; esac
                        ;;
                esac
                if [ "$at" = 0 ]; then
                    printf '@@VWARD-SNAPSHOT unknown 0\n'
                else
                    printf '@@VWARD-SNAPSHOT %s %s\n' "$mode" "$at"
                    stamp=$(date -d "@$at" '+%Y-%m-%d %H:%M:%S' 2>/dev/null) || stamp='неизвестно'
                fi
                if [ "$mode" = stale ]; then
                    printf '@@VWARD-NOTE Снимок Keenetic не обновлён; прежние записи на %s.\n' "$stamp"
                fi
                [ "$legacy" = 0 ] || printf '%s\n' "$first"
                cat
            }
            stale_snapshot() {
                if cache_good; then
                    emit_snapshot stale < "$cache"
                else
                    echo 'Журнал недоступен: нет полного ответа системного журнала Keenetic.'
                fi
            }
            if cache_good && recent "$cache"; then emit_snapshot fresh < "$cache"; exit; fi
            if recent "$dir/failure"; then stale_snapshot; exit; fi
            [ -z "$(find "$dir/lock" -maxdepth 0 -mmin +1 2>/dev/null)" ] || rmdir "$dir/lock" 2>/dev/null
            mkdir "$dir/lock" 2>/dev/null || { stale_snapshot; exit; }
            trap 'rm -f "$dir/lock/raw" "$dir/lock/next"; rmdir "$dir/lock"' EXIT
            if (ulimit -f 1024 && "$CURL" --disable --noproxy '*' --fail --silent --connect-timeout 1 --max-time 2 \
                --max-filesize 524288 --header 'Content-Type: application/json' --data '{"once":true,"max-lines":500}' \
                "$VWARD_RCI_BASE/show/log") > "$dir/lock/raw" 2>/dev/null &&
                { printf '@@VWARD-SNAPSHOT fresh %s\n' "$LOG_NOW";
                "$JQ" -er --arg today "$(date '+%Y-%m-%d %H:%M:%S')" --arg zone "$LOG_TZ" '
                    def digits($len):
                        length == $len and all(explode[]; . >= 48 and . <= 57);
                    def clock:
                        length == 8 and .[2:3] == ":" and .[5:6] == ":" and
                        (.[0:2] | digits(2)) and (.[3:5] | digits(2)) and (.[6:8] | digits(2));
                    def timezone:
                        . == "Z" or (
                            (.[0:1] == "+" or .[0:1] == "-") and
                            ((length == 5 and (.[1:] | digits(4))) or
                             (length == 6 and .[3:4] == ":" and
                              (.[1:3] | digits(2)) and (.[4:] | digits(2)))));
                    def stamp_zone:
                        (if startswith(".") then
                            .[1:] | . as $rest |
                            ((explode | map(. < 48 or . > 57) | index(true)) // length) as $first |
                            select($first > 0) | $rest[$first:]
                         else . end) | select(. == "" or timezone);
                    def native_stamp:
                        if length >= 19 and .[4:5] == "-" and .[7:8] == "-" and
                            (.[10:11] == " " or .[10:11] == "T") and
                            (.[0:4] | digits(4)) and (.[5:7] | digits(2)) and
                            (.[8:10] | digits(2)) and (.[11:19] | clock) then
                            . as $stamp | (.[19:] | stamp_zone) as $suffix |
                            if $suffix == "" then $stamp + $zone else $stamp end
                        else
                            split(" ") | map(select(length > 0)) |
                            select(length == 3 and ((.[1] | digits(1)) or (.[1] | digits(2))) and (.[2] | clock)) |
                            . as $m | (["Jan","Feb","Mar","Apr","May","Jun","Jul","Aug","Sep","Oct","Nov","Dec"] | index($m[0])) as $i |
                            select($i != null) |
                            (("0"+(($i+1)|tostring))[-2:] + "-" + ("0"+$m[1])[-2:] + " " + $m[2]) as $tail |
                            (($today[0:4]|tonumber) - (if $tail > $today[5:] then 1 else 0 end) | tostring) + "-" + $tail + $zone
                        end;
                    def component_name:
                        tostring | .[:80] | explode |
                        map(if (. >= 48 and . <= 57) or (. >= 65 and . <= 90) or
                            (. >= 97 and . <= 122) or . == 45 or . == 46 or . == 58 or . == 95
                            then . else 95 end) | implode;
                    def level_name:
                        . as $level |
                        if ["e","err","error","crit","critical","alert","emerg","emergency"] | index($level) then "error"
                        elif ["w","warn","warning"] | index($level) then "warn"
                        elif ["i","info","information","notice","debug","d"] | index($level) then "info"
                        else "unknown" end;
                    select((.log | type) == "object" or (.log | type) == "array") |
                    .continued as $continued |
                    (.log | to_entries | sort_by((.value.id // .key | tonumber?) // 0)) as $rows |
                    [$rows[:500][] | .value | select(type=="object") |
                        (.timestamp // .time // "" | strings | native_stamp) as $time |
                        (.message | if type=="object" then .message else . end | strings) as $msg |
                        ((.message | if type=="object" then .level else null end) // .level // ((.topics // "") | tostring | split(",") | last) // "" |
                            tostring | ascii_downcase |
                            level_name) as $level |
                        (.ident // .component // ((.topics // "") | tostring | split(",") | first) // "" | component_name) as $component |
                        $time + "|KEENETIC|" + $level + "|" + $component + "|" +
                          ($msg | split("\r") | join("") | split("\n") | join("\n    "))] as $events |
                    if ($rows|length)>0 and ($events|length)==0 then error("invalid log rows") else
                        (if $continued==true or ($rows|length)>=500 then "@@VWARD-NOTE Буфер Keenetic ограничен 500 записями за запрос." else empty end),
                        (if ($events|length)<([$rows|length,500]|min) then "@@VWARD-NOTE Часть записей Keenetic имеет неподдерживаемый формат." else empty end),
                        (if ($events|length)==0 then "Журнал пуст: записей пока нет." else $events[] end)
                    end
                ' "$dir/lock/raw"; } > "$dir/lock/next" 2>/dev/null && [ -s "$dir/lock/next" ]; then
                mv -f "$dir/lock/next" "$cache" || { stale_snapshot; exit; }
                rm -f "$dir/failure"
                emit_snapshot fresh < "$cache"
            else
                : > "$dir/failure"
                stale_snapshot
            fi
        )

        # A history has a bounded admission window for new sources/archives.
        # An already-running filesystem read may still overrun (the browser's
        # existing response deadline is unchanged); don't start more work then.
        log_history_time_left() {
            [ "$HISTORY" = 1 ] || return 0
            local lh_now
            [ -n "$LOG_HIST_START" ] && lh_now=$(console_uptime) &&
                [ "$lh_now" -ge "$LOG_HIST_START" ] && [ "$((lh_now-LOG_HIST_START))" -lt 12 ]
        }
        log_timeline_source() {
            local source="$1" file size archive name n cap
            if ! log_history_time_left; then
                echo 'Журнал недоступен: лимит времени выгрузки.'
                return
            fi
            if [ "$source" = keenetic ]; then
                keenetic_snapshot > "$LOG_WORK/native" || echo 'Журнал недоступен: снимок Keenetic ещё не получен.' > "$LOG_WORK/native"
                sed -n '/^@@VWARD-SNAPSHOT /p; /^@@VWARD-NOTE /p; /^Журнал /p' "$LOG_WORK/native"
                if grep -q '^Журнал недоступен' "$LOG_WORK/native"; then return; fi
                sed '/^@@VWARD-SNAPSHOT /d; /^@@VWARD-NOTE /d; /^Журнал /d' "$LOG_WORK/native" | log_filter_entries "$([ "$HISTORY" = 1 ] && echo 0 || echo "$COUNT")" 1
                return
            fi
            file="${VWARD_ROOT_PREFIX:-}$(log_file "$source")"
            n=0; cap="$COUNT"
            if [ "$HISTORY" = 1 ]; then
                cap=0
                for archive in "$LOG_ROOT/vward/archive/${file##*/}".*.gz; do
                    [ -f "$archive" ] && [ ! -L "$archive" ] || continue
                    name=${archive##*/}; name=${name#"${file##*/}".}
                    [ -z "$LOG_ARCHIVE_FROM" ] || ! expr "${name%.gz}" '<' "$LOG_ARCHIVE_FROM" >/dev/null || continue
                    printf '%s\n' "$archive"
                done | LC_ALL=C sort -r | head -n 5 > "$LOG_WORK/archives"
                while IFS= read -r archive; do
                    if ! log_history_time_left; then
                        echo '@@VWARD-NOTE Часть архивов VWARD не прочитана из-за лимита времени.'
                        break
                    fi
                    n=$((n+1))
                    if [ "$n" -gt 4 ]; then echo '@@VWARD-NOTE Часть архивов VWARD не прочитана из-за лимита.'; n=4; break; fi
                    (gzip -dc "$archive" 2>/dev/null; echo $? > "$LOG_WORK/gzip-status") | head -c 131073 > "$LOG_WORK/raw"
                    size=$(wc -c < "$LOG_WORK/raw")
                    if [ "$size" -gt 131072 ]; then echo '@@VWARD-NOTE Архив VWARD усечён по объёму.'; fi
                    if [ "$size" -le 131072 ] && [ "$(cat "$LOG_WORK/gzip-status")" != 0 ]; then
                        echo '@@VWARD-NOTE Архив VWARD прочитан не полностью.'
                    fi
                    log_rows "$LOG_WORK/raw" "$source" 0 > "$LOG_WORK/archive.$n"
                done < "$LOG_WORK/archives"
            fi
            if ! log_history_time_left; then
                : > "$LOG_WORK/live"
                if [ "$n" -eq 0 ]; then echo 'Журнал недоступен: лимит времени выгрузки.'
                else echo '@@VWARD-NOTE Текущий файл VWARD не прочитан из-за лимита времени.'; fi
            elif [ -f "$file" ] && [ -r "$file" ] && [ ! -L "$file" ]; then
                size=$(wc -c < "$file")
                if [ "$size" -gt 131072 ]; then echo '@@VWARD-NOTE Начало файла VWARD пропущено из-за лимита объёма.'; fi
                tail -c 131072 "$file" > "$LOG_WORK/live"
            else
                : > "$LOG_WORK/live"
                if [ "$n" -eq 0 ]; then echo 'Журнал недоступен: файл VWARD не читается или ещё не создан.'
                else echo '@@VWARD-NOTE Текущий файл VWARD недоступен. Показаны доступные архивы.'; fi
            fi
            if [ "$n" -gt 0 ] || [ -s "$LOG_WORK/live" ]; then
                {
                    while [ "$n" -gt 0 ]; do cat "$LOG_WORK/archive.$n"; n=$((n-1)); done
                    log_rows "$LOG_WORK/live" "$source" 0
                } | log_filter_entries "$cap" 0
            fi
        }

        header_text
        LOG_HIST_START=
        if [ "$HISTORY" = 1 ]; then
            renice -n 19 -p $$ >/dev/null 2>&1 || :
            LOG_HIST_START=$(console_uptime) || LOG_HIST_START=
        fi
        printf '@@VWARD-TZ %s\n' "$LOG_TZ"
        case "$NAME" in
            all|vward)
                LNAMES="$LOG_ALL_NAMES"
                if [ "$HISTORY" = 1 ]; then LNAMES="$LNAMES cron wifi policysync"; fi
                if [ "$NAME" = all ]; then LNAMES="$LNAMES keenetic"; fi
                for LN in $LNAMES; do
                    echo "@@VWARD-LOG $LN"
                    log_timeline_source "$LN"
                done
                ;;
            keenetic)
                echo '@@VWARD-LOG keenetic'
                log_timeline_source keenetic
                ;;
            *)
                if log_file "$NAME" >/dev/null; then
                    echo "@@VWARD-LOG $NAME"
                    log_timeline_source "$NAME"
                else echo 'Журнал недоступен: неизвестный журнал.'; fi
                ;;
        esac
        exit 0
    fi

    header_text
    if [ "$NAME" = all ]; then
        for LN in $LOG_ALL_NAMES; do
            echo "@@VWARD-LOG $LN"
            # Tests run on a copy of the router's files (empty prefix on the router).
            log_show "${VWARD_ROOT_PREFIX:-}$(log_file "$LN")" "$LN"
        done
    else
        FILE="$(log_file "$NAME")" || FILE=
        [ -z "$FILE" ] || FILE="${VWARD_ROOT_PREFIX:-}$FILE"
        log_show "$FILE" "$NAME"
    fi
    exit 0
fi

# The live router queries run side by side: one after another they were most of
# the time the overview waited for.
ISP_URL=""
[ -z "${VWARD_WAN_INTERFACE:-}" ] || ISP_URL="$VWARD_RCI_BASE/show/interface?name=$VWARD_WAN_INTERFACE"
FETCH_DIR="$(umask 077; mktemp -d /tmp/vward-console-status.XXXXXX 2>/dev/null)" || FETCH_DIR=""
if [ -n "$FETCH_DIR" ]; then
    trap 'rm -rf "${FETCH_DIR:?}"' EXIT
    router_version > "$FETCH_DIR/ver" &
    [ -z "$ISP_URL" ] || fetch_json "$ISP_URL" > "$FETCH_DIR/isp" &
    fetch_json "$VWARD_RCI_BASE/show/internet/status" > "$FETCH_DIR/inet" &
    fetch_json "$VWARD_RCI_BASE/show/interface" > "$FETCH_DIR/ifaces" &
    wait
    VER="$(cat "$FETCH_DIR/ver" 2>/dev/null)"
    ISP="$(cat "$FETCH_DIR/isp" 2>/dev/null)"
    INET="$(cat "$FETCH_DIR/inet" 2>/dev/null)"
    IFACES="$(cat "$FETCH_DIR/ifaces" 2>/dev/null)"
else
    VER="$(router_version)"
    ISP=""
    [ -z "$ISP_URL" ] || ISP="$(fetch_json "$ISP_URL")"
    INET="$(fetch_json "$VWARD_RCI_BASE/show/internet/status")"
    IFACES="$(fetch_json "$VWARD_RCI_BASE/show/interface")"
fi
[ -n "$VER" ] || VER='{}'
[ -n "$ISP" ] || ISP='{}'
[ -n "$INET" ] || INET='{}'
[ -n "$IFACES" ] || IFACES='{}'
# Keenetic busy (right after a tunnel is created or removed) answers nothing within the time:
# the last answer of the last 10 minutes stands in, with its age; none - «unknown», never
# «no tunnels» (a Viva 2026-10-12: «Туннели WireGuard не найдены» with three tunnels).
IFACES_CACHE="${VWARD_CONSOLE_IFACES_CACHE:-/tmp/vward-console-ifaces.json}" IFACES_AGE=0 IFACES_UNKNOWN=false IFACES_CACHED=false
if [ "$IFACES" != '{}' ]; then
    printf '%s\n' "$IFACES" > "$IFACES_CACHE.$$" 2>/dev/null && mv -f "$IFACES_CACHE.$$" "$IFACES_CACHE" 2>/dev/null || rm -f "$IFACES_CACHE.$$"
elif [ -s "$IFACES_CACHE" ]; then
    IFACES_AGE=$(( $(date +%s) - $(date -r "$IFACES_CACHE" +%s 2>/dev/null || echo 0) ))
    if [ "$IFACES_AGE" -ge 0 ] && [ "$IFACES_AGE" -lt 600 ]; then IFACES="$(cat "$IFACES_CACHE")"; IFACES_CACHED=true; else IFACES_AGE=0 IFACES_UNKNOWN=true; fi
else
    IFACES_UNKNOWN=true
fi

# WireGuard connections with obfuscation (`wireguard asc`) are AmneziaWG in Keenetic's firmware.
AWG_NAMES=
if printf '%s\n' "$IFACES" | "$JQ" -e --arg wan "${VWARD_WAN_INTERFACE:-}" '
    to_entries | any(.key != $wan and (.value | type == "object") and
        ((.value.type // "") | tostring | ascii_downcase) == "wireguard")' >/dev/null 2>&1; then
    AWG_NAMES="$(ndm_cached running "$CONFIG_TTL" "show running-config" | awk '/^interface [^ ]+$/ {cur = $2; next} /^!/ {cur = ""} cur != "" && $1 == "wireguard" && $2 == "asc" {print cur}' | tr '\n' ' ')"
fi
WG_INTERFACES="$(
    printf '%s\n' "$IFACES" |
    "$JQ" -c --arg types "${VWARD_VPN_TYPES:-wireguard openvpn sstp pptp l2tp ike ipsec proxy opkgtun}" --arg wan "${VWARD_WAN_INTERFACE:-}" --arg awgn " $AWG_NAMES" '
        ($types | split(" ")) as $vpn | [
        to_entries[] |
        select((.value | type) == "object" and .key != $wan and
            (((.value.type // "") | tostring | ascii_downcase) as $t | $vpn | index($t))) |
        .key as $n | .value |
        ((.wireguard.peer // .peer // []) | if type == "array" then (.[0] // {}) elif type == "object" then . else {} end) as $p |
        {
            name:$n,
            type:((.type // "") | tostring | ascii_downcase),
            awg:($awgn | contains(" " + $n + " ")),
            description:(.description // ""),
            link:(.link // ""),
            connected:(.connected // ""),
            # On/off is the conf layer of Keenetic: the state of an OpkgTun is the adapter of its program, up while switched off.
            state:(if ((.summary.layer.conf // "") | tostring) == "disabled" then "down" else (.state // "") end),
            address:((.address // "") | tostring),
            mtu:(.mtu // null),
            uptime:(.uptime // null),
            endpoint:((($p["remote-endpoint-address"] // $p.endpoint // $p["remote-address"] // "") | tostring)
                + (if ($p["remote-port"] // null) != null then ":" + ($p["remote-port"] | tostring) else "" end)),
            rx:($p.rxbytes // $p["rx-bytes"] // .rxbytes // null),
            tx:($p.txbytes // $p["tx-bytes"] // .txbytes // null),
            handshake:($p["last-handshake"] // $p.handshake // null)
        }
    ]' 2>/dev/null
)"

[ -n "$WG_INTERFACES" ] || WG_INTERFACES='[]'

GOUT=/tmp/vward-wan-guard.cron.out

# Last WAN guard report: one pass over the file instead of a pipeline per field.
GVERSION="" GMODE="" GCLASS="" GACTION="" DETAIL=""
if [ -r "$GOUT" ]; then
    while IFS= read -r GLINE || [ -n "$GLINE" ]; do
        case "$GLINE" in
            VERSION=*) GVERSION=${GLINE#VERSION=} ;;
            MODE=*) GMODE=${GLINE#MODE=} ;;
            CLASS=*) GCLASS=${GLINE#CLASS=} ;;
            ACTION=*) GACTION=${GLINE#ACTION=} ;;
            carrier=*) DETAIL=$GLINE ;;
        esac
    done < "$GOUT"
fi

CARRIER="" REC_COUNT="" REC_STAGE=""
for DWORD in $DETAIL; do
    case "$DWORD" in
        carrier=*) [ -n "$CARRIER" ] || CARRIER=${DWORD#carrier=} ;;
        recovery_count=*) [ -n "$REC_COUNT" ] || REC_COUNT=${DWORD#recovery_count=} ;;
        recovery_stage=*) [ -n "$REC_STAGE" ] || REC_STAGE=${DWORD#recovery_stage=} ;;
    esac
done

[ -n "$REC_COUNT" ] || REC_COUNT=0
[ -n "$REC_STAGE" ] || REC_STAGE=0

# One process list for every process check.
set -- $(ps w 2>/dev/null | awk -v subnet="$VWARD_LAN_SUBNET" -v address="$VWARD_LAN_ADDRESS" '
    /[c]rond -b/ && crond == "" { crond = $1 }
    /[v]ward-cron-supervisor.sh/ { sup = 1 }
    /[A]dGuardHome/ { agh = 1 }
    /[v]ward-sentinel( |$)/ && !/vward-sentinel-act/ { sen = 1 }
    /[h]ttps-dns-proxy/ { doh = 1 }
    /[v]less-engine\/xray( |$)|[x]ray run/ { xray = 1 }
    /[a]wg-engine\/vward-awg( |$)/ { awg = 1 }
    $6 == "/opt/bin/vward-route-engine.sh" || ($5 ~ /^[{]/ && $7 == "/opt/bin/vward-route-engine.sh") { live++ }
    $5 == "tcpdump" && index($0, "src net " subnet) && index($0, "dst host " address) { tcp++ }
    ($5 ~ /\/vward-dnscap$/ || $6 ~ /\/vward-dnscap$/) && index($0, " " subnet " ") { tcp++ }
    END { print (crond == "" ? "-" : crond), sup + 0, agh + 0, live + 0, tcp + 0, sen + 0, doh + 0, xray + 0, awg + 0 }')
CROND_PID=${1:--}
[ "$CROND_PID" != - ] || CROND_PID=""
SUPERVISOR=${2:-0}
# The other agents as the components agent sees them (ok, late, hung; off), a minute old at most.
AGENTS="$(awk -F= '$1 ~ /^(network|updates|maintenance|state|ssh)$/ && $2 ~ /^(ok|late|hung|off|broken)$/ {printf "%s%s=%s", (n++ ? "," : ""), $1, $2}' "${VWARD_AGENTS_STATE:-/tmp/vward-agents.state}" 2>/dev/null)"
ADGUARD=${3:-0}
# «Компоненты» (fix.32): VWARD's real-time watcher, the DNS capture and Smart DNS's DoH client.
SENTINEL_RUN=${6:-0} DOH_RUN=${7:-0} DNSCAP_RUN=${5:-0} XRAY_RUN=${8:-0} AWG_RUN=${9:-0}
SENTINEL_INST=0; [ ! -x "${VWARD_SENTINEL_BIN:-/opt/share/vward/sentinel/vward-sentinel}" ] || SENTINEL_INST=1
DNSCAP_INST=0; [ ! -x "${VWARD_DNSCAP_BIN:-/opt/share/vward/dnscap/vward-dnscap}" ] || DNSCAP_INST=1
# Lightened VWARD (owner 11.11.2026): the optional parts switched on (NAME.on, all.on = every part),
# and whether Autopodbor runs on the routing core (it captures DNS itself: no vward-dnscap needed).
EXTRAS_ALL=0; [ ! -e "$COMPONENT_STATE/all.on" ] || EXTRAS_ALL=1
EXTRAS_ON=$(for EX_F in "$COMPONENT_STATE"/*.on; do [ -e "$EX_F" ] || continue; EX_N=${EX_F##*/}; EX_N=${EX_N%.on}; case "$EX_N" in all|*[!a-z0-9-]*) ;; *) printf '%s ' "$EX_N" ;; esac; done)
CORE_RUN=0
CORE_PID=$(cat "${VWARD_CORE_PIDFILE:-/opt/var/run/vward/core-adaptive.pid}" 2>/dev/null)
case "$CORE_PID" in ''|*[!0-9]*) ;; *) tr '\000' ' ' < "/proc/$CORE_PID/cmdline" 2>/dev/null | grep -q 'vward-core.*adaptive' && CORE_RUN=1 ;; esac
DOH_INST=0; [ ! -x "${VWARD_DOH_BIN:-/opt/sbin/https-dns-proxy}" ] || DOH_INST=1
# Proof of work, not only of a process (owner 2026-11-01): the watcher wrote its state within
# 3 minutes (1 = yes, 0 = stale, "" = no file); the DNS capture produced host states within
# 15 minutes (1 = yes, "" = no evidence either way: a quiet network is not a failure).
age_of() { [ -e "$1" ] || { echo ""; return; }; a_m=$(date -r "$1" +%s 2>/dev/null) || { echo ""; return; }; echo $(( $(date +%s) - a_m )); }
SEN_AGE=$(age_of "${VWARD_SENTINEL_STATE:-/tmp/vward-sentinel}/state")
SENTINEL_FRESH=""; [ -z "$SEN_AGE" ] || { if [ "$SEN_AGE" -le 180 ]; then SENTINEL_FRESH=1; else SENTINEL_FRESH=0; fi; }
CAP_AGE=$(age_of "${VWARD_ROUTE_VOLATILE_STATE:-/tmp/vward-route-engine-state}")
DNSCAP_FRESH=""; [ -z "$CAP_AGE" ] || [ "$CAP_AGE" -gt 900 ] || DNSCAP_FRESH=1
# dnsmasq, sing-box, the DNS mode and Entware update permissions: one read-only report
# (functions only; nothing is started). Absent libraries -> no data, never a guess.
COMPONENTS_TSV=""
if [ -r /opt/lib/vward/vward-components-status.sh ] && [ -r /opt/lib/vward/vward-entware-pkg.sh ] && [ -r /opt/lib/vward/vward-dns-mode.sh ]; then
    COMPONENTS_TSV=$( . /opt/lib/vward/vward-entware-pkg.sh; . /opt/lib/vward/vward-dns-mode.sh; . /opt/lib/vward/vward-components-status.sh; vward_components_status 2>/dev/null )
fi
# Switched off in «Компоненты», and the component operation under way (one at a time).
CSTATE=${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}
AGH_OFF=0; [ ! -e "$CSTATE/adguardhome.disabled" ] || AGH_OFF=1
MOD_OFF="$(for m in awg vless; do [ ! -e "$CSTATE/module-$m.disabled" ] || printf '%s ' "$m"; done)"
COMP_OP="$(sed -n 's/^op=//p' "${VWARD_COMPONENT_PENDING:-/opt/etc/vward/component-ops/pending}" 2>/dev/null | head -n 1 | tr -cd 'A-Za-z0-9 ._-')"
# The program is on the router at all (its file or its start script): a profile that still names
# AdGuard Home after the USB stick was formatted is not an installation (Viva 2026-10-19).
AGH_INSTALLED=0
for AGH_F in ${VWARD_AGH_BIN_DIRS:-/opt/sbin /opt/bin}; do
    [ ! -f "$AGH_F/AdGuardHome" ] || [ ! -x "$AGH_F/AdGuardHome" ] || AGH_INSTALLED=1
done
# The start gate found the program itself broken (it dies on --version): see vward_agh_ensure.
AGH_BROKEN=""
[ ! -r "${VWARD_AGH_STATE:-/tmp/vward-agh-start}/broken" ] || read -r AGH_BROKEN 2>/dev/null < "${VWARD_AGH_STATE:-/tmp/vward-agh-start}/broken"
LIVE_COUNT=${4:-0}
TCPDUMP_COUNT=${5:-0}
CROND=0
[ -n "$CROND_PID" ] && CROND=1

read -r UPTIME_SEC _ < /proc/uptime 2>/dev/null || UPTIME_SEC=""
UPTIME_SEC=${UPTIME_SEC%%.*}
# The router's memory (owner 16.11.2026: «ОЗУ 23 / 256 МБ» on a tunnel's page).
MEM_TOTAL_KB=$(awk '$1 == "MemTotal:" {print $2; exit}' "${VWARD_PROC:-/proc}/meminfo" 2>/dev/null)

read_first /tmp/vward-wan-guard.cron.rc GRC
read_first /tmp/vward-wan-guard.cron.last GLAST
read_first /tmp/vward-tunnel-health-chain.cron.rc WGRC
read_first /tmp/vward-tunnel-health-chain.cron.last WGLAST
read_first /tmp/vward-route-reconciler-maint.cron.rc RRC
read_first /tmp/vward-route-reconciler-maint.cron.last RLAST

read_first /opt/share/vward/VERSION VWARD_VERSION
UPDATER_STATE=/opt/var/lib/vward/updater
HIDDEN_PARTS="$($JQ -c '.parts_hidden // []' "${VWARD_SETTINGS_REGISTRY:-/opt/share/vward/settings-registry.json}" 2>/dev/null)"
COMPONENTS="$($JQ -c --argjson hidden "${HIDDEN_PARTS:-[]}" '.components // {} | with_entries(select(.key | IN($hidden[]) | not))' "$UPDATER_STATE/components.json" 2>/dev/null || echo '{}')"
kv_file "$UPDATER_STATE/committed.state" installed_update_id=INSTALLED_UPDATE_ID last_sequence=LAST_SEQUENCE last_health_check=LAST_HEALTH
# The update feed's last look (vward-update-watch): «Последняя проверка» in «Обновления» (fix.33.2;
# last_health_check is the check after an installation).
UFEED_FILE=${VWARD_UPDATE_FEED_STATE:-/tmp/vward-update-feed.state}
[ -r "$UFEED_FILE" ] || UFEED_FILE="${VWARD_UPDATE_STATE_DIR:-$UPDATER_STATE}/feed.state"
kv_file "$UFEED_FILE" ok_at=UFEED_OK fail_at=UFEED_FAIL fail_rc=UFEED_RC
kv_file "$UPDATER_STATE/journal.state" phase=UPDATE_PHASE
kv_file "$UPDATER_STATE/trust.state" highest_seen_sequence=HIGHEST_SEQUENCE
ACTIVE_SLOT="$(CDPATH= cd -- /opt/share/vward/updater/current 2>/dev/null && pwd -P)"
# The update engine updates itself into a slot, not as package files, so it has no
# row of its own there: it is healthy when the active slot holds a readable engine.
case "$COMPONENTS" in
  *'"update-engine"'*) ;;
  *) ENGINE_VERSION="$(sed -n 's/^VU_ENGINE_VERSION=//p' "$ACTIVE_SLOT/vward-update-common-base.sh" 2>/dev/null | head -n 1)"
     case "$ENGINE_VERSION" in
       [0-9]*.[0-9]*.[0-9]*) COMPONENTS="$(printf '%s' "$COMPONENTS" | $JQ -c --arg r "$VWARD_VERSION" --arg e "$ENGINE_VERSION" '. + {"update-engine": {release: $r, engine_version: $e, health: "PASS"}}' 2>/dev/null || printf '%s' "$COMPONENTS")" ;;
     esac ;;
esac

kv_file /opt/etc/vward/update.conf update_enabled=UPDATE_ENABLED auto_apply=AUTO_APPLY \
    auto_critical=AUTO_CRITICAL auto_important=AUTO_IMPORTANT auto_routine=AUTO_ROUTINE \
    barrier_integration_ready=BARRIER_READY channel=UPDATE_CHANNEL safe_window_start=SAFE_START \
    safe_window_end=SAFE_END check_interval_seconds=CHECK_INTERVAL

read_first /opt/var/run/vward/route-engine.pid LIVE_PID
read_first /opt/var/run/vward-console-lighttpd.pid CONSOLE_PID
kv_file "${VWARD_TUNNEL_GUARD_DIR:-/opt/var/lib/vward/tunnel-guard}/state" DOWN_STREAK=DOWN_STREAK FAILOPEN_ACTIVE=FAILOPEN_ACTIVE \
    FAILOPEN_AT=FAILOPEN_AT FAILOPEN_REASON=FAILOPEN_REASON
case "$FAILOPEN_AT" in ''|*[!0-9]*) FAILOPEN_AT=0 ;; esac
case "$FAILOPEN_REASON" in *[!a-z_,]*) FAILOPEN_REASON= ;; esac
[ -n "$DOWN_STREAK" ] || DOWN_STREAK=0
[ -n "$FAILOPEN_ACTIVE" ] || FAILOPEN_ACTIVE=0

set -- $(df -PTk /opt 2>/dev/null | awk 'NR==2 {print $2, $3, $4, $5}')
OPT_FS=${1:-} OPT_TOTAL_KB=${2:-} OPT_USED_KB=${3:-} OPT_FREE_KB=${4:-}
# A df without -T (a BusyBox built without it): the sizes from plain «df -Pk», the file system from
# /proc/mounts - an unanswered df is «unknown», never «0 free» (owner 12.11.2026).
case "$OPT_FREE_KB" in ''|*[!0-9]*)
  set -- $(df -Pk /opt 2>/dev/null | awk 'NR==2 {print $2, $3, $4}')
  OPT_TOTAL_KB=${1:-} OPT_USED_KB=${2:-} OPT_FREE_KB=${3:-}
  OPT_FS=$(awk '$2 == "/opt" {print $3; exit}' "${VWARD_PROC_MOUNTS:-/proc/mounts}" 2>/dev/null)
  case "$OPT_FREE_KB" in ''|*[!0-9]*) OPT_TOTAL_KB= OPT_USED_KB= OPT_FREE_KB= ;; esac ;;
esac
# The USB stick as the maintenance agent saw it this boot (fix.28.2): file system and read/write
# errors in the kernel's messages, and the damaged places it found.
FLASH_DIR=${VWARD_FLASH_STATE:-/tmp/vward-flash}
FLASH_N=0 FLASH_IO=0 FLASH_WHERE=
if [ -s "$FLASH_DIR/seen" ]; then
  FLASH_N=$(grep -c . "$FLASH_DIR/seen" 2>/dev/null) FLASH_IO=$(grep -cE 'I/O error|Buffer I/O|critical medium' "$FLASH_DIR/seen" 2>/dev/null)
  FLASH_WHERE=$(cat "$FLASH_DIR"/inode.* 2>/dev/null | grep -v '^?$' | sort -u | head -n 3 | tr '\n' ',' | sed 's/,$//')
fi

# The maintenance agent's daily file integrity look (fix.28.3).
INTEG_STATE=${VWARD_INTEGRITY_DIR:-/opt/var/lib/vward/integrity}/state
INTEG_AT=0 INTEG_FILES=0 INTEG_SPOILED=0 INTEG_WRITTEN=0 INTEG_UNKNOWN=0
if [ -r "$INTEG_STATE" ]; then
  while IFS='=' read -r IK IV; do
    case "$IV" in ''|*[!0-9]*) continue ;; esac
    case "$IK" in at) INTEG_AT=$IV ;; files) INTEG_FILES=$IV ;; spoiled) INTEG_SPOILED=$IV ;; written) INTEG_WRITTEN=$IV ;; unknown) INTEG_UNKNOWN=$IV ;; esac
  done < "$INTEG_STATE"
fi

# Tool versions change only with opkg; they are cached in RAM until then.
VERSIONS_CACHE=/tmp/vward-console-versions
if [ ! -s "$VERSIONS_CACHE" ] || [ /opt/lib/opkg/status -nt "$VERSIONS_CACHE" ]; then
    {
        echo "jq=$($JQ --version 2>/dev/null)"
        echo "curl=$(curl --version 2>/dev/null | awk 'NR==1 {print $2}')"
        echo "lighttpd=$(/opt/sbin/lighttpd -v 2>&1 | awk 'NR==1 {print $1}')"
    } > "$VERSIONS_CACHE.$$" 2>/dev/null && mv "$VERSIONS_CACHE.$$" "$VERSIONS_CACHE" 2>/dev/null
fi
kv_file "$VERSIONS_CACHE" jq=JQ_VERSION curl=CURL_VERSION lighttpd=LIGHTTPD_VERSION

# VWARD's parts (fix.38, owner 12.11.2026: one list, one name each, no page without its data): the
# registry's parts with what the router knows of each - on, installed, running ("" = not known
# here) and why. Built here, in the answer every page reads.
# The parts come with every release (settings-registry.json, the Panel's own file).
PARTS_REG=${VWARD_SETTINGS_REGISTRY:-/opt/share/vward/settings-registry.json}
part_on() { [ ! -e "$CSTATE/$1" ] && echo 1 || echo 0; }
extra_on() { if [ -e "$COMPONENT_STATE/$1.off" ]; then echo 0; elif [ "$EXTRAS_ALL" = 1 ] || [ -e "$COMPONENT_STATE/$1.on" ]; then echo 1; else echo 0; fi; }
rc_ok() { case "$1" in '') echo "" ;; 0) echo 1 ;; *) echo 0 ;; esac; }
pkg_of() { printf '%s\n' "$COMPONENTS_TSV" | awk -F '\t' -v p="$1" '$1 == p {print $3; exit}'; }
PARTS_FACTS=$(
    PF_RE=0; { [ "$CORE_RUN" = 1 ] || [ "${LIVE_COUNT:-0}" -gt 0 ] 2>/dev/null; } && PF_RE=1
    PF_CORE_INST=0; [ ! -x "$PART_CORE_BINARY" ] || PF_CORE_INST=1
    PF_DNS_INST=0; [ -z "$PART_DNS_BINARY" ] || [ ! -x "$PART_DNS_BINARY" ] || PF_DNS_INST=1
    PF_CORE_ON=1; [ ! -e "${VWARD_ROUTE_ENGINE_ETC:-/opt/etc/vward/route-engine}/engine.shell" ] || PF_CORE_ON=0
    PF_XRAY=0; [ ! -x "${VWARD_XRAY_BIN:-/opt/share/vward/vless-engine/xray}" ] || PF_XRAY=1
    PF_AWG=0; [ ! -x "${VWARD_AWG_BIN:-/opt/share/vward/awg-engine/vward-awg}" ] || PF_AWG=1
    for c in route-engine route-reconciler route-tools policy-sync tunnel-guard wan-guard wifi-client-guard ads-privacy-guard; do
        case $c in
            route-engine) r=$PF_RE ;; route-reconciler) r=$(rc_ok "$RRC") ;; tunnel-guard) r=$(rc_ok "$WGRC") ;; wan-guard) r=$(rc_ok "$GRC") ;; *) r= ;;
        esac
        printf '%s\t1\t%s\t%s\t\n' "$c" "$(part_on "$c.disabled")" "$r"
    done
    printf 'runtime\t1\t1\t%s\t\n' "$SUPERVISOR"
    # This answer is the Panel's own: it works.
    printf 'console\t1\t1\t1\t\n'
    printf 'update-engine\t1\t1\t%s\t\n' "$CROND"
    printf 'platform-core\t1\t1\t\t\n'
    printf 'routing-core\t%s\t%s\t%s\t%s\n' "$PF_CORE_INST" "$PF_CORE_ON" "$CORE_RUN" "$([ "$PF_CORE_INST" = 1 ] || echo 'скачивается само; пока работает прежний автоподбор')"
    printf 'vward-dns\t%s\t\t\t\n' "$PF_DNS_INST"
    printf 'vless\t%s\t%s\t%s\t\n' "$PF_XRAY" "$(part_on module-vless.disabled)" "$XRAY_RUN"
    printf 'awg\t%s\t%s\t%s\t\n' "$PF_AWG" "$(part_on module-awg.disabled)" "$AWG_RUN"
    s=$(pkg_of sing-box-go); printf 'singbox\t%s\t1\t%s\t\n' "$(case $s in not-installed|'') echo 0 ;; *) echo 1 ;; esac)" "$(case $s in running*) echo 1 ;; installed-off) echo 0 ;; esac)"
    s=$(pkg_of dnsmasq-full); printf 'dnsmasq\t%s\t1\t%s\t\n' "$(case $s in not-installed|'') echo 0 ;; *) echo 1 ;; esac)" "$(case $s in running*) echo 1 ;; installed-off) echo 0 ;; esac)"
    printf 'agh\t%s\t%s\t%s\t\n' "$AGH_INSTALLED" "$(part_on adguardhome.disabled)" "$ADGUARD"
    printf 'doh\t%s\t1\t%s\t\n' "$DOH_INST" "$DOH_RUN"
    if [ "$CORE_RUN" = 1 ]; then printf 'dnscap\t1\t1\t1\tотдельная программа не нужна\n'
    else printf 'dnscap\t%s\t1\t%s\t\n' "$DNSCAP_INST" "$([ "${DNSCAP_RUN:-0}" -gt 0 ] 2>/dev/null && echo 1 || echo 0)"; fi
    printf 'sentinel\t%s\t%s\t%s\t\n' "$SENTINEL_INST" "$(extra_on sentinel)" "$SENTINEL_RUN"
    for x in $("$JQ" -r '.parts[] | select(.switch == "extra" and .id != "sentinel") | .id' "$PARTS_REG" 2>/dev/null); do
        printf '%s\t1\t%s\t\t\n' "$x" "$(extra_on "$x")"
    done)
PARTS_JSON=$(printf '%s\n' "$PARTS_FACTS" | "$JQ" -Rn --slurpfile reg "$PARTS_REG" '
    [inputs | split("\t") | select(length >= 4) | {(.[0]): {installed: (.[1] == "1"), enabled: (if .[0] == "vward-dns" then null else (.[2] == "1") end),
      running: (if .[3] == "1" then true elif .[3] == "0" then false else null end), why: (.[4] // "")}}] | add as $f |
    $reg[0] | if (.parts | type) == "array" then
      {groups: .parts_groups, agents: .parts_agents, hidden: (.parts_hidden // []), all_extras: '"$([ "$EXTRAS_ALL" = 1 ] && echo true || echo false)"',
       list: [.parts[] | select(.id | IN((($reg[0].parts_hidden) // [])[]) | not) | . + ($f[.id] // {installed: null, enabled: null, running: null, why: ""})]}
    else null end' 2>/dev/null)
[ -n "$PARTS_JSON" ] || PARTS_JSON=null

header_json

"$JQ" -n \
  --arg ts "$(date '+%Y-%m-%dT%H:%M:%S%z')" \
  --argjson ver "$VER" \
  --argjson isp "$ISP" \
  --argjson inet "$INET" \
  --argjson wg_interfaces "$WG_INTERFACES" \
  --arg wan_interface "${VWARD_WAN_INTERFACE:-}" \
  --arg wan_device "${VWARD_WAN_DEVICE:-}" \
  --arg managed_tunnel "${VWARD_TUNNEL_DEVICE:-}" \
  --arg gv "$GVERSION" \
  --arg gm "$GMODE" \
  --arg gc "$GCLASS" \
  --arg ga "$GACTION" \
  --arg carrier "$CARRIER" \
  --arg rcnt "$REC_COUNT" \
  --arg rstage "$REC_STAGE" \
  --arg crond "$CROND" \
  --arg crond_pid "$CROND_PID" \
  --arg supervisor "$SUPERVISOR" \
  --arg agents "$AGENTS" \
  --arg adguard "$ADGUARD" --arg adguard_installed "$AGH_INSTALLED" \
  --arg agh_off "$AGH_OFF" --arg mod_off "$MOD_OFF" --arg comp_op "$COMP_OP" \
  --arg sen_run "$SENTINEL_RUN" --arg sen_inst "$SENTINEL_INST" --arg cap_run "$DNSCAP_RUN" --arg cap_inst "$DNSCAP_INST" --arg doh_run "$DOH_RUN" --arg doh_inst "$DOH_INST" --arg sen_fresh "$SENTINEL_FRESH" --arg cap_fresh "$DNSCAP_FRESH" --arg comps "$COMPONENTS_TSV" \
  --arg extras_all "$EXTRAS_ALL" --arg extras_on "$EXTRAS_ON" --arg core_run "$CORE_RUN" --argjson parts "$PARTS_JSON" \
  --arg agh_broken "$AGH_BROKEN" \
  --arg uptime "$UPTIME_SEC" \
  --arg mem_total "${MEM_TOTAL_KB:-0}" \
  --arg grc "$GRC" \
  --arg glast "$GLAST" \
  --arg wgrc "$WGRC" \
  --arg wglast "$WGLAST" \
  --arg rrc "$RRC" \
  --arg rlast "$RLAST" \
  --arg vward_version "$VWARD_VERSION" \
  --arg installed_update_id "$INSTALLED_UPDATE_ID" \
  --arg last_sequence "$LAST_SEQUENCE" \
  --arg last_health "$LAST_HEALTH" \
  --arg feed_ok "$UFEED_OK" --arg feed_fail "$UFEED_FAIL" --arg feed_rc "$UFEED_RC" \
  --arg update_phase "$UPDATE_PHASE" \
  --arg highest_sequence "$HIGHEST_SEQUENCE" \
  --arg active_slot "$ACTIVE_SLOT" \
  --arg update_enabled "$UPDATE_ENABLED" \
  --arg auto_apply "$AUTO_APPLY" \
  --arg auto_critical "$AUTO_CRITICAL" \
  --arg auto_important "$AUTO_IMPORTANT" \
  --arg auto_routine "$AUTO_ROUTINE" \
  --arg barrier_ready "$BARRIER_READY" \
  --arg update_channel "$UPDATE_CHANNEL" \
  --arg safe_start "$SAFE_START" \
  --arg safe_end "$SAFE_END" \
  --arg check_interval "$CHECK_INTERVAL" \
  --arg live_pid "$LIVE_PID" \
  --arg console_pid "$CONSOLE_PID" \
  --arg live_count "$LIVE_COUNT" \
  --arg tcpdump_count "$TCPDUMP_COUNT" \
  --arg down_streak "$DOWN_STREAK" \
  --arg failopen_active "$FAILOPEN_ACTIVE" --argjson failopen_at "$FAILOPEN_AT" --arg failopen_reason "$FAILOPEN_REASON" \
  --argjson ifaces_age "$IFACES_AGE" --argjson ifaces_unknown "$IFACES_UNKNOWN" --argjson ifaces_cached "$IFACES_CACHED" \
  --argjson components "$COMPONENTS" \
  --arg opt_total_kb "$OPT_TOTAL_KB" \
  --arg opt_used_kb "$OPT_USED_KB" \
  --arg opt_free_kb "$OPT_FREE_KB" \
  --arg opt_fs "$OPT_FS" --arg integ_at "${INTEG_AT:-0}" --arg integ_files "${INTEG_FILES:-0}" --arg integ_spoiled "${INTEG_SPOILED:-0}" --arg integ_written "${INTEG_WRITTEN:-0}" --arg integ_unknown "${INTEG_UNKNOWN:-0}" --arg flash_n "${FLASH_N:-0}" --arg flash_io "${FLASH_IO:-0}" --arg flash_where "$FLASH_WHERE" \
  --arg jq_version "$JQ_VERSION" \
  --arg curl_version "$CURL_VERSION" \
  --arg lighttpd_version "$LIGHTTPD_VERSION" \
'
{
  ok:true,

  timestamp:$ts,

  parts:$parts,
  platform:{
    name:"VWARD Platform",
    version:$vward_version,
    installed_update_id:$installed_update_id,
    last_sequence:($last_sequence|tonumber? // 0),
    highest_seen_sequence:($highest_sequence|tonumber? // 0),
    last_health_check:$last_health,
    feed_ok_at:($feed_ok|tonumber? // null),
    feed_fail_at:($feed_fail|tonumber? // null),
    feed_fail_rc:($feed_rc|tonumber? // null),
    phase:(if $update_phase=="" then "IDLE" else $update_phase end),
    active_slot:($active_slot | split("/") | last),
    update_enabled:($update_enabled=="1"),
    auto_apply:($auto_apply=="1"),
    auto_critical:($auto_critical=="1"),
    auto_important:($auto_important=="1"),
    auto_routine:($auto_routine=="1"),
    barrier_ready:($barrier_ready=="1"),
    channel:$update_channel,
    safe_window:($safe_start+"–"+$safe_end),
    check_interval_seconds:($check_interval|tonumber? // 0),
    components:$components
  },

  storage:{
    total_kb:($opt_total_kb|tonumber? // 0),
    used_kb:($opt_used_kb|tonumber? // 0),
    free_kb:($opt_free_kb|tonumber? // 0),
    filesystem:$opt_fs,
    flash:{errors:($flash_n|tonumber? // 0), io:($flash_io|tonumber? // 0), where:(if $flash_where == "" then [] else ($flash_where | split(",")) end)},
    integrity:{at:($integ_at|tonumber? // 0), files:($integ_files|tonumber? // 0), spoiled:($integ_spoiled|tonumber? // 0), written:($integ_written|tonumber? // 0), unknown:($integ_unknown|tonumber? // 0)}
  },

  dependencies:{
    jq:$jq_version,
    curl:$curl_version,
    lighttpd:$lighttpd_version,
    ndmc:"/bin/ndmc"
  },

  router:{
    model:($ver.model // $ver.device // ""),
    version:($ver.title // $ver.release // ""),
    release:($ver.release // ""),
    uptime_sec:($uptime|tonumber? // 0),
    mem_total_kb:($mem_total|tonumber? // 0)
  },

  wan:{
    class:$gc,
    version:$gv,
    mode:$gm,
    action:$ga,

    interface:$wan_interface,
    device:$wan_device,
    link:($isp.link // ""),
    connected:($isp.connected // ""),
    state:($isp.state // ""),

    address:($isp.address // ""),
    gateway:($inet.gateway.address // ""),

    port_link:(($isp.port | objects | .link) // null | if . == "up" or . == "down" then . else null end),
    speed:(($isp.port | objects | .speed) // ""),
    duplex:(($isp.port | objects | .duplex) // ""),
    carrier:$carrier,

    gateway_accessible:
      ($inet["gateway-accessible"] | if type == "boolean" then . else null end),

    dns_accessible:
      ($inet["dns-accessible"] | if type == "boolean" then . else null end),

    # Keenetic busy past the time limit answers nothing: unknown (null), not «no internet» (a Viva
    # 2026-10-13: «Нет интернета» while the provider never dropped).
    internet:
      (if $inet | has("internet") then $inet.internet else null end),

    reliable:
      (if $inet | has("reliable") then $inet.reliable else null end),

    recovery_count:
      ($rcnt|tonumber? // 0),

    recovery_stage:
      ($rstage|tonumber? // 0)
  },

  wg:{
    interfaces:$wg_interfaces,
    interfaces_unknown:$ifaces_unknown,
    interfaces_cached:$ifaces_cached,
    interfaces_age:(if $ifaces_age > 0 then $ifaces_age else null end),
    managed_device:$managed_tunnel,
    total:($wg_interfaces|length),
    down_streak:($down_streak|tonumber? // 0),
    failopen_active:($failopen_active=="1"),
    failopen_at:(if $failopen_active == "1" and $failopen_at > 0 then $failopen_at else null end),
    failopen_reason:(if $failopen_active == "1" and $failopen_reason != "" then ($failopen_reason | split(",")) else [] end)
  },

  services:{
    crond:($crond=="1"),
    crond_pid:$crond_pid,
    supervisor:($supervisor=="1"),
    agents:($agents | if . == "" then null else (split(",") | map(split("=") | {(.[0]): .[1]}) | add) end),
    adguard:($adguard=="1"),
    adguard_installed:($adguard_installed=="1"),
    adguard_broken:($agh_broken != ""),
    sentinel:{installed:($sen_inst=="1"),running:($sen_run=="1"),fresh:(if $sen_fresh == "" then null else $sen_fresh == "1" end)},
    adguard_disabled:($agh_off=="1"),
    modules_off:($mod_off | split(" ") | map(select(length > 0))),
    component_op:(if $comp_op == "" then null else $comp_op end),
    dnscap:{installed:($cap_inst=="1"),running:(($cap_run|tonumber? // 0) > 0),fresh:(if $cap_fresh == "1" then true else null end)},
    extras:{all:($extras_all=="1"),on:($extras_on | split(" ") | map(select(length > 0)))},
    core:{running:($core_run=="1")},
    components:($comps | split("\n") | map(select(length > 0) | split("\t") | select(length == 5) | {id: .[0], source: .[1], state: .[2], version: .[3], label: .[4]})),
    doh:{installed:($doh_inst=="1"),running:($doh_run=="1")},
    adaptive_live_pid:$live_pid,
    adaptive_live_count:($live_count|tonumber? // 0),
    tcpdump_count:($tcpdump_count|tonumber? // 0),
    console_pid:$console_pid
  },

  cron:{
    guardian_rc:$grc,
    guardian_last:$glast,
    wg_rc:$wgrc,
    wg_last:$wglast,
    routing_rc:$rrc,
    routing_last:$rlast
  }
}
'
