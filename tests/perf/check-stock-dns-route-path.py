#!/usr/bin/env python3
"""Independent one-way stock DNS acceptance, privileged isolated Linux lab.
The stock relay and FQDN learner below are explicit fault-injectable models,
NOT ndnproxy. DNS sockets and client TCP/UDP egress through Linux FIB are real.
No product/native router write or external traffic.
Build: (cd tools/vward-dns && go test -c -o /tmp/vward-stock.test)
Run:   sudo python3 tests/perf/check-stock-dns-route-path.py /tmp/vward-stock.test
"""
import importlib.util
import ipaddress
import json
import os
import select
import socket
import struct
import subprocess
import sys
import tempfile
import time
from contextlib import ExitStack
from pathlib import Path

SCRIPT=Path(__file__).resolve()
spec=importlib.util.spec_from_file_location("viva_network_lab",SCRIPT.with_name("check-viva-network-path.py"))
labmod=importlib.util.module_from_spec(spec);spec.loader.exec_module(labmod)
PORT=19435
LAN4="192.168.90.1"; CLIENT4="192.168.90.2"; LAN6="fd00:1::1"; CLIENT6="fd00:1::2"
NAMES=["catalog.vpn.example","media.vpn.example","plain.direct.example","truncate.vpn.example","expiry.vpn.example"]
WAN="198.18.0.2"; VPN="198.18.1.2"
DEV={"wan":"wan0","vpn":"opkgtun7"}
VIA={"wan":(WAN,"fd00:2::2"),"vpn":(VPN,"fd00:3::2")}
def load(path): return json.loads(path.read_text())
def store(path,value):
    temp=path.with_suffix(".tmp")
    temp.write_text(json.dumps(value));temp.replace(path)
def log(state,key,**data):
    with (state/(key+".jsonl")).open("a") as f: f.write(json.dumps(data)+"\n")
def readlog(state,key):
    p=state/(key+".jsonl")
    return [json.loads(v) for v in p.read_text().splitlines()] if p.exists() else []
def dns_name(name): return labmod.dns_name(name)
def read_name(packet,pos): return labmod.read_name(packet,pos)
def query_info(packet):
    assert len(packet)>=12 and struct.unpack_from("!H",packet,4)[0]==1
    name,pos=read_name(packet,12)
    return name,struct.unpack_from("!H",packet,pos)[0],pos+4
def response(packet,code=0,records=(),truncated=False):
    _,_,end=query_info(packet)
    flags=0x8180|code|(0x200 if truncated else 0)
    out=packet[:2]+struct.pack("!5H",flags,1,len(records),0,0)+packet[12:end]
    for owner,rtype,value,ttl in records:
        raw=dns_name(value) if rtype==5 else ipaddress.ip_address(value).packed
        out+=dns_name(owner)+struct.pack("!HHIH",rtype,1,ttl,len(raw))+raw
    return out
def parse_reply(query,packet):
    name,qt,_=query_info(query)
    ident,flags,questions,answers,_,_=struct.unpack_from("!6H",packet)
    assert ident==struct.unpack_from("!H",query)[0] and flags&0x8000 and questions==1
    n,t,pos=query_info(packet);assert (n,t)==(name,qt)
    records=[]
    for _ in range(answers):
        owner,pos=read_name(packet,pos)
        typ,cls,ttl,length=struct.unpack_from("!HHIH",packet,pos);pos+=10
        assert cls==1
        val=packet[pos:pos+length]
        if typ==5: val,_=read_name(packet,pos)
        elif typ in (1,28): val=str(ipaddress.ip_address(val))
        records.append((owner,typ,val,ttl));pos+=length
    return flags&15,records
def query(name,qt):
    return struct.pack("!6H",34567,0x0100,1,0,0,0)+dns_name(name)+struct.pack("!2H",qt,1)
def read_exact(sock,size):
    data=b""
    while len(data)<size:
        b=sock.recv(size-len(data))
        if not b: raise EOFError("short DNS TCP frame")
        data+=b
    return data
def exchange(packet,endpoint,proto,source=None,timeout=4):
    family=socket.AF_INET6 if ":" in endpoint[0] else socket.AF_INET
    with socket.socket(family,socket.SOCK_DGRAM if proto=="udp" else socket.SOCK_STREAM) as s:
        s.settimeout(timeout)
        # Ordinary sender: no SO_BINDTODEVICE. The guarded LAN candidate must
        # distinguish kernel ingress itself, not ask the stock-like client to cooperate.
        if source: s.bind((source,0))
        s.connect(endpoint)
        if proto=="udp": s.send(packet);return s.recv(65535)
        s.sendall(struct.pack("!H",len(packet))+packet)
        return read_exact(s,struct.unpack("!H",read_exact(s,2))[0])
def answer_ip(role,name,qt,rotation=0):
    # Same name intentionally different IP by upstream and CDN generation.
    n=10+NAMES.index(name)+(40 if role=="vpn" else 0)+rotation*100
    return "198.51.100."+str(n) if qt==1 else f"2001:db8:40::{n:x}"
def records(role,name,qt,rotation):
    alias=f"edge-{role}-{rotation}.example"
    ttl=37 if role=="wan" else 89
    if name=="expiry.vpn.example": ttl=13; cname_ttl=10
    else: cname_ttl=ttl-10
    return [(name,5,alias,cname_ttl),(alias,qt,answer_ip(role,name,qt,rotation),ttl)]
def protected(name,zones):
    return any(name==z or name.endswith("."+z) for z in zones)
def native_guard(state,role):
    # An actor cannot alter or bind host router sockets accidentally.
    ns=os.readlink("/proc/self/ns/net")
    expected=load(state/"namespaces.json")
    assert ns==expected[role] and ns!=expected["parent"],(role,ns,expected)
class StockLabNetwork(labmod.Network):
    """Reuse the established lab, but prove namespace separation BEFORE writes."""
    def __init__(self,cleanup):
        self.cleanup=cleanup
        self.nodes={}
        self.identities={}
        self.processes={}
        self.parent=os.readlink("/proc/self/ns/net")
        for node in ("router","client","vpn","wan"):
            child=self.start(["unshare","-n","sh","-c","echo ready; exec sleep 300"],node)
            ns=os.readlink(f"/proc/{child.pid}/ns/net")
            assert ns!=self.parent and ns not in self.identities.values(),(node,ns)
            self.nodes[node]=child.pid
            self.identities[node]=ns
            self.processes[node]=child
            # First command is guarded by prefix below.
            self.run(node,"ip","link","set","lo","up")
    def prefix(self,node):
        pid=self.nodes[node]
        actual=os.readlink(f"/proc/{pid}/ns/net")
        assert self.processes[node].poll() is None and actual==self.identities[node] and actual!=self.parent,(node,pid,actual)
        return ["nsenter","-t",str(pid),"-n","--"]
    def link(self,node,*args):
        # The veth creation addresses a peer PID in addition to the nsenter
        # target; independently check that peer also stays in its own netns.
        self.prefix(node)
        return super().link(node,*args)

class Learner:
    """Explicit model, not an assertion about Keenetic asynchronous mirroring."""
    def __init__(self,state):
        self.state=state;self.owned={};self.rules=set();native_guard(state,"router")
    def ip(self,*args,allow_fail=False):
        r=subprocess.run(["ip",*args],capture_output=True,text=True,timeout=4)
        if r.returncode and not allow_fail: raise RuntimeError((args,r.stderr))
    def learn(self,name,qt,rr,policy):
        path="vpn" if protected(name,policy["zones"]) else "wan"
        mode=policy["mode"]
        if mode=="omit": return
        chosen=next(x for x in rr if x[1]==qt)
        address=chosen[2]
        if mode=="wrong_address":
            address=answer_ip("wan" if path=="vpn" else "vpn",name,qt,policy["rotation"])
        if mode=="wrong_exit": path="wan" if path=="vpn" else "vpn"
        lifetime=min(chosen[3],*(x[3] for x in rr if x[1]==5))
        family="-4" if qt==1 else "-6"
        table="135" if policy.get("exclusive") and path=="vpn" else "main"
        if table=="135" and (family,address) not in self.rules:
            # Test's modeled Exclusive makes stale protected answers block.
            self.ip(family,"rule","add","priority","110","to",address,"table","135")
            self.rules.add((family,address))
        self.ip(family,"route","replace",address,"via",VIA[path][qt==28],"dev",DEV[path],"table",table)
        self.owned[(family,address,table)]=time.monotonic()+lifetime
        log(self.state,"mirror",name=name,address=address,path=path,ttl=lifetime,mode=mode,table=table)
    def expire(self):
        for (family,address,table),expiry in list(self.owned.items()):
            if time.monotonic()>=expiry:
                self.ip(family,"route","del",address,"table",table,allow_fail=True)
                self.owned.pop((family,address,table))
                log(self.state,"expire",address=address,table=table)
    def reset(self):
        for family,address,table in self.owned:
            self.ip(family,"route","del",address,"table",table,allow_fail=True)
        for family,address in self.rules:
            self.ip(family,"rule","del","priority","110","to",address,"table","135",allow_fail=True)
        self.owned.clear();self.rules.clear()
def dns_actor(role,state):
    native_guard(state,role)
    listener_ips=[LAN4,LAN6] if role=="router" else [WAN if role=="wan" else VPN]
    learner=Learner(state) if role=="router" else None
    with ExitStack() as cleanup:
        sockets=[]
        for addr in listener_ips:
            for proto in ("udp","tcp"):
                s=cleanup.enter_context(socket.socket(socket.AF_INET6 if ":" in addr else socket.AF_INET,socket.SOCK_DGRAM if proto=="udp" else socket.SOCK_STREAM))
                if ":" in addr: s.setsockopt(socket.IPPROTO_IPV6,socket.IPV6_V6ONLY,1)
                s.setsockopt(socket.SOL_SOCKET,socket.SO_REUSEADDR,1);s.bind((addr,53))
                if proto=="tcp": s.listen()
                sockets.append(s)
        print("ready",flush=True)
        while True:
            if learner:
                learner.expire()
                reset=state/"reset"
                if reset.exists():learner.reset();reset.unlink()
            ready,_,_=select.select(sockets,[],[],.1)
            for s in ready:
                proto="udp" if s.type==socket.SOCK_DGRAM else "tcp"
                with ExitStack() as request:
                    try:
                        if proto=="udp": packet,peer=s.recvfrom(65535); conn=None
                        else:
                            conn,peer=s.accept(); request.enter_context(conn);conn.settimeout(4)
                            packet=read_exact(conn,struct.unpack("!H",read_exact(conn,2))[0])
                        name,qt,_=query_info(packet);policy=load(state/"policy.json")
                        if role!="router":
                            log(state,role,name=name,qt=qt,proto=proto)
                            if role=="vpn" and policy.get("vpn_fault"):
                                reply=response(packet,2)
                            elif name in NAMES and qt in (1,28):
                                # A truncated UDP answer has no usable A/AAAA.
                                # Only receiving the actual TCP reply can pass.
                                truncated=name.startswith("truncate.") and proto=="udp"
                                reply=response(packet,records=[] if truncated else records(role,name,qt,policy["rotation"]),truncated=truncated)
                            else: reply=response(packet,3)
                        elif name=="printer.home.arpa":
                            reply=response(packet,records=[(name,1,"192.168.90.77",30)])
                            log(state,"local",name=name)
                        else:
                            front_addr=policy.get("front_addr","127.0.0.1")
                            try:
                                reply=exchange(packet,(front_addr,65155),proto,LAN4 if front_addr==LAN4 else None)
                            except (OSError, EOFError) as err:
                                log(state,"relay-errors",name=name,qt=qt,proto=proto,front=front_addr,error=type(err).__name__,detail=str(err))
                                reply=response(packet,2)
                            code,rr=parse_reply(packet,reply)
                            log(state,"relays",name=name,qt=qt,proto=proto,peer=peer[0],front=front_addr,rcode=code)
                            if not code and name in NAMES and any(x[1]==qt for x in rr):learner.learn(name,qt,rr,policy)
                        if conn:conn.sendall(struct.pack("!H",len(reply))+reply)
                        else:s.sendto(reply,peer)
                    except (TimeoutError,EOFError,ConnectionError):continue
def data_actor(role,state,proto):
    native_guard(state,role)
    with ExitStack() as cleanup:
        if proto=="tcp":
            s=cleanup.enter_context(socket.socket(socket.AF_INET6,socket.SOCK_STREAM));s.setsockopt(socket.IPPROTO_IPV6,socket.IPV6_V6ONLY,0);s.bind(("::",PORT));s.listen()
            print("ready",flush=True)
            while True:
                conn,_=s.accept()
                with conn:conn.sendall(role.encode())
        else:
            ss=[]
            for upstream in ("wan","vpn"):
                for name in NAMES:
                    for rotation in (0,1):
                        for qt in (1,28):
                            addr=answer_ip(upstream,name,qt,rotation)
                            s=cleanup.enter_context(socket.socket(socket.AF_INET if qt==1 else socket.AF_INET6,socket.SOCK_DGRAM))
                            if qt==28:s.setsockopt(socket.IPPROTO_IPV6,socket.IPV6_V6ONLY,1)
                            s.bind((addr,PORT));ss.append(s)
            print("ready",flush=True)
            while True:
                rs,_,_=select.select(ss,[],[])
                for s in rs:
                    packet,peer=s.recvfrom(128)
                    if packet==b"path":s.sendto(role.encode(),peer)
def external_lan_probe(state,proto):
    # Genuine client veth ingress must not reach the candidate DNS handler.
    native_guard(state,"client")
    try:
        r=exchange(query("catalog.vpn.example",1),(LAN4,65155),proto,CLIENT4,timeout=1)
    except (TimeoutError,ConnectionRefusedError,ConnectionResetError) as err:
        print(json.dumps({"proto":proto,"negative":type(err).__name__}));return
    raise AssertionError(("external LAN DNS unexpectedly reached candidate",proto,r.hex()))

def checksum_ipv4(data):
    if len(data)%2:data+=b"\0"
    val=sum(struct.unpack("!%dH"%(len(data)//2),data))
    while val>>16:val=(val&65535)+(val>>16)
    return ~val&65535

def spoof_baseline_actor(state):
    # No product handler, no IP routing/DNS upstream. Prove the same synthetic
    # spoof really reaches a LAN-bound unguarded socket before testing rejection.
    native_guard(state,"router")
    with socket.socket(socket.AF_INET,socket.SOCK_DGRAM) as s:
        s.setsockopt(socket.SOL_SOCKET,socket.SO_BINDTODEVICE,b"lan0\0")
        s.bind((LAN4,65156))
        s.settimeout(4)
        print("ready",flush=True)
        for _ in range(2):
            packet,peer=s.recvfrom(1024)
            assert packet==query("catalog.vpn.example",1),packet.hex()
            log(state,"spoof-baseline",source=peer[0],source_port=peer[1],query_id=34567,name="catalog.vpn.example")

def spoof_lan_dns(state,router_mac,client_mac,source,port):
    # Test-only forged IPv4/UDP DNS inside the verified disposable client veth.
    # No reply expected. Hard-coded allowed addresses/ports and DNS question.
    native_guard(state,"client")
    assert source in (LAN4,"127.0.0.1") and port in (65155,65156)
    payload=query("catalog.vpn.example",1)
    udp=struct.pack("!HHHH",34567,port,8+len(payload),0)+payload
    header=struct.pack("!BBHHHBBH4s4s",0x45,0,20+len(udp),1234,0,64,17,0,socket.inet_aton(source),socket.inet_aton(LAN4))
    header=header[:10]+struct.pack("!H",checksum_ipv4(header))+header[12:]
    dstmac=bytes.fromhex(router_mac.replace(":",""));srcmac=bytes.fromhex(client_mac.replace(":",""))
    assert len(dstmac)==len(srcmac)==6
    frame=dstmac+srcmac+b"\x08\x00"+header+udp
    with socket.socket(socket.AF_PACKET,socket.SOCK_RAW) as s:
        s.bind(("eth0",0))
        assert s.send(frame)==len(frame)

def client_query(name,qt,proto,ingress):
    packet=query(name,qt);r=exchange(packet,((LAN4 if ingress=="4" else LAN6),53),proto)
    code,rr=parse_reply(packet,r)
    assert not (struct.unpack_from("!H",r,2)[0]&0x0200),"client received truncated DNS reply"
    print(json.dumps({"rcode":code,"records":rr}))

def expected_upstream_wires(name,qt,policy):
    """Existing product tunnel upstream always starts UDP independent of client transport."""
    if name not in NAMES:return {"wan":[],"vpn":[]}
    exit="vpn" if protected(name,policy["zones"]) else "wan"
    transports=["udp"]
    if exit=="vpn" and policy.get("vpn_fault"):transports.append("udp") # documented SERVFAIL retry
    elif name.startswith("truncate."):transports.append("tcp")
    wires={"wan":[],"vpn":[]}
    wires[exit]=[{"name":name,"qt":qt,"proto":p} for p in transports]
    return wires
def test(helper):
    if os.geteuid()!=0 or os.getenv("VWARD_NETWORK_LAB_USE_CURRENT_NS"):
        raise RuntimeError("requires root and fresh disposable network namespaces; no current namespace mode")
    parent=os.readlink("/proc/self/ns/net")
    with ExitStack() as cleanup:
        state=Path(cleanup.enter_context(tempfile.TemporaryDirectory(prefix="vward-stock-netlab-")))
        lab=StockLabNetwork(cleanup)
        ns={node:os.readlink(f"/proc/{pid}/ns/net") for node,pid in lab.nodes.items()}
        assert len(set(ns.values()))==4 and parent not in ns.values()
        store(state/"namespaces.json",dict(ns,parent=parent))
        lab.link("client","lan0",LAN4,CLIENT4,1)
        lab.link("wan","wan0","198.18.0.1",WAN,2);lab.link("vpn","opkgtun7","198.18.1.1",VPN,3)
        for k in ("net.ipv4.ip_forward","net.ipv6.conf.all.forwarding"):lab.run("router","sysctl","-qw",k+"=1")
        lab.ip("router","route","replace","default","via",WAN)
        lab.ip("router","-6","route","replace","default","via","fd00:2::2")
        for family in ("-4","-6"):lab.ip("router",family,"route","add","unreachable","default","table","135")
        for node in ("wan","vpn"):
            for upstream in ("wan","vpn"):
                for name in NAMES:
                    for rotation in (0,1):
                        for qt in (1,28):
                            addr=answer_ip(upstream,name,qt,rotation)
                            lab.ip(node,"-4" if qt==1 else "-6","addr","add",addr,"dev","lo",*(["nodad"] if qt==28 else []))
        def actor(node,*args):return lab.start(lab.prefix(node)+[sys.executable,str(SCRIPT),*args],f"{node}/{args[0]}")
        policy={"zones":["vpn.example"],"rotation":0,"mode":"good","front_addr":os.environ.get("VWARD_STOCK_ROUTE_FRONT_ADDR","127.0.0.1")}
        store(state/"policy.json",policy)
        for node in ("router","wan","vpn"):actor(node,"dns",node,str(state))
        for node in ("wan","vpn"):
            for proto in ("tcp","udp"):actor(node,"data",node,str(state),proto)
        current=None
        phase_count=0
        handler_log=None
        def reset():
            (state/"reset").touch()
            until=time.monotonic()+3
            while (state/"reset").exists() and time.monotonic()<until:time.sleep(.02)
            assert not (state/"reset").exists(),"mirror reset timed out"
        def phase(zones,mode="good",rotation=0,**extras):
            nonlocal current,policy,phase_count,handler_log
            if current is not None:current.terminate();current.wait(timeout=4)
            reset()
            policy={"zones":zones,"mode":mode,"rotation":rotation,"front_addr":os.environ.get("VWARD_STOCK_ROUTE_FRONT_ADDR","127.0.0.1"),**extras}
            store(state/"policy.json",policy)
            phase_count+=1
            handler_log=state/f"candidate-handler-{phase_count}.log"
            current=lab.start(lab.prefix("router")+[str(helper),"-test.run=^TestStockRouteNamespaceResolver$"],"stock-front",env=dict(os.environ,VWARD_STOCK_ROUTE_LAB="1",VWARD_STOCK_ROUTE_PARENT_NS=parent,VWARD_STOCK_ROUTE_ROUTER_NS=ns["router"],VWARD_STOCK_ROUTE_ZONES=" ".join(zones),VWARD_STOCK_ROUTE_HANDLER_LOG=str(handler_log)))
            if phase_count==1 and policy["front_addr"]==LAN4:
                before={k:readlog(state,k) for k in ("wan","vpn","relays")}
                assert handler_log.read_bytes()==b""
                # Permit the two specific synthetic spoof sources solely in
                # the isolated router, so kernel routing cannot mask BPF rejection.
                for iface in ("all","lan0"):
                    for key,value in (("rp_filter","0"),("accept_local","1"),("route_localnet","1")):
                        lab.run("router","sysctl","-qw",f"net.ipv4.conf.{iface}.{key}={value}")
                router_mac=json.loads(lab.ip("router","-j","link","show","dev","lan0"))[0]["address"]
                client_mac=json.loads(lab.ip("client","-j","link","show","dev","eth0"))[0]["address"]
                baseline=actor("router","spoof-baseline",str(state))
                for source in (LAN4,"127.0.0.1"):
                    lab.run("client",sys.executable,str(SCRIPT),"spoof-lan-dns",str(state),router_mac,client_mac,source,"65156")
                baseline.wait(timeout=5)
                assert baseline.returncode==0,"spoof unguarded delivery baseline failed"
                rows=readlog(state,"spoof-baseline")
                assert sorted(rows,key=lambda x:x["source"])==sorted([{"source":s,"source_port":34567,"query_id":34567,"name":"catalog.vpn.example"} for s in (LAN4,"127.0.0.1")],key=lambda x:x["source"]),rows
                negatives=[]
                for proto in ("tcp","udp"):
                    negatives.append(json.loads(lab.run("client",sys.executable,str(SCRIPT),"external-lan-probe",str(state),proto)))
                for source in (LAN4,"127.0.0.1"):
                    lab.run("client",sys.executable,str(SCRIPT),"spoof-lan-dns",str(state),router_mac,client_mac,source,"65155")
                time.sleep(.2)
                assert handler_log.read_bytes()==b"","external/spoof sender reached candidate handler"
                assert all(readlog(state,k)==v for k,v in before.items()),"external/spoof sender reached an upstream"
                print(f"STOCK_LAN_EXTERNAL_NEGATIVE=PASS {negatives}; SPOOF_BASELINE_DELIVERED={rows}; product handler and upstream zero for both spoof sources",flush=True)
                print("STOCK_LAN_UNBOUND_RELAY: following positives use ordinary unbound local stock-like sender guarded by candidate kernel BPF; native firmware UNVERIFIED",flush=True)
        wire_audit={"wan":0,"vpn":0,"relays":0,"local":0}
        def audit_tail(key,expected):
            lines=readlog(state,key)
            delta=lines[wire_audit[key]:]
            assert delta==expected,("unexpected/duplicate/missing wire",key,delta,expected)
            wire_audit[key]=len(lines)
        def ask(name,qt,proto="udp",ingress="4"):
            r=json.loads(lab.run("client",sys.executable,str(SCRIPT),"query",name,str(qt),proto,ingress))
            try:
                for path,expected in expected_upstream_wires(name,qt,policy).items():audit_tail(path,expected)
            except AssertionError as err:
                # Include the observed front response and relay transport error
                # before the wire-count assertion aborts. Never relax it.
                raise AssertionError((str(err),"query",name,qt,proto,ingress,"client-response",r,"relay",readlog(state,"relays")[-1:],"relay-errors",readlog(state,"relay-errors")[-2:])) from err
            if name=="printer.home.arpa":
                audit_tail("relays",[]);audit_tail("local",[{"name":name}])
            else:
                audit_tail("relays",[{"name":name,"qt":qt,"proto":proto,"peer":CLIENT4 if ingress=="4" else CLIENT6,"front":policy["front_addr"],"rcode":r["rcode"]}]);audit_tail("local",[])
            return r
        def flow(address,proto):
            return lab.run("client",sys.executable,str(SCRIPT),"flow",address,proto)
        def path(address,qt):
            args=("route","get",address,"from",CLIENT4 if qt==1 else CLIENT6,"iif","lan0")
            return json.loads(lab.ip("router","-j","-4" if qt==1 else "-6",*args))[0]["dev"]
        def answer(name,qt,proto,ingress,want):
            r=ask(name,qt,proto,ingress)
            rr=records(want,name,qt,policy["rotation"])
            assert r["rcode"]==0 and r["records"]==[list(x) for x in rr],(name,qt,proto,ingress,r,rr)
            return rr[1][2]
        def frame(name,qt,dnsproto,ingress,want,flowwant=None):
            address=answer(name,qt,dnsproto,ingress,want)
            expected=flowwant or want
            actual=path(address,qt);assert actual==DEV[expected],(address,actual,expected)
            for transport in ("tcp","udp"):assert flow(address,transport)==expected,(address,transport,expected)
            return address
        total=0
        for zones in (["vpn.example"],["catalog.vpn.example"],["media.vpn.example"],[]):
            phase(zones)
            for name in NAMES[:3]:
                for qt in (1,28):
                    for dproto in ("tcp","udp"):
                        for ingress in ("4","6"):
                            frame(name,qt,dproto,ingress,"vpn" if protected(name,zones) else "wan");total+=2
        relay_kind="stock_like_unbound_local_secure_filter" if policy["front_addr"]==LAN4 else "stock_style_loopback_model"
        print(f"STOCK_DNS_ROUTE_MODELED=PASS {total} actual client TCP/UDP FIB flows; all reply A/AAAA/CNAME/TTL; relay={relay_kind}",flush=True)
        # Truncation forces the production interface-bound DNS upstream TCP retry.
        phase(["vpn.example"])
        before=len(readlog(state,"vpn"))
        frame("truncate.vpn.example",1,"udp","4","vpn")
        after=readlog(state,"vpn")[before:]
        assert {x["proto"] for x in after}=={"udp","tcp"},after
        for qt in (1,28):
            for dproto in ("udp","tcp"):
                frame("catalog.vpn.example",qt,dproto,"6","vpn")
        policy["rotation"]=1;store(state/"policy.json",policy)
        for qt in (1,28):
            frame("catalog.vpn.example",qt,"tcp","4","vpn")
        print("STOCK_DNS_CDN_ROTATION=PASS; distinct A/AAAA, CNAME + TTL + actual egress",flush=True)
        for mode in ("omit","wrong_address","wrong_exit"):
            phase(["vpn.example"],mode)
            for qt in (1,28):
                frame("catalog.vpn.example",qt,"udp","4","vpn","wan")
            print(f"NEGATIVE_DNS_SUCCESS_WRONG_ROUTE={mode}: DETECTED actual WAN despite matching VPN DNS answer",flush=True)
        phase(["vpn.example"],exclusive=True)
        addr=frame("expiry.vpn.example",1,"udp","4","vpn")
        assert any(x["address"]==addr and x["ttl"]==10 for x in readlog(state,"mirror"))
        deadline=time.monotonic()+15
        while not any(x["address"]==addr for x in readlog(state,"expire")) and time.monotonic()<deadline:time.sleep(.1)
        assert any(x["address"]==addr for x in readlog(state,"expire"))
        for transport in ("tcp","udp"):assert flow(addr,transport)=="blocked",(addr,transport)
        frame("expiry.vpn.example",1,"tcp","6","vpn")
        print("EXCLUSIVE_MODELED_EXPIRY=PASS (model timer; actual stale client flow blocked, fresh answer restores)",flush=True)
        phase(["vpn.example"],vpn_fault=True)
        wb=len(readlog(state,"wan"))
        assert ask("catalog.vpn.example",1)["rcode"]==2
        assert len(readlog(state,"wan"))==wb,"native relay falsely fell back to WAN"
        frame("plain.direct.example",28,"tcp","6","wan")
        local_count=len(readlog(state,"local"));upstream_count=len(readlog(state,"wan"))+len(readlog(state,"vpn"))
        assert ask("printer.home.arpa",1,"udp","4")["records"][0][2]=="192.168.90.77"
        assert ask("ads.example",28,"tcp","6")["rcode"]==3
        assert len(readlog(state,"local"))==local_count+1 and len(readlog(state,"wan"))+len(readlog(state,"vpn"))==upstream_count
        policy["vpn_fault"]=False;store(state/"policy.json",policy);frame("catalog.vpn.example",1,"udp","6","vpn")
        # No stray asynchronous probes after the last request or phase.
        time.sleep(.2)
        for key in wire_audit:audit_tail(key,[])
        assert not readlog(state,"relay-errors"),readlog(state,"relay-errors")
        relay_targets={x["front"] for x in readlog(state,"relays")}
        assert relay_targets=={policy["front_addr"]},"multiple native upstream relay destinations"
        print(f"STOCK_DNS_WIRE_AUDIT=PASS {wire_audit}; no hidden qnames or duplicate upstreams except explicit retries",flush=True)
        print("STOCK_DNS_FAULT_LOCAL_FILTER=PASS no cross-exit/recursion; one upstream; Linux flow proof only",flush=True)
        print("KEENETIC_NATIVE_FQDN_MIRROR=UNVERIFIED; actual firmware TTL, rollback and identity require independent evidence",flush=True)

if __name__=="__main__":
    match sys.argv[1:]:
        case ["dns",role,state]:dns_actor(role,Path(state))
        case ["data",role,state,proto]:data_actor(role,Path(state),proto)
        case ["external-lan-probe",state,proto]:external_lan_probe(Path(state),proto)
        case ["spoof-baseline",state]:spoof_baseline_actor(Path(state))
        case ["spoof-lan-dns",state,rmac,cmac,source,port]:spoof_lan_dns(Path(state),rmac,cmac,source,int(port))
        case ["query",name,qt,proto,ingress]:client_query(name,int(qt),proto,ingress)
        case ["flow",address,"tcp"]:labmod.tcp_connect(address)
        case ["flow",address,"udp"]:labmod.udp_connect(address)
        case [helper]:test(Path(helper).resolve())
        case _:sys.exit(__doc__)
