package main

import (
 "context"
 "fmt"
 "net"
 "os"
 "runtime"
 "sort"
 "strings"
 "sync"
 "sync/atomic"
 "testing"
 "time"

 "github.com/AdguardTeam/dnsproxy/upstream"
 "github.com/miekg/dns"
 "vward/internal/dnsfilter"
)

type perfUpstream struct{ calls atomic.Uint64 }
func (*perfUpstream) Address() string { return "loopback-fixture" }
func (*perfUpstream) Close() error { return nil }
func (u *perfUpstream) Exchange(q *dns.Msg) (*dns.Msg,error) {
 u.calls.Add(1)
 r:=new(dns.Msg).SetReply(q)
 owner:=q.Question[0].Name
 target:=owner
 switch strings.Split(owner,".")[0] {
 case "aliasok":target="permitted.test."
 case "aliasdeny":target="deny.test."
 case "aliasexcept":target="except.deny.test."
 }
 if target!=owner {r.Answer=append(r.Answer,&dns.CNAME{Hdr:dns.RR_Header{Name:owner,Rrtype:dns.TypeCNAME,Class:dns.ClassINET,Ttl:60},Target:target})}
 r.Answer=append(r.Answer,&dns.A{Hdr:dns.RR_Header{Name:target,Rrtype:dns.TypeA,Class:dns.ClassINET,Ttl:60},A:net.IPv4(192,0,2,1)})
 return r,nil
}

func perfRSS() string {
 b,_:=os.ReadFile("/proc/self/status")
 var out []string
 for _,l:=range strings.Split(string(b),"\n"){if strings.HasPrefix(l,"VmRSS:")||strings.HasPrefix(l,"VmHWM:"){out=append(out,strings.Join(strings.Fields(l),""))}}
 return strings.Join(out,",")
}

func TestADSPerfAudit(t *testing.T) {
 var data strings.Builder
 for i:=0;i<240000;i++ {fmt.Fprintf(&data,"ads-%06d.test\n",i)}
 data.WriteString("deny.test\n")
 base,_,err:=adsParseDomains(strings.NewReader(data.String()),300000,1)
 if err!=nil {t.Fatal(err)}
 local,err:=dnsfilter.Parse(strings.NewReader("allow exact except.deny.test\n"))
 if err!=nil {t.Fatal(err)}
 for _,profile:=range []string{"BASE","TV","MOBILE"} {
  var extra *dnsfilter.Policy
  if profile!="BASE" {
    extra,err=dnsfilter.Parse(strings.NewReader("block suffix "+strings.ToLower(profile)+".test\nallow exact profile-ok.deny.test\n"))
    if err!=nil{t.Fatal(err)}
  }
  u:=new(perfUpstream)
  l,err:=net.Listen("tcp4","127.0.0.1:0");if err!=nil{t.Fatal(err)}
  addr:=l.Addr().String();port:=l.Addr().(*net.TCPAddr).Port;l.Close()
  p,err:=newADSProxy(adsLoopback,port,profile,base,extra,&adsCounters{},[]upstream.Upstream{u},local);if err!=nil{t.Fatal(err)}
  if err=p.Start(context.Background());err!=nil{t.Fatal(err)}
  runtime.GC()
  t.Logf("RSS profile=%s before=%s",profile,perfRSS())
  for _,kind:=range []string{"ordinary","directdeny","aliasok","aliasdeny","aliasexcept"} {
   want:=dns.RcodeSuccess
   if kind=="directdeny"||kind=="aliasdeny" {want=dns.RcodeNameError}
   if kind=="aliasexcept"&&os.Getenv("PERF_VARIANT")=="baseline"{want=dns.RcodeNameError}
   for _,tr:=range []string{"udp","tcp"} {
    for _,mode:=range []string{"warm","cold"} {
     for _,workers:=range []int{1,8} {
      n:=1200
      name:=func(i int)string{
       if mode=="warm"{i=0}
       suffix:=fmt.Sprintf("%s.%s.%d.%s.%d.test.",strings.ToLower(profile),tr,workers,mode,i)
       if kind=="directdeny"{return kind+"."+strings.ReplaceAll(suffix,".test.",".deny.test.")}
       return kind+"."+suffix
      }
      client:=&dns.Client{Net:tr,Timeout:3*time.Second}
      if mode=="warm" {
       r,_,e:=client.Exchange(new(dns.Msg).SetQuestion(name(0),dns.TypeA),addr)
       if e!=nil||r==nil||r.Rcode!=want{t.Fatalf("warm-up %s %s got=%v error=%v want=%d",profile,kind,r,e,want)}
      }
      elapsed:=make([]time.Duration,n)
      var before,after runtime.MemStats
      runtime.GC();runtime.ReadMemStats(&before)
      start:=time.Now();cb:=u.calls.Load()
      var wg sync.WaitGroup
      for w:=0;w<workers;w++ {wg.Add(1);go func(w int){
       defer wg.Done()
       conn,dialErr:=client.Dial(addr)
       if dialErr!=nil{t.Errorf("%s %s worker%d dial: %v",profile,tr,w,dialErr);return}
       defer conn.Close()
       for i:=w;i<n;i+=workers{
        q:=new(dns.Msg).SetQuestion(name(i),dns.TypeA)
        s:=time.Now()
        r,_,e:=client.ExchangeWithConn(q,conn)
        elapsed[i]=time.Since(s)
        if e!=nil||r==nil||r.Rcode!=want{t.Errorf("%s %s %s %s worker%d: got=%v err=%v want=%d",profile,kind,tr,mode,w,r,e,want);return}
       }
      }(w)}
      wg.Wait();total:=time.Since(start)
      if t.Failed(){t.FailNow()}
      runtime.ReadMemStats(&after)
      calls:=u.calls.Load()-cb
      expected:=uint64(0);if mode=="cold"&&kind!="directdeny"{expected=uint64(n)}
      if calls!=expected{t.Fatalf("upstream count %s %s %s %s: %d != %d",profile,kind,tr,mode,calls,expected)}
      sort.Slice(elapsed,func(i,j int)bool{return elapsed[i]<elapsed[j]})
      t.Logf("RESULT profile=%s kind=%s tr=%s mode=%s workers=%d n=%d p50_us=%.2f p95_us=%.2f p99_us=%.2f qps=%.0f allocs=%.2f B=%.2f calls=%d %s",profile,kind,tr,mode,workers,n,float64(elapsed[n/2])/1000,float64(elapsed[n*95/100])/1000,float64(elapsed[n*99/100])/1000,float64(n)/total.Seconds(),float64(after.Mallocs-before.Mallocs)/float64(n),float64(after.TotalAlloc-before.TotalAlloc)/float64(n),calls,perfRSS())
     }
    }
   }
  }
  if err=p.Shutdown(context.Background());err!=nil{t.Fatal(err)}
 }
}
