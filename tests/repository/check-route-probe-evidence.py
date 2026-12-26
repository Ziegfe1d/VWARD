#!/usr/bin/env python3
"""P-7: configuration membership and a router route never prove a client's path."""
import json
import os
import shutil
import subprocess
import tempfile
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
with tempfile.TemporaryDirectory() as td:
    t=Path(td);(t/'root/tmp').mkdir(parents=True)
    cfg=t/'running';cfg.write_text('object-group fqdn AdaptiveAuto\n    include api.ozon.ru\n!\ndns-proxy\n    route object-group AdaptiveAuto Wireguard0 auto\n!\n')
    ndm=t/'ndmc';ndm.write_text(f'''#!/bin/sh
case "$ROUTE_TEST_CONFIG" in
 missing) exit 1 ;;
 truncated) printf 'object-group fqdn AdaptiveAuto\\n    include api.ozon.ru\\n'; exit 0 ;;
 rejected) cat "{cfg}"; printf 'Command::Base error: incomplete response\\n'; exit 0 ;;
esac
cat "{cfg}"
''');ndm.chmod(0o755)
    resolve=t/'resolve';resolve.write_text('''#!/bin/sh
case "$1" in
 api.ozon.ru) echo 'Name: api.ozon.ru'; echo 'Address 1: 192.0.2.10' ;;
 lampa.mx) echo 'Name: lampa.mx'; echo 'Address 1: 198.51.100.20' ;;
 timeout.example) echo 'Name: timeout.example'; exit 143 ;;
 *) exit 1 ;;
esac
''');resolve.chmod(0o755)
    ip=t/'ip';ip.write_text('''#!/bin/sh
[ "$1 $2" = 'route get' ] || exit 99
case "$3" in
 192.0.2.10) echo '192.0.2.10 via 192.0.2.1 dev eth9 src 192.0.2.2' ;;
 198.51.100.20) echo '198.51.100.20 dev tun9 src 198.51.100.2' ;;
 *) exit 1 ;;
esac
''');ip.chmod(0o755)
    env=os.environ|{'VWARD_NDMC':str(ndm),'VWARD_ROOT_PREFIX':str(t/'root'),'VWARD_RESOLVE4_BIN':str(resolve),'VWARD_IP_BIN':str(ip),'VWARD_CONSOLE_CACHE_DIR':str(t/'cache'),'REQUEST_METHOD':'GET','JQ':shutil.which('jq')}
    def probe(kind,value):
        r=subprocess.run(['sh',str(ROOT/'web/cgi-bin/api.cgi')],env=env|{'QUERY_STRING':f'action=route-probe&type={kind}&value={value}'},capture_output=True,text=True,timeout=20)
        x=json.loads(r.stdout.split('\n\n',1)[1]);assert x.get('ok'),x;return x
    oz=probe('domain','api.ozon.ru')
    assert oz['routes']==[{'group':'AdaptiveAuto','interface':'Wireguard0'}],oz
    assert oz.get('router_routes')==[{'ip':'192.0.2.10','known':True,'device':'eth9','gateway':'192.0.2.1','source':'192.0.2.2'}],oz
    assert oz.get('client_path_verified') is False,oz
    assert oz['config_read'] is True,oz
    la=probe('domain','lampa.mx')
    assert la['routes']==[] and la['router_routes'][0]['device']=='tun9',la
    sc=probe('domain','game.example')
    assert sc['dns']['ipv4']==[] and sc['router_routes']==[] and sc['client_path_verified'] is False,sc
    interrupted=probe('domain','timeout.example')
    assert interrupted['dns']['ipv4']==[] and interrupted['router_routes']==[] and interrupted['client_path_verified'] is False,interrupted
    ipx=probe('ip','198.51.100.20')
    assert ipx['router_routes'][0]['device']=='tun9' and ipx['configured_route'] is False,ipx
    assert probe('ip','203.0.113.77')['router_routes'][0]['known'] is False
    env['VWARD_ROUTE_PROBE_KERNEL']='0'
    assert probe('domain','lampa.mx')['router_routes']==[]
    for mode in ('missing','truncated','rejected'):
        env.update(ROUTE_TEST_CONFIG=mode, VWARD_CONSOLE_CACHE_DIR=str(t/mode), VWARD_ROUTE_PROBE_KERNEL='1')
        unavailable=probe('domain','api.ozon.ru')
        assert unavailable['config_read'] is False and unavailable['groups']==[],(mode,unavailable)
        assert unavailable['dns']['ipv4']==oz['dns']['ipv4'] and unavailable['router_routes']==oz['router_routes'],(mode,unavailable)
print('ROUTE_PROBE_EVIDENCE=PASS')
# Render the actual UI function: an absent category/list must not be called ISP.
js=(ROOT/'web/assets/vward-console.js').read_text()
fn=js[js.index('function probeText(r) {'):js.index('const ADSV =')]
node=shutil.which('node')
assert node, 'node is required for route evidence rendering'
script='''const esc=String; const tunLabel=String;
const kv=r=>JSON.stringify(r.filter(Boolean));
const st=()=>({wg:{interfaces:[]}}); const prof=()=>({tunnel_interface:'Wireguard0',wan_interface:'ISP'});
const siteState=()=>({}); const errText=()=>'';
'''+fn+'''
const assert=require('node:assert/strict');
// The verdict on top, the router's route and DNS folded under «Подробности» (owner 12.11.2026).
const both=r=>probeText(r)+probeDetails(r);
let text=both({value:'lampa.mx',x:{ok:true,type:'domain',value:'lampa.mx',routes:[],groups:[],dns:{ipv4:['198.51.100.20']},router_routes:[{ip:'198.51.100.20',known:true,device:'tun9',gateway:'',source:''}]}});
assert(!text.includes('через провайдера (без VPN)'),text);
assert(text.includes('tun9') && text.includes('путь самого устройства'),text);
assert(text.includes('в полученном снимке совпадений в доменных списках не найдено') && !text.includes('напрямую'),text);
text=both({x:{ok:true,type:'domain',value:'lampa.mx',routes:[],groups:[],dns:{ipv4:[]},router_routes:[]}});
assert(text.includes('в полученном снимке совпадений в доменных списках не найдено') && !text.includes('напрямую'),text);
text=both({x:{ok:true,type:'domain',value:'lampa.mx',config_read:false,routes:[],groups:[],dns:{ipv4:['198.51.100.20']},router_routes:[]}});
assert(text.includes('настройки доменных списков недоступны') && !text.includes('совпадений'),text);
// The router's own address (lo) is not shown as the site's route or DNS answer.
text=both({x:{ok:true,type:'domain',value:'claude.ai',routes:[],groups:[],dns:{ipv4:['160.79.104.10','192.168.1.1']},router_routes:[{ip:'160.79.104.10',known:true,device:'eth3',gateway:'100.84.0.1'},{ip:'192.168.1.1',known:true,device:'lo'}]}});
assert(!text.includes('192.168.1.1') && !text.includes(' lo'),text);
text=probeText({x:{ok:true,type:'ip',value:'198.51.100.20',configured_route:false,router_routes:[{ip:'198.51.100.20',known:true,device:'tun9'}]}});
assert(!text.includes('через провайдера (без VPN)') && text.includes('tun9'),text);
text=both({x:{ok:true,type:'domain',value:'game.example',routes:[],dns:{ipv4:[]},router_routes:[]}});
assert(!text.includes('через провайдера (без VPN)') && text.includes('не определены'),text);
console.log('ROUTE_PROBE_UI_EVIDENCE=PASS');
'''
r=subprocess.run([node,'-e',script],capture_output=True,text=True)
assert r.returncode == 0,r.stderr
print(r.stdout.strip())
# The new explicit unverified HTTP state cannot look like the last historical success.
quality=js[js.index('const tqShort ='):js.index('const TQ_CRITERIA =')]
events=js[js.index('const TUNNEL_EV ='):js.index('const WAN_CLASS =')]
quality_script="""const assert=require('node:assert/strict');
const S={}; const TUNBUSY={}; const tunOff=()=>false;
const tq=()=>({last_loss:null,avg_ms:22,loss_pct:0});
const vlessOf=()=>true; const tqSpeed=()=>''; const fmtTime=String;
"""+quality+events+"""
assert.equal(tqShort({name:'OpkgTun0'}), 'Проверка не подтверждена');
assert.equal(tqText({name:'OpkgTun0',last_loss:null,avg_ms:22,loss_pct:0}), 'Проверка не подтверждена');
assert(tqText({name:'OpkgTun0',last_loss:100,up_pct:50}).startsWith('не отвечает'));
assert(tqText({name:'OpkgTun0',last_loss:0,avg_ms:22,loss_pct:0}).includes('22 мс'));
for(const k of ['HOLD_WG_UNVERIFIED','HOLD_WAN_UNVERIFIED','RECOVERY_UNVERIFIED','RECOVERY_HOLD_WAN_UNVERIFIED','UNKNOWN_HEALTH']) {
  assert(TUNNEL_EV[k] && TUNNEL_EV[k][0]==='warn',k);
}
console.log('TUNNEL_UNKNOWN_UI=PASS');
"""
r=subprocess.run([node,'-e',quality_script],capture_output=True,text=True)
assert r.returncode==0,r.stderr
print(r.stdout.strip())
