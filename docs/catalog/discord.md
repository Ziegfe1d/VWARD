# Discord

[← Каталог доменов и IP](README.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

**Расширенный набор: 22 доменов.** [Открыть текстовый список](lists/discord.txt). Снимок от 01.01.2027, проверена принадлежность выбранных записей к соответствующим исходным каталогам; не проверена работа всех адресов на физическом роутере. Отдельной автоматической IP-категории в VWARD 1.x.x нет.

## 1. Проверьте существующие списки

Перед выполнением прочитайте [подготовку в каталоге](README.md). Не создавайте второй список Discord, если он уже есть, и не добавляйте перекрывающиеся записи. Настройки чужих списков не переписывайте.

```sh
vward domains list
```

## 2. Добавление списка

**Веб-интерфейс:** [откройте готовый текст](lists/discord.txt), скопируйте все строки и воспользуйтесь [инструкцией вставки](IMPORT.md). Название: `Discord`. Маршрут пока не назначайте. После сохранения уточните фактический ID командой `vward domains list`.

**SSH:**

Создайте список и добавьте весь опубликованный набор. Выполняйте только для нового ID. Каждая команда добавления сохраняет конфигурацию Keenetic: не запускайте все сервисы подряд.

```sh
vward domains create Discord "Discord" none &&
vward domains add Discord dis.gd &&
vward domains add Discord discord-activities.com &&
vward domains add Discord discord.co &&
vward domains add Discord discord.com &&
vward domains add Discord discord.design &&
vward domains add Discord discord.dev &&
vward domains add Discord discord.gg &&
vward domains add Discord discord.gift &&
vward domains add Discord discord.gifts &&
vward domains add Discord discord.media &&
vward domains add Discord discord.new &&
vward domains add Discord discord.store &&
vward domains add Discord discord.tools &&
vward domains add Discord discordactivities.com &&
vward domains add Discord discordapp.com &&
vward domains add Discord discordapp.io &&
vward domains add Discord discordapp.net &&
vward domains add Discord discordcdn.com &&
vward domains add Discord discordmerch.com &&
vward domains add Discord discordpartygames.com &&
vward domains add Discord discordsays.com &&
vward domains add Discord discordstatus.com &&
vward domains show Discord
```

Ожидается `Создан: Discord`, сообщения о добавлении и список из 22 включений без назначения маршрута.

При ошибке блок прекращается; уже выполненные изменения могут остаться. Не повторяйте создание вслепую: сначала проверьте список и [незавершённые операции](../commands/pending.md).

## 3. Выберите маршрут (необязательно)

После проверки списка и отсутствия пересечений выберите маршрут. Для VPN проверьте состояние и [возможные конфликты](../DIAGNOSTICS.md); при HOLD ничего не меняйте. Показана команда для списка, созданного по SSH. Если создавали через веб-интерфейс, подставьте его фактический ID из `vward domains list`.

```sh
vward domains route Discord vpn
```

Для прямого подключения через провайдера вместо этого можно выбрать `isp`; если хотите сохранить только список, оставьте `none`. Затем проверьте `vward domains show Discord` (либо фактический ID) и работу приложений с домашнего устройства.

## 4. Пополнение

При подходящем уникальном списке с собственным VPN-маршрутом VWARD пополняет его из [поддерживаемых источников](SOURCES.md). Для обновления используйте [команды каталога](README.md). IP-адреса для этого сервиса отдельно не устанавливаются.
