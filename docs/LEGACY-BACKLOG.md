# Архив задач старого поколения VWARD

29.12.2026: код нового поколения 1.x не является прямой заменой каждого изменения старой ветки dev (0.2.0 fix.40). Закрытие старых заявок не означает, что все проблемы исправлены. Старую dev сохраняем, неперенесённые ветки с уникальными коммитами не удаляем.

## Перенос значимого контекста в текущие проверки

- Маршрутизация, автоподбор и владение списками: #190, #146, #76, #228, #224, #210, #212, #199, #148, #151. Проверять актуальное поведение 1.x самостоятельно.
- Настоящая доставка HTTPS при зелёном VPN, переподключение и отказоустойчивость: #184, #137, #186, #123, #135.
- Сквозная физическая проверка сети после обновления: #143, #142, #141, #222.
- WAN Guard старого поколения и панель: #70, #60, #185, #173, #226, #187. Не переносить старые службы и панель в 1.x без отдельной необходимости.

## Старые открытые задачи (закрываются как not planned в старом поколении)

- [#226](https://github.com/Ziegfe1d/VWARD/issues/226) — Панель DNS: согласованный макет и несколько DoH-серверов
- [#190](https://github.com/Ziegfe1d/VWARD/issues/190) — Viva: довести маршрутизацию сервисов, VPN, DNS и WAN
- [#187](https://github.com/Ziegfe1d/VWARD/issues/187) — Панель: объединить системный журнал Keenetic и журнал VWARD в одном экспорте
- [#184](https://github.com/Ziegfe1d/VWARD/issues/184) — VPN: проверять доставку данных при зелёном статусе туннеля
- [#146](https://github.com/Ziegfe1d/VWARD/issues/146) — AdaptiveAuto: HTTP 5xx засчитывается как работа сервиса и меняет VPN-список
- [#143](https://github.com/Ziegfe1d/VWARD/issues/143) — Viva: один сквозной стендовый сценарий для DNS и маршрутов перед выпуском
- [#142](https://github.com/Ziegfe1d/VWARD/issues/142) — Viva: проверить согласованность сетевой политики после обновления и переподключения VPN
- [#141](https://github.com/Ziegfe1d/VWARD/issues/141) — Аудит сетевой политики Viva: проследить DNS и маршрут клиента от запроса до выхода
- [#137](https://github.com/Ziegfe1d/VWARD/issues/137) — VLESS: переключать VPN при недоступности выбранного сервиса
- [#76](https://github.com/Ziegfe1d/VWARD/issues/76) — P1: IP-категории — потеря владения и ложное подтверждение маршрутов
- [#70](https://github.com/Ziegfe1d/VWARD/issues/70) — P0: WAN Guard переподключает рабочий WAN при неполном ответе RCI
- [#60](https://github.com/Ziegfe1d/VWARD/issues/60) — P0: WAN может остаться выключенным после потери ответа на down

## Старые PR (закрываются без слияния; ветки пока сохраняются)

- [#228](https://github.com/Ziegfe1d/VWARD/pull/228) — fix.40: стенд маршрута сервиса и отдельного домена; `codex/fix40-dns-service-domain-stand`, `82aa513f989e7992253aece31a686496ff09f6fc`
- [#224](https://github.com/Ziegfe1d/VWARD/pull/224) — Диагностика: отделять недоступный снимок доменных списков от пути трафика; `fix/route-probe-evidence-readback`, `f36ddd0a03e2505405016274096d26b4722c441a`
- [#222](https://github.com/Ziegfe1d/VWARD/pull/222) — fix.40: обратимая стендовая проверка привязки DNS-фильтра в KeeneticOS; `feat/fix40-dns-filter-keenetic-trial`, `95256b5368909e12fac8e85436ed47bca49ebad5`
- [#212](https://github.com/Ziegfe1d/VWARD/pull/212) — RU-сегмент через WAN: переключатель и транзакция с допуском прошивки; `feat/190-ru-wan-transaction-stand`, `8742d1aac874895095fd6560cf4a2ee9593ac760`
- [#210](https://github.com/Ziegfe1d/VWARD/pull/210) — Подтверждать дополнение ручного списка при первом включении сервиса (#190); `codex/190-compatible-service-coverage`, `d5e4c8d65142c7ed6c3457d8283976724758baab`
- [#199](https://github.com/Ziegfe1d/VWARD/pull/199) — Маршрутизация: RU-сегмент через WAN (#190); `feat/190-russian-resources-direct`, `6c796c78462acd3c2a8b9341afffff7f20bc6ddd`
- [#186](https://github.com/Ziegfe1d/VWARD/pull/186) — VPN — диагностика полной загрузки через активный туннель (#184); `codex/tunnel-delivery-diagnostics-184`, `bb6b630d39cc091a6d17313c9ad7979cdeba7b5d`
- [#185](https://github.com/Ziegfe1d/VWARD/pull/185) — WAN Guard сохраняет рабочий WAN при неполном ответе RCI (#70); `codex/wan-guard-rci-70`, `a6d4a9269c1ac7b3a440d42c44d518b1d94713b4`
- [#173](https://github.com/Ziegfe1d/VWARD/pull/173) — WAN — завершать переподключение после остановки вызывающего процесса; `codex/wan-bounce-recovery-165`, `f206fc526c04c1de21041b83940cdf5c68619177`
- [#151](https://github.com/Ziegfe1d/VWARD/pull/151) — AdaptiveAuto — проверять HTTPS перед изменением VPN-списка; `codex/adaptive-probe-evidence-145-146`, `606c3608176de6a62a620b16a537b3aa0b249333`
- [#148](https://github.com/Ziegfe1d/VWARD/pull/148) — IP-категории. Владение маршрутами и повтор сохранения Keenetic; `codex/policy-sync-ownership-76`, `901519a5943289189c9f6209d0077cfd101af90a`
- [#135](https://github.com/Ziegfe1d/VWARD/pull/135) — Viva: восстановление VPN-маршрутов и DNS после обновления; `codex/dns-route-recovery-20261202`, `97b13f0df85da0c992e7fbdc2dc0f8a65daee270`
- [#123](https://github.com/Ziegfe1d/VWARD/pull/123) — VLESS — независимая проверка перед перезапуском; `codex/vless-independent-health`, `79279d830bcd9d5d0f6071a22bde2cf2d428b84a`

## Реестр полностью сохранённых веток-кандидатов на уборку

Каждая перечисленная вершина проверена на достижимость из оставляемых main/staging и/или dev; нет открытых PR, ссылок как base/head, и protection. Перед удалением проверить тот же SHA. Если нужна ветка, её можно восстановить по указанному коммиту. Этот список — кандидаты, не заявление об уже удалённых ветках.

- `audit-routing-sources-20261030` → `b0bffcc453e95a1d00e95b11e789828f8c8545f0` (dev, main/staging)
- `ccr-8453d254-xu7llk` → `21c3363f663e61e68cf2c2b334b02a02f6fbaac6` (dev, main/staging)
- `ccr-cfc8b48a-43gql3` → `74790f8d13f7b6ccfa2af855046fef8d64faa8a5` (dev, main/staging)
- `codex/190-dns-faults` → `47ace7a268dcddbeb44890a8fde654957ff6816c` (dev, main/staging)
- `codex/190-service-routing` → `840ab3970067e1d1d0a87a77b74a0280df117fc1` (dev, main/staging)
- `codex/capture-reconnect-20261129` → `d112dbfdaf3612bc762b0ee5d58ef0ce7a959b98` (dev, main/staging)
- `codex/diagnostics-fix39-9` → `77da1b5ba6823eb017e9095ffb51e14811f2681c` (dev, main/staging)
- `codex/dns-and-policy-scan-20261126` → `79f3a3a256b2aa42cb854fbe2abd2c9ae9543861` (dev, main/staging)
- `codex/dns-auto-profile-compat` → `a64ddd48f76ff1b458401871c739b5ec500247bb` (dev, main/staging)
- `codex/dns-auto-recovery` → `7d7f5742f2c5a90cb58ae42e95ba9366b17b0314` (dev, main/staging)
- `codex/dns-auto-vpn` → `3a6abe00d3f30c8ba5329d2ebf3e24847e7559aa` (dev, main/staging)
- `codex/dns-log-probe-skipped` → `6cda78a5f7ce3a87eb8e03ba4a4116ed9139fbe6` (dev, main/staging)
- `codex/dns-vpn-recovery-verification-20261127` → `03b27ee132e179bf709f88bddbed2d3fd0680847` (dev, main/staging)
- `codex/fix40-dns-stock-chain-preview` → `94bd216e149d3d21505f5badbbe30f3d8d1d431f` (dev, main/staging)
- `codex/fix40-integration-ci-only` → `9b9b3047e83081d375c12838b2b4914bd0570422` (dev, main/staging)
- `codex/journal-actors-outcomes` → `4688883e43ab7fe84d87c7429a66b0c416cf9227` (dev, main/staging)
- `codex/keep-agent-requests` → `85e91fd1cb7ad7ab1b5ebd62830a027c1c27b671` (dev, main/staging)
- `codex/panel-agent-scenarios-164` → `218b8e426e5ed9482cfebe43b9c2ad3569ffc450` (dev, main/staging)
- `codex/panel-load-optimization` → `dcbea66b7474a1b1c25ea6914bfef19457f6840c` (dev, main/staging)
- `codex/panel-notification-results-171` → `a1f96f45d079c5a2923501608020b0626173efd9` (dev, main/staging)
- `codex/panel-responsive-refresh` → `c6742101f6df2d481746dacb275272861b1e1b5b` (dev, main/staging)
- `codex/panel-route-sources-155` → `76ff9cbdab7f9d151a53394b93653b03892ae684` (dev, main/staging)
- `codex/panel-wan-loading-147` → `f1336f5598e9d85d2670e20e15596a35fbaa0126` (dev, main/staging)
- `codex/panel-wan-port-status-152` → `b0560302e083bae3ad6a4ee5af06f69d6b05b1e1` (dev, main/staging)
- `codex/polish-panel-resilience` → `c5f445ea01116297e23d40407037184db1e29838` (dev, main/staging)
- `codex/release-panel-39-22` → `8ddba1ec169dcba196795dab71ec71617174b6b7` (dev, main/staging)
- `codex/release-recovery-39-23` → `053d60535fab67ac724362fbb21d1e0caa57b628` (dev, main/staging)
- `codex/runtime-recovery-stack-165` → `59c11b857bcc759147ddf41d0830b94d228b6a1f` (dev, main/staging)
- `codex/service-routing-182` → `484912d07738a2ff36b4ab821430e1b5bdb31e9c` (dev, main/staging)
- `codex/slim-overview-ads` → `29b932fb7d4b316d5fe858be7908aad079c5854a` (dev, main/staging)
- `codex/supervisor-single-owner` → `56d0d05bd8118d1e6be2aba6d634f9ea2940ba6e` (dev, main/staging)
- `codex/unify-route-engine-recovery` → `4bef6a482411153510e60d323b467608e03e00ee` (dev, main/staging)
- `codex/updater-download-and-dns-barrier-162` → `d4476ab78992ba05f7b35f7c4133ed6d7d0cd995` (dev, main/staging)
- `codex/updater-preserve-recovery-65` → `bc90ed37536902b77a720de3dc7990cf863f9954` (dev, main/staging)
- `codex/vless-applied-profile` → `e2dc97d43f8b46975305bf90606b6aabbce87687` (dev, main/staging)
- `codex/vless-supervisor-fix39-8` → `9e2091c64518b0682a28da52d649cdff663e4714` (dev, main/staging)
- `codex/vward-dns-persistent` → `3e3500950b0ab4045c966be3b08b04e9184dd36a` (dev, main/staging)
- `docs/codex-claude-workflow-20261031` → `80f6ce966ff503149dcdef3507baba9fa6c131c3` (dev, main/staging)
- `docs/full-routing-vpn-dns-cycle-20261031` → `0ce37f275b646fd7c2381578f9d71143b85e7721` (dev, main/staging)
- `fix-engine-start-reads-20261031` → `d7c99fae0d55abcfba865895f6e0e31247c185fa` (dev, main/staging)
- `fix-policy-audit-reasons-20261031` → `2e83f88bd393af20e43ad2d15d5a44c169bb42a6` (dev, main/staging)
- `fix/adaptive-wrong-cert-20261121` → `0ae8a9ca8560666527b0619a229841bfe6c71a54` (dev, main/staging)
- `fix/service-recovery-20261103` → `f142f567ec13fe28c1c35321fbdb9a28a1b9cb25` (dev, main/staging)
- `fix/tls-probe-state-safety-20261107` → `3f4802b6574c0c7b441bf3da84e6841abb173349` (dev, main/staging)
- `fix40-2-network-recovery` → `ea7686ed095263044bcf5f11c030b3262be700dc` (dev, main/staging)
- `fix40-3-panel-polish` → `70503fd270396efc3c72e196003c12203722f205` (dev, main/staging)
- `fix40-4-reliability` → `93bb778e65f36832a9bd32eeacef8d807e241454` (dev, main/staging)
- `fix40-5-reliability` → `3644c57c74077706ab8bd775d8221ac3660dfbb4` (dev, main/staging)
- `fix40-5-signed-fixture` → `1cc23ff52e88d0d9c117d8bbf17b3b16549bab18` (dev, main/staging)
- `fix40.1-portable-chooser-recovery` → `f22d95c50882852a6ee6a4cab7d73c755c8fe85f` (dev, main/staging)
- `fix40.1-updater-recovery` → `dbb599524de89c7e5632f1bf6676c638bd9867a0` (dev, main/staging)
- `integrate-p7-b-20261030` → `656c38e02fc896a4482e644c56e284247c133baa` (dev, main/staging)
- `p7-dns-routing-20261030` → `47c504f8a52f991b0194e33603ba2e02c9cb275a` (dev, main/staging)
- `p7-fqdn-route-evidence-20261030` → `1723eeb983cc09cb322c8f059b85b292c3993dbb` (dev, main/staging)
- `p7-smartdns-saved-cleanup-20261030` → `5869f119f6f8c43f001d80c2d6d9da3c24daf9ec` (dev, main/staging)
- `pkgA-entware-audit-20261101` → `5a2ca5a11711e1be3dc822d6ed464e3160648c5b` (dev, main/staging)
- `pkgB-entware-lifecycle-20261101` → `27f46a3bf7218c83f76623a952e7eac38a7cb88c` (dev, main/staging)
- `pkgC-dnsmasq-20261101` → `6d22e61fe84b363c1351cdf9c59fd7575930e10a` (dev, main/staging)
- `pkgD-singbox-20261101` → `6b93a49cc455d3c302d63c02e39c8c5a9fa717e2` (dev, main/staging)
- `pkgE-components-status-20261101` → `832055b19110568bdcca90ab14eba86983519ef7` (dev, main/staging)
- `pkgF-network-cycle-20261101` → `39ec2029749c5506e77556abf0214b918eabd69d` (dev, main/staging)
- `plan-routing-sources-20261030` → `93644437eb6f6fe73e207262b671fc40b76752f9` (dev, main/staging)
- `rs1-service-ownership-20261030` → `d4a63270a32921577740034739f7fedb6fbffaa9` (dev, main/staging)
- `rs123-failure-matrix-20261030` → `020b46d590812174555abb6198786e6a4eb6d5e9` (dev, main/staging)
- `rs2-routing-state-errors-20261030` → `3f8435c165494a495c9975d3cb0174cd38952e82` (dev, main/staging)
- `rs3-service-transactions-20261030` → `aee436c625b53bbbb091f7bb6385b7946fe6a6e2` (dev, main/staging)
- `rs4-routing-measurements-20261030` → `b6148a9e11dac23dc472e96ef8c7b9b92c0a1b96` (dev, main/staging)
- `rs5-routing-audit-20261030` → `f58dd8c73278af4a57455c32f29fc9e46410f884` (dev, main/staging)
- `rs6-read-only-adapters-20261030` → `18bad8ee6db8b07cacb5b9348fe244342ca15221` (dev, main/staging)
- `rs6-stage2-claude-20261031` → `52aff7480123cc747e71d2b9db9969bd7231d2eb` (dev, main/staging)
- `rs6-stage3-observers-20261031` → `2763461bfc20a51f0725d3e538a80e4472cf5969` (dev, main/staging)
- `rs7-stage1-plan-20261031` → `d50c5d9958e3ece901b6cec6eea576b39e3edca2` (dev, main/staging)
- `rs7-stage2-journal-20261031` → `d106e6a322d67a13d899cef4efaa218df28ca063` (dev, main/staging)
- `rs7-stage3-dryrun-20261031` → `f9da844080a9f0102b08aef7116bbce6e7440fba` (dev, main/staging)

## Результат первой уборки

- Закрыты 13 старых pull requests без слияния и 12 задач как not planned. Проверено: открытых задач/PR старого поколения больше нет.
- Удалены 9 слитых ссылок; все соответствующие коммиты достижимы из оставляемых веток.
- Оставлены 65 других проверенных слитых ссылок до отдельного решения. Ветки с уникальными коммитами не удаляются. main, dev, v1.0.0 и lab/vward112-dpi сохранены.

Удалённые ссылки:
- `codex/fix40-dns-stock-chain-preview` → `94bd216e149d3d21505f5badbbe30f3d8d1d431f`
- `codex/fix40-integration-ci-only` → `9b9b3047e83081d375c12838b2b4914bd0570422`
- `fix40-2-network-recovery` → `ea7686ed095263044bcf5f11c030b3262be700dc`
- `fix40-3-panel-polish` → `70503fd270396efc3c72e196003c12203722f205`
- `fix40-4-reliability` → `93bb778e65f36832a9bd32eeacef8d807e241454`
- `fix40-5-reliability` → `3644c57c74077706ab8bd775d8221ac3660dfbb4`
- `fix40-5-signed-fixture` → `1cc23ff52e88d0d9c117d8bbf17b3b16549bab18`
- `fix40.1-portable-chooser-recovery` → `f22d95c50882852a6ee6a4cab7d73c755c8fe85f`
- `fix40.1-updater-recovery` → `dbb599524de89c7e5632f1bf6676c638bd9867a0`
