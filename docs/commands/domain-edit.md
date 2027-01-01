# Примеры ручных изменений

[← Все команды](../COMMANDS.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

Ниже — команды с изменением штатной конфигурации только для **нового демонстрационного списка** `VWARD_Example`, с зарезервированными тестовыми доменами `.invalid`. Сначала убедитесь через [`list`](domains-list.md), что такого ID ещё нет. Команды выполняйте по одной, не копируйте весь раздел сразу. Не используйте рабочие ID, пока не проверили принадлежность и ссылки. При последующем переносе между примерами запись должна существовать в исходном списке: после примеров edit/remove добавьте её снова.

Создать без маршрута:

```sh
vward domains create VWARD_Example "Пример" none
```

Добавить и проверить запись:

```sh
vward domains add VWARD_Example site.example.invalid
vward domains show VWARD_Example
```

**Изменить отображаемое имя (ID прежний):**

```sh
vward domains rename VWARD_Example "Новый пример"
```

**Замена включённой записи:**

```sh
vward domains edit VWARD_Example site.example.invalid new.example.invalid
```

**Удаление конкретной включённой записи:**

```sh
vward domains remove VWARD_Example new.example.invalid
```

**Добавление исключения:**

```sh
vward domains exclude VWARD_Example ads.example.invalid
```

**Снятие исключения:**

```sh
vward domains unexclude VWARD_Example ads.example.invalid
```

**Назначить созданный VWARD VPN:**

```sh
vward domains route VWARD_Example vpn
```

**Назначить ISP:**

```sh
vward domains route VWARD_Example isp
```

**Снять глобальную привязку:**

```sh
vward domains route VWARD_Example none
```

`none` не гарантирует удаление чужой policy-specific привязки; изменение/удаление общего маршрута может быть заблокировано. Подключать боевой список к VPN стоит только после подтверждения работоспособности туннеля.

Перенос между двумя списками: сначала проверьте, что второй демонстрационный ID свободен и в исходном `VWARD_Example` есть `site.example.invalid`. Создайте второй список без маршрута:

```sh
vward domains create VWARD_Example_2 "Пример 2" none
```

Затем перенесите запись:

```sh
vward domains move VWARD_Example VWARD_Example_2 site.example.invalid
vward domains show VWARD_Example_2
```

Перенос сначала подтверждает наличие записи в назначении. Для рабочего случая подставляйте точные ID и запись из `show`. Второй демонстрационный список можно впоследствии удалить отдельной командой `vward domains delete VWARD_Example_2`, если он не используется.

Отдельные операции удаления (только для специально созданного демонстрационного списка, в отсутствие сторонних ссылок):

```sh
vward domains clear VWARD_Example
```

`clear` очищает включения/исключения, но оставляет объект и маршрут. Чтобы удалить весь этот демонстрационный список, выполните только после повторного `show`:

```sh
vward domains delete VWARD_Example
```

`delete` удаляет объект и его глобальную привязку при выполнении проверок. Не применяйте эти команды к чужим/системным спискам вслепую.

Ручное обновление доменных категорий из источников, одна ограниченная партия при соблюдении условий:

```sh
vward domains sync
```
