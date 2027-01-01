# VWARD 2.0.0 — Task 7: diagnostic report and safe event summary

Status: approved design for the experimental lab only; implementation, CLI integration and deployment are not part of this document commit.

Base: lab commit `778678232fa4bffa2a5e52afcd9222918bca6afd`, after Task 6c review; 1.0.27 reference commit `edb589c702ba645bcc1b7962debee60353ed61f6`. Use Go 1.25.1 and plain 2.x version numbering. The current lab is separate from the stable 1.x line.

## Goals and non-goals

- One eventual user-facing safe diagnostic report and a structured event summary, replacing the need to manually combine several status outputs for ordinary support.
- This phase implements only pure typed aggregation and rendering in an isolated `internal/diagnostic` package using synthetic snapshots supplied by tests. Synthetic results are not observations of the OS, router, external services, or working traffic.
- Do not import this package from the existing runtime during this phase. Keep existing 1.x and lab `info`, `status`, `tunnel check`, ADS status/test, and other command behavior unchanged.
- No new daemon, agent, worker, scheduler, third-party library, plugin, configuration format, protocol, OS/network action, real log reading, telemetry, runtime integration or deployment.
- No actual user data: no raw configuration, free-form strings, URLs, names of hosts or servers, credentials, subscription data, IP/MAC addresses, raw logs, exact timestamps, identifiers. Do not fetch or inspect actual logs/configuration for this task.

Reference: baseline main.go lines 746–829 exposes existing commands but not a unified diagnostic/logs command; info invokes the hardware probe via shell; main.go line 51 and ads.go line 30 have separate raw logs. ADS health failure is rendered as “off” by the older status path (ads.go 599–608). The new synthetic model must not introduce that conflation. See baseline COMMANDS.md for semantic limitations.

## 7a — Pure aggregate model

TDD: create table-driven tests before implementing symbols (expect missing symbols at first). Use standard library only. The API is a typed design contract; field names may only be changed if the same explicit semantic distinctions are preserved.

Types / fields:
- `State uint8`: Unknown, Positive, Negative, Disabled. NotInstalled is a derived not-applicable status, never an input assertion. `Reason uint8`: NotObserved, Unavailable, Timeout, Observed, Stale, NotInstalled, DisabledReason. Fixed labels only.
- `Version{Known bool; Major, Minor, Patch uint16}`: each component at most 999; unknown requires zero numeric payload. Separate report schema 1 from product version. Never assume a supplied version is 2.0.0.
- `Mode`: Unknown, All, VPN, ADS. `Model`: Unknown, VivaKN1913, Other. `Arch`: Unknown, MIPSLE, MIPS, ARM64. Allowlist enums rather than arbitrary input strings.
- `Observation{Value State; At uint64; Reason Reason}`, `Metric{Known bool; At uint64; Count uint32}`.
- `Memory{Known bool; At uint64; TotalKiB, AvailableKiB, SwapTotalKiB uint32}` (each at most 16 GiB expressed in KiB; Available <= Total).
- `Snapshot` contains AsOf, Version, Mode, Model, Arch, Memory; VPNBackend, TunnelIPv4ConflictFree, ADSBackend, ADSPending, DomainPending, IPPending observations; ADSProfiles, ADSAssignments, DomainGroupCount, IPOwnedCount metrics.
- `Build(Snapshot) (Report, error)`; Report fields private, immutable by callers. `(Report).JSON() ([]byte, error)`; fixed schema, fixed field order, explicit unknown/not-applicable statuses, maximum 8 KiB. Invalid zero Report and inconsistent inputs yield fixed non-sensitive `ErrHold` (never include supplied values). Independent output bytes, no global state or I/O.

Rules:
1. AsOf and At are synthetic logical seconds; AsOf > 0. Known observed values require nonzero At <= AsOf. Do not read system clock. Output age class only, not timestamps. Freshness convention: age <= 300 s inclusive; > 300 s stale becomes unknown. This is a report convention, not a recommended runtime measurement interval.
2. Missing, unavailable, timeout and stale are unknown, not false. Observed negative is not disabled; configured disabled is not not-installed. Known count=0 is distinct from unknown. Unknown numeric fields carry zero payload, not a concealed measurement; reject contradictions.
3. Known absent component may only carry unknown/empty data. Known observation for an absent component is inconsistent and must HOLD, not silently masked. Unknown mode does not imply installed or absent; component status remains unknown.
4. Reject undefined enums, invalid state/reason pairs, timestamps in future, impossible memory, unknown fields with nonzero payload, counts over their respective caps: ADSProfiles <= 8, other count fields <= 1,000,000. For missing observation allow At=0; for unavailable/timeout with a known observation time validate range, but never render it as a negative result.
5. Distinguish backend running/healthy from actual client connectivity; checked IPv4 configuration conflicts from measured client route; pending intent from completed change; owned count=0 from absence of external routes. Never imply tests, probes or changes happened. Scope explicitly stated as synthetic.
6. Render a fixed stdlib JSON wire struct (no dynamic maps or arbitrary strings); no omitted unknown keys, no sensitive strings permitted in data model. Output redaction is by construction, not a blacklist of possible private values. No file paths, file reads/writes, network, OS calls, raw logging, or io.Writer integration here. The future CLI can print JSON bytes after isolation review.
7. Bounded constant work and maximum output, no allocations related to unbounded input. Benchmarks report host latency and allocations; no physical-router performance claim or presumed memory improvement.

Tests:
- TestBuildModes: all supported modes, unknown, known absence; configured-disabled vs uninstalled.
- TestBuildUnknownAndFreshness: unknown/unavailable/timeout/negative distinctions; fresh at 300, stale at 301; known-zero vs unknown metrics.
- TestBuildRejectsContradictionsAndBounds: finite enums, state/reason pairs, unknown payload, absent components, impossible memory, future/missing time, count caps at/over boundary.
- TestReportSemanticLimits: no actual path/connection assertions; pending is not completed; unknown ownership not foreign-route absence.
- TestJSONDeterministicAndBounded: golden exact JSON, max 8 KiB, invalid zero report, independent bytes and repeated render determinism.
- TestReportAllowlist: exact schema keys, fixed enum output vocabulary, no untyped strings or precise timestamps.
- TestBuildConcurrentReadOnly: 32 concurrent readers with identical synthetic input, deterministic result. No production worker is implied.
- BenchmarkBuildReport; BenchmarkRenderReport, both with ReportAllocs; test generous static allocation cap (64 allocations combined) if reproducible across supported Go toolchain; record measurements, no unmeasured speed claims.

## 7b — Pure typed event summary (not a raw-log parser)

TDD. Add to same package with no runtime event collection/emission code. The eventual logs command must not tail or forward raw text in a support report.
- `EventCode uint8`: fixed codes vpn-started, vpn-stopped, backend-health-pass, backend-health-fail, ads-started, ads-stopped, pending-detected, config-saved, native-conflict, unknown-event. They describe only supplied synthetic observations, not proof of actual events.
- `Event{Code EventCode; At uint64}`; `EventSnapshot{Complete bool; AsOf uint64; WindowSeconds uint32; Events []Event}`; `SummarizeEvents(EventSnapshot) (EventSummary, error)`; `(EventSummary).JSON() ([]byte,error)`.
- 256 record limit, 1..86400 logical-second window, valid nonzero AsOf. Validate timestamps in window without underflow, At <= AsOf; disallow At=0, unknown enum values and oversized lists. Fixed HOLD; validation occurs even for incomplete snapshots.
- Complete and empty means zero observed records. Incomplete summary is unknown (do not render partial counts as complete), no extrapolation. Identical event/time pairs count as supplied records; no unique occurrence claim. Fixed code order independent of input order; bounded 4 KiB output; at most coarse age classes, never exact timestamps.
- No free-form messages, filenames, original payloads, user identifiers, actual log data, system time, raw-text decoder, background process, external API, or event writing interface. Stdlib fixed output struct, immutable result, concurrent rendering safe. Bounded linear work for at most 256 records.

Tests:
- TestEventSummaryCompleteEmpty
- TestEventSummaryOrderAndMultiplicity
- TestEventSummaryIncompleteUnknown
- TestEventSummaryRejectsInvalidAndLimits (256/257, enum/range/future, zero/window boundaries)
- TestEventSummaryDeterministicAndConcurrent
- TestEventJSONAllowlistAndBounded (exact keys, labels, size, no timestamps or private strings)
- BenchmarkSummarizeEvents; BenchmarkRenderEventSummary with allocation reporting.

## 7c — Verification and evidence

Before implementation, record exact base and confirm preceding Task 6c gate. For each stage show red→green, changed paths and review. For completed isolated package:
- `go test ./internal/diagnostic -count=10`
- `go test -race ./internal/diagnostic`
- `go vet ./internal/diagnostic`
- `go test ./internal/diagnostic -run '^$' -bench . -benchmem`
- Existing normal/race/vet/mod checks and previous regression gates including ADS exact pinning, retirement, lab identity/tunnel inventory, baseline build.
- Linux cross compile package test binaries (`GOOS=linux CGO_ENABLED=0`, `GOARCH=mipsle GOMIPS=softfloat`, `GOARCH=mips GOMIPS=softfloat`, `GOARCH=arm64 GOARM64=v8.0`, `go test -c`) into a temporary location; record compile success, ELF identity and toolchain. Do not execute them on a router or publish binaries; remove temporary outputs.
- Confirm new package is unimported by existing runtime, no additional dependencies, no changed production entrypoints or OS/network/FS interactions.
- Independent review of schema, malformed-input fail-closed behavior, disclosure minimization, deterministic output, bounds, and semantic honesty. Record exact commit, test output and limitations. Host/cross-compile tests do not establish physical-device behavior.

## Subsequent separate review only (not part of Task 7)

Only after isolated package acceptance consider an explicitly reviewed adapter for local allowlisted typed status, truthful real collection, and a CLI binding that emits stdout by default. Keep old commands and their established semantics. A future explicit save option requires a private bounded file, path/ownership/no-overwrite safety, and explicit verification, separately reviewed; no automatic sending. Event sources must be structured by design, not arbitrary raw files. No active probes or restarts in a passive report. Only approved minimal additions to the lab, not a deployment or stable-line change.
