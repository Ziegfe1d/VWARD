# VWARD 2.0.0 LAB — common CLI runner and tagged root entry / evidence

Date: 2027-01-01 UTC. Lab branch only. Shared synthetic read-only CLI and mutually exclusive root build entry points; no parser adapter, operational runtime, package or release.

- Accepted standalone CLI evidence `6995ad0766c376b8269db176cc931bf4a5cadd63` ([evidence](2027-01-01-lab-cli.md)); [approved Stage A plan](../plans/2027-01-01-lab-core-entry.md), immutable `cecc75e5a8cac438ddcdd09c3d9e778a3650f3e6).
- Test-first commit `cd46ced7e223cde114485407ad3ade01ae923045`: [RED run 53126653253 / job 164513661176](https://github.com/Ziegfe1d/VWARD/actions/runs/53126653253/job/164513661176). Only new tagged parity gate failed as expected: missing vward/internal/labcli; prior gates green. No tagged root executable execution.
- Implementation `b144bf69e941f62acd88aa3aef23046cf93400b8`: [GREEN run 53127570718 / job 164516543615](https://github.com/Ziegfe1d/VWARD/actions/runs/53127570718/job/164516543615), all steps incl tagged parity passed; independent mechanical source-scope review PASS confirmed.
- Final CI-only verification commit `529acaaeb30ea2d76126bdbad2989188cda6c8d0`: [run 53128558285 / job 164519617391](https://github.com/Ziegfe1d/VWARD/actions/runs/53128558285/job/164519617391). Exact checkout SHA verified in logs, Go 1.25.1 Linux amd64. CI append +44/−0, prior gates preserved; all job steps completed SUCCESS. Root host executable smoke intentionally withheld pending transitive initialization safety, per independent review.

## Exact source scope

Mechanical inverse comparison proves original main.go byte-for-byte identical after reverting only `func legacyMain()` to `func main()`: legacy body and 1.0.27 version constant unchanged. The relocated `internal/labcli/runner.go` is byte-for-byte identical to verified standalone runner after inverse package/export/comment renames; no fixture/command/output logic change. Existing cmd/vward-lab/runner.go is now a tiny delegate; its existing 11 tests are unchanged. Root entry_default.go (`!vward_lab`) calls legacyMain; entry_lab.go (`vward_lab`) invokes only labcli.Run, os.Args/stdout/stderr/exit, no fallback. Tagged test-only parity and operational command refusal. No parser diagnostics adapter or other source change.

No default root executable was manually run; default 1.0.27 semantics established by exact unchanged legacy body and existing compilation/regressions. The tagged entry reports plain 2.0.0 with separate LAB/NOT RELEASE/synthetic status in tests only. Shared runner is a single implementation; existing standalone command retained as verified test/reference wrapper, not a second shipped program or daemon.

## Actual CI gates

| Gate | Result |
|---|---|
| Go module verify, ADS pinned normal/race and synthetic, retirement regressions | PASS |
| Full normal tests | PASS — vward 38.879 s, standalone CLI 0.008 s |
| Full race tests | PASS — vward 79.062 s, standalone CLI 1.033 s |
| Full vet | PASS |
| Prior all targeted identity/tunnel/diagnostic/console/config/lifecycle/standalone CLI gates, baseline and prior crosscompiles | PASS — unchanged |
| Tagged root parity | PASS — 2/2 initial tests, 0.003 s |
| Tagged root targeted repeat | PASS — 20/20 top-level PASS (2 × 10), 0.005 s |
| Tagged root targeted race | PASS — 2/2 top-level PASS, 1.013 s |
| Tagged root vet | PASS |
| Actual read-only go list inventory, CGO=0 | PASS — exact files/dependencies below |
| Tagged root host + three ABI executables and three cross test binaries | PASS — compile only, SHA/ELF below |
| Tagged root executable host smoke | **HOLD — not executed**, transitive init inertness not proven |

24 targeted tagged top-level PASS, zero targeted SKIP/FAIL; full-suite skip count not visible in non-verbose CI. Prior standalone synthetic executable smoke stayed green, but this is not tagged root executable startup evidence. No physical performance claim.

## Exact source/dependency inventory and startup boundary

CI `go list` for CGO_ENABLED=0 reported 35 GoFiles in each root build. Common 34:
`ads.go, ads_engine.go, ads_migration.go, ads_ownership.go, ads_policy.go, ads_policy_gate.go, auto_route.go, auto_seen.go, auto_worker.go, catalog_pending.go, catalogs.go, component_state.go, domains.go, domains_linux.go, failover.go, ip6_check.go, ip_categories.go, ip_retirement.go, main.go, native_capacity.go, network.go, network_discover.go, reinstall.go, route.go, route_list.go, runtime_security.go, server_selection.go, service_health.go, service_map.go, setup_country.go, tunnel_guard.go, uninstall.go, vpn.go, vpn_retirement.go`. Default includes exactly entry_default.go, tagged includes exactly entry_lab.go. Tagged adds only direct import vward/internal/labcli relative to default. Both still compile historical root source and imports.

Static lexical inspection of all 35 exact tagged root source files found no explicit func init() declarations; top-level var initialization consists of fixed literal data, indexServices (maps/strings), catalogRootAncestors closure (maps/strings), and netip constant parsing. This inspection is limited to root source, not a transitive startup proof. The actual tagged `go list -deps` inventory logs all package/source names and imports: 300 packages including root, 193 stdlib and 107 nonstdlib/internal (including DNSProxy, GoLibs, miekg/dns, QUIC/crypto/net transitive packages and own packages). Historical package initializers still potentially run before main. Full transitive initializer/callgraph inertness was not established; source inventory and a passing test entry do not prove absence of real startup side effects.

Therefore the actual tagged root executable was **not run**, even for version. It was compiled only. Previously proven standalone wrapper remains the only separately verified synthetic CLI executable. No workaround or alternative runtime activation. Any future root execution or parser-adapter integration must address unnecessary historical dependency startup with separate review; no second protocol engine or daemon.

## Compile-only tagged root binary evidence

Actual Go 1.25.1, Linux CGO_ENABLED=0, `go build -tags vward_lab -trimpath`, three architecture test binaries `go test -tags vward_lab -c -trimpath`. Private temporary directory and cleanup trap. No executable or cross test binary run/upload.

| Target | Tagged root executable SHA256 | Compile-only test binary SHA256 | ELF identity |
|---|---|---|---|
| Linux amd64 | `d6830b0c2d43419322807a8774cc1ce4a69e66675c855fb55a6bbb098fbecb59` | — | ELF64 little endian, x86-64 |
| Linux MIPSLE softfloat | `e19278de2d7e882c002ab88fb8795f5181c94b1f5ac88e6821af75be14e67d27` | `9c8b11e4e6a1e98cea615e220e75510a5041f695f427d022244b3ac686cfebf1` | ELF32 little endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| Linux MIPS BE softfloat | `3ffb55da9d00da6e279ed568206481e20c68cd92f67bd0531261679652b9d991` | `46bed2288bcc23ec4ed039d6502d44ff6f0d577095a52f99b96866c2b235abe1` | ELF32 big endian, MIPS R3000, cpic/o32/mips32, FP ABI soft float |
| Linux ARM64 | `d2a876f109865988d3d2c97adb6ea406ff41c1e89963a4ad571c578ab1b81c24` | `f9c4d137c19a98d8bf56073f029b12afd1cb3a7f95077309d186c5475eab32f1` | ELF64 little endian, AArch64 |

All seven nonempty binaries verified; run artifacts empty. No QEMU/device execution, installation, package, release or readiness claim.

## Retained HOLD and branch scope

Visual and actual gofmt checks remain HOLD (prior environment limitations; no formatting claim). Unsupported actual lifecycle fault scenarios, root startup/transitive init, real config/native/route/VPN/ADS runtime, physical acceptance, permissions/auth/TLS, actual router data or deployment remain HOLD. No parser adapter, no actual runtime or network probe added; no additional background process. Stable 1.x migration is separate.

Main `fb1b25e29a2c9bc082c3fd645b68d11616bf1def` root-authorized README-only work; dev `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` verified unchanged. This work modified lab only, no stable release/code/artifacts, version or package change.

**Stage A CI/source/entry parity and compile-only PASS; tagged root executable startup/smoke HOLD; independent final review pending.** Stop before any parser adapter. Next plan separately reviews minimal existing pure parser reuse on fixed synthetic fixtures through shared runner without unnecessary historical runtime initialization. No real paths/network/router until separate authority.
