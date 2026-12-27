#!/usr/bin/env python3
"""Real Tunnel Guard -> real console-config -> isolated native route emulator.
No WAN request, live router operation, or native FIB is asserted by this fixture.
"""
import os
import shutil
import subprocess
import tempfile
import time
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
GUARD = ROOT / "components/tunnel-guard/scripts/vward-tunnel-guard.sh"
HELPER = ROOT / "components/console/scripts/vward-console-config.sh"
LIB = ROOT / "components/runtime/lib/vward-runtime-admission.sh"
SHELLS = [["sh"]] + ([[shutil.which("busybox"), "sh"]] if shutil.which("busybox") else [])

for shell in SHELLS:
    with tempfile.TemporaryDirectory() as td:
        t = Path(td)
        for directory in ("tmp", "etc", "guard", "route", "backup", "components", "engines", "events", "policy"):
            (t / directory).mkdir()
        cfg = t / "running.cfg"
        def initial(protected):
            return """interface Wireguard0
!
interface OpkgTun1
!
interface OpkgTun2
!
object-group fqdn Strict
    include exclusive.example.test
!
object-group fqdn Ordinary
    include ordinary.example.test
!
object-group fqdn Provider
    include direct.example.test
!
dns-proxy
    route object-group Strict OpkgTun1 """ + protected + """
    route object-group Ordinary OpkgTun1 auto
    route object-group Provider ISP auto
!
"""
        cfg.write_text(initial("auto reject"))
        native_log = t / "native.log"
        ndmc = t / "ndmc"
        ndmc.write_text(f"""#!/usr/bin/env python3
from pathlib import Path
import sys
p=Path({str(cfg)!r})
log=Path({str(native_log)!r})
cmd=sys.argv[2]
with log.open('a') as f: f.write(cmd+'\\n')
lines=p.read_text().splitlines()
if cmd=='show running-config':
    # On a simulated owner edit the cached guard snapshot remains old; the
    # next writer read sees the actual newly protected route.
    print(p.read_text(),end='')
    mark=Path({str(t / "owner-edit")!r})
    if mark.exists():
        p.write_text(p.read_text().replace('Strict OpkgTun1 auto\\n','Strict OpkgTun1 auto reject\\n'))
        mark.unlink()
    moved=Path({str(t / "owner-move")!r})
    if moved.exists():
        p.write_text(p.read_text().replace('Strict OpkgTun1 auto\\n','Strict Wireguard0 auto\\n'))
        moved.unlink()
    dns=Path({str(t / "owner-dns")!r})
    if dns.exists():
        d=Path({str(t / "etc/route-engine/domain-lists.dns/Strict")!r})
        d.parent.mkdir(parents=True,exist_ok=True); d.touch(); dns.unlink()
    sys.exit(0)
if cmd=='system configuration save':sys.exit(0)
if cmd.startswith('interface ') and cmd.endswith(' down'):sys.exit(0)
if cmd.startswith('dns-proxy '):
    ws=cmd.split()[1:]
    neg=ws[:1]==['no']
    if neg:ws=ws[1:]
    if ws[:2]==['route','object-group']:
        start=lines.index('dns-proxy');end=lines.index('!',start)
        block=[x.strip() for x in lines[start+1:end]]
        if neg: block=[x for x in block if x.split()[:4]!=ws[:4]]
        else: block=[x for x in block if x.split()[:4]!=ws[:4]]+[' '.join(ws)]
        lines[start+1:end]=['    '+x for x in block]
        p.write_text('\\n'.join(lines)+'\\n')
        sys.exit(0)
print('error: unexpected simulated operation '+cmd)
sys.exit(1)
""")
        ndmc.chmod(0o700)
        profile = t / "profile.sh"
        profile.write_text("""vward_profile_load() {
    VWARD_TUNNEL_INTERFACE=Wireguard0; VWARD_TUNNEL_DEVICE=nwg0
    VWARD_WAN_DEVICE=eth3; VWARD_WAN_INTERFACE=ISP
    VWARD_POLICY_GROUP=VwardGroup; VWARD_LAN_ADDRESS=192.0.2.1
}
vward_valid_ifname() { case "$1" in ''|*[!A-Za-z0-9_.:-]*) return 1;; esac; }
vward_valid_ndm_name() { vward_valid_ifname "$1"; }
vward_device_map() { printf 'I\\tWireguard0\\twireguard\\tnwg0\\nI\\tOpkgTun1\\topkgtun\\topkgtun1\\nI\\tOpkgTun2\\topkgtun\\topkgtun2\\n'; }
vward_map_tunnels() { printf '%s\\n' "$1" | awk -F '\\t' '$1=="I" {print $2 " " $4}'; }
vward_map_vpns() { vward_map_tunnels "$1"; }
vward_interface_state() { printf 'up\\nup\\n'; }
vward_keenetic_config() { "$VWARD_NDMC" -c 'show running-config'; }
vward_note() { :; }
""")
        curl = t / "curl"
        curl.write_text("""#!/bin/sh
for url do :; done
host=${url#http://}; host=${host%%/*}
case "$*" in *"--interface eth3"*) printf "h=%s\\nip=192.0.2.1\\nloc=DE\\ncolo=FRA\\nvisit_scheme=http\\n200" "$host"; exit 0;; esac
printf 000; exit 7
""")
        curl.chmod(0o700)
        qdata = t / "summary"; q = t / "quality"
        q.write_text(f'#!/bin/sh\\ncat "{qdata}"\\n'.replace("\\n", "\n")); q.chmod(0o700)
        (t / "agents.conf").write_text("network=act\n")
        helper = t / "helper"
        helper_log = t / "helper.log"
        helper.write_text(f'#!/bin/sh\necho "$*" >> "{helper_log}"\nexec {" ".join(shell)} "{HELPER}" "$@"\n')
        helper.chmod(0o700)
        (t / "engines/tunnels.tsv").write_text("v1\tOpkgTun1\nv2\tOpkgTun2\n")
        env = os.environ | {
            "VWARD_PROFILE_LIB": str(profile), "VWARD_ADMISSION_LIB": str(LIB),
            "VWARD_COMPONENT_STATE": str(t / "components"), "VWARD_ROOT_PREFIX": str(t),
            "VWARD_AGENTS_CONF": str(t / "agents.conf"), "VWARD_TUNNEL_HEALTH_STATE": str(t / "health"),
            "VWARD_TUNNEL_GUARD_DIR": str(t / "guard"), "VWARD_TUNNEL_GUARD_LOG": str(t / "guard.log"),
            "VWARD_TUNNEL_GUARD_LOCK": str(t / "guard.lock"), "VWARD_ETC": str(t / "etc"),
            "VWARD_CONSOLE_ETC": str(t / "etc"), "VWARD_CONSOLE_BACKUP_DIR": str(t / "backup"),
            "VWARD_CONSOLE_AUDIT_LOG": str(t / "audit.log"), "VWARD_ROUTE_STATE": str(t / "route"),
            "VWARD_ROUTE_CHANGE_LOCK": str(t / "change.lock"), "VWARD_POLICY_STATE": str(t / "policy"),
            "VWARD_TUNNEL_QUALITY_BIN": str(q), "VWARD_CONSOLE_CONFIG_BIN": str(helper), "VWARD_NDMC": str(ndmc),
            "VWARD_CURL_BIN": str(curl), "VWARD_CORE_BIN": str(t / "no-go"),
            "VWARD_CORE_JOURNAL": str(t / "no-journal"), "VWARD_TUNNEL_GUARD_STATE": str(t / "guard/state"),
            "VWARD_VLESS_ETC": str(t / "engines"), "VWARD_AWG_ETC": str(t / "no-awg"),
            "VWARD_AWG_ENGINE_BIN": str(t / "no-awg"), "VWARD_VLESS_ENGINE_BIN": str(t / "no-vless"),
            "VWARD_SENTINEL_EVENTS": str(t / "events"), "VWARD_TUNNEL_QUALITY_DIR": str(t / "no-quality-map"),
            "VWARD_TUNNEL_AUTO_STATE": str(t / "auto"), "VWARD_TUNNEL_BAD": str(t / "bad"),
            "VWARD_TUNNEL_WOULD": str(t / "would"),
        }
        def routes(g):
            return [x.strip() for x in cfg.read_text().splitlines() if x.strip().startswith("route object-group " + g + " ")]
        def guard(status="UP", alt=True):
            (t / "health").write_text(f"STATUS={status}\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={int(time.time())}\nCONFIG_STATE=up\n")
            qdata.write_text("Wireguard0\tnwg0\t0\t90\t10\t30\t0\t90\t20\t100\t0\n"
                             "OpkgTun1\topkgtun1\t100\t-\t0\t30\t100\t-\t-\t0\t2\n"
                             + ("OpkgTun2\topkgtun2\t0\t60\t10\t30\t0\t60\t4\t100\t0\n" if alt else ""))
            p = subprocess.run(shell + [str(GUARD)], env=env, text=True, capture_output=True, timeout=30)
            assert p.returncode == 0, (shell, p.stdout, p.stderr)
            return p.stdout
        p = guard()
        print(f"observed {shell}: {p.strip()}; Strict={routes('Strict')}; Ordinary={routes('Ordinary')}")
        assert routes("Strict") == ["route object-group Strict OpkgTun1 auto reject"], "automatic guard downgraded or moved exclusive route"
        assert routes("Ordinary") == ["route object-group Ordinary OpkgTun2 auto"], "ordinary fallback stopped working"
        assert routes("Provider") == ["route object-group Provider ISP auto"]
        assert "domain-list Strict" not in helper_log.read_text()
        assert "domain-list Ordinary OpkgTun2" in helper_log.read_text()
        print(f"PASS {shell}: reject protected, ordinary move, provider unaffected")
        # Already-planned automatic move: the owner adds reject after the
        # guard snapshot. The writer must refuse under CHANGE using fresh data.
        cfg.write_text(initial("auto")); (t / "owner-edit").touch()
        native_log.write_text(""); helper_log.write_text("")
        (t / "guard/lists-fallback").unlink(missing_ok=True)
        guard()
        assert routes("Strict")==["route object-group Strict OpkgTun1 auto reject"], "writer boundary failed to preserve new reject"
        assert "domain-list Strict OpkgTun2" in helper_log.read_text(), "test did not reach actual writer"
        assert "dns-proxy route object-group Strict OpkgTun2" not in native_log.read_text()
        assert routes("Ordinary")==["route object-group Ordinary OpkgTun2 auto"]
        print(f"PASS {shell}: exact owner edit between scheduling and writer, no protected mutation")
        cfg.write_text(initial("auto")); (t / "owner-move").touch()
        native_log.write_text(""); helper_log.write_text("")
        (t / "guard/lists-fallback").unlink(missing_ok=True)
        guard()
        assert routes("Strict")==["route object-group Strict Wireguard0 auto"], "stale scheduler overrode owner's new interface"
        assert "domain-list Strict OpkgTun2" in helper_log.read_text()
        assert "dns-proxy route object-group Strict OpkgTun2" not in native_log.read_text()
        print(f"PASS {shell}: stale scheduler does not override owner tunnel change")
        # Reject-only, reversed options and ambiguous multiple rows must all
        # remain untouched by the automatic scheduler and direct guard writer.
        def direct():
            return subprocess.run(shell + [str(HELPER), "domain-list", "Strict", "OpkgTun2"],
                                  env=env | {"VWARD_TUNNEL_BY_GUARD":"1","VWARD_GUARD_EXPECTED_FROM":"OpkgTun1","VWARD_SAVE_LATER":"1"},
                                  capture_output=True,text=True,timeout=30)
        for opts in ("reject","reject auto","auto reject","auto\n    route object-group Strict OpkgTun2 auto reject","unexpected"):
            cfg.write_text(initial(opts)); before=routes("Strict")
            native_log.write_text(""); helper_log.write_text("")
            (t / "guard/lists-fallback").unlink(missing_ok=True)
            guard()
            assert routes("Strict")==before and "domain-list Strict" not in helper_log.read_text(), opts
            r=direct()
            assert r.returncode==75 and "error=tunnel_route_policy_unverified" in r.stdout, (opts,r)
            assert routes("Strict")==before and "dns-proxy route object-group Strict" not in native_log.read_text(), opts
        print(f"PASS {shell}: 5 non-AUTO route images, scheduler and writer HOLD")
        # A mixed old scheduler/new writer lacks source evidence.
        cfg.write_text(initial("auto")); native_log.write_text("")
        p=subprocess.run(shell+[str(HELPER),"domain-list","Strict","OpkgTun2"],
                         env=env|{"VWARD_TUNNEL_BY_GUARD":"1","VWARD_GUARD_EXPECTED_FROM":""},
                         capture_output=True,text=True,timeout=30)
        assert p.returncode==75 and "error=tunnel_route_policy_unverified" in p.stdout, p
        assert routes("Strict")==["route object-group Strict OpkgTun1 auto"]
        assert "dns-proxy route object-group Strict" not in native_log.read_text()
        print(f"PASS {shell}: old scheduler without origin proof holds")
        # Ordinary automatic and manual VPN->VPN retarget remain functional.
        for mode in ("1","0"):
            cfg.write_text(initial("auto"))
            p=subprocess.run(shell+[str(HELPER),"domain-list","Strict","OpkgTun2"],
                              env=env|{"VWARD_TUNNEL_BY_GUARD":mode,"VWARD_GUARD_EXPECTED_FROM":"OpkgTun1"}, capture_output=True,text=True,timeout=30)
            assert p.returncode==0 and routes("Strict")==["route object-group Strict OpkgTun2 auto"], p
        print(f"PASS {shell}: ordinary manual and automatic VPN retarget unchanged")
        cfg.write_text(initial("auto")); native_log.write_text("")
        (t / "owner-dns").touch()
        p=direct()
        assert p.returncode==75 and "error=tunnel_route_policy_unverified" in p.stdout, p
        assert routes("Strict")==["route object-group Strict OpkgTun1 auto"]
        assert "dns-proxy route object-group Strict" not in native_log.read_text()
        (t / "etc/route-engine/domain-lists.dns/Strict").unlink()
        print(f"PASS {shell}: late DNS selection retained under CHANGE")
        # Command dispatch itself: actual core route transaction is covered
        # by Go listops tests. This boundary fixture asserts argv and the
        # absence of fallback native commands after a core HOLD.
        cfg.write_text(initial("auto")); native_log.write_text("")
        core=t/"core"; core_log=t/"core.log"
        core.write_text(f'#!/bin/sh\nprintf "%s\\n" "$*" > "{core_log}"\nprintf "RESULT=refused\\nWHY=exclusive route appeared in authoritative read\\n"\n')
        core.chmod(0o700)
        p=subprocess.run(shell+[str(HELPER),"domain-list","Strict","OpkgTun2"],
                         env=env|{"VWARD_TUNNEL_BY_GUARD":"1","VWARD_GUARD_EXPECTED_FROM":"OpkgTun1","VWARD_CORE_BIN":str(core)},
                         capture_output=True,text=True,timeout=30)
        assert p.returncode!=0 and "error=core_refused" in p.stdout, p
        assert core_log.read_text().strip()==f"list --journal {t / 'no-journal'} retarget-auto OpkgTun1 OpkgTun2 Strict"
        assert routes("Strict")==["route object-group Strict OpkgTun1 auto"]
        assert "dns-proxy route object-group Strict OpkgTun2" not in native_log.read_text()
        print(f"PASS {shell}: guard dispatch uses retarget-auto; Go HOLD does not enter Shell fallback")
        # Installed old core does not recognize this new guard-only command.
        # Refusal/usage must never attempt an unqualified legacy retarget or a Shell write.
        cfg.write_text(initial("auto")); native_log.write_text("")
        core.write_text(f'#!/bin/sh\nprintf "%s\\n" "$*" > "{core_log}"\nprintf "usage: unsupported operation\\n" >&2\nexit 64\n')
        core.chmod(0o700)
        p=subprocess.run(shell+[str(HELPER),"domain-list","Strict","OpkgTun2"],
                         env=env|{"VWARD_TUNNEL_BY_GUARD":"1","VWARD_GUARD_EXPECTED_FROM":"OpkgTun1","VWARD_CORE_BIN":str(core)},
                         capture_output=True,text=True,timeout=30)
        assert p.returncode!=0 and "error=core_failed" in p.stdout, p
        assert core_log.read_text().strip()==f"list --journal {t / 'no-journal'} retarget-auto OpkgTun1 OpkgTun2 Strict"
        assert routes("Strict")==["route object-group Strict OpkgTun1 auto"]
        assert "dns-proxy route object-group Strict OpkgTun2" not in native_log.read_text()
        print(f"PASS {shell}: old-core unsupported guarded operation fails closed")
        # An ordinary auto policy can still fail open when the *default*
        # interface fails and no independent alternative answers. Do not
        # mistake the firmware's already-defined behavior for a new defect.
        cfg.write_text(initial("auto").replace("Strict OpkgTun1 auto","Strict Wireguard0 auto"))
        (t / "guard/lists-fallback").unlink(missing_ok=True)
        (t / "guard/state").write_text(f"MODE=AUTO\nDOWN_SINCE={int(time.time())-600}\n")
        (t / "events/nwg0.down").write_text(f"{int(time.time())-300}\n")
        native_log.write_text("")
        p=guard("DOWN",False)
        assert "ACTION=FAILOPEN_DOWN" in p and "interface Wireguard0 down" in native_log.read_text(), (p,native_log.read_text())
        print(f"PASS {shell}: existing ordinary auto fail-open retained")
print("AGENT_PROTECTED_FALLBACK=PASS")
