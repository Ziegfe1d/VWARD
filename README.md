![VWARD — VPN, маршрутизация и DNS-фильтрация для Keenetic](docs/assets/vward-banner.svg)

![Stable 1.0.27](https://img.shields.io/badge/Stable-1.0.27-2D8A62?style=flat-square) ![Keenetic](https://img.shields.io/badge/Platform-Keenetic-1677B9?style=flat-square) ![Go](https://img.shields.io/badge/Go-00ADD8?style=flat-square&logo=go&logoColor=white) [![Apache 2.0](https://img.shields.io/badge/License-Apache%202.0-46637A?style=flat-square)](LICENSE)

**Ваша сеть. Ваши правила.**

VWARD объединяет VPN, управление маршрутизацией и DNS-блокировку рекламы на роутерах Keenetic с Entware. Выбирайте, какие сервисы идут через VPN, а какие напрямую, и настройте DNS-профили для устройств домашней сети.

[Требования](#требования) · [Установка](#установка-и-обновление) · [Возможности](#что-даёт-vward) · [Команды](#основные-команды) · [Диагностика](docs/DIAGNOSTICS.md)

## Требования

- Keenetic с поддержкой Entware, USB-накопитель EXT4 и доступ по SSH.
- Архитектура: MIPS LE soft-float, MIPS BE soft-float или ARM64.
- Для VPN — HTTPS VLESS-подписка. Для ADS подписка не требуется.

### Подходит ли мой роутер?

**KeeneticOS / NDMS 5.x (проверено 5.2.2) · рекомендуется от 256 МБ ОЗУ · Entware на USB EXT4.**

| Модель | Статус VWARD 1.0.27 |
| --- | --- |
| Viva **KN-1913** (256 МБ, OS 5.2.2) | 🟢 Проверено на роутере |
| Viva KN-1912, Hopper KN-3810, Giga KN-1011, Ultra KN-1810, Giga SE KN-2410 | 🟡 Есть Entware; требуется проверка VWARD |
| Ultra KN-1811, Peak KN-2710, Hopper KN-3811/3812, Giga KN-1012/1013, Ultra KN/NC-1812 | 🟡 Есть ARM64-пакет; требуется проверка VWARD |
| Extra KN-1713 (128 МБ) | 🟠 Ограниченные ресурсы; пока не рекомендуем полный комплект |
| Start KN-1110, Lite KN-1310, 4G KN-1210/1211/1213, Extra KN-1714 | 🔴 Не подходит стандартная установка на USB |

**[Проверить свою модель и версию ОС →](docs/COMPATIBILITY.md)**

Штатная DNS-маршрутизация доступна с OS 5.0. Работа VWARD на остальных версиях 5.x и других моделях пока не подтверждена; ориентир для установки — проверенная 5.2.2.

## Установка и обновление

**[Установить VWARD →](docs/BEGINNER.md)**

| Действие | Инструкция |
| --- | --- |
| Первая установка | [Подготовка роутера, Entware и установка](docs/BEGINNER.md) |
| Установка / обновление | [Команда для 1.0.27](docs/INSTALL-CURRENT.md) |
| Переустановка | [Восстановление предыдущих настроек](docs/INSTALL-CURRENT.md#переустановка) |
| Удаление | [Удаление компонентов](docs/COMMANDS.md#удаление-и-восстановление) |

## Что даёт VWARD

| Компонент | Что вы получаете |
| --- | --- |
| **VWARD VPN** | VPN через Xray, выбор страны и сервера, автоматическое переключение при отказе. |
| **Маршрутизация** | Управление трафиком по штатным спискам Keenetic, автоматический подбор доменов и IP-категории. |
| **VWARD ADS** | DNS-блокировка рекламы и известных трекеров, защищённый DNS (DoH), отдельные профили для смартфонов, телевизоров и умных устройств. |

**Установите то, что нужно именно вашей сети:** VPN, ADS или оба компонента. Управление через SSH.

## Основные команды

| Назначение | Команда |
| --- | --- |
| Версия | `vward version` |
| Состояние | `vward status` |
| Информация о роутере | `vward info` |
| Компоненты | `vward components` |
| Страны | `vward countries` |
| Серверы Германии | `vward servers DE` |
| Выбор сервера | `vward server НОМЕР@РЕВИЗИЯ` |
| Запуск / остановка VPN | `vward start` / `vward stop` |
| Доменные списки | `vward domains list` |
| IP-категории | `vward ip status` |
| DNS-профили | `vward ads profile list` |
| Проверка ADS | `vward ads test` |
| Справка | `vward help` |

Код страны и идентификатор сервера выбирайте из вывода программы. VPN-команды доступны при установленном VPN, ADS-команды — при установленном ADS. Смена сервера или остановка VPN могут прервать соединения.

## Диагностика

- [Команды диагностики и журналы](docs/DIAGNOSTICS.md)
- [Все команды](docs/COMMANDS.md)

## Документация

[VPN и маршрутизация](docs/OPERATIONS.md) · [ADS и профили устройств](docs/ADS-PROFILES.md) · [История версий](CHANGELOG.md) · [Структура репозитория](docs/REPOSITORY-LAYOUT.md)

[Лицензия Apache-2.0](LICENSE) · [Сторонние компоненты](THIRD_PARTY_NOTICES.md) · [Безопасность](SECURITY.md)
