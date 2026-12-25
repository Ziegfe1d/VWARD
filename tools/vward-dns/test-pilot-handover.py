#!/usr/bin/env python3
"""Real process / TCP+UDP bind / signal / journal integration fixture.

The archived 39.31 executable's SHA and missing options are checked separately.
Its real tunnel serve() needs a point-to-point Linux interface. The old/new
stand-in executables implement only their DNS command boundary over loopback;
a test-local copy of the exact pilot admits the old stand-in hash. Production
code has no executable-authority switch or test escape hatch.
"""
import hashlib
import os
from pathlib import Path
import shutil
import signal
import socket
import subprocess
import sys
import tempfile
import time

HERE = Path(__file__).resolve().parent
ROOT = HERE.parents[1]
OLD_HASH = "d969faa89062bb00048b77b512e4355fb2a5dbef6c1f7547fe20ae83a367666b"
archived = ROOT / "updates/dev/v2/files" / OLD_HASH
assert archived.is_file(), f"required archived 39.31 executable missing: {OLD_HASH}"
assert hashlib.sha256(archived.read_bytes()).hexdigest() == OLD_HASH
if os.uname().machine == "x86_64":
    h = subprocess.run([str(archived), "serve", "-help"], capture_output=True, text=True, timeout=5)
    assert "-scope" in h.stderr and "-service-intents" not in h.stderr and "-filter-store" not in h.stderr
    h = subprocess.run([str(archived), "health", "-help"], capture_output=True, text=True, timeout=5)
    assert "-forwarding" not in h.stderr
print("exact legacy archive SHA verified (CLI checked on amd64)")

C = r'''
#include <arpa/inet.h>
#include <sys/socket.h>
#include <sys/types.h>
#include <sys/time.h>
#include <fcntl.h>
#include <signal.h>
#include <stdio.h>
#include <stdlib.h>
#include <string.h>
#include <unistd.h>
#include <errno.h>
#ifndef OLD
#define OLD 0
#endif
static char* arg(int n,char **v,char *s){for(int i=1;i<n-1;i++)if(!strcmp(v[i],s))return v[i+1];return "";}
static int flag(int n,char **v,char*s){for(int i=1;i<n;i++)if(!strcmp(v[i],s))return 1;return 0;}
static int knob(const char *n){char p[2048];snprintf(p,sizeof(p),"%s/%s",getenv("FIXTURE"),n);return access(p,F_OK)==0;}
static void path(char *p, const char *d,const char *f){snprintf(p,2048,"%s/%s",d,f);}
static void start(char *out){char a[4096]; FILE*f=fopen("/proc/self/stat","r");fgets(a,sizeof(a),f);fclose(f);char*s=strrchr(a,')')+2;char*t=strtok(s," ");for(int i=1;i<20;i++)t=strtok(NULL," ");strcpy(out,t);}
static int ask(int port,char question,char*b,int max){
 struct sockaddr_in a={.sin_family=AF_INET,.sin_port=htons(port)};a.sin_addr.s_addr=htonl(INADDR_LOOPBACK);
 int fd=socket(AF_INET,SOCK_DGRAM,0);struct timeval tv={.tv_sec=0,.tv_usec=500000};setsockopt(fd,SOL_SOCKET,SO_RCVTIMEO,&tv,sizeof(tv));
 int ret=-1;
 if(sendto(fd,&question,1,0,(void*)&a,sizeof(a))==1){int n=recv(fd,b,max-1,0);if(n>0){b[n]=0;ret=0;}}
 close(fd);return ret;
}
static int receipt_port(char*dir){
 char p[2048],buf[1024];path(p,dir,"filter-receipt");FILE*f=fopen(p,"r");if(!f)return 0;
 int n=fread(buf,1,sizeof(buf)-1,f);fclose(f);buf[n]=0;char*s=strstr(buf,"Endpoint");if(!s)return 0;s=strchr(s,':');if(!s)return 0;s=strchr(s+1,':');return s?atoi(s+1):0;
}
static int bindfd(int type,int port){
 int fd=socket(AF_INET,type,0),one=1; if(fd<0)exit(21);
 setsockopt(fd,SOL_SOCKET,SO_REUSEADDR,&one,sizeof(one));
 setsockopt(fd,SOL_SOCKET,SO_REUSEPORT,&one,sizeof(one));
 struct sockaddr_in a={.sin_family=AF_INET,.sin_port=htons(port)};
 a.sin_addr.s_addr=htonl(INADDR_LOOPBACK);
 if(bind(fd,(void*)&a,sizeof(a)))exit(22);
 if(type==SOCK_STREAM && listen(fd,4))exit(23);
 return fd;
}
int main(int argc,char **v){
 if(argc<2)return 1;
 int port=atoi(arg(argc,v,"-port"));
 if(!strcmp(v[1],"doh-pilot-selection")){if(OLD)return 1; puts(knob("selection-b")?"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa");return 0;}
 if(!strcmp(v[1],"filter-pilot-selection")){if(OLD)return 1;puts(knob("filter-on")?"bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb":"off");return 0;}
 if(!strcmp(v[1],"filter-report")){
  char b[256];if(OLD||ask(receipt_port(arg(argc,v,"-stats-dir")),'B',b,sizeof(b)))return 1;
  printf("{\"scope\":\"scoped_listener\",\"enabled\":true,\"blocked\":%d}\n",atoi(b));return 0;
 }
 if(!strcmp(v[1],"scope-health")){
  char b[256];if(ask(receipt_port(arg(argc,v,"-stats-dir")),'S',b,sizeof(b)))return 1;
  printf("{\"observation\":\"%s\",\"fresh_upstream_response\":false,\"firmware_path_verified\":false,\"write_authorized\":false}\n",b);return 1;
 }
 if(!strcmp(v[1],"handover-policy-check")){
  char b[256];return ask(atoi(getenv("FIX_PORT")),'Q',b,sizeof(b))||strcmp(b,"blocked");
 }
 if(!strcmp(v[1],"serve")){
  int final=(port==65153||port==65154);
  if(!OLD && ((!final&&knob("preflight-fail"))||(final&&knob("launch-fail"))||
        (!final&&knob("doh-unavailable")&&!flag(argc,v,"-service-hold-until-approval"))))return 30;
  if(OLD&&knob("ignore-term"))signal(SIGTERM,SIG_IGN);
  int udp=bindfd(SOCK_DGRAM,port),tcp=bindfd(SOCK_STREAM,port); (void)tcp;
  int filtered=flag(argc,v,"-filter-pilot-consent");
  int selected=flag(argc,v,"-service-intents");
  char *dir=arg(argc,v,"-service-approval-dir"),*stats=arg(argc,v,"-filter-stats-dir"),p[2048],st[128];
  start(st);
  int held=flag(argc,v,"-service-hold-until-approval");
  if(*stats){path(p,stats,"filter-receipt");FILE*f=fopen(p,"w");if(!f)return 40;fprintf(f,"{\"PID\":%d,\"Start\":\"%s\",\"Endpoint\":\"%s:%d\",\"Token\":\"fixture\"}",getpid(),st,arg(argc,v,"-address"),port);fclose(f);chmod(p,0600);}
  unsigned count=0,blocked=0;
  for(;;){
   if(!OLD && held && *dir && !knob("no-approval") && !knob("doh-unavailable")){
    path(p,dir,"doh-approved");FILE*f=fopen(p,"r");if(f){
      int pid;char a[128],digest[128];long stamp;
      if(fscanf(f,"%d %127s %ld %127s",&pid,a,&stamp,digest)==4&&pid==getpid()&&!strcmp(a,st)){
        fclose(f);path(p,dir,"doh-applied");f=fopen(p,"w");if(f){fprintf(f,"%d %s %s\n",pid,a,digest);fclose(f);chmod(p,0600);held=0;}f=NULL;
      }
      if(f)fclose(f);
    }
   }
   struct timeval tv={.tv_sec=0,.tv_usec=100000};fd_set r;FD_ZERO(&r);FD_SET(udp,&r);
   if(select(udp+1,&r,NULL,NULL,&tv)<=0)continue;
   struct sockaddr_in peer;socklen_t len=sizeof(peer);char buf[256];
   if(recvfrom(udp,buf,sizeof(buf)-1,0,(void*)&peer,&len)<=0)continue;
   char res[256];
   if(buf[0]=='F'){if(OLD)continue;snprintf(res,sizeof(res),"%u %u 0",count,count);}
   else if(buf[0]=='H')snprintf(res,sizeof(res),"%u %u",count,count);
   else if(buf[0]=='B')snprintf(res,sizeof(res),"%u",blocked);
   else if(buf[0]=='S')strcpy(res,filtered&&knob("filter-blocked")?"policy_blocked_qname":held?"policy_wait":"allowed");
   else if(filtered&&knob("filter-blocked")){blocked++;strcpy(res,"blocked");}
   else if(held)strcpy(res,"hold");
   else {count++;snprintf(res,sizeof(res),"%s:%s:%s",OLD?"old":"new",selected?"selected":"ordinary",filtered?"filtered":"unfiltered");}
   sendto(udp,res,strlen(res),0,(void*)&peer,len);
  }
 }
 if(!strcmp(v[1],"health")||!strcmp(v[1],"probe")){
  int probe=!strcmp(v[1],"probe"), native=port==53;
  if(native)port=atoi(getenv("FIX_PORT"));
  struct sockaddr_in a={.sin_family=AF_INET,.sin_port=htons(port)};a.sin_addr.s_addr=htonl(INADDR_LOOPBACK);
  int fd=socket(AF_INET,SOCK_DGRAM,0);struct timeval tv={.tv_sec=0,.tv_usec=500000};setsockopt(fd,SOL_SOCKET,SO_RCVTIMEO,&tv,sizeof(tv));
  char q=probe?'Q':(flag(argc,v,"-forwarding")?'F':'H'), b[256];
  if(sendto(fd,&q,1,0,(void*)&a,sizeof(a))!=1)return 50;
  int n=recv(fd,b,sizeof(b)-1,0);if(n<=0)return 51;b[n]=0;
  if(probe&&(!strcmp(b,"hold")||!strcmp(b,"blocked")||(native&&knob("lost-final-ack")&&!strncmp(b,"new:",4))))return 52;
  puts(b);return 0;
 }
 return 1;
}
'''
def proc_start(pid):
    return Path(f"/proc/{pid}/stat").read_text().rsplit(")", 1)[1].split()[19]
def alive(pid, st):
    try:
        return proc_start(pid) == st and Path(f"/proc/{pid}/exe").exists()
    except (FileNotFoundError, ProcessLookupError):
        return False

def query(port, q=b"Q"):
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as s:
        s.settimeout(.8);s.sendto(q,("127.0.0.1",port));return s.recv(256).decode()

with tempfile.TemporaryDirectory() as W:
    base=Path(W); source=base/"fixture.c";source.write_text(C)
    old=base/"old";new=base/"new"
    for path,tag in ((old,1),(new,0)):
        subprocess.run(["cc","-include","sys/stat.h",f"-DOLD={tag}",str(source),"-o",str(path)],check=True)
    old_digest=hashlib.sha256(old.read_bytes()).hexdigest()
    new_digest=hashlib.sha256(new.read_bytes()).hexdigest()
    # The only fixture substitution: admit one stand-in hash in the old binary allowlist.
    original=(HERE/"pilot.sh").read_text()
    pilot_text=original.replace(OLD_HASH+")",OLD_HASH+"|"+old_digest+")",1)
    assert original!=pilot_text
    bb=shutil.which("busybox")
    shells=[["sh"]]+([[bb,"ash"]] if bb else [])
    checks=[
        ("ordinary",False,[],0,"new:ordinary:unfiltered"),
        ("selected",True,["filter-on","selected"],0,"new:selected:filtered"),
        ("selected_wait",True,["selected","doh-unavailable"],0,"hold"),
        ("filter_blocked",False,["filter-on","filter-blocked"],0,"blocked"),
        ("preflight_failure",False,["preflight-fail"],1,"old:ordinary:unfiltered"),
        ("launch_failure",False,["launch-fail"],1,"old:ordinary:unfiltered"),
        ("lost_ack",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("selected_launch_failure",True,["launch-fail","selected"],1,None),
        ("foreign_pid",False,["foreign-pid"],1,"old:ordinary:unfiltered"),
        ("foreign_socket",False,["foreign-socket"],1,"old:ordinary:unfiltered"),
        ("foreign_preflight_binding",False,["foreign-preflight-binding"],1,"old:ordinary:unfiltered"),
        ("term_refused",False,["ignore-term"],1,"old:ordinary:unfiltered"),
        ("partial_scope",False,["partial-scope"],1,"old:ordinary:unfiltered"),
        ("changed_owner",False,["changed-owner"],1,"old:ordinary:unfiltered"),
        ("interrupt_after_stop",False,["interrupt-after-stop"],0,"new:ordinary:unfiltered"),
    ]
    for shell in shells:
      for name,auto,knobs,rc,want in checks:
        if len(sys.argv)>1 and name not in sys.argv[1:]:
            continue
        with tempfile.TemporaryDirectory(dir=base) as T:
            t=Path(T);t.chmod(0o700);(t/"tmp").mkdir()
            state=t/"opt/var/lib/vward/dns-pilot"
            if auto: state=state/"auto"
            state.mkdir(parents=True,mode=0o700)
            run=t/("tmp/vward-dns-auto" if auto else "tmp/vward-dns-media");run.mkdir(mode=0o700)
            port=65154 if auto else 65153
            scope="probe=auto.example.edu\nauto.example.edu\n"
            scope_hash=hashlib.sha256(scope.encode()).hexdigest()
            rec=f"pilot_address=192.168.1.1\ntunnel=OpkgTun0\nscope_sha256={scope_hash}\n"+scope
            for f in (state/"media-owned",state/"media-enabled"):
                f.write_text(rec);f.chmod(0o600)
            if "changed-owner" in knobs:(state/"media-enabled").write_text(rec+"extra\n")
            profile=t/"profile";profile.write_text('vward_profile_load(){ VWARD_TUNNEL_INTERFACE=OpkgTun0; VWARD_TUNNEL_DEVICE=opkgtun0; VWARD_LAN_ADDRESS=192.168.1.1; }; vward_valid_ipv4(){ [ "$1" = 192.168.1.1 ]; }\n')
            net=t/"sys/class/net/opkgtun0";net.mkdir(parents=True);(net/"ifindex").write_text("13\n");(net/"flags").write_text("0x11\n")
            ndmc=t/"ndmc";rule=f"ip name-server 192.168.1.1:{port} auto.example.edu"
            if "partial-scope" in knobs:rule=""
            if "foreign-preflight-binding" in knobs:rule+="\nip name-server 127.0.0.1:65157 other.example"
            ndmc.write_text(f'#!/bin/sh\n[ "$2" = "show running-config" ] || {{ echo MUTATION >> "$FIXTURE/mutations"; exit 1; }}\necho read >> "$FIXTURE/reads"\nprintf "%s\\n" "interface OpkgTun0" "!" "{rule}"\n');ndmc.chmod(0o700)
            live=t/"live";live.write_text("dns_server = 192.0.2.53:53 .\n"+(f"dns_server = 192.168.1.1:{port} auto.example.edu\n" if rule else "")+("dns_server = 127.0.0.1:65157 other.example\n" if "foreign-preflight-binding" in knobs else ""))
            exe=t/"dns";shutil.copy2(old,exe); script=t/"pilot.sh";script.write_text(pilot_text);script.chmod(0o700)
            scopefile=t/"scope";scopefile.write_text(scope)
            etc=t/"opt/etc/vward";etc.mkdir(parents=True)
            if "selected" in knobs:
                intent=etc/"doh-service-intents.private";intent.write_text("VWARD_DOH_INTENT_V1\t1\nexample\ts1\twait\n");intent.chmod(0o600)
                catalog=etc/"doh-catalog.private";catalog.write_text("VWARD_DOH_CATALOG_V1\t1\ns1\thttps://a.example/dns-query\n");catalog.chmod(0o600)
            for k in knobs:
                if k not in ("selected","changed-owner","partial-scope","foreign-pid","foreign-socket","interrupt-after-stop"):(t/k).touch()
            if "filter-on" in knobs:
                store=t/"opt/var/lib/vward/ads-privacy-guard/filter-generations";store.mkdir(parents=True)
                (store/"SCOPED-INTENT").write_text("VWFI1 "+"a"*64+" on "+"b"*64+"\n")
            core=t/"core";core.write_text("#!/bin/sh\ncat >/dev/null; exit 0\n");core.chmod(0o700)
            now=int(time.time());proof=f"tunnel=opkgtun0\nowner={os.getpid()} {proc_start(os.getpid())}\nobserved={now}\nauto.example.edu\n"
            for f in (t/"proof",t/"targets"):f.write_text(proof);f.chmod(0o600)
            env=os.environ|dict(FIXTURE=str(t),FIX_PORT=str(port),VWARD_ROOT_PREFIX=str(t),VWARD_PROFILE_LIB=str(profile),VWARD_DNS_BIN=str(exe),VWARD_NDMC=str(ndmc),VWARD_NDNPROXY_CONF=str(live),VWARD_ADMISSION_LIB=str(ROOT/"components/runtime/lib/vward-runtime-admission.sh"),VWARD_DNS_AUTO_ROLE="1" if auto else "0",VWARD_DNS_PILOT_STATE=str(state),VWARD_CORE_BIN=str(core),VWARD_DNS_AUTO_PROOF=str(t/"proof"),VWARD_DNS_AUTO_STATE=str(t/"targets"))
            proc=subprocess.Popen([str(exe),"serve","-tunnel","opkgtun0","-port",str(port),"-address","192.168.1.1","-scope",str(scopefile)],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            old_start=proc_start(proc.pid)
            (run/"pid").write_text(f"{proc.pid} {old_start}\n")
            foreign=None;extra=[]
            try:
                for _ in range(10):
                    try: assert query(port)=="old:ordinary:unfiltered";break
                    except OSError:time.sleep(.1)
                else:raise AssertionError("old fixture failed to bind")
                tmp=t/"replacement";shutil.copy2(new,tmp);tmp.replace(exe)
                assert os.readlink(f"/proc/{proc.pid}/exe").endswith(" (deleted)")
                if "foreign-pid" in knobs:
                    foreign=subprocess.Popen(["sleep","60"]);(run/"pid").write_text(f"{foreign.pid} {proc_start(foreign.pid)}\n")
                    # An unrelated live PID must not be killed or overwritten;
                    # ordinary reconciliation should truthfully refuse.
                if "foreign-socket" in knobs:
                    for kind in (socket.SOCK_DGRAM,socket.SOCK_STREAM):
                        s=socket.socket(socket.AF_INET,kind);s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEPORT,1);s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1);s.bind(("127.0.0.1",port))
                        if kind==socket.SOCK_STREAM:s.listen(1)
                        extra.append(s)
                if "interrupt-after-stop" in knobs:
                    # Independent process/persisted interruption image: exact backup
                    # and journal exist, old process has stopped, candidate not started.
                    reserve=state/"handover-legacy";shutil.copy2(old,reserve)
                    (state/"handover").write_text(f"VWARD_DNS_HANDOVER_V1\n{scope_hash}\n{new_digest}\n{old_digest}\noff off\n")
                    proc.terminate();proc.wait(timeout=5)
                r=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                assert (r.returncode==0)==(rc==0),(shell,name,r.stdout,r.stderr)
                if "foreign-socket" in knobs:
                    for s in extra:s.close()
                    extra=[]
                if want is not None:assert query(port)==want,(name,r.stdout,r.stderr)
                else:
                    try: q=query(port)
                    except OSError:q=None
                    assert q is None or q=="hold",(name,q,r.stdout,r.stderr)
                if rc==0:
                    expect_status = "waiting_doh" if name=="selected_wait" else "policy_blocked" if name=="filter_blocked" else "preserved"
                    assert ("legacy_dns_handover_waiting_doh" if name=="selected_wait" else "legacy_dns_handover_policy_blocked" if name=="filter_blocked" else "legacy_dns_handover_completed") in r.stdout,(name,r.stdout,r.stderr)
                    assert (state/"handover").exists()==(name=="selected_wait")
                    assert not alive(proc.pid,old_start)
                    assert subprocess.check_output(shell+[str(script),"media-status"],env=env,text=True).strip()=="state="+expect_status
                    if name=="selected_wait":
                        pid_record=(run/"pid").read_text()
                        reads=(t/"reads").read_text()
                        journal_before=(state/"handover").read_bytes()
                        reserve_mtime=(state/"handover-legacy").stat().st_mtime_ns
                        r2=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert r2.returncode==0 and query(port)=="hold",(r2.stdout,r2.stderr)
                        assert (run/"pid").read_text()==pid_record and (t/"reads").read_text()==reads, "WAIT tick repeated running-config or restarted"
                        assert (state/"handover").read_bytes()==journal_before and (state/"handover-legacy").stat().st_mtime_ns==reserve_mtime
                        # A newer user selection replaces pending policy on the
                        # exact same candidate process, no permanent stale hold.
                        (t/"selection-b").touch();(t/"doh-unavailable").unlink()
                        intent.write_text("VWARD_DOH_INTENT_V1\t2\nexample\ts1\twait\n")
                        r3=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert r3.returncode==0 and "handover_completed" in r3.stdout and query(port)=="new:selected:unfiltered",(r3.stdout,r3.stderr)
                        assert (run/"pid").read_text()==pid_record and not (state/"handover").exists()
                        # Loss of USB's executable path while active must not
                        # terminate or revert the installed selected process.
                        missing=t/"usb-away";exe.rename(missing)
                        r4=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert r4.returncode!=0 and query(port)=="new:selected:unfiltered",(r4.stdout,r4.stderr)
                        exe=missing.rename(exe)
                        # Simulate reboot *after* completing the handover:
                        # volatile receipt/PID loss. Persisted DoH intent
                        # remains suspended when its chosen WAIT endpoint fails.
                        pid=int((run/"pid").read_text().split()[0]);os.kill(pid,signal.SIGTERM)
                        for _ in range(40):
                            if not Path(f"/proc/{pid}/exe").exists():break
                            time.sleep(.025)
                        shutil.rmtree(run);run.mkdir(mode=0o700)
                        (t/"doh-unavailable").touch()
                        r5=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert r5.returncode==0 and query(port)=="hold",(r5.stdout,r5.stderr)
                        assert subprocess.check_output(shell+[str(script),"media-status"],env=env,text=True).strip()=="state=waiting_doh"
                        after_reboot_reads=(t/"reads").read_text()
                        after_reboot_pid=(run/"pid").read_text()
                        r6=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert r6.returncode==0 and query(port)=="hold" and (t/"reads").read_text()==after_reboot_reads and (run/"pid").read_text()==after_reboot_pid,(r6.stdout,r6.stderr)

                else:
                    assert (run/"status").read_text().strip()!="preserved",(name,r.stdout,r.stderr)
                    if name in ("launch_failure","lost_ack"):
                        assert "rolled_back" in r.stdout and (state/"handover-legacy").exists(),(name,r.stdout,r.stderr)
                    if name in ("foreign_pid","foreign_socket","foreign_preflight_binding","term_refused","preflight_failure","partial_scope","changed_owner"):
                        assert alive(proc.pid,old_start),name
                assert not (t/"mutations").exists(),name
                if foreign:assert foreign.poll() is None
                print(shell[-1],name,"PASS",flush=True)
            finally:
                for s in extra:s.close()
                if foreign:foreign.terminate();foreign.wait(timeout=3)
                for f in (run/"preflight.pid",run/"pid"):
                    if f.exists():
                        try:
                            pid=int(f.read_text().split()[0])
                            link=os.readlink(f"/proc/{pid}/exe")
                            if link.startswith(str(t)+"/"):os.kill(pid,signal.SIGTERM)
                        except (FileNotFoundError,ProcessLookupError,ValueError):pass
                if proc.poll() is None:proc.terminate()
                try:proc.wait(timeout=3)
                except subprocess.TimeoutExpired:proc.kill();proc.wait(timeout=3)
                time.sleep(.15)
print("DNS_HANDOVER_TRANSACTION=PASS")
