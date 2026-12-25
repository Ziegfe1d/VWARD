#!/usr/bin/env python3
"""Kernel-only, privileged disposable namespace experiment; NOT Keenetic/production.
No host interfaces or external traffic. Does not call the resolver or firmware.
"""
import ctypes as C
import json
import os
import select
import socket
import struct
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack
from pathlib import Path

SCRIPT = str(Path(__file__).resolve())
LAN = "192.168.90.1"
PEER = "192.168.90.2"
PORT = 19439
DEVICE = "brprobe0"  # veth router endpoint, not existing host interface
SOL_BIND = 25
SOL_ATTACH = 26
SOL_LOCK = 44
IP_PKTINFO = 8


class SockFilter(C.Structure):
    _fields_ = [("code", C.c_ushort), ("jt", C.c_ubyte),
                ("jf", C.c_ubyte), ("k", C.c_uint32)]


class SockFprog(C.Structure):
    _fields_ = [("len", C.c_ushort), ("filter", C.POINTER(SockFilter))]


def attach(sock, index):
    # Classic socket ancillary ifidx = actual skb->dev->ifindex.
    instructions = (SockFilter * 4)(
        SockFilter(0x20, 0, 0, 0xfffff008),
        SockFilter(0x15, 0, 1, index),
        SockFilter(0x06, 0, 0, 0xffffffff),
        SockFilter(0x06, 0, 0, 0),
    )
    prog = SockFprog(4, instructions)
    libc = C.CDLL(None, use_errno=True)
    if libc.setsockopt(sock.fileno(), socket.SOL_SOCKET, SOL_ATTACH,
                      C.byref(prog), C.sizeof(prog)):
        raise OSError(C.get_errno(), "SO_ATTACH_FILTER")
    sock.setsockopt(socket.SOL_SOCKET, SOL_LOCK, 1)


def guard(expected, parent):
    actual = os.readlink("/proc/self/ns/net")
    if actual != expected or actual == parent:
        raise RuntimeError("fresh namespace identity required")


def server(expected, parent, proto, guarded, log):
    guard(expected, parent)
    is_tcp = proto == "tcp"
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM if is_tcp else socket.SOCK_DGRAM) as s:
        s.setsockopt(socket.SOL_SOCKET, SOL_BIND, DEVICE.encode() + b"\0")
        if guarded:
            attach(s, socket.if_nametoindex("lo"))
        s.bind((LAN, PORT + int(guarded)))
        s.settimeout(.3)
        if is_tcp:
            s.listen()
        else:
            s.setsockopt(socket.IPPROTO_IP, IP_PKTINFO, 1)
        print("ready", flush=True)
        while True:
            try:
                if is_tcp:
                    c, peer = s.accept()
                    with c:
                        c.settimeout(.4)
                        payload = c.recv(128)
                        bound = c.getsockopt(socket.SOL_SOCKET, SOL_BIND, 16).rstrip(b"\0").decode()
                        child_lock = c.getsockopt(socket.SOL_SOCKET, SOL_LOCK)
                        if bound != DEVICE or (guarded and child_lock != 1):
                            raise RuntimeError("TCP child socket guard not inherited")
                        row = {"peer": peer[0], "payload": payload.decode(),
                               "bound": bound, "child_lock": child_lock}
                        c.sendall(payload)
                else:
                    payload, control, flags, peer = s.recvmsg(128, 128)
                    idx = next(struct.unpack_from("=I", ob[2])[0] for ob in control
                               if ob[:2] == (socket.IPPROTO_IP, IP_PKTINFO))
                    row = {"peer": peer[0], "payload": payload.decode(), "pktinfo": idx}
                    if not payload.startswith(b"spoof-"):
                        s.sendto(payload, peer)
                with open(log, "a") as out:
                    out.write(json.dumps(row) + "\n")
            except (TimeoutError, ConnectionError):
                continue


def client(expected, parent, proto, source, payload, port):
    guard(expected, parent)
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM if proto == "tcp" else socket.SOCK_DGRAM) as s:
        s.bind((source, 0))  # deliberately no sender SO_BINDTODEVICE
        s.settimeout(.5)
        try:
            s.connect((LAN, port))
            s.sendall(payload.encode())
            ok = s.recv(128) == payload.encode()
        except (TimeoutError, ConnectionError, OSError):
            ok = False
    print(json.dumps({"ok": ok}))


def checksum(data):
    if len(data) % 2:
        data += b"\0"
    val = sum(struct.unpack("!%dH" % (len(data)//2), data))
    while val >> 16:
        val = (val & 65535) + (val >> 16)
    return ~val & 65535


def spoof(expected, parent, router_mac, client_mac, source, token, port):
    guard(expected, parent)
    # Test-only UDP spoof, isolated external veth. No reply is expected.
    # An unfiltered baseline must observe token at the actual socket before
    # interpreting a later guarded non-delivery as firewall evidence.
    payload = token.encode()
    udp = struct.pack("!HHHH", 34567, port, 8 + len(payload), 0) + payload
    header = struct.pack("!BBHHHBBH4s4s", 0x45, 0, 20 + len(udp), 1234, 0,
                         64, 17, 0, socket.inet_aton(source), socket.inet_aton(LAN))
    header = header[:10] + struct.pack("!H", checksum(header)) + header[12:]
    mac = lambda s: bytes.fromhex(s.replace(":", ""))
    frame = mac(router_mac) + mac(client_mac) + b"\x08\x00" + header + udp
    with socket.socket(socket.AF_PACKET, socket.SOCK_RAW) as s:
        s.bind(("ethprobe0", 0))
        s.send(frame)


def experiment():
    if os.geteuid() != 0:
        raise RuntimeError("privileged disposable namespaces required")
    parent = os.readlink("/proc/self/ns/net")
    with ExitStack() as stack:
        root = Path(stack.enter_context(tempfile.TemporaryDirectory(prefix="vward-bpf-lab-")))
        processes = {}
        ids = {}
        def stop(p):
            if p.poll() is None:
                p.terminate()
                try:
                    p.wait(timeout=2)
                except subprocess.TimeoutExpired:
                    p.kill()
                    p.wait()
            if p.stdout:
                p.stdout.close()
        def start(command):
            p = subprocess.Popen(command, stdout=subprocess.PIPE, text=True)
            stack.callback(stop, p)
            if not select.select([p.stdout], [], [], 5)[0] or p.stdout.readline().strip() != "ready":
                raise RuntimeError("actor did not start")
            return p
        for role in ("router", "client"):
            p = start(["unshare", "-n", "sh", "-c", "echo ready; exec sleep 120"])
            identity = os.readlink(f"/proc/{p.pid}/ns/net")
            assert identity != parent and identity not in ids.values()
            processes[role], ids[role] = p, identity
        def prefix(role):
            p = processes[role]
            assert p.poll() is None and os.readlink(f"/proc/{p.pid}/ns/net") == ids[role]
            assert ids[role] != parent
            return ["nsenter", "-t", str(p.pid), "-n", "--"]
        def run(role, *cmd):
            return subprocess.check_output(prefix(role) + list(cmd), text=True, timeout=5).strip()
        for role in ids:
            run(role, "ip", "link", "set", "lo", "up")
        prefix("client")
        run("router", "ip", "link", "add", DEVICE, "type", "veth", "peer", "name",
            "ethprobe0", "netns", str(processes["client"].pid))
        for role, dev, address in (("router", DEVICE, LAN), ("client", "ethprobe0", PEER)):
            run(role, "ip", "addr", "add", address + "/24", "dev", dev)
            run(role, "ip", "link", "set", dev, "up")
        # Only isolated router, only for optional spoof delivery baseline.
        for iface in ("all", DEVICE):
            for name, value in (("rp_filter", "0"), ("accept_local", "1"), ("route_localnet", "1")):
                run("router", "sysctl", "-qw", f"net.ipv4.conf.{iface}.{name}={value}")
        router_mac = json.loads(run("router", "ip", "-j", "link", "show", "dev", DEVICE))[0]["address"]
        client_mac = json.loads(run("client", "ip", "-j", "link", "show", "dev", "ethprobe0"))[0]["address"]
        baseline_spoof = set()
        for proto in ("tcp", "udp"):
            for guarded in (False, True):
                log = root / f"{proto}-{guarded}.jsonl"
                proc = start(prefix("router") + [sys.executable, SCRIPT, "server", ids["router"],
                             parent, proto, str(int(guarded)), str(log)])
                try:
                    def ask(role, source, token):
                        return json.loads(run(role, sys.executable, SCRIPT, "client", ids[role],
                                              parent, proto, source, token, str(PORT + int(guarded))))["ok"]
                    assert ask("router", LAN, "local"), (proto, guarded, "local delivery failed")
                    assert ask("client", PEER, "external") == (not guarded), (proto, guarded, "external")
                    if proto == "udp":
                        for source, token in ((LAN, "spoof-lan"), ("127.0.0.1", "spoof-loopback")):
                            run("client", sys.executable, SCRIPT, "spoof", ids["client"], parent,
                                router_mac, client_mac, source, token, str(PORT + int(guarded)))
                    time.sleep(.2)
                    rows = [json.loads(v) for v in log.read_text().splitlines()] if log.exists() else []
                    assert any(r["payload"] == "local" and r["peer"] == LAN for r in rows), rows
                    assert any(r["payload"] == "external" and r["peer"] == PEER for r in rows) == (not guarded), rows
                    if guarded:
                        for token in baseline_spoof:
                            assert not any(r["payload"] == token for r in rows), ("spoof guard failed", rows)
                    elif proto == "udp":
                        baseline_spoof = {r["payload"] for r in rows if r["payload"].startswith("spoof-")}
                    print("SOCKET_BPF", proto, "guarded", guarded, "records", json.dumps(rows), flush=True)
                finally:
                    stop(proc)
        print("SPOOF_BASELINE_DELIVERED", sorted(baseline_spoof))
        print("SPOOF_NOT_PROVEN", sorted({"spoof-lan", "spoof-loopback"} - baseline_spoof))
        print("SOCKET_BPF_KERNEL_LAB=PASS; native firmware, identity, fallback UNVERIFIED")


if __name__ == "__main__":
    match sys.argv[1:]:
        case ["server", expected, parent, proto, guarded, log]:
            server(expected, parent, proto, guarded == "1", log)
        case ["client", expected, parent, proto, source, payload, port]:
            client(expected, parent, proto, source, payload, int(port))
        case ["spoof", expected, parent, router_mac, client_mac, source, token, port]:
            spoof(expected, parent, router_mac, client_mac, source, token, int(port))
        case []:
            experiment()
        case _:
            raise SystemExit(__doc__)
