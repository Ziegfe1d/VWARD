# Task 9 — existing lifecycle compatibility and stage packaging fixture / CI evidence

Date: 2027-01-01 UTC. Lab branch only; test-only marker fixtures, not a release, actual installable package or device test.

- Accepted Phase4 base `56f430e8aa434b849529619eb29d9f123a676947`; [Task8 evidence](2027-01-01-console-config-transfer.md). CI/source independently accepted; visual and formatting HOLD unchanged.
- [Approved lean Task9 plan](../plans/2027-01-01-lab-lifecycle-packaging.md), immutable commit `2aa2cebdec23ff35b2d51683724a28012519da6a`.
- Task9a stage packaging test-only commit `e78fd26a3a7576af2b2a6e8fa17a7efb060e606b` [green job](https://github.com/Ziegfe1d/VWARD/actions/runs/53119939234/job/164492696614). Task9b lifecycle test-only commit `22c9d1398e3496ac659e143915b0fe95c7a678ee` [green job](https://github.com/Ziegfe1d/VWARD/actions/runs/53120886523/job/164495655074). Independently checked actual successful run conclusions and exact checkout SHAs in logs; prior independent static PASS reported by parent. These tests exercise existing mechanisms, so no artificial red commits needed. Exact delta from plan is two root Go test files only: lab_stage_packaging_test.go (+368) and lab_lifecycle_test.go (+323), no production implementation changes.
- Exact final tested commit `902e557e2e45463ba45de1b8cc7ca1410c8fdc7d`: [Actions run 53121818220 / job 164498586031](https://github.com/Ziegfe1d/VWARD/actions/runs/53121818220/job/164498586031), exact checkout SHA verified in job log. CI-only delta +31/−0, all prior steps retained. Go 1.25.1 Linux amd64. All job steps completed SUCCESS.

## Actual CI verification

| Gate | Result |
|---|---|
| Go module verify | PASS |
| ADS synthetic regression and exact pinned historical Normal normal/race | PASS — prior gate preserved |
| Retirement fixture regression | PASS — repeated, normal and race checks |
| Full ordinary tests | PASS — vward 36.022 s; configtransfer 0.008 s; console 0.019 s; diagnostic 0.004 s; dnsfilter 0.416 s; labidentity 0.006 s; tunnelinventory 0.005 s |
| Full race tests | PASS — vward 69.224 s; configtransfer 1.023 s; console 1.052 s; diagnostic 1.016 s; dnsfilter 3.154 s; labidentity 1.022 s; tunnelinventory 1.013 s |
| Full vet | PASS |
| Baseline three target cross-builds | PASS — compile only |
| Prior targeted lab identity, tunnel inventory, diagnostic, configtransfer/console normal/race/vet/crosscompiles and benchmarks | PASS — unchanged |
| Targeted root stage/lifecycle repeats | PASS — 90/90 top-level PASS (9 × 10), 320 subtest PASS, 0.487 s |
| Targeted root stage/lifecycle race | PASS — 9/9 top-level PASS, 32 subtest PASS, 1.288 s |
| Targeted root vet | PASS |
| Root compile-only test binaries | PASS — 3/3, SHA256 and ELF identity below |

Total targeted 99 top-level PASS and 352 subtest PASS, zero targeted SKIP/FAIL. Full-suite skip count not visible in non-verbose CI; required pinned historical check ran separately. No performance guarantee or router memory claim.

## Actual marker archive fixture evidence

These nine unique SHA256 values were emitted by the fixed synthetic marker archive convention test (all three package IDs × all three component modes). Repeated construction determinism, exact five-field manifest row, PACKAGE-ID, SHA256SUMS, bounds, mismatches and no-release marker assertions passed. Archive bytes and fixture payload bytes are observed test fixture size only, not unpacked space on a device. All parts=1; fixture only. No executable, actual installer, real configuration, user payload or release archive. No artifact published.

| Package ID | Mode | Archive bytes | Fixture payload bytes | SHA256 |
|---|---|---:|---:|---|
| mipsle-softfloat | all | 399 | 311 | `a813df0adfe0353dc000a279dbfab8fe2e81d12221b829ce68fcc2e9dd9fcdea` |
| mipsle-softfloat | vpn | 400 | 311 | `886b42b495df41839546c3a7b55752bfbe6c3bdad977c8e04d8c55c9a835f281` |
| mipsle-softfloat | ads | 399 | 311 | `720a9060e5ed8bceceed0e2e9d56d1a9333ec6b277cf833b46bce670e379f096` |
| mips-softfloat | all | 398 | 309 | `3a2d5255058949533f568c73c43422141f169fbea0f8dd210b8043e83a30b5ff` |
| mips-softfloat | vpn | 400 | 309 | `822f75c456e292039527788a6c1c4b4448d8148d6bcbcab1aa1eb24a16c096b3` |
| mips-softfloat | ads | 399 | 309 | `49966b9286ca6b630a4c1cff4a6a76a9924334480bd79d2e0c65aaecf8c3c269` |
| arm64 | all | 390 | 300 | `baef99ce46b385cabe332ea8914d5a8c5bb73d0369ebb1590d935d6e8a0e6693` |
| arm64 | vpn | 391 | 300 | `f3fb9e13a0d0c49e14d33643b25c7ca43151dc2946dc848e6dbebca7036557db` |
| arm64 | ads | 390 | 300 | `52f4035cf161fe27193d8d14af726b9699968adf61c1c403beec7cdf43fa0d46` |

This establishes only test fixture convention and deterministic host output, not authoritative production archive parsing, release parity, actual installability, signature assurance, device storage requirements or physical compatibility.

## Reused lifecycle primitives and scope

Existing `retirementFiles` / `retirementExact` and explicit parameterized `reinstallPaths` record/inspect/archive/journal/recover functions exercised with fixed synthetic marker files under isolated t.TempDir, no production CLI/default/native invocation. Existing `labidentity` model checked for synthetic consistency, never used as actual path/ownership authority. Read-only preview/no writes, repeat retire/restore, unknown/missing/changed/foreign/alias refusal and unchanged stable/foreign sentinel bytes, matching/changed synthetic fingerprint, archived and interrupted pre-/post-rename fixture recovery and new-home pending refusal passed. No duplicate lifecycle engine or production adapter added. These are controlled synthetic fixture states, not proof of actual power-loss durability, filesystem race safety, real resource ownership, native readback or physical device behavior.

Actual install/reinstall shell, disk-full/read-only/short-write and native readback/save ACK failure branches remain **HOLD**: existing parameterized helpers do not safely inject those conditions. No production modification, physical fault injection or fabricated coverage. Actual runtime/lifecycle adapter and stable flash migration are separate decisions.

## Compile-only root test binaries

`GOOS=linux CGO_ENABLED=0`, MIPS softfloat and ARM64 v8.0, `go test -c -trimpath`, temporary private directory and cleanup trap.

| Target | SHA256 from runner log | ELF evidence |
|---|---|---|
| Linux MIPSLE softfloat | `e768e1929e9ca6d724e398e23c026c0b380b42448641ff0e04ef96df15b542b6` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| Linux MIPS BE softfloat | `8456d13baa6b790dba0d0ef9983521b029a29f5d353d631501539bbf20ad9b7d` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| Linux ARM64 | `5f210adf3ea405b5792949a2dfbf34d0a8a390bd53f374ad9e15a41299ac5fdf` | ELF64 little endian, AArch64 |

Crosscompiled test binaries neither executed nor uploaded; run artifacts verified empty. No QEMU or device execution. Not an installable LAB package.

## Retained HOLD and final scope

Phase4 visual and gofmt verification remain HOLD for the same documented environmental limitations; no attempt to bypass browser URL restrictions or publish fixtures. Actual permitted offline browser at 320/390/1366 px light/dark and actual Go 1.25.1 gofmt scoped source with review/tests are separate prerequisites before actual runtime/device use. See Task8 evidence.

Main `d79b0ca6622fbe0d8d456f736b1a37a23f83a21b` reflects unrelated root-authorized documentation work; dev `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` verified unchanged. This Task9 operation changed only lab. No production source, install/bootstrap, working branch, version, dependency, packaging format, existing routes/services or actual user config changed. No network probe, real device access, release, upload or deployment.

**Task9c CI/source PASS for marker/test fixtures; visual/formatting and unsupported lifecycle fault paths HOLD; independent final review pending.** No next phase before disposition of gates. Actual isolated command entrypoint, real runtime integration/ownership/auth/readback/recovery, physical performance and installability require separate review and explicit authority.
