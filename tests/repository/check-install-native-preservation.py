#!/usr/bin/env python3
"""Exercise the actual install.sh native helper against an isolated CLI model."""
import json
import os
from pathlib import Path
import subprocess
import tempfile

root=Path(__file__).resolve().parents[2]
src=(root/"install.sh").read_text()
helper=src[src.index("adaptive_snapshot() {"):src.index("# A package counts")]
base="""! $$$ Model: Viva
! $$$ Agent: Fixture
system
 hostname test
!
interface OpkgTun0
!
interface OpkgTun4
!
ip name-server 192.168.1.1:65053
ip name-server 192.168.1.2:65053 facebook.test
opkg dns-override
object-group fqdn Video
 include youtube.test
!
object-group fqdn Chat
 include whatsapp.test
!
dns-proxy
 route object-group Video OpkgTun4 auto reject
 route object-group Chat OpkgTun4 auto
!
ip route 192.0.2.0 255.255.255.0 OpkgTun4
!
ip name-server 10.1.1.1 test.example on OpkgTun4
!
"""

fake="""#!/usr/bin/env python3
import os,sys,pathlib
p=pathlib.Path(os.environ['FAKE'])
c=sys.argv[2];r=p/'running';s=p/'saved'
if c=='show running-config':
 if (p/'read-error').exists(): print('Error: unavailable');sys.exit(1)
 print(r.read_text(),end='');sys.exit()
if c=='more flash:startup-config': print(s.read_text(),end='');sys.exit()
with (p/'writes').open('a') as f:f.write(c+'\\n')
x=r.read_text()
g='object-group fqdn AdaptiveAuto\\n!\\n'
route=' route object-group AdaptiveAuto OpkgTun0 auto\\n'
if c=='object-group fqdn AdaptiveAuto':
 x=x.replace('dns-proxy\\n', g+'dns-proxy\\n')
elif c=='dns-proxy route object-group AdaptiveAuto OpkgTun0 auto':
 x=x.replace('dns-proxy\\n','dns-proxy\\n'+route)
elif c=='dns-proxy no route object-group AdaptiveAuto OpkgTun0': x=x.replace(route,'')
elif c=='no object-group fqdn AdaptiveAuto': x=x.replace(g,'')
elif c=='system configuration save': s.write_text(x)
else: sys.exit(9)
r.write_text(x)
print('message: OK')
"""

def run(name, initial, *, groups=None, dns=None, error=False, unsaved=False, lost=False, undo=False, concurrent=False, expect=()):
    with tempfile.TemporaryDirectory() as d:
        p=Path(d); (p/"running").write_text(initial); (p/"saved").write_text(base if unsaved else initial)
        (p/"writes").write_text("")
        (p/"ndmc").write_text(fake);(p/"ndmc").chmod(0o755)
        (p/"groups").write_text(groups if groups is not None else json.dumps({"Video":{"include":[{"address":"youtube.test"}]},"Chat":{"include":[{"address":"whatsapp.test"}]}}))
        (p/"dns").write_text(dns if dns is not None else json.dumps({"route":[{"object-group":"Video","interface":"OpkgTun4","auto":True,"reject":True}]}))
        if error: (p/"read-error").touch()
        sh="""set -u
        ADAPTIVE_GROUP=AdaptiveAuto TUNNEL=OpkgTun0 MADE_ADAPTIVE_GROUP=0 MADE_ADAPTIVE_ROUTE=0
        LOST="${LOST_TEST:-}"
        WORK=$FAKE
        ndm() { ndmc -c "$1" >/dev/null; }
        warn() { echo "$*"; }
        ok() { echo "$*"; }
        rci_json() { case "$1" in object-group/fqdn) cat "$FAKE/groups";;dns-proxy) cat "$FAKE/dns";;*) return 1;;esac; }
        """+helper+"\nconfigure_adaptive || exit 9\n"
        if concurrent: sh+='printf "foreign change\\n" >> "$FAKE/running"\n'
        if undo: sh+='undo_adaptive || :\n'
        r=subprocess.run(["sh","-c",sh],env=os.environ|{"FAKE":d,"PATH":d+":"+os.environ["PATH"],"LOST_TEST":"1" if lost else ""},capture_output=True,text=True,timeout=30)
        assert r.returncode==0,(name,r.stdout,r.stderr)
        got=tuple((p/"writes").read_text().splitlines())
        assert got==expect,(name,got,r.stdout,r.stderr)
        if not expect or undo and not concurrent:
            assert (p/"saved").read_text()==(base if unsaved else initial),(name,"saved foreign config changed")
        if not expect: assert (p/"running").read_text()==initial,(name,"running foreign config changed")
        if expect and not undo:
            x=(p/"running").read_text()
            assert x.replace("object-group fqdn AdaptiveAuto\n!\n","").replace(" route object-group AdaptiveAuto OpkgTun0 auto\n","")==initial
        print(name,"PASS")

create=("object-group fqdn AdaptiveAuto","dns-proxy route object-group AdaptiveAuto OpkgTun0 auto","system configuration save")
undo=("dns-proxy no route object-group AdaptiveAuto OpkgTun0","no object-group fqdn AdaptiveAuto","system configuration save")
run("clean reservation with foreign DNS and two routed lists",base,expect=create)
run("existing AdaptiveAuto reject policy",base.replace("dns-proxy\n","object-group fqdn AdaptiveAuto\n include existing.test\n!\ndns-proxy\n route object-group AdaptiveAuto OpkgTun4 auto reject\n"))
run("case-insensitive dangling native ref",base.replace("dns-proxy\n","dns-proxy\n route object-group adaptiveauto OpkgTun4 auto\n"))
run("independent RCI reservation escaped",base,groups=r'{"\u0041daptiveAuto":{}}')
run("native read error",base,error=True)
run("truncated native image",base[:-2])
run("unsaved native changes",base.replace("hostname test","hostname changed"),unsaved=True)
run("unknown native RCI schema",base,groups='{"message":"unknown"}')
run("lost tunnel",base,lost=True)
run("own exact rollback",base,undo=True,expect=create+undo)
run("concurrent edit stops rollback",base,undo=True,concurrent=True,expect=create)
# The installed configure dispatch may not invoke the old migration helpers.
configure=src[src.index("configure() {"):src.index("start_all() {")]
assert "configure_adaptive" in configure
assert all(v not in configure for v in ("stale_dns", "dead_routes", "no ip name-server","adaptive-moved"))
print("INSTALL_NATIVE_PRESERVATION=PASS")
