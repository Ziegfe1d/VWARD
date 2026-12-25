#!/usr/bin/env python3
"""Every bundled AI service, real writer over a stateful transport, no network."""
import json
import sys
import tempfile
from pathlib import Path
import service_fixture as fixture
from doh_fixture import responder
from agh_fixture import install as agh_install
from ai_bulk_fixture import launch_bulk, wait_bulk

catalog = json.loads((fixture.ROOT / 'components/console/data/services-catalog.json').read_text())
services = [s for s in catalog['services'] if s['category'] == 'ai']
DNS = '''
if cmd.startswith('dns-proxy https upstream ') or cmd.startswith('dns-proxy no https upstream '):
    start = lines.index('dns-proxy'); end = lines.index('!', start)
    neg = cmd.startswith('dns-proxy no ')
    line = '    ' + cmd[len('dns-proxy no ' if neg else 'dns-proxy '):]
    if neg:
        if line not in lines[start:end]: print('error: not found'); sys.exit(0)
        lines.remove(line)
    elif line not in lines[start:end]:
        if sum('https upstream ' in l and ' domain ' in l for l in lines[start:end]) >= 8:
            print('error: limit'); sys.exit(0)
        lines.insert(end, line)
    save()
'''

bulk_only = '--bulk-only' in sys.argv[1:]
for store in (() if bulk_only else ('keenetic', 'agh')):
    for service in services:
        with tempfile.TemporaryDirectory() as td:
            s = fixture.Services(Path(td))
            s.cat.write_text(json.dumps(catalog))
            responder(Path(td), s.env)
            ndmc = Path(s.env['VWARD_NDMC'])
            ndmc.write_text(ndmc.read_text().replace('if w[:1] == ["dns-proxy"]:', DNS + '\nif w[:1] == ["dns-proxy"]:'))
            (s.etc / 'smartdns.conf').write_text('SMARTDNS_STORE=' + store + '\nSMARTDNS_URL=https://dns.example.test/dns-query/synthetic\n')
            yaml = agh_install(Path(td), s.env) if store == 'agh' else None
            for mode in ('vpn', 'vpn:Wireguard0', 'dns', 'dns', 'isp', 'isp', 'vpn'):
                r = s.run('ai', service['id'], mode)
                assert r.returncode == 0, (service['id'], mode, r.stdout, r.stderr)
                config = s.cfg.read_text()
                enabled = s.state.read_text() if s.state.exists() else ''
                if mode.startswith('vpn'):
                    assert service['id'] + '\t' in enabled
                    assert ' Wireguard0 auto' in config and 'https upstream' not in config
                    assert config.count('object-group fqdn ') == 1
                else:
                    assert not enabled and 'object-group fqdn ' not in config
                    assert (('https upstream' in config) if yaml is None else ('[/' in yaml.read_text())) == (mode == 'dns')


# Existing group operation covers precisely the same set, not a hardcoded ChatGPT path.
with tempfile.TemporaryDirectory() as td:
    s = fixture.Services(Path(td)); s.cat.write_text(json.dumps(catalog))
    responder(Path(td), s.env)
    yaml = agh_install(Path(td), s.env)
    (s.etc/'smartdns.conf').write_text('SMARTDNS_STORE=agh\nSMARTDNS_URL=https://dns.example.test/dns-query/synthetic\n')
    timings = []
    for mode in ('auto', 'dns', 'isp'):
        receipt, ack = launch_bulk(s, mode)
        outcome, elapsed = wait_bulk(s, receipt)
        assert outcome["finished"] and outcome["rc"] == 0, outcome
        seen = {m["id"] for m in outcome["members"] if m["state"] == "verified"}
        assert seen == {row["id"] for row in services}, (mode, outcome)
        if mode == 'auto':
            assert {l.split('\t')[0] for l in s.state.read_text().splitlines()} == seen
        else:
            assert not s.state.read_text() and 'object-group fqdn ' not in s.cfg.read_text()
            assert ('[/' in yaml.read_text()) == (mode == 'dns')
        timings.append(f"{mode}:ack={ack:.3f}s/completion={elapsed:.3f}s")
        print("AI_CATALOG_BULK=" + timings[-1], flush=True)
matrix = "bulk VPN/DNS/ISP only" if bulk_only else "2 stores + group VPN/DNS/ISP"
print(f'{"AI_CATALOG_BULK_ONLY" if bulk_only else "AI_CATALOG_CYCLE"}=PASS services={len(services)} {matrix} ({"; ".join(timings)})')
