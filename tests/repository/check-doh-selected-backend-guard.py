#!/usr/bin/env python3
"""Real console writer, explicit desired DoH selection, no native DNS marker."""
import json,os,subprocess,tempfile,sys
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
HELPER=ROOT/'components/console/scripts/vward-console-config.sh'
with tempfile.TemporaryDirectory() as d:
 p=Path(d);etc=p/'etc';etc.mkdir();(etc/'services').mkdir();(etc/'route-engine').mkdir();(p/'tmp').mkdir()
 config=p/'running';config.write_text("""! $$$ Model: Fixture
system
!
interface Wireguard0
!
object-group fqdn Selected
 include app.example
!
object-group fqdn Manual
 include app.example
!
object-group fqdn Mixed
 include app.example
 include other.example
!
dns-proxy
 route object-group Selected Wireguard0 auto
 route object-group Manual Wireguard0 auto
 route object-group Mixed Wireguard0 auto
!
""")
 (etc/'services/enabled.tsv').write_text('app\tSelected\tauto\nother\tMixed\tauto\n')
 catalog=p/'catalog.json';catalog.write_text(json.dumps({'schema':1,'services':[{'id':'app','title':'App','category':'ai','domains':['app.example']},{'id':'other','title':'Other','category':'ai','domains':['other.example']}]}))
 nd=p/'ndmc';nd.write_text(f"""#!/bin/sh
 printf '%s\\n' "$2" >> '{p}/calls'
 case "$2" in 'show running-config')
 if [ -e '{p}/timeout' ]; then exit 124; fi
 if [ -e '{p}/slow' ]; then sleep 16; fi
 if [ -e '{p}/broken' ]; then echo "Command:: error: incomplete"; exit 0; fi
 cat '{config}';;*) echo "write tripwire"; exit 99;;esac
 """);nd.chmod(0o755)
 profile=p/'profile';profile.write_text('vward_profile_load(){ VWARD_TUNNEL_INTERFACE=Wireguard0;VWARD_POLICY_GROUP=Own;VWARD_WAN_INTERFACE=ISP;return 0; }\nvward_valid_ndm_name(){ return 0; }\n')
 e=os.environ|{'VWARD_ROOT_PREFIX':str(p),'VWARD_CONSOLE_ETC':str(etc),'VWARD_NDMC':str(nd),
 'VWARD_PROFILE_LIB':str(profile),'VWARD_ADMISSION_LIB':str(ROOT/'components/runtime/lib/vward-runtime-admission.sh'),
 'VWARD_CONSOLE_EDIT_LOCK':str(p/'edit'),'VWARD_ROUTE_CHANGE_LOCK':str(p/'change'),
 'VWARD_CONSOLE_AUDIT_LOG':str(p/'audit'),'VWARD_CONSOLE_BACKUP_DIR':str(p/'backup'),
 'VWARD_SERVICES_BUNDLED':str(catalog),'VWARD_SERVICES_FETCHED':str(p/'absent'),
 'VWARD_ROUTE_STATE':str(p/'route'),'VWARD_SNAPSHOT_RETRY':'0'}
 # Model the Entware jq build without Oniguruma: reject regex intrinsics
 # explicitly, while executing every other expression with real jq.
 import shutil
 jq=shutil.which('jq'); assert jq
 wrapper=p/'jq-no-regex';wrapper.write_text(f"""#!/bin/sh
 for arg in "$@"; do
   case "$arg" in *'test('*|*'match('*|*'capture('*|*'scan('*|*'sub('*|*'gsub('*) exit 3;; esac
 done
 exec '{jq}' "$@"
 """);wrapper.chmod(0o755)
 e['JQ']=str(wrapper)
 assert subprocess.run([str(wrapper),'-n','"abc"|test("a")'],capture_output=True).returncode==3
 def run(*a,stdin=''):
  return subprocess.run(['sh',str(HELPER),*a],env=e,input=stdin,text=True,capture_output=True,timeout=30)
 def ok(*a,stdin=''):
  r=run(*a,stdin=stdin);assert r.returncode==0,(a,r.stdout,r.stderr)
  return r.stdout
 def state():return json.loads(ok('doh-intent','show'))
 ok('doh-catalog','add','0','',stdin='https://dns.example/query\n')
 old=state()
 ok('doh-intent','bind','app','s1','wait',stdin=f"{old['catalog_revision']}:{old['token']}\n")
 current=state()
 assert not current['active'] and current['bindings']['app']['mode']=='wait'
 assert not (etc/'route-engine/domain-lists.dns/Selected').exists()
 before=config.read_bytes(); registry=(etc/'services/enabled.tsv').read_bytes()
 for a in [('domain-list-watch','Selected','1'),('domain-list','Selected','bypass'),
           ('list-domain','add','Selected','other.example'),('service','tunnel','app','Wireguard0')]:
  r=run(*a)
  assert r.returncode==75 and 'error=list_dns_active' in r.stdout,(a,r.returncode,r.stdout,r.stderr)
  assert config.read_bytes()==before and (etc/'services/enabled.tsv').read_bytes()==registry
 # A user-created unbound list with exactly the same domain is unrelated;
 # ordinary list watch still works and does not invent a binding.
 calls=p/'calls'
 before_reads=calls.read_text()
 assert 'result=changed' in ok('domain-list-watch','Manual','1')
 assert 'result=changed' in ok('domain-list-watch','Mixed','1')
 assert calls.read_text()==before_reads, "unbound or registered unselected read native"
 # Temporarily unavailable or malformed identity is never an authorization.
 for failure in ("timeout","broken") + (("slow",) if "--real-timeout" in sys.argv else ()):
  marker=p/failure;marker.touch()
  r=run('domain-list-watch','Selected','1')
  marker.unlink()
  assert r.returncode==75 and "scope_unverified" in r.stdout,(failure,r.returncode,r.stdout)
  assert config.read_bytes()==before
 # Actual verified narrow section, even when full read would fail. Verify only
 # that the guarded path requests verified-strict; C6 validates RCI shapes.
 profile.write_text(profile.read_text()+f"""\nvward_keenetic_part() {{ [ "$1 $2" = "groups verified-strict" ] || return 3; printf 'narrow\\n' >> '{p}/narrow'; sed -n '/^object-group fqdn Selected$/,/^!$/p' '{config}'; }}\n""")
 before_reads=calls.read_text()
 (p/'timeout').touch()
 r=run('domain-list-watch','Selected','1')
 (p/'timeout').unlink()
 assert r.returncode==75 and 'list_dns_active' in r.stdout,(r.stdout,r.stderr)
 assert (p/'narrow').read_text()=='narrow\n' and calls.read_text()==before_reads
 # Malformed intent cannot authorize a direct service or mapped group change.
 intent=etc/'doh-service-intents.private';saved_intent=intent.read_bytes()
 intent.write_text('broken intent\n')
 for a in [('service','tunnel','app','Wireguard0'),('domain-list-watch','Selected','1')]:
  r=run(*a); assert r.returncode==75 and 'scope_unverified' in r.stdout,(a,r.stdout)
 intent.write_bytes(saved_intent)
 # A complete actual mixed group (not an unknown or failed snapshot) is not
 # owned by the selected service solely because the registry says so.
 config.write_bytes(before.replace(b'object-group fqdn Selected\n include app.example\n',b'object-group fqdn Selected\n include app.example\n include foreign.example\n'))
 r=run('domain-list-watch','Selected','1')
 assert r.returncode==0 and 'result=changed' in r.stdout,(r.stdout,r.stderr)
 # Native group with no complete selected identity is a HOLD, not an ordinary list.
 config.write_bytes(before.replace(b'object-group fqdn Selected\n include app.example\n',b'object-group fqdn Selected\n'))
 r=run('domain-list-watch','Selected','0')
 assert r.returncode==75 and 'scope_unverified' in r.stdout,(r.stdout,r.stderr)
 config.write_bytes(before)
 # Case-folded duplicate registry identity must HOLD without a native read.
 reg=etc/'services/enabled.tsv';prior_calls=calls.read_text()
 reg.write_bytes(registry+b'app\tselected\tauto\n')
 r=run('domain-list-watch','Selected','1')
 assert r.returncode==75 and 'scope_unverified' in r.stdout and calls.read_text()==prior_calls,(r.stdout,r.stderr)
 reg.write_bytes(registry)
 conf=etc/'route-engine/domain-lists.conf'
 conf.write_text(conf.read_text().replace('watch.Selected=1\n',''))

 conf=etc/'route-engine/domain-lists.conf'
 assert 'watch.Manual=1' in conf.read_text() and 'watch.Mixed=1' in conf.read_text() and 'watch.Selected=' not in conf.read_text()
 # Stale tab cannot clear a new selection, then cannot use a route operation.
 stale=run('doh-intent','clear','app','','',stdin=f"{old['catalog_revision']}:{old['token']}\n")
 assert stale.returncode==75 and 'stale_doh_intent' in stale.stdout
 assert run('domain-list-watch','Selected','1').returncode==75
 ok('doh-intent','clear','app','','',stdin=f"{current['catalog_revision']}:{current['token']}\n")
 assert 'result=changed' in ok('domain-list-watch','Selected','1')
 assert all(x=='show running-config' for x in (p/'calls').read_text().splitlines())
 assert config.read_bytes()==before and (etc/'services/enabled.tsv').read_bytes()==registry
print('DOH_SELECTED_BACKEND_GUARD=PASS: stale service/group operations HOLD; exact unbound/manual and mixed unaffected; explicit clear restores edit; zero native writes')
