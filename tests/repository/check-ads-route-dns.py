#!/usr/bin/env python3
"""Regression: legacy reverse relay may trigger proxy-loop even with the dedicated
client and a successful pre-insertion probe. Exercise actual production script
with bounded, complete native frames and an independent API state model.
Never recreate the known loop; only exact corroborated old row is removable.
"""

import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
SCRIPT = ROOT / "components/ads-privacy-guard/scripts/vward-ads-privacy-route-dns.sh"
CLIENT = "Keenetic DNS (VWARD)"
SECRET = "https://smart.example/dns-query/TOKEN123"

FAKE_CURL = r'''#!/usr/bin/env python3
import json, sys, os
from pathlib import Path
p = Path(os.environ["FAKE_AGH"])
st = json.loads(p.read_text())
args = sys.argv[1:]
if "-K" in args: sys.stdin.read()
url = [a for a in args if a.startswith("http")][-1]
if "/rci/show/internet/status" in url:
    print(json.dumps({"internet": st.get("keenetic_dns", True), "dns-accessible": st.get("keenetic_dns", True)})); sys.exit(0)
out = args[args.index("-o") + 1]
method = args[args.index("-X") + 1] if "-X" in args else "GET"
body = json.loads(Path(args[args.index("--data-binary") + 1][1:]).read_text()) if "--data-binary" in args else {}
path = url.split("/control/", 1)[1]
if st.get("down"): sys.exit(7)
st.setdefault("calls", []).append(method + " " + path)
def ours(r): return r.startswith("[/") and r.endswith("]192.168.1.1:53")
def check():
    rows = [r for r in st["upstream_dns"] if ours(r)]
    rc = [c for c in st["clients"] if c["name"] == "Keenetic DNS (VWARD)"]
    if rows and (not rc or any(ours(u) for u in rc[0].get("upstreams", [])) or not rc[0].get("upstreams")):
        st.setdefault("violations", []).append(method + " " + path)
def save(obj=None):
    check(); p.write_text(json.dumps(st))
    reply = json.dumps(obj) if obj is not None else "OK"
    if path == "dns_info" and st.get("multi_doc"): reply += "\n" + reply
    Path(out).write_text(reply); sys.exit(0)
if path == "dns_info" and method == "GET":
    st["reads"] = st.get("reads", 0) + 1
    if st.get("race") and st["reads"] == 2:
        st["upstream_dns"].append("https://owner-added.example/dns-query")
    save({"upstream_dns": st["upstream_dns"], "upstream_dns_file":st.get("upstream_dns_file", ""), "bootstrap_dns": ["9.9.9.10"], "upstream_mode": "parallel"})
if path == "clients" and method == "GET":
    save({"clients": st["clients"] or None, "auto_clients": []})
if method != "POST": sys.exit(22)
if path == "dns_config":
    if st.get("reject_post"):
        p.write_text(json.dumps(st)); sys.exit(22)
    st["upstream_dns"] = body["upstream_dns"]
    if any(ours(r) for r in st["upstream_dns"]):
        st["keenetic_dns"] = False
        st["chain_down"] = True
    if st.get("lost_ack"):
        p.write_text(json.dumps(st)); sys.exit(22)
    save()
if path == "cache_clear": st["cache_clears"] = st.get("cache_clears", 0) + 1; save()
if path == "test_upstream_dns":
    ok = not st.get("chain_down") and any(c["name"] == "Keenetic DNS (VWARD)" for c in st["clients"])
    save({u: ("OK" if ok else "couldn't communicate") for u in body["upstream_dns"]})
ids = lambda c: {i.lower() for i in c.get("ids", [])}
if path == "clients/add":
    if any(c["name"] == body["name"] or ids(c) & ids(body) for c in st["clients"]): sys.exit(22)
    st["clients"].append(body); save()
if path == "clients/update":
    old = [c for c in st["clients"] if c["name"] == body["name"]]
    if not old or any(c is not old[0] and ids(c) & ids(body["data"]) for c in st["clients"]): sys.exit(22)
    st["clients"][st["clients"].index(old[0])] = body["data"]; save()
if path == "clients/delete":
    if not any(c["name"] == body["name"] for c in st["clients"]): sys.exit(22)
    st["clients"] = [c for c in st["clients"] if c["name"] != body["name"]]; save()
sys.exit(22)
'''

FAKE_NDMC = r'''#!/bin/sh
[ "$2" = "show running-config" ] || exit 1
[ -s "$FAKE_RC" ] || exit 1
cat "$FAKE_RC"
'''

FAKE_PROFILE = r'''
. "$REAL_PROFILE"
vward_profile_load() {
    VWARD_LAN_ADDRESS=192.168.1.1
    VWARD_LAN_SUBNET=192.168.1.0/24
    VWARD_ADGUARD_CONFIG=$FAKE_AGH_YAML
}
'''

RC_VIA_AGH = "ip name-server 192.168.1.1:65053\nip name-server 1.1.1.1 \"\" on Wireguard0\n"
RC_REST = """ip name-server 77.88.8.1 netcraze.cloud on ISP
object-group fqdn domain-list1
    description YouTube
    include ggpht.com
    include googlevideo.com
    include *.YouTube.com
    include 142.250.0.0/15
!
object-group fqdn domain-list2
    include clients3.google.com
    include chatgpt.com
!
object-group fqdn domain-list9
    include notrouted.example
!
dns-proxy
    rebind-protect auto
    route object-group domain-list1 Wireguard0 auto
    route object-group domain-list2 ISP auto
!
"""
WANT_ROW = "[/clients3.google.com/ggpht.com/googlevideo.com/youtube.com/]192.168.1.1:53"
BASE = ["https://dns.quad9.net/dns-query", "https://freedns.controld.com/p0", "[/chatgpt.com/]" + SECRET]


def fail(msg):
    raise SystemExit(f"ADS_ROUTE_DNS=FAIL: {msg}")


with tempfile.TemporaryDirectory() as tmp:
    tmp = Path(tmp)
    bindir = tmp / "bin"; bindir.mkdir()
    for name, body in (("curl", FAKE_CURL), ("ndmc", FAKE_NDMC)):
        f = bindir / name; f.write_text(body); f.chmod(0o755)
    (tmp / "profile.sh").write_text(FAKE_PROFILE)
    (tmp / "agh.yaml").write_text("dns:\n  bind_hosts:\n    - 192.168.1.1\n  port: 65053\n")
    etc = tmp / "etc"; etc.mkdir()
    auth = etc / "agh-api.auth"; auth.write_text("admin:pw\n"); auth.chmod(0o600)
    lib = (ROOT / "components/ads-privacy-guard/lib/vward-ads-privacy-common.sh").read_text()
    patched = tmp / "lib.sh"
    patched.write_text(lib.replace('case "$ads_auth_meta" in "0 -rw-------"', f'case "$ads_auth_meta" in "{os.getuid()} -rw-------"'))
    (tmp / "root/tmp").mkdir(parents=True)
    agh, rc, status = tmp / "agh.json", tmp / "rc.txt", tmp / "route-dns.status"
    env = os.environ | {
        "VWARD_ADS_LIB": str(patched), "VWARD_ADS_ETC": str(etc), "VWARD_ADS_STATE": str(tmp / "state"),
        "VWARD_ADS_LOG_DIR": str(tmp / "log"), "VWARD_ADS_JQ": shutil.which("jq"), "VWARD_ADS_CURL": str(bindir / "curl"),
        "VWARD_ADS_AGH_AUTH_FILE": str(auth), "AGH_API_BASE": "http://192.0.2.1:3001/control",
        "VWARD_ADS_DEVICE_PROFILE_LIB": str(tmp / "profile.sh"), "VWARD_NDMC": str(bindir / "ndmc"),
        "VWARD_ROUTE_DNS_STATUS": str(status), "VWARD_ROUTE_DNS_LOCK": str(tmp / "route-dns.lock"),
        "FAKE_AGH": str(agh), "FAKE_RC": str(rc), "FAKE_AGH_YAML": str(tmp / "agh.yaml"),
        "REAL_PROFILE": str(ROOT / "components/runtime/lib/vward-device-profile.sh"),
        "VWARD_ADS_CONTROL_LOCK": str(tmp / "control.lock"),
        "VWARD_ROOT_PREFIX": str(tmp / "root"), "TMPDIR": str(tmp),
        "VWARD_ADMISSION_LIB": str(ROOT / "components/runtime/lib/vward-runtime-admission.sh"),
    }
    shells = [["sh"]] + ([["busybox", "sh"]] if shutil.which("busybox") else [])

    def S():
        return json.loads(agh.read_text())

    def run(op, shell):
        r = subprocess.run([*shell, str(SCRIPT), op], env=env, text=True, capture_output=True, timeout=60)
        logs = "".join(f.read_text(errors="ignore") for f in (tmp / "log").glob("*") if f.is_file()) if (tmp / "log").is_dir() else ""
        if "TOKEN123" in r.stdout + r.stderr + logs:
            fail("the Smart DNS token must never be printed or logged")
        return r

    def st():
        return dict(l.split("=", 1) for l in status.read_text().splitlines())

    def client():
        c = [c for c in S()["clients"] if c["name"] == CLIENT]
        return c[0] if c else None

    def ours():
        return [r for r in S()["upstream_dns"] if r.endswith("]192.168.1.1:53")]

    frame = "! $$$ Model: Fixture\nsystem\n!\ninterface ISP\n!\n" + RC_VIA_AGH + RC_REST
    own_client = {"name": CLIENT, "ids": ["127.0.0.1", "192.168.1.1"], "upstreams": BASE,
                  "use_global_settings": True, "upstreams_cache_enabled": True, "upstreams_cache_size": 1048576}
    user_client = {"name": "owner", "ids": ["192.168.1.139"], "upstreams": ["9.9.9.9"]}
    for shell in shells:
        tag=shell[0]
        flag=etc / "route-dns.enabled"
        req=etc / "route-dns.requested"
        def seed(rows=None, clients=None, native=frame, **opts):
            status.unlink(missing_ok=True); flag.unlink(missing_ok=True); req.unlink(missing_ok=True)
            rc.write_text(native)
            agh.write_text(json.dumps({"upstream_dns": BASE if rows is None else rows,
                                       "clients": [] if clients is None else clients,
                                       "keenetic_dns": True, **opts}))
        def posts():
            return [x for x in S().get("calls", []) if x.startswith("POST")]
        def expect(result):
            assert st()["result"] == result, (tag, result, st(), S())
        # RED on old production code: pre-insertion probe succeeds, then the row
        # makes native DNS inaccessible, yet old on returns ROUTE_DNS=OK.
        seed(); assert run("status",shell).returncode == 0 and not req.exists() and not status.exists() and not S().get("calls")
        r=run("on", shell)
        assert r.returncode != 0 and not posts() and S()["keenetic_dns"] and not ours(), (tag,r.stdout,S())
        expect("legacy_loop_retired")
        assert not flag.exists() and req.read_text()=="1\n" and "enabled=0" in run("status",shell).stdout and "requested=1" in run("status",shell).stdout
        calls = len(S()["calls"]); run("tick",shell); assert len(S()["calls"]) == calls
        # Existing exact generated row withdrawn, foreign DoH and device policy
        # unchanged; no client recreation or deletion. A disabled path cannot
        # resurrect it on reapply, tick, or explicit on.
        seed(BASE+[WANT_ROW], [user_client,own_client]); flag.touch()
        assert run("apply", shell).returncode == 0; expect("legacy_loop_retired")
        assert S()["upstream_dns"] == BASE and S()["clients"] == [user_client,own_client]
        assert not flag.exists() and req.read_text()=="1\n", "old fallback guard still present or owner intent lost"
        assert posts() == ["POST dns_config", "POST cache_clear"]
        calls = len(S()["calls"]); run("tick",shell); assert len(S()["calls"]) == calls
        for op in ("apply", "on", "off"):
            run(op,shell); assert S()["upstream_dns"] == BASE and posts() == ["POST dns_config", "POST cache_clear"]
        expect("off"); assert not flag.exists() and req.read_text()=="0\n"
        # Off-by-default migration handles an old owned row too.
        seed(BASE+[WANT_ROW],[own_client]); assert run("tick",shell).returncode == 0; expect("off")
        assert S()["upstream_dns"] == BASE
        # Removal after native forward row was already inactivated.
        seed(BASE+[WANT_ROW],[own_client],native=frame.replace(RC_VIA_AGH,"")); assert run("tick",shell).returncode == 0
        assert S()["upstream_dns"] == BASE
        # Foreign same-port row, stale generated scope, duplicate row, custom
        # client or absent client/partial native snapshot: do not infer ownership.
        for rows,clients,native in [
          (BASE+["[/home.arpa/]192.168.1.1:53"],[own_client],frame),
          (BASE+[WANT_ROW.replace("youtube.com/", "old.example/")],[own_client],frame),
          (BASE+[WANT_ROW,WANT_ROW],[own_client],frame),
          (BASE+[WANT_ROW],[{**own_client,"upstreams":["1.1.1.1"]}],frame),
          (BASE+[WANT_ROW],[],frame),
          (BASE+[WANT_ROW],[own_client],frame.rstrip().removesuffix("!")),
        ]:
            seed(rows,clients,native); flag.touch(); assert run("apply",shell).returncode != 0; expect("legacy_cleanup_hold")
            assert S()["upstream_dns"] == rows and S()["clients"] == clients and not posts()
            assert flag.exists() and req.read_text()=="1\n", "fallback must remain suppressed until cleanup is verified"
        # Explicit off cannot report successful cleanup when the old effective
        # guard remains and the AGH backend has no configured connection.
        seed(BASE+[WANT_ROW],[own_client]); flag.touch(); auth.unlink()
        base_url=env.pop("AGH_API_BASE")
        try:
            assert run("off",shell).returncode != 0; expect("not_connected")
            assert flag.exists() and req.read_text()=="0\n" and not posts()
        finally:
            env["AGH_API_BASE"]=base_url; auth.write_text("admin:pw\n"); auth.chmod(0o600)
        # A foreign row without any earlier effective flag is not an excuse
        # to suppress unrelated fallback. A corroborated historical failed off
        # can, however, leave the exact old row but no guard; protect that case.
        seed(BASE+["[/home.arpa/]192.168.1.1:53"],[own_client]); assert run("apply",shell).returncode != 0
        expect("legacy_cleanup_hold"); assert not flag.exists() and not req.exists() and not posts()
        seed(BASE+[WANT_ROW],[own_client],reject_post=True); assert run("apply",shell).returncode != 0
        expect("legacy_cleanup_hold"); assert flag.exists() and req.read_text()=="0\n" and posts()==["POST dns_config"]
        # File-backed upstreams, concurrent edit before POST and actual backend
        # rejection must preserve untouched/foreign state; never rollback by
        # reinstating the dangerous row after a lost ACK.
        seed(BASE+[WANT_ROW],[own_client],multi_doc=True)
        assert run("apply",shell).returncode != 0 and not posts(); expect("legacy_cleanup_hold")
        seed(BASE+[WANT_ROW],[own_client],upstream_dns_file="/user/upstreams")
        assert run("apply",shell).returncode != 0 and not posts(); expect("legacy_cleanup_hold")
        seed(BASE+[WANT_ROW],[own_client],race=True)
        assert run("apply",shell).returncode != 0 and not posts(); expect("legacy_cleanup_hold")
        assert S()["upstream_dns"] == BASE+[WANT_ROW,"https://owner-added.example/dns-query"]
        seed(BASE+[WANT_ROW],[own_client],reject_post=True); flag.touch()
        assert run("off",shell).returncode != 0; expect("legacy_cleanup_hold")
        assert S()["upstream_dns"] == BASE+[WANT_ROW] and posts()==["POST dns_config"]
        assert flag.exists() and req.read_text()=="0\n", "explicit off must survive failed cleanup"
        recovered=S(); recovered["reject_post"]=False; agh.write_text(json.dumps(recovered))
        assert run("apply",shell).returncode==0; expect("off")
        assert S()["upstream_dns"]==BASE and not flag.exists() and req.read_text()=="0\n"
        seed(BASE+[WANT_ROW],[own_client],lost_ack=True)
        assert run("apply",shell).returncode == 0; expect("off")
        assert S()["upstream_dns"] == BASE and posts()==["POST dns_config", "POST cache_clear"]
        print(f"ADS_ROUTE_DNS_{tag}=PASS (loop refusal, exact withdrawal, foreign/race/ACK guards)")

print("ADS_ROUTE_DNS=PASS")
