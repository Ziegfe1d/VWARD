#!/usr/bin/env python3
"""Real CGI → tagged Linux resolver → local TLS fixtures; never contacts a router."""
import http.server
import json
import os
import shutil
import socket
import ssl
import struct
import subprocess
import sys
import tempfile
import threading
import time
from pathlib import Path
from urllib.parse import urlencode

ROOT = Path(__file__).resolve().parents[2]
API = ROOT / "web/cgi-bin/api.cgi"
BIN = Path(sys.argv[1]).resolve()
LOCAL = "127.0.0.1"


def message(name, qtype=1):
    return struct.pack("!6H", 8013, 0x100, 1, 0, 0, 0) + b"".join(
        bytes([len(part)]) + part.encode() for part in name.split(".")) + b"\0" + struct.pack("!2H", qtype, 1)


def reply(q, last):
    off = 12
    while q[off]:
        off += q[off] + 1
    end = off + 5
    typ = struct.unpack("!H", q[off+1:off+3])[0]
    addr = socket.inet_pton(socket.AF_INET6, f"2001:db8::{last}") if typ == 28 else bytes((192, 0, 2, last))
    return q[:2] + struct.pack("!5H", 0x8180, 1, 1, 0, 0) + q[12:end] + b"\xc0\x0c" + struct.pack("!2HIH", typ, 1, 60, len(addr)) + addr


def exact(s, l):
    b = b""
    while len(b) < l:
        n = s.recv(l-len(b))
        assert n
        b += n
    return b


with tempfile.TemporaryDirectory(prefix="vward-lab-doh-") as temp:
    d = Path(temp)
    os.chmod(d, 0o700)
    env = os.environ | {"JQ": shutil.which("jq"), "VWARD_PROFILE_LIB": "/nonexistent",
        "VWARD_DOH_LAB_BIN": str(BIN), "VWARD_DOH_LAB_DIR": str(d),
        "VWARD_CONSOLE_AUTH_CONF": str(d/"auth"), "VWARD_CONSOLE_CACHE_DIR": str(d/"cache"),
        "VWARD_NDMC": str(d/"no-ndmc"), "VWARD_ADMISSION_LIB": str(ROOT/"components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_ROOT_PREFIX": str(d), "HTTP_X_VWARD_REQUEST": "console"}
    (d/"tmp").mkdir()

    def cgi(fields=None, e=None):
        data = urlencode(fields) if fields else ""
        r = subprocess.run(["sh", str(API)], check=True, input=data, text=True, capture_output=True, timeout=16,
            env=(env if e is None else e) | {"QUERY_STRING": "action=doh-service", "REQUEST_METHOD": "POST" if fields else "GET",
                "CONTENT_LENGTH": str(len(data)), "CONTENT_TYPE": "application/x-www-form-urlencoded"})
        assert "-secret-fixture" not in r.stdout + r.stderr, r
        return json.loads(r.stdout.split("\n\n", 1)[1])

    assert cgi(e={k:v for k,v in env.items() if not k.startswith("VWARD_DOH_LAB_")})["error"] == "native_admission_required"
    (d/"auth").write_text("AUTH_ENABLED=1\n")
    assert cgi()["error"] == "auth_required"
    (d/"auth").unlink()
    assert cgi()["error"] == "controller_unavailable"
    assert cgi({"op":"bind"}, e=env | {"HTTP_X_VWARD_REQUEST":""})["error"] == "request_guard_failed"
    cert = subprocess.run(["openssl", "req", "-config", "/dev/null", "-x509", "-newkey", "rsa:2048", "-nodes", "-days", "1",
                    "-subj", "/CN=first.example", "-addext", "subjectAltName=DNS:first.example,DNS:second.example",
                    "-keyout", str(d/"key"), "-out", str(d/"cert")], capture_output=True, text=True)
    assert cert.returncode == 0, cert.stderr
    ctx = ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER)
    ctx.load_cert_chain(d/"cert", d/"key")
    env["SSL_CERT_FILE"] = str(d/"cert")

    class TLS(http.server.BaseHTTPRequestHandler):
        def log_message(self, *_):
            pass
        def do_POST(self):
            assert "-secret-fixture/dns-query" in self.path
            q = self.rfile.read(int(self.headers["Content-Length"]))
            if self.server.fail:
                self.send_error(403)
                return
            wire = reply(q, self.server.last)
            self.send_response(200)
            self.send_header("Content-Type","application/dns-message")
            self.end_headers()
            self.wfile.write(wire)

    servers = []
    for last in (10, 20):
        svr = http.server.ThreadingHTTPServer((LOCAL, 0), TLS)
        svr.socket = ctx.wrap_socket(svr.socket, server_side=True)
        svr.last, svr.fail = last, False
        servers.append(svr)
        threading.Thread(target=svr.serve_forever, daemon=True).start()
    ordinary = socket.socket(socket.AF_INET, socket.SOCK_DGRAM)
    ordinary.bind(("127.0.0.1", 0))

    def worker():
        while True:
            try:
                q, who = ordinary.recvfrom(1024)
                ordinary.sendto(reply(q, 30), who)
            except OSError:
                return

    threading.Thread(target=worker, daemon=True).start()
    inventory = {"schema": 1, "services": {"alpha.example": ["alpha.example","media.alpha.test"], "beta.example": ["beta.example"]},
                 "bootstraps": {f"s{i}":LOCAL for i in (1,2)}}
    (d/"inventory").write_text(json.dumps(inventory))
    (d/"inventory").chmod(0o600)
    (d/"rules").write_text("block suffix ads.alpha.example\n")
    sources = "VWARD_DOH_CATALOG_V1\t2\n" + "".join(
        f"s{i+1}\thttps://{host}.example:{servers[i].server_port}/{host}-secret-fixture/dns-query\n"
        for i,host in enumerate(("first","second")))
    (d/"catalog").write_text(sources)
    (d/"catalog").chmod(0o600)
    with socket.socket() as reserve:
        reserve.bind(("127.0.0.1",0))
        port = reserve.getsockname()[1]
    command = [str(BIN), "lab-start", "-dir", str(d), "-catalog", str(d/"catalog"), "-inventory", str(d/"inventory"),
               "-rules", str(d/"rules"), "-port", str(port), "-upstream", f"127.0.0.1:{ordinary.getsockname()[1]}"]
    log = (d/"daemon.log").open("w+")
    daemon = None

    def start():
        process = subprocess.Popen(command, env=env, stdout=log, stderr=log)
        for _ in range(100):
            if (d/"service.sock").is_socket() and cgi().get("ok"):
                return process
            if process.poll() is not None:
                break
            time.sleep(.025)
        log.seek(0)
        raise AssertionError(log.read())

    def ask(name, want, rcode=0):
        for family,addr in [(socket.AF_INET,"127.0.0.1"), (socket.AF_INET6,"::1")]:
            for kind in (socket.SOCK_DGRAM, socket.SOCK_STREAM):
                with socket.socket(family,kind) as s:
                    s.settimeout(4)
                    s.connect((addr,port))
                    q = message(name)
                    if kind==socket.SOCK_STREAM:
                        s.sendall(struct.pack("!H",len(q))+q)
                        res=exact(s,struct.unpack("!H",exact(s,2))[0])
                    else:
                        s.send(q)
                        res=s.recv(1024)
                    assert (res[3]&15)==rcode, (name,addr,kind,res.hex())
                    if want is not None:
                        assert res[-4:]==bytes((192,0,2,want)), (name,addr,kind,res.hex())

    def mutate(before, op, **extra):
        return cgi(dict(op=op, token=before["token"], revision=before["catalog_revision"], **extra))

    try:
        daemon = start()
        empty = cgi()
        assert empty["scope"]=="linux_loopback_only" and not empty.get("bindings")
        ask("alpha.example",30)
        one=mutate(empty,"bind",service="alpha.example",server="s1",mode="auto")
        assert one["ok"] and one["generation"]==1, one
        assert mutate(empty,"bind",service="alpha.example",server="s2",mode="wait")["error"]=="stale_generation"
        two=mutate(one,"bind",service="beta.example",server="s2",mode="vpn")
        assert two["ok"] and cgi()==two, two
        ask("a.media.alpha.test",10)
        ask("a.beta.example",20)
        ask("ordinary.example",30)
        ask("ads.alpha.example",None,3)
        assert mutate(two,"bind-all",server="s1",mode="isp")["error"]=="confirmation_required"
        original=(d/"generation.json").read_bytes()
        servers[0].fail=True
        assert mutate(two,"bind-all",server="s1",mode="isp",confirm="DOH_BIND_ALL")["error"]=="upstream_unverified"
        assert (d/"generation.json").read_bytes()==original and cgi()==two
        ask("alpha.example",None,2)
        ask("beta.example",20)
        ask("ordinary.example",30)
        servers[0].fail=False
        all_rows=mutate(two,"bind-all",server="s1",mode="isp",confirm="DOH_BIND_ALL")
        assert all_rows["ok"] and {v["mode"] for v in all_rows["bindings"].values()}=={"isp"} and len(all_rows["bindings"])==2
        ask("beta.example",10)
        wait=mutate(all_rows,"bind",service="beta.example",server="s2",mode="wait")
        assert wait["ok"] and wait["bindings"]["beta.example"]["mode"]=="wait"
        ask("beta.example",20)
        daemon.kill()
        assert daemon.wait(timeout=7)<0 and (d/"service.sock").is_socket()
        daemon=start()
        assert cgi()==wait
        ask("beta.example",20)
        clear=mutate(wait,"clear",service="beta.example")
        assert clear["ok"] and "beta.example" not in clear["bindings"]
        ask("beta.example",30)
        ask("alpha.example",10)
        assert (d/"generation.json").stat().st_mode & 0o777==0o600
        print("DOH_LAB_TRANSACTION=PASS real CGI, TLS, per-service domains, IPv4/IPv6 TCP/UDP, CAS, failed bulk rollback, 4 preferences, SIGKILL restart, clear, no native")
    finally:
        if daemon is not None and daemon.poll() is None:
            daemon.terminate();daemon.wait(timeout=8)
        ordinary.close()
        for server in servers:
            server.shutdown();server.server_close()
        log.close()
