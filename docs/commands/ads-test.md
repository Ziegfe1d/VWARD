# `vward ads test`

[← Основные команды](../../README.md#основные-команды) · [Справочник](../COMMANDS.md) · [Диагностика](../DIAGNOSTICS.md) · [Подключение по SSH](../BEGINNER.md#6-подключитесь-по-ssh)

**Назначение:** Проверить, разрешает ли локальная DNS-служба ожидаемые обычные имена и блокирует ли тестовые рекламные домены. Требуется включённый ADS.

## Команда в SSH

```sh
vward ads test
```

## Пример вывода

```text
BASE www.youtube.com. expected_block=false PASS=true
BASE yandex.ru. expected_block=false PASS=true
BASE googleads.g.doubleclick.net. expected_block=true PASS=true
```

## Что делать дальше

- `expected_block=false` — имя должно разрешаться; `expected_block=true` — должно блокироваться.
- `PASS=true` — получен ожидаемый результат для этой конкретной пробы. Для успеха все активные пробы должны пройти.
- `PASS=false`, ошибка или HOLD — не удаляйте профили и не запускайте повторную миграцию. Проверьте [профили](ads-profile-list.md), [незавершённые изменения и журналы](../DIAGNOSTICS.md).
- Даже при всех `PASS=true` проверьте [назначения DNS-профилей](../COMMANDS.md#профиль-устройства) и работу приложений на устройствах. Тест не подтверждает удаление всей рекламы, включая встроенную в видео.
