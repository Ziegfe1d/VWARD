![VWARD — VPN, маршрутизация и DNS-фильтрация для Keenetic](docs/assets/vward-banner.svg)

[![Stable 1.0.27](https://img.shields.io/badge/Stable-1.0.27-2D8A62?style=flat-square)](docs/INSTALL-CURRENT.md) [![Keenetic](https://img.shields.io/badge/Platform-Keenetic-1677B9?style=flat-square)](docs/COMPATIBILITY.md) [![Go](https://img.shields.io/badge/Go-00ADD8?style=flat-square&logo=go&logoColor=white)](go.mod) [![Apache 2.0](https://img.shields.io/badge/License-Apache%202.0-46637A?style=flat-square)](LICENSE)

**Ваша сеть. Ваши правила.**

VWARD — модульная программа управления VPN, маршрутизацией и DNS-фильтрацией на роутерах Keenetic и Netcraze с Entware. Выбирайте, какие сервисы идут через VPN, а какие напрямую, и настройте DNS-профили для домашней сети.

**VPN и ADS работают независимо:** установите только VPN, только DNS-блокировку рекламы или оба компонента.

**Управление роутером остаётся у владельца.** VWARD работает локально, без облачной панели и необходимости предоставлять разработчику доступ к роутеру. Программа использует права root в Entware для настройки выбранных сетевых функций; штатное управление Keenetic сохраняется.

**Важно:** VWARD не является VPN-сервисом, не предоставляет VPN-серверы и подписки. Для работы VPN необходима действующая совместимая HTTPS-подписка с VLESS-профилями от вашего VPN-провайдера или собственного сервера. DNS-блокировку рекламы (ADS) можно использовать без VPN и без подписки.

[Требования](docs/COMPATIBILITY.md) · [Установка](docs/BEGINNER.md) · [Функционал](docs/FUNCTIONALITY.md) · [Команды](docs/commands/README.md) · [Диагностика](docs/DIAGNOSTICS.md)

## Требования

- **Минимальная ОС:** KeeneticOS / NDMS **5.0** для полного комплекта VWARD.
- **Рекомендуемая ОС:** **5.2.2 (Основной канал)** — проверена разработчиком на Viva KN-1913.
- **ОЗУ:** рекомендуется от 256 МБ.
- **Накопитель:** USB с EXT4 и установленным Entware; рекомендуется от 128 МиБ свободного места в `/opt` плюс запас под данные.
- **Подключение:** [доступ по SSH](docs/SSH.md); действующая VLESS-подписка только для VPN.

### Совместимость

| Платформа / ОЗУ | Модели |
| --- | --- |
| MIPS LE · 256–512 МБ | Viva KN-1912/1913, Giga KN-1011, Ultra KN-1810, Hopper KN-3810 |
| MIPS BE · 256 МБ | Giga SE KN-2410 (Hero DSL) |
| ARM64 · 512 МБ–1 ГБ | Ultra KN-1811/1812, Peak KN-2710, Hopper KN-3811/3812, Giga KN-1012/1013 |

Таблица содержит примеры моделей, список не исчерпывающий. Сборки проверены по архитектурам; совместимость зависит от прошивки и компонентов.

**Ограничения:** модели с 128 МБ ОЗУ (например, Extra KN-1713 и Viva KN-1910) требуют отдельной оценки нагрузки; 64 МБ — полный комплект не рекомендуется. Устройства без поддержки USB-накопителей и модели с ОС ниже 5.0 не подходят для стандартной установки полного комплекта.

[Таблица моделей, версии ОС и проверка перед установкой](docs/COMPATIBILITY.md)

<a name="установка-и-обновление"></a>

## Установка и обслуживание

- **[Установка](docs/BEGINNER.md)**
- [Обновление](docs/INSTALL-CURRENT.md)
- [Переустановка](docs/REINSTALL.md)
- [Удаление](docs/UNINSTALL.md)

<a name="что-даёт-vward"></a>

## Функционал

- **VWARD VPN** — VLESS (Xray), выбор страны и сервера, автоматическое переключение при отказе.
- **Маршрутизация** — штатные списки Keenetic, автоматический подбор доменов и IP-категории.
- **VWARD ADS** — DNS-блокировка рекламы и трекеров, DoH, профили смартфонов, телевизоров и умных устройств.

VWARD 1.x управляет только собственным VLESS-туннелем. Штатные VPN-туннели Keenetic (WireGuard, OpenVPN, SSTP и другие) сохраняются без изменений; программа проверяет возможные IPv4-конфликты. Использование и управление существующими туннелями запланировано в 2.x.

ADS блокирует рекламные и отслеживающие домены на уровне DNS; не фильтрует содержимое веб-страниц и не гарантирует удаление встроенной рекламы в видео. Управление через SSH.

## Основные команды

Нажмите на команду, чтобы открыть инструкцию: назначение, пример вывода и дальнейшие действия.

| Назначение | Команда |
| --- | --- |
| Версия | [`vward version`](docs/commands/version.md) |
| Состояние | [`vward status`](docs/commands/status.md) |
| Информация о роутере | [`vward info`](docs/commands/info.md) |
| Компоненты | [`vward components`](docs/commands/components.md) |
| Страны | [`vward countries`](docs/commands/countries.md) |
| Список серверов | [`vward servers DE`](docs/commands/servers.md) |
| Выбор сервера | [`vward server НОМЕР@РЕВИЗИЯ`](docs/commands/server.md) |
| Запуск VPN | [`vward start`](docs/commands/start.md) |
| Остановка VPN | [`vward stop`](docs/commands/stop.md) |
| Доменные списки | [`vward domains list`](docs/commands/domains-list.md) |
| IP-категории | [`vward ip status`](docs/commands/ip-status.md) |
| DNS-профили | [`vward ads profile list`](docs/commands/ads-profile-list.md) |
| Проверка ADS | [`vward ads test`](docs/commands/ads-test.md) |
| Справка | [`vward help`](docs/commands/help.md) |

Код страны выбирайте из [списка стран](docs/commands/countries.md), идентификатор сервера — из [актуального списка серверов](docs/commands/servers.md). VPN-команды доступны при установленном VPN, ADS-команды — при установленном ADS. Смена сервера или остановка VPN могут прервать соединения.

## Диагностика

- [Команды диагностики и журналы](docs/DIAGNOSTICS.md)
- [Все команды](docs/COMMANDS.md)

## Документация

[VPN и маршрутизация](docs/OPERATIONS.md) · [ADS и профили устройств](docs/ADS-PROFILES.md) · [История версий](CHANGELOG.md) · [Структура репозитория](docs/REPOSITORY-LAYOUT.md)

[Лицензия Apache-2.0](LICENSE) · [Сторонние компоненты](THIRD_PARTY_NOTICES.md) · [Безопасность](SECURITY.md)
