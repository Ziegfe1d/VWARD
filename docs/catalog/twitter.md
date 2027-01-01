# X / Twitter

[← Каталог доменов и IP](README.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

**Расширенный набор: 17 доменов.** [Открыть текстовый список](lists/twitter.txt). Снимок от 01.01.2027, проверена принадлежность выбранных записей к соответствующим исходным каталогам; не проверена работа всех адресов на физическом роутере. Поддерживается автоматическое обновление IPv4-категории.

## 1. Проверьте существующие списки

Перед выполнением прочитайте [подготовку в каталоге](README.md). Не создавайте второй список X-Twitter, если он уже есть, и не добавляйте перекрывающиеся записи. Настройки чужих списков не переписывайте.

```sh
vward domains list
```

## 2. Добавление списка

**Веб-интерфейс:** [откройте готовый текст](lists/twitter.txt), скопируйте все строки и воспользуйтесь [инструкцией вставки](IMPORT.md). Название: `X-Twitter`. Маршрут пока не назначайте. После сохранения уточните фактический ID командой `vward domains list`.

**SSH:**

Создайте список и добавьте весь опубликованный набор. Выполняйте только для нового ID. Каждая команда добавления сохраняет конфигурацию Keenetic: не запускайте все сервисы подряд.

```sh
vward domains create X_Twitter "X-Twitter" none &&
vward domains add X_Twitter cms-twdigitalassets.com &&
vward domains add X_Twitter periscope.tv &&
vward domains add X_Twitter pscp.tv &&
vward domains add X_Twitter t.co &&
vward domains add X_Twitter tweetdeck.com &&
vward domains add X_Twitter twimg.com &&
vward domains add X_Twitter twitpic.com &&
vward domains add X_Twitter twitter.com &&
vward domains add X_Twitter twitter.jp &&
vward domains add X_Twitter twittercommunity.com &&
vward domains add X_Twitter twitterflightschool.com &&
vward domains add X_Twitter twitterinc.com &&
vward domains add X_Twitter twitteroauth.com &&
vward domains add X_Twitter twtrdns.net &&
vward domains add X_Twitter twttr.com &&
vward domains add X_Twitter twttr.net &&
vward domains add X_Twitter x.com &&
vward domains show X_Twitter
```

Ожидается `Создан: X_Twitter`, сообщения о добавлении и список из 17 включений без назначения маршрута.

При ошибке блок прекращается; уже выполненные изменения могут остаться. Не повторяйте создание вслепую: сначала проверьте список и [незавершённые операции](../commands/pending.md).

## 3. Выберите маршрут (необязательно)

После проверки списка и отсутствия пересечений выберите маршрут. Для VPN проверьте состояние и [возможные конфликты](../DIAGNOSTICS.md); при HOLD ничего не меняйте. Показана команда для списка, созданного по SSH. Если создавали через веб-интерфейс, подставьте его фактический ID из `vward domains list`.

```sh
vward domains route X_Twitter vpn
```

Для прямого подключения через провайдера вместо этого можно выбрать `isp`; если хотите сохранить только список, оставьте `none`. Затем проверьте `vward domains show X_Twitter` (либо фактический ID) и работу приложений с домашнего устройства.

## 4. Пополнение

При подходящем уникальном списке с собственным VPN-маршрутом VWARD пополняет его из [поддерживаемых источников](SOURCES.md). Для обновления используйте [команды каталога](README.md). IPv4-категория обновляется штатно при подтверждённых условиях; не устанавливайте IP из непроверенных списков.
