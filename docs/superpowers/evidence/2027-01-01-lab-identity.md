# Lab identity — доказательства этапа 2 / Task 5c

**Проверен только чистый синтетический Go-модуль, не изоляция ОС.**

- Эталон 1.0.27: `edb589c702ba645bcc1b7962debee60353ed61f6`.
- Этап 1 / исходная точка этапа 2: `89cb9e2a76cca28dfa6dd9fc03c65681e5bed535`.
- [План Task 5](../plans/2027-01-01-lab-identity.md) (`126d80638e047328196e399165f801c7fcbb19c9`).
- Task 5a: тесты до реализации `558e9a1567b7360810911a4f6b2aad2d9299705b`, [ожидаемый отказ компиляции](https://github.com/Ziegfe1d/VWARD/actions/runs/53098670588/job/164426405891); модель `2ae11c69d372b57c961bf52df859d55d6fc1f5b6`, [полный CI PASS](https://github.com/Ziegfe1d/VWARD/actions/runs/53099442647/job/164428870061), независимое статическое review PASS.
- Task 5b: тесты до реализации `e1e4686621103da577ba31295b8f86b063981a09`, [ожидаемый отказ компиляции](https://github.com/Ziegfe1d/VWARD/actions/runs/53100310930/job/164431629304); модель `3c124be713d6f24b2a5be046d4dc2cdf925f8bf3`, [полный CI PASS](https://github.com/Ziegfe1d/VWARD/actions/runs/53101098647/job/164434056492), независимое статическое review PASS.
- Task 5c: точный проверяемый commit `cc2848cedbcaaa4f357235653c9a0139a9c5f362`; [CI run 53101942351, job 164436670727](https://github.com/Ziegfe1d/VWARD/actions/runs/53101942351/job/164436670727) — completed/success, 01.01.2027, Go 1.25.1 Linux amd64 на GitHub Actions. SHA checkout виден в журнале.

## Выполненные проверки

| Проверка | Результат |
| --- | --- |
| `go mod verify` | PASS, all modules verified |
| ADS synthetic / исторический exact pinned Normal | PASS; SHA256 fixture OK, исторический normal 0.07 s и race 0.24 s |
| Retirement refusal | PASS (10 повторов); regression normal/race PASS |
| `go test ./...` | PASS: vward 48.341 s, dnsfilter 0.611 s, labidentity 0.007 s |
| `go test -race ./...` | PASS: vward 102.609 s, dnsfilter 4.691 s, labidentity 1.036 s |
| `go vet ./...` | PASS |
| Cross-build baseline main MIPSLE/MIPS BE/ARM64 | PASS, compile only |
| `go test ./internal/labidentity -count=10 -v` | PASS, 9 top-level tests × 10 = 90, 0.046 s, нет SKIP/FAIL в targeted log |
| `go test -race ./internal/labidentity -count=1 -v` | PASS, 9 top-level tests, 1.034 s, нет SKIP/FAIL в targeted log |
| `go vet ./internal/labidentity` | PASS (в составе отдельного targeted шага) |
| `go test -c` labidentity, 3 target ABI | PASS; только компиляция, SHA256 и readelf проверены ниже |

Полный ordinary/race CI выводит итоги пакетов без verbose: количество опциональных SKIP и их причины этим журналом не установлены. Не считаем их нулевыми. Targeted шаг выводит все исходы; SKIP/FAIL нет. Время — отчет CI, не измерение скорости физического роутера.

## ELF и SHA256 тестовых бинарников (Go 1.25.1/Linux, CGO=0)

| Цель | ELF evidence из `readelf` | SHA256 из CI |
| --- | --- | --- |
| MIPSLE `GOMIPS=softfloat` | ELF32 little endian, MIPS R3000, flags `0x50001004` cpic o32 mips32, FP ABI Soft float | `508821e783823b9efc634cd5f1b009e75520e9a0a40e0842442108548c3ea9a3` |
| MIPS BE `GOMIPS=softfloat` | ELF32 big endian, MIPS R3000, flags `0x50001004` cpic o32 mips32, FP ABI Soft float | `3feaf4eb4aa6ca513ef32ac7cfbe87062031b0482d87adf29514859eb74d6168` |
| ARM64 `GOARM64=v8.0` | ELF64 little endian, AArch64, flags `0x0` | `ceb24cf6f03acf4640769626a0dab5007dbe4bc53b896f9119930520792a502a` |

Бинарники тестов создавались в приватном временном каталоге CI, удаляемом `trap`; запусков целевых бинарников, загрузки артефактов и публикаций не предусмотрено. Список артефактов проверенного run пуст. QEMU и физическое железо не проверялись. SHA относятся только к данной сборке тестов, не к release-артефактам.

## Границы изменений и приёмки

От начала этапа 2 до `cc2848ce`: 6 commits, 6 paths: план, четыре файла `internal/labidentity/{identity.go,identity_test.go,check.go,check_test.go}`, lab-only workflow. Workflow изменён только добавлением 31 строки двух проверок; предыдущие шаги сохранены побайтово. Никаких изменений main/v1.0.0 (`c5e1f67…` / `bbfc04a…` при проверке), базового runtime, версий, зависимостей или установочных пакетов. Пакет `internal/labidentity` не подключён к основной программе.

**CI gate: PASS для чистой синтетической модели. Независимая итоговая проверка Task 5c — отдельно; данный документ не утверждает её завершение.** MODEL_CLEAR означает только отсутствие коллизий в подтверждённом синтетическом снимке. Существование реального ресурса, физическая изоляция, файловые записи, ownership, real locks, запуск процессов, сетевые/NDM операции, совместная работа на роутере, QEMU, нагрузка и установка — HOLD / не проверялись. Ни один результат не разрешает интеграцию, установку, release или promotion. Следующему этапу нужен отдельный план и проверка.
