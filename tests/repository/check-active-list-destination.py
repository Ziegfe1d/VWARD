#!/usr/bin/env python3
"""Functional host fixture for S91 + Go + loopback RCI + independent flash. Never runs on a router."""
import hashlib
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
import os
from pathlib import Path
import shutil
import socket
import subprocess
import sys
import tempfile
import threading

P = Path
BASE = """! $$$ Model: fixture
! $$$ Version: 5.1
! $$$ Agent: fixture
system
!
interface OpkgTun0
!
object-group fqdn Source
 include one.example.org
 include keep.example.org
!
object-group fqdn Destination
 include existing.example.org
!
dns-proxy
 route object-group Source OpkgTun0 auto reject
 route object-group Destination OpkgTun0 auto reject
!
"""
CMD = "object-group fqdn Destination include one.example.org"
SAVE = "system configuration save"
raw = BASE
post = []
read = []
mode = "ok"

class RCI(BaseHTTPRequestHandler):
    def log_message(self, fmt, *args):
        pass
    def reply(self, body):
        data = json.dumps(body).encode()
        self.send_response(200)
        self.send_header("Content-Length",str(len(data)))
        self.end_headers()
        self.wfile.write(data)
    def do_GET(self):
        read.append(self.path)
        if self.path == "/rci/show/running-config":
            self.reply({"message":raw.splitlines()})
        elif self.path == "/rci/object-group/fqdn":
            self.reply({"Source":{"include":["one.example.org","keep.example.org"]},
                        "Destination":{"include":["existing.example.org"] + (["one.example.org"] if "existing.example.org\n include one.example.org" in raw else [])}})
        elif self.path == "/rci/dns-proxy":
            self.reply({"route":[{"object-group":g,"interface":"OpkgTun0","auto":True,"reject":True} for g in ("Source","Destination")]})
        else: self.send_error(404)
    def do_POST(self):
        global raw
        req=json.loads(self.rfile.read(int(self.headers['content-length'])))
        if self.path != "/rci/" or len(req)!=1:
            self.send_error(400); return
        cmd=req[0]['parse']; post.append(cmd)
        if cmd==CMD:
            raw=raw.replace(' include existing.example.org\n',' include existing.example.org\n include one.example.org\n',1)
        elif cmd==SAVE:
            if mode != 'missing-save': P('/tmp/flash').write_text(raw)
        else:
            self.send_error(400); return
        self.reply([{'parse':{'status':[{'status':'message'}]}}])

def inner():
    global raw,mode
    # A test fixture never binds port 79 elsewhere or contacts a real router.
    port=int(os.environ.get('STAGE_TEST_PORT','79'))
    assert (port==79 and os.environ.get('STAGE_NS') and os.readlink('/proc/self/ns/net')!=os.environ['STAGE_NS']) or (1024<=port<=65535 and os.environ.get('STAGE_TEST_PORT'))
    assert P('/stage-synthetic').is_file() and P('/bin/ndmc').read_text().startswith('#!/bin/sh\n# test-only saved reader')
    if port==79 and P('/sys/class/net').is_dir(): assert set(os.listdir('/sys/class/net')) <= {'lo'}
    services=P('/opt/etc/vward/services'); rt=P('/opt/etc/vward/route-engine')
    for d in (rt,services/'owned',P('/opt/share/vward/console')):
        d.mkdir(mode=0o700,parents=True,exist_ok=True)
    (services/'enabled.tsv').write_text('service-a\tSource\tauto\nservice-b\tDestination\tOpkgTun0\n')
    profile=P('/opt/etc/vward/device.conf'); profile.write_text('VWARD_POLICY_GROUP=AdaptiveAuto\nVWARD_TUNNEL_INTERFACE=OpkgTun0\n'); profile.chmod(0o600)
    cat={'services':[{'id':'service-a','domains':['keep.example.org'],'routing_dependencies':[{'host':'keep.example.org','required':True}]},{'id':'service-b','domains':['one.example.org','existing.example.org'],'routing_dependencies':[{'host':'existing.example.org','required':True}]}]}
    P('/opt/share/vward/console/services-catalog.json').write_text(json.dumps(cat))
    flash=P('/tmp/flash'); flash.write_text(BASE)
    server=ThreadingHTTPServer(('127.0.0.1',port),RCI); threading.Thread(target=server.serve_forever,daemon=True).start()
    env=dict(os.environ,VWARD_CORE_ARCH='fixture_amd64')
    op=json.dumps({'kind':'stage-list-destination','tunnel':'OpkgTun0'})
    def invoke(want,rc=0):
        q=subprocess.run(['/bin/sh','/opt/etc/init.d/S91vward-route-engine','core-service-apply'],input=op,text=True,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,env=env,timeout=30)
        assert q.returncode==rc and want in q.stdout,(q.returncode,q.stdout,post,read)
    try:
        # A partial startup snapshot is not the absence of a group.
        flash.write_text(BASE[:-2]); invoke('hold native_inventory_unverified');assert not post
        print('PASS native running valid + flash missing end -> HOLD, zero POST')
        flash.write_text(BASE); P('/tmp/vward-update-requested').touch()
        invoke('VWARD_SERVICE_GATE=',75); P('/tmp/vward-update-requested').unlink();assert not post
        print('PASS update barrier -> deferred at S91, zero POST')
        invoke('destination_saved forwarding_proof_unavailable')
        assert post==[CMD,SAVE] and raw==flash.read_text() and raw.count(' include one.example.org\n')==2
        assert 'route object-group Source OpkgTun0 auto reject' in raw and 'route object-group Destination OpkgTun0 auto reject' in raw
        print('PASS actual S91->core->RCI + ndmc: two positive ACKs; independent flash; source+both protected routes unchanged')
        n=len(post);invoke('hold destination_saved_waiting_forwarding_proof');assert len(post)==n
        print('PASS next process no rewrite, no source removal')
        mode='missing-save';raw=BASE;flash.write_text(BASE);invoke('hold native_write_unconfirmed')
        assert post[n:]==[CMD,SAVE] and flash.read_text()==BASE and raw.count(' include one.example.org\n')==2
        n=len(post);invoke('hold journal_blocked');assert len(post)==n
        print('PASS save ACK without corresponding flash -> unknown, new process blocks replay')
        assert set(post)=={CMD,SAVE} and set(read)=={'/rci/show/running-config','/rci/object-group/fqdn','/rci/dns-proxy'}
        print('TOTAL 5/5; no negative membership, route assignment or profile write')
    finally:
        server.shutdown();server.server_close()
def main():
    if len(sys.argv)==2 and sys.argv[1]=='--isolated':
        inner();return
    if len(sys.argv) not in (2,3) or (len(sys.argv)==3 and sys.argv[2]!='--ephemeral-host-fixture'): raise SystemExit('usage: check-active-list-destination.py /path/to/host/vward-core [--ephemeral-host-fixture]')
    ephemeral=len(sys.argv)==3
    core=P(sys.argv[1]).resolve(); repo=P(__file__).resolve().parents[2]
    with tempfile.TemporaryDirectory() as td:
        tmp=P(td)
        if ephemeral:
            # Alternate for hosts whose sandbox forbids TUN/netlink and :79.
            # Only compile-time loopback PORT changes. No runtime override in the product.
            # Never run against an existing listener: our own server must bind before S91 runs.
            with socket.socket() as test:
                test.bind(('127.0.0.1',0)); port=test.getsockname()[1]
            mod=repo/'tools/vward-core'; overlay={}
            for n in ('internal/rci/client.go','internal/domaininventory/review.go'):
                orig=mod/n;body=orig.read_text();replaced=body.replace('127.0.0.1:79',f'127.0.0.1:{port}');assert body!=replaced
                target=tmp/(orig.stem+'-test.go');target.write_text(replaced);overlay[str(orig)]=str(target)
            overlayfile=tmp/'overlay.json';overlayfile.write_text(json.dumps({'Replace':overlay}))
            core=tmp/'fixture-core'
            subprocess.run(['go','build','-trimpath','-overlay',str(overlayfile),'-o',str(core),'.'],cwd=mod,check=True)
            print('Cloud fallback: isolated filesystem, pinned synthetic high loopback port, 2 compile-time address literals only.',flush=True)
        opt=tmp/'opt'; init=opt/'etc/init.d'; lib=opt/'lib/vward'
        for d in (init,lib,opt/'share/vward/core',opt/'bin'):d.mkdir(parents=True,exist_ok=True)
        (opt/'bin/curl').symlink_to('/usr/bin/curl')
        shutil.copy(core,opt/'share/vward/core/vward-core')
        # Test-host pin ONLY; the release three architecture pins remain untouched.
        s=(repo/'components/runtime/init.d/S91vward-route-engine').read_text()
        anchor='core_sum()\n{\n    case "$1" in\n'
        assert s.count(anchor)==1
        (init/'S91vward-route-engine').write_text(s.replace(anchor,anchor+'        fixture_amd64) echo '+hashlib.sha256(core.read_bytes()).hexdigest()+' ;;\n'))
        shutil.copy(repo/'components/runtime/lib/vward-runtime-admission.sh', lib/'vward-runtime-admission.sh')
        (lib/'vward-device-profile.sh').write_text('vward_profile_load(){ :; }\n')
        native=tmp/'ndmc';native.write_text('#!/bin/sh\n# test-only saved reader\n[ "$1" = -c ] && [ "$2" = "more flash:startup-config" ] && exec /usr/bin/cat /tmp/flash\nexit 2\n');native.chmod(0o755)
        marker=tmp/'synthetic';marker.touch()
        run=['bwrap','--unshare-user','--unshare-net','--unshare-pid','--uid','0','--gid','0','--die-with-parent','--clearenv','--setenv','PATH','/usr/bin:/bin','--setenv','STAGE_NS',os.readlink('/proc/self/ns/net'),'--ro-bind','/usr','/usr','--ro-bind','/lib','/lib','--ro-bind','/lib64','/lib64','--dev','/dev','--proc','/proc','--tmpfs','/tmp','--dir','/etc','--dir','/bin','--ro-bind','/bin/sh','/bin/sh','--ro-bind',str(native),'/bin/ndmc','--bind',str(opt),'/opt','--ro-bind',str(marker),'/stage-synthetic','--ro-bind',str(P(__file__).resolve()),'/runner.py','--','/usr/bin/python3','/runner.py','--isolated']
        if ephemeral:
            run.remove('--unshare-net')
            off=run.index('--clearenv')+1;run[off:off]=['--setenv','STAGE_TEST_PORT',str(port)]
        subprocess.run(run,check=True)
if __name__=='__main__': main()
