#!/bin/sh
# VWARD 1.0.19: новая установка или обновление только нового поколения.
set -e
export PATH=/opt/bin:/opt/sbin:/bin:/sbin:/usr/bin:/usr/sbin
umask 077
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
if [ -e /opt/etc/vward-v1/retired/state ] || [ -L /opt/etc/vward-v1/retired/state ]; then
  echo "Сначала восстановите ранее выведенные из эксплуатации файлы: /opt/etc/vward-v1/retired/vward restore --apply (или /opt/bin/vward restore --apply при прерывании)." >&2
  exit 1
fi
mkdir -p /opt/etc/vward-v1 /opt/var/log /opt/share/vward-v1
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
  wait_vpn 'VWARD 1.0.19'
}
wait_socket_down(){
  for i in 1 2 3 4 5; do [ ! -S /tmp/vward1/control.sock ] && break; sleep 1; done
  [ ! -S /tmp/vward1/control.sock ]
}
upgrade_apply(){
  if ! cmp -s vward-linux "$V"; then
    if [ -S /tmp/vward1/control.sock ]; then "$V" stop || return 1; fi
    wait_socket_down || return 1
    replace vward-linux "$V" || return 1
  fi
  if ! cmp -s S95vward1 "$I"; then replace S95vward1 "$I" || return 1; fi
  if ! cmp -s hardware-probe.sh "$H"; then replace hardware-probe.sh "$H" || return 1; fi
  start || return 1
  "$V" ads resume || return 1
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
  if [ "$was_running" = 1 ]; then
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
  if [ "$was_ads" = 1 ]; then "$V" ads resume || return 1; fi
}
if [ -x "$V" ] && [ -s "$C" ] && [ -x "$X" ] && [ -x "$I" ]; then
  old=$($V version)
  case "$old" in 'VWARD 1.0.0'|'VWARD 1.0.1'|'VWARD 1.0.2'|'VWARD 1.0.3'|'VWARD 1.0.4'|'VWARD 1.0.5'|'VWARD 1.0.6'|'VWARD 1.0.7'|'VWARD 1.0.8'|'VWARD 1.0.9'|'VWARD 1.0.10'|'VWARD 1.0.11'|'VWARD 1.0.12'|'VWARD 1.0.13'|'VWARD 1.0.14'|'VWARD 1.0.15'|'VWARD 1.0.16'|'VWARD 1.0.17'|'VWARD 1.0.18'|'VWARD 1.0.19') ;; *) echo 'Другая версия: автоматическое обновление отменено'; exit 1;; esac
  # Этот пакет поставляет тот же Xray. Не заменяем используемый движок.
  [ "$(sha256sum "$X" | cut -d ' ' -f1)" = "$(sha256sum xray | cut -d ' ' -f1)" ] || { echo 'Xray отличается; обновление отменено'; exit 1; }
  new=$(./vward-linux version)
  [ "$new" = 'VWARD 1.0.19' ] || { echo 'Версия бинарника не соответствует пакету.' >&2; exit 1; }
  # Verify and stage the new ADS list before stopping/replacing old runtime.
  if [ -f /opt/etc/vward-v1/ads/enabled ]; then ./vward-linux ads prefetch; fi
  # Same-version repair preserves the interrupted-install retry semantics.
  if [ "$old" = "$new" ]; then
    upgrade_apply || exit 1
  else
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
    was_running=0; was_healthy=0; was_ads=0
    if [ -S /tmp/vward1/control.sock ]; then
      was_running=1
      before=$("$V" status) || before=
      case "$before" in "$old | "*" | VPN=true") was_healthy=1;; esac
    fi
    [ ! -f /opt/etc/vward-v1/ads/enabled ] || was_ads=1
    if upgrade_apply; then
      rm -rf "$backup"
    else
      echo 'Обновление не завершено; восстанавливаем предыдущее состояние.' >&2
      if rollback_upgrade; then
        rm -rf "$backup"
        echo 'Предыдущие файлы и рабочее состояние восстановлены.' >&2
      else
        echo "Автовосстановление не подтверждено; резерв сохранён: $backup" >&2
      fi
      exit 1
    fi
  fi
  echo 'Конфигурация, Xray и настройки роутера сохранены.'
  exit
fi
# Повтор незавершённой чистой установки допустим, чужой Xray не перезаписываем.
if [ -e "$V" ] || [ -e "$X" ] || [ -e "$I" ]; then
  [ ! -e "$V" ] || { [ -x "$V" ] && [ "$($V version)" = 'VWARD 1.0.19' ]; } || { echo 'Найдена другая программа'; exit 1; }
  [ ! -e "$X" ] || { [ -x "$X" ] && [ "$(sha256sum "$X" | cut -d ' ' -f1)" = "$(sha256sum xray | cut -d ' ' -f1)" ]; } || { echo 'Найден другой Xray'; exit 1; }
  [ -e "$V" ] || { echo 'Существующий Xray без VWARD; установка отменена'; exit 1; }
fi
[ ! -e "$V" ] || [ ! -S /tmp/vward1/control.sock ] || { echo 'VWARD уже запущен'; exit 1; }
replace vward-linux "$V"
[ -x "$X" ] || replace xray "$X"
[ -s "$C" ] || "$V" setup
sh router-prepare.sh
replace S95vward1 "$I"
replace hardware-probe.sh "$H"
start
"$V" ads resume
