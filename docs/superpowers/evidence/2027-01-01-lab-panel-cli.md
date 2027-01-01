# VWARD 2.0.0 LAB — integrated shared report / offline panel / CLI evidence

Date: 2027-01-01 UTC. Lab branch only; not an installation, release, actual native source or operational VPN/ADS interface.

- Accepted base `5c6d803fd4c2f0082a672890202fb2398b889a90`: [pure IPv4 parser evidence](2027-01-01-lab-native-observe.md).
- [Approved integrated milestone plan](../plans/2027-01-01-lab-panel-cli.md) and test-only RED `bcf5d966b03270c67224572c6cfcf47323600644`: [run 53133150793 / job 164533976979](https://github.com/Ziegfe1d/VWARD/actions/runs/53133150793/job/164533976979). Actual log confirms missing labreport non-test implementation and undefined Diagnostic/Events; no observed legacy runtime regression.
- Implementation `672e72badfb11c21bdcbf69b981de6d2ba5fb328`: [GREEN run 53134085409 / job 164536907507](https://github.com/Ziegfe1d/VWARD/actions/runs/53134085409/job/164536907507). Full prior gates pass. Independent static review PASS confirmed for this exact source.
- Final tests/CI gate `5e9f329c89e0a55753b406a45f59da89c78b599b`: [run 53134997278 / job 164539751447](https://github.com/Ziegfe1d/VWARD/actions/runs/53134997278/job/164539751447). Checkout exact SHA verified; Go 1.25.1 Linux amd64. All job steps GREEN. Exact file content readback verified for all changes; final gate independent review pending.

## One implementation, no new runtime

Existing fixed native observation and tests moved mechanically from labcli to labreport; `nativeobserve` pure parser untouched. Single `labreport.Diagnostic()` / `Events()` constructs fixed typed report and event summary. Existing CLI JSON and existing `console.buildPanel` / `renderPanel` consume the same outputs. `panel preview` exact fixed sequence emits static self-contained HTML to stdout only, bounded 16 KiB, from existing embedded template and fixed CSS. Offline branch includes restrictive meta CSP, no script, button, form or external file/resource links; uses system light/dark CSS. Existing HTTP in-process handler auth-decision and CSP unchanged, no new endpoint/listener. No files written/read (apart from compile-time embedded assets); no external data, real router config, actual runtime/network, routes, new daemon or alternate parser/engine. No real auth bypass.

Operational truth: LAB, synthetic data and read-only; version 2.0.0 in fixture; configured mode not operational state. Existing overview/VPN/routes/ADS/system-journal sections show stale IPv4 conflict evidence, unavailable VPN backend, ADS not installed *in fixture*, known zero domain groups, unknown events, actual client path not measured. No actual observations or route application. Offline/recorder main HTML byte parity from same typed reports verified. Existing CSS/JS retained; static output contains no JS (system theme only). No fake operational controls. User could inspect standalone-generated static document only in an authorized offline viewer after visual gate; no preview published or uploaded.

## Actual CI and host evidence

Full modules, ADS pinned historical regression normal/race, retirement fixture, ordinary/race/vet, prior identity/tunnel/diagnostic/console/config/lifecycle/root-entry/standalone/parity and three-ABI gates SUCCESS. Tagged root test runner parity now includes exact panel preview, no tagged executable execution. Existing writer tests short/error/full-error/nil now include HTML. New targeted group (labreport + integrated CLI/console): 50 top-level repeat +5 race, 88 subtests, no skips/failures. Host timings only: labreport repeat 0.011s / race 1.016s; labcli 0.032s / 1.032s; console 0.014s / 1.021s. No resource/performance guarantee. Standalone dependency inventory 196 packages (187 stdlib +9 own), larger due reuse of existing net/http/template console package; no historical root or third-party dependency. This is a compilation graph, not measured RAM or runtime isolation.

Actual host binary SHA256 `c620f7742ffe19b553d29e3dc9b40a14e557250c0c37b84459d7cb8fece7e2e2`. Eleven exact fixed command variants each run twice with byte-identical output, success/empty stderr. Actual old output checksum verification six assertions all OK; help/no-args changed only by intended 16-byte command line. Invalid usage exit2/no stdout/fixed error retained. 

| Command variants | bytes | SHA256 |
|---|---:|---|
| no args, help, --help | 263 | `f88dad58e0e213a95c769326d18ff16b34adbb99e7c52151ed453497ad7fbff4` |
| version, --version | 49 | `c972d4ced92e2148f00866cd870d5ca090d5833e99b94ac8544308adffb57807` |
| info | 126 | `96b45d33c184d211bc93ea6cc69d2fb3025e018c44ded7b25ba8e157e6475763` |
| diagnostic | 1149 | `26b171ba5e17ae9f37ec8fe5752a55fa81daf389bee135351b44699a5f86c1e7` |
| logs summary | 144 | `60e058775a417dc524ad9503fedba2b01a83342ea914ba997f14898877e3a9c3` |
| tunnel inventory | 600 | `ce7a149b3e511d69096caa164eb17f46394245b667b2c85294467c04358c2666` |
| config preview | 195 | `e3ebb7bc5cb89a8d52ea30f515969096f4e83a2b2692270cc7750ab8205d111a` |
| panel preview | 6143 | `22c2963a9f14cb1e9b990d3953a471543a8868cc838d34148f5049671b83301d` |

Actual new HTML marker and forbidden external resource/script/button/form checks PASS. This is content/semantic verification, **not visual browser rendering**.

## Compile-only ABI binaries

All target outputs temp-only, no execution/upload. ELF32 MIPS R3000/cpic/o32/mips32/softfloat for MIPS LE/BE; ELF64 little-endian AArch64 for ARM64, Go 1.25.1 CGO0.

| Target | Standalone SHA256 | Standalone test SHA256 | Shared labreport test SHA256 |
|---|---|---|---|
| MIPSLE | `05127bb60b3700993204a110f64ab78b876b553bde54397493a9ccc147047bae` | `7cc98ece3123bf353f9255bf42210250235d0f7119bbbe1ff0772082ee9d2a79` | `df0a4a3c2578b75873d512d0226e8c93c7e3d8916b9d56607c402a0b677f0bb2` |
| MIPS BE | `2a8c3f1ca6d98d6cdd204b238f0feb64ba5bc3fdac7f7f7cdf6056521ceed8eb` | `5e53d4c1b5b30dc2f83017db9bf73341975dec9f234386da7c3159bce5f4d1f0` | `8670b3c26d44dc1fe44d232f3248c16a798f839fd965d241329e46351b08784a` |
| ARM64 | `eab87c81565e4c7303cfea8ab108aadacb6456b196b037b1595c272dfb9e48ed` | `fef1b3f8660000a687dc84321d321f6f2164355896c5aae0e717b3f91729dd88` | `a4bd86573ca1c219c5ea41299bfe10bfa1f3e47c2eed00893d300088357e3195` |

Actual artifact list empty. No cross-target execution, build identity is not compatibility/installation evidence.

## Remaining HOLD / scope

Browser visual 320/390/1366 light/dark outstanding; missing permitted offline browser tool in current environment (prior data URL restriction not bypassed), actual rendered preview not inspected. Gofmt verification remains HOLD; no formatter execution claimed. Existing tagged-root startup/smoke HOLD, actual physical lifecycle fault injection/rollback, native source adapter, real router/user data, authentication/TLS, route/ADS/VPN control, local installation, physical performance/compatibility remain HOLD. No real data/device/access/network/listener/writes; no publication of preview or artifacts. Default 1.0.27, source/package/release remain unchanged by lab operation. Main docs-only independent revisions through `16dcd7fd93dbb18f0ad8fbc89838c17b718f7ec1` (8 Markdown files since previously authorized main aaf7fa9); dev `bbfc04a884ab0d026f46eebd974362d8d2b0cc23` unchanged. Lab only fast-forward. Stop before any actual adapter; final independent review pending.
