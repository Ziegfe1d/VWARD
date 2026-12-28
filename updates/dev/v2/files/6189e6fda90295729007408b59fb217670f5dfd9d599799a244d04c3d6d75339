#!/opt/bin/sh

# Keenetic can start Entware's scripts with a library path of its own: an Entware program
# (curl) then loads the firmware's libraries and crashes in the loader (seen on a router right
# after boot). Entware's programs and the firmware's each find their own libraries without it.
unset LD_LIBRARY_PATH

VWARD_DEVICE_CONFIG=${VWARD_DEVICE_CONFIG:-/opt/etc/vward/device.conf}
VWARD_DEVICE_MAP_CACHE=${VWARD_DEVICE_MAP_CACHE:-/tmp/vward-device-map.tsv}
VWARD_DEVICE_MAP_TTL=${VWARD_DEVICE_MAP_TTL:-300}
VWARD_ADGUARD_CONFIG=${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}
VWARD_SYSFS_NET=${VWARD_SYSFS_NET:-/sys/class/net}
VWARD_OWNED_GROUPS=${VWARD_OWNED_GROUPS:-AdaptiveAuto}

vward_profile_error()
{
    echo "VWARD device profile: $*" >&2
    return 1
}

vward_valid_ifname()
{
    case "$1" in ''|*[!A-Za-z0-9_.:-]*) return 1 ;; *) return 0 ;; esac
}

vward_valid_ndm_name()
{
    case "$1" in ''|*[!A-Za-z0-9_./:-]*) return 1 ;; *) return 0 ;; esac
}

vward_valid_ipv4()
{
    # In the shell, without awk: every minute job checks several addresses.
    case "$1" in ''|*[!0-9.]*|.*|*.|*..*) return 1 ;; esac
    vvi_rest=$1 vvi_n=0
    while [ -n "$vvi_rest" ]; do
        vvi_o=${vvi_rest%%.*}
        case "$vvi_rest" in *.*) vvi_rest=${vvi_rest#*.} ;; *) vvi_rest= ;; esac
        vvi_n=$((vvi_n + 1))
        [ "$vvi_n" -le 4 ] && [ "${#vvi_o}" -le 3 ] && [ "$vvi_o" -le 255 ] || return 1
    done
    [ "$vvi_n" -eq 4 ]
}

vward_tool()
{
    command -v "$1" 2>/dev/null && return 0
    [ -x "/opt/bin/$1" ] && printf '%s\n' "/opt/bin/$1"
}

vward_unique()
{
    awk 'NF && !seen[$0]++ {n++; line=$0} END{if(n==1) print line}'
}

vward_is_wireguard_sysfs()
{
    grep -qx 'DEVTYPE=wireguard' "$VWARD_SYSFS_NET/$1/uevent" 2>/dev/null
}

vward_rci_note()
{
    _vrn=${VWARD_RCI_FAIL_LOG:-/tmp/vward-rci-fail.log}
    printf '%s\t%s\n' "$(date +%s)" "$1" >> "$_vrn" 2>/dev/null || return 0
    [ "$(wc -c < "$_vrn" 2>/dev/null || echo 0)" -lt 4096 ] ||
        { tail -n 100 "$_vrn" > "$_vrn.$$" && mv -f "$_vrn.$$" "$_vrn"; } 2>/dev/null || rm -f "$_vrn.$$"
}

# vward_note SEV TITLE [TEXT] [TO]: an event for the bell's history in the Panel (fix.26), written
# by the agent that did it, so it is there even when no Panel was open. SEV: ok, info, warn, err;
# TO: the Panel page it is about («t-NAME»: «{t}» in TITLE becomes the tunnel's name there).
# The same line as the Panel's action=notes writes; the last 200 kept.
vward_note()
{
    _vn_d=${VWARD_CONSOLE_NOTES:-/opt/var/lib/vward/console} _vn_now=$(date +%s)
    (umask 077; mkdir -p "$_vn_d" && printf '%s-%s\t%s\t%s\t\t%s\t%s\t%s\n' "$_vn_now" "$$" "$_vn_now" "$1" "${4:-}" \
        "$(printf '%s' "$2" | tr '\000-\037\177' ' ')" "$(printf '%s' "${3:-}" | tr '\000-\037\177' ' ')" >> "$_vn_d/notes.tsv") 2>/dev/null || return 0
    [ "$(wc -l < "$_vn_d/notes.tsv")" -le 220 ] ||
        { tail -n 200 "$_vn_d/notes.tsv" > "$_vn_d/notes.tsv.$$" && mv -f "$_vn_d/notes.tsv.$$" "$_vn_d/notes.tsv"; } 2>/dev/null || rm -f "$_vn_d/notes.tsv.$$"
    return 0
}

# One answer of Keenetic's RCI (PATH under /rci, seconds): curl, then BusyBox wget.  Plain
# HTTP to the router itself needs no TLS: when Entware's curl cannot start (a broken OpenSSL
# library, seen on a router), VWARD still learns the router's interfaces and configuration.
vward_rci_get()
{
    _vrg_url="${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}/$1" _vrg_t=${2:-5}
    # Every request counted for «Стабильность» (the share of Keenetic's refusals among all
    # requests): a dot a request in one of 25 files in RAM by the hour of uptime.
    _vward_hour_dot "${VWARD_RCI_CALLS:-/tmp/vward-rci-calls}"
    _vrg_curl=${VWARD_CURL_BIN:-$(vward_tool curl)}
    if [ -n "$_vrg_curl" ]; then
        vward_uptime_cs; _vrg_t0=$_VCS
        _vrg_out=$("$_vrg_curl" --fail --silent --connect-timeout 2 --max-time "$_vrg_t" "$_vrg_url" 2>/dev/null)
        _vrg_rc=$?
        # No answer in time (28) or no connection (7) goes into «who waited» whatever it took.
        case "$_vrg_rc" in 7|28) _vrg_st=rc=$_vrg_rc ;; *) _vrg_st= ;; esac
        vward_keenetic_timed "rci:${1%%\?*}" "$_vrg_t0" "$_vrg_st"
        [ "$_vrg_rc" = 0 ] && [ -n "$_vrg_out" ] && { printf '%s\n' "$_vrg_out"; _vrg_out=; return 0; }
        # curl ran and Keenetic answered no (an error, a timeout): wget would hear the same.
        # Only a curl that cannot start (126 and up: not runnable, killed) is replaced; Entware's
        # BusyBox wget itself crashed 70 times in a router's log when asked every time.
        _vrg_out=
        # No answer in time (28) or no connection (7): noted for «Стабильность» in the Panel
        # (RAM, the last 100). An error answer is an answer.
        case "$_vrg_rc" in 7|28) vward_rci_note "$_vrg_rc" ;; esac
        [ "$_vrg_rc" -ge 126 ] || return 1
    fi
    # A wget that crashed once is not asked again until the router restarts (BusyBox 1.37 of
    # Entware crashes on every request at the same place: 680 crash lines in the router's log in
    # 5 hours, Viva 2026-10-11).
    _vrg_bad=${VWARD_WGET_BROKEN_DIR:-/tmp/vward-wget-broken}
    for _vrg_w in ${VWARD_RCI_WGET:-/opt/bin/busybox:wget /bin/busybox:wget wget}; do
        _vrg_k=$(printf '%s' "$_vrg_w" | tr '/:' '__')
        [ ! -e "$_vrg_bad/$_vrg_k" ] || continue
        # Not known to work yet: one caller tries it (an atomic mkdir), the others skip it
        # meanwhile - two agents of the same minute crashed it twice (chaos CI 08.11). A try left
        # by a killed caller is taken away after a minute. Known to work (.ok): no process here.
        _vrg_try=
        if [ ! -e "$_vrg_bad/$_vrg_k.ok" ]; then
            [ -d "$_vrg_bad" ] || mkdir -p "$_vrg_bad" 2>/dev/null
            if ! mkdir "$_vrg_bad/$_vrg_k.try" 2>/dev/null; then
                [ -z "$(find "$_vrg_bad/$_vrg_k.try" -maxdepth 0 -mmin +1 2>/dev/null)" ] ||
                    rmdir "$_vrg_bad/$_vrg_k.try" 2>/dev/null
                continue
            fi
            _vrg_try=1
        fi
        case "$_vrg_w" in
            *:wget) [ -x "${_vrg_w%:wget}" ] || continue
                    _vrg_out=$("${_vrg_w%:wget}" wget -q -T "$_vrg_t" -O - "$_vrg_url" 2>/dev/null) ;;
            *) command -v "$_vrg_w" >/dev/null 2>&1 || continue
               _vrg_out=$("$_vrg_w" -q -T "$_vrg_t" -O - "$_vrg_url" 2>/dev/null) ;;
        esac
        _vrg_rc=$?
        if [ -n "$_vrg_try" ]; then
            # The result noted before the try is given up: crashed - never again; ran - works.
            if [ "$_vrg_rc" -lt 128 ]; then : > "$_vrg_bad/$_vrg_k.ok" 2>/dev/null
            else : > "$_vrg_bad/$_vrg_k" 2>/dev/null; fi
            rmdir "$_vrg_bad/$_vrg_k.try" 2>/dev/null
        elif [ "$_vrg_rc" -ge 128 ]; then
            # A known-good wget that crashes after all: never again either.
            mkdir -p "$_vrg_bad" 2>/dev/null; : > "$_vrg_bad/$_vrg_k" 2>/dev/null
        fi
        [ "$_vrg_rc" = 0 ] && [ -n "$_vrg_out" ] && { printf '%s\n' "$_vrg_out"; _vrg_out=; return 0; }
    done
    _vrg_out=
    return 1
}

# vward_tls_take [WAIT]: the shared HTTPS turn for curl. 0: THIS caller owns the turn
# (_vt_mine=1) and may run curl now; it gives the turn back with vward_tls_done. 1: curl crashed
# on HTTPS within the hour (no curl for an hour). 2: the turn was not given within WAIT seconds -
# nothing may be concluded from it: a check is UNKNOWN, a download takes its fallback. There is
# no success without the turn (P0-1, 07.11.2026: a busy turn used to return 0 after the wait).
# Why a turn: a broken curl crashes once, not once per agent starting in the same minute (chaos
# run: 3 crashes at once). WAIT: 20 s while curl is not known to work within the hour; 5 s when it
# is (.ok: no crash code in the last hour - NOT an HTTP success; a check takes at most ~3 s, so a
# check queued behind another one still gets its turn). A download asks for 20 s itself.
# The turn is a directory with the owner's «PID START» (field 22 of /proc/PID/stat): a dead owner
# (killed, crashed shell, PID reused) is taken away at once, a live one only past
# VWARD_TLS_TURN_MAX_MIN minutes (10: no curl here runs longer than 120 s). A turn without an owner
# (made before this version, or the instant between mkdir and the owner line) after a minute.
# vward_tls_done RC: the result noted (a crash: broken for an hour; an end that is no crash:
# works for an hour) and the turn given back - only the caller's own. A crash is a signal of
# curl's own fault (132 illegal instruction, 134 abort, 135 bus error, 136 arithmetic, 139 memory);
# a stop from outside (137, 143: a time limit) or a closed pipe (141) is none (each marked a
# working curl broken for an hour, Viva 2026-10-17).
_vward_tls_proc()
{
    # FILE (a /proc/PID/stat): _vt_ps = PID START. Read by the builtin: /proc/self is THIS (sub)shell.
    _vt_ps='' _vt_line=''
    read -r _vt_line 2>/dev/null < "$1" || [ -n "$_vt_line" ] || return 1
    _vt_rest=${_vt_line##*) }
    [ "$_vt_rest" != "$_vt_line" ] || return 1
    # shellcheck disable=SC2086
    set -- $_vt_rest
    [ "$#" -ge 20 ] || return 1
    eval "_vt_ps=\"\${_vt_line%% *} \${20}\""
    case "$_vt_ps" in *[!0-9\ ]*) _vt_ps=; return 1 ;; esac
}

_vward_tls_reap()
{
    # 0: a dead or expired turn was taken away (try mkdir again); 1: the turn is someone's.
    [ -d "$_vt_lock" ] || return 1
    # One reaper at a time: two could otherwise judge the same dead turn and the second take
    # away the new owner's. A reaper that died leaves its empty note: gone after a minute.
    [ -z "$(find "$_vt_lock.reap" -maxdepth 0 -mmin +1 2>/dev/null)" ] || rmdir "$_vt_lock.reap" 2>/dev/null
    mkdir "$_vt_lock.reap" 2>/dev/null || return 1
    _vt_o=
    [ ! -r "$_vt_lock/owner" ] || read -r _vt_o 2>/dev/null < "$_vt_lock/owner"
    _vt_dead=1
    case "$_vt_o" in
        [0-9]*' '[0-9]*)
            if _vward_tls_proc "/proc/${_vt_o%% *}/stat" && [ "$_vt_ps" = "$_vt_o" ] &&
               [ -z "$(find "$_vt_lock" -maxdepth 0 -mmin +"${VWARD_TLS_TURN_MAX_MIN:-10}" 2>/dev/null)" ]; then
                _vt_dead=0
            fi ;;
        *) [ -n "$(find "$_vt_lock" -maxdepth 0 -mmin +1 2>/dev/null)" ] || _vt_dead=0 ;;
    esac
    if [ "$_vt_dead" = 1 ] && mv "$_vt_lock" "$_vt_lock.gone.$$" 2>/dev/null; then
        rm -f "$_vt_lock.gone.$$/owner"; rmdir "$_vt_lock.gone.$$" 2>/dev/null
        rmdir "$_vt_lock.reap" 2>/dev/null
        return 0
    fi
    rmdir "$_vt_lock.reap" 2>/dev/null
    return 1
}

vward_tls_take()
{
    _vt_flag=${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}
    _vt_ok=${_vt_flag%.broken}.ok _vt_lock=${_vt_flag%.broken}.probe _vt_mine=0 _vt_w=0 _vt_r=0
    { [ ! -e "$_vt_flag" ] || [ -z "$(find "$_vt_flag" -mmin -60 2>/dev/null)" ]; } || return 1
    _vt_wait=${1:-}
    case "$_vt_wait" in
        ''|*[!0-9]*)
            _vt_wait=20
            { [ ! -e "$_vt_ok" ] || [ -z "$(find "$_vt_ok" -mmin -60 2>/dev/null)" ]; } || _vt_wait=${VWARD_TLS_TURN_WAIT_OK:-5} ;;
    esac
    _vward_tls_proc /proc/self/stat || _vt_ps="$$ 0"
    _vt_id=$_vt_ps
    while :; do
        if mkdir "$_vt_lock" 2>/dev/null; then
            printf '%s\n' "$_vt_id" 2>/dev/null > "$_vt_lock/owner" && break
            # No owner line, no turn: never run curl on a turn nobody can recognise.
            rm -f "$_vt_lock/owner"; rmdir "$_vt_lock" 2>/dev/null
            return 2
        fi
        # A dead owner's turn is taken away at once (bounded: a live one is never touched).
        if [ "$_vt_r" -lt 3 ] && _vward_tls_reap; then _vt_r=$((_vt_r + 1)); continue; fi
        { [ ! -e "$_vt_flag" ] || [ -z "$(find "$_vt_flag" -mmin -60 2>/dev/null)" ]; } || return 1
        [ "$_vt_w" -lt "$_vt_wait" ] || return 2
        sleep 1; _vt_w=$((_vt_w + 1))
    done
    _vt_mine=1
    # The turn came after another caller: its crash may be noted by now.
    # find only for a flag that exists (a missing file is «not recent» either way, no process).
    if [ -e "$_vt_flag" ] && [ -n "$(find "$_vt_flag" -mmin -60 2>/dev/null)" ]; then
        _vward_tls_give
        return 1
    fi
    return 0
}

_vward_tls_give()
{
    # Gives back only OUR turn: a turn taken away from us meanwhile is someone else's now.
    if [ "${_vt_mine:-0}" = 1 ]; then
        _vt_l=${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}
        _vt_l=${_vt_l%.broken}.probe _vt_o=
        [ ! -r "$_vt_l/owner" ] || read -r _vt_o 2>/dev/null < "$_vt_l/owner"
        if [ -n "$_vt_o" ] && [ "$_vt_o" = "${_vt_id:-}" ]; then
            rm -f "$_vt_l/owner"; rmdir "$_vt_l" 2>/dev/null
        fi
    fi
    _vt_mine=0
}

vward_tls_done()
{
    _vt_flag=${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}
    case "$1" in
        # MIPS SIGBUS=10 (shell status 138), unlike most Linux architectures.
        132|134|135|136|138|139) : > "$_vt_flag" 2>/dev/null; rm -f "${_vt_flag%.broken}.ok" ;;
        *) [ "$1" -ge 126 ] 2>/dev/null || : > "${_vt_flag%.broken}.ok" 2>/dev/null ;;
    esac
    _vward_tls_give
    return 0
}

# Strict probe: keep the exact binary/argv, no fallback (in particular never
# drop a bound interface, TLS verification, request body or --resolve).
# RC 125 means no shared turn, not a peer timeout. Use a separate flag for
# an explicitly plain-HTTP batch: a TLS-only fault says nothing about it.
vward_curl_strict()
(
    _vf_curl=$1 _vf_wait=$2
    shift 2
    vward_tls_take "$_vf_wait" || return 125
    _vf_rc=0
    "$_vf_curl" "$@" || _vf_rc=$?
    vward_tls_done "$_vf_rc"
    return "$_vf_rc"
)

# vward_fetch CURL-ARGUMENTS: a download (HTTPS) that does not need Entware's OpenSSL. curl
# first; when curl crashes (126 and up: Entware's OpenSSL 3.5.5 dies on the TLS handshake on
# some MIPS routers, «Illegal instruction», a Viva 2026-10-11), the same request goes through
# uclient-fetch with mbedTLS, and curl is not asked again for an hour. Of curl's options:
# -o, -w (%{http_code}, %{time_total}, %{redirect_url}), -D (left empty), -f, --max-filesize,
# --retry, -m, --connect-timeout, -A, -4, -k; TLS versions, headers, --interface and the
# quiet/redirect options are uclient-fetch's defaults or skipped. --resolve and a request
# body: 2, curl's «not supported» (the caller says it could not check).
vward_fetch()
{
    _vf_curl=${VWARD_CURL_BIN:-$(vward_tool curl)} _vf_rc=127
    _vf_flag=${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}
    # A download waits up to 20 s for the turn; not given: the fallback below, never curl unowned.
    if [ -n "$_vf_curl" ] && vward_tls_take 20; then
        # HTTP/1.1: Entware's curl crashed in libnghttp2 (HTTP/2) on HTTPS, 81 times in two hours
        # (Viva 2026-10-12, «SIGSEGV ... in libnghttp2.so»); small downloads gain nothing from HTTP/2.
        "$_vf_curl" --http1.1 "$@"
        _vf_rc=$?
        vward_tls_done "$_vf_rc"
        [ "$_vf_rc" -ge 126 ] || return "$_vf_rc"
    fi
    # A list of downloads (--config FILE with «url = "..."» and «output = "..."» lines, as the
    # updater's per-file fetch writes it): one by one through the fallback. Without this every
    # per-file update failed while curl crashed on HTTPS («Проверка обновления не прошла», a
    # Viva 2026-10-12: fix.24 could not be installed).
    _vf_cfg= _vf_p=
    for _vf_a in "$@"; do
        case "$_vf_p" in --config|-K) _vf_cfg=$_vf_a ;; esac
        _vf_p=$_vf_a
    done
    [ -z "$_vf_cfg" ] || { vward_fetch_list "$_vf_cfg" "$@"; return; }
    _vf_uc=${VWARD_UCLIENT_BIN:-$(vward_tool uclient-fetch)}
    # Keenetic's Entware has no uclient-fetch: the TLS of VWARD's Xray (Go, works on these
    # processors) carries the request instead.
    [ -n "$_vf_uc" ] || { vward_fetch_xray "$@"; return; }
    _vf_out=- _vf_wo= _vf_hdr= _vf_fail=0 _vf_max= _vf_retry=0 _vf_t= _vf_ct= _vf_ua= _vf_4=0 _vf_k=0 _vf_url=
    while [ "$#" -gt 0 ]; do
        case "$1" in
            -o|--output) _vf_out=$2; shift ;;
            -w|--write-out) _vf_wo=$2; shift ;;
            -D|--dump-header) _vf_hdr=$2; shift ;;
            --max-filesize) _vf_max=$2; shift ;;
            --retry) _vf_retry=$2; shift ;;
            -m|--max-time) _vf_t=$2; shift ;;
            --connect-timeout) _vf_ct=$2; shift ;;
            -A|--user-agent) _vf_ua=$2; shift ;;
            -H|--header|--interface|--proto|--noproxy|--cacert|--retry-delay|--retry-max-time|--max-redirs|-e|--referer) shift ;;
            -f|--fail) _vf_fail=1 ;;
            -4|--ipv4) _vf_4=1 ;;
            -k|--insecure) _vf_k=1 ;;
            --silent|--show-error|--location|--tlsv1.2|--tlsv1.3|--retry-all-errors|--compressed|--globoff) ;;
            -[fsSL4k]*)
                case "$1" in -*[!fsSL4k]*) return 2 ;; esac
                case "$1" in *f*) _vf_fail=1 ;; esac
                case "$1" in *4*) _vf_4=1 ;; esac
                case "$1" in *k*) _vf_k=1 ;; esac ;;
            http://*|https://*) _vf_url=$1 ;;
            *) return 2 ;;
        esac
        shift
    done
    [ -n "$_vf_url" ] || return 3
    case "$_vf_retry" in ''|*[!0-9]*) _vf_retry=0 ;; esac
    set -- -T "${_vf_t:-${_vf_ct:-30}}" -O "$_vf_out"
    [ "$_vf_4" = 0 ] || set -- "$@" -4
    [ -z "$_vf_ua" ] || set -- "$@" -U "$_vf_ua"
    [ "$_vf_k" = 0 ] || set -- "$@" --no-check-certificate
    for _vf_ca in ${VWARD_CA_BUNDLE:-/opt/etc/ssl/certs/ca-certificates.crt /opt/etc/ssl/cert.pem}; do
        [ -r "$_vf_ca" ] && { set -- "$@" --ca-certificate "$_vf_ca"; break; }
    done
    set -- "$@" "$_vf_url"
    _vf_err="${TMPDIR:-/tmp}/vward-fetch.$$.err" _vf_try=0
    while :; do
        # Not quiet: the server's status comes only in its message («HTTP error 404»).
        "$_vf_uc" "$@" 2>"$_vf_err"
        _vf_rc=$?
        _vf_code=$(sed -n 's/^HTTP error \([0-9][0-9][0-9]\).*/\1/p' "$_vf_err" 2>/dev/null | tail -n 1)
        [ "$_vf_rc" != 0 ] || _vf_code=200
        [ -z "$_vf_code" ] || break
        _vf_try=$((_vf_try + 1))
        [ "$_vf_try" -le "$_vf_retry" ] || break
        sleep 2
    done
    rm -f "$_vf_err"
    [ -z "$_vf_hdr" ] || : > "$_vf_hdr"
    _vf_code=${_vf_code:-000}
    if [ "$_vf_code" = 200 ] && [ -n "$_vf_max" ] && [ "$_vf_out" != - ] && [ "$(wc -c < "$_vf_out")" -gt "$_vf_max" ]; then
        rm -f "$_vf_out"; return 63
    fi
    [ -z "$_vf_wo" ] || printf '%b' "$(printf '%s' "$_vf_wo" | sed "s/%{http_code}/$_vf_code/g; s/%{time_total}/0/g; s/%{[a-z_]*}//g")"
    case "$_vf_code" in
        000) [ "$_vf_rc" = 5 ] && return 60; return 7 ;;
        2??) return 0 ;;
    esac
    [ "$_vf_fail" = 0 ] || return 22
    return 0
}

# vward_fetch_list CONFIG CURL-ARGUMENTS: each «url»/«output» pair of a curl config file as a
# request of its own (the other arguments kept, --config dropped); the first failure is the
# answer. curl is not asked again: it crashed (noted) or is missing.
vward_fetch_list()
{
    _vl_cfg=$1; shift
    [ -r "$_vl_cfg" ] || return 26
    _vl_n=$# _vl_skip=0
    while [ "$_vl_n" -gt 0 ]; do
        _vl_a=$1; shift; _vl_n=$((_vl_n - 1))
        if [ "$_vl_skip" = 1 ]; then _vl_skip=0; continue; fi
        case "$_vl_a" in --config|-K) _vl_skip=1; continue ;; esac
        set -- "$@" "$_vl_a"
    done
    _vl_url=
    while IFS= read -r _vl_line <&9 || [ -n "$_vl_line" ]; do
        _vl_key=$(printf '%s' "$_vl_line" | sed -n 's/^[[:space:]]*\([a-z-]*\)[[:space:]]*[=:][[:space:]]*"\{0,1\}\([^"]*\)"\{0,1\}[[:space:]]*$/\1/p')
        _vl_val=$(printf '%s' "$_vl_line" | sed -n 's/^[[:space:]]*\([a-z-]*\)[[:space:]]*[=:][[:space:]]*"\{0,1\}\([^"]*\)"\{0,1\}[[:space:]]*$/\2/p')
        case "$_vl_key" in
            url) [ -z "$_vl_url" ] || { vward_fetch "$@" "$_vl_url" || return $?; }
                 _vl_url=$_vl_val ;;
            output) [ -n "$_vl_url" ] || continue
                    vward_fetch "$@" -o "$_vl_val" "$_vl_url" || return $?
                    _vl_url= ;;
        esac
    done 9< "$_vl_cfg"
    [ -z "$_vl_url" ] || vward_fetch "$@" "$_vl_url"
}

# vward_fetch_xray CURL-ARGUMENTS: the same curl request in plain HTTP to a short-lived Xray of
# the VLESS module on 127.0.0.1, which speaks TLS to the server and checks its certificate
# (Entware's list of authorities). Every curl option keeps working; --interface and --resolve
# go to Xray (the provider's interface, the server's address). With --location a redirect is
# followed here, a new Xray for each server (curl itself would crash on the https:// address):
# GitHub sends every release file on to another server. Up to --max-redirs (5); only to
# https:// or a path on the same server; --resolve is for the first server only.
vward_fetch_xray()
{
    _vx_bin=${VWARD_XRAY_BIN:-/opt/share/vward/vless-engine/xray}
    [ -x "$_vx_bin" ] && [ -n "$_vf_curl" ] || return "$_vf_rc"
    _vx_url= _vx_if= _vx_res= _vx_prev= _vx_follow=0 _vx_max=5 _vx_dh=
    for _vx_a in "$@"; do
        case "$_vx_prev" in
            --interface) _vx_if=$_vx_a ;;
            --resolve) _vx_res=$_vx_a ;;
            --max-redirs) _vx_max=$_vx_a ;;
            -D|--dump-header) _vx_dh=$_vx_a ;;
        esac
        case "$_vx_a" in
            https://*) _vx_url=$_vx_a ;;
            --location) _vx_follow=1 ;;
            -[!-]*L*) _vx_follow=1 ;;
        esac
        _vx_prev=$_vx_a
    done
    [ -n "$_vx_url" ] || return 3
    case "$_vx_max" in ''|*[!0-9]*) _vx_max=5 ;; esac
    [ -z "$_vx_if" ] || vward_valid_ifname "$_vx_if" || return 2
    # The same arguments without the address (it goes last, one per server) and without what
    # Xray does (--interface/--resolve/--proto); following, also without -L and -D (read here).
    _vx_n=$# _vx_skip=0
    while [ "$_vx_n" -gt 0 ]; do
        _vx_a=$1; shift; _vx_n=$((_vx_n - 1))
        if [ "$_vx_skip" = 1 ]; then _vx_skip=0; continue; fi
        case "$_vx_a" in
            --interface|--resolve|--proto) _vx_skip=1; continue ;;
            "$_vx_url") continue ;;
        esac
        if [ "$_vx_follow" = 1 ]; then
            case "$_vx_a" in
                -D|--dump-header) _vx_skip=1; continue ;;
                --location) continue ;;
                -[!-]*L*) _vx_a=$(printf '%s' "$_vx_a" | tr -d L); [ "$_vx_a" != - ] || continue ;;
            esac
        fi
        set -- "$@" "$_vx_a"
    done
    _vx_tmp="${TMPDIR:-/tmp}/vward-fetch.$$" _vx_hop=0 _vx_rc=7
    while :; do
        _vx_rest=${_vx_url#https://}
        _vx_host=${_vx_rest%%/*} _vx_path=/
        case "$_vx_rest" in */*) _vx_path=/${_vx_rest#*/} ;; esac
        _vx_port=443
        case "$_vx_host" in *:*) _vx_port=${_vx_host##*:} _vx_host=${_vx_host%:*} ;; esac
        case "$_vx_host" in ''|*[!A-Za-z0-9.-]*) return 3 ;; esac
        case "$_vx_port" in ''|*[!0-9]*) return 3 ;; esac
        # --resolve HOST:PORT:ADDRESS: Xray connects to that address, the name stays the TLS name.
        _vx_addr=$_vx_host
        if [ "$_vx_hop" = 0 ]; then
            case "$_vx_res" in "$_vx_host:$_vx_port:"*) _vx_addr=${_vx_res##*:}; vward_valid_ipv4 "$_vx_addr" || return 2 ;; esac
        fi
        # A port of its own for each server: the previous Xray may still hold its port.
        _vx_lp=$(( 20000 + ($$ + _vx_hop) % 20000 ))
        _vx_conf="$_vx_tmp.json" _vx_so=
        [ -z "$_vx_if" ] || _vx_so=",\"sockopt\":{\"interface\":\"$_vx_if\"}"
        (umask 077; printf '{"log":{"loglevel":"none"},"inbounds":[{"listen":"127.0.0.1","port":%s,"protocol":"dokodemo-door","settings":{"address":"%s","port":%s,"network":"tcp"}}],"outbounds":[{"protocol":"freedom","streamSettings":{"security":"tls","tlsSettings":{"serverName":"%s","alpn":["http/1.1"]}%s}}]}\n' \
            "$_vx_lp" "$_vx_addr" "$_vx_port" "$_vx_host" "$_vx_so" > "$_vx_conf") || return "$_vf_rc"
        _vx_ca=
        for _vx_c in ${VWARD_CA_BUNDLE:-/opt/etc/ssl/certs/ca-certificates.crt /opt/etc/ssl/cert.pem}; do
            [ -r "$_vx_c" ] && { _vx_ca=$_vx_c; break; }
        done
        SSL_CERT_FILE=$_vx_ca "$_vx_bin" run -c "$_vx_conf" </dev/null >/dev/null 2>&1 &
        _vx_pid=$!
        # Listening within 5 s (the port in /proc/net/tcp, state 0A).
        _vx_hex=$(printf '%04X' "$_vx_lp") _vx_w=0
        until grep -q "^ *[0-9]*: 0100007F:$_vx_hex 00000000:0000 0A" /proc/net/tcp 2>/dev/null; do
            _vx_w=$((_vx_w + 1))
            [ "$_vx_w" -le 25 ] && kill -0 "$_vx_pid" 2>/dev/null || { kill "$_vx_pid" 2>/dev/null; rm -f "$_vx_conf" "$_vx_tmp.h" "$_vx_tmp.o"; return 7; }
            sleep 0.2 2>/dev/null || sleep 1
        done
        _vx_h=$_vx_host; [ "$_vx_port" = 443 ] || _vx_h=$_vx_host:$_vx_port
        _vx_local="http://127.0.0.1:$_vx_lp$_vx_path"
        if [ "$_vx_follow" = 0 ]; then
            "$_vf_curl" --noproxy '*' -H "Host: $_vx_h" "$@" "$_vx_local"
            _vx_rc=$?
            kill "$_vx_pid" 2>/dev/null
            rm -f "$_vx_conf"
            return "$_vx_rc"
        fi
        # Following: what curl prints waits until it is known whether this answer is the last.
        (umask 077; : > "$_vx_tmp.h"; : > "$_vx_tmp.o")
        "$_vf_curl" --noproxy '*' -H "Host: $_vx_h" -D "$_vx_tmp.h" "$@" "$_vx_local" > "$_vx_tmp.o"
        _vx_rc=$?
        kill "$_vx_pid" 2>/dev/null
        rm -f "$_vx_conf"
        _vx_next=
        if [ "$_vx_rc" = 0 ] && [ "$_vx_hop" -lt "$_vx_max" ]; then
            _vx_code=$(awk 'NR == 1 {print $2; exit}' "$_vx_tmp.h")
            _vx_loc=$(tr -d '\r' < "$_vx_tmp.h" | sed -n 's/^[Ll][Oo][Cc][Aa][Tt][Ii][Oo][Nn]:[[:space:]]*//p' | tail -n 1)
            case "$_vx_code" in
                301|302|303|307|308)
                    case "$_vx_loc" in
                        https://*) _vx_next=$_vx_loc ;;
                        //*|*://*|'') ;;
                        /*) _vx_next="https://$_vx_h$_vx_loc" ;;
                        *) _vx_next="https://$_vx_h${_vx_path%/*}/$_vx_loc" ;;
                    esac ;;
            esac
        fi
        if [ -z "$_vx_next" ]; then
            case "$_vx_dh" in '') ;; -) cat "$_vx_tmp.h" ;; *) cat "$_vx_tmp.h" > "$_vx_dh" ;; esac
            cat "$_vx_tmp.o"
            rm -f "$_vx_tmp.h" "$_vx_tmp.o"
            return "$_vx_rc"
        fi
        _vx_url=$_vx_next _vx_hop=$((_vx_hop + 1))
    done
}

# vward_https_broken: curl crashed on HTTPS within the hour (vward_fetch noted it). Site checks
# through curl say nothing then: «could not check», never «blocked».
vward_https_broken()
{
    [ -n "$(find "${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}" -mmin -60 2>/dev/null)" ]
}

# Keenetic's running configuration, one line per line.  RCI first: unlike ndmc
# it leaves no session lines in the router's log (checked on a real router).
# ndmc when RCI does not answer.  Nothing is printed until the whole reply parsed.
# _vward_rc_rci: the whole configuration through RCI into _vrc_cfg; fails (and leaves it empty)
# unless the whole reply parsed.
_vward_rc_rci()
{
    _vrc_cfg=
    _vrc_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    [ -n "$_vrc_jq" ] || return 1
    _vrc_cfg=$(vward_rci_get show/running-config 30 |
        "$_vrc_jq" -er '.message | if type == "array" and length > 0 then .[] else error("empty") end' 2>/dev/null) &&
        [ -n "$_vrc_cfg" ] && return 0
    _vrc_cfg=
    return 1
}

vward_running_config()
{
    # Timed here as one read: the RCI request and ndmc inside are not timed again (_VKT_IN).
    vward_uptime_cs; _vrc_t0=$_VCS _VKT_IN=1
    if _vward_rc_rci; then
        _VKT_IN=
        vward_keenetic_timed running-config "$_vrc_t0"
        printf '%s\n' "$_vrc_cfg"
        _vrc_cfg=
        return 0
    fi
    command -v ndmc >/dev/null 2>&1 || { _VKT_IN=; vward_keenetic_timed running-config "$_vrc_t0" failed; return 1; }
    ndmc -c 'show running-config' 2>/dev/null
    _vrc_rc=$? _VKT_IN=
    vward_keenetic_timed running-config "$_vrc_t0" "$([ "$_vrc_rc" = 0 ] || echo failed)"
    return "$_vrc_rc"
}

# «Роутер отвечает медленно» (fix.28.2): every VWARD agent read Keenetic's whole configuration
# for itself, several times a minute, and each read waits for Keenetic's busy configuration
# service. Now the agents that only look share one read: the first asks Keenetic, the others
# take its answer for VWARD_KEENETIC_AGE seconds (they wait for a read under way instead of
# asking again). Whoever changes Keenetic's configuration drops the copy (vward_keenetic_dirty);
# programs that change it read it fresh (vward_running_config). Kept in RAM.
# Age 55 s (01.11.2026, was 20): the minute's agents start seconds apart (vward_spread) and each
# read again after 20 s - about two full reads a minute (1730 Keenetic sessions in 13.5 h, ndm 38 %
# CPU on average); one read now serves the whole minute. A write still drops the copy at once.
# A stand-in ndmc (VWARD_NDMC, the tests) shares no copy unless its own place is given.
_VWARD_KCACHE_OWN=${VWARD_KCACHE:+1}
VWARD_KCACHE=${VWARD_KCACHE:-${VWARD_ROOT_PREFIX:-}/tmp/vward-keenetic}
VWARD_KEENETIC_SLOW_LOG=${VWARD_KEENETIC_SLOW_LOG:-${VWARD_ROOT_PREFIX:-}/opt/var/log/vward/keenetic-slow.log}
VWARD_KEENETIC_CALLS=${VWARD_KEENETIC_CALLS:-${VWARD_ROOT_PREFIX:-}/tmp/vward-keenetic-calls}
VWARD_KEENETIC_SLOWN=${VWARD_KEENETIC_SLOWN:-${VWARD_ROOT_PREFIX:-}/tmp/vward-keenetic-slow}
VWARD_KEENETIC_LAST=${VWARD_KEENETIC_LAST:-${VWARD_ROOT_PREFIX:-}/tmp/vward-keenetic-last}
# ndmc sessions by program (fix.39): every ndmc leaves «Core::Session started/disconnected» in
# Keenetic's own journal (owner's diagnostics 13.11.2026: 2 566 of ~4 000 lines, about 85 an hour,
# the journal held 15 hours), and nothing said whose they were. One directory a program, the
# hours as in VWARD_KEENETIC_CALLS; RAM only.
VWARD_NDMC_CALLS=${VWARD_NDMC_CALLS:-${VWARD_ROOT_PREFIX:-}/tmp/vward-ndmc-calls}

# vward_uptime_cs: _VCS = hundredths of a second since boot (shell built-ins only: every request to
# Keenetic is timed, fix.33.2).
vward_uptime_cs()
{
    _VCS=; read -r _VCS _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    case "$_VCS" in
        *[!0-9.]*|'') _VCS=0 ;;
        *.*) _vcs_f=${_VCS#*.}00; _vcs_f=${_vcs_f%"${_vcs_f#??}"}; _vcs_f=${_vcs_f#0}
             _VCS=$(( ${_VCS%%.*} * 100 + ${_vcs_f:-0} )) ;;
        *) _VCS=$((_VCS * 100)) ;;
    esac
}

# _vward_hour_dot DIR: one dot in the file of this hour of uptime (25 files by the hour, the hour
# on the first line; a file of another hour starts anew). Shell built-ins only, no process.
_vward_hour_dot()
{
    _vhd_h=
    read -r _vhd_h _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    _vhd_h=${_vhd_h%%.*}
    case "$_vhd_h" in ''|*[!0-9]*) return 0 ;; esac
    _vhd_h=$((_vhd_h / 3600)) _vhd_fh=
    [ -d "$1" ] || mkdir -p "$1" 2>/dev/null
    read -r _vhd_fh 2>/dev/null < "$1/$((_vhd_h % 25))"
    [ "$_vhd_fh" = "$_vhd_h" ] || printf '%s\n' "$_vhd_h" 2>/dev/null > "$1/$((_vhd_h % 25))"
    printf . 2>/dev/null >> "$1/$((_vhd_h % 25))"
}

# _vward_ndmc_count: one ndmc session counted for the program that opens it (its file name).
_vward_ndmc_count()
{
    _vnc_p=${0##*/}
    case "$_vnc_p" in ''|.*|*[!A-Za-z0-9._-]*) _vnc_p=other ;; esac
    _vward_hour_dot "$VWARD_NDMC_CALLS/$_vnc_p"
}

# vward_hour_sum DIR FROM TO: the dots of the files of DIR whose hour of uptime is FROM..TO, in
# _VHS. Each file is read by itself: it does not end with a newline, so the files read together
# («cat DIR/*») glue the next file's hour to the dots before it and every hour counts as the first.
vward_hour_sum()
{
    _VHS=0
    for _vhs_f in "$1"/*; do
        [ -f "$_vhs_f" ] || continue
        _vhs_h= _vhs_d=
        { read -r _vhs_h; read -r _vhs_d; } 2>/dev/null < "$_vhs_f"
        case "$_vhs_h" in ''|*[!0-9]*) continue ;; esac
        [ "$_vhs_h" -ge "$2" ] && [ "$_vhs_h" -le "$3" ] || continue
        _VHS=$((_VHS + ${#_vhs_d}))
    done
}

# vward_ndmc_calls_report: «PROGRAM THIS_HOUR LAST_HOUR LAST_24_HOURS» a line - the ndmc sessions
# each program opened in the hour of uptime now (not yet whole), in the whole hour before it, and
# in the last 24 hours of uptime. Programs with none in 24 hours are left out.
vward_ndmc_calls_report()
{
    _vnr_up=
    read -r _vnr_up _ 2>/dev/null < "${VWARD_UPTIME_FILE:-/proc/uptime}"
    _vnr_up=${_vnr_up%%.*}
    case "$_vnr_up" in ''|*[!0-9]*) return 0 ;; esac
    _vnr_h=$((_vnr_up / 3600))
    for _vnr_d in "$VWARD_NDMC_CALLS"/*; do
        [ -d "$_vnr_d" ] || continue
        vward_hour_sum "$_vnr_d" $((_vnr_h - 23)) "$_vnr_h"; _vnr_day=$_VHS
        [ "$_vnr_day" -gt 0 ] || continue
        vward_hour_sum "$_vnr_d" "$_vnr_h" "$_vnr_h"; _vnr_now=$_VHS
        vward_hour_sum "$_vnr_d" $((_vnr_h - 1)) $((_vnr_h - 1))
        printf '%s %d %d %d\n' "${_vnr_d##*/}" "$_vnr_now" "$_VHS" "$_vnr_day"
    done
}

# vward_keenetic_timed WHAT T0 [STATUS]: every request to Keenetic (RCI, ndmc) counted by the hour
# (VWARD_KEENETIC_CALLS), and one that took VWARD_KEENETIC_SLOW seconds (1) or more, or ended with
# STATUS (no answer), counted as slow (VWARD_KEENETIC_SLOWN) and written into the journal «who
# waited»: time, the agent, the program, what it asked, seconds, STATUS or ok (the last 500 kept).
# T0 from vward_uptime_cs. VWARD_KEENETIC_TIMING=0 (device.conf) keeps only the old 3 s journal.
vward_keenetic_timed()
{
    [ -z "${_VKT_IN:-}" ] || return 0
    vward_uptime_cs
    _vkt_cs=$((_VCS - $2))
    [ "$_vkt_cs" -ge 0 ] || _vkt_cs=0
    _vkt_slow=${VWARD_KEENETIC_SLOW:-1}
    if [ "${VWARD_KEENETIC_TIMING:-1}" = 1 ]; then
        _vward_hour_dot "$VWARD_KEENETIC_CALLS"
        # The last request: when (seconds of uptime) and how long, for vward_keenetic_busy.
        # No answer at all counts as busy.
        _vkt_b=$_vkt_cs
        [ -z "${3:-}" ] || [ "$_vkt_b" -ge 200 ] || _vkt_b=200
        printf '%s %s\n' "$((_VCS / 100))" "$_vkt_b" 2>/dev/null > "$VWARD_KEENETIC_LAST"
    else
        _vkt_slow=${VWARD_KEENETIC_SLOW:-3}
    fi
    [ "$_vkt_cs" -ge $((_vkt_slow * 100)) ] || [ -n "${3:-}" ] || return 0
    [ "${VWARD_KEENETIC_TIMING:-1}" != 1 ] || _vward_hour_dot "$VWARD_KEENETIC_SLOWN"
    mkdir -p "${VWARD_KEENETIC_SLOW_LOG%/*}" 2>/dev/null
    # Addresses of DoH servers are not for the journal.
    case "$1" in *://*) _vkt_w=$(printf '%s' "$1" | sed 's#[a-z]*://[^ ]*#<url>#g') ;; *) _vkt_w=$1 ;; esac
    printf '%s|%s|%s|%s|%d.%02d|%s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "${VWARD_ACTOR:-${0##*/}}" "${0##*/}" \
        "$(printf '%s' "$_vkt_w" | tr '|\n\r' '   ' | cut -c1-80)" $((_vkt_cs / 100)) $((_vkt_cs % 100)) "${3:-ok}" \
        >> "$VWARD_KEENETIC_SLOW_LOG" 2>/dev/null || return 0
    [ "$(wc -l < "$VWARD_KEENETIC_SLOW_LOG")" -le 600 ] ||
        { tail -n 500 "$VWARD_KEENETIC_SLOW_LOG" > "$VWARD_KEENETIC_SLOW_LOG.$$" && mv -f "$VWARD_KEENETIC_SLOW_LOG.$$" "$VWARD_KEENETIC_SLOW_LOG"; } 2>/dev/null
    return 0
}

# OLD native writers are fenced only after common state exists. Ordinary boot
# must not create a routing intention, and read-only diagnostics stay available
# even during incomplete migration or a persistent unknown operation.
vward_routing_installed_load() {
    _vrng_lib=${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}
    _vrng_lib=${_vrng_lib%/*}/vward-routing-loader.sh
    [ -f "$_vrng_lib" ] && [ ! -L "$_vrng_lib" ] && [ -O "$_vrng_lib" ] && [ -r "$_vrng_lib" ] || return 75
    # shellcheck source=/dev/null
    . "$_vrng_lib" || return 75
    vward_routing_modules_load "${_vrng_lib%/*}"
}
vward_routing_ndmc_gate() {
    _vrng_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    [ -e "$_vrng_root" ] || [ -L "$_vrng_root" ] || return 0
    [ "$#" -eq 2 ] && [ "$1" = -c ] || return 75
    case $2 in 'show running-config'|'show ip name-server') return 0 ;; esac
    vward_routing_installed_load || return 75
    vward_routing_native_admit "$2"
}
vward_routing_scope_gate() {
    _vrsg_root=${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/routing
    [ -e "$_vrsg_root" ] || [ -L "$_vrsg_root" ] || return 0
    [ "$#" -eq 2 ] || return 75
    vward_routing_installed_load || return 75
    vward_routing_scope_admit "$1" "$2"
}

# Every ndmc of the programs that load this library is timed the same way (fix.33.2, WP-A: who
# keeps Keenetic busy). Only where Keenetic's ndmc is a program, so «command -v ndmc» still says
# whether there is one; a stand-in named by VWARD_NDMC (the tests) is called by its path and stays
# as it is.
case "$(command -v ndmc 2>/dev/null)" in
    /*)
        ndmc()
        {
            vward_routing_ndmc_gate "$@" || return $?
            [ "${VWARD_KEENETIC_TIMING:-1}" = 1 ] || { command ndmc "$@"; return; }
            _vward_ndmc_count
            vward_uptime_cs; _vnd_t0=$_VCS
            command ndmc "$@"
            _vnd_rc=$?
            # A refused command is an answer; a killed or missing ndmc is none.
            _vnd_st=; [ "$_vnd_rc" -lt 126 ] || _vnd_st=rc=$_vnd_rc
            vward_keenetic_timed "ndmc:$*" "$_vnd_t0" "$_vnd_st"
            # A command that may change the configuration drops the shared copy (fix.33.2, WP-C):
            # the agents reading it within its age see the change.
            case "$*" in "-c show "*|"-c system configuration save"*) ;; *) vward_keenetic_dirty ;; esac
            return "$_vnd_rc"
        }
        ;;
esac

vward_keenetic_dirty() { [ ! -e "$VWARD_KCACHE/running-config" ] || rm -f "$VWARD_KCACHE/running-config" 2>/dev/null; return 0; }

# _vward_kc_fresh AGE: the shared copy is younger than AGE seconds.
_vward_kc_fresh()
{
    [ -s "$VWARD_KCACHE/running-config" ] || return 1
    _vkf_m=$(date -r "$VWARD_KCACHE/running-config" +%s 2>/dev/null) || return 1
    _vkf_d=$(( $(date +%s) - _vkf_m ))
    [ "$_vkf_d" -ge 0 ] && [ "$_vkf_d" -lt "$1" ]
}

# ---- Narrow reads of Keenetic's configuration (owner 08.11) -----------------------------------
# A whole «show running-config» took 5.5 s through RCI and 12.7 s through ndmc on the Viva; the
# subtrees VWARD reads take 0.04-0.13 s. vward_keenetic_part PART prints the lines of one part in
# the form of running-config, so the agents' parsers stay as they are:
#   groups       object-group fqdn NAME / description / include / exclude / !   (rci object-group/fqdn)
#   dnsproxy     dns-proxy / route object-group ... / https upstream ... / !    (rci dns-proxy)
#   nameservers  ip name-server ADDRESS [DOMAIN] [on IFACE]                     (rci ip/name-server)
#   iproutes     ip route NET MASK TARGET [auto]                                (rci ip/route)
# Proven, not assumed: the first use of a part in a boot compares it with the same lines of the
# whole configuration (the shared copy); a difference (once more after a fresh read, a change may
# fall between) makes that part read whole until the next boot, logged once. VWARD_KEENETIC_NARROW=0:
# always whole. Verdicts in RAM (VWARD_KPART).
VWARD_KPART=${VWARD_KPART:-${VWARD_ROOT_PREFIX:-}/tmp/vward-keenetic-part}

_vward_kpart_jq()
{
    case "$1" in
        groups) printf '%s' '
            (if type == "object" and (keys | length) == 1 and has("fqdn") then .fqdn else . end) as $g
            | (if ($g | type) == "object" then [$g | to_entries[] | {n: .key, b: .value}]
               elif ($g | type) == "array" then [$g[] | {n: .name, b: .}] else error("shape") end)
            | .[] | select((.n | type) == "string")
            | "object-group fqdn \(.n)",
              (.b | if type != "object" then empty else
                 (if (.description | type) == "string" and .description != "" then "    description \(.description)" else empty end),
                 ((.include // []) | (if type == "array" then .[] else . end)
                    | (if type == "string" then . else (.address // .fqdn // .name // .domain // empty) end) | "    include \(.)"),
                 ((.exclude // []) | (if type == "array" then .[] else . end)
                    | (if type == "string" then . else (.address // .fqdn // .name // .domain // empty) end) | "    exclude \(.)")
               end),
              "!"' ;;
        dnsproxy) printf '%s' '
            if type != "object" then error("shape") else . end
            | "dns-proxy",
              ((.route // []) | (if type == "array" then .[] else . end) | select(type == "object")
                 | "    route object-group \(.["object-group"] // .group // .name) \(.interface // .target // .gateway)"
                   + (if .auto == true then " auto" else "" end) + (if .reject == true then " reject" else "" end)),
              ((.https.upstream // []) | (if type == "array" then .[] else . end) | select(type == "object")
                 | "    https upstream \(.url // .address)"
                   + (if (.format | type) == "string" then " \(.format)" else "" end)
                   + (if ((.on // .interface) | type) == "string" then " on \(.on // .interface)" else "" end)
                   + (if (.domain | type) == "string" then " domain \(.domain)" else "" end)),
              "!"' ;;
        nameservers) printf '%s' '
            (if type == "object" then (.["name-server"] // .server // .servers // [.]) else . end)
            | (if type == "array" then .[] else error("shape") end) | select(type == "object")
            | ((.address // .server // .ip) | tostring) as $a
            | (if (.port | type) == "number" or (.port | type) == "string" then "\($a):\(.port)" else $a end) as $h
            | "ip name-server \($h)" + (if (.domain | type) == "string" and .domain != "" then " \(.domain)" else "" end)
              + (if ((.interface // .on) | type) == "string" then " on \(.interface // .on)" else "" end)' ;;
        iproutes) printf '%s' '
            (if type == "object" then (.route // .routes // [.]) else . end)
            | (if type == "array" then .[] else error("shape") end) | select(type == "object")
            | (.network // .address // .host) as $n
            | "ip route \($n)" + (if (.mask | type) == "string" then " \(.mask)" else "" end)
              + " \(.interface // .gateway)" + (if .auto == true then " auto" else "" end)' ;;
        *) return 1 ;;
    esac
}

# _vward_kpart_lines PART: the lines of PART in a whole configuration on stdin, canonical: no
# indentation, no empty "" token, a description without its quotes, sorted, unique.
_vward_kpart_lines()
{
    awk -v p="$1" '
        /^[^ \t!]/ {ctx = ""; if ($1 == "object-group" && $2 == "fqdn") ctx = "g"; else if ($1 == "dns-proxy" && NF == 1) ctx = "d"}
        /^!/ {ctx = ""}
        {l = $0; sub(/^[ \t]+/, "", l); sub(/[ \t]+$/, "", l); gsub(/ ""/, "", l)
         if (l ~ /^description "/ && l ~ /"$/) l = "description " substr(l, 14, length(l) - 14)
         if (p == "groups" && ctx == "g" && (l ~ /^object-group fqdn / || l ~ /^(include|exclude|description) /)) print l
         else if (p == "dnsproxy" && ctx == "d" && (l ~ /^route object-group / || l ~ /^https upstream /)) print l
         else if (p == "nameservers" && l ~ /^ip name-server /) print l
         else if (p == "iproutes" && l ~ /^ip route /) print l}' | LC_ALL=C sort -u
}

# For writes, a boot parity marker alone is insufficient if today's RCI
# reply silently drops malformed rows in the presentation converter. Admit
# only known, unambiguous row shapes; anything else falls back to fresh NDMC.
# Entware jq may have no Oniguruma: use code-point checks, not regex builtins.
_vward_kpart_strict_jq()
{
    case "$1" in
        groups) printf '%s' '
            def alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
            def basechar: alnum or .==46 or .==95 or .==45;
            def token: type=="string" and length>0 and length<=64 and all(explode[];basechar);
            def name: type=="string" and length>0 and length<=253 and all(explode[];basechar or .==42);
            def member: if type=="string" then name else
                type=="object" and (keys|length)==1 and (keys[0]|IN("address","fqdn","name","domain")) and (.[]|name) end;
            def members: if type=="array" then all(.[];member) else member end;
            (if type=="object" and (keys|length)==1 and has("fqdn") then .fqdn else . end) as $g
            | (if ($g|type)=="object" then [$g|to_entries[]|{n:.key,b:.value}]
               elif ($g|type)=="array" then [$g[]|{n:.name,b:.}] else error("shape") end) as $r
            | ($r|length)<=256 and ($r|map(.n|ascii_downcase)|unique|length)==($r|length)
              and all($r[]; (.n|token) and (.b|type)=="object" and
                (.b|keys|all(.[];IN("name","description","include","exclude"))) and
                ((.b|has("name")|not) or .b.name==.n) and
                ((.b|has("description")|not) or (.b.description|type)=="string" and (.b.description|all(explode[]; .!=13 and .!=10))) and
                ((.b|has("include")|not) or (.b.include|members)) and
                ((.b|has("exclude")|not) or (.b.exclude|members)))' ;;
        dnsproxy) printf '%s' '
            def alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
            def token: type=="string" and length>0 and length<=64 and all(explode[];alnum or .==46 or .==95 or .==58 or .==45);
            type=="object" and has("route") and (has("error")|not) and (has("message")|not) and (has("status")|not) and (has("code")|not) and
            (.["route"] | (if type=="array" then . elif type=="object" then [.] else error("shape") end)
              | length<=256 and all(.[]; type=="object" and
                (keys|all(.[];IN("object-group","group","name","interface","target","gateway","auto","reject","index","comment"))) and
                ((has("index")|not) or (.index|type)=="string" and (.index|length==32 and all(explode[]; (.>=48 and .<=57) or (.>=65 and .<=70) or (.>=97 and .<=102)))) and
                ((has("comment")|not) or (.comment|type)=="string" and .comment=="") and
                ([. as $x | ["object-group","group","name"][] | select(. as $key | $x|has($key))]|length)==1 and
                ([. as $x | ["interface","target","gateway"][] | select(. as $key | $x|has($key))]|length)==1 and
                (.["object-group"] // .group // .name | token) and (.interface // .target // .gateway | token) and
                ((has("auto")|not) or (.auto|type)=="boolean") and ((has("reject")|not) or (.reject|type)=="boolean"))
              and ([.[]|select(has("index"))|.index|ascii_downcase] | length== (unique|length))
              and (group_by( (.["object-group"] // .group // .name)|ascii_downcase ) |
                all(.[]; length==1 or all(.[]; (has("index") or has("comment"))|not))))' ;;
        *) return 1 ;;
    esac
}

# Validate uniqueness and one complete root using jq's raw path stream.
# Bound the work; on malformed, duplicate or oversized responses fail closed.
_vward_kpart_dnsproxy_unique()
{
    "$1" --stream -ne '
        reduce inputs as $e ({seen:{},active:[],roots:0,n:0};
            .n+=1 | if .n>8192 or ($e[0]|length)>64 then error("limit") else . end
            | $e[0] as $p
            | if ($e|length)==2 then
                if ($p|length)==0 then .roots+=1 | .active=[]
                else .active as $a
                | reduce range(1;($p|length)+1) as $i (.;
                    ($p[:$i]) as $key
                    | if $key==$a[:$i] and ($a|length)>=$i then .
                      elif .seen[($key|tojson)] then error("duplicate")
                      else .seen[($key|tojson)]=true end)
                | .active=$p[:-1]
                end
              elif ($e|length)==1 then
                if ($p|length)==1 then .roots+=1 | .active=[]
                else .active=$p[:-2] end
              else error("shape") end)
        | .roots==1' >/dev/null 2>&1
}

# _vward_kpart_narrow PART: the part through its RCI subtree (lines as running-config), or 1.
_vward_kpart_narrow()
{
    _vkn_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    [ -n "$_vkn_jq" ] || return 1
    case "$1" in groups) _vkn_p=object-group/fqdn ;; dnsproxy) _vkn_p=dns-proxy ;; nameservers) _vkn_p=ip/name-server ;; iproutes) _vkn_p=ip/route ;; *) return 1 ;; esac
    # The answer first: a failed or empty read is no part (never an empty part with success).
    _vkn_raw=$(vward_rci_get "$_vkn_p" 15) && [ -n "$_vkn_raw" ] || { _vkn_raw=; return 1; }
    if [ "${2:-}" = strict ]; then
        if [ "$1" = dnsproxy ]; then
            printf '%s\n' "$_vkn_raw" | _vward_kpart_dnsproxy_unique "$_vkn_jq" || { _vkn_raw=; return 1; }
        fi
        printf '%s\n' "$_vkn_raw" | "$_vkn_jq" -e "$(_vward_kpart_strict_jq "$1")" >/dev/null 2>&1 || { _vkn_raw=; return 1; }
    fi
    _vkn_filter=$(_vward_kpart_jq "$1") || return 1
    # The strict route proof contains routes only. Unrelated HTTPS/DoH fields
    # must not inject text into the route parser or influence its verdict.
    if [ "${2:-}" = strict ] && [ "$1" = dnsproxy ]; then _vkn_filter="del(.https) | $_vkn_filter"; fi
    _vkn_out=$(printf '%s\n' "$_vkn_raw" | "$_vkn_jq" -r "$_vkn_filter" 2>/dev/null) || { _vkn_raw=; return 1; }
    _vkn_raw=
    printf '%s\n' "$_vkn_out"
    _vkn_out=
}

# vward_keenetic_part PART [verified]: one RCI section. With verified, a missing
# parity result returns 3 without starting a full read to establish parity.
vward_keenetic_part()
{
    case "$1" in groups|dnsproxy|nameservers|iproutes) ;; *) return 2 ;; esac
    [ "${VWARD_KEENETIC_NARROW:-1}" = 1 ] && [ ! -e "$VWARD_KPART/$1.bad" ] || return 3
    if [ -e "$VWARD_KPART/$1.ok" ]; then
        if [ "${2:-}" = verified-strict ]; then _vward_kpart_narrow "$1" strict && return 0
        else _vward_kpart_narrow "$1" && return 0; fi
        return 3
    fi
    case ${2:-} in verified|verified-strict) return 3 ;; esac
    # First use this boot: proven against the whole configuration (the shared copy).
    mkdir -p "$VWARD_KPART" 2>/dev/null
    _vkp_n=$(_vward_kpart_narrow "$1") || return 3
    _vkp_a=$(printf '%s\n' "$_vkp_n" | _vward_kpart_lines "$1")
    _vkp_w=$(vward_keenetic_config) || return 3
    [ -n "$_vkp_w" ] || return 3
    _vkp_b=$(printf '%s\n' "$_vkp_w" | _vward_kpart_lines "$1")
    if [ "$_vkp_a" != "$_vkp_b" ]; then
        # A change may have fallen between the two reads: once more, both fresh.
        vward_keenetic_dirty
        _vkp_n=$(_vward_kpart_narrow "$1") || return 3
        _vkp_a=$(printf '%s\n' "$_vkp_n" | _vward_kpart_lines "$1")
        _vkp_w=$(vward_keenetic_config) || return 3
        _vkp_b=$(printf '%s\n' "$_vkp_w" | _vward_kpart_lines "$1")
    fi
    _vkp_w=
    if [ "$_vkp_a" = "$_vkp_b" ]; then
        : > "$VWARD_KPART/$1.ok" 2>/dev/null
        printf '%s\n' "$_vkp_n"
        return 0
    fi
    printf '%s|narrow=%s|whole=%s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$(printf '%s\n' "$_vkp_a" | grep -c .)" \
        "$(printf '%s\n' "$_vkp_b" | grep -c .)" > "$VWARD_KPART/$1.bad" 2>/dev/null
    return 3
}

# vward_keenetic_parts PART...: the parts, each through RCI; when any is not proven, the whole
# configuration once instead (the shared copy, as before).
vward_keenetic_parts()
{
    _vkps_out=
    for _vkps in "$@"; do
        _vkps_one=$(vward_keenetic_part "$_vkps") || { _vkps_out=; vward_keenetic_config; return; }
        _vkps_out="$_vkps_out$_vkps_one
"
    done
    printf '%s' "$_vkps_out"
    _vkps_out=
}

# vward_keenetic_config [AGE]: Keenetic's running configuration (ndmc text, no CR), shared.
vward_keenetic_config()
{
    _vkc_age=${1:-${VWARD_KEENETIC_AGE:-55}}
    if [ -n "${VWARD_NDMC:-}" ] && [ -z "$_VWARD_KCACHE_OWN" ]; then
        "$VWARD_NDMC" -c 'show running-config' 2>/dev/null | tr -d '\r'
        return
    fi
    # The copy may be dropped (vward_keenetic_dirty) between «fresh» and «read»: only a copy that
    # opened is an answer, else Keenetic is read again - never an empty answer with success
    # (CI #792 api-load). An opened file stays whole even when it is removed meanwhile.
    _vward_kc_fresh "$_vkc_age" && cat "$VWARD_KCACHE/running-config" 2>/dev/null && return 0
    mkdir -p "$VWARD_KCACHE" 2>/dev/null || return 1
    # $$ is inherited by subshells; the builtin opens /proc/self for this actual reader.
    read -r _vkc_pid _ < /proc/self/stat 2>/dev/null || _vkc_pid=$$
    _vkc_lease="$VWARD_KCACHE/lock/owner.$_vkc_pid"
    _vkc_own=0 _vkc_w=0
    while :; do
        if mkdir "$VWARD_KCACHE/lock" 2>/dev/null; then
            # A concurrent stale-directory reaper may have removed the empty directory.
            # In that case refuse this read, never continue without a proven lease.
            printf '%s\n' "$_vkc_pid" 2>/dev/null > "$_vkc_lease" || return 1
            # A delayed reaper can replace the empty directory before publication.
            # A lease published into another reader's directory is not exclusive.
            _vkc_exclusive=1
            for _vkc_peer in "$VWARD_KCACHE/lock"/owner.*; do
                [ "$_vkc_peer" = "$_vkc_lease" ] || _vkc_exclusive=0
            done
            if [ "$_vkc_exclusive" = 1 ]; then
                _vkc_own=1
                break
            fi
            rm -f "$_vkc_lease"
        fi
        # Remove only the exact dead owner's file. Two reapers cannot unlink a new
        # reader's lease; rmdir succeeds only while the directory is empty.
        _vkc_dead=0
        for _vkc_f in "$VWARD_KCACHE/lock"/owner.*; do
            _vkc_old=${_vkc_f##*/owner.}
            case "$_vkc_old" in ''|*[!0-9]*) continue ;; esac
            if ! kill -0 "$_vkc_old" 2>/dev/null; then
                rm -f "$_vkc_f"
                _vkc_dead=1
            fi
        done
        if [ "$_vkc_dead" = 1 ]; then
            rmdir "$VWARD_KCACHE/lock" 2>/dev/null
            continue
        fi
        # A read under way: its answer, at most 35 s later; a lock older than a minute is left over.
        [ -n "$(find "$VWARD_KCACHE/lock" -maxdepth 0 -mmin -1 2>/dev/null)" ] ||
            { if rmdir "$VWARD_KCACHE/lock" 2>/dev/null; then continue; fi; }
        [ "$_vkc_w" -lt 35 ] || break
        sleep 1; _vkc_w=$((_vkc_w + 1))
        _vward_kc_fresh "$_vkc_age" && cat "$VWARD_KCACHE/running-config" 2>/dev/null && return 0
    done
    # The reader before us may have just finished: its answer then.
    if [ "$_vkc_own" = 1 ] && _vward_kc_fresh "$_vkc_age" && cat "$VWARD_KCACHE/running-config" 2>/dev/null; then
        rm -f "$_vkc_lease"
        rmdir "$VWARD_KCACHE/lock" 2>/dev/null
        return 0
    fi
    vward_uptime_cs; _vkc_t0=$_VCS _VKT_IN=1
    # RCI first (fix.39), as vward_running_config reads: no session line in Keenetic's journal
    # (before, every renewal of the copy - about one a minute - was an ndmc session) and less than
    # half the time (5.5 s against 12.7 s on a Viva, 08.11). ndmc when RCI gives no whole answer;
    # a stand-in ndmc (the tests) is asked itself. VWARD_KEENETIC_CONFIG_RCI=0: ndmc as before.
    if [ "${VWARD_KEENETIC_CONFIG_RCI:-1}" = 1 ] && [ -z "${VWARD_NDMC:-}" ] && _vward_rc_rci; then
        # jq's lines carry no CR: written as they are, no process more than the ndmc read took.
        printf '%s\n' "$_vrc_cfg" > "$VWARD_KCACHE/running-config.$_vkc_pid"
        _vrc_cfg=
    else
        "${VWARD_NDMC:-ndmc}" -c 'show running-config' 2>/dev/null | tr -d '\r' > "$VWARD_KCACHE/running-config.$_vkc_pid"
    fi
    _VKT_IN=
    if [ -s "$VWARD_KCACHE/running-config.$_vkc_pid" ]; then
        vward_keenetic_timed running-config "$_vkc_t0"
        # Its own read is answered from its own file, before it is shared: a drop right after
        # publishing cannot take the answer away.
        cat "$VWARD_KCACHE/running-config.$_vkc_pid"
        mv -f "$VWARD_KCACHE/running-config.$_vkc_pid" "$VWARD_KCACHE/running-config"
        [ "$_vkc_own" = 0 ] || rm -f "$_vkc_lease"
        rmdir "$VWARD_KCACHE/lock" 2>/dev/null
        return 0
    fi
    vward_keenetic_timed running-config "$_vkc_t0" failed
    rm -f "$VWARD_KCACHE/running-config.$_vkc_pid"
    [ "$_vkc_own" = 0 ] || { rm -f "$_vkc_lease"; rmdir "$VWARD_KCACHE/lock" 2>/dev/null; }
    return 1
}

# State of one Keenetic interface as four lines: state, link, online (yes/no),
# seconds since the last handshake (empty when unknown).  RCI first, ndmc
# only when RCI does not answer, as in vward_running_config.
# vward_interface_state NAME: four lines - on/off in Keenetic, link, peer online, handshake age.
# On/off is Keenetic's own switch (the «conf» layer, `down` in the settings), not `state`: an
# OpkgTun's `state` is the adapter its program keeps up, «up» even while Keenetic has the
# tunnel switched off and routes nothing into it (VLESS, a Viva 2026-10-12).
vward_interface_state()
{
    vward_valid_ndm_name "$1" || return 1
    _vis_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    if [ -n "$_vis_jq" ] &&
       _vis_out=$(vward_rci_get "show/interface?name=$1" 5 |
           "$_vis_jq" -er '
               select(type == "object" and has("state")) |
               ([.. | objects | select(has("online")) | .online][0]) as $on |
               ([.. | objects | select(has("last-handshake")) | .["last-handshake"]][0]) as $hs |
               (if ((.summary.layer.conf // "") | tostring) == "disabled" then "down" else (.state | tostring) end),
               ((.link // "") | tostring),
               (if $on == true or $on == "yes" then "yes" elif $on == null then "" else "no" end),
               (($hs // "") | tostring)' 2>/dev/null) &&
       [ -n "$_vis_out" ]; then
        printf '%s\n' "$_vis_out"
        return 0
    fi
    command -v ndmc >/dev/null 2>&1 || return 1
    ndmc -c "show interface $1" 2>/dev/null | awk '
        /^[[:space:]]*state:/ && s == "" {s = $2}
        /^[[:space:]]*conf:/ && $2 == "disabled" {off = 1}
        /^[[:space:]]*link:/ && l == "" {l = $2}
        /^[[:space:]]*online:/ && o == "" {o = $2}
        /last-handshake:/ && h == "" {h = $2}
        END {if (s == "") exit 1; print (off ? "down" : s); print l; print o; print h}'
}

# Device map records (tab separated), built from Keenetic RCI and running-config:
#   I <ndm-name> <type> <kernel-name> <security-level>
#   R <object-group> <route-target>
#   S <static-route-target>
vward_build_device_map()
{
    _vp_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    [ -n "$_vp_jq" ] || return 1

    _vp_ifaces=$(vward_rci_get show/interface 4) || return 1
    _vp_list=$(printf '%s\n' "$_vp_ifaces" | "$_vp_jq" -r '
        to_entries[] | select(.value | type == "object") |
        [.key, (.value.type // "-"), (.value["security-level"] // "-")] | @tsv
    ' 2>/dev/null) || return 1
    [ -n "$_vp_list" ] || return 1

    _vp_tab=$(printf '\t')
    printf '%s\n' "$_vp_list" | head -n 128 |
    while IFS="$_vp_tab" read -r _vp_ndm _vp_type _vp_level
    do
        vward_valid_ndm_name "$_vp_ndm" || continue
        # Switch ports share their parent's kernel name and would make it ambiguous.
        [ "$_vp_type" = Port ] && continue
        vward_valid_ndm_name "$_vp_type" || _vp_type=-
        vward_valid_ndm_name "$_vp_level" || _vp_level=-
        _vp_sys=$(vward_rci_get "show/interface/system-name?name=$_vp_ndm" 3 |
            "$_vp_jq" -r '
                if type == "string" then .
                elif type == "object" then (.["system-name"] // .name // empty)
                else empty end
            ' 2>/dev/null)
        vward_valid_ifname "$_vp_sys" || _vp_sys=-
        printf 'I\t%s\t%s\t%s\t%s\n' "$_vp_ndm" "$_vp_type" "$_vp_sys" "$_vp_level"
    done

    # Only a look: the copy the agents share (fix.33.2, WP-C; every 5 minutes the agent that found
    # the map old read the whole configuration for itself - with the route upkeep, the peaks).
    # VWARD_MAP_SHARED_CONFIG=0, or a stand-in ndmc that shares nothing (the tests): a fresh read.
    if [ "${VWARD_MAP_SHARED_CONFIG:-1}" = 1 ] && { [ -z "${VWARD_NDMC:-}" ] || [ -n "$_VWARD_KCACHE_OWN" ]; }; then
        vward_keenetic_config 2>/dev/null || vward_running_config
    else
        vward_running_config
    fi | awk '
        $1=="route" && $2=="object-group" && NF>=4 {print "R\t" $3 "\t" $4}
        # A route to one address has no mask («ip route 192.0.2.1 OpkgTun2 auto»).
        $1=="ip" && $2=="route" && $3 ~ /^[0-9]/ && NF>=4 {print "S\t" ($4 ~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$/ ? $5 : $4)}
    '
}

vward_map_filter()
{
    awk -F '\t' '
        {for (i=1;i<=NF;i++) if ($i !~ /^[A-Za-z0-9_.\/:-]+$/) next}
        $1=="I" && $3=="Port" {next}
        ($1=="I" && NF==5) || ($1=="R" && NF==3) || ($1=="S" && NF==2)
    '
}

_vward_device_map_target()
{
    [ ! -L "$VWARD_DEVICE_MAP_CACHE" ] || return 1
    [ -e "$VWARD_DEVICE_MAP_CACHE" ] || return 0
    [ -f "$VWARD_DEVICE_MAP_CACHE" ] && [ -O "$VWARD_DEVICE_MAP_CACHE" ] || return 1
    LC_ALL=C ls -ld "$VWARD_DEVICE_MAP_CACHE" 2>/dev/null |
        awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}'
}

_vward_device_map_cached()
{
    [ -f "$VWARD_DEVICE_MAP_CACHE" ] && [ -s "$VWARD_DEVICE_MAP_CACHE" ] &&
        _vward_device_map_target || return 1
    _vdm_now=${1:-}
    case "$_vdm_now" in ''|*[!0-9]*) _vdm_now=$(date +%s) || return 1 ;; esac
    _vdm_at=$(date -r "$VWARD_DEVICE_MAP_CACHE" +%s 2>/dev/null) || return 1
    _vdm_age=$((_vdm_now - _vdm_at))
    [ "$_vdm_age" -ge 0 ] && [ "$_vdm_age" -lt "$VWARD_DEVICE_MAP_TTL" ] || return 1
    _vdm_rows=$(vward_map_filter < "$VWARD_DEVICE_MAP_CACHE" 2>/dev/null) || return 1
    printf '%s\n' "$_vdm_rows" | grep -q '^I[[:space:]]' || return 1
    printf '%s\n' "$_vdm_rows"
}

# Cancel publication before dropping the shared answer. The builder opens
# its file before reading Keenetic and cannot recreate it after this unlink.
vward_device_map_invalidate()
{
    _vward_device_map_target || return 1
    _vdm_dir=$VWARD_DEVICE_MAP_CACHE.refresh
    if [ -d "$_vdm_dir" ] && [ ! -L "$_vdm_dir" ] && [ -O "$_vdm_dir" ]; then
        rm -f "$_vdm_dir/map.new" "$VWARD_DEVICE_MAP_CACHE"
    else
        rm -f "$VWARD_DEVICE_MAP_CACHE"
    fi
}

_vward_device_map_build()
{
    {
        _vdm_map=$(vward_build_device_map | vward_map_filter)
        printf '%s\n' "$_vdm_map" | grep -q '^I' || return 1
        printf '%s\n' "$_vdm_map"
    } > "$1" || return 1
    _vward_device_map_target || return 1
    mv -fT "$1" "$VWARD_DEVICE_MAP_CACHE" 2>/dev/null || return 1
    printf '%s\n' "$_vdm_map"
}

# The live routing coordinator has a unique, owner-only observation
# directory. Do not spend a shared admission election on that private map.
vward_device_map_private()
(
    _vdm_parent=${VWARD_DEVICE_MAP_CACHE%/*}
    [ -n "$_vdm_parent" ] && [ -d "$_vdm_parent" ] && [ ! -L "$_vdm_parent" ] && [ -O "$_vdm_parent" ] || return 1
    LC_ALL=C ls -ld "$_vdm_parent" 2>/dev/null |
        awk 'NR==1 && substr($1,1,10)=="drwx------" {ok=1} END{exit !ok}' || return 1
    _vward_device_map_target || return 1
    umask 077
    _vdm_tmp=$(mktemp "$VWARD_DEVICE_MAP_CACHE.XXXXXX") || return 1
    trap 'rm -f "$_vdm_tmp"' EXIT
    _vward_device_map_build "$_vdm_tmp"
)

_vward_device_map_refresh()
(
    _vward_device_map_target || return 1
    umask 077
    _vdm_lib=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
    if ! command -v vward_lock_take >/dev/null 2>&1 && [ -r "$_vdm_lib" ]; then
        . "$_vdm_lib"
    fi
    if ! command -v vward_lock_take >/dev/null 2>&1; then
        # install.sh downloads just this library and uses a private cache.
        _vdm_tmp=$(mktemp "$VWARD_DEVICE_MAP_CACHE.XXXXXX") || return 1
        trap 'rm -f "$_vdm_tmp"' EXIT
        _vward_device_map_build "$_vdm_tmp"
        return
    fi

    _vdm_lock=$VWARD_DEVICE_MAP_CACHE.refresh
    case "$_vdm_lock" in /*) ;; *) _vdm_lock=$PWD/$_vdm_lock ;; esac
    _vdm_wait=0
    while :; do
        # A caller's VWARD_NOW can predate the other reader's completed map.
        _vward_device_map_cached && return 0
        if { [ ! -d "$_vdm_lock" ] || vward_lock_stale "$_vdm_lock"; } && vward_lock_take "$_vdm_lock"; then
            trap 'vward_lock_release "$_vdm_lock" >/dev/null 2>&1' EXIT
            trap 'exit 130' HUP INT TERM
            _vward_device_map_cached || _vward_device_map_build "$_vdm_lock/map.new"
            return
        fi
        [ "$_vdm_wait" -lt 12 ] || return 1
        sleep 1
        _vdm_wait=$((_vdm_wait + 1))
    done
)

vward_device_map()
{
    _vward_device_map_cached "${VWARD_NOW:-}" || _vward_device_map_refresh
}

vward_map_ndm_for_kernel()
{
    printf '%s\n' "$1" | awk -F '\t' -v k="$2" '$1=="I" && $4==k {print $2}' | vward_unique
}

vward_map_level()
{
    printf '%s\n' "$1" | awk -F '\t' -v k="$2" '$1=="I" && $4==k {print $5; exit}'
}

vward_map_tunnels()
{
    printf '%s\n' "$1" | awk -F '\t' '$1=="I" && tolower($3)=="wireguard" && $4!="-" {print $2 " " $4}'
}

# Keenetic interface types a route can send traffic through as a VPN: WireGuard
# (AmneziaWG included), OpenVPN, SSTP, PPTP, L2TP, IPsec/IKE, Proxy clients and
# OpkgTun (a TUN adapter an Entware program runs, as VWARD's AmneziaWG engine does).
VWARD_VPN_TYPES=${VWARD_VPN_TYPES:-wireguard openvpn sstp pptp l2tp ike ipsec proxy opkgtun}

# vward_map_vpns MAP [WAN-DEVICE]: every VPN client as "<ndm-name> <kernel-name>".
# The connection to the provider itself (PPTP or L2TP at some ISPs) is not a VPN.
vward_map_vpns()
{
    printf '%s\n' "$1" | awk -F '\t' -v types="$VWARD_VPN_TYPES" -v wan="${2:-}" '
        BEGIN {n = split(types, t, " "); for (i = 1; i <= n; i++) vpn[t[i]] = 1}
        $1=="I" && (tolower($3) in vpn) && $4!="-" && $4!=wan {print $2 " " $4}'
}

vward_is_tunnel_sysfs()
{
    vward_is_wireguard_sysfs "$1" || [ -e "$VWARD_SYSFS_NET/$1/tun_flags" ]
}

# The provider's device: the default route that is not a tunnel (a VPN set as
# the router's default connection must not become the WAN).  With several
# providers the one with the lowest metric, the one the router uses; a tie
# stays ambiguous.
vward_discover_wan_device()
{
    ip -4 route show default 2>/dev/null |
        awk '$1=="default" {d = ""; m = 0
            for (i = 1; i <= NF; i++) {if ($i == "dev") d = $(i+1); if ($i == "metric") m = $(i+1) + 0}
            if (d != "") print m, d}' |
        while read -r _vp_m _vp_d; do
            vward_is_tunnel_sysfs "$_vp_d" || printf '%s %s\n' "$_vp_m" "$_vp_d"
        done |
        awk 'NR == 1 || $1 < min {min = $1} {m[NR] = $1; d[NR] = $2}
            END {for (i = 1; i <= NR; i++) if (m[i] == min) print d[i]}' |
        vward_unique
}

vward_discover_tunnel_device()
{
    for _vp_path in "$VWARD_SYSFS_NET"/*; do
        _vp_dev=${_vp_path##*/}
        vward_is_wireguard_sysfs "$_vp_dev" && printf '%s\n' "$_vp_dev"
    done | vward_unique
}

# Picks the managed VPN tunnel among any number of tunnels without relying
# on interface names: explicit config, the only tunnel, or the only tunnel that
# existing routes point to. Prints "<ndm-name> <kernel-name>".
# vward_tunnel_device_of NAME: Keenetic's own adapter name for a tunnel that has none right now
# (a VWARD engine's OpkgTunN -> opkgtunN); nothing for other kinds.
vward_tunnel_device_of()
{
    case "$1" in
        OpkgTun[0-9]|OpkgTun[0-9][0-9]) printf 'opkgtun%s\n' "${1#OpkgTun}" ;;
        *) return 1 ;;
    esac
}

vward_select_tunnel()
{
    _vp_map=$1
    _vp_cands=$(vward_map_vpns "$_vp_map" "${VWARD_WAN_DEVICE:-}")
    [ -n "$_vp_cands" ] || return 1

    if [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] || [ -n "${VWARD_TUNNEL_DEVICE:-}" ]; then
        printf '%s\n' "$_vp_cands" | awk -v i="${VWARD_TUNNEL_INTERFACE:-}" -v d="${VWARD_TUNNEL_DEVICE:-}" '
            (i=="" || $1==i || $2==i) && (d=="" || $2==d)
        ' | vward_unique
        return 0
    fi

    _vp_one=$(printf '%s\n' "$_vp_cands" | vward_unique)
    [ -z "$_vp_one" ] || { printf '%s\n' "$_vp_one"; return 0; }

    printf '%s\n' "$_vp_map" | awk -F '\t' -v cands="$_vp_cands" '
        BEGIN {
            n=split(cands, rows, "\n")
            for (i=1;i<=n;i++) {split(rows[i], f, " "); owner[f[1]]=rows[i]; owner[f[2]]=rows[i]}
        }
        $1=="R" && ($3 in owner) {print owner[$3]}
        $1=="S" && ($2 in owner) {print owner[$2]}
    ' | vward_unique
}

vward_select_policy_group()
{
    printf '%s\n' "$1" | awk -F '\t' -v n="$2" -v k="$3" -v owned="$VWARD_OWNED_GROUPS" '
        BEGIN {m=split(owned, o, " "); for (i=1;i<=m;i++) skip[o[i]]=1}
        $1=="R" && ($3==n || $3==k) && !($2 in skip) {print $2}
    ' | vward_unique
}

vward_discover_lan_record()
{
    _vp_wan="$1"
    _vp_map="${2:-}"
    _vp_recs=$(ip -o -4 addr show scope global 2>/dev/null |
        awk -v wan="$_vp_wan" '$2!=wan {split($4,a,"/"); print $2, a[1]}' |
        while read -r _vp_dev _vp_addr; do
            vward_is_tunnel_sysfs "$_vp_dev" && continue
            [ -n "$_vp_map" ] && [ "$(vward_map_level "$_vp_map" "$_vp_dev")" = public ] && continue
            vward_map_vpns "$_vp_map" | awk -v k="$_vp_dev" '$2==k {found=1} END{exit !found}' && continue
            printf '%s %s\n' "$_vp_dev" "$_vp_addr"
        done)

    _vp_one=$(printf '%s\n' "$_vp_recs" | vward_unique)
    if [ -z "$_vp_one" ] && [ -n "$_vp_map" ]; then
        _vp_one=$(printf '%s\n' "$_vp_recs" | while read -r _vp_dev _vp_addr; do
            [ -n "$_vp_dev" ] || continue
            [ "$(vward_map_level "$_vp_map" "$_vp_dev")" = private ] && printf '%s %s\n' "$_vp_dev" "$_vp_addr"
        done | vward_unique)
    fi
    printf '%s\n' "$_vp_one" | sed '/^$/d'
}

vward_discover_lan_interface()
{
    VWARD_RCI_BASE=${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}
    _vp_devmap=$(vward_device_map 2>/dev/null) || return 1
    _vp_lan=$(vward_discover_lan_record "$(vward_discover_wan_device)" "$_vp_devmap")
    [ -n "$_vp_lan" ] || return 1
    set -- $_vp_lan
    vward_map_ndm_for_kernel "$_vp_devmap" "$1"
}

# vward_router_addresses: the router's own addresses, the LAN address first (the address
# Keenetic asks AdGuard Home from), then every other local IPv4/IPv6 address (guest segments,
# WAN): a DNS server on any of them at port 53 is Keenetic's own.  VWARD_ROUTER_ADDRS overrides.
vward_router_addresses()
{
    if [ -n "${VWARD_ROUTER_ADDRS:-}" ]; then printf '%s\n' "$VWARD_ROUTER_ADDRS"; return 0; fi
    { printf '%s\n' "${VWARD_LAN_ADDRESS:-}"
      "${VWARD_IP:-ip}" -o addr show 2>/dev/null |
          awk '{for (i = 1; i < NF; i++) if ($i == "inet" || $i == "inet6") {a = $(i + 1); sub(/\/.*/, "", a); print a}}'
    } | awk 'NF && !s[$1]++ {printf "%s%s", (n++ ? " " : ""), $1} END {print ""}'
}

# vward_agh_dns_loops [YAML] [ADDRESSES]: AdGuard Home settings that hand a query to the
# router's own DNS (Keenetic :53 on any router address; ADDRESSES as vward_router_addresses
# prints them, the LAN first).  Configured is not happened: such a query comes back only while
# Keenetic forwards it to AdGuard Home - then Keenetic logs «proxy loop detected» and drops it.
# A setting is called harmless only with proof that no way leads back (fix.37, Keenetic 02.11).
# Read only; one kind per line, each once, no addresses:
#   main            an upstream_dns row for every domain: every query, once in the chain
#   fallback        fallback_dns: when the main servers fail
#   bootstrap       bootstrap_dns while some server is a name (DoH/DoT/plain name, sdns://,
#                   upstream_dns_file, a client's upstreams): AdGuard Home resolves it there
#   bootstrap_idle  bootstrap_dns, every server an address: bootstrap is not used (AdGuard
#                   Home resolves only its servers' names by it)
#   private         local_ptr_upstreams with private resolvers on: reverse names Keenetic does
#                   not know come back (not proven otherwise)
#   private_off     use_private_ptr_resolvers: false - AdGuard Home does not ask them
#   domain          [/public domain/] rows to the router
#   domain_local    [/lan, local, home.arpa, *.arpa .../] rows: names Keenetic does not know
#                   come back (not proven otherwise)
#   domain_client   [/domain/] rows, but the queries Keenetic forwards bypass them: exactly one
#                   persistent client has the LAN address itself, no CIDR client exists, and
#                   that client has its own servers, none of them the router
vward_agh_dns_loops()
{
    _vp_y=${1:-$VWARD_ADGUARD_CONFIG}
    [ -n "$_vp_y" ] && [ -r "$_vp_y" ] || return 0
    awk -v addrs="${2:-${VWARD_LAN_ADDRESS:-}}" -v restore="${3:-}" '
        function unq(a) { gsub(/["\047]/, "", a); gsub(/^[ \t]+|[ \t]+$/, "", a); return a }
        function hostport(a,    i, n) {
            H = a; P = ""
            if (substr(a, 1, 1) == "[") { i = index(a, "]"); if (!i) { H = ""; return }
                H = substr(a, 2, i - 2); P = substr(a, i + 1); sub(/^:/, "", P); return }
            n = gsub(/:/, ":", a)
            if (n == 1) { i = index(a, ":"); H = substr(a, 1, i - 1); P = substr(a, i + 1) }
        }
        function router(a) {
            a = unq(a)
            if (a ~ /^(udp|tcp):\/\//) a = substr(a, index(a, "//") + 2)
            else if (a ~ /^[a-z]+:\/\//) return 0
            hostport(a)
            if (P != "" && P != "53") return 0
            return (H != "" && (H in RA)) || H == "localhost" || H == "::1" || H == "0:0:0:0:0:0:0:1" || H ~ /^127\.[0-9]+\.[0-9]+\.[0-9]+$/
        }
        # A server AdGuard Home reaches by name (resolved by bootstrap_dns); stamps count as names.
        function named(a,    s) {
            a = unq(a)
            if (a == "" || a == "#") return 0
            if (a ~ /^sdns:\/\//) return 1
            if (a ~ /^[a-z]+:\/\//) a = substr(a, index(a, "//") + 2)
            s = index(a, "/"); if (s) a = substr(a, 1, s - 1)
            hostport(a)
            return H != "" && H != "localhost" && H !~ /^[0-9.]+$/ && index(H, ":") == 0
        }
        function local_zone(d) {
            d = tolower(d); sub(/\.$/, "", d)
            return d ~ /(^|\.)(lan|local|localdomain|home|home\.arpa|internal|intranet|in-addr\.arpa|ip6\.arpa)$/
        }
        # entry KIND VALUE: one server row; returns 1 when it leads to the router.
        function entry(kind, v,    i, n, w, t, doms, dn, dd, loc, r) {
            v = unq(v)
            if (v == "" || substr(v, 1, 1) == "#") return 0
            doms = ""
            if (substr(v, 1, 2) == "[/") { i = index(v, "/]"); if (!i) return 0
                doms = substr(v, 3, i - 3); v = substr(v, i + 2) }
            n = split(v, w, /[ \t]+/); r = 0
            for (t = 1; t <= n; t++) {
                if (w[t] == "" || w[t] == "#") continue
                if (router(w[t])) r = 1
                else if (kind != "bootstrap" && named(w[t])) need = 1
            }
            if (!r || kind == "client") return r
            if (kind == "main" && doms != "") {
                dn = split(doms, dd, /\//); loc = 1
                for (t = 1; t <= dn; t++) if (dd[t] != "" && !local_zone(dd[t])) loc = 0
                if (loc) dloc = 1; else dpub = 1
                return 1
            }
            hit[kind] = 1
            return 1
        }
        function list(kind, v,    n, w, t) {
            sub(/^\[/, "", v); sub(/\][ \t]*$/, "", v); n = split(v, w, /,/)
            for (t = 1; t <= n; t++) entry(kind, w[t])
        }
        function client_end() { if (cid) { nlan++; if (cup && !cbad) good++ } cid = 0; cup = 0; cbad = 0; ck = "" }
        function client_val(k, v,    n, w, t) {
            v = unq(v); if (v == "") return
            if (substr(v, 1, 1) == "[" && substr(v, 1, 2) != "[/") { sub(/^\[/, "", v); sub(/\][ \t]*$/, "", v); n = split(v, w, /,/)
                for (t = 1; t <= n; t++) client_val(k, w[t]); return }
            if (k == "ids") { if (v == lan) cid = 1; if (index(v, "/")) cidr = 1 }
            if (k == "upstreams") { if (entry("client", v)) { cbad = 1; crev = 1 } else if (v != "#") cup = 1 }
        }
        BEGIN { n = split(addrs, A, /[ \t\n]+/); lan = ""
            for (i = 1; i <= n; i++) if (A[i] != "") { if (lan == "") lan = A[i]; RA[A[i]] = 1 }
            ptr = 1 }
        /^[^ #]/ { if (cl) client_end(); d = ($1 == "dns:"); c = ($1 == "clients:"); cl = 0; k = ""; next }
        c && /^  [a-z_][a-z0-9_]*:/ { if (cl) client_end(); cl = ($1 == "persistent:"); next }
        cl && /^    - / { client_end(); sub(/^    - /, "      ") }
        cl && /^      [a-z_][a-z0-9_]*:/ { ck = $1; sub(/:$/, "", ck); v = $0; sub(/^ *[a-z_][a-z0-9_]*:[ \t]*/, "", v); client_val(ck, v); next }
        cl && ck != "" && $1 == "-" { v = $0; sub(/^[ \t]*-[ \t]*/, "", v); client_val(ck, v); next }
        d && /^  [a-z_][a-z0-9_]*:/ {
            k = ""; v = $0; sub(/^  [a-z_][a-z0-9_]*:[ \t]*/, "", v)
            if ($1 == "upstream_dns:") k = "main"; else if ($1 == "fallback_dns:") k = "fallback"
            else if ($1 == "bootstrap_dns:") k = "bootstrap"; else if ($1 == "local_ptr_upstreams:") k = "private"
            else if ($1 == "use_private_ptr_resolvers:" && unq(v) == "false") ptr = 0
            else if ($1 == "upstream_dns_file:" && unq(v) != "") need = 1
            if (k != "" && substr(v, 1, 1) == "[") { list(k, v); k = "" }
            next
        }
        d && k != "" && $1 == "-" { v = $0; sub(/^[ \t]*-[ \t]*/, "", v); entry(k, v) }
        END {
            if (cl) client_end()
            if (hit["main"]) print "main"
            if (hit["fallback"]) print "fallback"
            if (hit["bootstrap"]) print (need ? "bootstrap" : "bootstrap_idle")
            if (hit["private"]) print (ptr ? "private" : "private_off")
            bypass = (lan != "" && nlan == 1 && good == 1 && !cidr)
            if ((dpub || dloc) && bypass) print "domain_client"
            else { if (dpub) print "domain"; if (dloc) print "domain_local" }
            if (restore == "restore" && crev) print "client_reverse"
        }
    ' "$_vp_y" 2>/dev/null
    _vp_status=$?
    [ "${3:-}" != restore ] || return "$_vp_status"
    return 0
}

# A bounded, stable AGH-generated YAML snapshot for mutation admission only.
# The historical informational classifier is deliberately permissive; never
# interpret its empty output on unreadable or unsupported input as a proof.
# For restoration admit only the known generated block-list representation of
# DNS/client upstreams (empty [] and quoted empty file setting supported).
# Nonempty file-backed upstreams or unsupported relevant YAML are HOLD.
# rc 0: no represented active reverse path; 1: known reverse path; 2: unknown.
vward_agh_dns_restore_check() (
    y=$1; addresses=$2
    [ -f "$y" ] && [ ! -L "$y" ] && [ -r "$y" ] && [ -n "$addresses" ] || exit 2
    size=$(wc -c < "$y") || exit 2
    [ "$size" -gt 0 ] && [ "$size" -le 262144 ] || exit 2
    snap=$(umask 077; mktemp "${TMPDIR:-/tmp}/vward-agh-restore.XXXXXX") || exit 2
    trap 'rm -f "$snap"' EXIT
    trap 'exit 2' HUP INT TERM
    head -c 262145 "$y" > "$snap" && [ "$(wc -c < "$snap")" = "$size" ] &&
        [ "$(tail -c 1 "$snap" | wc -l)" = 1 ] && cmp -s "$y" "$snap" || exit 2
    LC_ALL=C awk '
        function trim(s) { sub(/^[ ]+/,"",s); sub(/[ ]+$/,"",s); return s }
        function scalar(s,    q) {
            s=trim(s); if(s=="")return 0
            q=substr(s,1,1)
            if(q=="\047" || q=="\042") {if(length(s)<2 || substr(s,length(s),1)!=q)return 0; s=substr(s,2,length(s)-2)}
            else if(s~/[ ]/)return 0
            if(s=="" || s~/[\047\042\\\t\r]/ || s~/^[&*!>{|]/ || (substr(s,1,1)=="[" && substr(s,1,2)!="[/" && s!~ /^\[[0-9A-Fa-f:]+\](:[0-9]+)?$/))return 0
            if(substr(s,1,2)=="[/" && index(s,"/]")<4)return 0
            return 1
        }
        function listval(line,    v) { v=line; sub(/^[ ]*-[ ]+/,"",v); return scalar(v) }
        /^[ ]*(#|$)/ {next}
        length($0)>8192 || NR>16384 || /\r/ {bad=1; next}
        /^[^ ]/ {
            # AGH emits canonical plain root keys. Refuse alternate key
            # spellings, document/merge/anchor syntax, or a root sequence
            # pretending to be the DNS/client mapping. Unrelated root lists
            # may use indentationless sequence entries.
            if($0~/^- /){if(d||c)bad=1; next}
            if($0!~/^[a-z_][a-z0-9_]*:/)bad=1
            d=($0=="dns:"); c=($0=="clients:"); p=0; dk=ck=""
            if($0~/^dns:/){dn++;if(!d)bad=1}
            if($0~/^clients:/){cn++;if(!c && $0!="clients: {}")bad=1}
            next
        }
        d && /^  [a-z_][a-z0-9_]*:/ {
            dk=""; key=$1; sub(/:$/,"",key); val=$0; sub(/^  [a-z_][a-z0-9_]*:[ ]*/,"",val); val=trim(val)
            if(key=="upstream_dns" || key=="fallback_dns" || key=="bootstrap_dns" || key=="local_ptr_upstreams") {
                if(ds[key]++ || (val!="" && val!="[]"))bad=1
                if(val=="")dk=key
            } else if(key=="upstream_dns_file") {if(ds[key]++ || (val!="" && val!="\042\042" && val!="\047\047"))bad=1}
            else if(key=="use_private_ptr_resolvers") {if(ds[key]++ || val!~/^(true|false)$/)bad=1}
            next
        }
        d && /^  [^ -]/ {bad=1;next}
        d && dk!="" {
            if($0!~/^[ ]+-[ ]+/ || !listval($0))bad=1
            else if(dk=="upstream_dns")up++
            next
        }
        d && /(^|[ ])(upstream_dns|fallback_dns|bootstrap_dns|local_ptr_upstreams|upstream_dns_file|use_private_ptr_resolvers):/ {bad=1;next}
        c && /^  persistent:/ {pn++;val=$0;sub(/^  persistent:[ ]*/,"",val);p=(val=="");if(val!="" && val!="[]")bad=1;next}
        c && /^  [a-z_][a-z0-9_]*:/ {p=0;ck="";next}
        c && /^  [^ -]/ {bad=1;next}
        p && /^    - / {delete cs; clients++; ck=""; sub(/^    - /,"      ")}
        p && /^      [a-z_][a-z0-9_]*:/ {
            ck="";key=$1;sub(/:$/,"",key);val=$0;sub(/^      [a-z_][a-z0-9_]*:[ ]*/,"",val);val=trim(val)
            if(key=="ids" || key=="upstreams") {
                if(!clients || cs[key]++ || (val!="" && val!="[]"))bad=1
                if(val=="")ck=key
            }
            if(key=="upstream_dns_file")bad=1
            next
        }
        p && /^      [^ -]/ {bad=1;next}
        p && ck!="" {if($0!~/^[ ]+-[ ]+/ || !listval($0))bad=1;next}
        c && /(^|[ ])(persistent|upstreams|upstream_dns_file):/ {bad=1;next}
        END {exit !(dn==1 && cn<=1 && pn<=1 && ds["upstream_dns"]==1 && up>0 && !bad)}
    ' "$snap" || exit 2
    kinds=$(vward_agh_dns_loops "$snap" "$addresses" restore) || exit 2
    cmp -s "$y" "$snap" || exit 2
    reverse=0
    for k in $kinds; do
        case "$k" in
            main|fallback|bootstrap|private|domain|domain_local|domain_client|client_reverse) reverse=1 ;;
            bootstrap_idle|private_off) ;;
            *) exit 2 ;;
        esac
    done
    exit "$reverse"
)

# Smart DNS domains kept in AdGuard Home: per-domain upstreams of the form
# [/a.com/b.com/]https://... (or tls://, quic://, sdns://), from upstream_dns
# and from upstream_dns_file; also a local DoH client on this router
# ([/a.com/]127.0.0.1:5453, https-dns-proxy): it encrypts the same way.  Plain
# addresses, port 53 and "#" (the default upstream) are local rules, not Smart
# DNS.  One lower-case domain per line.
vward_agh_smartdns_domains()
{
    [ -r "$VWARD_ADGUARD_CONFIG" ] || return 0
    _vp_uf=$(awk '/^[^ #]/ {dns = ($1 == "dns:")} dns && $1 == "upstream_dns_file:" {print $2; exit}' "$VWARD_ADGUARD_CONFIG" 2>/dev/null | tr -d '"\047')
    {
        awk '
            /^[^ #]/ {dns = ($1 == "dns:"); u = 0; next}
            /^  [a-z_]+:/ {u = dns && ($1 == "upstream_dns:"); next}
            u && $1 == "-" {sub(/^[ \t]*-[ \t]*/, ""); print}
        ' "$VWARD_ADGUARD_CONFIG" 2>/dev/null
        case "$_vp_uf" in /*) [ -r "$_vp_uf" ] && cat "$_vp_uf" 2>/dev/null ;; esac
    } | tr -d '"\047' | awk '
        /^\[\// {
            e = index($0, "/]"); if (e < 3) next
            up = substr($0, e + 2)
            if (up !~ /^(https|tls|quic|sdns|h3):\/\// && (up !~ /^((udp|tcp):\/\/)?(127\.[0-9]+\.[0-9]+\.[0-9]+|\[::1\]):[0-9]+$/ || up ~ /:53$/)) next
            n = split(substr($0, 3, e - 3), a, "/")
            for (i = 1; i <= n; i++) if (a[i] ~ /^[A-Za-z0-9._-]+$/ && index(a[i], ".")) print tolower(a[i])
        }'
}

# vward_agh_smartdns_urls: the server of each Smart DNS row of AdGuard Home ([/a.com/]URL), one per
# domain (the same rows as vward_agh_smartdns_domains); only https:// servers.
vward_agh_smartdns_urls()
{
    [ -r "$VWARD_ADGUARD_CONFIG" ] || return 0
    awk '
        /^[^ #]/ {dns = ($1 == "dns:"); u = 0; next}
        /^  [a-z_]+:/ {u = dns && ($1 == "upstream_dns:"); next}
        u && $1 == "-" {sub(/^[ \t]*-[ \t]*/, ""); print}
    ' "$VWARD_ADGUARD_CONFIG" 2>/dev/null | tr -d '"\047' | awk '
        /^\[\// {e = index($0, "/]"); if (e < 3) next; up = substr($0, e + 2); if (up !~ /^https:\/\//) next
                  n = split(substr($0, 3, e - 3), a, "/"); for (i = 1; i <= n; i++) if (index(a[i], ".")) print up}'
}

# Smart DNS: installation, supported writer and active DNS handler are distinct.
# No process is started and no configuration is written.
vward_smartdns_storage() (
    vs_mode=agh
    vs_lib=${VWARD_DNS_MODE_LIB:-/opt/lib/vward/vward-dns-mode.sh}
    if [ -r "$vs_lib" ]; then
        . "$vs_lib"
        vs_mode=$(vward_dns_mode_get); vs_mode=${vs_mode%%"$(printf '\t')"*}
    fi
    vs_yaml=${VWARD_ADGUARD_CONFIG:-/opt/etc/AdGuardHome/AdGuardHome.yaml}
    vs_control=${VWARD_ADS_CONTROL_BIN:-/opt/bin/vward-ads-privacy-control.sh}
    vs_supported=0 vs_available=0 vs_why=not_installed
    if [ -x "$vs_control" ] && [ -r "$vs_yaml" ]; then
        vs_supported=1 vs_why=not_running
        if awk '$1=="upstream_dns_file:" && $2!="" && $2!="\"\"" && $2!="\047\047" {found=1} END {exit !found}' "$vs_yaml"; then
            vs_supported=0 vs_why=upstream_file_unsupported
        elif [ "$vs_mode" != agh ]; then vs_why=inactive_handler
        elif [ -e "${VWARD_COMPONENT_STATE:-${VWARD_ROOT_PREFIX:-}/opt/etc/vward/components}/adguardhome.disabled" ]; then vs_why=disabled
        elif "${VWARD_PIDOF_BIN:-pidof}" AdGuardHome >/dev/null 2>&1; then vs_available=1 vs_why=; fi
    fi
    printf '%s\t%s\t%s\t%s\t%s\n' 'AdGuard Home' "$vs_supported" "$vs_available" "${vs_why:--}" "$vs_mode"
)

# vward_doh_alive URL: the DoH server answers a DNS query (RFC 8484 GET, example.com A) within
# VWARD_DOH_ALIVE_MT seconds (6). 0: answers (a whole DNS answer, see below; VWARD_DOH_ALIVE_WHY
# says why not: curl:N, http:N, dns:short|invalid|rcodeN|empty); 1: does not (no answer, an HTTP error:
# 01.11.2026 the subscription ended and Smart DNS domains stopped resolving for every client);
# 2: cannot tell (no curl, curl known to crash on HTTPS). The address may hold a personal token:
# it goes to curl on stdin (not in its arguments) and never to a log; the answer is kept 5 min in
# RAM under a checksum of the address.
vward_doh_alive()
{
    # VWARD_DOH_ALIVE=0: not checked («cannot tell», the behaviour before; tests without network).
    [ "${VWARD_DOH_ALIVE:-1}" = 1 ] || return 2
    # The owner's switch «Smart DNS» off (owner 08.11): its server is not asked («cannot tell»).
    if [ "${VWARD_DOH_ALIVE_FORCE:-0}" != 1 ]; then
        _vda_on=; read -r _vda_on 2>/dev/null < "${VWARD_SMARTDNS_SWITCH:-${VWARD_ROOT_PREFIX:-}/opt/etc/vward/smartdns.switch}" || :
        [ "$_vda_on" = 1 ] || return 2
    fi
    case "$1" in https://*) ;; *) return 2 ;; esac
    _vda_curl=${VWARD_CURL_BIN:-curl}
    command -v "$_vda_curl" >/dev/null 2>&1 || return 2
    [ -z "$(find "${VWARD_TLS_BROKEN_FLAG:-/tmp/vward-curl-tls.broken}" -mmin -60 2>/dev/null)" ] || return 2
    # The key of the kept answer: a checksum of the address with what this build has (fix.35.4:
    # without cksum the key was empty and the answer was written over the folder itself); none -
    # nothing is kept, the server is asked every time.
    _vda_k=
    for _vda_h in cksum sha256sum md5sum; do
        command -v "$_vda_h" >/dev/null 2>&1 || continue
        _vda_k=$(printf '%s' "$1" | "$_vda_h" 2>/dev/null | cut -d' ' -f1)
        case "$_vda_k" in ''|*[!0-9a-f]*) _vda_k= ;; *) break ;; esac
    done
    _vda_f=
    [ -z "$_vda_k" ] || _vda_f=${VWARD_DOH_ALIVE_DIR:-/tmp/vward-doh-alive}/$_vda_k
    VWARD_DOH_ALIVE_WHY=
    if [ -n "$_vda_f" ] && [ "${VWARD_DOH_ALIVE_FRESH:-0}" != 1 ] && [ -f "$_vda_f" ] && [ -s "$_vda_f" ] &&
       [ -z "$(find "$_vda_f" -mmin +"${VWARD_DOH_ALIVE_AGE_MIN:-5}" 2>/dev/null)" ]; then
        read -r _vda_r VWARD_DOH_ALIVE_WHY < "$_vda_f" 2>/dev/null && case "$_vda_r" in 0|1) return "$_vda_r" ;; esac
    fi
    command -v od >/dev/null 2>&1 || return 2
    _vda_b=$(umask 077; mktemp /tmp/vward-doh-alive.XXXXXX 2>/dev/null) || return 2
    case "$1" in *\?*) _vda_q="$1&" ;; *) _vda_q="$1?" ;; esac
    _vda_c=$(printf 'url = "%sdns=AAABAAABAAAAAAAAB2V4YW1wbGUDY29tAAABAAE"\n' "$_vda_q" |
        vward_curl_strict "$_vda_curl" 1 -K - -s -o "$_vda_b" -m "${VWARD_DOH_ALIVE_MT:-6}" -H 'accept: application/dns-message' -w '%{http_code}' 2>/dev/null)
    _vda_rc=$?
    # A missing/busy/crashed local client is not a DNS outage. Never cache it as dead.
    if [ "$_vda_rc" -ge 125 ]; then rm -f "$_vda_b"; return 2; fi
    # «Answers» is a whole DNS answer to the query sent (fix.35.4: HTTP 200 alone read «отвечает»,
    # even with an empty or cut body, or a curl that ran out of time): curl ended well, HTTP 200,
    # our id 0, the answer bit, RCODE 0 and at least one record. It says the server resolves; it does
    # not say a service works through it.
    _vda_h=$(od -An -tu1 -N12 "$_vda_b" 2>/dev/null | tr -s ' \n' ' ')
    rm -f "$_vda_b"
    if [ "$_vda_rc" != 0 ]; then VWARD_DOH_ALIVE_WHY=curl:$_vda_rc
    elif [ "$_vda_c" != 200 ]; then VWARD_DOH_ALIVE_WHY=http:${_vda_c:-none}
    else
        VWARD_DOH_ALIVE_WHY=$(printf '%s\n' "$_vda_h" | awk '{
            if (NF < 12) {print "dns:short"; exit}
            if ($1 != 0 || $2 != 0 || $3 < 128) {print "dns:invalid"; exit}
            if ($4 % 16 != 0) {print "dns:rcode" ($4 % 16); exit}
            if ($7 * 256 + $8 < 1) {print "dns:empty"; exit}
            print "dns:ok"}')
    fi
    _vda_r=1; [ "$VWARD_DOH_ALIVE_WHY" != dns:ok ] || _vda_r=0
    [ -z "$_vda_f" ] || { mkdir -p "${_vda_f%/*}" 2>/dev/null && printf '%s %s\n' "$_vda_r" "$VWARD_DOH_ALIVE_WHY" > "$_vda_f" 2>/dev/null; } || :
    return "$_vda_r"
}

# Durable first-tunnel transaction is a routing admission interlock. It
# outlives killed helpers/reboots; only the panel bind may read topology without
# yielding route permissions. Do not treat a partially created link as ready.
vward_first_tunnel_pending()
{
    [ -e "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending" ] ||
        [ -L "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.pending" ]
}

vward_profile_load()
{
    _vp_unresolved_tunnel=0
    vward_first_tunnel_pending && { vward_profile_error "first tunnel recovery pending"; return 1; }
    if [ -e "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ] || [ -L "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ]; then
        vward_profile_error "last owned tunnel paused"; return 1
    fi
    _vward_profile_load_topology || return $?
    # The pause journal is atomically renamed to/from the pending journal.
    # Check both again after topology, so a concurrent transition cannot
    # return a previously computed full-VPN profile as ready.
    vward_first_tunnel_pending && return 1
    [ ! -e "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ] && [ ! -L "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ] || return 1
    return 0
}

_vward_profile_load_topology()
{
    _vp_unresolved_tunnel=0
    VWARD_RCI_BASE=${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}
    VWARD_CONSOLE_PORT=${VWARD_CONSOLE_PORT:-8088}

    if [ -r "$VWARD_DEVICE_CONFIG" ]; then
        # Keenetic's BusyBox stat has no -c, so owner and mode come from ls.
        _vp_meta=$(ls -ln "$VWARD_DEVICE_CONFIG" 2>/dev/null | awk '{sub(/[.+]$/, "", $1); print $3, $1}')
        [ -n "$_vp_meta" ] || { vward_profile_error "cannot inspect device.conf"; return 1; }
        # Tests running unprivileged name their own uid; on the router it is root.
        _vp_owner=${VWARD_DEVICE_CONFIG_OWNER_UID:-0}
        case "$_vp_meta" in "$_vp_owner -rw-------"|"$_vp_owner -r--------") ;; *)
            vward_profile_error "device.conf must be root-owned and mode 0600 or 0400"; return 1
            ;;
        esac
        # The file is trusted root-owned configuration, never request input.
        . "$VWARD_DEVICE_CONFIG" || return 1
    fi

    _vp_need_map=0
    [ -n "${VWARD_TUNNEL_DEVICE:-}" ] && [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] || _vp_need_map=1
    [ -n "${VWARD_WAN_INTERFACE:-}" ] || _vp_need_map=1
    [ -n "${VWARD_LAN_INTERFACE:-}" ] || _vp_need_map=1
    [ -n "${VWARD_POLICY_GROUP:-}" ] || _vp_need_map=1
    _vp_devmap=
    [ "$_vp_need_map" = 0 ] || _vp_devmap=$(vward_device_map 2>/dev/null) || _vp_devmap=

    [ -n "${VWARD_WAN_DEVICE:-}" ] || VWARD_WAN_DEVICE=$(vward_discover_wan_device)
    vward_valid_ifname "${VWARD_WAN_DEVICE:-}" ||
        { vward_profile_error "WAN device is missing or ambiguous"; return 1; }

    if [ -z "${VWARD_LAN_ADDRESS:-}" ] || [ -z "${VWARD_LAN_SUBNET:-}" ] || [ -z "${VWARD_LAN_DEVICE:-}" ]; then
        if [ -n "${VWARD_LAN_ADDRESS:-}" ]; then
            _vp_lan=$(ip -o -4 addr show 2>/dev/null |
                awk -v a="$VWARD_LAN_ADDRESS" '{split($4,f,"/"); if (f[1]==a) print $2, f[1]}' | vward_unique)
        else
            _vp_lan=$(vward_discover_lan_record "$VWARD_WAN_DEVICE" "$_vp_devmap")
        fi
        if [ -z "${VWARD_LAN_ADDRESS:-}" ] || [ -z "${VWARD_LAN_SUBNET:-}" ]; then
            [ -n "$_vp_lan" ] || { vward_profile_error "LAN address is missing or ambiguous"; return 1; }
        fi
        if [ -n "$_vp_lan" ]; then
            set -- $_vp_lan
            [ -n "${VWARD_LAN_DEVICE:-}" ] || VWARD_LAN_DEVICE=$1
            [ -n "${VWARD_LAN_ADDRESS:-}" ] || VWARD_LAN_ADDRESS=$2
            if [ -z "${VWARD_LAN_SUBNET:-}" ]; then
                VWARD_LAN_SUBNET=$(ip -4 route show dev "$1" scope link 2>/dev/null |
                    awk '$1 ~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+\/[0-9]+$/ {print $1; exit}')
            fi
        fi
    fi

    vward_valid_ipv4 "$VWARD_LAN_ADDRESS" || { vward_profile_error "invalid LAN address"; return 1; }
    case "$VWARD_LAN_SUBNET" in */[0-9]|*/[12][0-9]|*/3[0-2]) ;; *) vward_profile_error "invalid LAN subnet"; return 1 ;; esac
    vward_valid_ipv4 "${VWARD_LAN_SUBNET%/*}" || { vward_profile_error "invalid LAN subnet"; return 1; }

    [ -n "${VWARD_DNS_SERVER:-}" ] || VWARD_DNS_SERVER=$VWARD_LAN_ADDRESS
    vward_valid_ipv4 "$VWARD_DNS_SERVER" || { vward_profile_error "invalid DNS server"; return 1; }
    [ -n "${VWARD_PROBE_DNS:-}" ] || VWARD_PROBE_DNS=$VWARD_DNS_SERVER
    vward_valid_ipv4 "$VWARD_PROBE_DNS" || { vward_profile_error "invalid probe DNS server"; return 1; }

    # Where AdGuard Home really listens: its own config (http.address, or the
    # older bind_host/bind_port), unless device.conf says otherwise.
    if [ -z "${VWARD_ADGUARD_PORT:-}" ] && [ -r "$VWARD_ADGUARD_CONFIG" ]; then
        _vp_agh=$(awk '
            /^http:/ {h = 1; next}
            /^[^ ]/ {h = 0}
            h && $1 == "address:" {print $2; exit}
            $1 == "bind_host:" {bh = $2}
            $1 == "bind_port:" {bp = $2}
            END {if (bh != "" && bp != "") print bh ":" bp}' "$VWARD_ADGUARD_CONFIG" 2>/dev/null | head -n 1 | tr -d '"\047')
        case "$_vp_agh" in
            *:*) _vp_agh_host=${_vp_agh%:*}; _vp_agh_port=${_vp_agh##*:}
                 case "$_vp_agh_port" in ''|*[!0-9]*) ;; *) VWARD_ADGUARD_PORT=$_vp_agh_port ;; esac
                 if [ -z "${VWARD_ADGUARD_ADDRESS:-}" ] && [ "$_vp_agh_host" != 0.0.0.0 ] && vward_valid_ipv4 "$_vp_agh_host"; then
                     VWARD_ADGUARD_ADDRESS=$_vp_agh_host
                 fi ;;
        esac
    fi
    [ -n "${VWARD_ADGUARD_ADDRESS:-}" ] || VWARD_ADGUARD_ADDRESS=$VWARD_LAN_ADDRESS
    vward_valid_ipv4 "$VWARD_ADGUARD_ADDRESS" || { vward_profile_error "invalid AdGuard Home address"; return 1; }
    VWARD_ADGUARD_PORT=${VWARD_ADGUARD_PORT:-3000}
    case "$VWARD_ADGUARD_PORT" in ''|*[!0-9]*) vward_profile_error "invalid AdGuard Home port"; return 1 ;; esac
    [ "$VWARD_ADGUARD_PORT" -ge 1 ] && [ "$VWARD_ADGUARD_PORT" -le 65535 ] ||
        { vward_profile_error "AdGuard Home port must be 1..65535"; return 1; }

    _vp_unresolved_tunnel=1
    if [ -z "${VWARD_TUNNEL_DEVICE:-}" ] || [ -z "${VWARD_TUNNEL_INTERFACE:-}" ]; then
        _vp_tunnel=
        [ -z "$_vp_devmap" ] || _vp_tunnel=$(vward_select_tunnel "$_vp_devmap")
        if [ -n "$_vp_tunnel" ]; then
            set -- $_vp_tunnel
            [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] || VWARD_TUNNEL_INTERFACE=$1
            [ -n "${VWARD_TUNNEL_DEVICE:-}" ] || VWARD_TUNNEL_DEVICE=$2
        elif [ -z "$_vp_devmap" ]; then
            [ -n "${VWARD_TUNNEL_DEVICE:-}" ] || VWARD_TUNNEL_DEVICE=$(vward_discover_tunnel_device)
            [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] || VWARD_TUNNEL_INTERFACE=${VWARD_TUNNEL_DEVICE:-}
        elif [ -n "${VWARD_TUNNEL_INTERFACE:-}" ] && [ -z "${VWARD_TUNNEL_DEVICE:-}" ] &&
             _vp_dev=$(vward_tunnel_device_of "$VWARD_TUNNEL_INTERFACE"); then
            # The chosen tunnel has no adapter now (a VWARD engine's tunnel whose settings were
            # lost with the USB stick, Viva 2026-10-18): its name still stands, the profile loads,
            # so the Panel can switch to another tunnel and the agents keep working.
            VWARD_TUNNEL_DEVICE=$_vp_dev
        else
            _vp_cands=$(vward_map_vpns "$_vp_devmap" "$VWARD_WAN_DEVICE" | awk '{printf "%s%s(%s)", sep, $1, $2; sep=", "}')
            vward_profile_error "tunnel device is missing or ambiguous; VPN candidates: ${_vp_cands:-none}; set VWARD_TUNNEL_INTERFACE in device.conf"
            return 1
        fi
    fi
    vward_valid_ifname "${VWARD_TUNNEL_DEVICE:-}" ||
        { vward_profile_error "tunnel device is missing or ambiguous"; return 1; }
    vward_valid_ndm_name "$VWARD_TUNNEL_INTERFACE" || { vward_profile_error "invalid tunnel interface"; return 1; }

    _vp_unresolved_tunnel=0
    if [ -n "$_vp_devmap" ]; then
        [ -n "${VWARD_WAN_INTERFACE:-}" ] ||
            VWARD_WAN_INTERFACE=$(vward_map_ndm_for_kernel "$_vp_devmap" "$VWARD_WAN_DEVICE")
        [ -n "${VWARD_LAN_INTERFACE:-}" ] || [ -z "${VWARD_LAN_DEVICE:-}" ] ||
            VWARD_LAN_INTERFACE=$(vward_map_ndm_for_kernel "$_vp_devmap" "$VWARD_LAN_DEVICE")
        [ -n "${VWARD_POLICY_GROUP:-}" ] ||
            VWARD_POLICY_GROUP=$(vward_select_policy_group "$_vp_devmap" "$VWARD_TUNNEL_INTERFACE" "$VWARD_TUNNEL_DEVICE")
    fi
    [ -z "${VWARD_WAN_INTERFACE:-}" ] || vward_valid_ndm_name "$VWARD_WAN_INTERFACE" ||
        { vward_profile_error "invalid WAN interface"; return 1; }
    [ -z "${VWARD_LAN_DEVICE:-}" ] || vward_valid_ifname "$VWARD_LAN_DEVICE" ||
        { vward_profile_error "invalid LAN device"; return 1; }
    [ -z "${VWARD_LAN_INTERFACE:-}" ] || vward_valid_ndm_name "$VWARD_LAN_INTERFACE" ||
        { vward_profile_error "invalid LAN interface"; return 1; }

    case "$VWARD_CONSOLE_PORT" in ''|*[!0-9]*) vward_profile_error "invalid Panel port"; return 1 ;; esac
    [ "$VWARD_CONSOLE_PORT" -ge 1024 ] && [ "$VWARD_CONSOLE_PORT" -le 65535 ] ||
        { vward_profile_error "Panel port must be 1024..65535"; return 1; }

    case "${VWARD_POLICY_GROUP:-}" in *[!A-Za-z0-9_.:-]*) vward_profile_error "invalid policy group"; return 1 ;; esac

    export VWARD_RCI_BASE VWARD_CONSOLE_PORT VWARD_WAN_DEVICE VWARD_LAN_ADDRESS
    export VWARD_LAN_SUBNET VWARD_DNS_SERVER VWARD_TUNNEL_DEVICE
    export VWARD_PROBE_DNS
    export VWARD_ADGUARD_ADDRESS VWARD_ADGUARD_PORT
    export VWARD_TUNNEL_INTERFACE VWARD_POLICY_GROUP
    export VWARD_WAN_INTERFACE VWARD_LAN_DEVICE VWARD_LAN_INTERFACE
}

# Only the two values used by the local web listener; do not export a
# "ready" routing profile. A failed discovery is not permission to bind to
# WAN or to make a previously VPN-only request go direct.
vward_console_bind_values()
(
    if ! _vward_profile_load_topology >/dev/null 2>&1; then
        [ "${_vp_unresolved_tunnel:-0}" = 1 ] || return 1
        vward_valid_ifname "${VWARD_LAN_DEVICE:-}" && vward_valid_ifname "${VWARD_WAN_DEVICE:-}" &&
            [ "$VWARD_WAN_DEVICE" != "$VWARD_LAN_DEVICE" ] || return 1
        _cb_name=${VWARD_LAN_INTERFACE:-}
        [ -n "$_cb_name" ] || _cb_name=$(vward_map_ndm_for_kernel "${_vp_devmap:-}" "$VWARD_LAN_DEVICE")
        vward_valid_ndm_name "$_cb_name" || return 1
        _cb_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
        _cb_links=$(vward_rci_get show/interface 4) || return 1
        printf '%s' "$_cb_links" | "$_cb_jq" -es --arg n "$_cb_name" '
            length==1 and (.[0][$n] | .["security-level"]=="private" and (.type|ascii_downcase)=="bridge")' >/dev/null 2>&1 || return 1
        _cb_sys=$(vward_rci_get "show/interface/system-name?name=$_cb_name" 3) || return 1
        printf '%s' "$_cb_sys" | "$_cb_jq" -es --arg d "$VWARD_LAN_DEVICE" '
            length==1 and (.[0] | (if type=="object" then .["system-name"] else . end)==$d)' >/dev/null 2>&1 || return 1
        _cb_addrs=$(ip -o -4 addr show scope global 2>/dev/null) || return 1
        printf '%s\n' "$_cb_addrs" | awk -v d="$VWARD_LAN_DEVICE" -v ip="$VWARD_LAN_ADDRESS" '
            $3=="inet" {split($4,a,"/"); if (a[1]==ip) {n++; if ($2==d) on=1}} END{exit !(on && n==1)}' || return 1
    fi
    vward_valid_ipv4 "${VWARD_LAN_ADDRESS:-}" || return 1
    case "$VWARD_LAN_ADDRESS" in 0.*|255.255.255.255) return 1 ;; esac
    case "${VWARD_CONSOLE_PORT:-}" in ''|*[!0-9]*) return 1 ;; esac
    [ "$VWARD_CONSOLE_PORT" -ge 1024 ] && [ "$VWARD_CONSOLE_PORT" -le 65535 ] || return 1
    printf '%s %s\n' "$VWARD_LAN_ADDRESS" "$VWARD_CONSOLE_PORT"
)

# Narrow onboarding capability, consumed only by installation/control-plane
# checks. Never called by the normal routing, VPN or DNS writer loaders.
# A missing mapping is not proof of no configured tunnel: require a fresh,
# bounded RCI inventory and the local sysfs observation as well.
vward_setup_values()
(
    if vward_profile_load >/dev/null 2>&1; then return 1; fi
    [ "${_vp_unresolved_tunnel:-0}" = 1 ] && [ "${VWARD_SETUP_WAITING_VPN:-0}" = 1 ] || return 1
    [ -f "$VWARD_DEVICE_CONFIG" ] && [ ! -L "$VWARD_DEVICE_CONFIG" ] &&
        [ "$(grep -c '^VWARD_SETUP_WAITING_VPN=' "$VWARD_DEVICE_CONFIG")" = 1 ] &&
        grep -qx 'VWARD_SETUP_WAITING_VPN=1' "$VWARD_DEVICE_CONFIG" || return 1
    [ -z "${VWARD_TUNNEL_INTERFACE:-}" ] && [ -z "${VWARD_TUNNEL_DEVICE:-}" ] &&
        [ -z "${VWARD_POLICY_GROUP:-}" ] || return 1
    _sv_bind=$(vward_console_bind_values) || return 1
    _sv_wan=${VWARD_WAN_INTERFACE:-}
    [ -n "$_sv_wan" ] || _sv_wan=$(vward_map_ndm_for_kernel "${_vp_devmap:-}" "$VWARD_WAN_DEVICE")
    vward_valid_ndm_name "$_sv_wan" || return 1
    _sv_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    _sv_inv=$(vward_rci_get show/interface 4) || return 1
    # Positive proof limited to recognized ordinary interface types. Unknown
    # types, any hidden/unmapped VPN, or an incomplete inventory remain HOLD.
    printf '%s' "$_sv_inv" | "$_sv_jq" -es --arg w "$_sv_wan" '
        def ascii_alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
        length==1 and (.[0] | type=="object" and length>1 and length<=128 and
        (has($w) and .[$w]["security-level"]=="public") and
        all(to_entries[]; (.key|length>0 and
            all(explode[]; ascii_alnum or .==95 or .==46 or .==47 or .==58 or .==45)) and
            (.value|type=="object") and ((.value.id // .key)==.key) and
            ((.value.type|ascii_downcase) as $t |
            ["ethernet","gigabitethernet","fastethernet","vlan","bridge","port","wifimaster","accesspoint","pppoe","ppp","usbmodem","modem"]|index($t)!=null)))' >/dev/null 2>&1 || return 1
    _sv_wn=$(vward_rci_get "show/interface/system-name?name=$_sv_wan" 3) || return 1
    printf '%s' "$_sv_wn" | "$_sv_jq" -es --arg d "$VWARD_WAN_DEVICE" '
        length==1 and (.[0] | (if type=="object" then .["system-name"] else . end)==$d)' >/dev/null 2>&1 || return 1
    [ "$(vward_discover_wan_device)" = "$VWARD_WAN_DEVICE" ] || return 1
    [ -d "$VWARD_SYSFS_NET" ] || return 1
    for _sv_if in "$VWARD_SYSFS_NET"/*; do
        [ -e "$_sv_if" ] && [ -r "$_sv_if/uevent" ] || return 1
        [ "${_sv_if##*/}" = "$VWARD_WAN_DEVICE" ] && continue
        vward_is_tunnel_sysfs "${_sv_if##*/}" && return 1
    done
    printf '%s %s %s\n' "$_sv_bind" "$_sv_wan" "$VWARD_WAN_DEVICE"
)

# Only a genuinely new setup is eligible: a complete native image that
# independently agrees with startup and has no routed/protected dependencies.
# Nothing is migrated, removed, saved or written to Keenetic. On uncertain
# framing (including known older firmware reads), HOLD rather than claim safe.
vward_setup_native_read()
(
    command -v timeout >/dev/null 2>&1 || return 1
    case "$1" in 'show running-config'|'more flash:startup-config') ;; *) return 1 ;; esac
    case "$3" in zero|frame) ;; *) return 1 ;; esac
    umask 077
    (ulimit -f 1024 || exit 1; timeout 4 "${VWARD_NDMC:-ndmc}" -c "$1") > "$2.raw" 2>"$2.err" || return 1
    [ ! -s "$2.err" ] && [ "$(wc -c < "$2.raw")" -lt 524288 ] || return 1
    sed 's/\r$//' "$2.raw" > "$2" || return 1
    LC_ALL=C awk -v empty="$3" '
        length($0)>8192 || NR>16384 {bad=1}
        /^! [$][$][$] Model: / {model++}
        /^system([[:space:]]|$)/ {sys++}
        /^interface[[:space:]]/ {iface++}
        NF {last=$0; low=tolower($0)}
        low ~ /^[[:space:]]*(error:|unknown command|access denied|--more--|[.][.][.]|([a-z0-9_]+::)+[a-z0-9_]+[[:space:]]+(error|warning|failed))/ {bad=1}
        empty=="zero" {
            if ($1=="route" && $2=="object-group") bad=1
            if (($1=="ip" || $1=="ipv6") && $2=="route") bad=1
            if ($1=="object-group" && $2=="fqdn") bad=1
            if ($1=="no" && (($2=="ip" || $2=="ipv6") && $3=="route")) bad=1
            if ($1=="interface" && tolower($2)~/(wireguard|opkgtun|openvpn|sstp|pptp|l2tp|ipsec|ike|proxy)/) bad=1
            if (tolower($0)~/adaptiveauto|force-vpn|auto reject/) bad=1
        }
        END {exit !(model==1 && sys==1 && iface>0 && last=="!" && !bad)}
    ' "$2" || return 1
    rm -f "$2.raw" "$2.err"
)

vward_setup_native_clear()
(
    umask 077
    _sc=$(mktemp -d "${TMPDIR:-/tmp}/vward-setup-proof.XXXXXX") || return 1
    trap 'rm -rf "$_sc"' EXIT
    trap 'exit 129' HUP
    trap 'exit 130' INT
    trap 'exit 143' TERM
    vward_setup_native_read 'show running-config' "$_sc/a" zero &&
        vward_setup_native_read 'more flash:startup-config' "$_sc/b" zero &&
        vward_setup_native_read 'show running-config' "$_sc/c" zero &&
        cmp -s "$_sc/a" "$_sc/b" && cmp -s "$_sc/a" "$_sc/c" || return 1
    # A configured interface absent from current RCI may be a lost/custom-named
    # tunnel. Do not equate omission with no dependencies.
    _sc_inv=$(vward_rci_get show/interface 4) || return 1
    _sc_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    printf '%s' "$_sc_inv" | "$_sc_jq" -ers 'select(length==1 and (.[0]|type=="object" and length>1 and length<=128))|.[0]|keys[]' > "$_sc/interfaces" || return 1
    LC_ALL=C awk 'NR==FNR {known[$0]=1; next}
        /^interface / {if (NF!=2 || !($2 in known) || seen[$2]++) bad=1}
        END {exit bad?1:0}' "$_sc/interfaces" "$_sc/a"
)

# A distinct read-only provider topology capability. Consumers must opt into
# this API explicitly; never promote the existing full routing profile or
# supply a WAN device in place of a VPN. Zero VPN and no native protected
# dependencies are independently verified; provider traffic is not a proof
# that VPN-protected flows can be sent there.
# A paused configured tunnel is not zero inventory. Verify its saved state,
# independent live identity and lack of forwarding rows before considering
# any ordinary-provider operation. The full profile remains gated.
vward_paused_values()
(
    vward_first_tunnel_pending && return 1
    _pv_dir=${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused
    [ -d "$_pv_dir" ] && [ ! -L "$_pv_dir" ] && [ -O "$_pv_dir" ] || return 1
    for _pv_file in before after receipt last-delete operation profile.before; do
        [ -f "$_pv_dir/$_pv_file" ] && [ ! -L "$_pv_dir/$_pv_file" ] && [ -O "$_pv_dir/$_pv_file" ] || return 1
    done
    _pv_kind=wireguard
    case "$(cat "$_pv_dir/operation")" in pause) ;; vless-pause) _pv_kind=opkgtun ;; *) return 1 ;; esac
    cmp -s "$VWARD_DEVICE_CONFIG" "$_pv_dir/profile.before" || return 1
    _pv_name=$(cat "$_pv_dir/last-delete"); _pv_dev=$(sed -n 's/^device=//p' "$_pv_dir/receipt")
    vward_valid_ndm_name "$_pv_name" && vward_valid_ifname "$_pv_dev" || return 1
    if [ "$_pv_kind" = opkgtun ]; then
        [ -f "$_pv_dir/token" ] && [ ! -L "$_pv_dir/token" ] && [ -O "$_pv_dir/token" ] || return 1
        "${VWARD_VLESS_ENGINE_BIN:-/opt/bin/vward-vless-engine.sh}" adoption-observed "$_pv_name" "$(cat "$_pv_dir/token")" >/dev/null 2>&1 || return 1
    fi
    _pv_tmp=$(umask 077; mktemp -d "${TMPDIR:-/tmp}/vward-paused-proof.XXXXXX") || return 1
    trap 'rm -rf "$_pv_tmp"' EXIT
    trap 'exit 129' HUP; trap 'exit 130' INT; trap 'exit 143' TERM
    vward_setup_native_read 'show running-config' "$_pv_tmp/r" frame &&
      vward_setup_native_read 'more flash:startup-config' "$_pv_tmp/s" frame &&
      vward_setup_native_read 'show running-config' "$_pv_tmp/r2" frame &&
      cmp -s "$_pv_dir/after" "$_pv_tmp/r" && cmp -s "$_pv_dir/after" "$_pv_tmp/s" && cmp -s "$_pv_dir/after" "$_pv_tmp/r2" || return 1
    # Obtain ordinary WAN/LAN identity independently of the full profile gate.
    _vward_profile_load_topology >/dev/null 2>&1 || :
    vward_valid_ifname "${VWARD_WAN_DEVICE:-}" && vward_valid_ipv4 "${VWARD_LAN_ADDRESS:-}" &&
      [ "$VWARD_WAN_DEVICE" != "$_pv_dev" ] && [ "$(vward_discover_wan_device)" = "$VWARD_WAN_DEVICE" ] || return 1
    _pv_wan=${VWARD_WAN_INTERFACE:-}; [ -n "$_pv_wan" ] || _pv_wan=$(vward_map_ndm_for_kernel "${_vp_devmap:-}" "$VWARD_WAN_DEVICE")
    vward_valid_ndm_name "$_pv_wan" || return 1
    _pv_jq=${VWARD_JQ_BIN:-$(vward_tool jq)}
    _pv_inv=$(vward_rci_get show/interface 4) || return 1
    printf '%s' "$_pv_inv" | "$_pv_jq" -es --arg n "$_pv_name" --arg w "$_pv_wan" --arg type "$_pv_kind" '
      length==1 and (.[0]|type=="object" and length>1 and length<=128 and
      has($n) and .[$n].id==$n and .[$n].state=="down" and (.[$n].type|ascii_downcase)==$type and
      has($w) and .[$w]["security-level"]=="public" and all(to_entries[]; .key==$n or ((.value.type|ascii_downcase) as $t |
      ["ethernet","gigabitethernet","fastethernet","vlan","bridge","port","wifimaster","accesspoint","pppoe","ppp","usbmodem","modem"]|index($t)!=null)))' >/dev/null 2>&1 || return 1
    _pv_wn=$(vward_rci_get "show/interface/system-name?name=$_pv_wan" 3) || return 1
    printf '%s' "$_pv_wn" | "$_pv_jq" -es --arg d "$VWARD_WAN_DEVICE" 'length==1 and (.[0] | (if type=="object" then .["system-name"] else . end)==$d)' >/dev/null 2>&1 || return 1
    for _pv_if in "$VWARD_SYSFS_NET"/*; do
        [ -e "$_pv_if" ] && [ -r "$_pv_if/uevent" ] || return 1
        case "${_pv_if##*/}" in "$_pv_dev"|"$VWARD_WAN_DEVICE") continue ;; esac
        vward_is_tunnel_sysfs "${_pv_if##*/}" && return 1
    done
    for _pv_f in inet inet6; do
        (ulimit -f 2048; timeout 5 ip -f "$_pv_f" -o route list table all) > "$_pv_tmp/route" 2> "$_pv_tmp/err" || return 1
        [ ! -s "$_pv_tmp/err" ] && [ "$(wc -c < "$_pv_tmp/route")" -lt 1048576 ] || return 1
        awk -v d="$_pv_dev" '{for(i=1;i<NF;i++)if($i=="dev" && $(i+1)==d)bad=1} END{exit bad?1:0}' "$_pv_tmp/route" || return 1
        (ulimit -f 32; timeout 4 ip -f "$_pv_f" -o rule list) > "$_pv_tmp/rule" 2> "$_pv_tmp/err" || return 1
        [ ! -s "$_pv_tmp/err" ] && [ "$(wc -c < "$_pv_tmp/rule")" -lt 16384 ] || return 1
        awk -v d="$_pv_dev" '{for(i=1;i<=NF;i++)if($i==d)bad=1} END{exit bad?1:0}' "$_pv_tmp/rule" || return 1
    done
    _pv_bind=$(vward_console_bind_values) || return 1
    printf '%s %s %s\n' "$_pv_bind" "$_pv_wan" "$VWARD_WAN_DEVICE"
)

vward_no_vpn_values()
(
    if [ -e "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ] || [ -L "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ]; then
        vward_paused_values; return $?
    fi
    _nv=$(vward_setup_values) && vward_setup_native_clear || return 1
    printf '%s\n' "$_nv"
)

# Provider-only callers explicitly choose this capability. Route mutation and
# VPN-dependent workers retain vward_profile_load, so a failed tunnel can
# never be treated as WAN. Do not call this from the generic routing loader.
vward_provider_profile_load()
{
    VWARD_PROFILE_MODE=unknown
    _np=$(vward_no_vpn_values) || return 1
    _vp_unresolved_tunnel=0
    vward_first_tunnel_pending && return 1
    if [ -e "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused" ]; then
        _vward_profile_load_topology >/dev/null 2>&1 || :
        [ -z "${VWARD_TUNNEL_INTERFACE:-}" ] || [ "$VWARD_TUNNEL_INTERFACE" = "$(cat "${VWARD_DEVICE_CONFIG%/*}/first-tunnel.paused/last-delete")" ] || return 1
        unset VWARD_TUNNEL_INTERFACE VWARD_TUNNEL_DEVICE VWARD_POLICY_GROUP
    else
        if _vward_profile_load_topology >/dev/null 2>&1; then return 1; fi
        [ "${_vp_unresolved_tunnel:-0}" = 1 ] && [ -z "${VWARD_TUNNEL_INTERFACE:-}" ] &&
            [ -z "${VWARD_TUNNEL_DEVICE:-}" ] && [ -z "${VWARD_POLICY_GROUP:-}" ] || return 1
    fi
    set -- $_np
    [ "$#" = 4 ] && [ "$1" = "$VWARD_LAN_ADDRESS" ] && [ "$2" = "$VWARD_CONSOLE_PORT" ] &&
        [ "$4" = "$VWARD_WAN_DEVICE" ] || return 1
    VWARD_WAN_INTERFACE=$3
    VWARD_PROFILE_MODE=provider-only
    export VWARD_PROFILE_MODE VWARD_RCI_BASE VWARD_CONSOLE_PORT VWARD_WAN_DEVICE VWARD_WAN_INTERFACE
    export VWARD_LAN_DEVICE VWARD_LAN_ADDRESS VWARD_LAN_SUBNET VWARD_DNS_SERVER VWARD_PROBE_DNS
    return 0
}

# Read-only numeric lookup proves the router's provider path, not client
# delivery. Refuse an unavailable, ambiguous or different device. Callers
# must request an ordinary/direct probe; no protected DNS domain uses this
# function as a fallback. BusyBox does not implement JSON or ip route test.
vward_provider_route_get()
(
    [ "$#" = 1 ] && vward_valid_ipv4 "$1" || return 1
    vward_provider_profile_load || return 1
    _pr=$(timeout 3 ip -f inet route get "$1") || return 1
    printf '%s\n' "$_pr" | awk -v t="$1" -v d="$VWARD_WAN_DEVICE" '
        NF {if(++n!=1 || $1!=t)bad=1; for(i=1;i<NF;i++)if($i=="dev"){dev++;if($(i+1)!=d)bad=1}}
        END {if(!bad&&n==1&&dev==1)print "provider "d; else exit 1}'
)
