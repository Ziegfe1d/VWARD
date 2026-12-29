#!/bin/sh
# VWARD 1.0.11: новая установка или обновление только нового поколения.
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
mkdir -p /opt/etc/vward-v1 /opt/var/log /opt/share/vward-v1
replace(){
  t=$(mktemp "${2%/*}/.vward-install.XXXXXX")
  if ! cp "$1" "$t" || ! chmod 755 "$t" || ! mv -f "$t" "$2"; then rm -f "$t"; return 1; fi
}
start(){
  "$V" version
  "$V" start
  sleep 35
  state=
  for i in 1 2 3 4 5 6 7; do
    state=$("$V" status) || state=
    case "$state" in 'VWARD 1.0.11 | '*' | VPN=true') printf '%s\n' "$state"; return 0;; esac
    [ "$i" = 7 ] || sleep 5
  done
  printf '%s\n' "$state"
  case "$state" in
    'VWARD 1.0.11 | '*' | VPN=false') echo 'VWARD запущен, VPN не подтверждён.' >&2;;
    *) echo 'Запуск VWARD не подтверждён.' >&2;;
  esac
  return 1
}
if [ -x "$V" ] && [ -s "$C" ] && [ -x "$X" ] && [ -x "$I" ]; then
  old=$($V version)
  case "$old" in 'VWARD 1.0.0'|'VWARD 1.0.1'|'VWARD 1.0.2'|'VWARD 1.0.3'|'VWARD 1.0.4'|'VWARD 1.0.5'|'VWARD 1.0.6'|'VWARD 1.0.7'|'VWARD 1.0.8'|'VWARD 1.0.9'|'VWARD 1.0.10'|'VWARD 1.0.11') ;; *) echo 'Другая версия: автоматическое обновление отменено'; exit 1;; esac
  # Этот пакет поставляет тот же Xray. Не заменяем используемый движок.
  [ "$(sha256sum "$X" | cut -d ' ' -f1)" = "$(sha256sum xray | cut -d ' ' -f1)" ] || { echo 'Xray отличается; обновление отменено'; exit 1; }
  # Verify and stage the new ADS list before stopping/replacing old runtime.
  if [ -f /opt/etc/vward-v1/ads/enabled ]; then ./vward-linux ads prefetch; fi
  # Version alone cannot identify the exact installed release after interrupted replacement.
  # A verified package can finish replacing its own existing components independently.
  if ! cmp -s vward-linux "$V"; then
    if [ -S /tmp/vward1/control.sock ]; then "$V" stop; fi
    for i in 1 2 3 4 5; do [ ! -S /tmp/vward1/control.sock ] && break; sleep 1; done
    [ ! -S /tmp/vward1/control.sock ] || exit 1
    replace vward-linux "$V"
  fi
  if ! cmp -s S95vward1 "$I"; then replace S95vward1 "$I"; fi
  if ! cmp -s hardware-probe.sh "$H"; then replace hardware-probe.sh "$H"; fi
  echo 'Конфигурация, Xray и настройки роутера сохранены.'
  start
  "$V" ads resume
  exit
fi
# Повтор незавершённой чистой установки допустим, чужой Xray не перезаписываем.
if [ -e "$V" ] || [ -e "$X" ] || [ -e "$I" ]; then
  [ ! -e "$V" ] || { [ -x "$V" ] && [ "$($V version)" = 'VWARD 1.0.11' ]; } || { echo 'Найдена другая программа'; exit 1; }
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
