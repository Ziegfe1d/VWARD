#!/usr/bin/env python3
"""Actual local Xray-shaped fixture process, simulated Keenetic native read/write only."""
import hashlib
import json
import os
import signal
import subprocess
import tempfile
import time
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
# reuse isolated fixture's fake native operations but VLESS identity/adapter
f=ROOT/"tests/repository/check-first-tunnel-setup.py"
ns={"__file__":str(f)}
exec(f.read_text().split("with tempfile.TemporaryDirectory() as td:")[0],ns)
fake=ns["FAKE"].replace("Wireguard0","OpkgTun0").replace("nwg0","opkgtun0").replace('"Wireguard"','"OpkgTun"').replace("DEVTYPE=wireguard","DEVTYPE=tun").replace("172.31.0.2 255.255.255.255","198.18.0.1 255.255.255.252").replace("172.31.0.2/32","198.18.0.1/30").replace("local 172.31.0.2","local 198.18.0.1")
fake=fake.replace('if mode=="curl":\n    url=sys.argv[-1]', 'if mode=="curl":\n    url=sys.argv[-1]\n    if "--interface" in sys.argv and "rci/" not in url:\n        print("200 0.001",end="");sys.exit(0)')
fake=fake.replace('"type":"OpkgTun","state":','"type":"OpkgTun","security-level":"public","state":')
fake=fake.replace('"id":iface,"state":','"id":iface,"type":"OpkgTun","security-level":"public","state":')
fake=fake.replace('if mode=="sync": sys.exit(0) # model persistence barrier, no disk benchmark','''if mode=="sync":
    if (p/"cleanup-crash").exists() and (p/"etc/first-tunnel.pending/retire.inventory").exists() and not (p/"vless/v0.json").exists() and (p/"vless/v0.applied").exists():
        (p/"cleanup-interrupted").touch(); time.sleep(20)
    sys.exit(0) # model persistence barrier, no disk benchmark''')
ns["FAKE"]=fake
ENGINE=ROOT/"components/tunnel-guard/scripts/vward-vless-engine.sh"
for scenario in os.environ.get("VWARD_TEST_VLESS_CASES","good,pause_lost,resume_lost,cleanup_crash").split(","):
    with tempfile.TemporaryDirectory() as td:
        t=Path(td);etc,dev,env,args,run,profile=ns["setup"](t,"good")
        # old explicit profile, not a first-created WG receipt
        dev.write_text("VWARD_TUNNEL_INTERFACE=OpkgTun0\nVWARD_TUNNEL_DEVICE=opkgtun0\n")
        lines=["ip address 198.18.0.1 255.255.255.252","security-level public","ip tcp adjust-mss pmtu","up"]
        (t/"state").write_text(json.dumps({"lines":lines}))
        (t/"saved").write_text(ns["BASE"]+"interface OpkgTun0\n"+"".join("    "+l+"\n" for l in lines)+"!\n")
        sys=t/"sys/opkgtun0";sys.mkdir();(sys/"uevent").write_text("DEVTYPE=tun\n")
        ve=t/"vless";ve.mkdir(mode=0o700); share=t/"share";share.mkdir(); vr=t/"v-run";vr.mkdir()
        (ve/"v0.json").write_text(json.dumps({"inbounds":[{"tag":"tun","protocol":"tun","settings":{"name":"opkgtun0"}}],"outbounds":[{"tag":"vless","protocol":"vless"}]}))
        (ve/"v0.applied").write_text(hashlib.sha256((ve/"v0.json").read_bytes()).hexdigest()+"\nfixture.invalid:443\nFixture\n")
        (ve/"tunnels.tsv").write_text("0\tOpkgTun0\tfixture.invalid:443\tFixture\n")
        # New private subscription metadata must survive pause/resume and be removed on retirement.
        (ve/"v0.subscription").write_text("a"*64+'\n{"title":"Fixture"}\n')
        (ve/"v0.subscription").chmod(0o600)
        # tiny real process; no network, no router/production processes
        c=t/"xray.c"; c.write_text('#include <unistd.h>\nint main(void){for(;;)pause();}\n')
        subprocess.run(["cc",str(c),"-o",str(share/"xray")],check=True)
        p=subprocess.Popen([str(share/"xray"),"run","-c",str(ve/"v0.json")])
        (vr/"v0.pid").write_text(str(p.pid)+"\n")
        time.sleep(.1)
        engine_copy=t/"engine"
        engine_copy.write_text(ENGINE.read_text().replace("PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin",f"PATH={t/'bin'}:/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin",1))
        engine_copy.chmod(0o700)
        env.update(VWARD_VLESS_ETC=str(ve),VWARD_VLESS_SHARE=str(share),VWARD_VLESS_RUN=str(vr),VWARD_VLESS_ENGINE_BIN=str(engine_copy),VWARD_VLESS_LOG=str(t/"vless.log"),VWARD_ENGINE_STARTS_DIR=str(t/"starts"))
        def call(*a):
            return subprocess.run(["sh",str(t/"helper"),*a],env=env,text=True,capture_output=True,timeout=80)
        def engine(*a):
            return subprocess.run(["sh",str(engine_copy),*a],env=env,text=True,capture_output=True,timeout=45)
        def provider():
            return subprocess.run(["sh","-c",'. "$1"; vward_provider_profile_load && echo "$VWARD_PROFILE_MODE:$VWARD_WAN_DEVICE:${VWARD_TUNNEL_INTERFACE:-}"',"test",str(ns["LIB"])],env=env,text=True,capture_output=True,timeout=40)
        try:
            r=call("vless-last-preview","OpkgTun0");assert r.returncode==0,(scenario,r.stdout,r.stderr)
            token=next(l.split("=",1)[1] for l in r.stdout.splitlines() if l.startswith("info.revision="))
            r=call("tunnel-delete","OpkgTun0","pause","0"*64);assert r.returncode!=0 and not (t/"writes").read_text(),(r.stdout,r.stderr)
            # protected/native dependency readback stops before process or native mutation
            (t/"scenario").write_text("route_dependency")
            r=call("tunnel-delete","OpkgTun0","pause",token)
            assert r.returncode!=0 and not (t/"writes").read_text() and p.poll() is None,(r.stdout,r.stderr)
            (t/"scenario").write_text("good")
            recovery=t/"backup/service-transactions/fixture";recovery.mkdir(parents=True)
            (recovery/"pending").touch()
            r=call("tunnel-delete","OpkgTun0","pause",token)
            assert r.returncode!=0 and not (t/"writes").read_text() and p.poll() is None,(r.stdout,r.stderr)
            (recovery/"pending").unlink();recovery.rmdir()
            agh=t/"backup-recovery/smartdns.fixture";agh.mkdir(parents=True)
            r=call("tunnel-delete","OpkgTun0","pause",token)
            assert r.returncode!=0 and not (t/"writes").read_text() and p.poll() is None,(r.stdout,r.stderr)
            agh.rmdir()
            print(scenario,"unresolved service and AGH recovery reservations HOLD before mutation PASS",flush=True)
            (t/"scenario").write_text("pause_lost" if scenario=="pause_lost" else "good")
            r=call("tunnel-delete","OpkgTun0","pause",token)
            if scenario=="pause_lost":
                assert r.returncode!=0 and (etc/"first-tunnel.pending").exists(),(r.stdout,r.stderr)
                (t/"scenario").write_text("good")
                r=call("tunnel-delete","OpkgTun0","pause",token)
            assert r.returncode==0 and (etc/"first-tunnel.paused").is_dir(),(scenario,r.stdout,r.stderr,(t/"writes").read_text())
            p.wait(timeout=5)
            assert (ve/"v0.off").read_text()==token+"\n"
            assert (ve/"v0.subscription").is_file()
            assert (t/"writes").read_text().splitlines().count("interface OpkgTun0 down")==1
            r=provider();assert r.returncode==0 and r.stdout.strip()=="provider-only:eth2.4:",(r.stdout,r.stderr)
            r=engine("supervise");assert r.returncode!=0 and "vpn_waiting" in r.stdout,(r.stdout,r.stderr)
            r=call("force-vpn","add","protected.example")
            assert r.returncode!=0 and "vpn_waiting" in r.stdout and not (etc/"route-engine/force-vpn.conf").exists(),(r.stdout,r.stderr)
            print(scenario,"paused protected force-VPN add refused PASS",flush=True)
            (t/"scenario").write_text("resume_lost" if scenario=="resume_lost" else "good")
            r=call("tunnel-delete","OpkgTun0","resume",token)
            if scenario=="resume_lost":
                assert r.returncode!=0 and (etc/"first-tunnel.pending").exists(),(r.stdout,r.stderr)
                (t/"scenario").write_text("good")
                r=call("tunnel-delete","OpkgTun0","resume",token)
            assert r.returncode==0 and not (etc/"first-tunnel.pending").exists() and not (ve/"v0.off").exists(),(scenario,r.stdout,r.stderr)
            assert "ROUTE=OpkgTun0" in profile().stdout
            assert (t/"writes").read_text().splitlines().count("interface OpkgTun0 up")==1
            print(scenario,"historical sole VLESS pause / verified provider / resume PASS",flush=True)
            # A new owner process lifetime requires a new revision. Delete
            # only after the second verified pause; no direct native migration.
            r=call("tunnel-delete","OpkgTun0","wait",token);assert r.returncode!=0,(r.stdout,r.stderr)
            r=call("vless-last-preview","OpkgTun0");assert r.returncode==0,(scenario,r.stdout,r.stderr)
            newtoken=next(l.split("=",1)[1] for l in r.stdout.splitlines() if l.startswith("info.revision="))
            assert newtoken!=token
            r=call("tunnel-delete","OpkgTun0","pause",token);assert r.returncode!=0,(r.stdout,r.stderr)
            r=call("tunnel-delete","OpkgTun0","pause",newtoken);assert r.returncode==0,(scenario,r.stdout,r.stderr)
            r=call("tunnel-delete","OpkgTun0","wait",token);assert r.returncode!=0,(r.stdout,r.stderr)
            (t/"scenario").write_text({"good":"good","pause_lost":"delete_lost","resume_lost":"save_lost","cleanup_crash":"good"}[scenario])
            if scenario=="cleanup_crash":
                (t/"cleanup-crash").touch()
                job=subprocess.Popen(["sh",str(t/"helper"),"tunnel-delete","OpkgTun0","wait",newtoken],env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,start_new_session=True)
                for _ in range(400):
                    if (t/"cleanup-interrupted").exists():break
                    if job.poll() is not None:break
                    time.sleep(.05)
                assert (t/"cleanup-interrupted").exists(),job.poll()
                os.killpg(job.pid,signal.SIGKILL);job.communicate(timeout=10)
                (t/"cleanup-crash").unlink()
                assert (etc/"first-tunnel.pending/retire.inventory").exists() and not (ve/"v0.json").exists() and (ve/"v0.applied").exists()
                r=call("tunnel-delete","OpkgTun0","wait",newtoken)
            else:
                r=call("tunnel-delete","OpkgTun0","wait",newtoken)
            if scenario in ("pause_lost","resume_lost"):
                assert r.returncode!=0 and (etc/"first-tunnel.pending").exists(),(scenario,r.stdout,r.stderr)
                (t/"scenario").write_text("good")
                r=call("tunnel-delete","OpkgTun0","wait",newtoken)
            assert r.returncode==0 and not (etc/"first-tunnel.pending").exists() and not (etc/"first-tunnel.paused").exists(),(scenario,r.stdout,r.stderr,(t/"writes").read_text())
            assert (t/"saved").read_text()==ns["BASE"] and not (ve/"v0.json").exists() and not (ve/"v0.applied").exists() and not (ve/"v0.off").exists()
            assert (ve/"tunnels.tsv").read_text()=="" and dev.read_text()=="VWARD_SETUP_WAITING_VPN=1\n"
            assert not (ve/"v0.subscription").exists(), "orphan private subscription metadata after last VLESS retirement"
            assert (t/"writes").read_text().splitlines().count("no interface OpkgTun0")==1
            r=provider();assert r.returncode==0 and r.stdout.strip()=="provider-only:eth2.4:",(r.stdout,r.stderr)
            print(scenario,"verified paused delete / independent saved cleanup / provider-only PASS",flush=True)
        finally:
            # Only own fixture executable and process, never an arbitrary pid.
            if p.poll() is None:p.terminate();p.wait(timeout=4)
            if (vr/"v0.pid").exists():
                q=int((vr/"v0.pid").read_text())
                try:
                    if os.readlink(f"/proc/{q}/exe")==str(share/"xray"):os.kill(q,15)
                except (FileNotFoundError,ProcessLookupError):pass
print("VLESS_LAST_LIFECYCLE=PASS")
