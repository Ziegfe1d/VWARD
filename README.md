# VWARD 1.0.2 — предварительная сборка

Три модуля в одном Go-бинарнике: VPN (VLESS-подписка и смена серверов одной страны), Route (штатные FQDN-списки Keenetic), Domains (пассивный DNS и сравнение HTTPS ISP/VPN). Xray — внешний движок, требуется версия с TUN inbound (26.1.23 или новее с совместимым CLI/форматом). Свой DNS и веб-панель отсутствуют.

## Установка VWARD 1.0.2

1. Подготовьте EXT4 и установите Entware/SSH штатной командой Keenetic `opkg disk <ID-раздела>:/ https://bin.entware.net/mipselsf-k3.4/installer/mipsel-installer.tar.gz` (ID зависит от флешки).
2. В Termius войдите как root и выполните одну команду:

```sh
opkg install ca-bundle wget-ssl && /opt/bin/wget -qO /tmp/vward-install.sh https://raw.githubusercontent.com/Ziegfe1d/VWARD/v1.0.0/bootstrap-1.0.2.sh && sh /tmp/vward-install.sh
```

Введите свою HTTPS-подписку и код страны. Установщик проверяет архив, устанавливает VWARD и официальный Xray 26.12.22 MIPSLE softfloat, создаёт при необходимости OpkgTun0 и списки RU_Segment (.ru/.рф → ISP) и Auto_Domains (→ OpkgTun0), добавляет штатные Google/Cloudflare DoH и запускает VPN. Другие доменные списки, DNS-профили и настройки подключения не удаляются. Если существующий RU_Segment/Auto_Domains назначен другому интерфейсу, установка останавливается. Настройки старого поколения следует очистить отдельно, не удаляя чужие маршруты.

Повтор этой команды на установленной новой 1.0.0/1.0.1 обновляет только VWARD, сохраняет конфигурацию и неизменный Xray. Программа не форматирует USB, не устанавливает Entware из SSH и не меняет настройки провайдерского DNS.

## Использование

`vward setup`, `vward start`, `vward stop`, `vward status`, `vward countries`, `vward country FI`, `vward next`.
Действующие серверы выбираются из подписки по региональному флагу и известному префиксу страны. Текущий сервер сохраняется до недоступности; следующий только из той же страны. Переход на другого серверa перезапускает собственный Xray и сохраняет имя TUN; старые TCP-соединения могут оборваться. DNS-автоподбор наблюдает обычные UDP/53 запросы по выбранному LAN-интерфейсу, не перехватывает и не заменяет штатный DNS. Автоподбор не видит частный DoH клиентов и TCP DNS. Внешние проверки HTTPS без куки или пользовательских данных. Ссылку подписки и сгенерированный Xray JSON храним локально. 

## Что проверено

На Keenetic Viva KN-1913 1.0.1 с Xray 26.12.22: VPN=true, OpkgTun0 up, YouTube и ChatGPT через Xray HTTP 200, Яндекс через ISP, штатный DNS Google/Cloudflare DoH. 1.0.2: Go unit-тесты и локальные сценарии подготовителя (чистая конфигурация, повтор, конфликт маршрута); автоматический установщик на физическом роутере ещё не испытан. LAN и автоподбор требуют проверки на устройстве домашней сети.

Команда сборки:
```sh
CGO_ENABLED=0 GOOS=linux GOARCH=mipsle GOMIPS=softfloat go build -buildvcs=false -trimpath -ldflags='-s -w' -o vward-linux-mipsle .
```

## Xray
Официальный релиз: https://github.com/XTLS/Xray-core/releases/tag/v26.12.22
Исходный архив Xray-linux-mips32le.zip SHA256 006762e64a6d99670d2d60b2fd5533d0fb9db5ba8044ba4e738873c42ce64429; из него без изменения извлечён xray_softfloat (SHA256 в SHA256SUMS). GeoIP/GeoSite не включены: конфиг VWARD не обращается к ним. Лицензия Xray прилагается. Новый бинарник VWARD статически пересобран после добавления setup. `install.sh` проверен синтаксически; новый автоматический режим на реальном Keenetic ещё не проверялся.
