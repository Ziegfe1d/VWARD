#!/usr/bin/env python3
"""Privileged DISPOSABLE Linux namespace experiment. Never run on a router.

Run with VWARD_TPROXY_PARENT_NS="$(readlink /proc/self/ns/net)" unshare --net
python3 test-stock-tproxy-namespace.py (root; iproute2, iptables/ip6tables,
ipset and kernel targets required). Gate failure exits nonzero; no assumptions
from a loaded module, no production firewall writer.
"""
import json
import os
import select
import socket
import struct
import subprocess
import sys
import threading
import time

FAMILIES = {
    "4": (socket.AF_INET, "192.168.249.1", "192.168.249.2", 24, "iptables"),
    "6": (socket.AF_INET6, "fd42:249::1", "fd42:249::2", 64, "ip6tables"),
}
MARK = 0x40000000
TABLE = "245"
PRIO = "10450"
PORT = 65156
CONTROL = 5354
LEASE = 12

def namespace(pid="self"):
    return os.readlink(f"/proc/{pid}/ns/net")

def command(args, check=True):
    p = subprocess.run(args, text=True, capture_output=True, timeout=5)
    if check and p.returncode:
        raise RuntimeError(f"{' '.join(args)}: {p.stderr.strip()} rc={p.returncode}")
    return p

def run(*a):
    return command(list(a)).stdout

def ns_socket(family, ty):
    s = socket.socket(family, ty)
    if family == socket.AF_INET6:
        s.setsockopt(socket.IPPROTO_IPV6, socket.IPV6_V6ONLY, 1)
    return s

def transparent(s, family):
    # Linux UAPI constants, not inferred capability.
    s.setsockopt(socket.IPPROTO_IP if family == socket.AF_INET else socket.IPPROTO_IPV6,
                 19 if family == socket.AF_INET else 75, 1)

def dns_query():
    qid = os.urandom(2)
    return qid + b"\x01\x00\x00\x01\x00\x00\x00\x00\x00\x00\x01x\x04test\x00\x00\x10\x00\x01"

def answer(q, label):
    b = label.encode()
    return q[:2] + b"\x81\x80\x00\x01\x00\x01\x00\x00\x00\x00" + q[12:] + b"\xc0\x0c\x00\x10\x00\x01\x00\x00\x00\x00" + struct.pack("!H", len(b)+1) + bytes([len(b)])+b

def verify(q, ans):
    if ans[:2] != q[:2] or ans[2:4] != b"\x81\x80" or ans[6:8] != b"\x00\x01":
        raise RuntimeError("DNS response mismatch")
    for marker in ("native", "ingress", "control"):
        if ans.endswith(bytes([len(marker)]) + marker.encode()):
            return marker
    raise RuntimeError("unknown label")

def recv_exact(c, n):
    b = b""
    while len(b) < n:
        x = c.recv(n-len(b))
        if not x:
            raise OSError("connection closed")
        b += x
    return b

def client():
    if namespace() != os.environ["VWARD_TPROXY_CLIENT_NS"] or namespace() == os.environ["VWARD_TPROXY_PARENT_NS"]:
        raise RuntimeError("wrong client namespace")
    sockets = {}
    for line in sys.stdin:
        x = json.loads(line); key = (x["family"], x["kind"], x["name"])
        family, router, peer, _, _ = FAMILIES[x["family"]]
        result = {}
        try:
            s = sockets.get(key)
            if s is None:
                s = ns_socket(family, socket.SOCK_DGRAM if x["kind"] == "udp" else socket.SOCK_STREAM)
                s.settimeout(1)
                s.bind((peer,0))
                sockets[key] = s
                if x["kind"] == "tcp":
                    s.connect((router,x["port"]))
            q = dns_query()
            if x["kind"] == "udp":
                s.sendto(q, (router,x["port"]))
                a, src = s.recvfrom(4096)
            else:
                s.sendall(struct.pack("!H",len(q))+q)
                a = recv_exact(s, struct.unpack("!H",recv_exact(s,2))[0]); src = s.getpeername()
            result = {"label":verify(q,a),"source_ip":src[0],"source_port":src[1]}
        except (OSError, RuntimeError) as err:
            result = {"error":str(err)}
        if not x.get("keep", False):
            s = sockets.pop(key,None)
            if s:s.close()
        print(json.dumps(result),flush=True)

events = []
events_lock = threading.Lock()
servers = []
accepted = []
stop = threading.Event()

def record(**v):
    with events_lock: events.append(v)

def orig_destination(anc, family):
    level = socket.IPPROTO_IP if family == socket.AF_INET else socket.IPPROTO_IPV6
    kind = 20 if family == socket.AF_INET else 74
    for lev, typ, val in anc:
        if lev == level and typ == kind and len(val) >= (8 if family == socket.AF_INET else 24):
            if struct.unpack_from("H",val)[0] != family:
                return None
            return socket.inet_ntop(family,val[4:8] if family == socket.AF_INET else val[8:24]), struct.unpack_from("!H",val,2)[0]
    return None

def udp_server(s, family, label, fk):
    while not stop.is_set():
        try:
            q,anc,_,src=s.recvmsg(4096,128)
        except socket.timeout: continue
        except OSError: return
        orig = orig_destination(anc,family) if label=="ingress" else None
        record(family=fk, proto="udp", label=label, original=orig)
        if label == "ingress" and orig and orig[1] == 53:
            # Positive UDP proof needs a reply with the original address AND
            # original port while the native wildcard socket still owns :53.
            # Use an independently opened transparent reply socket; don't
            # change/rebind/stop the native listener to make the experiment pass.
            reply=ns_socket(family,socket.SOCK_DGRAM)
            try:
                transparent(reply,family)
                reply.bind(orig)
                reply.sendto(answer(q,label),src)
                record(family=fk,proto="udp",reply_mode="original",port=reply.getsockname()[1])
                continue
            except OSError as err:
                record(family=fk,proto="udp",reply_mode="original_failed",errno=err.errno)
            finally: reply.close()
        try:s.sendto(answer(q,label),src)
        except OSError as err:record(family=fk,proto="udp",reply_error=str(err))

def tcp_peer(c,label,fk):
    c.settimeout(20)
    record(family=fk,proto="tcp",label=label,local=c.getsockname()[:2],peer=c.getpeername()[:2])
    try:
        while not stop.is_set():
            q=recv_exact(c,struct.unpack("!H",recv_exact(c,2))[0])
            a=answer(q,label);c.sendall(struct.pack("!H",len(a))+a)
    except OSError:pass
    finally:c.close()

def tcp_server(s,label,fk):
    while not stop.is_set():
        try:c,_=s.accept()
        except socket.timeout:continue
        except OSError:return
        accepted.append(c)
        threading.Thread(target=tcp_peer,args=(c,label,fk),daemon=True).start()

def start_server(fk,label,port):
    family,router,_,_,_=FAMILIES[fk]
    addr = router if label=="ingress" else ("0.0.0.0" if fk=="4" else "::")
    for ty in (socket.SOCK_DGRAM,socket.SOCK_STREAM):
        s=ns_socket(family,ty);s.settimeout(.2)
        if label=="ingress":
            transparent(s,family)
            if ty==socket.SOCK_DGRAM:
                s.setsockopt(socket.IPPROTO_IP if fk=="4" else socket.IPPROTO_IPV6,20 if fk=="4" else 74,1)
        s.bind((addr,port))
        servers.append((label,s))
        if ty==socket.SOCK_STREAM:
            s.listen(16)
            threading.Thread(target=tcp_server,args=(s,label,fk),daemon=True).start()
        else:threading.Thread(target=udp_server,args=(s,family,label,fk),daemon=True).start()

def mark_table_free(fk):
    # Only the disposable lab reserves this bit/table. No guessed allocation
    # or global route dump. Reject any preexisting overlapping mark, table or
    # exact priority. Demonstrate rejection before installing the test rule.
    for row in run("ip","-"+fk,"rule","show").splitlines():
        words=row.split()
        if words and words[0].rstrip(":")==PRIO:return False
        for word in ("lookup","table"):
            if word in words and words[words.index(word)+1]==TABLE:return False
        if "fwmark" in words:
            val=words[words.index("fwmark")+1]
            mask=int(val.split("/",1)[1],0) if "/" in val else 0xffffffff
            if mask&MARK:return False
    r=command(["ip","-"+fk,"route","show","table",TABLE],check=False)
    return not r.stdout.strip() and (r.returncode==0 or "FIB table does not exist" in r.stderr)

def rules(fk):
    _, router,_,_,ipt=FAMILIES[fk]
    mark=f"0x{MARK:x}/0x{MARK:x}"
    assert mark_table_free(fk),"lab mark/table not vacant"
    run("ip","-"+fk,"rule","add","pref",PRIO,"fwmark",mark,"lookup",TABLE)
    assert not mark_table_free(fk),"collision was not rejected"
    run("ip","-"+fk,"rule","del","pref",PRIO,"fwmark",mark,"lookup",TABLE)
    assert mark_table_free(fk),"conflicting rule removal not observed"
    run("ip","-"+fk,"rule","add","pref",PRIO,"fwmark",mark,"lookup",TABLE)
    run("ip","-"+fk,"route","add","local","0.0.0.0/0" if fk=="4" else "::/0","dev","lo","table",TABLE)
    setname="vward_lab"+fk
    run("ipset","create",setname,"hash:ip","family","inet" if fk=="4" else "inet6","timeout",str(LEASE))
    for proto in ("udp","tcp"):
        run(ipt,"-t","mangle","-A","PREROUTING","-i","vwardlab","-d",router,"-p",proto,"--dport","53","-m","set","--match-set",setname,"dst","-j","TPROXY","--on-ip",router,"--on-port",str(PORT),"--tproxy-mark",mark)
    if "REDIRECT" in run(ipt,"-t","nat","-S") or "DNAT" in run(ipt,"-t","nat","-S"):
        raise RuntimeError("NAT path unexpectedly present")

def laboratory():
    parent=os.getenv("VWARD_TPROXY_PARENT_NS","")
    here=namespace()
    if os.geteuid()!=0 or not parent or parent==here:
        raise RuntimeError("must be isolated privileged net namespace")
    if len(run("ip","-o","link","show").splitlines())!=1 or " lo:" not in run("ip","-o","link","show"):
        raise RuntimeError("namespace not empty")
    peer=subprocess.Popen(["unshare","--net","sleep","120"],stdout=subprocess.DEVNULL,stderr=subprocess.PIPE,text=True)
    child=None
    results={}
    failures=[]
    try:
        for i in range(100):
            try:peer_ns=namespace(str(peer.pid))
            except OSError:peer_ns=""
            if peer_ns and peer_ns not in (parent,here):break
            time.sleep(.02)
        else:raise RuntimeError("client namespace unavailable")
        run("ip","link","set","lo","up")
        run("ip","link","add","vwardlab","type","veth","peer","name","vwardpeer")
        run("ip","link","set","vwardpeer","netns",str(peer.pid))
        run("ip","link","set","vwardlab","up")
        def pc(*a):return run("nsenter","-t",str(peer.pid),"-n",*a)
        pc("ip","link","set","lo","up");pc("ip","link","set","vwardpeer","up")
        for fk,(_,router,src,bits,_) in FAMILIES.items():
            tail=["nodad"] if fk=="6" else []
            run("ip","-"+fk,"addr","add",f"{router}/{bits}","dev","vwardlab",*tail)
            pc("ip","-"+fk,"addr","add",f"{src}/{bits}","dev","vwardpeer",*tail)
            for label,port in (("native",53),("control",CONTROL),("ingress",PORT)):
                start_server(fk,label,port)
            rules(fk)
        env=dict(os.environ,VWARD_TPROXY_CLIENT_NS=peer_ns)
        child=subprocess.Popen(["nsenter","-t",str(peer.pid),"-n",sys.executable,__file__,"--client"],stdin=subprocess.PIPE,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,bufsize=1,env=env)
        def ask(phase,fk,kind,name,port,expect,keep=False):
            child.stdin.write(json.dumps(dict(family=fk,kind=kind,name=name,port=port,keep=keep))+"\n");child.stdin.flush()
            if not select.select([child.stdout],[],[],3)[0]:raise RuntimeError("client report timeout")
            result=json.loads(child.stdout.readline())
            key=f"{phase}/{fk}/{kind}/{name}";results[key]=result
            if result.get("label")!=expect or result.get("source_port")!=port or result.get("source_ip")!=FAMILIES[fk][1]:failures.append(key)
        for fk in FAMILIES:
            ask("inactive",fk,"udp","reuse",53,"native",True)
            ask("inactive",fk,"tcp","native-old",53,"native",True)
            for kind in ("udp","tcp"):ask("inactive",fk,kind,"control",CONTROL,"control")
        for fk,(_,router,_,_,_) in FAMILIES.items():
            run("ipset","add","vward_lab"+fk,router,"timeout",str(LEASE))
        for fk in FAMILIES:
            ask("active",fk,"udp","reuse",53,"ingress",True)
            ask("active",fk,"tcp","ingress-old",53,"ingress",True)
            ask("active",fk,"tcp","native-old",53,"native",True)
            for kind in ("udp","tcp"):ask("active",fk,kind,"control",CONTROL,"control")
        deadline=time.monotonic()+LEASE+5
        while any(command(["ipset","test","vward_lab"+fk,FAMILIES[fk][1]],check=False).returncode==0 for fk in FAMILIES):
            if time.monotonic()>deadline:raise RuntimeError("kernel lease did not expire")
            time.sleep(.25)
        for fk in FAMILIES:
            # Command failure is not expiry. Independently read the existing
            # named set and require its complete empty member list.
            listing=run("ipset","list","vward_lab"+fk)
            before,sep,members=listing.partition("Members:\n")
            if not sep or "Name: vward_lab"+fk+"\n" not in before or "Type: hash:ip\n" not in before or members.strip():
                raise RuntimeError("expired set readback not empty/complete")
            ask("expired",fk,"udp","reuse",53,"native")
            # Existing transparent TCP flow may still hold original tuple.
            # A native answer OR connection closure is needed; a continuing
            # ingress answer is not independent per-packet lease recovery.
            ask("expired",fk,"tcp","ingress-old",53,"native")
            key=f"expired/{fk}/tcp/ingress-old"
            if "error" in results[key] and key in failures:failures.remove(key)
            ask("expired",fk,"tcp","fresh",53,"native")
            for kind in ("udp","tcp"):ask("expired",fk,kind,"control",CONTROL,"control")
        # Simulate lost VWARD sockets. Native wildcard sockets must still answer.
        for label,s in servers:
            if label=="ingress":s.close()
        for fk in FAMILIES:
            for kind in ("udp","tcp"):ask("ingress-lost",fk,kind,"fresh",53,"native")
        with events_lock:event_copy=list(events)
        for fk in FAMILIES:
            if not any(x.get("label")=="ingress" and x.get("proto")=="udp" and x.get("family")==fk and x.get("original")== (FAMILIES[fk][1],53) for x in event_copy):failures.append(f"{fk}:original_udp_destination_unverified")
            if not any(x.get("label")=="ingress" and x.get("proto")=="tcp" and x.get("family")==fk and x.get("local")== (FAMILIES[fk][1],53) for x in event_copy):failures.append(f"{fk}:original_tcp_destination_unverified")
        print(json.dumps(dict(state="pass" if not failures else "hold",failures=failures,results=results,events=event_copy,firmware_contract=False,production_write=False),indent=2))
        return 0 if not failures else 1
    finally:
        stop.set()
        if child:child.kill();child.wait(timeout=5)
        for _,s in servers:s.close()
        for s in accepted:s.close()
        peer.kill();peer.wait(timeout=5)

if __name__=="__main__":
    if len(sys.argv)==2 and sys.argv[1]=="--client":client()
    else:
        try:sys.exit(laboratory())
        except Exception as exc:
            print(json.dumps(dict(state="hold",reason=str(exc),firmware_contract=False,production_write=False)))
            sys.exit(75)
