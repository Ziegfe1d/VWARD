#!/usr/bin/env python3
"""Normal CGI + normal helper, no tagged controller, router or upstream network."""
import concurrent.futures
import json
import os
import shutil
import subprocess
import sys
import tempfile
from pathlib import Path
from urllib.parse import urlencode

ROOT=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory(prefix="vward-prod-intent-") as tmp:
    t=Path(tmp); etc=t/"etc"; etc.mkdir(); (t/"tmp").mkdir()
    cfg=t/"config"; cfg.write_text("interface ISP\n!\ndns-proxy\n!\n")
    nd=t/"ndmc"; nd.write_text(f"""#!/bin/sh
printf '%s\\n' "$2" >> '{t}/ndmc-log'
case "$2" in 'show running-config') cat '{cfg}' ;; *) exit 99;; esac
"""); nd.chmod(0o755)
    catalog=ROOT/"components/console/data/services-catalog.json"
    bridge = len(sys.argv)==3 and sys.argv[1]=="--isolated-plan-fixture"
    if bridge:
        catalog=t/"services.json"
        catalog.write_text(json.dumps({"schema":1,"services":[{"id":i,"title":i,"category":"ai","domains":[h]} for i,h in (("first","one.ab.test"),("second","two.ab.test"))]}))
    e=os.environ|{"JQ":shutil.which("jq"),"VWARD_CONSOLE_ETC":str(etc),"VWARD_NDMC":str(nd),
       "VWARD_CONSOLE_CONFIG_BIN":str(ROOT/"components/console/scripts/vward-console-config.sh"),
       "VWARD_SERVICES_BUNDLED":str(catalog),"VWARD_SERVICES_FETCHED":str(t/"missing"),
       "VWARD_PROFILE_LIB":"/nonexistent","HTTP_X_VWARD_REQUEST":"console",
       "VWARD_CONSOLE_AUDIT_LOG":str(t/"audit"),"VWARD_CONSOLE_BACKUP_DIR":str(t/"backup"),
       "VWARD_ROOT_PREFIX":str(t),"VWARD_CONSOLE_CACHE_DIR":str(t/"cache"),
       "VWARD_ROUTE_CHANGE_LOCK":str(t/"route-change"),"VWARD_CONSOLE_EDIT_LOCK":str(t/"edit-lock"),
       "VWARD_CONSOLE_SETTINGS_LOCK":str(t/"settings-lock"),"VWARD_CONSOLE_AUTH_CONF":str(t/"auth"),
       "VWARD_SNAPSHOT_RETRY":"0","VWARD_ADGUARD_CONFIG":str(t/"absent"),
       "VWARD_ADMISSION_LIB":str(ROOT/"components/runtime/lib/vward-runtime-admission.sh")}
    def api(action="doh-intent",**data):
        body=urlencode(data)
        r=subprocess.run(["sh",str(ROOT/"web/cgi-bin/api.cgi")],env=e|{"QUERY_STRING":"action="+action,
           "REQUEST_METHOD":"POST" if data else "GET","CONTENT_LENGTH":str(len(body)),
           "CONTENT_TYPE":"application/x-www-form-urlencoded"},input=body,text=True,capture_output=True,timeout=40,check=True)
        assert "/private" not in r.stdout+r.stderr
        return json.loads(r.stdout.split("\n\n",1)[1])
    def bind(state,service,server,mode):
        return api(op="bind",service=service,server=server,mode=mode,revision=state["catalog_revision"],token=state["token"])
    def clear(state,service):
        return api(op="clear",service=service,revision=state["catalog_revision"],token=state["token"])
    z=api(); assert z.get("ok") and z["scope"]=="product_intent_only" and not z["bindings"] and not z["endpoints"],z
    if bridge:
        # Only the test contributes a scoped on-demand plan and bootstrap IPs.
        # The production CGI must never infer those from resolution or do this.
        for i,v in enumerate(("one","two")):
            assert api("smartdns-server",op="catalog-add",revision=i,url=f"https://{v}.example.com/{v}-private/dns-query")["ok"]
        a=bind(api(),"first","s1","auto"); assert a.get("ok"),a
        a=bind(a,"second","s2","wait"); assert a.get("ok"),a
        actual=api(); assert actual["token"]==a["token"] and not actual["client_path_verified"] and not actual["active"]
        assert not (t/"ndmc-log").exists()
        plan={"schema":1,"revision":actual["catalog_revision"],
              "upstreams":[{"id":r["id"],"bootstrap":"192.0.2."+r["id"][1:]} for r in actual["endpoints"]],
              "bindings":[{"id":id_,"server":v["server"],"domains":actual["domains"][id_]} for id_,v in actual["bindings"].items()]}
        for n,b in (("catalog",(etc/"doh-catalog.private").read_bytes()),("request",json.dumps(plan).encode()),("intent",(etc/"doh-service-intents.private").read_bytes()),("inventory",catalog.read_bytes())):
            path=Path(sys.argv[2])/n
            with path.open("xb") as f: f.write(b)
            path.chmod(0o600)
        print("CGI selections verified; two test-only bootstrap addresses supplied separately");sys.exit(0)
    print("0 entries, no native effect")
    url="https://same.example/private-first"; url2="https://same.example/private-second"
    assert api("smartdns-server",op="catalog-add",revision=0,url=url)["ok"]
    z=api(); assert z["catalog_revision"]==1 and len(z["endpoints"])==1
    inv=bind(z,"chatgpt.com","s2","auto"); assert inv.get("error")=="unknown_doh_server",inv
    a=bind(z,"chatgpt.com","s1","auto"); assert a.get("ok") and a["generation"]==1,a
    assert clear(z,"chatgpt.com")["error"]=="stale_doh_intent"
    assert not (t/"ndmc-log").exists()
    assert api("smartdns-server",op="catalog-edit",id="s1",revision=1,url=url2)["error"]=="doh_server_in_use"
    assert api("smartdns-server",op="catalog-remove",id="s1",revision=1)["error"]=="doh_server_in_use"
    assert not (t/"ndmc-log").exists()
    assert api("smartdns-server",op="catalog-add",revision=1,url=url)["error"]=="doh_server_duplicate"
    dup=api("smartdns-server",op="catalog-add",revision=1,url="https://SAME.EXAMPLE:443/private-first")
    assert dup.get("error")=="doh_server_duplicate",dup

    assert api("smartdns-server",op="catalog-add",revision=1,url=url2)["ok"]
    p=api(); assert len(p["endpoints"])==2 and all(r["host"]=="same.example" for r in p["endpoints"])
    assert bind(a,"claude.ai","s2","wait")["error"]=="stale_doh_intent"
    q=bind(p,"claude.ai","s2","wait"); assert q.get("ok") and q["generation"]==2
    assert q["bindings"]["chatgpt.com"]=={"server":"s1","mode":"auto"}
    assert q["bindings"]["claude.ai"]=={"server":"s2","mode":"wait"}
    assert bind(q,"claude.ai","s2","wait")["token"]==q["token"]
    assert clear(q,"netflix.com")["token"]==q["token"]
    assert not q["client_path_verified"] and not q["active"] and not q["fallback_applied"]
    assert "claude.ai" in q["domains"]["claude.ai"] and "googleapis.com" not in q["domains"]["chatgpt.com"]
    # Adapter contract only: a stub supplies the already-validated read-only
    # binary response, not a native lease. The Go tests exercise live DNS.
    runtime=t/"tmp/vward-dns-auto"; runtime.mkdir()
    marker=runtime/"doh-dns-fallback"; marker.touch()
    binary=t/"dns-status"; querylog=t/"dns-status-log"
    binary.write_text(f"""#!/bin/sh
[ "$1" = doh-fallback-status ] || exit 99
printf '%s\\n' "$*" >> '{querylog}'
printf '%s\\n' '{{"observed":true,"scope":"existing_bound_vpn_dns_only","native_route_changed":false,"ttl_seconds":24,"states":{{"chatgpt.com":"vpn_dns"}}}}'
"""); binary.chmod(0o755)
    e["VWARD_DNS_BIN"]=str(binary)
    live=api(); assert live["dns_observation"]["states"]=={"chatgpt.com":"vpn_dns"} and not live["active"] and not live["client_path_verified"],live
    assert "doh-fallback-status -approval-dir" in querylog.read_text() and "-service-intents" in querylog.read_text()
    marker.unlink(); assert "dns_observation" not in api()
    assert len(querylog.read_text().splitlines())==1 and not (t/"ndmc-log").exists()
    front=t/"tmp/vward-dns-front"; front.mkdir(); fm=front/"doh-observation"; fm.touch()
    # Front and pilot mock only validated local command results. The actual
    # source reader is tested in Go; conflict must never resolve by ordering.
    binary.write_text(f"""#!/bin/sh
printf '%s\\n' "$*" >> '{querylog}'
case "$1" in
front-doh-status) printf '%s\\n' '{{"observed":true,"scope":"existing_bound_front_dns_only","scope_exit":"isp","native_route_changed":false,"ttl_seconds":24,"states":{{"chatgpt.com":"provider_dns"}}}}' ;;
doh-fallback-status)
    if [ -f '{runtime}/stale' ]; then printf '%s\\n' '{{"observed":false,"scope":"existing_bound_vpn_dns_only","native_route_changed":false}}'
    else printf '%s\\n' '{{"observed":true,"scope":"existing_bound_vpn_dns_only","native_route_changed":false,"ttl_seconds":24,"states":{{"chatgpt.com":"vpn_dns"}}}}'; fi ;;
*) exit 99;; esac
""")
    assert api()["dns_observation"]["states"]=={"chatgpt.com":"provider_dns"}
    marker.touch(); assert "dns_observation" not in api()
    (runtime/"stale").touch(); assert api()["dns_observation"]["scope_exit"]=="isp"
    # Mixed receipt preserves exactly the verified per-service egress. A map
    # with a missing or extraneous state is not accepted by the CGI adapter.
    original_binary=binary.read_text()
    mixed=original_binary.replace('"scope_exit":"isp"','"scope_exit":"mixed","scope_exits":{{"chatgpt.com":"isp"}}')
    binary.write_text(mixed.replace('{{"chatgpt.com":"isp"}}','{"chatgpt.com":"isp"}'))
    obs=api()["dns_observation"]; assert obs["scope_exit"]=="mixed" and obs["scope_exits"]=={"chatgpt.com":"isp"}
    binary.write_text(mixed.replace('{{"chatgpt.com":"isp"}}','{"foreign":"vpn"}')); assert "dns_observation" not in api()
    binary.write_text(original_binary)
    fm.unlink(); assert "dns_observation" not in api()
    assert not (t/"ndmc-log").exists()
    del e["VWARD_DNS_BIN"]
    print("independent servers, same host, stale CAS, no edits/deletes in use")
    with concurrent.futures.ThreadPoolExecutor(2) as ex:
        rows=[f.result() for f in [ex.submit(bind,q,"youtube.com","s1","vpn"),ex.submit(bind,q,"netflix.com","s2","isp")]]
    assert sorted(x.get("error","ok") for x in rows)==["ok","stale_doh_intent"],rows
    u=api(); assert u["generation"]==3 and len(u["bindings"])==3
    assert bind(u,"fake-service.invalid","s2","vpn")["error"]=="unknown_service"
    assert bind(u,"claude.ai","s2","through")["error"]=="invalid_value"
    pre=cfg.read_bytes(); v=clear(u,"chatgpt.com"); assert v.get("ok") and v["generation"]==4 and "chatgpt.com" not in v["bindings"] and "claude.ai" in v["bindings"]
    assert cfg.read_bytes()==pre and not (t/"ndmc-log").exists()
    print("simultaneous operations, four modes, clear preserves ordinary policy + other selections")
    f=etc/"doh-service-intents.private"; original=f.read_bytes(); assert f.stat().st_mode & 0o777==0o600
    f.write_bytes(original+b'bad\tshape\n')
    assert api().get("error")=="doh_intent_unverified"
    assert bind(v,"youtube.com","s2","wait").get("error")=="doh_intent_unverified"
    assert api("smartdns-server",op="catalog-remove",id="s1",revision=2)["error"]=="doh_intent_unverified"
    assert f.read_bytes()==original+b'bad\tshape\n';f.write_bytes(original)
    (t/"auth").write_text("AUTH_ENABLED=1\n")
    assert api().get("error")=="auth_required" and clear(v,"claude.ai").get("error")=="auth_required"
    (t/"auth").unlink()
    f.unlink();f.symlink_to(cfg)
    assert api().get("error")=="doh_intent_unverified" and cfg.read_bytes()==pre
    assert not (t/"ndmc-log").exists() and "/private" not in (t/"audit").read_text()
    f.unlink();f.write_bytes(original);f.chmod(0o600)
    # Native domain bindings are a different dimension from stored VWARD endpoints.
    for n,hosts in [(0,[]),(1,["one.example"]),(3,["one.example","two.example","two.example"])]:
        raw="interface ISP\n!\ndns-proxy\n"+"".join(f"    https upstream https://{h}/private-native/dns-query domain n{i}.example\n" for i,h in enumerate(hosts))+"!\n"
        cfg.write_text(raw); seen=api("ai-data"); assert seen.get("ok"),seen
        sd=seen["smartdns"]; assert sd["keenetic"]==n and sd["keenetic_max"]==8 and len(sd["catalog"]["servers"])==2 and len(sd["server_rows"])==len(set(hosts)),(n,sd)
        assert cfg.read_text()==raw
    assert set((t/"ndmc-log").read_text().splitlines())=={"show running-config"}
    print("native CGI: 0 rows/0 hosts, 1/1, 3/2; VWARD catalog held two addresses throughout; GET only")

print("DOH_PRODUCT_INTENT_PASS")
