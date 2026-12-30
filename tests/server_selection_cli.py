#!/usr/bin/env python3
"""Actual CLI/daemon over Unix socket, local TLS subscription, fake Xray/NDMC."""
import http.server, json, os, pathlib, socket, ssl, subprocess, sys, tempfile, threading, time
binary=str(pathlib.Path(sys.argv[1]).resolve())
with tempfile.TemporaryDirectory(prefix='vward-server-') as td:
 p=pathlib.Path(td);cert=p/'cert.pem';key=p/'key.pem'
 subprocess.run(['openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=127.0.0.1','-addext','subjectAltName=IP:127.0.0.1','-out',str(cert),'-keyout',str(key)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
 fixture_id='11111111-1111-1111-1111-111111111111'
 from urllib.parse import quote
 pairs=[('one.example.net','DE One'),('one.example.net','DE Alias'),('two.example.net','DE Same'),('three.example.net','DE Same'),('four.example.net','FI One'),('five.example.net','FI Two'),('hidden.example.net','FI '+fixture_id)]
 body='\n'.join(f'vless://{fixture_id}@{host}:443?security=tls#{quote(name)}' for host,name in pairs).encode()
 class H(http.server.BaseHTTPRequestHandler):
  def do_GET(self): self.send_response(200);self.end_headers();self.wfile.write(body)
  def log_message(self,*a): pass
 srv=http.server.HTTPServer(('127.0.0.1',0),H);ctx=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER);ctx.load_cert_chain(cert,key);srv.socket=ctx.wrap_socket(srv.socket,server_side=True);threading.Thread(target=srv.serve_forever,daemon=True).start()
 fake=p/'fake-xray';fake.write_text('#!/bin/sh\nexec sleep 3600\n');fake.chmod(0o700)
 conf=p/'config.json';conf.write_text(json.dumps({'components':'vpn','subscription':f'https://127.0.0.1:{srv.server_port}/sub/private-fixture','country':'DE','wan':'lo','lan':'fixture-missing-lan','router_dns':'192.0.2.1','runtime':str(p/'run'),'log':str(p/'vward.log'),'xray':str(fake),'ndmc':str(p/'no-ndmc'),'check_seconds':60,'domain_seconds':5,'custom_field':{'keep':123}}));conf.chmod(0o600)
 env=dict(os.environ,VWARD_CONFIG=str(conf),SSL_CERT_FILE=str(cert))
 if '--fixture-tcp' in sys.argv:
  # For sandboxes denying AF_UNIX: use the audit binary compiled with only
  # its control transport substituted to loopback TCP. Production unchanged.
  with socket.socket() as sock:
   sock.bind(('127.0.0.1',0));env['AUDIT_CONTROL_TCP']='127.0.0.1:'+str(sock.getsockname()[1])
 def cli(*a,ok=True):
  r=subprocess.run([binary,*a],env=env,capture_output=True,text=True,timeout=25)
  assert (r.returncode==0)==ok,(a,r.returncode,r.stdout,r.stderr)
  for v in [fixture_id,'private-fixture',*(host for host,_ in pairs)]: assert v not in r.stdout+r.stderr,(a,'privacy')
  return (r.stdout+r.stderr).strip()
 def await_status(want):
  end=time.monotonic()+8
  while time.monotonic()<end:
   r=subprocess.run([binary,'status'],env=env,capture_output=True,text=True,timeout=25)
   output=r.stdout+r.stderr
   for v in [fixture_id,'private-fixture',*(host for host,_ in pairs)]: assert v not in output
   if r.returncode==0 and want in output:return
   if r.returncode!=0: assert 'состояние неизвестно, управление не отвечает' in output,(r.returncode,output)
   if daemon and daemon.poll() is not None: raise AssertionError('daemon exited before ready')
   time.sleep(.05)
  raise AssertionError('status did not reach '+want+'; log='+((p/'daemon.log').read_text()[-2000:] if (p/'daemon.log').exists() else 'none'))
 daemon=None
 def start():
  global daemon
  log=open(p/'daemon.log','ab');daemon=subprocess.Popen([binary,'run'],env=env,stdout=log,stderr=log);log.close()
 def stop():
  global daemon
  if daemon and daemon.poll() is None: cli('stop');assert daemon.wait(timeout=10)==0
  daemon=None
 try:
  start();await_status('DE One');before=conf.read_bytes();listing=cli('servers','DE');assert before==conf.read_bytes()
  lines=[line for line in listing.splitlines() if '@' in line and '  DE  ' in line];assert len(lines)==3,listing
  token=lines[1].split()[0]
  assert 'неоднозначно' in cli('server','DE','DE Same',ok=False)
  assert before==conf.read_bytes()
  assert 'Сервер: DE Same' in cli('server',token);await_status('DE Same')
  # The exact underlying server of ambiguous labels is verified privately.
  def address():return json.loads((p/'run'/'xray.json').read_text())['outbounds'][0]['settings']['address']
  assert address()=='two.example.net',address()
  pin=json.loads(conf.read_text())['server_preference'];assert len(pin)==64
  assert json.loads(conf.read_text())['custom_field']=={'keep':123};assert conf.stat().st_mode & 0o777==0o600
  cli('next');assert address()=='three.example.net';assert json.loads(conf.read_text())['server_preference']==pin
  stop();start();await_status('DE Same');assert address()=='two.example.net'
  assert 'устарел' in cli('server',token,ok=False);assert address()=='two.example.net'
  assert 'FI One' in cli('server','FI','FI One');await_status('FI One');assert address()=='four.example.net'
  assert 'Без имени' in cli('servers','FI')
  cli('country','DE');await_status('DE One');assert not json.loads(conf.read_text())['server_preference']
  stop()
 finally:
  if daemon and daemon.poll() is None:
   daemon.terminate();daemon.wait(timeout=10)
  srv.shutdown()
print('Server selection CLI PASS: list, duplicate, privacy, ambiguous, stale selector, persisted restart, next, country reset')
