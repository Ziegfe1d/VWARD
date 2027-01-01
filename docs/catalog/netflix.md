# Netflix

[← Каталог доменов и IP](README.md) · [Подключение по SSH](../SSH.md) · [Диагностика](../DIAGNOSTICS.md)

**Расширенный набор: 23 доменов.** [Открыть текстовый список](lists/netflix.txt). Снимок от 01.01.2027, проверена принадлежность выбранных записей к соответствующим исходным каталогам; не проверена работа всех адресов на физическом роутере. Поддерживается автоматическое обновление IPv4-категории.

## 1. Проверьте существующие списки

Перед выполнением прочитайте [подготовку в каталоге](README.md). Не создавайте второй список Netflix, если он уже есть, и не добавляйте перекрывающиеся записи. Настройки чужих списков не переписывайте.

```sh
vward domains list
```

## 2. Добавление списка

**Веб-интерфейс:** [откройте готовый текст](lists/netflix.txt), скопируйте все строки и воспользуйтесь [инструкцией вставки](IMPORT.md). Название: `Netflix`. Маршрут пока не назначайте. После сохранения уточните фактический ID командой `vward domains list`.

**SSH:**

Создайте список и добавьте весь опубликованный набор. Выполняйте только для нового ID. Каждая команда добавления сохраняет конфигурацию Keenetic: не запускайте все сервисы подряд.

```sh
vward domains create Netflix "Netflix" none &&
vward domains add Netflix fast.com &&
vward domains add Netflix netflix.ca &&
vward domains add Netflix netflix.com &&
vward domains add Netflix netflix.net &&
vward domains add Netflix netflixdnstest0.com &&
vward domains add Netflix netflixdnstest1.com &&
vward domains add Netflix netflixdnstest10.com &&
vward domains add Netflix netflixdnstest2.com &&
vward domains add Netflix netflixdnstest3.com &&
vward domains add Netflix netflixdnstest4.com &&
vward domains add Netflix netflixdnstest5.com &&
vward domains add Netflix netflixdnstest6.com &&
vward domains add Netflix netflixdnstest7.com &&
vward domains add Netflix netflixdnstest8.com &&
vward domains add Netflix netflixdnstest9.com &&
vward domains add Netflix netflixinvestor.com &&
vward domains add Netflix netflixtechblog.com &&
vward domains add Netflix nflxext.com &&
vward domains add Netflix nflximg.com &&
vward domains add Netflix nflximg.net &&
vward domains add Netflix nflxsearch.net &&
vward domains add Netflix nflxso.net &&
vward domains add Netflix nflxvideo.net &&
vward domains show Netflix
```

Ожидается `Создан: Netflix`, сообщения о добавлении и список из 23 включений без назначения маршрута.

При ошибке блок прекращается; уже выполненные изменения могут остаться. Не повторяйте создание вслепую: сначала проверьте список и [незавершённые операции](../commands/pending.md).

## 3. Выберите маршрут (необязательно)

После проверки списка и отсутствия пересечений выберите маршрут. Для VPN проверьте состояние и [возможные конфликты](../DIAGNOSTICS.md); при HOLD ничего не меняйте. Показана команда для списка, созданного по SSH. Если создавали через веб-интерфейс, подставьте его фактический ID из `vward domains list`.

```sh
vward domains route Netflix vpn
```

Для прямого подключения через провайдера вместо этого можно выбрать `isp`; если хотите сохранить только список, оставьте `none`. Затем проверьте `vward domains show Netflix` (либо фактический ID) и работу приложений с домашнего устройства.

## 4. Пополнение

При подходящем уникальном списке с собственным VPN-маршрутом VWARD пополняет его из [поддерживаемых источников](SOURCES.md). Для обновления используйте [команды каталога](README.md). IPv4-категория обновляется штатно при подтверждённых условиях; не устанавливайте IP из непроверенных списков.
