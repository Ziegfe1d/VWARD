import subprocess,sys
from pathlib import Path
p=Path(sys.argv[1]) if len(sys.argv)>1 else Path(__file__).resolve().parents[2]/"components/runtime/lib/vward-device-profile.sh"; jq="/usr/bin/jq"
def test(raw):
 cmd=''' . "$1"; vward_rci_get() { cat; }; VWARD_JQ_BIN=/usr/bin/jq; _vward_kpart_narrow dnsproxy strict '''
 return subprocess.run(["/bin/sh","-c",cmd,"parser",str(p)],input=raw,text=True,capture_output=True)
i="eec3073e15e4e77c29b3c17ddc66a41c"; j="4e6a4fc5fab8b15b55fa4c2a7e3ddbb2"
def row(g="G",extra=""): return '{"group":"'+g+'","interface":"OpkgTun0","auto":true'+extra+'}'
def wrap(*rows): return '{"route":['+','.join(rows)+']}'
meta=',"index":"'+i+'","comment":""'
other=',"index":"'+j+'","comment":""'
cases=[
 ("legacy",wrap(row()),True),("known",wrap(row(extra=meta)),True),("index",wrap(row(extra=',"index":"'+i+'"')),True),("comment",wrap(row(extra=',"comment":""')),True),
 ("multi-distinct",wrap(row(extra=meta),row("H",other)),True),("strict",wrap(row(extra=meta+',"reject":true')),True),("object",'{"route":'+row(extra=meta)+'}',True),("empty",wrap(),True),
 ("index-number",wrap(row(extra=',"index":3')),False),("idx-null",wrap(row(extra=',"index":null')),False),("badhex",wrap(row(extra=',"index":"'+('g'*32)+'"')),False),
 ("comment-nonempty",wrap(row(extra=',"comment":"owner label"')),False),("comment-null",wrap(row(extra=',"comment":null')),False),("duplicate-index",wrap(row(extra=meta),row("H",meta)),False),
 ("duplicate-group",wrap(row(extra=meta),row("G",other)),False),("mixed",wrap(row(extra=meta),row("G")),False),
 ("unknown",wrap(row(extra=meta+',"policy":"x"')),False),("duplicate-key",wrap(row(extra=meta+',"index":"'+j+'"')),False),
 ("duplicate-route",'{"route":[],"route":['+row(extra=meta)+']}',False),("duplicate-split",'{"route":['+row(extra=meta)+'],"route":'+row("H",other)+'}',False),
 ("code-envelope",'{"code":0,"route":[]}',False),("null",'{"route":null}',False),("malformed",'{"route":['+row(extra=meta),False),
 ("duplicate-unrelated",'{"other":{"a":1},"other":{"b":2},"route":['+row(extra=meta)+']}',False),("trailing",wrap(row(extra=meta))+wrap(),False)]
fail=0
for name,raw,good in cases:
 r=test(raw); ok=(r.returncode==0)==good
 if name=="strict" and ok: ok="auto reject" in r.stdout
 fail+=not ok
 print(name, "PASS" if ok else "FAIL", "rc",r.returncode)
print("passed",len(cases)-fail,"total",len(cases))
sys.exit(bool(fail))
