# Reddit

[← Каталог доменов и IP](README.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

**Расширенный набор: 12 доменов.** [Открыть текстовый список](lists/reddit.txt). Снимок от 01.01.2027, проверена принадлежность выбранных записей к соответствующим исходным каталогам; не проверена работа всех адресов на физическом роутере. Отдельной автоматической IP-категории в VWARD 1.x.x нет.

## 1. Проверьте существующие списки

Перед выполнением прочитайте [подготовку в каталоге](README.md). Не создавайте второй список Reddit, если он уже есть, и не добавляйте перекрывающиеся записи. Настройки чужих списков не переписывайте.

```sh
vward domains list
```

## 2. Добавление списка

**Веб-интерфейс:** [откройте готовый текст](lists/reddit.txt), скопируйте все строки и воспользуйтесь [инструкцией вставки](IMPORT.md). Название: `Reddit`. Маршрут пока не назначайте. После сохранения уточните фактический ID командой `vward domains list`.

**SSH:**

Создайте список и добавьте весь опубликованный набор. Выполняйте только для нового ID. Каждая команда добавления сохраняет конфигурацию Keenetic: не запускайте все сервисы подряд.

```sh
vward domains create Reddit "Reddit" none &&
vward domains add Reddit redd.it &&
vward domains add Reddit reddit.app.link &&
vward domains add Reddit reddit.com &&
vward domains add Reddit redditblog.com &&
vward domains add Reddit reddithelp.com &&
vward domains add Reddit redditinc.com &&
vward domains add Reddit redditmail.com &&
vward domains add Reddit redditmedia.com &&
vward domains add Reddit redditspace.com &&
vward domains add Reddit redditstatic.com &&
vward domains add Reddit redditstatus.com &&
vward domains add Reddit reddituploads.com &&
vward domains show Reddit
```

Ожидается `Создан: Reddit`, сообщения о добавлении и список из 12 включений без назначения маршрута.

При ошибке блок прекращается; уже выполненные изменения могут остаться. Не повторяйте создание вслепую: сначала проверьте список и [незавершённые операции](../commands/pending.md).

## 3. Выберите маршрут (необязательно)

После проверки списка и отсутствия пересечений выберите маршрут. Для VPN проверьте состояние и [возможные конфликты](../DIAGNOSTICS.md); при HOLD ничего не меняйте. Показана команда для списка, созданного по SSH. Если создавали через веб-интерфейс, подставьте его фактический ID из `vward domains list`.

```sh
vward domains route Reddit vpn
```

Для прямого подключения через провайдера вместо этого можно выбрать `isp`; если хотите сохранить только список, оставьте `none`. Затем проверьте `vward domains show Reddit` (либо фактический ID) и работу приложений с домашнего устройства.

## 4. Пополнение

При подходящем уникальном списке с собственным VPN-маршрутом VWARD пополняет его из [поддерживаемых источников](SOURCES.md). Для обновления используйте [команды каталога](README.md). IP-адреса для этого сервиса отдельно не устанавливаются.
