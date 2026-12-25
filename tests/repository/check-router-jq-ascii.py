#!/usr/bin/env python3
"""Evaluate the actual router jq filters without a regex dependency.

Entware jq lacks Oniguruma. In addition to the repository's static guard,
shadow the unavailable functions to fail if used, and exercise strict ASCII
and length boundaries in the stock source expressions (not their copies).
"""
import json
import shutil
import subprocess
from pathlib import Path

root = Path(__file__).resolve().parents[2]
jq = shutil.which("jq")
assert jq
console = (root/"components/console/scripts/vward-console-config.sh").read_text()
profile = (root/"components/runtime/lib/vward-device-profile.sh").read_text()
installer = (root/"install.sh").read_text()
api = (root/"web/cgi-bin/api.cgi").read_text()
def between(src, a, b):
    return src.split(a, 1)[1].split(b, 1)[0]

device = between(console.split("tunnel_live_device() {", 1)[1], ' | "$JQ" -ers \'', "\') || return 1")
inventory = between(profile, ' | "$_sv_jq" -es --arg w "$_sv_wan" \'', "\' >/dev/null 2>&1 || return 1")
groups = between(installer.split("adaptive_absent() {", 1)[1], "    jq -e '", '\' "$WORK/adaptive-rci-groups"')
signature = between(api, 'PENDING_CANON="$("$JQ" -sceS \'', '\' "$PENDING_DIR/manifest.json"')
preview = between(api, '--arg seq "$PENDING_SEQUENCE" --arg priority "$PENDING_PRIORITY" \'', "\' 2>/dev/null)")

# The host jq has regex support. These definitions turn calls into a hard
# failure; the static CI gate additionally rejects them anywhere on-router.
disabled = """
def test($a): error("regex disabled");
def test($a;$b): error("regex disabled");
def match($a): error("regex disabled");
def match($a;$b): error("regex disabled");
def capture($a): error("regex disabled");
def capture($a;$b): error("regex disabled");
def scan($a): error("regex disabled");
def splits($a): error("regex disabled");
def splits($a;$b): error("regex disabled");
def sub($a;$b): error("regex disabled");
def sub($a;$b;$c): error("regex disabled");
def gsub($a;$b): error("regex disabled");
def gsub($a;$b;$c): error("regex disabled");
"""
def run(f, doc, *, slurp=False, args=None, multi=False):
    data = "\n".join(json.dumps(x, ensure_ascii=False) for x in doc) if multi else json.dumps(doc, ensure_ascii=False)
    cmd = [jq, "-ec"] + (["-s"] if slurp else [])
    for key, val in (args or {}).items():
        cmd += ["--argjson", key, json.dumps(str(val))] # even synthetic NUL reaches jq, not exec argv
    result = subprocess.run(cmd+[disabled+f], input=data, text=True,
                            capture_output=True, timeout=4)
    assert "regex disabled" not in result.stderr, result.stderr
    return result
def ok(f, doc, **kw):
    result=run(f, doc, **kw)
    assert result.returncode==0,(doc,result.stderr,result.stdout)
    return json.loads(result.stdout)
def bad(f, doc, **kw):
    result=run(f, doc, **kw)
    assert result.returncode!=0,(doc,result.stdout)

invalid = ["", "a\n", "a\r", "a\t", "a\x00", "aé", "aＡ", "a😀", "a ", "a#"]
for n in ["a", "0", "a.z_9:-", "A"*15]:
    assert ok(device, n, slurp=True)==n
    assert ok(device, {"system-name":n}, slurp=True)==n
for n in invalid+["A"*16, "-a", "_a", ":a", ".a", "a/b", None, 123, {}]:
    bad(device, n, slurp=True)
bad(device, ["a","b"], slurp=True, multi=True)

wan={"type":"Vlan","security-level":"public"}
def interface(k): return {"WAN": wan, k: {"type":"Bridge","id":k}}
for k in ["x", "0", "a/b.c_:9-", "-foo"]:
    assert ok(inventory, interface(k), slurp=True,args={"w":"WAN"}) is True
for k in invalid:
    bad(inventory, interface(k), slurp=True,args={"w":"WAN"})
bad(inventory, {"WAN":wan,"hidden":{"type":"Wireguard"}}, slurp=True,args={"w":"WAN"})
bad(inventory, [interface("a"),interface("b")], slurp=True,args={"w":"WAN"},multi=True)

for g in ["a","9","a.z_9-","Alpha42"]:
    assert ok(groups,{g:{}}) is True
    assert ok(groups,{"fqdn":{g:{}}}) is True
for g in invalid+["-x","_x",".x","a/b","a:b"]:
    bad(groups,{g:{}})
bad(groups,{"x":{"unexpected":1}})

doc={"signature":"A"*84+"+/==","signed":{"schema":1}}
assert ok(signature,doc,slurp=True)==doc["signed"]
for x in invalid+["A"*85+"==","A"*87+"==","A"*86+"=","A"*86+"===",
                  "A"*86+"==\n","A"*85+"-==","A"*85+"é==",False,None]:
    bad(signature,doc|{"signature":x},slurp=True)
bad(signature,[doc,doc],slurp=True,multi=True)

def view(id="a-_.1", version="V+1.2-3", seq=1, size=1, components=None, schema=1):
    body={"update_id":id,"version":version,"sequence":seq,"priority":"ROUTINE",
          "requires_reboot":False,"signature":{"algorithm":"Ed25519"},"schema":schema,
          "package":{"size":size},"affected_components":components or [],
          "release_notes":["Описание без ограничений ASCII"]}
    kw={"args":{"hash":"x","id":id,"v":version,"seq":seq,"priority":"ROUTINE"}}
    return body,kw
valid_components=["a","a-_.1","A"*64]
components=valid_components+invalid+["A"*65,"a+","a:b",False,123,{}]
body,kw=view("A"*128,"V"*40,9007199254740991,9007199254740991,components)
p=ok(preview,body,**kw)
assert p["components"]==valid_components and p["package_bytes"]==9007199254740991
assert p["release_notes"]==["Описание без ограничений ASCII"]
body,kw=view(schema=2)
assert ok(preview,body,**kw)["package_bytes"] is None
for v in invalid+["V"*41,"_v","v/v"]:
    body,kw=view(version=v);bad(preview,body,**kw)
for i in invalid+["i"*129,"a+","a:b","a/b"]:
    body,kw=view(id=i);bad(preview,body,**kw)
for n in [-1,0,1.5,9007199254740992]:
    body,kw=view(seq=n);bad(preview,body,**kw)
    body,kw=view(size=n);bad(preview,body,**kw)
portable=between(console,"ps_validate='","'\n")+" valid"
assert ok(portable,['a.example','b.example'],args={'kind':'force-vpn'}) is True
for x in invalid+['1.1.1.1','a.1x','a.x','a.example-','A.example','a..example']:
    bad(portable,[x],args={'kind':'force-vpn'})
assert ok(portable,[{'id':'steam','enabled':True}],args={'kind':'categories'}) is True
for x in invalid+['A','a_b','a.b','-foo','a'*41]:
    bad(portable,[{'id':x,'enabled':True}],args={'kind':'categories'})
assert ok(portable,['some-ip.category_1'],args={'kind':'ip-exclusions'}) is True
for x in invalid+['-foo','A','a/b','a'*65]:
    bad(portable,[x],args={'kind':'ip-exclusions'})
# Actual receipt validator is shared with the general metrics CGI.
receipt=between(api.split('ads_filter_receipt_key() (',1)[1], 'key=$("$JQ" -er \'', "' \"$r\"")
valid_receipt={'PID':5,'Start':'123','Endpoint':'127.0.0.1:65153'}
assert ok(receipt,valid_receipt)=='5 123 127.0.0.1:65153'
for x in invalid+['1'*21,'123abc']:
    bad(receipt,valid_receipt|{'Start':x})
for x in invalid+['127.0.0.1:a','127.0.0.1:123456','127.0.0.1:54:5','http://127.0.0.1:53']:
    bad(receipt,valid_receipt|{'Endpoint':x})
print("ROUTER_JQ_ASCII=PASS (actual filters; regex functions disabled; strict Unicode/control/length/numeric boundary rejection)")
