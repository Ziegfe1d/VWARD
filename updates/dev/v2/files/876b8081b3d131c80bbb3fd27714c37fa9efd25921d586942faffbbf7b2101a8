#!/bin/sh
# vward-tunnel-quality.sh: every VPN connection of the router pinged through its own
# device once a minute (from the tunnel health check), all at once: loss and the
# average time. The last hour of samples stays in RAM, never on the USB stick.
#   vward-tunnel-quality.sh           take one sample of every tunnel
#   vward-tunnel-quality.sh summary   per tunnel for the last 30 minutes (for the Panel
#                                     and the tunnel guard):
#       name<TAB>device<TAB>last_loss<TAB>last_ms<TAB>ok_streak<TAB>samples<TAB>loss_pct<TAB>avg_ms<TAB>jitter_ms<TAB>up_pct<TAB>fail_streak<TAB>speed_mbps<TAB>speed_at
#   vward-tunnel-quality.sh speed     download 10 MB through every tunnel, one after another
#                                     (traffic and CPU: at night or by the Panel's button).
#   vward-tunnel-quality.sh delivery NAME TRUSTED_IPV4
#                                     explicitly verify one pinned HTTPS peer through one tunnel.
#                                     The latest result is recorded in RAM in delivery.last.
#   vward-tunnel-quality.sh services  services on «Автоматически» (Panel «Сервисы»): each one
#                                     opened through every answering tunnel; one that does not
#                                     open through its tunnel moves to the fastest that opens
#                                     it; a category pinned to a tunnel takes its services there.
#                                     With two tunnels or more, every 30 minutes by itself.
# With two tunnels or more, the speed is measured by itself: SPEED=night (default) once a
# night between 03:00 and 05:00, SPEED=6h every 6 hours, SPEED=off never (tunnel-auto.conf).

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Who acts, for the journals of the programs it asks (one decision, one agent).
VWARD_ACTOR=network-agent
export VWARD_ACTOR

VWARD_PROFILE_LIB=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
[ -r "$VWARD_PROFILE_LIB" ] || { echo "VWARD device profile library is unavailable" >&2; exit 1; }
. "$VWARD_PROFILE_LIB"
# The device library of an older release (a file-by-file update half done): read directly.
command -v vward_keenetic_config >/dev/null 2>&1 ||
    vward_keenetic_config() { "${VWARD_NDMC:-ndmc}" -c "show running-config" 2>/dev/null | tr -d '\r'; }

DIR=${VWARD_TUNNEL_QUALITY_DIR:-/tmp/vward-tunnel-quality}
SAMPLES="$DIR/samples.tsv"
TARGET=${VWARD_QUALITY_TARGET:-1.1.1.1}
KEEP=3600
WINDOW=1800
PING=${VWARD_PING:-ping}
SYSFS=${VWARD_SYSFS_NET:-/sys/class/net}
# The speed is kept on the USB stick (one write a day): it outlives a reboot.
SPEED_FILE=${VWARD_TUNNEL_SPEED_FILE:-/opt/var/lib/vward/tunnel-quality/speed.tsv}
SPEED_URL=${VWARD_SPEED_URL:-https://speed.cloudflare.com/__down?bytes=10000000}
SPEED_LOCK=${VWARD_TUNNEL_SPEED_LOCK:-/tmp/vward-tunnel-speed.lock}
AUTO_CONF="${VWARD_ETC:-/opt/etc/vward}/tunnel-auto.conf"
CURL=${VWARD_CURL_BIN:-curl}
# Immutable public asset. Keep the URL, size and digest together when changing it.
DELIVERY_HOST=raw.githubusercontent.com
DELIVERY_URL=https://raw.githubusercontent.com/Ziegfe1d/VWARD/c621bc28844bd083f05cc312bc91f35a4d51427d/web/assets/vward-console.css
DELIVERY_BYTES=51660
DELIVERY_SHA256=d46c23ff1ce2b1e545821dc5ccfb5a34c6ad02764f11ca04378ea15e6c14c091
SERVICES_ETC="${VWARD_ETC:-/opt/etc/vward}/services"
SERVICES_CATALOGS="${VWARD_SERVICES_FETCHED:-/opt/var/lib/vward/services/catalog.json} ${VWARD_SERVICES_BUNDLED:-/opt/share/vward/console/services-catalog.json}"
SERVICES_DIR=${VWARD_TUNNEL_SERVICES_DIR:-/tmp/vward-tunnel-services}
SERVICES_EVERY=1800
HELPER=${VWARD_CONSOLE_CONFIG_BIN:-/opt/bin/vward-console-config.sh}
RESOLVE=${VWARD_RESOLVE4_BIN:-/opt/bin/vward-route-resolve4.sh}
NDMC=${VWARD_NDMC:-ndmc}
GUARD_LISTS="${VWARD_TUNNEL_GUARD_DIR:-/opt/var/lib/vward/tunnel-guard}/lists-fallback"
JQ=${JQ:-jq}

# http_probe DEV: three page requests through DEV, written the way ping writes its result.
# An Xray tunnel (VLESS) answers ping inside its own adapter (2 ms «through Germany», a Viva
# 2026-10-12): only a page from the far end measures the path. The time to the first byte.
HTTP_TARGET=${VWARD_QUALITY_HTTP_TARGET:-http://1.1.1.1/cdn-cgi/trace}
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
http_probe() {
    hp_t=
    hp_nl='
'
    for hp_i in 1 2 3; do
        hp_rc=0
        # Per-device HTTP samples stay parallel, independent from TLS-only faults.
        # HTTPS explicitly selected by the owner uses the shared HTTPS gate.
        hp_gate=${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}
        case "$HTTP_TARGET" in http://*) hp_gate="$DIR/curl-$1.broken" ;; esac
        hp_reply=$(VWARD_TLS_BROKEN_FLAG="$hp_gate" vward_curl_strict "$CURL" 0 --http1.1 -4 -s --max-filesize 16384 -o - --noproxy '*' --interface "$1" --connect-timeout 2 --max-time 4 \
            -w '\n%{http_code}:%{time_starttransfer}' "$HTTP_TARGET" 2>/dev/null) || hp_rc=$?
        hp_frame=${hp_reply##*"$hp_nl"}
        case "$hp_rc:$hp_frame" in
            0:2??:*)
                case "$HTTP_TARGET" in
                    http://1.1.1.1/cdn-cgi/trace|http://1.0.0.1/cdn-cgi/trace|https://1.1.1.1/cdn-cgi/trace|https://1.0.0.1/cdn-cgi/trace)
                        case "$hp_frame" in 200:*) trace_reply_ok "${hp_reply%"$hp_nl"*}" "$HTTP_TARGET" || hp_frame=unknown ;; *) hp_frame=unknown ;; esac ;;
                    # Respect the pre-existing explicitly selected health endpoint (e.g. 204).
                    *) hp_frame=200:${hp_frame#*:} ;;
                esac ;;
            7:000:*|28:000:*|52:000:*|55:000:*|56:000:*) hp_frame=000:0 ;;
            *) hp_frame=unknown ;;
        esac
        hp_t="$hp_t $hp_frame"
    done
    printf '%s\n' "$hp_t" | awk '{for (i = 1; i <= NF; i++) {split($i, a, ":"); if ($i=="unknown") {unknown=1; continue} if (a[1] == "200" && a[2]~/^[0-9]+([.][0-9]+)?$/) {ms = a[2] * 1000; n++; s += ms; if (min == "" || ms < min) min = ms; if (ms > max) max = ms} else if (a[1]!="000") unknown=1}
        if (unknown) {print "HTTP evidence unknown"; exit}
        printf "3 packets transmitted, %d received, %d%% packet loss\n", n, (3 - n) * 100 / 3
        if (n) printf "rtt min/avg/max/mdev = %.1f/%.1f/%.1f/0.0 ms\n", min, s / n, max}'
}

summary() {
    [ -s "$SAMPLES" ] || return 0
    sp=/dev/null; [ ! -s "$SPEED_FILE" ] || sp=$SPEED_FILE
    # Old Xray samples lack evidence identity: leave rows on disk but do not let an
    # old redirect/unknown advance selection streaks. Native ping history stays valid.
    qr=${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}/tunnels.tsv
    [ -r "$qr" ] || qr=/dev/null
    awk -F '\t' -v now="$(date +%s)" -v win="$WINDOW" '
        FILENAME == ARGV[1] {mb[$1] = $4; mat[$1] = $3; next}
        FILENAME == ARGV[2] {xray[$2]=1; next}
        $1 >= now - win {
            n = $2; if (!seen[n]++) order[++k] = n
            dev[n] = $3; lloss[n] = $4; lms[n] = $5
            if ($4 == "-" || ((n in xray) && $6 != "http-v2")) {
                lloss[n]="-"; lms[n]="-"; streak[n]=0; fails[n]=0; delete prev[n]; next
            }
            cnt[n]++
            if ($4 < 100) { up[n]++; streak[n]++; fails[n] = 0; if ($5 != "-") { sum[n] += $5; num[n]++; if (prev[n] != "") { d = $5 - prev[n]; jit[n] += (d < 0 ? -d : d); jn[n]++ } prev[n] = $5 } }
            else { streak[n] = 0; fails[n]++ }
            loss[n] += $4
        }
        END {
            for (i = 1; i <= k; i++) { n = order[i]
                printf "%s\t%s\t%s\t%s\t%d\t%d\t%s\t%s\t%s\t%s\t%d\t%s\t%s\n", n, dev[n], lloss[n], lms[n], streak[n], cnt[n],
                    (cnt[n] ? sprintf("%d", loss[n] / cnt[n]) : "-"), (num[n] ? sprintf("%d", sum[n] / num[n]) : "-"), (jn[n] ? sprintf("%d", jit[n] / jn[n]) : "-"), (cnt[n] ? sprintf("%d",100 * up[n] / cnt[n]) : "-"), fails[n],
                    (n in mb ? mb[n] : "-"), (n in mat ? mat[n] : "-") }
        }' "$sp" "$qr" "$SAMPLES"
}

conf_get() {
    v=$(awk -F= -v k="$1" '$1 == k {print substr($0, index($0, "=") + 1); exit}' "$AUTO_CONF" 2>/dev/null)
    printf '%s\n' "${v:-$2}"
}

# speed: every tunnel one after another (together they would share the line and the CPU).
speed() {
    # One measurement at a time; the Panel takes the lock itself before it starts this one.
    if [ "${VWARD_SPEED_LOCK_TAKEN:-0}" = 1 ]; then [ -d "$SPEED_LOCK" ] || return 0
    else mkdir "$SPEED_LOCK" 2>/dev/null || return 0; fi
    trap 'rm -rf "${SPEED_LOCK:?}"' EXIT
    vward_profile_load || return 1
    mkdir -p "$(dirname "$SPEED_FILE")" || return 1
    now=$(date +%s)
    : > "$SPEED_LOCK/new"
    vward_map_vpns "$(vward_device_map 2>/dev/null)" "${VWARD_WAN_DEVICE:-}" > "$SPEED_LOCK/targets"
    while read -r name dev; do
        vward_valid_ifname "$dev" 2>/dev/null && [ -e "$SYSFS/$dev" ] || continue
        # bytes and bytes a second; 30 s at most, what came by then counts (from 1 MB).
        speed_rc=0
        out=$(vward_curl_strict "$CURL" 1 --http1.1 -4 -s -o /dev/null --noproxy '*' --interface "$dev" --connect-timeout 5 --max-time 30 \
            -w '%{size_download} %{speed_download}' "$SPEED_URL" </dev/null 2>/dev/null) || speed_rc=$?
        # Keep the previous complete measurement when the local probe did not run.
        case "$speed_rc" in 0|7|18|28|52|55|56) ;; *) return 1 ;; esac
        mbps=$(printf '%s\n' "$out" | awk '$1 >= 1000000 {printf "%.1f", $2 * 8 / 1000000}')
        [ -n "$mbps" ] || mbps=0
        printf '%s\t%s\t%s\t%s\n' "$name" "$dev" "$now" "$mbps" >> "$SPEED_LOCK/new"
    done < "$SPEED_LOCK/targets"
    [ -s "$SPEED_LOCK/new" ] || return 0
    cp "$SPEED_LOCK/new" "$SPEED_FILE.tmp.$$" && mv -f "$SPEED_FILE.tmp.$$" "$SPEED_FILE"
}

# #186: local source and kernel lookup are prerequisites for this on-demand
# diagnostic only. There is no client ownership proof and no route writer here.
delivery_ipv4() {
    # Never allow alternate spellings or more than one curl --resolve address.
    case "$1" in ''|*[!0-9.]*|0[0-9]*|*.0[0-9]*) return 1 ;; esac
    vward_valid_ipv4 "$1"
}

delivery_source_now() {
    delivery_addr_rows=$(ip -f inet -o addr show dev "$delivery_dev" 2>/dev/null) || return 1
    printf '%s\n' "$delivery_addr_rows" | awk '
        $3 == "inet" {split($4, a, "/"); source=a[1]; n++}
        END {if(n==1 && source!="") print source; else exit 1}'
}

delivery_exact_route() {
    # The observed BusyBox syntax is supported on loopback. A remote answer
    # must independently match the actual requested tuple before and after I/O.
    lookup=$(ip -f inet route get "$delivery_peer" from "$delivery_source" oif "$delivery_dev" 2>/dev/null) ||
        return 1
    printf '%s\n' "$lookup" | awk -v peer="$delivery_peer" -v src="$delivery_source" -v dev="$delivery_dev" '
        NF {
            if (++rows == 1) {
                if ($1 != peer || $2 != "from" || $3 != src) bad=1
                for (i=4; i<=NF; i++) {
                    if ($i ~ /^(unreachable|blackhole|prohibit|throw|linkdown|dead)$/) bad=1
                    if ($i=="dev") {n++; if ($(i+1)!=dev) bad=1; i++}
                }
            } else if (rows!=2 || $1!="cache") bad=1
        }
        END {exit (rows==0 || bad || n!=1)}'
}

delivery_path_ok() {
    [ "$(cat "$SYSFS/$delivery_dev/ifindex" 2>/dev/null)" = "$delivery_ifindex" ] &&
        [ "$(delivery_source_now)" = "$delivery_source" ] && delivery_exact_route
}

delivery() {
    delivery_name=$1
    delivery_peer=$2
    vward_valid_ndm_name "$delivery_name" || return 64
    umask 077
    mkdir -p "$DIR" || return 1
    delivery_tmp=$(mktemp -d "$DIR/delivery.XXXXXX") || return 1
    trap 'rm -rf "$delivery_tmp"' EXIT
    trap 'exit 1' HUP INT TERM
    delivery_dev= delivery_ifindex= delivery_source= delivery_bytes=0 delivery_seconds=0 delivery_http=000 delivery_rc=-
    delivery_status=unknown_path

    if [ -z "$delivery_peer" ]; then
        delivery_status=bootstrap_required
    elif ! delivery_ipv4 "$delivery_peer"; then
        delivery_status=bootstrap_invalid
    else
        if vward_profile_load && vward_valid_ifname "${VWARD_WAN_DEVICE:-}"; then
            delivery_dev=$(vward_map_vpns "$(vward_device_map 2>/dev/null)" "$VWARD_WAN_DEVICE" |
                awk -v name="$delivery_name" '$1 == name { dev = $2; matches++ } END { if (matches == 1) print dev }')
        fi
        if vward_valid_ifname "$delivery_dev" && [ "$delivery_dev" != "$VWARD_WAN_DEVICE" ] &&
            read -r delivery_ifindex 2>/dev/null < "$SYSFS/$delivery_dev/ifindex"; then
            case "$delivery_ifindex" in ''|0|*[!0-9]*) ;; *) delivery_source=$(delivery_source_now) || delivery_source= ;; esac
        fi
    fi
    if delivery_ipv4 "$delivery_source" && delivery_path_ok; then
        # --resolve bypasses the system resolver while keeping the immutable TLS
        # name and normal trust/hostname checks. No redirects, proxies or retries.
        delivery_rc=0
        (ulimit -f 128 &&
            vward_curl_strict "$CURL" 1 --disable --http1.1 -4 --silent --noproxy '*' --proto '=https' \
                --interface "if!$delivery_dev" --resolve "$DELIVERY_HOST:443:$delivery_peer" \
                --connect-timeout 4 --max-time 12 \
                --max-filesize "$DELIVERY_BYTES" --header 'Cache-Control: no-cache, no-store' \
                --output "$delivery_tmp/body" --write-out '%{http_code} %{time_total} %{local_ip} %{remote_ip}\n' \
                "$DELIVERY_URL?vward-diag=$(date +%s)-$$" </dev/null) > "$delivery_tmp/transfer" 2>/dev/null ||
            delivery_rc=$?
        if [ -f "$delivery_tmp/body" ]; then
            delivery_bytes=$(wc -c < "$delivery_tmp/body" | awk '{print $1}')
        fi
        read -r delivery_http delivery_seconds delivery_local delivery_remote < "$delivery_tmp/transfer" || :
        case "$delivery_rc" in
            125|126|127|13[0-9]|14[0-9]) delivery_status=unknown_path ;;
            5|6) delivery_status=bootstrap_error ;;
            35|51|58|59|60|77|82|83|90|91) delivery_status=tls_error ;;
            *)
                if [ "$delivery_local" = "$delivery_source" ] && [ "$delivery_remote" = "$delivery_peer" ] &&
                    delivery_path_ok; then
                    if [ "$delivery_http" != 200 ]; then
                        case "$delivery_http" in
                            000|'') delivery_status=transport_error ;;
                            *) delivery_status=resource_error ;;
                        esac
                    elif [ "$delivery_bytes" -gt 0 ] && [ "$delivery_bytes" -lt "$DELIVERY_BYTES" ]; then
                        delivery_status=partial
                    elif [ "$delivery_rc" = 63 ]; then
                        delivery_status=integrity_error
                    elif [ "$delivery_rc" != 0 ]; then
                        delivery_status=transport_error
                    elif [ "$delivery_bytes" != "$DELIVERY_BYTES" ] ||
                        ! printf '%s  %s\n' "$DELIVERY_SHA256" "$delivery_tmp/body" | sha256sum -c >/dev/null 2>&1; then
                        delivery_status=integrity_error
                    else
                        delivery_status=ok
                    fi
                fi
                ;;
        esac
    fi
    printf 'status=%s tunnel=%s device=%s expected_bytes=%s received_bytes=%s seconds=%s http_code=%s curl_rc=%s\n' \
        "$delivery_status" "$delivery_name" "${delivery_dev:--}" "$DELIVERY_BYTES" "$delivery_bytes" \
        "${delivery_seconds:-0}" "${delivery_http:-000}" "$delivery_rc" > "$delivery_tmp/result" &&
        cat "$delivery_tmp/result" &&
        mv -f "$delivery_tmp/result" "$DIR/delivery.last" &&
        [ "$delivery_status" = ok ]
}

# svc_open DOMAIN IP DEV: "verdict ms" of https://DOMAIN/ at IP through DEV, the Panel's
# «Проверить сайт»: no answer, blocked (451 or a redirect to an «unavailable» page) or open.
svc_open() {
    svc_rc=0
    r=$(vward_curl_strict "$CURL" 6 --http1.1 -4 --noproxy '*' --interface "$3" --resolve "$1:443:$2" --connect-timeout 3 --max-time 6 \
        -A "Mozilla/5.0" -s -o /dev/null -w '%{http_code} %{time_total} %{redirect_url}' "https://$1/" </dev/null 2>/dev/null) || svc_rc=$?
    case "$svc_rc" in 0) ;; 6|7|28|52|55|56) echo 'none 0'; return ;; *) echo 'unknown 0'; return ;; esac
    read -r code secs loc <<EOF_R
$r
EOF_R
    case "${code:-000}:$(printf '%s' "$loc" | tr 'A-Z' 'a-z')" in
        000:*) v=none ;;
        451:*|*unavailable*|*region*|*restricted*|*not-available*|*blocked*) v=blocked ;;
        *) v=open ;;
    esac
    printf '%s %s\n' "$v" "$(awk -v t="${secs:-0}" 'BEGIN {printf "%d", t * 1000}')"
}

# services: one line per service on «Автоматически» into $SERVICES_DIR/state.tsv:
#   id<TAB>list<TAB>tunnel now<TAB>tunnel:verdict:ms,...<TAB>checked at<TAB>kept|moved|category|none|failed
services() {
    mkdir -p "$SERVICES_DIR" || return 1
    mkdir "$SERVICES_DIR/lock" 2>/dev/null || return 0
    trap 'rm -rf "${SERVICES_DIR:?}/lock"' EXIT
    L="$SERVICES_DIR/lock"
    date +%s > "$SERVICES_DIR/at"
    [ -s "$SERVICES_ETC/enabled.tsv" ] && [ -x "$HELPER" ] || { rm -f "$SERVICES_DIR/state.tsv"; return 0; }
    cat=""
    for c in $SERVICES_CATALOGS; do "$JQ" -e '.schema == 1 and (.services | length) > 0' "$c" >/dev/null 2>&1 && { cat=$c; break; }; done
    [ -n "$cat" ] || return 1
    # The tunnels answering now: name and device.
    summary | awk -F '\t' '$5 >= 2 && $3 < 100 {print $1 "\t" $2}' > "$L/alive"
    [ "$(grep -c . "$L/alive")" -ge 2 ] || { rm -f "$SERVICES_DIR/state.tsv"; return 0; }
    # Only dns-proxy through RCI when proven (owner 08.11), else the shared whole copy.
    { if command -v vward_keenetic_parts >/dev/null 2>&1; then vward_keenetic_parts dnsproxy; else vward_keenetic_config; fi; } |
        awk '/^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
            ctx && $1 == "route" && $2 == "object-group" {print $3 "\t" $4}' > "$L/routes"
    [ -s "$L/routes" ] || return 1
    "$JQ" -r '.services[] | [.id, .category, ([.domains[] | select(index("*") == null)] | sort_by(length) | .[0] // "")] | @tsv' "$cat" > "$L/catalog"
    now=$(date +%s)
    : > "$L/state"
    while IFS="$(printf '\t')" read -r id g pin; do
        [ "$pin" = auto ] && [ -n "$g" ] || continue
        case "$id$g" in *[!A-Za-z0-9.@_-]*) continue ;; esac
        cur=$(awk -F '\t' -v g="$g" '$1 == g {print $2; exit}' "$L/routes")
        [ -n "$cur" ] || continue
        # The tunnel guard moved this list off a dead tunnel and returns it: until then the list
        # is its decision alone (no tug of war between the two).
        if awk -F '\t' -v g="$g" '$1 == g {f = 1} END {exit f ? 0 : 1}' "$GUARD_LISTS" 2>/dev/null; then
            printf '%s\t%s\t%s\t\t%s\tguard\n' "$id" "$g" "$cur" "$now" >> "$L/state"
            continue
        fi
        IFS="$(printf '\t')" read -r _ scat probe <<EOF_ROW
$(awk -F '\t' -v i="$id" '$1 == i {print; exit}' "$L/catalog")
EOF_ROW
        # A category pinned to a tunnel that answers: the service goes there, no check.
        pinned=$(awk -F '\t' -v c="$scat" '$1 == c {print $2; exit}' "$SERVICES_ETC/categories.tsv" 2>/dev/null)
        if [ -n "$scat" ] && [ -n "$pinned" ] && awk -F '\t' -v t="$pinned" '$1 == t {f = 1} END {exit f ? 0 : 1}' "$L/alive"; then
            act=category
            if [ "$cur" != "$pinned" ]; then
                if VWARD_SERVICE_ID="$id" "$HELPER" domain-list "$g" "$pinned" </dev/null 2>/dev/null | tail -n 1 | grep -q '^result='; then cur=$pinned; else act=failed; fi
            fi
            printf '%s\t%s\t%s\t\t%s\t%s\n' "$id" "$g" "$cur" "$now" "$act" >> "$L/state"
            continue
        fi
        # The service's own name when it is a domain, else its shortest domain.
        case "$id" in *.*) probe=$id ;; esac
        case "$probe" in ''|*[!a-z0-9.-]*|.*|*.|*..*) continue ;; esac
        ip=$("$RESOLVE" "$probe" 2>/dev/null | awk '/^Address [0-9]+:/ && $3 ~ /^[0-9]+\./ {ip = $3} END {print ip}')
        vward_valid_ipv4 "$ip" 2>/dev/null || { printf '%s\t%s\t%s\t\t%s\tnone\n' "$id" "$g" "$cur" "$now" >> "$L/state"; continue; }
        # Through every answering tunnel at once.
        k=0
        while IFS="$(printf '\t')" read -r tn td; do
            k=$((k + 1)); printf '%s\n' "$tn" > "$L/n.$k"
            svc_open "$probe" "$ip" "$td" > "$L/r.$k" &
        done < "$L/alive"
        wait
        res="" best="" bms=0 curv=""
        i=0
        while [ "$i" -lt "$k" ]; do
            i=$((i + 1)); tn=$(cat "$L/n.$i"); read -r v ms < "$L/r.$i" || v=unknown
            res="$res${res:+,}$tn:$v:${ms:-0}"
            [ "$tn" != "$cur" ] || curv=$v
            if [ "$v" = open ] && { [ -z "$best" ] || [ "${ms:-0}" -lt "$bms" ]; }; then best=$tn bms=${ms:-0}; fi
        done
        act=kept
        # Its tunnel opens it (or is not among the answering ones: the guard moves it): kept.
        if [ -n "$curv" ] && [ "$curv" != open ] && [ "$curv" != unknown ]; then
            if [ -z "$best" ]; then act=none
            elif VWARD_SERVICE_ID="$id" "$HELPER" domain-list "$g" "$best" </dev/null 2>/dev/null | tail -n 1 | grep -q '^result='; then act=moved cur=$best
            else act=failed; fi
        fi
        printf '%s\t%s\t%s\t%s\t%s\t%s\n' "$id" "$g" "$cur" "$res" "$now" "$act" >> "$L/state"
    done < "$SERVICES_ETC/enabled.tsv"
    mv -f "$L/state" "$SERVICES_DIR/state.tsv"
}

# services_due: two tunnels or more, a service on «Автоматически», 30 minutes since the last check.
# Optional work: it waits while the router is busy (vward_defer, at most 2 hours).
VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ ! -r "$VWARD_ADMISSION_LIB" ] || . "$VWARD_ADMISSION_LIB"
command -v vward_defer >/dev/null 2>&1 || vward_defer() { return 1; }

services_due() {
    [ "$1" -ge 2 ] && [ -x "$HELPER" ] && awk -F '\t' '$3 == "auto" {f = 1} END {exit f ? 0 : 1}' "$SERVICES_ETC/enabled.tsv" 2>/dev/null || return 1
    last=$(cat "$SERVICES_DIR/at" 2>/dev/null)
    case "$last" in ''|*[!0-9]*) last=0 ;; esac
    [ $(($2 - last)) -ge "$SERVICES_EVERY" ] && ! vward_defer tunnel-services
}

# speed_due: two tunnels or more, and the time has come.
speed_due() {
    [ "$1" -ge 2 ] || return 1
    ! vward_defer tunnel-speed || return 1
    last=$(awk -F '\t' 'NR == 1 {print $3}' "$SPEED_FILE" 2>/dev/null)
    case "$last" in ''|*[!0-9]*) last=0 ;; esac
    case "$(conf_get SPEED night)" in
        off) return 1 ;;
        6h) [ $(($2 - last)) -ge 21600 ] ;;
        *) h=$(date +%H); [ "$h" = 03 ] || [ "$h" = 04 ] || return 1
           [ $(($2 - last)) -ge 72000 ] ;;
    esac
}

case "${1:-}" in
    summary) summary; exit 0 ;;
    speed) speed; exit $? ;;
    delivery)
        case "$#" in 2) delivery "$2" "" ;; 3) delivery "$2" "$3" ;; *) exit 64 ;; esac
        exit $? ;;
    services) vward_profile_load || exit 1; services; exit $? ;;
esac

vward_profile_load || exit 1
# Once a minute: as few processes as can be. The ping results are overwritten each
# time (RAM), one awk reads them all.
[ -d "$DIR" ] || mkdir -p "$DIR" || exit 1
k=0
: > "$DIR/map"
XRAY_TUNNELS=$(awk -F '\t' '{print $2}' "${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}/tunnels.tsv" 2>/dev/null)
while read -r name dev; do
    vward_valid_ifname "$dev" 2>/dev/null && [ -e "$SYSFS/$dev" ] || continue
    k=$((k + 1))
    if printf '%s\n' "$XRAY_TUNNELS" | grep -qx "$name"; then
        printf '%s\t%s\t%s\t%s\n' "$DIR/p.$k" "$name" "$dev" http-v2 >> "$DIR/map"
        http_probe "$dev" > "$DIR/p.$k" 2>&1 &
    else
        printf '%s\t%s\t%s\t%s\n' "$DIR/p.$k" "$name" "$dev" ping >> "$DIR/map"
        "$PING" -I "$dev" -c 3 -W 2 "$TARGET" > "$DIR/p.$k" 2>&1 &
    fi
done <<TARGETS
$(vward_map_vpns "$(vward_device_map 2>/dev/null)" "${VWARD_WAN_DEVICE:-}")
TARGETS
wait
now=${VWARD_NOW:-$(date +%s)}
case "$now" in ''|*[!0-9]*) now=$(date +%s) ;; esac
FILES=
i=0
while [ "$i" -lt "$k" ]; do i=$((i + 1)); FILES="$FILES $DIR/p.$i"; done
# shellcheck disable=SC2086
[ "$k" -eq 0 ] || awk -v now="$now" '
    function emit() {if (f != "") printf "%s\t%s\t%s\t%s\t%s\t%s\n", now, n[f], d[f], (loss == "" ? 100 : loss), (avg == "" ? "-" : sprintf("%d", avg + 0.5)), mode[f]}
    NR == FNR {split($0, m, "\t"); n[m[1]] = m[2]; d[m[1]] = m[3]; mode[m[1]]=m[4]; next}
    FNR == 1 {emit(); f = FILENAME; loss = ""; avg = ""}
    /^HTTP evidence unknown$/ {loss="-"; avg=""}
    /packet loss/ {for (j = 1; j <= NF; j++) if ($j ~ /%$/) {loss = $j; sub(/%/, "", loss)}}
    /min\/avg\/max/ {split($0, a, "= "); split(a[2], b, "/"); avg = b[2]}
    END {emit()}' "$DIR/map" $FILES >> "$SAMPLES"
# The last hour only: trimmed when the oldest row is 10 minutes past it (read by the shell).
first=
[ ! -s "$SAMPLES" ] || read -r first _ < "$SAMPLES" || :
case "$first" in ''|*[!0-9]*) first=$now ;; esac
if [ "$first" -lt $((now - KEEP - 600)) ]; then
    awk -F '\t' -v cut="$((now - KEEP))" '$1 >= cut' "$SAMPLES" > "$DIR/keep" 2>/dev/null && mv -f "$DIR/keep" "$SAMPLES"
fi
# The speed, when due: in the background, the next sample does not wait for it.
if speed_due "$k" "$now"; then
    sh "$0" speed </dev/null >/dev/null 2>&1 &
fi
if services_due "$k" "$now"; then
    sh "$0" services </dev/null >/dev/null 2>&1 &
fi
exit 0
