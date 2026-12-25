# fix.40: обязательный безопасный порядок обновления движка с 39.31

## Факты из опубликованной 39.31, проверенные отдельно от стенда

- `0.2.0-rc.2.fix.39.31`, sequence `2026121801`, Update Engine `2.0.14`. Архив v1 `663e872ce44608cbe38e4c0031a8fbfa6ea39cbaffd1d6c21030b1fa4eb519fc` (14 245 307 B). Обе Ed25519 подписи опубликованных manifest проверены ключом из `config/updater/update-public.pem`; точные копии manifest в `tests/updater/fixtures/39.31/` не являются новым каналом или подписью. Архив/файлы движка читаются из существующей опубликованной истории `updates/dev/`, не пересобираются.
- В 39.31 `vward-update-common-base.sh` (SHA `7735de4f57181e45b0612cf348de41778cbff2c32a43099bd1a61917de9e6e27`) вызывает установленный `vward-dns-media.sh auto-suspend` из `vu_barrier_enter`, если есть `media-owned`/`media-enabled`, ДО замены runtime. Даже наличие нового engine в schema 2 не гарантирует безопасность: старый `vward-update.sh` (SHA `27a13e285d301721ff52b7656c442938ebfab02030e8d1724865720537f86922`) при неудаче загрузки/самопроверки нового движка мог продолжить старым. Нельзя запускать эту ветку с legacy DNS на надежде, что загрузка завершится успешно.
- В 39.31 `vward-housekeeping.sh` (SHA `c43b8a7370d1b4d91977af1a1a98974aadcce1ed0df19a17fde812274bed1bc3`) уже содержит отдельный engine_move: раз в 6 часов (когда update_enabled=1, без недавнего сбоя TLS), независимо от продуктового update проверяет Ed25519 подписанного v2, channel, каждый engine blob по SHA/size, затем запускает staged **новый** `--engine-adopt`. Адаптер не вызывает product barrier, DNS или маршрутизацию. Runtime-файлы housekeeping/DNS/admission дополнительно совпали в v1 и v2.

## Порядок будущего выпуска (без промежуточного релиза)

1. В исходниках следующего кандидата `VU_ENGINE_VERSION=2.0.15`, обязательный `VU_DNS_MIGRATION_ENGINE_FLOOR=2.0.15`. Генератор выпуска записывает **оба** подписанных поля `min_updater_version=2.0.15` для v1/v2. Нельзя менять подписанный floor на меньший для ускорения установки. VERSION продукта/производственные manifest/blobs/ключи в этой работе не менялись.
2. Старый 2.0.14 отвергает такой подписанный manifest `VU_COMPAT_ERROR=32` до package staging/barrier/quiesce; одинаково при файлах, полном архиве и ручном `--apply` на старом процессе. Если доступен только v1, повреждён v2, отсутствует blob или обновление выключено — 39.31 остаётся установленной, не вызывается `auto-suspend`. Не форсировать откат/приостановку DNS на старом updater.
3. Установленный housekeeping 39.31 самостоятельно, по обычному расписанию, проверяет подписанный v2 и переносит новый движок независимо от продукта, с существующим updater lock. Если старая оболочка уже выполняется и держит lock, adoption ждёт следующего запуска; даже если старая оболочка загрузила старые функции до смены `current`, обязательный min=2.0.15 отклоняет product apply. Подмена манифеста/подписи/канала/sequence или подмена файла не допускается.
4. Новый движок хранит точный подписанный schema-2 receipt `engine-release-manifest.json` в неактивном slot до смены `current`, проверяя все engine files SHA/size. `current` заменяется готовой ссылкой через `mv -fT` в том же каталоге после sync (не `ln -sfn`, не unlink+symlink). Если команда отсутствует, безопасный отказ без fallback; оригинальный slot остаётся. Сбои до rename сохраняют старый active slot, после rename — новый целиком подготовленный slot и receipt. Незавершённый lock не обходится, штатный stale-reclaim требует доказательства смерти процесса. Повторный запуск проверяет состояние заново.
5. При применении v2 проверяется действующий физический slot, версия, полный набор подписанных SHA/size/mode. При direct v1 требуется receipt того же выпуска (id/sequence/version/channel/min), проверенный подписью и сверенный с active files. v2→v1 fallback для миграции требует одинаковый signed minimum и идентичность выпуска; при отсутствии engine blob новый updater не продолжает старым. Исторический low-floor путь и first-install без старого runtime сохраняются. Повторная проверка перед product barrier, независимо от загрузки пакета. Для фактического применения legacy DNS требуется отдельный runtime preserve guard (он входит в работу интеграции, не подменяется этим engine admission). Не выполняется старый `auto-suspend` до замены установленного помощника.
6. Откат `--engine-revert` за 2.0.15 запрещён только когда есть legacy-marker, продукт fix.40+ установлен либо активная подписанная политика требует floor (при неизвестной политике отказ). Проверенный предыдущий slot >=2.0.15 с подписанным receipt остаётся допустимым. Старый low-floor штатный сценарий не удалён. Product rollback не возвращает updater к старому slot. Если native preserve guard не допускает восстановление на смешанном старом состоянии, оставляет рабочие записи/журнал и не сообщает ложный успех. Отдельная проверка rollback runtime остаётся частью совместного пакета.

## Стенд (не пользовательская Viva)

- Воспроизводимая проверка `tests/updater/check-fix40-engine-migration.py`: оригинальный старый engine из всех десяти опубликованных blob; точная функция `engine_move` извлечена из опубликованного housekeeping (другие системные действия не запускались). Новый manifest подписан отдельным **одноразовым стендовым** Ed25519 ключом. Стендовое v1/v2 содержимое минимальное, нацелено на engine admission, не подменяет исходники, полномасштабный пакет или приёмку на Viva.
- RED: старый updater с подписанным низким min реально обращается к `auto-suspend` для v1 и v2. GREEN: оба min=2.0.15 отказ rc32, до вызова sentinel и изменения fixture legacy. Отсутствие manifest, неверная подпись, отсутствие blob, повтор; настоящая старая оболочка с FIFO и updater lock блокирует adoption, после завершения отказывает по min.
- В обеих ориентациях A/B инъекции SIGKILL до/после rename, корректное повторное принятие; отсутствие mv -T не вызывает fallback; symlink /opt на каталог диска; ошибочная попытка отката 2.0.15→2.0.14, допустимый откат 2.0.16→2.0.15; повреждённый v1 receipt и v2 отсутствующий engine blob отказываются до продуктовой замены, после восстановления обе пары проходят. Отдельная репетиция release builder с тестовым ключом подписывает оба min и независимо принимает движок перед full v1 apply/rollback. Новый engine/manifest не опубликован. Native Keenetic не запускался.

### Monotonic compatibility baseline for an existing legacy DNS owner

The adopted updater 2.0.15 must not restore the old DNS-writing helper on a
program rollback. For the **exact** published 39.31 helper SHA
`6a0454ff7546e9da0ae1bf46d755110ff2efc3a50c4fc7af856f81f5e6b6028f`,
the same signed release authorizes a separate compatibility transaction inside
the update barrier, after the feed and hard-safety checks. V2 supplies the
helper SHA directly; V1 must match the adopted engine's signed V2 receipt.
Other old versions/hashes, pending old trials, mismatched ownership or
uncertain scope remain on HOLD before program mutation.

The private receipt records the old before-image, signed V2 manifest and
ownership-record hashes for both scopes before one atomic helper replacement.
No native DNS rules, tunnel or listener processes are changed during this
transaction. The normal program backup happens **after** it, and rolls back
to the preserving helper; this is intentionally a hybrid compatibility
baseline, not a byte-for-byte restoration of the old program release.
`--status` exposes the compatibility state separately from program version.
A prepared receipt with the exact original helper is retryable; if interrupted
after rename, the installed preserving helper remains. The before-image is
never executed by rollback. Exact hash-verified preserving rollback and
explicit recovery remain admissible; old or unknown backup helper restoration
is refused before copying any program file. The signed engine cannot revert
below its safe floor while legacy ownership remains.

If the preserved 39.31 resolver must restart before fix40 completes, the
controller recognizes the four exact published legacy binary SHAs and uses
only their old ordinary listener arguments. The old health API reports request
counts, not forwarding failure counts: the controller therefore **does not**
claim verified forwarding/DoH/filter activation. A previous DoH hold/applied
state is not downgraded to ordinary DNS just because an old binary returned.
A working old listener is not restarted solely for migration. New binaries
continue through the normal guarded DoH/filter consent path. This compatibility
bridge does not implement a global native filter or new DNS attachment, and
must not be treated as proof of the actual router/client path.

### Cold installation

For a genuinely empty installation `install.sh` supplies the staged updater
slot and production feed configuration. The new updater prefers the signed v2
manifest even on first run. Before any floor-bearing package (>=2.0.15) can
modify product files it verifies every byte and mode in its current physical
engine slot against that manifest and durably stores the exact signed receipt.
A same-version engine mismatch uses the existing signed inactive-slot
adoption, followed by a fresh `--install` execution. The v1 whole package
remains the preferred full payload after verifying its matching v2 metadata;
per-file v2 is the bounded alternative if the full payload is unavailable.

If a v1 feed is the only reachable manifest and carries the migration floor,
an exact already-staged signed v2 engine receipt for that release is mandatory.
An empty slot without that receipt holds before runtime mutation rather than
trusting an unsigned engine identity. Historical v1 releases below the floor
keep their existing compatibility path. An ordinary update is never turned
into a first installation by an inherited environment value; `--install`
also refuses a prior installed-version/init/committed path (including dangling
symlinks) or persisted legacy DNS ownership.

The clean-root fixture calls the actual `current/vward-update.sh --install`
with stock production URL/config and a bounded local curl transport for
one-time Ed25519-signed releases; it does not use the test manifest/package
shortcuts. Exact slot, signed same-version adoption, v2 per-file fallback, v1
receipt admission/refusal, and bad v2 signature refusal are checked. The
full stock installer chroot fixture serves the corresponding signed v2 feed
alongside v1 and asserts the exact installed receipt.
