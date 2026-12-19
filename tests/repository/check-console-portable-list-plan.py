#!/usr/bin/env python3
"""The future portable-list transaction's read-only planning primitive."""
import json
import subprocess
from pathlib import Path

root = Path(__file__).resolve().parents[2]
writer = (root / "components/console/scripts/vward-console-config.sh").read_text()
a = writer.index("# Portable-list v1 server-side planning")
b = writer.index("# ---------- Operations ----------", a)
script = writer[a:b] + '\nJQ=jq; portable_list_plan_json\n'
source = {"format":"vward-portable-domain-list","version":1,"list":{
    "name":"origin","include":["b.example","a.example"],"exclude":["mail.example"]}}
target = {"name":"destination","eligible":True,"route":"","include":["a.example","keep.example"],"exclude":[]}

def plan(data=source, dest=target, raw=None):
    req = json.dumps({"source": json.dumps(data) if raw is None else raw, "target": dest})
    return subprocess.run(["sh", "-c", script], input=req, text=True, capture_output=True, check=False)

def reject(data=source, dest=target, raw=None):
    r = plan(data, dest, raw)
    assert r.returncode != 0 and not r.stdout, r

r = plan()
assert r.returncode == 0, r.stderr
out = json.loads(r.stdout)
assert out == {"version":1,"target":"destination",
               "before":{"include":["a.example","keep.example"],"exclude":[]},
               "add":{"include":["b.example"],"exclude":["mail.example"]}}
r = plan(dest={**target, "include":["a.example","b.example","keep.example"],"exclude":["mail.example"]})
assert json.loads(r.stdout)["add"] == {"include":[],"exclude":[]}
assert json.loads(plan(dest={**target, "include":["keep.example","a.example"]}).stdout) == out
reject({**source, "version":2})
reject({**source, "password":"bad"})
reject({**source, "list":{**source["list"],"include":["bad.example\nnewline"]}})
reject({**source, "list":{**source["list"],"include":["11.22.33.44"]}})
reject({**source, "list":{**source["list"],"include":["a.example","a.example"]}})
reject({**source, "list":{**source["list"],"include":["a.example"],"exclude":["a.example"]}})
reject({**source, "list":{**source["list"],"include":[f"d{i}.example" for i in range(1001)]}})
reject(dest={**target,"route":"OpkgTun0"})
reject(dest={**target,"eligible":False})
reject(dest={**target,"name":"AdaptiveAuto"})
reject(dest={**target,"include":["mail.example"]})
reject(dest={**target,"exclude":["a.example"]})
reject(dest={**target,"description":"not part of target transcript"})
reject(raw='{"version":99,'+json.dumps(source)[1:])
reject({**source, "list":{**source["list"],"include":["é.example"]}})
reject({**source, "list":{**source["list"],"include":["x-.example"]}})
reject({**source, "list":{**source["list"],"include":["x..example"]}})
reject({**source, "list":{**source["list"],"include":["a"*64+".example"]}})
assert plan(dest={**target, "name":"9Z._-"}).returncode == 0
assert plan(data={**source, "list":{**source["list"],"include":["a"*63+".example","a-b.example"]}}).returncode == 0
reject(raw=' ' * (128*1024+1))
print("PORTABLE_LIST_PLAN=PASS")
