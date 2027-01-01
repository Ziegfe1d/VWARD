# План канонического расположения VWARD на накопителе (Stable 1.x)

**Только план эксперимента.** База исходников e46e182cf5ba15da1bf9d213c9f0f24ad3951e6c (три изолированных небольших структурных этапа). Рабочий и опубликованный пакет 1.0.27 остаётся закреплён на edb589c702ba645bcc1b7962debee60353ed61f6. `VERSION=1.0.27` в экспериментальной ветке не означает право заменить публичные файлы или выполнять установку.

Цель: один будущий подтверждённый вызов переустановки с сохранением данных и нативных настроек, без форматирования USB, ручного переименования, новых фоновых процессов, таймеров, зависимостей или дополнительной нагрузки роутера. Перестройка исходников и миграция накопителя — разные работы.

## 1. Карта расположения и совместимость

| Сейчас | Предлагаемое активное расположение |
| --- | --- |
| /opt/etc/vward-v1 | /opt/etc/vward |
| /opt/share/vward-v1 | /opt/share/vward |
| /tmp/vward1 | /tmp/vward (только новый runtime) |
| /opt/var/log/vward1.log | /opt/var/log/vward.log (сохранить историю) |
| /tmp/vward-ads, /opt/var/log/vward-ads.log | оставить имя компонента, не версии |
| /opt/bin/vward, /opt/bin/xray, /opt/etc/init.d/S95vward1 | оставить в первом этапе ради совместимости; изменение имени init — отдельное подтверждаемое решение |
| /opt/tmp/vward-install.lock, /opt/etc/vward-reinstall.pending | сохранить общий lock и журнал для всех старых/новых установщиков |

Точная инвентаризация: [RUNTIME-LAYOUT-REFERENCES.md](RUNTIME-LAYOUT-REFERENCES.md). Не изменять исторические bootstrap/архивы/URL, пакетную раскладку или лицензии. Не создавать ссылку старого config на действующий новый config; старые программы должны безопасно остановиться или распознать неизменённое старое расположение, а не создавать второй экземпляр.

## 2. Существующие механизмы, которые переиспользуем

- `install.sh`: общий mkdir-lock, checksum и проверка платформы, staged writes, owner checks, `upgrade.pending`, подтверждённый rollback; текущий same-version repair сравнивает содержимое бинарника и уже умеет возвращать прежние файлы. Но он работает только со старым config path и после обновления может выполнять ADS-migrate. **Нельзя использовать его целиком как path-only migration.**
- `reinstall.go`: уже параметризованные `reinstallPaths`, `fileDigest`, `writeReinstallJSON` с O_EXCL + запись + fsync/0600 (не atomic replacement; torn/partial journal означает HOLD), `archive`, `recover`, `nativeReinstallFingerprint`, `finish`. Существующий журнал — одна точка transaction. Crash durability не считается доказанной: O_EXCL + write + fsync не делает раннее прерывание атомарным. Его `inspect` сейчас требует завершённого retirement, receipt и отсутствия активных файлов. Не выдавать активную установку за retired и не запускать uninstall.
- `catalog_pending.go`/native mutation guards: блокируют штатные изменения по install/upgrade/router-prepare и ADS/IP journal. Существующий маркер upgrade должен защищать старый и будущий активный home во время остановки/переноса; guard — не второй самостоятельный журнал.
- `uninstall.go`/runtime ownership: проверенные файлы, native lock, PID/socket/ownership, rollback; не удалять native objects при данном переносе. Те же проверки и одна модель владения.
- Расположение разрешать один раз при запуске CLI/daemon (старое/новое подтверждённое); не добавлять stat/fallback на каждый DNS запрос и пакет трафика. `VWARD_CONFIG`/ `VWARD_PREPARE_STATE` прежние test/staging overrides оставить и проверить, не превращать их в обход владения.

## 3. Состояние, которое сохраняется

- **Весь подтверждённый постоянный home**, не только config: config.json (subscription, server/country preference, selected components, autoselection settings, router network/tunnel), ADS cached pro.txt/custom.rules/honor.rules/iot.rules/enabled/engine-owned, ads-owned.json, vpn-prepare-owned, ip-owned.json и ip-owned-<service>.json, auto-seen.json (manual epoch), install-owned, прочие проверенные постоянные записи внутри home. Путь runtime/log менять только если поле явно равно старому штатному значению или отсутствует; нестандартное значение/неизвестный schema/неоднозначный объект — HOLD. Сохранять семантику неизвестных JSON полей; не переписывать subscription/preferences. Raw original config, modes, hashes в резерве.
- Native running-config snapshot/fingerprint подтверждает, что DNS profiles/assignments/intercept, IP/FQDN lists/routes, чужие VPN и собственные записи не изменились. Миграция пути не должна выполнять native create/remove/save или вызывать ADS on/off/migrate, router-prepare --apply, retireCLI. Compare canonical fingerprint до/после; если внешний редактор внёс изменение, не откатывать чужое, остановиться.
- Штатные журналы сохранить по подтверждённым inode/owner/mode; не подменять пользовательский нестандартный log path. Logs, backup/native receipts, private reserves не удалять автоматически.
- /tmp state: control.sock, daemon.lock/domains.lock, xray.json, ADS pid/lock/cli.lock — ephemeral, не переносить как конфигурацию, не использовать stale PID/socket. Auto/IP ownership persistent files находятся в config home (не /tmp). Старое runtime должно быть подтверждённо quiescent, неизвестный inode/process/path — HOLD.
- Любая неизвестная запись, link/hardlink/нестандартный тип в старом или целевом home не считается VWARD-owned по одному имени. Не обходить link и не удалять её. Сохранить резерв и остановиться вместо тихого пропуска данных, нужных пользователю. Не трогать остальные Entware-деревья.

## 4. Одна транзакция: последовательность и rollback

1. Preflight read-only: точный source/artifact pin и architecture/checksum, free disk/FS/modes, подтвердить старый active layout, owned executable/probe/init, config/receipts, только один layout и отсутствующий/подтверждённый target, нет pending/foreign ownership. Снять подтверждённое состояние работающих компонентов и native fingerprint. Не доверять одной строке версии.
2. Общий существующий lifecycle lock + единый journal с явным operation/layout schema и точными src/dst/reserve/digests/phase. Существующие старые native guards удерживают старую сторону. Legacy journal форматы и recovery продолжить поддерживать. Старый reader использует json.Unmarshal и игнорирует неизвестные поля: одного operation discriminator недостаточно. Новый journal должен быть структурно несовместим с legacy проверкой (например, не содержать валидных верхнеуровневых Archive/Native legacy-формата), а не только иметь новый ключ. Fixture должен доказать, что старый recover отказывает до любых изменений. Torn/partial/malformed journal всегда HOLD.
3. Создать приватный резерв всего подтверждённого постоянного дерева/owned install bytes/logs на том же FS, verify hashes/perms; fsync файлов/директорий. Прежний active path не использовать как alias. До остановки ADS проверить cached pinned list/локальные rules, порты и возможность восстановления, не скачивать новый список в путь-only operation.
4. Quiesce только доказанно собственные процессы/locks. **Блокер:** текущий `ads halt` намеренно отклоняет halt при наличии native assignments, а `ads off` меняет native state. Для пути-only операции нужна проверенная внутренняя maintenance остановка/restart через уже существующие adsStop/adsWaitStopped и ownership lock, без общего публичного обхода guard и без native writes. Ожидается короткое окно DNS/VPN недоступности; если его нельзя гарантированно ограничить и откатить, HOLD. Не запускать второй daemon для сокрытия окна; foreign process не останавливать.
5. Stage нового home и log path, записать canonical config из старого с двумя разрешёнными полями; остальное byte/semantic parity. Существующий upgrade marker на старой и canonical стороне блокирует native writers до подтверждения. Атомарно переключить собственные файлы и подтверждённый layout, сохранить прежние shared binary/init paths. Старый home не содержит активного config после успешного cutover, backup — изолированный reserve: старый installer при существующих binary/init не должен начать fresh install. Никаких symlink aliases.
6. Запустить только ранее активные компоненты с прежними портами и профилями; read-only статус, проверка service, DNS/assignment и native fingerprint, file digests. Удалять только подтверждённый transient guard после всех проверок; journal завершить через существующий verified finish. Старый reserve не удалять автоматически.
7. Crash/retry: до write — no-op; после reserve/stage — восстановление по recorded phase; после swap/start — подтвердить own files/runtime/native readback или откатить только наши exact bytes к старому layout и исходному режиму. Любое неизвестное состояние/изменение чужой конфигурации — HOLD с резервом, не пытаться исправлять чужие записи. Повторный запуск после успеха должен быть проверенным no-op. Старый installer/restore не должен приводить к двойной active установке ни на одной границе.

## 5. Первый самый маленький test-first этап (без изменения runtime defaults)

Экспериментальная fixture на `t.TempDir()`, старый и будущий home/share задаются параметрами рядом с уже существующим `reinstallPaths` и injected fingerprint/ownership readbacks. Включить share-home/hardware-probe и дополнительные пользовательские данные в fixture, а в pre/post snapshot сравнить имена, inode, права и байты. Probe должен быть явно подтверждён как принадлежащий резерву. Сначала добавить тесты, затем только read-only layout-plan/inspection helper, без move/copy/stop, без hardcoded реального /opt, /tmp, /proc, /bin/ndmc, без изменения prod default или команды. Reuse existing fileDigest/private checks and journal parsing; не создавать отдельный state machine.

| Синтетический сценарий | Ожидаемый результат |
| --- | --- |
| old-only подтверждённое дерево с config, ADS rules, ownership, usage state, logs | точная карта данных и будущих путей, список допустимых path fields; preflight не изменяет ни одного inode/байта |
| new-only с точным подтверждённым layout receipt | idempotent no-op; отсутствие новых файлов |
| old + new активные, неизвестная цель, symlink/foreign file, custom runtime/log, unknown pending/schema | HOLD, no writes, preserved data |
| journal старого retired-reinstall формата | прежняя семантика recovery, не reinterpret |
| journal нового operation/layout discriminator передан старому reader | безопасный отказ ещё до mutate; сохранить backup |
| отказ read-only fingerprint/file digest/receipt, неизвестный active process или неоднозначный owner | HOLD без остановки процессов |
| simulated interruption at preflight/repeat | стабильная одинаковая карта/no-op, no write |

Следующим отдельным подтверждаемым этапом после review — файловая транзакция только на временном fixture: добиваться idempotence; имитировать crash/error на каждой journal/backup/copy/rename/sync/finish/recover границе, native fake fingerprint drift, disk-full, same-version old installer/fresh refusal, foreign sentinel остаётся byte-identical. Process/ADS stop/restart и shell installer — позже, с искусственным owned process fixture либо изолированным стендом; настоящий роутер не использовать в агентском тестировании.

## 5a. Числовые пределы read-only preflight (эксперимент)

Перед обработкой содержимого: ≤64 файлов, ≤128 суммарных записей (включая оба корня), глубина ≤4 от корня каждого home/share, ≤16 MiB на обычный файл, config ≤1 MiB, сумма подтверждённых размеров ≤64 MiB (проверка без переполнения). Это консервативная политика нового preflight, а не физически измеренный предел. Основание: существующий dnsfilter.MaxRuleBytes=16 MiB; IoT правила 64 KiB, ads-owned 32 KiB, auto-seen 4 MiB, IP ownership 8 KiB, catalog pending 4 KiB, VPN receipt 256 B, reinstall journal 32 KiB. Штатный набор состоит из немногих файлов и каталогов. Логи вне home/share — отдельная политика сохранения, не молча исключаемые данные.

Сначала целиком проверить бюджет receipt, затем метаданные обоих деревьев небольшими ограниченными ReadDir batches (без чтения списка огромного каталога целиком); ни одного content hash до завершения обеих metadata проверок. После — потоково проверять файлы с точным размером/identity/digest; в памяти только ограниченный config. Любой большой, неизвестный, неожиданный или неоднозначный файл — HOLD, без усечения, удаления или ухудшения ADS списков. Синтетические проверки sparse metadata и валидных точных границ, отсутствие записи, изолированное сравнение одноразового preflight CPU/allocs. Реальные размеры, IO и время на малой памяти должны быть проверены отдельно до подключения к установщику.

## 5b. Gate одноразовой стоимости и минимальный следующий fixture

Сравниваем отдельно ограниченную очередь metadata и удаление повторного stat корня, только если все проверки inode/device/mode/time до и после сохраняются. Оба дерева проходят полную метапроверку прежде любого hash. 10 чередующихся парных host измерений на обычном fixture и 64 небольших файлах, median/range ns/op, B/op и allocs/op; сравнить с pre-cap baseline и capped source. Регрессия остаётся HOLD, не ослаблять проверку. Это одноразовый preflight, а не DNS throughput или физические показатели.

После отдельного review: параметризованный файловый fixture в существующей reinstall lifecycle модели. Проверяем одно новое layout operation, общий журнал и lock, резерв и подтверждение точного состояния перед каждым переходом; старый reader отказывается, torn journal HOLD, отказ/повтор/noop, foreign sentinel неизменён. Не создавать второй state machine, не подключать CLI или настоящие пути/процессы/сеть. Доверенный источник receipt и контроль конкурентных изменений ещё не доказаны; следующий этап до этого не подключается.

### Измеренное состояние эксперимента

CI exact b84aad9b90224848d7de7f97db4f7aa40ef0aa9e: [full CI and benchmark](https://github.com/Ziegfe1d/VWARD/actions/runs/53125746890/job/164510898594), 10 чередующихся измерений каждого варианта (median ns/op, B/op, allocs/op):

| Fixture | Pre-cap | Capped | Queue capacity | Capacity + redundant stat |
| --- | --- | --- | --- | --- |
| 7 файлов | 205270.5 / 22644 / 386 | 219047.5 / 26385.5 / 405 | 217647.5 / 25671 / 402 | 214216 / 25222 / 396 |
| 64 файла | 1030386 / 124570 / 1994 | 1038785 / 137475 / 2029 | 1036011.5 / 128665 / 2017 | 1028266.5 / 128203 / 2011 |

Combined vs pre-cap 7 файлов: +4.36% времени, +11.39% allocated bytes; диапазоны времени не перекрываются. 64 файла: −0.21% времени (диапазоны перекрываются), +2.92% allocated bytes. **HOLD strict parity**, не ослаблять проверку. Ни RAM/RSS, ни нагрузка штатного DNS/VPN на реальном роутере не измерены. Unwired helper. Повторять микрооптимизации без конкретного основания не требуется.

### Следующий fixture-only этап: файловые границы

В `reinstall_layout_transaction_fixture_test.go` описаны пять synthetic boundary states одного journal (journal only, home reserved, both reserved, both staged, committed), восстановление исходного fixture вручную в тесте, canonical-only повтор/no-op и сохранение foreign/log/opaque user data. Используются имеющиеся `writeReinstallJSON`, `readReinstallJSON`, `syncRetirementDir`, `fileDigest`, `inspectReinstallLayout`, legacy `recover` для отказа; второй state machine не добавлен. Torn journal, foreign target и native fingerprint failure сохраняют снимок fixture без изменений. Это не реализация production recover/finish и не доказательство crash durability или реального reinstall. Авторитетная receipt, bounded encoded parser, подтверждение concurrent changes, ошибки I/O/fsync/disk-full на каждой границе, и реальный процессный quiesce всё ещё отдельные HOLD. Не применять на устройстве.

### Encoded receipt fixture: граница доверия

Legacy `readReinstallJSON` проверяет тип, mode 0600 и size ≤32768 B по Lstat до ReadFile; затем json.Unmarshal допускает extra/duplicate/case-variant/missing keys. Существующую совместимость не меняем. Characterization tests отдельно фиксируют эту семантику и отказ legacy recover на неподтверждённом fixture. Это не гарантия атомарного чтения или защиты от конкурентной подмены.

Строгий test-only контракт layout receipt: bounded reader → ровно Schema/Layout/Native/Files, уникальные и точные key names, ≤64 файлов, ровно SHA/Mode/Size на запись, unknown/missing/duplicate/null/trailing и превышение размера/schema отклоняются. После decode применяются прежние числовые limits и read-only planner с injected fingerprint. Успешный parse не подтверждает ownership: mismatch digest, отсутствующий file proof или successful fingerprint drift приводят к HOLD; оба прохода неизменны по inode/mode/bytes. В committed fixture отдельно сверяем оригинальные reserve home/share paths, inode, mode и bytes. Строгий контракт перенесён в единственный unexported parser из io.Reader, лимит 32768 + один overflow sentinel, ошибки чтения/partial/trailing отклоняются без возврата частичной evidence. Production path reader, authoritative receipt source и вызов из CLI отсутствуют; остаются race-safe bounded adapter и отдельная проверка перед любой записью.

### Rooted file adapter (unwired)

Один существующий алгоритм descriptor/path verification вынесен в `withVerifiedLayoutFile`; прежняя потоковая SHA/config reader использует те же open/stat/identity/mode/time/digest/post-read проверки. Новый explicit-root/single-basename receipt adapter проверяет private root, regular 0600, owner/nlink/same device/size ≤32768 до открытия, читает ровно подтверждённый размер через прежний bounded parser, затем проверяет descriptor/path/root. Никаких default paths, authority, CLI или записи. Детерминированные synthetic mode/mtime/inode drift fixtures показывают отказ; не доказательство отсутствия race с привилегированным concurrent writer. До будущего wiring обязательны authoritative receipt и отдельная проверка перед записью. Pair benchmark прежнего planner vs общий helper, при регрессии HOLD.

### Проверка общей файловой функции

Exact cc1dbf6d32fd23a6491c0f4e1508915fb53eac96 — [CI GREEN](https://github.com/Ziegfe1d/VWARD/actions/runs/53129825350/job/164523575474). 10 paired trials previous bcfeb4cd vs shared descriptor: 7 файлов median 211439.5→212784.5 ns/op (+0.64%), 25230.5→25222 B/op, 396 allocs; ranges overlap, 9/10 paired slower. 64 файлов 1014947.5→1020178.5 ns/op (+0.52%), 128242.5→128232 B/op, 2011 allocs; overlap, 7/10 slower. Strict parity **HOLD**, не считать локальную разовую проверку измерением постоянной нагрузки DNS/VPN на роутере. Пакеты и архивы 1.0.27 неизменны.

## 5c. Единственный источник авторитетного плана и ближайшие gates

**Receipt — свидетельство снимка, а не само по себе право владения.** Не добавлять постоянную базу или второй журнал. Единственный producer в будущей lifecycle operation после получения существующего install lock формирует evidence из проверенных независимых входов; потребители — уже существующие parseLayoutReceipt/readLayoutReceiptAt и inspectReinstallLayout. Перед первым изменением подтвердить тот же снимок под lock. Не загружать новый список, не запускать внешний сервис и не делать native writes ради переноса.

| Что подтверждаем | Откуда и чем подтверждаем | HOLD |
| --- | --- | --- |
| Исходная установка и build | Независимый immutable artifact manifest, exact architecture + VWARD/Xray/init/probe digests. `install.sh` проверяет SHA256SUMS и known files, но `install-owned` в старой установке хранит только Xray SHA (или marker для режима без него). `retirementExact` используется как существующий шаблон exact file identity/hash, не как самостоятельная власть; для bounded data переиспользуем проверенный descriptor/hash. | Неизвестный бинарник, build/ABI/режим, конфликтующая копия, custom пути. |
| Данные для сохранения | Один снимок allowlisted постоянных файлов из текущего home/share, после подтверждения установленного компонента, exact path/type/owner/mode/device/nlink/size/digest; existing `layoutPlanEvidence`, `validateLayoutEvidence`, `inspectReinstallLayout`, `readLayoutReceiptAt`. Оpaque user config/ADS rules и данные сохраняются по содержимому; факт локального существования или хеша не доказывает право менять чужой файл. Подтверждённое пользователем сохранение — не разрешение на удаление неизвестного. | Неподтверждённая или лишняя запись, превышение лимитов, неизвестные layout/schema, неполное доказательство. |
| Native и процессные состояния | `nativeReinstallFingerprint`/ `retirementComparable` только readback в будущем (на fixture — injected snapshot); existing component/ownership receipts (`readADSOwnership`, `readVPNOwnership`) проверяются по действительным данным, но не удаляются, `retirementProcessesSafeMode` как существующий контроль принадлежности процессов; не вызывать `retireCLI`, `makeRetirementProjection` для удаления или нативный apply. | Изменение native snapshot, неизвестная связь/зависимость или процесс; сохраняем чужие настройки. |
| Установка/rollback | `install.sh` общий install.lock, upgrade.pending, private staged backup, restore_owned/rollback_upgrade; `catalogMutationGuardMode`, `catalogPendingGuard`, `retirementGuard` и существующие ads/ip pending. `reinstall.go` writeReinstallJSON/readReinstallJSON, syncRetirementDir, archive/recover модель **только retired**, не выдавать активное дерево за retired. Новое layout operation — та же единственная transaction boundary, структурно несовместима со старой recovery schema. Journal O_EXCL+fsync не атомарен при torn write. | Any pending, неизвестное/изменённое состояние, непроверенный backup, torn journal. |

**Два интегрированных лабораторных этапа вместо дальнейшего дробления.**

1. **Authority + pre-write gate** (fixture only): один producer получает verified artifact descriptors + expected native/component/owned file snapshots от injected fixtures. Проверяет полный set и выдаёт bounded evidence, переиспользуя existing parser/descriptor planner; receipt сам не создаёт ownership. Отсутствие источника/legacy marker only, подменённый digest/foreign/неполные records, duplicated layout и lock/pending, изменившийся native/metadata между снимком и pre-write — HOLD с exact unchanged snapshot. Stable source paths/defaults и actual router без изменений. После независимого review сразу integrated mutation fixture, а не отдельные бессодержательные микропатчи.
2. **Transaction/fault/rollback fixture** (только временное дерево): одна lifecycle operation, один journal и verified reserve, existing file-copy/rename/sync safeguards, pre-write повторное подтверждение snapshot (также перед последующими переходами), no-op if canonical. Inject fail/short-write/ENOSPC/fsync/rename at each recorded boundary, torn journal, interrupted retry, target conflict/foreign/native drift. Проверить file bytes+mode+inode для неизменяемых/резервных объектов, exact old active after confirmed rollback, unknown state HOLD с резервом, старый reader отказывает, new canonical repeat noop. Не claiming crash durability: лабораторные controlled faults не имитируют все power-loss modes. No second FSM/new processes/timers. CI full ordinary/race/vet/3 ABI, pinned fixtures, artifact unchanged, comparative CPU/RAM/I/O. **Без CLI или реального устройства до независимого PASS**.

3. **Отдельный release approval/physical gate**: после этих двух lab gates решаем integration of one existing installer path and existing own component stop/start without native changes (active ADS assignment guard is known blocker; без публичного обхода). Подтверждаем отсутствие второй active instance, работоспособность DNS/VPN, native unchanged, restored config/log/data, measured real 256MB Viva, fault/rollback/manual retry; 64/128MB ещё отдельные unsupported/unverified cases. Установочный test artifact имеет distinct identity/provenance, `VERSION=1.0.27` в эксперименте не разрешает переписать immutable archive. Acceptance требует явно решить strict one-time perf HOLD или добиться parity; нормальную steady-state CPU/RSS/I/O измерить отдельно, no performance claim until then. Только после approval и проверенного test package готовить одну copy-ready reinstall команду. **Сегодня такой команды нет.**

## 6. Ограничения выпуска и acceptance

- Рабочий immutable 1.0.27 package/bootstrap/manifest SHA не меняются. Текущий `install-owned` receipt в 1.0.27 подтверждает главным образом Xray hash, а не произвольный VWARD binary одной строки версии. До будущей миграции проверять точный исходный VWARD hash для architecture по опубликованному artifact provenance; same-version неизвестный/custom binary — HOLD.
- `PACKAGE-ID` сейчас обозначает архитектуру; не переиспользовать как version/build identifier без отдельного дизайна. Эксперимент сохраняет VERSION, но его будущий test-only delivery должен иметь явно отличный artifact name/channel, exact source commit + binary/package SHA + layout schema, не публичный файл `VWARD_1.0.27-<arch>`. Явное согласование отдельного test artifact и установки — после всех gates, не сейчас. Не перезаписывать raw URL/manifest старого выпуска.
- Full CI (ordinary/race/vet, licensed pinned fixture, existing retirement+upgrade/reinstall tests, 3 architectures/ABI), exact archive/file/readback checks, crash/repeat/foreign conditions; benchmark одинаковых workload CPU/RSS/I/O/p95 и отсутствие новых runtime timers/processes, regression HOLD. Host/QEMU лаборатория отдельно от physical KN-1913; полный реальный reinstall/rollback/повторная установка, native unchanged и продолжение эксплуатации проверяются владельцем только после согласованного тестового выпуска.
- Только затем подготовить одну проверенную copy-ready команду для пользователя (переустановка с данными, без форматирования). Сейчас готовой команды **нет**, рабочая 1.0.27 остаётся неизменной.

## 7. Обслуживание накопителя — отдельный follow-up

Штатный EXIT/HUP/INT/TERM очищает временный stage/lock; успешный rollback/apply очищает только подтверждённый upgrade reserve. Crash может оставить временные файлы. `.vward-reserve-*` и journals/receipts намеренно предназначены для восстановления, не мусор. Логи пишутся append 0600, встроенной ротации не найдено. Сначала read-only размеры/age/ownership/active transaction status; ротация и удаление orphan temporary files только после отдельных доказанных условий, без нового процесса/таймера, без увеличения нагрузки. Не удалять резервы, пользовательские или чужие файлы автоматически.
