# VWARD 2.0.0 — Task 8: Go panel and supported configuration transfer implementation plan

> **For agentic workers:** REQUIRED SUB-SKILL: use superpowers:subagent-driven-development or superpowers:executing-plans task-by-task. Checkbox steps are the acceptance sequence.

**Goal:** A compact familiar VWARD panel and a bounded, typed configuration transfer preview, using synthetic data only.

**Architecture:** Pure Go config-transfer validation and preview; a separate in-process Go HTTP handler for synthetic read-only views. Embed HTML/CSS/JS for presentation only, no listener, no deployment, no additional daemon/process/scheduler or runtime integration.

**Tech stack:** Go 1.25.1 stdlib, `net/http`, `net/http/httptest` recorder, `html/template`, `embed`, `encoding/json`, plain CSS and minimal JS. No third-party UI framework, dependencies, CDN, old CGI or shell backend.

**Spec:** [Rebuild design](../specs/2027-01-01-fix40-rebuild-design.md), phase 4; [overall implementation plan](2027-01-01-fix40-rebuild.md), Task 8. Prior accepted Task7c gate: [evidence](../evidence/2027-01-01-diagnostic.md), exact lab base `1d1cc3966071da3e5d048cb05c93c8173ca8af59`. Independent Task7c approval confirmed by parent before this plan.

**Visual reference:** Fix 40.5 immutable `d4c9f78f67be7039fb22bf7f687595afffbba358`, [index](https://github.com/Ziegfe1d/VWARD/blob/d4c9f78f67be7039fb22bf7f687595afffbba358/web/index.html), [CSS](https://github.com/Ziegfe1d/VWARD/blob/d4c9f78f67be7039fb22bf7f687595afffbba358/web/assets/vward-console.css). Adopt familiar title bar, floating rounded navigation, compact labelled value panels, blue accent, 44 px controls, light/dark; do not copy old CGI execution code or revive its processes. Baseline 1.0.27 configuration type in main.go and failover validation in failover.go (immutable `edb589c702ba645bcc1b7962debee60353ed61f6`) are semantic reference only.

## Global constraints

- Only branch `lab/fix40-rebuild-on-1.0.27`. Plain 2.x numbering for future Dev, no VERSION change; Stable/main and v1.0.0 unchanged. No release, installer, package, update, PR, publication or router actions.
- Only typed synthetic values and fixed labels. Do not collect/process actual user configuration, logs, status, addresses, identifiers, credentials, subscriptions, server names, hostnames, raw files, or secrets. No config files read or written, even in UI demo. Do not add a file chooser, real upload/download/export, file saving, or apply action.
- No network listener, real authentication mechanism, real router access, network probes, filesystem adapter, routes/policies/DNS modification, runtime adapters or background operations. Use `httptest.NewRecorder` / `httptest.NewRequest`, not `httptest.Server`. Embed assets; no browser polling or timer-driven refresh; output derived solely from validated synthetic fixtures. A request access decision in tests is not real authentication.
- No arbitrary command/path/key dispatch; no shell, CGI, runtime imports, environment access, hidden defaults, extra process/agent/cron, or additional dependencies. Preserve all prior CI gates.
- Test-first per stage: write tests, observe expected red at exact commit, implement minimally, exact green normal/race/vet, independent static spec/quality review; next stage starts only after gate. Parent verifies branch before each fast-forward, no force.
- Strict semantic honesty: unavailable/unknown/disabled/not installed/known zero distinct; backend status is not actual client VPN path, conflict snapshot not measured routing, pending not applied, event counts not actual logs. LAB status visible everywhere. No performance guarantee or claim of 64/128 MB support.

## Review focus

- Partial transfer cannot reset unselected sections; preview must not invent current values.
- Unexpected keys, duplicate members, null and unsupported fields must HOLD with fixed errors, never echo input.
- Default-denied synthetic handler cannot accidentally authenticate based on caller-controlled input.
- Unknown observations/pending/empty-complete events remain semantically distinct, including in the visual panel.
- Oversized/cancelled/concurrent requests are bounded and non-mutating; no route, menu item or control implies a real apply operation.

## Task 8a — pure supported config transfer

**Files:** create `internal/configtransfer/model.go`, `model_test.go`, `json.go`, `json_test.go`. No existing source changes.

**Interfaces:** `Decode([]byte) (Transfer,error)`, `(Transfer).JSON() ([]byte,error)`, `Preview(current,candidate Transfer) (PreviewResult,error)`, `(PreviewResult).JSON() ([]byte,error)`. Transfer and PreviewResult use private immutable fixed-size model, no mutable references; zero value invalid. Fixed non-sensitive `ErrHold`. No I/O. Wire schema 1 with one or both explicit sections; fields fixed:
- `components` section with sole `intent` enum `all`, `vpn`, `ads` (intent, not actual installed state).
- `failover` section with exactly `auto_server` bool, `auto_country` bool, `max_health_latency_ms` uint16. Must provide all three fields if section selected; country switching requires server switching, latency 0 (disabled) or inclusive 100..5000. These constraints match verified baseline `validateFailover`. No country/server/subscription/native names/ports/paths/domain rules/IPs/URLs/health-service identities.

Wire documents and preview output max 4 KiB each. JSON top-level keys exactly `schema` plus selected section(s). Reject missing schema, unsupported schema, unsupported keys anywhere, duplicate members, null, wrong types, missing required member, bad enum/range, trailing token, no sections, overlong input. Do not echo values or unknown field names. Decode fixed allowlist rather than free-form map or arbitrary config model. Canonical fixed key order, independent bytes. Preview compares candidate's selected sections against current fixture only: absent current section => HOLD, omitted candidate section => untouched, no implicit defaults, no actual mutation. If effective component intent is ADS-only, changing failover settings => HOLD; do not silently clear pre-existing unrelated preferences. Preview contains only fixed field labels and typed before/after values, deterministic changed/unchanged entries, explicit preview-only scope; no unbounded payload.

- [ ] Write `TestTransferRoundTrip`, `TestTransferRejectsInvalid` (include 99/100/5000/5001/0, auto_country without auto_server, duplicate keys and null), `TestTransferOnlyAllowlist`, `TestTransferBoundsAndDeterminism` (zero value invalid, exact canonical bytes, max bytes, independence), `TestPreviewSectionIsolation`, `TestPreviewNoopAndConflict` (ADS-only, missing current), `TestPreviewConcurrentReadOnly`. Add ReportAllocs benchmarks for Decode and Preview with synthetic fixtures.
- [ ] Verify missing symbols expected red before implementation.
- [ ] Implement typed model, strict parser and deterministic preview only. No package importing runtime, system APIs or file/network access.
- [ ] Run `go test ./internal/configtransfer -count=10`, `go test -race ./internal/configtransfer`, `go vet ./internal/configtransfer`; all PASS. Review exact changed paths and semantics before next task.

## Task 8b — embedded read-only synthetic panel

**Files:** create `internal/console/handler.go`, `handler_test.go`, `assets/index.html`, `assets/panel.css`, `assets/panel.js`, `assets_test.go`.

**Interfaces:** `NewSyntheticHandler(report diagnostic.Report, events diagnostic.EventSummary, allow func(context.Context) bool) (http.Handler,error)`. The callback is an injected synthetic access decision only (nil/false means deny); no real auth mechanism; never derive trust from request headers, cookies, URI/query/body or untrusted fields. In tests use trusted test context or fixed false, not a bypassing header. No `http.Server`, listener, network socket, OS accesses, runtime/status callbacks, background work. Validate model using their existing JSON methods; invalid fixture => fixed HOLD. Route allowlist only GET `/`, `/assets/panel.css`, `/assets/panel.js`, `/api/v1/report`, `/api/v1/events`. Exact paths, reject unsupported query/method, fixed short errors, no redirects, no raw error text. All requests default-denied, including assets; valid synthetic responses no-store with explicit content types and safe default browser headers; no external resources. Respect pre-cancelled request contexts. No runtime credentials, login screen or authentication claim.

Use server-rendered fixed typed view of sanitized diagnostic JSON (allowlisted fields, no dynamic maps/untrusted strings); Go determines labels/status and context; template autoescaping. No duplicate data collection/validation business logic in JS. JS limited to theme tab/section presentation, no polling or background fetch, no data storage beyond optional theme. No browser actual upload/export/download. Render one compact page with navigation to real read-only sections only: Обзор, VPN, Маршруты, ADS/DNS, Система/Журнал (combine to fit 320px, accessible navigation labels), no dummy action controls or unused menu sections. Visible LAB / Синтетические данные / Только чтение, not installed vs disabled vs unavailable vs unknown labels; known zero displays 0, incomplete event summary displays unknown, no exact event times. Show backend state, not actual path, with short explanatory label. Event counts explicitly synthetic not raw journal. Amber helper plain contextual hint only; no permanent training block, duplicate buttons or action suggestions. Normal theme and dark theme use familiar compact cards, sticky title bar and rounded navigation; master CSS, no feature duplication.

- [ ] Write `TestConsoleDefaultDeny` (incl assets and untrusted headers), `TestConsoleAllowedRead`, `TestConsoleUnknownRouteAndMethod`, `TestConsoleFixedHeaders`, `TestConsoleCancellation`, `TestConsoleUnknownState`, `TestConsoleConcurrentReads`, `TestEmbeddedAssetAllowlist`. Assert exact bounded JSON matches model, mandatory label, known-zero/incomplete distinctions, no actual data/command/actions in assets, no external scripts/styles, no state changes.
- [ ] Verify expected missing symbols red; implement minimal handler and fixed embedded UI.
- [ ] Run `go test ./internal/console -count=10`, `go test -race ./internal/console`, `go vet ./internal/console`; all PASS. Review exact routes, template safety and visual simplicity. Confirm no listener, no runtime dependency and no real authentication.

## Task 8c — synthetic export/preview only

**Files:** create `internal/console/transfer.go`, `transfer_test.go`; small changes only to console handler/assets when needed. Extend constructor with explicit validated `configtransfer.Transfer` fixture argument; invalid fixture => HOLD, no default real reads.

GET `/api/v1/config/export` returns the bounded typed synthetic transfer JSON only. POST `/api/v1/config/preview` consumes candidate synthetic fixture JSON, requires same synthetic access decision, exact `application/json`, max 4 KiB body (bound before decode), fixed errors on malformed/oversize/unavailable, cancellation, no extra data. Uses `configtransfer.Decode` and `Preview`, never modifies supplied current fixture or stores request. No `apply`, save, import or write endpoint. No file chooser/download, config file read/write, or client storage of transfer payload. Panel may show fixed sample values and a predetermined synthetic preview rendered by Go; explicitly label preview and `Настройки не изменены`. No UI elements implying operational import/export/apply. Actual browser transfer and real configuration mapping are later work.

- [ ] Write `TestExportAllowlistAndBound`, `TestPreviewNoMutation`, `TestPreviewMalformedOversize`, `TestPreviewAuthMethodAndContentType`, `TestPreviewCancellationConcurrent`, `TestNoApplyEndpoint`. Repeated successful/malformed requests leave original supplied fixture bytes identical; unknown/current absent/unsupported values never treated as accepted apply.
- [ ] Confirm expected red for new endpoint contract. Implement using typed transfer library, no duplicate parsing policy.
- [ ] Repeat normal/race/vet for both packages; all PASS. Review no actual file/secret/network mutation, no misleading controls.

## Task 8d — CI and evidence

**Files:** append steps to existing lab-only `.github/workflows/lab-rebuild-source-checks.yml`, create `docs/superpowers/evidence/2027-01-01-console-config-transfer.md`. No existing production/build/release files changed.

- [ ] Record exact accepted base and every stage red/green/review with changed paths. Verify all existing lab gates unchanged.
- [ ] Add targeted `go test ./internal/configtransfer ./internal/console -count=10 -v`, `go test -race ./internal/configtransfer ./internal/console`, `go vet ./internal/configtransfer ./internal/console`, and `go test ./internal/configtransfer ./internal/console -run '^$' -bench . -benchmem`; include host-only benchmark allocations and timings. If console benchmark needed, add ReportAllocs synthetic recorder benchmark within owning package, no listener.
- [ ] Cross compile both pure package test binaries for three targets (Linux MIPSLE and MIPS BE softfloat, ARM64 v8.0) with `CGO_ENABLED=0 go test -c -trimpath`, temporary private directory, record SHA256/ELF and toolchain, cleanup; no execution or uploaded artifacts. Retain all prior module, normal/race/vet, ADS exact pinning, retirement, lab identity, tunnel inventory, diagnostic and baseline cross-build gates.
- [ ] Review static synthetic screenshots at 320/390/1366 px, light/dark, keyboard/focus, no overflow, correct unknown/error states. Render from recorder output and embedded presentation assets in local disposable static preview only, no listener or actual config/logs. If visual environment unavailable, record BLOCKED/HOLD, never fabricate screenshots or physical proof.
- [ ] Verify actual exact-head CI logs/results, no artifacts; final independent spec/quality review. Evidence lists test counts incl any failures/skips/blockers, benchmark values and exact SHAs; explicitly host only, no physical usage, true isolation, memory/speed improvement or production readiness statements.

## Future separately reviewed prerequisites (not Task 8)

Real local status/config adapter using only verified allowlisted observations; separate isolation and ownership checks, safe LAN endpoint binding, actual auth/session/TLS/security review and bounded listener rate/time limits, lifecycle, verified native readbacks; real export/import only with explicit user selection, preview freshness/ownership, consent, confirmed persistence and rollback/interruption handling. No automatic application, raw logs, secrets or foreign mutation. Runtime integration, actual config I/O, active tests, packaging/physical performance and actual router deployment are intentionally deferred.
