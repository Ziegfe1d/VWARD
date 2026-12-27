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
# Render the actual Routes page with the default fold state and after opening
# Advanced. A non-ready media resolver warning must always stay visible; only
# ready/off media rows may move into Advanced. An intentional wait/block is
# still a warning, never a success badge on either role.
probe = r'''
const fs=require('node:fs'),vm=require('node:vm'),assert=require('node:assert/strict');
const src=fs.readFileSync('web/assets/vward-console.js','utf8').split("\n$('backBtn').innerHTML = ico('back');")[0];
const cx={window:{addEventListener(){},matchMedia(){return {matches:false,addEventListener(){}}}},
 document:{addEventListener(){}},location:{pathname:'/',hostname:'panel.example',hash:'',protocol:'http:'},
 URL,URLSearchParams,setTimeout(){},clearTimeout(){}};
vm.runInNewContext(src+`
current='routes';S.config={ok:true,writable:true};S.status={ok:true};
globalThis.view=(media,auto)=>{S.route={ok:true,media_dns:{state:media},auto_dns:{state:auto}};return RENDER.routes();};
globalThis.toggle=()=>foldToggle(foldKey('Расширенные'));
`+'\n})();',cx);
function rows(html,key) {
  return [...html.matchAll(new RegExp('data-key="'+key+'"[^>]*><dt>.*?</dt><dd>(.*?)</dd>','g'))].map(m=>m[1]);
}
function warn(html,key,label) {
  const got=rows(html,key);assert.equal(got.length,1,key);
  assert.match(got[0],/class="pill warn"/);assert.ok(got[0].includes(label),label);
}
function normal(html,key,label) {
  const got=rows(html,key);assert.equal(got.length,1,key);
  assert.match(got[0],/class="num(?: none)?"/);assert.doesNotMatch(got[0],/class="pill warn"/);
  assert.ok(got[0].includes(label),label);
}
const bad=[['waiting_doh','Ожидает DoH'],['policy_blocked','Проверочный запрос отфильтрован'],
 ['preserved','Прежняя пересылка сохранена'],['resolver_unavailable','Нет подтверждённого DNS-ответа'],
 ['unverified','Состояние не подтверждено'],['waiting_vpn','Ожидает VPN'],['recovering','Проверяется'],
 ['recovery_required','Требуется восстановление']];
for(const [state,label] of bad){
  const closed=cx.view(state,state);
  assert.match(closed,/data-fold="routes\|Расширенные" aria-expanded="false"/);
  warn(closed,'Ручные DNS-зоны',label);warn(closed,'Состояние авторежима',label);
  cx.toggle();const opened=cx.view(state,state);
  assert.match(opened,/data-fold="routes\|Расширенные" aria-expanded="true"/);
  warn(opened,'Ручные DNS-зоны',label);warn(opened,'Состояние авторежима',label);
  cx.toggle();
}
for(const [state,media,auto] of [['ready','Подключён','Пересылка подтверждена'],['off','Выключено','Выключен']]){
  const closed=cx.view(state,state);
  assert.equal(rows(closed,'Ручные DNS-зоны').length,0);
  normal(closed,'Состояние авторежима',auto);
  cx.toggle();const opened=cx.view(state,state);
  normal(opened,'Ручные DNS-зоны',media);normal(opened,'Состояние авторежима',auto);
  cx.toggle();
}
normal(cx.view('off','idle'),'Состояние авторежима','Ожидает подтверждённых доменов');
'''
subprocess.run(['node','-e',probe], cwd=ROOT, check=True, timeout=30)
print(f'DNS_HANDOVER_STATUS=PASS (five CGI states x {len(shells)} shells, two UI mappings, 21 rendered states)')
