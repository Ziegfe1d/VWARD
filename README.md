# VWARD

![Stable 1.0.27](https://img.shields.io/badge/Stable-1.0.27-2D8A62?style=flat-square) ![Keenetic](https://img.shields.io/badge/Platform-Keenetic-1677B9?style=flat-square) ![Go](https://img.shields.io/badge/Go-00ADD8?style=flat-square&logo=go&logoColor=white) [![Apache 2.0](https://img.shields.io/badge/License-Apache%202.0-46637A?style=flat-square)](LICENSE)

**VPN и блокировка рекламы прямо на роутере.**

VWARD — приложение для роутеров Keenetic с Entware. Оно объединяет выбор VPN-серверов, управление маршрутизацией и DNS-блокировку рекламы в одном инструменте. Работает на роутере: правила применяются к устройствам домашней сети, для которых настроены соответствующие маршруты и DNS-профили.

[Установка](docs/BEGINNER.md) · [Обновление](docs/INSTALL-CURRENT.md) · [Основные команды](#основные-команды) · [Диагностика](docs/DIAGNOSTICS.md)

## Возможности

| Компонент | Возможности |
| --- | --- |
| **VWARD VPN** | Xray, выбор страны и сервера, автоматическое переключение при сбое. |
| **Маршрутизация** | Штатные доменные списки и IP-категории Keenetic, автоматический подбор доменов, отдельные маршруты через VPN или провайдера. |
| **VWARD ADS** | DNS-блокировка рекламы и трекеров, защищённый DNS (DoH), профили BASE, TV, MOBILE и IOT. |

**Модульная установка:** VPN, ADS или оба компонента. Управление через SSH.

## Требования

- Keenetic с поддержкой Entware, USB-накопитель EXT4 и доступ по SSH.
- Архитектура: MIPS LE soft-float, MIPS BE soft-float или ARM64.
- Для VPN — HTTPS VLESS-подписка. Для ADS подписка не требуется.

Проверенная модель: Keenetic Viva (KN-1913). Совместимость других моделей зависит от оборудования, прошивки и набора компонентов.

## Установка и обновление

| Действие | Инструкция |
| --- | --- |
| Первая установка | [Подготовка роутера, Entware и установка](docs/BEGINNER.md) |
| Установка / обновление | [Команда для 1.0.27](docs/INSTALL-CURRENT.md) |
| Переустановка | [Восстановление предыдущих настроек](docs/INSTALL-CURRENT.md#переустановка) |
| Удаление | [Удаление компонентов](docs/COMMANDS.md#удаление-и-восстановление) |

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
