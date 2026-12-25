#!/usr/bin/env python3
"""A healthy answer alone cannot admit a legacy global DNS reinsertion."""
import os
import tempfile
import subprocess
from pathlib import Path

project = Path(__file__).resolve().parents[2]
guard = project / "components/ads-privacy-guard/scripts/vward-ads-privacy-dns-guard.sh"
mode_lib = project / "components/runtime/lib/vward-dns-mode.sh"
admission = project / "components/runtime/lib/vward-runtime-admission.sh"
ads_lib = project / "components/ads-privacy-guard/lib/vward-ads-privacy-common.sh"
endpoint = "192.0.2.1:65053"
shell = [os.environ["DNS_BUSYBOX"], "ash"] if os.environ.get("DNS_BUSYBOX") else ["sh"]

def stub(path, content):
    path.write_text("#!/bin/sh\n" + content + "\n")
    path.chmod(0o755)

with tempfile.TemporaryDirectory(prefix="vward-legacy-dns-held-") as tmp:
    t=Path(tmp)
    root=t/"root"
    mode_file=root/"opt/etc/vward/dns-mode.conf"
    binary=root/"opt/bin/AdGuardHome"
    exe=root/"proc/4242/exe"
    yaml=root/"opt/etc/AdGuardHome/AdGuardHome.yaml"
    for path in (mode_file,binary,exe,yaml):
        path.parent.mkdir(parents=True,exist_ok=True)
    yaml.write_text("dns:\n  bind_hosts:\n    - 192.0.2.1\n  port: 65053\n  upstream_dns:\n    - 192.0.2.53\n")
    chain=t/"chain"; chain.mkdir(mode=0o700)
    config=t/"guard.conf"; config.write_text("CHAIN=1\n")
    profile=t/"profile.sh"
    profile.write_text(f'. "{project}/components/runtime/lib/vward-device-profile.sh"\n' +
                       "vward_profile_load() { VWARD_LAN_ADDRESS=192.0.2.1; VWARD_LAN_SUBNET=192.0.2.0/24; VWARD_ADGUARD_CONFIG=$FAKE_YAML; }\n")
    net=t/"net"; pid=t/"pid"; log=t/"commands"; view=t/"running"
    stub(t/"netstat",'cat "$FIXTURE_NET"')
    stub(t/"pidof",'cat "$FIXTURE_PID"')
    stub(t/"nslookup",'printf "Name: example.test\\nAddress: 192.0.2.9\\n"')
    stub(t/"ndmc",'''case "$2" in
    "show running-config") cat "$FIXTURE_RUNNING" ;;
    "show ip name-server") printf "address: 192.0.2.53\n" ;;
    *) printf "%s\n" "$2" >> "$FIXTURE_CMDS" ;;
    esac''')
    env=os.environ | dict(VWARD_ROOT_PREFIX=str(root), VWARD_DNS_MODE_LIB=str(mode_lib), VWARD_ADMISSION_LIB=str(admission),
         VWARD_ADS_LIB=str(ads_lib), VWARD_ADS_ETC=str(t/"etc"),VWARD_ADS_STATE=str(t/"state"),VWARD_ADS_LOG_DIR=str(t/"log"),
         VWARD_ADS_DEVICE_PROFILE_LIB=str(profile), VWARD_DNS_GUARD_CONF=str(config), VWARD_DNS_GUARD_LOCK=str(t/"lock"),
         VWARD_DNS_CHAIN_STATE=str(chain), VWARD_DNS_PLANNED_WAIT="1", VWARD_NETSTAT=str(t/"netstat"),
         VWARD_PIDOF=str(t/"pidof"), VWARD_NSLOOKUP=str(t/"nslookup"), VWARD_NDMC=str(t/"ndmc"),
         VWARD_ROUTER_ADDRS="192.0.2.1", FAKE_YAML=str(yaml), FIXTURE_NET=str(net),FIXTURE_PID=str(pid),FIXTURE_CMDS=str(log),FIXTURE_RUNNING=str(view))
    view.write_text("ip name-server 192.0.2.53\n!\n")
    def check(name, mode, installed, sockets, expected, tracked=False, endpoint_record=endpoint, wrong_exe=False):
        mode_file.unlink(missing_ok=True)
        if mode: mode_file.write_text("mode="+mode+"\n")
        binary.unlink(missing_ok=True); exe.unlink(missing_ok=True)
        if installed:
            stub(binary,"exit 99")
            exe.symlink_to(t/"nslookup" if wrong_exe else binary)
        pid.write_text("4242\n" if installed else "")
        net.write_text(sockets)
        log.write_text("")
        (chain/"state").write_text("out\n"); (chain/"reason").write_text("update\n")
        (chain/"restore.endpoint").unlink(missing_ok=True)
        if tracked: (chain/"restore.endpoint").write_text(endpoint_record+"\n")
        r = subprocess.run(shell+[str(guard),"planned-done"], env=env, text=True,
                           capture_output=True, timeout=12)
        writes=log.read_text().splitlines()
        want=["ip name-server "+endpoint,"system configuration save"] if expected else []
        assert r.returncode==0 and writes==want, (name,writes,r.returncode,r.stdout,r.stderr)
        if not expected:
            assert (chain/"state").read_text()=="out\n" and (chain/"reason").read_text()=="update\n",name
        print("PASS",name)
    def sockets(owner="4242", tcp=True, udp=True):
        u = "udp 0 0 "+endpoint+" 0.0.0.0:* "+owner+"/fixture\n"
        t = "tcp 0 0 "+endpoint+" 0.0.0.0:* LISTEN "+owner+"/fixture\n"
        return (u if udp else "") + (t if tcp else "")
    check("responding port but absent binary and process","agh",False,sockets("4343"),False)
    check("confirmed native mode with leftover legacy record","native",True,sockets(),False,True)
    check("missing exact executable identity","agh",True,sockets(),False,wrong_exe=True)
    check("missing TCP evidence","agh",True,sockets(tcp=False),False)
    check("different socket owner","agh",True,sockets("4343"),False)
    check("UDP owned but TCP belongs to another process","agh",True,sockets(tcp=False)+sockets("4343",udp=False),False)
    check("default legacy state without controlled previous endpoint",None,True,sockets(),False)
    check("default legacy endpoint changed",None,True,sockets(),False,True,"192.0.2.1:65200")
    check("explicit legacy mode and confirmed socket/process","agh",True,sockets(),True)
    check("known previous removal and confirmed socket/process",None,True,sockets(),True,True)

    # The optional exact endpoint is produced by the actual planned-removal
    # entry point, rather than only accepting a supplied test receipt.
    (chain/"restore.endpoint").unlink(missing_ok=True)
    view.write_text("ip name-server "+endpoint+"\nip name-server 192.0.2.53\n!\n")
    log.write_text("")
    result = subprocess.run(shell+[str(guard),"planned","30"],env=env,text=True,capture_output=True,timeout=12)
    assert result.returncode==0 and log.read_text().splitlines()==[
        "no ip name-server "+endpoint,"system configuration save"], (result.stdout,result.stderr)
    assert (chain/"restore.endpoint").read_text()==endpoint+"\n"
    assert (chain/"restore.endpoint").stat().st_mode & 0o777 == 0o600
    assert "ip name-server 192.0.2.53" in view.read_text()
    print("PASS planned removal stores only prior exact endpoint, privately")
print("LEGACY_DNS_RESTORE_PROOF=PASS cases=11")
