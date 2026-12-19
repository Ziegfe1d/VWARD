#!/usr/bin/env python3
"""First service switch. The panel must obtain a fresh, scoped choice before writing."""
import json
import re
import tempfile
from pathlib import Path
from service_fixture import Services

G = 'domain-list7'
T = 'Wireguard0'


def fixture(tmp, name='one', route=T+' auto', extra='', groups=''):
    s = Services(Path(tmp))
    s.hosts = [f'{part}.{name}.example.org' for part in ('home', 'api', 'media')]
    s.id = s.hosts[0]
    s.catalog['services'] = [dict(id=s.id, category='ai', title=name,
                                  domains=s.hosts+['unused.example.org'],
                                  routing_dependencies=[dict(host=h, required=True) for h in s.hosts])]
    s.cat.write_text(json.dumps(s.catalog))
    s.cfg.write_text(s.cfg.read_text().replace('dns-proxy\n', f'dns-proxy\n    route object-group {G} {route}\n') +
                     f'object-group fqdn {G}\n    description "My list"\n    include {s.id}\n'
                     f'    exclude private.{s.id}\n' + extra + '!\n' + groups)
    (s.etc/'route-engine').mkdir()
    s.conf = s.etc/'route-engine/domain-lists.conf'
    s.conf.write_text(f'managed.{G}=1\n')
    return s


def preview(s):
    before = s.cfg.read_bytes()
    r = s.run('service', 'on', s.id, 'auto')
    assert r.returncode and s.cfg.read_bytes() == before and not (s.state.exists() and s.state.read_text()), r.stdout
    token = re.search(r'^info.complete=([0-9a-f]{64})\|domain-list7\|', r.stdout, re.M)
    assert token, r.stdout + r.stderr
    return token[1]


def apply(s, token):
    return s.run('service', 'on', s.id, 'auto', token)


for name in ['one', 'two']:
    for n in [1, 2, 3]:
        with tempfile.TemporaryDirectory() as tmp:
            s = fixture(tmp, name, extra=''.join(f'    include {h}.{name}.example.org\n' for h in ['api', 'media'][:n-1]))
            before = s.cfg.read_text()
            token = preview(s)
            r = apply(s, token)
            assert not r.returncode, r.stdout + r.stderr
            after = s.cfg.read_text()
            assert all(after.count('include '+h+'\n') == 1 for h in s.hosts)
            assert 'unused.example.org' not in after and after.count('object-group fqdn ') == 1
            assert 'exclude private.'+s.id in after
            assert not (s.etc/'services/owned'/G).exists()
            assert s.state.read_text() == f'{s.id}\t{G}\tauto\n'
            assert not s.run('service', 'on', s.id, 'auto').returncode
            assert s.cfg.read_text() == after
            assert not s.run('service', 'off', s.id).returncode
            assert s.cfg.read_text() == before and not s.state.read_text()
            assert not apply(s, preview(s)).returncode and s.cfg.read_text() == after

for case, route, extra, other, reason in [
    ('wan', 'ISP auto', '', '', 'ISP'),
    ('different VPN', 'Wireguard1 auto', '', '', 'Wireguard1'),
    ('exclusive', T, '', '', 'Exclusive'),
    ('exclude', T+' auto', '    exclude media.one.example.org\n', '', 'media.one.example.org'),
    ('mixed', T+' auto', '    include elsewhere.example.net\n', '', 'Смешанная'),
    ('ambiguous', T+' auto', '', 'object-group fqdn More\n    include api.one.example.org\n!\n', 'More'),
    ('capacity', T+' auto', ''.join(f'    exclude {i}.example.net\n' for i in range(297)), '', '300'),
    ('dns', T+' auto', '', 'ip name-server 192.0.2.1 api.one.example.org\n', 'DNS'),
    ('unmanaged', T+' auto', '', '', 'под управление'),
    ('optout', T+' auto', '', '', 'отключено'),
]:
    with tempfile.TemporaryDirectory() as tmp:
        s = fixture(tmp, route=route, extra=extra, groups=other)
        if case == 'unmanaged':
            s.conf.unlink()
        if case == 'optout':
            with s.conf.open('a') as f:
                f.write('service_adopt=0\n')
        before = s.cfg.read_bytes()
        r = s.run('service', 'on', s.id, 'auto')
        assert r.returncode and reason in r.stdout, (case, r.stdout, r.stderr)
        assert before == s.cfg.read_bytes() and not s.state.exists()

for case in ('rename', 'revoke', 'route', 'missing', 'incomplete', 'refuse', 'write reply', 'save reply', 'edit after'):
    with tempfile.TemporaryDirectory() as tmp:
        s = fixture(tmp)
        token = preview(s)
        if case == 'rename':
            s.cfg.write_text(s.cfg.read_text().replace('My list', 'New title'))
        if case == 'revoke':
            s.conf.write_text(f'managed.{G}=0\n')
        if case == 'route':
            s.cfg.write_text(s.cfg.read_text().replace(T+' auto', 'ISP auto'))
        if case == 'missing':
            s.cfg.write_text('interface Wireguard0\n!\ndns-proxy\n!\n')
        if case == 'incomplete':
            s.cfg.write_text(s.cfg.read_text().rstrip()[:-1])
        if case == 'refuse':
            s.reject('include media.one.example.org')
        if case in ('write reply', 'save reply'):
            ndmc = s.tmp/'ndmc'
            cmd = 'system configuration save' if case == 'save reply' else 'include media.one.example.org'
            needle = 'print("saved")' if case == 'save reply' else 'cfg.write_text("\\n".join(lines) + "\\n")'
            mock = ndmc.read_text()
            assert needle in mock
            ndmc.write_text(mock.replace(needle, needle + '; lost=Path(str(cfg)+".lost"); '
                f'("{cmd}" in cmd and not lost.exists()) and (lost.touch() or sys.exit(124))'))
        before = s.cfg.read_bytes()
        r = apply(s, token)
        if case == 'edit after':
            assert not r.returncode
            s.cfg.write_text(s.cfg.read_text().replace('My list', 'Changed'))
            before = s.cfg.read_bytes()
            r = s.run('service', 'off', s.id)
            assert r.returncode and before == s.cfg.read_bytes() and s.state.read_text()
            continue
        assert r.returncode and before == s.cfg.read_bytes(), (case, r.stdout, r.stderr, s.cfg.read_text())
        assert not s.state.exists()
        if case in ('write reply', 'save reply'):
            assert Path(str(s.cfg)+'.lost').exists()
        if case in ('rename', 'revoke', 'route', 'missing', 'incomplete'):
            assert all(l == 'show running-config' for l in Path(str(s.cfg)+'.log').read_text().splitlines())
# The same learned IP via another interface is ambiguous, including IPv6.
for family, address in [('ipv4','198.51.100.10'),('ipv6','2001:db8::10')]:
    with tempfile.TemporaryDirectory() as tmp:
        s = fixture(tmp, groups='object-group fqdn Direct\n    include other.example.org\n!\ndns-proxy\n    route object-group Direct ISP auto\n!\n')
        learned = s.tmp/'learned'
        curl = s.tmp/'curl'
        curl.write_text(f'#!/bin/sh\ncat "{learned}"\n')
        def entry(g, host):
            return {'group-name':g,'entry':{'fqdn':host,family:{'address':address}}}
        learned.write_text(json.dumps({'group':[entry(G,s.id)]}))
        token = preview(s)
        before = s.cfg.read_bytes()
        learned.write_text(json.dumps({'group':[entry(G,s.id),entry('Direct','other.example.org')]}))
        r = apply(s, token)
        assert r.returncode and 'общий IP' in r.stdout and before == s.cfg.read_bytes() and not s.state.exists(), r.stdout
print('SERVICE_COMPLETION=PASS')
