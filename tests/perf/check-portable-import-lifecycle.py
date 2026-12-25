#!/usr/bin/env python3
"""Portable add-only import on the real lab CLI, never a router adapter."""
import copy
import json
from pathlib import Path
import subprocess
import sys
import tempfile

EXE = Path(sys.argv[1]).resolve()
RAW = """interface OldTunnel
!
interface FixtureWAN
!
object-group fqdn manual
 description "owner description"
 include old.test
 exclude keep-exclusion.test
!
object-group fqdn other
 include untouched.test
!
dns-proxy
 route object-group other OldTunnel auto
!
"""
BASE = {"format": "vward-domain-list-lab-v1", "complete": True, "catalog_complete": True,
        "generation": "fixture-22", "catalog": [{"id": "service-a", "domains": ["service-a.test"]}],
        "base_running": RAW, "base_saved": RAW, "adopted_manual": {"manual": True},
        "references": {"manual": []}}
REQ = {"op": "portable-import", "group": "manual",
       "portable": {"include": ["new.test", "old.test"], "exclude": ["new-exclusion.test"]}}


class Fixture:
    def __init__(self, root, state=BASE):
        self.state = root / "state.json"
        self.request = root / "request.json"
        self.write(state)
        self.request.write_text(json.dumps(REQ))

    def write(self, x):
        self.state.write_text(json.dumps(x))

    def read(self):
        return json.loads(self.state.read_text())

    def call(self, op, *args):
        result = subprocess.run([str(EXE), op, str(self.state), *map(str, args)],
                                text=True, capture_output=True, timeout=12)
        assert result.stdout, result.stderr
        return result.returncode, json.loads(result.stdout)

    def preview(self, req=REQ):
        self.request.write_text(json.dumps(req))
        old = self.state.read_bytes()
        rc, value = self.call("plan", self.request)
        assert rc == 0 and old == self.state.read_bytes(), (rc, value)
        return value

    def apply(self, plan, fault=None):
        args = (self.request, plan["seal"])
        return self.call("apply", *args, *([fault] if fault else []))


with tempfile.TemporaryDirectory(prefix="vward-portable-tx-") as td:
    f = Fixture(Path(td))
    p = f.preview()
    assert p["state"] == "planned" and len(p["phases"]) == 1, p
    assert p["phases"][0]["commands"] == [
        "object-group fqdn manual include new.test",
        "object-group fqdn manual exclude new-exclusion.test",
    ]
    before = f.call("view")[1]["running"]
    assert f.apply(p) == (0, {"state": "committed"})
    after = f.call("view")[1]
    assert after["running"] == after["saved"]
    actual = after["running"]["Groups"]["manual"]
    assert set(actual["Include"]) == {"old.test", "new.test"}
    assert set(actual["Exclude"]) == {"keep-exclusion.test", "new-exclusion.test"}
    assert actual["Description"] == before["Groups"]["manual"]["Description"]
    assert after["running"]["Groups"]["other"] == before["Groups"]["other"]
    for k in ("Routes", "Interfaces", "DoH", "DNSOther", "NameServers", "IPRoutes"):
        assert after["running"].get(k) == before.get(k), k
    assert f.preview()["state"] == "unchanged"

def held(state, why, req=REQ):
    with tempfile.TemporaryDirectory(prefix="vward-portable-hold-") as td:
        f = Fixture(Path(td), state)
        p = f.preview(req)
        assert p == {"state": "hold", "reason": why}, p
        assert f.read() == state

held(BASE | {"adopted_manual": {}}, "manual_target_unverified")
held(BASE | {"references": {}}, "references_unverified")
held(BASE | {"references": {"manual": ["service-use"]}}, "target_referenced")
held(BASE | {"locks": {"manual": True}}, "target_referenced")
held(BASE | {"bindings": {"service-a": "manual"}}, "target_referenced")
routed = RAW.replace("route object-group other OldTunnel auto", "route object-group manual OldTunnel auto")
held(BASE | {"base_running": routed, "base_saved": routed}, "target_referenced")
held(BASE | {"complete": False}, "incomplete_snapshot")
held(BASE | {"base_saved": RAW.replace("old.test", "changed.test")}, "unsaved_snapshot")
held(BASE, "portable_rule_conflict", REQ | {"portable": {"include": ["keep-exclusion.test"], "exclude": []}})
held(BASE, "invalid_portable_rules", REQ | {"portable": {"include": ["new.test", "new.test"], "exclude": []}})
held(BASE, "invalid_portable_rules", REQ | {"portable": {"include": ["invalid name.test"], "exclude": []}})

with tempfile.TemporaryDirectory(prefix="vward-portable-drift-") as td:
    f = Fixture(Path(td))
    p = f.preview()
    drift = BASE | {"references": {"manual": ["new-reference"]}}
    f.write(drift)
    assert f.apply(p)[1]["reason"] == "snapshot_changed"
    assert f.read() == drift

for fault, expected in (("fail-save", "rolled_back"), ("lost-ack", "hold"), ("readback", "hold")):
    with tempfile.TemporaryDirectory(prefix="vward-portable-fault-") as td:
        f = Fixture(Path(td), copy.deepcopy(BASE))
        initial = f.call("view")[1]
        p = f.preview()
        rc, result = f.apply(p, fault)
        assert rc and result["state"] == expected, result
        if expected == "rolled_back":
            assert f.call("view")[1] == initial
            assert f.call("recover")[1]["state"] == "unchanged"
        else:
            exact = f.state.read_bytes()
            assert f.call("recover")[1]["reason"] == "unknown_ack"
            assert f.preview()["reason"] == "pending_recovery"
            assert f.state.read_bytes() == exact
print("PORTABLE_IMPORT_ISOLATED_LIFECYCLE=PASS scenarios=16")
