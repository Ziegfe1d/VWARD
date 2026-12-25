package main

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

func TestDualInventoryIndependentAttribution(t *testing.T) {
	now := time.Now()
	mac := "02:00:00:00:00:01"
	a4 := netip.MustParseAddr("192.168.9.1")
	a6 := netip.MustParseAddr("fd00:9::1")
	p4 := netip.MustParsePrefix("192.168.9.0/24")
	p6 := netip.MustParsePrefix("fd00:9::/64")
	raw4 := fmt.Sprintf(`{"interface":"br0","expires":%d,"clients":[{"id":11,"address":"192.168.9.2","mac":"%s"}],"relays":[]}`, now.Add(time.Hour).Unix(), mac)
	raw6 := fmt.Sprintf(`{"interface":"br0","expires":%d,"clients":[{"id":11,"address":"fd00:9::2","mac":"%s"},{"id":11,"address":"fd00:9::3","mac":"%s"}],"relays":[]}`, now.Add(time.Hour).Unix(), mac, mac)
	a, e := parseDirectInventory([]byte(raw4), p4, a4, now)
	if e != nil {
		t.Fatal(e)
	}
	b, e := parseDirectInventory([]byte(raw6), p6, a6, now)
	if e != nil || !consistentDirectPair(a, b) {
		t.Fatal(b, e)
	}
	c, e := parseDirectInventory([]byte(strings.ReplaceAll(raw6, mac, "02:00:00:00:00:02")), p6, a6, now)
	if e != nil || consistentDirectPair(a, c) {
		t.Fatal("wrong cross-family MAC", e)
	}
	if _, e = parseDirectInventory([]byte(strings.Replace(raw6, `"id":11`, `"id":12`, 1)), p6, a6, now); e == nil {
		t.Fatal("same MAC different device ID admitted")
	}
	for _, d := range []*directInventory{a, b} {
		d.checked = now
		d.valid = true
		d.ifindex = 7
		d.peers = map[netip.Addr]string{}
	}
	ip4 := netip.MustParseAddr("192.168.9.2")
	ip6 := netip.MustParseAddr("fd00:9::2")
	ip62 := netip.MustParseAddr("fd00:9::3")
	a.peers[ip4] = mac
	b.peers[ip6] = mac
	if ok, id := a.peer(ip4, directTransportEvidence{index: 7}); !ok || id != 11 {
		t.Fatal(ok, id)
	}
	if ok, id := b.peer(ip62, directTransportEvidence{index: 7}); !ok || id != 0 {
		t.Fatal("v4 MAC or another IPv6 address guessed identity", ok, id)
	}
	if ok, id := b.peer(ip6, directTransportEvidence{index: 8}); !ok || id != 0 {
		t.Fatal("wrong interface identified", ok, id)
	}
	if ok, id := b.peer(ip6, directTransportEvidence{index: 7}); !ok || id != 11 {
		t.Fatal(ok, id)
	}
	b.peers[ip6] = "02:00:00:00:00:99"
	if ok, id := b.peer(ip6, directTransportEvidence{index: 7}); ok || id != 0 {
		t.Fatal("foreign neighbor identified", ok, id)
	}
}
func ndpAttr(k uint16, b []byte) []byte {
	l := len(b) + 4
	v := make([]byte, (l+3)&^3)
	binary.NativeEndian.PutUint16(v, uint16(l))
	binary.NativeEndian.PutUint16(v[2:], k)
	copy(v[4:], b)
	return v
}
func TestDirectNDPRow(t *testing.T) {
	a := netip.MustParseAddr("fd00:9::2")
	base := make([]byte, 12)
	base[0] = unix.AF_INET6
	binary.NativeEndian.PutUint32(base[4:], 7)
	binary.NativeEndian.PutUint16(base[8:], unix.NUD_REACHABLE)
	base[11] = unix.RTN_UNICAST
	r := append(base, ndpAttr(unix.NDA_DST, a.AsSlice())...)
	r = append(r, ndpAttr(unix.NDA_LLADDR, []byte{2, 0, 0, 0, 0, 1})...)
	got, m, ok := parseDirectNDPRow(r, 7)
	if !ok || got != a || m != "02:00:00:00:00:01" {
		t.Fatal(got, m, ok)
	}
	if _, _, ok = parseDirectNDPRow(r, 8); ok {
		t.Fatal("other interface accepted")
	}
	binary.NativeEndian.PutUint16(r[8:], unix.NUD_FAILED)
	if _, m, ok = parseDirectNDPRow(r, 7); !ok || m != "" {
		t.Fatal("failed neighbor identified")
	}
	binary.NativeEndian.PutUint16(r[8:], unix.NUD_REACHABLE)
	r = append(r, ndpAttr(unix.NDA_LLADDR, []byte{2, 0, 0, 0, 0, 2})...)
	if _, m, ok = parseDirectNDPRow(r, 7); !ok || m != "" {
		t.Fatal("duplicate MAC identified")
	}
}
func loopbackTestIndex(t *testing.T) int {
	t.Helper()
	fd, e := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer unix.Close(fd)
	r, e := unix.NewIfreq("lo")
	if e != nil {
		t.Fatal(e)
	}
	if e = unix.IoctlIfreq(fd, unix.SIOCGIFINDEX, r); e != nil || r.Uint32() == 0 {
		t.Fatal("loopback identity unverified", e)
	}
	return int(r.Uint32())
}
func TestDirectDualStackWirePacketInfo(t *testing.T) {
	loIndex := loopbackTestIndex(t)
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	token, _ := newReceiptToken()
	direct := func(a netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) { return true, 0 }
	p, e := newGuardedGlobalProxyDual(routerLoopback, netip.IPv6Loopback(), 0, []upstream.Upstream{&productAdUpstream{}}, nil, nil, nil, rules, token, direct, nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	old := p.RequestHandler
	p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
		if r.Proto == proxy.ProtoUDP {
			want := netip.IPv6Loopback()
			if r.Addr.Addr().Is4() {
				want = routerLoopback
			}
			tr := observeDirectTransport(r, want)
			if tr.index != loIndex || r.UDPIngressDestination != want {
				t.Errorf("kernel packet info index=%d dest=%v want %v", tr.index, r.UDPIngressDestination, want)
			}
			if r.Req.IsEdns0() != nil {
				bad := *r
				bad.UDPIngressDestination = netip.MustParseAddr("192.0.2.1")
				if observeDirectTransport(&bad, want).verified() {
					t.Error("contradictory kernel destination accepted")
				}
				bad.UDPIngressIfIndex = 0
				bad.UDPIngressDestination = netip.Addr{}
				if observeDirectTransport(&bad, want).verified() {
					t.Error("EDNS spoof identified without kernel evidence")
				}
			}
		}
		return old(p, r)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		addrs := p.Addrs(proto)
		if len(addrs) != 2 {
			t.Fatal(addrs)
		}
		for _, a := range addrs {
			q := new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeAAAA)
			q.SetEdns0(1232, false)
			q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IPv4(192, 168, 9, 2)})
			r, _, e := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(q, a.String())
			if e != nil || r == nil || r.Rcode != dns.RcodeNameError {
				t.Fatal(a, r, e)
			}
		}
	}
	dir := metricsTestDir(t)
	release, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(dir)
	if e != nil || m.Total != 4 || m.Blocked != 4 || m.UnknownTotal != 4 || len(m.Devices) != 0 {
		b, _ := json.Marshal(m)
		t.Fatal(string(b), e)
	}
}
