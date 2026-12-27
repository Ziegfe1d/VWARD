#!/usr/bin/env python3
"""A working tunnel is not called dead. Through VLESS (and AmneziaWG's engine) a TLS page from
1.1.1.1 takes seconds on the router; with a 2-second limit the VPN agent switched a working
VLESS tunnel off in Keenetic right after it was enabled (2026-10-07). The VPN agent and the
tunnel check wait as long as the engine's own check (8 s), and the agent gives a restarted
engine time to come up before it judges."""

import hashlib
import os
import re
import subprocess
import tempfile
from pathlib import Path
from curl_turn_fixture import curl_turn_fixture

ROOT = Path(__file__).resolve().parents[2]


def fail(message: str) -> None:
    raise SystemExit(f"TUNNEL_PROBE=FAIL: {message}")


engine = (ROOT / "components/tunnel-guard/scripts/vward-vless-engine.sh").read_text()
m = re.search(r"--max-time (\d+)", engine.split("connected() {", 1)[1])
engine_max = int(m.group(1)) if m else 8
for path in ("components/tunnel-guard/scripts/vward-tunnel-guard.sh", "components/tunnel-guard/scripts/vward-tunnel-health.sh"):
    s = (ROOT / path).read_text()
    c = re.search(r'--connect-timeout "\$\{VWARD_PROBE_CONNECT:-(\d+)\}"', s)
    t = re.search(r'--max-time "\$\{VWARD_PROBE_MAX:-(\d+)\}"', s)
    if not c or not t or int(c.group(1)) < 3 or int(t.group(1)) < engine_max:
        fail(f"{path}: the probe through a tunnel is shorter than the engine's own check ({engine_max} s)")
guard = (ROOT / "components/tunnel-guard/scripts/vward-tunnel-guard.sh").read_text()
k = re.search(r'VWARD_GUARD_KICK_WAIT:-(\d+)', guard)
if not k or int(k.group(1)) < 15 or guard.count('wg_wait "${VWARD_GUARD_KICK_WAIT:-') != 2:
    fail("the VPN agent judges a restarted engine before it can come up (both after a failure and on the way back)")


def check_delivery():
    source = (ROOT / "components/tunnel-guard/scripts/vward-tunnel-quality.sh").read_text()
    expected = int(re.search(r"^DELIVERY_BYTES=(\d+)$", source, re.M)[1])
    digest = hashlib.sha256(b"x" * expected).hexdigest()
    fixture_source = re.sub(r"^DELIVERY_SHA256=[a-f0-9]+$", f"DELIVERY_SHA256={digest}", source, flags=re.M)
    with tempfile.TemporaryDirectory() as work:
        root = Path(work)
        quality = root / "quality.sh"
        quality.write_text(fixture_source)
        (root / "net/tun1").mkdir(parents=True)
        (root / "net/tun1/ifindex").write_text("7\n")
        (root / "vless").mkdir()
        (root / "vless/tunnels.tsv").write_text("1\tTunnel1\n")
        (root / "profile.sh").write_text(curl_turn_fixture() + """
vward_profile_load() { VWARD_WAN_DEVICE=eth0; }
vward_valid_ndm_name() { [ "$1" = Tunnel1 ]; }
vward_valid_ifname() { [ -n "$1" ]; }
vward_valid_ipv4() { [ -n "$1" ]; }
vward_device_map() { :; }
vward_map_vpns() { printf 'Tunnel1 %s\\n' "$TEST_DEVICE"; }
ip() {
    case "$*" in
        '-f inet route get 192.0.2.1 oif tun1')
            [ "$TEST_MODE" != "no_readback" ] || return 1
            printf '%s\\n' '192.0.2.1 dev tun1' ;;
        '-f inet -o addr show dev tun1')
            printf '%s\\n' '7: tun1 inet 198.18.1.1/24 scope global tun1'
            if [ "$TEST_MODE" = "ambiguous_source" ]; then
                printf '%s\\n' '7: tun1 inet 198.18.1.2/24 scope global tun1'
            fi ;;
        '-f inet route get 192.0.2.10 from 198.18.1.1 oif tun1')
            [ "$TEST_MODE" != "no_readback" ] || return 1
            if [ "$TEST_MODE" = "pre_route_conflict" ]; then
                printf '%s\\n' '192.0.2.10 from 198.18.1.1 dev tun1 dev eth0'
            elif [ "$TEST_MODE" = "pre_linkdown" ]; then
                printf '%s\\n' '192.0.2.10 from 198.18.1.1 dev tun1 linkdown'
            elif [ "$TEST_MODE" = "pre_wrong_peer" ]; then
                printf '%s\\n' '192.0.2.11 from 198.18.1.1 dev tun1'
            else
                route=$TEST_ROUTE
                if [ "$TEST_MODE" = "post_change" ] && [ -s "$TEST_CURRENT_CALLS" ]; then route=eth0; fi
                printf '192.0.2.10 from 198.18.1.1 dev %s\\n' "$route"
            fi ;;
        *) return 1 ;;
    esac
}
""")
        curl = root / "curl"
        curl.write_text("""#!/usr/bin/env python3
import os
import sys
from pathlib import Path

args = sys.argv[1:]
device = args[args.index("--interface") + 1]
if "--proto" not in args:
    assert device == "tun1"
    print("h=1.1.1.1\\nip=192.0.2.1\\nloc=DE\\ncolo=FRA\\nvisit_scheme=http\\n200:0.1", end="")
    sys.exit(0)
assert device == "if!tun1" and args[0] == "--disable"
assert args[args.index("--noproxy") + 1] == "*" and "--location" not in args
assert args[args.index("--resolve") + 1] == "raw.githubusercontent.com:443:192.0.2.10"
assert "--insecure" not in args and "--retry" not in args
Path(os.environ["TEST_CURRENT_CALLS"]).write_text("contacted\\n")
assert args[args.index("--max-time") + 1] == "12"
assert args[-1].startswith("https://") and "?vward-diag=" in args[-1]
with open(os.environ["TEST_CALLS"], "a") as calls:
    calls.write(device + "\\n")
mode = os.environ["TEST_MODE"]
expected = int(args[args.index("--max-filesize") + 1])
response = Path(args[args.index("--output") + 1])
if mode in ("dns", "tls"):
    print("000 0.1  ")
    sys.exit(6 if mode == "dns" else 60)
if mode == "resource":
    response.write_bytes(b"404")
    print("404 0.1 198.18.1.1 192.0.2.10")
    sys.exit(0)
response.write_bytes(b"x" * (expected - 1 if mode == "partial" else expected) if mode != "corrupt" else b"y" * expected)
source = "198.18.1.2" if mode == "wrong_source" else "198.18.1.1"
peer = "192.0.2.11" if mode == "wrong_peer" else "192.0.2.10"
if mode == "ifindex_change":
    Path(os.environ["VWARD_SYSFS_NET"], "tun1", "ifindex").write_text("8\\n")
print("200 0.1", source, peer)
sys.exit(18 if mode == "partial" else 0)
""")
        curl.chmod(0o700)
        calls = root / "calls"
        env = os.environ | {"VWARD_TLS_BROKEN_FLAG": str(root/"tls.broken"),
            "VWARD_PROFILE_LIB": str(root / "profile.sh"),
            "VWARD_TUNNEL_QUALITY_DIR": str(root / "state"),
            "VWARD_SYSFS_NET": str(root / "net"),
            "VWARD_CURL_BIN": str(curl),
            "VWARD_VLESS_ETC": str(root / "vless"),
            "TEST_CALLS": str(calls),
        }
        current_calls = root / "current-calls"
        env["TEST_CURRENT_CALLS"] = str(current_calls)
        cases = [
            ("full", "tun1", "tun1", None, "bootstrap_required", 0, False),
            ("full", "tun1", "tun1", "192.0.2.10,192.0.2.11", "bootstrap_invalid", 0, False),
            ("full", "tun1", "tun1", "192.0.2.010", "bootstrap_invalid", 0, False),
            ("full", "tun1", "tun1", "192.0.2.10", "ok", expected, True),
            ("partial", "tun1", "tun1", "192.0.2.10", "partial", expected - 1, True),
            ("corrupt", "tun1", "tun1", "192.0.2.10", "integrity_error", expected, True),
            ("resource", "tun1", "tun1", "192.0.2.10", "resource_error", 3, True),
            ("dns", "tun1", "tun1", "192.0.2.10", "bootstrap_error", 0, True),
            ("tls", "tun1", "tun1", "192.0.2.10", "tls_error", 0, True),
            ("full", "tun1", "eth0", "192.0.2.10", "unknown_path", 0, False),
            ("full", "eth0", "eth0", "192.0.2.10", "unknown_path", 0, False),
            ("full", "absent", "eth0", "192.0.2.10", "unknown_path", 0, False),
            ("no_readback", "tun1", "tun1", "192.0.2.10", "unknown_path", 0, False),
            ("ambiguous_source", "tun1", "tun1", "192.0.2.10", "unknown_path", 0, False),
            ("pre_route_conflict", "tun1", "tun1", "192.0.2.10", "unknown_path", 0, False),
            ("pre_wrong_peer", "tun1", "tun1", "192.0.2.10", "unknown_path", 0, False),
            ("pre_linkdown", "tun1", "tun1", "192.0.2.10", "unknown_path", 0, False),
            ("post_change", "tun1", "tun1", "192.0.2.10", "unknown_path", expected, True),
            ("wrong_source", "tun1", "tun1", "192.0.2.10", "unknown_path", expected, True),
            ("wrong_peer", "tun1", "tun1", "192.0.2.10", "unknown_path", expected, True),
            ("ifindex_change", "tun1", "tun1", "192.0.2.10", "unknown_path", expected, True),
        ]
        probes = 0
        for mode, device, route, peer, status, received, contacted in cases:
            (root / "net/tun1/ifindex").write_text("7\n")
            current_calls.unlink(missing_ok=True)
            case_env = env | {"TEST_MODE": mode, "TEST_DEVICE": device, "TEST_ROUTE": route}
            if status in ("ok", "partial"):
                sample = subprocess.run(["sh", str(quality)], env=case_env, capture_output=True, text=True, timeout=5)
                samples = (root / "state/samples.tsv").read_text().splitlines()
                if sample.returncode or samples[-1].split("\t")[3] != "0":
                    fail(f"short probe must stay green with a {mode} download: {sample.stderr}")
            argv = ["sh", str(quality), "delivery", "Tunnel1"]
            if peer is not None:
                argv.append(peer)
            result = subprocess.run(argv, env=case_env, capture_output=True, text=True, timeout=5)
            fields = dict(field.split("=", 1) for field in result.stdout.split())
            if (fields.get("status"), fields.get("expected_bytes"), fields.get("received_bytes")) != (
                status, str(expected), str(received)
            ) or not fields.get("seconds") or result.returncode != int(status != "ok"):
                fail(f"{mode}: expected {status} with {received} bytes: {result}")
            if result.stdout != (root / "state/delivery.last").read_text():
                fail("the recorded delivery result differs from the returned result")
            probes += int(contacted)
            seen = calls.read_text().splitlines() if calls.exists() else []
            if seen != ["if!tun1"] * probes:
                fail(f"{mode}: transfer sent before proof, retried, or used another device")
        print(f"DELIVERY_EXPLICIT_MATRIX=PASS cases={len(cases)} bounded_calls={probes}")


check_delivery()
print("TUNNEL_PROBE=PASS")
