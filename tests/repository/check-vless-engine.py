#!/usr/bin/env python3
"""VLESS engine: links and subscriptions (plain or base64) give the servers without their
ids; a link becomes an Xray configuration on Keenetic's adapter (TUN inbound, VLESS
outbound with REALITY / TLS, tcp / ws / grpc / xhttp); an unsupported one is refused; a
tunnel is added on a free OpkgTun with a private /30, kept only when a page opens through
it, and removed with everything it made; the id never reaches a log, an argument or the
output; the Xray archive is checked against its pinned SHA-256."""

import base64
import json
import os
import shutil
import subprocess
import sys
import tempfile
import time
import zipfile
from pathlib import Path
from curl_turn_fixture import curl_turn_fixture

ROOT = Path(__file__).resolve().parents[2]
ENGINE = ROOT / "components/tunnel-guard/scripts/vward-vless-engine.sh"
UUID = "0f1e2d3c-4b5a-4968-8776-a5b4c3d2e1f0"
REALITY = (f"vless://{UUID}@203.0.113.5:443?encryption=none&security=reality&sni=www.example.com&fp=chrome"
           "&pbk=q8eLHyKpXj2nqzF8h2m6o6VwM2vIxQoT2rj3Zy1v0Ww&sid=ab12&type=tcp&flow=xtls-rprx-vision#%D0%93%D0%B5%D1%80%D0%BC%D0%B0%D0%BD%D0%B8%D1%8F")
WS = f"vless://{UUID}@vpn.example.org:8443?security=tls&type=ws&path=%2Fws&host=vpn.example.org#WS"
GRPC = f"vless://{UUID}@[2001:db8::1]:443?security=tls&sni=g.example&type=grpc&serviceName=gun#gRPC"
KCP = f"vless://{UUID}@203.0.113.9:443?security=none&type=kcp#KCP"


def fail(message: str) -> None:
    raise SystemExit(f"VLESS_ENGINE=FAIL: {message}")


# Live incident regression: do not confuse a reachable TUN TCP stack or DNS
# request with verified HTTP data, and do not erase a confirmed failure streak
# on an HTTP redirect or indeterminate local probe. Exercise the exact state
# machine with disposable files and deterministic probe replies.
def check_http_evidence(shell):
    src = ENGINE.read_text()
    probes = src[src.index("connected() {"):src.index("\nstep() {")]
    supervise = src[src.index("op_supervise() {"):src.index("\n# if it happened to fill")]
    wan = src[src.index("wan_alive() ("):src.index("\n# kick NAME")]
    with tempfile.TemporaryDirectory() as area:
        t = Path(area)
        (t / "run").mkdir()
        (t / "v0.json").write_text("{}")
        (t / "tunnels").write_text("0\tOpkgTun0\t203.0.113.5:443\tfixture\n")
        (t / "admission").write_text('vward_agent_acts() { [ "$MODE" = act ]; }\n')
        (t / "xray").write_text("#!/bin/sh\n")
        (t / "xray").chmod(0o755)
        fixture = f"""
ENGINE_ETC='{t}'
ENGINE_RUN='{t}/run'
TUNNELS='{t}/tunnels'
BIN='{t}/xray'
VWARD_ADMISSION_LIB='{t}/admission'
CHECK_URL=http://1.1.1.1/cdn-cgi/trace
PRIMARY_CHECK_HOST=1.1.1.1
SECONDARY_CHECK_URL=http://connectivitycheck.gstatic.com/generate_204
SECONDARY_CHECK_HTTP=204
stop_orphans() {{ :; }}
failover_busy() {{ return 1; }}
pid_of() {{ echo 42; }}
sha256_of() {{ echo abc; }}
adapter_of() {{ echo opkgtun0; }}
link_up() {{ return 0; }}
recent() {{ return 1; }}
guard_owns() {{ return 1; }}
profile() {{ PROFILE_VERIFIED=1; VWARD_WAN_DEVICE=eth3; }}
vward_valid_ifname() {{ return 0; }}
expired_wait() {{ return 1; }}
restart_due() {{ return 0; }}
slot_operation_lock() {{ return 0; }}
start_one() {{ echo RESTART >> '{t}/calls'; }}
stop_one() {{ echo STOP >> '{t}/calls'; }}
log() {{ echo "$*" >> '{t}/calls'; }}
http_probe() {{
    url=${{4:-$2}}
    if [ "$1" = eth3 ]; then v=$WAN; else
        case "$url" in "$CHECK_URL") v=$PRIMARY;; *) v=$SECONDARY;; esac
    fi
    case "$url" in "$CHECK_URL") echo "primary $1 $v" >> '{t}/calls';; *) echo "secondary $1 $v" >> '{t}/calls';; esac
    case "$v" in
        redirect) printf '301 0.000'; return 0;;
        fail) printf '000 0.001'; return 28;;
        dns) printf '000 0.000'; return 28;;
        unknown) printf '000 0.000'; return 132;;
        ok) if [ "$url" = "$CHECK_URL" ]; then printf '200 0.001'; else printf '204 0.001'; fi;;
    esac
}}
secondary_dns_probe() {{ echo "dns $1" >> '{t}/calls'; secondary_dns=0; return 0; }}
"""
        run = t / "run"
        miss = run / "v0.miss"
        fails = run / "v0.fails"
        prefix = probes + "\n" + supervise + "\n" + wan + "\n" + fixture
        def tick(primary, secondary="fail", wan="ok", mode="act"):
            (t / "calls").write_text("")
            args = f"PRIMARY={primary} SECONDARY={secondary} WAN={wan} MODE={mode}\nop_supervise"
            r = subprocess.run(shell + ["-c", prefix + "\n" + args], capture_output=True, text=True, timeout=10)
            assert r.returncode == 0, (r.returncode, r.stdout, r.stderr)
            return (t / "calls").read_text(), r.stdout

        # Selection/add/restart must not commit a server on curl rc=0 alone.
        for primary, want in (("redirect", False), ("dns", False), ("ok", True)):
            r = subprocess.run(shell + ["-c", prefix + f"\nPRIMARY={primary} SECONDARY=fail WAN=ok MODE=act\nconnected OpkgTun0"], capture_output=True, text=True, timeout=10)
            assert (r.returncode == 0) == want, ("connected without verified HTTP", primary, r.returncode)

        tick("fail")
        assert miss.exists(), "one certain HTTP failure must be remembered"
        calls, _ = tick("redirect")
        assert miss.exists() and "secondary opkgtun0 fail" in calls and "RESTART" not in calls, ("redirect erased failure or failed to check secondary", calls)
        calls, _ = tick("fail")
        assert "RESTART" in calls, "two certain HTTP outages separated by a redirect must not be forgotten"

        tick("fail")
        fails.write_text("1\n")
        calls, _ = tick("fail", "dns")
        assert miss.exists() and fails.read_text() == "1\n" and "RESTART" not in calls, ("DNS-only response erased failed HTTP", calls)
        calls, _ = tick("unknown", "unknown")
        assert miss.exists() and fails.read_text() == "1\n" and "RESTART" not in calls, ("local unknown must neither erase nor restart", calls)
        calls, _ = tick("fail", "ok")
        assert not miss.exists() and not fails.exists() and "RESTART" not in calls, ("verified secondary HTTP should recover", calls)
        tick("fail")
        calls, _ = tick("fail", "fail", "dns")
        assert "RESTART" not in calls, ("DNS-only WAN proof must not authorize recovery", calls)
        calls, _ = tick("fail", "fail", "ok", "watch")
        assert "RESTART" not in calls, "watch mode must not restart"
        print("VLESS_HTTP_EVIDENCE=PASS")


for health_shell in [["sh"]] + ([[shutil.which("busybox"), "ash"]] if shutil.which("busybox") else []):
    check_http_evidence(health_shell)
if sys.argv[1:] == ["--health-only"]:
    raise SystemExit(0)


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    # 11.11.2026: the router's grep is BusyBox, which stops at the first NUL of a line: a
    # /proc/PID/cmdline match that GNU grep finds is never found there. The engine runs here
    # with Keenetic's grep first in its own fixed PATH (a disposable copy of the script).
    bb = shutil.which("busybox") or fail("busybox is needed (the router's grep)")
    bbdir = tmp / "keenetic-bin"; bbdir.mkdir()
    for applet in ("awk", "cmp", "dd", "grep", "ln", "mktemp", "sed", "sha256sum"):
        (bbdir / applet).symlink_to(bb)
    engine_src = ENGINE.read_text()
    if engine_src.count("PATH=/opt/bin:") != 1:
        fail("the engine's fixed PATH changed")
    ENGINE = tmp / "vward-vless-engine.sh"
    ENGINE.write_text(engine_src.replace("PATH=/opt/bin:", f"PATH={bbdir}:/opt/bin:", 1))
    ENGINE.chmod(0o755)
    bin_ = tmp / "bin"; bin_.mkdir()
    etc, share, run_ = tmp / "etc", tmp / "share", tmp / "run"
    (tmp / "rc").write_text("interface OpkgTun0\n!\n")
    (bin_ / "ndmc").write_text(f'#!/bin/sh\necho "$2" >> "{tmp}/ndmc.log"\n[ "$2" = "show running-config" ] && cat "{tmp}/rc"\n'
                               f'[ -e "{tmp}/refuse" ] && grep -q "$(cat "{tmp}/refuse")" <<EOF\n$2\nEOF\n'
                               '[ $? = 0 ] && [ -e "' + str(tmp) + '/refuse" ] && echo "error: refused"\nexit 0\n')
    # curl: the subscription (served), the connection check through an adapter, the archive.
    (bin_ / "curl").write_text(f"""#!/bin/sh
echo "$*" >> "{tmp}/curl.log"
out=; dev=; url=; format=
hdr=
case " $* " in *" --parallel "*) while [ $# != 0 ]; do [ "$1" != --config ] || break; shift; done
    i=0
    sed -n 's/^url = "http:\\/\\/\\(.*\\):[0-9]*\\/"$/\\1/p' "$2" | while read -r host; do
       if [ -e "{tmp}/reach.$host" ]; then echo "$i 52 0.042"; else echo "$i 28 0.000000"; fi
       i=$((i+1))
    done; exit 0 ;;
esac
while [ $# -gt 0 ]; do case "$1" in -o) out=$2; shift ;; -D) hdr=$2; shift ;; --config) url=$(sed -n 's/^url = "\\(.*\\)"$/\\1/p' "$2"); shift ;; -w) format=$2; shift ;; --interface) dev=$2; shift ;; http*|telnet://*) url=$1 ;; esac; shift; done
[ "$url" != http://1.1.1.1/cdn-cgi/trace ] || [ ! -e "{tmp}/primary-unverified.$dev" ] || exit 132
case "$url" in
    telnet://*) exit 1 ;;
    http://connectivitycheck.gstatic.com/generate_204)
       [ ! -e "{tmp}/secondary-unverified.$dev" ] || exit 132
       if [ -e "{tmp}/secondary-redirect.$dev" ]; then printf '302 0.001'; exit 0; fi
       if [ -e "{tmp}/secondary-dns-timeout.$dev" ]; then printf '000 0.000000'; exit 28; fi
       if [ -e "{tmp}/secondary.$dev" ]; then printf '204 0.001'; exit 0; fi
       if [ -e "{tmp}/secondary-tcp-only.$dev" ]; then printf '000 0.001'; exit 52; fi
       printf '000 0.001'; exit 28 ;;
    http://*:[0-9]*/) h=${{url#http://}}; h=${{h%:*}}; if [ -e "{tmp}/reach.$h" ]; then printf 0.042; exit 52; fi; printf 0.000000; exit 28 ;;
    https://sub.example/*) [ -f "{tmp}/sub" ] || exit 22; cp "{tmp}/sub" "$out"; [ -z "$hdr" ] || cat "{tmp}/sub.hdr" > "$hdr" 2>/dev/null; exit 0 ;;
    https://xray.example/*) cp "{tmp}/x.zip" "$out" ;;
    *) if [ -n "$dev" ] && {{ [ -e "{tmp}/up.$dev" ] || [ -e "{tmp}/ok.$(cat "{tmp}/xray.addr" 2>/dev/null)" ]; }}; then
           status=200
           [ ! -e "{tmp}/primary-redirect.$dev" ] || status=302
           [ "$format" != '%{{http_code}} %{{time_namelookup}}' ] || printf '%s 0.001' "$status"
           exit 0
       fi
       [ "$format" != '%{{http_code}} %{{time_namelookup}}' ] || printf '000 0.001'
       exit 7 ;;
esac
""")
    (bin_ / "dns-path").write_text(f"""#!/bin/sh
[ "$1" = check-path ] || exit 2
printf '%s\n' "$2" >> "{tmp}/dns-path.log"
[ ! -e "{tmp}/dns-path-up.$2" ] || exit 0
[ ! -e "{tmp}/dns-path-down.$2" ] || exit 1
exit 2
""")
    for f in bin_.iterdir():
        f.chmod(0o755)
    (tmp / "ca.crt").write_text("-----BEGIN CERTIFICATE-----\n")
    agents = tmp / "agents.conf"
    agents.write_text("network=act\n")
    env = {k: v for k, v in os.environ.items() if k != "SSL_CERT_FILE"} | {"PATH": f"{bin_}:{os.environ['PATH']}", "VWARD_VLESS_ETC": str(etc), "VWARD_VLESS_SHARE": str(share),
                        "VWARD_VLESS_RUN": str(run_), "VWARD_VLESS_LOG": str(tmp / "engine.log"), "VWARD_NDMC": str(bin_ / "ndmc"),
                        "VWARD_CURL_BIN": str(bin_ / "curl"), "JQ": shutil.which("jq"), "VWARD_VLESS_CONNECT_WAIT": "4", "VWARD_ENGINE_COOLDOWN": "0", "VWARD_ENGINE_STARTS_DIR": str(tmp / "starts"), "VWARD_ENGINE_BACKOFF": "0", "VWARD_ENGINE_STARTS_MAX": "1000", "VWARD_CA_BUNDLE": f"{tmp}/no-such.crt {tmp}/ca.crt",
                        "VWARD_XRAY_URL": "https://xray.example/d", "VWARD_VLESS_ARCH": "mipsle",
                        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
                        "VWARD_AGENTS_CONF": str(agents), "VWARD_PROPOSED": str(tmp / "proposed.tsv")}
    env["VWARD_VLESS_DNS_PROBE_BIN"] = str(bin_ / "dns-path")
    # Up-front ownership and WAN evidence for the positive auto-restart scenarios.
    initial_profile = tmp / "initial-profile"
    initial_profile.write_text(curl_turn_fixture() + "vward_profile_load() { VWARD_TUNNEL_INTERFACE=OpkgTun9; VWARD_WAN_DEVICE=eth3; }\n"
                               "vward_valid_ifname() { [ -n \"$1\" ]; }\n")
    env["VWARD_PROFILE_LIB"] = str(initial_profile)
    (tmp / "up.eth3").touch()

    def engine(*args):
        r = subprocess.run(["sh", str(ENGINE), *args], env=env, text=True, capture_output=True, timeout=120)
        return r.stdout.splitlines()

    def servers(text):
        f = tmp / "in.txt"; f.write_text(text)
        return engine("servers", str(f))

    out = servers(REALITY + "\n" + WS + "\n" + GRPC + "\n")
    want = ["info.server.1=Германия|203.0.113.5|443|reality|tcp", "info.server.2=WS|vpn.example.org|8443|tls|ws",
            "info.server.3=gRPC|2001:db8::1|443|tls|grpc", "info.kind=vless", "info.servers=3", "result=checked"]
    if out != want:
        fail(f"servers of links: {out}")
    (tmp / "sub").write_text(base64.b64encode((WS + "\n" + REALITY + "\n").encode()).decode())
    if servers("https://sub.example/s/abc\n")[:2] != ["info.server.1=WS|vpn.example.org|8443|tls|ws", "info.server.2=Германия|203.0.113.5|443|reality|tcp"]:
        fail("a base64 subscription")
    (tmp / "sub").write_text(GRPC + "\n")
    if servers("https://sub.example/s/plain\n")[0] != "info.server.1=gRPC|2001:db8::1|443|tls|grpc":
        fail("a plain subscription")
    (tmp / "sub").unlink()
    if servers("https://sub.example/s/gone\n") != ["error=subscription_unavailable"]:
        fail("an unreachable subscription")
    mixed = servers(REALITY + "\ntrojan://pw@t.example:8443?security=tls&type=tcp#Trojan\n")
    if mixed[:2] != ["info.server.1=Германия|203.0.113.5|443|reality|tcp", "info.server.2=Trojan|t.example|8443|tls|tcp"]:
        fail(f"trojan links are servers too: {mixed}")
    (tmp / "sub").write_text(base64.b64encode(("trojan://pw@t.example:443?type=ws#T\n" + WS + "\n").encode()).decode())
    if [x.split("|")[0] for x in servers("https://sub.example/s/mixed\n")[:2]] != ["info.server.1=T", "info.server.2=WS"]:
        fail("a subscription with trojan and vless")
    (tmp / "sub").unlink()
    for bad in ("hello\n", "vmess://abc\n", "https://sub example/x\n"):
        if servers(bad) != ["error=vless_syntax"]:
            fail(f"{bad!r} must be refused")
    if UUID in "\n".join(servers(REALITY)):
        fail("the id must never be printed")

    # The configuration a link gives (the functions as they are in the engine).
    src = ENGINE.read_text()
    funcs = src[src.index("parse() {"):src.index("# chosen FILE LINKS")]
    (tmp / "cfg.sh").write_text(f'JQ={shutil.which("jq")}\n{funcs}\nconfig "$1" opkgtun3 "$2"\n')

    def config(link):
        out = tmp / "c.json"; out.unlink(missing_ok=True)
        r = subprocess.run(["sh", str(tmp / "cfg.sh"), link, str(out)], text=True, capture_output=True)
        return json.loads(out.read_text()) if r.returncode == 0 else None

    c = config(REALITY)
    ob = c["outbounds"][0]
    if c["inbounds"] != [{"tag": "tun", "port": 0, "protocol": "tun", "settings": {"name": "opkgtun3", "mtu": 1400}}]:
        fail(f"TUN inbound on Keenetic's adapter: {c['inbounds']}")
    if ob["settings"]["vnext"][0] != {"address": "203.0.113.5", "port": 443, "users": [{"id": UUID, "encryption": "none", "flow": "xtls-rprx-vision"}]}:
        fail(f"vless server: {ob['settings']}")
    if ob["streamSettings"] != {"network": "tcp", "security": "reality", "realitySettings": {"serverName": "www.example.com", "fingerprint": "chrome",
                                "publicKey": "q8eLHyKpXj2nqzF8h2m6o6VwM2vIxQoT2rj3Zy1v0Ww", "shortId": "ab12", "spiderX": ""}}:
        fail(f"reality: {ob['streamSettings']}")
    ws = config(WS)["outbounds"][0]["streamSettings"]
    if ws != {"network": "ws", "security": "tls", "tlsSettings": {"serverName": "vpn.example.org"}, "wsSettings": {"path": "/ws", "host": "vpn.example.org"}}:
        fail(f"ws + tls: {ws}")
    g = config(GRPC)["outbounds"][0]
    if g["settings"]["vnext"][0]["address"] != "2001:db8::1" or g["streamSettings"]["grpcSettings"] != {"serviceName": "gun"}:
        fail(f"grpc on IPv6: {g}")
    # xHTTP «extra» (the server's padding obfuscation, xmux) and gRPC multi mode / authority
    # go into Xray's settings: without them the server cuts the connection (Viva 2026-10-04).
    import urllib.parse
    extra = {"xPaddingObfsMode": True, "xPaddingKey": "k", "uplinkHTTPMethod": "PUT", "xmux": {"maxConcurrency": "16-32"}}
    xh = (f"vless://{UUID}@x.example:443?encryption=none&type=xhttp&path=%2F&host=x.example&mode=auto"
          f"&extra={urllib.parse.quote(json.dumps(extra))}&security=tls&sni=x.example&fp=chrome&alpn=h2%2Chttp%2F1.1#X")
    st = config(xh)["outbounds"][0]["streamSettings"]
    if st["xhttpSettings"] != {"path": "/", "host": "x.example", "mode": "auto", "extra": extra}:
        fail(f"xhttp extra: {st['xhttpSettings']}")
    if st["tlsSettings"] != {"serverName": "x.example", "fingerprint": "chrome", "alpn": ["h2", "http/1.1"]}:
        fail(f"xhttp tls: {st['tlsSettings']}")
    if "extra" in config(xh.replace("&extra=", "&extra=not-json"))["outbounds"][0]["streamSettings"]["xhttpSettings"]:
        fail("a broken extra is left out, not passed on")
    gm = config(f"vless://{UUID}@g.example:443?type=grpc&serviceName=gun&mode=multi&authority=a.example&security=tls#G")
    if gm["outbounds"][0]["streamSettings"]["grpcSettings"] != {"serviceName": "gun", "multiMode": True, "authority": "a.example"}:
        fail(f"grpc multi / authority: {gm['outbounds'][0]['streamSettings']['grpcSettings']}")
    # Trojan (a subscription mixes it with VLESS): a password instead of the id, TLS by default.
    tj = config("trojan://p%40ss-w0rd@t.example:443?type=ws&path=%2Fws&host=t.example&sni=t.example#France-1h")
    if tj is None or tj["outbounds"][0]["protocol"] != "trojan" or \
            tj["outbounds"][0]["settings"] != {"servers": [{"address": "t.example", "port": 443, "password": "p@ss-w0rd"}]}:
        fail(f"trojan server: {tj and tj['outbounds'][0]}")
    if tj["outbounds"][0]["streamSettings"] != {"network": "ws", "security": "tls", "tlsSettings": {"serverName": "t.example"},
                                                "wsSettings": {"path": "/ws", "host": "t.example"}}:
        fail(f"trojan ws + tls: {tj['outbounds'][0]['streamSettings']}")
    if config("trojan://two%20words@t.example:443#T") is not None:
        fail("a trojan password with a space is refused")
    for bad in (KCP, f"vless://{UUID}@203.0.113.9:0?security=none#P", "vless://x y@203.0.113.9:443#I", f"vless://{UUID}@203.0.113.9:443?security=xtls#S"):
        if config(bad) is not None:
            fail(f"{bad} must be refused")

    # Adding: a stand-in Xray that is already installed.
    share.mkdir(parents=True)
    (share / "xray").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/xray.args"\necho "${{SSL_CERT_FILE:-}}" > "{tmp}/xray.ca"\n[ "$1 $2" = "run -test" ] && exit 0\n'
                              f'[ "$1 $2" = "run -c" ] && {shutil.which("jq")} -r ".outbounds[0].settings | (.vnext // .servers)[0].address" "$3" > "{tmp}/xray.addr"\n'
                              # Stopped: its server is gone with it (a check right after a switch must not see the
                              # previous server through a file the old run left; CI 2026-10-12).
                              f'trap \'rm -f "{tmp}/xray.addr"; exit 0\' TERM INT\n'
                              'while :; do sleep 0.2; done\n')
    (share / "xray").chmod(0o755)
    (share / "version").write_text(src.split("XRAY_VERSION=", 1)[1].split("\n", 1)[0] + "\n")
    link = tmp / "link.txt"
    link.write_text("#server=2\n" + WS + "\n" + REALITY + "\n")
    (tmp / "up.opkgtun1").write_text("")
    out = engine("add", "", str(link))
    if out[-2:] != ["info.name=OpkgTun1", "result=changed"]:
        fail(f"add: {out}")
    cmds = (tmp / "ndmc.log").read_text()
    for need in ("interface OpkgTun1\n", 'interface OpkgTun1 description "Германия"', "interface OpkgTun1 ip address 198.18.1.1 255.255.255.252",
                 "interface OpkgTun1 up", "system configuration save"):
        if need not in cmds:
            fail(f"Keenetic lacks {need!r}: {cmds}")
    conf = etc / "v0.json"
    if oct(conf.stat().st_mode & 0o777) != "0o600" or json.loads(conf.read_text())["inbounds"][0]["settings"]["name"] != "opkgtun1":
        fail("the configuration is root-only and on the adapter")
    row = (etc / "tunnels.tsv").read_text()
    if row != "0\tOpkgTun1\t203.0.113.5:443\tГермания\n":
        fail(f"tunnels.tsv: {row!r}")
    # Xray finds the certificate authorities (Entware's list; KeeneticOS has none in /etc/ssl).
    if (tmp / "xray.ca").read_text().strip() != str(tmp / "ca.crt"):
        fail(f"Xray must get the CA list: {(tmp / 'xray.ca').read_text()!r}")
    everything = cmds + row + (tmp / "engine.log").read_text() + (tmp / "xray.args").read_text() + "\n".join(out)
    if UUID in everything:
        fail("the id leaked into a command, a log or the output")
    st = engine("status")
    # The current server's name from the subscription comes last (the Panel shows it with the address).
    if not any(l.startswith("tunnel=OpkgTun1\t1\t") and l.endswith("\t203.0.113.5:443\tГермания\t0\tГермания") for l in st):
        fail(f"status: {st}")
    # Keenetic switched the interface off and on (the guard does): Xray stays on an adapter
    # that carries nothing, so supervise starts it afresh. Off seen -> a mark; on again ->
    # a new Xray. A switched-on adapter through which no page opens -> a new Xray too.
    sysfs = tmp / "sys"; (sysfs / "opkgtun1").mkdir(parents=True)
    env["VWARD_SYSFS_NET"] = str(sysfs)
    pid0 = (run_ / "v0.pid").read_text()
    (sysfs / "opkgtun1/flags").write_text("0x1090\n")
    if engine("supervise") != ["result=unchanged"] or not (run_ / "v0.down").exists() or (run_ / "v0.pid").read_text() != pid0:
        fail("an adapter switched off: a mark, the program stays")
    (sysfs / "opkgtun1/flags").write_text("0x1091\n")
    if engine("supervise") != ["result=changed"] or (run_ / "v0.down").exists() or (run_ / "v0.pid").read_text() == pid0:
        fail("the adapter on again: Xray must start afresh")
    pid1 = (run_ / "v0.pid").read_text()
    (tmp / "primary-redirect.opkgtun1").touch()
    if engine("supervise") != ["result=unchanged"] or "restart_recovered OpkgTun1" in (tmp / "engine.log").read_text():
        fail("an HTTP redirect cannot confirm that the tunnel recovered")
    (tmp / "primary-redirect.opkgtun1").unlink()
    probe_count = len((tmp / "curl.log").read_text().splitlines())
    if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid1:
        fail("a working tunnel must be left alone")
    probes = (tmp / "curl.log").read_text().splitlines()[probe_count:]
    if len(probes) != 1 or "http://1.1.1.1/cdn-cgi/trace" not in probes[0]:
        fail(f"a healthy tunnel should need only the primary probe: {probes}")
    if (tmp / "engine.log").read_text().count("restart_recovered OpkgTun1|probe=primary") != 1:
        fail("the first successful HTTP check after restarting the adapter must be logged once")
    (tmp / "up.opkgtun1").unlink()
    # The primary check can time out while the other check still answers on the tunnel.
    (tmp / "secondary.opkgtun1").touch()
    for _ in range(4):
        if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid1:
            fail("a verified response from another network on the adapter must prevent a restart")
    if (tmp / "engine.log").read_text().count("probe_fallback_ok OpkgTun1|primary_rc=7|secondary_rc=0|secondary_http=204") != 1:
        fail("a verified HTTP response must be logged once per incident")
    if not any("--interface opkgtun1" in call and "http://connectivitycheck.gstatic.com/generate_204" in call
               for call in (tmp / "curl.log").read_text().splitlines()):
        fail("the independent probe must go through the tunnel's adapter")
    (tmp / "secondary.opkgtun1").unlink()
    # One silent minute is only marked; the second in a row restarts Xray.
    if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid1 or not (run_ / "v0.miss").exists():
        fail("one silent minute must not restart Xray")
    for kind in ("unverified", "dns-timeout", "redirect"):
        marker = tmp / f"secondary-{kind}.opkgtun1"
        marker.touch()
        for _ in range(2):
            if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid1:
                fail(f"an unverified secondary probe must not count as a network failure: {kind}")
        marker.unlink()
    (tmp / "secondary-dns-timeout.opkgtun1").touch()
    (tmp / "dns-path-up.opkgtun1").touch()
    if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid1:
        fail("a bound DNS response must protect a reachable tunnel when system DNS is unavailable")
    if "probe_fallback_dns_ok OpkgTun1|primary_rc=7|secondary_rc=28|secondary_http=000|secondary_dns=0" not in (tmp / "engine.log").read_text():
        fail("a DNS response is logged separately from HTTP recovery")
    if "opkgtun1" not in (tmp / "dns-path.log").read_text().splitlines():
        fail("the DNS probe must bind to the same adapter")
    (tmp / "dns-path-up.opkgtun1").unlink()
    (tmp / "secondary-dns-timeout.opkgtun1").unlink()
    primary_unknown = tmp / "primary-unverified.opkgtun1"
    primary_unknown.touch()
    for _ in range(2):
        if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid1:
            fail("local failure of the primary probe must not count as a network failure")
    primary_unknown.unlink()
    (tmp / "secondary-tcp-only.opkgtun1").touch()
    # The earlier definite failure is still retained (DNS-only and unknown
    # results are not recovery); this new confirmed dual failure can restart.
    if engine("supervise") != ["result=changed"] or (run_ / "v0.pid").read_text() == pid1:
        fail("TCP alone without an HTTP reply must not keep a broken tunnel running")
    (tmp / "secondary-tcp-only.opkgtun1").unlink()
    if "probe_failed OpkgTun1|primary_rc=7|secondary_rc=52|secondary_http=000" not in (tmp / "engine.log").read_text():
        fail("the failed checks must log separate curl codes and the HTTP status")
    for reason in ("adapter_cycle", "both_probes_failed"):
        if f"restart_attempted OpkgTun1 on its adapter|reason={reason}" not in (tmp / "engine.log").read_text():
            fail(f"the restart cause must be logged: {reason}")
    # One decision, one agent: VWARD's tunnel for routes under the tunnel guard, or no internet
    # at the provider - the module does not restart Xray on its own, however long it is silent.
    prof = tmp / "profile.sh"
    def profile(tunnel: str) -> None:
        prof.write_text(curl_turn_fixture() + f'vward_profile_load() {{ VWARD_TUNNEL_INTERFACE={tunnel}; VWARD_WAN_DEVICE=eth3; }}\n'
                        "vward_valid_ifname() { case \"$1\" in ''|*[!A-Za-z0-9_.:-]*) return 1 ;; esac; }\n")
    env["VWARD_PROFILE_LIB"] = str(prof); env["VWARD_ETC"] = str(tmp / "vetc"); (tmp / "vetc").mkdir(exist_ok=True)
    (tmp / "up.eth3").write_text("")
    profile("OpkgTun1")
    pidg = (run_ / "v0.pid").read_text()
    for _ in range(3):
        if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pidg or (run_ / "v0.miss").exists():
            fail("VWARD's tunnel for routes is the tunnel guard's: the module must not restart it")
    # The guard switched off (the owner): the module decides again.
    (tmp / "vetc/tunnel-guard.disabled").write_text("")
    agents.write_text("network=watch\n")
    for _ in range(4):
        if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pidg:
            fail("failed HTTP checks must not restart a running Xray in network sandbox mode")
    if "restart-vless:OpkgTun1" not in (tmp / "proposed.tsv").read_text():
        fail("sandbox must record the proposed restart")
    agents.write_text("network=act\n")
    engine("supervise")
    if engine("supervise") != ["result=changed"] or (run_ / "v0.pid").read_text() == pidg:
        fail("with the tunnel guard off the module restarts its silent tunnel itself")
    (tmp / "vetc/tunnel-guard.disabled").unlink()
    # Another tunnel, but the provider is down: nothing to restart.
    profile("OpkgTun9")
    (tmp / "up.eth3").unlink()
    pidg = (run_ / "v0.pid").read_text()
    for _ in range(3):
        if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pidg:
            fail("no internet at the provider: the module must not restart Xray")
    (tmp / "secondary.eth3").touch()
    engine("supervise")
    if engine("supervise") != ["result=changed"] or (run_ / "v0.pid").read_text() == pidg:
        fail("an independent HTTP response on WAN distinguishes a dead tunnel from a primary endpoint failure")
    (tmp / "secondary.eth3").unlink()
    del env["VWARD_ETC"]
    gate_only = tmp / "gate-only.sh"; gate_only.write_text(curl_turn_fixture())
    env["VWARD_PROFILE_LIB"] = str(gate_only)
    # Just restarted (the guard, the Panel): the minute check leaves it alone for 2 minutes.
    pid2 = (run_ / "v0.pid").read_text()
    cool = env | {"VWARD_ENGINE_COOLDOWN": "120"}
    r = subprocess.run(["sh", str(ENGINE), "supervise"], env=cool, text=True, capture_output=True, timeout=60)
    r = subprocess.run(["sh", str(ENGINE), "supervise"], env=cool, text=True, capture_output=True, timeout=60)
    if r.stdout.split() != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid2:
        fail("a program restarted within the cooldown is not restarted again")
    r = subprocess.run(["sh", str(ENGINE), "kick", "OpkgTun1"], env=cool, text=True, capture_output=True, timeout=60)
    if r.stdout.split() != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid2:
        fail(f"the guard's kick within the cooldown changes nothing: {r.stdout!r}")
    # A program that keeps stopping (or a server that stays silent): started again after growing
    # pauses (1, 2, 4, 8 minutes), at most 6 times within the hour, then left with one notification
    # (Viva 2026-10-16: restarted every minute, 185 times a day).
    starts = tmp / "starts-b"; starts.mkdir()
    notes = tmp / "notes"
    back = env | {"VWARD_ENGINE_STARTS_DIR": str(starts), "VWARD_ENGINE_BACKOFF": "60", "VWARD_ENGINE_STARTS_MAX": "6",
                  "VWARD_PROFILE_LIB": str(ROOT / "components/runtime/lib/vward-device-profile.sh"), "VWARD_CONSOLE_NOTES": str(notes)}
    def died_then(history, want, what):
        os.kill(int((run_ / "v0.pid").read_text()), 9); time.sleep(0.3)
        now = int(time.time())
        (starts / "v0").write_text("".join(f"{now - a}\n" for a in history))
        r = subprocess.run(["sh", str(ENGINE), "supervise"], env=back, text=True, capture_output=True, timeout=60)
        if r.stdout.split() != [want]:
            fail(f"{what}: {r.stdout!r} {r.stderr!r}")
        if want == "result=unchanged":
            r = subprocess.run(["sh", str(ENGINE), "supervise"], env=env, text=True, capture_output=True, timeout=60)
    died_then([10], "result=unchanged", "stopped 10 s after a start: the next start waits a minute")
    died_then([70], "result=changed", "stopped 70 s after the first start: started again")
    died_then([900, 700, 500, 100], "result=unchanged", "the fourth start within the hour waits 8 minutes")
    died_then([3000, 2500, 2000, 1500, 1000, 600], "result=unchanged", "6 starts within the hour: left as it is")
    if not (starts / "v0.gaveup").exists() or "перезапускался 6 раз за час" not in notes.joinpath("notes.tsv").read_text():
        fail("6 starts within the hour: one notification")
    # 11.11.2026: the engine tries again 15 minutes after the last start (below); the note
    # must not say it waits for the end of the hour.
    if "до конца часа" in notes.joinpath("notes.tsv").read_text() or "через 15 минут" not in notes.joinpath("notes.tsv").read_text():
        fail("the note does not tell the real retry: 15 minutes after the last start")
    died_then([3000, 2500, 2000, 1500, 1000, 600], "result=unchanged", "still 6 within the hour")
    if notes.joinpath("notes.tsv").read_text().count("перезапускался") != 1:
        fail("one notification, not one a minute")
    died_then([1200], "result=changed", "the last start 20 minutes back: a new trouble, started at once")
    if (starts / "v0.gaveup").exists():
        fail("started afresh: the note of the hour goes")
    (tmp / "up.opkgtun1").write_text("")
    shutil.rmtree(sysfs / "opkgtun1")
    pid2 = (run_ / "v0.pid").read_text()
    if engine("supervise") != ["result=unchanged"] or (run_ / "v0.pid").read_text() != pid2:
        fail("no adapter to look at: nothing to do")
    if "restart_attempted OpkgTun1 on its adapter" not in (tmp / "engine.log").read_text():
        fail("the restart on the adapter must be logged")
    del env["VWARD_SYSFS_NET"]
    # A stale pid file (Viva 2026-10-04): «restart» stopped nothing and the broken Xray lived on
    # beside a new one. Now the program is found by its configuration: one copy afterwards.
    def copies(conf):
        n = []
        for d in Path("/proc").iterdir():
            if d.name.isdigit():
                try:
                    if str(conf) in (d / "cmdline").read_bytes().replace(b"\0", b" ").decode(errors="replace") and (d / "comm").read_text().strip() == "xray":
                        n.append(d.name)
                except OSError:
                    pass
        return n
    import time as _t
    old = copies(etc / "v0.json")
    if len(old) != 1:
        fail(f"one Xray before the restart: {old}")
    # A stale numeric PID can be reused by a live unrelated process. It is
    # not Xray, even though kill -0 and /proc/PID/stat succeed.
    (run_ / "v0.pid").write_text(f"{os.getpid()}\n")
    current = engine("status")
    if not any(line.startswith("tunnel=OpkgTun1\t1\t") for line in current) or \
       (run_ / "v0.pid").read_text().strip() not in old:
        fail("a reused PID of another process must not impersonate Xray")
    (run_ / "v0.pid").write_text("999999\n")
    if engine("restart", "OpkgTun1")[-1] != "result=changed":
        fail("restart with a stale pid file")
    _t.sleep(0.5)
    now = copies(etc / "v0.json")
    if len(now) != 1 or now == old:
        fail(f"after a restart with a stale pid file exactly one new Xray runs: before {old}, after {now}")
    # «Включить» in the Panel: Xray starts again at once, the server is not waited for.
    t0 = _t.time()
    if engine("start", "OpkgTun1")[-1] != "result=changed" or _t.time() - t0 > 5 or engine("start", "OpkgTun9") != ["error=unknown_tunnel"]:
        fail("start must run Xray at once, without waiting for the server")
    _t.sleep(0.5)
    if len(copies(etc / "v0.json")) != 1:
        fail("after start exactly one Xray runs")
    # A program whose tunnel is gone (removed, but not stopped) is stopped by supervise.
    fake = tmp / "fakebin"; fake.mkdir()
    (fake / "xray").write_text("#!/bin/sh\nwhile :; do sleep 1; done\n"); (fake / "xray").chmod(0o755)
    orphan = subprocess.Popen([str(fake / "xray"), "run", "-c", str(etc / "v7.json")])
    _t.sleep(0.5)
    if engine("supervise")[-1] not in ("result=unchanged", "result=changed"):
        fail("supervise with an orphan")
    _t.sleep(0.5)
    if orphan.poll() is None:
        orphan.kill(); fail("the program of a removed tunnel must be stopped")
    if "stopped the program of a removed tunnel (slot 7)" not in (tmp / "engine.log").read_text():
        fail("the stopped orphan is logged")
    if not copies(etc / "v0.json"):
        fail("the live tunnel's program must stay")
    # A server that never answers: nothing stays.
    (tmp / "rc").write_text("interface OpkgTun0\n!\ninterface OpkgTun1\n!\n")
    (tmp / "ndmc.log").write_text("")
    out = engine("add", "Финляндия", str(link))
    if out != ["error=tunnel_no_handshake"] or "no interface OpkgTun2" not in (tmp / "ndmc.log").read_text() or (etc / "v1.json").exists():
        fail(f"a silent server must be undone: {out}")
    # «keep»: the owner chose to keep it though the server is silent - it stays, and says so.
    (tmp / "ndmc.log").write_text("")
    out = engine("add", "Финляндия", str(link), "keep")
    if out[-3:] != ["info.name=OpkgTun2", "info.handshake=none", "result=changed"] or (etc / "v1.json").exists() is False or "no interface OpkgTun2" in (tmp / "ndmc.log").read_text():
        fail(f"a kept tunnel: {out}")
    out = engine("remove", "OpkgTun2")
    if out != ["result=changed"] or (etc / "v1.json").exists():
        fail(f"removing the kept tunnel: {out}")
    # Removal.
    out = engine("remove", "OpkgTun1")
    if out != ["result=changed"] or conf.exists() or (etc / "tunnels.tsv").read_text() != "" or "no interface OpkgTun1" not in (tmp / "ndmc.log").read_text():
        fail(f"remove: {out}")
    # Failover: the tunnel's server stops answering; another server of its subscription
    # takes over on the same adapter, the same country (flag) first; none answers: the old
    # one stays and the next try waits 30 minutes.
    def vl(host, name):
        return f"vless://{UUID}@{host}:443?security=reality&sni=s.example&pbk=k&type=tcp#{name}"
    DE, US = "%F0%9F%87%A9%F0%9F%87%AA", "%F0%9F%87%BA%F0%9F%87%B8"
    (tmp / "sub").write_text(base64.b64encode("\n".join([vl("203.0.113.11", DE + "%20DE-1"), vl("203.0.113.12", US + "%20US"),
                                                          vl("203.0.113.13", DE + "%20DE-2")]).encode()).decode())
    fo = tmp / "fo.txt"; fo.write_text("#server=1\nhttps://sub.example/s/secret-fo\n")
    (tmp / "ok.203.0.113.11").write_text("")
    (tmp / "xray.addr").unlink(missing_ok=True)
    # The stand-in Xray writes its server a moment after it starts: a slow machine needs time.
    env["VWARD_VLESS_CONNECT_WAIT"] = "20"
    out = engine("add", "de-vless", str(fo))
    if out[-1] != "result=changed":
        fail(f"add from a subscription: {out}")
    slot_ = [l.split("\t") for l in (etc / "tunnels.tsv").read_text().splitlines() if l.split("\t")[3] == "de-vless"][0]
    sn, tn = slot_[0], slot_[1]
    srcf = etc / f"v{sn}.src"
    if oct(srcf.stat().st_mode & 0o777) != "0o600" or "secret-fo" not in srcf.read_text() or (etc / f"v{sn}.idx").read_text().strip() != "1":
        fail("the subscription is kept root-only with the server's number")
    (tmp / "ok.203.0.113.11").unlink()
    (tmp / "ok.203.0.113.12").write_text(""); (tmp / "ok.203.0.113.13").write_text("")
    # An unexpected directory at the optional metadata path must not stop actual failover.
    meta = etc / f"v{sn}.subscription"
    meta.unlink(missing_ok=True); meta.mkdir(); (meta / "keep").write_text("foreign")
    out = engine("failover", tn)
    if (meta / "keep").read_text() != "foreign":
        fail("failover altered an unexpected metadata directory")
    shutil.rmtree(meta)
    if out != ["info.server=3", "info.host=203.0.113.13:443", "result=changed"]:
        fail(f"failover to the other German server: {out}")
    if f"{tn}\t203.0.113.13:443\tde-vless" not in (etc / "tunnels.tsv").read_text() or (etc / f"v{sn}.idx").read_text().strip() != "3":
        fail("the new server is recorded")
    if (tmp / "xray.addr").read_text().strip() != "203.0.113.13" or "now server 3 203.0.113.13:443" not in (tmp / "engine.log").read_text():
        fail("the new server runs and is logged")
    # A provider can put a different country at the saved index without changing Xray.
    # The old install must identify the applied configuration without trusting that index.
    applied = etc / f"v{sn}.applied"
    if applied.stat().st_mode & 0o777 != 0o600:
        fail("applied metadata must be root-only")
    applied.unlink(missing_ok=True)
    before_reorder = (tmp / "sub").read_text()
    original = base64.b64decode(before_reorder).decode().splitlines()
    original_revision = next(x.split("=", 1)[1] for x in engine("list", tn) if x.startswith("info.revision="))
    applied_config = etc / f"v{sn}.json"
    previous_config = applied_config.read_bytes()
    previous_starts = (tmp / f"starts/v{sn}").read_bytes()
    (tmp / "sub").write_text(base64.b64encode("\n".join([original[2], original[0], original[1]]).encode()).decode())
    out = engine("list", tn, "fresh")
    if "info.current=1" not in out or not any("203.0.113.13|443||1|" in row for row in out):
        fail(f"the active row follows the applied profile after a reorder: {out}")
    status = next(row for row in engine("status") if row.startswith(f"tunnel={tn}\t"))
    if not status.endswith("DE-2") or "\t203.0.113.13:443\t" not in status:
        fail(f"status combines name and endpoint of the applied profile: {status}")
    if engine("select", tn, "3", original_revision) != ["error=server_list_changed"]:
        fail("a click from a stale list can no longer select another profile")
    if applied_config.read_bytes() != previous_config or (tmp / f"starts/v{sn}").read_bytes() != previous_starts:
        fail("a stale pick must not change Xray")
    # If the active DE profile disappears and a responding US server occupies its old
    # index, the proven DE country still applies and the old config stays selected.
    without_de = [original[2].replace("sni=s.example", "sni=another.example"), original[1]]
    (tmp / "sub").write_text(base64.b64encode("\n".join(without_de).encode()).decode())
    if engine("countries", tn, "DE", "0")[-1] != "result=changed":
        fail("disable the same-country candidates for this fixture")
    out = engine("failover", tn)
    if out != ["info.failover=none", "result=unchanged"] or (tmp / f"starts/v{sn}").read_bytes() != previous_starts:
        fail(f"cross=0 and disabled country: no foreign candidate and no restart: {out}")
    if "info.current=0" not in engine("list", tn) or not next(row for row in engine("status") if row.startswith(f"tunnel={tn}\t")).endswith("DE-2"):
        fail("same host but different Xray profile is not the applied server")
    applied.unlink()
    if engine("failover", tn) != ["info.failover=country_unknown", "result=unchanged"]:
        fail("a legacy config missing from the list cannot inherit a country from the old row")
    engine("countries", tn, "DE", "1")
    (tmp / "sub").write_text(before_reorder)
    recovered = engine("list", tn, "fresh")
    current_revision = next(x.split("=", 1)[1] for x in recovered if x.startswith("info.revision="))
    if len(current_revision) != 64:
        fail("missing opaque list revision")
    # The servers as the VPN apps show them: name with the flag, address, time to connect from the
    # router (none: no answer), the one in use; never the id or the subscription's address.
    (tmp / "reach.203.0.113.11").write_text(""); (tmp / "reach.203.0.113.13").write_text("")
    out = engine("list", tn)
    rows = {l.split("=", 1)[0]: l.split("=", 1)[1] for l in out if l.startswith("info.server.")}
    # A server without an answer says why (curl 28: no answer in time).
    if out[-1] != "result=checked" or len(rows) != 3 or not rows["info.server.1"].endswith("|203.0.113.11|443|42|0|") or \
       not rows["info.server.2"].endswith("|203.0.113.12|443||0|timeout") or not rows["info.server.3"].endswith("|203.0.113.13|443|42|1|") or \
       "DE-1" not in rows["info.server.1"] or "info.current=3" not in out:
        fail(f"the list of servers: {out}")
    if "secret-fo" in "\n".join(out) or UUID in "\n".join(out):
        fail("the list shows the subscription's address or the id")
    # A look at the list reads the copy made within 6 hours: the subscription is not fetched on
    # every look (owner 12.11.2026: the servers did not load in 20 s); «fresh» fetches it.
    _sub = (tmp / "sub").read_text()
    (tmp / "sub").write_text(base64.b64encode(vl("203.0.113.99", "NEW").encode()).decode())
    if sum(l.startswith("info.server.") for l in engine("list", tn)) != 3:
        fail("a look at the list fetches the subscription again")
    (tmp / "sub").write_text(_sub)
    # Chosen in the Panel: the tunnel moves when the server answers, else it stays where it was.
    out = engine("select", tn, "2", current_revision)
    if out != ["info.server=2", "info.host=203.0.113.12:443", "result=changed"] or (etc / f"v{sn}.idx").read_text().strip() != "2":
        fail(f"select server 2: {out}")
    out = engine("select", tn, "1")
    for _ in range(50):
        if (tmp / "xray.addr").exists() and (tmp / "xray.addr").read_text().strip() == "203.0.113.12":
            break
        time.sleep(0.1)
    if out != ["error=server_unreachable"] or (etc / f"v{sn}.idx").read_text().strip() != "2" or (tmp / "xray.addr").read_text().strip() != "203.0.113.12":
        fail(f"a silent server chosen: the tunnel stays on its own: {out}")
    applied_backup = applied.read_bytes()
    previous_config = applied_config.read_bytes()
    applied.unlink()
    applied.mkdir()
    out = engine("select", tn, "3")
    applied.rmdir()
    applied.write_bytes(applied_backup)
    if out != ["error=write_failed"] or applied_config.read_bytes() != previous_config or "info.current=2" not in engine("list", tn):
        fail(f"metadata write failure must restore the original Xray config and choice: {out}")
    pending = subprocess.Popen(["sh", str(ENGINE), "select", tn, "1"], env=env, text=True,
                               stdout=subprocess.PIPE, stderr=subprocess.PIPE)
    for _ in range(100):
        if applied_config.read_bytes() != previous_config or pending.poll() is not None:
            break
        time.sleep(0.05)
    staged = applied_config.read_bytes() != previous_config
    pending.terminate()
    pending.communicate(timeout=25)
    if not staged or pending.returncode != 130 or applied_config.read_bytes() != previous_config or (run_ / f"v{sn}.failover").exists():
        fail("an interrupted attempt must restore the previous config and release the switch lock")
    if engine("select", tn, "9") != ["error=invalid_value"] or engine("select", tn, "x") != ["error=invalid_value"]:
        fail("a server that is not in the subscription")
    out = engine("select", tn, "3")
    if out[-1] != "result=changed":
        fail(f"back to server 3: {out}")
    for f_ in ("ok.203.0.113.12", "ok.203.0.113.13"):
        (tmp / f_).unlink()
    (tmp / "sub").unlink()     # the address does not answer: the kept copy of the servers
    out = engine("failover", tn)
    # The program starts in the background (the fake writes its address once it runs): a
    # loaded machine needs a moment.
    for _ in range(50):
        if (tmp / "xray.addr").exists() and (tmp / "xray.addr").read_text().strip() == "203.0.113.13":
            break
        time.sleep(0.1)
    if out != ["info.failover=none", "result=unchanged"] or (tmp / "xray.addr").read_text().strip() != "203.0.113.13":
        fail(f"nothing answers: the server stays: {out} (runs {(tmp / 'xray.addr').read_text().strip()})")
    if not (run_ / f"v{sn}.failover.at").exists() or (run_ / f"v{sn}.failover").exists():
        fail("the pause is marked, the lock is gone")
    env["VWARD_VLESS_CONNECT_WAIT"] = "4"
    out = engine("kick", tn)
    if out != ["error=tunnel_no_handshake"]:
        fail(f"within the pause the guard's kick does not try all servers again: {out}")
    leak = (tmp / "engine.log").read_text() + "\n".join(out)
    if "secret-fo" in leak or UUID in leak:
        fail("the subscription's address or the id leaked")
    (run_ / f"v{sn}.failover.at").write_text("0\n")
    (tmp / "ok.203.0.113.12").write_text("")
    # Only the US server answers: another country, off by default (owner 13.11.2026) - no move.
    out = engine("kick", tn)
    if "info.server=2" in out or (etc / f"v{sn}.idx").read_text().strip() != "3":
        fail(f"RED: without «Переходить между странами» the kick stays in the country: {out}")
    if engine("countries", tn, "cross", "1")[-1] != "result=changed":
        fail("«Переходить между странами» switched on")
    (run_ / f"v{sn}.failover.at").write_text("0\n")
    out = engine("kick", tn)
    if out != ["info.server=2", "info.host=203.0.113.12:443", "result=changed"]:
        fail(f"the guard's kick moves to another server when a restart does not help: {out}")
    # Supervise: two restarts that did not help start a failover (in the background).
    (tmp / "ok.203.0.113.12").unlink()
    (run_ / f"v{sn}.fails").write_text("2\n")
    (run_ / f"v{sn}.miss").write_text("")
    (run_ / f"v{sn}.failover.at").write_text("0\n")
    (sysfs / f"opkgtun{tn[7:]}").mkdir(parents=True); (sysfs / f"opkgtun{tn[7:]}/flags").write_text("0x1091\n")
    env["VWARD_SYSFS_NET"] = str(sysfs)
    env["VWARD_VLESS_SELF"] = str(tmp / "self.sh")
    (tmp / "self.sh").write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/self.log"\n'); (tmp / "self.sh").chmod(0o755)
    if engine("supervise") != ["result=unchanged"] or (tmp / "self.log").exists() or (run_ / f"v{sn}.miss").exists():
        fail("without a verified WAN, even queued retries cannot change the server")
    env["VWARD_PROFILE_LIB"] = str(initial_profile)
    (tmp / "up.eth3").touch()
    (run_ / f"v{sn}.fails").write_text("2\n")
    (run_ / f"v{sn}.miss").write_text("")
    engine("supervise")
    for _ in range(50):
        if (tmp / "self.log").exists():
            break
        _t.sleep(0.1)
    if not (tmp / "self.log").exists() or (tmp / "self.log").read_text().split() != ["failover", tn] or (run_ / f"v{sn}.fails").exists():
        fail("verified WAN allows failover after two restarts that did not help")
    # The subscription ran out (Viva 2026-10-16): the provider sends «⌛ Subscription expired» and
    # «Contact support» at 0.0.0.0. The servers kept stay (the list never turns into notes), no
    # server is tried, the tunnel is not restarted, the owner is told once; renewed: all as before.
    # The device profile (the bell's vward_note), another tunnel for routes, the provider up.
    (tmp / "profile2.sh").write_text(f'. "{ROOT / "components/runtime/lib/vward-device-profile.sh"}"\n'
                                     "vward_profile_load() { VWARD_TUNNEL_INTERFACE=OpkgTun9; VWARD_WAN_DEVICE=eth3; }\n")
    (tmp / "up.eth3").write_text("")
    env["VWARD_PROFILE_LIB"] = str(tmp / "profile2.sh"); env["VWARD_ETC"] = str(tmp / "vetc")
    env["VWARD_CONSOLE_NOTES"] = str(tmp / "bell"); env["VWARD_TLS_BROKEN_FLAG"] = str(tmp / "tls.broken")
    real = [vl("203.0.113.11", DE + "%20DE-1"), vl("203.0.113.12", US + "%20US"), vl("203.0.113.13", DE + "%20DE-2")]
    stubs = [vl("0.0.0.0", "%E2%8C%9B%20Subscription%20expired"), vl("0.0.0.0", "Contact%20support")]
    (tmp / "sub").write_text(base64.b64encode("\n".join(stubs).encode()).decode())
    kept = (etc / f"v{sn}.links").read_text()
    def bell():
        return (tmp / "bell/notes.tsv").read_text() if (tmp / "bell/notes.tsv").exists() else ""
    out = engine("list", tn, "fresh")
    if (etc / f"v{sn}.links").read_text() != kept or sum(l.startswith("info.server.") for l in out) != 3 or "expired" in "\n".join(out):
        fail(f"an expired subscription: the servers kept stay, no notes among them: {out}")
    if not (run_ / f"v{sn}.expired").exists() or bell().count("Подписка VLESS истекла") != 1:
        fail("an expired subscription: noted and told once")
    addr = (tmp / "xray.addr").read_text()
    if engine("failover", tn) != ["info.failover=expired", "result=unchanged"] or (tmp / "xray.addr").read_text() != addr:
        fail("an expired subscription: no server is tried")
    engine("list", tn, "fresh")
    if bell().count("Подписка VLESS истекла") != 1:
        fail("an expired subscription: told once, not on every look")
    # The minute check: a silent tunnel is neither restarted nor moved while it lasts.
    (tmp / "self.log").write_text("")
    (run_ / f"v{sn}.fails").write_text("2\n"); (run_ / f"v{sn}.miss").write_text(""); (run_ / f"v{sn}.failover.at").write_text("0\n")
    pid_e = (run_ / f"v{sn}.pid").read_text()
    if engine("supervise") != ["result=unchanged"] or (tmp / "self.log").read_text() or (run_ / f"v{sn}.pid").read_text() != pid_e:
        fail("an expired subscription: the minute check restarts or moves the tunnel")
    # Real servers but the date past («subscription-userinfo»): expired too.
    (tmp / "sub").write_text(base64.b64encode("\n".join(real).encode()).decode())
    (tmp / "sub.hdr").write_text("HTTP/1.1 200 OK\r\nSubscription-Userinfo: upload=0; download=1; total=0; expire=1000\r\n\r\n")
    (run_ / f"v{sn}.expired").unlink()
    engine("list", tn, "fresh")
    if not (run_ / f"v{sn}.expired").exists():
        fail("a subscription whose date is past is not taken for expired")
    # Renewed: a date ahead, a note among the servers left out; the minute check looks again
    # after 30 minutes and everything is as before.
    (tmp / "sub.hdr").write_text(f"HTTP/1.1 200 OK\r\nsubscription-userinfo: upload=0; download=1; total=0; expire={int(time.time()) + 86400}\r\n\r\n")
    (tmp / "sub").write_text(base64.b64encode("\n".join(real + stubs[1:]).encode()).decode())
    old = time.time() - 3600
    os.utime(run_ / f"v{sn}.expired", (old, old))
    (tmp / "self.log").write_text("")
    (run_ / f"v{sn}.fails").write_text("2\n"); (run_ / f"v{sn}.miss").write_text(""); (run_ / f"v{sn}.failover.at").write_text("0\n")
    engine("supervise")
    if (run_ / f"v{sn}.expired").exists() or "Подписка VLESS снова действует" not in bell() or "0.0.0.0" in (etc / f"v{sn}.links").read_text():
        fail("renewed: the note goes, the owner is told, the kept servers have no notes")
    for _ in range(20):
        if (tmp / "self.log").read_text():
            break
        time.sleep(0.1)
    if (tmp / "self.log").read_text().split() != ["failover", tn]:
        fail("renewed: the silent tunnel is handled as before (a failover after two restarts)")
    # A tunnel added from an expired subscription: refused with the reason.
    (tmp / "sub").write_text(base64.b64encode("\n".join(stubs).encode()).decode())
    (tmp / "sub.hdr").unlink()
    if engine("servers", str(fo)) != ["error=subscription_expired"]:
        fail("servers of an expired subscription: the reason is said")
    del env["VWARD_PROFILE_LIB"], env["VWARD_CONSOLE_NOTES"], env["VWARD_TLS_BROKEN_FLAG"], env["VWARD_ETC"]
    del env["VWARD_VLESS_SELF"], env["VWARD_SYSFS_NET"]
    out = engine("remove", tn)
    if out != ["result=changed"] or srcf.exists() or (etc / f"v{sn}.links").exists() or (etc / f"v{sn}.idx").exists():
        fail(f"removal takes the subscription away too: {out}")
    engine("stop")

    # The archive: a wrong checksum is refused, nothing installed.
    shutil.rmtree(share)
    with zipfile.ZipFile(tmp / "x.zip", "w") as z:
        z.writestr("xray_softfloat", "#!/bin/sh\necho Xray\n")
    if engine("install") != ["error=checksum_mismatch"] or (share / "xray").exists():
        fail("an archive with another checksum must be refused")
    env["VWARD_VLESS_ARCH"] = "x86"
    if engine("install") != ["error=arch_unsupported"]:
        fail("an unknown processor")

# The Panel, the helper and the health check use it.
helper = (ROOT / "components/console/scripts/vward-console-config.sh").read_text()
for need in ("op_tunnel_vless()", '"$VLESS_ENGINE" servers', '"$VLESS_ENGINE" add', "VLESS_TUNNELS", '"$VLESS_ENGINE" list', '"$VLESS_ENGINE" select'):
    if need not in helper:
        fail(f"the helper lacks {need}")
js = (ROOT / "web/assets/vward-console.js").read_text()
for need in ("'#server=' + num", "vlessOf(", "name=\"vless-server\"", "function vlessServersPanel(", "op: 'server', name: name, server:", "data-vserver="):
    if need not in js:
        fail(f"the Panel lacks {need}")
if '"$BIN_DIR/vward-vless-engine.sh" supervise' not in (ROOT / "components/runtime/scripts/vward-cron-supervisor.sh").read_text():
    fail("a stopped Xray is not started again (the components agent)")
guard = (ROOT / "components/tunnel-guard/scripts/vward-tunnel-guard.sh").read_text()
if guard.count('engine_kick "$VWARD_TUNNEL_INTERFACE"') != 3 or 'vward_agent_ask "engine-${2:-restart}:$1"' not in guard:
    fail("the guard must start an engine tunnel's program afresh after it switched the interface on")
print("VLESS_ENGINE=PASS")
