# Task 7 — pure Go diagnostic report and typed event summary / CI evidence

Date: 2027-01-01 UTC. Experimental lab branch only; not a release, CLI integration or router test.

- Accepted Task6c base: `778678232fa4bffa2a5e52afcd9222918bca6afd`; [Task6 evidence](2027-01-01-tunnel-inventory.md).
- [Approved Task7 plan](../plans/2027-01-01-diagnostic.md), immutable plan commit `0699b872300aabfb4299fb4a2c96a26d89c0b455`.
- Task7a tests-first red confirmed by implementation agent; exact earlier job ID not independently verified here. Task7b tests-only `535e95efeac43704690e4ced20caf4bb7480091e` [red job](https://github.com/Ziegfe1d/VWARD/actions/runs/53109970351/job/164461505610): ordinary/race/vet failed with missing definitions (EventSnapshot, SummarizeEvents, EventSummary); actual CI output checked.
- Task7a/b static spec/quality reviews completed before final gate. Combined implementation `aa59770224515ce8bfc1588e972305785f0f186e`: [full green job](https://github.com/Ziegfe1d/VWARD/actions/runs/53110851865/job/164464221553), checked actual successful steps and checkout. Delta since Task7 plan is exactly four added Go model/test files (844 lines); standard-library imports only. No runtime entrypoint, dependency, configuration, version, packaging or existing production source changes. The model is not imported by the existing runtime.
- Exact tested commit `5666a208fd3bb16d29b4ad592df1942c05cb26f6`: [Actions run 53111700766 / job 164466891303](https://github.com/Ziegfe1d/VWARD/actions/runs/53111700766/job/164466891303); checkout SHA verified in job log. CI workflow delta +32/−0, prior gates unchanged. All job steps completed SUCCESS. Go 1.25.1 Linux amd64.

## Actual verification

| Gate | Result |
|---|---|
| Go module verify | PASS — all modules verified |
| ADS synthetic regression and exact pinned historical Normal integration | PASS — pinned SHA OK, normal and race checks completed |
| Retirement fixture regression | PASS — repeated, normal and race checks |
| Full ordinary tests | PASS — vward 46.963 s, diagnostic 0.007 s, dnsfilter 0.627 s, labidentity 0.005 s, tunnelinventory 0.003 s |
| Full race tests | PASS — vward 100.823 s, diagnostic 1.038 s, dnsfilter 4.779 s, labidentity 1.025 s, tunnelinventory 1.021 s |
| Full vet | PASS |
| Existing three baseline cross-build targets | PASS — compile only |
| Existing lab identity targeted normal/race/vet and three test-binary crosscompiles | PASS |
| Existing tunnel inventory targeted normal/race/vet and three test-binary crosscompiles | PASS |
| Diagnostic targeted repeat `go test ./internal/diagnostic -count=10 -v` | PASS — 130 top-level PASS (13 × 10), no targeted SKIP/FAIL; 0.018 s |
| Diagnostic targeted race `go test -race ./internal/diagnostic -count=1 -v` | PASS — 13 top-level PASS, no targeted SKIP/FAIL; 1.021 s |
| Diagnostic targeted vet | PASS |
| Diagnostic benchmarks `go test ./internal/diagnostic -run '^$' -bench . -benchmem` | PASS — 4/4, 6.178 s for benchmark command |
| Diagnostic compile-only test binaries | PASS — 3/3, SHA256 and ELF identity below |

Full suite is non-verbose; no total skip count claimed. Exact pinned check ran separately. Targeted diagnostic logs contain 143 top-level PASS in total, zero SKIP/FAIL. All timings are observed host timings, not router guarantees.

## Host benchmark measurements (no router extrapolation)

Go 1.25.1, Linux amd64, Intel Xeon Platinum 8573C, benchmark suffix -4. Actual synthetic fixture results:

| Benchmark | Iterations | ns/op | B/op | allocs/op |
|---|---:|---:|---:|---:|
| SummarizeEvents | 2,267,551 | 527.5 | 0 | 0 |
| RenderEventSummary | 2,220,838 | 551.6 | 328 | 3 |
| BuildReport | 3,814,726 | 314.9 | 0 | 0 |
| RenderReport | 522,722 | 2145 | 1728 | 2 |

These are measurements of pure host functions, not end-to-end DNS/VPN throughput, physical-router RAM, response latency, or measured runtime isolation. No prior performance comparison or speed/RSS improvement inferred.

## Compile-only evidence (temporary test binaries)

`GOOS=linux CGO_ENABLED=0` with MIPS softfloat and ARM64 v8.0; `go test -c -trimpath`, temporary directory (private umask, cleanup trap).

| Test target | SHA256 from runner log | ELF evidence |
|---|---|---|
| Linux MIPSLE softfloat | `d1d1283b4a736467a20e1bbf0241da4c7587ebb6fbf4a955dbf16777618ce80b` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| Linux MIPS BE softfloat | `6859f495b45570276d8204e00226346de41b4a29dcab622827ecf276face2219` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| Linux ARM64 | `301a14ca2832c28d0f7ad3899a476ad9669210c25833ca598e6c69127630b7b1` | ELF64 little endian, AArch64 |

Crosscompiled test binaries were neither executed nor uploaded; run artifacts verified empty. No QEMU or physical execution. These are pure package test binaries, not 2.0.0 installable artifacts.

## Scope and HOLD

Only lab CI and evidence added to completed implementation. Source/model imports and delta checked; no new dependencies or runtime OS/network/FS interactions introduced. Main `0c64cb9ac1bf8c5ea709bd989cbd01c3e6056eb4` and v1.0.0 `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` verified unchanged at tested head. No force, no release, no deployment, no actual user data or router access. No external service probes or raw router logs collected. All package inputs are synthetic typed fixtures.

Task7c CI/source gate PASS. Independent final review pending. Unknown, stale, unavailable, incomplete and inconsistent inputs must remain distinct and fail closed as defined in the plan. Actual local adapter, operational CLI, data collection/emission policy, local permissions, physical isolation, real connectivity, route behavior, and router performance remain unimplemented/unproven/HOLD. No hardware acceptance claimed; physical 1.0.27 remains independent.
