#!/usr/bin/env python3
"""The actual route CGI keeps intentional DNS policy results distinct from a broken resolver."""
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path

ROOT = Path(__file__).resolve().parents[2]
API = ROOT / 'web/cgi-bin/api.cgi'
JS = (ROOT / 'web/assets/vward-console.js').read_text(encoding='utf-8')
with tempfile.TemporaryDirectory() as d:
    p = Path(d)
    state = p / 'state'; state.mkdir(); (state / 'media-owned').touch()
    helper = p / 'helper'; helper.write_text('#!/bin/sh\ncase "$1" in media-status|auto-status) printf "state=%s\\n" "$VWARD_TEST_DNS_STATE";; *) exit 1;; esac\n'); helper.chmod(0o700)
    env = os.environ | {'VWARD_DNS_PILOT_STATE': str(state), 'VWARD_DNS_MEDIA_BIN': str(helper), 'VWARD_ROUTE_INIT': '/bin/false', 'VWARD_ROOT_PREFIX': str(p), 'VWARD_CONSOLE_AUTH_CONF': str(p / 'auth'), 'VWARD_CONSOLE_CACHE_DIR': str(p / 'cache'), 'VWARD_RCI_BASE': 'http://127.0.0.1:1', 'VWARD_CORE_OWNED': str(p/'owned'), 'REQUEST_METHOD': 'GET', 'QUERY_STRING': 'action=route-data', 'JQ': shutil.which('jq'), 'CURL': '/bin/false'}
    shells = [["sh"]]
    busybox = os.environ.get("DNS_STATUS_BUSYBOX") or shutil.which("busybox")
    if busybox:
        shells.append([busybox, "ash"])
    for shell in shells:
        for observed, expected in [('waiting_doh','waiting_doh'), ('policy_blocked','policy_blocked'), ('preserved','preserved'), ('resolver_unavailable','resolver_unavailable'), ('forged','unverified')]:
            r = subprocess.run(shell + [str(API)], env=env | {'VWARD_TEST_DNS_STATE': observed}, capture_output=True, text=True, timeout=20)
            assert r.returncode == 0, r.stderr
            body = json.loads(r.stdout.split('\n\n',1)[1])
            assert body['media_dns']['state'] == expected and body['auto_dns']['state'] == expected, (observed, body['media_dns'], body['auto_dns'])
# Exact labels in both actual render mappings, never a success-style status.
for prefix, state in [('const autoDnsLabel = ', 'autoDns'), ('const mediaDnsLabel = ', 'mediaDns')]:
    mapping = JS.split(prefix,1)[1].split('}[' + state + ']',1)[0] + '}'
    for k, label in [('waiting_doh','Ожидает DoH'),('policy_blocked','Проверочный запрос отфильтрован')]:
        assert f"{k}: '{label}'" in mapping, (prefix,k)
assert "/^(ready|off|idle)$/.test(autoDns)" in JS and "mediaDns === 'ready' ? '' : 'warn'" in JS
print(f'DNS_HANDOVER_STATUS=PASS (five CGI states x {len(shells)} shells, two UI mappings)')
