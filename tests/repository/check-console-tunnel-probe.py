#!/usr/bin/env python3
"""Panel: the on-demand tunnel check reads the peer from the router config,
binds curl and ping to the tunnel device and never accepts a foreign name."""

import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path
from curl_turn_fixture import curl_turn_fixture

ROOT = Path(__file__).resolve().parents[2]

RUNNING = """interface Wireguard0
    description AWG2_DE
    ip address 10.8.0.2 255.255.255.255
    wireguard listen-port 51820
    wireguard asc 4 40 70 0 0 1 2 3 4
    wireguard peer AAAA= !server
        endpoint de37g.example.site:44486
        keepalive-interval 25
        allow-ips 0.0.0.0 0.0.0.0
    !
    up
!
interface Wireguard1
    wireguard peer BBBB=
        endpoint 203.0.113.5:51820
    !
!
"""
PING_OK = """PING 1.1.1.1 (1.1.1.1): 56 data bytes
64 bytes from 1.1.1.1: seq=0 ttl=57 time=41.2 ms

--- 1.1.1.1 ping statistics ---
4 packets transmitted, 3 packets received, 25% packet loss
round-trip min/avg/max = 40.1/41.5/43.0 ms
"""


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    tools = tmp / "tools"; tools.mkdir()
    (tmp / "sys/nwg0").mkdir(parents=True); (tmp / "sys/nwg1").mkdir()
    (tmp / "running").write_text(RUNNING)
    (tmp / "ping.out").write_text(PING_OK)
    (tools / "ndmc").write_text(f'#!/bin/sh\n[ "$2" = "show running-config" ] && cat "{tmp}/running"\n')
    (tools / "ping").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/ping.args"\ncat "{tmp}/ping.out"\n')
    (tmp / "vless").mkdir()
    (tmp / "http.out").write_text("200:0.021")
    (tools / "curl").write_text(f"""#!/bin/sh
printf '%s\\n' "$*" >> "{tmp}/curl.args"
case " $* " in
  *" --parallel "*) rc=0; [ ! -e "{tmp}/curl.failed" ] || rc=28
    for i in 2 0 1; do printf '%s %s ' "$i" "$rc"; tr : ' ' < "{tmp}/http.out"; echo; done
    [ -z "$TEST_GET_FAULT" ] || exit "$TEST_GET_FAULT"
    exit "$rc" ;;
  *) cat "{tmp}/curl.out" 2>/dev/null ;;
esac
""")

    for f in ("ndmc", "ping", "curl"):
        (tools / f).chmod(0o755)
    # The device map as vward-device-profile.sh returns it: logical name -> kernel device.
    (tmp / "profile.sh").write_text(curl_turn_fixture() +
        "vward_profile_load(){ return 0; }\nvward_valid_ifname(){ case \"$1\" in ''|*[!A-Za-z0-9_.:-]*) return 1;; esac; }\n"
        "vward_device_map(){ printf 'I\\tWireguard0\\twireguard\\tnwg0\\nI\\tWireguard1\\twireguard\\tnwg1\\nI\\tWireguard2\\twireguard\\tnwg2\\nI\\tISP\\tethernet\\teth3\\n'; }\n"
        "vward_map_vpns(){ printf '%s\\n' \"$1\" | awk -F '\\t' '$1==\"I\" && tolower($3)==\"wireguard\" {print $2 \" \" $4}'; }\n")
    (tmp / "curl.out").write_text('{"ip":"198.51.100.7","city":"Frankfurt am Main","region":"Hesse","country":"DE","org":"AS3320 Example"}')

    env = os.environ | {"VWARD_TLS_BROKEN_FLAG": str(tmp/"tls.broken"),"REQUEST_METHOD": "GET", "JQ": shutil.which("jq"), "CURL": str(tools / "curl"),
                        "VWARD_NDMC": str(tools / "ndmc"), "VWARD_PING": str(tools / "ping"), "VWARD_SYSFS_NET": str(tmp / "sys"),
                        "VWARD_PROFILE_LIB": str(tmp / "profile.sh"), "VWARD_VLESS_ETC": str(tmp / "vless"), "VWARD_ROOT_PREFIX": str(tmp / "root")}

    def probe(name):
        r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=env | {"QUERY_STRING": "action=tunnel-probe&name=" + name},
                           text=True, capture_output=True)
        if r.returncode != 0:
            fail(f"{name}: rc={r.returncode} {r.stderr}")
        return json.loads(r.stdout.split("\n\n", 1)[1])

    got = probe("Wireguard0")
    want = {"ok": True, "name": "Wireguard0", "device": "nwg0",
            "server": {"host": "de37g.example.site", "port": 44486, "keepalive": 25, "awg": True},
            "exit": {"ip": "198.51.100.7", "city": "Frankfurt am Main", "region": "Hesse", "country": "DE", "org": "AS3320 Example"},
            "ping": {"target": "1.1.1.1", "loss": 25, "avg_ms": 41.5}}
    if got != want:
        fail(f"probe result: {got}")
    if "--interface if!nwg0" not in (tmp / "curl.args").read_text() or "-I nwg0" not in (tmp / "ping.args").read_text():
        fail("curl and ping must be bound to the tunnel device")

    # New request parameters affect only this manual on-demand check.
    old_ping = (tmp / "ping.args").read_text()
    chosen = probe("Wireguard0&method=get&timeout=5")
    assert chosen["ping"]["method"] == "get" and chosen["ping"]["requested_method"] == "get"
    assert chosen["ping"]["timeout_s"] == 5 and chosen["ping"]["avg_ms"] == 21
    args = (tmp / "curl.args").read_text().splitlines()
    gets = [l for l in args if " -w " in l]
    assert len(gets) == 1 and gets[0].count("http://1.1.1.1/cdn-cgi/trace") == 3 and all("--interface if!nwg0" in l and "--noproxy *" in l and "--max-time 5" in l for l in gets)
    assert (tmp / "ping.args").read_text() == old_ping
    chosen = probe("Wireguard0&method=icmp&timeout=15")
    assert chosen["ping"]["method"] == "icmp" and chosen["ping"]["timeout_s"] == 15
    assert "-I nwg0" in (tmp / "ping.args").read_text().splitlines()[-1] and "-w 15" in (tmp / "ping.args").read_text().splitlines()[-1]
    chosen = probe("Wireguard0&method=auto")
    assert chosen["ping"]["requested_method"] == "auto" and chosen["ping"]["method"] == "icmp" and chosen["ping"]["timeout_s"] == 8
    for extra in ("&method=head", "&method=icmp&timeout=4", "&method=get&timeout=16", "&timeout=5x"):
        assert not probe("Wireguard0" + extra).get("ok"), extra

    (tmp / "vless/tunnels.tsv").write_text("sample\tWireguard0\n")
    chosen = probe("Wireguard0&method=auto&timeout=12")
    assert chosen["ping"]["requested_method"] == "auto" and chosen["ping"]["method"] == "get" and chosen["ping"]["timeout_s"] == 12
    chosen = probe("Wireguard0&method=icmp&timeout=5")
    assert chosen["ping"]["method"] == "icmp" and chosen["ping"]["loss"] == 25
    (tmp / "http.out").write_text("503:0.005")
    chosen = probe("Wireguard0&method=get&timeout=5")
    assert chosen["ping"]["loss"] == 100 and chosen["ping"]["avg_ms"] is None
    (tmp / "http.out").write_text("200:0.005")
    (tmp / "curl.failed").touch()
    chosen = probe("Wireguard0&method=get&timeout=5")
    assert chosen["ping"]["loss"] == 100 and chosen["ping"]["avg_ms"] is None

    # An unexecuted or crashed local test is unknown, not 100% remote packet loss.
    for rc in (138, 139):
        flag=tmp/"tls.broken.http-probe.broken"; flag.unlink(missing_ok=True)
        env["TEST_GET_FAULT"]=str(rc)
        a=(tmp/"curl.args").read_text().count("--parallel ")
        for n in (1, 2):
            failget=probe("Wireguard0&method=get&timeout=5")
            assert failget["ping"]["loss"] is None and failget["ping"]["avg_ms"] is None,failget
            assert (tmp/"curl.args").read_text().count("--parallel ") == a+1
        del env["TEST_GET_FAULT"]
    # A second tunnel: plain WireGuard, no keepalive; the exit service is down; ping lost.
    (tmp / "curl.out").unlink(); (tmp / "ping.out").write_text("4 packets transmitted, 0 packets received, 100% packet loss\n")
    got = probe("Wireguard1")
    if got["server"] != {"host": "203.0.113.5", "port": 51820, "keepalive": None, "awg": False} or got["exit"] is not None or got["ping"]["loss"] != 100 or got["ping"]["avg_ms"] is not None:
        fail(f"plain tunnel result: {got}")

    # Wireguard2 is in the map but has no device; ISP is not a tunnel.
    for bad in ("ISP", "Wireguard0;reboot", "Wireguard", "../x", "Wireguard2", ""):
        got = probe(bad)
        if got.get("ok") or got.get("error") not in ("invalid_tunnel", "tunnel_device_missing"):
            fail(f"{bad!r} must be refused: {got}")

print("CONSOLE_TUNNEL_PROBE=PASS")
