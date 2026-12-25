package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
)

// Actual UDP/TCP sockets; only the firmware-like resolver's behavior and
// source admission are modeled. This verifies the two-role entrypoint, not
// a Keenetic firmware contract.
func TestStockIngressTwoRolesCacheAndIdentity(t *testing.T) {
	ctx := context.Background()
	ordinary, vpn := &productAdUpstream{}, &productAdUpstream{}
	custom := func(u upstream.Upstream) *proxy.CustomUpstreamConfig {
		return proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
	}
	live := &frontLive{}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(ordinary), vpn: custom(vpn), expires: time.Now().Add(time.Minute)})
	defer live.hold()
	relay, e := newFrontProxy(0, live, &globalFilterController{state: globalFilterState{generation: "off"}}, "")
	if e != nil {
		t.Fatal(e)
	}
	if e = relay.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer relay.Shutdown(ctx)
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	u, e := net.ListenPacket("udp4", l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	var cacheMu sync.Mutex
	cache := map[string]*dns.Msg{}
	var nativeCalls atomic.Int32
	var revoke atomic.Bool
	var owner atomic.Bool
	owner.Store(true)
	var filterSwap atomic.Bool
	var filter *globalFilterController
	var revision atomic.Int32
	revision.Store(1)
	serve := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		nativeCalls.Add(1)
		if !strings.HasPrefix(w.RemoteAddr().String(), "127.0.0.1:") {
			t.Error("relay source", w.RemoteAddr())
		}
		if opt := q.IsEdns0(); opt != nil && len(opt.Option) > 0 {
			t.Error("untrusted EDNS leaked")
		}
		if revoke.Load() {
			revision.Store(2)
		}
		if filterSwap.Load() {
			filter.replace(globalFilterState{generation: "hold"})
		}
		key := q.Question[0].Name + fmt.Sprint(q.Question[0].Qtype)
		cacheMu.Lock()
		r := cache[key]
		if r != nil {
			r = r.Copy()
			cacheMu.Unlock()
			r.Id = q.Id
			_ = w.WriteMsg(r)
			return
		}
		cacheMu.Unlock()
		if globalLocalName(q.Question[0].Name) {
			r = new(dns.Msg).SetReply(q)
			rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN A 192.168.9.9")
			r.Answer = []dns.RR{rr}
		} else {
			var err error
			r, _, err = (&dns.Client{Net: "udp", Timeout: time.Second}).Exchange(q, relay.Addr(proxy.ProtoUDP).String())
			if err != nil || r == nil {
				t.Error("native-to-relay failure", err)
				r = new(dns.Msg).SetRcode(q, dns.RcodeServerFailure)
			}
		}
		cacheMu.Lock()
		cache[key] = r.Copy()
		cacheMu.Unlock()
		_ = w.WriteMsg(r)
	})
	ready := make(chan struct{}, 2)
	us := &dns.Server{PacketConn: u, Handler: serve, NotifyStartedFunc: func() { ready <- struct{}{} }}
	ts := &dns.Server{Listener: l, Handler: serve, NotifyStartedFunc: func() { ready <- struct{}{} }}
	go us.ActivateAndServe()
	go ts.ActivateAndServe()
	<-ready
	<-ready
	defer us.Shutdown()
	defer ts.Shutdown()
	// Actual packed generation and owner-approved vendor binding consumed by
	// filterRuntime. Only the peer proof itself is modeled on loopback.
	feeds := []filterpack.Feed{}
	for _, v := range []struct{ id, content string }{{"hagezi-light", "||base.example.test^\n"}, {"native.oppo-realme", "||vendor.vpn.test^\n||track.ads.example.test^\n"}} {
		feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: v.id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(v.content))), Date: "2026-12-24", Bytes: len(v.content)}, Read: strings.NewReader(v.content)})
	}
	budget := filterpack.Budget{RAMMiB: 512, Available: 512 << 20, FreeDisk: 512 << 20}
	raw, e := filterpack.Build(feeds, budget)
	if e != nil {
		t.Fatal(e)
	}
	store := metricsTestDir(t)
	gen, e := filterpack.Publish(store, "none", raw, budget)
	if e != nil {
		t.Fatal(e)
	}
	intent, e := filterpack.SetIntent(store, "none", "on", gen, budget)
	if e != nil {
		t.Fatal(e)
	}
	inv := strings.Repeat("a", 64)
	if _, e = filterpack.SetDeviceProfile(store, "none", intent.Revision, gen, inv, 11, "native.oppo-realme", budget); e != nil {
		t.Fatal(e)
	}
	packed, e := filterpack.Read(bytes.NewReader(raw), len(raw), budget)
	if e != nil {
		t.Fatal(e)
	}
	runtime := &filterRuntime{store: store, inventoryDigest: inv}
	runtime.setPacked(packed, nil, gen)
	filter = &globalFilterController{state: globalFilterState{rules: runtime.policy(), live: runtime, generation: gen}}

	gate := func(a netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) {
		if !tr.verified() {
			return false, 0
		}
		switch a.String() {
		case "127.0.0.3":
			return true, 11
		case "127.0.0.4":
			return true, 22
		case "127.0.0.5":
			return true, 0
		}
		return false, 0
	}
	path := &stockIngressPath{endpoint: l.Addr().String(), admission: func() string {
		switch revision.Load() {
		case 1:
			return strings.Repeat("1", 64)
		case 2:
			return strings.Repeat("2", 64)
		default:
			return ""
		}
	}, owner: owner.Load}
	token, _ := newReceiptToken()
	p, e := newStockIngressProxy(routerLoopback, netip.Addr{}, 0, "lo", gate, path, filter, token, filtermeter.New(64))
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ask := func(src string, proto proxy.Proto, name string, typ uint16, want int) {
		t.Helper()
		d := &net.Dialer{Timeout: time.Second}
		if proto == proxy.ProtoUDP {
			d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(src)}
		} else {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(src)}
		}
		q := new(dns.Msg).SetQuestion(name, typ)
		q.SetEdns0(1232, true)
		q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IPv4(192, 168, 9, 9)})
		r, _, err := (&dns.Client{Net: string(proto), Timeout: 2 * time.Second, Dialer: d}).Exchange(q, p.Addr(proto).String())
		if err != nil || r == nil || r.Rcode != want {
			t.Fatalf("%s/%s/%s want=%d got=%v err=%v", src, proto, name, want, r, err)
		}
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		for _, typ := range []uint16{dns.TypeA, dns.TypeAAAA} {
			ask("127.0.0.4", proto, "vendor.vpn.test.", typ, dns.RcodeSuccess)     // first fill, then native cache hit
			ask("127.0.0.3", proto, "vendor.vpn.test.", typ, dns.RcodeNameError)   // vendor blocked despite warm cache
			ask("127.0.0.5", proto, "base.example.test.", typ, dns.RcodeNameError) // unknown receives base only
		}
		ask("127.0.0.4", proto, "alias.example.test.", dns.TypeA, dns.RcodeSuccess)
		ask("127.0.0.3", proto, "alias.example.test.", dns.TypeA, dns.RcodeNameError) // after-cache CNAME policy
		ask("127.0.0.4", proto, "printer.home.arpa.", dns.TypeA, dns.RcodeSuccess)
		ask("127.0.0.6", proto, "vendor.vpn.test.", dns.TypeA, dns.RcodeRefused)
		ask("127.0.0.1", proto, "vendor.vpn.test.", dns.TypeA, dns.RcodeRefused) // no native recursive reentry
	}
	// No vendor query was sent by device 11. Only 2 distinct protected and
	// one ordinary query survived the modeled native cache.
	if vpn.calls.Load() != 2 || ordinary.calls.Load() != 1 || nativeCalls.Load() != 10 {
		t.Fatal("unexpected path counts", vpn.calls.Load(), ordinary.calls.Load(), nativeCalls.Load())
	}
	dir := metricsTestDir(t)
	release, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(dir)
	if e != nil {
		t.Fatal(e)
	}
	if m.Total != 18 || m.Blocked != 10 || m.UnknownTotal != 4 || m.UnknownBlocked != 4 || len(m.Devices) != 2 || m.Devices[0] != (deviceMetrics{11, 6, 6}) || m.Devices[1] != (deviceMetrics{22, 8, 0}) {
		t.Fatalf("metrics=%+v", m)
	}
	revoke.Store(true)
	ask("127.0.0.4", proxy.ProtoUDP, "new.vpn.test.", dns.TypeA, dns.RcodeServerFailure) // proof revoked during exchange
	revoke.Store(false)
	revision.Store(0)
	before := nativeCalls.Load()
	ask("127.0.0.4", proxy.ProtoTCP, "held.example.test.", dns.TypeA, dns.RcodeServerFailure)
	if nativeCalls.Load() != before {
		t.Fatal("unadmitted proof sent DNS query")
	}
	revision.Store(1)
	owner.Store(false)
	ask("127.0.0.4", proxy.ProtoUDP, "lost.native.test.", dns.TypeA, dns.RcodeServerFailure)
	if nativeCalls.Load() != before {
		t.Fatal("native owner loss sent request")
	}
	owner.Store(true)
	filterSwap.Store(true)
	ask("127.0.0.4", proxy.ProtoTCP, "filter.revoked.test.", dns.TypeA, dns.RcodeServerFailure)
	filterSwap.Store(false)
	before = nativeCalls.Load()
	ask("127.0.0.4", proxy.ProtoUDP, "filter.held.test.", dns.TypeA, dns.RcodeServerFailure)
	if nativeCalls.Load() != before {
		t.Fatal("required filter hold sent request")
	}
}

func TestOrdinaryStockIngressAdmission(t *testing.T) {
	p := nativeFrontObservation{
		State: "observed", ConfigSHA: strings.Repeat("a", 64), Ordinary: "1.1.1.1:53", OrdinaryServers: []string{"1.1.1.1:53"}, OrdinaryDevice: "wan0", LANDevice: "br0", LANAddress: "192.168.9.1", Zones: []string{},
	}
	good := func(x nativeFrontObservation, selection string) bool {
		return stockIngressOrdinaryRevision(x, "br0", netip.MustParseAddr("192.168.9.1"), "1.1.1.1:53", "wan0", selection) != ""
	}
	if !good(p, "none") {
		t.Fatal("verified ordinary-only native scope refused")
	}
	for name, change := range map[string]func(*nativeFrontObservation){
		"protected zone":              func(p *nativeFrontObservation) { p.Zones = []string{"vpn.test"} },
		"protected device":            func(p *nativeFrontObservation) { p.VPNDevice = "opkgtun0" },
		"protected tunnel":            func(p *nativeFrontObservation) { p.VPNTunnel = "OpkgTun0" },
		"unknown scope":               func(p *nativeFrontObservation) { p.Zones = nil },
		"different address":           func(p *nativeFrontObservation) { p.LANAddress = "192.168.8.1" },
		"different interface":         func(p *nativeFrontObservation) { p.LANDevice = "br1" },
		"different ordinary exit":     func(p *nativeFrontObservation) { p.OrdinaryDevice = "wan1" },
		"different ordinary upstream": func(p *nativeFrontObservation) { p.Ordinary = "8.8.8.8:53" },
		"one-name diagnostic":         func(p *nativeFrontObservation) { p.ScopeQuery = "x.test" },
		"foreign readback":            func(p *nativeFrontObservation) { p.WriteAuthorized = true },
	} {
		t.Run(name, func(t *testing.T) {
			q := p
			change(&q)
			if good(q, "none") {
				t.Fatal("unsafe admission")
			}
		})
	}
	for _, sel := range []string{"", strings.Repeat("b", 64), "none:unknown"} {
		if good(p, sel) {
			t.Fatal("active or unknown DoH admission", sel)
		}
	}
	if !good(p, "none:"+strings.Repeat("b", 64)) {
		t.Fatal("verified explicit empty DoH receipt refused")
	}
}

func TestStockIngressPrivateMetricsOnly(t *testing.T) {
	ctx := context.Background()
	meter := filtermeter.New(64)
	meter.Record(11, true)
	meter.Record(0, false)
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact base.example.test\n"))
	f := &globalFilterController{state: globalFilterState{generation: strings.Repeat("a", 64), rules: rules}}
	token, _ := newReceiptToken()
	p, e := newStockIngressMetricsProxy(meter, f, token)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	dir := metricsTestDir(t)
	release, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(dir)
	if e != nil || m.Total != 2 || m.Blocked != 1 || m.UnknownTotal != 1 || len(m.Devices) != 1 || m.Devices[0] != (deviceMetrics{11, 1, 1}) {
		t.Fatal(m, e)
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		for _, q := range []*dns.Msg{new(dns.Msg).SetQuestion("x.test.", dns.TypeA), new(dns.Msg).SetQuestion("wrong."+filterStatsName, dns.TypeTXT), new(dns.Msg).SetQuestion(token+"."+filterStatsName, dns.TypeA)} {
			r, _, err := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(q, p.Addr(proto).String())
			if err != nil || r == nil || r.Rcode != dns.RcodeRefused {
				t.Fatal("metrics socket forwarded DNS", r, err)
			}
		}
	}
}

func TestStockIngressPrivateMetricsTCPFallback(t *testing.T) {
	ctx := context.Background()
	meter := filtermeter.New(64)
	for id := 1; id <= 64; id++ {
		meter.Record(filtermeter.ID(id), id%2 == 0)
	}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact base.example.test\n"))
	f := &globalFilterController{state: globalFilterState{generation: strings.Repeat("a", 64), rules: rules}}
	token, _ := newReceiptToken()
	p, e := newStockIngressMetricsProxy(meter, f, token)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	dir := metricsTestDir(t)
	release, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(dir)
	if e != nil || m.Total != 64 || m.Blocked != 32 || len(m.Devices) != 64 {
		for _, proto := range []string{"udp", "tcp"} {
			r, _, err := (&dns.Client{Net: proto, Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(token+"."+filterStatsName, dns.TypeTXT), p.Addr(proxy.ProtoUDP).String())
			t.Log(proto, r, err)
		}
		t.Fatal(m, e, p.Addr(proxy.ProtoUDP), p.Addr(proxy.ProtoTCP))
	}
}

// Regression for the pre-existing direct global role, not just the new
// ingress socket: large device-counter responses must signal TCP retry.
func TestExistingGlobalMetrics64DeviceTCPFallback(t *testing.T) {
	ctx := context.Background()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	token, _ := newReceiptToken()
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact base.example.test\n"))
	gate := func(a netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) {
		if !tr.verified() || !a.Is4() {
			return false, 0
		}
		b := a.As4()
		if b[3] < 3 || b[3] > 66 {
			return false, 0
		}
		return true, filtermeter.ID(b[3] - 2)
	}
	p, e := newGuardedGlobalProxy(routerLoopback, port, []upstream.Upstream{&productAdUpstream{}}, nil, nil, nil, rules, token, gate, nil, nil, strings.Repeat("a", 64))
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	for i := 3; i <= 66; i++ {
		c := &dns.Client{Net: "udp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, byte(i))}}}
		r, _, err := c.Exchange(new(dns.Msg).SetQuestion("base.example.test.", dns.TypeA), p.Addr(proxy.ProtoUDP).String())
		if err != nil || r == nil || r.Rcode != dns.RcodeNameError {
			t.Fatal(i, r, err)
		}
	}
	dir := metricsTestDir(t)
	release, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(dir)
	if e != nil || m.Total != 64 || m.Blocked != 64 || len(m.Devices) != 64 {
		t.Fatal(m, e)
	}
}
