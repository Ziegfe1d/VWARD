#!/usr/bin/env python3
import os, ssl, subprocess, tempfile, time, threading, json, pathlib, sys, http.server
# Match the installer: fixture configuration files are private.
os.umask(0o077)
binary=sys.argv[1]
# Local-only fixture, no real VPN/NDMC. CLI and daemon lifecycle only.
with tempfile.TemporaryDirectory(prefix='vward1-smoke-') as td:
 p=pathlib.Path(td); cert=p/'cert.pem'; key=p/'key.pem'
 subprocess.run(['openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=127.0.0.1','-addext','subjectAltName=IP:127.0.0.1','-out',str(cert),'-keyout',str(key)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
 body='\n'.join('vless://11111111-1111-1111-1111-111111111111@node.example.net:443?security=tls#'+name for name in ['FI%20One','FI%20Two','DE%20One']).encode()
 class H(http.server.BaseHTTPRequestHandler):
  def do_GET(self): self.send_response(200);self.end_headers();self.wfile.write(body)
  def log_message(self,*a): pass
 srv=http.server.HTTPServer(('127.0.0.1',0),H);ctx=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER);ctx.load_cert_chain(cert,key);srv.socket=ctx.wrap_socket(srv.socket,server_side=True);threading.Thread(target=srv.serve_forever,daemon=True).start()
 fake=p/'fake-xray';fake.write_text('#!/bin/sh\nexec sleep 3600\n');fake.chmod(0o700)
 conf=p/'config.json';conf.write_text(json.dumps({'subscription':f'https://127.0.0.1:{srv.server_port}/sub','country':'FI','wan':'lo','lan':'lo','router_dns':'127.0.0.1','runtime':str(p/'run'),'log':str(p/'vward.log'),'xray':str(fake),'check_seconds':60,'domain_seconds':5}));env=dict(os.environ,VWARD_CONFIG=str(conf),SSL_CERT_FILE=str(cert))
 def cli(*a):
  r=subprocess.run([binary,*a],env=env,capture_output=True,text=True,timeout=25);print(a,r.returncode,r.stdout.strip(),r.stderr.strip());assert r.returncode==0,(a,r.stderr);return r.stdout.strip()
 try:
  cli('start');time.sleep(1)
  assert 'FI:2' in cli('countries') and 'DE:1' in cli('countries')
  assert 'FI One' in cli('status');assert 'FI Two' in cli('next');assert 'DE' in cli('country','DE');assert 'DE One' in cli('status')
  assert 'Остановлено' in cli('stop');time.sleep(.4);assert 'не запущен' in cli('status')
 finally:
  subprocess.run([binary,'stop'],env=env,capture_output=True,timeout=25)
  srv.shutdown()
print('CLI lifecycle PASS (fake Xray, local TLS subscription)')
