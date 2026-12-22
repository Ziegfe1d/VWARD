#!/usr/bin/env python3
"""Check the actual vward-core CLI, only offline synthetic inputs, no router."""
import json
import subprocess
import sys

BIN = sys.argv[1]
PAID = "one.example.ru"
OTHER = "two.example.ru"
IDN = "xn--80aswg.xn--p1ai"
EXPLICIT = "three.example.ru"
BASE = ("interface PPPoE0\n!\ninterface OpkgTun0\n!\n"
        "object-group fqdn AdaptiveAuto\n include " + PAID + "\n include " + OTHER
        + "\n include " + IDN + "\n include control.example.org\n!\n"
        "object-group fqdn OwnerVPN\n include " + EXPLICIT + "\n!\n"
        "dns-proxy\n route object-group AdaptiveAuto OpkgTun0 auto\n"
        " route object-group OwnerVPN OpkgTun0\n!\n"
        "ip name-server 192.0.2.1\n")


def run(name, *, cfg=BASE, startup=None, chosen=None, protected=None,
        wan="PPPoE0", state, why=None):
    obj = {
        "running": cfg, "startup": cfg if startup is None else startup,
        "protected": [] if protected is None else protected,
    }
    if chosen is not None:
        obj["selected"] = chosen
    p = subprocess.run([BIN, "ru-wan-legacy-preview", wan], input=json.dumps(obj),
                       text=True, capture_output=True, timeout=5)
    if p.returncode:
        raise AssertionError(f"{name}: expected structured model result, rc={p.returncode}")
    got = json.loads(p.stdout)
    assert got["state"] == state, (name, got)
    assert got["write_authorized"] is False and got["packet_path"] == "unverified", (name, got)
    assert not any(s in p.stdout for s in ('192.0.2.1', 'https://', 'dns-proxy route', '"commands"')), name
    if why:
        assert got["reason"] == why, (name, got)
    if state == "hold":
        assert not got.get("selected") and not got.get("modeled_undo"), (name, got)
    print("PASS", name)
    return got


review = run("review exact canonical names", state="review")
assert review["eligible"] == sorted([PAID, OTHER, IDN]), review
modeled = run("select one only with normalized Punycode alongside", chosen=[PAID, IDN], state="candidate")
assert modeled["selected"] == sorted([PAID, IDN]), modeled
assert modeled["preserved"] == sorted([OTHER, EXPLICIT]), modeled
assert modeled["modeled_undo"] is True, modeled
assert run("exact repeat is a plan, not an append", chosen=[PAID, IDN], state="candidate") == modeled
run("independently provided saved fixture differs", startup=BASE.replace(OTHER, "changed.example.ru"),
    chosen=[PAID], state="hold", why="snapshot_mismatch")
run("saved snapshot missing", startup="", state="hold", why="snapshot_incomplete")
run("duplicates are never collapsed as approval", chosen=[PAID, PAID], state="hold", why="selection_unreviewed")
run("invalid labels not guessed", chosen=["../foo.ru"], state="hold", why="selection_unreviewed")
run("explicit service pin veto", protected=[PAID], chosen=[PAID], state="hold", why="selection_unreviewed")
run("exact explicit VPN held", chosen=[EXPLICIT], state="hold", why="selection_unreviewed")
run("per-domain DNS may control the path",
    cfg=BASE + "ip name-server 192.0.2.1 " + PAID + "\n", chosen=[PAID],
    state="hold", why="selection_unreviewed")
run("parent covers selection", cfg=BASE.replace(" include "+OTHER, " include example.ru"),
    chosen=[PAID], state="hold", why="selection_unreviewed")
run("preserve root overlap rather than guess", cfg=BASE.replace(" include "+OTHER, " include *.ru"),
    chosen=[IDN], state="hold", why="overlap_unmodeled")
run("legacy excluded descendant scope kept",
    cfg=BASE.replace(" include "+IDN, " exclude sub."+PAID+"\n include "+IDN),
    chosen=[PAID], state="hold", why="selection_unreviewed")
run("dangling reservations block group creation",
    cfg=BASE+"ip policy VwardRUWAN\n", chosen=[PAID], state="hold", why="target_occupied")
run("unexpected additional reference to AdaptiveAuto",
    cfg=BASE+"ip policy AdaptiveAuto\n", chosen=[PAID], state="hold", why="legacy_scope_unknown")
run("DNS filter not ignored", cfg=BASE+"ip hotspot host aa filter strict\n",
    chosen=[PAID], state="hold", why="dns_policy_unknown")
run("unrecognized DNS filter row not ignored",
    cfg=BASE.replace("dns-proxy\n", "dns-proxy\n filter profile site-default\n"),
    chosen=[PAID], state="hold", why="dns_policy_unknown")
run("named target is a recognized WAN shape, no actual proof", wan="OpkgTun0",
    state="hold", why="wan_unknown")
run("incoming IPv4 and IPv6 ambiguity not treated as proof", chosen=[OTHER], state="candidate")
run("lines ending CRLF do not change the structural fixture", startup=BASE.replace("\n", "\r\n"),
    state="review")
run("duplicate group mark makes snapshot incomplete",
    cfg=BASE + "object-group fqdn AdaptiveAuto\n!\n", chosen=[PAID], state="hold", why="snapshot_incomplete")
run("never overwrite case-variant native reservation",
    cfg=BASE + "object-group fqdn vWARDRuWan\n!\n", chosen=[PAID], state="hold", why="target_occupied")
run("noncanonical protected input is an unknown inventory",
    protected=["not/a-host"], chosen=[PAID], state="hold", why="protected_inventory_unreadable")
print("PASS no activation, no projected proof of actual shared-IP, client IPv4 or IPv6 forwarding")

for name, raw in [
    ("duplicate JSON key", '{"running":"a","running":"b"}'),
    ("unexpected authorization field", '{"write_authorized":true}'),
    ("trailing JSON value", '{"running":"a"} {}'),
    ("input over cap", '{"running":"' + "x" * (4 << 20) + '"}'),
    ("snapshot over cap", '{"running":"' + "x" * (2 << 20) + 'x"}'),
]:
    result = subprocess.run([BIN, "ru-wan-legacy-preview", "PPPoE0"], input=raw,
                            text=True, capture_output=True, timeout=5)
    assert result.returncode == 1 and result.stdout == "", name
    print("PASS", name)
