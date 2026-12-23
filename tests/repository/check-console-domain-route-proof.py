#!/usr/bin/env python3
"""Actual stock list-domain CLI; narrow RCI and core transport are local fixtures.

The Go transaction is tested independently. This test proves Shell selection
and that legacy fallback receives only fresh full, unambiguous routed proof.
"""
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
HELPER = ROOT / 'components/console/scripts/vward-console-config.sh'
LIB = ROOT / 'components/runtime/lib/vward-device-profile.sh'
SRC = (Path(__file__).parent / 'check-console-config.py').read_text()
FAKE_NDMC = SRC[SRC.index('FAKE_NDMC = r"""') + len('FAKE_NDMC = r"""'):SRC.index('"""', SRC.index('FAKE_NDMC = r"""') + 20)]
BASE = 'interface Wireguard0\n!\nobject-group fqdn Mine\n    include old.example\n!\nobject-group fqdn Manual\n    include keep.example\n!\ndns-proxy\n'
ROUTE = '    route object-group Manual Wireguard0 auto\n'
GROUPS = {'Mine': {'include':['old.example']},'Manual': {'include':['keep.example']}}
ROW = {'object-group':'Manual','interface':'Wireguard0','auto':True}
BB = shutil.which('busybox')
for shell in [['sh']] + ([[str(Path(BB).absolute()),'ash']] if BB else []):
    with tempfile.TemporaryDirectory() as td:
        t=Path(td); etc=t/'etc'; (etc/'route-engine').mkdir(parents=True); (t/'state').mkdir(); (t/'root/tmp').mkdir(parents=True); (t/'part').mkdir()
        for part in ('groups','dnsproxy'): (t/'part'/f'{part}.ok').touch()
        # Some Entware builds of jq have no Oniguruma. Refuse any regex
        # builtin before delegating the production filter to the test host jq.
        real_jq=shutil.which('jq'); assert real_jq
        no_regex=t/'jq-no-regex'
        no_regex.write_text(f'''#!/usr/bin/env python3
import os,re,sys
if any(re.search(r"\\b(?:test|match|capture|scan|sub|gsub|splits)\\s*\\(",a) for a in sys.argv[1:]):sys.exit(3)
os.execv({real_jq!r},[{real_jq!r},*sys.argv[1:]])
''');no_regex.chmod(0o755)
        cfg=t/'running.cfg'; ndmc=t/'ndmc'; ndmc.write_text(FAKE_NDMC.replace('@CFG@',str(cfg))); ndmc.chmod(0o755)
        curl=t/'curl'; curl.write_text(f'''#!/bin/sh
for a;do u=$a;done
case "$u" in */rci/object-group/fqdn) k=groups;; */rci/dns-proxy) k=dnsproxy;; *) exit 7;; esac
printf '%s\\n' "$k" >> '{t}/rci.log'
[ ! -e '{t}/rci-down' ] || exit 7
if [ "$k" = groups ] && grep -qx '    include new.example' '{cfg}'; then
    jq '.Manual.include += ["new.example"]' '{t}/groups.json'; exit
fi
cat '{t}/'"$k".json
'''); curl.chmod(0o755)
        profile=t/'profile.sh'; profile.write_text(f'''. "{LIB}"
vward_profile_load() {{ VWARD_POLICY_GROUP=Mine; VWARD_TUNNEL_INTERFACE=Wireguard0; }}
vward_valid_ndm_name() {{ return 0; }}
vward_device_map() {{ :; }}
vward_map_tunnels() {{ printf 'Wireguard0 nwg0\\n'; }}
''')
        core=t/'core'; core.write_text(f'#!/bin/sh\nprintf "%s\\n" "$*" >> "{t}/core.log"\necho RESULT=changed\n');core.chmod(0o755)
        env=os.environ|{'VWARD_CONSOLE_ETC':str(etc),'VWARD_ROUTE_STATE':str(t/'state'),'VWARD_ROOT_PREFIX':str(t/'root'),'VWARD_PROFILE_LIB':str(profile),'VWARD_ADMISSION_LIB':str(ROOT/'components/runtime/lib/vward-runtime-admission.sh'),'VWARD_NDMC':str(ndmc),'VWARD_CURL_BIN':str(curl),'VWARD_JQ_BIN':str(no_regex),'VWARD_KPART':str(t/'part'),'VWARD_KCACHE':str(t/'cache'),'VWARD_KEENETIC_SLOW_LOG':str(t/'slow'),'VWARD_KEENETIC_CALLS':str(t/'calls'),'VWARD_KEENETIC_SLOWN':str(t/'slown'),'VWARD_KEENETIC_LAST':str(t/'last'),'VWARD_RCI_CALLS':str(t/'rcic'),'VWARD_CONSOLE_BACKUP_DIR':str(t/'backup'),'VWARD_CONSOLE_AUDIT_LOG':str(t/'audit'),'VWARD_CONSOLE_CACHE_DIR':str(t/'panel-cache'),'VWARD_ROUTE_CHANGE_LOCK':str(t/'change.lock'),'VWARD_CONSOLE_EDIT_LOCK':str(t/'edit.lock'),'VWARD_CORE_BIN':str(core),'VWARD_CORE_JOURNAL':str(t/'journal')}
        def log(path):return path.read_text().splitlines() if path.exists() else []
        def run(label, routes, *, full=ROUTE, groups=GROUPS, core_on=True, expect_mode='routed', expected_reads=0, status='result=changed', down=False, verified=True):
            cfg.write_text(BASE+full+'!\n'); (t/'groups.json').write_text(json.dumps(groups));(t/'dnsproxy.json').write_text(json.dumps(routes))
            for path in (t/'rci.log',t/'core.log',Path(str(cfg)+'.log'),t/'rci-down'):
                path.unlink(missing_ok=True)
            if down:(t/'rci-down').touch()
            for part in ('groups','dnsproxy'):
                mark=t/'part'/f'{part}.ok';mark.touch() if verified else mark.unlink(missing_ok=True)
            e=env|{'VWARD_CORE_BIN':str(core if core_on else t/'missing')}
            r=subprocess.run(shell+[str(HELPER),'list-domain','add','Manual','new.example'],env=e,text=True,capture_output=True,timeout=40)
            assert status in r.stdout,(shell,label,r.returncode,r.stdout,r.stderr,log(t/'rci.log'))
            c=log(t/'core.log'); native=log(Path(str(cfg)+'.log')); reads=native.count('show running-config'); writes=[x for x in native if x!='show running-config']
            if expect_mode=='detached':assert len(c)==1 and c[0].endswith('--detached add Manual new.example') and not writes,(label,c,native)
            elif expect_mode=='routed':assert len(c)==1 and c[0].endswith(' add Manual new.example') and '--detached' not in c[0] and not writes,(label,c,native)
            elif expect_mode=='shell':assert not c and writes==['object-group fqdn Manual include new.example','system configuration save'],(label,c,native)
            else:assert not c and not writes,(label,c,native)
            assert reads==expected_reads,(shell,label,reads,native,log(t/'rci.log'))
        run('narrow routed',{'route':[ROW]})
        run('narrow detached',{'route':[]},full='',expect_mode='detached')
        run('unrelated DoH text is never route evidence',{'route':[],'https':{'upstream':[{'url':'x\n    route object-group Manual Wireguard0 auto'}]}},full='',expect_mode='detached')
        run('unavailable',{'route':[ROW]},expected_reads=1,down=True)
        run('unproven',{'route':[ROW]},expected_reads=1,verified=False)
        run('missing route array',{},expected_reads=1)
        run('malformed row discarded by old converter',{'route':['broken']},expected_reads=1)
        run('ambiguous alias',{'route':[ROW|{'group':'wrong'}]},expected_reads=1)
        run('ambiguous group',{'route':[ROW]},groups=GROUPS|{'manual':{}},expected_reads=1)
        run('malformed group',{'route':[ROW]},groups=GROUPS|{'Manual':{'include':[{'unknown':'keep.example'}]}},expected_reads=1)
        # Every previously allowed ASCII character and optional wildcard is
        # accepted; description punctuation/Unicode (but not CR/LF) is fine.
        run('ASCII allowlists',{'route':[ROW|{'interface':'A_z-9.0:1'}]},groups=GROUPS|{'Other_1-A.z':{'description':'Описание: !?','include':['*.A_z-9.example']}},expect_mode='routed')
        for bad in ('Manual\n','Manuál','Manual/','Manual:'):
            run('bad group '+repr(bad),{'route':[ROW]},groups=GROUPS|{bad:{}},expected_reads=1)
        for bad in ('a.example\n','домен.example','a/example','a:example'):
            run('bad member '+repr(bad),{'route':[ROW]},groups=GROUPS|{'Manual':{'include':[bad]}},expected_reads=1)
        for bad in ('Wireguard0\n','Wireguard０','Wireguard/0','Wireguard*0'):
            run('bad route '+repr(bad),{'route':[ROW|{'interface':bad}]},expected_reads=1)
        for bad in ('line\rbreak','line\nbreak'):
            run('bad description '+repr(bad),{'route':[ROW]},groups=GROUPS|{'Manual':{'description':bad,'include':['keep.example']}},expected_reads=1)

        run('route duplicate',{'route':[ROW,ROW]},full=ROUTE+ROUTE,expect_mode='hold',expected_reads=1,status='error=router_config_unavailable')
        run('detached no core',{'route':[]},full='',core_on=False,expect_mode='hold',expected_reads=1,status='error=core_failed')
        run('routed no core',{'route':[ROW]},core_on=False,expect_mode='shell',expected_reads=1)
        run('legacy ambiguous full',{'route':[ROW]},full=ROUTE+ROUTE,core_on=False,expect_mode='hold',expected_reads=1,status='error=router_config_unavailable')
print('CONSOLE_DOMAIN_ROUTE_PROOF=PASS')
