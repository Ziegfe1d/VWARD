# Existing native tunnel inventory (этап 3a / Task 6) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development or superpowers:executing-plans. Выполнять test-first, по одной задаче с независимым review.

**Goal:** создать отдельную чистую Go-модель инвентаризации и рекомендации выбора существующего VPN-туннеля Keenetic по заранее подготовленным синтетическим сведениям. Никакого подключения к реальным интерфейсам.

**Architecture:** `internal/tunnelinventory` принимает ограниченный typed snapshot с явной ролью интерфейса и возможностью штатного маршрута, возвращает неизменяемую классификацию; второй чистый вызов сравнивает её с явным запросом пользователя либо рекомендует единственного подтверждённого кандидата. Успех — только вывод модели, не доказательство доступности, владения, фактического маршрута, права менять настройки или возможности установки.

**Tech Stack:** Go 1.25.1 / stdlib (`strings`, `sort`, `errors`, `fmt`, `testing`); целевые Linux MIPSLE/MIPS BE softfloat/ARM64. Не добавлять зависимости.

**Spec:** [согласованная спецификация](../specs/2027-01-01-fix40-rebuild-design.md), [общий план Task 6](2027-01-01-fix40-rebuild.md). Предыдущие ворота: [lab identity evidence](../evidence/2027-01-01-lab-identity.md), exact tested `cc2848cedbcaaa4f357235653c9a0139a9c5f362`, current evidence parent `087bc119a12cc2b83dbecce48bd235ffcc5108da`; независимая финальная приёмка этапа 2 подтверждена родительским агентом.

## Global constraints

- Только `lab/fix40-rebuild-on-1.0.27`; immutable эталон `edb589c702ba645bcc1b7962debee60353ed61f6`. Рабочие main/v1.0.0, VERSION, bootstrap, релизные архивы, baseline runtime/Go CLI и go.mod/go.sum неизменны.
- Только новые production-isolated Go-файлы `internal/tunnelinventory/inventory.go`, `selection.go` и их `_test.go`, lab-only CI/evidence. Ни одного вызова из main, VPN/ADS, установщика или native API. Не подключать модель к Task5 как реальное разрешение на операцию.
- Использовать исключительно заранее подготовленные синтетические typed fixtures. Не использовать `os`, `os/exec`, `net`, `syscall`, чтение env/config/реальных файлов, запуск процессов, сетевые/системные запросы, таймеры, live интерфейсы, сырой running-config, native route references, адреса, имена устройств или пользовательские данные. Все ID здесь искусственные ограниченные метки; модель не обещает санитизацию произвольного native input.
- Отсутствие знания, неоднозначность и неполный снимок дают HOLD; выбор не присваивает/не создаёт/не останавливает туннель, не меняет чужую конфигурацию, маршруты, параметры провайдера и не доказывает клиентский путь. Никаких внешних probes, реальных устройств, release/публикаций/deployment/force push.
- Условия выхода: targeted tests + repeat/race/vet, все существующие baseline CI gates, компиляция отдельных тестовых бинарников для трёх ABIs в lab CI (без исполнения/публикации). Независимые spec/quality review и commit-scoped evidence.

## Source recon (immutable references)

- Старый Fix40.5 `d4c9f78f67be7039fb22bf7f687595afffbba358`, [INSTALL §8](https://github.com/Ziegfe1d/VWARD/blob/d4c9f78f67be7039fb22bf7f687595afffbba358/docs/INSTALL.md#8-параметры-устройства): обнаружение по типу, исключение подключения провайдера (в том числе PPTP/L2TP), при одном туннеле автоматический выбор. При нескольких старая версия пыталась выбрать единственный с указаниями из штатных route object-group/ip route, иначе требовала явный выбор. Здесь та неявная ветка **отложена**: никаких route references в модели; если подтверждённых кандидатов несколько, всегда явный выбор. Проверка возможности аккуратно восстановить этот старый приоритет возможна позднее отдельно с native ownership/readback и тестами.
- Текущий `network_discover.go:18–109`: `nativeInterface` и существующий parser штатных верхнеуровневых id/name/kind/state/link/security/global/address/mask, повторные поля и id отвергаются; `:144–191` активный default route должен быть однозначным, providerKind ограничен. Это read-only recon, а не новый источник данных для модели.
- `tunnel_guard.go:16–19,362–409`: уже есть локальная диагностическая проверка, без дополнительного polling и изменения маршрутов; `tunnel_wan_matrix_test.go:12–44` проверяет исключение VPN из выбора WAN и сохранение явно заданного WAN. `docs/OPERATIONS.md:12–14`: штатные WireGuard/OpenVPN/SSTP не создаются и не меняются VWARD; текущая проверка `tunnel check` не измеряет клиентский путь.
- Не выводить роль, владение или поддержку маршрута из имени интерфейса, типа, label, default-route либо state сами по себе. Например, PPTP/L2TP может быть подключением к ISP, OpkgTun может быть собственным или внешним, Proxy не означает автоматически штатно доступную маршрутизацию. Поздний адаптер должен доказать признаки отдельно; до этого модель принимает их как явно заданные синтетические факты.

## Review focus

1. Названия/типы изменены, casefold duplicate или malformed record, неизвестная роль и неполный снимок: HOLD, никогда не выбирать по префиксу/подстроке/непроверенному предположению.
2. PPTP/L2TP провайдера, собственный VPN и LAN исключены даже при похожем type/name; неопределённое владение не присваивается.
3. Несколько подтверждённо настроенных кандидатов (включая inactive) требуют явного выбора; неизвестное состояние/роль/способность даже при explicit выбора не обходится. Никаких route priority/fallback.
4. Ограничения размера, фиксированные диагностики, приватное состояние/copy, порядок и параллельное чтение. Никаких данных реального пользователя в отчёте.
5. MODEL_SELECTED — только рекомендация чистой модели, не доступность на физическом роутере и не команда. Нет изменяемых глобальных переменных, разрешения на запись или native вызовов.

## Task 6a — deterministic sanitized inventory

**Files:** Create `internal/tunnelinventory/inventory_test.go`, `internal/tunnelinventory/inventory.go`.

**Interfaces:**

```go
type Role string
const (
    RoleProvider Role = "provider"
    RoleLAN Role = "lan"
    RoleOwnVPN Role = "own-vpn"
    RoleExistingVPN Role = "existing-vpn"
    RoleOther Role = "other"
    RoleUnknown Role = "unknown"
)
type LinkState string
const (StateUp LinkState = "up"; StateDown LinkState = "down"; StateUnknown LinkState = "unknown")
type Capability string
const (CapabilityYes Capability = "yes"; CapabilityNo Capability = "no"; CapabilityUnknown Capability = "unknown"; CapabilityNA Capability = "na")
type Family string
const (
    FamilyWireGuard Family = "wireguard"
    FamilyAmneziaWG Family = "amneziawg"
    FamilyOpenVPN Family = "openvpn"
    FamilySSTP Family = "sstp"
    FamilyPPTP Family = "pptp"
    FamilyL2TP Family = "l2tp"
    FamilyIPsec Family = "ipsec"
    FamilyProxy Family = "proxy"
    FamilyOpkg Family = "opkg"
    FamilyOther Family = "other"
    FamilyUnknown Family = "unknown"
)
type Record struct {
    ID, NativeType string
    Role Role
    State, Link LinkState
    NativeRoute Capability
}
type Snapshot struct { Complete bool; Interfaces []Record }
type Entry struct {
    ID string
    Family Family
    Role Role
    State, Link LinkState
    Candidate, Ready, Uncertain bool
}
type Inventory struct { complete bool; entries []Entry; valid bool }
func Build(Snapshot) (Inventory, error)
func (Inventory) Entries() []Entry
```

**Contract:** Build works only on typed local fixture input: max 128 records, check bound before traversal. ID byte length 1..64, starts ASCII letter and consists of ASCII letters/digits/underscore/hyphen/slash; slash has no path meaning but empty slash segments (trailing/doubled) rejected. NativeType byte length 1..32, starts ASCII letter, allowed letters/digits/underscore/hyphen only; explicit unknown is accepted, blank invalid. No trim, Unicode, whitespace, dots or control characters in ID/type. Unknown roles/states/capabilities must be explicitly specified or malformed; no empty-to-default inference. Duplicate IDs case-insensitively rejected (even if other fields differ). Contradictory Role/Capability invalid: provider/LAN/own-vpn/other require capability NA; unknown role requires capability Unknown; existing-vpn requires Yes, No or Unknown. State and link both independently explicit; mixed Up/Down is not ready, not a syntax error. ErrHold sentinel `errors.New("HOLD: tunnel inventory not confirmed")`, wrap only fixed reason strings `snapshot-limit`, `invalid-record`, `duplicate-id`; never echo raw input. Invalid input returns zero Inventory, no partial result.

Type recognition is exact and ASCII case-insensitive, not by ID/name: WireGuard, AmneziaWG, OpenVPN, SSTP, PPTP, L2TP, IPsec/IKE/XFRM → normalized IPsec, Proxy, OpkgTun/OpkgTap → normalized Opkg. Type `unknown` → FamilyUnknown; any other valid type → FamilyOther (don't retain arbitrary raw type). Classification precedence:
- confirmed provider/LAN/own-vpn/other roles excluded regardless of kind/state; Candidate=false, Ready=false, Uncertain=false. No inference from default route.
- unknown role always Uncertain, not a candidate.
- existing-vpn with unknown/other family or UNKNOWN capability is Uncertain and not a candidate. Recognized family + known capability No is excluded. Recognized + Yes is a configured Candidate even if down. Unknown presentation state or link makes this candidate Uncertain (Ready=false); otherwise Ready iff both Up.
- Incomplete snapshot may produce display-only Inventory, never select. Empty complete snapshot is valid virtual evidence, zero candidates. Entries sorted by ASCII lowercased ID, exact original synthetic ID preserved. Build never mutates caller's input; Entries returns defensive slice copy; inventory zero value invalid.

**Tests first:** `TestBuildClassification`: table of confirmed external recognized families, mixed-case type names and unrelated IDs; provider PPTP/L2TP, LAN/OwnVPN excluded (own OpkgTun is not adopted); external OpkgTun only candidate with confirmed role + cap Yes; Proxy with unknown capability, unknown role and unsupported family uncertain; explicit route No excluded; both states Up ready, Down/mixed not; unknown state uncertain; exact sort/order, no mutation. Do not equate role with type/default route. `TestBuildRejectsInvalid`: invalid/missing/oversized values, non-ASCII, whitespace/control, empty slash segments; enum mismatch; duplicate casefold ID; 128/129 bounds; incomplete/empty complete display-only semantics; all errors `errors.Is(err,ErrHold)`, zero partial result and fixed diagnostic text. `TestInventoryDefensiveCopyAndConcurrent`: mutate returned slice, original unchanged; 32 read-only goroutines Build + Entries on same fixture, deterministic results; input unchanged. `go test ./internal/tunnelinventory -run '^TestBuild|^TestInventory' -count=1` before implementation → compile failure for missing definitions only (actual lab CI fallback if local workspace unavailable, do not claim local FAIL).
- [ ] Write and commit tests first, confirm intended red on exact test-only commit.
- [ ] Implement exactly the contract above with pure Go; no extra role detection/routing/OS code.
- [ ] Run ordinary and race tests; independent review and actual CI PASS before next task. Exact readback and only these two files; parent HEAD check, no force.

## Task 6b — explicit selection over verified fixture roles

**Files:** Create `internal/tunnelinventory/selection.go`, `selection_test.go`.

**Interfaces:**

```go
type Choice struct { ID string } // empty = auto; nonempty = exact fixture ID
type Status string
const (Hold Status = "HOLD"; ModelSelected Status = "MODEL_SELECTED")
type Result struct { Status Status; Reason string; ID string }
func Select(Inventory, Choice) Result
```

**Contract:** no mutation. Output ID only on MODEL_SELECTED. Fixed reasons in precedence order:
1. `invalid-inventory` (zero value);
2. `incomplete-snapshot`;
3. `unknown-evidence` if any uncertain entry, even with explicit choice;
4. `invalid-choice` for nonempty ID failing same ID grammar;
5. exact explicit lookup, if absent `not-found`, present but noncandidate `not-candidate`, candidate not Ready `not-ready`;
6. empty Choice auto branch: no candidates `no-candidate`; >1 configured candidate even with all but one down `multiple-candidates`; unique candidate not Ready `not-ready`;
7. `model-selected` only for confirmed candidate Ready, return exact fixture ID.

All except model-selected have HOLD + empty ID. Explicit selection case-sensitive exact original ID; no case-folded match, prefix/partial alias, fallback, route-reference inference or implicit own-VPN adoption. Unknown/incomplete never overridden. Configured known multiple require explicit selection rather than old Fix40.5 route-reference preference, deliberately deferred. This is not a request to operate on an interface. No additional program process, persistence, route metadata or actual device access.

**Tests first:** `TestSelectAutoOne`: one ready candidate with confirmed provider/LAN/own/other entries -> MODEL_SELECTED exact ID; no candidate -> HOLD. `TestSelectMultipleRequiresExplicit`: 2 configured candidates (one down) auto HOLD; exact choice of ready succeeds, choice down holds. `TestSelectExactIDAndReadiness`: wrong/unknown/case-variant/partial/invalid ID; selecting known provider/LAN/OwnVPN/noncapable/down/mixed state HOLD; error reasons and empty ID exact. `TestSelectUnknownIncompleteAndDown`: zero inventory, incomplete empty/positive snapshot, unknown candidate role/capability/state/type, unknown role not in candidate set -> HOLD even explicit; known provider with down state does not become candidate nor block a known ready one. Unique configured down HOLD. `TestSelectOrderIndependenceAndConcurrent`: permutations of input and 32 readers produce identical result; unchanged snapshot and returned Entries copies; errors/results do not contain raw fixture text beyond selected synthetic ID. Run `go test ./internal/tunnelinventory -run '^TestSelect' -count=1` before implementation, expected undefined selection symbols (CI fallback).
- [ ] Write/commit tests, verify intended red.
- [ ] Implement exact contracts, bounded scan <=128 records, no OS access.
- [ ] Ordinary/race test and independent review, only new allowed files, actual CI PASS.

## Task 6c — independent phase gate and evidence

- [ ] Verify exact current head and compare from pre-task `087bc119...`: only this plan/new pure Go package/tests/lab CI/evidence allowed. Main/v1.0.0 exact refs unchanged. No integration with baseline CLI/application.
- [ ] Targeted `go test ./internal/tunnelinventory -count=10`, `go test -race ./internal/tunnelinventory -count=1`, `go vet ./internal/tunnelinventory`; verify actual results and skip counts. Preserve prior lab exact pinned ADS normal/race, retirement fixture gate, identity model targeted gates, module verify, full ordinary/race/vet and three baseline target builds. No changes to production workflow.
- [ ] Since this package is not imported by main, additionally cross-compile its tests: `GOOS=linux CGO_ENABLED=0 GOARCH=mipsle GOMIPS=softfloat go test -c ./internal/tunnelinventory`; equivalent MIPS BE `GOARCH=mips` and ARM64 `GOARCH=arm64 GOARM64=v8.0`, output per target only in temporary lab CI locations (-o). Verify SHA256 and ELF class/endianness/ABI if tools available; no execution of production binary, no QEMU unless separately reviewed pure test-only invocation. No artifact upload/cache/public release.
- [ ] Fresh independent spec + quality review of exact delta and CI proof. No claims of actual native discoverability, physical isolation, real connection status, provider route or ability to change native settings. Existing physical 1.0.27 independent.
- [ ] Record tested SHA, job links, every actual PASS/FAIL/SKIP/BLOCKED, static/host/crosscompile limits, unchanged main/dev in `docs/superpowers/evidence/2027-01-01-tunnel-inventory.md`; evidence-only commit on lab after verification. Parent head checked, no force. Phase gate PASS only for pure fixture model.
- [ ] Later CLI integration is a separate task: design/review bounded local read-only native snapshot collector and sanitizing adapter, provenance/ownership/capability and identity verification, ambiguity HOLD. No native writes, route migration, restart/deploy or actual user data in this phase; real router remains untouched pending separate validation and authorization.
