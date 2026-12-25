#!/bin/sh
# VWARD tunnel engine («Контур AmneziaWG»): holds tunnels whose format the
# firmware cannot (AmneziaWG 3.x on KeeneticOS 5.1).  Keenetic makes an
# «OpkgTun» connection with its own TUN adapter (opkgtunN), and vward-awg
# (tools/vward-awg: amneziawg-go as a library, userspace, no kernel modules)
# attaches to that adapter and carries its packets to the server.  Keenetic
# keeps the address and routes, so lists and subnets go to it like to any
# Keenetic tunnel.  (A «Прокси» connection needed Keenetic's proxy client
# component, which some models do not have.)
#
# The program is downloaded only when the first such tunnel is added, from the
# awg-engine branch, and checked against the SHA-256 pinned below.  Tunnel
# files hold private keys: root-only, never printed, never in a process's
# arguments.
#
# vward-awg-engine.sh install | add DESCRIPTION FILE [keep] | replace NAME FILE [keep] | remove NAME |
#                     restart NAME | start NAME | disable NAME | enable NAME | supervise | stop | status
# Output: "result=..." / "info.key=value" lines, or "error=<code>".
PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH

ENGINE_ETC=${VWARD_AWG_ETC:-/opt/etc/vward/awg-engine}
ENGINE_SHARE=${VWARD_AWG_SHARE:-/opt/share/vward/awg-engine}
ENGINE_RUN=${VWARD_AWG_RUN:-/opt/var/run/vward/awg-engine}
ENGINE_LOG=${VWARD_AWG_LOG:-/opt/var/log/vward-awg-engine.log}
TUNNELS="$ENGINE_ETC/tunnels.tsv"
BIN="$ENGINE_SHARE/vward-awg"
CURL=${VWARD_CURL_BIN:-curl}
NDMC=${VWARD_NDMC:-ndmc}
HANDSHAKE_WAIT=${VWARD_AWG_HANDSHAKE_WAIT:-30}
MAX_TUNNELS=5
# Keenetic numbers OpkgTun connections 0-9; other programs may hold some.
OPKGTUN_MAX=9

AWG_VERSION=1.2.1
AWG_URL=${VWARD_AWG_URL:-https://raw.githubusercontent.com/Ziegfe1d/VWARD/awg-engine}

# get CURL-ARGUMENTS: a download through vward_fetch of the device profile: when curl crashes on
# HTTPS (Entware's OpenSSL 3.5.5 on some MIPS routers), uclient-fetch with mbedTLS downloads.
get() {
    command -v vward_fetch >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    if command -v vward_fetch >/dev/null 2>&1; then VWARD_CURL_BIN=$CURL; vward_fetch "$@"; else "$CURL" "$@"; fi
}

# SHA-256 of the unpacked program (tools/vward-awg/SHA256SUMS, a reproducible build).
awg_sum() {
    case "$1" in
        mipsle) echo 8b25dc552a32a167d14c311af26f518df28a862003c7d9875d1493010f3055c8 ;;
        mips) echo 3c176960b18e981b04d5fb7d2516664cb7b37ef4b7c9bbdd47875827b6873ebb ;;
        arm64) echo d24686806f754302b5abb18ce50cdd3b2008e1877180d90108a69fe74517fe03 ;;
        arm) echo 0ff2dd832ae71c8097aa9ea7888e355d98ad00c314cc7e558414865a756da023 ;;
        *) return 1 ;;
    esac
}

die() { [ "$1" != router_rejected ] || [ -z "${NDM_REASON:-}" ] || printf 'reason=%s\n' "$NDM_REASON"; printf 'error=%s\n' "$1"; exit "${2:-1}"; }
# Every line says who asked (VWARD_ACTOR: an agent, the Panel - the owner, or the shell).
log() { mkdir -p "${ENGINE_LOG%/*}" 2>/dev/null; printf '%s|AWG_ENGINE|%s|by=%s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" "${VWARD_ACTOR:-shell}" >> "$ENGINE_LOG" 2>/dev/null; }

TMPD=
AWG_LOCKED=0
cleanup() {
    if [ "$AWG_LOCKED" = 1 ]; then
        rm -f "$ENGINE_RUN/.awg-install.lock/pid"
        rmdir "$ENGINE_RUN/.awg-install.lock" 2>/dev/null || :
    fi
    [ -n "$TMPD" ] || return 0
    # Keep before images if an interrupted or foreign commit still owns them.
    grep -qxF "$TMPD" "$ENGINE_SHARE/install.pending" 2>/dev/null && return 0
    rm -rf "${TMPD:?}"
}
trap cleanup EXIT
trap 'exit 1' HUP INT TERM

# Keenetic MIPS is little-endian (MT7621, MT7628) or big-endian (EN75xx):
# uname says "mips" for both, the ELF header of the router's own shell tells.
engine_arch() {
    [ -z "${VWARD_AWG_ARCH:-}" ] || { echo "$VWARD_AWG_ARCH"; return 0; }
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

# Serializes tunnel creation with a binary/record update or recovery.
awg_install_lock() {
    mkdir -p "$ENGINE_RUN" || die write_failed
    ai_lock="$ENGINE_RUN/.awg-install.lock"
    if ! mkdir "$ai_lock" 2>/dev/null; then
        ai_owner=
        read -r ai_owner < "$ai_lock/pid" 2>/dev/null || :
        case "$ai_owner" in ''|*[!0-9]*) die engine_in_use 75 ;; esac
        if kill -0 "$ai_owner" 2>/dev/null || [ -d "/proc/$ai_owner" ]; then die engine_in_use 75; fi
        mkdir "$ai_lock/reap" 2>/dev/null || die engine_in_use 75
        if [ "$(cat "$ai_lock/pid" 2>/dev/null)" != "$ai_owner" ] ||
           kill -0 "$ai_owner" 2>/dev/null || [ -d "/proc/$ai_owner" ]; then
            rmdir "$ai_lock/reap" 2>/dev/null || :
            die engine_in_use 75
        fi
        rm -f "$ai_lock/pid"
        rmdir "$ai_lock/reap" && rmdir "$ai_lock" && mkdir "$ai_lock" 2>/dev/null || die engine_in_use 75
    fi
    AWG_LOCKED=1
    printf '%s\n' "$$" > "$ai_lock/pid" || die write_failed
}

awg_dormant() {
    [ ! -s "$TUNNELS" ] && [ ! -L "$TUNNELS" ] || return 1
    for ad_path in "$ENGINE_ETC"/t[0-9].conf "$ENGINE_RUN"/t[0-9].pid; do
        [ ! -e "$ad_path" ] && [ ! -L "$ad_path" ] || return 1
    done
    for ad_exe in "${VWARD_PROC:-/proc}"/[0-9]*/exe; do
        [ ! "$BIN" -ef "$ad_exe" ] || return 1
    done
}

awg_local_authority() {
    [ ! -L "$1" ] && [ -O "$1" ] || return 1
    LC_ALL=C ls -ld "$1" 2>/dev/null | awk 'NR==1 && substr($1,6,1)!="w" && substr($1,9,1)!="w" {ok=1} END{exit !ok}'
}

awg_exact_version() (
    [ -f "$1" ] && [ -x "$1" ] && awg_local_authority "$1" && awg_local_authority "${1%/*}" || exit 1
    command -v timeout >/dev/null 2>&1 || exit 1
    umask 077
    av_file=$(mktemp "${TMPDIR:-/tmp}/vward-awg-version.XXXXXX") || exit 1
    trap 'rm -f "$av_file"' EXIT
    ( ulimit -f 1 && exec timeout -s KILL 2 "$1" -v ) >"$av_file" 2>/dev/null || exit 1
    LC_ALL=C awk 'NR == 1 && NF == 2 && $1 == "vward-awg" && length($2) <= 23 &&
      $2 ~ /^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$/ {v=$2}
      END {if (NR != 1 || v == "") exit 1; print v}' "$av_file"
)

awg_digest() {
    [ ! -L "$1" ] || return 1
    [ -e "$1" ] || { printf '%s\n' -; return 0; }
    [ -f "$1" ] && awg_local_authority "$1" || return 1
    ag_hash=$(sha256_of "$1") || return 1
    case "$ag_hash" in ''|*[!0-9a-f]*) return 1 ;; esac
    [ "${#ag_hash}" -eq 64 ] || return 1
    printf '%s\n' "$ag_hash"
}

# Refuse to overwrite foreign bytes. Restore from preserved copies, so even
# interruption during rollback leaves enough evidence for the next recovery.
awg_restore_file() (
    af_file=$1 af_saved=$2 af_old=$3 af_new=$4
    af_current=$(awg_digest "$af_file") || exit 1
    [ "$af_current" = "$af_old" ] && exit 0
    [ "$af_current" = "$af_new" ] || exit 1
    if [ "$af_old" = - ]; then
        rm -f "$af_file" || exit 1
    else
        [ "$(awg_digest "$af_saved")" = "$af_old" ] &&
            cp -p "$af_saved" "$af_saved.restore" &&
            mv -f "$af_saved.restore" "$af_file" || exit 1
    fi
    [ "$(awg_digest "$af_file")" = "$af_old" ]
)

awg_restore_install() {
    awg_dormant || return 1
    [ -f "$ENGINE_SHARE/install.pending" ] && awg_local_authority "$ENGINE_SHARE/install.pending" &&
        awg_local_authority "$ENGINE_SHARE" || return 1
    ai_dir=
    read -r ai_dir < "$ENGINE_SHARE/install.pending" || return 1
    case "$ai_dir" in "$ENGINE_SHARE"/.install.[A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9][A-Za-z0-9]) ;; *) return 1 ;; esac
    [ -d "$ai_dir" ] && awg_local_authority "$ai_dir" &&
        [ -f "$ai_dir/state" ] && awg_local_authority "$ai_dir/state" || return 1
    read -r ai_ob ai_ov ai_nb ai_nv ai_extra < "$ai_dir/state" || return 1
    [ -z "$ai_extra" ] && [ -n "$ai_ob" ] && [ -n "$ai_ov" ] && [ -n "$ai_nb" ] && [ -n "$ai_nv" ] || return 1
    ai_current_bin=$(awg_digest "$BIN") && ai_current_ver=$(awg_digest "$ENGINE_SHARE/version") || return 1
    { [ "$ai_current_bin" = "$ai_ob" ] || [ "$ai_current_bin" = "$ai_nb" ]; } &&
        { [ "$ai_current_ver" = "$ai_ov" ] || [ "$ai_current_ver" = "$ai_nv" ]; } || return 1
    [ "$(awg_digest "$ai_dir/bin.before")" = "$ai_ob" ] &&
        [ "$(awg_digest "$ai_dir/version.before")" = "$ai_ov" ] || return 1
    awg_restore_file "$BIN" "$ai_dir/bin.before" "$ai_ob" "$ai_nb" &&
        awg_restore_file "$ENGINE_SHARE/version" "$ai_dir/version.before" "$ai_ov" "$ai_nv" || return 1
    sync
    grep -qxF "$ai_dir" "$ENGINE_SHARE/install.pending" && rm -f "$ENGINE_SHARE/install.pending" || return 1
    sync
    rm -rf "$ai_dir"
}

# The candidate describes the bundled pin, not the latest upstream release.
# It is derived locally; no network request or installation lock during GET.
awg_pinned_candidate() (
    [ "$(uname -s)" = Linux ] || exit 1
    awg_dormant && [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || exit 1
    ac_bin=$(awg_digest "$BIN") && ac_record=$(awg_digest "$ENGINE_SHARE/version") || exit 1
    [ "$ac_bin" != - ] && [ "$ac_record" != - ] || exit 1
    ac_old=$(awg_exact_version "$BIN") || exit 1
    [ "$(head -c 64 "$ENGINE_SHARE/version")" = "$ac_old" ] || exit 1
    LC_ALL=C awk -v old="$ac_old" -v new="$AWG_VERSION" 'BEGIN {
        split(old,o,"."); split(new,n,".");
        for (i=1;i<=3;i++) {
            if (o[i] == n[i]) continue;
            if (length(o[i]) != length(n[i])) exit (length(o[i]) < length(n[i]) ? 0 : 1);
            exit (("s" o[i]) < ("s" n[i]) ? 0 : 1);
        }
        exit 1;
    }' || exit 1
    ac_arch=$(engine_arch) || exit 1
    ac_pin=$(awg_sum "$ac_arch") || exit 1
    ac_token=$(printf '%s\n' awg-update-v1 Linux "$ac_arch" "$ac_old" "$ac_bin" "$ac_record" "$AWG_VERSION" "$ac_pin" |
        sha256sum | cut -d' ' -f1) || exit 1
    [ "${#ac_token}" -eq 64 ] || exit 1
    awg_dormant && [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] &&
        [ "$(awg_digest "$BIN")" = "$ac_bin" ] && [ "$(awg_digest "$ENGINE_SHARE/version")" = "$ac_record" ] || exit 1
    printf 'installed=%s\ncandidate=%s\nos=linux\narch=%s\ntoken=%s\n' "$ac_old" "$AWG_VERSION" "$ac_arch" "$ac_token"
)

op_install_inner() {
    ai_pin=${1:-}
    [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || die install_recovery_required 75
    if [ -n "$ai_pin" ]; then
        awg_dormant || die engine_in_use 75
        [ "$(awg_pinned_candidate | sed -n 's/^token=//p')" = "$ai_pin" ] || die candidate_changed 75
    fi
    ai_old_bin=$(awg_digest "$BIN") && ai_old_ver=$(awg_digest "$ENGINE_SHARE/version") || die unsafe_install_target
    if [ -x "$BIN" ] && [ "$(cat "$ENGINE_SHARE/version" 2>/dev/null)" = "$AWG_VERSION" ] &&
       [ "$(awg_exact_version "$BIN")" = "$AWG_VERSION" ]; then echo "result=unchanged"; return 0; fi
    awg_dormant || die engine_in_use 75
    a=$(engine_arch) || die arch_unsupported
    want=$(awg_sum "$a") || die arch_unsupported
    mkdir -p "$ENGINE_SHARE" || die write_failed
    awg_local_authority "$ENGINE_SHARE" || die unsafe_install_target
    TMPD=$(mktemp -d "$ENGINE_SHARE/.install.XXXXXX" 2>/dev/null) || die write_failed
    get -fsSL --connect-timeout 15 --max-time 300 --max-filesize 8388608 \
        -o "$TMPD/p.gz" "$AWG_URL/vward-awg-linux-$a.gz" 2>/dev/null || die download_failed
    # Bound temporary expanded size as well as downloaded bytes.
    ( ulimit -f 32768 && exec gunzip -c "$TMPD/p.gz" ) > "$TMPD/vward-awg" 2>/dev/null || die package_damaged
    [ "$(awg_digest "$TMPD/vward-awg")" = "$want" ] || die checksum_mismatch
    chmod 0755 "$TMPD/vward-awg" || die write_failed
    [ "$(awg_exact_version "$TMPD/vward-awg")" = "$AWG_VERSION" ] || die binary_version_mismatch
    printf '%s\n' "$AWG_VERSION" > "$TMPD/version.new" || die write_failed
    ai_new_ver=$(awg_digest "$TMPD/version.new") || die write_failed
    awg_dormant || die engine_in_use 75
    [ -z "$ai_pin" ] || [ "$(awg_pinned_candidate | sed -n 's/^token=//p')" = "$ai_pin" ] || die candidate_changed 75
    [ "$(awg_digest "$BIN")" = "$ai_old_bin" ] &&
        [ "$(awg_digest "$ENGINE_SHARE/version")" = "$ai_old_ver" ] || die install_concurrent 75
    [ "$ai_old_bin" = - ] || cp -p "$BIN" "$TMPD/bin.before" || die backup_failed
    [ "$ai_old_ver" = - ] || cp -p "$ENGINE_SHARE/version" "$TMPD/version.before" || die backup_failed
    [ "$(awg_digest "$TMPD/bin.before")" = "$ai_old_bin" ] &&
        [ "$(awg_digest "$TMPD/version.before")" = "$ai_old_ver" ] || die backup_failed
    printf '%s %s %s %s\n' "$ai_old_bin" "$ai_old_ver" "$want" "$ai_new_ver" > "$TMPD/state" &&
        printf '%s\n' "$TMPD" > "$TMPD/pending" &&
        mv -f "$TMPD/pending" "$ENGINE_SHARE/install.pending" || die write_failed
    sync
    if ! { mv -f "$TMPD/vward-awg" "$BIN" && mv -f "$TMPD/version.new" "$ENGINE_SHARE/version"; }; then
        awg_restore_install || die install_recovery_required 75
        die write_failed
    fi
    if ! { [ "$(awg_digest "$BIN")" = "$want" ] &&
           [ "$(awg_digest "$ENGINE_SHARE/version")" = "$ai_new_ver" ] &&
           [ "$(awg_exact_version "$BIN")" = "$AWG_VERSION" ]; }; then
        awg_restore_install || die install_recovery_required 75
        die install_readback_failed
    fi
    sync
    grep -qxF "$TMPD" "$ENGINE_SHARE/install.pending" && rm -f "$ENGINE_SHARE/install.pending" ||
        die install_recovery_required 75
    sync
    log "installed vward-awg $AWG_VERSION arch=$a"
    echo "result=changed"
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
    # ndm COMMAND: one Keenetic command (never a key); its own words go to the log on refusal.
    ndm_out=$("$NDMC" -c "$1" 2>&1) || { NDM_REASON="$1: $(ndm_why)"; log "refused: $NDM_REASON"; return 1; }
    printf '%s\n' "$ndm_out" | grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command|not found|no such)' || return 0
    NDM_REASON="$1: $(ndm_why)"; log "refused: $NDM_REASON"
    return 1
}
ndm_why() { printf '%s' "$ndm_out" | tr -cs 'A-Za-z0-9 ._:,()"/[]-' ' ' | cut -c1-200; }

# free_opkgtun: the first OpkgTun number no connection in Keenetic uses.
free_opkgtun() {
    rc=$("$NDMC" -c "show running-config" 2>/dev/null) || return 1
    k=0
    while [ "$k" -le "$OPKGTUN_MAX" ]; do
        printf '%s\n' "$rc" | grep -qx "interface OpkgTun$k" || { echo "$k"; return 0; }
        k=$((k + 1))
    done
    return 1
}

# conf_address FILE: the tunnel's IPv4 address as "ADDRESS MASK" for Keenetic.
conf_address() {
    tr -d '\r' < "$1" | awk -F'=' 'tolower($1) ~ /^[ \t]*address[ \t]*$/ {
        n = split($2, a, ",")
        for (i = 1; i <= n; i++) {
            v = a[i]; gsub(/[ \t]/, "", v)
            if (v !~ /^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+(\/[0-9]+)?$/) continue
            p = 32; if (split(v, b, "/") == 2) {v = b[1]; p = b[2] + 0}
            if (p < 1 || p > 32) continue
            m = ""; for (j = 0; j < 4; j++) {bits = p - 8 * j; if (bits > 8) bits = 8; if (bits < 0) bits = 0
                m = m (j ? "." : "") (256 - 2 ^ (8 - bits)) % 256}
            print v " " m; exit
        }
    }'
}

adapter_of() { printf 'opkgtun%s\n' "${1#OpkgTun}"; }

# procs_of SLOT: every running program started with the slot's configuration, whatever the
# pid file says. A stale pid file left an old program holding the adapter while a «restart»
# started a second one beside it (Viva 2026-10-04: the broken Xray lived on for hours).
# cmdline_has PID TEXT: the program's command line holds TEXT. Read by the shell itself (it drops
# the NULs between the arguments): the router's BusyBox grep stops at the first NUL of a line and
# never finds the configuration after «-c» (11.11.2026, as in the VLESS engine).
cmdline_has() {
    ch_l=
    IFS= read -r ch_l < "${VWARD_PROC:-/proc}/$1/cmdline" 2>/dev/null || :
    case "$ch_l" in *"$2"*) return 0 ;; esac
    return 1
}

# engine_pids: the running programs named like the engine (comm), builtins only.
engine_pids() {
    for ep_d in "${VWARD_PROC:-/proc}"/[0-9]*; do
        ep_c=
        read -r ep_c < "$ep_d/comm" 2>/dev/null || continue
        [ "$ep_c" = "${VWARD_ENGINE_COMM:-vward-awg}" ] && echo "${ep_d##*/}"
    done
}

# A slot owner is a live engine with the exact -c argument. The start time
# distinguishes a PID recycled between TERM and KILL. Never trust a stale PID file.
slot_process_start() {
    sp_p=$1 sp_slot=$2 sp_proc=${VWARD_PROC:-/proc}
    [ "$(cat "$sp_proc/$sp_p/comm" 2>/dev/null)" = "${VWARD_ENGINE_COMM:-vward-awg}" ] || return 1
    sp_stat=$(cat "$sp_proc/$sp_p/stat" 2>/dev/null) || return 1
    sp_stat=${sp_stat##*) }
    set -- $sp_stat
    [ "$#" -ge 20 ] || return 1
    case "$1" in Z|X|x) return 1 ;; esac
    sp_start=${20}
    case "$sp_start" in ''|*[!0-9]*) return 1 ;; esac
    tr '\000' '\n' 2>/dev/null < "$sp_proc/$sp_p/cmdline" |
        awk -v c="$ENGINE_ETC/t$sp_slot.conf" 'p=="-c" && $0==c {found=1} {p=$0} END {exit !found}' || return 1
    printf '%s\n' "$sp_start"
}

procs_of() {
    for po_p in $(engine_pids); do
        slot_process_start "$po_p" "$1" >/dev/null || continue
        echo "$po_p"
    done
}

# pid_of SLOT: the tunnel's program while it runs, found by its own configuration.
pid_of() {
    p=$(cat "$ENGINE_RUN/t$1.pid" 2>/dev/null)
    case "$p" in ''|*[!0-9]*) p= ;; esac
    [ -z "$p" ] || slot_process_start "$p" "$1" >/dev/null || p=
    [ -n "$p" ] || p=$(procs_of "$1" | head -n 1)
    [ -n "$p" ] || return 1
    echo "$p" > "$ENGINE_RUN/t$1.pid" 2>/dev/null
    echo "$p"
}

start_one() {
    # start_one SLOT NAME: the tunnel's program in the background on Keenetic's adapter.
    mkdir -p "$ENGINE_RUN" || return 1
    [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || return 1
    [ -z "$(pid_of "$1")" ] || return 0
    rm -f "$ENGINE_RUN/t$1.down"
    # Measured on Viva (MT7621, 4 threads): two threads move as much as four (13-22 Mbit/s
    # either way, the channel varies more) at 27% of the CPU instead of 37-48%, and leave the
    # other two to the router. A memory limit (24 MiB, GOGC=50) cut the speed to 3 Mbit/s.
    (
        GOMAXPROCS=${VWARD_AWG_THREADS:-2} GOGC=100 GODEBUG=madvdontneed=1
        export GOMAXPROCS GOGC GODEBUG
        # Started from a background job (lowest priority): the tunnel carries the owner's
        # traffic and takes the normal priority back.
        VWARD_TUNNEL_NICE=
        [ "${VWARD_BACKGROUND:-0}" != 1 ] || VWARD_TUNNEL_NICE="nice -n -19"
        # fd 3 (an add's step channel) is not the tunnel's to keep open.
        exec $VWARD_TUNNEL_NICE "$BIN" -i "$(adapter_of "$2")" -c "$ENGINE_ETC/t$1.conf" -s "$ENGINE_RUN/t$1.state" </dev/null >/dev/null 2>"$ENGINE_RUN/t$1.err" 3>&-
    ) &
    echo $! > "$ENGINE_RUN/t$1.pid"
    st_now=$(date +%s)
    echo "$st_now" > "$ENGINE_RUN/t$1.started"
    mkdir -p "$STARTS_DIR" 2>/dev/null
    { [ ! -r "$STARTS_DIR/t$1" ] || tail -n 20 "$STARTS_DIR/t$1"; echo "$st_now"; } > "$STARTS_DIR/t$1.new" 2>/dev/null &&
        mv -f "$STARTS_DIR/t$1.new" "$STARTS_DIR/t$1"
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
    if [ -r "$STARTS_DIR/t$1" ]; then
        rd_c=$(awk -v n="$rd_now" '$1 + 3600 > n' "$STARTS_DIR/t$1" | wc -l)
        rd_last=$(tail -n 1 "$STARTS_DIR/t$1")
    fi
    case "$rd_last" in ''|*[!0-9]*) rd_last=0 ;; esac
    if [ $((rd_now - rd_last)) -ge 900 ]; then
        [ ! -e "$STARTS_DIR/t$1.gaveup" ] || rm -f "$STARTS_DIR/t$1.gaveup"
        return 0
    fi
    if [ "$rd_c" -ge "${VWARD_ENGINE_STARTS_MAX:-6}" ]; then
        [ ! -e "$STARTS_DIR/t$1.gaveup" ] || return 1
        : > "$STARTS_DIR/t$1.gaveup"
        log "$2: started $rd_c times within the hour, next try 15 minutes after the last start"
        command -v vward_note >/dev/null 2>&1 ||
            { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
        ! command -v vward_note >/dev/null 2>&1 ||
            vward_note warn "«{t}» перезапускался $rd_c раз за час" \
                "Туннель не работает после перезапусков: программа останавливается или сервер не отвечает. Следующая попытка - через 15 минут после последней, и так пока туннель не заработает. Проверьте сервер или подписку; кнопка «Перезапустить» работает и сейчас." \
                "t-$2"
        return 1
    fi
    [ ! -e "$STARTS_DIR/t$1.gaveup" ] || rm -f "$STARTS_DIR/t$1.gaveup"
    rd_wait=${VWARD_ENGINE_BACKOFF:-60} rd_i=1
    while [ "$rd_i" -lt "$rd_c" ] && [ "$rd_wait" -lt 480 ]; do rd_wait=$((rd_wait * 2)) rd_i=$((rd_i + 1)); done
    [ $((rd_now - rd_last)) -ge "$rd_wait" ]
}

# recent SLOT: the program was (re)started within the cooldown (180 s). The guard, the
# minute check and a restart from the Panel do not restart it again on top of each other
# (Viva 2026-10-04: four restarts in a minute, the tunnel never settled), and a tunnel that
# has just started gets the time to settle before it is judged silent.
recent() {
    rs=$(cat "$ENGINE_RUN/t$1.started" 2>/dev/null)
    case "$rs" in ''|*[!0-9]*) return 1 ;; esac
    [ $(( $(date +%s) - rs )) -lt "${VWARD_ENGINE_COOLDOWN:-180}" ]
}

stop_one() {
    # Capture only the current slot's owners. Revalidate each PID and start time
    # before signalling it; a reused PID or a different slot is not ours to kill.
    so_tokens=$(for so_pid in $(procs_of "$1"); do
        so_start=$(slot_process_start "$so_pid" "$1") || continue
        printf '%s:%s\n' "$so_pid" "$so_start"
    done)
    for so_token in $so_tokens; do
        so_pid=${so_token%:*}
        [ "$(slot_process_start "$so_pid" "$1")" = "${so_token#*:}" ] || continue
        kill "$so_pid" 2>/dev/null || :
    done
    [ -z "$so_tokens" ] || sleep 1
    for so_token in $so_tokens; do
        so_pid=${so_token%:*}
        [ "$(slot_process_start "$so_pid" "$1")" = "${so_token#*:}" ] || continue
        kill -9 "$so_pid" 2>/dev/null || :
    done
    # Sending SIGKILL is not proof of death. Do not remove the state/PID or
    # start on the same adapter until no live owner can be found. Bound a
    # stalled stop separately from the unchanged handshake wait.
    so_wait=0
    while [ -n "$(procs_of "$1")" ]; do
        [ "$so_wait" -lt 3 ] || { log "slot=$1 stop not confirmed"; return 1; }
        so_wait=$((so_wait+1))
        sleep 1
    done
    rm -f "$ENGINE_RUN/t$1.pid" "$ENGINE_RUN/t$1.state"
}

# traffic_said N: what went to the server and what came back, for the Panel when no handshake
# came (sent, nothing back: the server does not take the key or its answers do not arrive).
traffic_said() {
    printf 'reason=sent %s bytes, received %s\n' "$(sed -n 's/^tx=//p' "$ENGINE_RUN/t$1.state" 2>/dev/null | head -n 1)" \
        "$(sed -n 's/^rx=//p' "$ENGINE_RUN/t$1.state" 2>/dev/null | head -n 1)"
}

# The program writes the last handshake time to its state file (never a key).
handshake_age() {
    h=$(sed -n 's/^handshake=//p' "$ENGINE_RUN/t$1.state" 2>/dev/null)
    case "$h" in ''|*[!0-9]*|0) return 1 ;; esac
    echo $(( $(date +%s) - h ))
}

# step NAME: where an add stands, for the Panel's progress window (fd 3 when the caller
# opened it; nothing otherwise).
step() { { printf 'step=%s\n' "$1" >&3; } 2>/dev/null || :; }

# «keep» (add, replace): the owner chose to keep the tunnel although the server did not answer
# the first time: the wait is short and a silent server no longer undoes the work.
op_add() {
    [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || die install_recovery_required 75
    desc=$1 conf=$2 keep=${3:-}
    case "$desc" in ''|*'"'*|*"$(printf '\134')"*) die invalid_description 64 ;; esac
    [ "${#desc}" -le 64 ] || die invalid_description 64
    [ -f "$conf" ] && [ ! -L "$conf" ] && grep -qi '^\[Interface\]' "$conf" && grep -qi '^\[Peer\]' "$conf" || die conf_syntax 64
    addr=$(conf_address "$conf"); [ -n "$addr" ] || die conf_no_address 64
    [ -x "$BIN" ] && [ "$(cat "$ENGINE_SHARE/version" 2>/dev/null)" = "$AWG_VERSION" ] ||
        { step download; ( AWG_LOCKED=0; trap cleanup EXIT; op_install_inner ) >/dev/null; } || die engine_install_failed
    mkdir -p "$ENGINE_ETC" && chmod 0700 "$ENGINE_ETC" || die write_failed
    n=$(free_slot) || die engine_full
    k=$(free_opkgtun) || die no_free_tunnel
    name="OpkgTun$k"
    (umask 077; tr -d '\r' < "$conf" > "$ENGINE_ETC/t$n.conf") || die write_failed
    "$BIN" -n -c "$ENGINE_ETC/t$n.conf" >/dev/null 2>&1 || { rm -f "$ENGINE_ETC/t$n.conf"; die conf_rejected; }
    # Keenetic makes the connection and its adapter first; the program attaches to it.
    undo() { stop_one "$n" || die engine_stop_failed; ndm "no interface $name" >/dev/null 2>&1; rm -f "$ENGINE_ETC/t$n.conf" "$ENGINE_RUN/t$n.err"; }
    step router
    for c in "interface $name" "interface $name description \"$desc\"" "interface $name ip address $addr" \
             "interface $name security-level public" "interface $name ip tcp adjust-mss pmtu" "interface $name up"; do
        ndm "$c" || { undo; die router_rejected; }
    done
    step program
    start_one "$n" "$name" || { undo; die engine_start_failed; }
    step handshake
    w=0 hw=$HANDSHAKE_WAIT nohs=0
    [ "$keep" != keep ] || [ "$hw" -le 10 ] || hw=10
    until handshake_age "$n" >/dev/null; do
        w=$((w + 2))
        if [ "$w" -gt "$hw" ]; then
            [ "$keep" = keep ] || { traffic_said "$n"; undo; die tunnel_no_handshake; }
            nohs=1; break
        fi
        sleep 2
    done
    step save
    ndm "system configuration save" || { undo; die config_save_failed; }
    printf '%s\t%s\t-\t%s\n' "$n" "$name" "$desc" >> "$TUNNELS"
    log "added $name slot=$n$([ "$nohs" = 0 ] || echo ' handshake=none')"
    printf 'info.name=%s\n' "$name"
    [ "$nohs" = 0 ] || printf 'info.handshake=none\n'
    echo "result=changed"
}

# replace NAME FILE [keep]: the tunnel's file is swapped and its program restarts on it. A file
# the program does not take, a refused address or a silent server (without «keep») put the old
# file back, so the tunnel the lists point to stays as it was.
op_replace() {
    name=$1 conf=$2 keep=${3:-}
    row=$(row_of "$name")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    [ -f "$conf" ] && [ ! -L "$conf" ] && grep -qi '^\[Interface\]' "$conf" && grep -qi '^\[Peer\]' "$conf" || die conf_syntax 64
    addr=$(conf_address "$conf"); [ -n "$addr" ] || die conf_no_address 64
    [ -x "$BIN" ] || die engine_unavailable
    cur="$ENGINE_ETC/t$n.conf" new="$ENGINE_ETC/t$n.conf.new" old="$ENGINE_ETC/t$n.conf.old"
    (umask 077; tr -d '\r' < "$conf" > "$new") || die write_failed
    "$BIN" -n -c "$new" >/dev/null 2>&1 || { rm -f "$new"; die conf_rejected; }
    oaddr=$(conf_address "$cur")
    (umask 077; cp "$cur" "$old") || { rm -f "$new"; die write_failed; }
    restore() {
        # Never change the configuration of an owner we have not stopped.
        stop_one "$n" || die engine_stop_failed
        mv -f "$old" "$cur"
        [ "$oaddr" = "$addr" ] || ndm "interface $name ip address $oaddr" >/dev/null 2>&1
        [ -e "$ENGINE_ETC/t$n.off" ] || start_one "$n" "$name"
    }
    step router
    stop_one "$n" || { rm -f "$new" "$old"; die engine_stop_failed; }
    if [ "$oaddr" != "$addr" ]; then
        ndm "interface $name ip address $addr" || { rm -f "$new" "$old"; [ -e "$ENGINE_ETC/t$n.off" ] || start_one "$n" "$name"; die router_rejected; }
    fi
    mv -f "$new" "$cur" || { restore; rm -f "$new"; die write_failed; }
    nohs=0
    if [ ! -e "$ENGINE_ETC/t$n.off" ]; then
        step program
        start_one "$n" "$name" || { restore; die engine_start_failed; }
        step handshake
        w=0 hw=$HANDSHAKE_WAIT
        [ "$keep" != keep ] || [ "$hw" -le 10 ] || hw=10
        until handshake_age "$n" >/dev/null; do
            w=$((w + 2))
            if [ "$w" -gt "$hw" ]; then
                [ "$keep" = keep ] || { traffic_said "$n"; restore; die tunnel_no_handshake; }
                nohs=1; break
            fi
            sleep 2
        done
    fi
    step save
    ndm "system configuration save" || { restore; die config_save_failed; }
    rm -f "$old"
    log "replaced $name slot=$n"
    [ "$nohs" = 0 ] || printf 'info.handshake=none\n'
    echo "result=changed"
}

op_remove() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    stop_one "$n" || die engine_stop_failed
    ndm "no interface $1" && ndm "system configuration save" || die router_rejected
    rm -f "$ENGINE_ETC/t$n.conf" "$ENGINE_ETC/t$n.wp" "$ENGINE_ETC/t$n.off" "$ENGINE_RUN/t$n.err"
    awk -F'\t' -v p="$1" '$2 != p' "$TUNNELS" > "$TUNNELS.new" && mv -f "$TUNNELS.new" "$TUNNELS"
    log "removed $1"
    echo "result=changed"
}

# stop_orphans: a program whose slot no tunnel has any more (a removal that did not stop
# it, seen on Viva 2026-10-04) holds an adapter and memory for nothing: it is stopped.
stop_orphans() {
    for so_p in $(engine_pids); do
        cmdline_has "$so_p" "$ENGINE_ETC/t" || continue
        c=$(tr '\000' '\n' 2>/dev/null < "${VWARD_PROC:-/proc}/$so_p/cmdline" | grep -F -- "$ENGINE_ETC/t" | head -n 1)
        k=${c##*/t}; k=${k%.conf}
        case "$k" in ''|*[!0-9]*) continue ;; esac
        awk -F '\t' -v n="$k" '$1 == n {f = 1} END {exit !f}' "$TUNNELS" 2>/dev/null && continue
        kill "$so_p" 2>/dev/null && log "stopped the program of a removed tunnel (slot $k)"
    done
}

# link_up ADAPTER: 0 when the adapter is switched on, 1 when off, 2 when there is no such
# adapter (nothing to say).
link_up() {
    f=$(cat "${VWARD_SYSFS_NET:-/sys/class/net}/$1/flags" 2>/dev/null) || return 2
    [ -n "$f" ] || return 2
    [ $((f & 1)) = 1 ]
}

# A stopped program starts again; after Keenetic switched the interface off and on (the
# guard does), the program starts afresh on the adapter (Xray stopped carrying anything
# after it on Viva 2026-10-04; the same restart for this engine costs a handshake).
# supervise: every minute (from the tunnel health check): a tunnel whose program
# stopped is started again.  Nothing to do - nothing runs.
op_supervise() {
    stop_orphans
    [ -s "$TUNNELS" ] && [ -x "$BIN" ] || { echo "result=unchanged"; return 0; }
    started=0
    while IFS="$(printf '\t')" read -r n name port desc; do
        case "$name" in OpkgTun[0-9]) ;; *) continue ;; esac
        [ ! -e "$ENGINE_ETC/t$n.off" ] || continue
        if [ -z "$(pid_of "$n")" ]; then
            restart_due "$n" "$name" || continue
            start_one "$n" "$name" && started=$((started + 1)) && log "restarted $name"
            continue
        fi
        link_up "$(adapter_of "$name")"
        case $? in
            1) : > "$ENGINE_RUN/t$n.down"; continue ;;
            2) continue ;;
        esac
        [ -e "$ENGINE_RUN/t$n.down" ] || continue
        if recent "$n"; then rm -f "$ENGINE_RUN/t$n.down"; continue; fi
        restart_due "$n" "$name" || continue
        stop_one "$n" || continue
        start_one "$n" "$name" && started=$((started + 1)) && log "restarted $name on its adapter"
    done < "$TUNNELS"
    [ "$started" = 0 ] && echo "result=unchanged" || echo "result=changed"
}

# restart NAME: the tunnel's program again (the Panel's «Перезапустить»), then its handshake.
# kick NAME: a restart unless the program has just been (re)started (the guard's own
# attempt when the server stops answering).
op_kick() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    ! recent "$(printf '%s' "$row" | cut -f1)" || { echo "result=unchanged"; return 0; }
    restart_due "$(printf '%s' "$row" | cut -f1)" "$1" || { echo "result=unchanged"; return 0; }
    op_restart "$1"
}

op_restart() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    stop_one "$n" || die engine_stop_failed
    step program
    start_one "$n" "$1" || die engine_start_failed
    step handshake
    w=0
    until handshake_age "$n" >/dev/null; do
        w=$((w + 2))
        [ "$w" -le "$HANDSHAKE_WAIT" ] || die tunnel_no_handshake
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
    stop_one "$n" || die engine_stop_failed
    start_one "$n" "$1" || die engine_start_failed
    log "started $1 by request"
    echo "result=changed"
}

op_stop() {
    [ -f "$TUNNELS" ] || { echo "result=unchanged"; return 0; }
    stop_failed=0
    while IFS="$(printf '\t')" read -r n name port desc; do stop_one "$n" || stop_failed=1; done < "$TUNNELS"
    [ "$stop_failed" = 0 ] || die engine_stop_failed
    echo "result=changed"
}

# status: plain facts for the Panel, never the keys.
op_status() {
    printf 'info.installed=%s\n' "$([ -x "$BIN" ] && echo 1 || echo 0)"
    printf 'info.version=%s\n' "$(cat "$ENGINE_SHARE/version" 2>/dev/null)"
    printf 'info.arch=%s\n' "$(engine_arch 2>/dev/null)"
    [ -f "$TUNNELS" ] && while IFS="$(printf '\t')" read -r n name port desc; do
        p=$(pid_of "$n") || :
        age=$(handshake_age "$n" 2>/dev/null) || age=
        rss=; [ -z "$p" ] || rss=$(awk '/^VmRSS:/ {print $2}' "/proc/$p/status" 2>/dev/null)
        ep=$(sed -n 's/^[Ee]ndpoint *= *//p' "$ENGINE_ETC/t$n.conf" 2>/dev/null | head -n 1)
        # Traffic from the program's own state (Keenetic does not see the peer of an OpkgTun).
        rx=; tx=; [ -z "$p" ] || { rx=$(sed -n 's/^rx=//p' "$ENGINE_RUN/t$n.state" 2>/dev/null); tx=$(sed -n 's/^tx=//p' "$ENGINE_RUN/t$n.state" 2>/dev/null); }
        printf 'tunnel=%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n' "$name" "$([ -n "$p" ] && echo 1 || echo 0)" "$age" "$rss" "$ep" "$desc" "$rx" "$tx" "$([ -e "$ENGINE_ETC/t$n.off" ] && echo 1 || echo 0)"
    done < "$TUNNELS"
    echo "result=status"
}

# disable NAME / enable NAME: the owner switched the tunnel off in the Panel. Its program
# stops and supervise leaves it alone until it is switched on again (a flag file, so the
# choice outlives a reboot).
op_disable() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    stop_one "$n" || die engine_stop_failed
    : > "$ENGINE_ETC/t$n.off" || die write_failed
    log "disabled $1"
    echo "result=changed"
}

op_enable() {
    row=$(row_of "$1")
    [ -n "$row" ] || die unknown_tunnel 64
    n=$(printf '%s' "$row" | cut -f1)
    [ -e "$ENGINE_ETC/t$n.off" ] || { echo "result=unchanged"; return 0; }
    rm -f "$ENGINE_ETC/t$n.off" || die write_failed
    log "enabled $1"
    echo "result=changed"
}

# The real-time watcher learns the tunnels' programs and interfaces.
sentinel_reload() { [ ! -x /opt/bin/vward-sentinel.sh ] || /opt/bin/vward-sentinel.sh reload </dev/null >/dev/null 2>&1 || :; }

case "${1:-}" in
    install) awg_install_lock; op_install_inner ;;
    install-fresh)
        [ "$#" -eq 1 ] || die usage 64
        awg_install_lock
        [ ! -e "$ENGINE_SHARE/install.pending" ] && [ ! -L "$ENGINE_SHARE/install.pending" ] || die install_recovery_required 75
        [ "$(awg_digest "$BIN")" = - ] && [ "$(awg_digest "$ENGINE_SHARE/version")" = - ] || die candidate_required 75
        op_install_inner ;;
    pinned-update) [ "$#" -eq 1 ] || die usage 64; awg_pinned_candidate || die candidate_unavailable 75 ;;
    install-pinned)
        [ "$#" -eq 2 ] || die usage 64
        case "$2" in ''|*[!0-9a-f]*) die invalid_candidate 64 ;; esac
        [ "${#2}" -eq 64 ] || die invalid_candidate 64
        awg_install_lock
        op_install_inner "$2" ;;
    install-recover)
        [ "$#" -eq 1 ] || die usage 64
        awg_install_lock
        awg_restore_install || die install_recovery_required 75
        echo "result=recovered" ;;
    add) [ "$#" -eq 3 ] || [ "$#" -eq 4 ] || die usage 64; awg_install_lock; op_add "$2" "$3" "${4:-}"; sentinel_reload ;;
    replace) [ "$#" -eq 3 ] || [ "$#" -eq 4 ] || die usage 64; op_replace "$2" "$3" "${4:-}"; sentinel_reload ;;
    remove) [ "$#" -eq 2 ] || die usage 64; op_remove "$2"; sentinel_reload ;;
    restart) [ "$#" -eq 2 ] || die usage 64; op_restart "$2" ;;
    kick) [ "$#" -eq 2 ] || die usage 64; op_kick "$2" ;;
    start) [ "$#" -eq 2 ] || die usage 64; op_start "$2" ;;
    disable) [ "$#" -eq 2 ] || die usage 64; op_disable "$2"; sentinel_reload ;;
    enable) [ "$#" -eq 2 ] || die usage 64; op_enable "$2"; sentinel_reload ;;
    supervise) op_supervise ;;
    stop) op_stop ;;
    status) op_status ;;
    *) die usage 64 ;;
esac
