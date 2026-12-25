#!/usr/bin/env python3
"""Diagnostics: the DNS chain, VWARD's files as installed, Smart DNS from AdGuard Home.

- Keenetic forwarding to AdGuard Home passes; AdGuard Home forwarding back to
  the router is a loop (FAIL); AdGuard Home answering on port 53 itself is a
  warning (Keenetic does not see the answers its domain routes learn from).
- Every file the updater recorded is compared with its sha256: a changed file
  is a warning (an update replaces hand edits), a missing one a failure.
- Smart DNS kept only in AdGuard Home is still checked, not "not used".
"""

import hashlib
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    tools = tmp / "tools"; tools.mkdir()
    running = tmp / "running"
    ndmc = tools / "ndmc"; ndmc.write_text(f'#!/bin/sh\n[ "$2" = "show running-config" ] && cat "{running}"\n'); ndmc.chmod(0o755)
    # nslookup HOST SERVER: answers, unless SERVER is listed in the «silent» file (a DNS that does not answer).
    silent = tmp / "silent"; silent.write_text("")
    (tools / "nslookup").write_text(f'#!/bin/sh\ngrep -qx "$2" "{silent}" && {{ echo ";; connection timed out"; exit 1; }}\n'
                                    'printf "Server: %s\\n\\nName: %s\\nAddress: 192.0.2.10\\n" "$2" "$1"\n')
    (tools / "nslookup").chmod(0o755)
    yaml = tmp / "AdGuardHome.yaml"
    root = tmp / "root"
    files = {"/opt/bin/vward-a.sh": b"a\n", "/opt/bin/vward-b.sh": b"b\n"}
    for f, body in files.items():
        (root / f.lstrip("/")).parent.mkdir(parents=True, exist_ok=True)
        (root / f.lstrip("/")).write_bytes(body)
    comp = root / "opt/var/lib/vward/updater/components.json"
    comp.parent.mkdir(parents=True)
    comp.write_text(json.dumps({"components": {"x": {"files": {f: hashlib.sha256(b).hexdigest() for f, b in files.items()}}}}))
    env = os.environ | {"VWARD_SMARTDNS_SWITCH": str(ROOT / "tests/repository/fixtures/smartdns-on"), "REQUEST_METHOD": "GET", "QUERY_STRING": "action=diagnostics", "JQ": shutil.which("jq"), "CURL": "/bin/false",
                        "PATH": f"{tools}:{os.environ['PATH']}", "VWARD_NDMC": str(ndmc), "VWARD_NSLOOKUP": str(tools / "nslookup"),
                        "VWARD_DOH_ALIVE": "0", "VWARD_PROFILE_LIB": str(ROOT / "components/runtime/lib/vward-device-profile.sh"),
                        "VWARD_ADGUARD_CONFIG": str(yaml), "VWARD_ROOT_PREFIX": str(root), "VWARD_LAN_ADDRESS": "192.168.1.1",
                        "VWARD_NDNPROXY_CONF": str(tmp / "ndnproxymain.conf")}

    def diag(conf, up, port):
        running.write_text(conf)
        yaml.write_text(f"http:\n  address: 192.168.1.1:3001\ndns:\n  bind_hosts:\n    - 192.168.1.1\n  port: {port}\n  upstream_dns:\n"
                        + "".join(f"    - '{u}'\n" for u in up))
        r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=env, text=True, capture_output=True)
        return {c["id"]: c for c in json.loads(r.stdout.split("\n\n", 1)[1])["checks"]}

    AET = "[/claude.ai/]https://tr.example:8443/dns-query/x"
    env["VWARD_AGH_BIN_DIRS"] = str(tools)
    (tools / "old-init").write_text("#!/bin/sh\nexit 0\n"); (tools / "old-init").chmod(0o755)
    env["VWARD_AGH_INIT"] = str(tools / "old-init")
    d = diag("ip name-server 192.0.2.53\n!\n", ["192.0.2.53", AET], 65053)
    if d["dns-chain"]["status"] != "WARN" or "AdGuard" in d["dns-chain"]["detail"] or "старые настройки" not in d["dns-chain"]["detail"].lower():
        fail(f"orphaned YAML/init shown as live DNS: {d['dns-chain']}")
    if "не используется" not in d["smartdns"]["detail"]:
        fail(f"old YAML counted as current DoH policy: {d['smartdns']}")
    executable = tools / "AdGuardHome"
    executable.write_text("#!/bin/sh\nexit 99\n"); executable.chmod(0o755)
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10", AET], 65053)
    if d["dns-chain"]["status"] != "PASS" or "Keenetic → AdGuard Home (192.168.1.1:65053) → 9.9.9.10" not in d["dns-chain"]["detail"]:
        fail(f"chain Keenetic → AdGuard Home: {d['dns-chain']}")
    if "не используется" in d["smartdns"]["detail"]:
        fail(f"Smart DNS kept in AdGuard Home must be checked: {d['smartdns']}")
    if d["files"]["status"] != "PASS" or "Все 2 файлов" not in d["files"]["detail"]:
        fail(f"files as installed: {d['files']}")

    if "ответили роутер и AdGuard Home" not in d["dns-chain"]["detail"]:
        fail(f"the chain is asked for real, not only read from the settings: {d['dns-chain']}")
    # fix.35.3 (self-test 02.11): the live DNS proxy file holds provider servers for every name next to
    # AdGuard Home - a warning naming them, not «Норма»; domain-bound servers are not general ones.
    ndp = tmp / "ndnproxymain.conf"
    ndp.write_text("dns_server = 192.168.1.1:65053 .\ndns_server = 203.0.113.53:53 .\ndns_server = 203.0.113.54 .\n"
                   "dns_server = 8.8.8.8:53 youtube.com\ndns_server = 1.1.1.1:53 youtube.com\n")
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10", AET], 65053)
    det = d["dns-chain"]["detail"]
    if d["dns-chain"]["status"] != "WARN" or "203.0.113.53 203.0.113.54" not in det or "мимо AdGuard Home" not in det or "8.8.8.8" in det:
        fail(f"RED: provider DNS beside AdGuard Home must be a warning: {d['dns-chain']}")
    ndp.write_text("dns_server = 192.168.1.1:65053 .\ndns_server = 8.8.8.8:53 youtube.com\n")
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10", AET], 65053)
    if d["dns-chain"]["status"] != "PASS":
        fail(f"AdGuard Home the only general server: {d['dns-chain']}")
    ndp.unlink()
    # A chain right in the settings, but AdGuard Home silent: FAIL, not «Норма».
    silent.write_text("192.168.1.1:65053\n")
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10"], 65053)
    if d["dns-chain"]["status"] != "FAIL" or "не ответил на запрос" not in d["dns-chain"]["detail"]:
        fail(f"AdGuard Home in the chain but silent: {d['dns-chain']}")
    silent.write_text("192.168.1.1\n")
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10"], 65053)
    if d["dns-chain"]["status"] != "FAIL" or not d["dns-chain"]["detail"].startswith("Роутер не ответил"):
        fail(f"the router silent, AdGuard Home answering: {d['dns-chain']}")
    silent.write_text("192.168.1.1\n192.168.1.1:65053\n")
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10"], 65053)
    if d["dns-chain"]["status"] != "FAIL" or "Ни роутер, ни AdGuard Home" not in d["dns-chain"]["detail"]:
        fail(f"nobody answers: {d['dns-chain']}")
    silent.write_text("")

    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["192.168.1.1", AET], 65053)
    if d["dns-chain"]["status"] != "FAIL" or "петля" not in d["dns-chain"]["detail"]:
        fail(f"a loop back to the router: {d['dns-chain']}")
    d = diag("!\n", ["udp://127.0.0.1:53"], 65053)
    if d["dns-chain"]["status"] != "FAIL":
        fail(f"127.0.0.1:53 is the router too: {d['dns-chain']}")
    d = diag("!\n", ["9.9.9.10"], 53)
    if d["dns-chain"]["status"] != "WARN" or "порту 53" not in d["dns-chain"]["detail"]:
        fail(f"AdGuard Home on port 53: {d['dns-chain']}")

    # fix.37 (Keenetic 02.11 10:51: «proxy loop detected: 192.168.1.1 <-> 192.168.1.1»). One rule with
    # the DNS guard (vward_agh_dns_loops). A setting is not an event: only «main» is a loop of every
    # query (FAIL). fallback/bootstrap/per-domain rows loop only under a condition and only while
    # Keenetic forwards to AdGuard Home - a warning then, nothing out of the chain. Settings that are
    # not applied (bootstrap with address-only servers, PTR with private resolvers off) are not
    # active loops. A dedicated client no longer makes a reverse row safe by itself.
    IN, OUT = "ip name-server 192.168.1.1:65053\n!\n", "ip name-server 89.207.216.1\n!\n"
    def diag_extra(extra, up=("9.9.9.10",), conf=IN):
        running.write_text(conf)
        yaml.write_text("dns:\n  bind_hosts:\n    - 192.168.1.1\n  port: 65053\n  upstream_dns:\n"
                        + "".join(f"    - '{u}'\n" for u in up) + extra)
        r = subprocess.run(["sh", str(ROOT / "web/cgi-bin/api.cgi")], env=env, text=True, capture_output=True)
        return {c["id"]: c for c in json.loads(r.stdout.split("\n\n", 1)[1])["checks"]}["dns-chain"]
    NAMED = ("https://dns.quad9.net/dns-query",)
    c = diag_extra("  fallback_dns:\n    - 192.168.1.1:53\n")
    if c["status"] != "WARN" or "резервные" not in c["detail"] or "не замеченный сбой" not in c["detail"]:
        fail(f"RED: fallback_dns back to the router (the guard's loop) was «Норма»: a conditional loop: {c}")
    c = diag_extra("  fallback_dns: [udp://127.0.0.1]\n")
    if c["status"] != "WARN":
        fail(f"an inline fallback list is read too: {c}")
    c = diag_extra("  bootstrap_dns:\n    - 192.168.1.1\n  fallback_dns: []\n", up=NAMED)
    if c["status"] != "WARN" or "bootstrap" not in c["detail"]:
        fail(f"bootstrap through the router with a named server: a conditional loop: {c}")
    c = diag_extra("", up=("9.9.9.10", "[/chatgpt.com/]192.168.1.1:53"))
    if c["status"] != "WARN" or "отдельных доменов" not in c["detail"]:
        fail(f"a public per-domain row back to the router, no own client: {c}")
    # No warning only with proof that nothing comes back.
    CLIENT = ("clients:\n  persistent:\n    - name: Keenetic DNS (VWARD)\n      ids:\n        - 192.168.1.1\n        - 127.0.0.1\n"
              "      upstreams:\n        - 9.9.9.10\n")
    for name, extra, up in (
            ("unused bootstrap (every server an address)", "  bootstrap_dns:\n    - 192.168.1.1\n", ("9.9.9.10",)),
            ("private resolvers off", "  local_ptr_upstreams:\n    - 192.168.1.1\n  use_private_ptr_resolvers: false\n", ("9.9.9.10",)),
            ("external bootstrap", "  bootstrap_dns:\n    - 9.9.9.10\n", NAMED),
            ("another address, another port", "  bootstrap_dns:\n    - 192.168.1.10\n  fallback_dns:\n    - 192.168.1.1:5353\n", ("192.168.1.100:53",))):
        c = diag_extra(extra, up=up)
        if c["status"] != "PASS":
            fail(f"not a loop ({name}): {c}")
    # The historic dedicated client did not prevent the reverse relay failure.
    for row in ("[/chatgpt.com/]192.168.1.1:53", "[/lan/]192.168.1.1"):
        c = diag_extra(CLIENT, up=("9.9.9.10", row))
        if c["status"] != "WARN" or "отдельный клиент" not in c["detail"]:
            fail(f"dedicated client must not mask risk of reverse relay: {c}")
    # Negative cases (fix.37 review): an address of the router or a local-looking name is no proof.
    def client(ids, ups, extra=""):
        return ("clients:\n  persistent:\n    - name: r\n      ids:\n" + "".join(f"        - {i}\n" for i in ids)
                + "      upstreams:\n" + "".join(f"        - '{u}'\n" for u in ups) + extra)
    ROW = ("9.9.9.10", "[/chatgpt.com/]192.168.1.1:53")
    for name, extra, up, want in (
            ("PTR to the router, private resolvers on (default)", "  local_ptr_upstreams:\n    - 192.168.1.1\n  use_private_ptr_resolvers: true\n", ("9.9.9.10",), "обратные"),
            ("PTR to the router, the switch not written (AdGuard Home's default is on)", "  local_ptr_upstreams: [192.168.1.1]\n", ("9.9.9.10",), "обратные"),
            ("local zones to the router", "", ("9.9.9.10", "[/lan/1.168.192.in-addr.arpa/]192.168.1.1"), "локальные зоны"),
            ("client with 127.0.0.1 only (Keenetic asks from the LAN address)", client(["127.0.0.1"], ["9.9.9.10"]), ROW, "отдельных доменов"),
            ("client whose servers include the router", client(["192.168.1.1"], ["9.9.9.10", "192.168.1.1"]), ROW, "отдельных доменов"),
            ("client with a per-domain row back to the router", client(["192.168.1.1"], ["9.9.9.10", "[/x.com/]127.0.0.1"]), ROW, "отдельных доменов"),
            ("client without servers of its own", client(["192.168.1.1"], []), ROW, "отдельных доменов"),
            ("two clients claim the router", client(["192.168.1.1"], ["9.9.9.10"]) + "    - name: twin\n      ids:\n        - 192.168.1.1\n", ROW, "отдельных доменов"),
            ("a CIDR client may take the router", client(["192.168.1.1"], ["9.9.9.10"]) + "    - name: net\n      ids:\n        - 192.168.1.0/24\n", ROW, "отдельных доменов"),
            ("bootstrap with a DNS stamp server", "  bootstrap_dns:\n    - 192.168.1.1\n", ("sdns://AgcAAAAAAAAABzkuOS45Ljk",), "bootstrap"),
            ("bootstrap with a client server by name", "  bootstrap_dns:\n    - 192.168.1.1\n" + client(["192.168.1.50"], ["tls://dns.example"]), ("9.9.9.10",), "bootstrap")):
        c = diag_extra(extra, up=up)
        if c["status"] != "WARN" or want not in c["detail"]:
            fail(f"no proof, must warn ({name}): {c}")
    # Another router address (a guest segment) at :53 is Keenetic's DNS too: a loop of every query.
    env["VWARD_ROUTER_ADDRS"] = "192.168.1.1 10.1.30.1"
    c = diag_extra("", up=("10.1.30.1",))
    if c["status"] != "FAIL" or "петля" not in c["detail"]:
        fail(f"an upstream on the router's guest address: {c}")
    del env["VWARD_ROUTER_ADDRS"]
    # Out of Keenetic's chain, a conditional setting loops nothing now: not named.
    c = diag_extra("  fallback_dns:\n    - 192.168.1.1\n", conf=OUT)
    if "резервные" in c["detail"]:
        fail(f"out of the chain the fallback setting is not a loop: {c}")
    # The library itself: each kind once, applied or not.
    lib = ROOT / "components/runtime/lib/vward-device-profile.sh"
    def kinds(text):
        yaml.write_text(text)
        return sorted(subprocess.run(["sh", "-c", '. "$1"; vward_agh_dns_loops "$2" 192.168.1.1', "sh", str(lib), str(yaml)],
                                     capture_output=True, text=True).stdout.split())
    k = kinds("dns:\n  port: 65053\n  upstream_dns:\n    - 9.9.9.10\n    - '[/a.lan/]localhost'\n    - '[/b.com/]127.0.0.1'\n"
              "  bootstrap_dns: ['192.168.1.1:53', 1.1.1.1]\n  fallback_dns:\n    - tcp://192.168.1.1\n"
              "  local_ptr_upstreams: [192.168.1.1]\n  use_private_ptr_resolvers: false\n")
    if k != ["bootstrap_idle", "domain", "domain_local", "fallback", "private_off"]:
        fail(f"the library names each kind once: {k}")
    if kinds("dns:\n  upstream_dns:\n    - tls://dns.example\n  upstream_dns_file: ''\n  bootstrap_dns:\n    - 127.0.0.1\n") != ["bootstrap"]:
        fail("a DoT server by name uses bootstrap")

    # AdGuard Home out of the chain: what the DNS guard knows (taken out, why, when; back on its own).
    chain = tmp / "chain"; chain.mkdir()
    env["VWARD_DNS_CHAIN_STATE"] = str(chain)
    env["VWARD_DNS_GUARD_CONF"] = str(tmp / "dns-guard.conf")
    d = diag("ip name-server 89.207.216.1\n!\n", ["9.9.9.10", AET], 65053)
    if d["dns-chain"]["status"] != "WARN" or "вернёт его" not in d["dns-chain"]["detail"]:
        fail(f"out of the chain, not yet back: {d['dns-chain']}")
    if d["smartdns"]["status"] != "WARN" or "не в цепочке" not in d["smartdns"]["detail"]:
        fail(f"Smart DNS in AdGuard Home does nothing out of the chain: {d['smartdns']}")
    (chain / "reason").write_text("loop\n"); (chain / "since").write_text("1759600000\n")
    d = diag("!\n", ["9.9.9.10"], 65053)
    if "перезапускался по кругу" not in d["dns-chain"]["detail"] or "вернётся сам" not in d["dns-chain"]["detail"]:
        fail(f"taken out for a restart loop: {d['dns-chain']}")
    (chain / "reason").write_text("legacy_restore_unverified\n")
    d = diag("!\n", ["9.9.9.10"], 65053)
    if d["dns-chain"]["status"] != "WARN" or "безопасный возврат" not in d["dns-chain"]["detail"] or "3 раза" in d["dns-chain"]["detail"]:
        fail(f"unknown restoration must not promise automatic return after three checks: {d['dns-chain']}")
    (tmp / "dns-guard.conf").write_text("CHAIN=0\n")
    if "выключен в настройках" not in diag("!\n", ["9.9.9.10"], 65053)["dns-chain"]["detail"]:
        fail("CHAIN=0: the owner's choice is named")
    (tmp / "dns-guard.conf").unlink(); shutil.rmtree(chain)

    (root / "opt/bin/vward-b.sh").write_text("patched\n")
    d = diag("ip name-server 192.168.1.1:65053\n!\n", ["9.9.9.10"], 65053)
    if d["files"]["status"] != "WARN" or "1 из 2" not in d["files"]["detail"] or "vward-b.sh" not in d["files"]["detail"]:
        fail(f"a hand-edited file: {d['files']}")
    (root / "opt/bin/vward-a.sh").unlink()
    if diag("!\n", ["9.9.9.10"], 65053)["files"]["status"] != "FAIL":
        fail("a missing file is a failure")

    # VPN tunnels: each on its own; one switched on but silent is named (a count alone said «Норма»).
    ifs = tmp / "ifs.json"
    curl = tools / "curl"
    curl.write_text(f'#!/bin/sh\nfor a; do case "$a" in */show/interface) cat "{ifs}"; exit 0 ;; esac; done\nexit 7\n'); curl.chmod(0o755)
    env["CURL"] = str(curl)
    ifs.write_text(json.dumps({"OpkgTun2": {"type": "OpkgTun", "description": "de-vless", "state": "up", "connected": "yes"},
                               "OpkgTun3": {"type": "OpkgTun", "description": "awg2-fi", "state": "up", "connected": "no"},
                               "Wireguard1": {"type": "Wireguard", "description": "old", "state": "down", "connected": "no"}}))
    w = diag("!\n", ["9.9.9.10"], 65053)["wg"]
    if w["status"] != "WARN" or w["detail"] != "туннелей: 3; не на связи: awg2-fi; выключено: 1":
        fail(f"a silent tunnel is named: {w}")
    ifs.write_text(json.dumps({"OpkgTun2": {"type": "OpkgTun", "description": "de-vless", "state": "up", "connected": "yes"}}))
    w = diag("!\n", ["9.9.9.10"], 65053)["wg"]
    if w["status"] != "PASS" or "все включённые на связи" not in w["detail"] or "код" in w["detail"]:
        fail(f"all connected: {w}")

    # Smart DNS beside the tunnel (01.11): the real route of the answer decides, and who owns it.
    # - VWARD's own route (owned.dynamic.routes) + a held block: pending, the next sync removes it (WARN);
    # - VWARD's own route and no held block: a real leak (FAIL);
    # - only subnets VWARD did not add (the catalog subnet is «existing»): it never removes those, the
    #   /24 cannot be cut out - its own status FOREIGN, held block or not, never hidden as WARN;
    # - the route through the provider: PASS.
    pol = tmp / "policy"; (pol / "catalog").mkdir(parents=True)
    (pol / "active.categories").write_text("cdn\n"); (pol / "catalog/cdn.cidr").write_text("192.0.2.0/24\n")
    env["VWARD_POLICY_STATE"] = str(pol); env["VWARD_TUNNEL_DEVICE"] = "tun9"; env["VWARD_IP"] = str(tools / "ip")
    (tools / "ip").write_text('#!/bin/sh\necho "$3 dev $(cat ' + str(tmp / "ipdev") + ') src 10.0.0.1"\n'); (tools / "ip").chmod(0o755)
    SD_CONF = "dns-proxy\n    https upstream https://x.example/dns-query dnsm on ISP domain gemini.google.com\n!\n"
    (tmp / "ipdev").write_text("tun9\n")
    HELD = "192.0.2.0/24|gemini.google.com|cdn\n"
    def sd(owned, held):
        (pol / "owned.dynamic.routes").write_text(owned); (pol / "smartdns.addresses").write_text(held)
        return diag(SD_CONF, ["9.9.9.10"], 65053)["smartdns"]
    r = sd("192.0.2.0/24\n", "")
    if r["status"] != "FAIL" or "IP-категория cdn" not in r["detail"]:
        fail(f"own route, no held block: a leak: {r}")
    r = sd("192.0.2.0/24\n", HELD)
    if r["status"] != "WARN" or "ждёт сверки" not in r["detail"]:
        fail(f"own route, held block, not removed yet: pending: {r}")
    for held in ("", HELD):
        r = sd("198.51.100.0/24\n", held)
        if r["status"] != "FOREIGN" or "не принадлежит VWARD" not in r["detail"] or "невозможно" not in r["detail"]:
            fail(f"a route VWARD did not add (existing) must not be WARN/FAIL-as-pending: {r}")
    r = sd("192.0.2.0/24\n", "198.51.100.0/24|gemini.google.com|cdn\n")
    if r["status"] != "FAIL":
        fail(f"a held block elsewhere does not excuse this address: {r}")
    (tmp / "ipdev").write_text("eth3\n")
    r = sd("192.0.2.0/24\n", HELD)
    if r["status"] != "PASS":
        fail(f"route through the provider: {r}")
    # The Smart DNS server itself does not answer (01.11: the subscription ended, domains stopped
    # resolving for every client): FAIL «не отвечает», whatever the routes (answer seeded, no network).
    alive = tmp / "alive"; alive.mkdir()
    k = subprocess.run(["sh", "-c", 'printf %s "$U" | cksum | cut -d" " -f1'], env={"U": "https://x.example/dns-query", "PATH": "/usr/bin:/bin"},
                       capture_output=True, text=True).stdout.strip()
    (alive / k).write_text("1\n")
    env["VWARD_DOH_ALIVE"] = "1"; env["VWARD_DOH_ALIVE_DIR"] = str(alive)
    r = sd("192.0.2.0/24\n", HELD)
    if r["status"] != "FAIL" or "не отвечает" not in r["detail"] or "x.example" in r["detail"]:
        fail(f"RED: a Smart DNS server that does not answer must be FAIL, without its address: {r}")
    (alive / k).write_text("0\n")
    if sd("192.0.2.0/24\n", HELD)["status"] != "PASS":
        fail("a server that answers keeps the route verdict")
    env["VWARD_DOH_ALIVE"] = "0"
    # Lampa TV (01.11): its domains, resolved and their way; TMDB through the provider is a warning.
    (tmp / "ipdev").write_text("eth3\n")
    lp = diag(SD_CONF, ["9.9.9.10"], 65053)["lampa"]
    if lp["status"] != "WARN" or "lampa.mx: провайдер" not in lp["detail"] or "api.themoviedb.org: провайдер (в России блокируется)" not in lp["detail"]:
        fail(f"Lampa TV: its domains and their way: {lp}")
    (tmp / "ipdev").write_text("tun9\n")
    lp = diag(SD_CONF, ["9.9.9.10"], 65053)["lampa"]
    if lp["status"] != "PASS" or "image.tmdb.org: VPN" not in lp["detail"]:
        fail(f"Lampa TV through the tunnel: {lp}")

print("CONSOLE_DIAGNOSTICS_DNS=PASS")
