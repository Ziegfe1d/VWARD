#!/usr/bin/env python3
"""Stock CGI -> helper -> core executable. Substitute only the two firmware endpoints
at test build time: fake local RCI and a bounded CLI over independent flash/live files.
No production environment switch and no packaged binary is rewritten."""
import json, os, shutil, subprocess, tempfile, threading
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
ROOT=Path(__file__).resolve().parents[2]
CORE=ROOT/'tools/vward-core'
def wire(x):return json.dumps(x,separators=(',',':'))
class RCI(BaseHTTPRequestHandler):
 def log_message(self,*a):pass
 def do_POST(self):
  assert self.path=='/rci/'
  cmds=json.loads(self.rfile.read(int(self.headers['content-length'])))
  replies=[]
  for c in cmds:
   cmd=c['parse']; self.server.journal.append(cmd)
   cfg=self.server.cfg; flash=self.server.flash; live=cfg.read_text()
   if cmd=='system configuration save':
    if self.server.persist: flash.write_text(live)
   else:
    stem='object-group fqdn local-list '; assert cmd.startswith(stem),cmd
    row=cmd[len(stem):];ok=row in ['include new.example','exclude skip.example'];assert ok,cmd
    assert (' '+row+'\n') not in live
    cfg.write_text(live.replace(stem.strip()+'\n',stem.strip()+'\n '+row+'\n'))
   replies.append({'status':[{'status':'message','message':'accepted'}]})
  out=wire(replies).encode();self.send_response(200);self.send_header('Content-Length',str(len(out)));self.end_headers();self.wfile.write(out)
def main():
 with tempfile.TemporaryDirectory(prefix='vward-import-e2e-') as name,ThreadingHTTPServer(('127.0.0.1',0),RCI) as srv:
  d=Path(name); etc=d/'etc'; (etc/'route-engine').mkdir(parents=True);(etc/'services').mkdir()
  (d/'tmp').mkdir(); (etc/'route-engine/domain-lists.conf').write_text('managed.local-list=1\n')
  (etc/'services/enabled.tsv').write_text('')
  profile=d/'profile';profile.write_text('vward_profile_load() { VWARD_POLICY_GROUP=mine; VWARD_WAN_INTERFACE=ISP; }\n')
  cfg=srv.cfg=d/'running'; flash=srv.flash=d/'flash'; srv.persist=True; srv.journal=[]
  init='! $$$ Model: Fixture\n! $$$ Version: 5.01.C.10.0-0\n! $$$ Agent: default\nsystem\n hostname fixture\n!\ninterface ISP\n!\nobject-group fqdn local-list\n include old.example\n!\nobject-group fqdn other\n include private.example\n!\n'
  cfg.write_text(init);flash.write_text(init)
  ndmc=d/'ndmc';ndmc.write_text('#!/bin/sh\n[ "$1" = -c ] || exit 3\ncase "$2" in "show running-config") cat "'+str(cfg)+'";; "more flash:startup-config") cat "'+str(flash)+'";; *) exit 2;; esac\n');ndmc.chmod(0o700)
  core=d/'vward-core'; overlays={}
  for n,file,old,new in [('reader',CORE/'internal/domaininventory/import.go','"/bin/ndmc"',wire(str(ndmc))),('caller',CORE/'cmd_portable_import.go','"127.0.0.1:79"',wire('127.0.0.1:'+str(srv.server_port)))]:
   src=file.read_text(); assert src.count(old)==1,(file,old)
   patch=d/(n+'.go');patch.write_text(src.replace(old,new));overlays[str(file)]=str(patch)
  overlay=d/'overlay.json';overlay.write_text(wire({'Replace':overlays}))
  subprocess.run(['go','build','-overlay',str(overlay),'-o',str(core),'.'],cwd=CORE,check=True)
  th=threading.Thread(target=srv.serve_forever,daemon=True);th.start()
  env=os.environ|{'JQ':shutil.which('jq'),'HTTP_X_VWARD_REQUEST':'console','HTTP_HOST':'vward.test.lan',
   'VWARD_CONSOLE_ETC':str(etc),'VWARD_PROFILE_LIB':str(profile),'VWARD_NDMC':str(ndmc),
   'VWARD_CORE_BIN':str(core),'VWARD_CORE_JOURNAL':str(d/'wal'),
   'VWARD_CONSOLE_CONFIG_BIN':str(ROOT/'components/console/scripts/vward-console-config.sh'),
   'VWARD_CONSOLE_AUDIT_LOG':str(d/'audit'),'VWARD_CONSOLE_BACKUP_DIR':str(d/'backup'),
   'VWARD_ROOT_PREFIX':str(d),'VWARD_CONSOLE_CACHE_DIR':str(d/'cache'),'VWARD_CONSOLE_AUTH_CONF':str(d/'auth'),
   'VWARD_ADMISSION_LIB':str(ROOT/'components/runtime/lib/vward-runtime-admission.sh'),
   'VWARD_ROUTE_CHANGE_LOCK':str(d/'change'),'VWARD_CONSOLE_EDIT_LOCK':str(d/'edit'),'VWARD_CONSOLE_SETTINGS_LOCK':str(d/'settings')}
  source=wire({'format':'vward-portable-domain-list','version':1,'list':{'name':'source','include':['new.example'],'exclude':['skip.example']}})
  def ask(token,**extra):
   body=wire({'confirm':token,'source':source,'target':'local-list'})
   out=subprocess.run(['sh',str(ROOT/'web/cgi-bin/api.cgi')],input=body,capture_output=True,text=True,timeout=40,env=env|{
     'QUERY_STRING':'action=portable-import','REQUEST_METHOD':'POST','CONTENT_TYPE':'application/json','CONTENT_LENGTH':str(len(body))}|extra)
   assert out.returncode==0,out.stderr
   assert 'private.example' not in out.stdout
   return json.loads(out.stdout.split('\n\n',1)[1])
  try:
   assert ask('',HTTP_ORIGIN='https://invalid.test')['error']=='request_guard_failed'
   first=ask('');assert first.get('result')=='preview',(first,(d/'audit').read_text() if (d/'audit').exists() else '-')
   assert not srv.journal
   assert not ask('0'*64)['ok'] and not srv.journal
   res=ask(first['token']); assert res.get('result')=='changed',res
   assert flash.read_text()==cfg.read_text() and 'include new.example' in flash.read_text()
   assert srv.journal==['object-group fqdn local-list include new.example','object-group fqdn local-list exclude skip.example','system configuration save']
   assert not ask(first['token'])['ok'] and len(srv.journal)==3
   cfg.write_text(init);flash.write_text(init);srv.journal=[];srv.persist=False
   second=ask(''); assert second['result']=='preview'
   assert not ask(second['token'])['ok'] and len(srv.journal)==3
   assert not ask('')['ok'] and len(srv.journal)==3 and flash.read_text()==init
  finally: srv.shutdown();th.join()
 print('STOCK_PORTABLE_IMPORT=PASS (origin / preview / stale / confirmed / flash readback / replay / lost-save WAL)')
if __name__=='__main__':main()
