# `vward help`

[← Основные команды](../../README.md#основные-команды) · [Справочник](../COMMANDS.md) · [Диагностика](../DIAGNOSTICS.md) · [Подключение по SSH](../BEGINNER.md#6-подключитесь-по-ssh)

**Назначение:** Посмотреть встроенную справку установленной версии: какие группы команд доступны и с чего начать.

## Команда в SSH

```sh
vward help
```

## Пример вывода

```text
VWARD 1.0.27: setup | components | info | start | stop | status | countries | country FI | servers [FI] | server НОМЕР@РЕВИЗИЯ | next | ...
```

## Что делать дальше

- Если надо узнать состояние — откройте [vward status](status.md).
- Если требуется выбрать VPN-сервер — начните с [vward countries](countries.md) и [vward servers](servers.md).
- Если установлен ADS — смотрите [профили](ads-profile-list.md) и [DNS-тест](ads-test.md).
- Подробный синтаксис и предупреждения доступны в [справочнике](../COMMANDS.md). Не вводите все команды из строки справки подряд; выберите нужную.
