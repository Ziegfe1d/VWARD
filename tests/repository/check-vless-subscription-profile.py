#!/usr/bin/env python3
"""Real CGI -> config -> engine, actual local HTTP redirects. No provider or router access."""
import base64, json, os, pathlib, shutil, subprocess, tempfile, threading, time
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
R = pathlib.Path(__file__).resolve().parents[2]
E = R/'components/tunnel-guard/scripts/vward-vless-engine.sh'
C = R/'components/console/scripts/vward-console-config.sh'
API = R/'web/cgi-bin/api.cgi'
TOKEN='privateXYZexample99'
URL_ID='f0000000-0000-4100-a000-000000000001'
LINK=f'vless://{URL_ID}@127.0.0.2:9?security=tls#test\n'
class Fixture(BaseHTTPRequestHandler):
    def log_message(self,*a): pass
    def do_GET(self):
        self.server.gets+=1
        if self.path.startswith('/private/'):
            self.send_response(302)
            self.send_header('Location','/final')
            self.send_header('Subscription-Userinfo','expire=10')
            self.send_header('Support-URL','https://redirect.invalid/')
            self.end_headers(); return
        if getattr(self.server,'interim',False):
            self.wfile.write(b'HTTP/1.1 103 Early Hints\r\nProfile-Title: WRONG\r\nSupport-URL: https://bad.example/help\r\n\r\n')
        self.send_response(self.server.code)
        for k,v in self.server.fields: self.send_header(k,v)
        self.end_headers()
        self.wfile.write(LINK.encode())
with tempfile.TemporaryDirectory() as di, ThreadingHTTPServer(('127.0.0.1',0),Fixture) as srv:
    D=pathlib.Path(di); etc=D/'etc'; etc.mkdir(); (D/'tmp').mkdir()
    th=threading.Thread(target=srv.serve_forever,daemon=True); th.start()
    src=f'http://127.0.0.1:{srv.server_port}/private/{TOKEN}'
    (etc/'tunnels.tsv').write_text('0\tOpkgTun0\t127.0.0.2:9\tTest\n')
    (etc/'v0.src').write_text(src+'\n')
    env=dict(os.environ, VWARD_ROOT_PREFIX=di,VWARD_CONSOLE_CONFIG_BIN=str(C),VWARD_VLESS_ENGINE_BIN=str(E),
             VWARD_VLESS_ETC=str(etc),VWARD_VLESS_SHARE=str(D/'share'),VWARD_VLESS_RUN=str(D/'run'),
             VWARD_PROFILE_LIB=str(D/'profile'),VWARD_CURL_BIN=shutil.which('curl'),JQ=shutil.which('jq'),
             VWARD_ADMISSION_LIB=str(R/'components/runtime/lib/vward-runtime-admission.sh'),
             VWARD_VLESS_LOG=str(D/'engine.log'), VWARD_CONSOLE_CONFIG_LOG=str(D/'config.log'),
             HTTP_X_VWARD_REQUEST='console',QUERY_STRING='action=tunnel-conf',REQUEST_METHOD='POST',
             CONTENT_TYPE='application/x-www-form-urlencoded', NO_PROXY='*',no_proxy='*')
    if 'VWARD_TEST_BUSYBOX' in os.environ:
        bb=pathlib.Path(os.environ['VWARD_TEST_BUSYBOX']).resolve()
        b=D/'bin'; b.mkdir()
        for app in ('awk','grep','sed','tr','cut','head','tail','find','date','sha256sum','base64','wc'):
            (b/app).symlink_to(bb)
        eng=D/'engine'
        eng.write_text(E.read_text().replace('#!/bin/sh',f'#!{bb} ash',1).replace('PATH=/opt/bin:',f'PATH={b}:/opt/bin:',1))
        eng.chmod(0o755)
        env['VWARD_VLESS_ENGINE_BIN']=str(eng)
    (D/'profile').write_text('vward_note() { printf "%s\\n" "$2" >> "'+str(D/'notes')+'"; }\n')
    def post(fresh=True):
        body='op=servers&name=OpkgTun0'+('&probe=1' if fresh=='probe' else '&fresh=1' if fresh else '')
        p=subprocess.run(['sh',str(API)],input=body,text=True,capture_output=True,env=env|{'CONTENT_LENGTH':str(len(body))},timeout=15)
        assert not any(v in p.stdout+p.stderr for v in [URL_ID,TOKEN,src]), 'private value in response'
        o=json.loads(p.stdout.split('\n\n',1)[1]); assert o.get('ok'),o
        assert o['subscription_stale']==(bool(fresh is True) and srv.code==500),o
        assert o['servers'][0]['name']=='test'; return o.get('subscription')
    now=int(time.time()); srv.gets=0; srv.interim=True
    def enc(s): return 'base64:'+base64.b64encode(s.encode()).decode()
    srv.code=200;srv.fields=[('PrOfIlE-TiTlE',enc('Тестовый профиль')),('Announce',enc('Новости <b>текст</b>')),
        ('subscription-userinfo',f'upload=47; download=53; total=125; expire={now+2000}'),
        ('support-url','https://t.me/FixtureHelp'),('profile-web-page-url','https://status.example.org/'),
        ('profile-update-interval','12')]
    a=post();assert a and a['title']=='Тестовый профиль' and a['announce']=='Новости <b>текст</b>',a
    assert {k:a[k] for k in ['upload','download','total','expire','hours']}==dict(upload=47,download=53,total=125,expire=now+2000,hours=12),a
    assert a['support']=='https://t.me/FixtureHelp' and a['web']=='https://status.example.org/' and now<=a['updated']<=int(time.time()),a
    reqs=srv.gets; assert a==post('probe') and a==post(False) and srv.gets==reqs
    assert a['expire']==post()['expire'] and (D/'notes').read_text().count('Скоро истекает подписка VLESS')==1
    assert (etc/'v0.subscription').stat().st_mode & 0o077==0
    srv.fields=[('subscription-userinfo','download=1; upload=0; total=0; expire=0')]
    b=post(); assert b['total']==0 and 'support' not in b and 'expire' not in b and 'title' not in b,b
    srv.fields=[('profile-title',enc('token '+TOKEN)),('announce',enc('a\nb')),
                ('support-url','https://help.example.org/s/?token=hidden'),('profile-web-page-url','javascript:alert(1)'),
                ('profile-update-interval','-1'),('Subscription-Userinfo','upload=1; upload=2; download=9e99; total=-1; expire=abc')]
    b=post(); assert set(b)=={'updated'}, b
    srv.fields=[('Profile-Title','first'),('profile-title','second'),('subscription-userinfo','expire=1000'),
                ('support-url','https://viewer@private.example/'),('announce','base64:##')]
    c=post(); assert set(c)=={'updated','expire'} and c['expire']==1000,c
    srv.code=500; assert post()==c
    srv.code=200;srv.fields=[('announce',enc('Новости https://status.example.org/news')),('profile-title',TOKEN)]
    ann=post();assert set(ann)=={'updated','announce'} and 'https://status.example.org/news' in ann['announce']
    srv.fields=[('profile-web-page-url','https://profile.example.org/account/opaque-session-id'),
                ('announce',enc('Новости https://status.example.org/news?ticket=eg')),('profile-title',enc('title\u202esecret'))]
    assert set(post())=={'updated'}
    srv.fields=[('subscription-userinfo','upload=123; download=90071992547409999; expire=19251216000; total=0'),
                ('support-url','https://support.example.org/help')]
    more=post();assert more['expire']==19251216000 and more['upload']==123 and 'download' not in more
    assert more['support']=='https://support.example.org/help'
    srv.code=200; srv.fields=[]
    assert set(post())=={'updated'}
    (etc/'v0.src').write_text(LINK)
    assert post(False) is None
    assert post() is None
    srv.shutdown();th.join(timeout=3)
print('PASS: subscription metadata, redirect isolation, cache/expiry, hostile/legacy headers; real loopback CGI/engine')
