# Диагностика VWARD 1.x.x

[← VWARD](../README.md) · [Команды](COMMANDS.md) · [Установка и обновление](INSTALL-CURRENT.md)

Команды выполняются через [SSH](SSH.md). Начните с общей проверки, затем выполните раздел установленного компонента. Эти команды не изменяют настройки Keenetic.

[Журналы VWARD](LOGS.md) · [Проверка Entware](ENTWARE-CHECK.md)

## Общая проверка

```sh
vward version
vward info
vward components
vward status
```

## VPN и маршрутизация

```sh
vward tunnel check
vward domains list
vward domains pending
vward ip status
vward ip ipv6-check
```

`VPN=true` — результат проверки собственного VPN; фактический маршрут устройства нужно проверять отдельно. Для IPv6 результат HOLD не означает, что настройки изменены.

## DNS и блокировка рекламы

```sh
vward ads profile list
vward ads status
vward ads pending
vward ads test
```

`PASS=true` относится к проверенному набору DNS-имён, а не ко всей рекламе. При HOLD или незавершённой операции не освобождайте журнал вслепую.

## Журналы

[Просмотр журналов VWARD](LOGS.md).

