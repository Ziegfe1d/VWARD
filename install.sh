#!/bin/sh
# VWARD 1.0.28: новая установка или обновление только нового поколения.
set -e
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
umask 077
unset VWARD_CONFIG
selection=
reinstall=
while [ "$#" -gt 0 ]; do
  [ "$#" -ge 2 ] || exit 1
  case "$1" in
    --components) [ -z "$selection" ] || exit 1; case "$2" in all|vpn|ads) selection=$2;; *) exit 1;; esac;;
    --reinstall) [ -z "$reinstall" ] || exit 1; case "$2" in restore|fresh|recover) reinstall=$2;; *) exit 1;; esac;;
    *) echo 'Использование: install.sh [--components all|vpn|ads] [--reinstall restore|fresh|recover]' >&2;exit 1;;
  esac
  shift 2
done
[ "$reinstall" = fresh ] || [ -z "$reinstall" ] || [ -z "$selection" ] || exit 1
# Interactive selection reads the controlling terminal, never shell stdin.
choose_components(){
  here=type
  previous=type
  while :; do
    case "$here" in
      type) printf '\nВыберите тип установки:\n1. Автоматическая (все компоненты)\n2. Ручная\n0. Отмена\nВыбор: ' >&3
        IFS= read -r answer <&3 || return 2
        case "$answer" in 1) selection=all;previous=type;here=confirm;; 2) here=manual;; 0) return 2;; esac;;
      manual) printf '\nВыберите компоненты для установки:\n1. Все компоненты\n2. VWARD VPN\n3. VWARD ADS\n4. Назад\n0. Отмена\nВыбор: ' >&3
        IFS= read -r answer <&3 || return 2
        case "$answer" in 1) selection=all;previous=manual;here=confirm;; 2) selection=vpn;previous=manual;here=confirm;; 3) selection=ads;previous=manual;here=confirm;; 4) here=type;; 0) return 2;; esac;;
      confirm) case "$selection" in all) label="VWARD VPN + VWARD ADS";; vpn) label="VWARD VPN";; ads) label="VWARD ADS";; esac
        printf '\nВыбрано: %s\n1. Установить\n2. Назад\n0. Отмена\nВыбор: ' "$label" >&3
        IFS= read -r answer <&3 || return 2
        case "$answer" in 1) return 0;; 2) here=$previous;; 0) return 2;; esac;;
    esac
  done
}
cd "$(dirname "$0")"
[ "$(id -u)" = 0 ] || { echo 'Запустите из SSH от root'; exit 1; }
[ -d /opt/bin ] && [ -d /opt/etc/init.d ] || { echo 'Сначала установите Entware'; exit 1; }
sha256sum -c SHA256SUMS
ID=$(sh hardware-probe.sh --package-id) || exit 1
case "$ID" in mipsle-softfloat|mips-softfloat|arm64) ;; *) exit 1;; esac
[ "$(cat PACKAGE-ID)" = "$ID" ] || { echo 'Пакет другой архитектуры.' >&2; exit 1; }
V=/opt/bin/vward
X=/opt/bin/xray
C=/opt/etc/vward-v1/config.json
I=/opt/etc/init.d/S95vward1
H=/opt/share/vward-v1/hardware-probe.sh
L=/opt/tmp/vward-install.lock
mkdir -p /opt/tmp
mkdir "$L" || { echo 'Другая или прерванная установка; сначала проверьте состояние.' >&2;exit 1; }
stage=
cleanup(){ [ -z "$stage" ] || rm -rf "$stage"; rmdir "$L" 2>/dev/null || :; }
trap cleanup EXIT
trap 'exit 1' HUP INT TERM
# Never traverse a foreign alias in the managed VWARD directories.
# /opt itself may legitimately be mounted/linked by Entware.
for managed in /opt/etc/vward-v1 /opt/share/vward-v1; do
  if [ -L "$managed" ] || { [ -e "$managed" ] && [ ! -d "$managed" ]; }; then
    echo 'Неподтверждённый каталог VWARD; установка отменена.' >&2; exit 1
  fi
done
U=/opt/etc/vward-v1/upgrade.pending
if [ -e "$U" ] || [ -L "$U" ]; then
  echo 'Незавершённое обновление: журнал upgrade.pending сохранён; сначала проверьте резерв и рабочее состояние.' >&2; exit 1
fi
for b in /opt/etc/vward-v1/.upgrade-backup.*;do
  if [ -e "$b" ] || [ -L "$b" ];then echo 'Незавершённое обновление: сохранён резерв предыдущего состояния; требуется проверка.' >&2;exit 1;fi
done
J=/opt/etc/vward-reinstall.pending
retired=0
prior_xray=-
want_vpn=1
want_ads=1
if [ -e "$J" ] || [ -L "$J" ];then
  [ "$reinstall" = recover ] || { echo 'Переустановка прервана; резерв сохранён. Для безопасного восстановления до новых изменений: --reinstall recover.' >&2;exit 1; }
  ./vward-linux reinstall recover
  echo 'Проверенный резерв возвращён. Повторите установку с выбранным режимом.'
  exit
fi
[ "$reinstall" != recover ] || exit 1
if [ -e /opt/etc/vward-v1/retired/state ] || [ -L /opt/etc/vward-v1/retired/state ]; then
  retired=1
  if [ ! -f /opt/etc/vward-v1/reinstall-ready ];then
    echo 'Ранее выведенная из эксплуатации установка не имеет подтверждения полного удаления; резерв сохранён.' >&2;exit 1
  fi
  result=$(./vward-linux reinstall inspect) || exit 1
  IFS=' ' read -r previous can_restore was_vpn was_ads prior_xray extra <<EOF
$result
EOF
  [ -z "$extra" ] || exit 1
  case "$previous" in all|vpn|ads) ;; *) exit 1;; esac
  if [ -z "$reinstall" ];then
    if ! ( : </dev/tty ) 2>/dev/null;then echo 'Выберите --reinstall restore или --reinstall fresh.' >&2;exit 1;fi
    exec 3<>/dev/tty
    while [ -z "$reinstall" ];do
      printf '\nОбнаружен резерв предыдущей установки:\n1. Восстановить предыдущие настройки\n2. Чистая установка\n0. Отмена\nВыбор: ' >&3
      IFS= read -r answer <&3 || exit 1
      case "$answer" in 1) reinstall=restore;; 2) reinstall=fresh;; 0) echo 'Установка отменена.' >&2;exit 1;; esac
    done
    exec 3>&-
  fi
  if [ "$reinstall" = restore ];then
    [ "$can_restore" = 1 ] || { echo 'В резерве нестандартные настройки; восстановление не подтверждено. Можно выбрать чистую установку.' >&2;exit 1; }
    [ -z "$selection" ] || exit 1
    selection=$previous;want_vpn=$was_vpn;want_ads=$was_ads
  fi
else
  [ -z "$reinstall" ] || { echo 'Нет подтверждённого резерва для переустановки.' >&2;exit 1; }
fi
# Retired state is inspected separately and is archived rather than modified.
check_ads_paths(){
  A=${C%/*}/ads
  if [ -L "$A" ] || { [ -e "$A" ] && [ ! -d "$A" ]; }; then
    echo 'Неподтверждённый каталог ADS; установка отменена.' >&2; return 1
  fi
  for name in pro.txt normal.txt oisd-small.txt selected-filter custom.rules honor.rules iot.rules enabled engine-owned; do
    if [ -L "$A/$name" ] || { [ -e "$A/$name" ] && [ ! -f "$A/$name" ]; }; then
      echo 'Неподтверждённый файл ADS; установка отменена.' >&2; return 1
    fi
  done
}
P=/opt/etc/vward-v1/install.pending
O=/opt/etc/vward-v1/install-owned
has_vpn(){ [ "$mode" != ads ]; }
has_ads(){ [ "$mode" != vpn ]; }
if [ -L "$V" ] || [ -L "$C" ] || [ -L "$I" ] || [ -L "$H" ] || [ -L "$P" ]; then
  echo 'Ссылка вместо управляемого файла; установка отменена.' >&2; exit 1
fi
replace(){
  t=$(mktemp "${2%/*}/.vward-install.XXXXXX")
  if ! cp "$1" "$t" || ! chmod 755 "$t" || ! mv -f "$t" "$2"; then rm -f "$t"; return 1; fi
}
wait_vpn(){
  wanted=$1
  state=
  for i in 1 2 3 4 5 6 7; do
    state=$("$V" status) || state=
    case "$state" in "$wanted | "*" | VPN=true") printf '%s\n' "$state"; return 0;; esac
    [ "$i" = 7 ] || sleep 5
  done
  printf '%s\n' "$state"
  case "$state" in
    "$wanted | "*" | VPN=false") echo 'VWARD запущен, VPN не подтверждён.' >&2;;
    *) echo 'Запуск VWARD не подтверждён.' >&2;;
  esac
  return 1
}
start(){
  "$V" version || return 1
  "$V" start || return 1
  sleep 35
  wait_vpn 'VWARD 1.0.28'
}
wait_socket_down(){
  for i in 1 2 3 4 5; do [ ! -S /tmp/vward1/control.sock ] && break; sleep 1; done
  [ ! -S /tmp/vward1/control.sock ]
}
# Only lifecycle operations sync this receipt. On BusyBox builds without
# file-specific sync, use the conservative one-shot sync fallback.
sync_upgrade_path(){ sync "$@" 2>/dev/null || sync; }
mark_upgrade(){
  (set -C; printf '%s\n' upgrade-in-progress > "$U") || return 1
  [ ! -L "$U" ] && [ -f "$U" ] && [ "$(cat "$U")" = upgrade-in-progress ] || return 1
  sync_upgrade_path "$U" "${U%/*}"
}
clear_upgrade(){
  [ ! -L "$U" ] && [ -f "$U" ] && [ "$(cat "$U")" = upgrade-in-progress ] || return 1
  rm -f "$U" && sync_upgrade_path "${U%/*}"
}
upgrade_apply(){
  if ! cmp -s vward-linux "$V"; then
    if [ -S /tmp/vward1/control.sock ]; then "$V" stop || return 1; fi
    wait_socket_down || return 1
    replace vward-linux "$V" || return 1
  fi
  if ! cmp -s S95vward1 "$I"; then replace S95vward1 "$I" || return 1; fi
  if ! cmp -s hardware-probe.sh "$H"; then replace hardware-probe.sh "$H" || return 1; fi
  if has_vpn && [ "$was_running" = 1 ]; then start || return 1; fi
  if has_ads && [ "$was_ads" = 1 ]; then "$V" ads resume || return 1; fi
}
restore_owned(){
  saved=$1; current=$2; staged=$3
  [ ! -L "$current" ] || return 1
  if [ -f "$saved" ]; then
    cmp -s "$saved" "$current" && return 0
    cmp -s "$staged" "$current" || return 1
    replace "$saved" "$current" || return 1
  else
    [ ! -e "$current" ] && return 0
    cmp -s "$staged" "$current" || return 1
    rm -f "$current" || return 1
  fi
}
rollback_upgrade(){
  if cmp -s vward-linux "$V" && [ -S /tmp/vward1/control.sock ]; then
    "$V" stop || return 1
    wait_socket_down || return 1
  fi
  restore_owned "$backup/V" "$V" vward-linux || return 1
  restore_owned "$backup/I" "$I" S95vward1 || return 1
  restore_owned "$backup/H" "$H" hardware-probe.sh || return 1
  if has_vpn && [ "$was_running" = 1 ]; then
    if [ ! -S /tmp/vward1/control.sock ]; then
      "$V" start || return 1
      sleep 35
    fi
    if [ "$was_healthy" = 1 ]; then
      wait_vpn "$old" || return 1
    else
      "$V" status || return 1
    fi
  fi
  if has_ads && [ "$was_ads" = 1 ]; then "$V" ads resume || return 1; fi
}
if [ -x "$V" ] && [ -s "$C" ] && [ -x "$I" ] && [ ! -e "$P" ]; then
  old=$($V version)
  case "$old" in 'VWARD 1.0.0'|'VWARD 1.0.1'|'VWARD 1.0.2'|'VWARD 1.0.3'|'VWARD 1.0.4'|'VWARD 1.0.5'|'VWARD 1.0.6'|'VWARD 1.0.7'|'VWARD 1.0.8'|'VWARD 1.0.9'|'VWARD 1.0.10'|'VWARD 1.0.11'|'VWARD 1.0.12'|'VWARD 1.0.13'|'VWARD 1.0.14'|'VWARD 1.0.15'|'VWARD 1.0.16'|'VWARD 1.0.17'|'VWARD 1.0.18'|'VWARD 1.0.19'|'VWARD 1.0.20'|'VWARD 1.0.21'|'VWARD 1.0.22'|'VWARD 1.0.23'|'VWARD 1.0.24'|'VWARD 1.0.25'|'VWARD 1.0.26'|'VWARD 1.0.27'|'VWARD 1.0.28') ;; *) echo 'Другая версия: автоматическое обновление отменено'; exit 1;; esac
  mode=$(./vward-linux components) || exit 1
  case "$mode" in all|vpn|ads) ;; *) echo 'Набор установленных компонентов не подтверждён.' >&2; exit 1;; esac
  [ -z "$selection" ] || [ "$selection" = "$mode" ] || { echo 'Изменение набора компонентов при обновлении отменено; сначала проверьте отдельную установку/удаление.' >&2; exit 1; }
  if has_ads; then check_ads_paths || exit 1; fi
  if has_vpn; then
    [ -x "$X" ] && [ ! -L "$X" ] && [ "$(sha256sum "$X" | cut -d ' ' -f1)" = "$(sha256sum xray | cut -d ' ' -f1)" ] || { echo 'Xray отличается; обновление отменено'; exit 1; }
  fi
  new=$(./vward-linux version)
  [ "$new" = 'VWARD 1.0.28' ] || { echo 'Версия бинарника не соответствует пакету.' >&2; exit 1; }
  # Old stock or exact new file only: user-custom init/probe is not ours to overwrite.
  if ! cmp -s "$I" S95vward1 && [ "$(sha256sum "$I" | cut -d ' ' -f1)" != c67d838ff6149dfcf47716df5b8bd386f5885c513bab7f6d4d2a65c201890d2e ]; then
    echo 'Штатный файл запуска изменён; обновление отменено.' >&2;exit 1
  fi
  if [ -e "$H" ] && ! cmp -s "$H" hardware-probe.sh && [ "$(sha256sum "$H" | cut -d ' ' -f1)" != 3248881d6f1e5551db28e06ff9f4f13bda2ceb929bc3ffed9ac8707c990f3a56 ]; then
    echo 'Файл определения оборудования изменён; обновление отменено.' >&2;exit 1
  fi
  # Verify and stage the new ADS list before stopping/replacing old runtime.
  was_running=0; was_healthy=0; was_ads=0
  if has_vpn; then
    before=$("$V" status) || { echo 'Состояние VPN не подтверждено; обновление отменено.' >&2; exit 1; }
    case "$before" in
      "$old | "*" | VPN=true") was_running=1;was_healthy=1;;
      "$old | "*" | VPN=false") was_running=1;;
      "VWARD не запущен") ;;
      *) echo 'Состояние VPN не подтверждено; обновление отменено.' >&2; exit 1;;
    esac
  fi
  if has_ads && [ -f /opt/etc/vward-v1/ads/enabled ]; then
    was_ads=1
    ./vward-linux ads prefetch
  fi
  mkdir -p /opt/share/vward-v1 /opt/var/log
  # Same-version repair also has rollback; ownership of old native settings
  # is not adopted or altered by version-only upgrade.
  if [ 1 = 1 ]; then
    # In a real version upgrade save the exact active files before stopping
    # anything. Keep the private backup if rollback itself is blocked.
    for f in "$V" "$I" "$H"; do
      [ ! -L "$f" ] || { echo 'Ссылка вместо управляемого файла; обновление отменено.' >&2; exit 1; }
      [ ! -e "$f" ] || [ -f "$f" ] || exit 1
    done
    backup=$(mktemp -d /opt/etc/vward-v1/.upgrade-backup.XXXXXX)
    cp -p "$V" "$backup/V"
    cp -p "$I" "$backup/I"
    if [ -f "$H" ]; then cp -p "$H" "$backup/H"; fi
    # Persist the rollback files before touching the active executables.
    if [ -f "$backup/H" ]; then
      sync_upgrade_path "$backup/V" "$backup/I" "$backup/H" "$backup" || exit 1
    else
      sync_upgrade_path "$backup/V" "$backup/I" "$backup" || exit 1
    fi
    # New runtime/CLI native writers must HOLD throughout health checks,
    # ADS resume, and any rollback. 1.0.19 cannot see this new guard, so
    # its normal worker may still run until the old daemon is stopped.
    if ! mark_upgrade; then
      echo "Журнал обновления не подтверждён; резерв сохранён: $backup" >&2; exit 1
    fi
    if upgrade_apply; then
      if ! clear_upgrade; then
        echo "Состояние обновления не подтверждено; резерв сохранён: $backup" >&2; exit 1
      fi
      rm -rf "$backup"
    else
      echo 'Обновление не завершено; восстанавливаем предыдущее состояние.' >&2
      if rollback_upgrade && clear_upgrade; then
        rm -rf "$backup"
        echo 'Предыдущие файлы и рабочее состояние восстановлены.' >&2
      else
        echo "Автовосстановление не подтверждено; резерв сохранён: $backup" >&2
      fi
      exit 1
    fi
  fi
  # Native ADS migration occurs only after successful binary upgrade and
  # release of upgrade.pending. Never downgrade binaries after new native
  # assignments might exist. Interrupted native changes keep native HOLD.
  if has_ads && [ "$was_ads" = 1 ]; then
    if ! "$V" ads migrate --apply; then
      echo 'Обновление файлов завершено; миграция ADS не подтверждена. Проверьте vward ads pending и vward ads migrate --check.' >&2
    fi
  fi
  echo 'Конфигурация, Xray и настройки роутера сохранены.'
  exit
fi
# Fresh install: stage configuration and validate dependencies first.
# A matching interrupted install explicitly retains its selected mode.
if [ -e "$P" ]; then
  [ -f "$P" ] && [ -s "$C" ] || { echo 'Незавершённая установка; требуется проверка.' >&2; exit 1; }
  IFS=' ' read -r mode recorded extra < "$P" || exit 1
  [ -z "$extra" ] && [ "$(sha256sum "$C" | cut -d ' ' -f1)" = "$recorded" ] || { echo 'Конфигурация изменилась после прерывания.' >&2;exit 1; }
  case "$mode" in all|vpn|ads) ;; *) echo 'Неизвестный журнал установки.' >&2;exit 1;; esac
  [ -z "$selection" ] || [ "$selection" = "$mode" ] || exit 1
  [ "$(./vward-linux components)" = "$mode" ] || { echo 'Конфигурация изменилась после прерывания.' >&2;exit 1; }
  [ -x "$V" ] && cmp -s "$V" vward-linux || { echo 'Незавершённая установка требует восстановления точных файлов.' >&2;exit 1; }
  [ ! -e "$I" ] || cmp -s "$I" S95vward1 || exit 1
else
  [ ! -e "$V" ] && { [ "$retired" = 1 ] || [ ! -e "$C" ]; } && [ ! -e "$I" ] && [ ! -e "$H" ] || { echo 'Обнаружены файлы неполной/чужой установки; требуется проверка.' >&2;exit 1; }
  if [ -z "$selection" ]; then
    if ! ( : </dev/tty ) 2>/dev/null; then echo 'Укажите --components all|vpn|ads.' >&2;exit 1; fi
    exec 3<>/dev/tty
    if choose_components; then :;else echo 'Установка отменена.' >&2;exit 1;fi
    exec 3>&-
  fi
  mode=$selection
fi
if has_ads && [ "$retired" = 0 ]; then
  check_ads_paths || exit 1
  if [ ! -e "$P" ]; then
    # No receipt/config/binary exists to establish ownership of prior ADS files.
    for name in pro.txt normal.txt oisd-small.txt selected-filter custom.rules honor.rules iot.rules enabled engine-owned; do
      [ ! -e "$A/$name" ] || { echo 'Обнаружены ранее существовавшие файлы ADS; требуется проверка.' >&2; exit 1; }
    done
  fi
fi
if has_vpn; then
  if [ -e "$X" ] || [ -L "$X" ]; then
    [ -x "$X" ] && [ ! -L "$X" ] && { [ -e "$P" ] || { [ "$retired" = 1 ] && [ "$prior_xray" = "$(sha256sum "$X" | cut -d ' ' -f1)" ]; }; } && cmp -s "$X" xray || { echo 'Существующий Xray: установка VPN отменена.' >&2;exit 1; }
  fi
fi
# The successful-install receipt must survive an interrupted first install.
# Only an exact pending retry may reuse a receipt written before interruption.
# An unrelated existing receipt is never overwritten or adopted.
receipt_expected=$prior_xray
if has_vpn;then
  # SHA256SUMS already verified above; do not read the package binary again.
  receipt_expected=$(awk '$2=="xray"{n++;v=$1} END{if(n==1)print v;else exit 1}' SHA256SUMS) || exit 1
  [ "${#receipt_expected}" = 64 ] || exit 1
fi
receipt_matches(){
  [ ! -L "$O" ] && [ -f "$O" ] && [ "$(ls -ld "$O" | cut -c1-10)" = "-rw-------" ] && printf '%s\n' "$receipt_expected" | cmp -s - "$O"
}
if [ "$retired" = 0 ] && { [ -e "$O" ] || [ -L "$O" ]; };then
  [ -e "$P" ] && receipt_matches || { echo 'Журнал владения установки не подтверждён; требуется проверка.' >&2;exit 1; }
fi
stage=$(mktemp -d .vward-stage.XXXXXX)
fresh=1
if [ -e "$P" ]; then
  fresh=0
  cp -p "$C" "$stage/config.json"
elif [ "$reinstall" = restore ];then
  cp -p "$C" "$stage/config.json"
  VWARD_CONFIG="$PWD/$stage/config.json" ./vward-linux reinstall validate-network
  if has_ads;then
    [ ! -L "${C%/*}/ads" ] || exit 1
    mkdir -p "$stage/ads"
    for name in custom.rules honor.rules iot.rules pro.txt normal.txt oisd-small.txt selected-filter;do
      src="${C%/*}/ads/$name"
      if [ -e "$src" ] || [ -L "$src" ];then
        [ ! -L "$src" ] && [ -f "$src" ] || exit 1
        cp -p "$src" "$stage/ads/$name"
      fi
    done
  fi
else
  VWARD_CONFIG="$PWD/$stage/config.json" ./vward-linux setup --components "$mode"
fi
cfg="$PWD/$stage/config.json"
[ -s "$cfg" ] && [ "$(VWARD_CONFIG="$cfg" ./vward-linux components)" = "$mode" ] || exit 1
if has_vpn; then
  if [ -e "$P" ]; then sh router-prepare.sh --check;else sh router-prepare.sh --check-fresh;fi
fi
if has_ads; then
  if [ -e "$P" ];then VWARD_CONFIG="$cfg" ./vward-linux ads check;else VWARD_CONFIG="$cfg" ./vward-linux ads check --fresh;fi
  VWARD_CONFIG="$cfg" ./vward-linux ads fetch
fi
if [ "$retired" = 1 ];then
  archive=$(./vward-linux reinstall archive) || exit 1
  echo "Прежний резерв сохранён: $archive"
fi
# Persist a simple repeat marker before copying any active file. A partial
# native prep remains guarded by its own exact readback journal.
mkdir -p /opt/etc/vward-v1 /opt/var/log /opt/share/vward-v1
if [ ! -e "$P" ]; then
  digest=$(sha256sum "$cfg" | cut -d ' ' -f1)
  (set -C; printf '%s %s\n' "$mode" "$digest" > "$P") || exit 1
  [ "$(cat "$P")" = "$mode $digest" ] || exit 1
  t=$(mktemp "${C%/*}/.vward-config.XXXXXX")
  cp "$cfg" "$t" && chmod 600 "$t" && mv -f "$t" "$C" || { rm -f "$t";exit 1; }
fi
if has_ads && [ -d "$stage/ads" ];then
  mkdir -p "${C%/*}/ads"
  for name in pro.txt normal.txt oisd-small.txt selected-filter custom.rules honor.rules iot.rules;do
    src="$stage/ads/$name"
    if [ -f "$src" ];then cp "$src" "${C%/*}/ads/$name";chmod 600 "${C%/*}/ads/$name";fi
  done
fi
replace vward-linux "$V"
if has_vpn; then [ -x "$X" ] || replace xray "$X"; if [ "$fresh" = 1 ]; then sh router-prepare.sh --apply-fresh;else sh router-prepare.sh;fi;fi
replace S95vward1 "$I"
replace hardware-probe.sh "$H"
failed=0
if has_vpn && [ "$want_vpn" = 1 ]; then start || failed=1;fi
if has_ads && [ "$want_ads" = 1 ]; then "$V" ads on --install || failed=1;fi
[ "$failed" = 0 ] || { echo 'Установка не подтверждена; журнал сохранён.' >&2;exit 1; }
# A successful retry must record provenance before clearing install.pending.
# If a prior retry already wrote the receipt, validate and preserve it.
if has_vpn;then
  [ ! -L "$X" ] && [ "$(sha256sum "$X" | cut -d ' ' -f1)" = "$receipt_expected" ] || exit 1
fi
if [ -e "$O" ] || [ -L "$O" ];then
  receipt_matches || { echo 'Журнал владения установки не подтверждён; требуется проверка.' >&2;exit 1; }
else
  (set -C;printf '%s\n' "$receipt_expected" > "$O") || exit 1
fi
sync
rm -f "$P"
if [ "$retired" = 1 ];then ./vward-linux reinstall finish;fi
