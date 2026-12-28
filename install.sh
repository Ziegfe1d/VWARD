#!/bin/sh
# Запускать только на чистом Entware после форматирования, не на старом VWARD.
set -e
cd "$(dirname "$0")"
[ -d /opt/bin ] && [ -d /opt/etc/init.d ] || { echo 'Сначала установите Entware'; exit 1; }
[ -f vward-linux-mipsle ] && [ -f xray ] || { echo 'Неполный комплект'; exit 1; }
for f in /opt/bin/vward /opt/bin/xray /opt/etc/init.d/S95vward1; do [ ! -e "$f" ] || { echo "Уже существует: $f"; exit 1; }; done
mkdir -p /opt/etc/vward-v1 /opt/var/log
cp vward-linux-mipsle /opt/bin/vward
cp xray /opt/bin/xray
chmod 755 /opt/bin/vward /opt/bin/xray
cp S95vward1 /opt/etc/init.d/S95vward1
chmod 755 /opt/etc/init.d/S95vward1
/opt/bin/vward setup
echo 'Установка закончена. Настройте штатные списки и TUN Keenetic, затем: vward start'
