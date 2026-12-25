#!/usr/bin/env python3
"""First firmware WireGuard from the limited fresh setup: real helper, fake native router.

The only source transformation is test PATH injection, to replace ip/sync and
keep the actual production commands, RCI parser, transaction and entry point.
No real interface, DNS, route, VPN connection, or native configuration touched.
"""
import json
import hashlib
import os
import signal
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"
LIB = ROOT / "components/runtime/lib/vward-device-profile.sh"
BASE = "! $$$ Model: Fixture\nsystem\n!\ninterface Bridge2\n    ip address 10.77.0.1 255.255.255.0\n!\ninterface GigabitEthernet0/Vlan4\n!\n"
KEY = "A" * 43 + "="
PUB = "B" * 42 + "A="
CONF = f"[Interface]\nPrivateKey={KEY}\nAddress=172.31.0.2/32\nMTU=1380\n[Peer]\nPublicKey={PUB}\nEndpoint=vpn.invalid:12345\nAllowedIPs=0.0.0.0/0, ::/0\n"

FAKE = r'''#!/usr/bin/env python3
import json, os, pathlib, sys, time
p=pathlib.Path(os.environ["FT"])
base=(p/"before").read_text()
st=json.loads((p/"state").read_text())
case=(p/"scenario").read_text().strip()
mode=pathlib.Path(sys.argv[0]).name
iface="Wireguard0"
lan="Bridge2"; wan="GigabitEthernet0/Vlan4"
def runframe():
    x=base
    if st["lines"] is not None:
        x+="interface "+iface+"\n"+"".join("    "+l+"\n" for l in st["lines"])+"!\n"
    if st.get("foreign"): x+="hostname changed\n!\n"
    return x
def write():
    (p/"state").write_text(json.dumps(st))
def command(c):
    if c=="show running-config":
        print(runframe(),end=""); return 0
    if c=="more flash:startup-config":
        print((p/"saved").read_text(),end=""); return 0
    # Keep only command categories/argument count for secrets in fixture log.
    with (p/"writes").open("a") as f:
        f.write((c.split(" private-key ")[0]+" private-key" if " private-key " in c else c)+"\n")
    if c=="system configuration save":
        if case!="save_noop" and case!="save_reject": (p/"saved").write_text(runframe())
        if case in ("save_lost","save_reject"): return 1
        return 0
    if c=="interface "+iface:
        if case=="create_reject": return 1
        if st["lines"] is not None: return 1
        st["lines"]=[]; write()
        if case!="good":
            n=p/"sys/nwg0"; n.mkdir();(n/"uevent").write_text("DEVTYPE=wireguard\n")
        return 1 if case=="create_lost" else 0
    if c=="no interface "+iface:
        if case=="delete_reject": return 1
        st["lines"]=None; write()
        (p/"sys/nwg0/uevent").unlink(missing_ok=True)
        if (p/"sys/nwg0").exists(): (p/"sys/nwg0").rmdir()
        return 1 if case=="delete_lost" else 0
    if c=="no interface "+iface+" wireguard asc": return 0
    if not c.startswith("interface "+iface+" ") or st["lines"] is None: return 90
    l=c[len("interface "+iface)+1:]
    if case=="partial" and " endpoint " in l: return 1
    if l.startswith("wireguard private-key "):
        if case=="good": return 0 # firmware may omit the secret from readback
        l="wireguard private-key MASKED"
    if l=="down":
        st["lines"]=["shutdown" if x in ("up","no shutdown") else x for x in st["lines"]]
        if "shutdown" not in st["lines"]:st["lines"].append("shutdown")
        write();return 1 if case=="pause_lost" else 0
    if l=="up" and "shutdown" in st["lines"]:
        st["lines"]=["up" if x=="shutdown" else x for x in st["lines"]]
        write();return 1 if case=="resume_lost" else 0
    st["lines"].append(l)
    if l=="up" and case=="foreign": st["foreign"]=True
    if l=="up" and case=="good":
        n=p/"sys/nwg0"; n.mkdir();(n/"uevent").write_text("DEVTYPE=wireguard\n")
    write()
    if l=="up" and case=="kill":
        (p/"pause").touch()
        time.sleep(20)
    return 0
if mode=="ndmc": sys.exit(command(sys.argv[2]))
if mode=="sync": sys.exit(0) # model persistence barrier, no disk benchmark
if mode=="ip":
    a=sys.argv[1:]
    if a==["-4","route","show","default"]:
        if case in ("wan_change","foreign_default") and st["lines"] and "up" in st["lines"]:
            print("default dev nwg0" if case=="wan_change" else "default dev eth8")
        else: print("default via 100.64.0.1 dev eth2.4")
    elif a==["-6","route","show","default"]:
        print("default via fe80::1 dev eth2.4")
    elif a in (["-o","-4","addr","show","scope","global"],["-o","-4","addr","show"]):
        print("3: eth2.4 inet 100.64.0.10/24 scope global eth2.4")
        print("5: br2 inet 10.77.0.1/24 scope global br2")
        if st["lines"] is not None and "ip address 172.31.0.2 255.255.255.255" in st["lines"]:
            print("8: nwg0 inet 172.31.0.2/32 scope global nwg0")
    elif a==["-4","route","show","dev","br2","scope","link"]:
        print("10.77.0.0/24 proto kernel scope link src 10.77.0.1")
    elif a in (["-f","inet","-o","route","list","table","all"],["-f","inet6","-o","route","list","table","all"]):
        if st["lines"] and "shutdown" not in st["lines"] and a[1]=="inet":
            print("local 172.31.0.2 dev nwg0 table local proto kernel scope host")
            if case=="route_dependency": print("198.51.100.0/24 dev nwg0 table 111")
        print("default via 100.64.0.1 dev eth2.4")
    elif a in (["-f","inet","-o","rule","list"],["-f","inet6","-o","rule","list"]): print("0: from all lookup local")
    elif a==["-f","inet","route","get","198.51.100.1"]: print("198.51.100.1 via 100.64.0.1 dev "+("eth8" if case=="wrong_provider" else "eth2.4"))
    else: sys.exit(64)
    sys.exit(0)
if mode=="curl":
    url=sys.argv[-1]
    result={wan:{"type":"Vlan","security-level":"public"},lan:{"type":"Bridge","security-level":"private"}}
    if st["lines"] is not None:
        result[iface]={"id":iface,"type":"Wireguard","state":"down" if "shutdown" in st["lines"] else "up","link":"down" if "shutdown" in st["lines"] else "up","summary":{"layer":{"conf":"running"}}}
    if url.endswith("/rci/"):
        content=json.loads(pathlib.Path(sys.argv[sys.argv.index("--data-binary")+1][1:]).read_text())[0]["parse"]
        rc=command(content)
        print(json.dumps([{"parse":{"status":[{"status":"message" if rc==0 else "error"}]}}]))
    elif url.endswith("/show/interface"): print(json.dumps(result))
    elif "system-name?name=" in url:
        n=url.split("name=")[-1]
        if n not in result or (n==iface and not (p/"sys/nwg0").exists()): sys.exit(22)
        print(json.dumps({wan:"eth2.4",lan:"br2",iface:"nwg0"}[n]))
    elif url.endswith("show/interface?name="+iface) and st["lines"] is not None:
        peers=[r.split()[2] for r in st["lines"] if r.startswith("wireguard peer ") and len(r.split())==3]
        print(json.dumps({"id":iface,"state":"down" if "shutdown" in st["lines"] else "up","link":"down" if "shutdown" in st["lines"] else "up","wireguard":{"peer":[{"public-key":x,"online":case!="nohs","last-handshake":3 if case!="nohs" else 999999} for x in peers]}}))
    else: sys.exit(22)
    sys.exit(0)
sys.exit(99)
'''

def execfile(p, body):
    p.write_text(body); p.chmod(0o755)

def setup(t, scenario):
    b=t/"bin"; b.mkdir()
    for name in ("ndmc","curl","ip","sync"): execfile(b/name,FAKE)
    (t/"before").write_text(BASE); (t/"saved").write_text(BASE); (t/"writes").touch()
    (t/"scenario").write_text(scenario); (t/"state").write_text(json.dumps({"lines":None}))
    for dev in ("eth2.4","br2"):
        d=t/"sys"/dev; d.mkdir(parents=True); (d/"uevent").write_text("")
    etc=t/"etc";etc.mkdir()
    dev=etc/"device.conf";dev.write_text("VWARD_SETUP_WAITING_VPN=1\n");dev.chmod(0o600)
    (t/"root/tmp").mkdir(parents=True)
    helper=t/"helper"
    src=HELPER.read_text().replace("PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin",f"PATH={b}:/usr/sbin:/usr/bin:/sbin:/bin",1)
    execfile(helper,src)
    env=os.environ|{
      "FT":str(t), "PATH":str(b)+":"+os.environ["PATH"],
      "VWARD_DEVICE_CONFIG":str(dev),"VWARD_DEVICE_CONFIG_OWNER_UID":str(os.getuid()),
      "VWARD_DEVICE_MAP_CACHE":str(t/"map.tsv"),"VWARD_SYSFS_NET":str(t/"sys"),
      "VWARD_PROFILE_LIB":str(LIB),"VWARD_CURL_BIN":str(b/"curl"),"VWARD_NDMC":str(b/"ndmc"),
      "VWARD_ADMISSION_LIB":str(ROOT/"components/runtime/lib/vward-runtime-admission.sh"),
      "VWARD_ROOT_PREFIX":str(t/"root"),"VWARD_ROUTE_CHANGE_LOCK":str(t/"route.lock"),
      "VWARD_CONSOLE_ETC":str(etc),"VWARD_CONSOLE_BACKUP_DIR":str(t/"backup"),"VWARD_CONSOLE_AUDIT_LOG":str(t/"audit"),
      "VWARD_COMPONENT_STATE":str(etc/"components"),"VWARD_ROUTE_STATE":str(t/"route"),"VWARD_POLICY_STATE":str(t/"pol"),
      "VWARD_AWG_ETC":str(t/"awg"),"VWARD_VLESS_ETC":str(t/"vless"),"VWARD_KCACHE":str(t/"kc"),
      "VWARD_RCI_CALLS":str(t/"rci-count"),"VWARD_RCI_FAIL_LOG":str(t/"rci-fail"),
      "VWARD_TUNNEL_HANDSHAKE_WAIT":"0","VWARD_SAVE_LATER":"1",
    }
    def args(op,*more,conf=CONF):
        f=t/"upload.conf";f.write_text(conf);f.chmod(0o600)
        return ["sh",str(helper),"tunnel-conf",op,str(f),*more]
    def run(op,*more,conf=CONF):
        return subprocess.run(args(op,*more,conf=conf),env=env,text=True,capture_output=True,timeout=80)
    def profile():
        return subprocess.run(["sh","-c",'. "$1"; vward_profile_load && echo "ROUTE=$VWARD_TUNNEL_INTERFACE"',"test",str(LIB)],
                              env=env,text=True,capture_output=True,timeout=20)
    return etc,dev,env,args,run,profile

with tempfile.TemporaryDirectory() as td:
    t=Path(td);etc,dev,env,args,run,profile=setup(t,"good")
    r=run("check")
    assert r.returncode==0 and "result=checked" in r.stdout and not (t/"writes").read_text(),(r.stdout,r.stderr)
    print("first check PASS (read only)")
    for f in (CONF.replace("172.31.0.2/32","10.77.0.22/32"),CONF.replace("172.31.0.2/32","172.31.0.2/24"),CONF.replace("172.31.0.2/32","172.31.0.2/32, fd00::2/128")):
        r=run("create","Fixture",conf=f)
        assert r.returncode!=0 and not (t/"writes").read_text(),(r.stdout,r.stderr)
    r=run("create","Fixture","keep")
    assert r.returncode!=0 and not (t/"writes").read_text(),(r.stdout,r.stderr)
    r=run("check",conf="vless://synthetic.invalid")
    assert r.returncode!=0 and "error=first_tunnel_config_unverified" in r.stdout and not (t/"writes").read_text(),(r.stdout,r.stderr)
    print("overlap, nonhost/multiple addresses, unconfirmed keep and unsupported engine HOLD")
    r=run("create","Fixture")
    assert r.returncode==0 and "result=changed" in r.stdout,(r.stdout,r.stderr,(t/"writes").read_text())
    assert not (etc/"first-tunnel.pending").exists()
    assert (etc/"tunnels/Wireguard0/first-created").is_file() and (etc/"tunnels/Wireguard0/current.conf").read_text()==CONF
    assert (t/"saved").read_text().startswith(BASE+"interface Wireguard0")
    assert (t/"writes").read_text().splitlines().count("system configuration save")==1
    assert "ROUTE=Wireguard0" in profile().stdout
    assert dev.read_text()=="VWARD_SETUP_WAITING_VPN=1\n"
    # Last deletion remains refused without complete later dependency proof.
    r=subprocess.run(["sh",str(t/"helper"),"tunnel-delete","Wireguard0","bypass"],env=env,text=True,capture_output=True,timeout=30)
    assert r.returncode!=0 and "error=main_tunnel" in r.stdout
    print("first add, independent saved readback, strict profile, implicit bypass deletion HOLD PASS")
    base_writes=(t/"writes").read_text()
    token=hashlib.sha256((etc/"tunnels/Wireguard0/first-created").read_bytes()).hexdigest()
    def delete(revision=token): return subprocess.run(["sh",str(t/"helper"),"tunnel-delete","Wireguard0","wait",revision],env=env,text=True,capture_output=True,timeout=80)
    r=delete("a"*64); assert r.returncode!=0 and "last_tunnel_stale" in r.stdout and base_writes==(t/"writes").read_text(),(r.stdout,r.stderr)
    (t/"scenario").write_text("route_dependency")
    r=delete(); assert r.returncode!=0 and "last_tunnel_unverified" in r.stdout and base_writes==(t/"writes").read_text(),(r.stdout,r.stderr)
    (t/"scenario").write_text("good")
    active=t/"root/tmp/vward-runtime-active"
    pid=os.getpid(); start=Path(f"/proc/{pid}/stat").read_text().rsplit(")",1)[1].split()[19]
    for component in ("route-reconciler","route-sync","adaptive"):
        slot=active/f"{component}.{pid}.{start}"; slot.mkdir(mode=0o700)
        for k,v in (("pid",str(pid)),("pid_start",start),("component",component)): (slot/k).write_text(v+"\n")
        r=delete(); assert r.returncode!=0 and (etc/"first-tunnel.pending").is_dir() and base_writes==(t/"writes").read_text(),(r.stdout,r.stderr)
        rr=subprocess.run(["sh","-c",'. "$1"; vward_admission_enter route-engine',"test",env["VWARD_ADMISSION_LIB"]],env=env,capture_output=True)
        assert rr.returncode==75,rr
        assert profile().returncode!=0
        for f in slot.iterdir():f.unlink()
        slot.rmdir()
        r=delete(); assert r.returncode!=0 and "last_tunnel_retry" in r.stdout and base_writes==(t/"writes").read_text(),(r.stdout,r.stderr)
    print("live writer barrier, zero destructive calls, new admission rejected, safe retry PASS")
    r=delete(); assert r.returncode==0 and "result=changed" in r.stdout,(r.stdout,r.stderr,(t/"writes").read_text())
    assert (t/"saved").read_text()==BASE and json.loads((t/"state").read_text())["lines"] is None
    assert not (etc/"first-tunnel.pending").exists() and not (etc/"tunnels/Wireguard0").exists()
    assert profile().returncode!=0 and dev.read_text()=="VWARD_SETUP_WAITING_VPN=1\n"
    assert (t/"writes").read_text()[len(base_writes):]=="no interface Wireguard0\nsystem configuration save\n"
    def provider(cmd): return subprocess.run(["sh","-c",'. "$1"; '+cmd,"test",str(LIB)],env=env,text=True,capture_output=True,timeout=40)
    rr=provider('vward_provider_profile_load && printf "%s|%s|%s\\n" "$VWARD_PROFILE_MODE" "$VWARD_WAN_DEVICE" "${VWARD_TUNNEL_INTERFACE:-}"');assert rr.returncode==0 and rr.stdout.strip()=="provider-only|eth2.4|",(rr.stdout,rr.stderr)
    rr=provider('vward_provider_route_get 198.51.100.1');assert rr.returncode==0 and rr.stdout.strip()=="provider eth2.4",(rr.stdout,rr.stderr)
    (t/"scenario").write_text("wrong_provider");rr=provider('vward_provider_route_get 198.51.100.1');assert rr.returncode!=0,(rr.stdout,rr.stderr)
    (t/"scenario").write_text("good")
    assert base_writes+"no interface Wireguard0\nsystem configuration save\n"==(t/"writes").read_text()
    r=run("create","Fixture");assert r.returncode==0 and "result=changed" in r.stdout,(r.stdout,r.stderr)
    rr=provider('vward_provider_profile_load');assert rr.returncode!=0,(rr.stdout,rr.stderr)
    r=delete(token); assert r.returncode!=0 and "last_tunnel_stale" in r.stdout,(r.stdout,r.stderr)
    print("last owned deletion, dependency HOLD, exact native saved readback, first recreate and stale lifetime PASS")

# Explicit pause/resume with durable state and isolated native proof. No
# native routes/DNS are moved. Pause retains the exact private configuration.
for attempt in ("good","pause_lost","resume_lost"):
    with tempfile.TemporaryDirectory() as td:
        t=Path(td);etc,dev,env,args,run,profile=setup(t,"good")
        r=run("create","Fixture");assert r.returncode==0,(attempt,r.stdout,r.stderr)
        lease=hashlib.sha256((etc/"tunnels/Wireguard0/first-created").read_bytes()).hexdigest()
        original=(t/"saved").read_text();before=(t/"writes").read_text()
        def native(op,token=lease):return subprocess.run(["sh",str(t/"helper"),"tunnel-delete","Wireguard0",op,token],env=env,text=True,capture_output=True,timeout=80)
        (t/"scenario").write_text("pause_lost" if attempt=="pause_lost" else "good")
        r=native("pause")
        if attempt=="pause_lost":
            assert r.returncode!=0 and (etc/"first-tunnel.pending").exists(),(attempt,r.stdout,r.stderr)
            (t/"scenario").write_text("good");r=native("pause")
        assert r.returncode==0 and "result=changed" in r.stdout,(attempt,r.stdout,r.stderr,(t/"writes").read_text())
        assert (etc/"first-tunnel.paused").exists() and not (etc/"first-tunnel.pending").exists() and profile().returncode!=0
        assert (etc/"tunnels/Wireguard0/current.conf").read_text()==CONF and (t/"saved").read_text()==original.replace("    up\n","    shutdown\n")
        rr=subprocess.run(["sh","-c",'. "$1"; vward_provider_profile_load && echo "$VWARD_PROFILE_MODE:$VWARD_WAN_DEVICE:${VWARD_TUNNEL_INTERFACE:-}"',"test",str(LIB)],env=env,text=True,capture_output=True,timeout=40)
        assert rr.returncode==0 and rr.stdout.strip()=="provider-only:eth2.4:",(attempt,rr.stdout,rr.stderr)
        r=native("resume","b"*64);assert r.returncode!=0 and "last_tunnel_stale" in r.stdout,(attempt,r.stdout,r.stderr)
        (t/"scenario").write_text("resume_lost" if attempt=="resume_lost" else "good")
        r=native("resume")
        if attempt=="resume_lost":
            assert r.returncode!=0 and (etc/"first-tunnel.pending").exists(),(attempt,r.stdout,r.stderr)
            (t/"scenario").write_text("good");r=native("resume")
        assert r.returncode==0 and "result=changed" in r.stdout,(attempt,r.stdout,r.stderr,(t/"writes").read_text())
        assert not (etc/"first-tunnel.paused").exists() and not (etc/"first-tunnel.pending").exists() and "ROUTE=Wireguard0" in profile().stdout
        assert (t/"saved").read_text()==original and (t/"writes").read_text()[len(before):]=="interface Wireguard0 down\nsystem configuration save\ninterface Wireguard0 up\nsystem configuration save\n",(attempt,(t/"writes").read_text())
        print(attempt,"pause/resume native saved provider-only PASS")

# Lost native delete ACK, save ACK, and explicit refusal: retry never issues
# another destructive command. Independent saved image decides finalization.
for attempt in ("delete_lost","save_lost","save_noop","delete_reject"):
    with tempfile.TemporaryDirectory() as td:
        t=Path(td);etc,dev,env,args,run,profile=setup(t,"good")
        r=run("create","Fixture");assert r.returncode==0,(attempt,r.stdout,r.stderr)
        lease=hashlib.sha256((etc/"tunnels/Wireguard0/first-created").read_bytes()).hexdigest()
        (t/"scenario").write_text(attempt)
        def delete(token=lease):return subprocess.run(["sh",str(t/"helper"),"tunnel-delete","Wireguard0","wait",token],env=env,text=True,capture_output=True,timeout=80)
        r=delete();assert r.returncode!=0 and (etc/"first-tunnel.pending").exists(),(attempt,r.stdout,r.stderr)
        recorded=(t/"writes").read_text(); prior_deletes=recorded.count("no interface Wireguard0\n")
        r=delete("a"*64);assert r.returncode!=0 and "last_tunnel_stale" in r.stdout and recorded==(t/"writes").read_text(),(attempt,r.stdout,r.stderr)
        (t/"scenario").write_text("good")
        r=delete();assert (t/"writes").read_text().count("no interface Wireguard0\n")==prior_deletes,(attempt,r.stdout,r.stderr)
        if attempt=="delete_reject":
            assert r.returncode!=0 and "last_tunnel_retry" in r.stdout and "ROUTE=Wireguard0" in profile().stdout,(attempt,r.stdout,r.stderr)
        else:
            assert r.returncode==0 and "result=changed" in r.stdout and (t/"saved").read_text()==BASE and profile().returncode!=0,(attempt,r.stdout,r.stderr)
        assert not (etc/"first-tunnel.pending").exists(),(attempt,r.stdout,r.stderr)
        print(attempt,"same-token recovery PASS")

for scenario, rolledback in (("create_reject",True),("nohs",True),("save_reject",True),
                             ("save_noop",True),("create_lost",False),("partial",False),("foreign",False),("wan_change",True),("foreign_default",False),("save_lost",False)):
    with tempfile.TemporaryDirectory() as td:
        t=Path(td);etc,dev,env,args,run,profile=setup(t,scenario)
        r=run("create","Fixture")
        assert r.returncode!=0,(scenario,r.stdout,r.stderr)
        assert dev.read_text()=="VWARD_SETUP_WAITING_VPN=1\n",scenario
        assert profile().returncode!=0,(scenario,"routing admitted",profile().stdout)
        pending=etc/"first-tunnel.pending"
        assert pending.exists()!=rolledback,(scenario,"wrong journal",r.stdout,r.stderr)
        writes=(t/"writes").read_text()
        assert ("no interface Wireguard0\n" in writes)==(rolledback and scenario!="create_reject"),(scenario,writes)
        if rolledback: assert json.loads((t/"state").read_text())["lines"] is None and (t/"saved").read_text()==BASE
        else:
            assert not (etc/"tunnels/Wireguard0/first-created").exists()
            before=writes
            second=run("create","Fixture")
            assert second.returncode!=0 and "error=first_tunnel_recovery_required" in second.stdout and (t/"writes").read_text()==before,(scenario,second.stdout)
        print(scenario,"PASS", "exact rollback" if rolledback else "durable HOLD")

with tempfile.TemporaryDirectory() as td:
    t=Path(td);etc,dev,env,args,run,profile=setup(t,"kill")
    proc=subprocess.Popen(args("create","Fixture"),env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,start_new_session=True,text=True)
    try:
        until=time.monotonic()+35
        while not (t/"pause").exists() and proc.poll() is None and time.monotonic()<until:time.sleep(.03)
        assert (t/"pause").exists(),proc.communicate(timeout=1)
    finally:
        if proc.poll() is None:
            os.killpg(proc.pid,signal.SIGKILL)
        proc.communicate(timeout=5)
    assert (etc/"first-tunnel.pending").exists() and profile().returncode!=0
    before=(t/"writes").read_text()
    r=run("create","Fixture")
    assert r.returncode!=0 and "error=first_tunnel_recovery_required" in r.stdout and before==(t/"writes").read_text(),r.stdout
    print("kill/retry durable HOLD PASS")
print("FIRST_TUNNEL_SETUP=PASS")
