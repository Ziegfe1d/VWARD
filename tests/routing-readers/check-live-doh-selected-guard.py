#!/usr/bin/env python3
"""Public service command through the actual installed routing coordinator."""
from live_fixture import LiveFixture
from fixture import digest, ROOT
with LiveFixture() as f:
    f.install_console()
    # Existing fixture offers svc with explicit catalog domains. This is a
    # desired user choice only, no DNS profile or observation fabricated.
    for name,value in [('doh-catalog.private','VWARD_DOH_CATALOG_V1\t1\ns1\thttps://dns.example/query\n'),
                       ('doh-service-intents.private','VWARD_DOH_INTENT_V1\t1\nsvc\ts1\twait\n')]:
        path=f.etc/name;path.write_text(value);path.chmod(0o600)
    before=f.native.read_bytes();saved=f.startup.read_bytes()
    # Existing non-VPN OFF is already a no-op, must not fabricate a route.
    no=f.console('service','off','svc')
    assert no.returncode==0 and 'result=unchanged' in no.stdout,(no.stdout,no.stderr)
    state=digest(f.live)
    denied=f.console('service','on','svc','Wireguard0')
    assert denied.returncode==75 and 'error=routing_not_applied' in denied.stdout,(denied.returncode,denied.stdout,denied.stderr)
    assert digest(f.live)==state and f.native.read_bytes()==before and f.startup.read_bytes()==saved
    assert not f.calls.exists() or all(row.endswith('\tshow running-config') for row in f.calls.read_text().splitlines())
    # A missing read-only installed helper cannot be treated as unselected.
    # Invoke public source entry while retaining actual installed coordinator.
    f.console_path.unlink()
    f.console_path=ROOT/'components/console/scripts/vward-console-config.sh'
    absent=f.console('service','on','svc','Wireguard0')
    assert absent.returncode==75 and 'scope_unverified' in absent.stdout,(absent.returncode,absent.stdout,absent.stderr)
    assert digest(f.live)==state and f.native.read_bytes()==before and f.startup.read_bytes()==saved
    # Malformed persisted intent gets the same fail-closed result.
    (f.etc/'doh-service-intents.private').write_text('bad intent\n')
    malformed=f.console('service','on','svc','Wireguard0')
    assert malformed.returncode==75 and 'scope_unverified' in malformed.stdout,(malformed.returncode,malformed.stdout,malformed.stderr)
    assert digest(f.live)==state and f.native.read_bytes()==before and f.startup.read_bytes()==saved

print('LIVE_DOH_SELECTED_GUARD=PASS: idempotent OFF, selected service ON refused under coordinator lock; zero native or durable decision writes')
