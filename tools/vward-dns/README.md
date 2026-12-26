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
работающий слушатель сохраняются. Замена файлов обновлятором сама по себе
не останавливает прежний процесс. После обновления сверка может один раз
заменить именно опубликованный процесс 39.31, у которого нет поддержки
выбранного DoH и поколений фильтрации, только после проверки полного
владельческого scope, текущих маршрутов, реальных TCP/UDP-сокетов и
кандидата на отдельном loopback-порту. Новые DNS-строки при этом не пишутся.

| Команда | Поведение текущей версии |
| --- | --- |
| `serve`, `probe` | Локальная диагностика запасного порта, без изменения DNS Keenetic. |
| `plan` | Чтение существующих привязок и рабочего файла DNS; без изменения. |
| `trial`, `media-enable` | Запрещены (`legacy_dns_migration_required`), даже на чистой установке. |
| `media-reconcile` | Если неизменный сохранённый scope действительно присутствует в running и live, поддерживает существующий слушатель или запускает отсутствующий; точный старый 39.31 может заменить транзакционно. Неполные, чужие и исчезнувшие привязки оставляет без изменений. |
| `media-disable`, `auto-suspend` | При наличии старого журнала не подтверждают отключение; не удаляют строки, не останавливают слушатель. |
| `auto-sync` | Проверяет только уже сохранённую область старого слушателя; новые цели автоподбора не создают DNS-профили. |
| `media-status`, `auto-status` | Отдельно показывают подтверждённую прежнюю пересылку, ожидание VPN, неподтверждённое состояние, намеренное ожидание DoH, преднамеренно заблокированный проверочный домен и ожидание миграции. |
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


### Транзакционная замена процесса 39.31

Сначала новая версия проверяется на отдельном локальном порту 65157/65158
с тем же scope и выбранным поколением фильтрации. При DoH проверяется
сохранённый план; при выбранном для всех назначений режиме «Ожидание»
допускается проверенный приостановленный слушатель без отправки запросов
в обычный DNS. Секреты и временный порт не попадают в конфигурацию Keenetic.
Процесс 39.31 должен по SHA-256 совпадать с опубликованным бинарником,
и соответствовать PID, времени старта и владельцу всех двух протоколов
на порту. Для следующего поколения также допускаются ровно четыре SHA-256
DNS-компонента из подписанного fix.40.1. Для обычного режима off/off
проверяются точные аргументы и пустые dynamic auto guard/ack. Для активного
выбранного DoH проверяются принадлежащие тому же PID/start capability,
полный digest сохранённого плана, restart guard и applied ACK, а для
фильтрации — аутентифицированный ответ с точным generation, полученный
от старого проверенного inode. Кандидат на временном порту получает
отдельный PID-bound approval, начинает с HOLD и подтверждает все выбранные
DoH endpoints через штатную проверку TLS/DNS; VPN fallback ему не разрешён.
Одного обычного DNS-ответа или WAIT недостаточно, чтобы остановить ранее
активный выбранный процесс. Неизвестные/противоречивые подтверждения,
действующий VPN DNS fallback или недоступный выбранный endpoint удерживают
старый слушатель без ложной готовности или отключения политики.
Сохраняется частная проверенная копия его исполняемого файла
и журнал транзакции (scope, два SHA и хеши политики). Кандидат по умолчанию
слушает эксклюзивно, не использует SO_REUSEPORT для этого scope.

Если подготовка или подтверждение старого процесса не удаётся, существующий
слушатель не останавливается. Если новый процесс не запустился или потерян
ответ проверки после остановки старого, возврат к точной старой копии возможен
только при подтверждённом обычном режиме без активного или выбранного
DoH/фильтра. Проверяется реальный запрос через прежний native path. Никакого
отката файлов обновления, непроверенного PID или переключения DNS профиля.
При уже выбранной специальной политике старый процесс не запускается заново.
После прерванной замены или перезагрузки возобновляется сверка журнала;
при выбранном DoH запуск приостановлен до свежего подтверждения.

Если до завершения замены установлен следующий подписанный бинарник,
точный прежний журнал (scope, SHA резерва, те же digest политики), PID и
эксклюзивный порт старого резолвера должны быть повторно подтверждены.
Только после этого журнал может быть перепривязан к SHA нового файла;
резерв, сохранённый план и задержка повторной попытки сохраняются.
При потере питания для точного резерва fix.40.1 допустимо продолжение той
же политики, если ни PID-записей, ни слушателей больше нет. Произвольный
живой SHA предыдущего кандидата, повреждённый журнал или новая/неизвестная
политика требуют HOLD; неподтверждённый процесс не останавливается.
Перепривязка не меняет ни одной штатной DNS-строки. Потерянный applied ACK
активного процесса может быть восстановлен только по новому PID-bound
approval, свежей проверке всех выбранных endpoints, текущим digest и
restart guard; сам выбор не заменяется и обычный DNS не используется.

Отдельные наблюдения `waiting_doh` и `policy_blocked` не означают рабочую
пересылку. Первое подтверждается только аутентифицированным ответом
собственного приостановленного процесса и неизменной политикой «Ожидание».
Второе требует аутентифицированного наблюдения правила фильтра, NXDOMAIN
через штатный порт 53 и увеличения счётчика блокировок именно этого
слушателя. Повторный неизменный WAIT использует краткую (до 5 минут)
привязку к тому же PID, актуальному scope/журналу и выбранной политике;
не создаёт новый слушатель и не переписывает данные на накопителе.
Изменение политики, маршрутов, хранения или процесса требует повторной
проверки. `legacy_dns_handover_completed` подтверждает завершение замены
и проверенную прежнюю пересылку, а не произвольный выход трафика клиента.

### Переход обновлятора

Старый установленный обновлятор выполнял `auto-suspend` до замены файлов,
что удаляло активные автоматические DNS-строки. Для миграции необходим
обновлятор новой версии, который эту команду не выполняет. В ходе установки
он проверяет подписанный кандидат (SHA-256 файла контроллера и точный маркер
`VWARD_LEGACY_DNS_PRESERVE_V1`), сохранность обоих legacy ownership-образов и
отсутствие прерванного временного теста. Только затем может продолжить установку
с сохранением DNS-строк, PID и журнала. Описанная выше отдельная сверка
не запускается, пока обновлятор удерживает свой запрет на изменения.
Проверка обновлятора full отдельно регистрирует наблюдаемое состояние
media-generation и auto-generation: файл установлен, поколение процесса
текущее/прежнее/не подтверждено и пересылка активна/не подтверждена.
Установка файлов не удостоверяет сетевую доступность. Ранее неработающий
upstream не является поводом для отката всего пакета; обычный супервизор
продолжает безопасную сверку после завершения установки. Две области запускаются
последовательно с чередующимся первым приоритетом; временный отказ общей
блокировки виден как deferred=route_change_busy, а не как новая проверка
доступности. Отдельная scheduler-only блокировка сохраняет последовательность
при перезапуске супервизора; дочерний worker не начинает второй scope после
потери подтверждённого родителя.
Неопределённый кандидат, частичный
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

Для обычного резолвера две ограниченные попытки UDP и резервная TCP-попытка
используют один и тот же привязанный к туннелю dialer и общий срок 2,5 секунды
на upstream. Ошибка привязки, неподтверждённый или явный отрицательный ответ DNS
не разрешают обход политики через другой интерфейс. Базовый check-path
использует тот же транспорт, но подтверждает только ответ example.com;
доступность произвольных сайтов и HTTPS он не удостоверяет.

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

### Stock filter / ordinary LAN entry: acceptance boundary

The local stock front re-checks previously confirmed filter consent on startup
and refresh. It can reload **only the digest selected by that consent**, from
the validated current/previous pair; a newly staged list alone changes nothing.
An already running good policy survives an unsuccessful update. If no approved
image can be loaded, the already opted-in listener returns SERVFAIL without
sending the query to WAN, VPN or selected DoH. It does not report these errors
as blocked ads. On confirmed off normal routing resumes. A private, fsynced
on/off receipt in the VWARD owner-selection directory distinguishes loss of the
filter store from never having enrolled; it does not identify a device or allow a
network write. Removing both independent records (or losing them before first
enrollment) is not recoverable evidence. Restore the verified local settings,
not an arbitrary previous pack. No second daemon, DNS profile, per-site rule,
port-53 listener, or DHCP/RA setting is created.

**Choice of entry on KN-1913.** Keenetic's [KN-1913 DNS
documentation](https://support.keenetic.com/skipper/kn-1913/en/19399-ways-to-add-custom-dns-servers.html)
distinguishes a client using the router's DNS proxy from a client assigned
another DNS address by DHCP. Neither a DNS answer nor the router's inventory
alone establishes which client sent a request received by VWARD. [KeeneticOS
5.2 release notes](https://support.keenetic.com/skipper/kn-1913/en/47326-latest-main-release.html)
describe additional native facilities but do not establish original-client
metadata on 5.1.10. No dependency on these newer features.

| Option | What can be proven now | What must change / be proven before admission |
|---|---|---|
| Keep Keenetic :53, forward to VWARD | Existing owner-selected, exclusive, compatible general ingress may send requests to local 65155. VWARD sees the router, so those counts belong to **unknown**. | Need documented, authenticated per-query native original-client handoff; none demonstrated. Inventory, DNS ID, EDNS field or timing is not source proof. No per-device profiles/listeners or per-site native DNS rows are proposed. Mixed existing resolver entries are not silently removed. |
| Direct clients to one VWARD listener on the same router | On an exact local listen address, a verified TCP peer with an owner-approved, live inventory/ARP binding can have an opaque device counter. UDP additionally needs an actual socket bound to that inventory's interface before receiving traffic. The loopback/socket and inventory fixtures verify this predicate. Unbound UDP and relays remain unknown. | Viva's observed IPv4/IPv6 TCP/UDP :53 listeners are wildcard. A second LAN IP alone is insufficient. The documented `opkg dns-override` transfers native port ownership; it has not been proven to preserve the independent native DNS fallback after flash loss or the local-name/FQDN path. The current dnsproxy listener does not expose a supported ingress-interface binding before start. No direct production cutover is performed. IPv6 requires its own trusted source mapping and RDNSS/DHCPv6 proof. |

**Direct ownership gate on KN-1913 (5.1.10).** See the model-specific
[CLI reference, sections 3.144 and 3.188.10](https://storage.googleapis.com/docs.help.keenetic.com/cli/5.1/ru/cli_manual_kn-1913_ru.pdf)
for `opkg dns-override` / `no opkg dns-override` and saving configuration.
An orderly stop/restart can return the shared socket to a native owner in the
isolated laboratory. A temporary guard in RAM cannot survive both power loss
and missing storage if another config writer saved the override. Firmware-owned,
independent DNS recovery with storage absent remains unproven; see the prior
install/roadmap safety contract. Known local names (including `home.arpa` and private IPv4/IPv6 reverse
lookup) are not sent to public DNS; the candidate returns REFUSED until an
independent, nonrecursive native resolver endpoint is established. Exact native
FQDN A/AAAA/TTL synchronization must also be demonstrated. A health reply alone
is not an acceptance criterion for general DNS ownership. A trusted source-IP
mapping is a LAN observation, not cryptographic device authentication; it
cannot distinguish a malicious same-LAN sender impersonating an authorized IP.
Do not enable manufacturer-specific rules or attribute unknown devices from an
unbound socket, an EDNS claim or a router-forwarded request. There is no new
resolver process, native profile or activation command here.

**Before enabling general entry:** start with observations, not a cutover. From
two existing clients on the intended segment, compare a small batch of previously
uncached controlled names over ordinary UDP/TCP (A/AAAA) against an isolated
upstream/receipt. Check that UDP/TCP, IPv4/IPv6 transport, local host names,
cache hits and failures, WAN, protected service and selected DoH take their
expected paths without fallback to unfiltered WAN. Require an independent
readback of which DNS addresses each client actually uses and a trusted source
binding for each attributed query. Do not collect browsing history; aggregate
only counters. A unique query or concurrent timing can demonstrate arrival, not
identity. A/AAAA over IPv4 does not prove IPv6 transport. Private DNS,
application DoH/DoT, clients with their own resolver or VPN and responses
already served by a client or firmware cache are outside the listener's
measurement. Do not imply that they were filtered.

For a future change to advertised DNS, first validate a listener and route/local
name compatibility, preserve the original DNS/DHCPv6/RA settings, and stage
a single, explicit segment change with independent running/saved/client
readback and a verified revert plan. During DHCP lease/RA lifetime overlap,
keep the former entry working; do not promote an ISP resolver as automatic
fallback when it would bypass the requested policy. If the post-check fails,
restore exactly the previous values and renew/verify client leases before
stopping the candidate listener; do not touch an unrelated VPN tunnel. A
failed trial is **not** a verified general ingress.

The panel reports measurements for the responding listener, since process
startup. Block counts represent DNS decisions, not ad impressions. A routing
hold refuses data but does not hide the private local counters. Pending,
unavailable, explicitly off and a live filter are distinct. On the observed
5.1.10 Viva, all four port-53 transports were already occupied; no VWARD client
front/profile bindings were observed. Ordinary LAN-wide DNS and per-device
attribution remain unproven, not zero and not an active product capability.

**One-shot direct-ingress preview** (not started by the supervisor): the binary
provides `front-direct-preview`. With no flags it reports only counts of
wildcard/specific port-53 socket rows across UDP/TCP v4/v6. With both
`-interface` and `-address` naming an *already assigned* private candidate, it
also checks whether it appears uniquely on the selected up, non-loopback
interface. It only reads up to 512 KiB per Linux socket table and the local
interface inventory. Missing/truncated/unsupported data is HOLD, not a free
port. A wildcard indicates possible overlap (per-device binds and IPV6_V6ONLY
cannot be established here). Even a clean observation does not authorize a bind,
an address, DHCP, IPv6 or any cutover: every result has `can_apply=false`.
No raw addresses, domains, packet captures, peer identities or config are
returned, and no new listener, timer or API endpoint is introduced.

The first useful observation from the actual Viva is just **wildcard vs.
specific** for those four transports; aggregate counts already showed each is
used. No diagnostics repeat the full route/config dump. If overlap is reported,
do not propose the same-router secondary IP as operational. If none is seen,
it is still necessary to verify the candidate's actual native/local-name path:
success of DNS resolution via the right upstream is not evidence that Keenetic
learned the returned addresses and TTLs for its FQDN data-plane routes. A
client connecting to the advertised address may bypass that learning entirely.
No invented native API or user setting substitutes for the missing evidence.

The optional, explicitly admitted `serve-global` direct LAN listener supports
`-native-local`. It forwards standard local-only names and private reverse
lookups to the unchanged firmware resolver at `127.0.0.1:53` only after both
port-53 listener inodes (including overlapping IPv6 sockets) are observed in
the same root-owned firmware `ndnproxy` process. The direct-client gate must
admit the request; native/loopback re-entry is refused to prevent recursion.
Admitted queries pass the existing filter before and after the native lookup;
client-supplied EDNS options are not relayed. Loss of native ownership returns
SERVFAIL for local names without any public/DoH/VPN fallback. This does not
change stock DNS or automatically connect either listener. Native firmware
behavior for local names remains subject to its own configuration.

`front-direct-preview` also reports aggregate `native_local_owned` and
`redirect_observation` diagnostics: TPROXY target and set match observed loaded
for each address family, or not observed/unavailable. These are not assertions
of capability, a successful packet path, or automatic recovery. NAT mappings
may survive expiration of a set match via conntrack; no NAT rule or kernel
module is installed by this diagnostic. The non-NAT packet path, kernel lease
expiry and native FQDN learning remain unverified. No public lookup is
forwarded to stock DNS under the proposed local-only path.

For the same optional direct listener, `-address6` with
`-direct-client-inventory6` adds IPv6 on the same admitted LAN interface to
the same dnsproxy instance and shared metrics. The IPv6 address must already
be assigned on an up non-point-to-point interface with a /64 prefix, not
link-local; a separate per-family inventory is required. Opaque IDs across
both families must refer to the same explicit MAC, and each individual
address needs its own current independent ARP or NDP observation. Matching
one IPv4 address does not identify any IPv6 address. UDP attribution uses
actual received kernel packet-info IFINDEX and destination, or a separately
verified interface-bound socket; missing/truncated/conflicting metadata is
unknown. The pinned dnsproxy v0.76.2 Apache-2.0 source is locally included
with a narrow metadata-only hook; see `third_party/dnsproxy/VWARD_SOURCE.md`.
No change to the original UDP dispatch or resolver is intended. This is
explicit direct listener support, not automatic native port-53 interception.

The dedicated alternate-address acceptance fixture uses two actual local clients
and UDP/TCP over IPv4 with A and AAAA responses. Local names and PTR stay local.
The **simulated** native mirror validates returned address/expiry and the intended
exit before a simulated cutover; missing mirror, expired TTL, wrong exit,
missing v6 evidence, native refusal and post-cutover loss retain/restore the
original model state. This does not test IPv6 transport on Keenetic or implement
a firmware configuration writer.

### Single-scope native/VWARD DNS comparison (manual diagnostic only)

The `front-native-owner` command distinguishes observed stock ndnproxy port-53
socket ownership from the configured port numbers. The `front-lan-preview`
command is a separately admitted diagnostic, not an installer or an automatic
migration. It requires the already assigned private LAN address and segment,
one explicitly selected public name, query type (`A` or `AAAA`), and transport
(`udp` or `tcp`), with `CONFIRM_DNS_QUERY SINGLE_SCOPE`. No existing service,
profile, DNS binding or route is changed by the command. A stock DNS request may
itself populate the native cache/FQDN runtime state, and may entail native
recursion or retry; this is not a read-only configuration observation.

The program independently observes the complete native DNS/routing scope and
current intent before sending the selected name. Unknown/ambiguous native rows,
protected routes, selected DoH intent, broken filter consent, local/private
names and unexpected alias/address answers hold the comparison. The candidate
uses the existing VWARD request handler on a local-only ephemeral socket. It
admits at most one matching query on the observed WAN interface and does not
perform a broad health probe, another domain lookup or a hidden retry/fallback.
The comparison of two public address sets is merely an observation, not proof
that the stock FQDN learner has installed the routes before client delivery.
The operation returns no authority to activate an upstream or remove old rows.
No peer identity is inferred from router-forwarded DNS.

The isolated CI network tests use an explicit stock resolver and FQDN learner
model with real Linux TCP/UDP/DNS sockets and routing; they are not an execution
of proprietary Keenetic firmware. Required production handoff, TTL ordering,
independent DNS recovery with storage absent and exact per-device attribution
remain separate unverified requirements. The existing production front, direct
listener and per-service DoH/route/list/filter configurations remain unchanged.
No automatic activation or extra background polling is introduced.

Local comparison is distinct from native forwarding. The initial isolated
Linux experiment found that a listener bound to `lo` at a LAN interface's
address rejected an ordinary sender using that local address. The optional
manual preview instead binds the selected LAN interface and attaches and
locks a classic socket BPF filter before bind, accepting only actual kernel
skb ingress on loopback. A privileged Linux veth experiment confirmed normal
local TCP/UDP delivery, rejection of external traffic and rejection of both
LAN-source and loopback-source forged UDP frames delivered to the unguarded
baseline. UDP route-derived pktinfo still reports the LAN index, so positive
admission requires that exact index and destination plus actual locked socket
binding; TCP requires verified local/peer sockets and inherited filter lock.
Unsupported/missing evidence fails closed. The self-test sender is unbound,
models native-like local sending only, and proves no Keenetic firmware path.

### Explicit stock ingress role (ordinary-only admission)

The internal LAN ingress role filters on the independently admitted original
client before sending an allowed DNS question to the native resolver. It
also evaluates the native answer/CNAME under the same device policy. Native
cache hits therefore do not bypass the selected device filter. The relay
role never calls back into ingress; a local request arriving at ingress is
refused except for the private metrics protocol, which has a dedicated
loopback-only stats endpoint in the explicit runtime. Ingress counts each
accepted query once; relay counts must not be added to them. Caller ECS,
cookies and other EDNS options are stripped; DNSSEC DO/CD are preserved for
public names. If the admitted path or device policy changes during a
query, no old answer is released.

The operator-only `serve-global -native-ingress SEGMENT` mode (in addition
to the existing exact LAN inventory and route-policy flags, explicit
`-direct-lan-all`, approved filter generation or explicit disabled mode)
can instantiate that runtime on the alternate LAN port. It is intentionally
not a default or a panel switch: it admits only an independently observed
profileless IPv4 ordinary-only native plan, no VPN scope, no selected or
unreadable DoH intent, no foreign DNS profile/name-server and a current
firmware-owned port 53. Port advertisement and router writes are absent.
The native observation is renewed on the existing front cadence; a change,
read failure, missing files or expiration holds/stops the explicit role.
There is no implication of automatic coverage of clients that still use
ordinary port 53. This mode does not change or replace any existing scoped
DNS runtime.

The same ingress and relay implementations can run across a controlled
stock-like cache in the local wire fixture, including scoped VPN and
ordinary requests. General production admission still requires a positively
verified native relay/profile and cache contract (including selected DoH
and FQDN learning before client delivery), independent IPv4/IPv6 packet
delivery to the ingress with safe expiry/failure recovery, and a real
inventory producer. The ordinary-only explicit mode does not relax those
conditions or assert them for the installed firmware. In particular, a
NAT redirect with an expiring ipset match does not revoke already existing
conntrack translations.

All private device-counter DNS responses explicitly set TC rather than
send an oversized 512-byte UDP response; the existing authenticated local
report then retries the same TCP endpoint. This also fixes the previous
failure to report a full 64-device meter on the existing direct listener.

### Durable approved IPv4 device registry

The existing direct inventory schema remains an immutable exact address
snapshot (including legacy paired IPv4/IPv6 mode). An explicitly enrolled
version-2 **IPv4 all-LAN** owner registry instead pins the approved identity
mapping, native segment, interface, local address and prefix. It does not
contain the temporary DHCP addresses or their expiry. The filter-device-
profile scope digest therefore survives address renewal and runtime
restart for the same approved MAC and UID. A different registry, scope or
UID→MAC mapping cannot inherit the old profile by this mechanism.

The operator enrollment command accepts a private JSON object from standard
input and creates/extends the existing private store's `DIRECT-REGISTRY`
file, for example (fictional entries):

```json
{"schema":2,"segment":"Bridge0","interface":"br0","address":"192.168.9.1","prefix":"192.168.9.0/24","identities":[{"id":11,"mac":"02:00:00:00:00:11"}],"relays":[]}
```

`filter-direct-registry-enroll -dir PRIVATE_OWNED_DIR -expected none -confirm CONFIRM_APPROVED_DEVICES`
is initial explicit enrollment. Append-only enrollment uses the exact
previous registry digest instead of `none`; existing IDs and MACs cannot
be removed/reassigned or moved to another scope. Every newly approved
identity must have a unique registered+active native hotspot row and
matching current ARP entry on the independently verified private segment
in two observations. Unknown or absent approval is never inferred from an
ARP row/OUI. Creation/update is exclusive CAS with fsync and independent
readback; the receipt reports only the digest and count. A change to
approved registry membership changes its digest intentionally: active
legacy consumers hold on changed files and new profile scope requires
explicit approval. Legitimate DHCP renewal does not rewrite it.

Use this owner registry path with the existing explicit
`-direct-client-inventory ABSOLUTE_PRIVATE_FILE -direct-lan-all` mode.
Native RCI requests are fixed numeric loopback only, bounded per request
and limited to a private segment/system-name read and the native hotspot
registered/active MAC/IP inventory. Runtime refreshes the active address
mapping asynchronously on demand at 45s (60s maximum positive lease;
failed source retries at 10s only when receiving admitted traffic). DNS
handlers do not wait on RCI. There is no daemon/poll when inactive or flash
write on renewal. Unregistered, inactive, duplicate, stale and conflicting
rows receive no attributed device identity; unknown valid LAN traffic
remains on base filtering. Per-request current ingress/kernel-neighbor
corroboration still applies. A registry ownership or scope change holds.
Explicitly list known relays; do not enroll a relay as an endpoint.

The native producer is admitted only for the existing verified IPv4
hotspot address schema. It does not infer a native IPv6 client registration
from a MAC or IPv4 neighbor. Legacy explicit dual-family inventory stays
available under its original contract and cannot be mixed into this
registry mode. This does not activate the pending transparent/native
protected-path delivery gate or claim all devices on port 53 are observed.
