# Telegram

[← Каталог доменов и IP](README.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

**Расширенный набор: 18 доменов.** [Открыть текстовый список](lists/telegram.txt). Снимок от 01.01.2027, проверена принадлежность выбранных записей к соответствующим исходным каталогам; не проверена работа всех адресов на физическом роутере. Поддерживается автоматическое обновление IPv4-категории.

## 1. Проверьте существующие списки

Перед выполнением прочитайте [подготовку в каталоге](README.md). Не создавайте второй список Telegram, если он уже есть, и не добавляйте перекрывающиеся записи. Настройки чужих списков не переписывайте.

```sh
vward domains list
```

## 2. Добавление списка

**Веб-интерфейс:** [откройте готовый текст](lists/telegram.txt), скопируйте все строки и воспользуйтесь [инструкцией вставки](IMPORT.md). Название: `Telegram`. Маршрут пока не назначайте. После сохранения уточните фактический ID командой `vward domains list`.

**SSH:**

Создайте список и добавьте весь опубликованный набор. Выполняйте только для нового ID. Каждая команда добавления сохраняет конфигурацию Keenetic: не запускайте все сервисы подряд.

```sh
vward domains create Telegram "Telegram" none &&
vward domains add Telegram cdn-telegram.org &&
vward domains add Telegram comments.app &&
vward domains add Telegram contest.com &&
vward domains add Telegram fragment.com &&
vward domains add Telegram graph.org &&
vward domains add Telegram quiz.directory &&
vward domains add Telegram stel.com &&
vward domains add Telegram t.me &&
vward domains add Telegram tdesktop.com &&
vward domains add Telegram telegra.ph &&
vward domains add Telegram telegram-cdn.org &&
vward domains add Telegram telegram.dog &&
vward domains add Telegram telegram.me &&
vward domains add Telegram telegram.org &&
vward domains add Telegram telegram.space &&
vward domains add Telegram telesco.pe &&
vward domains add Telegram tg.dev &&
vward domains add Telegram tx.me &&
vward domains show Telegram
```

Ожидается `Создан: Telegram`, сообщения о добавлении и список из 18 включений без назначения маршрута.

При ошибке блок прекращается; уже выполненные изменения могут остаться. Не повторяйте создание вслепую: сначала проверьте список и [незавершённые операции](../commands/pending.md).

## 3. Выберите маршрут (необязательно)

После проверки списка и отсутствия пересечений выберите маршрут. Для VPN проверьте состояние и [возможные конфликты](../DIAGNOSTICS.md); при HOLD ничего не меняйте. Показана команда для списка, созданного по SSH. Если создавали через веб-интерфейс, подставьте его фактический ID из `vward domains list`.

```sh
vward domains route Telegram vpn
```

Для прямого подключения через провайдера вместо этого можно выбрать `isp`; если хотите сохранить только список, оставьте `none`. Затем проверьте `vward domains show Telegram` (либо фактический ID) и работу приложений с домашнего устройства.

## 4. Пополнение

При подходящем уникальном списке с собственным VPN-маршрутом VWARD пополняет его из [поддерживаемых источников](SOURCES.md). Для обновления используйте [команды каталога](README.md). IPv4-категория обновляется штатно при подтверждённых условиях; не устанавливайте IP из непроверенных списков.
