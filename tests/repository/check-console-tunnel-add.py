#!/usr/bin/env python3
"""Adding a tunnel from a .conf, and switching a tunnel off: the Panel's writer on a fake router."""

import os
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"

PRIV = "A" * 42 + "A="
PUB = "B" * 42 + "A="
CONF = f"""[Interface]
PrivateKey = {PRIV}
Address = 10.8.16.6/32
MTU = 1280

[Peer]
PublicKey = {PUB}
AllowedIPs = 0.0.0.0/0
Endpoint = vpn.example.net:51820
PersistentKeepalive = 25
"""

# A stateful fake Keenetic CLI: «interface X» opens a block, its settings land in it, «no interface X»
# removes it.  Flags: .noaddr - the address command is refused; .noasc - «wireguard asc» is refused; .down-refused - «interface X down» fails.
FAKE_NDMC = r"""#!/bin/sh
CFG="@CFG@"
[ "$1" = -c ] || exit 2
cmd=$2
echo "$cmd" >> "$CFG.log"
case "$cmd" in
  "show running-config") cat "$CFG"; exit 0 ;;
  "system configuration save") echo saved; exit 0 ;;
esac
set -- $cmd
if [ "$1" = no ] && [ "$2" = interface ] && [ $# -eq 3 ]; then
  awk -v n="interface $3" '$0 == n {skip = 1; next} skip && /^!/ {skip = 0; next} !skip' "$CFG" > "$CFG.new"; mv "$CFG.new" "$CFG"; echo ok; exit 0
fi
[ "$1" = interface ] || { echo ok; exit 0; }
if [ $# -eq 2 ]; then printf 'interface %s\n!\n' "$2" >> "$CFG"; echo ok; exit 0; fi
if [ "$3" = ip ] && [ "$4" = address ] && [ -e "$CFG.noaddr" ]; then echo "Network::Interface::Base: error[1]: address conflicts"; exit 0; fi
if [ "$3" = wireguard ] && [ "$4" = asc ] && [ -e "$CFG.noasc" ]; then echo "Command::Base: error[1]: argument parse error"; exit 0; fi
if [ "$3" = down ] && [ -e "$CFG.down-refused" ]; then echo "Network::Interface::Base: error[1]: refused"; exit 0; fi
i=$2; shift 2
awk -v n="interface $i" -v l="    $*" '{print} $0 == n {print l}' "$CFG" > "$CFG.new"; mv "$CFG.new" "$CFG"
echo ok
"""

RUNNING = f"""interface Wireguard0
    ip address 10.8.16.6 255.255.255.255
    wireguard peer {PUB}
!
interface Wireguard1
    ip address 10.9.0.2 255.255.255.255
!
"""


def fail(message: str) -> None:
    raise SystemExit(f"FAIL: {message}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    tools = tmp / "tools"; tools.mkdir()
    cfg = tmp / "running.cfg"; cfg.write_text(RUNNING)
    (tools / "ndmc").write_text(FAKE_NDMC.replace("@CFG@", str(cfg))); (tools / "ndmc").chmod(0o755)
    (tmp / "interface.json").write_text('{"Wireguard0":{"type":"Wireguard","security-level":"public"},"Wireguard1":{"type":"Wireguard","security-level":"public"}}')
    curl = tools / "curl"
    curl.write_text(f"""#!/bin/sh
for URL do :; done
case "$URL" in
  */show/interface) cat "{tmp}/interface.json" ;;
  */show/interface?name=*) if [ -e "{tmp}/nohs" ]; then echo '{{"id":"x","state":"up","link":"up","wireguard":{{"peer":[{{"online":false}}]}}}}'; else echo '{{"id":"x","state":"up","link":"up","wireguard":{{"peer":[{{"online":true,"last-handshake":3}}]}}}}'; fi ;;
  */show/interface/system-name?name=Wireguard1) echo '"nwg1"' ;;
  */show/interface/system-name?name=Wireguard2) echo '"nwg2"' ;;
  */show/interface/system-name?name=*) echo '"nwg0"' ;;
  */rci/) cat >/dev/null; echo '[{{"parse":{{"status":[{{"status":"message"}}]}}}}]' ;;
  *) exit 22 ;;
esac
""")
    curl.chmod(0o755)
    devconf = tmp / "device.conf"
    devconf.write_text("VWARD_LAN_ADDRESS=10.77.0.1\nVWARD_LAN_SUBNET=10.77.0.0/24\nVWARD_LAN_DEVICE=br2\nVWARD_LAN_INTERFACE=Bridge2\n"
                       "VWARD_WAN_DEVICE=eth2.4\nVWARD_WAN_INTERFACE=ISP\nVWARD_TUNNEL_INTERFACE=Wireguard1\nVWARD_POLICY_GROUP=streaming\n")
    devconf.chmod(0o600)
    engine = tools / "engine"
    engine.write_text(f'#!/bin/sh\necho "$*" >> "{tmp}/engine.log"\necho info.name=OpkgTun0\necho result=changed\n'); engine.chmod(0o755)
    vless = tools / "vless"
    vless.write_text(f'#!/bin/sh\necho "vless $*" >> "{tmp}/engine.log"\necho result=changed\n'); vless.chmod(0o755)
    (tmp / "etc/awg").mkdir(parents=True)
    env = os.environ | {
        "VWARD_NDMC": str(tools / "ndmc"), "VWARD_CURL_BIN": str(curl), "VWARD_DEVICE_CONFIG": str(devconf),
        "VWARD_DEVICE_MAP_CACHE": str(tmp / "map.tsv"), "VWARD_SYSFS_NET": str(tmp / "sys"),
        "VWARD_PROFILE_LIB": str(ROOT / "components/runtime/lib/vward-device-profile.sh"),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
        "VWARD_ROUTE_CHANGE_LOCK": str(tmp / "change.lock"), "VWARD_ROUTE_STATE": str(tmp / "route"),
        "VWARD_CONSOLE_ETC": str(tmp / "etc"), "VWARD_CONSOLE_BACKUP_DIR": str(tmp / "backup"),
        "VWARD_CONSOLE_AUDIT_LOG": str(tmp / "audit.log"), "VWARD_CONSOLE_CACHE_DIR": str(tmp / "cache"),
        "VWARD_TUNNEL_HANDSHAKE_WAIT": "0", "VWARD_AWG_ETC": str(tmp / "etc/awg"),
        "VWARD_AWG_ENGINE_BIN": str(engine), "VWARD_VLESS_ENGINE_BIN": str(vless), "VWARD_VLESS_ETC": str(tmp / "etc/vless"),
    }

    def run(*args):
        r = subprocess.run(["sh", str(HELPER), *args], env=env, text=True, capture_output=True, timeout=60, stdin=subprocess.DEVNULL)
        out = r.stdout.strip().splitlines()[-1] if r.stdout.strip() else ""
        return out, r

    conf = tmp / "t.conf"
    def put(text):
        conf.write_text(text); conf.chmod(0o600)

    # check tells the Panel whether the file is already on the router: the same server key,
    # or only the same address in the tunnel; the keys themselves are never printed.
    def check(text):
        put(text)
        out, r = run("tunnel-conf", "check", str(conf))
        info = dict(l[5:].split("=", 1) for l in r.stdout.splitlines() if l.startswith("info.") and "=" in l)
        if out != "result=checked" or PRIV in r.stdout or PUB in r.stdout:
            fail(f"check: {out!r} / keys must not be printed")
        return info
    i = check(CONF)
    if i.get("same") != "Wireguard0" or i.get("samekind") != "firmware" or i.get("sameaddr") != "Wireguard0" or i.get("sameaddrkind") != "firmware":
        fail(f"the same file: {i}")
    i = check(CONF.replace(PUB, "C" * 42 + "A="))
    if "same" in i or i.get("sameaddr") != "Wireguard0":
        fail(f"another server, the same address: {i}")
    i = check(CONF.replace("10.8.16.6", "10.8.99.9"))
    if i.get("same") != "Wireguard0" or "sameaddr" in i:
        fail(f"the same server, another address: {i}")
    i = check(CONF.replace(PUB, "C" * 42 + "A=").replace("10.8.16.6", "10.8.99.9"))
    if "same" in i or "sameaddr" in i:
        fail(f"a new file must report nothing: {i}")
    # No setting is dropped: AmneziaWG 3.x settings go to the engine, the computer's wg-quick
    # settings are named, a setting nobody knows stops the check with its name.
    NEW = CONF.replace(PUB, "C" * 42 + "A=").replace("10.8.16.6", "10.8.99.9")
    i = check(NEW.replace("MTU = 1280", "MTU = 1280\nJc = 4\nJmin = 10\nJmax = 50\nS1 = 1\nS2 = 2\nH1 = 5\nH2 = 6\nH3 = 7\nH4 = 8"))
    if i.get("engine") or i.get("hostonly"):
        fail(f"AmneziaWG 1.x is the firmware's: {i}")
    i = check(NEW.replace("MTU = 1280", "MTU = 1280\nRekeyAfterTime = 120\nTable = off\nPostUp = true"))
    if i.get("engine") != "1" or i.get("hostonly") != "Table,PostUp":
        fail(f"a 3.x setting goes to the engine, wg-quick's are named: {i}")
    put(NEW.replace("MTU = 1280", "MTU = 1280\nI6 = <b 0x01>\nObfsMode = 3").replace("PersistentKeepalive = 25", "PersistentKeepalive = 25\nPeerMagic = 1"))
    out, r = run("tunnel-conf", "check", str(conf))
    if out != "error=conf_unknown_setting" or "reason=I6,ObfsMode,PeerMagic" not in r.stdout or r.returncode != 64:
        fail(f"settings nobody knows must stop the check by name: {r.stdout!r}")
    # The Panel's list and the engine's agree: every setting vward-awg reads is let through.
    import re
    go = (ROOT / "tools/vward-awg/conf.go").read_text()
    helper = HELPER.read_text()
    known = set(re.findall(r'\bif\.([a-z0-9]+)', helper))
    known |= {f"{c}{n}" for c, hi in (("s", 4), ("h", 4), ("i", 5)) for n in range(1, hi + 1)}
    for m in ("ifaceRange", "ifaceText", "ifaceBool", "ifaceHost"):
        body = go[go.index(f"var {m} = "):]; body = body[:body.index("}")]
        for k in re.findall(r'"([a-z0-9]+)":', body):
            if k not in known:
                fail(f"vward-awg reads {k}, the Panel would refuse a file with it")
    # A tunnel of the AmneziaWG engine is found by the file the engine keeps.
    (tmp / "etc/awg/tunnels.tsv").write_text("0\tOpkgTun0\t-\tFinland\n")
    (tmp / "etc/awg/t0.conf").write_text(CONF.replace(PUB, "D" * 42 + "A=").replace("10.8.16.6", "10.8.77.7"))
    i = check(CONF.replace(PUB, "D" * 42 + "A=").replace("10.8.16.6", "10.8.99.9"))
    if i.get("same") != "OpkgTun0" or i.get("samekind") != "awg":
        fail(f"an engine's tunnel: {i}")
    (tmp / "etc/awg/tunnels.tsv").unlink(); (tmp / "etc/awg/t0.conf").unlink()

    # The address is already on Wireguard0: refused before anything is written to the router.
    put(CONF)
    before = cfg.read_text()
    out, r = run("tunnel-conf", "create", str(conf), "Finland")
    if out != "error=tunnel_address_taken" or r.returncode != 64:
        fail(f"a taken address must be refused: {out!r} rc={r.returncode} {r.stderr.strip()}")
    if cfg.read_text() != before or "interface Wireguard2" in (tmp / "running.cfg.log").read_text() if (tmp / "running.cfg.log").exists() else False:
        fail("a refused create must not touch the router")
    # The same check on the in-place replace of another tunnel.
    put(CONF)
    out, r = run("tunnel-conf", "replace", str(conf), "Wireguard1")
    if out != "error=tunnel_address_taken":
        fail(f"replace into a taken address: {out!r}")
    # Replacing the tunnel that owns the address is not a conflict with itself.
    out, r = run("tunnel-conf", "replace", str(conf), "Wireguard0")
    if out == "error=tunnel_address_taken":
        fail("a tunnel's own address must not conflict with itself")

    # A free address: the tunnel appears, answers, is saved; the key stays out of arguments.
    put(CONF.replace("10.8.16.6", "10.8.16.7"))
    out, r = run("tunnel-conf", "create", str(conf), "Finland")
    if out != "result=changed":
        fail(f"create: {out!r} {r.stdout!r} {r.stderr.strip()}")
    text = cfg.read_text(); log = (tmp / "running.cfg.log").read_text()
    if "interface Wireguard2" not in text or "ip address 10.8.16.7 255.255.255.255" not in text:
        fail(f"the new tunnel is missing: {text!r}")
    if "system configuration save" not in log.splitlines()[-1]:
        fail("the configuration must be saved last")
    if PRIV in log or PRIV in (tmp / "audit.log").read_text():
        fail("the private key must not reach argv or the audit log")
    if not (tmp / "etc/tunnels/Wireguard2/current.conf").exists():
        fail("the applied .conf must be kept")

    # The router refuses the address after all: the new interface is removed again.
    put(CONF.replace("10.8.16.6", "10.8.16.8"))
    (tmp / "running.cfg.noaddr").touch()
    before = cfg.read_text()
    out, r = run("tunnel-conf", "create", str(conf), "Sweden")
    (tmp / "running.cfg.noaddr").unlink()
    if out != "error=conf_rejected_address" or cfg.read_text() != before:
        fail(f"a refused address must roll the new interface back: {out!r}")

    # The server does not answer: the new tunnel is taken back; with «keep» (the owner said yes) it stays.
    (tmp / "nohs").touch()
    put(CONF.replace("10.8.16.6", "10.8.16.9"))
    before = cfg.read_text()
    out, r = run("tunnel-conf", "create", str(conf), "Norway")
    if out != "error=tunnel_no_handshake" or cfg.read_text() != before:
        fail(f"a silent server must undo the create: {out!r}")
    put(CONF.replace("10.8.16.6", "10.8.16.9"))
    out, r = run("tunnel-conf", "create", str(conf), "Norway", "keep")
    if out != "result=changed" or "info.handshake=none" not in r.stdout or "ip address 10.8.16.9 255.255.255.255" not in cfg.read_text():
        fail(f"keep: {out!r} {r.stdout!r}")
    if "system configuration save" not in (tmp / "running.cfg.log").read_text().splitlines()[-1]:
        fail("a kept tunnel is saved too")
    out, r = run("tunnel-conf", "create", str(conf), "Norway", "force")
    if out != "error=invalid_value":
        fail(f"only «keep» is a mode: {out!r}")
    (tmp / "nohs").unlink()

    # Keenetic now lists the new tunnel.
    (tmp / "interface.json").write_text('{"Wireguard0":{"type":"Wireguard","security-level":"public"},"Wireguard1":{"type":"Wireguard","security-level":"public"},"Wireguard2":{"type":"Wireguard","security-level":"public"}}')
    (tmp / "map.tsv").unlink(missing_ok=True)
    # The AmneziaWG engine: add and replace go to it, «keep» as its last word; VLESS is not replaced in place.
    ENGINE_CONF = CONF.replace("MTU = 1280", "MTU = 1280\nHeaderProtectionKey = " + "E" * 42 + "A=").replace(PUB, "F" * 42 + "A=").replace("10.8.16.6", "10.8.55.5")
    put(ENGINE_CONF)
    out, r = run("tunnel-conf", "create", str(conf), "Engine one", "keep")
    log = (tmp / "engine.log").read_text().splitlines()
    if out != "result=changed" or not log or not log[-1].startswith("add Engine one ") or not log[-1].endswith(" keep"):
        fail(f"engine create: {out!r} {log}")
    (tmp / "interface.json").write_text('{"Wireguard0":{"type":"Wireguard","security-level":"public"},"Wireguard1":{"type":"Wireguard","security-level":"public"},"Wireguard2":{"type":"Wireguard","security-level":"public"},"OpkgTun0":{"type":"OpkgTun","security-level":"public"},"OpkgTun1":{"type":"OpkgTun","security-level":"public"}}')
    (tmp / "map.tsv").unlink(missing_ok=True)
    (tmp / "etc/awg/tunnels.tsv").write_text("0\tOpkgTun0\t-\tEngine one\n")
    (tmp / "etc/vless").mkdir(exist_ok=True)
    (tmp / "etc/vless/tunnels.tsv").write_text("1\tOpkgTun1\t-\tVLESS\n")
    put(ENGINE_CONF)
    out, r = run("tunnel-conf", "replace", str(conf), "OpkgTun0", "keep")
    log = (tmp / "engine.log").read_text().splitlines()
    if out != "result=changed" or not log[-1].startswith("replace OpkgTun0 ") or not log[-1].endswith(" keep"):
        fail(f"engine replace: {out!r} {log[-1:]}")
    put(ENGINE_CONF)
    out, r = run("tunnel-conf", "replace", str(conf), "OpkgTun1")
    if out != "error=engine_replace_unsupported":
        fail(f"a VLESS tunnel is not replaced in place: {out!r}")
    (tmp / "etc/awg/tunnels.tsv").unlink(); (tmp / "etc/vless/tunnels.tsv").unlink()

    # AmneziaWG 2.0 (ranges, S3/S4, I1) the firmware refuses: the half-made interface goes,
    # the same file goes to VWARD's engine and the tunnel is created there.
    AWG2 = CONF.replace("MTU = 1280", "MTU = 1280\nJc = 5\nJmin = 10\nJmax = 50\nS1 = 82\nS2 = 43\nS3 = 10\nS4 = 4\n"
                        "H1 = 100000-199999\nH2 = 200000-299999\nH3 = 300000-399999\nH4 = 400000-499999\n"
                        "I1 = <r 4><b 0x0102>").replace(PUB, "G" * 42 + "A=").replace("10.8.16.6", "10.8.77.2")
    put(AWG2)
    (tmp / "running.cfg.noasc").touch()
    before = cfg.read_text()
    (tmp / "engine.log").write_text("")
    out, r = run("tunnel-conf", "create", str(conf), "awg2-test")
    (tmp / "running.cfg.noasc").unlink()
    log = (tmp / "engine.log").read_text().splitlines()
    if out != "result=changed" or not log or not log[-1].startswith("add awg2-test "):
        fail(f"a refused AmneziaWG 2.0 file must go to the engine: {out!r} {r.stdout!r} {log}")
    if cfg.read_text() != before or "info.engine=firmware_refused" not in r.stdout:
        fail(f"the refused interface must be taken back: {cfg.read_text()!r}")
    if not (tmp / "audit.log").read_text().count("engine instead"):
        fail("the switch to the engine is in the audit log")

    # The configured default is not necessarily still on the router. A cached/profile
    # name alone must never authorize removal or disabling of the last real tunnel.
    import json
    inv_file = tmp / "interface.json"
    default = {"id":"Wireguard1", "type":"Wireguard", "state":"up", "link":"up", "summary":{"layer":{"conf":"running"}}}
    candidate = {"id":"Wireguard2", "type":"Wireguard", "state":"up", "link":"up"}
    old_profile = devconf.read_bytes()
    devconf.write_text(devconf.read_text() + "VWARD_TUNNEL_DEVICE=nwg1\n")
    for label, other in (("absent", None), ("wrong type", default | {"type":"Bridge"}),
                         ("disabled", default | {"summary":{"layer":{"conf":"disabled"}}}),
                         ("down", default | {"link":"down"}), ("unknown", default | {"state":None}),
                         ("alias", default | {"id":"Wireguard2"})):
        inv_file.write_text(json.dumps({"Wireguard2":candidate} | ({} if other is None else {"Wireguard1":other})))
        for args in (("tunnel-state","down","Wireguard2"), ("tunnel-delete","Wireguard2","bypass")):
            before = (cfg.read_bytes(), (tmp/"engine.log").read_bytes(), devconf.read_bytes())
            cmdlog = tmp/"running.cfg.log"; off = cmdlog.stat().st_size
            out, r = run(*args)
            if out != "error=tunnel_survivor_unverified" or r.returncode != 75:
                fail(f"{label} {args[:2]}: wanted HOLD, got {out}")
            if before != (cfg.read_bytes(), (tmp/"engine.log").read_bytes(), devconf.read_bytes()) or any(
                not line.startswith("show ") for line in cmdlog.read_text()[off:].splitlines()):
                fail(f"{label}: modified state")
    devconf.write_bytes(old_profile)
    inv_file.write_text(json.dumps({"Wireguard1":default, "Wireguard2":candidate}))
    (tmp / "map.tsv").unlink(missing_ok=True)
    # Module actions must not imply WAN and must prove a surviving VPN before
    # moving a single dependency. Keep the pending record of legacy "direct" jobs.
    env.update({"VWARD_COMPONENT_OP_LOCK":str(tmp/"comp.lock"),
                "VWARD_COMPONENT_STATE":str(tmp/"components")})
    (tmp/"components").mkdir()
    (tmp/"etc/awg/tunnels.tsv").write_text("0\tWireguard2\t-\tFixture\n")
    devconf.write_text(devconf.read_text() + "VWARD_TUNNEL_DEVICE=nwg1\n")
    pending=tmp/"etc/component-ops/pending"
    def refuse_unchanged(args,error,rc):
        before=(cfg.read_bytes(),(tmp/"engine.log").read_bytes(),devconf.read_bytes())
        log=tmp/"running.cfg.log"; off=log.stat().st_size
        before_pending=pending.read_bytes() if pending.exists() else None
        out,r=run(*args)
        if out!=error or r.returncode!=rc:
            fail(f"{args}: expected {error}/{rc}, got {out}/{r.returncode}")
        if before!=(cfg.read_bytes(),(tmp/"engine.log").read_bytes(),devconf.read_bytes()) or any(
            not line.startswith("show ") for line in log.read_text()[off:].splitlines()):
            fail(f"{args}: modified router/engine/profile")
        if (pending.read_bytes() if pending.exists() else None)!=before_pending:
            fail(f"{args}: recovery state changed")
        if any((tmp/"components").iterdir()):
            fail(f"{args}: module flags changed")
    refuse_unchanged(("module-component","awg","disable","direct"),"error=default_tunnel_in_module",64)
    inv_file.write_text(json.dumps({"Wireguard2":candidate}))
    refuse_unchanged(("module-component","awg","disable"),"error=tunnel_survivor_unverified",75)
    inv_file.write_text(json.dumps({"Wireguard1":default,"Wireguard2":candidate}))
    # The old migration loses the reject flag; it must not even start.
    oldcfg=cfg.read_bytes()
    for opts in ("auto reject","auto unknown"):
        cfg.write_bytes(oldcfg + (f"\ndns-proxy\n    route object-group Protected Wireguard2 {opts}\n!\n").encode())
        refuse_unchanged(("module-component","awg","disable"),"error=tunnel_route_policy_unverified",75)
        refuse_unchanged(("tunnel-delete","Wireguard2","vpn","move"),"error=tunnel_route_policy_unverified",75)
        refuse_unchanged(("tunnel-delete","Wireguard2","bypass"),"error=tunnel_route_policy_unverified",75)
    cfg.write_bytes(oldcfg + b"\ndns-proxy\n    route object-group Protected Wireguard2 auto\n    route object-group protected Wireguard1 auto reject\n!\n")
    refuse_unchanged(("tunnel-delete","Wireguard2","vpn","move"),"error=tunnel_route_policy_unverified",75)
    cfg.write_bytes(oldcfg)
    pending.parent.mkdir(exist_ok=True)
    pending.write_text("op=module-awg-disable direct\nat=1234\n")
    refuse_unchanged(("component-recover","run"),"error=default_tunnel_in_module",64)
    pending.unlink()
    (tmp/"etc/awg/tunnels.tsv").unlink()
    devconf.write_bytes(old_profile)
    # Switching off: the default tunnel stays; an ordinary one goes down and is saved.
    out, _ = run("tunnel-state", "down", "Wireguard1")
    if out != "error=main_tunnel":
        fail(f"the default tunnel must not be switched off: {out!r}")
    before_log = (tmp / "running.cfg.log").read_text()
    out, _ = run("tunnel-state", "down", "Wireguard2")
    if out != "result=changed":
        fail(f"down: {out!r}")
    new_log = (tmp / "running.cfg.log").read_text()[len(before_log):].splitlines()
    if new_log[-2:] != ["interface Wireguard2 down", "system configuration save"]:
        fail(f"down must switch the interface off, then save: {new_log}")
    # Refused by the router: nothing is saved, the engine is given back.
    (tmp / "running.cfg.down-refused").touch()
    out, _ = run("tunnel-state", "down", "Wireguard2")
    (tmp / "running.cfg.down-refused").unlink()
    if out != "error=router_rejected":
        fail(f"a refused down: {out!r}")
    # On and restart at once, as Keenetic's own switch: the server is not waited for (it answers
    # nothing here); on is saved, a restart is not.
    import time as _t
    before_log = (tmp / "running.cfg.log").read_text()
    t0 = _t.time()
    out, _ = run("tunnel-state", "up", "Wireguard2")
    new_log = (tmp / "running.cfg.log").read_text()[len(before_log):].splitlines()
    if out != "result=changed" or new_log[-2:] != ["interface Wireguard2 up", "system configuration save"] or _t.time() - t0 > 10:
        fail(f"up must switch on and save at once, without the server: {out!r} {new_log}")
    before_log = (tmp / "running.cfg.log").read_text()
    out, _ = run("tunnel-state", "restart", "Wireguard2")
    new_log = (tmp / "running.cfg.log").read_text()[len(before_log):].splitlines()
    if out != "result=changed" or new_log != ["interface Wireguard2 down", "interface Wireguard2 up"]:
        fail(f"restart: off and on, nothing saved: {out!r} {new_log}")
    if (tmp / "change.lock").exists():
        fail("lock left behind")

print("CONSOLE_TUNNEL_ADD=PASS")
