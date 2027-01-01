# Lab identity (этап 2 / Task 5) — Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development or superpowers:executing-plans. Выполнять test-first, по одной задаче с независимым review.

**Goal:** создать отдельную чистую Go-модель экспериментальной идентичности, не связывая её с реальным Keenetic, ядром, установщиком или запуском процессов.

**Architecture:** `internal/labidentity` формирует типизированный план ресурсов из явного синтетического root, идентификатора сессии, состава компонентов и явных портов-фикстур. Второй чистый вызов оценивает план относительно полного синтетического снимка. Успех означает только непротиворечивость модели, не право на запись или запуск. Никаких внешних действий.

**Tech Stack:** Go 1.25.1 / stdlib (`path`, `strings`, `errors`, `fmt`, `testing`); целевые Linux MIPSLE/MIPS BE softfloat/ARM64. Не добавлять зависимости.

**Spec:** [согласованная спецификация §4.1](../specs/2027-01-01-fix40-rebuild-design.md), [общий план Task 5](2027-01-01-fix40-rebuild.md). Предыдущие ворота: [baseline CI](../evidence/2027-01-01-baseline-ci.md), проверен `dc3f26ec8da5762e82e81481d2110ee97e2c88af`; current parent `89cb9e2a76cca28dfa6dd9fc03c65681e5bed535`.

## Global constraints

- Только `lab/fix40-rebuild-on-1.0.27`; immutable эталон `edb589c702ba645bcc1b7962debee60353ed61f6`. Рабочие main/v1.0.0, VERSION, bootstrap, релизные архивы, baseline Go runtime и go.mod/go.sum неизменны.
- Только новые файлы `internal/labidentity/identity.go`, `internal/labidentity/check.go` и их `_test.go`, плюс документация/evidence при необходимости. Ни одного вызова из `main`, ADS/VPN или установщика. Не запускать существующий main/CLI в лабораторном режиме.
- Модель исключительно синтетическая. Не использовать `os`, `os/exec`, `net`, `syscall`, чтение env/config, filesystem probes, создание каталогов, PID/сокетов, открытия портов, чтение реального native state. В тестах только литеральные строки, локальные структуры и при необходимости исключительно `t.TempDir()` (для модели не требуется). Не добавлять новый runtime.
- Отсутствие знания, неоднозначность и конфликт дают HOLD; отсутствие файла в неполном снимке не считается доказательством доступности ресурса. Ни одной операции присвоения ресурсов. Не заявлять изоляцию ОС, владение, atomic lock или разрешение на установку.
- Go target build + обычный/race/vet/mod verify и содержательные targeted tests. Никаких публикаций, package artifact, deployment, release, физического теста, force push.

## Baseline inventory (read-only сверка исходников)
- `main.go:22–57`: version 1.0.27, config `/opt/etc/vward-v1/config.json` (env override VWARD_CONFIG), VPN runtime `/tmp/vward1`, log `/opt/var/log/vward1.log`, probe 17801; имена opkgtun0/OpkgTun0/Auto_Domains. В исходнике control.sock, daemon.lock и xray.json привязаны к runtime.
- `ads.go:28–45`: ADS config `/opt/etc/vward-v1/ads`, runtime `/tmp/vward-ads`, log `/opt/var/log/vward-ads.log`, 8 native профилей `VWARD_ADS*`, порты 15353–15360, pid в runtime.
- `install.sh`: binaries /opt/bin/vward, /opt/bin/xray; S95vward1, /opt/share/vward-v1, /opt/tmp/vward-install.lock. Это reserved inventory, не targets для эксперимента. Не менять их, не наследовать baseline environment defaults; legacy version contract остаётся прежним.

## Review focus
1. Путь похож на чистый, но не canonical POSIX (dot, двойной slash, traversal, backslash, управляющий символ) — HOLD до формирования плана.
2. Неявные/неизвестные параметры и нулевой value — HOLD; ни одного значения production по умолчанию.
3. Alias/symlink/foreign/unknown даже при совпадающем имени — HOLD. Лексическая проверка не доказывает physical identity; входные сведения являются только fixture.
4. Пересечение планов по path hierarchy, одинаковой label (case-insensitive) либо port number — HOLD. Соседние префиксы без boundary не считаются пересечением.
5. Параллельная оценка одного snapshot без общей записи и без TOCTOU обещаний; не выбирать порт, не создавать реальный lock.

## Task 5a — typed scope and deterministic synthetic plan

**Files:** Create `internal/labidentity/identity_test.go`, `internal/labidentity/identity.go`.

**Interfaces**:
```go
type Mode string
const (All Mode = "all"; VPN Mode = "vpn"; ADS Mode = "ads")
type Request struct {
    FixtureRoot string
    RunID string
    Mode Mode
    ProbePort uint16
    ADSPorts [4]uint16 // BASE, TV, MOBILE, IOT; fixed index
}
type Kind string // path, label, port
const (Path Kind = "path"; Label Kind = "label"; Port Kind = "port")
type Resource struct {
    Kind Kind
    Name string // fixed logical role, not imported raw text
    Value string // canonical path or label; empty if port
    Number uint16 // nonzero only for port
}
type Plan struct { request Request; resources []Resource }
func Build(req Request) (Plan, error)
func (p Plan) Resources() []Resource
```
`Plan` zero value invalid; no exported mutable state. `Resources` returns defensive copy, ordered as documented below. Build error returns zero plan; no partial plan. All invalid returns a sentinel `ErrHold = errors.New("HOLD: lab identity not confirmed")` (wrap bounded fixed reason only, no raw input echo). `Plan` stores a copy of request; no package mutable state.

Contract:
- `FixtureRoot` must be a **synthetic POSIX path** matching exactly `/tmp/vward-lab-test-<id>`, one suffix component, where suffix grammar is same as RunID: ASCII lower-case alphanumeric start/end, internal lower-case alphanumeric/hyphens, 1..24 chars. Root ≤ 48 bytes and path.Clean(root)==root. No Windows/native cwd conversion, dot traversal, whitespace, NUL or Unicode; reject invalid bytes before normalization. Representation is platform-independent (Go path, not host filepath); not a real temporary directory capability.
- `RunID` same ASCII grammar above. All component values explicitly supplied as constants from Mode. Unknown/empty never maps to all. Ports explicitly supplied, nonprivileged 1024..65535; 15353..15360 and 17801 are reserved baseline and must never be accepted. If VPN enabled require ProbePort; otherwise exactly 0. ADS enabled require four distinct nonzero ports; otherwise all exactly 0. All enabled ports mutually distinct. No dynamic port selection.
- Plan common resources in order: `root` path FixtureRoot + "/" + RunID; `config` path root+"/config"; `runtime` root+"/runtime"; `logs` root+"/logs"; `package` label "vward-lab-"+RunID. VPN/all append in order `vpn-runtime` path root+"/runtime/vpn"; `vpn-socket` path same+"/control.sock"; `vpn-pid` path same+"/pid"; `vpn-log` path root+"/logs/vpn.log"; `vpn-process` label "vward-lab-"+RunID+"-vpn"; `vpn-probe` port. ADS/all append in order `ads-config` path root+"/config/ads"; `ads-runtime` path root+"/runtime/ads"; `ads-pid` path same+"/pid"; `ads-log` path root+"/logs/ads.log"; `ads-process` label prefix+"-ads"; four alternating `ads-profile-base/tv/mobile/iot` label prefix+"-ads-"+kind and `ads-port-base/tv/mobile/iot` port. Logical names only; not validated or usable native profile IDs, not settings for NDM or OS process.
- Ports here are numeric fixture labels only, not reservations. Namespace length is bounded by validated root and RunID. Resource count 5 (common), 11 VPN, 18 ADS, 24 all. Internal intentional parent/child paths are allowed within a single plan as generated. No caller-supplied arbitrary child path.

- [ ] Write failing tests first. `TestBuildModeResources`: table for fixture root "/tmp/vward-lab-test-suite", RunID "case-1"; VPN probe 20001; ADS [20002,20003,20004,20005]; build All/VPN/ADS with absent-component ports zero, assert exact names/kinds/values/order/count 24/11/18, explicit distinctness, case-sensitive grammar. `TestBuildRejectsInvalidInput`: table of bad roots (empty, /, /opt, /tmp/vward1, /tmp/vward-ads, relative, sibling, dot/slash, escaped path, NUL, whitespace, uppercase, Unicode, overlong), bad RunID, invalid Mode, zero/missing/extra ports, reserved/privileged/duplicate ports. Assert errors.Is(ErrHold) and zero returned resources, bounded diagnostic. `TestResourcesDefensiveCopy`: mutate returned slice, call again; original intact. `TestBuildConcurrentDeterministic`: 32 independent goroutines Build + Resources same input; equal results; no shared global mutation.
- [ ] Run `go test ./internal/labidentity -run '^TestBuild|^TestResources' -count=1`; expected pre-implementation compile FAIL for missing definitions only. If unavailable locally, record status and use branch-only lab CI for actual tests, not claim local FAIL.
- [ ] Implement the exact API in identity.go. Fixed validated canonical roots, deterministic construction, no OS accesses. No additional policy or runtime integration.
- [ ] Repeat tests normal + race; assertions exact and independently reviewed before next task. Commit only identity.go/test to experimental branch. Confirm parent HEAD and no force.

## Task 5b — read-only comparison with explicit fixture inventory

**Files:** Create `internal/labidentity/check_test.go`, `internal/labidentity/check.go`.

**Interfaces**:
```go
type Observed struct {
    Resource Resource
    Present bool // absent is explicit only
    Known bool
    IdentityConfirmed bool // supplied by synthetic fixture only
    Alias bool // fixture marks unknown identity/symlink/foreign alias
}
type Snapshot struct {
    Complete bool // fixture author guarantees enumerated scope
    Observed []Observed // max 256
}
type Status string
const (Hold Status = "HOLD"; ModelClear Status = "MODEL_CLEAR")
type Result struct { Status Status; Reason string }
func Check(p Plan, s Snapshot) Result
```
Contract: return exactly `MODEL_CLEAR` only if plan valid (rebuild from its private request and compare the bounded canonical resources element-for-element; zero/mismatching Plan → invalid-plan) and complete snapshot valid, every resource of the plan has no conflict, and no unknown/alias/contradictory observation. `MODEL_CLEAR` is never "safe to deploy" or "free in OS". Reasons fixed enum strings: "invalid-plan", "incomplete-snapshot", "snapshot-limit", "invalid-observation", "unknown-identity", "resource-conflict", "model-clear". Bounds checked before iteration; max 256 observations, max 256 bytes per value, 1..64 byte observation Name (ASCII [A-Za-z0-9_-], metadata only, never reflected); invalid or contradictory flags HOLD. Present=false requires Known=true, IdentityConfirmed=false, Alias=false; present=true requires Known and IdentityConfirmed and no Alias. Unknown or alias always HOLD, regardless of unrelated scope; empty complete snapshot is valid virtual fixture only. Incomplete empty HOLD. No duplicate entries (even absent, casefolded labels, same port or same canonical path); duplicates are inconsistent evidence → HOLD. Observation Resource validation: kind known, port has Number>0 and Value empty; path has Number=0, canonical slash-absolute printable ASCII, no dot/empty/backslash/unsafe segment (fixed grammar [A-Za-z0-9._-], no "."/".."), at most 256 bytes; label Number=0, bounded ASCII [A-Za-z0-9_-], 1..64. Path root "/" can represent collision with everything. Unknown observations are not silently discarded.
- Pure collision logic on known present observations: compare same kind only. Paths equal or component-boundary ancestor/descendant (not substring); labels compare ASCII case-insensitively; ports number equals regardless protocol. Any matching present resource becomes HOLD regardless of apparent name or identity. Disjoint observed present resources clear only at model level. Explicit absence cannot override conflicting presence. No reuse even if identity confirmed. Compare candidate against distinct previous synthetic plan by representing its complete present inventory in Snapshot; no global reservation.
- [ ] Write failing tests. `TestCheckCompleteDisjoint` empty complete fixture and disjoint known entries → MODEL_CLEAR, reason model-clear, snapshots unchanged. `TestCheckUnknownOrIncomplete` incomplete, zero plan, unknown present/absent, alias true, unconfirmed present and malformed flags each HOLD with fixed reason. `TestCheckCollisions` exact, ancestor and descendant, sibling-prefix noncollision, label casefold, port same; present vs absent and duplication contradictions; two independently built plans sharing same labeled resources or ports HOLD. `TestCheckMalformedAndBounds` invalid kinds/paths/label/number, oversized strings/257 observations, zero metadata invalid; 256 valid observations model-clear if disjoint. `TestCheckConcurrentReadOnly` 32 goroutines check fixed immutable fixture and compare expected results; no change to passed plan/resources/snapshot. No actual FS/network or native operations.
- [ ] Run `go test ./internal/labidentity -run '^TestCheck' -count=1` before implementation (missing symbols expected, or record local BLOCKED). Implement check.go strictly pure, bounded <=24*256 comparison plus small duplicate map. Do not query or lock anything. Never alter caller's slices. Run ordinary/race targeted tests; review proof fixture-only.
- [ ] Commit only check.go/test to lab, ensure no production files changed. No claims of actual alias detection, symlink resistance, process ownership, or cross-process mutual exclusion: synthetic flags are inputs. Task 9 later requires separate real isolation/ownership validation in fixtures, never omitted.

## Task 5c — phase gate and evidence

- [ ] Read back candidate exact commit/compare from pre-task `89cb9e2a...`; only plan/new pure package/tests/evidence allowed. Confirm previous main/v1.0.0 refs unchanged.
- [ ] Run targeted `go test ./internal/labidentity -count=10`, `go test -race ./internal/labidentity -count=1`, `go vet ./internal/labidentity`; if local unavailable use separate lab workflow targeted step, no skipping actual assertions; reuse verified read-only branch CI, no changes to production workflow. Existing full CI including pinned tests remains mandatory. `go mod verify`, `go test ./...`, `go test -race ./...`, `go vet ./...`, existing 3 cross-build targets. Since the pure package is **not imported** by existing main, additionally cross-compile the package tests with `go test -c ./internal/labidentity` for each GOOS=linux CGO_ENABLED=0 target (MIPSLE/MIPS BE GOMIPS=softfloat/ARM64 GOARM64=v8.0), temp-only outputs, no upload. Record actual SHA256/ELF headers if tools available; no execution of production binary. Host only unless QEMU actually available and test-only invocation reviewed.
- [ ] Independent reviewer checks spec and quality: all reasons/validations and test coverage; no extra dependencies, OS or network calls, no production usage or changed runtime programs. No false proof of physical isolation.
- [ ] Record exact tested commit, actual step outcomes and skip reasons in `docs/superpowers/evidence/2027-01-01-lab-identity.md` only after review. Stage accepted means pure model verified; still HOLD for real install, routing, native settings, lifecycle, co-existence or actual locks. Next stage requires separate detailed plan. No promotion or package release.
