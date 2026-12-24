package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
	"strings"
)

func TestAllLANAdmissionIndependentFromAttribution(t *testing.T) {
	now := time.Now()
	for _, family := range []struct{ addr, pfx, known, fresh, outside, bad string }{
		{"192.168.9.1", "192.168.9.0/24", "192.168.9.2", "192.168.9.3", "192.168.10.2", "192.168.9.255"},
		{"fd00:9::1", "fd00:9::/64", "fd00:9::2", "fd00:9::3", "fd00:10::2", "fd00:9::"},
	} {
		raw := fmt.Sprintf(`{"interface":"br0","expires":%d,"clients":[{"id":11,"address":"%s","mac":"02:00:00:00:00:01"}],"relays":[]}`, now.Add(time.Hour).Unix(), family.known)
		empty := fmt.Sprintf(`{"interface":"br0","expires":%d,"clients":[],"relays":[]}`, now.Add(time.Hour).Unix())
		if _, e := parseDirectInventoryMode([]byte(empty), netip.MustParsePrefix(family.pfx), netip.MustParseAddr(family.addr), now, true); e != nil {
			t.Fatal("empty explicit inventory", e)
		}
		if _, e := parseDirectInventory([]byte(empty), netip.MustParsePrefix(family.pfx), netip.MustParseAddr(family.addr), now); e == nil {
			t.Fatal("legacy inventory empty accepted")
		}
		d, e := parseDirectInventoryMode([]byte(raw), netip.MustParsePrefix(family.pfx), netip.MustParseAddr(family.addr), now, true)
		if e != nil {
			t.Fatal(e)
		}
		d.all = true
		d.checked = now
		d.valid = true
		d.ifindex = 7
		known, fresh := netip.MustParseAddr(family.known), netip.MustParseAddr(family.fresh)
		d.peers = map[netip.Addr]string{known: "02:00:00:00:00:01"}
		for _, tr := range []directTransportEvidence{{index: 7}, {tcp: true, iface: "br0"}, {iface: "br0"}} {
			if ok, id := d.peer(known, tr); !ok || id != 11 {
				t.Fatalf("known %s %v %d", known, ok, id)
			}
			if ok, id := d.peer(fresh, tr); !ok || id != 0 {
				t.Fatalf("new DHCP/SLAAC %s %v %d", fresh, ok, id)
			}
		}
		for _, tr := range []directTransportEvidence{{}, {index: 8}, {iface: "wan"}, {tcp: true}, {tcp: true, iface: "wan"}, {index: 7, iface: "wan"}, {index: 8, iface: "br0"}} {
			if ok, id := d.peer(known, tr); ok || id != 0 {
				t.Fatalf("wrong interface %s %v %d", known, ok, id)
			}
			if ok, id := d.peer(fresh, tr); ok || id != 0 {
				t.Fatalf("unbound source %s %v %d", fresh, ok, id)
			}
		}
		for _, raw := range []string{family.outside, family.bad, family.addr} {
			if ok, id := d.peer(netip.MustParseAddr(raw), directTransportEvidence{index: 7}); ok || id != 0 {
				t.Fatalf("outside/nonunicast %s", raw)
			}
		}
		d.peers[known] = "02:00:00:00:00:99"
		if ok, id := d.peer(known, directTransportEvidence{index: 7}); ok || id != 0 {
			t.Fatal("spoof accepted", ok, id)
		}
		d.locals = map[netip.Addr]bool{fresh: true}
		if ok, id := d.peer(fresh, directTransportEvidence{index: 7}); ok || id != 0 {
			t.Fatal("router alias accepted", ok, id)
		}
	}
}

func TestAllLANBoundWire(t *testing.T) {
	idx := loopbackTestIndex(t)
	// Actual dual listener in local-only fixture. Gate verifies the kernel
	// metadata; synthetic loopback source cannot be production LAN admission.
	gate := func(a netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) {
		if tr.tcp {
			if tr.iface != "lo" {
				t.Error("unbound TCP", tr)
				return false, 0
			}
		} else if tr.index != idx {
			t.Error("wrong UDP ingress", tr)
			return false, 0
		}
		return true, 0
	}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	p, e := newGuardedGlobalProxyDual(netip.MustParseAddr("127.0.0.1"), netip.MustParseAddr("::1"), 0, []upstream.Upstream{&productAdUpstream{}}, nil, nil, nil, rules, "", gate, nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	// Production forbids loopback all-LAN. Use direct global loopback test
	// to prove exclusive binding and true metadata, separately from gate.
	p.PlainDNSListenConfig = directBoundListenConfig("lo")
	original := p.RequestHandler
	p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
		a := netip.MustParseAddr("127.0.0.1")
		if r.Addr.Addr().Is6() {
			a = netip.IPv6Loopback()
		}
		tr := observeDirectTransport(r, a)
		if r.Proto == proxy.ProtoTCP && (!tr.tcp || tr.iface != "lo") {
			t.Error("TCP evidence", tr)
		}
		if r.Proto == proxy.ProtoUDP && tr.index != idx {
			t.Error("UDP evidence", tr)
		}
		return original(p, r)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	for _, proto := range []proxy.Proto{proxy.ProtoTCP, proxy.ProtoUDP} {
		for _, dst := range p.Addrs(proto) {
			ap, _ := netip.ParseAddrPort(dst.String())
			source := net.ParseIP("127.0.0.2")
			if ap.Addr().Is6() {
				source = net.ParseIP("::1")
			}
			c := &dns.Client{Net: string(proto), Timeout: time.Second, Dialer: &net.Dialer{}}
			if proto == proxy.ProtoTCP {
				c.Dialer.LocalAddr = &net.TCPAddr{IP: source}
			} else {
				c.Dialer.LocalAddr = &net.UDPAddr{IP: source}
			}
			r, _, e := c.Exchange(new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeA), dst.String())
			if e != nil || r.Rcode != dns.RcodeNameError {
				t.Fatal(dst, proto, r, e)
			}
		}
	}
}
