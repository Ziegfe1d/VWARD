#!/usr/bin/env python3
"""Run compiled fixture CLI and daemon via localhost TCP control (AF_UNIX blocked in lab).
Pass binary built with only the documented control endpoint substitutions. All DNS/TLS
requests in this fixture go to local sockets, never a real router or public service.
"""
import http.server, json, os, pathlib, select, socket, socketserver, ssl, subprocess, sys, tempfile, threading, time
binary=str(pathlib.Path(sys.argv[1]).resolve())
NODES='vless://11111111-1111-1111-1111-111111111111@first.invalid:443#FI%20One\nvless://11111111-1111-1111-1111-111111111111@second.invalid:443#FI%20Two\n'
class ThreadHTTP(http.server.ThreadingHTTPServer):
 daemon_threads=True
class ServiceHandler(http.server.BaseHTTPRequestHandler):
 def log_message(self,*a): pass
 def do_GET(self):
  if self.path=='/sub':
   b=NODES.encode();self.send_response(200);self.send_header('Content-Length',str(len(b)));self.end_headers();self.wfile.write(b)
  else:
   assert self.path=='/health';self.send_response(204);self.end_headers()
 def do_HEAD(self):
  # Actual optional client timeout; all ordinary HTTPS probes succeed.
  assert self.headers['Host']=='www.youtube.com',self.headers
  counts.append(time.monotonic())
  time.sleep(3.2)
  try:self.send_response(204);self.end_headers()
  except (BrokenPipeError,ConnectionResetError,ssl.SSLError):pass
class ProxyHandler(socketserver.StreamRequestHandler):
 def handle(self):
  line=self.rfile.readline().decode();parts=line.split()
  if len(parts)!=3 or parts[0]!='CONNECT':return
  target=parts[1]
  while self.rfile.readline().strip():pass
  if target not in (f'127.0.0.1:{backend.server_port}','www.youtube.com:443'):raise AssertionError(target)
  with socket.create_connection(('127.0.0.1',backend.server_port),timeout=2) as upstream:
   self.wfile.write(b'HTTP/1.1 200 Connection established\r\n\r\n');self.wfile.flush()
   for s in (self.connection,upstream):s.settimeout(None)
   while True:
    readable,_,_=select.select([self.connection,upstream],[],[],5)
    if not readable:return
    for s in readable:
     try:b=s.recv(65536)
     except OSError:return
     if not b:return
     try:(upstream if s is self.connection else self.connection).sendall(b)
     except OSError:return
class ThreadProxy(socketserver.ThreadingTCPServer):
 daemon_threads=True;allow_reuse_address=True
with tempfile.TemporaryDirectory() as td:
 p=pathlib.Path(td);cert=p/'cert.pem';key=p/'key.pem';cfg=p/'config.json';runtime=p/'runtime';counts=[]
 subprocess.run(['openssl','req','-x509','-newkey','rsa:2048','-nodes','-days','1','-subj','/CN=fixture','-addext','subjectAltName=IP:127.0.0.1,DNS:www.youtube.com','-keyout',str(key),'-out',str(cert)],check=True,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
 backend=ThreadHTTP(('127.0.0.1',0),ServiceHandler);tls=ssl.SSLContext(ssl.PROTOCOL_TLS_SERVER);tls.load_cert_chain(cert,key);backend.socket=tls.wrap_socket(backend.socket,server_side=True)
 proxy=ThreadProxy(('127.0.0.1',0),ProxyHandler)
 for srv in (backend,proxy):threading.Thread(target=srv.serve_forever,daemon=True).start()
 with socket.socket() as s:s.bind(('127.0.0.1',0));control=f'127.0.0.1:{s.getsockname()[1]}'
 fake=p/'xray';fake.write_text('#!/bin/sh\nexec sleep 3600\n');fake.chmod(0o700)
 ndm=p/'ndmc';ndm.write_text('#!/bin/sh\nexit 9\n');ndm.chmod(0o700)
 fixture=dict(components='vpn',subscription=f'https://127.0.0.1:{backend.server_port}/sub',country='FI',wan='lo',lan='fixture-invalid',router_dns='192.0.2.1',runtime=str(runtime),ndmc=str(ndm),xray=str(fake),probe_port=proxy.server_address[1],check_seconds=5,domain_seconds=1,health_url=f'https://127.0.0.1:{backend.server_port}/health',future_unknown_field={'keep':True})
 cfg.write_text(json.dumps(fixture));cfg.chmod(0o600)
 env=dict(os.environ,VWARD_CONFIG=str(cfg),AUDIT_CONTROL_TCP=control,SSL_CERT_FILE=str(cert))
 daemon=subprocess.Popen([binary,'run'],env=env,stdout=subprocess.PIPE,stderr=subprocess.STDOUT,text=True)
 def cli(*args,code=0):
  r=subprocess.run([binary,*args],env=env,text=True,capture_output=True,timeout=10)
  assert r.returncode==code,(args,r.returncode,r.stdout,r.stderr)
  return (r.stdout+r.stderr).strip()
 def await_status(needle,limit=15):
  end=time.monotonic()+limit
  while time.monotonic()<end:
   if daemon.poll() is not None:raise AssertionError(daemon.stdout.read())
   status=subprocess.run([binary,'status'],env=env,text=True,capture_output=True,timeout=10)
   r=(status.stdout+status.stderr).strip()
   if status.returncode==0 and needle in r:return r
   if status.returncode!=0:assert 'состояние неизвестно, управление не отвечает' in r,(status.returncode,r)
   time.sleep(0.2)
  raise AssertionError((needle,r))
 try:
  await_status('сервер=FI One')
  assert 'FI One' in cli('server','FI','FI One');pin=json.loads(cfg.read_text())['server_preference'];assert len(pin)==64
  before=cfg.read_bytes();assert 'выкл' in cli('health-services');assert cfg.read_bytes()==before
  assert 'сервис' in cli('health-services','https://bad.invalid',code=1);assert cfg.read_bytes()==before
  # Force daemon-side config-lock failure; must fail with nonzero exit and no edit.
  lock=p/'config.lock';lock.unlink(missing_ok=True);lock.mkdir();assert 'Не удалось сохранить' in cli('health-services','youtube',code=1);assert cfg.read_bytes()==before;lock.rmdir()
  assert 'youtube=' in cli('health-services','youtube')
  data=json.loads(cfg.read_text());assert data['health_services']=='youtube' and data['future_unknown_field']=={'keep':True} and data['country']=='FI'
  assert cfg.stat().st_mode & 0o777==0o600
  await_status('сервер=FI One | VPN=true')
  assert len(counts)<3
  await_status('сервер=FI Two',limit=24)
  assert len(counts)>=3 and json.loads(cfg.read_text())['country']=='FI' and json.loads(cfg.read_text())['server_preference']==pin
  # Both candidates receive repeated service timeouts. Do not endlessly rotate.
  end=time.monotonic()+25
  while time.monotonic()<end:
   state=cli('health-services')
   if 'исчерпаны' in state:break
   assert 'сервер=FI Two' in cli('status');time.sleep(.4)
  else:raise AssertionError(state)
  assert 'сервер=FI Two | VPN=true' in cli('status')
  assert 'выкл' in cli('health-services','off');assert json.loads(cfg.read_text())['health_services']==''
  time.sleep(.3);assert 'выкл' in cli('health-services')
  print('SERVICE_HEALTH_CLI PASS old-config/no-write invalid-input opt-in config preservation 3 failures switch bounded exhaustion still VPN=true off; local-only')
 finally:
  if daemon.poll() is None:
   try:cli('stop')
   except Exception:daemon.terminate()
  try:logs=daemon.communicate(timeout=10)[0]
  except subprocess.TimeoutExpired:daemon.kill();logs=daemon.communicate()[0]
  print(logs)
  for srv in (backend,proxy):srv.shutdown();srv.server_close()
