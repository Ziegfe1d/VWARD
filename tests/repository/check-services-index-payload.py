#!/usr/bin/env python3
"""The service index asks only for route summaries; missing/stale snapshots are unknown.
Benchmark against the real CGI with a synthetic 192 x 12 inventory and no network.
"""
import json, os, shutil, statistics, subprocess, tempfile, time
from pathlib import Path
src=Path(__file__).resolve().parents[2]
js=(src/'web/assets/vward-console.js').read_text()
listdeps=next(l for l in js.splitlines() if "'d-services': { title:" in l)
assert "'listsOverview'" in listdeps and "'lists'" not in listdeps, "index still asks for all domains"
assert "if (id.startsWith('s-')) keys.push('services', 'svcd', 'lists'" in js
assert "listsOverview: () => apiGet('lists-data', { view: 'summary' })" in js
assert "load('lists', true, true)" in js[js.index('async function serviceJob('):]
frag=js[js.index('function svcVia('):js.index('\nfunction servicePage(')]
node="""
const assert=require('node:assert/strict'), svcCatTunnel=()=>'',tunLabel=x=>x;
const S={lists:null,listsOverview:null,services:{services:[]},errors:{},loadedAt:{listsOverview:Date.now()}};
const KEY_TTL={listsOverview:110},e={id:'video',group:'g',tunnel:'auto'},unknown='маршрут не подтверждён';
"""
node+=frag+"""
assert.equal(svcVia(e,true),unknown);
S.listsOverview={ok:true,lists:[{name:'g',route:'ISP'}]};assert.match(svcVia(e,true),/ISP/);
S.errors.listsOverview='unavailable';assert.equal(svcVia(e,true),unknown);
delete S.errors.listsOverview;S.listsOverview.stale_at=10;assert.equal(svcVia(e,true),unknown);
delete S.listsOverview.stale_at;S.loadedAt.listsOverview=1;assert.equal(svcVia(e,true),unknown);
S.loadedAt.listsOverview=Date.now();S.listsOverview.lists=[];assert.equal(svcVia(e,true),unknown);
S.listsOverview.lists=[{name:'g',route:''}];assert.equal(svcVia(e,true),unknown);
S.lists={ok:true,lists:[{name:'g',route:'tun0',domains:['example.test']}]};
assert.match(svcVia(e,false),/tun0/);assert.equal(svcVia(e,true),unknown);
"""
subprocess.run(['node','-e',node],check=True)
# A summary already in flight must not revive the pre-write route after full readback.
loadfn=js[js.index('async function load(key, force, afterWrite)'):js.index('const st = () =>')]
race="""
const assert=require('node:assert/strict'),inflight={},resourceRetries={},resourceTargets={},scopedResources=new Set();
const S={listsOverview:{was:'old'},errors:{},loadedAt:{listsOverview:1},cached:{}};
const resourceRequestKey=k=>k, resourceData=k=>S[k], resourceError=()=>'', freshResource=()=>false,cacheWrite=()=>{};
let resolves=[];const LOADERS={listsOverview:()=>new Promise(r=>resolves.push(r)),lists:async()=>({ok:true,lists:[{domains:['readback.test']}]})};
"""
race+=loadfn+"""
(async()=>{
 const old=load('listsOverview',true);await load('lists',true,true);
 assert.equal(S.listsOverview,null);assert.deepEqual(S.lists.lists[0].domains,['readback.test']);
 const next=load('listsOverview',true,true);assert.equal(resolves.length,2);
 resolves[1]({ok:true,lists:[{route:'new'}]});await next;
 resolves[0]({ok:true,lists:[{route:'old'}]});await old;
 assert.equal(S.listsOverview.lists[0].route,'new');
})().catch(e=>{console.error(e);process.exitCode=1;});
"""
subprocess.run(['node','-e',race],check=True)
with tempfile.TemporaryDirectory() as d:
 d=Path(d); (d/'shared').mkdir(); cfg=d/'shared/running-config'; calls=d/'calls'
 cfg.write_text(''.join(f'object-group fqdn g{i}\n'+''.join(f'    include d{k}.s{i}.test\n' for k in range(12))+'!\n' for i in range(192))+'dns-proxy\n'+''.join(f'    route object-group g{i} ISP auto\n' for i in range(192))+'!\n')
 ndmc=d/'ndmc';ndmc.write_text('#!/bin/sh\necho "$2" >> "$TESTCALLS"\n[ "$2" != "show running-config" ] || cat "$VWARD_KCACHE/running-config"\n');ndmc.chmod(0o700)
 profile=d/'profile';profile.write_text('vward_profile_load(){ :; }\n_vward_kc_fresh(){ [ -s "$VWARD_KCACHE/running-config" ] && [ "${AGE:-0}" -lt "$1" ]; }\n')
 env={**os.environ,'VWARD_PROFILE_LIB':str(profile),'VWARD_KCACHE':str(d/'shared'),'VWARD_NDMC':str(ndmc),'VWARD_CONSOLE_SESSIONS':str(d/'sessions'),'VWARD_CONSOLE_CACHE_DIR':str(d/'cache'),'VWARD_PANEL_AUTH_DIR':str(d/'auth'),'CURL':'/bin/false','JQ':shutil.which('jq'),'TESTCALLS':str(calls),'VWARD_RCI_BASE':'http://127.0.0.1:1','REQUEST_METHOD':'GET'}
 def get(q,age=0):
  at=time.monotonic(); raw=subprocess.run(['sh',str(src/'web/cgi-bin/api.cgi')],env={**env,'AGE':str(age),'QUERY_STRING':'action=lists-data'+q},stdout=subprocess.PIPE,stderr=subprocess.PIPE,timeout=10,check=True).stdout.split(b'\n\n',1)[1]
  return json.loads(raw),len(raw),round((time.monotonic()-at)*1000,2)
 measurements={'full':[],'summary':[]}
 for k in range(5):
  for tag in (('full','summary') if k%2==0 else ('summary','full')):
   old=calls.read_text().splitlines() if calls.exists() else []
   z,size,elapsed=get('&view=summary' if tag=='summary' else ''); assert z['ok'] and len(z['lists'])==192
   now=calls.read_text().splitlines() if calls.exists() else []; delta=now[len(old):]
   assert {v['route'] for v in z['lists']}=={'ISP'}
   if tag=='summary': assert all('domains' not in v and 'addresses' not in v for v in z['lists']) and not delta
   else: assert len(z['lists'][0]['domains'])==12 and 'show running-config' in delta
   measurements[tag].append([size,elapsed,delta])
 z,_,_=get('&view=summary',120);assert z['ok'] and z['stale_at']
 cfg.unlink(); z,_,_=get('&view=summary'); assert not z['ok'] and z['error']=='router_config_unavailable'
 assert measurements['summary'][0][0]<measurements['full'][0][0]
 print(json.dumps(measurements));print('SERVICES_INDEX_PAYLOAD=PASS')
