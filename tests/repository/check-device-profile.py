#!/usr/bin/env python3
from pathlib import Path
import json
import os
import re
import subprocess
import tempfile

ROOT = Path(__file__).resolve().parents[2]
PROFILE = ROOT / "components/runtime/lib/vward-device-profile.sh"
runtime_files = [
    p
    for base in (ROOT / "components", ROOT / "web", ROOT / "config")
    for p in base.rglob("*")
    if p.is_file() and (p.suffix in (".sh", ".cgi", ".html", ".js", ".conf", ".example") or "init.d" in p.parts)
]
runtime = "\n".join(p.read_text(errors="ignore") for p in runtime_files)
for value in ("192.168.1.1", "192.168.1.0/24", '"eth3"', '"nwg1"', '"domain-list22"'):
    assert value not in runtime, f"device-specific runtime value remains: {value}"
for pattern in (r"KN-?1913", r"Wireguard\[?[0-9]", r"WifiMaster[0-9]", r"Bridge[0-9]", r"/sys/class/net/(nwg|wg)\*"):
    hits = [str(p.relative_to(ROOT)) for p in runtime_files if re.search(pattern, p.read_text(errors="ignore"))]
    assert not hits, f"model or interface-name hardcode {pattern!r} in {hits}"

profile = PROFILE.read_text()
for name in ("VWARD_LAN_ADDRESS", "VWARD_LAN_SUBNET", "VWARD_WAN_DEVICE", "VWARD_TUNNEL_DEVICE", "VWARD_CONSOLE_PORT", "VWARD_ADGUARD_ADDRESS", "VWARD_ADGUARD_PORT", "VWARD_LAN_INTERFACE"):
    assert name in profile
assert "WAN device is missing or ambiguous" in profile
assert "tunnel device is missing or ambiguous" in profile


def run(cmd, env):
    return subprocess.run(["sh", "-c", f'. "{PROFILE}"; {cmd}'], env=env, text=True, capture_output=True)


def write_exec(path, body):
    path.write_text(body)
    path.chmod(0o755)


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    config = tmp / "device.conf"
    config.write_text("""VWARD_LAN_ADDRESS=10.20.30.1
VWARD_LAN_SUBNET=10.20.30.0/24
VWARD_LAN_INTERFACE=Home
VWARD_DNS_SERVER=10.20.30.1
VWARD_WAN_DEVICE=wan0
VWARD_WAN_INTERFACE=Provider
VWARD_TUNNEL_DEVICE=wg7
VWARD_TUNNEL_INTERFACE=Wireguard7
VWARD_POLICY_GROUP=policy7
VWARD_CONSOLE_PORT=9088
VWARD_ADGUARD_ADDRESS=10.20.30.2
VWARD_ADGUARD_PORT=3080
""")
    config.chmod(0o600)
    env = os.environ | {"VWARD_DEVICE_CONFIG": str(config), "VWARD_DEVICE_MAP_CACHE": str(tmp / "unused.tsv"),
                        "VWARD_CURL_BIN": "/nonexistent/curl"}
    result = run('vward_profile_load; printf "%s|%s|%s|%s|%s" "$VWARD_LAN_ADDRESS" "$VWARD_TUNNEL_DEVICE" "$VWARD_CONSOLE_PORT" "$VWARD_ADGUARD_ADDRESS" "$VWARD_ADGUARD_PORT"', env)
    assert result.returncode == 0, result.stderr
    assert result.stdout == "10.20.30.1|wg7|9088|10.20.30.2|3080"

    # AdGuard Home's own config gives the port (and address) when device.conf does not.
    agh = tmp / "AdGuardHome.yaml"
    base = "\n".join(l for l in config.read_text().splitlines() if not l.startswith("VWARD_ADGUARD_")) + "\n"
    config.write_text(base)
    probe = 'vward_profile_load; printf "%s|%s" "$VWARD_ADGUARD_ADDRESS" "$VWARD_ADGUARD_PORT"'
    for yaml, want in (
        ("http:\n  pprof:\n    port: 6060\n  address: 10.20.30.1:3001\n  session_ttl: 720h\nusers:\n  - name: admin\n", "10.20.30.1|3001"),
        ("bind_host: 0.0.0.0\nbind_port: 8083\n", "10.20.30.1|8083"),
        ("dns:\n  port: 53\n", "10.20.30.1|3000"),
    ):
        agh.write_text(yaml)
        result = run(probe, env | {"VWARD_ADGUARD_CONFIG": str(agh)})
        assert result.returncode == 0 and result.stdout == want, (yaml, result.stdout, result.stderr)
    config.write_text(base + "VWARD_ADGUARD_PORT=3080\n")
    agh.write_text("http:\n  address: 10.20.30.1:3001\n")
    result = run(probe, env | {"VWARD_ADGUARD_CONFIG": str(agh)})
    assert result.stdout == "10.20.30.1|3080", "device.conf must win over AdGuard's config"

# Simulated Keenetic with deliberately unusual names: nothing may depend on
# Wireguard0/1, Bridge0, WifiMaster0/1 or a particular router model.
INTERFACES = {
    "GigabitEthernet0/Vlan4": {"type": "Vlan", "security-level": "public"},
    "Bridge2": {"type": "Bridge", "security-level": "private"},
    "Bridge5": {"type": "Bridge", "security-level": "protected"},
    "Wireguard3": {"type": "Wireguard", "security-level": "public"},
    "Wireguard8": {"type": "Wireguard", "security-level": "public"},
    "WifiMaster0/AccessPoint2": {"type": "AccessPoint"},
    # Switch ports report their parent's kernel name, as on a real KN-1913.
    "0": {"type": "Port"},
    "4": {"type": "Port"},
}
SYSTEM_NAMES = {"GigabitEthernet0/Vlan4": "eth2.4", "Bridge2": "br2", "Bridge5": "br5",
                "Wireguard3": "nwg3", "Wireguard8": "nwg8", "WifiMaster0/AccessPoint2": "ra2",
                "0": "eth2.4", "4": "br2"}


def keenetic(tmp, running_config, wan_routes=("default via 100.64.0.1 dev eth2.4",)):
    tools = tmp / "tools"
    tools.mkdir()
    (tmp / "interface.json").write_text(json.dumps(INTERFACES))
    names = "\n".join(f'    *"name={k}") printf \'"%s"\' "{v}" ;;' for k, v in SYSTEM_NAMES.items())
    write_exec(tools / "curl", f"""#!/bin/sh
for URL do :; done
case "$URL" in
    */show/interface) cat "{tmp}/interface.json" ;;
    */show/interface/system-name*)
        case "$URL" in
{names}
            *) exit 22 ;;
        esac ;;
    *) exit 22 ;;
esac
""")
    (tmp / "running-config").write_text(running_config)
    write_exec(tools / "ndmc", f'#!/bin/sh\n[ "$2" = "show running-config" ] && cat "{tmp}/running-config"\n')
    (tmp / "routes").write_text("\n".join(wan_routes) + "\n")
    write_exec(tools / "ip", f"""#!/bin/sh
case "$*" in
    "-4 route show default") cat "{tmp}/routes" ;;
    "-o -4 addr show scope global"|"-o -4 addr show")
        printf '%s\\n' \\
            '3: eth2.4    inet 100.64.0.10/24 brd 100.64.0.255 scope global eth2.4' \\
            '5: br2    inet 10.77.0.1/24 brd 10.77.0.255 scope global br2' \\
            '6: br5    inet 10.88.0.1/24 brd 10.88.0.255 scope global br5' \\
            '9: nwg3    inet 172.16.3.2/32 scope global nwg3' \\
            '10: nwg8    inet 172.16.8.2/32 scope global nwg8' ;;
    "-4 route show dev br2 scope link") echo '10.77.0.0/24 proto kernel scope link src 10.77.0.1' ;;
    *) exit 0 ;;
esac
""")
    sysfs = tmp / "sys"
    for dev in ("eth2.4", "br2", "br5", "nwg3", "nwg8"):
        (sysfs / dev).mkdir(parents=True)
        (sysfs / dev / "uevent").write_text("DEVTYPE=wireguard\n" if dev.startswith("nwg") else "")
    return os.environ | {
        "PATH": f"{tools}{os.pathsep}{os.environ['PATH']}",
        "VWARD_DEVICE_CONFIG": str(tmp / "absent.conf"),
        "VWARD_DEVICE_MAP_CACHE": str(tmp / "device-map.tsv"),
        "VWARD_SYSFS_NET": str(sysfs),
        "VWARD_CURL_BIN": str(tools / "curl"),
        # The configuration copy the agents share, this router's own (not the machine's /tmp).
        "VWARD_KCACHE": str(tmp / "kcache"),
    }


SHOW = 'vward_profile_load && printf "%s|" "$VWARD_WAN_DEVICE" "$VWARD_WAN_INTERFACE" "$VWARD_LAN_DEVICE" "$VWARD_LAN_INTERFACE" "$VWARD_LAN_ADDRESS" "$VWARD_LAN_SUBNET" "$VWARD_TUNNEL_INTERFACE" "$VWARD_TUNNEL_DEVICE" "$VWARD_POLICY_GROUP"'

with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), """dns-proxy
    route object-group AdaptiveAuto Wireguard8 auto
    route object-group streaming Wireguard8 auto
!
ip route 203.0.113.0 255.255.255.0 nwg8 auto
""")
    result = run(SHOW, env)
    assert result.returncode == 0, result.stderr
    assert result.stdout == "eth2.4|GigabitEthernet0/Vlan4|br2|Bridge2|10.77.0.1|10.77.0.0/24|Wireguard8|nwg8|streaming|", result.stdout
    assert (Path(tmp) / "device-map.tsv").is_file(), "discovery map must be cached"
    (Path(tmp) / "interface.json").write_text("{}")
    result = run(SHOW, env)
    assert result.returncode == 0 and "Wireguard8|nwg8" in result.stdout, "fresh cache must be reused"

# Keenetic writes a route to one address without its mask: the tunnel is still the one in use.
with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\nip route 203.0.113.9 Wireguard3 auto\n")
    result = run(SHOW, env)
    assert result.returncode == 0 and "|Wireguard3|nwg3|" in result.stdout, (result.stdout, result.stderr)

with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\n")
    result = run(SHOW, env)
    assert result.returncode != 0, "several unreferenced tunnels must fail closed"
    assert "Wireguard3(nwg3)" in result.stderr and "Wireguard8(nwg8)" in result.stderr, result.stderr

with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\n")
    (Path(tmp) / "absent.conf").write_text("VWARD_TUNNEL_INTERFACE=Wireguard3\n")
    (Path(tmp) / "absent.conf").chmod(0o600)
    result = run(SHOW, env)
    assert result.returncode == 0, result.stderr
    assert "|Wireguard3|nwg3|" in result.stdout, result.stdout

# The chosen tunnel is a VWARD engine's whose settings went with the USB stick: Keenetic has no
# adapter for it, the profile still loads (Viva 2026-10-18), so the Panel can switch away from it.
with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\n")
    (Path(tmp) / "absent.conf").write_text("VWARD_TUNNEL_INTERFACE=OpkgTun2\n")
    (Path(tmp) / "absent.conf").chmod(0o600)
    result = run(SHOW, env)
    assert result.returncode == 0, result.stderr
    assert "|OpkgTun2|opkgtun2|" in result.stdout, result.stdout

with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\n", wan_routes=("default via 1.1.1.1 dev wan0", "default via 2.2.2.2 dev wan1"))
    result = run("vward_discover_wan_device", env)
    assert result.returncode == 0 and result.stdout == "", "ambiguous WAN discovery must fail closed"
    result = run(SHOW, env)
    assert result.returncode != 0, "profile errors must fail the whole load"

with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\n")
    result = run("vward_discover_lan_interface", env)
    assert result.returncode == 0 and result.stdout.strip() == "Bridge2", result.stdout + result.stderr

# Other routers: a VPN set as the router's default connection, two providers,
# a VPN that is not WireGuard, a provider reached over L2TP.
with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "route object-group streaming Wireguard8 auto\n!\n",
                   wan_routes=("default dev nwg3 scope link metric 0", "default via 100.64.0.1 dev eth2.4 metric 10"))
    result = run(SHOW, env)
    assert result.returncode == 0 and result.stdout.startswith("eth2.4|GigabitEthernet0/Vlan4|"), \
        "a VPN as the default connection must not become the WAN: " + result.stdout + result.stderr
with tempfile.TemporaryDirectory() as tmp:
    env = keenetic(Path(tmp), "!\n", wan_routes=("default via 1.1.1.1 dev wan1 metric 100", "default via 2.2.2.2 dev wan0 metric 5"))
    result = run("vward_discover_wan_device", env)
    assert result.stdout.strip() == "wan0", "with two providers the main one (lowest metric) is the WAN: " + result.stdout
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    env = keenetic(tmp, "route object-group streaming OpenVPN0 auto\n!\n")
    ifs = {k: v for k, v in INTERFACES.items() if v.get("type") != "Wireguard"}
    ifs["OpenVPN0"] = {"type": "OpenVPN", "security-level": "public"}
    (tmp / "interface.json").write_text(json.dumps(ifs))
    curl = tmp / "tools" / "curl"
    curl.write_text(curl.read_text().replace('*"name=Bridge2")', '*"name=OpenVPN0") printf \'"%s"\' "ovpn_br0" ;;\n    *"name=Bridge2")'))
    (tmp / "sys" / "ovpn_br0").mkdir()
    (tmp / "sys" / "ovpn_br0" / "tun_flags").write_text("0x1002\n")
    for d in ("nwg3", "nwg8"):
        (tmp / "sys" / d / "uevent").write_text("")
    result = run(SHOW, env)
    assert result.returncode == 0 and "|OpenVPN0|ovpn_br0|streaming|" in result.stdout, \
        "an OpenVPN tunnel must serve the routes: " + result.stdout + result.stderr
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    env = keenetic(tmp, "!\n", wan_routes=("default dev ppp0 scope link",))
    ifs = dict(INTERFACES)
    del ifs["Wireguard3"]
    ifs["L2TP0"] = {"type": "L2TP", "security-level": "public"}
    (tmp / "interface.json").write_text(json.dumps(ifs))
    curl = tmp / "tools" / "curl"
    curl.write_text(curl.read_text().replace('*"name=Bridge2")', '*"name=L2TP0") printf \'"%s"\' "ppp0" ;;\n    *"name=Bridge2")'))
    result = run(SHOW, env)
    assert result.returncode == 0 and result.stdout.startswith("ppp0|L2TP0|") and "|Wireguard8|nwg8|" in result.stdout, \
        "the provider's L2TP is the WAN, never the VPN: " + result.stdout + result.stderr

# Running configuration: RCI first (no session lines in the router's log), ndmc
# only when RCI does not answer or answers something else.
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    env = keenetic(tmp, "from-ndmc\n")
    ndmc = tmp / "tools" / "ndmc"
    write_exec(ndmc, f'#!/bin/sh\necho x >> "{tmp}/ndmc.ran"\n[ "$2" = "show running-config" ] && cat "{tmp}/running-config"\n')
    curl = tmp / "tools" / "curl"
    for reply, want, via_ndmc in (
        ('{"message":["system","    hostname R1","!"]}', "system\n    hostname R1\n!\n", False),
        ('{"message":[]}', "from-ndmc\n", True),
        ('{"status":[{"status":"error"}]}', "from-ndmc\n", True),
        ('{"message":["cut', "from-ndmc\n", True),
        (None, "from-ndmc\n", True),
    ):
        (tmp / "ndmc.ran").unlink(missing_ok=True)
        body = f"printf '%s' '{reply}'" if reply is not None else "exit 7"
        write_exec(curl, f'#!/bin/sh\nfor URL do :; done\ncase "$URL" in */show/running-config) {body} ;; *) exit 22 ;; esac\n')
        result = run("vward_running_config", env)
        assert result.returncode == 0 and result.stdout == want, (reply, result.stdout)
        assert (tmp / "ndmc.ran").exists() == via_ndmc, (reply, "ndmc use")

# Interface state: RCI first, ndmc only when RCI does not answer.
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    env = keenetic(tmp, "!\n")
    ndmc = tmp / "tools" / "ndmc"
    write_exec(ndmc, f'#!/bin/sh\necho x >> "{tmp}/ndmc.ran"\nprintf "%s\\n" "  state: up" "   link: pending" "  peer:" "   online: no" "   last-handshake: 42"\n')
    curl = tmp / "tools" / "curl"
    wg = ('{"id":"Wireguard0","state":"up","link":"up","connected":"yes","wireguard":{"peer":'
          '[{"public-key":"k","online":true,"last-handshake":7}]}}')
    for reply, want, via_ndmc in (
        (wg, "up\nup\nyes\n7\n", False),
        ('{"id":"Wireguard0","state":"down","link":"down"}', "down\ndown\n", False),
        # Switched off in Keenetic while the program keeps its adapter up (an OpkgTun of Xray).
        ('{"id":"Wireguard0","state":"up","link":"down","summary":{"layer":{"conf":"disabled","link":"disabled"}}}', "down\ndown\n", False),
        ('{"status":[{"status":"error"}]}', "up\npending\nno\n42\n", True),
        (None, "up\npending\nno\n42\n", True),
    ):
        (tmp / "ndmc.ran").unlink(missing_ok=True)
        body = f"printf '%s' '{reply}'" if reply is not None else "exit 7"
        write_exec(curl, f'#!/bin/sh\nfor URL do :; done\ncase "$URL" in */show/interface?name=Wireguard0) {body} ;; *) exit 22 ;; esac\n')
        result = run("vward_interface_state Wireguard0", env)
        assert result.returncode == 0 and result.stdout == want, (reply, result.stdout, result.stderr)
        assert (tmp / "ndmc.ran").exists() == via_ndmc, (reply, "ndmc use")
    write_exec(ndmc, '#!/bin/sh\nprintf "%s\\n" "  state: up" "   link: down" "  summary:" "    layer:" "     conf: disabled"\n')
    write_exec(curl, "#!/bin/sh\nexit 7\n")
    result = run("vward_interface_state Wireguard0", env)
    assert result.stdout.splitlines()[:2] == ["down", "down"], ("ndmc: switched off in Keenetic", result.stdout)
    assert run("vward_interface_state 'bad name'", env).returncode != 0, "invalid names must be refused"

# Keenetic did not answer in time (28) or at all (7): noted for «Стабильность»; an error
# answer (22) is an answer. The note stays small.
with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    note = tmp / "rci.log"
    env = {"PATH": os.environ["PATH"], "VWARD_CURL_BIN": str(tmp / "curl"), "VWARD_RCI_WGET": "none", "VWARD_RCI_FAIL_LOG": str(note)}
    for code in (28, 7, 22):
        write_exec(tmp / "curl", f"#!/bin/sh\nexit {code}\n")
        assert run("vward_rci_get show/version 1", env).returncode == 1
    got = [l.split("\t")[1] for l in note.read_text().splitlines()]
    assert got == ["28", "7"], got
    write_exec(tmp / "curl", "#!/bin/sh\nexit 28\n")
    run("i=0; while [ $i -lt 400 ]; do vward_rci_get x 1; i=$((i+1)); done", env)
    assert note.stat().st_size < 4200 and len(note.read_text().splitlines()) >= 100, note.stat().st_size

print("DEVICE_PROFILE=PASS")

# The local maintenance panel needs a proven LAN bind, not a working VPN.
# Run its real configuration generator; only the lighttpd syntax checker is
# a fake. The normal worker profile must still reject a missing tunnel.
with tempfile.TemporaryDirectory() as d:
    t = Path(d)
    env = keenetic(t, "interface Bridge2\n!\n") | {"VWARD_DEVICE_CONFIG_OWNER_UID":str(os.getuid())}
    ifs = {k:v for k,v in INTERFACES.items() if v.get("type") != "Wireguard"}
    (t / "interface.json").write_text(json.dumps(ifs))
    init = (ROOT / "components/runtime/init.d/S93vward-console").read_text()
    prep = init[init.index("prepare_config()"):init.index('\ncase "$1" in\n\nstart)')]
    (t/"checker").write_text('#!/bin/sh\n[ "$1" = -tt ] && [ -f "$3" ]\n')
    (t/"checker").chmod(0o755)
    template = t/"template"
    template.write_text('server.bind = "@VWARD_CONSOLE_BIND@"\nserver.port = @VWARD_CONSOLE_PORT@\n')
    env |= {"VWARD_PROFILE_LIB": str(PROFILE), "LIGHTTPD": str(t/"checker"), "CONF":str(t/"out"), "TEMPLATE":str(template)}
    def render():
        return subprocess.run(['sh','-c',prep+'\nprepare_config'],env=env,capture_output=True,text=True,timeout=25)
    assert run('vward_profile_load',env).returncode != 0, "ordinary VPN writers must stay closed"
    r=render()
    assert r.returncode==0 and (t/"out").read_text()=='server.bind = "10.77.0.1"\nserver.port = 8088\n', (r.stdout,r.stderr)
    cfg=t/"absent.conf"
    for extra in ("VWARD_CONSOLE_PORT=99999", "VWARD_LAN_ADDRESS=0.0.0.0", "VWARD_LAN_ADDRESS=10.77.0.99",
                  "VWARD_LAN_INTERFACE=Bridge5", "VWARD_LAN_ADDRESS=100.64.0.10\nVWARD_LAN_DEVICE=eth2.4\nVWARD_LAN_INTERFACE=GigabitEthernet0/Vlan4"):
        cfg.write_text(extra+"\n"); cfg.chmod(0o600)
        assert render().returncode != 0, extra
    cfg.write_text("VWARD_CONSOLE_PORT=8088\n"); cfg.chmod(0o644)
    assert render().returncode != 0, "unsafe config permissions"
    cfg.unlink()
    # Do not publish a cached local bind after the live interface becomes public.
    ifs["Bridge2"] = ifs["Bridge2"] | {"security-level":"public"}
    (t/"interface.json").write_text(json.dumps(ifs))
    assert render().returncode != 0, "changed native security level"
print("NO_VPN_LOCAL_PANEL_BIND=PASS")

# Setup-only acceptance: stock install command orchestration on a model,
# with signed package acquisition and local service processes substituted.
# No test here observes hardware DNS or actual provider packets.
with tempfile.TemporaryDirectory() as td:
    import shutil
    t=Path(td)
    frame="! $$$ Model: Fixture\nsystem\n!\ninterface Bridge2\n!\ninterface GigabitEthernet0/Vlan4\n!\n"
    env=keenetic(t,frame)|{"VWARD_DEVICE_CONFIG_OWNER_UID":str(os.getuid())}
    full_ip=(t/"tools/ip").read_text()
    ifs={k:v for k,v in INTERFACES.items() if v.get("type")!="Wireguard"}
    (t/"interface.json").write_text(json.dumps(ifs))
    for n in ("nwg3","nwg8"):
        shutil.rmtree(t/"sys"/n)
    write_exec(t/"tools/ip", """#!/bin/sh
case "$*" in
    "-4 route show default") cat "$FIXTURE/routes" ;;
    "-6 route show default") echo 'default via fe80::1 dev eth2.4' ;;
    "-o -4 addr show scope global"|"-o -4 addr show")
        printf '%s\n' '3: eth2.4 inet 100.64.0.10/24 scope global eth2.4' '5: br2 inet 10.77.0.1/24 scope global br2' ;;
    "-4 route show dev br2 scope link") echo '10.77.0.0/24 proto kernel scope link src 10.77.0.1' ;;
    *) echo "unexpected ip request" >&2; exit 64 ;;
esac
""")
    (t/"startup").write_text(frame)
    write_exec(t/"tools/ndmc",f"""#!/bin/sh
echo "$2" >> "{t}/native.log"
case "$2" in
 "show running-config") cat "{t}/running-config" ;;
 "more flash:startup-config") cat "{t}/startup" ;;
 *) exit 91 ;;
esac
""")
    curl=t/"tools/curl"
    write_exec(curl,curl.read_text().replace("    *) exit 22 ;;\nesac", """    */VERSION) echo fixture ;;
    */api.cgi?action=ping) echo '{"ok":true,"service":"vward-console"}' ;;
    *) exit 22 ;;
esac"""))
    env|={"FIXTURE":str(t),"VWARD_NDMC":str(t/"tools/ndmc"),"PROFILE_SOURCE":str(PROFILE)}
    cfg=t/"absent.conf"
    cfg.write_text("VWARD_SETUP_WAITING_VPN=1\n");cfg.chmod(0o600)
    def setup():
        (t/"device-map.tsv").unlink(missing_ok=True)
        return run("vward_setup_values",env)
    r=setup()
    assert r.returncode==0 and r.stdout=="10.77.0.1 8088 GigabitEthernet0/Vlan4 eth2.4\n",(r.stdout,r.stderr)
    assert run("vward_profile_load",env).returncode!=0
    assert run("vward_setup_native_clear",env).returncode==0
    for extra in ("VWARD_TUNNEL_INTERFACE=Wireguard3","VWARD_POLICY_GROUP=SomeProtected"):
        cfg.write_text("VWARD_SETUP_WAITING_VPN=1\n"+extra+"\n")
        assert setup().returncode!=0,extra
    cfg.write_text("VWARD_SETUP_WAITING_VPN=1\n")
    for record in ({"type":"Wireguard","state":"down"},{"type":"UnknownFuture"},{"type":None}):
        (t/"interface.json").write_text(json.dumps(ifs|{"Hidden":record}))
        assert setup().returncode!=0,record
    (t/"interface.json").write_text(json.dumps(ifs))
    for dep in ("    route object-group Protected Missing auto reject","ip route 203.0.113.1 Missing auto",
                "ipv6 route 2001:db8::/32 Missing auto","object-group fqdn Protected","interface OpkgTun8","interface MyMissing"):
        (t/"running-config").write_text(frame+dep+"\n!\n");(t/"startup").write_text(frame+dep+"\n!\n")
        assert run("vward_setup_native_clear",env).returncode!=0,dep
    (t/"running-config").write_text(frame);(t/"startup").write_text(frame+"interface Unknown\n!\n")
    assert run("vward_setup_native_clear",env).returncode!=0,"running/startup disagreement"
    (t/"startup").write_text(frame)
    cfg.unlink()
    src=(ROOT/"install.sh").read_text()
    network=src[src.index("network() {"):src.index("\n# ---------- changes ----------")]
    prologue=r"""
WORK=$1/etc-work ETC=$1/root/opt/etc/vward RCI=http://127.0.0.1:79/rci BASE_URL=fixture
SHARE=$1/root/opt/share/vward LOG=$1/log ADAPTIVE_GROUP=AdaptiveAuto CRON_MARK='# TEST_VWARD'
UPDATER_ROOT=$SHARE/updater UPDATER_STATE=$1/root/opt/var/lib/vward/updater CRONTAB_DIR=$1/root/opt/cron INSTALL_STATE=$ETC/install.state
MODE=install LAN_CHOICE= ASSUME_YES=1 LOG_OK= TUNNEL= TUNNEL_DEV= LOST= DEAD_TUNNELS=
MADE_ADAPTIVE_GROUP=0 MADE_ADAPTIVE_ROUTE=0 VPNLESS=0
mkdir -p "$WORK" "$SHARE"
step() { :; }; ok() { echo "$*"; }; warn() { echo "$*"; }; skip() { echo "skip:$*"; }
line() { echo "$*"; }; pass() { echo "$*"; }
fail() { echo "$*" >&2; exit 71; }
fetch() { : > "$2"; }; repo_get() { cp "$PROFILE_SOURCE" "$2"; }
rci_json() { "$VWARD_CURL_BIN" "$RCI/$1"; }
dead_routes() { :; }
preflight() { :; }; packages() { :; }; missing_packages() { :; }; agh_present() { return 1; }
crontab_cmd() { cp "$1" "$FIXTURE/cron"; }
configure_adaptive() { echo unsafe >> "$FIXTURE/writes"; return 1; }
pidof() { [ "$1" = crond ]; }
install_engine() {
    unset VWARD_DEVICE_CONFIG VWARD_DEVICE_MAP_CACHE
    mkdir -p "$ETC" "$FIXTURE/root/opt/etc/init.d"
    cp "$WORK/device.conf" "$ETC/device.conf"; chmod 0600 "$ETC/device.conf"
    CRON_BACKUP=$WORK/crontab.before
    echo '17 * * * * /opt/bin/foreign-keep.sh' > "$CRON_BACKUP"
    cp "$CRON_SOURCE" "$WORK/root.crontab"
    for s in S90crond S91vward-route-engine S92vward-runtime S93vward-console; do
        printf '#!/bin/sh\necho %s >> "%s/init.log"\n' "$s" "$FIXTURE" > "$FIXTURE/root/opt/etc/init.d/$s"
        chmod +x "$FIXTURE/root/opt/etc/init.d/$s"
    done
}
"""
    configure=src[src.index("configure() {"):src.index("start_all() {")]+src[src.index("start_all() {"):src.index("remove_program() {")].replace("/opt/","$FIXTURE/root/opt/")
    command=src[src.index("cmd_install() {"):src.index("cmd_uninstall() {")].replace("mkdir -p /opt/var/log/vward",'mkdir -p "$FIXTURE/root/opt/var/log/vward"')
    result=subprocess.run(["sh","-c",prologue+network+configure+command+"\ncmd_install","stand",str(t)],
                          env=env|{"CRON_SOURCE":str(ROOT/"config/cron/root.crontab")},text=True,capture_output=True,timeout=40)
    assert result.returncode==0,(result.stdout,result.stderr)
    assert (t/"root/opt/etc/vward/device.conf").read_text()=="VWARD_SETUP_WAITING_VPN=1\n"
    assert (t/"init.log").read_text().splitlines()==["S90crond","S92vward-runtime","S93vward-console"]
    assert not (t/"writes").exists()
    jobs=(t/"cron").read_text()
    assert jobs.count("/opt/bin/foreign-keep.sh")==1 and "/opt/bin/vward-route-reconciler.sh" in jobs and "TEST_VWARD" in jobs,jobs
    assert (t/"running-config").read_text()==frame and (t/"startup").read_text()==frame
    assert all(l.startswith("show ") or l=="more flash:startup-config" for l in (t/"native.log").read_text().splitlines())
    print("NO_VPN_SETUP_INSTALL_MODEL=PASS (native writes=0, route engine not started; signed acquisition and processes simulated)")

    health=(ROOT/"components/update-engine/vward-update-health.sh").read_text()
    hstart=health.index('    if [ "$profile" = console ] || [ "$profile" = full ]; then')
    hend=health.index("\nfi\n\nvu_log INFO",hstart)
    hbody=health[hstart:hend].replace("/opt/var/run/vward-console-lighttpd.pid","$FIXTURE/panel.pid").replace("/opt/bin/curl","$FIXTURE/tools/curl").replace("/opt/bin/jq",shutil.which("jq"))
    (t/"panel.pid").write_text(str(os.getpid()))
    envh=env|{"VWARD_PROFILE_LIB":str(PROFILE),"VWARD_DEVICE_CONFIG":str(t/"root/opt/etc/vward/device.conf"),
              "VU_CONSOLE_PING_TRIES":"1","VU_CONSOLE_PING_PAUSE":"0"}
    hp="profile=full; VU_HEALTH_ERROR=72; vu_die() { echo \"$2\" >&2; exit \"$1\"; }; vu_log() { echo \"$*\"; }\n"
    def healthcheck():
        return subprocess.run(["sh","-c",hp+hbody],env=envh,text=True,capture_output=True,timeout=30)
    r=healthcheck();assert r.returncode==0 and "Fresh setup" in r.stdout,(r.stdout,r.stderr)
    (t/"startup").write_text(frame+"route object-group Protected Missing auto reject\n!\n")
    r=healthcheck();assert r.returncode==72 and "unverified" in r.stderr,(r.stdout,r.stderr)
    (t/"startup").write_text(frame)
    # First tunnel can reappear through the ordinary native router setup, after
    # which the old strict profile is available again (no imaginary dummy VPN).
    (t/"interface.json").write_text(json.dumps(ifs|{"Wireguard3":INTERFACES["Wireguard3"]}))
    (t/"sys/nwg3").mkdir();(t/"sys/nwg3/uevent").write_text("DEVTYPE=wireguard\n");write_exec(t/"tools/ip",full_ip)
    (t/"device-map.tsv").unlink(missing_ok=True)
    (t/"running-config").write_text(frame+"interface Wireguard3\n!\n")
    result=run(SHOW,envh)
    assert result.returncode==0 and "|Wireguard3|nwg3|" in result.stdout,(result.stdout,result.stderr)
    print("NO_VPN_SETUP_HEALTH_MODEL=PASS (limited panel health); NATIVE_REAPPEARANCE=PASS")
