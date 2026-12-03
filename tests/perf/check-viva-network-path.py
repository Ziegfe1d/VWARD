#!/usr/bin/env python3
"""DNS-to-TCP path in four Linux namespaces with synthetic Keenetic policies.

Run with CAP_SYS_ADMIN and CAP_NET_ADMIN in an isolated test environment:
  python3 tests/perf/check-viva-network-path.py /path/to/vward-dns.test
Build the resolver helper with `go test -c` in tools/vward-dns.
"""

import ipaddress
import json
import os
import select
import socket
import struct
import subprocess
import sys
import tempfile
from contextlib import ExitStack
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = Path(__file__).resolve()
NAMES = {"catalog.vpn.example": 10, "learned.vpn.example": 11,
         "protected.vpn.example": 12, "plain.direct.example": 20}
PROBE = "health.vward-dns.invalid"
CATALOG, LEARNED, PROTECTED, DIRECT = NAMES
MANUAL = "198.51.100.30/32"
TCP_PORT = 19435


def addresses(name):
    n = NAMES[name]
    return f"198.51.100.{n}", f"2001:db8:40::{n}"


def dns_name(name):
    return b"".join(bytes([len(part)]) + part.encode("ascii") for part in name.split(".")) + b"\x00"


def read_name(packet, start):
    labels = []
    pos = start
    end = None
    while packet[pos]:
        length = packet[pos]
        if length >= 192:
            target = ((length & 63) << 8) | packet[pos + 1]
            if target >= pos:
                raise ValueError("unexpected DNS compression pointer")
            if end is None:
                end = pos + 2
            pos = target
        else:
            labels.append(packet[pos + 1:pos + 1 + length].decode("ascii"))
            pos += length + 1
    return ".".join(labels), end or pos + 1


def exchange(packet, endpoint):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as client:
        client.settimeout(4)
        client.connect(endpoint)
        client.send(packet)
        return client.recv(4096)


def dns_server(role, state):
    with socket.socket(socket.AF_INET, socket.SOCK_DGRAM) as listener:
        listener.bind(("0.0.0.0", 53))
        print("ready", flush=True)
        while True:
            packet, peer = listener.recvfrom(4096)
            name, pos = read_name(packet, 12)
            kind = struct.unpack_from("!H", packet, pos)[0]
            if role == "router":
                upstream = ("127.0.0.1", 65154) if name.endswith(".vpn.example") else ("198.18.0.2", 53)
                try:
                    reply = exchange(packet, upstream)
                except TimeoutError:
                    reply = packet[:2] + struct.pack("!5H", 0x8182, 1, 0, 0, 0) + packet[12:pos + 4]
            else:
                answer = b""
                code = 0
                if role == "vpn" and state.exists():
                    code = 2
                elif name in NAMES and kind in (1, 28):
                    alias = dns_name("edge.example")
                    address = ipaddress.ip_address(addresses(name)[kind == 28]).packed
                    answer = b"\xc0\x0c" + struct.pack("!HHIH", 5, 1, 60, len(alias)) + alias
                    answer += alias + struct.pack("!HHIH", kind, 1, 60, len(address)) + address
                else:
                    code = 3
                reply = packet[:2] + struct.pack("!5H", 0x8180 | code, 1, 2 if answer else 0, 0, 0)
                reply += packet[12:pos + 4] + answer
            listener.sendto(reply, peer)


def dns_query(name, kind, endpoint):
    query = struct.pack("!6H", 135, 0x0100, 1, 0, 0, 0) + dns_name(name) + struct.pack("!2H", kind, 1)
    packet = exchange(query, endpoint)
    identifier, flags, questions, answers, _, _ = struct.unpack_from("!6H", packet)
    assert identifier == 135 and questions == 1 and flags & 0x8000
    returned_name, pos = read_name(packet, 12)
    assert returned_name == name
    records = []
    pos += 4
    for _ in range(answers):
        owner, pos = read_name(packet, pos)
        record_type, _, _, length = struct.unpack_from("!HHIH", packet, pos)
        pos += 10
        value = packet[pos:pos + length]
        if record_type == 5:
            value, _ = read_name(packet, pos)
        elif record_type in (1, 28):
            value = str(ipaddress.ip_address(value))
        records.append((owner, record_type, value))
        pos += length
    return flags & 15, records


def client_address(name, kind):
    status, records = dns_query(name, kind, ("192.0.2.1", 53))
    if status:
        print(f"rcode={status}")
        return
    assert len(records) == 2 and records[0] == (name, 5, "edge.example")
    assert records[1][:2] == ("edge.example", kind)
    print(records[1][2])


def tcp_server(role):
    with socket.socket(socket.AF_INET6, socket.SOCK_STREAM) as listener:
        listener.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 0)
        listener.bind(("::", TCP_PORT))
        listener.listen()
        print("ready", flush=True)
        while True:
            conn, _ = listener.accept()
            with conn:
                conn.sendall(role.encode("ascii"))


def tcp_connect(address):
    try:
        with socket.create_connection((address, TCP_PORT), timeout=1) as conn:
            print(conn.recv(16).decode("ascii"))
    except OSError:
        print("blocked")


class Network:
    def __init__(self, cleanup):
        self.cleanup = cleanup
        self.nodes = {}
        for node in ("router", "client", "vpn", "wan"):
            if node == "router" and os.getenv("VWARD_NETWORK_LAB_USE_CURRENT_NS") == "1":
                # Docker can set forwarding before it mounts /proc/sys read-only.
                links = json.loads(subprocess.check_output(["ip", "-j", "link", "show"], text=True))
                assert [link["ifname"] for link in links] == ["lo"], "requires a container with --network none"
                self.nodes[node] = os.getpid()
            else:
                self.nodes[node] = self.start(["unshare", "-n", "sh", "-c", "echo ready; exec sleep 120"], node).pid
            self.run(node, "ip", "link", "set", "lo", "up")

    def prefix(self, node):
        return ["nsenter", "-t", str(self.nodes[node]), "-n", "--"]

    def start(self, command, name, env=None):
        process = subprocess.Popen(command, stdout=subprocess.PIPE, text=True, env=env)

        def finish():
            process.terminate()
            try:
                process.wait(timeout=3)
            except subprocess.TimeoutExpired:
                process.kill()
                process.wait()
            process.stdout.close()

        self.cleanup.callback(finish)
        if not select.select([process.stdout], [], [], 5)[0] or process.stdout.readline().strip() != "ready":
            raise RuntimeError(f"{name} did not start")
        return process

    def run(self, node, *command, **kwargs):
        return subprocess.check_output(self.prefix(node) + list(command), text=True, timeout=12, **kwargs).strip()

    def ip(self, node, *args):
        return self.run(node, "ip", *args)

    def actor(self, node, *args):
        return self.start(self.prefix(node) + [sys.executable, str(SCRIPT), *args], f"{node}/{args[0]}")

    def link(self, node, name, router4, peer4, segment):
        self.ip("router", "link", "add", name, "type", "veth", "peer", "name", "eth0", "netns", str(self.nodes[node]))
        for endpoint, dev, address, host in (("router", name, router4, 1), (node, "eth0", peer4, 2)):
            self.ip(endpoint, "addr", "add", f"{address}/24", "dev", dev)
            self.ip(endpoint, "-6", "addr", "add", f"fd00:{segment}::{host}/64", "dev", dev, "nodad")
            self.ip(endpoint, "link", "set", dev, "up")
        self.ip(node, "route", "add", "default", "via", router4)
        self.ip(node, "-6", "route", "add", "default", "via", f"fd00:{segment}::1")
        self.ipv6_neighbors(node, name, segment)

    def ipv6_neighbors(self, node, name, segment):
        for where, iface, peer, peer_iface, peer_host in (("router", name, node, "eth0", 2),
                                                          (node, "eth0", "router", name, 1)):
            link = json.loads(self.ip(peer, "-j", "link", "show", "dev", peer_iface))[0]
            self.ip(where, "-6", "neigh", "replace", f"fd00:{segment}::{peer_host}", "lladdr", link["address"],
                    "nud", "permanent", "dev", iface)


def test_path(helper):
    with ExitStack() as cleanup:
        state = Path(cleanup.enter_context(tempfile.TemporaryDirectory(prefix="vward-netlab-")))
        lab = Network(cleanup)
        lab.link("client", "lan0", "192.0.2.1", "192.0.2.2", 1)
        lab.link("wan", "wan0", "198.18.0.1", "198.18.0.2", 2)
        lab.link("vpn", "opkgtun7", "198.18.1.1", "198.18.1.2", 3)
        for forwarding in ("net.ipv4.ip_forward", "net.ipv6.conf.all.forwarding"):
            if lab.run("router", "sysctl", "-n", forwarding) != "1":
                lab.run("router", "sysctl", "-qw", forwarding + "=1")
        lab.ip("router", "route", "add", "default", "via", "198.18.0.2")
        lab.ip("router", "-6", "route", "add", "default", "via", "fd00:2::2")

        def route(action, name, family, table="main"):
            address = addresses(name)[family == "-6"]
            via = "fd00:3::2" if family == "-6" else "198.18.1.2"
            lab.ip("router", family, "route", action, address, "via", via, "dev", "opkgtun7", "table", table)

        for family in ("-4", "-6"):
            protected = addresses(PROTECTED)[family == "-6"]
            lab.ip("router", family, "rule", "add", "priority", "100", "to", protected, "table", "135")
            lab.ip("router", family, "route", "add", "unreachable", "default", "table", "135")
            route("add", PROTECTED, family, "135")
            for name in (CATALOG, LEARNED):
                route("add", name, family)
            for node in ("vpn", "wan"):
                for name in NAMES:
                    address = addresses(name)[family == "-6"]
                    lab.ip(node, family, "addr", "add", address, "dev", "lo", *(["nodad"] if family == "-6" else []))
        lab.ip("router", "route", "add", MANUAL, "via", "198.18.0.2", "dev", "wan0")
        fault = state / "upstream-failed"
        for node in ("router", "vpn", "wan"):
            lab.actor(node, "dns", node, str(fault))
        for node in ("vpn", "wan"):
            lab.actor(node, "tcp", node)
        lab.start(lab.prefix("router") + [str(helper), "-test.run=^TestNetworkLabResolver$"], "vward-dns",
                  env=dict(os.environ, VWARD_NETWORK_LAB_UPSTREAM="198.18.1.2:53"))

        def answer(name, family):
            return lab.run("client", sys.executable, str(SCRIPT), "query", name, "28" if family == "-6" else "1")

        def flow(address):
            return lab.run("client", sys.executable, str(SCRIPT), "connect", address)

        def assert_path(name, family, expected):
            address = answer(name, family)
            assert address == addresses(name)[family == "-6"], (name, family, address)
            result = flow(address)
            client_ip = "fd00:1::2" if family == "-6" else "192.0.2.2"
            chosen = json.loads(lab.ip("router", "-j", family, "route", "get", address, "from", client_ip, "iif", "lan0"))[0]
            expected_device = {"wan": "wan0", "vpn": "opkgtun7"}[expected]
            if result != expected or chosen.get("dev") != expected_device:
                raise AssertionError((name, family, address, result, expected, chosen))
            return address

        cached = {}
        for family in ("-4", "-6"):
            for name in (CATALOG, LEARNED, PROTECTED, DIRECT):
                cached[family, name] = assert_path(name, family, "wan" if name == DIRECT else "vpn")

        fault.touch()
        health = lab.run("router", sys.executable, str(SCRIPT), "health")
        assert health == "listener_ok", health
        assert answer(CATALOG, "-4") == "rcode=2", "listener TXT concealed an upstream SERVFAIL"
        assert_path(DIRECT, "-4", "wan")
        fault.unlink()

        # The configured route still exists. Remove its kernel row alone and
        # observe the TCP connection use WAN even though DNS still answers.
        route("del", CATALOG, "-4")
        assert_path(CATALOG, "-4", "wan")
        assert_path(CATALOG, "-6", "vpn")

        for family in ("-4", "-6"):
            route("del", PROTECTED, family, "135")
        lab.ip("router", "link", "set", "opkgtun7", "down")
        for family in ("-4", "-6"):
            assert flow(cached[family, PROTECTED]) == "blocked", "Exclusive leaked a cached address to WAN"
            assert_path(DIRECT, family, "wan")
        lab.ip("router", "link", "set", "opkgtun7", "up")
        lab.ip("router", "-6", "addr", "replace", "fd00:3::1/64", "dev", "opkgtun7", "nodad")
        lab.ipv6_neighbors("vpn", "opkgtun7", 3)
        for family in ("-4", "-6"):
            route("replace", PROTECTED, family, "135")
            route("replace", LEARNED, family)
        route("replace", CATALOG, "-6")

        prefix = addresses(CATALOG)[0]
        (state / "policy").mkdir()
        (state / "tmp").mkdir()
        (state / "policy/owned.dynamic.routes").write_text(f"{prefix}/32\n")
        (state / "policy/owned.interface").write_text("OpkgTun7\n")
        (state / "agents.conf").write_text("network=act\n")
        (state / "lists.conf").write_text("static_route_recovery=1\n")
        device = state / "sys/opkgtun7"
        device.mkdir(parents=True)
        (device / "ifindex").write_text("7\n")
        (device / "flags").write_text("0x1003\n")
        profile = state / "profile.sh"
        profile.write_text(f'''. "{ROOT}/components/runtime/lib/vward-device-profile.sh"
vward_profile_load() {{ VWARD_TUNNEL_INTERFACE=OpkgTun7; VWARD_TUNNEL_DEVICE=opkgtun7; }}
vward_interface_state() {{ printf 'up\\nup\\nyes\\n'; }}
ndmc() {{
    case "$2" in
        'show running-config') printf 'interface OpkgTun7\\n!\\nip route {prefix} OpkgTun7 auto\\n' ;;
        'ip route {prefix} OpkgTun7 auto') ip -4 route replace {prefix} via 198.18.1.2 dev opkgtun7 ;;
        *) return 1 ;;
    esac
}}
''')
        env = dict(os.environ, VWARD_ROOT_PREFIX=str(state), VWARD_PROFILE_LIB=str(profile),
                   VWARD_ADMISSION_LIB=str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
                   VWARD_COMPONENT_STATE=str(state / "components"), VWARD_SYSFS_NET=str(state / "sys"),
                   VWARD_DOMAIN_LISTS_CONF=str(state / "lists.conf"),
                   VWARD_STATIC_ROUTES_POLICY=str(state / "policy"), VWARD_AGENTS_CONF=str(state / "agents.conf"),
                   VWARD_KEENETIC_BUSY="0", VWARD_STATIC_ROUTES_LOG=str(state / "recovery.log"))
        guard = ROOT / "components/tunnel-guard/scripts/vward-tunnel-health.sh"
        for _ in range(2):
            lab.run("router", "sh", str(guard), "static-routes", env=env)
        for family in ("-4", "-6"):
            for name in (CATALOG, LEARNED, PROTECTED, DIRECT):
                assert_path(name, family, "wan" if name == DIRECT else "vpn")
        assert "dev wan0" in lab.ip("router", "route", "show", "exact", MANUAL)
        print("VIVA_NETWORK_PATH=PASS DNS A/AAAA/CNAME; SERVFAIL; VPN/WAN TCP; Exclusive; owned recovery")


if __name__ == "__main__":
    match sys.argv[1:]:
        case ["dns", role, fault]:
            dns_server(role, Path(fault))
        case ["tcp", role]:
            tcp_server(role)
        case ["query", name, kind]:
            client_address(name, int(kind))
        case ["connect", address]:
            tcp_connect(address)
        case ["health"]:
            status, records = dns_query(PROBE, 16, ("127.0.0.1", 65154))
            print("listener_ok" if status == 0 and len(records) == 1 and records[0][1] == 16 else "failed")
        case [helper]:
            test_path(Path(helper).resolve())
        case _:
            sys.exit(__doc__)
