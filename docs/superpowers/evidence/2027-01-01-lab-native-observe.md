# Pure shared IPv4 tunnel diagnostics reuse — VWARD 2.0.0 LAB evidence

Date: 2027-01-01 UTC. Lab-only pure parser extraction and fixed synthetic diagnostic observation. No new VPN/ADS/route engine, actual native source, runtime integration or deployment.

- Accepted base `7ce86995ce5e0c28c3de8fc3946494c9d094b507` ([shared CLI/root-entry evidence](2027-01-01-lab-core-entry.md)); [approved narrow plan](../plans/2027-01-01-lab-native-observe.md), immutable `1fc5b7cbb4dc94e1e5dde85e3c3d2c6b3842648c).
- Test-first commit `e466ca5842663f3d354fd19b35065535dbe69a56`: [RED run 53129892265 / job 164523784807](https://github.com/Ziegfe1d/VWARD/actions/runs/53129892265/job/164523784807). Actual expected missing nativeobserve non-test files, TunnelInput/InspectNativeTunnel/fixtureTunnelObservation symbols; root test groups failed package compilation for same missing shared package, not an observed old runtime regression.
- Implementation `27958bdaaa64558a7418be51b1b828362be3847a`: [GREEN run 53130708553 / job 164526351960](https://github.com/Ziegfe1d/VWARD/actions/runs/53130708553/job/164526351960), all steps passed, including original root tunnel tests and prior CLI smoke. Independent static source/parity review PASS confirmed.
- Final CI-only verification commit `9849d33b5e0f78c1a1d2a789488acc1f8325e7cc`: [run 53131662539 / job 164529344159](https://github.com/Ziegfe1d/VWARD/actions/runs/53131662539/job/164529344159). Exact checkout SHA verified in logs, Go 1.25.1 Linux amd64. CI append +49/−0, prior gates preserved; all job steps completed SUCCESS.

## Exact source scope and inference

One shared stdlib package `internal/nativeobserve/tunnel.go` holds the existing pure IPv4 parser and narrow input/result types. Exact mechanical inverse comparison of the moved parser block PASS (only package/exports/field-input substitutions). Existing `safeGroup` and `knownNativeInterface` bodies moved unchanged, old names delegate; existing `tunnelPrefix` / `tunnelName` delegates preserve callers. Root `inspectNativeTunnel` wrapper converts only NativeTunnel/Tunnel and supplied local names/prefixes (flags unused); original `readTunnelCheck` and `tunnelCheckCLI` bodies byte-identical. No duplicate parser algorithm, no additional third-party dependency. The stdlib net import uses only existing pure IPMask.Size; no network operation is called in the shared parser.

Only `internal/labcli/runner.go` previous fixed TunnelIPv4ConflictFree observation line changed to a small `native_fixture.go` helper. Its input is fixed bounded synthetic snapshot (64 KiB max, explicit completeness and logical time); no actual config/log/OS/file read, external input or probe. Parser conflict maps to Negative observed, checked without warning maps to Positive observed **only meaning checked IPv4 configuration-conflict absence**, and warning/unknown/incomplete/malformed/oversize/invalid time remains unknown. Checked with ownership warning is not clear. No actual path, working VPN, ownership or action claim. Raw inputs, names, addresses and warning/error strings do not leave typed diagnostic JSON. Existing AsOf=1000 / At=699 stale fixture and prior CLI byte output preserved. No ADS/IP/FQDN parser or backend/log collector added.

Exact implementation delta: six scoped files only (internal/nativeobserve/tunnel.go, internal/labcli/native_fixture.go, internal/labcli/runner.go, route.go, route_list.go, tunnel_guard.go); three new test files; original tests unchanged. Default root behavior preserved via wrappers. No real native source or mutation, user data or actual router.

## Actual CI gates

| Gate | Result |
|---|---|
| Full mod/ordinary/race/vet, ADS exact pinning, retirement, baseline builds | PASS — prior gates preserved |
| Prior all targeted identity/tunnel/diagnostic/console/config/lifecycle/standalone CLI/root-tagged gates | PASS — unchanged |
| Shared nativeobserve targeted repeat | PASS — 30/30 top-level (3 × 10), 0.014 s |
| Shared labcli typed fixture targeted repeat | PASS — 10/10 top-level, 0.011 s |
| Original standalone CLI targeted repeat | PASS — 110/110 top-level, 0.030 s |
| Existing root tunnel cases + new legacy wrapper parity targeted repeat | PASS — 30/30 top-level, 0.027 s |
| Corresponding race groups | PASS — nativeobserve 3/3 (1.020 s), labcli 1/1 (1.018 s), standalone 11/11 (1.040 s), root 3/3 (1.027 s) |
| Targeted vet | PASS |
| Standalone shared parser dependency inventory (CGO0) | PASS — 84 packages, 77 stdlib +7 own, no third-party or root legacy package |
| Shared nativeobserve/labcli compile-only tests | PASS — six ABI binaries SHA/ELF below |

Total targeted new gate: 180 repeat +18 race top-level PASS, 715 subtest PASS, zero targeted SKIP/FAIL. This includes all original root tunnel coexist/trailer subcases and CLI parity cases in their normal/race groups. Full-suite skip count not visible in non-verbose CI; required pinned historical check ran separately. No physical performance claim.

Actual standalone reference host smoke: all ten fixed accepted variants repeated byte-identical and all output hashes match the previously accepted [standalone evidence](2027-01-01-lab-cli.md). Diagnostic still 1149 bytes, SHA256 `26b171ba5e17ae9f37ec8fe5752a55fa81daf389bee135351b44699a5f86c1e7`. Exact plain 2.0.0 LAB status and invalid usage exit2/no stdout/fixed stderr preserved. Host synthetic only. Actual root executable remains **HOLD/not run**, not inferred from passing tagged tests/compile.

Dependency inventory explicitly verifies only stdlib and own `vward/internal/configtransfer, diagnostic, labidentity, nativeobserve, tunnelinventory, labcli` plus `vward/cmd/vward-lab`; no historical root/dnsproxy/QUIC packages in standalone reference. This verifies compiled dependency scope, not full startup inertness of historical root. No extra daemon/service/second engine.

## Compile-only shared test binaries

Go 1.25.1, Linux CGO_ENABLED=0, MIPS softfloat and ARM64 v8.0, `go test -c -trimpath`, private temporary directory and cleanup trap.

| Package / target | SHA256 from runner log | ELF evidence |
|---|---|---|
| nativeobserve / MIPSLE softfloat | `7d2c962876bfabf7d4916fc57360b9f8905a264026f0ad3e7f3c84c4c6e851cb` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| nativeobserve / MIPS BE softfloat | `79d99d3a2342b6cabf1a06e38b6fa3c9a1e94b29c4fb85b5868aba9436ddff61` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| nativeobserve / ARM64 | `885647b8cc971857180b4bf063de84e2412f41b9038ff67183cbfb933fcb65ab` | ELF64 little endian, AArch64 |
| labcli / MIPSLE softfloat | `b98c9dc19fedbcc9d78b13a451996c65482411ac2cf88b258d76243dded49d9f` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| labcli / MIPS BE softfloat | `2eb73f7768786a83609283c70ac66338a510611dd455816fc65f193f2977975d` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| labcli / ARM64 | `2210320d7d2acf888955a5e450fb121ea078be1da212ce9d74ca1382d9fbffc5` | ELF64 little endian, AArch64 |

Crosscompiled binaries neither executed nor uploaded; run artifacts verified empty. No QEMU/device execution, installation, packaging or release.

## Scope and retained HOLD

Main `eaeb42771108b8ae344f20febf234afd4dff7026` root-authorized separate three Markdown-only README/installation updates; dev `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` verified unchanged. This work modified lab only, no stable source/released artifacts/VERSION/production dependencies. User's 1.x no-panel decision remains separate; no UI change in this stage.

Visual and actual gofmt checks remain HOLD (prior unavailable tools), tagged root startup/transitive init, actual physical lifecycle fault coverage, real config/native/route/VPN/ADS runtime, ownership/readbacks, device/physical performance and deployment remain HOLD. No actual user files, accounts, config, network probes or router changes.

**Pure IPv4 diagnostic parser reuse/source/CI/standalone synthetic parity PASS; independent static review PASS; final evidence review pending.** Stop before any second parser, actual read-only source or runtime integration. One shared pure implementation serves legacy check and future 2.0.0 diagnostic; no duplicate application or protocol engine.
