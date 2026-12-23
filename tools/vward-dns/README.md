# vward-dns для выбранных DNS-зон через VPN

Пилот использует Go-библиотеку AdGuard dnsproxy и слушает UDP и TCP на LAN-адресе роутера из профиля VWARD, порт 65153. На Viva Keenetic отклонил привязку к `127.0.0.1`. Пилот принимает запросы с LAN-адреса самого роутера и с `127.0.0.1` только для выбранных зон YouTube и Instagram. DNS к `8.8.8.8` и `1.1.1.1` уходит через сокеты, привязанные к Linux-интерфейсу VPN. При отказе обоих серверов модуль возвращает ошибку DNS. Keenetic остаётся перед ним на порту 53, чтобы видеть ответы для доменных маршрутов.

Пилот оставляет DNS по умолчанию, Smart DNS и фильтры Keenetic под текущим управлением. Для постоянного режима используется тот же список из восьми зон и тот же резолвер.

## Пакет

CI собирает `vward-dns` для MIPS little-endian, MIPS big-endian, ARM64 и AMD64. Для Keenetic Viva KN-1913 предназначена папка `vward-dns-mipsle`. Сверь `SHA256SUMS` из сборки того же коммита и помести программу и `pilot.sh` рядом. Временный пилот запускается отдельно от установки VWARD.

## Совместимость с прежними DNS-зонами

В fix.40 новые записи `ip name-server ... DOMAIN` для ручного или
автоматического пилота **не создаются, не восстанавливаются и не снимаются**.
Это не новая глобальная фильтрация или доказательство маршрута клиента. Пока
единый DNS-путь не принят, существующие ручные и автоматические журналы и
работающий слушатель сохраняются. Установка бинарника новой версии не является
основанием останавливать прежний работающий процесс.

| Команда | Поведение текущей версии |
| --- | --- |
| `serve`, `probe` | Локальная диагностика запасного порта, без изменения DNS Keenetic. |
| `plan` | Чтение существующих привязок и рабочего файла DNS; без изменения. |
| `trial`, `media-enable` | Запрещены (`legacy_dns_migration_required`), даже на чистой установке. |
| `media-reconcile` | Если неизменный сохранённый scope действительно присутствует в running и live, поддерживает существующий слушатель или запускает отсутствующий. Неполные, чужие и исчезнувшие привязки оставляет без изменений. |
| `media-disable`, `auto-suspend` | При наличии старого журнала не подтверждают отключение; не удаляют строки, не останавливают слушатель. |
| `auto-sync` | Проверяет только уже сохранённую область старого слушателя; новые цели автоподбора не создают DNS-профили. |
| `media-status`, `auto-status` | Отдельно показывают подтверждённую прежнюю пересылку, ожидание VPN, неподтверждённое состояние и ожидание миграции. |
| `faults` | Чтение диагностической истории в памяти резолвера. |

Результат `legacy_dns_preserved` подтверждает только прохождение DNS-запроса
через имеющуюся локальную цепочку, счётчик пересылки и правильную идентификацию
процесса и интерфейса. Он не подтверждает выход клиентских TCP/UDP-пакетов.
Если запрос перестал доходить или ответ пришёл только из кэша после сбоя,
проверенный статус снимается, но старые правила и слушатель не уничтожаются.
Проверка нового физического подключения остаётся после обновления.

Единственное исключение для записи — явная команда `restore` для старого
прерванного *временного* теста с владельческим журналом `pending`, без
постоянной ручной или автоматической ownership. Восстановление возможно только
для полного прежнего ненулевого набора из 16 правил и независимо
подтверждённого сохранённого снимка flash. Сначала старые записи подтверждаются
в running и live, только затем снимаются точные записи того временного пилота.
Пустой baseline, незавершённое чтение startup, конфликт или неподтверждённое
восстановление требуют отдельного решения; журнал не удаляется. Никаких новых
trial, автоматических rollback/repair DNS строк или сохранения конфигурации
Keenetic этой командой.

### Переход обновлятора

Старый установленный обновлятор выполнял `auto-suspend` до замены файлов,
что удаляло активные автоматические DNS-строки. Для миграции необходим
обновлятор новой версии, который эту команду не выполняет. В ходе установки
он проверяет подписанный кандидат (SHA-256 файла контроллера и точный маркер
`VWARD_LEGACY_DNS_PRESERVE_V1`), сохранность обоих legacy ownership-образов и
отсутствие прерванного временного теста. Только затем может продолжить установку
с сохранением DNS-строк, PID и журнала. Неопределённый кандидат, частичный
ownership или внешний откат без принятого кандидата удерживаются до отдельного
решения. Замена бинарника проверена в изолированном стенде с продолжающим
работать старым процессом; rollback на код прежнего контроллера возвращает его
прежнее поведение и требует отдельной миграционной дисциплины. Новая версия
контроллера сама не может предотвратить вызов старого updater до своей установки.

Исторические результаты временного пилота на Viva (Instagram, YouTube, включая
перемотку и повторное подключение VPN) были получены до новой политики.
30.11.2026 владелец подтвердил открытие Instagram и YouTube на шести минутных
замерах с последующим подтверждённым откатом. Они не засчитываются как
приёмка миграции, глобального DNS или текущего пакета.

### Движок доменной фильтрации в `vward-dns`

Тот же код правил, который проверялся в отдельном пакете #218, входит в
штатные бинарники `vward-dns`: MIPS LE, MIPS BE, ARM64 и AMD64. Движок
использует собственные доменные правила VWARD
(`allow|block exact|suffix домен`), в том числе проверку достижимой цепочки
CNAME. Исключения имеют приоритет. Блокированный запрос не передаётся DNS-
серверу; блокировка CNAME не отдаёт клиенту полученные адреса. Блокировка
не считается отказом туннеля. Законные запросы остаются ограничены текущими
интерфейсом, списком зон и допустимым отправителем штатного слушателя.

`filter-capability` сообщает только о наличии кода. `filter-check` проверяет
явно заданный `-filter-rules` и не открывает слушатель. У `serve` тот же
аргумент является явным опциональным входом для локальной приёмки
существующей ограниченной ветки. Он принимает абсолютный путь к
обычному файлу 0600 владельца процесса в каталоге 0700, отвергает
неоднозначный формат и не подбирает другой файл. Само присутствие файла
не включает фильтр. Штатный скрипт запуска, пакет обновления и CGI
не включают этот аргумент; API `action=ads-data&view=resolver` отличает
`not_admitted` от отсутствующего движка, не запускает DNS и не считает
наличие бинарника клиентской фильтрацией.

Это перенос движка в существующий процесс, а не новый демон, новый формат
обновления или подмена установленной цепочки. Штатный резолвер пока
обслуживает лишь уже выбранные VPN-зоны. Проверка фильтра на обычном DNS и
DoH в Linux не включает фильтрацию всех режимов на Keenetic. До проверки
единого пути клиента, допуска для штатного переноса, отключения и возврата
правила устройств, DNS по умолчанию и ранее установленные привязки не
меняются. `dnsproxy` 0.76.2 распространяется на Apache-2.0; `urlfilter`
не входит в зависимости. Правила совместимы между обеими программами
VWARD, но не заявлена полная поддержка синтаксиса иных движков.

### Проверяемый DoH-план в штатном резолвере

`vward-dns prepare-service-plan` и `doh-plan-check` используют тот же
приватный каталог, который сохраняет Панель. Они не подключают DNS,
не меняют маршруты и не считают готовый план применённым. Проверка
без плана возвращает ноль привязок; сохранённое назначение проверяется
по ревизии и байтам каталога. Граница уже разрешённых DNS-зон не
расширяется. У каждого домена только выбранный DoH-сервер.

У явного локального `serve` обе опции `-service-plan` и
`-service-catalog` задаются вместе. В этой уже ограниченной VPN-ветке
HTTPS разрешён только сокету привязанного туннеля, с TLS-проверкой
имени, без системного DNS для bootstrap и без запасного открытого
DNS. Фильтр остаётся в этом же процессе и проверяет запрос до
выбора upstream и CNAME до выдачи ответа. Отказ выбранного DoH
возвращает SERVFAIL для его доменов, не переводит их на другой
DoH или на обычный DNS. Остальные домены сохраняют прежний DNS.
Вручную переданный файл плана не считается подтверждением маршрута
клиента или применённой настройкой Панели; новые ревизии требуют
нового проверенного плана. Штатный scoped-процесс также может читать
сохранённые Панелью назначения напрямую: `serve -service-intents FILE
-service-inventory FILE -service-catalog FILE -tunnel DEVICE -scope FILE`.
В таком режиме файл `-service-plan` не принимается. Инвентарь должен быть
владельческим, не изменяемым посторонними; все домены каждого выбранного
сервиса должны входить в подтверждённый scope без пересечений с другими
сервисами. Bootstrap адреса выбранных серверов получает DNS уже
привязанного туннеля, TLS имени сохраняется; после bootstrap все три файла
читаются повторно, изменение отменяет создание клиента. Это не расширяет
разрешённый scope, не подключает родной DNS/маршруты и не разрешает
самостоятельный переход на этот режим. Штатный контроллер может добавить
эти опции только после независимого допуска полного клиентского пути.
`doh-scope-health` с теми же входами и `-service ID` проверяет A/AAAA
непосредственно на назначенном endpoint и выдаёт измерение с точным
отпечатком плана, временем и идентификатором сервиса (без адреса URL).
Это не подтверждение клиентского маршрута. Split-health также проверяет
выбранный DoH напрямую, без подмены его обычным DNS.

Штатный auto-pilot запускает новый scoped-процесс с путями сохранённых
назначений и `-service-approval-dir`: сначала он обслуживает обычный DNS
этой уже ограниченной VPN-области. `doh-pilot-selection` без сетевого
доступа проверяет полное вхождение выбранных сервисов и точные байты
каталогов. Только после проверки уже действующих собственных DNS-строк,
маршрутов и снимка автоподбора supervisor записывает краткоживущий допуск,
привязанный к PID/start time. Резолвер проверяет выбранные TLS upstream,
не делает запросов к заблокированным именам при проверке и атомарно
переключает свой upstream-план; при отказе оставляет предыдущий. Снятие
всех назначений через подтверждённое пустое сохранённое состояние
восстанавливает обычный DNS в этой же VPN-области. После перезапуска
уже применявшего DoH процесса в пределах текущей загрузки обычный DNS
запрещён до нового допуска. Отсутствие доверенной области, неизвестный
или частично совпавший сервис не разрешают переключение. При смене
самого пути каталога до нового штатного запуска сохраняется прежний план.
Новые DNS-строки и новые маршруты эта операция не создаёт; до допуска
полного native пути статистика состояния Панели не выдаёт внутренний
upstream-план за фактический маршрут клиента.

Если выбран режим VPN, внутри уже подтверждённой auto VPN-области
допускается ограниченный DNS fallback: три разнесённые ошибки TLS/DNS
выбранного endpoint, затем только один ранее проверенный обычный DNS
с тем же привязанным туннельным интерфейсом. Режим Авто допускает это
только когда непосредственно до выбора был проверен именно этот
обычный DNS сервиса; источник из предыдущего DoH/fallback или после
непроверенного перезапуска не принимается. Провайдер и Ожидание не
подменяются VPN. Три разнесённые свежие A/AAAA+TLS проверки с пригодным
ответом возвращают первоначальный выбранный DoH. DNS NODATA/NXDOMAIN
сами по себе не считаются аппаратным отказом или восстановлением сервиса.
Отдельная квитанция привязана к процессу, отпечатку назначения,
точному scope и текущему индексу point-to-point интерфейса (90 с);
просрочка или замена прекращает ordinary fallback. Проверка маршрута
supervisor использует существующий бюджет чтения конфигурации и
подтверждённое перенаправление DNS. На каждый fallback-сокет повторно
проверяется идентичность туннеля, обычный системный DNS и другой DoH
не используются. `doh-fallback-status -approval-dir DIR -service-intents FILE -service-catalog FILE -service-inventory FILE` показывает
только подтверждённое внутреннее DNS-состояние, не клиентский путь.
GET `doh-intent` передаёт эту свежую квитанцию трём существующим
представлениям панели; ни один запрос панели не запускает DNS/TLS-проверку.
При просрочке, изменении назначения, неподтверждённом режиме или перезапуске
не выдаётся положительный статус. Возврат отображается после трёх проверок.
Первичные правила маршрутизации, native DNS profiles и явная VPN
политика при этом не меняются. Переключение маршрута на WAN или VPN
вне этой области всё ещё требует независимой нативной транзакции.

Положения «Авто», «VPN», «Провайдер», «Ожидание» для переключения
маршрута требуют отдельно подтверждённого текущего выхода и
принадлежности защищённого scope. Правильный TLS/DNS-ответ или
доступный WAN их не подменяют. До допуска запрос выбранного сервиса
при сбое остаётся без переключения. У штатных бинарников нет
тестового API активации. Только сборка с прежним тегом Linux-приёмки
понимает `lab-start` и `lab-service`; в ней CGI может вызывать
тот же исполняемый файл `vward-dns`, без второго резолвера.
Это не активация обычного DNS на Keenetic.

### Изолированный план DoH для отдельных сервисов

У отдельного стендового vward-dns-filter есть операция prepare-service-plan:
она читает принадлежащий оператору закрытый каталог адресов и закрытый
запрос к текущей ревизии (выбор id сервера, домены сервисов и явно заданные
bootstrap IP). Результат создаётся как новый приватный JSON, без перезаписи
предыдущего плана. Это не запись выбранного маршрута в Keenetic.

Стендовый запуск может принять вместе service-plan и service-catalog. При
открытии плана он повторно проверяет ревизию, SHA-256 исходных байтов
каталога и адреса отобранных серверов. При конфликте, повторяющемся ключе
JSON, перекрывающихся сервисах или изменившемся каталоге процесс отказывает
до запуска прослушивания. Действующий изолированный фильтр остаётся на
loopback и не меняет DNS обычных доменов; отказ одного скопированного DoH
не перекидывает его домены другому серверу. Проверка не подтверждает
путь пакетов клиентов Keenetic и не включает маршрутизацию.

Для включения на устройстве остаются отдельные условия: привязать
согласованный контроллер к доказанному владельцу маршрутов, подтвердить
клиентский scope и путь IPv4/IPv6, откат, кэшированные соединения и общий
readback панелей. Ни закрытый план, ни его хеш не заменяют эти доказательства.

### Транзакционный стенд #226

Отдельная Linux-сборка с тегом `vward_doh_lab` запускает тот же локальный
фильтр с двумя loopback-входами TCP/UDP. Команда `lab-start` принимает
каталог и inventory (где перечислены сервисы, все домены и фиксированные
адреса локальных TLS-фикстур); режим не принимает внешние bootstrap-адреса
и порт 53. Команда `lab-service` выдаёт состояние через Unix-сокет из
принадлежащей оператору директории 0700. Управление доступно только той же
учётной записи, что и фильтр.

CGI `doh-service` использует общую авторизацию, защиту HTTP POST и барьер
обновления. В стандартной сборке он не меняет ничего и отвечает
`native_admission_required`. В стенде панель отправляет только ID сервиса,
сохранённого сервера, режим и актуальный CAS-токен. Массовое назначение
требует отдельного подтверждения, проверяет DNS-ответы каждого сервиса
и сохраняет весь комплект одним поколением. Неуспешная подготовка оставляет
предыдущее рабочее поколение. Успешный ответ повторно проверяется GET;
DNS, Сервисы и Доменные списки отображают один источник. При потере
доказательства панель не показывает старый ответ как применённый.

Четыре положения — «Авто», «VPN», «Провайдер», «Ожидание». Назначение
DNS и выбор положения сохраняются вместе, но этот стенд не выдаёт DNS-ответ
за право менять маршрут: при потерянном DoH остаётся SERVFAIL без перехода
на другой DNS. Реальный переход возможен лишь с проверенным владельцем,
клиентским scope, фактическим выходом обеих IP-семей, контролем кэша,
происхождением прежнего маршрута для «Авто» и защищённым откатом.
Ничего не записывается в Keenetic, а лабораторная сборка не входит в пакет.

### Допуск временной привязки фильтра #222

Успешный exit NDMC, строка интерфейса и разделитель не доказывают полноту
running и startup. Пока на KN-1913 не подтверждены независимые границы обоих
наблюдений, штатная пробная привязка отвечает
`native DNS running/startup framing is unverified` до запросов к роутеру или
записи. Если уже осталась запись восстановления, она не стирается. Локальная
TCP/UDP-фильтрация работает отдельно от этой проверки; во время сбоя одного
DoH она не переводит блокируемые имена на обычный или другой DNS.

Проверки прохода и возврата на синтетических состояниях, включая повторное
открытие журнала отдельным процессом, не доказывают питание, хранилище или
пересылку физического Viva. Исходники и стендовый компонент не меняют политику
обычной установки. На устройстве сначала требуется отдельная приёмка
полноты источников и подтверждённый обратимый scope, а затем UDP/TCP
клиентская проверка и восстановление. Не считать строку совпадения или ACK
разрешением настройки.

### Opt-in direct IPv4 scoped listener metrics

`serve` accepts `-direct-client-inventory ABSOLUTE_PRIVATE_FILE` only with
explicit scoped filter rules (or a pinned filter generation) and a private
metrics directory. This is an operator-admitted direct LAN path, not a way to
automatically redirect clients from the built-in resolver. The bounded JSON file
(owned regular 0600 in an owned 0700 directory) specifies `interface`, `expires`
(Unix seconds, no more than 24 hours away), up to 64 `clients` with stable opaque
`id`, `address`, `mac`, and a `relays` exclusion array. The operator must certify
that those bindings describe direct clients on a trusted local segment, not
forwarding servers or a NAT. Nothing creates that inventory from DNS names,
ECS, or unverified DHCP labels. The inventory is read back against its starting
hash; changed or expired bindings are not silently reused. The listener remains
scope-limited and refuses unknown addresses. A TCP transport peer is counted
against an ID only if the currently observed matching interface and ARP entry
corroborate the declared binding. UDP, missing L2 proof and the stock local
forwarder contribute only to unknown counters. This is transport/binding
attribution on a trusted LAN, not cryptographic device authentication.

Private loopback receipt reports contain opaque IDs and counts only; no raw
addresses, MACs, query names or device labels. Neither the old local-forwarder
counter schema nor the default stock pilot activates the direct mode.

Native documentation for KN-1913 distinguishes [direct DHCP DNS addresses from
router upstreams](https://support.keenetic.com/skipper/kn-1913/en/19399-ways-to-add-custom-dns-servers.html).
[Nonstandard DNS port configuration](https://support.keenetic.com/skipper/kn-1913/en/19726-setting-a-non-standard-port-for-a-dns-server.html)
changes the forwarding upstream, not clients' DHCP DNS port;
[resolution profiles](https://support.keenetic.com/skipper/kn-1913/en/37168-creating-a-dns-profile-without-filtering.html)
can choose upstreams for assigned clients. None of these documents establishes
original-client metadata in the shared forwarder, a safe replacement of the
occupied TCP/UDP :53, or preservation of service FQDN policy through a recursive
loopback frontend. No DHCP change, listener displacement, or redirect is
introduced; global all-mode interception and native direct admission remain
separate unresolved requirements.

### Explicit general DNS datapath (unattached by default)

The `serve-global` entry in the same binary is different from the existing
scoped pilot: a single private listener (default `127.0.0.1:65155`, no wildcard)
handles arbitrary allowed DNS names over UDP and TCP. It accepts a numeric
public DNS endpoint via `-ordinary ADDRESS:PORT -ordinary-interface DEVICE`,
requires a fresh actual DNS exchange on the bound ordinary path, and never
returns unrestricted queries to a local native forwarding resolver (which
could create a loop). It does not discover or change WAN or DHCP settings.
Explicit `-vpn-tunnel` + privately owned `-vpn-scope` provide a separate
scope-based DNS path; selected `-service-plan`/`-service-catalog` with an explicit
`-doh-egress ordinary|vpn` take precedence for those service names. There is
no alternate ordinary fallback for VPN or DoH failure. Outbound egress checks
require a local up interface, with stable index and explicit interface-bound
sockets; this first ordinary backend requires a non-point-to-point interface.

The controller must provide `-route-policy ABSOLUTE_PRIVATE_JSON` with a
complete explicit topology configuration. Schema 1 fields are `expires` (Unix
seconds, ≤24 hours away), `ordinary`, `ordinary_interface`, `vpn_tunnel`,
`vpn_scope_sha256`, `service_plan_sha256`, `service_catalog_sha256`, and
`doh_egress`. Unused optional values must be exactly `none`, not omitted; files
in active paths must match their hashes. The manifest is trusted configuration,
not proof that firmware applies it. Its and each referenced route file's
starting owned-file identity are compared at a one-second maximum cadence;
changed/expired topology latches fail-closed, and cannot fall back to ordinary
until a controlled replacement. The explicit `none` values may only be supplied
by a controller that has independently verified absence of protected paths.

Exactly one policy choice is mandatory: `-filter-store` + `-filter-generation`
(the currently authorized generation), an owned explicit `-filter-rules`, or
`-filter-disabled`. `-filter-stats-dir` is mandatory and must be private tmpfs.
An explicit on/off update of a store consent is picked up by a bounded local one-second supervisor without restarting the resolver or modifying its route dispatch. Corrupt or unconfirmed new generations retain the last admitted filter. No blocked QNAME reaches an upstream, irrespective of route; CNAME answers are
also filtered. `filter-report` exposes a `global_listener` local observation
with exact `generation`; `global-proof -stats-dir DIR -generation SHA256`
checks the stable process receipt at the fixed loopback endpoint. Neither is
native profile admission or evidence every client now uses VWARD. No native
DNS profile, DHCP, firewall rules or occupied listener port is changed by this
entry. Activation and recovery of a client-facing native profile, retaining
normal FQDN routing and local hostname handling, require separately verified
native configuration and a client-path proof.

#### Stock opt-in for an existing owner-managed profile

The optional operator command is `front-opt-in SEGMENT PROFILE CONFIRM_OWNER_PROFILE`.
It accepts only an existing separately owner-configured native profile observed
by the installed core; it never creates, assigns, modifies or removes profiles.
The ordinary provider DNS endpoint and native/system interface are obtained from
actual bounded duplicate `show ip name-server` and RCI system-name observations.
The protected scope is the complete global FQDN inventory from matching running,
flash and running observations. The first implementation admits one or two independently verified DHCP
default IPv4 endpoints on the same actual WAN interface, one exclusive `OpkgTunN auto reject` target (or explicitly
observed no target), ≤64 suffix-deduplicated zones, no excludes, custom policy,
extra DNS bindings or native DoH overrides, and verified IPv4-only local/egress
interfaces. More complex or unverified configurations are held without mutation.
The owner profile must use only the optional `127.0.0.1:65155`; a second profile
or segment using that endpoint/assignment is held. None of these observations
proves that a LAN client actually used the profile.

The local private opt-in selection is sufficient for the existing runtime
supervisor to launch `serve-front` in the same VWARD DNS binary. No hand-written
route manifest is required for this path. One process owns the optional endpoint;
there is no new init service. A full initial observation and bound DNS proof are
required before listening. The foreground reobserves every five minutes and
renews a bounded twelve-minute lease on unchanged verified topology; a verified
new topology is swapped atomically after in-flight requests. Changed saved DoH
intent or relevant catalog identity is detected on the one-second local ticker;
only complete selected service scopes can be admitted to their actual ordinary
or single VPN egress. A previously active DoH assignment that disappears without
an explicit empty intent is held even after restart. A failed/incomplete fresh
native read or ambiguous replacement enters an explicit local HOLD (no ordinary
fallback for uncertain protected names); the supervisor retries, without
restarting the tunnel. A completely failed reobservation may interrupt DNS for
an operator-assigned profile; the native profile is deliberately not detached,
and HOLD is exposed by `front-status`. Ads-off changes only the filter, not the
route lease. No background scan runs without the local opt-in selection.

`front-status` reports only local readiness or HOLD. Ordinary and protected
service traffic, local hostname resolution and real native forwarding require
separate device-path acceptance. This strict opt-in implementation does not
activate on installations with no matching existing native profile and never
claims all-client coverage from configuration readback.

The optional foreground listener is not activated on the zero-profile Viva
baseline: occupied port 53 and domain-specific 65153/65154 forwards cannot
carry arbitrary LAN DNS queries. No additional port interception or native
configuration edits are performed. The updater publishes its request barrier
before checking the foreground listener lock. An active listener permits only
unchanged files and cosmetic/version updates; incompatible package, manual
rollback and recovery are deferred without stopping this DNS process or
changing the owner profile. No seamless handoff of the bound socket is claimed.

Stock `serve-front`: если до назначения выбранного DoH уже был действующий
обычный DNS того же сервиса на неизменном подтверждённом native scope,
локальный front измеряет A/AAAA именно этого сервиса. Для «Авто», или
явно выбранного уже действующего пути («Провайдер»/«VPN»), три разнесённые
ошибки выбранного DoH и пригодный ordinary DNS разрешают короткую квитанцию
резервирования только внутри того же выхода. Для каждого включения/продления
повторно читается подтверждённый native plan и сравнивается точный снимок
конфигурации и сохранённый выбор. При трёх разнесённых положительных
TLS/DNS проверках того же DoH возвращается выбранный сервер. «Ожидание»,
явный иной выход, новая конфигурация, запуск без подтверждённой истории
и неподтверждённое ordinary имя не создают резервный путь. Временная
квитанция не переживает процесс или потерю наблюдения. Это только DNS
переход в уже допущенном native scope; не доказательство клиентского
маршрута и не изменение нативных настроек или профилей.

Front `front-doh-status` читает только приватную временную квитанцию
штатного процесса. Она привязана к владельцу профиля, точному отпечатку
сохранённого выбора, конфигурации, экземпляру процесса, имени и индексу
интерфейса; срок наблюдения до 45 секунд, native readback до 60 секунд.
GET `doh-intent` не делает сетевых проверок; если одновременно есть
две актуальные квитанции от front и пилота, состояние не подтверждается.
Три существующих представления панели показывают только DNS режим,
не меняя состояние обычного маршрута.
