#!/usr/bin/env python3
"""Real process / TCP+UDP bind / signal / journal integration fixture.

The archived 39.31 executable's SHA and missing options are checked separately.
Its real tunnel serve() needs a point-to-point Linux interface. The old/new
stand-in executables implement only their DNS command boundary over loopback;
a test-local copy of the exact pilot admits the old stand-in hash. Production
code has no executable-authority switch or test escape hatch.
"""
import hashlib
import json
import re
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
#ifndef MODERN
#define MODERN 0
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
 if(!strcmp(v[1],"doh-fallback-status")){
  puts(MODERN&&knob("healthy-fallback-observation")?"{\"observed\":true,\"scope\":\"existing_bound_vpn_dns_only\",\"native_route_changed\":false,\"states\":{\"example\":\"doh\"},\"services\":null}":"{\"observed\":false}");return 0;
 }
 if(!strcmp(v[1],"filter-report")){
  char b[256],g[256];if(OLD||ask(receipt_port(arg(argc,v,"-stats-dir")),'B',b,sizeof(b))||ask(receipt_port(arg(argc,v,"-stats-dir")),'G',g,sizeof(g)))return 1;
  printf("{\"scope\":\"scoped_listener\",\"enabled\":true,\"blocked\":%d,\"generation\":\"%s\"}\n",atoi(b),g);return 0;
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
  int held=flag(argc,v,"-service-hold-until-approval"), started_held=held;
  char applied_digest[128]="", pending_digest[128]="";
  double pending_at=0;
  if(*stats){path(p,stats,"filter-receipt");FILE*f=fopen(p,"w");if(!f)return 40;fprintf(f,"{\"PID\":%d,\"Start\":\"%s\",\"Endpoint\":\"%s:%d\",\"Token\":\"fixture\"}",getpid(),st,arg(argc,v,"-address"),port);fclose(f);chmod(p,0600);}
  unsigned count=0,blocked=0;
  for(;;){
   // Like Go, accept only the current selection and support re-selection
   // of a previously activated listener. Keep serving the old policy until
   // the new exact approval has been applied.
   if(!OLD && started_held && *dir && !knob("no-approval") && !knob("doh-unavailable")){
    path(p,dir,"doh-approved");FILE*f=fopen(p,"r");if(f){
      int pid;char a[128],digest[128];long stamp;
      const char *wanted=knob("selection-b")?"cccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccccc":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa";
      if(fscanf(f,"%d %127s %ld %127s",&pid,a,&stamp,digest)==4&&pid==getpid()&&!strcmp(a,st)&&!strcmp(digest,wanted)&&strcmp(applied_digest,digest)){
        fclose(f);f=NULL;
        struct timeval now;gettimeofday(&now,NULL);
        double seen=(double)now.tv_sec+(double)now.tv_usec/1000000;
        if(strcmp(pending_digest,digest)){strcpy(pending_digest,digest);pending_at=seen;}
        if(!knob("delay-selection-b")||!knob("selection-b")||seen-pending_at>=2){
          char receipt[2048];path(receipt,dir,"doh-applied");
          path(p,dir,".fixture-doh-applied");
          FILE*ack=fopen(p,"w");
          if(ack){fprintf(ack,"%d %s %s\n",pid,a,digest);fclose(ack);chmod(p,0600);
            if(!rename(p,receipt)){strcpy(applied_digest,digest);held=0;}
          }
        }
      }
      if(f)fclose(f);
    }
   }
   struct timeval tv={.tv_sec=0,.tv_usec=100000};fd_set r;FD_ZERO(&r);FD_SET(udp,&r);
   if(select(udp+1,&r,NULL,NULL,&tv)<=0)continue;
   struct sockaddr_in peer;socklen_t len=sizeof(peer);char buf[256];
   if(recvfrom(udp,buf,sizeof(buf)-1,0,(void*)&peer,&len)<=0)continue;
   if(buf[0]=='Q' && final && knob("live-final-loss"))continue;
   char res[256];
   if(buf[0]=='F'){if(OLD)continue;snprintf(res,sizeof(res),"%u %u 0",count,count);}
   else if(buf[0]=='H')snprintf(res,sizeof(res),"%u %u",count,count);
   else if(buf[0]=='B')snprintf(res,sizeof(res),"%u",blocked);
   else if(buf[0]=='G')strcpy(res,filtered?arg(argc,v,"-filter-generation"):"off");
   else if(buf[0]=='S')strcpy(res,filtered&&knob("filter-blocked")?"policy_blocked_qname":held?"policy_wait":"allowed");
   else if(filtered&&knob("filter-blocked")){blocked++;strcpy(res,"blocked");}
   else if(held)strcpy(res,"hold");
   else {count++;snprintf(res,sizeof(res),"%s:%s:%s",OLD?"old":MODERN?"prior":"new",selected?"selected":"ordinary",filtered?"filtered":"unfiltered");}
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
    old=base/"old";new=base/"new";modern=base/"modern"
    for path,tag,modern_tag in ((old,1,0),(new,0,0),(modern,0,1)):
        subprocess.run(["cc","-include","sys/stat.h",f"-DOLD={tag}",f"-DMODERN={modern_tag}",str(source),"-o",str(path)],check=True)
    old_digest=hashlib.sha256(old.read_bytes()).hexdigest()
    new_digest=hashlib.sha256(new.read_bytes()).hexdigest()
    # The only fixture substitution: admit one stand-in hash in the old binary allowlist.
    original=(HERE/"pilot.sh").read_text()
    pilot_text=original.replace(OLD_HASH+")",OLD_HASH+"|"+old_digest+")",1)
    assert original!=pilot_text
    modern_digest=hashlib.sha256(modern.read_bytes()).hexdigest()
    published401="261ebfb8ae75efe4ce32fd19e76a41f77c308f42f75a06c8480668a5df76ef30"
    # The archived signed fix.40 inventory has exactly the same four DNS
    # payloads as fix.40.1. Ensure migration cannot admit arbitrary previous
    # binary hashes; the test-local substitution is the sole extra identity.
    pin_manifest=json.loads((ROOT/"tests/updater/fixtures/40/v2.json").read_text())
    pinned={f["sha256"] for f in pin_manifest["signed"]["files"] if "/vward-dns-linux-" in f["target"]}
    function=original.split("media_digest_401() {",1)[1].split("\n}",1)[0]
    assert set(re.findall(r"[0-9a-f]{64}",function))==pinned and len(pinned)==4
    pilot_text=pilot_text.replace(published401+")",published401+"|"+modern_digest+")",1)
    bb=shutil.which("busybox")
    shells=[["sh"]]+([[bb,"ash"]] if bb else [])
    requested_shell=os.environ.get("DNS_HANDOVER_SHELL")
    if requested_shell=="ash":
        assert bb,"BusyBox requested but absent"
        shells=[[bb,"ash"]]
    elif requested_shell=="sh":
        shells=[["sh"]]
    elif requested_shell:
        raise ValueError("unknown DNS_HANDOVER_SHELL: "+requested_shell)
    checks=[
        ("ordinary",False,[],0,"new:ordinary:unfiltered"),
        ("modern_slow_snapshot",True,[],0,"new:selected:unfiltered"),
        ("modern_snapshot_watchdog_late_arm",True,[],0,"new:selected:unfiltered"),
        ("modern_snapshot_timeout",True,[],1,"prior:selected:unfiltered"),
        ("modern_snapshot_malformed",True,[],1,"prior:selected:unfiltered"),
        ("modern_snapshot_native_error",True,[],1,"prior:selected:unfiltered"),
        ("modern_snapshot_stderr_error",True,[],1,"prior:selected:unfiltered"),
        ("modern_snapshot_timeout_exit_zero",True,[],1,"prior:selected:unfiltered"),
        ("modern_snapshot_foreign",True,[],1,"prior:selected:unfiltered"),
        ("modern_ordinary",False,[],0,"new:ordinary:unfiltered"),
        ("modern_auto_ordinary",True,[],0,"new:selected:unfiltered"),
        ("modern_auto_off_ack",True,[],0,"new:selected:unfiltered"),
        ("modern_auto_unknown_ack",True,[],1,"prior:selected:unfiltered"),
        ("modern_auto_malformed_ack",True,[],1,"prior:selected:unfiltered"),
        ("modern_auto_missing_capable",True,[],1,"prior:selected:unfiltered"),
        ("modern_auto_bad_lease",True,[],1,"prior:selected:unfiltered"),
        ("modern_auto_stale_wait",True,[],1,"prior:selected:unfiltered"),
        ("modern_filter_selected",False,["filter-on"],0,"new:ordinary:filtered"),
        ("modern_doh_selected",True,["selected"],0,"new:selected:unfiltered"),
        ("modern_both_selected",True,["selected","filter-on"],0,"new:selected:filtered"),
        ("modern_selected_unavailable",True,["selected","doh-unavailable"],1,"prior:selected:unfiltered"),
        ("modern_selected_stale_ack",True,["selected"],1,"prior:selected:unfiltered"),
        ("modern_selected_filter_stale",False,["filter-on"],1,"prior:ordinary:filtered"),
        ("modern_selected_lost_ack",True,["selected","lost-final-ack"],1,"new:selected:unfiltered"),
        ("modern_selected_repin",True,["selected","doh-unavailable"],1,"prior:selected:unfiltered"),
        ("modern_selected_reboot",True,["selected","lost-final-ack"],1,"new:selected:unfiltered"),
        ("modern_selected_corrupt",True,["selected","doh-unavailable"],1,"prior:selected:unfiltered"),
        ("modern_selected_missing_ack",True,["selected"],1,"prior:selected:unfiltered"),
        ("modern_selected_foreign_pid",True,["selected","foreign-pid"],1,"prior:selected:unfiltered"),
        ("modern_selected_healthy_fallback",True,["selected","healthy-fallback-observation"],0,"new:selected:unfiltered"),
        ("modern_selected_active_fallback",True,["selected","active-fallback-observation"],1,"prior:selected:unfiltered"),
        ("modern_selected_unknown_fallback",True,["selected"],1,"prior:selected:unfiltered"),
        ("modern_selected_historical_wait",True,["selected"],0,"new:selected:unfiltered"),
        ("modern_selected_no_spare_ack",True,["selected","no-approval"],1,"prior:selected:unfiltered"),
        ("modern_selected_filter_receipt_lost",True,["selected","filter-on","lost-final-ack"],1,"new:selected:filtered"),
        ("modern_preflight_failure",False,["preflight-fail"],1,"prior:ordinary:unfiltered"),
        ("modern_lost_ack",False,["lost-final-ack"],1,"prior:ordinary:unfiltered"),
        ("modern_auto_off_ack_lost",True,["lost-final-ack"],1,"prior:ordinary:unfiltered"),
        ("modern_unknown_argv",False,[],1,"prior:ordinary:unfiltered"),
        ("selected",True,["filter-on","selected"],0,"new:selected:filtered"),
        ("selected_wait_reselect_pending",True,["selected","doh-unavailable"],0,"hold"),
        ("selected_wait",True,["selected","doh-unavailable"],0,"hold"),
        ("filter_blocked",False,["filter-on","filter-blocked"],0,"blocked"),
        ("preflight_failure",False,["preflight-fail"],1,"old:ordinary:unfiltered"),
        ("launch_failure",False,["launch-fail"],1,"old:ordinary:unfiltered"),
        ("lost_ack",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("live_final_loss",False,[],1,None),
        ("journal_next",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_twice",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_wrong_scope",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_unknown_policy",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_foreign_pid",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_repin_interrupt",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_previous_preflight",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("journal_pending_exec_new",False,["lost-final-ack"],1,"old:ordinary:unfiltered"),
        ("stale_ready",False,[],0,"new:ordinary:unfiltered"),
        ("lock_busy",False,[],0,"new:ordinary:unfiltered"),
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
            if name in ("modern_slow_snapshot", "modern_snapshot_watchdog_late_arm", "modern_snapshot_timeout", "modern_snapshot_malformed", "modern_snapshot_native_error", "modern_snapshot_stderr_error", "modern_snapshot_timeout_exit_zero", "modern_snapshot_foreign"):
                ndmc.write_text(r"""#!/usr/bin/env python3
import os, signal, sys, time
from pathlib import Path
t = Path(os.environ["FIXTURE"])
if sys.argv[2] != "show running-config":
    with (t/"mutations").open("a") as f: print("MUTATION",file=f)
    sys.exit(1)
first = not (t/"reads").exists()
with (t/"reads").open("a") as f: print("read",file=f)
mode = os.environ["SNAPSHOT_FIXTURE"]
if mode == "modern_snapshot_watchdog_late_arm":
    deadline = time.monotonic() + 3
    ready = t/"watchdog-prearm"
    while not ready.exists() and time.monotonic() < deadline: time.sleep(.005)
    if not ready.exists(): sys.exit(1)
    ready.unlink()
if first and mode == "modern_snapshot_timeout_exit_zero":
    def terminated(*_):
        # The client emits an apparently valid but incomplete configuration
        # and reports success after the controller's timeout signal.
        print("interface OpkgTun0\n!",flush=True)
        print(os.environ["SNAPSHOT_RULE"],flush=True)
        sys.exit(0)
    signal.signal(signal.SIGTERM,terminated)
    time.sleep(60)
if first and mode == "modern_snapshot_timeout":
    print("interface OpkgTun0\n!",flush=True)
    time.sleep(60)
if first and mode == "modern_slow_snapshot": time.sleep(13)
if mode == "modern_snapshot_malformed": print("!"); sys.exit(0)
print("interface OpkgTun0\n!")
print(os.environ["SNAPSHOT_RULE"])
if mode == "modern_snapshot_native_error": print("Command::Base error[123]: incomplete running-config")
if mode == "modern_snapshot_stderr_error": print("Command::Base error[123]: incomplete running-config",file=sys.stderr)
if mode == "modern_snapshot_foreign": print("ipv6 name-server 2001:db8::53 auto.example.edu")
""")
                ndmc.chmod(0o700)
            live=t/"live";live.write_text("dns_server = 192.0.2.53:53 .\n"+(f"dns_server = 192.168.1.1:{port} auto.example.edu\n" if rule else "")+("dns_server = 127.0.0.1:65157 other.example\n" if "foreign-preflight-binding" in knobs else ""))
            modern_case=name.startswith("modern_")
            initial=modern if modern_case else old
            exe=t/"dns";shutil.copy2(initial,exe); script=t/"pilot.sh"
            fixture_pilot=pilot_text
            if name=="modern_snapshot_watchdog_late_arm":
                # Deterministically model the observed TERM lost before the
                # watchdog arms its cancellation trap. Only the test-local
                # controller is instrumented; production has no test hook.
                anchor='    "$NDMC" -c "$1" & nd_pid=$!\n    (\n'
                assert fixture_pilot.count(anchor)==1
                fixture_pilot=fixture_pilot.replace(anchor,anchor+
                    '        trap "" TERM\n'
                    '        : > "$FIXTURE/watchdog-prearm"\n'
                    '        sleep .3\n'
                    '        trap - TERM\n',1)
            script.write_text(fixture_pilot);script.chmod(0o700)
            scopefile=t/"tmp/vward-dns-pilot.fixture/canonical-scope";scopefile.parent.mkdir();scopefile.write_text(scope)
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
            env.update(SNAPSHOT_FIXTURE=name,SNAPSHOT_RULE=rule)
            argv=[str(exe),"serve","-tunnel","opkgtun0","-port",str(port),"-address","192.168.1.1","-scope",str(scopefile)]
            if modern_case and auto:
                argv += ["-service-intents",str(etc/"doh-service-intents.private"),
                         "-service-catalog",str(etc/"doh-catalog.private"),
                         "-service-inventory",str(t/"opt/share/vward/console/services-catalog.json"),
                         "-service-approval-dir",str(run)]
            if modern_case and "filter-on" in knobs:
                metrics=run/"filter-metrics";metrics.mkdir(mode=0o700)
                argv += ["-filter-store",str(store),"-filter-generation","b"*64,"-filter-pilot-consent","-filter-stats-dir",str(metrics)]
            if name=="modern_unknown_argv":
                argv += ["-service-plan",str(t/"unknown-private-plan")]
            proc=subprocess.Popen(argv,env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
            old_start=proc_start(proc.pid)
            (run/"pid").write_text(f"{proc.pid} {old_start}\n")
            if modern_case and auto and name!="modern_auto_missing_capable":
                (run/"doh-capable").write_text(f"{proc.pid} {old_start} {t/'opt/share/vward/console/services-catalog.json'}\n")
            if name=="modern_auto_bad_lease":
                (run/"doh-vpn-approved").write_text(f"{proc.pid} {old_start} {int(time.time())} {'f'*64} opkgtun0 13 {scope_hash}\n")
            if name=="modern_auto_stale_wait":
                (run/"doh-wait-proof").write_text("unverified old waiting plan\n")
            if name in ("modern_auto_off_ack","modern_auto_off_ack_lost","modern_auto_unknown_ack","modern_auto_malformed_ack"):
                (run/"doh-hold").write_text("hold\n")
                digest="f"*64 if name=="modern_auto_unknown_ack" else "a"*64
                malformed="\nextra" if name=="modern_auto_malformed_ack" else ""
                (run/"doh-applied").write_text(f"{proc.pid} {old_start} {digest}\n"+malformed)
                (run/"doh-approved").write_text(f"{proc.pid} {old_start} {int(time.time())} {digest}\n")
            if modern_case and "selected" in knobs:
                (run/"doh-hold").write_text("hold\n")
                digest="f"*64 if name=="modern_selected_stale_ack" else "a"*64
                if name!="modern_selected_missing_ack":
                    (run/"doh-applied").write_text(f"{proc.pid} {old_start} {digest}\n")
            if name in ("modern_selected_healthy_fallback","modern_selected_active_fallback","modern_selected_unknown_fallback"):
                now=int(time.time())
                (run/"doh-vpn-approved").write_text(f"{proc.pid} {old_start} {now} {'a'*64} opkgtun0 13 {scope_hash}\n")
                data=dict(pid=proc.pid,start=old_start,selection="a"*64,scope_digest=scope_hash,until=now+60,scope="existing_bound_vpn_dns_only",native_route_changed=False,states={"example":"vpn_dns" if "active-fallback-observation" in knobs else "doh"},services=["example"] if "active-fallback-observation" in knobs else None)
                (run/"doh-dns-fallback").write_text(json.dumps(data))
            if name=="modern_selected_historical_wait":
                (run/"doh-wait-proof").write_text(f"{proc.pid} {old_start} 13 {int(time.time())-300} {scope_hash} {'a'*64}\n")
            persisted_before={p:p.read_bytes() for p in (etc/"doh-service-intents.private",etc/"doh-catalog.private",t/"opt/var/lib/vward/ads-privacy-guard/filter-generations/SCOPED-INTENT") if p.exists()}
            foreign=None;extra=[];previous_preflight=None
            try:
                initial_want=("prior:"+("selected" if auto else "ordinary")+":"+("filtered" if "filter-on" in knobs else "unfiltered")) if modern_case else "old:ordinary:unfiltered"
                for _ in range(10):
                    try: assert query(port)==initial_want;break
                    except OSError:time.sleep(.1)
                else:raise AssertionError("old fixture failed to bind")
                if name=="modern_selected_filter_stale":
                    receipt=metrics/"filter-receipt"
                    doc=json.loads(receipt.read_text());doc["Start"]="0";receipt.write_text(json.dumps(doc))
                tmp=t/"replacement";shutil.copy2(new,tmp);tmp.replace(exe)
                assert os.readlink(f"/proc/{proc.pid}/exe").endswith(" (deleted)")
                if name=="live_final_loss":
                    (t/"live-final-loss").touch()
                if name=="stale_ready":
                    (run/"status").write_text("ready\n")
                    (run/"interface").write_text(f"13 {proc.pid} {old_start} 0 opkgtun0\n")
                    (run/"answer-checked").write_text(str(int(time.time()))+"\n")
                    status=subprocess.check_output(shell+[str(script),"media-status"],env=env,text=True).strip()
                    assert status=="state=recovering",status
                if name=="lock_busy":
                    holder=subprocess.Popen(["sh","-c",'. "$VWARD_ADMISSION_LIB"; vward_lock_take "$FIXTURE/tmp/vward-route-change.lock" || exit 1; touch "$FIXTURE/lock-ready"; sleep 3; vward_lock_release "$FIXTURE/tmp/vward-route-change.lock"'],env=env)
                    try:
                        deadline=time.monotonic()+2
                        while not (t/"lock-ready").exists() and time.monotonic()<deadline:time.sleep(.02)
                        assert (t/"lock-ready").exists()
                        busy=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=10)
                        assert busy.returncode!=0 and "route_change_busy" in busy.stderr,(busy.stdout,busy.stderr)
                        assert alive(proc.pid,old_start) and not (state/"handover").exists()
                        gen=dict(x.split("=",1) for x in subprocess.check_output(shell+[str(script),"media-generation"],env=env,text=True).splitlines())
                        assert gen["activation"]=="degraded" and gen["deferred"]=="route_change_busy",gen
                    finally:
                        holder.wait(timeout=10)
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
                if name == "modern_slow_snapshot":
                    # While first native read is genuinely delayed, the
                    # second reconciler must defer without another read.
                    cmd=shell+[str(script),"media-reconcile"]
                    with subprocess.Popen(cmd,env=env,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True) as pending:
                        try:
                            deadline=time.monotonic()+3
                            while not (t/"reads").exists() and time.monotonic()<deadline: time.sleep(.02)
                            assert (t/"reads").read_text()=="read\n"
                            busy=subprocess.run(cmd,env=env,capture_output=True,text=True,timeout=5)
                            assert busy.returncode and "route_change_busy" in busy.stderr,busy
                            assert (t/"reads").read_text()=="read\n" and alive(proc.pid,old_start)
                            assert not (state/"handover").exists() and not (t/"mutations").exists()
                            out,err=pending.communicate(timeout=85)
                            r=subprocess.CompletedProcess(cmd,pending.returncode,out,err)
                        finally:
                            if pending.poll() is None: pending.terminate();pending.wait(timeout=10)
                else:
                    r=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                assert (r.returncode==0)==(rc==0),(shell,name,r.stdout,r.stderr)
                if name in ("modern_snapshot_timeout", "modern_snapshot_malformed", "modern_snapshot_native_error", "modern_snapshot_stderr_error", "modern_snapshot_timeout_exit_zero", "modern_snapshot_foreign"):
                    assert alive(proc.pid,old_start), (name,r.stdout,r.stderr)
                    assert not (state/"handover").exists()
                    assert not (t/"mutations").exists()
                    assert (state/"media-owned").read_text()==rec and (state/"media-enabled").read_text()==rec
                    if name != "modern_snapshot_foreign": assert "media_dns_snapshot_unverified" in r.stderr
                if "foreign-socket" in knobs:
                    for s in extra:s.close()
                    extra=[]
                if want is not None:assert query(port)==want,(name,r.stdout,r.stderr)
                else:
                    try: q=query(port)
                    except OSError:q=None
                    assert q is None or q=="hold",(name,q,r.stdout,r.stderr)
                if rc==0:
                    expect_status = "waiting_doh" if name in ("selected_wait","selected_wait_reselect_pending") else "policy_blocked" if name=="filter_blocked" else "preserved"
                    assert ("legacy_dns_handover_waiting_doh" if name in ("selected_wait","selected_wait_reselect_pending") else "legacy_dns_handover_policy_blocked" if name=="filter_blocked" else "legacy_dns_handover_completed") in r.stdout,(name,r.stdout,r.stderr)
                    assert (state/"handover").exists()==(name in ("selected_wait","selected_wait_reselect_pending"))
                    assert not alive(proc.pid,old_start)
                    assert subprocess.check_output(shell+[str(script),"media-status"],env=env,text=True).strip()=="state="+expect_status
                    if name in ("selected_wait","selected_wait_reselect_pending"):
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
                        if name=="selected_wait":
                            # Deterministically activate the *previous* valid
                            # approval immediately before replacing the intent.
                            # The current Go daemon keeps that policy alive until
                            # the new verified selection applies. Delay the new
                            # ACK, so waiting for any PID-bound receipt is RED.
                            (t/"doh-unavailable").unlink()
                            deadline=time.monotonic()+3
                            while time.monotonic()<deadline:
                                applied=run/"doh-applied"
                                if applied.exists() and applied.read_text().split()[-1]=="a"*64: break
                                time.sleep(.025)
                            else: raise AssertionError("previous valid approval was not applied")
                            assert query(port)=="new:selected:unfiltered"
                            assert (run/"pid").read_text()==pid_record
                            (t/"delay-selection-b").touch()
                        else:
                            # Preserve original ordering: change selection
                            # while A is still intentionally suspended. The
                            # stale A approval must never start A.
                            assert not (run/"doh-applied").exists() and query(port)=="hold"
                        intent.write_text("VWARD_DOH_INTENT_V1\t2\nexample\ts1\twait\n")
                        (t/"selection-b").touch()
                        if name=="selected_wait_reselect_pending":
                            (t/"doh-unavailable").unlink()
                        r3=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert r3.returncode==0 and "handover_completed" in r3.stdout and query(port)=="new:selected:unfiltered",(r3.stdout,r3.stderr)
                        assert (run/"doh-applied").read_text().split()[-1]=="c"*64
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
                    if name=="live_final_loss":
                        assert "error=legacy_dns_handover_pending" in r.stderr,(r.stdout,r.stderr)
                        assert "rolled_back" not in r.stdout,(r.stdout,r.stderr)
                        assert not alive(proc.pid,old_start)
                        old_pid=int((run/"pid").read_text().split()[0])
                        reserve=state/"handover-legacy"
                        assert Path(os.readlink(f"/proc/{old_pid}/exe"))==reserve
                        assert hashlib.sha256(reserve.read_bytes()).hexdigest()==old_digest
                        assert hashlib.sha256(exe.read_bytes()).hexdigest()==new_digest
                        assert (state/"handover").read_text().splitlines()[-1]=="off off"
                        assert (run/"handover-backoff").exists()
                        assert subprocess.check_output(shell+[str(script),"media-status"],env=env,text=True).strip()=="state=resolver_unavailable"
                        gen=dict(x.split("=",1) for x in subprocess.check_output(shell+[str(script),"media-generation"],env=env,text=True).splitlines())
                        assert gen["installed"]=="1" and gen["generation"]=="legacy" and gen["activation"]=="degraded",gen
                        assert not subprocess.run([str(exe),"health","-port",str(port)],env=env,capture_output=True).returncode
                        assert subprocess.run([str(exe),"health","-port",str(port),"-forwarding"],env=env,capture_output=True).returncode!=0
                        (t/"live-final-loss").unlink()
                        retry=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert retry.returncode!=0 and int((run/"pid").read_text().split()[0])==old_pid
                        assert query(port)=="old:ordinary:unfiltered"
                        (run/"handover-backoff").write_text(str(int(time.time())-301)+"\n")
                        retry=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert retry.returncode==0 and "handover_completed" in retry.stdout,(retry.stdout,retry.stderr)
                        new_pid=int((run/"pid").read_text().split()[0])
                        assert new_pid!=old_pid and Path(os.readlink(f"/proc/{new_pid}/exe"))==exe
                        assert query(port)=="new:ordinary:unfiltered"
                        assert not (state/"handover").exists() and not reserve.exists()
                        gen=dict(x.split("=",1) for x in subprocess.check_output(shell+[str(script),"media-generation"],env=env,text=True).splitlines())
                        assert gen["installed"]=="1" and gen["generation"]=="current" and gen["activation"]=="active",gen
                    if name.startswith("journal_"):
                        journal=state/"handover"
                        reserve=state/"handover-legacy"
                        assert "rolled_back" in r.stdout and journal.exists() and reserve.exists(),(r.stdout,r.stderr)
                        old_pid=int((run/"pid").read_text().split()[0])
                        old_pid_record=(run/"pid").read_text()
                        reserve_hash=hashlib.sha256(reserve.read_bytes()).hexdigest()
                        assert reserve_hash==old_digest
                        (t/"lost-final-ack").unlink()
                        if name=="journal_previous_preflight":
                            # Persist an interrupted spare listener from the
                            # previous signed candidate. Its PID/inode continue
                            # to point at that version after the next update.
                            previous_preflight=subprocess.Popen([str(exe),"serve","-tunnel","opkgtun0","-port","65157","-address","127.0.0.1","-scope",str(scopefile)],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
                            previous_start=proc_start(previous_preflight.pid)
                            (run/"preflight.pid").write_text(f"{previous_preflight.pid} {previous_start}\n")
                            for _ in range(10):
                                try: assert query(65157)=="new:ordinary:unfiltered";break
                                except OSError:time.sleep(.1)
                            else:raise AssertionError("previous preflight failed to bind")
                        (t/"preflight-fail").touch()
                        if name=="journal_wrong_scope":
                            records=journal.read_text().splitlines()
                            records[1]="f"*64
                            journal.write_text("\n".join(records)+"\n")
                        if name=="journal_unknown_policy":
                            records=journal.read_text().splitlines()
                            records[4]="off "+"f"*64
                            journal.write_text("\n".join(records)+"\n")
                        if name=="journal_foreign_pid":
                            foreign=subprocess.Popen(["sleep","60"])
                            (run/"pid").write_text(f"{foreign.pid} {proc_start(foreign.pid)}\n")
                        if name in ("journal_wrong_scope","journal_unknown_policy","journal_foreign_pid"):
                            before=journal.read_bytes()
                        for generation in range(2 if name=="journal_twice" else 1):
                            next_file=t/"next-candidate"
                            shutil.copy2(new,next_file)
                            with next_file.open("ab") as f:f.write(bytes([10+generation]))
                            next_hash=hashlib.sha256(next_file.read_bytes()).hexdigest()
                            next_file.replace(exe)
                            assert next_hash!=new_digest
                            if name=="journal_pending_exec_new":
                                # A recorded gate from the old transaction
                                # actually executed the new path after replace.
                                (t/"preflight-fail").unlink()
                                previous_preflight=subprocess.Popen([str(exe),"serve","-tunnel","opkgtun0","-port","65157","-address","127.0.0.1","-scope",str(scopefile)],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
                                previous_start=proc_start(previous_preflight.pid)
                                (run/"preflight.pid").write_text(f"{previous_preflight.pid} {previous_start}\n")
                                for _ in range(10):
                                    try: assert query(65157)=="new:ordinary:unfiltered";break
                                    except OSError:time.sleep(.1)
                                else:raise AssertionError("pending exec failed to bind")
                                (t/"preflight-fail").touch()
                            (run/"handover-backoff").write_text(str(int(time.time())-301)+"\n")
                            if name=="journal_repin_interrupt":
                                # Allow spare listener startup; wait until the newly
                                # pinned journal and its preflight PID exist. Kill
                                # only the isolated reconcile parent, not the old
                                # listener. The next invocation must recover.
                                (t/"preflight-fail").unlink()
                                interrupted=subprocess.Popen(shell+[str(script),"media-reconcile"],env=env,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
                                try:
                                    deadline=time.monotonic()+10
                                    while time.monotonic()<deadline and interrupted.poll() is None:
                                        if journal.read_text().splitlines()[2]==next_hash and (run/"preflight.pid").exists():break
                                        time.sleep(.025)
                                    assert interrupted.poll() is None and (run/"preflight.pid").exists()
                                    interrupted.kill();interrupted.wait(timeout=5)
                                finally:
                                    if interrupted.poll() is None:interrupted.kill();interrupted.wait(timeout=5)
                                # Reap any previous lock owner via the real lock
                                # election during the next attempt.
                                (t/"preflight-fail").touch()
                            rr=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                            assert rr.returncode!=0 and query(port)=="old:ordinary:unfiltered",(name,rr.stdout,rr.stderr)
                            assert hashlib.sha256(reserve.read_bytes()).hexdigest()==reserve_hash
                            if name in ("journal_wrong_scope","journal_unknown_policy","journal_foreign_pid"):
                                assert journal.read_bytes()==before
                            else:
                                assert journal.read_text().splitlines()[2]==next_hash,(name,rr.stdout,rr.stderr,journal.read_text())
                                assert (run/"pid").read_text()==old_pid_record
                                if name in ("journal_previous_preflight","journal_pending_exec_new"):
                                    previous_preflight.wait(timeout=5)
                                    assert not alive(previous_preflight.pid,previous_start)
                        if name not in ("journal_wrong_scope","journal_unknown_policy","journal_foreign_pid"):
                            (t/"preflight-fail").unlink()
                            (run/"handover-backoff").write_text(str(int(time.time())-301)+"\n")
                            rr=subprocess.run(shell+(["-x"] if os.environ.get("VWARD_DNS_FIXTURE_TRACE")=="1" else [])+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                            assert rr.returncode==0 and "handover_completed" in rr.stdout and query(port)=="new:ordinary:unfiltered",(name,rr.stdout,rr.stderr)
                            assert not journal.exists() and not reserve.exists()
                        elif name=="journal_foreign_pid":
                            # Restore our fixture PID record to allow cleanup of
                            # the legitimate reserve, never touch foreign PID.
                            assert foreign.poll() is None
                            (run/"pid").write_text(old_pid_record)
                    if name in ("launch_failure","lost_ack","modern_lost_ack","modern_auto_off_ack_lost"):
                        assert "rolled_back" in r.stdout and (state/"handover-legacy").exists(),(name,r.stdout,r.stderr)
                    if modern_case and name not in ("modern_lost_ack","modern_auto_off_ack_lost","modern_selected_lost_ack","modern_selected_reboot","modern_selected_filter_receipt_lost"):
                        assert alive(proc.pid,old_start),name
                        if name not in ("modern_preflight_failure","modern_selected_unavailable","modern_selected_repin","modern_selected_corrupt","modern_selected_no_spare_ack"):
                            assert not (state/"handover").exists(),name
                    if name in ("modern_selected_unavailable","modern_selected_repin","modern_selected_corrupt"):
                        journal=state/"handover";reserve=state/"handover-legacy"
                        original=journal.read_bytes()
                        assert original.splitlines()[-1]==b"off "+b"a"*64
                        assert hashlib.sha256(reserve.read_bytes()).hexdigest()==modern_digest
                        assert "rolled_back" not in r.stdout and query(port)=="prior:selected:unfiltered"
                        if name=="modern_selected_corrupt":
                            journal.write_bytes(original+b"corrupt\n")
                        if name in ("modern_selected_repin","modern_selected_corrupt"):
                            next_file=t/"next-selected-candidate";shutil.copy2(new,next_file)
                            with next_file.open("ab") as f:f.write(b"next signed generation fixture")
                            next_file.replace(exe)
                            (t/"doh-unavailable").unlink()
                            (run/"handover-backoff").write_text(str(int(time.time())-301)+"\n")
                            rr=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                            if name=="modern_selected_corrupt":
                                assert rr.returncode!=0 and alive(proc.pid,old_start) and query(port)=="prior:selected:unfiltered",(rr.stdout,rr.stderr)
                            else:
                                assert rr.returncode==0 and "handover_completed" in rr.stdout and query(port)=="new:selected:unfiltered",(rr.stdout,rr.stderr)
                                assert not journal.exists()
                    if name in ("modern_selected_lost_ack","modern_selected_reboot","modern_selected_filter_receipt_lost"):
                        assert not alive(proc.pid,old_start) and (state/"handover").exists()
                        pid_record=(run/"pid").read_text();pid=int(pid_record.split()[0])
                        selected_response="new:selected:filtered" if "filter-on" in knobs else "new:selected:unfiltered"
                        assert query(port)==selected_response and "rolled_back" not in r.stdout
                        (t/"lost-final-ack").unlink()
                        if name=="modern_selected_filter_receipt_lost":
                            (run/"filter-metrics/filter-receipt").unlink()
                            rr=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                            assert rr.returncode!=0 and (run/"pid").read_text()==pid_record and query(port)==selected_response,(rr.stdout,rr.stderr)
                            os.kill(pid,signal.SIGTERM)
                            for _ in range(60):
                                if not Path(f"/proc/{pid}/exe").exists():break
                                time.sleep(.025)
                            shutil.rmtree(run);run.mkdir(mode=0o700)
                        if name=="modern_selected_reboot":
                            # New signed file while prior candidate is live but
                            # unpinned: preserve it. Power loss removes volatile
                            # process and receipt; exact journal permits resume.
                            next_file=t/"next-selected-candidate";shutil.copy2(new,next_file)
                            with next_file.open("ab") as f:f.write(b"next signed generation fixture")
                            next_file.replace(exe)
                            rr=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                            assert rr.returncode!=0 and (run/"pid").read_text()==pid_record and query(port)=="new:selected:unfiltered",(rr.stdout,rr.stderr)
                            os.kill(pid,signal.SIGTERM)
                            for _ in range(60):
                                if not Path(f"/proc/{pid}/exe").exists():break
                                time.sleep(.025)
                            shutil.rmtree(run);run.mkdir(mode=0o700)
                        rr=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert rr.returncode==0 and "handover_completed" in rr.stdout and query(port)==selected_response,(rr.stdout,rr.stderr)
                        assert not (state/"handover").exists()
                    if name in ("modern_lost_ack","modern_auto_off_ack_lost"):
                        reserve=state/"handover-legacy"
                        assert hashlib.sha256(reserve.read_bytes()).hexdigest()==modern_digest
                        assert hashlib.sha256(exe.read_bytes()).hexdigest()==new_digest
                        (t/"lost-final-ack").unlink()
                        if name=="modern_auto_off_ack_lost":
                            # A third installed generation may arrive while
                            # the modern ordinary reserve is still active.
                            next_file=t/"next-modern-candidate"
                            shutil.copy2(new,next_file)
                            with next_file.open("ab") as f:f.write(b"next signed generation fixture")
                            next_file.replace(exe)
                            assert hashlib.sha256(exe.read_bytes()).hexdigest()!=new_digest
                        (run/"handover-backoff").write_text(str(int(time.time())-301)+"\n")
                        rr=subprocess.run(shell+[str(script),"media-reconcile"],env=env,capture_output=True,text=True,timeout=85)
                        assert rr.returncode==0 and "handover_completed" in rr.stdout,(name,rr.stdout,rr.stderr)
                        assert query(port)==("new:selected:unfiltered" if auto else "new:ordinary:unfiltered")
                        assert not (state/"handover").exists() and not reserve.exists()
                    if name in ("foreign_pid","foreign_socket","foreign_preflight_binding","term_refused","preflight_failure","partial_scope","changed_owner"):
                        assert alive(proc.pid,old_start),name
                assert not (t/"mutations").exists(),name
                if name not in ("selected_wait","selected_wait_reselect_pending"):
                    assert all(p.read_bytes()==v for p,v in persisted_before.items()),"persisted policy changed"
                if foreign:assert foreign.poll() is None
                print(shell[-1],name,"PASS",flush=True)
            finally:
                for s in extra:s.close()
                if foreign:foreign.terminate();foreign.wait(timeout=3)
                if previous_preflight and previous_preflight.poll() is None:previous_preflight.terminate();previous_preflight.wait(timeout=3)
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
