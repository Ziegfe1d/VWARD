package main

// Independent DNS/route acceptance: actual sockets, synthetic stock DNS/cache
// and route-learning contract. This is NOT a Keenetic firmware implementation.
import (
	"context"
	"fmt"
	"net"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
)

func stockLabCustom(u upstream.Upstream) *proxy.CustomUpstreamConfig {
	return proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
}

func stockLabStart(t *testing.T, addr string, handler dns.Handler) (string, func()) {
	t.Helper()
	tcp, e := net.Listen("tcp", net.JoinHostPort(addr, "0"))
	if e != nil {
		t.Fatal(e)
	}
	udp, e := net.ListenPacket("udp", tcp.Addr().String())
	if e != nil {
		tcp.Close()
		t.Fatal(e)
	}
	a := &dns.Server{Listener: tcp, Handler: handler}
	b := &dns.Server{PacketConn: udp, Handler: handler}
	ready := make(chan struct{}, 2)
	a.NotifyStartedFunc = func() { ready <- struct{}{} }
	b.NotifyStartedFunc = func() { ready <- struct{}{} }
	go a.ActivateAndServe()
	go b.ActivateAndServe()
	for i := 0; i < 2; i++ {
		select {
		case <-ready:
		case <-time.After(time.Second):
			t.Fatal("socket not ready")
		}
	}
	return tcp.Addr().String(), func() { _ = a.Shutdown(); _ = b.Shutdown() }
}
func stockLabUpstream(role string, fail *atomic.Bool, calls *atomic.Int64) dns.Handler {
	return dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		calls.Add(1)
		r := new(dns.Msg).SetReply(q)
		if fail.Load() {
			r.Rcode = dns.RcodeServerFailure
			_ = w.WriteMsg(r)
			return
		}
		if len(q.Question) != 1 {
			r.Rcode = dns.RcodeFormatError
			_ = w.WriteMsg(r)
			return
		}
		h := q.Question[0]
		alias := "edge." + role + ".example."
		if h.Name == "cname-ads.example." {
			alias = "tracking.example."
		}
		id, ttl := 12, 37
		if role == "vpn" {
			id, ttl = 22, 89
		}
		switch h.Name {
		case "catalog.vpn.example.":
			id += 1
		case "media.vpn.example.":
			id += 2
		case "plain.direct.example.":
			id += 3
		}
		if h.Qtype != dns.TypeA && h.Qtype != dns.TypeAAAA {
			r.Rcode = dns.RcodeNameError
			_ = w.WriteMsg(r)
			return
		}
		if strings.HasPrefix(h.Name, "local.") || globalLocalName(h.Name) {
			r.Rcode = dns.RcodeRefused
			_ = w.WriteMsg(r)
			return
		}
		r.Answer = []dns.RR{&dns.CNAME{Hdr: dns.RR_Header{Name: h.Name, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: uint32(ttl - 10)}, Target: alias}}
		if h.Qtype == dns.TypeA {
			r.Answer = append(r.Answer, &dns.A{Hdr: dns.RR_Header{Name: alias, Rrtype: h.Qtype, Class: dns.ClassINET, Ttl: uint32(ttl)}, A: net.ParseIP(fmt.Sprintf("198.51.100.%d", id)).To4()})
		} else {
			r.Answer = append(r.Answer, &dns.AAAA{Hdr: dns.RR_Header{Name: alias, Rrtype: h.Qtype, Class: dns.ClassINET, Ttl: uint32(ttl)}, AAAA: net.ParseIP(fmt.Sprintf("2001:db8:40::%x", id))})
		}
		_ = w.WriteMsg(r)
	})
}
func stockLabDispatch(normal, vpn upstream.Upstream, zones []string) *frontDispatch {
	return &frontDispatch{native: nativeFrontObservation{Zones: zones}, selection: "none", ordinary: stockLabCustom(normal), vpn: stockLabCustom(vpn), normalUp: normal, vpnUp: vpn, expires: time.Now().Add(time.Hour)}
}
func stockLabClientQuery(t *testing.T, endpoint, name, proto string, qt uint16, source string) *dns.Msg {
	t.Helper()
	d := &net.Dialer{}
	if source != "" {
		if strings.HasPrefix(proto, "tcp") {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(source)}
		} else {
			d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(source)}
		}
	}
	r, _, e := (&dns.Client{Net: proto, Dialer: d, Timeout: 4 * time.Second}).Exchange(new(dns.Msg).SetQuestion(name, qt), endpoint)
	if e != nil || r == nil {
		t.Fatalf("DNS %s %s %s: %v %v", endpoint, proto, name, r, e)
	}
	return r
}
func stockLabAnswer(t *testing.T, r *dns.Msg, name, role string, qt uint16) {
	t.Helper()
	id, ttl := 12, 37
	if role == "vpn" {
		id, ttl = 22, 89
	}
	switch name {
	case "catalog.vpn.example.":
		id += 1
	case "media.vpn.example.":
		id += 2
	case "plain.direct.example.":
		id += 3
	}
	alias := "edge." + role + ".example."
	if r.Rcode != 0 || len(r.Answer) != 2 {
		t.Fatalf("%s expected full %s result: %v", name, role, r)
	}
	a, ok := r.Answer[0].(*dns.CNAME)
	if !ok || a.Target != alias || a.Hdr.Name != name || a.Hdr.Ttl != uint32(ttl-10) {
		t.Fatalf("CNAME/TTL: %v", r)
	}
	if qt == dns.TypeA {
		a, ok := r.Answer[1].(*dns.A)
		if !ok || a.A.String() != fmt.Sprintf("198.51.100.%d", id) {
			t.Fatalf("A %s: %v", role, r)
		}
	} else {
		a, ok := r.Answer[1].(*dns.AAAA)
		if !ok || a.AAAA.String() != fmt.Sprintf("2001:db8:40::%x", id) {
			t.Fatalf("AAAA %s: %v", role, r)
		}
	}
	if r.Answer[1].Header().Ttl != uint32(ttl) || r.Answer[1].Header().Name != alias {
		t.Fatalf("answer owner/TTL: %v", r)
	}
}
func TestStockRouteRelayWireAcceptance(t *testing.T) {
	var wf, vf atomic.Bool
	var wc, vc, relay atomic.Int64
	wa, closeWAN := stockLabStart(t, "127.0.0.1", stockLabUpstream("wan", &wf, &wc))
	defer closeWAN()
	va, closeVPN := stockLabStart(t, "127.0.0.1", stockLabUpstream("vpn", &vf, &vc))
	defer closeVPN()
	newDispatch := func(zones []string) *frontDispatch {
		return stockLabDispatch(newTunnelUpstream(wa, (&net.Dialer{}).DialContext), newTunnelUpstream(va, (&net.Dialer{}).DialContext), zones)
	}
	l := &frontLive{}
	l.swap(newDispatch([]string{"vpn.example"}))
	rules, err := dnsfilter.Parse(strings.NewReader("block exact ads.example\nblock exact tracking.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	f := &globalFilterController{state: globalFilterState{generation: "manual", rules: rules}}
	token, _ := newReceiptToken()
	p, e := newFrontProxy(0, l, f, token)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	defer func() { l.routes.close() }()
	// Native :53 fixture is not actual ndnproxy. It handles local names and
	// forwards every other request as router-local. The exact return is observed.
	h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if q.Question[0].Name == "printer.home.arpa." {
			r := new(dns.Msg).SetReply(q)
			r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 30}, A: net.IPv4(192, 168, 1, 77)}}
			_ = w.WriteMsg(r)
			return
		}
		relay.Add(1)
		proto := proxy.ProtoUDP
		if strings.HasPrefix(w.RemoteAddr().Network(), "tcp") {
			proto = proxy.ProtoTCP
		}
		r, _, e := (&dns.Client{Net: string(proto), Timeout: 4 * time.Second}).Exchange(q, p.Addr(proto).String())
		if e != nil {
			r = new(dns.Msg).SetRcode(q, dns.RcodeServerFailure)
		}
		_ = w.WriteMsg(r)
	})
	r4, closeR4 := stockLabStart(t, "127.0.0.1", h)
	defer closeR4()
	r6, closeR6 := stockLabStart(t, "::1", h)
	defer closeR6()
	for phase, zones := range [][]string{{"vpn.example"}, {"catalog.vpn.example"}, {"media.vpn.example"}, nil} {
		l.swap(newDispatch(zones))
		for _, ep := range []string{r4, r6} {
			for _, transport := range []string{"udp", "tcp"} {
				for _, name := range []string{"catalog.vpn.example.", "media.vpn.example.", "plain.direct.example."} {
					role := "wan"
					if inScope(name, zones) {
						role = "vpn"
					}
					for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
						wb, vb, rb := wc.Load(), vc.Load(), relay.Load()
						stockLabAnswer(t, stockLabClientQuery(t, ep, name, transport, qt, ""), name, role, qt)
						wantW, wantV := int64(1), int64(0)
						if role == "vpn" {
							wantW, wantV = 0, 1
						}
						if wc.Load()-wb != wantW || vc.Load()-vb != wantV || relay.Load() != rb+1 {
							t.Fatalf("unexpected/duplicate wire %s %d %s: WAN %d VPN %d relay %d", name, qt, transport, wc.Load()-wb, vc.Load()-vb, relay.Load()-rb)
						}
					}
				}
			}
		}
		t.Logf("phase %d: 24 exact DNS replies / distinct source selection + A/AAAA/CNAME/TTL", phase)
	}
	for _, ep := range []string{r4, r6} {
		for _, transport := range []string{"udp", "tcp"} {
			wb, vb, rb := wc.Load(), vc.Load(), relay.Load()
			a := stockLabClientQuery(t, ep, "printer.home.arpa.", transport, dns.TypeA, "")
			if a.Rcode != 0 || a.Answer[0].(*dns.A).A.String() != "192.168.1.77" || relay.Load() != rb {
				t.Fatal("local not native", a)
			}
			a = stockLabClientQuery(t, ep, "ads.example.", transport, dns.TypeA, "")
			if a.Rcode != dns.RcodeNameError || wc.Load() != wb || vc.Load() != vb {
				t.Fatal("ads/local forwarded externally", a)
			}
			a = stockLabClientQuery(t, ep, "cname-ads.example.", transport, dns.TypeA, "")
			if a.Rcode != dns.RcodeNameError || wc.Load() != wb+1 || vc.Load() != vb {
				t.Fatal("CNAME ad filter / wrong upstream", a)
			}
		}
	}
	// A direct private name refuses rather than recursively forwarding back.
	a := stockLabClientQuery(t, p.Addr(proxy.ProtoUDP).String(), "printer.home.arpa.", "udp", dns.TypeA, "")
	if a.Rcode != dns.RcodeRefused {
		t.Fatal(a)
	}
	l.swap(newDispatch([]string{"vpn.example"}))
	vf.Store(true)
	wb, failVB := wc.Load(), vc.Load()
	a = stockLabClientQuery(t, r4, "catalog.vpn.example.", "udp", dns.TypeA, "")
	if a.Rcode != dns.RcodeServerFailure || wc.Load() != wb || vc.Load()-failVB != 2 {
		t.Fatal("VPN failed: exactly two same-exit UDP attempts, no WAN", a, wc.Load()-wb, vc.Load()-failVB)
	}
	stockLabAnswer(t, stockLabClientQuery(t, r4, "plain.direct.example.", "udp", dns.TypeAAAA, ""), "plain.direct.example.", "wan", dns.TypeAAAA)
	vf.Store(false)
	stockLabAnswer(t, stockLabClientQuery(t, r4, "catalog.vpn.example.", "tcp", dns.TypeAAAA, ""), "catalog.vpn.example.", "vpn", dns.TypeAAAA)
	l.hold()
	wb = wc.Load()
	vb := vc.Load()
	a = stockLabClientQuery(t, r4, "catalog.vpn.example.", "tcp", dns.TypeA, "")
	if a.Rcode != dns.RcodeServerFailure || wc.Load() != wb || vc.Load() != vb {
		t.Fatal("hold leaked", a)
	}
	// Stock relay loses device identity. One broker query cannot turn into
	// attributed devices, and even a native cache hit may never contact front.
	l.swap(newDispatch(nil))
	b := stockLabClientQuery(t, p.Addr(proxy.ProtoUDP).String(), token+"."+filterStatsName, "udp", dns.TypeTXT, "")
	if len(b.Answer) != 1 {
		t.Fatal(b)
	}
	txt := b.Answer[0].(*dns.TXT).Txt
	if len(txt) != 1 || !strings.Contains(txt[0], "direct=0") {
		t.Fatal("false identity", txt)
	}
	fields := map[string]string{}
	for _, field := range strings.Fields(txt[0]) {
		k, v, ok := strings.Cut(field, "=")
		if ok {
			fields[k] = v
		}
	}
	if fields["total"] == "" || fields["total"] == "0" || fields["total"] != fields["unknown_total"] || fields["blocked"] == "" || fields["blocked"] == "0" || fields["blocked"] != fields["unknown_blocked"] {
		t.Fatal("false device attribution or missing counts", txt)
	}
	// Opposite per-device policy on same qname: even a perfect client-tagged
	// downstream resolver cannot repair an unpartitioned native warm cache.
	// Model only: two clients use real IPv4 sockets, broker holds first answer by qname.
	var cache *dns.Msg
	var mu sync.Mutex
	var calls atomic.Int64
	cacheHandler := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		mu.Lock()
		defer mu.Unlock()
		if cache == nil {
			calls.Add(1)
			rc := dns.RcodeSuccess
			if strings.HasPrefix(w.RemoteAddr().String(), "127.0.0.3:") {
				rc = dns.RcodeNameError
			}
			cache = new(dns.Msg).SetRcode(q, rc)
			if rc == dns.RcodeSuccess {
				cache.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(198, 51, 100, 77)}}
			}
		}
		r := cache.Copy()
		r.Id = q.Id
		_ = w.WriteMsg(r)
	})
	cacheEp, stopCache := stockLabStart(t, "127.0.0.1", cacheHandler)
	defer stopCache()
	reset := func() { mu.Lock(); cache = nil; mu.Unlock(); calls.Store(0) }
	for _, order := range [][]string{{"127.0.0.3", "127.0.0.4"}, {"127.0.0.4", "127.0.0.3"}} {
		reset()
		r1 := stockLabClientQuery(t, cacheEp, "same.policy.example.", "udp", dns.TypeA, order[0])
		r2 := stockLabClientQuery(t, cacheEp, "same.policy.example.", "tcp", dns.TypeA, order[1])
		if r1.Rcode != r2.Rcode || calls.Load() != 1 {
			t.Fatal("shared-cache negative control not exercised")
		}
	}
	reset()
	var wg sync.WaitGroup
	wg.Add(2)
	rc := make([]int, 2)
	for i, src := range []string{"127.0.0.3", "127.0.0.4"} {
		go func(i int, src string) {
			defer wg.Done()
			d := &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(src)}}
			r, _, e := (&dns.Client{Net: "tcp", Dialer: d, Timeout: 4 * time.Second}).Exchange(new(dns.Msg).SetQuestion("same.policy.example.", dns.TypeA), cacheEp)
			if e != nil || r == nil {
				rc[i] = -1
				return
			}
			rc[i] = r.Rcode
		}(i, src)
	}
	wg.Wait()
	if rc[0] < 0 || rc[0] != rc[1] || calls.Load() != 1 {
		t.Fatal("concurrent same-name negative control not exercised", rc, calls.Load())
	}
	t.Log("Native shared-cache negative controls: sequential both orders + concurrent; opposite policy cannot both hold, one upstream observation; actual Keenetic cache partition/attribution UNVERIFIED")
}

// This helper belongs inside a privileged disposable namespace in the external
// stock route acceptance harness. Never call it with live-network configuration.
func TestStockRouteNamespaceResolver(t *testing.T) {
	if os.Getenv("VWARD_STOCK_ROUTE_LAB") != "1" {
		t.Skip("isolated namespace child only")
	}
	ns, e := os.Readlink("/proc/self/ns/net")
	if e != nil || ns == "" || ns == os.Getenv("VWARD_STOCK_ROUTE_PARENT_NS") || ns != os.Getenv("VWARD_STOCK_ROUTE_ROUTER_NS") {
		t.Fatal("namespace proof failed")
	}
	wan, vpn := newTunnelUpstream("198.18.0.2:53", interfaceDialer("wan0")), newTunnelUpstream("198.18.1.2:53", interfaceDialer("opkgtun7"))
	l := &frontLive{}
	l.swap(stockLabDispatch(wan, vpn, strings.Fields(os.Getenv("VWARD_STOCK_ROUTE_ZONES"))))
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example\nblock exact tracking.example\n"))
	f := &globalFilterController{state: globalFilterState{generation: "manual", rules: rules}}
	p, e := stockRouteNamespaceFront(l, f)
	if e != nil {
		t.Fatal(e)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM)
	defer stop()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	fmt.Println("ready")
	<-ctx.Done()
	_ = p.Shutdown(context.Background())
	l.routes.close()
}
