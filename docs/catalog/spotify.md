# Spotify

[← Каталог доменов и IP](README.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

**Расширенный набор: 17 доменов.** [Открыть текстовый список](lists/spotify.txt). Снимок от 01.01.2027, проверена принадлежность выбранных записей к соответствующим исходным каталогам; не проверена работа всех адресов на физическом роутере. Отдельной автоматической IP-категории в VWARD 1.x.x нет.

## 1. Проверьте существующие списки

Перед выполнением прочитайте [подготовку в каталоге](README.md). Не создавайте второй список Spotify, если он уже есть, и не добавляйте перекрывающиеся записи. Настройки чужих списков не переписывайте.

```sh
vward domains list
```

## 2. Добавление списка

**Веб-интерфейс:** [откройте готовый текст](lists/spotify.txt), скопируйте все строки и воспользуйтесь [инструкцией вставки](IMPORT.md). Название: `Spotify`. Маршрут пока не назначайте. После сохранения уточните фактический ID командой `vward domains list`.

**SSH:**

Создайте список и добавьте весь опубликованный набор. Выполняйте только для нового ID. Каждая команда добавления сохраняет конфигурацию Keenetic: не запускайте все сервисы подряд.

```sh
vward domains create Spotify "Spotify" none &&
vward domains add Spotify byspotify.com &&
vward domains add Spotify lifeatspotify.com &&
vward domains add Spotify pscdn.co &&
vward domains add Spotify scdn.co &&
vward domains add Spotify spoti.fi &&
vward domains add Spotify spotify-everywhere.com &&
vward domains add Spotify spotify.com &&
vward domains add Spotify spotify.design &&
vward domains add Spotify spotify.link &&
vward domains add Spotify spotifycdn.com &&
vward domains add Spotify spotifycdn.net &&
vward domains add Spotify spotifycharts.com &&
vward domains add Spotify spotifycodes.com &&
vward domains add Spotify spotifyforbrands.com &&
vward domains add Spotify spotifyforvendors.com &&
vward domains add Spotify spotifyjobs.com &&
vward domains add Spotify tospotify.com &&
vward domains show Spotify
```

Ожидается `Создан: Spotify`, сообщения о добавлении и список из 17 включений без назначения маршрута.

При ошибке блок прекращается; уже выполненные изменения могут остаться. Не повторяйте создание вслепую: сначала проверьте список и [незавершённые операции](../commands/pending.md).

## 3. Выберите маршрут (необязательно)

После проверки списка и отсутствия пересечений выберите маршрут. Для VPN проверьте состояние и [возможные конфликты](../DIAGNOSTICS.md); при HOLD ничего не меняйте. Показана команда для списка, созданного по SSH. Если создавали через веб-интерфейс, подставьте его фактический ID из `vward domains list`.

```sh
vward domains route Spotify vpn
```

Для прямого подключения через провайдера вместо этого можно выбрать `isp`; если хотите сохранить только список, оставьте `none`. Затем проверьте `vward domains show Spotify` (либо фактический ID) и работу приложений с домашнего устройства.

## 4. Пополнение

При подходящем уникальном списке с собственным VPN-маршрутом VWARD пополняет его из [поддерживаемых источников](SOURCES.md). Для обновления используйте [команды каталога](README.md). IP-адреса для этого сервиса отдельно не устанавливаются.
