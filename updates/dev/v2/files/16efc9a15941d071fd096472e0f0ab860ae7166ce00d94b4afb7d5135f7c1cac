#!/bin/sh

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH
# Who acts, for the journals of the programs it asks (one decision, one agent).
VWARD_ACTOR=components-agent
export VWARD_ACTOR

PIDFILE="/opt/var/run/vward/cron-supervisor.pid"
LOCK="/tmp/vward-cron-supervisor.lock"
LOG="/opt/var/log/vward-cron-supervisor.log"
HEARTBEAT="/tmp/vward-cron-supervisor.last"

INTERVAL=10

mkdir -p /opt/var/run/vward /opt/var/log
VWARD_ADMISSION_LIB=${VWARD_ADMISSION_LIB:-/opt/lib/vward/vward-runtime-admission.sh}
[ -r "$VWARD_ADMISSION_LIB" ] || { echo "supervisor: runtime admission library unavailable" >&2; exit 1; }
. "$VWARD_ADMISSION_LIB"

# Keep the live election ticket for the lifetime of the daemon. Its identity
# is in the ticket name, so a crash before PID publication leaves no
# ownerless runtime lock that the next launch would have to trust.
vward_lock_gate_enter "$LOCK" || exit 0
SUPERVISOR_TICKET=$vlg_claim

cleanup()
{
    CUR=$(cat "$PIDFILE" 2>/dev/null)

    [ "$CUR" = "$$" ] &&
        rm -f "$PIDFILE"

    # Other maintenance helpers can use the same library during this run.
    vlg_claim=$SUPERVISOR_TICKET
    vlg_boot=${SUPERVISOR_TICKET##*/}
    vlg_boot=${vlg_boot%%.*}
    vward_lock_gate_quiet "$vlg_claim" && vward_lock_gate_leave "$LOCK"
}

trap cleanup EXIT
trap 'exit 0' INT TERM
echo $$ > "$PIDFILE" || exit 1


log_event()
{
    echo "$(date '+%Y-%m-%d %H:%M:%S')|$*" >> "$LOG"
}


OFF_FLAG=${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}/vward.off
OFF_BIN=${VWARD_OFF_BIN:-/opt/bin/vward-off.sh}

read_crond_pids()
{
    PIDS=$(pidof crond 2>/dev/null)
    # pidof emits whitespace-separated numeric PIDs.
    # shellcheck disable=SC2086
    set -- $PIDS
    CNT=$#
}

recover_critical()
{
    # VWARD switched off as a whole: cron and the Panel only.
    [ ! -e "$OFF_FLAG" ] || return 0

    /opt/bin/vward-tunnel-health.sh >/dev/null 2>&1 || return 0
    # A slow check must not start a new guard after S92 stopped its supervisor.
    CROND_OWNER=${SUPERVISOR_TICKET##*/}
    vlg_boot=${CROND_OWNER%%.*}
    vward_lock_gate_live "$CROND_OWNER" && [ ! -e "$OFF_FLAG" ] || return 0
    /opt/bin/vward-tunnel-guard.sh >/dev/null 2>&1
}


# Boot watch. At boot the home network may come up after the Panel's web server, which
# then cannot bind its address; it is started again here, and after a crash too.
# AdGuard Home from 90 s after boot and from then on (fix.28.2: only the first half hour
# before, and a build that crashed a day later stayed down a whole day, Viva 2026-10-16),
# while ads protection is on and no package update holds it. Every start goes through one
# gate (vward_agh_ensure): a start is not repeated before 120 s have passed, the pause grows
# after each failure, an orphaned PID file is removed first. A program that cannot run on
# this processor is replaced by the official build (ext-agh-official) and told in the bell.
CONSOLE_INIT=${VWARD_CONSOLE_INIT:-/opt/etc/init.d/S93vward-console}
CONSOLE_PIDFILE=${VWARD_CONSOLE_PIDFILE:-/opt/var/run/vward-console-lighttpd.pid}
AGH_INIT=${VWARD_AGH_INIT:-/opt/etc/init.d/S99adguardhome}
# An update replacing AdGuard Home announces its restart here (the DNS guard's «planned»: until when).
AGH_PLANNED_FILE=${VWARD_DNS_CHAIN_STATE:-/tmp/vward-dns-chain}/planned
CONFIG_BIN=${VWARD_CONSOLE_CONFIG_BIN:-/opt/bin/vward-console-config.sh}
COMP_STATE_DIR=${VWARD_COMPONENT_STATE:-/opt/etc/vward/components}
COMP_PENDING_FILE=${VWARD_COMPONENT_PENDING:-/opt/etc/vward/component-ops/pending}
AGH_OFF_FILE=${VWARD_AGH_DISABLED:-$COMP_STATE_DIR/adguardhome.disabled}
# An admission library of an older release: every optional part on, as before.
command -v vward_extra >/dev/null 2>&1 || vward_extra() { return 0; }
UPTIME_FILE=${VWARD_UPTIME_FILE:-/proc/uptime}
WATCH_EVERY=6
PANEL_DOWN=0
PANEL_WAIT=1
PANEL_SKIP=0
SSH_INIT=${VWARD_SSH_INIT:-/opt/etc/init.d/S51dropbear}
SSH_DOWN=0 SSH_WAIT=1 SSH_SKIP=0

# The supervisor is background work: the lowest CPU priority. What it starts for the owner
# (cron, the Panel, AdGuard Home) gets the normal priority back.
UNNICE=
if renice -n 19 -p $$ >/dev/null 2>&1 && command -v nice >/dev/null 2>&1; then
    UNNICE="nice -n -19"
fi

# Memory. VWARD's long-running programs are stopped when they stay above their limit three
# minutes in a row (a leak); their own starters bring them back within a minute (S91 cron
# watchdog, this supervisor, the tunnel health check). Low memory of the whole router is
# logged once. All read by the shell from /proc.
PROC=${VWARD_PROC:-/proc}
RUN_DIR=${VWARD_RUN_DIR:-/opt/var/run/vward}
MEM_LOW_KB=${VWARD_MEM_LOW_KB:-16384}
MEM_LOW=0

SENTINEL_BIN=${VWARD_SENTINEL_BIN:-/opt/share/vward/sentinel/vward-sentinel}
SENTINEL_CTL=${VWARD_SENTINEL_CTL:-/opt/bin/vward-sentinel.sh}
SENTINEL_PIDFILE=${VWARD_SENTINEL_PIDFILE:-/opt/var/run/vward/sentinel.pid}
SENTINEL_WAIT=1
SENTINEL_SKIP=0

sentinel_alive()
{
    S_PID=
    [ -r "$SENTINEL_PIDFILE" ] && read -r S_PID 2>/dev/null < "$SENTINEL_PIDFILE" || :
    case "$S_PID" in ''|*[!0-9]*) return 1 ;; esac
    kill -0 "$S_PID" 2>/dev/null
}

rss_kb()
{
    RSS=
    [ -r "$PROC/$1/status" ] || return 1
    while read -r K V _; do
        [ "$K" != VmRSS: ] || { RSS=$V; return 0; }
    done < "$PROC/$1/status"
    return 1
}

# Exact executable arguments and process birth time, never PID/file-name alone.
# Checked only immediately before an exceptional action, not every poll.
target_identity()
{
    TI_ID=$1 TI_PID=$2 TI_PROC=${PROC:-/proc}
    case "$TI_PID" in ''|*[!0-9]*|0*|1) return 1;; esac
    TI_STAT=; IFS= read -r TI_STAT 2>/dev/null < "$TI_PROC/$TI_PID/stat" || return 1
    case "$TI_STAT" in "$TI_PID ("*") "*) ;; *) return 1;; esac
    # shellcheck disable=SC2086
    set -- ${TI_STAT##*) }
    TI_BIRTH=${20:-}
    case "$TI_BIRTH" in ''|*[!0-9]*) return 1;; esac
    case "$TI_ID" in
      panel) TI_BIN=/opt/sbin/lighttpd; TI_CONF=/opt/var/run/vward/console-lighttpd.conf; TI_KIND=p;;
      routeengine|route-engine) TI_BIN=${BIN_DIR:-/opt/bin}/vward-route-engine.sh; TI_CONF=; TI_KIND=r;;
      awg-t[0-9]*|awgt[0-9]*) TI_N=${TI_ID##*t}; TI_BIN=${VWARD_AWG_SHARE:-/opt/share/vward/awg-engine}/vward-awg; TI_CONF=${VWARD_AWG_ETC:-/opt/etc/vward/awg-engine}/t$TI_N.conf; TI_KIND=a;;
      xray-v[0-9]*|vlessv[0-9]*) TI_N=${TI_ID##*v}; TI_BIN=${VWARD_VLESS_SHARE:-/opt/share/vward/vless-engine}/xray; TI_CONF=${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}/v$TI_N.json; TI_KIND=x;;
      *) return 1;;
    esac
    # Match the executable inode too; the requested PID may have been reused.
    case "$TI_KIND" in
      r) [ "$TI_PROC/$TI_PID/exe" -ef "${VWARD_ROOT_PREFIX:-}/bin/sh" ] ||
           [ "$TI_PROC/$TI_PID/exe" -ef "${VWARD_ROOT_PREFIX:-}/opt/bin/sh" ] || return 1;;
      *) [ "$TI_PROC/$TI_PID/exe" -ef "${VWARD_ROOT_PREFIX:-}$TI_BIN" ] || return 1;;
    esac
    tr '\000' '\n' 2>/dev/null < "$TI_PROC/$TI_PID/cmdline" | LC_ALL=C awk -v b="$TI_BIN" -v c="$TI_CONF" -v k="$TI_KIND" '
      { arg[NR]=$0 }
      END {
        if(k=="p") ok=(NR==3 && arg[1]==b && arg[2]=="-f" && arg[3]==c)
        if(k=="r") ok=(NR==2 && (arg[1]=="/bin/sh" || arg[1]=="/opt/bin/sh") && arg[2]==b)
        if(k=="x") ok=(NR==4 && arg[1]==b && arg[2]=="run" && arg[3]=="-c" && arg[4]==c)
        if(k=="a") ok=(NR==7 && arg[1]==b && arg[2]=="-i" && arg[4]=="-c" && arg[5]==c && arg[6]=="-s")
        exit !ok
      }'
}

target_signal()
{
    TS_ID=$1 TS_PID=$2 TS_BIRTH=$3 TS_ACTION=$4 TS_FILE=$5
    TS_CURRENT=; IFS= read -r TS_CURRENT 2>/dev/null < "$TS_FILE" || return 1
    [ "$TS_CURRENT" = "$TS_PID" ] && target_identity "$TS_ID" "$TS_PID" && [ "$TI_BIRTH" = "$TS_BIRTH" ] || return 1
    case "$TS_ACTION" in TERM) kill "$TS_PID" 2>/dev/null;; KILL) kill -9 "$TS_PID" 2>/dev/null;; *) return 1;; esac
}

# check_leak ID PIDFILE LIMIT_KB
check_leak()
{
    L_PID=
    [ -r "$2" ] && read -r L_PID 2>/dev/null < "$2" || :
    case "$L_PID" in ''|*[!0-9]*) eval "OVER_$1=0"; return 0 ;; esac
    rss_kb "$L_PID" || { eval "OVER_$1=0"; return 0; }
    if [ "$RSS" -le "$3" ]; then
        eval "OVER_$1=0"
        return 0
    fi
    eval "N=\${OVER_$1:-0}"
    N=$((N + 1))
    eval "OVER_$1=$N"
    [ "$N" -ge 3 ] || return 0
    # Observation mode (fix.28.6): proposed, not done.
    if command -v vward_agent_acts >/dev/null 2>&1 &&
       ! vward_agent_acts components "mem-restart:$1" "$1 занимает $RSS КБ памяти (предел $3 КБ): перезапустить"; then
        eval "OVER_$1=0"
        return 0
    fi
    target_identity "$1" "$L_PID" && target_signal "$1" "$L_PID" "$TI_BIRTH" TERM "$2" &&
    log_event "MEM_RESTART|$1|rss_kb=$RSS|limit_kb=$3"
    eval "OVER_$1=0"
}

watch_memory()
{
    check_leak routeengine "$RUN_DIR/route-engine.pid" "${VWARD_MEM_ROUTE_ENGINE_KB:-16384}"
    check_leak panel "$CONSOLE_PIDFILE" "${VWARD_MEM_PANEL_KB:-24576}"
    for F in "$RUN_DIR"/awg-engine/t*.pid "$RUN_DIR"/vless-engine/v*.pid; do
        [ -e "$F" ] || continue
        ID=${F##*/}
        ID=${ID%.pid}
        case "$F" in
            */awg-engine/*) check_leak "awg$ID" "$F" "${VWARD_MEM_AWG_KB:-65536}" ;;
            *) check_leak "vless$ID" "$F" "${VWARD_MEM_XRAY_KB:-98304}" ;;
        esac
    done

    AVAIL=
    if [ -r "$PROC/meminfo" ]; then
        while read -r K V _; do
            [ "$K" != MemAvailable: ] || { AVAIL=$V; break; }
        done < "$PROC/meminfo"
    fi
    case "$AVAIL" in ''|*[!0-9]*) return 0 ;; esac
    if [ "$AVAIL" -lt "$MEM_LOW_KB" ]; then
        [ "$MEM_LOW" = 1 ] || log_event "MEM_LOW|available_kb=$AVAIL"
        MEM_LOW=1
    elif [ "$MEM_LOW" = 1 ]; then
        log_event "MEM_OK|available_kb=$AVAIL"
        MEM_LOW=0
    fi
}

# doh_note: the bell's notification of a Smart DNS client that does not start.
doh_note()
{
    command -v vward_note >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    command -v vward_note >/dev/null 2>&1 || return 0
    case "${VD_WHY:-}" in
        not_running) dn_t="Программа клиента не запускается." ;;
        *) dn_t="Программа клиента работает, но не принимает запросы." ;;
    esac
    vward_note warn "Smart DNS: клиент DoH не запускается" \
        "$dn_t Сайты из Smart DNS (например, ИИ-сервисы) могут не открываться. VWARD пробует запустить его снова с паузами до 15 минут и переустановит его библиотеки HTTPS, если не поможет."
}

# agh_watched: AdGuard Home is VWARD's to keep running: ads protection on (VWARD off turns
# every component off) and no update replacing it right now (a mere check of the packages
# holds their lock for minutes and is no reason to look away).
agh_watched()
{
    # Native VWARD DNS installations have no legacy service to supervise.
    [ -x "$AGH_INIT" ] || return 1
    command -v vward_agh_ensure >/dev/null 2>&1 || return 1
    vward_component_enabled ads-privacy-guard || return 1
    # Switched off in «Компоненты» (fix.32): not started again.
    [ ! -e "$AGH_OFF_FILE" ] || return 1
    aw_until=; [ ! -r "$AGH_PLANNED_FILE" ] || read -r aw_until < "$AGH_PLANNED_FILE" || :
    case "$aw_until" in ''|*[!0-9]*) return 0 ;; esac
    [ "$(date +%s)" -ge "$aw_until" ]
}

# agh_note SEV TITLE TEXT: the bell, through the shared profile library.
agh_note()
{
    command -v vward_note >/dev/null 2>&1 ||
        { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
    command -v vward_note >/dev/null 2>&1 || return 0
    vward_note "$1" "$2" "$3" d-agh
}

# agh_keep WHO: one start through the gate, its result in the journal. A broken program:
# told once per boot, the official build put in its place (at most once a day, in the
# background: a download of 10 MB). Starts that do not bring it up (3 in a row): told once.
agh_keep()
{
    [ ! -e "$AGH_OFF_FILE" ] || return 0
    VWARD_UNNICE=$UNNICE vward_agh_ensure "$AGH_INIT"
    case "$?" in
        10) log_event "AGH_STARTED|$1" ;;
        13) [ -e "$VWARD_AGH_STATE/noted" ] || {
                : > "$VWARD_AGH_STATE/noted"
                ak_rc=; [ ! -r "$VWARD_AGH_STATE/broken" ] || ak_rc=$(cut -d'|' -f2 "$VWARD_AGH_STATE/broken" 2>/dev/null)
                log_event "AGH_BINARY_BROKEN|$1|exit=${ak_rc:-?}"
                case "$ak_rc" in
                    132) ak_t="Программа AdGuard Home не подходит процессору роутера (недопустимая инструкция)." ;;
                    *) ak_t="Программа AdGuard Home завершается с ошибкой ${ak_rc:-?} сразу после запуска." ;;
                esac
                agh_note err "AdGuard Home не запускается" \
                    "$ak_t Реклама не блокируется, DNS идёт мимо AdGuard Home. VWARD ставит официальную сборку AdGuard Home для этого роутера."
            }
            agh_repair "$1" ;;
        11) ak_f=; [ ! -r "$VWARD_AGH_STATE/fails" ] || read -r ak_f < "$VWARD_AGH_STATE/fails"
            case "$ak_f" in ''|*[!0-9]*) ak_f=0 ;; esac
            if [ "$ak_f" -ge 3 ] && [ ! -e "$VWARD_AGH_STATE/noted" ]; then
                : > "$VWARD_AGH_STATE/noted"
                log_event "AGH_START_FAILED|$1|in_a_row=$ak_f"
                agh_note warn "AdGuard Home не запускается" \
                    "Запуск не помогает уже $ak_f раза подряд. Реклама не блокируется, DNS идёт мимо AdGuard Home. VWARD пробует снова каждые 10 минут; журнал AdGuard Home: Система → Журналы."
            fi ;;
    esac
}

# agh_repair WHO: the official build of AdGuard Home instead of a broken program, by the Panel's
# helper (backup, checksum, rollback), in the background, at most once a day.
AGH_REPAIR_STAMP=${VWARD_AGH_REPAIR_STAMP:-/opt/var/lib/vward/ext-update/agh-repair.last}
agh_repair()
{
    [ -x "$CONFIG_BIN" ] || return 0
    [ -z "$(find "$AGH_REPAIR_STAMP" -mmin -1440 2>/dev/null)" ] || return 0
    ! command -v vward_agent_acts >/dev/null 2>&1 ||
        vward_agent_acts components agh-official "AdGuard Home не запускается: установить официальную сборку AdGuard Home" || return 0
    mkdir -p "$(dirname "$AGH_REPAIR_STAMP")" 2>/dev/null && : > "$AGH_REPAIR_STAMP" || return 0
    log_event "AGH_REPAIR_STARTED|$1"
    (trap '' HUP; exec $UNNICE "$CONFIG_BIN" ext-agh-official repair) </dev/null >/dev/null 2>&1 &
}

# ---- The components agent ----------------------------------------------------------------
# This supervisor is VWARD's components agent: it alone starts and restarts VWARD's programs,
# the tunnels' modules and AdGuard Home. The others (the real-time watcher, the network agent)
# ask it through vward_agent_ask; a byte in its pipe wakes it at once.
REQ_DIR=${VWARD_AGENT_REQ:-/tmp/vward-agent-components}
WAKE=$REQ_DIR/.wake
INITD=${VWARD_INITD:-/opt/etc/init.d}
BIN_DIR=${VWARD_BIN_DIR:-/opt/bin}
mkdir -p "$REQ_DIR" 2>/dev/null
[ -p "$WAKE" ] || mkfifo -m 600 "$WAKE" 2>/dev/null || :
# The wait between rounds: on the pipe when the shell can wait on it with a time limit.
WAIT_PIPE=0
# shellcheck disable=SC3045
[ -p "$WAKE" ] && [ -z "$( (read -t 1 _x < /dev/null) 2>&1)" ] && WAIT_PIPE=1

pidfile_of()
{
    case "$1" in
        route-engine) echo "$RUN_DIR/route-engine.pid" ;;
        panel) echo "$CONSOLE_PIDFILE" ;;
        awg-t[0-9]*) echo "$RUN_DIR/awg-engine/${1#awg-}.pid" ;;
        xray-v[0-9]*) echo "$RUN_DIR/vless-engine/${1#xray-}.pid" ;;
        *) return 1 ;;
    esac
}

# start_of NAME: the starter of a program of VWARD.
start_of()
{
    case "$1" in
        route-engine) $UNNICE "$INITD/S91vward-route-engine" start ;;
        panel) $UNNICE "$CONSOLE_INIT" start ;;
        # 0 only when the engine started something (a switched-off tunnel is left alone).
        awg-*) [ -x "$BIN_DIR/vward-awg-engine.sh" ] && "$BIN_DIR/vward-awg-engine.sh" supervise | grep -q '^result=changed$' ;;
        xray-*) [ -x "$BIN_DIR/vward-vless-engine.sh" ] && "$BIN_DIR/vward-vless-engine.sh" supervise | grep -q '^result=changed$' ;;
        *) return 1 ;;
    esac </dev/null >/dev/null 2>&1
}

# engine_of TUNNEL: the module (AmneziaWG or VLESS) that runs this tunnel.
engine_of()
{
    vward_agent_engine "$1" "$BIN_DIR"
}

# restart_allowed NAME: at most RESTART_MAX starts of one program within an hour (fix.32). One
# that keeps dying is left stopped, the owner told once in 6 hours: a start loop only eats the
# router's memory and flash.
RESTART_DIR=${VWARD_RESTART_DIR:-/tmp/vward-restarts}
RESTART_MAX=${VWARD_RESTART_MAX:-5}
restart_allowed()
{
    case "$1" in ''|*[!A-Za-z0-9._-]*) return 1;; esac
    mkdir -p "$RESTART_DIR" 2>/dev/null || return 1
    RA_F="$RESTART_DIR/$1"
    RA_NOW=$(date +%s) || return 1
    case "$RA_NOW:$RESTART_MAX" in *[!0-9:]*|:*|*:) return 1;; esac
    RA_N=0 RA_TOLD=0
    if [ -e "$RA_F" ] || [ -L "$RA_F" ]; then
        [ -f "$RA_F" ] && [ ! -L "$RA_F" ] || return 1
        RA_V=$(awk -v now="$RA_NOW" '
          NF!=2 || $2 !~ /^[0-9]+$/ || length($2)>11 || $2>now || ($1!="t" && $1!="told") {bad=1}
          $1=="t" && $2+3600>now {n++}
          $1=="told"{t=$2}
          END{if(bad) exit 1; printf "%d %.0f",n,t}' "$RA_F") || return 1
        RA_N=${RA_V%% *} RA_TOLD=${RA_V##* }
    fi
    if [ "$RA_N" -ge "$RESTART_MAX" ]; then
        if [ $((RA_NOW - RA_TOLD)) -ge 21600 ]; then
            echo "told $RA_NOW" >> "$RA_F" || return 1
            log_event "RESTART_LIMIT|$1|starts_last_hour=$RA_N"
            command -v vward_note >/dev/null 2>&1 ||
                { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
            ! command -v vward_note >/dev/null 2>&1 || vward_note err "Компонент $1 остановлен" \
                "За час выполнено попыток запуска: $RA_N. Следующая попытка возможна после освобождения лимита. Подробности: Система → Журналы." utils
        fi
        return 1
    fi
    RA_IN=$RA_F; [ -e "$RA_IN" ] || RA_IN=/dev/null
    awk -v n="$RA_NOW" '$1=="t" && $2+3600>n {print} $1=="told"{t=$2}
        END{if(t+21600>n)print "told",t; print "t",n}' "$RA_IN" > "$RA_F.$$" &&
        mv -f "$RA_F.$$" "$RA_F"
}

# agent_do REQUEST: what another agent asked for.
agent_do()
{
    case "$1" in
        agh-start)
            agh_watched || return 1
            agh_keep "asked-by=$RQ_BY" ;;
        start:*)
            restart_allowed "${1#start:}" || return 0
            start_of "${1#start:}" && log_event "STARTED|${1#start:}|asked-by=$RQ_BY" ;;
        restart:*)
            AN=${1#restart:}
            AF=$(pidfile_of "$AN") || return 1
            vward_agent_acts components "restart:$AN" "Перезапустить $AN (просит $RQ_BY)" || return 0
            AP=; [ ! -e "$AF" ] || { IFS= read -r AP 2>/dev/null < "$AF" && target_identity "$AN" "$AP"; } ||
                { log_event "RESTART_HELD|$AN|identity_unverified"; return 1; }
            AS=${TI_BIRTH:-}
            restart_allowed "$AN" || return 0
            if [ -n "$AP" ]; then
                target_signal "$AN" "$AP" "$AS" TERM "$AF" || { log_event "RESTART_HELD|$AN|identity_or_signal"; return 1; }
                AW=0
                while [ "$AW" -lt 5 ] && target_identity "$AN" "$AP" && [ "$TI_BIRTH" = "$AS" ]; do sleep 1; AW=$((AW + 1)); done
                if target_identity "$AN" "$AP" && [ "$TI_BIRTH" = "$AS" ]; then
                    target_signal "$AN" "$AP" "$AS" KILL "$AF" || { log_event "RESTART_HELD|$AN|identity_or_signal"; return 1; }
                fi
            fi
            if start_of "$AN"; then log_event "RESTARTED|$AN|asked-by=$RQ_BY"
            else AR=$?; log_event "RESTART_FAILED|$AN|rc=$AR|asked-by=$RQ_BY"; return "$AR"; fi ;;
        engine-restart:*|engine-kick:*)
            AT=${1#*:}
            AO=restart; case "$1" in engine-kick:*) AO=kick ;; esac
            vward_agent_acts network "$1" "Восстановить туннель $AT" &&
                vward_agent_acts components "$1" "Запустить восстановление $AT" || return 0
            AB=$(engine_of "$AT") || {
                AR=$?; [ "$AR" != 75 ] || log_event "MODULE_HELD|$AT|owner_unverified"
                return 0
            }
            restart_allowed "module-$AT" || return 0
            if AU=$("$AB" "$AO" "$AT" </dev/null 2>/dev/null); then
                case "$AU" in *result=unchanged*) log_event "MODULE_UNCHANGED|$AT|asked-by=$RQ_BY";;
                    *) log_event "MODULE_$(echo "$AO" | tr 'a-z' 'A-Z')|$AT|asked-by=$RQ_BY";; esac
            else AR=$?; log_event "MODULE_FAILED|$AT|action=$AO|rc=$AR|asked-by=$RQ_BY"; return "$AR"; fi ;;
        *) return 64 ;;
    esac
}

# After a crash the outcome of an in-progress action is unknown. A new
# pending request for the same key remains available for the next check.
recover_interrupted_requests()
{
    for RQ in "$REQ_DIR"/.running.*; do
        [ -f "$RQ" ] || continue
        vward_agent_key "${RQ##*/.running.}" || continue
        log_event "AGENT_REQUEST_INTERRUPTED|${RQ##*/.running.}"
        rm -f "$RQ"
    done
}

agent_process_request()
(
    # S92 stops the supervisor by PID. A worker already executing a request
    # holds both the startup ticket and the update admission until it finishes.
    # Catch signals in the worker so the programs it executes still receive them.
    trap ':' HUP INT TERM
    vlg_claim=$SUPERVISOR_TICKET
    vlg_key=${vlg_claim##*/}
    vlg_boot=${vlg_key%%.*}
    vward_lock_gate_pin || exit 75
    RQ_LEASE=$vlg_exec_file
    trap 'vward_admission_leave 2>/dev/null || :; rm -f "$RQ_LEASE"' EXIT
    VWARD_FOREGROUND=1 vward_admission_enter agent-request self || exit $?

    RQ_NAME=${1##*/}
    RQ_RUNNING=$REQ_DIR/.running.$RQ_NAME
    [ ! -e "$RQ_RUNNING" ] && mv -f "$1" "$RQ_RUNNING" 2>/dev/null || exit 0
    RQ_BY=; [ ! -s "$RQ_RUNNING" ] || read -r RQ_BY < "$RQ_RUNNING" || :
    RQ_BY=${RQ_BY:-unknown}
    VWARD_ACTOR="components-agent asked-by=$RQ_BY"
    [ -e "$OFF_FLAG" ] || agent_do "$RQ_NAME"
    rm -f "$RQ_RUNNING"
)

# Claim an admitted request before taking action, so a newer request can
# occupy the pending slot. A pending update leaves the original slot intact.
process_requests()
{
    for RQ in "$REQ_DIR"/*; do
        [ -f "$RQ" ] || continue
        vward_agent_key "${RQ##*/}" || continue
        agent_process_request "$RQ" || return 0
    done
}

# keep_route_engine (owner 08.11): this agent keeps the route engine running instead of the
# per-minute S91 cron watchdog (now off by default). Every round: a pid test in the shell, no
# process; S91 only when the engine is gone, within the restart limit, never during an update,
# not when it is switched off in «Компоненты».
# core_check (fix.39.1): Autopodbor in Go runs - is it this release's build? An update of VWARD does
# not restart the core (15.11.2026: fix.39 installed, the core of fix.37 kept running). Asked on the
# first round after this agent starts - it starts again after every update - then once an hour;
# S91 core-check reads a kept sum (no hashing on the hot path) and fetches the pinned build in the
# background when it differs. Never waits.
CORE_CHECK_AT=
core_check()
{
    [ -x "$INITD/S91vward-route-engine" ] || return 0
    CC_NOW=; [ ! -r "$UPTIME_FILE" ] || read -r CC_NOW _ < "$UPTIME_FILE" 2>/dev/null || :
    CC_NOW=${CC_NOW%%.*}
    case "$CC_NOW" in ''|*[!0-9]*) return 0 ;; esac
    [ -z "$CORE_CHECK_AT" ] || [ $((CC_NOW - CORE_CHECK_AT)) -ge "${VWARD_CORE_CHECK_EVERY:-3600}" ] || return 0
    CORE_CHECK_AT=$CC_NOW
    ( $UNNICE "$INITD/S91vward-route-engine" core-check </dev/null >/dev/null 2>&1 & )
}

# Check tunnel DNS rules on the existing minute tick. A finished check is reused
# while the live DNS file is unchanged; an unchanged file needs no Keenetic API call.
DNS_RULES_BIN=${VWARD_DNS_RULES_BIN:-/opt/bin/vward-tunnel-health.sh}
DNS_RULES_STATE=${VWARD_DNS_RULES_STATE:-/tmp/vward-dns-rules}
dns_rules_tick()
{
    [ -x "$DNS_RULES_BIN" ] || return 0
    DRT_R= DRT_SIG=
    [ ! -r "$DNS_RULES_STATE" ] || while IFS='=' read -r DRT_KEY DRT_VAL; do
        case "$DRT_KEY" in RESULT) DRT_R=$DRT_VAL ;; SIGNATURE) DRT_SIG=$DRT_VAL ;; esac
    done < "$DNS_RULES_STATE"
    case "$DRT_R" in
        gave_up|off) return 0 ;;
        ok|no_live_file|unknown|observed)
            DRT_CURRENT=
            for DRT_FILE in ${VWARD_NDNPROXY_CONF:-/var/ndnproxymain.conf /tmp/ndnproxymain.conf}; do
                [ -r "$DRT_FILE" ] || continue
                DRT_CURRENT=$(md5sum < "$DRT_FILE" 2>/dev/null) || return 0
                break
            done
            if [ -n "$DRT_SIG" ] || [ "$DRT_R" = no_live_file ]; then
                [ "${DRT_CURRENT%% *}" != "$DRT_SIG" ] || return 0
            fi
            ;;
    esac
    ( $UNNICE "$DNS_RULES_BIN" dns-rules </dev/null >/dev/null 2>&1 & )
}

DNS_MEDIA_STATE=${VWARD_DNS_PILOT_STATE:-/opt/var/lib/vward/dns-pilot}
DNS_MEDIA_BIN=${VWARD_DNS_MEDIA_BIN:-/opt/bin/vward-dns-media.sh}
DNS_PAIR_LOCK=${VWARD_DNS_PAIR_LOCK:-${VWARD_ROOT_PREFIX:-}/tmp/vward-dns-pair.lock}
dns_media_tick()
{
    [ -e "$DNS_MEDIA_STATE/media-owned" ] || [ -L "$DNS_MEDIA_STATE/media-owned" ] ||
        [ -e "$DNS_MEDIA_STATE/media-enabled" ] || [ -L "$DNS_MEDIA_STATE/media-enabled" ] || return 0
    [ -x "$DNS_MEDIA_BIN" ] || return 0
    # Existing DNS rows can still point here even when VWARD is switched off.
    # Keep the legacy listener until a verified replacement is admitted.
    $UNNICE "$DNS_MEDIA_BIN" media-reconcile </dev/null >/dev/null 2>&1
}

dns_auto_tick()
{
    [ -x "$DNS_MEDIA_BIN" ] || return 0
    # Newly detected targets cannot attach legacy DNS rows. Avoid spawning a
    # no-op helper every minute when there is no previous ownership to keep.
    [ -e "$DNS_MEDIA_STATE/auto/media-owned" ] || [ -L "$DNS_MEDIA_STATE/auto/media-owned" ] ||
        [ -e "$DNS_MEDIA_STATE/auto/media-enabled" ] || [ -L "$DNS_MEDIA_STATE/auto/media-enabled" ] || return 0
    $UNNICE "$DNS_MEDIA_BIN" auto-sync </dev/null >/dev/null 2>&1
}

# Both scopes take the same route-change lock. Run a single asynchronous
# pair rather than starting two contenders at the same instant each minute.
# Alternate priority on each completed pair, so an unrelated writer cannot
# always defer the same scope. Do not start a second pair while one is alive.
dns_pair_owner_live()
{
    vward_pid_start_var "$DNS_PAIR_OWNER" && [ "$VA_PS" = "$DNS_PAIR_OWNER_START" ]
}

dns_pair_worker()
{
    dns_pair_owner_live && vward_lock_take "$DNS_PAIR_LOCK" || return 0
    # A supervisor restart must not overlap the still-running old pair.
    # This scheduler-only lock is never a route mutation grant.
    trap 'vward_lock_release "$DNS_PAIR_LOCK" || :' EXIT
    case "$1" in
        auto)
            dns_auto_tick || :
            dns_pair_owner_live && dns_media_tick || : ;;
        *)
            dns_media_tick || :
            dns_pair_owner_live && dns_auto_tick || : ;;
    esac
}

dns_pair_tick()
{
    if [ -n "${DNS_PAIR_PID:-}" ] && kill -0 "$DNS_PAIR_PID" 2>/dev/null; then
        # A failed immediate /proc read is not permission to start a second
        # worker. Recover its start time only if still our own child; otherwise
        # conservatively wait for either verified reuse or process exit.
        vward_pid_start_var "$DNS_PAIR_PID" || return 0
        if [ -z "${DNS_PAIR_START:-}" ]; then
            set -- $va_rest
            [ "$#" -ge 2 ] || return 0
            [ "$2" != "$$" ] || { DNS_PAIR_START=$VA_PS; return 0; }
            # A different parent proves this PID is not our live pair.
        elif [ "$VA_PS" = "$DNS_PAIR_START" ]; then
            return 0
        fi
    fi
    DNS_PAIR_OWNER=$$
    vward_pid_start_var "$DNS_PAIR_OWNER" || return 0
    DNS_PAIR_OWNER_START=$VA_PS
    dns_pair_worker "${DNS_PAIR_NEXT:-media}" </dev/null >/dev/null 2>&1 &
    DNS_PAIR_PID=$!
    DNS_PAIR_START=
    ! vward_pid_start_var "$DNS_PAIR_PID" || DNS_PAIR_START=$VA_PS
    case "${DNS_PAIR_NEXT:-media}" in auto) DNS_PAIR_NEXT=media ;; *) DNS_PAIR_NEXT=auto ;; esac
}

dns_front_tick()
{
    # Only an explicitly opted-in, owner-selected existing native profile.
    # The binary revalidates the profile and all protected paths before serving.
    [ -e "${VWARD_ROOT_PREFIX:-}/opt/var/lib/vward/dns-front/selection" ] || return 0
    [ -x "$DNS_MEDIA_BIN" ] || return 0
    ( $UNNICE "$DNS_MEDIA_BIN" front-supervise </dev/null >/dev/null 2>&1 & )
}

keep_route_engine()
{
    RE_P=
    [ ! -r "$RUN_DIR/route-engine.pid" ] || read -r RE_P < "$RUN_DIR/route-engine.pid" 2>/dev/null || :
    case "$RE_P" in ''|*[!0-9]*) RE_P= ;; esac
    # A PID number can be reused after a crash. A live *unrelated* process
    # must not suppress recovery now that the S91 cron watchdog is disabled.
    # /proc/PID/cmdline is read by the shell itself (BusyBox ash skips NUL);
    # no ps/grep/awk is spawned on the supervisor's 10-second hot path.
    # Autopodbor in Go running (S91 started it instead of the shell engine): nothing to keep.
    ! command -v vward_core_adaptive_pid >/dev/null 2>&1 || ! vward_core_adaptive_pid >/dev/null || { core_check; return 0; }
    RE_STALE=0
    if [ -n "$RE_P" ] && kill -0 "$RE_P" 2>/dev/null; then
        RE_CMD=
        IFS= read -r RE_CMD < "/proc/$RE_P/cmdline" 2>/dev/null || :
        case "$RE_CMD" in
            "$BIN_DIR/vward-route-engine.sh"*|"/bin/sh$BIN_DIR/vward-route-engine.sh"*|"/opt/bin/sh$BIN_DIR/vward-route-engine.sh"*)
                # A staged native build can replace the temporary shell fallback
                # offline after its retry window. Explicit Shell mode stays off.
                [ ! -f /opt/share/vward/core/vward-core.release-candidate ] || core_check
                return 0 ;;
        esac
        RE_STALE=1
    fi
    [ -x "$INITD/S91vward-route-engine" ] || { re_held no_s91; return 0; }
    ! command -v vward_update_pending >/dev/null 2>&1 || ! vward_update_pending || { re_held update_pending; return 0; }
    ! command -v vward_component_enabled >/dev/null 2>&1 || vward_component_enabled route-engine || { re_held disabled; return 0; }
    restart_allowed route-engine || { re_held restart_limit; return 0; }
    [ "$RE_STALE" != 1 ] || log_event "ROUTE_ENGINE_PID_STALE|pid=$RE_P|reason=identity_mismatch"
    if start_of route-engine; then
        log_event "STARTED|route-engine|by=watch"
        RE_HELD=
    else
        re_held "start_failed rc=$?"
    fi
}

# re_held WHY (11.11: the engine was down from 03:50 to past 06:14 with no line saying why): a
# Route Engine that is down and not started is logged with the reason, again only when the reason
# changes or after an hour. Nothing runs while the engine is up.
RE_HELD= RE_HELD_AT=0
re_held()
{
    RH_NOW=; [ ! -r "$UPTIME_FILE" ] || read -r RH_NOW _ < "$UPTIME_FILE" 2>/dev/null || :
    RH_NOW=${RH_NOW%%.*}
    case "$RH_NOW" in ''|*[!0-9]*) RH_NOW=0 ;; esac
    [ "$RE_HELD" != "$1" ] || [ $((RH_NOW - RE_HELD_AT)) -ge 3600 ] || return 0
    RE_HELD=$1 RE_HELD_AT=$RH_NOW
    log_event "ROUTE_ENGINE_NOT_STARTED|reason=$1"
}

# ---- Watching the other agents ---------------------------------------------------------------
# The components agent also watches the network, updates and maintenance agents: each must have
# run lately, none may hang, none may run twice at a time. A hung run is stopped (the next one
# starts fresh); a late agent and two runs at once are reported. The state for the Panel in RAM.
AGENTS_STATE=${VWARD_AGENTS_STATE:-/tmp/vward-agents.state}
# script|agent|file its run touches|late after s (0: not checked)|hung after s (0: never stopped)
# A run is stopped only when it is certainly stuck: a slow router (a busy Keenetic answers ndmc
# in seconds) makes a working run long, and stopping one halfway through a change is worse than
# waiting.
AGENT_JOBS="
vward-tunnel-health.sh|network|/tmp/vward-tunnel-health-chain.cron.last|600|1800
vward-tunnel-guard.sh|network||0|1800
vward-wan-guard.sh|network|/tmp/vward-wan-guard.cron.last|600|1800
vward-wan-recovery.sh|network||0|1800
vward-route-reconciler.sh|network|/tmp/vward-route-reconciler-maint.cron.last|1800|1800
vward-housekeeping.sh|maintenance|/tmp/vward-housekeeping.cron.last|10800|3600
vward-update-watch.sh|updates|/opt/var/log/vward/updater-watch.log|3600|0
"
AGENT_NOTED=" "

watch_agents()
{
    WA_UP=; [ ! -r "$UPTIME_FILE" ] || read -r WA_UP _ < "$UPTIME_FILE" || :
    WA_UP=${WA_UP%%.*}; case "$WA_UP" in ''|*[!0-9]*) WA_UP=0 ;; esac
    WA_NOW=$(date +%s)
    WA_NET=ok WA_UPD=ok WA_MNT=ok
    # A single snapshot of running jobs, as space-separated script:pid tokens.
    WA_RUNS=$(ps w 2>/dev/null | awk -v jobs="$AGENT_JOBS" '
        BEGIN {n = split(jobs, j, "\n"); for (i = 1; i <= n; i++) if (split(j[i], f, "|") >= 5) s[f[1]] = 1}
        $1 ~ /^[0-9]+$/ {for (k in s) if (index($0, "/" k) && $0 !~ /awk/) {printf "%s:%s ", k, $1; break}}')
    OLDIFS_A=$IFS
    IFS='
'
    for WJ in $AGENT_JOBS; do
        IFS=$OLDIFS_A
        [ -n "$WJ" ] || { IFS='
'; continue; }
        OLDIFS_B=$IFS; IFS='|'
        # shellcheck disable=SC2086
        set -- $WJ
        IFS=$OLDIFS_B
        WS=$1 WG=$2 WF=$3 WL=$4 WH=$5
        WST=ok
        # Late: its last run is older than it should be (not in the first 15 minutes after boot,
        # nor before a job had its own interval to run since this agent started: 5 false ones
        # right after an installation, fix.30).
        if [ "$WL" -gt 0 ] && [ "$WA_UP" -ge 900 ] && [ -n "$WF" ] && [ $((WA_NOW - ${SUP_STARTED:-0})) -ge "$WL" ]; then
            WT=$(date -r "$WF" +%s 2>/dev/null || echo 0)
            if [ $((WA_NOW - WT)) -gt "$WL" ]; then
                WST=late
                case "$AGENT_NOTED" in *" late:$WS "*) ;; *) log_event "AGENT_LATE|$WG|$WS|last=$WT"; AGENT_NOTED="$AGENT_NOTED late:$WS " ;; esac
            else
                case "$AGENT_NOTED" in
                    *" late:$WS "*) AGENT_NOTED=${AGENT_NOTED%%" late:$WS "*}" "${AGENT_NOTED#*" late:$WS "} ;;
                esac
            fi
        fi
        # Runs of this script that are not a part of another run of it (its own subshells are).
        WN=0
        for WR in $WA_RUNS; do
            case "$WR" in "$WS":*) WP=${WR#*:} ;; *) continue ;; esac
            read -r WSTAT 2>/dev/null < "$PROC/$WP/stat" || continue
            # After the process name: parent PID is field 2 and start time
            # (in clock ticks) is field 20.
            # shellcheck disable=SC2086
            set -- ${WSTAT##*) }
            [ "$#" -ge 20 ] || continue
            WSTART=${20}
            case "$WSTART" in ''|*[!0-9]*|0[0-9]*) continue ;; esac
            case " $WA_RUNS" in *" $WS:$2 "*) continue ;; esac
            WN=$((WN + 1))
            WAGE=$(( WA_UP - WSTART / 100 ))
            if [ "$WH" -gt 0 ] && [ "$WAGE" -gt "$WH" ] &&
               { ! command -v vward_agent_acts >/dev/null 2>&1 ||
                 vward_agent_acts components "hung:$WS" "$WS работает $WAGE с (больше $WH с): остановить зависший запуск"; }; then
                # Approval may take time. If the PID now represents a
                # different process, the earlier observation is not authority.
                read -r WNEW 2>/dev/null < "$PROC/$WP/stat" || continue
                # shellcheck disable=SC2086
                set -- ${WNEW##*) }
                [ "${20:-}" = "$WSTART" ] || continue
                kill "$WP" 2>/dev/null && log_event "AGENT_HUNG|$WG|$WS|pid=$WP|age=$WAGE|stopped"
                WST=hung
            fi
        done
        [ "$WN" -le 1 ] || log_event "AGENT_TWICE|$WG|$WS|runs=$WN"
        case "$WG:$WST" in
            network:late|network:hung) [ "$WA_NET" = hung ] || WA_NET=$WST ;;
            updates:late|updates:hung) WA_UPD=$WST ;;
            maintenance:late|maintenance:hung) WA_MNT=$WST ;;
        esac
        IFS='
'
    done
    IFS=$OLDIFS_A
    printf 'at=%s\nnetwork=%s\ncomponents=ok\nupdates=%s\nmaintenance=%s\nssh=%s\n' "$WA_NOW" "$WA_NET" "$WA_UPD" "$WA_MNT" "$SSH_LOGIN" > "$AGENTS_STATE.tmp" &&
        mv -f "$AGENTS_STATE.tmp" "$AGENTS_STATE"
}

# SSH stays: when memory runs out, the kernel stops some program to free it; never the SSH
# server or its sessions (Keenetic's or Entware's dropbear, OpenSSH), the way in to fix things.
# New sessions inherit it from the server; checked once a minute, written only when it differs.
protect_ssh()
{
    for SP in $(pidof dropbear sshd 2>/dev/null); do
        [ -w "$PROC/$SP/oom_score_adj" ] || continue
        read -r SA 2>/dev/null < "$PROC/$SP/oom_score_adj" || continue
        [ "$SA" = -1000 ] || echo -1000 > "$PROC/$SP/oom_score_adj" 2>/dev/null || :
    done
}

# Entware's SSH server runs whenever its start script is there (and not ENABLED=no). After a
# reboot (a Viva, 2026-10-12) the start script said «dropbear already running» with no server:
# the pid file left from before the reboot named a number another program had now, and nobody
# could log in until the next reboot. Not running: that pid file goes, the server starts; a
# start that fails is tried again after 1, 2, 4, 8, then every 15 minutes.
ssh_running()
{
    for SR in $(pidof dropbear sshd 2>/dev/null); do
        case "$(readlink "$PROC/$SR/exe" 2>/dev/null)" in /opt/*) return 0 ;; esac
    done
    return 1
}

# ssh_backlog: connections waiting on the SSH port (22) for the server to take them: the accept
# queue of the listening socket in /proc/net/tcp{,6}. A working server takes each at once (0).
ssh_backlog()
{
    SBF=
    for SBT in "$PROC/net/tcp" "$PROC/net/tcp6"; do [ ! -r "$SBT" ] || SBF="$SBF $SBT"; done
    [ -n "$SBF" ] || { echo 0; return 0; }
    # shellcheck disable=SC2086
    awk 'function hex(h,  i, v) { v = 0; h = toupper(h)
             for (i = 1; i <= length(h); i++) v = v * 16 + index("0123456789ABCDEF", substr(h, i, 1)) - 1
             return v }
         $4 == "0A" && $2 ~ /:0016$/ { split($5, q, ":"); n = hex(q[2]); if (n > m) m = n }
         END { print m + 0 }' $SBF 2>/dev/null
}

# ssh_unstick (11.11: dropbear alive on port 22, yet no new session reached it for hours, the
# cause unknown): a server that leaves connections waiting 3 minutes in a row is not taking
# them. What it does is logged (states of its processes), then only the listening server is
# restarted; the open sessions are processes of their own and stay. Once in 30 minutes at most;
# a start that fails is taken up by keep_ssh the next minute (the server is not running then).
SSH_STUCK=0 SSH_UNSTUCK_AT=0
ssh_unstick()
{
    SB=$(ssh_backlog)
    case "$SB" in ''|*[!0-9]*|0) SSH_STUCK=0; return 0 ;; esac
    SSH_STUCK=$((SSH_STUCK + 1))
    [ "$SSH_STUCK" -ge 3 ] || return 0
    SU_NOW=; read -r SU_NOW _ 2>/dev/null < "$UPTIME_FILE" || :
    SU_NOW=${SU_NOW%%.*}; case "$SU_NOW" in ''|*[!0-9]*) SU_NOW=0 ;; esac
    SS_ALL=$(pidof dropbear 2>/dev/null)
    SS_INFO= SS_MAIN=
    for SR in $SS_ALL; do
        case "$(readlink "$PROC/$SR/exe" 2>/dev/null)" in /opt/*) ;; *) continue ;; esac
        SR_ST=; read -r SR_ST 2>/dev/null < "$PROC/$SR/stat" || continue
        SR_ST=${SR_ST##*) }
        SR_W=; read -r SR_W 2>/dev/null < "$PROC/$SR/wchan" || :
        # shellcheck disable=SC2086
        set -- $SR_ST
        SS_INFO="$SS_INFO $SR:$1:ppid=$2:${SR_W:-?}"
        # The listening server: its parent is no dropbear (a session's parent is the server).
        case " $SS_ALL " in *" $2 "*) ;; *) SS_MAIN="$SS_MAIN $SR" ;; esac
    done
    if [ "$SSH_UNSTUCK_AT" -gt 0 ] && [ $((SU_NOW - SSH_UNSTUCK_AT)) -lt 1800 ]; then
        [ "$SSH_STUCK" != 3 ] || log_event "SSH_NOT_ACCEPTING|backlog=$SB|procs=$SS_INFO|restart=wait"
        return 0
    fi
    log_event "SSH_NOT_ACCEPTING|backlog=$SB|procs=$SS_INFO|restart=${SS_MAIN:- none}"
    SSH_STUCK=0 SSH_UNSTUCK_AT=$SU_NOW
    [ -n "$SS_MAIN" ] || return 0
    # shellcheck disable=SC2086
    kill $SS_MAIN 2>/dev/null
    SW=0
    while [ "$SW" -lt 5 ]; do
        SA=0
        for SR in $SS_MAIN; do kill -0 "$SR" 2>/dev/null && SA=1; done
        [ "$SA" = 1 ] || break
        sleep 1; SW=$((SW + 1))
    done
    # shellcheck disable=SC2086
    [ "$SA" != 1 ] || kill -9 $SS_MAIN 2>/dev/null
    SSH_PF=$(sed -n "s/^PIDFILE=[\"']*\([^\"' ]*\).*/\1/p" "$SSH_INIT" | head -n 1)
    rm -f "${SSH_PF:-/opt/var/run/dropbear.pid}"
    $UNNICE "$SSH_INIT" start </dev/null >/dev/null 2>&1
    sleep 1
    if ssh_running; then
        log_event "SSH_RESTARTED|reason=not_accepting|backlog=$SB"
    else
        log_event "SSH_START_FAILED|$SSH_INIT|after=not_accepting"
        SSH_DOWN=1
    fi
}

# ssh_login_check (owner 11.11: dropbear alive, «Child connection» logged for each try, yet no
# session went further: the session process fails before the login). A live server is not
# enough: every 10 minutes a fresh Entware process looks up the user root (the same library path
# as dropbear's login: libnss_files), every 30 minutes the port must answer with its banner.
# Logged on a change, the owner told once, the state for the Panel (ssh= in the agents' state).
# Nothing is restarted or reinstalled: a restart does not mend a broken library.
SSH_LOGIN=unknown SSH_PROBE_N=0 SSH_LOGIN_TOLD=
ssh_login_check()
{
    SSH_PROBE_N=$((SSH_PROBE_N + 1))
    [ $((SSH_PROBE_N % 10)) -eq 1 ] || return 0
    SL_ID=${VWARD_SSH_ID_BIN:-/opt/bin/busybox}
    SL_NSS=skip
    if [ -x "$SL_ID" ]; then
        "$SL_ID" id root </dev/null >/dev/null 2>&1
        SL_NSS=$?
    fi
    SL_BAN=skip
    SL_CURL=${VWARD_SSH_CURL_BIN:-/opt/bin/curl}
    if [ $((SSH_PROBE_N % 30)) -eq 1 ] && [ -x "$SL_CURL" ]; then
        # Keep the actual banner curl status, not head's status or a second
        # --version. Some Entware builds have HTTP but no telnet (rc=1).
        SL_BAN=unknown
        SL_TMP=$(mktemp /tmp/vward-ssh-probe.XXXXXX 2>/dev/null) || SL_TMP=
        if [ -n "$SL_TMP" ]; then
            SL_B=$({ "$SL_CURL" -s -m 3 "telnet://127.0.0.1:${VWARD_SSH_PORT:-22}" </dev/null 2>/dev/null; echo "$?" > "$SL_TMP"; } | head -c 7)
            SL_RC=; read -r SL_RC < "$SL_TMP" || :; rm -f "$SL_TMP"
            case "$SL_RC:$SL_B" in
                0:SSH-2.0*|0:SSH-1.9*|28:SSH-2.0*|28:SSH-1.9*) SL_BAN=yes ;;
                0:*|7:*|28:*|52:*|56:*) SL_BAN=no ;;
            esac
        fi
    fi
    SL_NEW=$SSH_LOGIN
    case "$SL_BAN" in yes) SL_NEW=ok ;; no) SL_NEW=broken ;; unknown) SL_NEW=unknown ;; esac
    case "$SL_NSS" in skip|0|1|2) ;; *) [ "$SL_NSS" -lt 128 ] || SL_NEW=broken ;; esac
    [ "$SL_NEW" != "$SSH_LOGIN" ] || return 0
    SSH_LOGIN=$SL_NEW
    if [ "$SL_NEW" = broken ]; then
        log_event "SSH_LOGIN_BROKEN|user_lookup_rc=$SL_NSS|banner=$SL_BAN"
        [ -n "$SSH_LOGIN_TOLD" ] && return 0
        SSH_LOGIN_TOLD=1
        command -v vward_note >/dev/null 2>&1 ||
            { [ ! -r "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}" ] || . "${VWARD_PROFILE_LIB:-/opt/lib/vward/vward-device-profile.sh}"; } 2>/dev/null
        ! command -v vward_note >/dev/null 2>&1 || vward_note err "Вход по SSH не проходит" \
            "Сервер SSH работает, но проверка входа не прошла (код $SL_NSS, баннер: $SL_BAN). Код 132 или 139 - программа Entware падает при поиске пользователя: вероятно, повреждена библиотека на накопителе. VWARD ничего не переустанавливает сам; подробности: Система → Журналы." utils
    elif [ "$SL_NEW" = ok ]; then
        log_event "SSH_LOGIN_OK|user_lookup_rc=$SL_NSS|banner=$SL_BAN"
    else
        log_event "SSH_LOGIN_UNKNOWN|user_lookup_rc=$SL_NSS|banner=$SL_BAN"
    fi
}

keep_ssh()
{
    [ -x "$SSH_INIT" ] && ! grep -q '^ENABLED=no' "$SSH_INIT" 2>/dev/null || return 0
    if ssh_running; then
        SSH_DOWN=0 SSH_WAIT=1 SSH_SKIP=0
        # Watching SSH beyond «is the server running» is off by default (lightened VWARD, owner
        # 11.11.2026): ssh-watch.on (or all.on) turns on the stuck-queue restart and the login check.
        if vward_extra ssh-watch; then
            ssh_unstick
            ssh_login_check
        fi
        return 0
    fi
    if [ "$SSH_SKIP" -gt 0 ]; then
        SSH_SKIP=$((SSH_SKIP - 1))
        return 0
    fi
    SSH_PF=$(sed -n "s/^PIDFILE=[\"']*\([^\"' ]*\).*/\1/p" "$SSH_INIT" | head -n 1)
    rm -f "${SSH_PF:-/opt/var/run/dropbear.pid}"
    $UNNICE "$SSH_INIT" start </dev/null >/dev/null 2>&1
    sleep 1
    if ssh_running; then
        log_event "SSH_STARTED|the SSH server was not running"
        SSH_DOWN=0 SSH_WAIT=1
    else
        [ "$SSH_DOWN" = 1 ] || log_event "SSH_START_FAILED|$SSH_INIT"
        SSH_DOWN=1
        SSH_SKIP=$SSH_WAIT
        SSH_WAIT=$((SSH_WAIT * 2))
        [ "$SSH_WAIT" -le 15 ] || SSH_WAIT=15
    fi
}

watch_services()
{
    keep_ssh
    protect_ssh
    P=
    [ ! -r "$CONSOLE_PIDFILE" ] || read -r P < "$CONSOLE_PIDFILE" || :
    if [ -x "$CONSOLE_INIT" ] && { [ -z "$P" ] || ! kill -0 "$P" 2>/dev/null; }; then
        # A start that fails is tried again after 1, 2, 4, 8, then every 15 minutes.
        if [ "$PANEL_SKIP" -gt 0 ]; then
            PANEL_SKIP=$((PANEL_SKIP - 1))
        elif $UNNICE "$CONSOLE_INIT" start </dev/null >/dev/null 2>&1; then
            log_event "PANEL_STARTED"
            PANEL_DOWN=0 PANEL_WAIT=1
        else
            [ "$PANEL_DOWN" = 1 ] || log_event "PANEL_START_FAILED"
            PANEL_DOWN=1
            PANEL_SKIP=$PANEL_WAIT
            PANEL_WAIT=$((PANEL_WAIT * 2))
            [ "$PANEL_WAIT" -le 15 ] || PANEL_WAIT=15
        fi
    else
        PANEL_DOWN=0 PANEL_WAIT=1 PANEL_SKIP=0
    fi

    # The Panel's web server picks up settings an update brought (a shell test, no process).
    if [ -x "$CONSOLE_INIT" ] && [ /opt/share/vward/console/lighttpd.conf -nt /opt/var/run/vward/console-lighttpd.conf ]; then
        $UNNICE "$CONSOLE_INIT" start </dev/null >/dev/null 2>&1 && log_event "PANEL_RECONFIGURED"
    fi

    # VWARD switched off as a whole: cron and the Panel stay, nothing else of VWARD starts;
    # the other agents are idle on purpose then, not watched.
    # DNS redirects into AdGuard Home that came back (Keenetic rebuilt its firewall) go again.
    if [ -e "$OFF_FLAG" ]; then
        [ ! -x "$OFF_BIN" ] || $UNNICE "$OFF_BIN" keep </dev/null >/dev/null 2>&1
        printf 'at=%s\nstate=off\n' "$(date +%s)" > "$AGENTS_STATE" 2>/dev/null
        return 0
    fi
    watch_agents

    # The tunnels' modules (AmneziaWG, VLESS): a stopped one starts again. Without such
    # tunnels this is one file test, no process.
    # A module switched off in «Компоненты» (fix.32) is left alone.
    [ ! -f "${VWARD_AWG_ETC:-/opt/etc/vward/awg-engine}/tunnels.tsv" ] || [ ! -x "$BIN_DIR/vward-awg-engine.sh" ] || [ -e "$COMP_STATE_DIR/module-awg.disabled" ] ||
        "$BIN_DIR/vward-awg-engine.sh" supervise </dev/null >/dev/null 2>&1 || :
    [ ! -f "${VWARD_VLESS_ETC:-/opt/etc/vward/vless-engine}/tunnels.tsv" ] || [ ! -x "$BIN_DIR/vward-vless-engine.sh" ] || [ -e "$COMP_STATE_DIR/module-vless.disabled" ] ||
        "$BIN_DIR/vward-vless-engine.sh" supervise </dev/null >/dev/null 2>&1 || :

    UP=
    [ ! -r "$UPTIME_FILE" ] || read -r UP _ < "$UPTIME_FILE" || :
    UP=${UP%%.*}
    case "$UP" in ''|*[!0-9]*) return 0 ;; esac
    # An operation on a component the power cut in the middle (fix.32): done again once, 2
    # minutes after boot, in the background (it may download or wait for Keenetic).
    if [ "$UP" -ge 120 ] && [ -s "$COMP_PENDING_FILE" ] && [ ! -e /tmp/vward-component-recover.done ] && [ -x "$CONFIG_BIN" ]; then
        : > /tmp/vward-component-recover.done
        log_event "COMPONENT_RECOVER|$(sed -n 's/^op=//p' "$COMP_PENDING_FILE" | head -n 1)"
        ( "$CONFIG_BIN" component-recover now </dev/null >/dev/null 2>&1 & )
    fi
    # Every pass in the first half hour after boot (its own start script may not bring it up),
    # then once a minute: a look at AdGuard Home is a few programs, the supervisor runs often.
    if [ "$UP" -ge 90 ] && { [ "$UP" -lt 1800 ] || [ $((UP - ${AGH_LOOK:-0})) -ge "${VWARD_AGH_EVERY:-60}" ]; } && agh_watched; then
        AGH_LOOK=$UP
        agh_keep "uptime=$UP"
    fi

    # Smart DNS's local DoH client (https-dns-proxy) not listening: started again, from the 3rd
    # minute after boot (its own start script comes first); a start that does not help waits
    # 1, 2, 4, 8, then 15 minutes.
    if [ "$UP" -ge 180 ] && command -v vward_doh_keep >/dev/null 2>&1; then
        if [ "$DOH_SKIP" -gt 0 ]; then
            DOH_SKIP=$((DOH_SKIP - 1))
        else
            VWARD_UNNICE=$UNNICE vward_doh_keep
            case "$?" in
                10) log_event "DOH_STARTED|Smart DNS client was not listening|by=${VD_INIT:-?}"; DOH_WAIT=1 DOH_FAILS=0 ;;
                11) DOH_FAILS=$((DOH_FAILS + 1))
                    log_event "DOH_START_FAILED|why=${VD_WHY:-unknown}|by=${VD_INIT:-?}|in_a_row=$DOH_FAILS|next_try_min=$DOH_WAIT"
                    DOH_SKIP=$DOH_WAIT; DOH_WAIT=$((DOH_WAIT * 2)); [ "$DOH_WAIT" -le 15 ] || DOH_WAIT=15
                    # The third failed start in a row: told once (31-45 silent failures a day went
                    # unnoticed, Viva 2026-10-16); the tries go on with their pauses.
                    [ "$DOH_FAILS" != 3 ] || doh_note ;;
                *) DOH_WAIT=1 DOH_FAILS=0 ;;
            esac
        fi
    fi

    # The real-time watcher (vward-sentinel) sees leaks within seconds; without it this
    # minute's check does. Both off by default (lightened VWARD, owner 11.11.2026): a watcher
    # left running from before is stopped once.
    if ! vward_extra sentinel; then
        if [ "${SENTINEL_STOPPED:-0}" = 0 ] && sentinel_alive && [ -x "$SENTINEL_CTL" ]; then
            $UNNICE "$SENTINEL_CTL" stop </dev/null >/dev/null 2>&1 && log_event "SENTINEL_STOPPED|off by default"
        fi
        SENTINEL_STOPPED=1
        ! vward_extra memory-watch || watch_memory
    elif sentinel_alive; then
        :
    else
        ! vward_extra memory-watch || watch_memory
        if [ -x "$SENTINEL_BIN" ] && [ -x "$SENTINEL_CTL" ]; then
            if [ "$SENTINEL_SKIP" -gt 0 ]; then
                SENTINEL_SKIP=$((SENTINEL_SKIP - 1))
            elif $UNNICE "$SENTINEL_CTL" start </dev/null >/dev/null 2>&1 && sentinel_alive; then
                log_event "SENTINEL_STARTED"
                SENTINEL_WAIT=1
            else
                log_event "SENTINEL_START_FAILED"
                SENTINEL_SKIP=$SENTINEL_WAIT
                SENTINEL_WAIT=$((SENTINEL_WAIT * 2))
                [ "$SENTINEL_WAIT" -le 60 ] || SENTINEL_WAIT=60
            fi
        fi
    fi
}


log_event "SUPERVISOR_START|pid=$$"
recover_interrupted_requests
SUP_STARTED=$(date +%s)
DOH_SKIP=0 DOH_WAIT=1 DOH_FAILS=0
CROND_RECOVERY_PID=0 CROND_RECOVERY_START=
TICK=0


while :; do

    date > "$HEARTBEAT"

    CROND_RECOVERED=0
    read_crond_pids

    if [ "$CNT" -eq 0 ]; then

        log_event "CROND_DOWN"

        $UNNICE /opt/etc/init.d/S90crond start \
            >/dev/null 2>&1

        sleep 2

        read_crond_pids

        if [ "$CNT" -eq 1 ]; then

            log_event "CROND_RESTARTED|pid=$PIDS"

            CROND_RECOVERED=1

        else
            log_event "CROND_RESTART_FAILED|count=$CNT|pids=$PIDS"
        fi

    elif [ "$CNT" -gt 1 ]; then

        log_event "CROND_MULTIPLE|count=$CNT|pids=$PIDS"

    fi

    TICK=$((TICK + 1))
    [ -e "$OFF_FLAG" ] || keep_route_engine
    # The tunnel guard can send a request and wait for this supervisor.
    # Keep processing its queue while the missed tunnel checks run.
    if [ "$CROND_RECOVERED" -ne 0 ] &&
       { ! vward_pid_start_var "$CROND_RECOVERY_PID" || [ "$VA_PS" != "$CROND_RECOVERY_START" ]; }; then
        recover_critical </dev/null &
        CROND_RECOVERY_PID=$!
        CROND_RECOVERY_START=
        ! vward_pid_start_var "$CROND_RECOVERY_PID" || CROND_RECOVERY_START=$VA_PS
    fi
    # Once a minute, not on the first round: at boot S93 starts the Panel just after.
    [ $((TICK % WATCH_EVERY)) -ne 0 ] || watch_services
    [ -e "$OFF_FLAG" ] || [ $((TICK % WATCH_EVERY)) -ne 0 ] || dns_rules_tick
    if [ $((TICK % WATCH_EVERY)) -eq 0 ]; then
        dns_pair_tick
        dns_front_tick
    fi

    # Until the next round; what another agent asks is done at once, the rounds keep their time.
    if [ "$WAIT_PIPE" = 1 ]; then
        RT=$INTERVAL
        while [ "$RT" -gt 0 ]; do
            T0=; [ ! -r "$UPTIME_FILE" ] || read -r T0 _ < "$UPTIME_FILE" || :
            # shellcheck disable=SC3045
            read -t "$RT" _w <> "$WAKE" || break
            process_requests
            T1=; [ ! -r "$UPTIME_FILE" ] || read -r T1 _ < "$UPTIME_FILE" || :
            case "${T0%%.*}${T1%%.*}" in ''|*[!0-9]*) break ;; esac
            RT=$((RT - ${T1%%.*} + ${T0%%.*}))
        done
    else
        sleep "$INTERVAL"
    fi
    process_requests
done
