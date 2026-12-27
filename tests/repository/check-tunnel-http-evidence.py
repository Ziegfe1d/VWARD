#!/usr/bin/env python3
"""Finite status evidence, using real guard entrypoint and health decision block."""
from pathlib import Path
from curl_turn_fixture import curl_turn_fixture
import os, subprocess, tempfile, time
ROOT=Path(__file__).resolve().parents[2]
QUALITY=ROOT/'components/tunnel-guard/scripts/vward-tunnel-quality.sh'
GUARD=ROOT/'components/tunnel-guard/scripts/vward-tunnel-guard.sh'
HEALTH=ROOT/'components/tunnel-guard/scripts/vward-tunnel-health.sh'
with tempfile.TemporaryDirectory() as td:
    t=Path(td); (t/'etc').mkdir(); (t/'state').mkdir(); (t/'events').mkdir()
    (t/'profile').write_text(curl_turn_fixture() + 'vward_profile_load(){ VWARD_TUNNEL_INTERFACE=OpkgTun0; VWARD_TUNNEL_DEVICE=opkgtun0; VWARD_WAN_DEVICE=eth3; }; vward_interface_state(){ printf "up\\nup\\nup\\n0\\n"; }; vward_keenetic_config(){ echo "interface OpkgTun0"; echo "!"; }; vward_valid_ifname(){ return 0; }\n')
    (t/'admission').write_text('vward_component_gate(){ :; }; vward_admission_enter(){ :; }; vward_admission_leave(){ :; }; vward_agent_engine(){ return 1; }; vward_note(){ :; }\n')
    (t/'curl').write_text('''#!/bin/sh
[ -z "$TEST_CALLS" ] || echo 1 >> "$TEST_CALLS"
case "$*" in *"--interface eth3"*) code=$WAN ;; *) code=$VPN ;; esac
for arg do url=$arg; done
case "$*" in *time_starttransfer*) suffix=:0.1;; *) suffix=;; esac
scheme=${url%%://*}; host=${url#*://}; host=${host%%/*}
case "$code" in mixed) case "$host" in 1.1.1.1) code=timeout;; *) code=301;; esac;; retryok) case "$host" in 1.1.1.1) code=301;; *) code=200;; esac;; postkick) if [ -f "$KICKED" ]; then code=301; else code=timeout; fi;; esac
case "$code" in timeout) printf '\n000%s' "$suffix"; exit 28;; crash) exit 139;; bus) exit 138;; portal) printf 'login\n200'; exit 0;; wronghost) printf 'h=wrong.invalid\nip=192.0.2.1\nloc=DE\ncolo=FRA\nvisit_scheme=http\n200'; exit 0;; 200) printf 'h=%s\nip=192.0.2.1\nloc=DE\ncolo=FRA\nvisit_scheme=%s\n200%s' "$host" "$scheme" "$suffix"; exit 0;; *) printf '\n%s%s' "$code" "$suffix"; exit 0;; esac
'''); (t/'curl').chmod(0o700)
    (t/'ndmc').write_text(f'#!/bin/sh\necho "$*" >> "{t}/ndmc.log"\n'); (t/'ndmc').chmod(0o700)
    env=os.environ|{'VWARD_TLS_BROKEN_FLAG':str(t/'tls.broken'),'VWARD_PROFILE_LIB':str(t/'profile'),'VWARD_ADMISSION_LIB':str(t/'admission'),'VWARD_TUNNEL_GUARD_DIR':str(t/'state'),'VWARD_TUNNEL_HEALTH_STATE':str(t/'health'),'VWARD_TUNNEL_GUARD_LOG':str(t/'log'),'VWARD_TUNNEL_GUARD_LOCK':str(t/'lock'),'VWARD_SENTINEL_EVENTS':str(t/'events'),'VWARD_ETC':str(t/'etc'),'VWARD_CURL_BIN':str(t/'curl'),'VWARD_NDMC':str(t/'ndmc'),'VWARD_TUNNEL_QUALITY_BIN':str(t/'missing'),'VWARD_CONSOLE_CONFIG_BIN':str(t/'missing'),'VWARD_TUNNEL_BAD':str(t/'bad'),'VWARD_TUNNEL_WOULD':str(t/'would')}
    now=int(time.time()); (t/'health').write_text(f'STATUS=DOWN\nHTTP_EVIDENCE_VERSION=2\nLAST_CHECK={now}\nCONFIG_STATE=up\n'); (t/'events/opkgtun0.down').write_text(str(now-300)+'\n')
    cases=[('200','301','HOLD_WG_UNVERIFIED',False),('200','403','HOLD_WG_UNVERIFIED',False),('200','503','HOLD_WG_UNVERIFIED',False),('200','crash','HOLD_WG_UNVERIFIED',False),('200','portal','HOLD_WG_UNVERIFIED',False),('200','wronghost','HOLD_WG_UNVERIFIED',False),('portal','timeout','HOLD_WAN_UNVERIFIED',False),('301','timeout','HOLD_WAN_UNVERIFIED',False),('mixed','timeout','HOLD_WAN_UNVERIFIED',False),('200','mixed','HOLD_WG_UNVERIFIED',False),('retryok','retryok','ABORT_WG_RECOVERED',False),('timeout','timeout','HOLD_WAN_DOWN',False),('200','200','ABORT_WG_RECOVERED',False),('200','timeout','FAILOPEN_DOWN',True)]
    for wan,vpn,expected,write in cases:
        (t/'state/state').write_text(f'MODE=AUTO\nDOWN_STREAK=2\nDOWN_SINCE={now-600}\nFAILOPEN_ACTIVE=0\nLAST_ACTION=KEEP_UP\n'); (t/'ndmc.log').unlink(missing_ok=True)
        r=subprocess.run(['sh',str(GUARD)],env=env|{'WAN':wan,'VPN':vpn},text=True,capture_output=True,timeout=8)
        assert r.returncode==0,(wan,vpn,r)
        assert r.stdout.splitlines()[0]=='ACTION='+expected,(wan,vpn,expected,r.stdout,r.stderr)
        assert ('interface OpkgTun0 down' in (t/'ndmc.log').read_text() if (t/'ndmc.log').exists() else False)==write,(wan,vpn,r.stdout)
    # A formerly disabled tunnel can be tested after the owner's existing policy, but UNKNOWN
    # must not mark it recovered or switch it back off. A post-kick UNKNOWN also holds.
    (t/'state/state').write_text('MODE=AUTO\nDOWN_STREAK=0\nFAILOPEN_ACTIVE=1\nLAST_RECOVERY_TEST=0\nLAST_ACTION=STAY_DOWN\n'); (t/'ndmc.log').unlink(missing_ok=True)
    r=subprocess.run(['sh',str(GUARD)],env=env|{'WAN':'200','VPN':'301','VWARD_GUARD_KICK_WAIT':'0'},text=True,capture_output=True,timeout=8)
    assert r.stdout.splitlines()[0]=='ACTION=RECOVERY_UNVERIFIED' and 'interface OpkgTun0 down' not in (t/'ndmc.log').read_text(),r
    assert 'FAILOPEN_ACTIVE=1' in (t/'state/state').read_text()
    with (t/'admission').open('a') as f:f.write('vward_agent_engine(){ echo vless; return 0; }; vward_agent_ask(){ : > "$KICKED"; }\n')
    (t/'state/state').write_text(f'MODE=AUTO\nDOWN_STREAK=2\nDOWN_SINCE={now-600}\nFAILOPEN_ACTIVE=0\nLAST_ACTION=KEEP_UP\n'); (t/'ndmc.log').unlink(missing_ok=True)
    r=subprocess.run(['sh',str(GUARD)],env=env|{'WAN':'200','VPN':'postkick','KICKED':str(t/'kicked'),'VWARD_GUARD_KICK_WAIT':'0'},text=True,capture_output=True,timeout=8)
    assert r.stdout.splitlines()[0]=='ACTION=HOLD_WG_UNVERIFIED' and (t/'kicked').exists(),r
    assert not (t/'ndmc.log').exists() or 'interface OpkgTun0 down' not in (t/'ndmc.log').read_text(),r
    print(f'TUNNEL_GUARD_HTTP_EVIDENCE=PASS cases={len(cases)+2}')
    with (t/'profile').open('a') as f:
        f.write('ip(){ printf "7: opkgtun0 inet 198.18.0.1/30\\n"; }; vward_device_map(){ :; }; vward_map_vpns(){ echo "OpkgTun0 opkgtun0"; }\n')
    net=t/'net/opkgtun0'; net.mkdir(parents=True); (net/'carrier').write_text('1\n'); (net/'flags').write_text('0x1\n')
    engine=t/'engine'; engine.mkdir(); (engine/'tunnels.tsv').write_text('0\tOpkgTun0\n')
    env|={'VWARD_SYSFS_NET':str(net.parent),'VWARD_TUNNEL_HEALTH_DIR':str(t/'healthdir'),'VWARD_TUNNEL_HEALTH_LOG':str(t/'healthlog'),'VWARD_TUNNEL_HEALTH_LOCK':str(t/'healthlock'),'VWARD_TUNNEL_QUALITY_DIR':str(t/'quality'),'VWARD_VLESS_ETC':str(engine),'VWARD_TUNNEL_SPEED_FILE':str(t/'nospeed')}
    health_cases=[('200','UP',0),('timeout','DEGRADED',1),('301','UNKNOWN',1),('portal','UNKNOWN',1),('crash','UNKNOWN',1),('timeout','DOWN',2),('200','RECOVERING',0),('200','UP',0)]
    # Full entrypoint in isolated sysfs/profile and fake GET; no live routes or traffic.
    for code,status,count in health_cases:
        r=subprocess.run(['sh',str(HEALTH)],env=env|{'VPN':code,'WAN':'200'},text=True,capture_output=True,timeout=8)
        facts=dict(l.split('=',1) for l in (t/'healthdir/state').read_text().splitlines())
        assert r.returncode==0 and facts['STATUS']==status and int(facts['FAIL_COUNT'])==count,(code,status,count,facts,r)
    print(f'TUNNEL_HEALTH_HTTP_EVIDENCE=PASS cases={len(health_cases)}')
    quality_cases=[('200','0','1','0'),('200','0','2','0'),('301','-','0','0'),('200','0','1','0'),('portal','-','0','0'),('timeout','100','0','1'),('crash','-','0','0'),('timeout','100','0','1')]
    # Simulate the documented recovery when the crash TTL expires before the next sample.
    for code,loss,ok,bad in quality_cases:
        marker=t/'quality/curl-opkgtun0.broken'
        if marker.exists(): os.utime(marker,(now-3700,now-3700))
        r=subprocess.run(['sh',str(QUALITY)],env=env|{'VPN':code,'WAN':'200'},text=True,capture_output=True,timeout=8)
        q=subprocess.run(['sh',str(QUALITY),'summary'],env=env,text=True,capture_output=True,timeout=8)
        data=q.stdout.strip().split('\t'); assert r.returncode==q.returncode==0 and len(data)==13,(code,r,q)
        assert (data[2],data[4],data[10])==(loss,ok,bad),(code,data,loss,ok,bad)
    calls=t/'calls'
    for mode in ('crash','bus'):
        marker=t/'quality/curl-opkgtun0.broken';marker.unlink(missing_ok=True);calls.unlink(missing_ok=True)
        (t/'tls.broken').touch()
        for _ in range(2):
            subprocess.run(['sh',str(QUALITY)],env=env|{'VPN':mode,'WAN':'200','TEST_CALLS':str(calls)},check=True,timeout=8)
            assert calls.read_text().splitlines()==['1'],calls.read_text()
            q=subprocess.run(['sh',str(QUALITY),'summary'],env=env,capture_output=True,text=True,check=True)
            assert q.stdout.split('\t')[2]=='-',q
        marker.unlink();(t/'tls.broken').unlink()
    for url,code,loss in [('https://1.1.1.1/cdn-cgi/trace','200','0'),('http://1.0.0.1/cdn-cgi/trace','200','0'),('http://custom.example/generate_204','204','0'),('http://custom.example/generate_204','301','-')]:
        r=subprocess.run(['sh',str(QUALITY)],env=env|{'VPN':code,'WAN':'200','VWARD_QUALITY_HTTP_TARGET':url},text=True,capture_output=True,timeout=8)
        q=subprocess.run(['sh',str(QUALITY),'summary'],env=env,text=True,capture_output=True,timeout=8)
        data=q.stdout.strip().split('\t'); assert r.returncode==q.returncode==0 and data[2]==loss,(url,code,r,q)
    print(f'TUNNEL_QUALITY_HTTP_EVIDENCE=PASS cases={len(quality_cases)+4}')
    # File-by-file update: old green/red health is not admissible before a fresh sample.
    for status in ('UP','DOWN'):
        (t/'health').write_text(f'STATUS={status}\nLAST_CHECK={now}\nCONFIG_STATE=up\n')
        (t/'state/state').write_text(f'MODE=AUTO\nDOWN_STREAK=2\nDOWN_SINCE={now-600}\nFAILOPEN_ACTIVE=0\nLAST_ACTION=KEEP_UP\n'); (t/'ndmc.log').unlink(missing_ok=True); (t/'kicked').unlink(missing_ok=True)
        r=subprocess.run(['sh',str(GUARD)],env=env|{'VPN':'timeout','WAN':'200','KICKED':str(t/'kicked')},text=True,capture_output=True,timeout=8)
        assert r.stdout.splitlines()[0]=='ACTION=UNKNOWN_HEALTH' and not (t/'ndmc.log').exists() and not (t/'kicked').exists(),r
        (t/'healthdir/state').write_text(f'STATUS={status}\nFAIL_COUNT=9\nOK_COUNT=23\n')
        r=subprocess.run(['sh',str(HEALTH)],env=env|{'VPN':'301','WAN':'200'},text=True,capture_output=True,timeout=8)
        facts=dict(l.split('=',1) for l in (t/'healthdir/state').read_text().splitlines())
        assert r.returncode==0 and facts['STATUS']=='UNKNOWN' and facts['HTTP_EVIDENCE_VERSION']=='2' and facts['FAIL_COUNT']==facts['OK_COUNT']=='0',(status,facts,r)
    samples=t/'quality/samples.tsv'; historic=''.join(f'{now-i}\t{name}\t{dev}\t0\t25\n' for i in (0,1) for name,dev in [('OpkgTun0','opkgtun0'),('Wireguard0','nwg0')]); samples.write_text(historic)
    def summary():
        q=subprocess.run(['sh',str(QUALITY),'summary'],env=env,text=True,capture_output=True,timeout=8)
        assert q.returncode==0,q
        return {row.split('\t')[0]:row.split('\t') for row in q.stdout.splitlines()}
    q=summary(); assert q['OpkgTun0'][2]=='-' and q['OpkgTun0'][4]=='0' and q['OpkgTun0'][5]=='0' and q['Wireguard0'][2]=='0' and q['Wireguard0'][4]=='2',q
    for code,loss,streak in [('200','0','1'),('301','-','0')]:
        subprocess.run(['sh',str(QUALITY)],env=env|{'VPN':code,'WAN':'200'},text=True,capture_output=True,timeout=8,check=True)
        q=summary(); assert q['OpkgTun0'][2]==loss and q['OpkgTun0'][4]==streak and q['Wireguard0'][4]=='2',q
        assert samples.read_text().startswith(historic),samples.read_text()
    print('TUNNEL_HTTP_MIGRATION=PASS cases=7 raw_history_preserved=yes native_ping_preserved=yes')

# Exercise the SAME curl stand-in that the privileged router emulator uses,
# through the production probe pair. Its -o - and -w escape semantics must
# match curl: a known trace on stdout, a newline before the HTTP status, and
# a transport failure with 000 (otherwise the product correctly sees unknown).
import re
with tempfile.TemporaryDirectory() as td:
    t=Path(td)
    fixture=t/'emu'; fixture.mkdir()
    original=(ROOT/'tests/perf/emulator/fakes/curl').read_text()
    fake=t/'curl'; fake.write_text(original.replace('/emu/',str(fixture)+'/')); fake.chmod(0o700)
    guard=GUARD.read_text()
    pieces=[]
    for name in ('trace_reply_ok','probe_iface','probe_pair'):
        m=re.search(r'^'+name+r'\(\)\n\{\n.*?^\}\n',guard,re.M|re.S)
        assert m,name
        pieces.append(m.group(0))
    code='\n'.join(pieces)+'\nprobe_pair nwg1\n'
    env=os.environ|{'VWARD_CURL_BIN':str(fake)}
    healthy=subprocess.run(['sh','-c',code],env=env,cwd=t,text=True,capture_output=True,timeout=8)
    assert healthy.returncode==0,healthy
    assert not (t/'-').exists()
    (fixture/'fault-tunnel').touch()
    failed=subprocess.run(['sh','-c',code],env=env,cwd=t,text=True,capture_output=True,timeout=8)
    assert failed.returncode==1,failed
    print('EMULATOR_REAL_PROBE_EVIDENCE=PASS cases=2')
