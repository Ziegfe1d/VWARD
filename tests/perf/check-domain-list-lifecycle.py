#!/usr/bin/env python3
"""Offline lifecycle commands via the actual standalone Go lab executable."""
from copy import deepcopy
import json
from pathlib import Path
import subprocess
import sys
import tempfile

exe = Path(sys.argv[1]).resolve()
BASE = "interface Wireguard0\n!\ninterface GigabitEthernet1\n!\n"
YT, API, MEDIA, FB, FBAPI = "youtube.com", "youtubei.googleapis.com", "googlevideo.com", "facebook.com", "api.facebook.com"
CG, CGAPI = "chatgpt.com", "api.openai.com"
CATALOG = [
    {"id": "youtube", "domains": [YT, API, MEDIA, "shared-domain-sim.net"]},
    {"id": "facebook", "domains": [FB, FBAPI, "shared-domain-sim.net"]},
    {"id": "chatgpt", "domains": [CG, CGAPI]},
]
POLICY = {
    "youtube": {"mode": "auto", "target": "Wireguard0", "provider": "GigabitEthernet1", "required": [YT, API, MEDIA]},
    "facebook": {"mode": "vpn", "target": "Wireguard0", "required": [FB, FBAPI]},
    "chatgpt": {"mode": "vpn", "target": "Wireguard0", "required": [CG, CGAPI]},
}
CASES = 0


def scenario(groups=(), roles=None, **kw):
    routes, bodies = [], []
    for group, target, includes, excludes in groups:
        if target:
            routes.append(f"    route object-group {group} {target} auto\n")
        bodies.append(f"object-group fqdn {group}\n" +
                      "".join(f"    include {x}\n" for x in includes) +
                      "".join(f"    exclude {x}\n" for x in excludes) + "!\n")
    raw = BASE + "dns-proxy\n" + "".join(routes) + "!\n" + "".join(bodies)
    return dict(format="vward-domain-list-lab-v1", complete=True, catalog_complete=True,
                generation="generation-7", catalog=deepcopy(CATALOG), policies=deepcopy(POLICY),
                bindings=roles or {}, base_running=raw, base_saved=raw, **kw)


def req(op, **kw):
    return {"op": op, **kw}


class Lab:
    def __init__(self, path, state):
        self.state = path / "state.json"
        self.state.write_text(json.dumps(state), encoding="utf-8")
        self.request = path / "request.json"

    def run(self, *args):
        p = subprocess.run([exe, args[0], self.state, *args[1:]], capture_output=True, text=True, timeout=5)
        assert p.stdout, (p.returncode, p.stderr, args)
        return p.returncode, json.loads(p.stdout)

    def plan(self, request):
        self.request.write_text(json.dumps(request))
        before = self.state.read_bytes()
        code, result = self.run("plan", self.request)
        assert not code and self.state.read_bytes() == before, result
        return result

    def apply(self, plan, fault=None):
        return self.run("apply", self.request, plan["seal"], *([fault] if fault else []))

    def view(self):
        rc, view = self.run("view")
        assert rc == 0
        return view

    def modify(self, f):
        state = json.loads(self.state.read_text())
        f(state)
        self.state.write_text(json.dumps(state))


def run(state, check):
    global CASES
    with tempfile.TemporaryDirectory(prefix="vward-domain-life-") as p:
        check(Lab(Path(p), state))
    CASES += 1


def complete(lab, request):
    p = lab.plan(request)
    assert p["state"] == "planned", p
    rc, done = lab.apply(p)
    assert rc == 0 and done["state"] == "committed", done
    assert lab.view()["running"] == lab.view()["saved"]
    return p


def groups(lab, view="running"):
    return lab.view()[view]["Groups"]


def route(lab, group):
    return [r["Target"] for r in lab.view()["running"]["Routes"] if r["Group"] == group]


def has(lab, group, name):
    return name in (groups(lab)[group]["Include"] or [])


def reason(lab, request, why):
    p = lab.plan(request)
    assert p["state"] == "hold" and p["reason"] == why, p


def assert_scope(lab, h, expected):
    rc, evidence = lab.run("scope", h)
    assert rc == 0 and evidence == {"evidence": "model_only", "running": expected, "saved": expected,
                                    "running_status": "agreed", "saved_status": "agreed"}, evidence


def supplement(lab):
    complete(lab, req("ensure", service="youtube"))
    assert set(groups(lab)) == {"OldManual"}
    assert all(has(lab, "OldManual", d) for d in (YT, MEDIA, API))
    for h in (YT, MEDIA, API):
        assert_scope(lab, h, "Wireguard0")
    assert route(lab, "OldManual") == ["Wireguard0"]
    assert lab.plan(req("ensure", service="youtube"))["state"] == "unchanged"


run(scenario([("OldManual", "Wireguard0", [YT], [])]), supplement)


def create(lab):
    p = complete(lab, req("ensure", service="chatgpt"))
    g, = groups(lab)
    assert g != "AdaptiveAuto"
    assert all(has(lab, g, d) for d in (CG, CGAPI)) and route(lab, g) == ["Wireguard0"]
    assert lab.plan(req("ensure", service="chatgpt"))["state"] == "unchanged"


run(scenario(), create)
run(scenario([("OldA", "Wireguard0", [YT], []), ("Other", "Wireguard0", [MEDIA], [])]),
    lambda l: reason(l, req("ensure", service="youtube"), "ambiguous_target"))
run(scenario(), lambda l: reason(l, req("inspect", domain="not..valid"), "invalid_domain"))
run(scenario(), lambda l: reason(l, req("inspect", domain="typo-but-valid.example"), "unconfirmed_domain"))
run(scenario(), lambda l: reason(l, req("inspect", domain="shared-domain-sim.net"), "ambiguous_domain"))

mixed = scenario([("LegacyYouTube", "Wireguard0", [YT, MEDIA, FB], []),
                  ("ExistingFacebook", "Wireguard0", [FBAPI], [])],
                 {"LegacyYouTube": "youtube", "ExistingFacebook": "facebook"})


def move(lab, create=False):
    request = req("move", group="LegacyYouTube", domain=FB)
    p = lab.plan(request)
    assert p["state"] == "planned" and len(p["phases"]) == 2, p
    rc, x = lab.apply(p, "after-first-save")
    assert rc != 0 and x["state"] == "interrupted", x
    assert lab.view()["running"] == lab.view()["saved"] and has(lab, "LegacyYouTube", FB)
    target, = set(groups(lab)) - {"LegacyYouTube"}
    assert create or target == "ExistingFacebook"
    assert has(lab, target, FB) and route(lab, target) == ["Wireguard0"]
    assert_scope(lab, FB, "Wireguard0")
    assert_scope(lab, FBAPI, "Wireguard0")
    if create:
        assert groups(lab)[target]["Include"] == [FB]
    rc, x = lab.run("recover")
    assert rc == 0 and x["state"] == "committed", x
    assert not has(lab, "LegacyYouTube", FB) and has(lab, target, FB)
    assert has(lab, "LegacyYouTube", YT) and has(lab, "LegacyYouTube", MEDIA)
    assert route(lab, "LegacyYouTube") == ["Wireguard0"]
    assert_scope(lab, YT, "Wireguard0")
    assert_scope(lab, FB, "Wireguard0")
    assert all(k != "AdaptiveAuto" for k in groups(lab))
    assert lab.plan(request)["state"] == "unchanged"


run(mixed, move)
run(scenario([("LegacyYouTube", "Wireguard0", [YT, MEDIA, FB], [])], {"LegacyYouTube": "youtube"}),
    lambda l: move(l, create=True))
run(scenario([("LegacyYouTube", "Wireguard0", [YT, FB], [FB]), ("ExistingFacebook", "Wireguard0", [FBAPI], [])],
             {"LegacyYouTube": "youtube", "ExistingFacebook": "facebook"}),
    lambda l: reason(l, req("move", group="LegacyYouTube", domain=FB), "explicit_exclusion"))
run(scenario([("LegacyYouTube", "Wireguard0", [YT, FB], []), ("ExistingFacebook", "GigabitEthernet1", [FBAPI], [])],
             {"LegacyYouTube": "youtube", "ExistingFacebook": "facebook"}),
    lambda l: reason(l, req("move", group="LegacyYouTube", domain=FB), "incompatible_route"))


def fault(lab, mode):
    p = lab.plan(req("move", group="LegacyYouTube", domain=FB))
    original = lab.view()
    rc, x = lab.apply(p, mode)
    assert rc != 0, x
    assert has(lab, "LegacyYouTube", FB)
    if mode == "fail-save":
        assert x["state"] == "rolled_back" and lab.view() == original, x
        assert lab.plan(req("move", group="LegacyYouTube", domain=FB))["state"] == "planned"
    else:
        rc, y = lab.run("recover")
        assert rc != 0 and y["state"] == "hold" and y["reason"] == "unknown_ack", y
        assert has(lab, "LegacyYouTube", FB)


run(mixed, lambda l: fault(l, "fail-save"))
run(mixed, lambda l: fault(l, "lost-ack"))


def race(lab):
    p = lab.plan(req("move", group="LegacyYouTube", domain=FB))
    # A complete, independently saved owner edit invalidates the plan.
    def edit(s):
        for name in ("base_running", "base_saved"):
            s[name] += "object-group fqdn Foreign\n    include keep.example\n!\n"
    lab.modify(edit)
    rc, x = lab.apply(p)
    assert rc != 0 and x["state"] == "hold" and x["reason"] == "snapshot_changed", x
    assert has(lab, "Foreign", "keep.example") and has(lab, "LegacyYouTube", FB)


run(mixed, race)
partial = deepcopy(mixed)
partial["complete"] = False
run(partial, lambda l: reason(l, req("move", group="LegacyYouTube", domain=FB), "incomplete_snapshot"))
stale = deepcopy(mixed)
stale["catalog_complete"] = False
run(stale, lambda l: reason(l, req("ensure", service="facebook"), "catalog_unavailable"))


def two_reads(lab, group, *domains, generation="generation-7", image=None):
    observed = image or lab.view()["evidence"][group]
    def supply(s):
        s["retire"] = {key: {"Generation": generation, "Reads": ["verified-review-a", "verified-review-b"],
                             "Verdict": "no_active_consumer", "Image": observed}
                       for key in [group] + [group + ":" + d for d in domains]}
    lab.modify(supply)


def prune_manual(lab):
    two_reads(lab, "OldManual", "expired.example")
    p = complete(lab, req("prune", group="OldManual"))
    assert len(p["phases"]) == 2 and "OldManual" not in groups(lab)
    assert lab.plan(req("prune", group="OldManual"))["state"] == "unchanged"


run(scenario([("OldManual", "", ["expired.example"], [])]), prune_manual)
run(scenario([("OldManual", "", [], [])]),
    lambda l: reason(l, req("prune", group="OldManual"), "retirement_unconfirmed"))
run(scenario([("OldManual", "Wireguard0", [], [])]),
    lambda l: reason(l, req("prune", group="OldManual"), "active_group_reference"))
run(scenario([("OldManual", "", ["expired.example"], [])], references={"OldManual": ["user-policy"]}),
    lambda l: reason(l, req("prune", group="OldManual"), "active_group_reference"))
run(scenario([("OldManual", "", [], ["keep.example"])]),
    lambda l: reason(l, req("prune", group="OldManual"), "explicit_group_policy"))
run(scenario([("OldManual", "", [YT], [])], {"OldManual": "youtube"}),
    lambda l: reason(l, req("prune", group="OldManual"), "active_group_policy"))


def retire_one(lab):
    two_reads(lab, "LegacyYouTube", "expired.example")
    complete(lab, req("retire", group="LegacyYouTube", domain="expired.example"))
    assert not has(lab, "LegacyYouTube", "expired.example")
    assert has(lab, "LegacyYouTube", YT) and has(lab, "LegacyYouTube", "keep.example")
    assert route(lab, "LegacyYouTube") == ["Wireguard0"]


run(scenario([("LegacyYouTube", "Wireguard0", [YT, "expired.example", "keep.example"], [])],
             {"LegacyYouTube": "youtube"}), retire_one)


def changed_retirement(lab):
    two_reads(lab, "OldManual", "expired.example")
    def edit(s):
        for name in ("base_running", "base_saved"):
            s[name]=s[name].replace("    include expired.example\n",
                                    "    include expired.example\n    include owner-new.example\n")
    lab.modify(edit)
    reason(lab, req("prune", group="OldManual"), "retirement_unconfirmed")


run(scenario([("OldManual", "", ["expired.example"], [])]), changed_retirement)


def covered_parent(lab):
    p = complete(lab, req("move", group="LegacyYouTube", domain="media.facebook.com"))
    assert not p["phases"][0]["commands"]
    assert not has(lab, "ExistingFacebook", "media.facebook.com")
    assert not has(lab, "LegacyYouTube", "media.facebook.com") and has(lab, "ExistingFacebook", FB)


run(scenario([("LegacyYouTube", "Wireguard0", [YT, "media.facebook.com"], []),
              ("ExistingFacebook", "Wireguard0", [FB], [])],
             {"LegacyYouTube":"youtube","ExistingFacebook":"facebook"}), covered_parent)
run(scenario([("LegacyYouTube", "Wireguard0", [YT, "media.facebook.com"], []),
              ("ExistingFacebook", "Wireguard0", [FB], ["media.facebook.com"])],
             {"LegacyYouTube":"youtube","ExistingFacebook":"facebook"}),
    lambda l: reason(l, req("move", group="LegacyYouTube", domain="media.facebook.com"), "explicit_exclusion"))
run(scenario([("LegacyYouTube", "Wireguard0", [YT, FB], []),
              ("ExistingFacebook", "Wireguard0", [FBAPI], [])],
             {"LegacyYouTube":"youtube","ExistingFacebook":"facebook"},
             conflicts={FB:"shared IP with explicit WAN"}),
    lambda l: reason(l, req("move", group="LegacyYouTube", domain=FB), "shared_dependency_conflict"))
run(scenario([("LegacyYouTube", "Wireguard0", [YT, FB], []),
              ("ExistingFacebook", "Wireguard0", [FBAPI], [])],
             {"LegacyYouTube":"youtube","ExistingFacebook":"facebook"}, pins={FB:True}),
    lambda l: reason(l, req("move", group="LegacyYouTube", domain=FB), "explicit_source_policy"))


def after_saved_race(lab):
    request = req("move", group="LegacyYouTube", domain=FB)
    p = lab.plan(request)
    assert lab.apply(p, "after-first-save")[1]["state"] == "interrupted"
    def edit(s):
        for name in ("base_running", "base_saved"):
            s[name] += "object-group fqdn Foreign\n    include preserve.example\n!\n"
    lab.modify(edit)
    rc, x = lab.run("recover")
    assert rc != 0 and x["reason"] == "snapshot_changed", x
    assert has(lab, "LegacyYouTube", FB) and has(lab, "ExistingFacebook", FB) and has(lab,"Foreign","preserve.example")


run(mixed, after_saved_race)


def lock_race(lab):
    import fcntl, os
    fd=os.open(lab.state.parent,os.O_RDONLY)
    try:
        fcntl.flock(fd,fcntl.LOCK_EX|fcntl.LOCK_NB)
        lab.request.write_text(json.dumps(req("move",group="LegacyYouTube",domain=FB)))
        rc, x=lab.run("plan",lab.request)
        assert rc != 0 and x["reason"] == "fixture_busy_or_not_private", x
    finally:
        os.close(fd)


run(mixed, lock_race)


def auto(mode="auto", bad=None):
    fixture=scenario([("ExistingYouTube","Wireguard0",[YT,API,MEDIA],[]),
                      ("Independent","Wireguard0",[FB],[])],
                     {"ExistingYouTube":"youtube","Independent":"facebook"},
                     observed_at=1600)
    policy=fixture["policies"]["youtube"]
    policy["mode"]=mode
    policy["checks"]={h:[dict(Generation="generation-7",Path="GigabitEthernet1",Result="https_ok",At=t,Verified=True)
                         for t in (1080,1320,1560)] for h in (YT,API,MEDIA)}
    if bad == "one_domain":
        del policy["checks"][MEDIA]
    elif bad == "untrusted":
        policy["checks"][MEDIA][1]["Verified"]=False
    elif bad == "catalog_replacement":
        fixture["generation"]="generation-8"
    elif bad:
        policy["checks"][MEDIA][1]["Result"]=bad
    return fixture


def return_service(lab):
    request=req("auto-return",service="youtube")
    complete(lab,request)
    assert route(lab,"ExistingYouTube")==["GigabitEthernet1"]
    assert route(lab,"Independent")==["Wireguard0"]
    for h in (YT, API, MEDIA):
        assert_scope(lab, h, "GigabitEthernet1")
    assert_scope(lab, FB, "Wireguard0")
    assert set(groups(lab)["ExistingYouTube"]["Include"]) == {YT,API,MEDIA}
    assert lab.plan(request)["state"]=="unchanged"


run(auto(),return_service)
for rejected in ("one_domain","untrusted","catalog_replacement","nxdomain","timeout","tls_error","http_unknown","servfail","tunnel_down"):
    run(auto(bad=rejected),lambda l: reason(l,req("auto-return",service="youtube"),"whole_service_not_verified"))
for mode in ("vpn","provider"):
    run(auto(mode=mode),lambda l: reason(l,req("auto-return",service="youtube"),"explicit_route_policy"))


def rollout_cas(lab):
    request=req("ensure",service="youtube")
    p=lab.plan(request)
    assert p["state"]=="planned"
    lab.modify(lambda s:s.update(generation="generation-8"))
    rc,x=lab.apply(p)
    assert rc!=0 and x["reason"]=="snapshot_changed"
    complete(lab,request)
    assert route(lab,"OldManual")==["Wireguard0"]


run(scenario([("OldManual","Wireguard0",[YT],[])]),rollout_cas)

def competing_group(excludes):
    return scenario([("LegacyYouTube", "Wireguard0", [YT, "media.facebook.com"], []),
                     ("ExistingFacebook", "Wireguard0", [FB], []),
                     ("Unrelated", "GigabitEthernet1", [FB], excludes)],
                    {"LegacyYouTube": "youtube", "ExistingFacebook": "facebook", "Unrelated": "different_service"})


run(competing_group(["media.facebook.com"]), covered_parent)
run(competing_group([]), lambda l: reason(l, req("move", group="LegacyYouTube", domain="media.facebook.com"),
                                          "overlapping_group"))
run(scenario([("Manual", "Wireguard0", [YT], [])], pins={MEDIA: True}),
    lambda l: reason(l, req("ensure", service="youtube"), "explicit_domain_policy"))

def exact_already_on_target(lab):
    p = complete(lab, req("move", group="LegacyYouTube", domain=FB))
    assert not p["phases"][0]["commands"]
    assert groups(lab)["ExistingFacebook"]["Include"].count(FB) == 1
    assert not has(lab, "LegacyYouTube", FB)


run(scenario([("LegacyYouTube", "Wireguard0", [YT, FB], []),
              ("ExistingFacebook", "Wireguard0", [FB], [])],
             {"LegacyYouTube": "youtube", "ExistingFacebook": "facebook"}), exact_already_on_target)


def bounced_journal(lab):
    p = lab.plan(req("move", group="LegacyYouTube", domain=FB))
    assert lab.apply(p, "after-first-save")[1]["state"] == "interrupted"
    pending = lab.state.with_suffix(".json.pending")
    j = json.loads(pending.read_text())
    j["Result"]["phases"][1]["commands"] = ["no object-group fqdn LegacyYouTube include youtube.com"]
    pending.write_text(json.dumps(j))
    rc, x = lab.run("recover")
    assert rc != 0 and x["reason"] == "pending_recovery", x
    assert has(lab, "LegacyYouTube", YT) and has(lab, "LegacyYouTube", FB)


run(mixed, bounced_journal)

def globals_unchanged(lab):
    keys = ("DoH", "NameServers", "DNSOther", "Interfaces", "IPRoutes", "DNSFilterMayApply")
    before = lab.view()["running"]
    assert before["DoH"] and before["NameServers"] and before["IPRoutes"] and before["DNSOther"] and before["DNSFilterMayApply"]
    complete(lab, req("move", group="LegacyYouTube", domain=FB))
    for image in ("running", "saved"):
        assert all(lab.view()[image][k] == before[k] for k in keys)


extras = deepcopy(mixed)
for f in ("base_running", "base_saved"):
    extras[f] = extras[f].replace("dns-proxy\n",
                  "dns-proxy\n    system\n    https upstream https://resolver.example/dns-query\n")
    extras[f] += ("ip name-server 192.0.2.1\nip route 198.51.100.0 255.255.255.0 Wireguard0\n!\n"
                  "ip hotspot\n    host 02:00:00:00:00:01 filter synthetic\n!\n")
run(extras, globals_unchanged)


def second_phase_fault(lab, mode):
    p = lab.plan(req("move", group="LegacyYouTube", domain=FB))
    before = lab.view()
    rc, result = lab.apply(p, mode)
    assert rc != 0, result
    if mode == "fail-save-second":
        assert result["state"] == "rolled_back" and lab.view() == before
    else:
        assert result["reason"] == "unknown_ack", result
        assert_scope(lab, FB, "Wireguard0")
        assert not has(lab, "LegacyYouTube", FB)
        assert FB in groups(lab, "saved")["LegacyYouTube"]["Include"]
        assert FB in groups(lab, "saved")["ExistingFacebook"]["Include"]
        assert lab.run("recover")[1]["reason"] == "unknown_ack"
        assert not has(lab, "LegacyYouTube", FB)


for failure in ("fail-save-second", "lost-ack-second"):
    run(mixed, lambda l: second_phase_fault(l, failure))

print(f"DOMAIN_LIFECYCLE_ENTRYPOINT=PASS cases={CASES}")
