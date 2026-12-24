#!/bin/sh
# VWARD installer for a Keenetic router with Entware.
#
# Starting point: the router is set up, Entware runs from a USB drive, and at
# most a VPN connection is configured in Keenetic.  Nothing else is needed.
#
#   sh install.sh              check, ask, install
#   sh install.sh --check      read-only report, changes nothing
#   sh install.sh --yes        no questions (the VPN must be unambiguous)
#   sh install.sh --uninstall  remove VWARD; its settings are kept in a backup
#
# The program comes as the same signed package the updates use: the Update
# Engine checks its Ed25519 signature and SHA-256, installs it with a backup
# and takes it back if the check after installing fails.  Everything this
# script changes before that is undone when a step fails.

set -u

PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin
export PATH

BASE_URL=${VWARD_INSTALL_BASE_URL:-https://raw.githubusercontent.com/Ziegfe1d/VWARD/dev}
RCI=${VWARD_RCI_BASE:-http://127.0.0.1:79/rci}
ETC=/opt/etc/vward
SHARE=/opt/share/vward
UPDATER_ROOT=$SHARE/updater
UPDATER_STATE=/opt/var/lib/vward/updater
CRONTAB_DIR=/opt/var/spool/cron/crontabs
CRON_MARK='# VWARD_SMART_UPDATER'
INSTALL_STATE=$ETC/install.state
ADAPTIVE_GROUP=AdaptiveAuto
MIN_FREE_KB=20480
LOG=/opt/var/log/vward/install.log

UPDATER_FILES='vward-update-bootstrap.sh vward-update-common-base.sh vward-update-common.sh vward-update-delta.sh vward-update-hardening.sh vward-update-health.sh vward-update-rollback.sh vward-update-watch.sh vward-update.sh'
# Entware packages by the command or file VWARD needs from them.
PACKAGES='curl:/opt/bin/curl jq:/opt/bin/jq tcpdump:/opt/sbin/tcpdump openssl-util:/opt/bin/openssl ca-bundle:/opt/etc/ssl/certs/ca-certificates.crt lighttpd:/opt/sbin/lighttpd lighttpd-mod-cgi:/opt/lib/lighttpd/mod_cgi.so lighttpd-mod-setenv:/opt/lib/lighttpd/mod_setenv.so cron:/opt/sbin/crond'

ASSUME_YES=0
WORK=
STAGE=none
CRON_BACKUP=
MADE_DEVICE_CONF=0
MADE_ADAPTIVE_GROUP=0
MADE_ADAPTIVE_ROUTE=0
DEAD_TUNNELS=
LOST=
TUNNEL=
TUNNEL_DEV=
LAN_CHOICE=
VPNLESS=0

# ---------- output ----------

line() { printf '%s\n' "$*"; [ -z "${LOG_OK:-}" ] || printf '%s|%s\n' "$(date '+%Y-%m-%d %H:%M:%S')" "$*" >> "$LOG" 2>/dev/null; }
ok() { line "[ OK ] $*"; }
pass() { line "[ PASS ] $*"; }
warn() { line "[ WARNING ] $*"; }
skip() { line "[ SKIPPED ] $*"; }
step() { line ""; line "=== $* ==="; }

fail() {
    line "[ FAIL ] $*"
    undo
    line ""
    line "Установка не выполнена. Проверьте сообщения возврата настроек."
    exit 1
}

# ask QUESTION: yes unless answered no.  Without a terminal (a pipe) only --yes answers.
ask() {
    [ "$ASSUME_YES" = 1 ] && return 0
    [ -r /dev/tty ] || fail "нет терминала для вопроса - запустите файлом (sh install.sh) или с --yes"
    printf '%s [Д/н] ' "$1"
    read -r a < /dev/tty || a=
    case "$a" in н|Н|n|N|нет|Нет|no|No) return 1 ;; *) return 0 ;; esac
}

# choose PROMPT N DEFAULT: a number from 1..N, asked on the terminal.
choose() {
    n=$2
    if [ "$ASSUME_YES" = 1 ]; then printf '%s\n' "$3"; return 0; fi
    [ -r /dev/tty ] || return 1
    while :; do
        printf '%s [%s]: ' "$1" "$3" > /dev/tty
        read -r a < /dev/tty || a=
        [ -n "$a" ] || a=$3
        case "$a" in *[!0-9]*|'') ;; *) [ "$a" -ge 1 ] && [ "$a" -le "$n" ] && { printf '%s\n' "$a"; return 0; } ;; esac
        printf 'Введите число от 1 до %s\n' "$n" > /dev/tty
    done
}

# ---------- downloads ----------

fetch() {
    # curl crashing on HTTPS now and then (Entware's OpenSSL 3.5.5 on MIPS: SIGILL, rc 132): a
    # crash is tried again, up to 6 times; any other failure is an answer.
    fetch_n=0
    while :; do
        curl --fail --silent --show-error --location --proto '=https' --tlsv1.2 \
            --connect-timeout 15 --max-time 120 --retry 3 --max-filesize 4194304 \
            --output "$2.part" "$1" 2>/dev/null && { mv "$2.part" "$2"; return; }
        fetch_rc=$?
        fetch_n=$((fetch_n + 1))
        [ "$fetch_rc" -ge 128 ] && [ "$fetch_n" -lt 6 ] || { rm -f "$2.part"; return "$fetch_rc"; }
        sleep 2
    done
}

# repo_get PATH OUT: a repository file, checked against SHA256SUMS.
repo_get() {
    fetch "$BASE_URL/$1" "$2" || fail "не скачался $1 - проверьте интернет на роутере"
    want=$(awk -v p="$1" '$2 == p {print $1; exit}' "$WORK/SHA256SUMS")
    got=$(sha256sum "$2" | awk '{print $1}')
    [ -n "$want" ] && [ "$want" = "$got" ] || fail "файл $1 не совпадает с контрольной суммой - установка остановлена"
}

rci_json() { curl --fail --silent --connect-timeout 2 --max-time 10 "$RCI/$1" 2>/dev/null; }

crontab_cmd() { crontab -c "$CRONTAB_DIR" "$@"; }

ndm() {
    out=$(ndmc -c "$1" 2>&1) || return 1
    printf '%s\n' "$out" | grep -Eqi '(^|[^a-z])(error|failed|invalid|unknown command|not found|no such entry)' && return 1
    return 0
}

# ---------- checks ----------

installed() { [ -e "$UPDATER_STATE/committed.state" ] || [ -e /opt/etc/init.d/S91vward-route-engine ] || [ -e "$SHARE/VERSION" ]; }
beta_present() { [ -e /opt/etc/init.d/S91adaptive-live ] || [ -e /opt/bin/agh-adaptive-live.sh ]; }
agh_present() { [ -r /opt/etc/AdGuardHome/AdGuardHome.yaml ] || [ -x /opt/bin/AdGuardHome ] || [ -x /opt/sbin/AdGuardHome ]; }
# Read-only diagnostic: stale-looking native rows are not proof of ownership.
# They are never removed or migrated on installation.
dead_routes() {
    [ -n "$DEAD_TUNNELS" ] || return 0
    ndmc -c 'show running-config' 2>/dev/null | awk -v dead=" $DEAD_TUNNELS " -v g="$ADAPTIVE_GROUP" '
        /^[^ \t!]/ {ctx = ($1 == "dns-proxy" && NF == 1)} /^!/ {ctx = 0}
        ctx && $1 == "route" && $2 == "object-group" && $3 != g && index(dead, " " $4 " ") {sub(/^[ \t]+/, ""); print "L\t" $3 "\t" $4 "\t" $0; next}
        $1 == "ip" && $2 == "route" {t = ($3 ~ /\// || $4 !~ /^[0-9]+[.][0-9]+[.][0-9]+[.][0-9]+$/) ? $4 : $5
            if (index(dead, " " t " ")) print "S\t-\t" t "\t" $0; next}
        $1 == "ip" && $2 == "name-server" && $(NF - 1) == "on" && index(dead, " " $NF " ") {print "D\t-\t" $NF "\t" $0}'
}
# Read-only notice; port 65053 and dns-override do not identify their owner.
stale_dns() {
    ndmc -c 'show running-config' 2>/dev/null | awk '
        $1 == "ip" && $2 == "name-server" && $3 ~ /:65053$/ && $0 !~ / on / {print; next}
        $1 == "opkg" && $2 == "dns-override" && NF == 2 {print}'
}

# New AdaptiveAuto bootstrap only. Unknown/truncated images, existing groups,
# dangling references and unsaved edits cannot authorize any mutation.
adaptive_snapshot() {
    command -v timeout >/dev/null 2>&1 || return 1
    ( ulimit -f 1024 || exit 1; timeout 4 ndmc -c "$1" ) > "$2.raw" 2>"$2.err" || return 1
    [ ! -s "$2.err" ] && [ "$(wc -c < "$2.raw")" -lt 524288 ] || return 1
    sed 's/\r$//' "$2.raw" > "$2" || return 1
    awk '
        length($0)>8192 || NR>16384 {bad=1}
        /^[!][ ][$][$][$] Model: / {model++}
        /^system([[:space:]]|$)/ {sys++}
        /^interface[[:space:]]/ {iface++}
        NF {last=$0; low=tolower($0)}
        low ~ /^[[:space:]]*(error:|unknown command|access denied|--more--|[.][.][.]|([a-z0-9_]+::)+[a-z0-9_]+[[:space:]]+(error|warning|failed))/ {bad=1}
        END {exit !(model==1 && sys==1 && iface>0 && last=="!" && !bad)}
    ' "$2" || return 1
}

adaptive_pair() {
    adaptive_snapshot 'show running-config' "$1" &&
    adaptive_snapshot 'more flash:startup-config' "$1.saved" &&
    adaptive_snapshot 'show running-config' "$1.again" &&
    cmp -s "$1" "$1.saved" && cmp -s "$1" "$1.again"
}

# Existing or unfamiliar group/reference is a veto, not an instruction to
# adopt it. The independent RCI configuration groups/routes are also checked.
adaptive_absent() {
    ! grep -qiF "$ADAPTIVE_GROUP" "$1" || return 1
    # Bound independent reads; decode JSON before comparison (escaped group
    # names must not bypass the case-insensitive reservation).
    (ulimit -f 1024 && rci_json object-group/fqdn) > "$WORK/adaptive-rci-groups" || return 1
    (ulimit -f 1024 && rci_json dns-proxy) > "$WORK/adaptive-rci-dns" || return 1
    for jf in "$WORK/adaptive-rci-groups" "$WORK/adaptive-rci-dns"; do
        [ "$(wc -c < "$jf")" -lt 524288 ] || return 1
        jq -e --arg g "$ADAPTIVE_GROUP" '
            type == "object" and (has("status")|not) and (has("error")|not) and
            ([$g|ascii_downcase] as $reserved |
             [.. | objects | keys[] | ascii_downcase] + [.. | strings | ascii_downcase] |
             all(. as $s | ($s|contains($reserved[0])|not)))
        ' "$jf" >/dev/null 2>&1 || return 1
    done
    jq -e '
        def ascii_alnum: (.>=48 and .<=57) or (.>=65 and .<=90) or (.>=97 and .<=122);
        (if keys==["fqdn"] then .fqdn else . end) |
        type == "object" and all(to_entries[]; (.key|length>0 and (explode|.[0]|ascii_alnum) and
            all(explode[]; ascii_alnum or .==95 or .==46 or .==45)) and
            (.value|type=="object" and (keys - ["description","include","exclude"]|length==0)))
    ' "$WORK/adaptive-rci-groups" >/dev/null 2>&1 || return 1

}

# Remove ONLY our expected empty declaration and exact route from a verified
# frame. All other lines (including other DNS and route rows) must compare
# equal, otherwise no global save/rollback will be attempted.
adaptive_outside() {
    awk -v g="$ADAPTIVE_GROUP" -v t="$TUNNEL" -v wantg="$2" -v wantr="$3" '
        function flush() {if (dns && n) {print "dns-proxy"; for(i=1;i<=n;i++)print lines[i]; print "!"}; dns=n=0}
        /^!/ {if ($0=="!" && group) {group=0;next}; if ($0=="!" && dns) {flush();next}}
        group {bad=1; next}
        dns {
            if ($1=="route" && $2=="object-group" && $3==g && $4==t && $5=="auto" && NF==5) {r++; next}
            if ($0 !~ /^[ 	]/) {bad=1}
            lines[++n]=$0;next
        }
        $0=="object-group fqdn " g {group=1;d++;next}
        $0=="dns-proxy" {dns=1;next}
        {print}
        END {if(group || dns || d!=wantg || r!=wantr || bad)exit 1}
    ' "$1"
}

configure_adaptive() {
    command -v jq >/dev/null 2>&1 || { warn "AdaptiveAuto: HOLD (нет независимого чтения)"; return 0; }
    case "$TUNNEL" in ''|*[!A-Za-z0-9_.-]*) warn "AdaptiveAuto: HOLD (неизвестный интерфейс)"; return 0;; esac
    [ -z "$LOST" ] || { warn "AdaptiveAuto: HOLD (VPN без настроек)"; return 0; }
    adaptive_pair "$WORK/adaptive-before" || { warn "AdaptiveAuto: HOLD (рабочие и сохранённые настройки не подтверждены)"; return 0; }
    if ! adaptive_absent "$WORK/adaptive-before"; then
        warn "AdaptiveAuto: существующие списки, ссылки и маршруты оставлены без изменений"
        return 0
    fi
    adaptive_outside "$WORK/adaptive-before" 0 0 > "$WORK/adaptive-outside" || return 1
    # Reconfirm immediately before the first write.
    adaptive_snapshot 'show running-config' "$WORK/adaptive-last" &&
        cmp -s "$WORK/adaptive-before" "$WORK/adaptive-last" || { warn "AdaptiveAuto: HOLD (настройки изменились)"; return 0; }
    ndm "object-group fqdn $ADAPTIVE_GROUP" || return 1
    adaptive_snapshot 'show running-config' "$WORK/adaptive-created" &&
        adaptive_outside "$WORK/adaptive-created" 1 0 > "$WORK/adaptive-after-outside" &&
        cmp -s "$WORK/adaptive-outside" "$WORK/adaptive-after-outside" || return 1
    MADE_ADAPTIVE_GROUP=1
    ndm "dns-proxy route object-group $ADAPTIVE_GROUP $TUNNEL auto" || return 1
    adaptive_snapshot 'show running-config' "$WORK/adaptive-routed" &&
        adaptive_outside "$WORK/adaptive-routed" 1 1 > "$WORK/adaptive-after-outside" &&
        cmp -s "$WORK/adaptive-outside" "$WORK/adaptive-after-outside" || return 1
    MADE_ADAPTIVE_ROUTE=1
    # Never commit the native configuration if its independent saved image
    # changed while we created our own group.
    adaptive_snapshot 'more flash:startup-config' "$WORK/adaptive-pre-save" &&
        cmp -s "$WORK/adaptive-before" "$WORK/adaptive-pre-save" &&
        adaptive_snapshot 'show running-config' "$WORK/adaptive-pre-save-running" &&
        cmp -s "$WORK/adaptive-routed" "$WORK/adaptive-pre-save-running" || return 1
    ndm "system configuration save" || return 1
    adaptive_pair "$WORK/adaptive-committed" &&
        cmp -s "$WORK/adaptive-routed" "$WORK/adaptive-committed" || return 1
    ok "создан новый список $ADAPTIVE_GROUP и его маршрут; прежние настройки сохранены"
}

undo_adaptive() {
    [ "$MADE_ADAPTIVE_GROUP" = 1 ] || return 0
    expected="$WORK/adaptive-created"
    [ "$MADE_ADAPTIVE_ROUTE" != 1 ] || expected="$WORK/adaptive-routed"
    # Unknown partial write or any intervening edit: preserve all rows.
    adaptive_snapshot 'show running-config' "$WORK/adaptive-undo-current" &&
        cmp -s "$expected" "$WORK/adaptive-undo-current" || { warn "AdaptiveAuto: HOLD (состояние изменилось, откат не подтверждён)"; return 1; }
    adaptive_snapshot 'more flash:startup-config' "$WORK/adaptive-undo-saved" || return 1
    if ! cmp -s "$WORK/adaptive-before" "$WORK/adaptive-undo-saved" &&
       ! cmp -s "$expected" "$WORK/adaptive-undo-saved"; then
        warn "AdaptiveAuto: HOLD (сохранённые настройки изменились)"
        return 1
    fi
    if [ "$MADE_ADAPTIVE_ROUTE" = 1 ]; then
        ndm "dns-proxy no route object-group $ADAPTIVE_GROUP $TUNNEL" &&
            adaptive_snapshot 'show running-config' "$WORK/adaptive-undo-group" &&
            cmp -s "$WORK/adaptive-created" "$WORK/adaptive-undo-group" || return 1
    fi
    ndm "no object-group fqdn $ADAPTIVE_GROUP" &&
        adaptive_snapshot 'show running-config' "$WORK/adaptive-undo-base" &&
        cmp -s "$WORK/adaptive-before" "$WORK/adaptive-undo-base" || return 1
    # If original native startup was never changed by us, no global save.
    if ! cmp -s "$WORK/adaptive-before" "$WORK/adaptive-undo-saved"; then
        ndm "system configuration save" &&
            adaptive_pair "$WORK/adaptive-undone" &&
            cmp -s "$WORK/adaptive-before" "$WORK/adaptive-undone" || return 1
    fi
}

# A package counts as there by Entware's own list or by its file: Entware moves files between
# releases (2026-10: tcpdump in /opt/bin, mod_setenv built into lighttpd 1.4.82, its package only
# a config file), and the installer stopped with «пакеты не появились» on a router that had them.
missing_packages() {
    mp_have=$(opkg list-installed 2>/dev/null | awk '{print $1}')
    for p in $PACKAGES; do
        [ -e "${p#*:}" ] || printf '%s\n' "$mp_have" | grep -qxF -- "${p%%:*}" || printf '%s ' "${p%%:*}"
    done
}

keenetic_release() {
    r=$(rci_json show/version | jq -r '.release // .title // empty' 2>/dev/null)
    [ -n "$r" ] || r=$(ndmc -c 'show version' 2>/dev/null | awk '$1 == "release:" || $1 == "title:" {print $2; exit}')
    printf '%s\n' "$r"
}

preflight() {
    step "1. Проверка роутера (ничего не меняется)"
    [ "$(id -u)" = 0 ] || fail "запустите от root (вход по SSH в Entware)"
    command -v ndmc >/dev/null 2>&1 && ndmc -c 'show version' >/dev/null 2>&1 ||
        fail "это не Keenetic или его система недоступна (нет ndmc)"
    rel=$(keenetic_release)
    major=$(printf '%s' "$rel" | sed -n 's/^\([0-9][0-9]*\).*/\1/p')
    if [ -z "$major" ]; then
        warn "версию KeeneticOS прочитать не удалось - продолжаю"
    elif [ "$major" -lt 5 ]; then
        # 5.0 is where Keenetic takes programs' tunnels (OpkgTun) as its own connections;
        # older releases would need workarounds past the firmware, which VWARD does not do.
        fail "KeeneticOS $rel: VWARD работает с KeeneticOS 5.0 и новее. Если для роутера есть 5.x - обновите его (Настройки - Общие - Обновления)"
    else
        ok "KeeneticOS $rel"
    fi
    mount | grep -q ' on /opt ' || fail "/opt не подключён: Entware не установлен на флешку"
    [ -w /opt ] || fail "/opt только для чтения"
    free=$(df -Pk /opt 2>/dev/null | awk 'NR == 2 {print $4}')
    case "$free" in ''|*[!0-9]*) free=0 ;; esac
    [ "$free" -ge "$MIN_FREE_KB" ] || fail "на флешке свободно $((free / 1024)) МБ, нужно не меньше $((MIN_FREE_KB / 1024)) МБ"
    ok "Entware на /opt, свободно $((free / 1024)) МБ"
    if installed; then
        pass "VWARD уже установлен ($(sed -n 1p "$SHARE/VERSION" 2>/dev/null || echo ?)) - обновления приходят сами, ставить заново не нужно"
        exit 0
    fi
    beta_present && fail "на роутере бета VWARD - для неё есть отдельный переход (scripts/beta-to-dev-cutover.sh)"
    ok "VWARD ещё не установлен"
    if agh_present; then ok "AdGuard Home найден - доступна прежняя интеграция"
    else skip "VWARD DNS доступен без AdGuard Home; прежняя интеграция выключена"; fi
    sd=$(stale_dns)
    [ -z "$sd" ] || warn "в Keenetic найдены DNS-настройки :65053 или dns-override. Их принадлежность не подтверждена; установщик оставит их без изменений"
}

packages() {
    step "2. Пакеты Entware"
    need=$(missing_packages)
    if [ -z "$need" ]; then ok "все нужные пакеты уже есть"; return 0; fi
    line "Нужно поставить: $need"
    [ "$MODE" = check ] && return 0
    mkdir -p "${LOG%/*}" && LOG_OK=1
    opkg update >/dev/null 2>&1 || fail "opkg update не прошёл - проверьте интернет на роутере"
    # shellcheck disable=SC2086
    opkg install $need >> "$LOG" 2>&1 || fail "не удалось поставить пакеты: $need (подробности: $LOG)"
    left=$(missing_packages)
    [ -z "$left" ] || fail "пакеты не появились: $left"
    ok "пакеты установлены"
}

# ---------- network and VPN ----------

network() {
    step "3. Интернет, домашняя сеть и VPN"
    fetch "$BASE_URL/SHA256SUMS" "$WORK/SHA256SUMS" || fail "не удалось скачать VWARD с GitHub - проверьте интернет на роутере"
    repo_get components/runtime/lib/vward-device-profile.sh "$WORK/profile.sh"
    VWARD_DEVICE_MAP_CACHE=$WORK/map.tsv
    VWARD_DEVICE_CONFIG=$WORK/absent.conf
    export VWARD_DEVICE_MAP_CACHE VWARD_DEVICE_CONFIG
    . "$WORK/profile.sh"
    VWARD_RCI_BASE=$RCI
    map=$(vward_device_map 2>/dev/null) || fail "Keenetic не отдаёт список интерфейсов"
    wan=$(vward_discover_wan_device)
    [ -n "$wan" ] || fail "не найдено подключение к провайдеру (нет маршрута по умолчанию)"
    ok "провайдер: $(vward_map_ndm_for_kernel "$map" "$wan" | head -n 1) ($wan)"
    VWARD_WAN_DEVICE=$wan; export VWARD_WAN_DEVICE

    tunnels=$(vward_map_vpns "$map" "$wan")
    VPNLESS=0
    if [ -z "$tunnels" ]; then
        # A fresh setup may wait for a VPN. Never infer absence from an empty
        # filtered/cached map alone, and never adopt previous policy settings.
        for sd in "$ETC" "$SHARE" "$UPDATER_STATE" "${ETC%/etc/vward}/var/lib/vward" "${ETC%/etc/vward}/var/cache/vward"; do
            if [ -e "$sd" ] || [ -L "$sd" ]; then
                [ -d "$sd" ] && [ ! -L "$sd" ] &&
                    se=$(ls -A "$sd" 2>/dev/null) && [ -z "$se" ] ||
                    fail "режим без VPN: найдены прежние настройки VWARD; безопасный переход не подтверждён"
            fi
        done
        VPNLESS=1
        skip "VPN не настроен: проверяется возможность начального режима"
    else
    ifaces=$(rci_json show/interface)

    routed=$(vward_select_tunnel "$map" 2>/dev/null | awk '{print $1}')
    list=$WORK/tunnels
    : > "$list"
    printf '%s\n' "$tunnels" | while read -r name dev; do
        [ -n "$name" ] || continue
        info=$(printf '%s\n' "$ifaces" | jq -r --arg n "$name" '.[$n] // {} |
            [(.description // ""), ((.type // "") | ascii_downcase), (if (.connected // "") == "yes" or (.link // "") == "up" then "работает" else "не подключён" end)] | join("\t")' 2>/dev/null)
        printf '%s\t%s\t%s\n' "$name" "$dev" "${info:-		}" >> "$list"
    done
    # No question (owner 2026-10-18: questions belong in the Panel): the VPN Keenetic already
    # routes a list through, else one that is connected, else the first. The Panel changes it:
    # VPN -> the tunnel -> «Использовать для маршрутов». A VWARD engine tunnel (OpkgTun) whose
    # settings are gone with the old USB drive cannot work: chosen only when nothing else is there.
    n=$(wc -l < "$list" | tr -d ' ')
    # The first line keeps the file non-empty for awk's NR == FNR.
    { echo -; cat "$ETC/awg-engine/tunnels.tsv" "$ETC/vless-engine/tunnels.tsv" 2>/dev/null | cut -f1; } > "$list.engines"
    # pick routed|connected|any: the number of the first usable tunnel of that kind.
    pick() { awk -F '\t' -v r="$routed" -v w="$1" 'NR == FNR {own[$1] = 1; next}
        $4 == "opkgtun" && !($1 in own) {next}
        w == "any" || (w == "routed" && $1 == r) || (w == "connected" && $5 == "работает") {print FNR; exit}' "$list.engines" "$list"; }
    k=$(pick routed); [ -n "$k" ] || k=$(pick connected); [ -n "$k" ] || k=$(pick any)
    lost=
    [ -n "$k" ] || { k=1; lost=1; }
    TUNNEL=$(sed -n "${k}p" "$list" | cut -f1); TUNNEL_DEV=$(sed -n "${k}p" "$list" | cut -f2)
    LOST=$lost
    # VWARD engine tunnels left without their settings (the chosen one aside).
    DEAD_TUNNELS=$(awk -F '\t' -v t="$TUNNEL" 'NR == FNR {own[$1] = 1; next} $4 == "opkgtun" && !($1 in own) && $1 != t {printf "%s ", $1}' "$list.engines" "$list")
    [ -z "$lost" ] || DEAD_TUNNELS="$DEAD_TUNNELS$TUNNEL"
    if [ -n "$lost" ]; then
        warn "VPN: $TUNNEL - туннель VWARD без настроек (флешка заменена). Добавьте туннель заново: Панель VWARD → VPN → «Добавить туннель», затем «Использовать для маршрутов»"
    elif [ "$n" -eq 1 ]; then
        ok "VPN: $TUNNEL ($(cut -f5 "$list"))"
    else
        ok "VPN: $TUNNEL (из $n; сменить: Панель VWARD → VPN → туннель → «Использовать для маршрутов»)"
    fi
    # Diagnostic only: a missing local tunnel definition is not proof of a dead
    # native connection or permission to retarget its DNS/routes.
    dr=$(dead_routes | awk -F '\t' '{k = $1 == "L" ? $2 : $4; if (s[$3 SUBSEP k]++) next; t[$3]; if ($1 == "L") l[$3]++; else if ($1 == "D") dn[$3]++; else n[$3]++}
        END {for (x in t) {o = ""; if (l[x]) o = "списков доменов " l[x]; if (n[x]) o = o (o ? ", " : "") "подсетей " n[x]; if (dn[x]) o = o (o ? ", " : "") "DNS через туннель " dn[x]; printf "%s%s: %s", (c++ ? ", " : ""), x, o}}')
    [ -z "$dr" ] || warn "Найдены настройки туннелей без локальных данных VWARD: $dr. Установщик не изменяет эти маршруты и DNS."

    fi # observed VPN selection; zero mode is validated below

    # The home network: the profile's own choice, or the owner's when there are several.
    lan=$(vward_discover_lan_record "$wan" "$map")
    if [ -n "$lan" ]; then
        ok "домашняя сеть: ${lan#* } ($(vward_map_ndm_for_kernel "$map" "${lan%% *}" | head -n 1))"
    else
        cands=$(ip -o -4 addr show scope global 2>/dev/null | awk -v w="$wan" -v t="$TUNNEL_DEV" '$2 != w && $2 != t {split($4, a, "/"); print $2, a[1]}' |
            while read -r d a; do vward_is_tunnel_sysfs "$d" || printf '%s %s\n' "$d" "$a"; done)
        c=$(printf '%s\n' "$cands" | sed '/^$/d' | wc -l | tr -d ' ')
        [ "$c" -gt 0 ] || fail "домашняя сеть не найдена"
        [ "$ASSUME_YES" = 0 ] || fail "сетей несколько - запустите без --yes и выберите домашнюю"
        line "Найдено сетей: $c. Какая из них домашняя (где ваши устройства)?"
        printf '%s\n' "$cands" | sed '/^$/d' | awk '{printf "  %d) %s (%s)\n", NR, $2, $1}'
        k=$(choose "Номер сети" "$c" 1) || fail "нет терминала для выбора - запустите файлом (sh install.sh)"
        LAN_CHOICE=$(printf '%s\n' "$cands" | sed '/^$/d' | sed -n "${k}p" | awk '{print $2}')
        ok "домашняя сеть: $LAN_CHOICE"
    fi

    # The whole profile, as VWARD will load it.
    {
        if [ "$VPNLESS" = 1 ]; then
            printf 'VWARD_SETUP_WAITING_VPN=1\n'
        else
            printf 'VWARD_TUNNEL_INTERFACE=%s\n' "$TUNNEL"
        fi
        [ -z "$LAN_CHOICE" ] || printf 'VWARD_LAN_ADDRESS=%s\n' "$LAN_CHOICE"
    } > "$WORK/device.conf"
    chmod 600 "$WORK/device.conf"
    if [ "$VPNLESS" = 1 ]; then
        probe=$(VWARD_DEVICE_CONFIG=$WORK/device.conf VWARD_DEVICE_MAP_CACHE=$WORK/map2.tsv sh -c '
            . "$1"; vward_setup_values && vward_setup_native_clear' sh "$WORK/profile.sh" 2>&1) ||
            fail "нулевой VPN или отсутствие существующих зависимостей не подтверждены: HOLD"
        set -- $probe
        [ "$#" = 4 ] || fail "не удалось определить параметры начального режима"
        LAN_ADDR=$1 CONSOLE_PORT=$2
        ok "локальная панель готова к начальной настройке; маршруты VPN не применяются"
    else
    probe=$(VWARD_DEVICE_CONFIG=$WORK/device.conf VWARD_DEVICE_MAP_CACHE=$WORK/map2.tsv sh -c '
        . "$1"; vward_profile_load && printf "%s %s %s\n" "$VWARD_LAN_ADDRESS" "$VWARD_TUNNEL_INTERFACE" "${VWARD_CONSOLE_PORT:-8088}"' sh "$WORK/profile.sh" 2>&1) ||
        fail "настройки сети не сходятся: $probe"
    set -- $probe
    LAN_ADDR=$1 CONSOLE_PORT=$3
    fi
    curl --fail --silent --connect-timeout 10 --max-time 20 -o /dev/null "$BASE_URL/VERSION" ||
        fail "GitHub недоступен с роутера"
    ok "интернет есть"
}

# ---------- changes ----------

undo() {
    [ "$STAGE" != none ] || return 0
    line "-- возврат изменений"
    if [ "$STAGE" = installed ]; then
        remove_program quiet
    fi
    if ! undo_adaptive; then warn "Нативный откат не подтверждён; чужие настройки не изменяются"; fi
    [ -z "$CRON_BACKUP" ] || crontab_cmd "$CRON_BACKUP" >/dev/null 2>&1 || :
    rm -rf "${UPDATER_ROOT:?}" "${UPDATER_STATE:?}" /opt/var/cache/vward/updater
    rm -f "$ETC/update.conf" "$ETC/update-public.pem" "$INSTALL_STATE"
    [ "$MADE_DEVICE_CONF" = 0 ] || rm -f "$ETC/device.conf"
    rmdir "$ETC/components" "$ETC" "$SHARE" /opt/var/lib/vward /opt/var/cache/vward /opt/var/run/vward 2>/dev/null || :
    STAGE=none
    line "Возврат завершён; неподтверждённые нативные настройки оставлены без изменений."
}

install_engine() {
    step "4. Установка VWARD (подписанная сборка)"
    # Discovery ran without a device.conf; from here on the programs read the one written
    # below (with two VPNs, the chosen one is only there).
    unset VWARD_DEVICE_CONFIG VWARD_DEVICE_MAP_CACHE
    mkdir -p "$WORK/engine" "$ETC" /opt/var/log/vward || fail "не создать каталоги VWARD"
    for f in $UPDATER_FILES; do
        repo_get "components/update-engine/$f" "$WORK/engine/$f"
        sh -n "$WORK/engine/$f" || fail "повреждён файл $f"
    done
    repo_get config/components/component-registry.json "$WORK/engine/component-registry.json"
    repo_get config/updater/update-public.pem "$WORK/update-public.pem"
    repo_get config/updater/update.conf.production "$WORK/update.conf"
    repo_get config/cron/root.crontab "$WORK/root.crontab"
    openssl pkey -pubin -in "$WORK/update-public.pem" -noout >/dev/null 2>&1 || fail "ключ подписи повреждён"

    CRON_BACKUP=$WORK/crontab.before
    crontab_cmd -l > "$CRON_BACKUP" 2>/dev/null || : > "$CRON_BACKUP"
    STAGE=engine
    if [ ! -e "$ETC/device.conf" ]; then
        (umask 077; cp "$WORK/device.conf" "$ETC/device.conf") || fail "не записать настройки сети"
        MADE_DEVICE_CONF=1
    else
        warn "настройки сети $ETC/device.conf уже есть - оставляю их"
    fi
    mkdir -p "$UPDATER_ROOT/slots/A" "$UPDATER_STATE/pending" /opt/var/cache/vward/updater /opt/var/run/vward || fail "не создать каталоги движка обновлений"
    for f in $UPDATER_FILES component-registry.json; do
        cp "$WORK/engine/$f" "$UPDATER_ROOT/slots/A/$f" || fail "не установить $f"
    done
    chmod 755 "$UPDATER_ROOT"/slots/A/*.sh && chmod 644 "$UPDATER_ROOT/slots/A/component-registry.json" || fail "права файлов движка"
    ln -sfn "$UPDATER_ROOT/slots/A" "$UPDATER_ROOT/current" || fail "не включить движок обновлений"
    cp "$WORK/update-public.pem" "$ETC/update-public.pem" && chmod 644 "$ETC/update-public.pem" || fail "не записать ключ подписи"
    (umask 077; cp "$WORK/update.conf" "$ETC/update.conf") || fail "не записать настройки обновлений"

    line "Скачиваю и проверяю подпись сборки..."
    "$UPDATER_ROOT/current/vward-update.sh" --install > "$WORK/engine.out" 2>&1
    rc=$?
    cat "$WORK/engine.out" >> "$LOG" 2>/dev/null
    ver=$(sed -n 's/^Version: //p' "$WORK/engine.out" | head -n 1)
    if [ "$rc" -ne 0 ]; then
        reason=$(grep -o 'ERROR.*' "$WORK/engine.out" | tail -n 1)
        fail "сборка не установилась (код $rc${reason:+: $reason}) - движок вернул файлы назад"
    fi
    STAGE=installed
    pass "VWARD $ver установлен: подпись и все файлы проверены"
}

configure() {
    step "5. Настройка"
    # Keep only the legacy AGH worker disabled; native rule selection is standalone.
    # Preserve preexisting owner decisions verbatim.
    if ! agh_present; then
        mkdir -p "$ETC/components" || fail "не записать состояние компонентов"
        if [ ! -e "$ETC/components/ads-privacy-guard.disabled" ] && [ ! -L "$ETC/components/ads-privacy-guard.disabled" ]; then
            printf 'disabled by install.sh %s: legacy AdGuard Home not found\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$ETC/components/ads-privacy-guard.disabled" ||
                fail "не выключить прежнюю интеграцию рекламы"
        fi
        skip "VWARD DNS доступен; прежняя интеграция выключена"
    fi
    # Lightened VWARD (owner 11.11.2026): only Adaptive auto and the VPN run; the guards and the
    # night check of IP categories start switched off (Панель VWARD → Компоненты switches them on).
    mkdir -p "$ETC/components" || fail "не записать состояние компонентов"
    [ -e "$ETC/components/all.on" ] && lite_list= || lite_list="tunnel-guard wan-guard wifi-client-guard policy-sync"
    for c in $lite_list; do
        [ -e "$ETC/components/$c.disabled" ] ||
            printf 'disabled by default %s (lightened VWARD)\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')" > "$ETC/components/$c.disabled" ||
            fail "не выключить компонент $c"
        : > "$ETC/components/$c.lite"
    done
    [ ! -e "$ETC/components/ads-privacy-guard.disabled" ] || : > "$ETC/components/ads-privacy-guard.lite"
    [ -z "$lite_list" ] || skip "агент VPN, восстановление интернета, контроль Wi-Fi и ночная сверка категорий выключены; включаются в Панели VWARD → Компоненты"

    # The native DNS and all existing lists/routes are left as-is. The installer
    # does not infer migration authority from a missing package or tunnel file.
    if [ "$VPNLESS" = 1 ]; then
        skip "AdaptiveAuto: ожидание VPN; родные маршруты и DNS сохранены"
    else
        configure_adaptive || fail "создание AdaptiveAuto не подтверждено; возможна незавершённая запись"
    fi

    # Scheduled jobs: VWARD's lines are added, the owner's lines stay.
    tmp=$WORK/crontab.new
    cp "$CRON_BACKUP" "$tmp"
    while IFS= read -r l; do
        [ -n "$l" ] || continue
        # The program and its first word argument: «scheduler.sh» and «scheduler.sh dns» are two lines.
        m=$(printf '%s\n' "$l" | grep -oE '/opt/(bin|etc/init\.d)/[A-Za-z0-9_.-]+( [a-z][a-z-]*)?' | head -n 1)
        [ -n "$m" ] || continue
        grep -qF "$m" "$tmp" || printf '%s\n' "$l" >> "$tmp"
    done < "$WORK/root.crontab"
    grep -qF "$CRON_MARK" "$tmp" ||
        echo "*/15 * * * * $UPDATER_ROOT/current/vward-update-watch.sh --once >>/opt/var/log/vward/updater-watch.log 2>&1 $CRON_MARK" >> "$tmp"
    mkdir -p "$CRONTAB_DIR"
    crontab_cmd "$tmp" || fail "не записать задания cron"
    ok "задания по расписанию добавлены ($(grep -c . "$WORK/root.crontab") + обновления)"

    {
        printf 'installed_at=%s\n' "$(date '+%Y-%m-%dT%H:%M:%S%z')"
        printf 'tunnel=%s\n' "$TUNNEL"
        printf 'adaptive_group_created=%s\n' "$MADE_ADAPTIVE_GROUP"
        printf 'adaptive_route_created=%s\n' "$MADE_ADAPTIVE_ROUTE"
    } > "$INSTALL_STATE" && chmod 600 "$INSTALL_STATE"
}

start_all() {
    step "6. Запуск и проверка"
    [ -x /opt/etc/init.d/S90crond ] && /opt/etc/init.d/S90crond start >/dev/null 2>&1
    pidof crond >/dev/null 2>&1 || fail "cron не запустился"
    ok "cron работает"
    [ "$VPNLESS" = 1 ] || /opt/etc/init.d/S91vward-route-engine start >/dev/null 2>&1 </dev/null
    /opt/etc/init.d/S92vward-runtime start >/dev/null 2>&1 </dev/null
    /opt/etc/init.d/S93vward-console start >/dev/null 2>&1 </dev/null
    t=0
    until pong=$(curl --fail --silent --max-time 5 "http://$LAN_ADDR:$CONSOLE_PORT/cgi-bin/api.cgi?action=ping" 2>/dev/null) &&
          printf '%s\n' "$pong" | jq -e '.ok == true' >/dev/null 2>&1; do
        t=$((t + 1)); [ "$t" -lt 10 ] || fail "Панель VWARD не отвечает"
        sleep 1
    done
    ok "Панель VWARD отвечает"
    if [ "$VPNLESS" = 1 ]; then
        skip "автоподбор: ожидание VPN"
    else
    t=0
    until [ -r /opt/var/run/vward/route-engine.pid ] && kill -0 "$(sed -n 1p /opt/var/run/vward/route-engine.pid)" 2>/dev/null; do
        t=$((t + 1)); [ "$t" -lt 10 ] || { warn "автоподбор ещё не запустился - cron поднимет его в течение минуты"; break; }
        sleep 1
    done
    [ "$t" -ge 10 ] || ok "автоподбор работает"
    fi
    # The catalogs of known services, so autopick has hints from the first day.
    [ -x /opt/bin/vward-route-hints-update.sh ] && nohup /opt/bin/vward-route-hints-update.sh </dev/null >/dev/null 2>&1 &
    STAGE=finished
}

remove_program() {
    quiet=${1:-}
    for s in S93vward-console S92vward-runtime S91vward-route-engine; do
        [ -x "/opt/etc/init.d/$s" ] && "/opt/etc/init.d/$s" stop >/dev/null 2>&1 </dev/null
    done
    # What VWARD set in AdGuard Home and in the firewall goes first.
    [ -x /opt/bin/vward-ads-privacy-route-dns.sh ] && /opt/bin/vward-ads-privacy-route-dns.sh off >/dev/null 2>&1
    if [ -x /opt/bin/vward-ads-privacy-dns-guard.sh ]; then
        /opt/bin/vward-ads-privacy-dns-guard.sh set enforce 0 >/dev/null 2>&1
        /opt/bin/vward-ads-privacy-dns-guard.sh set bypass 0 >/dev/null 2>&1
    fi
    map=$SHARE/package-map.tsv
    if [ -r "$map" ]; then
        # S90crond stays: cron is shared and still runs (other jobs, the next install).
        awk -F '\t' '!/^#/ && NF >= 3 && $3 ~ /^\/opt\// && $3 !~ /\.\./ && $3 != "/opt/etc/init.d/S90crond" {print $3}' "$map" > /tmp/vward-uninstall.$$
        while IFS= read -r t; do rm -f "$t"; done < /tmp/vward-uninstall.$$
        rm -f /tmp/vward-uninstall.$$
    fi
    rm -rf "${SHARE:?}" /opt/lib/vward /opt/var/lib/vward /opt/var/cache/vward /opt/var/run/vward
    t=$WORK/crontab.clean
    crontab_cmd -l 2>/dev/null | grep -vE '/opt/bin/vward-|/opt/etc/init\.d/S9[123]vward-' | grep -vF "$CRON_MARK" > "$t"
    crontab_cmd "$t" >/dev/null 2>&1 || :
    [ -n "$quiet" ] || ok "программа VWARD удалена, задания cron убраны"
}

cmd_install() {
    LOG_OK=
    preflight
    packages
    if [ "$MODE" = check ] && [ -n "$(missing_packages)" ]; then
        step "3. Интернет, домашняя сеть и VPN"
        skip "проверятся после установки пакетов (нужен jq)"
    else
        network
    fi
    [ "$MODE" = check ] && { line ""; pass "роутер готов к установке. Запустите без --check"; exit 0; }
    mkdir -p /opt/var/log/vward && LOG_OK=1
    line ""
    # Running the command is the consent (owner 2026-10-18): no question here.
    if [ "$VPNLESS" = 1 ]; then
        line "Устанавливается начальный режим VWARD: локальная панель, без записи маршрутов и DNS."
    else
        line "Устанавливается: VWARD в /opt, задания cron; новый $ADAPTIVE_GROUP только если его отсутствие подтверждено."
    fi
    trap 'fail "прервано"' INT TERM HUP
    install_engine
    configure
    start_all
    trap - INT TERM HUP
    line ""
    pass "VWARD установлен"
    line "Панель VWARD: http://$LAN_ADDR:$CONSOLE_PORT"
    if [ "$VPNLESS" = 1 ]; then
        line "Начальный режим: панель доступна. Добавьте VPN в настройках Keenetic. Маршруты VPN и фильтрация VWARD пока не активированы."
    else
        line "Настройки автоподбора доступны в Панели VWARD. Существующие маршруты и DNS установщик не переносит."
    fi
    line "Обновления приходят сами. Удаление:"
    line "  curl -fsSL $BASE_URL/install.sh -o /opt/tmp/vward-install.sh && sh /opt/tmp/vward-install.sh --uninstall"
}

# Coordinate queue retirement with the updater and the sole executor. This
# uses the existing admission request only: do not stop the shared cron, DNS
# or active tunnels just to acquire an uninstall barrier.
agent_uninstall_finish() {
    if [ -n "${UN_AGENT_TICKET:-}" ]; then
        vlg_claim=$UN_AGENT_TICKET; vward_lock_gate_leave /tmp/vward-cron-supervisor.lock || :
        UN_AGENT_TICKET=
    fi
    if [ "${UN_AGENT_COORD:-0}" = 1 ]; then
        vu_barrier_leave || warn "не удалось снять запрос остановки VWARD"
        vu_lock_release || warn "не удалось снять блокировку обновления"
        UN_AGENT_COORD=0
    fi
    if [ "${UN_AGENT_RESUME:-0}" = 1 ] && [ -x /opt/etc/init.d/S92vward-runtime ]; then
        UN_AGENT_RESUME=0
        /opt/etc/init.d/S92vward-runtime start >/dev/null 2>&1 || warn "агент компонентов не возобновил работу"
    fi
}
agent_uninstall_prepare() {
    un_q=/tmp/vward-agent-components
    # Pre-agent installations never had a queue or this service.
    if [ ! -e "$un_q" ] && [ ! -L "$un_q" ] && [ ! -x /opt/etc/init.d/S92vward-runtime ]; then return 0; fi
    un_lib=/opt/lib/vward/vward-runtime-admission.sh
    SELF_DIR=$UPDATER_ROOT/current
    [ -r "$un_lib" ] && [ -r "$SELF_DIR/vward-update-common.sh" ] || return 75
    . "$un_lib" && . "$SELF_DIR/vward-update-common.sh" || return 75
    command -v vward_lock_gate_enter >/dev/null && command -v vu_activity_clear >/dev/null &&
        command -v vu_barrier_request >/dev/null || return 75
    vu_lock_acquire || return 75
    UN_AGENT_COORD=1
    vu_barrier_request || return 75
    un_wait=0
    if command -v vward_agent_queue_quiet >/dev/null 2>&1; then un_quiet=vward_agent_queue_quiet
    else un_quiet=vu_activity_clear; fi
    while ! "$un_quiet"; do
        [ "$un_wait" -lt 6 ] || return 75
        sleep 1; un_wait=$((un_wait + 1))
    done
    if [ -x /opt/etc/init.d/S92vward-runtime ]; then
        /opt/etc/init.d/S92vward-runtime status >/dev/null 2>&1 && UN_AGENT_RESUME=1
        /opt/etc/init.d/S92vward-runtime stop >/dev/null 2>&1 || return 75
    fi
    vward_lock_gate_enter /tmp/vward-cron-supervisor.lock || return 75
    UN_AGENT_TICKET=$vlg_claim
    if command -v vward_agent_retire_queue >/dev/null 2>&1; then
        vward_agent_retire_queue || return 75
    elif [ -e "$un_q" ] || [ -L "$un_q" ]; then
        # Older binaries had no producer lease. Preserve pending work, don't
        # claim a safe drain while a writer's result is unknown.
        warn "старая очередь агентов: остановка не подтверждена; содержимое сохранено"
        return 75
    fi
}
cmd_uninstall() {
    [ "$(id -u)" = 0 ] || fail "запустите от root"
    installed || [ -e "$ETC" ] || { pass "VWARD не установлен"; exit 0; }
    line "VWARD будет удалён. Настройки сохранятся в /opt/var/backups/vward."
    ask "Удалить VWARD?" || { line "Отменено."; exit 0; }
    if ! agent_uninstall_prepare; then
        warn "удаление отложено: очередь или работа агента не подтверждена; программа сохранена"
        return 75
    fi
    tun=$(sed -n 's/^tunnel=//p' "$INSTALL_STATE" 2>/dev/null)
    g=$(sed -n 's/^adaptive_group_created=//p' "$INSTALL_STATE" 2>/dev/null)
    r=$(sed -n 's/^adaptive_route_created=//p' "$INSTALL_STATE" 2>/dev/null)
    # List domains VWARD bound to AdGuard Home in Keenetic go with it (Keenetic asks its own
    # DNS for them again); bindings made by hand stay.
    ab=/opt/var/lib/vward/agh-bindings.txt
    if [ -s "$ab" ]; then
        while read -r d ns; do
            case "$ns" in ''|ext|failed) continue ;; esac
            ndm "no ip name-server $ns $d" </dev/null || :
        done < "$ab"
        rm -f "$ab"
        ndm "system configuration save" || :
        ok "привязки доменов к AdGuard Home убраны"
    fi
    remove_program
    if [ -d "$ETC" ]; then
        b=/opt/var/backups/vward/uninstall-$(date '+%Y%m%d-%H%M%S')
        mkdir -p "$b" && cp -pR "$ETC" "$b/etc" && rm -rf "${ETC:?}" && ok "настройки сохранены: $b"
    fi
    if [ "$r" = 1 ] || [ "$g" = 1 ]; then
        if ask "Убрать из Keenetic список $ADAPTIVE_GROUP, который создал установщик?"; then
            [ "$r" != 1 ] || [ -z "$tun" ] || ndm "dns-proxy no route object-group $ADAPTIVE_GROUP $tun" || :
            [ "$g" != 1 ] || ndm "no object-group fqdn $ADAPTIVE_GROUP" || :
            ndm "system configuration save" || :
            ok "список $ADAPTIVE_GROUP убран"
        fi
    fi
    pass "VWARD удалён. Пакеты Entware оставлены"
}

MODE=install
for a in "$@"; do
    case "$a" in
        --check) MODE=check ;;
        --yes|-y) ASSUME_YES=1 ;;
        --uninstall) MODE=uninstall ;;
        *) echo "usage: sh install.sh [--check] [--yes] | --uninstall" >&2; exit 64 ;;
    esac
done
WORK=$(mktemp -d /tmp/vward-install.XXXXXX) || { echo "[ FAIL ] нет места в /tmp"; exit 1; }
trap 'agent_uninstall_finish; rm -rf "${WORK:?}"' EXIT

case "$MODE" in
    uninstall) cmd_uninstall ;;
    *) cmd_install ;;
esac
