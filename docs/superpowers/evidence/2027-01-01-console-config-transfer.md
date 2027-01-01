# Task 8 — synthetic Go panel and typed configuration transfer / CI evidence

Date: 2027-01-01 UTC. Lab branch only; not a release, real panel, configuration transfer or router test.

- Accepted Task7c base `1d1cc3966071da3e5d048cb05c93c8173ca8af59`; [Task7 evidence](2027-01-01-diagnostic.md).
- [Approved Task8 plan](../plans/2027-01-01-console-config-transfer.md), immutable commit `27cb6e3ef7787502fc0a74611ba0dec0483fa057`.
- Task8a tests-only `40e91a78947c82a7e8bdf6aac5bd598aa997521d` [red job](https://github.com/Ziegfe1d/VWARD/actions/runs/53113251445/job/164471684695) expected missing Transfer/Decode/ErrHold definitions; implementation `ec24277d6a982c32c32bd6204d4cbe52483592f4` [green job](https://github.com/Ziegfe1d/VWARD/actions/runs/53113880188/job/164473636318).
- Task8b tests-only `cd5b8c75c56f79f729792858af53df2d31f06366` [red job](https://github.com/Ziegfe1d/VWARD/actions/runs/53114679026/job/164476145085) missing NewSyntheticHandler/ErrHold; implementation `c72e15f9031a1d3ce621cbedeb052d7716ab617a` [green job](https://github.com/Ziegfe1d/VWARD/actions/runs/53115480289/job/164478651905).
- Task8c tests-only `b55586f918ec80abb199eae9a41910f8163600d3` [red job](https://github.com/Ziegfe1d/VWARD/actions/runs/53116333572/job/164481368701) expected old NewSyntheticHandler signature mismatch; implementation `049e31090970c1fb48ec023b4a85f911ff4c3477` [green job](https://github.com/Ziegfe1d/VWARD/actions/runs/53117183326/job/164484008484).
- All six exact commit-run conclusions independently checked; red error messages checked in actual job logs. Prior independent static spec/quality PASS reported by parent before this final gate.
- Exact final tested commit `5eee501c864b57782ebefd4b6cefe7816ba5a5c9`: [Actions run 53118112983 / job 164486930772](https://github.com/Ziegfe1d/VWARD/actions/runs/53118112983/job/164486930772). Actual checkout SHA verified in logs, Go 1.25.1 Linux amd64. CI delta +34/−0, prior steps preserved, one test-only benchmark and bounded synthetic recorder fixture file added (+55 lines). All job steps completed SUCCESS. No implementation/runtime changes in Task8d.

## Actual CI verification

| Gate | Result |
|---|---|
| Go module verify | PASS — modules verified |
| ADS synthetic regression and exact pinned historical Normal normal/race | PASS — preserved |
| Retirement fixture regression | PASS — repeated, normal and race checks |
| Full ordinary tests | PASS — vward 46.641 s; configtransfer 0.005 s; console 0.019 s; diagnostic 0.004 s; dnsfilter 0.687 s; labidentity 0.006 s; tunnelinventory 0.003 s |
| Full race tests | PASS — vward 99.578 s; configtransfer 1.027 s; console 1.083 s; diagnostic 1.031 s; dnsfilter 4.752 s; labidentity 1.031 s; tunnelinventory 1.023 s |
| Full vet | PASS |
| Baseline three target cross-builds | PASS — compile only |
| Prior lab identity, tunnel inventory and diagnostic targeted normal/race/vet/crosscompiles, diagnostic benchmarks | PASS — unchanged |
| configtransfer targeted repeat | PASS — 70/70 top-level PASS (7 × 10), 0.015 s |
| console targeted repeat | PASS — 150/150 top-level PASS (15 × 10), 0.077 s |
| configtransfer targeted race | PASS — 7/7 top-level PASS, 1.023 s |
| console targeted race | PASS — 15/15 top-level PASS, 1.061 s |
| Both targeted vet | PASS |
| Both targeted benchmarks | PASS — 4/4; configtransfer command 2.434 s, console 2.485 s |
| Both compile-only test binaries | PASS — 6/6, SHA256 and ELF identity below |

242 targeted top-level PASS in total: 220 repeats, 22 race; zero targeted SKIP/FAIL. Full-suite skip count not visible in non-verbose CI; exact pinned historical regression ran separately. These are host observations only.

## Host benchmark measurements

Actual Go 1.25.1 Linux amd64 runner, Intel Xeon Platinum 8573C, benchmark suffix -4. Console benchmarks include synthetic `httptest` recorder/request work; no server or socket.

| Benchmark | Iterations | ns/op | B/op | allocs/op |
|---|---:|---:|---:|---:|
| Decode | 226,353 | 5094 | 2408 | 84 |
| Preview | 90,049,898 | 13.41 | 0 | 0 |
| ConsolePanel | 279,715 | 4147 | 10666 | 25 |
| ConsolePreview | 153,231 | 7763 | 13789 | 72 |

No interpretation as real network latency, DNS or VPN performance, physical router RSS, throughput, speed improvement or measured runtime isolation.

## Compile-only evidence (temporary test binaries)

`GOOS=linux CGO_ENABLED=0`, MIPS softfloat and ARM64 v8.0, `go test -c -trimpath`, temporary directory (private umask and cleanup trap).

| Package / target | SHA256 from runner log | ELF evidence |
|---|---|---|
| configtransfer / Linux MIPSLE softfloat | `e4eb2f23879276665c17585fc7b9654b677236ac31e340477517a381351f652f` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| configtransfer / Linux MIPS BE softfloat | `bf45c26991d2011b7ad63bda8d12b3790b7d0375b58f5a77c4244b4880d56033` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| configtransfer / Linux ARM64 | `b354eca717772122ed6e51cff8804e5986dbc9614b3053b5a29a5b215b8cf32f` | ELF64 little endian, AArch64 |
| console / Linux MIPSLE softfloat | `37c9e31f49138117e6f345e2f9c6e4fa258e6c91c4af69e1fd96a3a12a981e36` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| console / Linux MIPS BE softfloat | `1e109211fad31587bc60ed3b444bc76bdc6b97e75155a1a16789168924ec295f` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| console / Linux ARM64 | `c02a56c67aa328b3c79b7e3c301e203dbbc8161c964e4c00214300cc248e0aea` | ELF64 little endian, AArch64 |

Crosscompiled test binaries neither executed nor uploaded. Run artifacts verified empty. No QEMU or device execution. Not installable or release artifacts.

## Visual fixture semantic check — PASS; actual visual matrix — HOLD

`TestConsoleVisualFixture` ran with fixed synthetic inputs through the same recorder handler. Bounded actual HTML (mixed complete sample 3730 bytes; unknown incomplete sample 3336 bytes) decoded from CI fixture output. Text verifies LAB, Синтетические данные · Только чтение, known ADS profile count 0 vs unknown assignments, unavailable VPN backend, disabled ADS backend, pending observation, explicit client path not measured, and complete-zero event counts vs incomplete unknown summary. This is semantic HTML inspection, **not** a browser screenshot, layout, interaction, accessibility or device test.

The required 320/390/1366 px light/dark viewport matrix, keyboard/focus and overflow checks remain **BLOCKED/HOLD**. Cloud workspace restricted read-only; local Chromium executable unavailable (wrapper points to missing Chromium binary). Cloud browser explicitly rejected an offline data URL (only HTTP/HTTPS allowed). No attempt to bypass that restriction, create a server/listener, publish/upload a fixture or use actual configuration. No screenshots or visual pass claimed. The two fixed synthetic recorder HTML values in CI can support later approved offline visual verification.

Formatting-only gofmt **HOLD/not performed:** no local gofmt executable, local `go version` / `go env` is not a functioning Go-language toolchain. CI compilation/race/vet succeeded, which does not establish formatting conformance. No formatting claims or source changes to hide the gap.

## Scope and next decision

Task8 implementation delta from approved plan is twelve new files exclusively under `internal/configtransfer` and `internal/console`, plus final CI and test-only fixture/benchmark addition. No existing runtime entrypoint, dependencies, configuration, lifecycle, version, package, production sources or stable/dev workflow changed. No actual config/user data read or written, no browser upload/download, no real authentication, no listener, no real logs/credentials, no automatic operation. All data synthetic; existing diagnostic values are immutable typed fixture snapshots.

Main `58912d30ab52f27ef92cd1fd02902696472da8c0` reflects unrelated root-authorized stable documentation/layout work; dev `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` verified unchanged. This Task8d operation changed only lab. No force, no deployment, no release.

**Task8d CI/source PASS; visual and formatting verification HOLD; independent final review pending.** No Task9 implementation until parent review and resolution/explicit disposition of gates. Real local adapter, operational UI, production auth/session/TLS, actual configuration transfer/ownership/readback, consent/rollback, local permissions, physical isolation, real connectivity and physical performance remain unimplemented/unproven. No hardware acceptance claimed.
