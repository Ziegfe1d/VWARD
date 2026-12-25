package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
)

// A real TCP/UDP socket owner for the isolated laboratory only. It models
// the existing native listener, NOT any undocumented Keenetic transition.
// This file is test-only; the test does not call ndmc/RCI, touch kernel NAT,
// bind real LAN addresses/:53, or register an init service.
type labNativeOwner struct {
	udp, tcp *dns.Server
	port     int
}

func labStartNative(t *testing.T, port int) *labNativeOwner {
	t.Helper()
	tcp, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if e != nil {
		t.Fatal(e)
	}
	port = tcp.Addr().(*net.TCPAddr).Port
	udp, e := net.ListenPacket("udp4", tcp.Addr().String())
	if e != nil {
		tcp.Close()
		t.Fatal(e)
	}
	var started sync.WaitGroup
	started.Add(2)
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		r := new(dns.Msg).SetReply(q)
		if len(q.Question) != 1 {
			r.Rcode = dns.RcodeFormatError
			_ = w.WriteMsg(r)
			return
		}
		h := q.Question[0]
		switch h.Qtype {
		case dns.TypeAAAA:
			r.Answer = []dns.RR{&dns.AAAA{Hdr: dns.RR_Header{Name: h.Name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET, Ttl: 60}, AAAA: net.ParseIP("2001:db8::42")}}
		case dns.TypeA:
			r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: h.Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(192, 0, 2, 42)}}
		}
		_ = w.WriteMsg(r)
	})
	o := &labNativeOwner{tcp: &dns.Server{Listener: tcp, Handler: handler, NotifyStartedFunc: started.Done}, udp: &dns.Server{PacketConn: udp, Handler: handler, NotifyStartedFunc: started.Done}, port: port}
	go func() { _ = o.tcp.ActivateAndServe() }()
	go func() { _ = o.udp.ActivateAndServe() }()
	ready := make(chan struct{})
	go func() { started.Wait(); close(ready) }()
	select {
	case <-ready:
	case <-time.After(time.Second):
		t.Fatal("fixture native listener did not start")
	}
	t.Cleanup(func() { o.close() })
	return o
}
func (o *labNativeOwner) close() {
	if o != nil {
		_ = o.udp.Shutdown()
		_ = o.tcp.Shutdown()
	}
}

type labOwnershipUpstream struct {
	productAdUpstream
	failed atomic.Bool
	answer byte
}

func (u *labOwnershipUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	if u.failed.Load() {
		return nil, errors.New("fixture ordinary path unavailable")
	}
	a, e := u.productAdUpstream.Exchange(q)
	if e == nil {
		for _, rr := range a.Answer {
			switch r := rr.(type) {
			case *dns.A:
				r.A = net.IPv4(192, 0, 2, u.answer)
			case *dns.AAAA:
				r.AAAA = net.ParseIP(fmt.Sprintf("2001:db8::%x", u.answer))
			}
		}
	}
	return a, e
}

func labOwnerQuery(t *testing.T, proto proxy.Proto, ip netip.Addr, port int, name string, qtype uint16, want int) *dns.Msg {
	t.Helper()
	var local net.Addr
	if proto == proxy.ProtoTCP {
		local = &net.TCPAddr{IP: ip.AsSlice()}
	} else {
		local = &net.UDPAddr{IP: ip.AsSlice()}
	}
	client := &dns.Client{Net: string(proto), Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: local}}
	r, _, e := client.Exchange(new(dns.Msg).SetQuestion(name, qtype), net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
	if e != nil || r == nil || r.Rcode != want {
		t.Fatalf("%s %s source=%s: %v %v want=%d", proto, name, ip, r, e, want)
	}
	return r
}

// The current engine has no independently proven native fallback or FQDN
// bridge. The forced handoff in this lab is an observation of real engine
// behavior, not an activation recommendation. In particular local names and
// Native ingress and production identity remain gaps; a normal native restart restores local names.
func TestDirectOwnershipLabWireStopRestartAndHealth(t *testing.T) {
	ctx := context.Background()
	native := labStartNative(t, 0)
	port := native.port
	nativeAddr := netip.MustParseAddr("127.0.0.1")
	clients := []netip.Addr{netip.MustParseAddr("127.0.0.3"), netip.MustParseAddr("127.0.0.4")}
	localName := "printer.home.arpa."
	nativeProof := func() {
		for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
			for _, ip := range clients {
				r := labOwnerQuery(t, proto, ip, port, localName, dns.TypeA, dns.RcodeSuccess)
				if len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "192.0.2.42" {
					t.Fatal("wrong native owner", r)
				}
			}
		}
	}
	nativeProof()
	rules, e := dnsfilter.Parse(strings.NewReader("block suffix ads.example.test\nblock exact ads.vpn.test\n"))
	if e != nil {
		t.Fatal(e)
	}
	loIndex := loopbackTestIndex(t)
	var observedMu sync.Mutex
	observed := map[netip.Addr][2]int{}
	direct := func(ip netip.Addr, transport directTransportEvidence) (bool, filtermeter.ID) {
		for i, expected := range clients {
			if ip == expected {
				observedMu.Lock()
				v := observed[ip]
				if transport.tcp {
					v[0]++
				} else {
					v[1]++
				}
				observed[ip] = v
				observedMu.Unlock()
				if !transport.tcp && transport.index != loIndex {
					return true, 0
				}
				return true, filtermeter.ID(i + 1)
			}
		}
		return false, 0
	}
	normal := &labOwnershipUpstream{answer: 10}
	vpn := &labOwnershipUpstream{answer: 11}
	token, e := newReceiptToken()
	if e != nil {
		t.Fatal(e)
	}
	makeEngine := func(p int) *proxy.Proxy {
		x, e := newGlobalProxy(nativeAddr, p, []upstream.Upstream{normal}, []upstream.Upstream{vpn}, []string{"vpn.test"}, nil, rules, token, direct)
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	// Failed direct bind must leave the still-present native owner untouched.
	collision := makeEngine(port)
	if e = collision.Start(ctx); e == nil {
		_ = collision.Shutdown(ctx)
		t.Fatal("two DNS owners on one port")
	}
	nativeProof()
	// Prepare the actual engine separately before giving up native ownership.
	staged := makeEngine(0)
	if e = staged.Start(ctx); e != nil {
		t.Fatal(e)
	}
	for _, proto := range []proxy.Proto{proxy.ProtoTCP, proxy.ProtoUDP} {
		_, raw, e := net.SplitHostPort(staged.Addr(proto).String())
		if e != nil {
			t.Fatal(e)
		}
		stagePort, e := strconv.Atoi(raw)
		if e != nil {
			t.Fatal(e)
		}
		labOwnerQuery(t, proto, clients[0], stagePort, "ads.example.test.", dns.TypeA, dns.RcodeNameError)
		labOwnerQuery(t, proto, clients[1], stagePort, "plain.example.test.", dns.TypeA, dns.RcodeSuccess)
	}
	_ = staged.Shutdown(ctx)
	nativeProof()
	ordinaryBase, vpnBase := normal.calls.Load(), vpn.calls.Load()
	native.close()
	actual := makeEngine(port)
	if e = actual.Start(ctx); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = actual.Shutdown(ctx) })
	observedMu.Lock()
	observed = map[netip.Addr][2]int{}
	observedMu.Unlock()
	for _, ip := range clients {
		for _, proto := range []proxy.Proto{proxy.ProtoTCP, proxy.ProtoUDP} {
			for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
				for _, q := range []struct {
					name string
					want int
					last byte
				}{{"ads.example.test.", dns.RcodeNameError, 0}, {"ads.vpn.test.", dns.RcodeNameError, 0}, {"plain.example.test.", dns.RcodeSuccess, 10}, {"plain.vpn.test.", dns.RcodeSuccess, 11}} {
					r := labOwnerQuery(t, proto, ip, port, q.name, qt, q.want)
					if q.want == dns.RcodeNameError && len(r.Answer) != 0 {
						t.Fatal("blocked address escaped", r)
					}
					if q.want == dns.RcodeSuccess {
						if len(r.Answer) != 1 {
							t.Fatal("missing upstream reply", r)
						}
						if qt == dns.TypeA {
							if r.Answer[0].(*dns.A).A.To4()[3] != q.last {
								t.Fatal("wrong egress", r)
							}
						} else {
							if r.Answer[0].(*dns.AAAA).AAAA.To16()[15] != q.last {
								t.Fatal("wrong egress", r)
							}
						}
					}
				}
			}
		}
	}
	observedMu.Lock()
	for _, ip := range clients {
		if observed[ip] != [2]int{8, 8} {
			t.Errorf("actual peer transport counts %+v", observed[ip])
		}
	}
	observedMu.Unlock()
	r := labOwnerQuery(t, proxy.ProtoTCP, nativeAddr, port, token+"."+filterStatsName, dns.TypeTXT, dns.RcodeSuccess)
	m, e := parseScopedOrGlobalStats(r.Answer[0].(*dns.TXT).Txt)
	if e != nil || m.Total != 32 || m.Blocked != 16 || m.UnknownTotal != 0 || m.UnknownBlocked != 0 || len(m.Devices) != 2 {
		t.Fatal("unexpected direct fixture receipt", m, e)
	}
	for _, d := range m.Devices {
		if d.Total != 16 || d.Blocked != 8 {
			t.Fatal(d)
		}
	}
	if normal.calls.Load()-ordinaryBase != 8 || vpn.calls.Load()-vpnBase != 8 {
		t.Fatal("blocked name reached upstream or wrong route", normal.calls.Load(), vpn.calls.Load())
	}
	// The actual product cannot serve this native-local name at the direct
	// entry. This RED acceptance fact is preserved; do not activate native cutover.
	for _, proto := range []proxy.Proto{proxy.ProtoTCP, proxy.ProtoUDP} {
		labOwnerQuery(t, proto, clients[0], port, localName, dns.TypeA, dns.RcodeRefused)
	}
	// The live engine fails closed for ordinary failure. A rollback is necessary
	// rather than adding an unfiltered parallel resolver while filtering active.
	normal.failed.Store(true)
	labOwnerQuery(t, proxy.ProtoUDP, clients[0], port, "plain.example.test.", dns.TypeA, dns.RcodeServerFailure)
	labOwnerQuery(t, proxy.ProtoTCP, clients[1], port, "ads.example.test.", dns.TypeA, dns.RcodeNameError)
	if e = actual.Shutdown(ctx); e != nil {
		t.Fatal(e)
	}
	native = labStartNative(t, port)
	nativeProof()
	// An ordinary clean stop/restart can return the shared socket to its previous
	// owner repeatedly in the harness, not a proof of native command behavior.
	normal.failed.Store(false)
	native.close()
	again := makeEngine(port)
	if e = again.Start(ctx); e != nil {
		t.Fatal(e)
	}
	labOwnerQuery(t, proxy.ProtoTCP, clients[0], port, "ads.example.test.", dns.TypeA, dns.RcodeNameError)
	if e = again.Shutdown(ctx); e != nil {
		t.Fatal(e)
	}
	native = labStartNative(t, port)
	nativeProof()
}

// Persistence counterexample: the model deliberately uses a separate durable
// native saved bit (documented config save), temporary runtime override and
// a listener on real loopback sockets. On boot without storage, a saved
// override can leave no owner. This is a risk model, not firmware emulation.
func TestDirectOwnershipLabUnrelatedSavePowerLoss(t *testing.T) {
	for _, save := range []bool{false, true} {
		t.Run(fmt.Sprintf("other_writer_saves_%t", save), func(t *testing.T) {
			native := labStartNative(t, 0)
			port := native.port
			ctx := context.Background()
			ip := netip.MustParseAddr("127.0.0.1")
			rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
			p, e := newGlobalProxy(ip, port, []upstream.Upstream{&labOwnershipUpstream{answer: 10}}, nil, nil, nil, rules, "", nil)
			if e != nil {
				t.Fatal(e)
			}
			// Model volatile override: release native, VWARD owns real sockets.
			native.close()
			if e = p.Start(ctx); e != nil {
				t.Fatal(e)
			}
			labOwnerQuery(t, proxy.ProtoUDP, ip, port, "ads.example.test.", dns.TypeA, dns.RcodeNameError)
			// Loss of power destroys both runtime engine and RAM-resident guardian.
			// The unrelated save is modeled as persisting the volatile native override.
			if e = p.Shutdown(ctx); e != nil {
				t.Fatal(e)
			}
			savedOverride := save
			if !savedOverride {
				labStartNative(t, port)
				labOwnerQuery(t, proxy.ProtoTCP, ip, port, "printer.home.arpa.", dns.TypeA, dns.RcodeSuccess)
				return
			}
			for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
				r, _, e := (&dns.Client{Net: string(proto), Timeout: 150 * time.Millisecond}).Exchange(new(dns.Msg).SetQuestion("plain.example.test.", dns.TypeA), net.JoinHostPort("127.0.0.1", strconv.Itoa(port)))
				if e == nil || r != nil {
					t.Fatal("saved override model unexpectedly has a DNS owner", r, e)
				}
			}
		})
	}
}

// A local resolver endpoint is not verified for direct ownership. Do not send
// local IPv6 reverse names (including partial private delegation zones) to the
// public route while it is unavailable. Public reverse must remain routable.
func TestGlobalPrivateReverseNeverLeavesListener(t *testing.T) {
	ctx := context.Background()
	up := &productAdUpstream{}
	p, e := newGlobalProxy(routerLoopback, 0, []upstream.Upstream{up}, nil, nil, nil, nil, "", nil)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	local := []string{"printer.home.arpa.", "c.f.ip6.arpa.", "d.f.ip6.arpa.", "8.e.f.ip6.arpa.", "bad-label.ip6.arpa."}
	for _, ip := range []string{"fd12:3456::1", "fc00::2", "fe80::2", "::1", "::", "ff02::1", "::ffff:192.168.9.2", "192.168.9.2"} {
		name, e := dns.ReverseAddr(ip)
		if e != nil {
			t.Fatal(e)
		}
		local = append(local, name)
	}
	// Use a genuine IPv6-mapped reverse owner (ReverseAddr may unmap it).
	local = append(local, "2.0.9.0.8.a.0.c.f.f.f.f.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.ip6.arpa.")
	public, e := dns.ReverseAddr("2001:4860:4860::8888")
	if e != nil {
		t.Fatal(e)
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		c := &dns.Client{Net: string(proto), Timeout: time.Second}
		for _, name := range local {
			r, _, e := c.Exchange(new(dns.Msg).SetQuestion(name, dns.TypePTR), p.Addr(proto).String())
			if e != nil || r == nil || r.Rcode != dns.RcodeRefused {
				t.Errorf("local name escaped: %s %s %v %v", proto, name, r, e)
			}
		}
		r, _, e := c.Exchange(new(dns.Msg).SetQuestion(public, dns.TypePTR), p.Addr(proto).String())
		if e != nil || r == nil || r.Rcode != dns.RcodeSuccess {
			t.Fatal("public reverse changed", r, e)
		}
	}
	if up.calls.Load() != 2 {
		t.Fatalf("unexpected upstream calls (only two public probes): %d", up.calls.Load())
	}
}
