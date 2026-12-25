//go:build linux && vward_direct_namespace

package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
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

// DNS Client.Timeout is only a connect timeout for miekg/dns's default
// dialer. A custom dialer (needed to select a source IP) must also have a
// deadline; otherwise deliberately dropped SYNs can outlive the namespace.
func directNamespaceExchange(ctx context.Context, c *dns.Client, q *dns.Msg, addr string) (*dns.Msg, time.Duration, error) {
	queryCtx, cancel := context.WithTimeout(ctx, c.Timeout)
	defer cancel()
	return c.ExchangeContext(queryCtx, q, addr)
}

func TestDirectNamespaceClient(t *testing.T) {
	if os.Getenv("VWARD_DIRECT_CLIENT") != "1" {
		t.Skip("client child only")
	}
	actual, e := os.Readlink("/proc/self/ns/net")
	if e != nil || actual == os.Getenv("VWARD_DIRECT_PARENT_NS") || actual != os.Getenv("VWARD_DIRECT_CLIENT_NS") {
		t.Fatal("wrong client namespace")
	}
	proto, src, dst, want := os.Getenv("VWARD_DIRECT_PROTO"), os.Getenv("VWARD_DIRECT_SRC"), os.Getenv("VWARD_DIRECT_DST"), os.Getenv("VWARD_DIRECT_WANT")
	d := &net.Dialer{}
	if proto == "udp" {
		d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(src)}
	} else {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(src)}
	}
	c := &dns.Client{Net: proto, Dialer: d, Timeout: 2 * time.Second}
	name := os.Getenv("VWARD_DIRECT_NAME")
	if name == "" {
		name = "ads.example.test."
	}
	q := new(dns.Msg).SetQuestion(name, dns.TypeAAAA)
	q.SetEdns0(1232, false)
	q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IPv4(192, 168, 9, 2)})
	r, _, e := directNamespaceExchange(context.Background(), c, q, dst)
	if want == "drop" {
		if e == nil && r != nil && r.Rcode != dns.RcodeRefused {
			t.Fatal("foreign interface answered", r)
		}
		return
	}
	if e != nil || r == nil || strconv.Itoa(r.Rcode) != want {
		t.Fatal(r, e, want)
	}
}
func TestDirectTwoInterfaceNamespace(t *testing.T) {
	if os.Getenv("VWARD_DIRECT_NS_TEST") != "1" {
		t.Skip("privileged namespace wrapper only")
	}
	parent := os.Getenv("VWARD_DIRECT_PARENT_NS")
	here, e := os.Readlink("/proc/self/ns/net")
	if parent == "" || e != nil || here == parent || os.Geteuid() != 0 {
		t.Fatal("not disposable privileged namespace")
	}
	run := func(name string, args ...string) string {
		t.Helper()
		out, e := exec.Command(name, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v: %s (%v)", name, args, out, e)
		}
		return string(out)
	}
	if a := run("ip", "-o", "link", "show"); strings.Count(strings.TrimSpace(a), "\n") != 0 || !strings.Contains(a, " lo:") {
		t.Fatal("namespace not empty")
	}
	run("ip", "link", "set", "lo", "up")
	type peer struct{ pid, ns, src4, src6, router4, router6, ifname, mac string }
	var peers []peer
	for i := 0; i < 2; i++ {
		child := exec.Command("unshare", "--net", "sleep", "120")
		if e = child.Start(); e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
		pid := strconv.Itoa(child.Process.Pid)
		var ns string
		for j := 0; j < 100; j++ {
			ns, _ = os.Readlink("/proc/" + pid + "/ns/net")
			if ns != "" && ns != here {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if ns == "" || ns == here || ns == parent {
			t.Fatal("unsafe client namespace")
		}
		p := peer{pid, ns, fmt.Sprintf("192.168.%d.2", 9+i), fmt.Sprintf("fd00:%d::2", 9+i), fmt.Sprintf("192.168.%d.1", 9+i), fmt.Sprintf("fd00:%d::1", 9+i), fmt.Sprintf("vwardlan%d", i), fmt.Sprintf("02:00:00:00:00:%02x", 11+i)}
		peers = append(peers, p)
		cli := func(args ...string) { run("nsenter", append([]string{"-t", pid, "-n"}, args...)...) }
		veth := fmt.Sprintf("vwardpeer%d", i)
		run("ip", "link", "add", p.ifname, "type", "veth", "peer", "name", veth)
		run("ip", "link", "set", veth, "netns", pid)
		run("ip", "link", "set", p.ifname, "up")
		cli("ip", "link", "set", "lo", "up")
		cli("ip", "link", "set", veth, "address", p.mac)
		cli("ip", "link", "set", veth, "up")
		run("ip", "addr", "add", p.router4+"/24", "dev", p.ifname)
		run("ip", "-6", "addr", "add", p.router6+"/64", "dev", p.ifname, "nodad")
		cli("ip", "addr", "add", p.src4+"/24", "dev", veth)
		cli("ip", "-6", "addr", "add", p.src6+"/64", "dev", veth, "nodad")
		// Actual ARP and NDP exchanges populate the kernel neighbor table.
		cli("ping", "-c", "1", "-W", "2", p.router4)
		cli("ping", "-6", "-c", "1", "-W", "2", p.router6)
	}
	a, b := peers[0], peers[1]
	bcli := func(args ...string) { run("nsenter", append([]string{"-t", b.pid, "-n"}, args...)...) }
	bcli("ip", "route", "add", "192.168.9.0/24", "via", b.router4)
	bcli("ip", "-6", "route", "add", "fd00:9::/64", "via", b.router6)
	dir := t.TempDir()
	if e = os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	inv := func(name, addr string) string {
		p := filepath.Join(dir, name)
		raw := fmt.Sprintf(`{"interface":"%s","expires":%d,"clients":[{"id":11,"address":"%s","mac":"%s"}],"relays":[]}`, a.ifname, time.Now().Add(time.Hour).Unix(), addr, a.mac)
		if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
		return p
	}
	a4 := netip.MustParseAddr(a.router4)
	a6 := netip.MustParseAddr(a.router6)
	gate, _, _, e := loadDirectPair(inv("ipv4", a.src4), a4, inv("ipv6", a.src6), a6)
	if e != nil {
		t.Fatal(e)
	}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	token, _ := newReceiptToken()
	p, e := newGuardedGlobalProxyDual(a4, a6, 0, []upstream.Upstream{&productAdUpstream{}}, nil, nil, nil, rules, token, gate, nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	idxA, e := net.InterfaceByName(a.ifname)
	if e != nil {
		t.Fatal(e)
	}
	idxB, e := net.InterfaceByName(b.ifname)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	seen := map[int]int{}
	handler := p.RequestHandler
	p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
		if r.Proto == proxy.ProtoUDP && r.Req.Question[0].Name == "ads.example.test." {
			mu.Lock()
			seen[r.UDPIngressIfIndex]++
			mu.Unlock()
		}
		return handler(p, r)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	ask := func(r peer, v6 bool, proto proxy.Proto, want int) {
		t.Helper()
		src := r.src4
		if v6 {
			src = r.src6
		}
		dst := ""
		for _, addr := range p.Addrs(proto) {
			ap, e := netip.ParseAddrPort(addr.String())
			if e == nil && ap.Addr().Is6() == v6 {
				dst = addr.String()
			}
		}
		if dst == "" {
			t.Fatal("missing listener address")
		}
		cmd := exec.Command("nsenter", "-t", r.pid, "-n", exe, "-test.run=^TestDirectNamespaceClient$", "-test.v")
		cmd.Env = append(os.Environ(), "VWARD_DIRECT_CLIENT=1", "VWARD_DIRECT_CLIENT_NS="+r.ns, "VWARD_DIRECT_PROTO="+string(proto), "VWARD_DIRECT_SRC="+src, "VWARD_DIRECT_DST="+dst, "VWARD_DIRECT_WANT="+strconv.Itoa(want))
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatal(string(out), e)
		}
	}
	for _, v6 := range []bool{false, true} {
		for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
			ask(a, v6, proto, dns.RcodeNameError)
			ask(b, v6, proto, dns.RcodeRefused)
		}
	}
	mu.Lock()
	if seen[idxA.Index] != 2 || seen[idxB.Index] != 2 {
		t.Error("actual ingress index mismatch", seen)
	}
	mu.Unlock()
	// The receipt uses the same private tmpfs contract as production. Keep
	// the direct inventory separate from the metrics receipt.
	metricsDir := metricsTestDir(t)
	release, e := publishReceipt(metricsDir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(metricsDir)
	if e != nil || m.Total != 4 || m.Blocked != 4 || m.UnknownTotal != 0 || len(m.Devices) != 1 || m.Devices[0].ID != 11 || m.Devices[0].Total != 4 {
		t.Fatal("same explicit MAC, independent live ARP and NDP expected", m, e)
	}
	t.Run("stock-ingress", func(t *testing.T) {
		gate, _, iface, err := loadDirectAll(filepath.Join(dir, "ipv4"), a4, filepath.Join(dir, "ipv6"), a6)
		if err != nil {
			t.Fatal(err)
		}
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		u, err := net.ListenPacket("udp4", l.Addr().String())
		if err != nil {
			t.Fatal(err)
		}
		var nativeCalls atomic.Int32
		h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
			nativeCalls.Add(1)
			r := new(dns.Msg).SetReply(q)
			rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN AAAA 2001:db8::1")
			r.Answer = []dns.RR{rr}
			_ = w.WriteMsg(r)
		})
		ready := make(chan struct{}, 2)
		us := &dns.Server{PacketConn: u, Handler: h, NotifyStartedFunc: func() { ready <- struct{}{} }}
		ts := &dns.Server{Listener: l, Handler: h, NotifyStartedFunc: func() { ready <- struct{}{} }}
		go us.ActivateAndServe()
		go ts.ActivateAndServe()
		<-ready
		<-ready
		defer us.Shutdown()
		defer ts.Shutdown()
		f := &globalFilterController{state: globalFilterState{generation: strings.Repeat("a", 64), rules: rules}}
		path := &stockIngressPath{endpoint: l.Addr().String(), owner: func() bool { return true }, admission: func() string { return strings.Repeat("b", 64) }}
		meter := filtermeter.New(64)
		ingress, err := newStockIngressProxy(a4, a6, 0, iface, gate, path, f, "", meter)
		if err != nil {
			t.Fatal(err)
		}
		if err = ingress.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer ingress.Shutdown(ctx)
		askIngress := func(r peer, v6 bool, proto proxy.Proto, name, want string) {
			t.Helper()
			src := r.src4
			if v6 {
				src = r.src6
			}
			dst := ""
			for _, addr := range ingress.Addrs(proto) {
				ap, e := netip.ParseAddrPort(addr.String())
				if e == nil && ap.Addr().Is6() == v6 {
					dst = addr.String()
				}
			}
			if dst == "" {
				t.Fatal("ingress port absent")
			}
			cmd := exec.Command("nsenter", "-t", r.pid, "-n", exe, "-test.run=^TestDirectNamespaceClient$", "-test.v")
			cmd.Env = append(os.Environ(), "VWARD_DIRECT_CLIENT=1", "VWARD_DIRECT_CLIENT_NS="+r.ns, "VWARD_DIRECT_PROTO="+string(proto), "VWARD_DIRECT_SRC="+src, "VWARD_DIRECT_DST="+dst, "VWARD_DIRECT_NAME="+name, "VWARD_DIRECT_WANT="+want)
			if output, err := cmd.CombinedOutput(); err != nil {
				t.Fatal(string(output), err)
			}
		}
		for _, v6 := range []bool{false, true} {
			for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
				askIngress(a, v6, proto, "ads.example.test.", strconv.Itoa(dns.RcodeNameError))
				askIngress(a, v6, proto, "plain.example.test.", strconv.Itoa(dns.RcodeSuccess))
				askIngress(b, v6, proto, "plain.example.test.", "drop")
			}
		}
		if nativeCalls.Load() != 4 {
			t.Fatal("native requests", nativeCalls.Load())
		}
		token, _ := newReceiptToken()
		metrics, err := newStockIngressMetricsProxy(meter, f, token)
		if err != nil {
			t.Fatal(err)
		}
		if err = metrics.Start(ctx); err != nil {
			t.Fatal(err)
		}
		defer metrics.Shutdown(ctx)
		reportDir := metricsTestDir(t)
		release, err := publishReceipt(reportDir, metrics.Addr(proxy.ProtoUDP).String(), token)
		if err != nil {
			t.Fatal(err)
		}
		defer release()
		m, err := readReport(reportDir)
		if err != nil || m.Total != 8 || m.Blocked != 4 || m.UnknownTotal != 0 || len(m.Devices) != 1 || m.Devices[0] != (deviceMetrics{11, 8, 4}) {
			t.Fatal(m, err)
		}
	})
	t.Run("registry-renewal", func(t *testing.T) {
		testRegistryRenewalNamespace(t, a4, a.ifname, "vwardpeer0", a.pid, a.ns, a.src4, a.mac)
	})
	// A conflicting live L2 entry invalidates the previously corroborated
	// identity; it cannot inherit either v4 or other v6 device counters.
	run("ip", "-6", "neigh", "replace", a.src6, "lladdr", "02:00:00:00:00:99", "nud", "reachable", "dev", a.ifname)
	time.Sleep(2100 * time.Millisecond)
	if ok, id := gate(netip.MustParseAddr(a.src6), directTransportEvidence{index: idxA.Index}); ok || id != 0 {
		t.Fatal("contradictory live NDP identity admitted", ok, id)
	}
	// Use the very same isolated physical interfaces to prove that the local
	// stock relay is inaccessible directly from LAN peers. Native firmware
	// forwarding/cache/FQDN semantics are deliberately not asserted here.
	t.Run("stock-lan-relay", func(t *testing.T) {
		testStockLANRelayNamespace(t, a4, a.ifname, a.pid, a.ns, a.src4)
	})
}

func TestStockLANBypassClient(t *testing.T) {
	if os.Getenv("VWARD_STOCK_CLIENT") != "1" {
		t.Skip("client child only")
	}
	actual, err := os.Readlink("/proc/self/ns/net")
	if err != nil || actual == os.Getenv("VWARD_DIRECT_PARENT_NS") || actual != os.Getenv("VWARD_DIRECT_CLIENT_NS") {
		t.Fatal("wrong client namespace")
	}
	proto, src, dst := os.Getenv("VWARD_DIRECT_PROTO"), os.Getenv("VWARD_DIRECT_SRC"), os.Getenv("VWARD_DIRECT_DST")
	var local net.Addr = &net.UDPAddr{IP: net.ParseIP(src)}
	if proto == "tcp" {
		local = &net.TCPAddr{IP: net.ParseIP(src)}
	}
	c := &dns.Client{Net: proto, Timeout: 300 * time.Millisecond, Dialer: &net.Dialer{LocalAddr: local}}
	if reply, _, err := directNamespaceExchange(context.Background(), c, new(dns.Msg).SetQuestion("ordinary.test.", dns.TypeA), dst); err == nil || reply != nil {
		t.Fatalf("direct bypass reached stock relay: %v %v", reply, err)
	}
}

func testStockLANRelayNamespace(t *testing.T, address netip.Addr, iface, pid, ns, src string) {
	normal, vpn := &labOwnershipUpstream{answer: 10}, &labOwnershipUpstream{answer: 11}
	custom := func(u upstream.Upstream) *proxy.CustomUpstreamConfig {
		return proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
	}
	live := &frontLive{}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(normal), vpn: custom(vpn), expires: time.Now().Add(time.Minute)})
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	filter := &globalFilterController{state: globalFilterState{rules: rules, generation: "manual"}}
	token, _ := newReceiptToken()
	p, err := newFrontProxyAt(address, iface, 0, live, filter, token)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(ctx)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		endpoint := p.Addr(proto).String()
		ask := func(source netip.Addr, name string, qt uint16, want int) *dns.Msg {
			t.Helper()
			c := &dns.Client{Net: string(proto), Timeout: time.Second, Dialer: stockPreviewLocalDialer(source, string(proto))}
			r, _, err := directNamespaceExchange(ctx, c, new(dns.Msg).SetQuestion(name, qt), endpoint)
			if err != nil || r == nil || r.Rcode != want {
				t.Fatalf("%s %s %s: %v %v want=%d", source, proto, name, r, err, want)
			}
			return r
		}
		// A stock-like sender uses ordinary local route semantics; every
		// positive request below is unbound and uses a real locked listener.
		t.Logf("%s ordinary native-like local sender; firmware unverified", proto)
		for _, name := range []string{"ordinary.test.", "x.vpn.test."} {
			for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
				r := ask(address, name, qt, dns.RcodeSuccess)
				if len(r.Answer) == 0 {
					t.Fatal("missing answer", r)
				}
			}
		}
		ask(address, "ads.example.test.", dns.TypeA, dns.RcodeNameError)
		ask(address, "printer.home.arpa.", dns.TypeA, dns.RcodeRefused)
		ask(address, token+"."+filterStatsName, dns.TypeTXT, dns.RcodeRefused)
		// The LAN-bound socket's ordinary local-address sender is the only
		// end-to-end positive. Linux may not return replies to a loopback
		// source through a LAN-bound socket; it must never deliver an ordinary
		// answer to a different local source (whether refused or no wire).
		for _, source := range []netip.Addr{routerLoopback, netip.MustParseAddr("127.0.0.2")} {
			for _, q := range []struct {
				name string
				qt   uint16
			}{{"ordinary.test.", dns.TypeA}, {token + "." + filterStatsName, dns.TypeTXT}} {
				c := &dns.Client{Net: string(proto), Timeout: 300 * time.Millisecond, Dialer: stockPreviewLocalDialer(source, string(proto))}
				r, _, e := directNamespaceExchange(ctx, c, new(dns.Msg).SetQuestion(q.name, q.qt), endpoint)
				if e == nil && r != nil && r.Rcode != dns.RcodeRefused {
					t.Fatalf("unexpected local source admitted: %s %v %v", proto, source, r)
				}
			}
		}
		cmd := exec.Command("nsenter", "-t", pid, "-n", exe, "-test.run=^TestStockLANBypassClient$", "-test.v")
		cmd.Env = append(os.Environ(), "VWARD_STOCK_CLIENT=1", "VWARD_DIRECT_CLIENT_NS="+ns, "VWARD_DIRECT_PROTO="+string(proto), "VWARD_DIRECT_SRC="+src, "VWARD_DIRECT_DST="+endpoint)
		if output, err := cmd.CombinedOutput(); err != nil {
			t.Fatal(string(output), err)
		}
	}
	// Per-device identity is not proven. The existing production loopback
	// front still has its own token/stats tests, while a LAN-source stats
	// query above must be refused. Do not require a TCP/UDP reply to 127/8
	// through this LAN-bound diagnostic socket.
	if normal.calls.Load() != 4 || vpn.calls.Load() != 4 {
		t.Fatalf("upstream=%d/%d", normal.calls.Load(), vpn.calls.Load())
	}
	live.hold()
	c := &dns.Client{Net: "tcp", Timeout: time.Second, Dialer: stockPreviewLocalDialer(address, "tcp")}
	r, _, err := directNamespaceExchange(ctx, c, new(dns.Msg).SetQuestion("x.vpn.test.", dns.TypeA), p.Addr(proxy.ProtoTCP).String())
	if err != nil || r == nil || r.Rcode != dns.RcodeServerFailure || vpn.calls.Load() != 4 || normal.calls.Load() != 4 {
		t.Fatal("unverified route forwarded", r, err)
	}
	// The packaged preview calls precisely this bounded real-socket routine.
	// Exercise it with the isolated protected upstream, never a fake production
	// owner or a real firmware binding.
	live = &frontLive{}
	normal, vpn = &labOwnershipUpstream{answer: 10}, &labOwnershipUpstream{answer: 11}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(normal), vpn: custom(vpn), expires: time.Now().Add(time.Minute)})
	defer live.routes.close()
	res, err := runStockLANPreview(ctx, stockPreviewArgs{address: address, name: "x.vpn.test."}, iface, live, filter)
	if err != nil || len(res) != 4 || normal.calls.Load() != 0 || vpn.calls.Load() != 4 {
		t.Fatalf("%+v %v upstream=%d/%d", res, err, normal.calls.Load(), vpn.calls.Load())
	}
	for _, r := range res {
		if r.Rcode != dns.RcodeSuccess || r.Answers != 1 {
			t.Fatalf("%+v", r)
		}
	}
	// Production single-query local socket path, one explicit A/TCP query.
	live = &frontLive{}
	normal, vpn = &labOwnershipUpstream{answer: 10}, &labOwnershipUpstream{answer: 11}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(normal), vpn: custom(vpn), expires: time.Now().Add(time.Minute)})
	defer live.routes.close()
	scopeCtx, cancelScope := context.WithTimeout(ctx, 3*time.Second)
	defer cancelScope()
	single, err := runStockLANScopePreview(scopeCtx, stockPreviewArgs{address: address, name: "x.vpn.test.", qtype: dns.TypeA, transport: "tcp"}, iface, live, filter)
	if err != nil || single == nil || single.Rcode != dns.RcodeSuccess || len(single.Answer) != 1 || normal.calls.Load() != 0 || vpn.calls.Load() != 1 {
		t.Fatalf("single=%v err=%v upstream=%d/%d", single, err, normal.calls.Load(), vpn.calls.Load())
	}
}

// Exercise the real request handler over local TCP/UDP. The endpoint is an
// ephemeral, loopback-device-only socket, not configured at :53 or :65155. It accepts
// ONLY the expressly requested diagnostic name and the two address qtypes.
// A result is a resolver preview, not a native binding or a client route.
func runStockLANPreview(ctx context.Context, a stockPreviewArgs, dev string, live *frontLive, filter *globalFilterController) ([]stockPreviewQuery, error) {
	p, e := newFrontProxyAt(a.address, dev, 0, live, filter, "")
	if e != nil {
		return nil, e
	}
	handler := p.RequestHandler
	p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
		if r.Req == nil {
			return errors.New("missing preview question")
		}
		if len(r.Req.Question) != 1 || !strings.EqualFold(r.Req.Question[0].Name, a.name) || (r.Req.Question[0].Qtype != dns.TypeA && r.Req.Question[0].Qtype != dns.TypeAAAA) {
			r.Res = new(dns.Msg).SetRcode(r.Req, dns.RcodeRefused)
			return nil
		}
		return handler(p, r)
	}
	if e = p.Start(ctx); e != nil {
		return nil, e
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Shutdown(c)
	}()
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		ep, err := netip.ParseAddrPort(p.Addr(proto).String())
		if err != nil || ep.Addr().Unmap() != a.address || ep.Port() == 53 || ep.Port() == 65155 || ep.Port() == 0 {
			return nil, errors.New("unexpected preview listener endpoint")
		}
	}
	results := []stockPreviewQuery{}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			c := &dns.Client{Net: string(proto), Timeout: 3 * time.Second, Dialer: stockPreviewLocalDialer(a.address, string(proto))}
			q := new(dns.Msg).SetQuestion(a.name, qt)
			r, _, err := directNamespaceExchange(ctx, c, q, p.Addr(proto).String())
			if err != nil || r == nil || r.Id != q.Id || !matchesQuestion(r, q.Question[0]) {
				return results, errors.New("local relay query unverified")
			}
			results = append(results, stockPreviewQuery{Transport: string(proto), Type: dns.TypeToString[qt], Rcode: r.Rcode, Answers: len(r.Answer)})
		}
	}
	return results, nil
}
