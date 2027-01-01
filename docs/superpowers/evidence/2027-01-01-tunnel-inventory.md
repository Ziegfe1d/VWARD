# Task 6 — pure Go tunnel inventory / CI evidence

Date: 2027-01-01 UTC. Lab branch only; not a release or router test.

- Accepted Task5 evidence: `087bc119a12cc2b83dbecce48bd235ffcc5108da`.
- [Approved Task6 plan](../plans/2027-01-01-tunnel-inventory.md).
- Task6a tests-only `899f11338a5c2d17ad7827be7a1402d56f4e72f7` expected missing definitions: [red job](https://github.com/Ziegfe1d/VWARD/actions/runs/53103490298/job/164441432894); implementation `cdff9563e8ab291bc86a26a26585d0c21549ab1e` [CI SUCCESS](https://github.com/Ziegfe1d/VWARD/actions/runs/53104240488/job/164443727487).
- Task6b tests-only `8411e427076310618990888afd6c9acc8f5c205e` expected missing definitions: [red job](https://github.com/Ziegfe1d/VWARD/actions/runs/53105221862/job/164446795407); implementation `fc01babb2ec99187a0e9632d0f9b8d9b01a5ad48` [CI SUCCESS](https://github.com/Ziegfe1d/VWARD/actions/runs/53106077795/job/164449454444).
- Task6a/b independent static spec and quality reviews PASS before the final gate.
- User correction recorded separately: [spec commit](https://github.com/Ziegfe1d/VWARD/commit/87fbcbadc2de0c60f8aeac39d9563fb2b5811594), Stable 1.x.x, Dev 2.x.x, plain 2.0.0 then 2.0.1, channel and experimental status separate; no VERSION change, no old agent restoration.
- Exact tested commit `6fe1fafee4a930018386ec1685578b34e6cd8d39`: [Actions run 53107048370 / job 164452477783](https://github.com/Ziegfe1d/VWARD/actions/runs/53107048370/job/164452477783), checkout SHA verified in logs. Go 1.25.1 Linux amd64; all job steps completed SUCCESS. Lab CI retained the previous checks and added 31 lines for targeted tunnelinventory checks and compile-only test binaries.

## Actual verification

| Gate | Result |
|---|---|
| Go module verify | PASS — all modules verified |
| ADS synthetic and exact historical SHA/normal/race | PASS — pinned normal.txt SHA OK; normal and race complete |
| Retirement fixture regression | PASS — 10/10 repeated top-level refusal tests, normal/race regression |
| Full ordinary tests | PASS — vward 45.636 s, dnsfilter 0.580 s, labidentity 0.006 s, tunnelinventory 0.003 s |
| Full race tests | PASS — vward 95.124 s, dnsfilter 4.452 s, labidentity 1.028 s, tunnelinventory 1.019 s |
| Full vet | PASS |
| Existing three baseline cross-build targets | PASS — compile only |
| Existing labidentity targeted normal/race/vet and three test-binary cross-compiles | PASS |
| tunnelinventory targeted `go test -count=10 -v` | PASS — 80 top-level PASS (8 × 10); 0 targeted SKIP/FAIL; 0.020 s |
| tunnelinventory targeted `go test -race -count=1 -v` | PASS — 8 top-level PASS; 0 targeted SKIP/FAIL; 1.020 s |
| tunnelinventory targeted vet | PASS |
| tunnelinventory compile-only test binaries | PASS — SHA256 and ELF evidence below |

Test timings are host observations, not router resource or performance guarantees. Full-suite skip count not visible in non-verbose CI; the required pinned historical check ran and passed separately. All targeted tunnelinventory checks ran, zero SKIP/FAIL. Prior tests-only red commits failed as intended before implementations. No field or customer data used.

| Test target | SHA256 from runner log | ELF evidence |
|---|---|---|
| Linux MIPSLE softfloat | `11adec9e26ce9117c4a8f8d2fb3b153e78f3c4f726dce100369a949d4e2f8581` | ELF32 little endian, MIPS R3000, flags cpic/o32/mips32, FP ABI soft float |
| Linux MIPS BE softfloat | `b36986b790d8b397e9dda60bf5c87f23ea18193960be1f8abce92813d3a498c1` | ELF32 big endian, MIPS R3000, flags cpic/o32/mips32, FP ABI soft float |
| Linux ARM64 | `f2a59e96fb5bc038d842436ee6099cc712a4cb6b9294270500d8c3383e016292` | ELF64 little endian, AArch64 |

Crosscompiled binaries were not executed or uploaded; run artifacts verified empty. No QEMU or physical execution. These are pure package test binaries, not 2.0.0 installable artifacts.

## Bounds

Exact delta from Task5 evidence is the Task6 plan, four isolated Go model/test files, spec clarification and lab CI; no baseline runtime/config/installer/dependency or VERSION change. Lab head readback verified exact tested SHA before evidence commit. Main `c5e1f67042d01f0d00c05b3e9673d0cb3a259466`, v1.0.0 `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` remain identical. No force, no release, no deployment, no real device access.

Task6 CI/source gate PASS for synthetic typed fixture model; independent final Task6c review pending. Incomplete/unknown/ambiguous evidence HOLD; MODEL_SELECTED only a fixture recommendation. Actual local native adapter, route changes, permissions/ownership, coexistence, native reachability and physical isolation remain unproven/HOLD. No claims of actual VPN availability or ability to modify native settings. Existing physical 1.0.27 independent.
