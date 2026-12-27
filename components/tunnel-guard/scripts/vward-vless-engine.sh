#!/bin/sh
# VWARD VLESS engine: a VLESS or Trojan server (a vless:// or trojan:// link, or one server
# of a subscription)
# as a Keenetic tunnel. Keenetic makes an «OpkgTun» connection with its own TUN adapter
# (opkgtunN), and Xray (its TUN inbound, since Xray 26.1.23) attaches to that adapter and
# carries the packets to the server; Keenetic keeps the address and the routes, so lists
# and subnets go to it like to any Keenetic tunnel. Off by default: nothing is downloaded
# until the first VLESS tunnel is added.
#
# Xray is the official build of XTLS/Xray-core, downloaded once and checked against the
# SHA-256 pinned below. A link holds the user's id (a key): the files are root-only and it
# is never printed, logged or put in a process's arguments.
#
# vward-vless-engine.sh servers FILE | add DESCRIPTION FILE | remove NAME | restart NAME | start NAME |
#                       kick NAME | failover NAME | disable NAME | enable NAME | supervise |
#                       stop | status | install
# FILE: vless:// or trojan:// links, one a line, or the address of a subscription (https://...); a line
# "#server=N" chooses the N-th server (1 by default).
# Output: "result=..." / "info.key=value" lines, or "error=<code>".
PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Xray (Go) looks for the list of certificate authorities only in /etc/ssl, which KeeneticOS
# does not have: every TLS server (xHTTP, gRPC, WebSocket, Trojan) failed with «certificate
# signed by unknown authority» (Viva 2026-10-04; REALITY needs no list and worked). The list
# is Entware's ca-bundle, which VWARD's installer puts in.
if [ -z "${SSL_CERT_FILE:-}" ]; then
    for ca in ${VWARD_CA_BUNDLE:-/opt/etc/ssl/certs/ca-certificates.crt /opt/etc/ssl/cert.pem}; do
        [ -s "$ca" ] && { SSL_CERT_FILE=$ca; export SSL_CERT_FILE; break; }
    done
fi

ENGINE_ETC=${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}
ENGINE_SHARE=${VWARD_VLESS_SHARE:-/opt/share/vward/vless-engine}
ENGINE_RUN=${VWARD_VLESS_RUN:-/opt/var/run/vward/vless-engine}
ENGINE_LOG=${VWARD_VLESS_LOG:-/opt/var/log/vward-vless-engine.log}
TUNNELS="$ENGINE_ETC/tunnels.tsv"
BIN="$ENGINE_SHARE/xray"
CURL=${VWARD_CURL_BIN:-curl}
NDMC=${VWARD_NDMC:-ndmc}
JQ=${JQ:-jq}
CONNECT_WAIT=${VWARD_VLESS_CONNECT_WAIT:-30}
MAX_TUNNELS=5
OPKGTUN_MAX=9
# Through HTTP: whether pages pass needs no TLS, and Entware's OpenSSL 3.5.5 crashes on some
# routers («Illegal instruction», a Viva, 2026-10-11): every check through it said «dead».
CHECK_URL=${VWARD_VLESS_CHECK_URL:-http://1.1.1.1/cdn-cgi/trace}
primary_check_path=${CHECK_URL#*://}
PRIMARY_CHECK_HOST=${primary_check_path%%[/:?#]*}
SECONDARY_CHECK_URL=http://connectivitycheck.gstatic.com/generate_204
SECONDARY_CHECK_HTTP=204
case "$PRIMARY_CHECK_HOST" in
    8.8.8.8|8.8.4.4|dns.google|google.com|*.google.com|gstatic.com|*.gstatic.com)
        SECONDARY_CHECK_URL=http://1.1.1.1/cdn-cgi/trace
        SECONDARY_CHECK_HTTP=200 ;;
esac

XRAY_VERSION=26.9.9
XRAY_URL=${VWARD_XRAY_URL:-https://github.com/XTLS/Xray-core/releases/download/v$XRAY_VERSION}

# get CURL-ARGUMENTS: a download through vward_fetch of the device profile: when curl crashes on
# HTTPS (Entware's OpenSSL 3.5.5 on some MIPS routers), uclient-fetch with mbedTLS downloads.
get() {
    command -v vward_fetch >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    if command -v vward_fetch >/dev/null 2>&1; then VWARD_CURL_BIN=$CURL; vward_fetch "$@"; else "$CURL" "$@"; fi
}

# SHA-256 of the release archives (the .dgst files of the release).
xray_zip() {
    case "$1" in
        mipsle) echo "Xray-linux-mips32le.zip e572d2cdd819318383460443140898e6117e8e0da5f0c359b25f6c890b8d81a2 xray_softfloat" ;;
        mips) echo "Xray-linux-mips32.zip 4b9838c570f283d7104e0c775df3562a4f12f33c06e6c77ddcf2319845bf47ba xray_softfloat" ;;
        arm64) echo "Xray-linux-arm64-v8a.zip 3e38d72dfc5eb65c91df0e5583e9b6676c32232041da47de6ae73946b526d66c xray" ;;
        arm) echo "Xray-linux-arm32-v7a.zip 5b2a9e2767c0197f7bd41c2db133f91440e845771e621178e0fd2b8520228e5f xray" ;;
        *) return 1 ;;
    esac
}

die() { [ "$1" != router_rejected ] || [ -z "${NDM_REASON:-}" ] || printf 'reason=%s\n' "$NDM_REASON"; printf 'error=%s\n' "$1"; exit "${2:-1}"; }
# Every line says who asked (VWARD_ACTOR: an agent, the Panel - the owner, or the shell).
log() { mkdir -p "${ENGINE_LOG%/*}" 2>/dev/null; printf '%s|VLESS_ENGINE|%s|by=%s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" "${VWARD_ACTOR:-shell}" >> "$ENGINE_LOG" 2>/dev/null; }

TMPD=
XI_LOCKED=0
XL_LOCKED=0
cleanup() {
    if [ "$XL_LOCKED" = 1 ]; then
        rm -f "$ENGINE_RUN/.xray-lifecycle.lock/pid"
        rmdir "$ENGINE_RUN/.xray-lifecycle.lock" 2>/dev/null || :
        XL_LOCKED=0
    fi
    if [ "$XI_LOCKED" = 1 ]; then
        xi_owner=
        read -r xi_owner < "$ENGINE_SHARE/.install.lock/pid" 2>/dev/null || :
        if [ "$xi_owner" = "$XI_PID" ]; then
            rm -f "$ENGINE_SHARE/.install.lock/pid"
            rmdir "$ENGINE_SHARE/.install.lock" 2>/dev/null
        fi
        XI_LOCKED=0
    fi
    [ -n "$TMPD" ] || return 0
    # An interrupted binary/version commit keeps its private before image.
    grep -qxF "$TMPD" "$ENGINE_SHARE/install.pending" 2>/dev/null && return 0
    rm -rf "${TMPD:?}"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# The same processor names as the tunnel engine: MIPS endianness from the router's own shell.
engine_arch() {
    [ -z "${VWARD_VLESS_ARCH:-}" ] || { echo "$VWARD_VLESS_ARCH"; return 0; }
    case "$(uname -m)" in
        aarch64|arm64) echo arm64 ;;
        armv7*|armv6*|arm*) echo arm ;;
        mips*)
            # Byte 5 of the ELF header (1 little-endian, 2 big-endian), without od: Keenetic's own
            # BusyBox od has no -A (owner 08.11).
            e=1; [ "$(dd if=/bin/sh bs=1 skip=5 count=1 2>/dev/null)" != "$(printf '\002')" ] || e=2
            if [ "$e" = 2 ]; then echo mips; else echo mipsle; fi ;;
        *) return 1 ;;
    esac
}

sha256_of() {
    if command -v sha256sum >/dev/null 2>&1; then sha256sum "$1" | cut -d' ' -f1
    else openssl dgst -sha256 "$1" 2>/dev/null | awk '{print $NF}'; fi
}

# unzip_one ZIP MEMBER OUT: BusyBox or Entware unzip; Entware's is installed when neither is.
unzip_one() {
    if command -v unzip >/dev/null 2>&1; then unzip -p "$1" "$2" > "$3" 2>/dev/null && [ -s "$3" ] && return 0; fi
    if command -v busybox >/dev/null 2>&1; then busybox unzip -p "$1" "$2" > "$3" 2>/dev/null && [ -s "$3" ] && return 0; fi
    # An explicit pinned component update does not install other software.
    [ "${4:-}" != pinned ] || return 1
    command -v opkg >/dev/null 2>&1 && opkg install unzip >/dev/null 2>&1 && unzip -p "$1" "$2" > "$3" 2>/dev/null && [ -s "$3" ]
}

# Serializes tunnel creation with explicitly updating the dormant binary.
xray_lifecycle_lock() {
    mkdir -p "$ENGINE_RUN" || die write_failed
    xl_dir="$ENGINE_RUN/.xray-lifecycle.lock"
    if ! mkdir "$xl_dir" 2>/dev/null; then
        xl_owner=
        read -r xl_owner < "$xl_dir/pid" 2>/dev/null || :
        case "$xl_owner" in ''|*[!0-9]*) die engine_in_use 75 ;; esac
        if kill -0 "$xl_owner" 2>/dev/null || [ -d "/proc/$xl_owner" ]; then die engine_in_use 75; fi
        # A dead owner cannot advance the operation. Serialize reap and re-read
        # the same PID before touching its lock; never recurse into unfamiliar files.
        mkdir "$xl_dir/reap" 2>/dev/null || die engine_in_use 75
        if [ "$(cat "$xl_dir/pid" 2>/dev/null)" != "$xl_owner" ] ||
           kill -0 "$xl_owner" 2>/dev/null || [ -d "/proc/$xl_owner" ]; then
            rmdir "$xl_dir/reap" 2>/dev/null || :
            die engine_in_use 75
        fi
        rm -f "$xl_dir/pid"
        rmdir "$xl_dir/reap" && rmdir "$xl_dir" && mkdir "$xl_dir" 2>/dev/null || die engine_in_use 75
    fi
    XL_LOCKED=1
    printf '%s\n' "$$" > "$ENGINE_RUN/.xray-lifecycle.lock/pid" || die write_failed
}

xray_dormant() {
    [ ! -s "$TUNNELS" ] && [ ! -L "$TUNNELS" ] || return 1
    for xd_path in "$ENGINE_ETC"/v[0-9].json "$ENGINE_RUN"/v[0-9].pid; do
        [ ! -e "$xd_path" ] && [ ! -L "$xd_path" ] || return 1
    done
    # Also refuse an orphan process of this installed inode.
    for xd_exe in "${VWARD_PROC:-/proc}"/[0-9]*/exe; do
        [ ! "$BIN" -ef "$xd_exe" ] || return 1
    done
}

xray_version_authority() {
    [ ! -L "$1" ] && [ -O "$1" ] || return 1
    LC_ALL=C ls -ld "$1" 2>/dev/null | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}'
}

xray_exact_version() (
    [ -f "$1" ] && [ -x "$1" ] && xray_version_authority "$1" && xray_version_authority "${1%/*}" || exit 1
    command -v timeout >/dev/null 2>&1 || exit 1
    umask 077
    xv_file=$(mktemp "${TMPDIR:-/tmp}/vward-xray-version.XXXXXX") || exit 1
    trap 'rm -f "$xv_file"' EXIT
    ( ulimit -f 1 && exec timeout -s KILL 2 "$1" version ) >"$xv_file" 2>/dev/null || exit 1
    LC_ALL=C awk 'NR == 1 && $1 == "Xray" && length($2) <= 23 &&
      $2 ~ /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/ {print $2; found=1}
      END {if (!found) exit 1}' "$xv_file"
)

xray_pinned_candidate() (
    xray_dormant && [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || exit 1
    [ -f "$ENGINE_SHARE/version" ] && xray_version_authority "$ENGINE_SHARE/version" || exit 1
    [ -f "$BIN" ] && xray_version_authority "$BIN" && xray_version_authority "$ENGINE_SHARE" || exit 1
    xp_old_sha=$(sha256_of "$BIN") || exit 1
    case "$xp_old_sha" in ''|*[!0-9a-f]*) exit 1 ;; esac
    [ "${#xp_old_sha}" -eq 64 ] || exit 1
    xp_old=$(xray_exact_version "$BIN") || exit 1
    [ "$(head -c 64 "$ENGINE_SHARE/version")" = "$xp_old" ] || exit 1
    awk -v old="$xp_old" -v new="$XRAY_VERSION" 'BEGIN {
        split(old,o,"."); split(new,n,".");
        for (i=1;i<=3;i++) {
            if (o[i]+0 < n[i]+0) exit 0;
            if (o[i]+0 > n[i]+0) exit 1;
        }
        exit 1;
    }' || exit 1
    xp_arch=$(engine_arch) || exit 1
    xp_zip=$(xray_zip "$xp_arch") || exit 1
    xp_token=$(printf '%s\n' xray-dormant-candidate-v2 "$xp_old" "$xp_old_sha" "$XRAY_VERSION" "$xp_arch" "$xp_zip" | sha256sum | cut -d' ' -f1) || exit 1
    [ "${#xp_token}" -eq 64 ] || exit 1
    printf 'installed=%s\ncandidate=%s\narch=%s\ntoken=%s\n' "$xp_old" "$XRAY_VERSION" "$xp_arch" "$xp_token"
)

op_install() {
    xi_pin=${1:-}
    if [ -n "$xi_pin" ]; then
        case "$xi_pin" in *[!0-9a-f]*) die invalid_candidate 64 ;; esac
        [ "${#xi_pin}" -eq 64 ] || die invalid_candidate 64
        [ "$(xray_pinned_candidate | sed -n 's/^token=//p')" = "$xi_pin" ] || die candidate_changed 75
    fi
    mkdir -p "$ENGINE_SHARE" || die write_failed
    read -r XI_PID _ < /proc/self/stat 2>/dev/null || XI_PID=$$
    if ! mkdir "$ENGINE_SHARE/.install.lock" 2>/dev/null; then
        xi_owner=
        read -r xi_owner < "$ENGINE_SHARE/.install.lock/pid" 2>/dev/null || :
        case "$xi_owner" in ''|*[!0-9]*) die install_recovery_required ;; esac
        kill -0 "$xi_owner" 2>/dev/null && die install_busy 75
        # Never recursively reap a persistent install lock: it can own a before
        # image or be between binary/version writes. Classify it through recovery.
        die install_recovery_required 75
    fi
    XI_LOCKED=1
    printf '%s\n' "$XI_PID" > "$ENGINE_SHARE/.install.lock/pid" || die write_failed
    # All preconditions and before images are checked under the install lock.
    [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || die install_recovery_required
    [ ! -L "$BIN" ] && [ ! -L "$ENGINE_SHARE/version" ] || die unsafe_install_target
    [ ! -e "$ENGINE_SHARE/version" ] || [ -f "$ENGINE_SHARE/version" ] || die unsafe_install_target
    [ -z "$xi_pin" ] || [ "$(xray_pinned_candidate | sed -n 's/^token=//p')" = "$xi_pin" ] || die candidate_changed 75
    xi_version_before=-
    [ ! -f "$ENGINE_SHARE/version" ] || xi_version_before=$(sha256_of "$ENGINE_SHARE/version")
    [ ! -x "$BIN" ] || [ "$(cat "$ENGINE_SHARE/version" 2>/dev/null)" != "$XRAY_VERSION" ] || { echo "result=unchanged"; return 0; }
    a=$(engine_arch) || die arch_unsupported
    set -- $(xray_zip "$a") || die arch_unsupported
    [ "$#" -eq 3 ] || die arch_unsupported
    mkdir -p "$ENGINE_SHARE" || die write_failed
    TMPD=$(mktemp -d "$ENGINE_SHARE/.install.XXXXXX" 2>/dev/null) || die write_failed
    xi_url=$XRAY_URL
    [ -z "$xi_pin" ] || xi_url=https://github.com/XTLS/Xray-core/releases/download/v$XRAY_VERSION
    get -fsSL --connect-timeout 15 --max-time 600 --max-filesize 67108864 \
        -o "$TMPD/x.zip" "$xi_url/$1" 2>/dev/null || die download_failed
    [ "$(sha256_of "$TMPD/x.zip")" = "$2" ] || die checksum_mismatch
    xi_unpack=legacy
    [ -z "$xi_pin" ] || xi_unpack=pinned
    unzip_one "$TMPD/x.zip" "$3" "$TMPD/xray" "$xi_unpack" || die package_damaged
    rm -f "$TMPD/x.zip"
    chmod 0755 "$TMPD/xray" || die write_failed
    if [ -n "$xi_pin" ]; then
        [ "$(xray_exact_version "$TMPD/xray")" = "$XRAY_VERSION" ] || die binary_version_mismatch
        [ "$(xray_pinned_candidate | sed -n 's/^token=//p')" = "$xi_pin" ] || die candidate_changed 75
    else
        "$TMPD/xray" version >/dev/null 2>&1 || die binary_not_runnable
    fi
    [ ! -L "$BIN" ] && [ ! -L "$ENGINE_SHARE/version" ] || die unsafe_install_target
    [ ! -e "$ENGINE_SHARE/version" ] || [ -f "$ENGINE_SHARE/version" ] || die unsafe_install_target
    xi_version_now=-
    [ ! -f "$ENGINE_SHARE/version" ] || xi_version_now=$(sha256_of "$ENGINE_SHARE/version")
    [ "$xi_version_now" = "$xi_version_before" ] || die install_concurrent
    printf '%s\n' "$XRAY_VERSION" > "$TMPD/version.new" || die write_failed
    xi_old=0
    if [ -f "$BIN" ]; then cp -p "$BIN" "$TMPD/xray.before" || die backup_failed; xi_old=1; fi
    xi_new=$(sha256_of "$TMPD/xray")
    xi_marker="$ENGINE_SHARE/install.pending.tmp.$XI_PID"
    (umask 077; printf '%s\n' "$TMPD" > "$xi_marker") || die write_failed
    [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || die install_recovery_required
    mv -f "$xi_marker" "$ENGINE_SHARE/install.pending" || die write_failed
    sync
    mv -f "$TMPD/xray" "$BIN" || die write_failed
    if ! mv -f "$TMPD/version.new" "$ENGINE_SHARE/version"; then
        [ "$(sha256_of "$BIN")" = "$xi_new" ] || die install_recovery_required
        if [ "$xi_old" = 1 ]; then mv -f "$TMPD/xray.before" "$BIN" || die install_recovery_required
        else rm -f "$BIN" || die install_recovery_required; fi
        grep -qxF "$TMPD" "$ENGINE_SHARE/install.pending" && rm -f "$ENGINE_SHARE/install.pending"
        die write_failed
    fi
    [ -f "$ENGINE_SHARE/version" ] && [ ! -L "$ENGINE_SHARE/version" ] &&
        grep -qxF "$XRAY_VERSION" "$ENGINE_SHARE/version" || die install_recovery_required
    grep -qxF "$TMPD" "$ENGINE_SHARE/install.pending" && rm -f "$ENGINE_SHARE/install.pending" || die install_recovery_required
    log "installed xray $XRAY_VERSION arch=$a"
    echo "result=changed"
}

# stubs_drop FILE: the provider's notes dressed as servers left out: a subscription that ran out
# sends «⌛ Subscription expired», «Contact support» at 0.0.0.0 (Viva 2026-10-16), some send such
# notes among the servers. A link to no address (0.0.0.0, 127.0.0.1, ::, none) or named «expired».
stubs_drop() {
    awk '{ s = $0; nm = ""; i = index(s, "#"); if (i) { nm = tolower(substr(s, i + 1)); s = substr(s, 1, i - 1) }
           i = index(s, "@"); hp = i ? substr(s, i + 1) : ""
           if (substr(hp, 1, 1) == "[") h = substr(hp, 2, index(hp, "]") - 2); else { j = index(hp, ":"); h = j ? substr(hp, 1, j - 1) : hp }
           if (h == "" || h == "0.0.0.0" || h == "127.0.0.1" || h == "::" || h == "::1" || nm ~ /expired/) next
           print }' "$1" > "$1.real" && mv -f "$1.real" "$1"
}

# The fetcher may return no headers (Entware fallback). Parse only the final,
# completely framed 2xx block, never an intermediate redirect or HTTP trailer.
# No raw header, source address, credentials or profile links enter the API.
subscription_source() { tr -d '\r' < "$1" | awk '!/^#/ && NF {sub(/^[ \t]+/,""); sub(/[ \t]+$/,""); print; exit}'; }
subscription_metadata() (
    umask 077
    sm_hdr=$1 sm_out=$2 sm_src=$3
    : > "$sm_out.fields"
    if [ -s "$sm_hdr" ] && [ "$(wc -c < "$sm_hdr")" -le 65536 ]; then
        LC_ALL=C awk '
            {sub(/\r$/,"")}
            /^HTTP\/[0-9.]+ [1-5][0-9][0-9]([ \t]|$)/ {
                for (k in val) delete val[k]; for (k in seen) delete seen[k]
                active=($2~/^2/); open=1; ended=0; lastkey=""; next }
            !open {next}
            /^$/ {open=0; ended=1; next}
            !active {next}
            /^[ \t]/ {if (lastkey!="") delete val[lastkey]; next}
            {lastkey=""; p=index($0,":"); if(p<2) next; k=tolower(substr($0,1,p-1))
             if(k!~/^(profile-title|profile-update-interval|support-url|announce|profile-web-page-url|subscription-userinfo)$/) next
             lastkey=k
             if(seen[k]++) {delete val[k]; next}
             v=substr($0,p+1); sub(/^[ \t]+/,"",v); sub(/[ \t]+$/,"",v)
             if(length(v)>0 && length(v)<=1024 && v!~/[[:cntrl:]]/) val[k]=v }
            END {if(active && ended) for(k in val) print k "\t" val[k]}' "$sm_hdr" > "$sm_out.fields"
    fi
    # Compare display text with all substantial URL path/query/credential tokens.
    # Do not place the source URL in jq argv, the sidecar or the CGI output.
    printf '%s' "$sm_src" > "$sm_out.source"
    "$JQ" -Rnc --rawfile source "$sm_out.source" --argjson updated "$(date +%s)" '
      def digits: length>0 and all(explode[]; .>=48 and .<=57);
      def decimal($max): select(digits and length<=16) | tonumber | select(.<=$max);
      def decoded: if startswith("base64:") then .[7:] as $in | (try ($in|@base64d) catch null)
        | select(type=="string" and (@base64)==$in) else . end;
      def safechars: all(explode[]; .>=32 and (. < 127 or . > 159) and (. < 8203 or . > 8207)
        and (. < 8232 or . > 8238) and (. < 8294 or . > 8297) and .!=65279 and .!=65533);
      def sourceparts:
        ($source|split("//")[1:]|join("//")|split("?")) as $u |
        ($u[0]|split("/")) as $path |
        [$u[1:][], $path[1:][], ($path[0]|split("@")|.[:-1][])] | [.[] | split("&")[] | split("=")[] | split(":")[] | select(length>=6)];
      def nonsecret: . as $v | select(($v|contains($source)|not) and (sourceparts | all(.[]; . as $token | $v | contains($token) | not)));
      def textfield($max): decoded | select(length>0 and length<=$max and safechars)
        | nonsecret | select((ascii_downcase | contains("://") or contains("www.") or contains("token=") or contains("password="))|not);
      def link: select(length<=256 and startswith("https://") and safechars) | nonsecret
        | . as $v | .[8:] | split("/") as $parts | $parts[0] as $host |
        select(($host|split(".")|length)>=2 and ($host|split(".")|all(.[]; length>0 and length<=63 and (startswith("-")|not) and (endswith("-")|not)
           and all(explode[]; (.>=65 and .<=90) or (.>=97 and .<=122) or (.>=48 and .<=57) or .==45)))
           and ($host|split(".")|last|ascii_downcase | length>=2 and all(explode[]; .>=97 and .<=122)))
        | select(all($parts[1:][]; length<=48 and .!="." and .!=".." and
             all(explode[]; (.>=65 and .<=90) or (.>=97 and .<=122) or (.>=48 and .<=57) or .==45 or .==95 or .==46)))
        | select(if ($host|ascii_downcase)=="t.me" then (($parts|length)==2 and ($parts[1]|length)>=4 and
               ($parts[1]|length)<=32 and ($parts[1]|ascii_downcase|startswith("joinchat")|not) and
               ($parts[1]|explode|all(.[]; (.>=65 and .<=90) or (.>=97 and .<=122) or (.>=48 and .<=57) or .==95)))
             else all($parts[1:][]; (ascii_downcase|IN("","support","help","contact","contacts","status","news","faq","account","profile","en","ru")))
             end)
        | $v;
      def message: decoded | select(length>0 and length<=384 and safechars) | nonsecret
        | select((ascii_downcase | contains("token=") or contains("password="))|not)
        | select(split(" ")| all(.[]; if contains("://") then ([link]|length)==1 else true end));
      def amount($key;$max): (.userinfo // "" |split(";")|map(split("=") | select(length==2) |
           map(split(" ")|map(select(length>0))|join(" ")) )|map(select(.[0]==$key))) as $a |
           select(($a|length)==1) | $a[0][1] | decimal($max);
      reduce inputs as $line ({}; ($line | split("\t")) as $p | .[$p[0]]=$p[1]) |
      .userinfo=.["subscription-userinfo"] |
      {updated:$updated,title:([.["profile-title"] // ""|textfield(64)][0]),
       announce:([.announce // ""|message][0]),support:([.["support-url"] // ""|link][0]),
       web:([.["profile-web-page-url"] // ""|link][0]),
       hours:([.["profile-update-interval"] // ""|decimal(720)|select(.>0)][0]),
       upload:([amount("upload";4503599627370495)][0]),download:([amount("download";4503599627370495)][0]),
       total:([amount("total";9007199254740991)][0]),expire:([amount("expire";253402300799)|select(.>0)][0])}
       | with_entries(select(.value!=null))' < "$sm_out.fields" > "$sm_out"
    sm_rc=$?
    rm -f "$sm_out.fields" "$sm_out.source"
    return "$sm_rc"
)
# Key includes the private source, never sent to the panel. A recycled slot or
# changed subscription cannot accidentally display the previous owner's data.
remember_subscription() (
    [ -s "$3.meta" ] || return 0
    umask 077
    ss=$(subscription_source "$2"); [ -n "$ss" ] || return 0
    [ "$(printf '%s' "$ss" | sha256sum | cut -d' ' -f1)" = "$(cat "$3.origin" 2>/dev/null)" ] || return 0
    { cat "$3.origin"; cat "$3.meta"; } > "$3.record" && replace_private "$3.record" "$ENGINE_ETC/v$1.subscription" || return 1
    # Notify once for this expiry, not for each poll. Keep a single small receipt
    # per slot in runtime storage (never one filename per provider timestamp).
    exp=$("$JQ" -r '.expire // empty' "$3.meta")
    [ -n "$exp" ] && awk -v e="$exp" -v now="$(date +%s)" 'BEGIN{exit !(e>now && e-now<=259200)}' || return 0
    mkdir -p "$ENGINE_RUN" || return 0
    gate="$ENGINE_RUN/v$1.warn.lock"; sent="$ENGINE_RUN/v$1.warned"
    if ! mkdir "$gate" 2>/dev/null; then
        [ -z "$(find "$gate" -mmin +5 2>/dev/null)" ] || rmdir "$gate" 2>/dev/null
        return 0
    fi
    trap 'rmdir "$gate" 2>/dev/null || :' EXIT
    receipt="$(cat "$3.origin") $exp"
    [ "$(cat "$sent" 2>/dev/null)" != "$receipt" ] || return 0
    [ -n "${4:-}" ] && printf '%s\n' "$receipt" > "$3.receipt" && replace_private "$3.receipt" "$sent" || return 0
    bell warn "Скоро истекает подписка VLESS" "До окончания подписки туннеля «{t}» осталось не более трёх суток." "$4" || :
)
public_subscription() (
    file="$ENGINE_ETC/v$1.subscription"
    [ -f "$file" ] && [ ! -L "$file" ] && [ -r "$ENGINE_ETC/v$1.src" ] && [ "$(wc -c < "$file")" -le 4096 ] || exit 0
    ss=$(subscription_source "$ENGINE_ETC/v$1.src"); case "$ss" in https://*|http://*) ;; *) exit 0;; esac
    { read -r hash && IFS= read -r record; } < "$file" || exit 0
    [ "$hash" = "$(printf '%s' "$ss" | sha256sum | cut -d' ' -f1)" ] || exit 0
    printf 'info.subscription=%s\n' "$record"
)

# links FILE OUT: the vless:// and trojan:// links of FILE, or of the subscription it names
# (base64 or plain), the provider's notes left out (stubs_drop). 4: the subscription ran out -
# only notes came, or its own «subscription-userinfo» says the date is past.
links() {
    lk_exp= lk_title=
    src=$(subscription_source "$1")
    rm -f "$2.meta" "$2.origin"
    case "$src" in
        vless://*|trojan://*) tr -d '\r' < "$1" | awk '/^(vless|trojan):\/\// {print $1}' > "$2" ;;
        https://*|http://*)
            [ "${#src}" -le 4096 ] || return 2
            printf '%s\n' "$src" | grep -Eq '^https?://[A-Za-z0-9._~:/?#@!$&()*+,;=%-]+$' || return 2
            rm -f "$2.hdr"
            # Keep the subscription address out of native curl argv; its config and
            # any redirect headers are inside the private scratch directory.
            (umask 077; printf 'url = "%s"\n' "$src" > "$2.fetch") || return 3
            case "$src" in https:*) lk_proto='=https' ;; *) lk_proto='=http,https' ;; esac
            (ulimit -f 2048 || exit 1
             get -fsSL --proto "$lk_proto" --max-redirs 5 --connect-timeout 10 --max-time 30 --max-filesize 1048576 -A "VWARD" \
                -D "$2.hdr" -o "$2.raw" --config "$2.fetch") 2>/dev/null || { rm -f "$2.hdr" "$2.fetch"; return 3; }
            rm -f "$2.fetch"
            if subscription_metadata "$2.hdr" "$2.meta" "$src"; then
                printf '%s' "$src" | sha256sum | cut -d' ' -f1 > "$2.origin"
                lk_exp=$("$JQ" -r '.expire // empty' "$2.meta")
                lk_title=$("$JQ" -r '.title // empty' "$2.meta" | tr -d '|"\\')
            else rm -f "$2.meta" "$2.hdr"; return 3; fi
            rm -f "$2.hdr"
            if grep -Eq '(vless|trojan)://' "$2.raw"; then tr -d '\r' < "$2.raw"
            else tr -d '\r\n ' < "$2.raw" | { base64 -d 2>/dev/null || openssl base64 -d -A 2>/dev/null; } | tr -d '\r'; fi |
                awk '/^(vless|trojan):\/\// {print $1}' > "$2"
            rm -f "$2.raw" ;;
        *) return 2 ;;
    esac
    [ -s "$2" ] || return 1
    lk_n=$(grep -c . "$2")
    stubs_drop "$2"
    # Only notes, or the date past: the subscription ran out (a date of 0 is «no end»).
    [ -s "$2" ] || return 4
    case "${lk_exp:-}" in ''|0|*[!0-9]*) ;; *) awk -v e="$lk_exp" -v now="$(date +%s)" 'BEGIN {exit !(e>now)}' || return 4 ;; esac
    lk_exp=
    [ "$lk_n" -gt 0 ]
}

# parse LINK: the link's parts as KEY<TAB>VALUE lines (percent-decoded), for jq.
parse() {
    # Bytes, not characters: a percent-encoded UTF-8 name comes out as it was.
    printf '%s\n' "$1" | LC_ALL=C awk '
        function dec(s,   o, i, c, h) {
            o = ""
            for (i = 1; i <= length(s); i++) {
                c = substr(s, i, 1)
                if (c == "%" && i + 2 <= length(s)) { h = toupper(substr(s, i + 1, 2)); o = o sprintf("%c", index("0123456789ABCDEF", substr(h, 1, 1)) * 16 + index("0123456789ABCDEF", substr(h, 2, 1)) - 17); i += 2 }
                else if (c == "+") o = o " "
                else o = o c
            }
            return o
        }
        {
            i = index($0, "://"); if (!i) exit 1
            print "proto\t" substr($0, 1, i - 1); s = substr($0, i + 3); frag = ""; q = ""
            i = index(s, "#"); if (i) { frag = substr(s, i + 1); s = substr(s, 1, i - 1) }
            i = index(s, "?"); if (i) { q = substr(s, i + 1); s = substr(s, 1, i - 1) }
            sub(/\/$/, "", s)
            i = index(s, "@"); if (!i) exit 1
            print "id\t" dec(substr(s, 1, i - 1)); hp = substr(s, i + 1)
            if (substr(hp, 1, 1) == "[") { i = index(hp, "]"); host = substr(hp, 2, i - 2); port = substr(hp, i + 2) }
            else { i = index(hp, ":"); if (!i) exit 1; host = substr(hp, 1, i - 1); port = substr(hp, i + 1) }
            print "host\t" host; print "port\t" port; print "name\t" dec(frag)
            n = split(q, kv, "&")
            for (j = 1; j <= n; j++) { i = index(kv[j], "="); if (i) print "q." substr(kv[j], 1, i - 1) "\t" dec(substr(kv[j], i + 1)) }
        }'
}

# brief FILE [LIMIT [country]]: «I<TAB>name<TAB>host<TAB>port», 50 links by default (0: all).
# list: a parse and five awks per server did not fit in 20 s on a Viva, owner 12.11.2026). A line
# without a host or port is not a server (a subscription's note) and is left out; I stays the
# link's own number, the one «select» takes.
brief() {
    LC_ALL=C awk -v limit="${2:-50}" -v country="${3:-}" '
        function dec(s,   o, i, c, h) {
            o = ""
            for (i = 1; i <= length(s); i++) {
                c = substr(s, i, 1)
                if (c == "%" && i + 2 <= length(s)) { h = toupper(substr(s, i + 1, 2)); o = o sprintf("%c", index("0123456789ABCDEF", substr(h, 1, 1)) * 16 + index("0123456789ABCDEF", substr(h, 2, 1)) - 17); i += 2 }
                else if (c == "+") o = o " "
                else o = o c
            }
            return o
        }
        function code(name,   prefix, alphabet, a, b) {
            prefix = sprintf("%c%c%c", 240, 159, 135)
            if (substr(name, 1, 3) != prefix || substr(name, 5, 3) != prefix) return "--"
            alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZ"
            a = index(regional, substr(name, 4, 1)); b = index(regional, substr(name, 8, 1))
            return a && b ? substr(alphabet, a, 1) substr(alphabet, b, 1) : "--"
        }
        BEGIN {if (country) for (v = 166; v <= 191; v++) regional = regional sprintf("%c", v)}
        limit && NR > limit {exit}
        {
            i = index($0, "://"); if (!i) next
            s = substr($0, i + 3); frag = ""
            i = index(s, "#"); if (i) { frag = substr(s, i + 1); s = substr(s, 1, i - 1) }
            i = index(s, "?"); if (i) s = substr(s, 1, i - 1)
            sub(/\/$/, "", s)
            i = index(s, "@"); if (!i) next
            hp = substr(s, i + 1)
            if (substr(hp, 1, 1) == "[") { i = index(hp, "]"); host = substr(hp, 2, i - 2); port = substr(hp, i + 2) }
            else { i = index(hp, ":"); if (!i) next; host = substr(hp, 1, i - 1); port = substr(hp, i + 1) }
            if (host == "" || port !~ /^[0-9]+$/ || host ~ /[^A-Za-z0-9.:_-]/) next
            name = dec(frag)
            tag = country ? "\t" code(name) : ""
            gsub(/[|"\\[:cntrl:]]/, "", name)
            print NR "\t" substr(name, 1, 64) "\t" host "\t" port tag
        }' "$1"
}

profile_name() {
    printf '%s\n' "$1" | brief - | cut -f2
}

# Replace a root-only file on the same filesystem, so readers see a single version.
replace_private() (
    umask 077
    rp_tmp=$(mktemp "$2.XXXXXX") || return 1
    if [ ! -d "$2" ] && cat "$1" > "$rp_tmp" &&
       { [ -z "${3:-}" ] || switch_matches "$2" "$3"; } &&
       mv -f "$rp_tmp" "$2"; then return 0; fi
    rm -f "$rp_tmp"
    return 1
)

# The private digest binds the displayed name/country to the actual Xray config. Never
# send the digest (or the subscription credentials) to the Panel or the logs.
save_applied() (
    umask 077
    [ -n "$2" ] && [ -n "$3" ] || return 1
    sa_file="$ENGINE_ETC/v$1.applied"
    [ ! -d "$sa_file" ] || return 1
    sa_tmp=$(mktemp "$sa_file.XXXXXX") || return 1
    trap 'rm -f "$sa_tmp"' EXIT
    printf '%s\n' "$2" "$3" "$4" > "$sa_tmp" || return 1
    if [ "${5:-}" = legacy ]; then
        # A concurrent successful switch has priority over inference from an old cache.
        ln "$sa_tmp" "$sa_file" 2>/dev/null || [ -f "$sa_file" ]
    else
        mv -f "$sa_tmp" "$sa_file"
    fi
)

applied_facts() {
    AP_CONF="$ENGINE_ETC/v$1.json" AP_KNOWN=0 AP_NAME= AP_ENDPOINT=
    AP_SHA=$(sha256_of "$AP_CONF" 2>/dev/null)
    [ -n "$AP_SHA" ] || return 0
    if [ -f "$ENGINE_ETC/v$1.applied" ] && {
        IFS= read -r ap_sha && IFS= read -r AP_ENDPOINT && IFS= read -r AP_NAME
    } < "$ENGINE_ETC/v$1.applied" && [ "$ap_sha" = "$AP_SHA" ] && [ -n "$AP_ENDPOINT" ]; then
        AP_KNOWN=1
        return 0
    fi
    AP_NAME=
    AP_ENDPOINT=$("$JQ" -r '.outbounds[] | select(.tag == "vless") |
        (.settings.vnext[0] // .settings.servers[0]) |
        select(.address != null and .port != null) | "\(.address):\(.port)"' "$AP_CONF" 2>/dev/null)
}

# An old install has no applied metadata. Resolve only when a single subscription
# profile generates the installed config, including transport and credentials.
find_applied() (
    [ -n "$AP_ENDPOINT" ] && [ -r "$2" ] || return 1
    fa_match=
    for fa_index in $(brief "$2" 0 | awk -F '\t' -v endpoint="$AP_ENDPOINT" '$3 ":" $4 == endpoint {print $1}'); do
        fa_link=$(sed -n "${fa_index}p" "$2")
        [ "$AP_KNOWN" = 0 ] || [ "$(profile_name "$fa_link")" = "$AP_NAME" ] || continue
        config "$fa_link" "$(adapter_of "$1")" "$3" && cmp -s "$3" "$AP_CONF" || continue
        [ -z "$fa_match" ] || return 1
        fa_match=$fa_index
    done
    [ -n "$fa_match" ] && [ "$(sha256_of "$AP_CONF" 2>/dev/null)" = "$AP_SHA" ] || return 1
    printf '%s\n' "$fa_match"
)

# Keep the old, proven name before replacing the cache, including when the provider
# removes the active profile. Respect a switch owned by a different process.
cache_links() (
    cl_cache="$ENGINE_ETC/v$1.links"
    cl_lock="$ENGINE_RUN/v$1.failover"
    if [ -s "$cl_cache" ] && { [ ! -d "$cl_lock" ] || [ "$(cat "$cl_lock/pid" 2>/dev/null)" = "$$" ]; }; then
        applied_facts "$1"
        if [ "$AP_KNOWN" = 0 ] && cp "$cl_cache" "$2.before" &&
            cl_index=$(find_applied "$3" "$2.before" "$2.match"); then
            cl_name=$(profile_name "$(sed -n "${cl_index}p" "$2.before")")
            [ "$(sha256_of "$AP_CONF" 2>/dev/null)" != "$AP_SHA" ] ||
                save_applied "$1" "$AP_SHA" "$AP_ENDPOINT" "$cl_name" legacy || return 1
        fi
    fi
    replace_private "$2" "$cl_cache"
)

# Hash the exact private copy the client sees. The per-router random suffix
# makes the public revision unusable for guessing subscription credentials.
snapshot_links() (
    umask 077
    sl_key="$ENGINE_RUN/links.key"
    if [ ! -s "$sl_key" ]; then
        mkdir -p "$ENGINE_RUN" || return 1
        sl_tmp=$(mktemp "$ENGINE_RUN/links-key.XXXXXX") || return 1
        if dd if=/dev/urandom of="$sl_tmp" bs=32 count=1 2>/dev/null; then
            ln "$sl_tmp" "$sl_key" 2>/dev/null || :
        fi
        rm -f "$sl_tmp"
    fi
    [ -s "$sl_key" ] && cp "$ENGINE_ETC/v$1.links" "$2" || return 1
    sl_rev=$(cat "$2" "$sl_key" | sha256sum | cut -d' ' -f1)
    [ "${#sl_rev}" = 64 ] || return 1
    printf '%s\n' "$sl_rev"
)

# config LINK TUN OUT: the Xray configuration of the link on Keenetic's adapter TUN.
config() {
    parse "$1" > "$3.kv" || return 2
    # VLESS: a UUID, or Xray's short form (up to 30 characters); Trojan: a password without
    # spaces or control characters. Entware's jq has no regex.
    if grep -qx 'proto	trojan' "$3.kv"; then cf_id='[^[:space:][:cntrl:]]{1,128}'
    else cf_id='([0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}|[A-Za-z0-9_-]{1,30})'; fi
    awk -F '\t' '$1 == "id" {print substr($0, 4); exit}' "$3.kv" | grep -Eq "^$cf_id\$" || { rm -f "$3.kv"; return 2; }
    "$JQ" -Rn --arg tun "$2" '
        [inputs | split("\t") | {key: .[0], value: (.[1:] | join("\t"))}] | from_entries as $l |
        def q($k): $l["q." + $k] // "";
        (q("type") | if . == "" then "tcp" elif . == "raw" then "tcp" else . end) as $net |
        ($l.proto == "trojan") as $trojan |
        # A Trojan link without «security» means TLS (its scheme has no plain mode).
        (q("security") | if . == "" then (if $trojan then "tls" else "none" end) else . end) as $sec |
        # xHTTP «extra» (padding obfuscation, xmux, upload method...): the server expects
        # its requests shaped so; without it the connection is cut (Viva 2026-10-04).
        (q("extra") | if . == "" then null else (try fromjson catch null) end) as $extra |
        if (($l.port | tonumber? // 0) | . < 1 or . > 65535) or ($l.host == "") or
           ([$net] | inside(["tcp", "ws", "grpc", "xhttp", "httpupgrade"]) | not) or ([$sec] | inside(["none", "tls", "reality"]) | not)
        then error("unsupported") else . end |
        {log: {loglevel: "warning"},
         inbounds: [{tag: "tun", port: 0, protocol: "tun", settings: {name: $tun, mtu: 1400}}],
         outbounds: [{tag: "vless", protocol: (if $trojan then "trojan" else "vless" end),
           settings: (if $trojan then {servers: [{address: $l.host, port: ($l.port | tonumber), password: $l.id}]}
             else {vnext: [{address: $l.host, port: ($l.port | tonumber),
               users: [{id: $l.id, encryption: (q("encryption") | if . == "" then "none" else . end)} + (if q("flow") != "" then {flow: q("flow")} else {} end)]}]} end),
           streamSettings: ({network: $net, security: $sec}
             + (if $sec == "reality" then {realitySettings: {serverName: q("sni"), fingerprint: (q("fp") | if . == "" then "chrome" else . end),
                   publicKey: q("pbk"), shortId: q("sid"), spiderX: q("spx")}}
                elif $sec == "tls" then {tlsSettings: ({serverName: (q("sni") | if . == "" then $l.host else . end)}
                   + (if q("fp") != "" then {fingerprint: q("fp")} else {} end)
                   + (if q("alpn") != "" then {alpn: (q("alpn") | split(","))} else {} end))}
                else {} end)
             + (if $net == "ws" then {wsSettings: {path: (q("path") | if . == "" then "/" else . end), host: q("host")}}
                elif $net == "grpc" then {grpcSettings: ({serviceName: q("serviceName")}
                   + (if q("mode") == "multi" then {multiMode: true} else {} end)
                   + (if q("authority") != "" then {authority: q("authority")} else {} end))}
                elif $net == "xhttp" then {xhttpSettings: ({path: (q("path") | if . == "" then "/" else . end), host: q("host"), mode: (q("mode") | if . == "" then "auto" else . end)}
                   + (if ($extra | type) == "object" then {extra: $extra} else {} end))}
                elif $net == "httpupgrade" then {httpupgradeSettings: {path: (q("path") | if . == "" then "/" else . end), host: q("host")}}
                elif q("headerType") == "http" then {tcpSettings: {header: {type: "http"}}}
                else {} end))},
           {tag: "direct", protocol: "freedom"}]}' < "$3.kv" > "$3" 2>/dev/null
    rc=$?; rm -f "$3.kv"; [ "$rc" = 0 ] || return 2
}

# chosen FILE LINKS: the N-th link ("#server=N" in FILE, 1 by default).
chosen() {
    k=$(tr -d '\r' < "$1" | sed -n 's/^#server=\([0-9][0-9]*\)$/\1/p' | head -n 1)
    sed -n "${k:-1}p" "$2"
}

# servers FILE: the servers for the Panel's choice, never the ids.
op_servers() {
    TMPD=$(mktemp -d /tmp/vward-vless.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    links "$1" "$TMPD/links"; rc=$?
    case "$rc" in 0) ;; 2) die vless_syntax 64 ;; 3) die subscription_unavailable ;; 4) die subscription_expired ;; *) die vless_no_servers 64 ;; esac
    # Each server keeps its link's number («select» and «#server=» take it); a line that is not a
    # server (no host: the subscription's note, «Сервер 51 - : без шифрования», owner 12.11.2026)
    # is not printed, and info.servers is the last number printed, not the line count.
    i=0 k=0
    while IFS= read -r l; do
        k=$((k + 1))
        [ "$k" -le 50 ] || break
        parse "$l" > "$TMPD/kv" 2>/dev/null || continue
        v() { awk -F '\t' -v k="$1" '$1 == k {print substr($0, length(k) + 2); exit}' "$TMPD/kv" | tr -d '|"\\' | cut -c1-64; }
        h=$(v host) pt=$(v port)
        case "$h:$pt" in *[!A-Za-z0-9.:_-]*|:*|*:) continue ;; esac
        i=$k
        printf 'info.server.%s=%s|%s|%s|%s|%s\n' "$k" "$(v name)" "$h" "$pt" "$(v q.security)" "$(v q.type)"
    done < "$TMPD/links"
    printf 'info.kind=vless\ninfo.servers=%s\n' "$i"
    [ -z "${lk_title:-}" ] || printf 'info.title=%s\n' "$lk_title"
    echo "result=checked"
}

row_of() { [ -f "$TUNNELS" ] && awk -F'\t' -v p="$1" '$2 == p {print; exit}' "$TUNNELS"; }

free_slot() {
    n=0
    while [ "$n" -lt "$MAX_TUNNELS" ]; do
        awk -F'\t' -v n="$n" '$1 == n {f=1} END{exit f ? 0 : 1}' "$TUNNELS" 2>/dev/null || { echo "$n"; return 0; }
        n=$((n + 1))
    done
    return 1
}

ndm() {
    # ndm COMMAND: one Keenetic command (never a key); on refusal the command and Keenetic's own
    # words go to the log and to the caller (reason=).
    ndm_out=$("$NDMC" -c "$1" 2>&1) || { ndm_refused "$1"; return 1; }
    printf '%s\n' "$ndm_out" | grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command|not found|no such)' || return 0
    ndm_refused "$1"
    return 1
}
ndm_refused() {
    NDM_REASON="$(printf '%s' "$1" | tr -d '"\\' | cut -c1-120): $(printf '%s' "$ndm_out" | tr -cs 'A-Za-z0-9 ._:,()/[]-' ' ' | cut -c1-160)"
    log "refused: $NDM_REASON"
}

free_opkgtun() {
    rc=$("$NDMC" -c "show running-config" 2>/dev/null) || return 1
    k=0
    while [ "$k" -le "$OPKGTUN_MAX" ]; do
        printf '%s\n' "$rc" | grep -qx "interface OpkgTun$k" || { echo "$k"; return 0; }
        k=$((k + 1))
    done
    return 1
}

adapter_of() { printf 'opkgtun%s\n' "${1#OpkgTun}"; }

# procs_of SLOT: every running program started with the slot's configuration, whatever the
# pid file says. A stale pid file left an old program holding the adapter while a «restart»
# started a second one beside it (Viva 2026-10-04: the broken Xray lived on for hours).
# cmdline_has PID TEXT: the program's command line holds TEXT. Read by the shell itself (it drops
# the NULs between the arguments): the router's BusyBox grep stops at the first NUL of a line and
# never finds the configuration after «xray run -c» (11.11.2026).
cmdline_has() {
    ch_l=
    IFS= read -r ch_l < "${VWARD_PROC:-/proc}/$1/cmdline" 2>/dev/null || :
    case "$ch_l" in *"$2"*) return 0 ;; esac
    return 1
}

# xray_pids: the running programs named like the engine (comm), builtins only.
xray_pids() {
    for xp_d in "${VWARD_PROC:-/proc}"/[0-9]*; do
        xp_c=
        read -r xp_c < "$xp_d/comm" 2>/dev/null || continue
        [ "$xp_c" = "${VWARD_ENGINE_COMM:-xray}" ] && echo "${xp_d##*/}"
    done
}

procs_of() {
    for po_p in $(xray_pids); do
        ! cmdline_has "$po_p" "$ENGINE_ETC/v$1.json" || echo "$po_p"
    done
}

# pid_of SLOT: the tunnel's program while it runs (a zombie left by a kill is not running);
# found by its configuration when the pid file is stale.
pid_of() {
    p=$(cat "$ENGINE_RUN/v$1.pid" 2>/dev/null)
    case "$p" in ''|*[!0-9]*) p= ;; esac
    if [ -n "$p" ]; then
        s=$(cat "${VWARD_PROC:-/proc}/$p/stat" 2>/dev/null) || p=
        s=${s##*) }
        case "$s" in Z*|X*) p= ;; esac
        # A stale PID may have been reused by an unrelated process. Its mere
        # existence is not proof that this slot still has a running Xray.
        if [ -n "$p" ]; then
            po_comm=
            read -r po_comm < "${VWARD_PROC:-/proc}/$p/comm" 2>/dev/null || po_comm=
            [ "$po_comm" = "${VWARD_ENGINE_COMM:-xray}" ] || p=
        fi
        [ -z "$p" ] || cmdline_has "$p" "$ENGINE_ETC/v$1.json" || p=
    fi
    [ -n "$p" ] || p=$(procs_of "$1" | head -n 1)
    [ -n "$p" ] || return 1
    echo "$p" > "$ENGINE_RUN/v$1.pid" 2>/dev/null
    echo "$p"
}

start_one() {
    mkdir -p "$ENGINE_RUN" || return 1
    [ -z "$(pid_of "$1")" ] || return 0
    rm -f "$ENGINE_RUN/v$1.down" "$ENGINE_RUN/v$1.restart-probe" "$ENGINE_RUN/v$1.fallback-ok"
    (
        # Two threads, as the tunnel engine: the router keeps the rest.
        GOMAXPROCS=${VWARD_VLESS_THREADS:-2} GOGC=50 GODEBUG=madvdontneed=1
        export GOMAXPROCS GOGC GODEBUG
        # Started from a background job (lowest priority): the tunnel carries the owner's
        # traffic and takes the normal priority back.
        VWARD_TUNNEL_NICE=
        [ "${VWARD_BACKGROUND:-0}" != 1 ] || VWARD_TUNNEL_NICE="nice -n -19"
        exec $VWARD_TUNNEL_NICE "$BIN" run -c "$ENGINE_ETC/v$1.json" </dev/null >/dev/null 2>"$ENGINE_RUN/v$1.err" 3>&-
    ) &
    echo $! > "$ENGINE_RUN/v$1.pid"
    st_now=$(date +%s)
    echo "$st_now" > "$ENGINE_RUN/v$1.started"
    mkdir -p "$STARTS_DIR" 2>/dev/null
    { [ ! -r "$STARTS_DIR/v$1" ] || tail -n 20 "$STARTS_DIR/v$1"; echo "$st_now"; } > "$STARTS_DIR/v$1.new" 2>/dev/null &&
        mv -f "$STARTS_DIR/v$1.new" "$STARTS_DIR/v$1"
}

# The starts VWARD made, in RAM: a reboot starts every tunnel afresh.
STARTS_DIR=${VWARD_ENGINE_STARTS_DIR:-/tmp/vward-engine-starts}

# restart_due SLOT NAME: the program may be started again by VWARD itself now. A tunnel whose
# program kept stopping, or whose server stayed silent, was started again every minute, 185
# times a day, each start dropping the channel again (Viva 2026-10-16): after a start the
# pauses grow 1, 2, 4, 8 minutes, and after 6 starts within the hour the tunnel is left as it
# is (one notification) until the hour has passed or the owner restarts it. A start 15 minutes
# back or more: a new trouble, counted afresh.
restart_due() {
    rd_now=$(date +%s) rd_c=0 rd_last=0
    if [ -r "$STARTS_DIR/v$1" ]; then
        rd_c=$(awk -v n="$rd_now" '$1 + 3600 > n' "$STARTS_DIR/v$1" | wc -l)
        rd_last=$(tail -n 1 "$STARTS_DIR/v$1")
    fi
    case "$rd_last" in ''|*[!0-9]*) rd_last=0 ;; esac
    if [ $((rd_now - rd_last)) -ge 900 ]; then
        [ ! -e "$STARTS_DIR/v$1.gaveup" ] || rm -f "$STARTS_DIR/v$1.gaveup"
        return 0
    fi
    if [ "$rd_c" -ge "${VWARD_ENGINE_STARTS_MAX:-6}" ]; then
        [ ! -e "$STARTS_DIR/v$1.gaveup" ] || return 1
        : > "$STARTS_DIR/v$1.gaveup"
        log "$2: started $rd_c times within the hour, next try 15 minutes after the last start"
        bell warn "«{t}» перезапускался $rd_c раз за час" \
            "Туннель не работает после перезапусков: программа останавливается или сервер не отвечает. Следующая попытка - через 15 минут после последней, и так пока туннель не заработает. Проверьте сервер или подписку; кнопка «Перезапустить» работает и сейчас." \
            "$2"
        return 1
    fi
    [ ! -e "$STARTS_DIR/v$1.gaveup" ] || rm -f "$STARTS_DIR/v$1.gaveup"
    rd_wait=${VWARD_ENGINE_BACKOFF:-60} rd_i=1
    while [ "$rd_i" -lt "$rd_c" ] && [ "$rd_wait" -lt 480 ]; do rd_wait=$((rd_wait * 2)) rd_i=$((rd_i + 1)); done
    [ $((rd_now - rd_last)) -ge "$rd_wait" ]
}

# recent SLOT: the program was (re)started within the cooldown (180 s). The guard, the
# minute check and a restart from the Panel do not restart it again on top of each other
# (Viva 2026-10-04: four restarts in a minute, the tunnel never settled), and a tunnel that
# has just started gets the time to settle before it is judged silent.
recent() {
    rs=$(cat "$ENGINE_RUN/v$1.started" 2>/dev/null)
    case "$rs" in ''|*[!0-9]*) return 1 ;; esac
    [ $(( $(date +%s) - rs )) -lt "${VWARD_ENGINE_COOLDOWN:-180}" ]
}

stop_one() {
    # The pid file's program and any other copy on the same configuration.
    pf=$(cat "$ENGINE_RUN/v$1.pid" 2>/dev/null)
    case "$pf" in ''|*[!0-9]*) pf= ;; esac
    # A pid from the file only when it still is the tunnel's program (pids are reused).
    [ -z "$pf" ] || [ "$(cat "${VWARD_PROC:-/proc}/$pf/comm" 2>/dev/null)" = "${VWARD_ENGINE_COMM:-xray}" ] || pf=
    ps_=$( { [ -z "$pf" ] || echo "$pf"; procs_of "$1"; } | sort -u | tr '\n' ' ')
    [ -z "$ps_" ] || { kill $ps_ 2>/dev/null; sleep 1; kill -9 $ps_ 2>/dev/null; }
    rm -f "$ENGINE_RUN/v$1.pid" "$ENGINE_RUN/v$1.restart-probe" "$ENGINE_RUN/v$1.fallback-ok"
}

# connected NAME: a page opened through the tunnel's adapter (no VLESS handshake to read).
connected() {
    # Config selection, add and manual restart need the same actual HTTP
    # evidence as supervision, not curl rc=0 for a redirect/captive portal.
    primary_probe "$(adapter_of "$1")"
}

http_probe() {
    probe_device=$1
    shift
    "$CURL" --http1.1 -4 -s -o /dev/null --noproxy '*' --interface "$probe_device" --connect-timeout 5 --max-time 8 "$@" </dev/null 2>/dev/null
}

lookup_completed() {
    probe_lookup=${1#* }
    case "$probe_lookup" in ''|*[!0-9.]*) return 1 ;; *[1-9]*) return 0 ;; esac
    return 1
}

primary_probe() {
    primary_rc=0
    primary_reply=$(http_probe "$1" -w '%{http_code} %{time_namelookup}' "$CHECK_URL") || primary_rc=$?
    primary_http=${primary_reply%% *}
    case "$primary_http" in [0-9][0-9][0-9]) ;; *) primary_http=unknown; return 2 ;; esac
    case "$primary_rc:$primary_http" in
        0:200) return 0 ;;
        0:2??) [ "$CHECK_URL" = http://1.1.1.1/cdn-cgi/trace ] || return 0 ;;
        7:000|52:000|55:000|56:000) return 1 ;;
        28:000)
            case "$PRIMARY_CHECK_HOST" in
                ''|*[!0-9.]*) lookup_completed "$primary_reply" && return 1 ;;
                *) return 1 ;;
            esac ;;
    esac
    return 2
}

secondary_dns_probe() {
    dns_probe_bin=${VWARD_VLESS_DNS_PROBE_BIN:-}
    if [ -z "$dns_probe_bin" ]; then
        dns_probe_arch=$(engine_arch) || return 2
        dns_probe_bin=${VWARD_ROOT_PREFIX:-}/opt/share/vward/dns-media/vward-dns-linux-$dns_probe_arch
    fi
    [ -x "$dns_probe_bin" ] && [ -f "$dns_probe_bin" ] && [ ! -L "$dns_probe_bin" ] && [ -O "$dns_probe_bin" ] || return 2
    LC_ALL=C ls -ld "$dns_probe_bin" 2>/dev/null |
        awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}' || return 2
    "$dns_probe_bin" check-path "$1" </dev/null >/dev/null 2>&1
    case $? in 0) secondary_dns=0; return 0 ;; 1) secondary_dns=1; return 1 ;; esac
    return 2
}

# Xray's TUN can complete TCP locally before contacting the VLESS server.
# Require a real HTTP reply. If system DNS is unavailable, query the backup
# provider by IP through the same device. A captive-portal redirect is unknown.
secondary_probe() {
    secondary_rc=0
    secondary_dns=
    probe_reply=$(http_probe "$1" -w '%{http_code} %{time_namelookup}' "$SECONDARY_CHECK_URL") || secondary_rc=$?
    secondary_http=${probe_reply%% *}
    case "$secondary_http" in [0-9][0-9][0-9]) ;; *) secondary_http=unknown; return 2 ;; esac
    [ "$secondary_rc" != 0 ] || { [ "$secondary_http" = "$SECONDARY_CHECK_HTTP" ] && return 0; return 2; }
    [ "$secondary_http" = 000 ] || return 2
    case "$secondary_rc" in
        7|52|55|56) return 1 ;;
        28) if [ "$SECONDARY_CHECK_HTTP" = 200 ] || lookup_completed "$probe_reply"; then return 1; fi ;;
        6) [ "$SECONDARY_CHECK_HTTP" = 204 ] || return 2 ;;
        *) return 2 ;;
    esac
    secondary_dns=unknown
    secondary_dns_probe "$1"
}

supervise_start() {
    start_one "$1" || return 1
    : > "$ENGINE_RUN/v$1.restart-probe" || :
}

supervise_recovered() {
    if [ -e "$ENGINE_RUN/v$1.restart-probe" ]; then log "restart_recovered $2|probe=$3"; fi
    rm -f "$ENGINE_RUN/v$1.miss" "$ENGINE_RUN/v$1.fails" "$ENGINE_RUN/v$1.restart-probe"
}

step() { { printf 'step=%s\n' "$1" >&3; } 2>/dev/null || :; }

op_add() {
    desc=$1 file=$2 keep=${3:-}
    [ -f "$file" ] && [ ! -L "$file" ] || die vless_syntax 64
    TMPD=$(mktemp -d /tmp/vward-vless.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    links "$file" "$TMPD/links"; rc=$?
    case "$rc" in 0) ;; 2) die vless_syntax 64 ;; 3) die subscription_unavailable ;; 4) die subscription_expired ;; *) die vless_no_servers 64 ;; esac
    link=$(chosen "$file" "$TMPD/links")
    [ -n "$link" ] || die vless_no_servers 64
    idx=$(tr -d '\r' < "$file" | sed -n 's/^#server=\([0-9][0-9]*\)$/\1/p' | head -n 1)
    if [ -z "$desc" ]; then desc=$(parse "$link" | awk -F '\t' '$1 == "name" {print substr($0, 6); exit}' | tr -d '"\\' | cut -c1-64); fi
    [ -n "$desc" ] || desc=VLESS
    case "$desc" in *'"'*|*"$(printf '\134')"*) die invalid_description 64 ;; esac
    [ -x "$BIN" ] && [ "$(cat "$ENGINE_SHARE/version" 2>/dev/null)" = "$XRAY_VERSION" ] ||
        { step download; ( TMPD=; XL_LOCKED=0; trap cleanup EXIT; op_install ) >/dev/null; } || die engine_install_failed
    mkdir -p "$ENGINE_ETC" && chmod 0700 "$ENGINE_ETC" || die write_failed
    n=$(free_slot) || die engine_full
    k=$(free_opkgtun) || die no_free_tunnel
    name="OpkgTun$k"
    slot_operation_lock "$n" "$name" || die engine_busy 75
    (umask 077; config "$link" "$(adapter_of "$name")" "$ENGINE_ETC/v$n.json") || { rm -f "$ENGINE_ETC/v$n.json"; die vless_unsupported 64; }
    "$BIN" run -test -c "$ENGINE_ETC/v$n.json" >/dev/null 2>&1 || { rm -f "$ENGINE_ETC/v$n.json"; die conf_rejected; }
    host=$(parse "$link" | awk -F '\t' '$1 == "host" {print $2; exit}')
    port=$(parse "$link" | awk -F '\t' '$1 == "port" {print $2; exit}')
    undo() { stop_one "$n"; ndm "no interface $name" >/dev/null 2>&1; rm -f "$ENGINE_ETC/v$n.json" "$ENGINE_ETC/v$n.applied" "$ENGINE_RUN/v$n.err"; }
    # A private address no home network uses (the benchmarking range), one /30 a tunnel.
    step router
    for c in "interface $name" "interface $name description \"$desc\"" "interface $name ip address 198.18.$k.1 255.255.255.252" \
             "interface $name security-level public" "interface $name ip tcp adjust-mss pmtu" "interface $name up"; do
        ndm "$c" || { undo; die router_rejected; }
    done
    step program
    start_one "$n" || { undo; die engine_start_failed; }
    step handshake
    w=0 cw=$CONNECT_WAIT nohs=0
    [ "$keep" != keep ] || [ "$cw" -le 10 ] || cw=10
    until connected "$name"; do
        w=$((w + 5))
        [ -n "$(pid_of "$n")" ] || { undo; die tunnel_no_handshake; }
        if [ "$w" -gt "$cw" ]; then
            # «keep»: the owner chose to keep the tunnel though the server stayed silent.
            [ "$keep" = keep ] || { undo; die tunnel_no_handshake; }
            nohs=1; break
        fi
        sleep 2
    done
    step save
    save_applied "$n" "$(sha256_of "$ENGINE_ETC/v$n.json")" "$host:$port" "$(profile_name "$link")" || { undo; die write_failed; }
    ndm "system configuration save" || { undo; die config_save_failed; }
    printf '%s\t%s\t%s:%s\t%s\n' "$n" "$name" "$host" "$port" "$desc" >> "$TUNNELS"
    # Where the server came from (the subscription's address or the links) and which one it
# is: when it stops answering, failover moves the tunnel to another server of it.
    (umask 077; grep -v '^#server=' "$file" > "$ENGINE_ETC/v$n.src" && cp "$TMPD/links" "$ENGINE_ETC/v$n.links" &&
        echo "${idx:-1}" > "$ENGINE_ETC/v$n.idx") 2>/dev/null || rm -f "$ENGINE_ETC/v$n.src"
    remember_subscription "$n" "$ENGINE_ETC/v$n.src" "$TMPD/links" "$name" || :
    log "added $name slot=$n server=$host:$port"
    printf 'info.name=%s\n' "$name"
    [ "$nohs" = 0 ] || printf 'info.handshake=none\n'
    echo "result=changed"
}

op_remove() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    slot_operation_lock "$n" "$1" || die engine_busy 75
    stop_one "$n"
    ndm "no interface $1" && ndm "system configuration save" || die router_rejected
    rm -f "$ENGINE_ETC/v$n.json" "$ENGINE_ETC/v$n.off" "$ENGINE_RUN/v$n.err" "$ENGINE_ETC/v$n.src" "$ENGINE_ETC/v$n.links" \
        "$ENGINE_ETC/v$n.idx" "$ENGINE_ETC/v$n.applied" "$ENGINE_ETC/v$n.subscription" "$ENGINE_RUN/v$n.warned" "$ENGINE_ETC/v$n.countries" "$ENGINE_RUN/v$n.fails" "$ENGINE_RUN/v$n.failover.at"
    awk -F'\t' -v p="$1" '$2 != p' "$TUNNELS" > "$TUNNELS.new" && mv -f "$TUNNELS.new" "$TUNNELS"
    log "removed $1"
    echo "result=changed"
}

# stop_orphans: a program whose slot no tunnel has any more (a removal that did not stop
# it, seen on Viva 2026-10-04) holds an adapter and memory for nothing: it is stopped.
stop_orphans() {
    for so_p in $(xray_pids); do
        cmdline_has "$so_p" "$ENGINE_ETC/v" || continue
        so_c=$(tr '\000' '\n' 2>/dev/null < "${VWARD_PROC:-/proc}/$so_p/cmdline" | grep -F -- "$ENGINE_ETC/v" | head -n 1)
        so_k=${so_c##*/v}; so_k=${so_k%.json}
        case "$so_k" in ''|*[!0-9]*) continue ;; esac
        awk -F '\t' -v n="$so_k" '$1 == n {f = 1} END {exit !f}' "$TUNNELS" 2>/dev/null && continue
        kill "$so_p" 2>/dev/null && log "stopped the program of a removed tunnel (slot $so_k)"
    done
}

# link_up ADAPTER: 0 when the adapter is switched on, 1 when off, 2 when there is no such
# adapter (nothing to say).
link_up() {
    f=$(cat "${VWARD_SYSFS_NET:-/sys/class/net}/$1/flags" 2>/dev/null) || return 2
    [ -n "$f" ] || return 2
    [ $((f & 1)) = 1 ]
}

# A stopped program starts again. Keenetic switching the interface off and on again (the
# guard does when the server is silent) leaves Xray on an adapter that no longer carries
# anything (seen on Viva 2026-10-04: no page opened until Xray restarted): after an «off»
# seen here, or when no page opens through a switched-on adapter, Xray starts afresh.
op_supervise() {
    stop_orphans
    [ -s "$TUNNELS" ] && [ -x "$BIN" ] || { echo "result=unchanged"; return 0; }
    started=0
    while IFS="$(printf '\t')" read -r n name server desc; do
        case "$name" in OpkgTun[0-9]) ;; *) continue ;; esac
        [ ! -e "$ENGINE_ETC/v$n.off" ] || continue
        # A failover at work starts and stops the program itself.
        ! failover_busy "$n" || continue
        sup_pid=$(pid_of "$n")
        if [ -z "$sup_pid" ]; then
            restart_due "$n" "$name" || continue
            ( slot_operation_lock "$n" "$name" && [ ! -e "$ENGINE_ETC/v$n.off" ] && [ -z "$(pid_of "$n")" ] && supervise_start "$n" ) && started=$((started + 1)) && log "restart_attempted $name"
            continue
        fi
        sup_sha=$(sha256_of "$ENGINE_ETC/v$n.json" 2>/dev/null) || continue
        [ -n "$sup_sha" ] || continue
        adapter=$(adapter_of "$name")
        link_up "$adapter"
        case $? in
            1) : > "$ENGINE_RUN/v$n.down"; continue ;;
            2) continue ;;
        esac
        if recent "$n"; then rm -f "$ENGINE_RUN/v$n.down" "$ENGINE_RUN/v$n.miss"; continue; fi
        restart_reason=adapter_cycle
        if [ ! -e "$ENGINE_RUN/v$n.down" ]; then
            primary_result=0
            primary_probe "$adapter" || primary_result=$?
            if [ "$primary_result" = 0 ]; then
                supervise_recovered "$n" "$name" primary
                [ ! -e "$ENGINE_RUN/v$n.fallback-ok" ] || rm -f "$ENGINE_RUN/v$n.fallback-ok"
                continue
            fi
            # Not this module's decision (one decision, one agent): VWARD's tunnel for routes
            # under the tunnel guard (it restarts, changes the server, takes the reserve channel).
            if guard_owns "$name"; then rm -f "$ENGINE_RUN/v$n.miss" "$ENGINE_RUN/v$n.fails"; continue; fi
            if [ "$primary_result" = 2 ]; then
                # Redirect/local failure is neither a verified recovery nor a
                # confirmed outage. Preserve a previous HTTP failure and check
                # the independent address; an unknown cannot authorize restart.
                log "probe_primary_unverified $name|primary_rc=$primary_rc|primary_http=$primary_http"
            fi
            # No independently verified provider HTTP: discard queued recovery
            # authority, as before. Do not accumulate restart/failover evidence
            # while the WAN itself cannot be established.
            if ! wan_alive "$adapter"; then rm -f "$ENGINE_RUN/v$n.miss" "$ENGINE_RUN/v$n.fails"; continue; fi
            # Confirm a repeated primary failure against the other health-check address
            # on the same adapter before a restart or automatic server switch.
            if [ "$primary_result" = 1 ] && [ ! -e "$ENGINE_RUN/v$n.miss" ]; then
                : > "$ENGINE_RUN/v$n.miss"
                if [ ! -e "$ENGINE_RUN/v$n.fallback-ok" ]; then log "probe_primary_failed $name|primary_rc=$primary_rc"; fi
                continue
            fi
            secondary_result=0
            secondary_probe "$adapter" || secondary_result=$?
            secondary_details="primary_rc=$primary_rc|secondary_rc=$secondary_rc|secondary_http=$secondary_http"
            [ -z "$secondary_dns" ] || secondary_details="$secondary_details|secondary_dns=$secondary_dns"
            case "$secondary_result" in
                0)  fallback_event=probe_fallback_ok
                    [ -z "$secondary_dns" ] || fallback_event=probe_fallback_dns_ok
                    previous_fallback=
                    [ ! -r "$ENGINE_RUN/v$n.fallback-ok" ] || read -r previous_fallback < "$ENGINE_RUN/v$n.fallback-ok"
                    if [ "$previous_fallback" != "$fallback_event" ]; then
                        printf '%s\n' "$fallback_event" > "$ENGINE_RUN/v$n.fallback-ok"
                        log "$fallback_event $name|$secondary_details"
                    fi
                    # A numeric DNS reply proves only its own path. It must not
                    # erase the HTTP failure/restart evidence, or trigger a restart.
                    [ -n "$secondary_dns" ] || supervise_recovered "$n" "$name" secondary
                    continue ;;
                2)  log "probe_unverified $name|$secondary_details"
                    continue ;;
            esac
            rm -f "$ENGINE_RUN/v$n.fallback-ok"
            if [ "$primary_result" != 1 ]; then
                log "probe_unverified $name|$secondary_details|reason=primary_unverified"
                continue
            fi
            log "probe_failed $name|$secondary_details"
            # Tests of an already running tunnel are part of VPN recovery,
            # even when the components agent executes the restart itself.
            recovery_lib=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
            if ! { [ -r "$recovery_lib" ] && . "$recovery_lib" &&
                   vward_agent_acts network "restart-vless:$name" "Перезапустить $name после двух неудачных проверок"; }; then
                rm -f "$ENGINE_RUN/v$n.miss" "$ENGINE_RUN/v$n.fails"
                continue
            fi
            restart_reason=both_probes_failed
        fi
        rm -f "$ENGINE_RUN/v$n.miss"
        # The subscription ran out: no restart and no other server helps until it is renewed.
        if expired_wait "$n" "$name"; then continue; fi
        # Two restarts in a row did not bring the server back: another server of the same
        # subscription, in the background (it tries them one by one).
        fails=$(cat "$ENGINE_RUN/v$n.fails" 2>/dev/null); case "$fails" in ''|*[!0-9]*) fails=0 ;; esac
        if [ "$fails" -ge 2 ] && [ -s "$ENGINE_ETC/v$n.src" ] && failover_due "$n"; then
            rm -f "$ENGINE_RUN/v$n.fails"
            "${VWARD_VLESS_SELF:-$0}" failover "$name" </dev/null >/dev/null 2>&1 &
            log "$name: no answer after two restarts, looking for another server"
            continue
        fi
        restart_due "$n" "$name" || continue
        ( slot_operation_lock "$n" "$name" && [ ! -e "$ENGINE_ETC/v$n.off" ] &&
          [ "$(pid_of "$n")" = "$sup_pid" ] && [ "$(sha256_of "$ENGINE_ETC/v$n.json" 2>/dev/null)" = "$sup_sha" ] || exit 1
          echo $((fails + 1)) > "$ENGINE_RUN/v$n.fails"
          stop_one "$n"
          supervise_start "$n" ) && started=$((started + 1)) && log "restart_attempted $name on its adapter|reason=$restart_reason"
    done < "$TUNNELS"
    [ "$started" = 0 ] && echo "result=unchanged" || echo "result=changed"
}

# An incomplete profile does not authorize an automatic restart, even
# if it happened to fill in a WAN variable before reporting failure.
profile() {
    [ -z "${PROFILED:-}" ] || return 0
    PROFILED=1 PROFILE_VERIFIED=0
    pl=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
    if { [ -r "$pl" ] && . "$pl" && vward_profile_load; } >/dev/null 2>&1; then PROFILE_VERIFIED=1; fi
}

# guard_owns NAME: NAME is VWARD's tunnel for routes and the tunnel guard (network agent) is on.
guard_owns() {
    profile
    [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] && [ "$1" = "$VWARD_TUNNEL_INTERFACE" ] || return 1
    go_st=${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}
    [ ! -e "$go_st/vward.off" ] && [ ! -e "$go_st/tunnel-guard.disabled" ] &&
        [ ! -e "${VWARD_ETC:-/opt/etc/vward}/tunnel-guard.disabled" ]
}

# A known independent WAN is a prerequisite, never a fallback for
# the protected tunnel's own probe.
wan_alive() (
    profile
    [ "${PROFILE_VERIFIED:-0}" = 1 ] || return 2
    vward_valid_ifname "${VWARD_WAN_DEVICE:-}" 2>/dev/null &&
        [ "$VWARD_WAN_DEVICE" != "${1:-}" ] || return 2
    primary_probe "$VWARD_WAN_DEVICE" || {
        secondary_probe "$VWARD_WAN_DEVICE" && [ -z "$secondary_dns" ]
    }
)

# kick NAME: a restart unless the program has just been (re)started (the guard's own
# attempt when the server stops answering).
op_kick() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    ! recent "$n" || { echo "result=unchanged"; return 0; }
    ! failover_busy "$n" || { echo "result=unchanged"; return 0; }
    restart_due "$n" "$1" || { echo "result=unchanged"; return 0; }
    ( op_restart "$1" ) 3>&- >/dev/null && { echo "result=changed"; return 0; }
    [ -s "$ENGINE_ETC/v$n.src" ] && failover_due "$n" || die tunnel_no_handshake
    op_failover "$1"
}

# failover_busy SLOT: a failover is moving the tunnel right now (its lock, with a live pid).
failover_busy() {
    fp_dir="$ENGINE_RUN/v$1.failover"
    [ -d "$fp_dir" ] || return 1
    # An unacknowledged rollback is not an abandoned ordinary lock. Its
    # before image remains private until an explicit recovery resolves it.
    [ ! -e "$fp_dir/rollback.pending" ] || return 0
    fp=$(cat "$fp_dir/pid" 2>/dev/null)
    # mkdir precedes writing the pid. An incomplete lock is not authority
    # to delete another creator's directory. Serialize reaping a dead owner.
    case "$fp" in ''|*[!0-9]*) return 0 ;; esac
    ! kill -0 "$fp" 2>/dev/null && [ ! -d "/proc/$fp" ] || return 0
    mkdir "$fp_dir/reap" 2>/dev/null || return 0
    if [ -e "$fp_dir/rollback.pending" ] || [ "$(cat "$fp_dir/pid" 2>/dev/null)" != "$fp" ] ||
       kill -0 "$fp" 2>/dev/null || [ -d "/proc/$fp" ]; then
        rmdir "$fp_dir/reap" 2>/dev/null || :; return 0
    fi
    rm -f "$fp_dir/pid"
    rmdir "$fp_dir/reap" && rmdir "$fp_dir" 2>/dev/null || return 0
    return 1
}

# Last-tunnel lifecycle is a global admission gate, including Xray slot
# acquisition. Do not start/switch/stop another program over a durable intent.
vless_last_gate() {
    vl_profile=${VWARD_DEVICE_CONFIG:-/opt/etc/vward/device.conf}
    for vl_mark in first-tunnel.pending first-tunnel.paused; do
        [ ! -e "${vl_profile%/*}/$vl_mark" ] && [ ! -L "${vl_profile%/*}/$vl_mark" ] || return 1
    done
}
# Exact byte images, never a foreign or symlinked destination. All engine
# mutators of the slot use the same lock; the conditional comparison in
# replace_private is immediately before rename, not merely at plan time.
switch_matches() {
    [ -f "$1" ] && [ ! -L "$1" ] && [ -f "$2" ] && [ ! -L "$2" ] && cmp -s "$1" "$2"
}

slot_operation_lock() {
    [ "${3:-}" = last-vpn ] || vless_last_gate || return 1
    failover_busy "$1" && return 1
    mkdir -p "$ENGINE_RUN" && (umask 077; mkdir "$ENGINE_RUN/v$1.failover") 2>/dev/null || return 1
    switch_slot=$1 switch_name=$2
    trap switch_cleanup EXIT
    trap 'exit 130' HUP INT TERM
    printf '%s\n' "$$" > "$ENGINE_RUN/v$1.failover/pid" || die write_failed
    [ "${3:-}" = last-vpn ] || vless_last_gate || { switch_cleanup; return 1; }
}

switch_owns() {
    so_lock="$ENGINE_RUN/v$1.failover"
    [ -d "$so_lock" ] && [ ! -L "$so_lock" ] && [ -f "$so_lock/pid" ] && [ ! -L "$so_lock/pid" ] &&
        [ "$(cat "$so_lock/pid" 2>/dev/null)" = "$$" ]
}

switch_committed() {
    [ "${TS_COMMIT_READY:-0}" = 1 ] &&
        switch_matches "$ENGINE_ETC/v$1.json" "$TMPD/c.json" &&
        switch_matches "$ENGINE_ETC/v$1.applied" "$TMPD/commit.applied"
}

switch_cleanup() {
    trap '' HUP INT TERM
    sw_slot=${switch_slot:-$n}
    if ! switch_owns "$sw_slot"; then
        # No proven ownership, no writes or recursive deletion of a lock.
        TMPD=; cleanup; return
    fi
    if [ "${TS_TRIAL:-0}" = 1 ] && ! switch_committed "$sw_slot" && ! restore_server "$sw_slot"; then
        log "server $switch_name: interrupted switch could not restore the previous server; rollback held"
        # Do not let cleanup delete the original image, or allow the next
        # supervisor/selection to treat the unresolved operation as unlocked.
        TMPD=
        cleanup
        echo "error=rollback_failed"
        exit 1
    fi
    rm -f "${ENGINE_RUN:?}/v$sw_slot.failover/pid" "$ENGINE_RUN/v$sw_slot.failover/rollback.pending"
    rmdir "$ENGINE_RUN/v$sw_slot.failover" 2>/dev/null || :
    cleanup
}

# failover_due SLOT: no failover found nothing within the last 30 minutes (every server
# silent: the line, not the server; trying them all again each minute helps nobody).
failover_due() {
    fa=$(cat "$ENGINE_RUN/v$1.failover.at" 2>/dev/null)
    case "$fa" in ''|*[!0-9]*) return 0 ;; esac
    [ $(( $(date +%s) - fa )) -ge "${VWARD_VLESS_FAILOVER_PAUSE:-1800}" ]
}

# failover NAME: the tunnel's server does not answer; the other servers of its subscription
# (read again, or the copy kept when the address does not answer) are tried on the tunnel's
# own adapter, servers of the same country first (the flag at the start of the name), at
# most 8. The first that opens a page stays; none: the old server goes back.
# try_server SLOT NAME I [auto]: 0=verified and recorded, 1=unsuitable, 2=write failed.
# The caller restores the original config when a trial did not commit.
try_server() {
    ts_l=$(sed -n "${3}p" "$TMPD/links")
    [ -n "$ts_l" ] || return 1
    config "$ts_l" "$(adapter_of "$2")" "$TMPD/c.json" 2>/dev/null || return 1
    [ "${4:-}" != auto ] || ! cmp -s "$TMPD/c.json" "$TMPD/old.json" || return 1
    "$BIN" run -test -c "$TMPD/c.json" >/dev/null 2>&1 || return 1
    ts_live="$ENGINE_ETC/v$1.json"
    ts_before="$TMPD/old.json"
    [ ! -f "$TMPD/last.json" ] || ts_before="$TMPD/last.json"
    switch_owns "$1" && switch_matches "$ts_live" "$ts_before" || return 2
    # Record the private rollback location before any staged rename. A
    # TERM after rename, but before the next shell statement, is recoverable.
    printf '%s\n' "$TMPD" > "$ENGINE_RUN/v$1.failover/rollback.pending" || return 2
    TS_TRIAL=1 TS_STAGE=1 TS_COMMIT_READY=0
    replace_private "$TMPD/c.json" "$ts_live" "$ts_before" || return 2
    switch_matches "$ts_live" "$TMPD/c.json" || return 2
    cp "$TMPD/c.json" "$TMPD/last.json" || return 2
    TS_STAGE=0 TS_RESTARTED=1
    stop_one "$1"
    start_one "$1" || return 1
    ts_w=0 ts_ok=0
    while [ "$ts_w" -le "${VWARD_VLESS_FAILOVER_WAIT:-16}" ]; do
        connected "$2" && { ts_ok=1; break; }
        sleep 2
        ts_w=$((ts_w + 4))
    done
    [ "$ts_ok" = 1 ] || return 1
    TS_HOST=$(parse "$ts_l" | awk -F '\t' '$1 == "host" {print $2; exit}')
    TS_PORT=$(parse "$ts_l" | awk -F '\t' '$1 == "port" {print $2; exit}')
    ts_digest=$(sha256_of "$TMPD/c.json") || return 2
    ts_profile=$(profile_name "$ts_l") || return 2
    [ -n "$ts_digest" ] && [ -n "$TS_HOST:$TS_PORT" ] || return 2
    printf '%s\n' "$ts_digest" "$TS_HOST:$TS_PORT" "$ts_profile" > "$TMPD/commit.applied" || return 2
    TS_COMMIT_READY=1
    # The applied metadata is the commit marker. If TERM arrives after its
    # atomic rename, it must not roll the already committed config backward.
    save_applied "$1" "$ts_digest" "$TS_HOST:$TS_PORT" "$ts_profile" || switch_committed "$1" || return 2
    switch_committed "$1" || return 2
    TS_TRIAL=0 TS_STAGE=0 TS_COMMIT_READY=0
    # Keep the legacy fields for downgrade. New readers use the config and applied metadata.
    if ! { printf '%s\n' "$3" > "$TMPD/index" && replace_private "$TMPD/index" "$ENGINE_ETC/v$1.idx" &&
        awk -F '\t' -v OFS='\t' -v p="$2" -v s="$TS_HOST:$TS_PORT" '$2 == p {$3 = s} {print}' "$TUNNELS" > "$TUNNELS.new" &&
        mv -f "$TUNNELS.new" "$TUNNELS"; }; then
        log "$2: applied server saved, legacy registry update failed"
    fi
    rm -f "$ENGINE_RUN/v$1.fails" "$ENGINE_RUN/v$1.miss" "$ENGINE_RUN/v$1.failover.at"
    return 0
}

restore_server() {
    [ "${TS_TRIAL:-0}" = 1 ] || return 0
    switch_owns "$1" || return 1
    switch_committed "$1" && { TS_TRIAL=0; return 0; }
    rs_live="$ENGINE_ETC/v$1.json"
    if ! switch_matches "$rs_live" "$TMPD/old.json"; then
        rs_expected=
        if [ "${TS_STAGE:-0}" = 1 ] && switch_matches "$rs_live" "$TMPD/c.json"; then rs_expected="$TMPD/c.json"
        elif switch_matches "$rs_live" "$TMPD/last.json"; then rs_expected="$TMPD/last.json"; fi
        [ -n "$rs_expected" ] || return 1
        replace_private "$TMPD/old.json" "$rs_live" "$rs_expected" || return 1
        switch_matches "$rs_live" "$TMPD/old.json" || return 1
    fi
    # A failed/early stage which never touched the process must not restart
    # the working tunnel. A restarted slot requires a live identity ACK.
    if [ "${TS_RESTARTED:-0}" = 1 ]; then
        rs_prev=$(pid_of "$1")
        stop_one "$1"
        [ -z "$(pid_of "$1")" ] || return 1
        start_one "$1" || return 1
        rs_i=0
        while :; do
            rs_pid=$(pid_of "$1")
            [ -z "$rs_pid" ] || [ "$rs_pid" = "$rs_prev" ] || break
            rs_i=$((rs_i + 1)); [ "$rs_i" -lt 5 ] || return 1; sleep 1
        done
        switch_matches "$rs_live" "$TMPD/old.json" || return 1
    fi
    TS_TRIAL=0 TS_STAGE=0 TS_COMMIT_READY=0 TS_RESTARTED=0
}

# bell SEV TITLE TEXT NAME: a notification in the Panel's bell (the device profile's vward_note).
bell() {
    command -v vward_note >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    ! command -v vward_note >/dev/null 2>&1 || vward_note "$1" "$2" "$3" "t-$4"
}

# sub_state SLOT NAME RC: what the subscription said (RC of links). 4, it ran out: noted once
# ($ENGINE_RUN/vSLOT.expired), the servers kept stay; it answers with servers again: the
# note goes, the owner is told it works again. Other answers (no connection) change nothing.
sub_state() {
    case "$3" in
        4) [ -e "$ENGINE_RUN/v$1.expired" ] && return 0
           mkdir -p "$ENGINE_RUN" && : > "$ENGINE_RUN/v$1.expired"
           log "$2: the subscription ran out (the provider sends notes instead of servers), the servers kept stay"
           bell warn "Подписка VLESS истекла" \
               "Провайдер присылает вместо серверов заглушки («Subscription expired»). VWARD оставил прежний список серверов и не перезапускает туннель «{t}» впустую; продлите подписку у провайдера. VWARD проверяет её раз в 30 минут и вернёт туннель сам." "$2" ;;
        0) [ -e "$ENGINE_RUN/v$1.expired" ] || return 0
           rm -f "$ENGINE_RUN/v$1.expired" "$ENGINE_RUN/v$1.failover.at"
           log "$2: the subscription answers with servers again"
           bell ok "Подписка VLESS снова действует" "Провайдер снова присылает серверы: туннель «{t}» работает как обычно." "$2" ;;
    esac
}

# expired_wait SLOT NAME: the tunnel's subscription ran out: 0 while it still has (looked at again
# every 30 minutes; nothing restarts the tunnel meanwhile, no server helps), 1 when it was renewed.
expired_wait() {
    [ -e "$ENGINE_RUN/v$1.expired" ] || return 1
    [ -n "$(find "$ENGINE_RUN/v$1.expired" -mmin +"${VWARD_VLESS_EXPIRED_EVERY:-30}" 2>/dev/null)" ] || return 0
    ew_t=$(mktemp -d /tmp/vward-vless.XXXXXX 2>/dev/null) || return 0
    links "$ENGINE_ETC/v$1.src" "$ew_t/links"; ew_rc=$?
    case "$ew_rc" in 0|4) remember_subscription "$1" "$ENGINE_ETC/v$1.src" "$ew_t/links" "$2" || :;; esac
    case "$ew_rc" in
        0) cache_links "$1" "$ew_t/links" "$2" || { rm -rf "${ew_t:?}"; return 0; }
           rm -rf "${ew_t:?}"; sub_state "$1" "$2" 0; return 1 ;;
        *) : > "$ENGINE_RUN/v$1.expired"; rm -rf "${ew_t:?}"; return 0 ;;
    esac
}

# tunnel_links NAME: the tunnel's slot in $n and its subscription's servers in $TMPD/links (read
# again when its address answers, else the copy kept from the last time).
tunnel_links() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    [ -s "$ENGINE_ETC/v$n.src" ] || [ -s "$ENGINE_ETC/v$n.links" ] || die no_source 64
    TMPD=$(mktemp -d /tmp/vward-vless.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    tl_rc=1 tl_refresh_failed=0
    # The Panel's server list reads the copy made within 6 hours (TL_CACHED=1): the subscription is
    # fetched again only when older or asked for («Обновить»), not on every look - up to 30 s and a
    # write to the USB drive each time (owner 12.11.2026, the servers did not load in 20 s).
    if [ "${TL_PROBE:-0}" = 1 ]; then
        tl_rev=$(snapshot_links "$n" "$TMPD/links" 2>/dev/null) || die subscription_unavailable
        return 0
    fi
    if [ "${TL_CACHED:-0}" = 1 ] && [ -s "$ENGINE_ETC/v$n.links" ] && [ -n "$(find "$ENGINE_ETC/v$n.links" -mmin -360 2>/dev/null)" ]; then
        tl_rev=$(snapshot_links "$n" "$TMPD/links") && return 0
    fi
    [ ! -s "$ENGINE_ETC/v$n.src" ] || { links "$ENGINE_ETC/v$n.src" "$TMPD/links"; tl_rc=$?; }
    case "$tl_rc" in 0|4) remember_subscription "$n" "$ENGINE_ETC/v$n.src" "$TMPD/links" "$1" || die write_failed;; esac
    case "$tl_rc" in 0|4) : ;; *) tl_refresh_failed=1 ;; esac
    sub_state "$n" "$1" "$tl_rc"
    [ "$tl_rc" != 0 ] || cache_links "$n" "$TMPD/links" "$1" || die write_failed
    tl_rev=$(snapshot_links "$n" "$TMPD/links" 2>/dev/null) || die subscription_unavailable
}

# list NAME: the servers of the tunnel's subscription as the VPN apps show them: name (with the
# country flag), address, the time a TCP connection to it takes from the router (empty: it does
# not answer), and which one the tunnel uses now. Never the ids or the subscription's address.
op_list() {
    TL_PROBE=0; TL_CACHED=1; case "${2:-}" in fresh) TL_CACHED=0 ;; probe) TL_PROBE=1 ;; esac
    tunnel_links "$1"
    cur=0
    if [ ! -d "$ENGINE_RUN/v$n.failover" ]; then
        applied_facts "$n"
        cur=$(find_applied "$1" "$TMPD/links" "$TMPD/match") || cur=0
    fi
    brief "$TMPD/links" 0 | awk -F '\t' -v cur="$cur" -v count="$TMPD/available" '{n++} $1 <= 50 || $1 == cur {print} END {print n+0 > count}' > "$TMPD/brief"
    # One curl process, not sixteen loaders at once. All URLs came from brief's
    # host/port whitelist. One transfer per URL, separate sink; no cookies,
    # credentials, TLS, redirects or connection reuse across probe targets.
    awk -F '\t' '{host=$3; if(index(host,":")) host="[" host "]";
        print "url = \"http://" host ":" $4 "/\""; print "output = \"/dev/null\""}' "$TMPD/brief" > "$TMPD/batch"
    : > "$TMPD/times"
    if [ -s "$TMPD/batch" ]; then
        command -v vward_curl_strict >/dev/null 2>&1 ||
            { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
        batch_rc=125
        if command -v vward_curl_strict >/dev/null 2>&1; then
            batch_rc=0
            VWARD_TLS_BROKEN_FLAG="${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}.list.broken" vward_curl_strict "$CURL" 0 \
                --disable --parallel --parallel-max 16 --silent --globoff --noproxy '*' --http1.0 -H 'Connection: close' \
                --connect-timeout 2 --max-time 2 --write-out '%{urlnum} %{exitcode} %{time_connect}\n' \
                --config "$TMPD/batch" </dev/null > "$TMPD/times" 2>/dev/null || batch_rc=$?
        fi
        # A partial write from a local error is not remote timing evidence.
        [ "$batch_rc" -lt 125 ] || : > "$TMPD/times"
    fi
    if [ "$cur" != 0 ] && { [ -d "$ENGINE_RUN/v$n.failover" ] || [ "$(sha256_of "$AP_CONF" 2>/dev/null)" != "$AP_SHA" ]; }; then
        cur=0
    fi
    # --parallel completes out of order. urlnum indexes the submitted batch,
    # NOT the possibly sparse server numbers in the original subscription.
    LC_ALL=C awk -v cur="$cur" 'FILENAME==ARGV[1] {
        if(NF==3 && $1~/^[0-9]+$/ && $2~/^[0-9]+$/ && $3~/^[0-9]+([.][0-9]+)?$/){
            j=$1+1; seen[j]++; rc[j]=$2; tm[j]=$3
        } next
    } {n++; split($0,s,"\t"); why="unknown"; ms="";
        if(seen[n]==1) {
            if(tm[n]>0 && (rc[n]==0 || rc[n]==1 || rc[n]==28 || rc[n]==52 || rc[n]==55 || rc[n]==56 || rc[n]==63)) {ms=sprintf("%.0f",tm[n]*1000); why=""}
            else if(rc[n]==6)why="dns"; else if(rc[n]==7)why="refused"; else if(rc[n]==28)why="timeout"
        }
        printf "info.server.%s=%s|%s|%s|%s|%s|%s\n",s[1],s[2],s[3],s[4],ms,(s[1]==cur?1:0),why
    }' "$TMPD/times" "$TMPD/brief"
    i=$(awk -F '\t' 'END {print $1+0}' "$TMPD/brief")
    printf 'info.available=%s\n' "$(cat "$TMPD/available")"
    [ "$tl_refresh_failed" = 0 ] || echo info.subscription_stale=1
    public_subscription "$n"
    co_cross=$(countries_get "$n" cross)
    printf 'info.current=%s\ninfo.revision=%s\ninfo.servers=%s\ninfo.countries.off=%s\ninfo.countries.cross=%s\n' "$cur" "$tl_rev" "$i" "$(countries_get "$n" off)" "${co_cross:-0}"
    echo "result=checked"
}

# select NAME I: the tunnel moves to server I of its subscription when a page opens through it;
# otherwise it stays on its server.
op_select() {
    case "$2" in ''|*[!0-9]*) die invalid_value 64 ;; esac
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    slot_operation_lock "$n" "$1" || die engine_busy 75
    TMPD=$(mktemp -d /tmp/vward-vless.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    sel_rev=$(snapshot_links "$n" "$TMPD/links" 2>/dev/null) || die subscription_unavailable
    [ -z "${3:-}" ] || [ "$3" = "$sel_rev" ] || die server_list_changed
    [ "$2" -ge 1 ] && [ -n "$(sed -n "${2}p" "$TMPD/links")" ] || die invalid_value 64
    applied_facts "$n"
    cur=$(find_applied "$1" "$TMPD/links" "$TMPD/match") || cur=unknown
    cp "$ENGINE_ETC/v$n.json" "$TMPD/old.json" || die write_failed
    TS_TRIAL=0
    if try_server "$n" "$1" "$2"; then
        log "server $1: server $cur -> server $2 $TS_HOST:$TS_PORT (chosen in the Panel)"
        printf 'info.server=%s\ninfo.host=%s:%s\n' "$2" "$TS_HOST" "$TS_PORT"
        echo "result=changed"
        return 0
    else sel_rc=$?; fi
    restore_server "$n" || die rollback_failed
    [ "$sel_rc" != 2 ] || die write_failed
    log "server $1: server $2 did not answer, server $cur kept"
    die server_unreachable
}

# Countries of a tunnel's servers (fix.28.2): the owner switches countries off and decides whether
# a failover may move to another country. $ENGINE_ETC/vSLOT.countries: «off=DE NL» (two-letter
# codes from the flag at the start of a server's name; «--» for servers without a flag) and
# «cross=0|1» (0 by default: stay in the applied server's country).
# cc NAME: the country code of a server's name.
cc() {
    printf '%s' "$1" | LC_ALL=C od -An -tu1 -N8 | awk '{for (i = 1; i <= NF; i++) b[i] = $i}
        END {if (b[1] == 240 && b[2] == 159 && b[3] == 135 && b[4] >= 166 && b[4] <= 191 && b[5] == 240 && b[6] == 159 && b[7] == 135 && b[8] >= 166 && b[8] <= 191)
                 printf "%c%c\n", b[4] - 101, b[8] - 101; else print "--"}'
}
countries_get() { sed -n "s/^$2=//p" "$ENGINE_ETC/v$1.countries" 2>/dev/null | tail -n 1; }

# countries NAME [CODE 0|1 | cross 0|1]: the settings, or one change.
op_countries() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    if [ -n "${2:-}" ]; then
        case "$3" in 0|1) ;; *) die invalid_value 64 ;; esac
        co_off=$(countries_get "$n" off) co_cross=$(countries_get "$n" cross)
        case "$2" in
            cross) co_cross=$3 ;;
            --|[A-Z][A-Z])
                co_off=$(printf '%s\n' $co_off | grep -vx -- "$2" | tr '\n' ' ')
                [ "$3" = 1 ] || co_off="$co_off $2" ;;
            *) die invalid_value 64 ;;
        esac
        co_off=$(printf '%s\n' $co_off | grep -E '^(--|[A-Z][A-Z])$' | sort -u | tr '\n' ' ' | sed 's/ $//')
        (umask 077; printf 'off=%s\ncross=%s\n' "$co_off" "${co_cross:-0}" > "$ENGINE_ETC/v$n.countries") || die write_failed
        log "countries $1: off=${co_off:-none} cross=${co_cross:-0}"
    fi
    co_cross=$(countries_get "$n" cross)
    printf 'info.countries.off=%s\ninfo.countries.cross=%s\n' "$(countries_get "$n" off)" "${co_cross:-0}"
    # Not «result=${2:+changed}${2:-checked}»: with a change that printed «result=changedcross»,
    # the Panel took it for a failure (engine_failed, Viva 2026-10-19, fix.33.1).
    if [ -n "${2:-}" ]; then echo "result=changed"; else echo "result=checked"; fi
}

op_failover() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    [ -s "$ENGINE_ETC/v$n.src" ] || { echo "info.failover=no_source"; echo "result=unchanged"; return 0; }
    slot_operation_lock "$n" "$1" || { echo "result=unchanged"; return 0; }
    TMPD=$(mktemp -d /tmp/vward-vless.XXXXXX 2>/dev/null) || die temporary_file_unavailable
    links "$ENGINE_ETC/v$n.src" "$TMPD/links"; fo_rc=$?
    # The optional display metadata must never stop recovery of a working VPN.
    case "$fo_rc" in 0|4) remember_subscription "$n" "$ENGINE_ETC/v$n.src" "$TMPD/links" "$1" || log "subscription metadata unavailable during failover";; esac
    sub_state "$n" "$1" "$fo_rc"
    if [ "$fo_rc" = 4 ]; then
        # Every server refuses an expired subscription: none is tried, the tunnel stays as it is.
        date +%s > "$ENGINE_RUN/v$n.failover.at"
        echo "info.failover=expired"
        echo "result=unchanged"
        return 0
    fi
    if [ "$fo_rc" = 0 ]; then cache_links "$n" "$TMPD/links" "$1" || die write_failed
    else cp "$ENGINE_ETC/v$n.links" "$TMPD/links" 2>/dev/null || die subscription_unavailable; fi
    applied_facts "$n"
    cur=$(find_applied "$1" "$TMPD/links" "$TMPD/match") || cur=unknown
    if [ "$AP_KNOWN" = 0 ] && [ "$cur" != unknown ]; then
        AP_NAME=$(profile_name "$(sed -n "${cur}p" "$TMPD/links")")
        AP_KNOWN=1
    fi
    # Countries switched off are never tried; without «cross» (off by default, owner 13.11.2026) only
    # the same country. An identified server without a flag can use any enabled country.
    fo_off=" $(countries_get "$n" off) " fo_cross=$(countries_get "$n" cross)
    if [ "$AP_KNOWN" = 0 ] && [ "${fo_cross:-0}" = 0 ]; then
        date +%s > "$ENGINE_RUN/v$n.failover.at"
        log "failover $1: applied server country could not be verified, current server kept"
        printf 'info.failover=country_unknown\nresult=unchanged\n'
        return 0
    fi
    fo_country=$(cc "$AP_NAME")
    brief "$TMPD/links" 0 country | awk -F '\t' -v cur="$cur" -v country="$fo_country" \
        -v cross="${fo_cross:-0}" -v off="$fo_off" -v max="${VWARD_VLESS_FAILOVER_MAX:-8}" '
        $1 != cur && !index(off, " " $5 " ") {
            if (country != "--" && $5 == country) {if (ns < max) same[++ns] = $1}
            else if ((country == "--" || cross != 0) && no < max) other[++no] = $1
        }
        END {
            for (i = 1; i <= ns && i <= max; i++) print same[i]
            for (i = 1; i <= no && ns+i <= max; i++) print other[i]
        }' > "$TMPD/try"
    cp "$ENGINE_ETC/v$n.json" "$TMPD/old.json" || die write_failed
    TS_TRIAL=0
    while IFS= read -r i; do
        try_server "$n" "$1" "$i" auto
        case "$?" in
            0) ;;
            2) restore_server "$n" || die rollback_failed; die write_failed ;;
            *) continue ;;
        esac
        log "failover $1: server $cur did not answer, now server $i $TS_HOST:$TS_PORT"
        printf 'info.server=%s\ninfo.host=%s:%s\n' "$i" "$TS_HOST" "$TS_PORT"
        echo "result=changed"
        return 0
    done < "$TMPD/try"
    restore_server "$n" || die rollback_failed
    date +%s > "$ENGINE_RUN/v$n.failover.at"
    log "failover $1: no other server of the subscription answers, server $cur kept"
    echo "info.failover=none"
    echo "result=unchanged"
}

op_restart() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    slot_operation_lock "$n" "$1" || die engine_busy 75
    stop_one "$n"
    step program
    start_one "$n" || die engine_start_failed
    step handshake
    w=0
    until connected "$1"; do
        w=$((w + 5))
        [ "$w" -le "$CONNECT_WAIT" ] || die tunnel_no_handshake
        sleep 2
    done
    log "restarted $1 by request"
    echo "result=changed"
}

# start NAME: the program (re)started without waiting for the server - the Panel's switch
# (Keenetic switches a tunnel at once; the answer of the server shows in the tunnel's status).
op_start() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    slot_operation_lock "$n" "$1" || die engine_busy 75
    stop_one "$n"
    start_one "$n" || die engine_start_failed
    # A successful fork only means an attempt. Do not tell the Panel that the
    # program started if it immediately exited (including a SIGSEGV).
    sleep 1
    [ -n "$(pid_of "$n")" ] || die engine_start_failed
    log "started $1 by request"
    echo "result=changed"
}

op_stop() {
    [ -f "$TUNNELS" ] || { echo "result=unchanged"; return 0; }
    while IFS="$(printf '\t')" read -r n name server desc; do
        ( slot_operation_lock "$n" "$name" || die engine_busy 75; stop_one "$n" ) || return $?
    done < "$TUNNELS"
    echo "result=changed"
}

# status: plain facts for the Panel, never the ids.
op_status() {
    printf 'info.installed=%s\n' "$([ -x "$BIN" ] && echo 1 || echo 0)"
    printf 'info.version=%s\n' "$(cat "$ENGINE_SHARE/version" 2>/dev/null)"
    printf 'info.arch=%s\n' "$(engine_arch 2>/dev/null)"
    [ -f "$TUNNELS" ] && while IFS="$(printf '\t')" read -r n name server desc; do
        p=$(pid_of "$n") || :
        rss=; [ -z "$p" ] || rss=$(awk '/^VmRSS:/ {print $2}' "/proc/$p/status" 2>/dev/null)
        sname=
        if [ ! -d "$ENGINE_RUN/v$n.failover" ]; then
            applied_facts "$n"
            if [ "$AP_KNOWN" = 1 ]; then sname=$AP_NAME
            elif [ -r "$ENGINE_ETC/v$n.links" ]; then
                sname=$(
                    TMPD=$(mktemp -d /tmp/vward-vless.XXXXXX) || exit 1
                    trap cleanup EXIT
                    cp "$ENGINE_ETC/v$n.links" "$TMPD/links" || exit 1
                    ci=$(find_applied "$name" "$TMPD/links" "$TMPD/match") || exit 1
                    profile_name "$(sed -n "${ci}p" "$TMPD/links")"
                )
            fi
            [ -d "$ENGINE_RUN/v$n.failover" ] && sname= ||
                server=${AP_ENDPOINT:-$server}
        fi
        printf 'tunnel=%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$name" "$([ -n "$p" ] && echo 1 || echo 0)" "$rss" "$server" "$desc" "$([ -e "$ENGINE_ETC/v$n.off" ] && echo 1 || echo 0)" "$sname"
    done < "$TUNNELS"
    echo "result=status"
}

# An earlier VWARD-created OpkgTun is not foreign merely because it lacks the
# native-first-WireGuard receipt. Explicit one-shot adoption preview checks the
# old registry, native running/saved identity and exact live Xray owner.
# This is intentionally not a pause/delete authority. A matching auto reject
# line documents desired policy; it cannot establish terminal packet coverage
# for cached IPs, alternate policy tables, shared IPs or foreign client DNS.
op_adoption_preview() (
    ap_name=$1
    case "$ap_name" in OpkgTun[0-9]) ;; *) die adoption_unverified 75 ;; esac
    [ -d "$ENGINE_ETC" ] && [ ! -L "$ENGINE_ETC" ] && [ -O "$ENGINE_ETC" ] || die adoption_unverified 75
    case "$(LC_ALL=C ls -ld "$ENGINE_ETC" | cut -c1-10)" in drwx------) ;; *) die adoption_unverified 75 ;; esac
    [ -f "$TUNNELS" ] && [ ! -L "$TUNNELS" ] && [ -O "$TUNNELS" ] || die adoption_unverified 75
    ap_slot=$(awk -F '\t' -v n="$ap_name" '
        NF<4 || $1!~/^[0-4]$/ || $2!~/^OpkgTun[0-9]$/ || seen[$1]++ || name[$2]++ {bad=1}
        $2==n {m++; slot=$1} END{if(!bad&&m==1&&NR==1)print slot;else exit 1}' "$TUNNELS") || die adoption_unverified 75
    ap_cfg=$ENGINE_ETC/v$ap_slot.json
    ap_applied=$ENGINE_ETC/v$ap_slot.applied
    ap_pidfile=$ENGINE_RUN/v$ap_slot.pid
    for ap_file in "$ap_cfg" "$ap_applied" "$ap_pidfile" "$BIN"; do
        [ -f "$ap_file" ] && [ ! -L "$ap_file" ] && [ -O "$ap_file" ] || die adoption_unverified 75
    done
    [ -x "$BIN" ] && [ ! -e "$ENGINE_ETC/v$ap_slot.off" ] && [ ! -L "$ENGINE_ETC/v$ap_slot.off" ] &&
      [ ! -e "$ENGINE_RUN/v$ap_slot.failover" ] && [ ! -L "$ENGINE_RUN/v$ap_slot.failover" ] || die adoption_unverified 75
    [ "$(wc -c < "$TUNNELS")" -lt 4096 ] && [ "$(wc -c < "$ap_cfg")" -lt 65536 ] &&
      [ "$(wc -c < "$ap_applied")" -lt 4096 ] && [ "$(wc -c < "$ap_pidfile")" -lt 32 ] || die adoption_unverified 75
    ap_registry_sha=$(sha256_of "$TUNNELS") && ap_applied_sha=$(sha256_of "$ap_applied") &&
      ap_sha=$(sha256_of "$ap_cfg") || die adoption_unverified 75
    [ "$(sed -n '1p' "$ap_applied")" = "$ap_sha" ] &&
      [ "$(wc -l < "$ap_applied")" = 3 ] || die adoption_unverified 75
    ap_dev=$(adapter_of "$ap_name")
    "$JQ" -e --arg d "$ap_dev" '
       (.inbounds|type=="array" and length==1 and (.[0]|.tag=="tun" and .protocol=="tun" and .settings.name==$d)) and
       (.outbounds|type=="array" and ([.[]|select(.tag=="vless" and (.protocol=="vless" or .protocol=="trojan"))]|length)==1)' "$ap_cfg" >/dev/null 2>&1 || die adoption_unverified 75
    ap_pid=$(cat "$ap_pidfile")
    case "$ap_pid" in ''|*[!0-9]*) die adoption_unverified 75 ;; esac
    ap_proc=${VWARD_PROC:-/proc}
    ap_live() {
        [ "$(readlink "$ap_proc/$ap_pid/exe" 2>/dev/null)" = "$BIN" ] &&
          [ "$(cat "$ap_proc/$ap_pid/comm" 2>/dev/null)" = xray ] &&
          tr '\000' '\n' < "$ap_proc/$ap_pid/cmdline" 2>/dev/null | awk -v b="$BIN" -v c="$ap_cfg" '
            NR==1&&$0==b{a=1} NR==2&&$0=="run"{b1=1} NR==3&&$0=="-c"{c1=1} NR==4&&$0==c{d=1}
            END{exit !(NR==4&&a&&b1&&c1&&d)}' || return 1
        # Exact slot cannot have a second Xray owner.
        for ap_other in "$ap_proc"/[0-9]*; do
            [ "${ap_other##*/}" != "$ap_pid" ] || continue
            [ "$(cat "$ap_other/comm" 2>/dev/null)" = xray ] || continue
            # A second Xray could own another queue of this adapter or
            # change scope; without its identity this is not a sole owner.
            ap_other_stat=$(cat "$ap_other/stat" 2>/dev/null) || return 1
            ap_other_stat=${ap_other_stat##*) }; case "$ap_other_stat" in Z*|X*) continue ;; esac
            return 1
        done
        ap_stat=$(cat "$ap_proc/$ap_pid/stat") || return 1
        ap_stat=${ap_stat##*) }; set -- $ap_stat
        case "$1" in Z|X|'') return 1 ;; esac
        [ "$#" -ge 20 ] || return 1
        eval 'ap_start=${20}'
        case "$ap_start" in ''|*[!0-9]*) return 1 ;; esac
        printf '%s\n' "$ap_start"
    }
    ap_start=$(ap_live) || die adoption_unverified 75
    [ -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || die adoption_unverified 75
    . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"
    umask 077
    ap_tmp=$(mktemp -d "${TMPDIR:-/tmp}/vward-adoption.XXXXXX") || die adoption_unverified 75
    trap 'rm -rf "$ap_tmp"' EXIT
    vward_setup_native_read 'show running-config' "$ap_tmp/r" frame &&
      vward_setup_native_read 'more flash:startup-config' "$ap_tmp/s" frame &&
      vward_setup_native_read 'show running-config' "$ap_tmp/r2" frame &&
      cmp -s "$ap_tmp/r" "$ap_tmp/s" && cmp -s "$ap_tmp/r" "$ap_tmp/r2" || die adoption_native_unverified 75
    ap_k=${ap_name#OpkgTun}
    ap_route=$(awk -v n="$ap_name" -v a="198.18.$ap_k.1" '
        /^interface /{ctx=0; if($2==n&&NF==2){ctx=1; found++} next}
        /^dns-proxy$/{ctx=2;next} /^!$/{ctx=0;next} /^[^ \t]/{ctx=0}
        ctx==1 && $1=="ip" && $2=="address" && $3==a && $4=="255.255.255.252" && NF==4{addr++}
        ctx==1 && $1=="security-level" && $2=="public" && NF==2{public++}
        ctx==1 && $1=="shutdown"{down++}
        ctx==2 && $1=="route" && $2=="object-group" && $4==n {
            routes++; if(NF==6&&$5=="auto"&&$6=="reject") exclusive++; else ordinary++; next}
        ctx!=1 && NF{for(i=1;i<=NF;i++)if($i==n)unknown++}
        END{if(found!=1||addr!=1||public!=1||down)exit 1;
             printf "%d %d %d %d\n",routes,exclusive,ordinary,unknown}' "$ap_tmp/r") || die adoption_native_unverified 75
    ap_rc=$(vward_rci_get "show/interface?name=$ap_name" 4) || die adoption_native_unverified 75
    printf '%s' "$ap_rc" | "$JQ" -es --arg n "$ap_name" '
       length==1 and (.[0]|.id==$n and (.type|ascii_downcase)=="opkgtun" and .state=="up" and .["security-level"]=="public")' >/dev/null 2>&1 || die adoption_native_unverified 75
    ap_map=$(vward_rci_get "show/interface/system-name?name=$ap_name" 3) || die adoption_native_unverified 75
    printf '%s' "$ap_map" | "$JQ" -es --arg d "$ap_dev" 'length==1 and (.[0]|(if type=="object" then .["system-name"] else . end)==$d)' >/dev/null 2>&1 || die adoption_native_unverified 75
    [ -r "${VWARD_SYSFS_NET:-/sys/class/net}/$ap_dev/uevent" ] &&
      [ "$(ap_live)" = "$ap_start" ] && [ "$(sha256_of "$ap_cfg")" = "$ap_sha" ] &&
      [ "$(sha256_of "$TUNNELS")" = "$ap_registry_sha" ] && [ "$(sha256_of "$ap_applied")" = "$ap_applied_sha" ] &&
      [ "$(cat "$ap_pidfile")" = "$ap_pid" ] &&
      [ ! -e "$ENGINE_RUN/v$ap_slot.failover" ] && [ ! -L "$ENGINE_RUN/v$ap_slot.failover" ] || die adoption_unverified 75
    # Revision is bound to the exact active process lifetime, native saved
    # bytes and private ownership records; the raw data is never emitted.
    ap_native_sha=$(sha256_of "$ap_tmp/r") || die adoption_unverified 75
    ap_revision=$(printf '%s\n' "$ap_name" "$ap_slot" "$ap_pid:$ap_start" "$ap_registry_sha" "$ap_applied_sha" "$ap_sha" "$ap_native_sha" | sha256sum | cut -d' ' -f1)
    [ "${#ap_revision}" = 64 ] || die adoption_unverified 75
    set -- $ap_route
    # Deliberately never emit the current config, endpoint, key or process argv.
    printf 'info.ownership=registry-native-process-matched\ninfo.revision=%s\ninfo.slot=%s\ninfo.owner=%s\ninfo.registry_sha=%s\ninfo.config_sha=%s\ninfo.applied_sha=%s\ninfo.native_sha=%s\ninfo.groups=%s\ninfo.exclusive=%s\ninfo.nonexclusive=%s\ninfo.other_dependencies=%s\ninfo.terminal_packet_coverage=unverified\ninfo.pause_or_delete=hold\nresult=adoption_preview\n' \
      "$ap_revision" "$ap_slot" "$ap_pid:$ap_start" "$ap_registry_sha" "$ap_sha" "$ap_applied_sha" "$ap_native_sha" "$1" "$2" "$3" "$4"
)

# Private transaction primitives called only with the console's durable global
# gate. No caller-supplied path, no broad stop_one (which could kill a stale PID).
adoption_private_dirs() {
    for av_parent in "$ENGINE_ETC" "$ENGINE_RUN" "$ENGINE_SHARE"; do
        [ -d "$av_parent" ] && [ ! -L "$av_parent" ] && [ -O "$av_parent" ] || return 1
    done
    [ "$(LC_ALL=C ls -ld "$ENGINE_ETC" | cut -c1-10)" = drwx------ ]
}
adoption_journal() {
    adoption_private_dirs || return 1
    av_dir=${VWARD_DEVICE_CONFIG:-/opt/etc/vward/device.conf}
    case "${3:-pending}" in pending|paused) av_dir=${av_dir%/*}/first-tunnel.${3:-pending} ;; *) return 1 ;; esac
    [ -d "$av_dir" ] && [ ! -L "$av_dir" ] && [ -O "$av_dir" ] || return 1
    for av_f in kind operation last-delete token vless-owner vless-slot vless-registry.sha vless-config.sha vless-applied.sha; do
        [ -f "$av_dir/$av_f" ] && [ ! -L "$av_dir/$av_f" ] && [ -O "$av_dir/$av_f" ] || return 1
    done
    [ "$(cat "$av_dir/kind")" = vless ] && [ "$(cat "$av_dir/last-delete")" = "$1" ] &&
      [ "$(cat "$av_dir/token")" = "$2" ] && [ "${#2}" = 64 ] || return 1
    case "$2" in *[!0-9a-f]*) return 1 ;; esac
    av_slot=$(cat "$av_dir/vless-slot")
    case "$av_slot" in [0-4]) ;; *) return 1 ;; esac
    av_cfg=$ENGINE_ETC/v$av_slot.json; av_applied=$ENGINE_ETC/v$av_slot.applied
    av_off=$ENGINE_ETC/v$av_slot.off; av_token=$2
    for av_f in "$TUNNELS" "$av_cfg" "$av_applied" "$BIN"; do
        [ -f "$av_f" ] && [ ! -L "$av_f" ] && [ -O "$av_f" ] || return 1
    done
    [ "$(sha256_of "$TUNNELS")" = "$(cat "$av_dir/vless-registry.sha")" ] &&
      [ "$(sha256_of "$av_cfg")" = "$(cat "$av_dir/vless-config.sha")" ] &&
      [ "$(sha256_of "$av_applied")" = "$(cat "$av_dir/vless-applied.sha")" ] &&
      [ "$(awk -F '\t' -v n="$1" 'NR==1&&$2==n{print $1} END{if(NR!=1)exit 1}' "$TUNNELS")" = "$av_slot" ] || return 1
}
adoption_slot_owner() (
    av_found=0
    for av_proc in "${VWARD_PROC:-/proc}"/[0-9]*; do
        [ "$(cat "$av_proc/comm" 2>/dev/null)" = xray ] || continue
        av_stat=$(cat "$av_proc/stat") || return 1
        av_stat=${av_stat##*) }; case "$av_stat" in Z*|X*) continue ;; esac
        tr '\000' '\n' < "$av_proc/cmdline" 2>/dev/null | awk -v c="$av_cfg" '$0==c{yes=1} END{exit !yes}' || return 1
        [ "$(readlink "$av_proc/exe" 2>/dev/null)" = "$BIN" ] &&
           tr '\000' '\n' < "$av_proc/cmdline" 2>/dev/null | awk -v b="$BIN" -v c="$av_cfg" '
            NR==1&&$0==b{a=1} NR==2&&$0=="run"{b1=1} NR==3&&$0=="-c"{c1=1} NR==4&&$0==c{d=1}
            END{exit !(NR==4&&a&&b1&&c1&&d)}' || return 1
        av_stat=$(cat "$av_proc/stat") || return 1
        av_stat=${av_stat##*) }; set -- $av_stat
        [ "$#" -ge 20 ] || return 1
        case "$1" in Z|X|'') continue ;; esac
        eval 'av_start=${20}'; case "$av_start" in ''|*[!0-9]*) return 1 ;; esac
        av_found=$((av_found+1)); [ "$av_found" = 1 ] || return 1
        av_seen=${av_proc##*/}:$av_start
    done
    printf '%s\n' "${av_seen:-absent}"
)
op_adoption_hold() {
    adoption_journal "$1" "$2" && [ "$(cat "$av_dir/operation")" = vless-pause ] || die adoption_unverified 75
    slot_operation_lock "$av_slot" "$1" last-vpn || die engine_busy 75
    adoption_journal "$1" "$2" || die adoption_unverified 75
    av_owner=$(adoption_slot_owner) || die adoption_unverified 75
    if [ -e "$av_off" ] || [ -L "$av_off" ]; then
        [ -f "$av_off" ] && [ ! -L "$av_off" ] && [ -O "$av_off" ] &&
          [ "$(cat "$av_off")" = "$av_token" ] || die adoption_unverified 75
    else
        [ "$av_owner" = "$(cat "$av_dir/vless-owner")" ] || die adoption_unverified 75
        # Persist intent before TERM. Supervisors and future old processes may
        # never restart this slot behind the explicit owner's pause.
        (umask 077; set -C; printf '%s\n' "$av_token" > "$av_off") && sync || die write_failed
    fi
    if [ "$av_owner" != absent ]; then
        [ "$av_owner" = "$(cat "$av_dir/vless-owner")" ] && [ "$(adoption_slot_owner)" = "$av_owner" ] || die adoption_unverified 75
        kill -TERM "${av_owner%%:*}" 2>/dev/null || die adoption_unverified 75
        av_tries=0
        while [ "$av_tries" -lt 6 ]; do
            [ "$(adoption_slot_owner)" != absent ] || break
            sleep 1; av_tries=$((av_tries+1))
        done
    fi
    [ "$(adoption_slot_owner)" = absent ] && sync || die adoption_unverified 75
    echo result=changed
}
op_adoption_resume() {
    adoption_journal "$1" "$2" && [ "$(cat "$av_dir/operation")" = vless-resume ] || die adoption_unverified 75
    slot_operation_lock "$av_slot" "$1" last-vpn || die engine_busy 75
    adoption_journal "$1" "$2" || die adoption_unverified 75
    av_owner=$(adoption_slot_owner) || die adoption_unverified 75
    if [ -e "$av_off" ] || [ -L "$av_off" ]; then
        [ -f "$av_off" ] && [ ! -L "$av_off" ] && [ -O "$av_off" ] &&
          [ "$(cat "$av_off")" = "$av_token" ] && [ "$av_owner" = absent ] || die adoption_unverified 75
        rm -f "$av_off" && sync || die write_failed
    fi
    # Gate + slot lock remain held. If reboot interrupted after removing off,
    # retry can start the one exact slot, never switch to a different profile.
    if [ "$av_owner" = absent ]; then start_one "$av_slot" || die engine_start_failed; fi
    av_tries=0
    until primary_probe "$(adapter_of "$1")"; do
        av_seen=$(adoption_slot_owner) && [ "$av_seen" != absent ] || die engine_start_failed
        [ "$av_tries" -lt 5 ] || die tunnel_no_handshake
        sleep 2; av_tries=$((av_tries+1))
    done
    av_seen=$(adoption_slot_owner) && [ "$av_seen" != absent ] || die engine_start_failed
    echo result=changed
}
op_adoption_observed() {
    adoption_journal "$1" "$2" paused && [ "$(cat "$av_dir/operation")" = vless-pause ] &&
      [ -f "$av_off" ] && [ ! -L "$av_off" ] && [ -O "$av_off" ] && [ "$(cat "$av_off")" = "$av_token" ] &&
      [ "$(adoption_slot_owner)" = absent ] || die adoption_unverified 75
    echo result=verified
}

# Delete only after the console has independently committed the exact native
# no-tunnel frame. Record every owned private file's exact digest before the
# first unlink; a power-loss retry can remove only the unchanged remainder.
op_adoption_retire() {
    adoption_private_dirs || die adoption_unverified 75
    av_p=${VWARD_DEVICE_CONFIG:-/opt/etc/vward/device.conf}
    av_dir=${av_p%/*}/first-tunnel.pending
    [ -d "$av_dir" ] && [ ! -L "$av_dir" ] && [ -O "$av_dir" ] || die adoption_unverified 75
    for av_f in kind operation last-delete token vless-slot vless-registry.sha native-committed deleted; do
        [ -f "$av_dir/$av_f" ] && [ ! -L "$av_dir/$av_f" ] && [ -O "$av_dir/$av_f" ] || die adoption_unverified 75
    done
    [ "$(cat "$av_dir/kind")" = vless ] && [ "$(cat "$av_dir/operation")" = vless-delete ] &&
      [ "$(cat "$av_dir/last-delete")" = "$1" ] && [ "$(cat "$av_dir/token")" = "$2" ] &&
      [ "${#2}" = 64 ] || die adoption_unverified 75
    case "$2" in *[!0-9a-f]*) die adoption_unverified 75 ;; esac
    av_slot=$(cat "$av_dir/vless-slot"); case "$av_slot" in [0-4]) ;; *) die adoption_unverified 75 ;; esac
    av_cfg=$ENGINE_ETC/v$av_slot.json
    . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" || die adoption_unverified 75
    vward_setup_native_read 'show running-config' "$av_dir/retire.r" zero &&
      vward_setup_native_read 'more flash:startup-config' "$av_dir/retire.s" zero &&
      cmp -s "$av_dir/retire.r" "$av_dir/deleted" && cmp -s "$av_dir/retire.s" "$av_dir/deleted" || die adoption_native_unverified 75
    slot_operation_lock "$av_slot" "$1" last-vpn || die engine_busy 75
    [ "$(adoption_slot_owner)" = absent ] || die adoption_unverified 75
    av_inventory=$av_dir/retire.inventory
    if [ ! -e "$av_inventory" ] && [ ! -L "$av_inventory" ]; then
        adoption_journal "$1" "$2" && [ -f "$av_off" ] && [ ! -L "$av_off" ] && [ -O "$av_off" ] &&
          [ "$(cat "$av_off")" = "$av_token" ] || die adoption_unverified 75
        (umask 077; : > "$av_inventory.new") || die write_failed
        for av_suffix in json applied off src links idx countries subscription; do
            av_leaf=v$av_slot.$av_suffix; av_path=$ENGINE_ETC/$av_leaf
            [ -e "$av_path" ] || [ -L "$av_path" ] || continue
            [ -f "$av_path" ] && [ ! -L "$av_path" ] && [ -O "$av_path" ] || die adoption_unverified 75
            av_hash=$(sha256_of "$av_path") || die adoption_unverified 75
            printf '%s %s\n' "$av_hash" "$av_leaf" >> "$av_inventory.new" || die write_failed
        done
        mv "$av_inventory.new" "$av_inventory" && sync || die write_failed
    fi
    [ -f "$av_inventory" ] && [ ! -L "$av_inventory" ] && [ -O "$av_inventory" ] &&
      [ -f "$TUNNELS" ] && [ ! -L "$TUNNELS" ] && [ -O "$TUNNELS" ] || die adoption_unverified 75
    [ "$(sha256_of "$TUNNELS")" = "$(cat "$av_dir/vless-registry.sha")" ] || [ ! -s "$TUNNELS" ] || die adoption_unverified 75
    # Validate the entire inventory before any unlink in this invocation.
    awk -v slot="v$av_slot." '
        NF!=2||length($1)!=64||$1~/[^0-9a-f]/||seen[$2]++ {bad=1}
        index($2,slot)!=1 {bad=1}
        {k=substr($2,length(slot)+1); if(k!~/^(json|applied|off|src|links|idx|countries|subscription)$/)bad=1; req[k]=1}
        END{exit !(NR>=3&&NR<=8&&!bad&&req["json"]&&req["applied"]&&req["off"])}' "$av_inventory" || die adoption_unverified 75
    while read -r av_hash av_leaf; do
        av_path=$ENGINE_ETC/$av_leaf
        [ -e "$av_path" ] || [ -L "$av_path" ] || continue
        [ -f "$av_path" ] && [ ! -L "$av_path" ] && [ -O "$av_path" ] &&
          [ "$(sha256_of "$av_path")" = "$av_hash" ] || die adoption_unverified 75
    done < "$av_inventory"
    for av_suffix in json applied off src links idx countries subscription; do
        av_leaf=v$av_slot.$av_suffix; av_path=$ENGINE_ETC/$av_leaf
        [ -e "$av_path" ] || [ -L "$av_path" ] || continue
        av_hash=$(awk -v n="$av_leaf" '$2==n{print $1}' "$av_inventory")
        [ -n "$av_hash" ] && [ -f "$av_path" ] && [ ! -L "$av_path" ] &&
          [ "$(sha256_of "$av_path")" = "$av_hash" ] || die adoption_unverified 75
        rm -f "$av_path" && sync || die write_failed
    done
    if [ -s "$TUNNELS" ]; then
        [ "$(sha256_of "$TUNNELS")" = "$(cat "$av_dir/vless-registry.sha")" ] || die adoption_unverified 75
        av_empty=$(mktemp "$TUNNELS.empty.XXXXXX") || die write_failed
        chmod 0600 "$av_empty" && mv -f "$av_empty" "$TUNNELS" && sync || die write_failed
    fi
    [ ! -s "$TUNNELS" ] && [ "$(adoption_slot_owner)" = absent ] || die adoption_unverified 75
    echo result=changed
}

# disable NAME / enable NAME: the owner switched the tunnel off in the Panel. Its program
# stops and supervise leaves it alone until it is switched on again (a flag file, so the
# choice outlives a reboot).
op_disable() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    slot_operation_lock "$n" "$1" || die engine_busy 75
    stop_one "$n"
    : > "$ENGINE_ETC/v$n.off" || die write_failed
    log "disabled $1"
    echo "result=changed"
}

op_enable() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    slot_operation_lock "$n" "$1" || die engine_busy 75
    [ -e "$ENGINE_ETC/v$n.off" ] || { echo "result=unchanged"; return 0; }
    rm -f "$ENGINE_ETC/v$n.off" || die write_failed
    log "enabled $1"
    echo "result=changed"
}

# The real-time watcher learns the tunnels' programs and interfaces.
sentinel_reload() { [ ! -x /opt/bin/vward-sentinel.sh ] || /opt/bin/vward-sentinel.sh reload </dev/null >/dev/null 2>&1 || :; }

case "${1:-}" in
    adoption-preview|adoption-hold|adoption-resume|adoption-observed|adoption-retire|servers|list|countries|status|pinned-update) ;;
    *) vless_last_gate || die vpn_waiting 75 ;;
esac
case "${1:-}" in
    install) op_install ;;
    pinned-update) [ "$#" -eq 1 ] || die usage 64; xray_pinned_candidate || die candidate_unavailable 75 ;;
    install-pinned)
        [ "$#" -eq 2 ] || die usage 64
        case "$2" in ''|*[!0-9a-f]*) die invalid_candidate 64 ;; esac
        [ "${#2}" -eq 64 ] || die invalid_candidate 64
        xray_lifecycle_lock
        op_install "$2" ;;
    servers) [ "$#" -eq 2 ] || die usage 64; op_servers "$2" ;;
    add) [ "$#" -eq 3 ] || [ "$#" -eq 4 ] || die usage 64; xray_lifecycle_lock; op_add "$2" "$3" "${4:-}"; sentinel_reload ;;
    remove) [ "$#" -eq 2 ] || die usage 64; op_remove "$2"; sentinel_reload ;;
    restart) [ "$#" -eq 2 ] || die usage 64; op_restart "$2" ;;
    kick) [ "$#" -eq 2 ] || die usage 64; op_kick "$2" ;;
    start) [ "$#" -eq 2 ] || die usage 64; op_start "$2" ;;
    failover) [ "$#" -eq 2 ] || die usage 64; op_failover "$2" ;;
    list) [ "$#" -ge 2 ] && [ "$#" -le 3 ] || die usage 64; op_list "$2" "${3:-}" ;;
    select) [ "$#" -eq 3 ] || [ "$#" -eq 4 ] || die usage 64; op_select "$2" "$3" "${4:-}" ;;
    countries) [ "$#" -eq 2 ] || [ "$#" -eq 4 ] || die usage 64; op_countries "$2" "${3:-}" "${4:-}" ;;
    adoption-preview) [ "$#" -eq 2 ] || die usage 64; op_adoption_preview "$2" ;;
    adoption-hold) [ "$#" -eq 3 ] || die usage 64; op_adoption_hold "$2" "$3" ;;
    adoption-resume) [ "$#" -eq 3 ] || die usage 64; op_adoption_resume "$2" "$3" ;;
    adoption-observed) [ "$#" -eq 3 ] || die usage 64; op_adoption_observed "$2" "$3" ;;
    adoption-retire) [ "$#" -eq 3 ] || die usage 64; op_adoption_retire "$2" "$3" ;;
    disable) [ "$#" -eq 2 ] || die usage 64; op_disable "$2"; sentinel_reload ;;
    enable) [ "$#" -eq 2 ] || die usage 64; op_enable "$2"; sentinel_reload ;;
    supervise) op_supervise ;;
    stop) op_stop ;;
    status) op_status ;;
    *) die usage 64 ;;
esac
