# Инвентаризация расположения VWARD: проверенная исходная точка

База e46e182cf5ba15da1bf9d213c9f0f24ad3951e6c. Проверены 311 доступных UTF-8 исходных/тестовых/скриптовых/документных файлов (Go, sh, in, md, json, py, yml, txt и S95vward1) вне packages/sources/third_party/updates; 90 файлов с литеральными совпадениями, 0 ошибок чтения. Это поиск исходных references, не инвентаризация реального накопителя. Опубликованные архивы и исторические ссылки остаются неизменными. Совпадения по substring включают исторические bootstrap temp и workflow build-name — не runtime изменения.

| Литерал | Файлов | Строк |
| --- | ---: | ---: |
| `/opt/etc/vward-v1` | 12 | 26 |
| `/opt/share/vward-v1` | 4 | 7 |
| `/tmp/vward1` | 17 | 25 |
| `/opt/var/log/vward1.log` | 3 | 3 |
| `/tmp/vward-ads` | 2 | 7 |
| `/opt/var/log/vward-ads.log` | 1 | 1 |
| `/opt/tmp/vward-install.lock` | 4 | 4 |
| `/opt/etc/vward-reinstall.pending` | 3 | 3 |
| `/opt/bin/vward` | 8 | 17 |
| `/opt/bin/xray` | 7 | 7 |
| `/opt/etc/init.d/S95vward1` | 3 | 3 |
| `VWARD_CONFIG` | 47 | 71 |
| `VWARD_PREPARE_STATE` | 10 | 10 |

## Полные совпадения на исходной точке (файл:строки)

### `/opt/etc/vward-v1`

- `ads.go:28`
- `docs/ADS-PROFILES.md:10`
- `docs/COMMANDS.md:512,514`
- `docs/OPERATIONS.md:9,63`
- `docs/RUNTIME-LAYOUT-MIGRATION.md:9`
- `docs/archive/LIFECYCLE-UNINSTALL.md:5,12`
- `docs/archive/NATIVE-INSTALL-RECOVERY.md:9`
- `install.sh:47,59,64,68,83,85,124,125,247,261,391`
- `main.go:57`
- `reinstall.go:32`
- `router-prepare.sh:14`
- `uninstall.go:21,22`

### `/opt/share/vward-v1`

- `docs/RUNTIME-LAYOUT-MIGRATION.md:10`
- `install.sh:49,59,251,391`
- `main.go:759`
- `uninstall.go:29`

### `/tmp/vward1`

- `bootstrap.sh:7`
- `docs/RUNTIME-LAYOUT-MIGRATION.md:11`
- `install.sh:157,158,174,197,205`
- `main.go:51`
- `tests/clean_matrix.py:30`
- `tests/component_install.py:42`
- `tests/component_reinstall.py:35`
- `tests/fresh_install_receipt_resume.py:27`
- `tests/lifecycle_symlinks.py:27`
- `tests/reinstall_expected_red.py:28`
- `tests/retired_install_guard.py:32`
- `tests/upgrade_interrupt.py:18`
- `tests/upgrade_pending.py:31`
- `tests/upgrade_regression.py:17`
- `tests/upgrade_rollback.py:36`
- `uninstall.go:248,691`
- `uninstall_test.go:312,316,320,321`

### `/opt/var/log/vward1.log`

- `docs/OPERATIONS.md:10`
- `docs/RUNTIME-LAYOUT-MIGRATION.md:12`
- `main.go:51`

### `/tmp/vward-ads`

- `.github/workflows/ads-policy-refactor.yml:114,115,116,117,118,119`
- `ads.go:29`

### `/opt/var/log/vward-ads.log`

- `ads.go:30`

### `/opt/tmp/vward-install.lock`

- `docs/RUNTIME-LAYOUT-MIGRATION.md:14`
- `install.sh:50`
- `reinstall.go:230`
- `uninstall.go:253`

### `/opt/etc/vward-reinstall.pending`

- `docs/RUNTIME-LAYOUT-MIGRATION.md:14`
- `install.sh:71`
- `reinstall.go:32`

### `/opt/bin/vward`

- `S95vward1:2,9,10,12,13,15,16,19,21`
- `docs/RUNTIME-LAYOUT-MIGRATION.md:14`
- `docs/archive/LIFECYCLE-UNINSTALL.md:5,12`
- `install.sh:45`
- `tests/component_init.py:8`
- `tests/init_start.py:7`
- `tests/upgrade_interrupt.py:14`
- `uninstall.go:30`

### `/opt/bin/xray`

- `config.example.json:11`
- `docs/RUNTIME-LAYOUT-MIGRATION.md:14`
- `docs/archive/LIFECYCLE-UNINSTALL.md:5`
- `install.sh:46`
- `main.go:51`
- `reinstall.go:32`
- `uninstall.go:248`

### `/opt/etc/init.d/S95vward1`

- `docs/OPERATIONS.md:11`
- `install.sh:48`
- `uninstall.go:28`

### `VWARD_CONFIG`

- `ads_policy_gate_test.go:216`
- `ads_type_profiles_test.go:111`
- `audit_auto_ownership_offline_test.go:114`
- `auto_latency_test.go:264`
- `auto_native_io_test.go:107,175,214`
- `auto_optimization_test.go:30`
- `capacity_test.go:57,69`
- `catalogs_test.go:96,230,289,350`
- `component_state_test.go:14,61,88`
- `failover_config_test.go:11`
- `install.sh:6,361,374,377,382,383`
- `io_guard_regression_test.go:99`
- `ip_retirement_test.go:16`
- `main.go:54`
- `native_retirement_apply_test.go:61`
- `network_discover_test.go:20`
- `review_legacy_test.go:22`
- `round2_crash_test.go:76`
- `round2_faults_test.go:57,140,167,210`
- `round2_perf_test.go:184`
- `round3_intent_test.go:99,160`
- `runtime_security_test.go:162`
- `scale_candidate_test.go:224`
- `server_selection_test.go:97`
- `setup_country_test.go:227`
- `tests/ads_type_profile_cli.py:10`
- `tests/clean_matrix.py:14`
- `tests/command_reference_readonly.py:33`
- `tests/component_cli.py:10`
- `tests/component_install.py:16,17`
- `tests/component_reinstall.py:19,20`
- `tests/fresh_install_receipt_resume.py:18,19`
- `tests/iot_rules_cli.py:10`
- `tests/ip6_check_cli.py:36`
- `tests/ip_category_cli.py:33`
- `tests/lifecycle_symlinks.py:18,19,44`
- `tests/reinstall_expected_red.py:18,19`
- `tests/retired_install_guard.py:14`
- `tests/server_selection_cli.py:18`
- `tests/service_health_cli.py:57`
- `tests/smoke.py:16`
- `tests/tunnel_runtime_cli.py:30`
- `tests/vpn-fixture/vpn_async_network_external_test.go.in:95`
- `tests/vpn-fixture/vpn_control_latency_external_test.go.in:76`
- `tests/vpn-fixture/vpn_crash_status_external_test.go.in:70`
- `uninstall.go:248,691`
- `vpn_retirement_test.go:76`

### `VWARD_PREPARE_STATE`

- `router-prepare.sh:14`
- `tests/component_preflight.py:10`
- `tests/install_router.py:40`
- `tests/installer_regression.py:17`
- `tests/lifecycle_metadata_fixture.py:14`
- `tests/native_recovery_controls.py:14`
- `tests/native_recovery_matrix.py:39`
- `tests/os52_router_prepare.py:29`
- `tests/tunnel_coexist.py:17`
- `tests/vpn_owned_receipt.py:15`

## Динамические зависимости (не только литеральный grep)

- `main.go`: configPath() 54–57, loadConfig() 59–87, defaults 51, runtime control socket 107, daemon.lock 144/294, xray.json 208, usage state by configPath 319, hardware probe absolute 759; open log by c.Log 853.
- `ads.go`: static adsHome/Runtime/Log 28–30; list, custom and enabled/engine-owned references throughout; adsRequired 844 and adsStartWith 510; adsStop 577 (existing runtime ownership); public resume/halt/off logic 1521–1552. Halt refuses native dependencies, off mutates native config.
- `reinstall.go`: default Home/Journal/Xray 32, receipt 85–105, existing inspect 107–138, archive 139–160, journal 162–169 and recover 171–208, native fingerprint 210–229, lock 230 and reinstall CLI finish 285–301.
- `catalog_pending.go`: catalog-domains.pending.json 24, config-home install/router-prepare/upgrade guard 41–54; `component_state.go` install.pending 42; `ads_ownership.go` ads-owned.json 28; `vpn_retirement.go` vpn-prepare-owned 27; `catalogs.go` ip-owned.json/ip-owned-<service>.json 197–201 and config home 594; `ip_categories.go` same config home 838–876; `ip_retirement.go` 26,124; `route_list.go` config-home auto-seen.json 937, runtime domains.lock 879/912.
- `install.sh` exact references listed above plus lifecycle flow: shared lock/guard, same-version upgrade branch 217–305, fresh/reinstall stage 306–426; old installer checks existence of old config and current binary/init. Historical `bootstrap.sh` /opt/tmp/vward1-install.* is only a temp prefix. `router-prepare.sh` uses config-home pending override; `uninstall.go` fixed paths and guards are intentionally explicit.
- Runtime-only path distinctions: c.Runtime holds control socket, lock, xray.json; adsRuntime holds pid, lock, cli.lock. Ownership, usage and journals reside in config-home, not generic temporary directory. Verify before moving and never follow a foreign link.

Plan and stop conditions are in [RUNTIME-LAYOUT-MIGRATION.md](RUNTIME-LAYOUT-MIGRATION.md).
