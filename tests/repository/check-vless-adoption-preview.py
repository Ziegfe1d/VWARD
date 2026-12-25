#!/usr/bin/env python3
"""Read-only VLESS migration ownership preview, synthetic native and process frames."""
import hashlib
import json
import os
import subprocess
import tempfile
from pathlib import Path
ROOT = Path(__file__).resolve().parents[2]
ENGINE = ROOT / "components/tunnel-guard/scripts/vward-vless-engine.sh"
PROFILE = ROOT / "components/runtime/lib/vward-device-profile.sh"
BASE = """! $$$ Model: Fixture
system
!
interface Bridge2
!
interface OpkgTun0
    ip address 198.18.0.1 255.255.255.252
    security-level public
    ip tcp adjust-mss pmtu
    up
!
dns-proxy
    route object-group domain-list0 OpkgTun0 auto reject
    route object-group domain-list1 OpkgTun0 auto
!
"""
with tempfile.TemporaryDirectory() as tmp:
    t=Path(tmp)
    etc=t/"etc"; etc.mkdir(mode=0o700)
    share=t/"share"; share.mkdir(); run=t/"run"; run.mkdir()
    proc=t/"proc"; proc.mkdir(); p=proc/"123"; p.mkdir()
    sys=t/"sys"/"opkgtun0"; sys.mkdir(parents=True); (sys/"uevent").write_text("INTERFACE=opkgtun0\n")
    xray=share/"xray"; xray.write_text("#!/bin/sh\nexit 0\n"); xray.chmod(0o700)
    cfg=etc/"v0.json"; cfg.write_text(json.dumps({"inbounds":[{"tag":"tun","protocol":"tun","settings":{"name":"opkgtun0"}}],"outbounds":[{"tag":"vless","protocol":"vless","settings":{"private":"must-not-print"}}]}))
    registry=etc/"tunnels.tsv"; registry.write_text("0\tOpkgTun0\tprivate.invalid:443\tFixture\n")
    applied=etc/"v0.applied"; applied.write_text(hashlib.sha256(cfg.read_bytes()).hexdigest()+"\nprivate.invalid:443\nFixture\n")
    (run/"v0.pid").write_text("123\n"); (p/"exe").symlink_to(xray); (p/"comm").write_text("xray\n")
    (p/"cmdline").write_bytes(b"\0".join(str(x).encode() for x in (xray,"run","-c",cfg))+b"\0")
    (p/"stat").write_text("123 (xray) S "+" ".join(["0"]*18+["4321"])+"\n")
    (t/"rc").write_text(BASE); (t/"saved").write_text(BASE)
    ndmc=t/"ndmc"; ndmc.write_text("""#!/bin/sh
case "$2" in 'show running-config') cat "$ADOPT/rc";;'more flash:startup-config') cat "$ADOPT/saved";;*) echo "$2" >> "$ADOPT/writes"; exit 1;;esac
""")
    curl=t/"curl"; curl.write_text("""#!/bin/sh
case "$*" in *'show/interface?name=OpkgTun0') echo '{"id":"OpkgTun0","type":"OpkgTun","state":"up","security-level":"public"}';;*'show/interface/system-name?name=OpkgTun0') echo '{"system-name":"opkgtun0"}';;*) exit 7;;esac
""")
    for f in (ndmc,curl): f.chmod(0o700)
    env=dict(os.environ,ADOPT=str(t),VWARD_VLESS_ETC=str(etc),VWARD_VLESS_SHARE=str(share),VWARD_VLESS_RUN=str(run),VWARD_PROC=str(proc),VWARD_SYSFS_NET=str(t/"sys"),VWARD_NDMC=str(ndmc),VWARD_CURL_BIN=str(curl),VWARD_PROFILE_LIB=str(PROFILE),VWARD_RCI_CALLS=str(t/"calls"),VWARD_RCI_FAIL_LOG=str(t/"fails"))
    def call():
        r=subprocess.run(["sh",str(ENGINE),"adoption-preview","OpkgTun0"],env=env,capture_output=True,text=True,timeout=20)
        assert not (t/"writes").exists() and "must-not-print" not in r.stdout+r.stderr and "private.invalid" not in r.stdout+r.stderr,(r.stdout,r.stderr)
        return r
    r=call(); assert r.returncode==0 and "info.groups=2" in r.stdout and "info.exclusive=1" in r.stdout and "info.nonexclusive=1" in r.stdout and "info.pause_or_delete=hold" in r.stdout,(r.stdout,r.stderr)
    print("known historic VLESS registry/native/process, 2 protected groups, terminal unverified HOLD PASS")
    all_reject=BASE.replace("domain-list1 OpkgTun0 auto","domain-list1 OpkgTun0 auto reject")
    (t/"rc").write_text(all_reject); (t/"saved").write_text(all_reject)
    r=call(); assert r.returncode==0 and "info.exclusive=2" in r.stdout and "info.pause_or_delete=hold" in r.stdout,(r.stdout,r.stderr)
    print("all explicit auto reject still no cached/client packet proof HOLD PASS")
    (t/"saved").write_text(BASE); r=call(); assert r.returncode==75 and "adoption_native_unverified" in r.stdout,(r.stdout,r.stderr)
    (t/"saved").write_text(all_reject)
    original=(p/"cmdline").read_bytes(); (p/"cmdline").write_bytes(original+b"extra\0")
    r=call(); assert r.returncode==75 and "adoption_unverified" in r.stdout,(r.stdout,r.stderr)
    (p/"cmdline").write_bytes(original)
    foreign=proc/"456";foreign.mkdir();(foreign/"comm").write_text("xray\n");(foreign/"stat").write_text("456 (xray) S "+" ".join(["0"]*18+["4322"])+"\n")
    (foreign/"cmdline").write_bytes(b"/foreign/xray\0run\0-c\0/foreign/config.json\0")
    r=call();assert r.returncode==75,(r.stdout,r.stderr)
    for f in foreign.iterdir():f.unlink()
    foreign.rmdir()
    print("extra unproven Xray owner HOLD PASS")
    (etc/"v0.applied").write_text("0"*64+"\nprivate.invalid:443\nFixture\n")
    r=call(); assert r.returncode==75,(r.stdout,r.stderr)
    (etc/"v0.applied").write_text(hashlib.sha256(cfg.read_bytes()).hexdigest()+"\nprivate.invalid:443\nFixture\n")
    (run/"v0.failover").mkdir(); r=call(); assert r.returncode==75,(r.stdout,r.stderr)
    (run/"v0.failover").rmdir()
    registry.write_text(registry.read_text()+"1\tOpkgTun1\tprivate.invalid:443\tFixture\n")
    r=call(); assert r.returncode==75,(r.stdout,r.stderr)
    print("saved/live mismatch, mutated argv, stale applied hash, active failover, non-sole registry HOLD PASS")
    print("VLESS_ADOPTION_PREVIEW=PASS")
