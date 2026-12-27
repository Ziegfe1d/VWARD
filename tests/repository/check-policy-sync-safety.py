#!/usr/bin/env python3
from __future__ import annotations

import os
import re
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
AUDIT = ROOT / "components/policy-sync/scripts/vward-policy-audit.sh"
RECONCILE = ROOT / "components/policy-sync/scripts/vward-policy-reconcile.sh"


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


def extract_function(source: str, name: str) -> str:
    pattern = rf"(?ms)^{re.escape(name)}\(\)\n\{{\n.*?^\}}\n"
    match = re.search(pattern, source)
    if not match:
        fail(f"missing shell function: {name}")
    return match.group(0)


def run_shell(script: str, args: list[str], env: dict[str, str] | None = None) -> subprocess.CompletedProcess[str]:
    with tempfile.NamedTemporaryFile("w", delete=False, encoding="utf-8") as handle:
        handle.write("#!/bin/sh\nset -u\n")
        handle.write(script)
        path = handle.name
    try:
        return subprocess.run(
            ["/bin/sh", path, *args],
            text=True,
            stdout=subprocess.PIPE,
            stderr=subprocess.PIPE,
            env=env,
            check=False,
        )
    finally:
        os.unlink(path)


audit_source = AUDIT.read_text(encoding="utf-8")
reconcile_source = RECONCILE.read_text(encoding="utf-8")

for name, source in (("audit", audit_source), ("reconcile", reconcile_source)):
    if 'sed -n "/^object-group fqdn $' in source:
        fail(f"{name} still contains prefix-based FQDN group parsing")

    group_members = extract_function(source, "group_members")

    fixture = """\
dns-proxy
    route object-group domain-list1 nwg1
    route object-group domain-list10 nwg1
    route object-group domain-list11 nwg1
!
object-group fqdn domain-list1
    description Youtube
    include youtube.com
!
object-group fqdn domain-list10
    description GGSEL
    include ggsel.net
!
object-group fqdn domain-list11
    description Supercell
    include clashmini.com
    include supercellstore.com
!
"""

    with tempfile.NamedTemporaryFile("w", delete=False, encoding="utf-8") as cfg:
        cfg.write(fixture)
        cfg_path = cfg.name

    try:
        result = run_shell(
            group_members
            + '\ngroup_members domain-list1 "$1"\n'
            + 'printf "%s\\n" "---"\n'
            + 'group_members domain-list11 "$1"\n',
            [cfg_path],
        )
    finally:
        os.unlink(cfg_path)

    if result.returncode != 0:
        fail(f"{name} group parser execution failed: {result.stderr.strip()}")

    expected = "youtube.com\n---\nclashmini.com\nsupercellstore.com\n"
    if result.stdout != expected:
        fail(f"{name} group isolation mismatch: {result.stdout!r}")

ndm_cmd = extract_function(reconcile_source, "ndm_cmd")
group_members = extract_function(reconcile_source, "group_members")
membership_state = extract_function(reconcile_source, "membership_state")

if "no such entry" not in ndm_cmd:
    fail("ndm_cmd does not reject Keenetic 'no such entry' semantic errors")
if '"$ROLLBACK" \\\n        "$POSTSAVE"' not in reconcile_source:
    fail("cleanup does not include POSTSAVE in the rm command")

with tempfile.TemporaryDirectory() as td:
    td_path = Path(td)
    fake_ndmc = td_path / "ndmc"

    fake_ndmc.write_text(
        "#!/bin/sh\n"
        "echo 'Network::ObjectGroup: domain-list1: no such entry: clashmini.com'\n"
        "exit 0\n",
        encoding="utf-8",
    )
    fake_ndmc.chmod(0o755)

    env = os.environ.copy()
    env["PATH"] = f"{td}:{env.get('PATH', '')}"

    result = run_shell(ndm_cmd + '\nndm_cmd "test command"\n', [], env)
    if result.returncode == 0:
        fail("ndm_cmd accepted semantic error with process rc=0")

    fake_ndmc.write_text("#!/bin/sh\necho 'ok'\nexit 0\n", encoding="utf-8")
    fake_ndmc.chmod(0o755)

    result = run_shell(ndm_cmd + '\nndm_cmd "test command"\n', [], env)
    if result.returncode != 0:
        fail("ndm_cmd rejected a successful command")

    fixture = td_path / "running-config"
    fixture.write_text(
        "object-group fqdn domain-list1\n"
        "    include youtube.com\n"
        "!\n"
        "object-group fqdn domain-list11\n"
        "    include clashmini.com\n"
        "!\n",
        encoding="utf-8",
    )

    fake_ndmc.write_text(
        "#!/bin/sh\n"
        f"cat '{fixture}'\n"
        "exit 0\n",
        encoding="utf-8",
    )
    fake_ndmc.chmod(0o755)

    # Running configuration comes through the shared profile helper (RCI, then ndmc).
    profile_source = (ROOT / "components/runtime/lib/vward-device-profile.sh").read_text(encoding="utf-8")
    env["VWARD_CURL_BIN"] = "/nonexistent/curl"
    # The timing of every request to Keenetic (fix.33.2) is not what this test looks at.
    functions = "\n".join(("vward_uptime_cs() { _VCS=0; }\nvward_keenetic_timed() { :; }",
                           extract_function(profile_source, "vward_tool"),
                           extract_function(profile_source, "vward_running_config"),
                           group_members, membership_state))

    result = run_shell(functions + '\nmembership_state domain-list1 clashmini.com\n', [], env)
    if result.returncode != 1:
        fail(f"membership_state falsely found clashmini.com in domain-list1: rc={result.returncode}")

    result = run_shell(functions + '\nmembership_state domain-list11 clashmini.com\n', [], env)
    if result.returncode != 0:
        fail(f"membership_state missed clashmini.com in domain-list11: rc={result.returncode}")

# Only public subnets reach the tunnel: a home, provider or reserved range there would take the
# router's own answers too (an SSH session from the internet). The filter of build_catalog, run.
sync_source = (ROOT / "components/policy-sync/scripts/vward-policy-sync.sh").read_text(encoding="utf-8")
m = re.search(r"awk -F'\[\./\]' '(.*?)' \"\$FILE\"", sync_source, re.S)
if not m:
    fail("build_catalog has no filter of reserved ranges")
sample = "8.8.8.0/24\n10.0.0.0/8\n192.168.1.0/24\n100.64.0.0/10\n1.2.3.4/32\n0.0.0.0/0\n172.0.0.0/8\n172.20.0.0/16\nfoo\n224.0.0.0/4\n91.108.4.0/22\n1.0.0.0/7\n300.1.1.0/24\n"
kept = subprocess.run(["awk", "-F[./]", m.group(1)], input=sample, text=True, capture_output=True).stdout.split()
if kept != ["8.8.8.0/24", "1.2.3.4/32", "91.108.4.0/22"]:
    fail(f"reserved, private or too wide subnets pass the filter: {kept}")

# A route to one address Keenetic already has (shown without its mask) is not added and saved
# again every hour.
with tempfile.TemporaryDirectory() as td:
    t = Path(td)
    (t / "catalog").mkdir(); (t / "work").mkdir()
    (t / "catalog/google.cidr").write_text("74.125.247.128/32\n8.8.8.0/24\n")
    (t / "cats").write_text("google\n")
    (t / "running").write_text("ip route 74.125.247.128 OpkgTun2 auto\nip route 8.8.8.0 255.255.255.0 OpkgTun2 auto\n")
    (t / "owned").write_text("74.125.247.128/32\n8.8.8.0/24\n")
    script = "\n".join(extract_function(sync_source, name) for name in
                       ("prefix_mask", "route_line", "policy_route_change", "policy_save", "policy_route_index", "policy_route_states", "policy_route_rows", "policy_endpoint_snapshot", "policy_endpoint_hold", "restore_config_usable", "reconcile_routes")) + f"""
log() {{ :; }}
ndm() {{ echo "$*" >> "{t}/ndm.log"; }}
WORK="{t}/work"; CATALOG="{t}/catalog"; OWNED="{t}/owned"; OWNED_DEVICE="{t}/owned-device"; ACTIVE="{t}/active"
SHRINK_PENDING="{t}/shrink.pending"; LAST_GOOD="{t}/last-good"; LISTS_CONF="{t}/lists.conf"
RT=OpkgTun2; WG=OpkgTun2; VWARD_ROOT_PREFIX="{t}"
reconcile_routes "{t}/running" "{t}/cats"
"""
    r = run_shell(script, [])
    if r.returncode != 0 or (t / "ndm.log").exists() or "ADDED=0" not in r.stdout or "CONFIG_SAVE=NOT_NEEDED" not in r.stdout:
        fail(f"a /32 route Keenetic shows without its mask is added and saved again: {r.stdout} {r.stderr}")

with tempfile.TemporaryDirectory() as td:
    t = Path(td)
    chain = (AUDIT.parent / "vward-policy-chain.sh").read_text(encoding="utf-8")
    chain = chain.replace('/opt/bin/vward-policy-audit.sh', str(t / 'audit'))
    chain = chain.replace('/opt/bin/vward-policy-sync.sh', str(t / 'subnet'))
    chain = chain.replace('/opt/var/log/vward-policy-audit-summary.log', str(t / 'summary'))
    chain = chain.replace('/opt/var/log/vward-policy-audit-chain.log', str(t / 'chain.log'))
    (t / 'chain').write_text(chain)
    (t / 'admission').write_text(
        'vward_component_gate() { :; }\nvward_admission_enter() { :; }\n'
        f'vward_admission_leave() {{ echo left >> "{t}/admission.log"; }}\n'
    )
    (t / 'audit').write_text(
        '#!/bin/sh\n'
        'case "$AUDIT_TEST_ACTION" in\n'
        '    signal) kill -"$AUDIT_TEST_SIGNAL" "$PPID"; exit 1 ;;\n'
        '    error) exit 2 ;;\n'
        'esac\n'
        f'echo "2026-11-26 00:11:00|duration=60s|targets=1|checked=1" >> "{t}/summary"\n'
    )
    (t / 'subnet').write_text(
        '#!/bin/sh\n'
        f'echo started >> "{t}/subnet.log"\n'
        '[ "$AUDIT_TEST_ACTION" != after_scan ] || kill -TERM "$PPID"\n'
    )
    for name in ('audit', 'subnet'):
        (t / name).chmod(0o755)

    def run_chain(action: str, signal: str = ''):
        for name in ('chain.log', 'summary', 'admission.log', 'subnet.log'):
            (t / name).unlink(missing_ok=True)
        busybox = shutil.which('busybox')
        shell = [busybox, 'sh'] if busybox else ['/bin/sh']
        env = os.environ | {'VWARD_ADMISSION_LIB': str(t / 'admission'),
                            'AUDIT_TEST_ACTION': action, 'AUDIT_TEST_SIGNAL': signal}
        result = subprocess.run(shell + [str(t / 'chain')], env=env, capture_output=True, text=True, timeout=10)
        if (t / 'admission.log').read_text() != 'left\n':
            fail('policy chain did not release update admission')
        return result.returncode, (t / 'chain.log').read_text(), (t / 'subnet.log').exists()

    for signal in ('TERM', 'INT', 'HUP'):
        rc, log, subnet = run_chain('signal', signal)
        if rc != 1 or subnet or log.count(f'CHAIN_ABORT signal={signal}\n') != 1:
            fail(f'policy scan lost its terminal event for {signal}: {log!r}')
    rc, log, subnet = run_chain('error')
    if rc != 2 or subnet or log.count('CHAIN_ABORT audit_rc=2\n') != 1:
        fail('policy chain changed the normal audit error path')
    rc, log, subnet = run_chain('after_scan')
    if rc != 1 or not subnet or 'AUDIT_CONFIRMED' not in log or 'CHAIN_ABORT signal=' in log:
        fail('an interruption after the confirmed scan must not mark the audit as aborted')

print("POLICY_SYNC_SAFETY=PASS")

# Execute the actual reconcile entrypoint. Redirect only its fixed filesystem
# roots; native DNS/HTTP/config commands below are local fixtures, never sockets.
def reconcile_native_dns_gate(shell, mode, native, expected):
    with tempfile.TemporaryDirectory() as td:
        t = Path(td)
        opt = t / "opt"
        tmp = t / "run"
        tmp.mkdir()
        bindir = opt / "bin"
        bindir.mkdir(parents=True)
        def executable(name, body):
            p = bindir / name
            p.write_text("#!/bin/sh\n" + body)
            p.chmod(0o755)
        script = t / "reconcile"
        script.write_text(reconcile_source.replace("/tmp/", "@T@/").replace("/opt/", str(opt)+"/").replace("@T@", str(tmp)))
        state = opt / "var/lib/vward/policy-audit"
        state.mkdir(parents=True)
        live = opt / "var/lib/vward/route-engine"
        live.mkdir()
        (opt / "var/log").mkdir()
        host = "sample.example"
        (state / "candidates.txt").write_text(f"{host}|user-list|3|200|0.02\n")
        now = int(time.time())
        (state / (host+".state")).write_text(f"LAST_RESULT=DIRECT_OK\nLAST_CHECK={now}\nOK_STREAK=3\n")
        old = live / (host+".state")
        old.write_text("STATUS=KEEP_PREVIOUS\n")
        cfg = t / "cfg"
        before = ("dns-proxy\n    route object-group user-list OpkgTun0 auto\n!\n"
                  f"object-group fqdn user-list\n    include {host}\n    include keep.example\n!\n"
                  "ip name-server 192.0.2.1:65154 other.example\nip name-server 1.0.0.1 cloud.example on ISP\n")
        cfg.write_text(before)
        (bindir / "vward-policy-audit.sh").write_text("SUCCESS_THRESHOLD=2\n")
        profile = t / "profile"
        profile.write_text("vward_profile_load() { VWARD_WAN_DEVICE=eth3; VWARD_TUNNEL_DEVICE=OpkgTun0; VWARD_DNS_SERVER=192.0.2.1; }\nvward_running_config() { cat \"$T/cfg\"; }\nnslookup() { \"$T/opt/bin/nslookup\" \"$@\"; }\n")
        admission = t / "admission"
        admission.write_text("vward_component_gate() { :; }; vward_admission_enter() { :; }; vward_admission_leave() { :; }\n")
        executable("nslookup", "echo local >> \"$T/calls\"\n" + native)
        executable("vward-route-resolve4.sh", 'echo external >> "$T/calls"; printf "Name: sample.example\\nAddress 1: 192.0.2.8\\n"')
        executable("curl", 'echo http >> "$T/calls"; echo "200|0.02"')
        executable("ndmc", '''echo "$2" >> "$T/mutations"
case "$2" in
    "no object-group fqdn user-list include sample.example")
        grep -v '^    include sample[.]example$' "$T/cfg" > "$T/cfg.new" && mv "$T/cfg.new" "$T/cfg" ;;
    "system configuration save") : ;;
    *) exit 99 ;;
esac
''')
        r = subprocess.run([*shell, str(script)], env=dict(os.environ, T=td, VWARD_PROFILE_LIB=str(profile),
                           VWARD_ADMISSION_LIB=str(admission), DRY_RUN=mode), text=True, capture_output=True, timeout=6)
        assert r.returncode == 0, (r.returncode, r.stdout[-1000:], r.stderr)
        writes = (t / "mutations").read_text().splitlines() if (t / "mutations").exists() else []
        calls = (t / "calls").read_text().splitlines()
        assert ("CONFIRMED_DIRECT:" in r.stdout) == (expected == "allow"), (shell, expected, writes, calls, r.stdout[-900:])
        if expected == "allow":
            assert calls == ["local", "external", "http"], calls
            if mode == "0":
                assert writes == ["no object-group fqdn user-list include sample.example", "system configuration save"], writes
                assert cfg.read_text() == before.replace("    include sample.example\n", "")
                assert "STATUS=DIRECT_OK" in old.read_text()
                return
            assert "WOULD_REMOVE:" in r.stdout
        else:
            assert calls == ["local"], (expected, calls)
            assert ("LOCAL_DNS_UNVERIFIED:" in r.stdout) == (expected == "hold"), r.stdout
        assert not writes and cfg.read_text() == before and old.read_text() == "STATUS=KEEP_PREVIOUS\n"

native_header = 'printf "Server: 192.0.2.1\\nAddress 1: 192.0.2.1\\n\\n"\n'
def answer(s):
    return native_header + "printf '%s\\n' 'Name: sample.example' '" + s + "'\n"
native_cases = {
    "eagain": (native_header + 'echo "Resource temporarily unavailable" >&2; exit 1', "hold"),
    "partial-nonzero": (answer("Address 1: 192.0.2.8") + "exit 1", "hold"),
    "empty-rc0": (native_header + "exit 0", "hold"),
    "ipv6-only": (answer("Address 1: 2001:db8::8"), "hold"),
    "invalid-address": (answer("Address: 999.0.1.1"), "hold"),
    "sinkhole": (answer("Address 1: 0.0.0.0"), "block"),
    "mixed-sinkhole": (answer("Address 1: 192.0.2.8") + 'echo "Address 2: :: sample.example"', "block"),
    "valid": (answer("Address 1: 192.0.2.8"), "allow"),
    "valid-plain": (answer("Address: 192.0.2.8"), "allow"),
}
for sh in [["sh"]] + ([[shutil.which("busybox"), "ash"]] if shutil.which("busybox") else []):
    for case, (native, verdict) in native_cases.items():
        for mode in ("0", "1"):
            reconcile_native_dns_gate(sh, mode, native, verdict)
    print(f"LOCAL_DNS_GATE=PASS shell={sh} cases={len(native_cases)*2}")
