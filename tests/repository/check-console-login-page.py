#!/usr/bin/env python3
"""The standalone panel login blocks all UI/data until access is checked."""
import subprocess
from pathlib import Path

root = Path(__file__).resolve().parents[2]
html = (root / "web/index.html").read_text()
css = (root / "web/assets/vward-console.css").read_text()
js = (root / "web/assets/vward-console.js").read_text()
assert 'id="panelApp" hidden' in html
assert 'id="panelAccess"' in html
assert '#panelApp[hidden]' in css and '#panelAccess[hidden]' in css
assert "history.replaceState({ login: true, target: current }, '', '/login')" in js
assert "if (panelLocked) return;" in js
start = js.index("async function bootPanel()")
end = js.index("\nbootPanel();", start)
code = js[start:end] + """
let answer, fail, loads, logins, errors, resumed;
const S = {auth: null};
const panelApp = {hidden:true}, panelAccess={hidden:false};
function $(id){return id==='panelApp' ? panelApp: panelAccess}
async function apiGet(key){loads.push(key); if(fail) throw Error('offline');return answer}
function showLogin(){logins++}
function showAccessError(){errors++}
function errText(x){return x.error}
function showDeviceBlocked(){errors++}
function startPanel(){resumed++}
function assert(x, m){if(!x)throw Error(m)}
async function sample(x, bad, expected){
 answer=x; fail=bad; loads=[];logins=errors=resumed=0;
 await bootPanel();
 assert(loads.length===1 && loads[0]==='auth', 'only check access');
 assert([logins,errors,resumed].join()===expected,'wrong bootstrap: '+[logins,errors,resumed].join());
}
(async()=>{
 await sample({ok:true,enabled:true,logged_in:false},false,'1,0,0');
 await sample({ok:true,enabled:true,logged_in:true},false,'0,0,1');
 await sample({ok:true,enabled:false,logged_in:false},false,'0,0,1');
 await sample({ok:true,enabled:false,logged_in:false,devices_only:true,device:{state:'unregistered'}},false,'0,1,0');
 await sample({ok:false,error:'https_required'},false,'0,1,0');
 await sample(null,true,'0,1,0');
})().catch(e=>{ console.error(e);process.exitCode=1; });
"""
subprocess.run(["node", "-e", code], check=True)
print("CONSOLE_LOGIN_PAGE=PASS")
