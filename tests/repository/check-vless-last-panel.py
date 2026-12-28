#!/usr/bin/env python3
"""Authenticated CGI explicit preview, stale confirmation guard, paused UI controls."""
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
CGI=ROOT/"web/cgi-bin/api.cgi"
JS=(ROOT/"web/assets/vward-console.js").read_text()
TOKEN="a"*64
with tempfile.TemporaryDirectory() as d:
    t=Path(d); etc=t/"etc";etc.mkdir()
    (t/"root/tmp").mkdir(parents=True)
    (t/"profile.sh").write_text("vward_profile_load(){ return 1; }\nvward_setup_values(){ return 1; }\n")
    helper=t/"helper"
    helper.write_text(f"""#!/bin/sh
echo "$*" >> "{t}/calls"
case "$1" in
vless-last-preview)
  printf 'info.revision={TOKEN}\\ninfo.groups=0\\ninfo.exclusive=0\\ninfo.nonexclusive=0\\ninfo.other_dependencies=0\\ninfo.owner=999:123\\ninfo.config_sha=private_must_not_return\\nresult=adoption_preview\\n';;
tunnel-delete) echo result=changed;;
*) echo error=invalid_operation;;
esac
""")
    helper.chmod(0o700)
    env=os.environ|{"JQ":shutil.which("jq"),"VWARD_ROOT_PREFIX":str(t/"root"),"VWARD_ADMISSION_LIB":str(ROOT/"components/runtime/lib/vward-runtime-admission.sh"),"VWARD_PROFILE_LIB":str(t/"profile.sh"),"VWARD_CONSOLE_AUTH_CONF":str(t/"auth.none"),"VWARD_CONSOLE_CONFIG_BIN":str(helper),"VWARD_CONSOLE_ETC":str(etc),"VWARD_DEVICE_CONFIG":str(etc/"device.conf"),"HTTP_X_VWARD_REQUEST":"console","CONTENT_TYPE":"application/x-www-form-urlencoded","HTTP_HOST":"192.168.1.1"}
    def request(body=None,action="tunnel-conf",guard=True):
        e=env|{"QUERY_STRING":"action="+action,"REQUEST_METHOD":"POST" if body is not None else "GET","CONTENT_LENGTH":str(len(body or ""))}
        if not guard:e["HTTP_X_VWARD_REQUEST"]=""
        r=subprocess.run(["sh",str(CGI)],env=e,input=body or "",capture_output=True,text=True,timeout=45)
        assert r.returncode==0,(r.stdout,r.stderr)
        return json.loads(r.stdout.split("\n\n",1)[1])
    r=request("op=adoption-preview&name=OpkgTun0",guard=False);assert r.get("error")=="request_guard_failed" and not (t/"calls").exists(),r
    r=request("op=adoption-preview&name=OpkgTun0");assert r=={"ok":True,"revision":TOKEN,"groups":0,"exclusive":0,"nonexclusive":0,"other_dependencies":0},r
    base=(t/"calls").read_text()
    r=request("op=adoption-preview&name=Wireguard0");assert r.get("error")=="invalid_tunnel" and (t/"calls").read_text()==base,r
    r=request("op=delete&name=OpkgTun0&target=pause&revision="+TOKEN);assert r.get("error")=="confirmation_required" and (t/"calls").read_text()==base,r
    r=request("op=delete&name=OpkgTun0&target=pause&confirm=TUNNEL_DELETE&revision=bad");assert r.get("error")=="last_tunnel_stale" and (t/"calls").read_text()==base,r
    r=request("op=delete&name=OpkgTun0&target=pause&confirm=TUNNEL_DELETE&revision="+TOKEN);assert r.get("ok") and (t/"calls").read_text().endswith("tunnel-delete OpkgTun0 pause "+TOKEN+"\n"),r
    # Metadata from durable paused receipt only, not a new preview per render.
    paused=etc/"first-tunnel.paused";paused.mkdir(mode=0o700)
    for k,v in (("kind","vless"),("operation","vless-pause"),("last-delete","OpkgTun0"),("receipt","device=opkgtun0"),("token",TOKEN)):
        (paused/k).write_text(v+"\n")
    r=request(action="config-data");assert r.get("last_vpn_kind")=="vless" and r.get("last_vpn_paused")=="OpkgTun0" and r.get("last_vpn_resume")==TOKEN,r
    paused.rename(etc/"first-tunnel.pending")
    (etc/"first-tunnel.pending/operation").write_text("vless-delete\n")
    r=request(action="config-data");assert r.get("last_vpn_pending")=="OpkgTun0" and r.get("last_vpn_operation")=="delete" and r.get("last_vpn_retry")==TOKEN,r
    print("CGI explicit preview, no private fields, confirmation/revision guards and paused retry metadata PASS")
a=JS.index("function tunnelDeleteHtml(");b=JS.index("\nfunction tunnelManagePanel",a)
harness=r'''
const assert=require("node:assert/strict");let routes=0;let confirm=null;let S={vlessLast:null,lists:true};
const st=()=>({wg:{interfaces:[{name:"OpkgTun0",type:"opkgtun"}]}}), cfg=()=>({}),cfgOk=()=>true,
 routeSummary=()=>({listsOf:()=>routes?["protected"]:[],netsOf:()=>0}),vlessOf=()=>true,confirmBox=()=>"",
 btn=(a,b,c,d,e)=>a+":"+c+":"+e,esc=x=>x,tunLabel=x=>x,prof=()=>({tunnel_interface:"OpkgTun0"});
'''+JS[JS.index('let VLESS_PREVIEW ='):JS.index('\n',JS.index('let VLESS_PREVIEW ='))]+JS[a:b]+r'''
let html=tunnelDeleteHtml("OpkgTun0",true);assert(html.includes("Проверить VPN")&&!html.includes("Приостановить VPN"));
VLESS_PREVIEW="OpkgTun0";html=tunnelDeleteHtml("OpkgTun0",true);assert(html.includes("Проверка…")&&html.includes("disabled")&&!html.includes("Приостановить VPN"));
VLESS_PREVIEW=null;
S.vlessLast={ok:true,name:"OpkgTun0",groups:0,other_dependencies:0,revision:"a".repeat(64)};
html=tunnelDeleteHtml("OpkgTun0",true);assert(html.includes("Приостановить VPN"));
routes=1;html=tunnelDeleteHtml("OpkgTun0",true);assert(!html.includes("Приостановить VPN"));
routes=0;S.vlessLast.groups=21;html=tunnelDeleteHtml("OpkgTun0",true);assert(!html.includes("Приостановить VPN"));
console.log("JS explicit preview and dependent group hold PASS");
'''
subprocess.run(["node","-e",harness],check=True)
assert "data-confirm=\"last-vless-delete\"" in JS and "target:'wait',confirm:'TUNNEL_DELETE',revision:c.revision" in JS
print("VLESS_LAST_PANEL=PASS")
