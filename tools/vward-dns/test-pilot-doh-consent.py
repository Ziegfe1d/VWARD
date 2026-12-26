#!/usr/bin/env python3
"""Exercise stock pilot launch + consent functions against isolated boundary fixtures."""
import os, shutil, subprocess, tempfile
from pathlib import Path
HERE=Path(__file__).resolve().parent
SHELL=[shutil.which("busybox"),"sh"] if shutil.which("busybox") else ["sh"]
program=(HERE/"pilot.sh").read_text()
helpers=program[program.index("\nmedia_digest_3931()"):program.index("\nmedia_filter_selection()")]+program[program.index("\nmedia_doh_inventory()"):program.index("\nmedia_prove_forwarded()")]
# Test the real helper bodies, including dependencies defined below the
# extracted launch/consent block. Missing helper commands are not a rejection proof.
def function(name):
    start=program.index("\n"+name+"() {")
    end=program.index("\n}",start)+2
    return program[start:end]+"\n"
helpers+=function("media_sha")+function("media_tx_exact_ack")

with tempfile.TemporaryDirectory() as td:
    t=Path(td);run=t/"run";run.mkdir(mode=0o700);work=t/"work";work.mkdir(mode=0o700)
    owned=t/"owned";enabled=t/"enabled";owned.write_text("same\n");enabled.write_text("same\n")
    scope=t/"scope";scope.write_text("probe=one.test\none.test\n")
    (work/"pilot").write_text("expected binding\n")
    binary=t/"dns";binary.write_text('''#!/bin/sh
case "$1" in
 doh-pilot-selection) [ "$FIX_GOOD" = 1 ] || exit 1; printf '%s\\n' "$FIX_HASH" ;;
 health) printf "10 0\\n" ;;
 serve) printf '%s\\n' "$@" > "$WORK/argv" ;;
 *) exit 1;;
esac
''');binary.chmod(0o700)
    mocks='''
present(){ [ -e "$1" ] || [ -L "$1" ]; }
owned_file(){ [ -f "$1" ] && [ ! -L "$1" ] && [ -O "$1" ]; }
private_dir(){ mkdir -p "$1"; }
media_stop(){ rm -f "$MEDIA_RUN/pid"; }
media_filter_selection(){ MEDIA_FILTER_GENERATION=off; }
media_health(){ return 0; }
media_pid(){ media_current_pid; }
media_current_pid(){ [ -r "$MEDIA_RUN/pid" ] && read -r MEDIA_PID media_start_time < "$MEDIA_RUN/pid"; }
vward_pid_start_var(){ VA_PS=777; }
snapshot(){ cp "$WORK/pilot" "$1"; }
read_live_rules(){ cp "$WORK/pilot" "$WORK/live"; }
auto_routes_current(){ [ "$FIX_ROUTE" = 1 ]; }
auto_snapshot_current(){ [ "$FIX_SNAPSHOT" = 1 ]; }
auto_route_proof_fresh(){ [ "$FIX_ROUTE" = 1 ]; }
media_interface(){ MEDIA_INTERFACE=14; [ "$FIX_IFACE" = 1 ]; }
'''
    base=os.environ|{"WORK":str(work),"MEDIA_RUN":str(run),"MEDIA_SCOPE":str(scope),"RECOVERY":str(owned),"MEDIA_ENABLED":str(enabled),"BIN":str(binary),"DEVICE":"opkgtun0","PORT":"65154","PILOT_ADDRESS":"192.168.1.1","DOH_INTENTS":str(t/"intent"),"DOH_CATALOG":str(t/"catalog"),"DOH_FETCHED":str(t/"absent"),"DOH_BUNDLED":str(t/"inventory"),"FIX_HASH":"a"*64,"FIX_GOOD":"1","FIX_ROUTE":"1","FIX_SNAPSHOT":"1","FIX_IFACE":"1","MEDIA_SCOPE_SHA":"b"*64}
    def call(command,**extra):
        x=subprocess.run(SHELL+["-c",mocks+helpers+"\n"+command],env=base|extra,capture_output=True,text=True,timeout=10)
        assert x.returncode==0 and "not found" not in x.stderr,x
    call("media_listener",VWARD_DNS_AUTO_ROLE="1")
    args=(work/"argv").read_text().splitlines();assert args[args.index("-service-approval-dir")+1]==str(run),args
    for flag,path in (("-service-intents",t/"intent"),("-service-catalog",t/"catalog"),("-service-inventory",t/"inventory")):
        assert args[args.index(flag)+1]==str(path),args
    pid=(run/"pid").read_text().strip();assert (run/"doh-capable").read_text().startswith(pid+" ")
    (run/"interface").write_text("14 "+pid+" 0 opkgtun0\n")
    for change in ({"FIX_GOOD":"0"},{"FIX_ROUTE":"0"},{"FIX_SNAPSHOT":"0"},{"VWARD_DNS_AUTO_ROLE":"0"}):
        (run/"doh-approved").unlink(missing_ok=True);call("media_doh_reconcile",**({"VWARD_DNS_AUTO_ROLE":"1"}|change));assert not (run/"doh-approved").exists(),change
    call("media_doh_reconcile",VWARD_DNS_AUTO_ROLE="1");receipt=(run/"doh-approved").read_text().split();assert receipt[:2]==pid.split() and receipt[-1]=="a"*64
    vpn=(run/"doh-vpn-approved").read_text().split();assert vpn[:2]==pid.split() and vpn[3:]==["a"*64,"opkgtun0","14","b"*64]
    call("media_doh_reconcile",VWARD_DNS_AUTO_ROLE="1",FIX_IFACE="0");assert not (run/"doh-vpn-approved").exists()
    call("media_doh_reconcile",VWARD_DNS_AUTO_ROLE="1",FIX_GOOD="0");assert not (run/"doh-approved").exists()
    call('rm -f "$MEDIA_RUN/pid";media_listener',VWARD_DNS_AUTO_ROLE="0");args=(work/"argv").read_text().splitlines();assert "-service-approval-dir" not in args
    # The compatibility selection is based on the actual archived binary,
    # whose CLI explicitly lacks the new options. No network is used.
    old=HERE.parents[1]/"updates/dev/v2/files/d969faa89062bb00048b77b512e4355fb2a5dbef6c1f7547fe20ae83a367666b"
    call('! media_exact_3931_binary "$BIN"')
    if old.is_file():
        call('media_exact_3931_binary "$OLD_BINARY"',OLD_BINARY=str(old))
        if os.uname().machine=="x86_64":
            helptext=subprocess.run([str(old),"serve","-help"],capture_output=True,text=True,timeout=5).stderr
            healthtext=subprocess.run([str(old),"health","-help"],capture_output=True,text=True,timeout=5).stderr
            assert "-scope" in helptext and "-service-intents" not in helptext and "-filter-store" not in helptext and "-forwarding" not in healthtext
    # Launch boundary fixture for exact-old selection: no new args, no
    # capability lease, and no silently downgraded prior DoH hold.
    call('rm -f "$MEDIA_RUN/pid"; media_exact_3931_binary(){ return 0; }; media_listener',VWARD_DNS_AUTO_ROLE="1")
    args=(work/"argv").read_text().splitlines()
    assert "-scope" in args and "-service-intents" not in args and "-filter-store" not in args and not (run/"doh-capable").exists()
    (run/"doh-hold").write_text("hold\n")
    call('rm -f "$MEDIA_RUN/pid"; media_exact_3931_binary(){ return 0; }; ! media_listener',VWARD_DNS_AUTO_ROLE="1")
    (run/"doh-hold").unlink()
    # Persisted DoH intent survives the router reboot; ordinary fallback must
    # not accidentally replace a selected mode after /tmp leases are lost.
    (t/"intent").write_text("VWARD_DOH_INTENT_V1\t1\nservice\ts1\twait\n")
    call('media_exact_3931_binary(){ return 0; }; ! media_listener',VWARD_DNS_AUTO_ROLE="1")
    (t/"intent").write_text("VWARD_DOH_INTENT_V1\t2\n")
    store=t/"store";store.mkdir()
    (store/"SCOPED-INTENT").write_text("VWFI1 "+"a"*64+" on "+"b"*64+"\n")
    call('media_exact_3931_binary(){ return 0; }; ! media_listener',VWARD_DNS_AUTO_ROLE="1",FILTER_STORE=str(store))
    (store/"SCOPED-INTENT").write_text("VWFI1 "+"a"*64+" off none\n")
    call('media_exact_3931_binary(){ return 0; }; media_listener',VWARD_DNS_AUTO_ROLE="1",FILTER_STORE=str(store))

print("DNS_DOH_SUPERVISOR=PASS")
