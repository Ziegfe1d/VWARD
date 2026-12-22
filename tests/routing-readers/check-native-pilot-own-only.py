#!/usr/bin/env python3
"""Exercise the actual guarded routing job with one tunnel in a local model.

The model is deliberately not client-scoped enforcement. It checks which
real command the producer attempts, plus saved/running preimages and journal.
"""
import re
from live_fixture import LiveFixture

with LiveFixture(vpns=1) as f:
    foreign = (
        "interface Wireguard0\n!\n"
        "ip name-server 192.0.2.53  "
        "\n!\n"
        "dns-proxy\n"
        "    https upstream https://control.example.test/dns-query domain keep.example\n"
        "    route object-group Foreign Wireguard0 auto\n!\n"
        "object-group fqdn Foreign\n    include keep.example\n!\n"
    )
    f.native.write_text(foreign)
    f.startup.write_bytes(f.native.read_bytes())
    original = f.native.read_bytes()
    r = f.invoke("vward_routing_live_service", "pilot-own-add", "svc",
                 "vpn", "VPN:Wireguard0", "default", 0)
    assert r.returncode == 0, (r.returncode, r.stdout, r.stderr)
    assert f.native.read_bytes() == f.startup.read_bytes()
    after = f.native.read_text()
    assert "object-group fqdn domain-list0" in after
    assert "object-group fqdn Foreign\n    include keep.example\n!" in after
    assert "https upstream https://control.example.test/dns-query domain keep.example" in after
    assert "ip name-server 192.0.2.53" in after

    r = f.invoke("vward_routing_live_service", "pilot-own-remove", "svc",
                 "off", "-", "-", 1)
    assert r.returncode == 0, (r.returncode, r.stdout, r.stderr)
    assert f.native.read_bytes() == original and f.startup.read_bytes() == original, (
        "running/startup preimages were not restored", f.native.read_text())
    for op in ("pilot-own-add", "pilot-own-remove"):
        assert (f.live / "journal" / op / "state").read_text() == "committed\n"
    commands = [row.split("\t", 1)[1] for row in f.calls.read_text().splitlines()]
    writes = [c for c in commands if not c.startswith(("show ", "more "))]
    assert "no object-group fqdn domain-list0" in writes and writes.count("system configuration save") == 2, writes
    allowed = re.compile(
        r"(?:system configuration save|(?:no )?object-group fqdn domain-list0(?: (?:include|exclude) [a-z.]+)?|"
        r"dns-proxy (?:no )?route object-group domain-list0 Wireguard0 auto)")
    assert all(allowed.fullmatch(c) for c in writes), ("foreign/global write reached NDMC", writes)
print("NATIVE_PILOT_OWN_ONLY=PASS one simulated tunnel, exact saved/running preimages, no global DNS write, own journal")
