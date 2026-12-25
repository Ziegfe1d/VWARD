package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestGlobalFilterRoutesRealDoHAndOrdinary(t *testing.T) {
	var calls atomic.Int32
	var fail atomic.Bool
	h := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		if fail.Load() {
			w.WriteHeader(503)
			return
		}
		b, e := io.ReadAll(io.LimitReader(r.Body, 65536))
		q := new(dns.Msg)
		if e != nil || q.Unpack(b) != nil || r.URL.Path != "/dns-query" || r.Method != "POST" {
			w.WriteHeader(400)
			return
		}
		ans := new(dns.Msg).SetReply(q)
		ans.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.IPv4(192, 0, 2, 99)}}
		b, _ = ans.Pack()
		w.Header().Set("Content-Type", "application/dns-message")
		w.Write(b)
	}))
	h.StartTLS()
	defer h.Close()
	roots := x509.NewCertPool()
	roots.AddCert(h.Certificate())
	dial := func(ctx context.Context, n, target string) (net.Conn, error) {
		if target != "192.0.2.9:443" {
			return nil, errors.New("incorrect TLS target")
		}
		return (&net.Dialer{}).DialContext(ctx, n, h.Listener.Addr().String())
	}
	dir := stageDir(t)
	cat, req, plan := filepath.Join(dir, "catalog"), filepath.Join(dir, "request"), filepath.Join(dir, "plan")
	if e := os.WriteFile(cat, []byte("VWARD_DOH_CATALOG_V1\t1\ns1\thttps://example.com/dns-query\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(req, []byte(`{"schema":1,"revision":1,"upstreams":[{"id":"s1","bootstrap":"192.0.2.9"}],"bindings":[{"id":"first","server":"s1","domains":["doh.test"]}]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := filtercmd.PrepareServicePlan([]string{"-catalog", cat, "-request", req, "-output", plan}); e != nil {
		t.Fatal(e)
	}
	selected, _, e := filtercmd.OpenServicePlan(plan, cat, validHost, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, dial)
	if e != nil {
		t.Fatal(e)
	}
	defer selected.Close()
	ordinary := &productAdUpstream{}
	vpn := &productAdUpstream{}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.other.test\nblock exact ads.doh.test\nblock exact ads.vpn.test\n"))
	token, _ := newReceiptToken()
	p, e := newGlobalProxy(routerLoopback, 0, []upstream.Upstream{ordinary}, []upstream.Upstream{vpn}, []string{"vpn.test"}, selected, rules, token, nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		c := &dns.Client{Net: string(proto), Timeout: 4 * time.Second}
		ask := func(s string, want int) *dns.Msg {
			q := new(dns.Msg).SetQuestion(s, dns.TypeA)
			r, _, e := c.Exchange(q, p.Addr(proto).String())
			if e != nil || r == nil || r.Rcode != want {
				t.Fatal(s, r, e)
			}
			return r
		}
		for _, name := range []string{"ads.other.test.", "ads.doh.test.", "ads.vpn.test."} {
			ask(name, dns.RcodeNameError)
		}
		ask("ordinary.other.test.", dns.RcodeSuccess)
		ask("regular.vpn.test.", dns.RcodeSuccess)
		r := ask("selected.doh.test.", dns.RcodeSuccess)
		if len(r.Answer) != 1 || r.Answer[0].(*dns.A).A.String() != "192.0.2.99" {
			t.Fatal(r)
		}
		fail.Store(true)
		ask("selected.doh.test.", dns.RcodeServerFailure)
		fail.Store(false)
	}
	for _, host := range []string{"router.", "device.local.", "printer.home.arpa.", "2.1.168.192.in-addr.arpa."} {
		r, _, e := (&dns.Client{Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(host, dns.TypeA), p.Addr(proxy.ProtoUDP).String())
		if e != nil || r.Rcode != dns.RcodeRefused {
			t.Fatal(host, r, e)
		}
	}
	if calls.Load() != 4 || ordinary.calls.Load() != 2 || vpn.calls.Load() != 2 {
		t.Fatal("wrong path or outbound block", calls.Load(), ordinary.calls.Load(), vpn.calls.Load())
	}
	// The private listener must reject unknown remote source even when the name is otherwise allowed.
	c := &dns.Client{Net: "tcp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 3)}}}
	r, _, e := c.Exchange(new(dns.Msg).SetQuestion("ordinary.other.test.", dns.TypeA), p.Addr(proxy.ProtoTCP).String())
	if e != nil || r.Rcode != dns.RcodeRefused || ordinary.calls.Load() != 2 {
		t.Fatal(r, e)
	}
	// Same shared filter, three actual upstream choices, failures and refused
	// local/non-loopback names. No special attribution from transport.
	r, _, e = (&dns.Client{Net: "tcp", Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(token+"."+filterStatsName, dns.TypeTXT), p.Addr(proxy.ProtoTCP).String())
	if e != nil || r == nil || len(r.Answer) != 1 {
		t.Fatal(r, e)
	}
	metrics, e := parseScopedOrGlobalStats(r.Answer[0].(*dns.TXT).Txt)
	if e != nil || metrics.Total != 14 || metrics.Blocked != 6 || metrics.UnknownTotal != 14 || metrics.UnknownBlocked != 6 || metrics.Identity != "unverified" || len(metrics.Devices) != 0 {
		t.Fatal(metrics, e)
	}
}
func TestGlobalAdmissionRejectsUnsafeEndpoints(t *testing.T) {
	for _, s := range []string{"127.0.0.1:53", "192.168.1.1:53", "0.0.0.0:53", "[::1]:53", "100.64.0.1:53", "192.0.2.1:53", "255.255.255.255:53", "8.8.8.8:0", "example.com:53"} {
		if _, e := parseGlobalPublicEndpoint(s); e == nil {
			t.Fatal(s)
		}
	}
	if _, e := parseGlobalPublicEndpoint("8.8.8.8:53"); e != nil {
		t.Fatal(e)
	}
}

// Actual ordinary upstream UDP with TCP truncation fallback, both transports
// use the product tunnelUpstream exchange logic with an isolated socket dialer.
func TestGlobalOrdinaryDNSWireAndGeneration(t *testing.T) {
	listener, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	udp, e := net.ListenPacket("udp4", listener.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer udp.Close()
	var ucount, tcount atomic.Int32
	handler := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		r := new(dns.Msg).SetReply(q)
		if _, ok := w.RemoteAddr().(*net.UDPAddr); ok {
			ucount.Add(1)
			r.Truncated = true
		} else {
			tcount.Add(1)
			r.Answer = []dns.RR{&dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.IPv4(8, 8, 4, 4)}}
		}
		w.WriteMsg(r)
	})
	us := &dns.Server{PacketConn: udp, Handler: handler}
	ts := &dns.Server{Listener: listener, Handler: handler}
	go us.ActivateAndServe()
	go ts.ActivateAndServe()
	defer us.Shutdown()
	defer ts.Shutdown()
	normal := newTunnelUpstream(listener.Addr().String(), (&net.Dialer{}).DialContext)
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.other.test\n"))
	token, _ := newReceiptToken()
	gen := strings.Repeat("a", 64)
	p, e := newGlobalProxy(routerLoopback, 0, []upstream.Upstream{normal}, nil, nil, nil, rules, token, nil, gen)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		c := &dns.Client{Net: string(proto), Timeout: 4 * time.Second}
		for _, name := range []string{"ads.other.test.", "ordinary.other.test."} {
			r, _, e := c.Exchange(new(dns.Msg).SetQuestion(name, dns.TypeA), p.Addr(proto).String())
			if e != nil || r == nil || name == "ads.other.test." && r.Rcode != dns.RcodeNameError || name == "ordinary.other.test." && r.Rcode != dns.RcodeSuccess {
				t.Fatal(r, e)
			}
		}
	}
	if ucount.Load() != 2 || tcount.Load() != 2 {
		t.Fatal(ucount.Load(), tcount.Load())
	}
	dir := metricsTestDir(t)
	done, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer done()
	m, e := readReport(dir)
	if e != nil || m.Scope != "global_listener" || m.Generation != gen || !m.Enabled || m.Total != 4 || m.Blocked != 2 || m.UnknownTotal != 4 || len(m.Devices) != 0 {
		t.Fatal(m, e)
	}
	// The global mode never accepts a wildcard listener, or a LAN address
	// without explicitly admitted direct inventory.
	for _, a := range []string{"0.0.0.0", "192.168.9.1", "127.0.0.2"} {
		if _, e = newGlobalProxy(netip.MustParseAddr(a), 0, []upstream.Upstream{normal}, nil, nil, nil, rules, token, nil); e == nil {
			t.Fatal(a)
		}
	}
}

func TestGlobalProtectedSnapshotAndLiveRevocation(t *testing.T) {
	d := stageDir(t)
	s := filepath.Join(d, "vpn-scope")
	if e := os.WriteFile(s, []byte("probe=a.vpn.test\nvpn.test\n"), 0600); e != nil {
		t.Fatal(e)
	}
	sha, e := globalFileSHA(s)
	if e != nil {
		t.Fatal(e)
	}
	manifest := filepath.Join(d, "routes")
	a := globalRouteArgs{ordinary: "8.8.8.8:53", ordinaryInterface: "wan0", vpnTunnel: "tun0", vpnScope: s}
	doc := globalRoutePolicy{Schema: 1, Expires: time.Now().Add(time.Hour).Unix(), Ordinary: a.ordinary, OrdinaryInterface: a.ordinaryInterface, VPNTunnel: a.vpnTunnel, VPNScopeSHA: sha, DoHPlanSHA: "none", DoHCatalogSHA: "none", DoHEgress: "none"}
	raw, _ := json.Marshal(doc)
	if e = os.WriteFile(manifest, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = loadGlobalGuard(manifest, globalRouteArgs{ordinary: a.ordinary, ordinaryInterface: a.ordinaryInterface}); e == nil {
		t.Fatal("omitted protected scope")
	}
	if _, e = loadGlobalGuard(filepath.Join(d, "missing"), a); e == nil {
		t.Fatal("missing manifest")
	}
	invalid := doc
	invalid.DoHPlanSHA = ""
	r, _ := json.Marshal(invalid)
	if e = os.WriteFile(manifest, r, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = loadGlobalGuard(manifest, a); e == nil {
		t.Fatal("implicit empty plan")
	}
	if e = os.WriteFile(manifest, raw, 0600); e != nil {
		t.Fatal(e)
	}
	g, e := loadGlobalGuard(manifest, a)
	if e != nil {
		t.Fatal(e)
	}
	normal, vpn := &productAdUpstream{}, &productAdUpstream{}
	p, e := newGuardedGlobalProxy(routerLoopback, 0, []upstream.Upstream{normal}, []upstream.Upstream{vpn}, []string{"vpn.test"}, nil, nil, "", nil, g, nil)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ask := func(host string, want int) {
		r, _, e := (&dns.Client{Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(host, dns.TypeA), p.Addr(proxy.ProtoUDP).String())
		if e != nil || r == nil || r.Rcode != want {
			t.Fatal(host, r, e)
		}
	}
	ask("plain.test.", dns.RcodeSuccess)
	ask("a.vpn.test.", dns.RcodeSuccess)
	// Same path, new bytes. The next bounded metadata observation must latch
	// failure without resolving protected or ordinary names through another path.
	if e = os.WriteFile(s, []byte("changed"), 0600); e != nil {
		t.Fatal(e)
	}
	time.Sleep(1100 * time.Millisecond)
	ask("a.vpn.test.", dns.RcodeServerFailure)
	ask("plain.test.", dns.RcodeServerFailure)
	if normal.calls.Load() != 1 || vpn.calls.Load() != 1 {
		t.Fatal("stale topology forwarded", normal.calls.Load(), vpn.calls.Load())
	}
	if e = os.WriteFile(s, []byte("probe=a.vpn.test\nvpn.test\n"), 0600); e != nil {
		t.Fatal(e)
	}
	ask("a.vpn.test.", dns.RcodeServerFailure)
}

func TestGlobalFilterOffAndNewConsentKeepsRoutes(t *testing.T) {
	d := stageDir(t)
	a := stageGen(t, d, "none", "ads.other.test\n")
	v, e := filterpack.SetIntent(d, "none", "on", a, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	filter := &globalFilterController{state: globalFilterState{generation: "off"}, store: d}
	if e = filter.refresh(); e != nil {
		t.Fatal(e)
	}
	ordinary, vpn := &productAdUpstream{}, &productAdUpstream{}
	token, _ := newReceiptToken()
	p, e := newGuardedGlobalProxy(routerLoopback, 0, []upstream.Upstream{ordinary}, []upstream.Upstream{vpn}, []string{"vpn.test"}, nil, filter.snapshot().rules, token, nil, nil, filter, a)
	if e != nil {
		t.Fatal(e)
	}
	ctx, stop := context.WithCancel(context.Background())
	defer stop()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	go filter.run(ctx)
	ask := func(host string, want int) {
		r, _, e := (&dns.Client{Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(host, dns.TypeA), p.Addr(proxy.ProtoUDP).String())
		if e != nil || r == nil || r.Rcode != want {
			t.Fatal(host, r, e)
		}
	}
	wait := func(g string) {
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			if filter.snapshot().generation == g {
				return
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatal("filter generation did not change", filter.snapshot().generation, g)
	}
	ask("ads.other.test.", dns.RcodeNameError)
	ask("plain.vpn.test.", dns.RcodeSuccess)
	v, e = filterpack.SetIntent(d, v.Revision, "off", "none", filterpack.Budget{})
	if e != nil {
		t.Fatal(e)
	}
	wait("off")
	ask("ads.other.test.", dns.RcodeSuccess)
	ask("plain.vpn.test.", dns.RcodeSuccess)
	b := stageGen(t, d, a, "ads.vpn.test\n")
	if filter.snapshot().generation != "off" {
		t.Fatal("unapproved stage active")
	}
	v, e = filterpack.SetIntent(d, v.Revision, "on", b, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	wait(b)
	ask("ads.vpn.test.", dns.RcodeNameError)
	ask("ads.other.test.", dns.RcodeSuccess)
	ask("plain.vpn.test.", dns.RcodeSuccess)
	if ordinary.calls.Load() != 2 || vpn.calls.Load() != 3 {
		t.Fatal(ordinary.calls.Load(), vpn.calls.Load())
	}
}

func TestGlobalStartRejectsReapprovedSameDigestAfterProbes(t *testing.T) {
	dir := stageDir(t)
	g := stageGen(t, dir, "none", "ads.other.test\n")
	a, err := filterpack.SetIntent(dir, "none", "on", g, stageBudget)
	if err != nil {
		t.Fatal(err)
	}
	f := &globalFilterController{store: dir}
	if err = f.activatePinned(a.Revision, g, stageBudget); err != nil {
		t.Fatal(err)
	}
	if !f.startConsentCurrent(a.Revision, g) {
		t.Fatal("original consent missing")
	}
	off, err := filterpack.SetIntent(dir, a.Revision, "off", "none", stageBudget)
	if err != nil {
		t.Fatal(err)
	}
	again, err := filterpack.SetIntent(dir, off.Revision, "on", g, stageBudget)
	if err != nil {
		t.Fatal(err)
	}
	if f.startConsentCurrent(a.Revision, g) || f.activatePinned(a.Revision, g, stageBudget) == nil {
		t.Fatal("an old start must not consume later consent merely because the pack hash matches")
	}
	if !f.startConsentCurrent(again.Revision, g) {
		t.Fatal("fresh reapproval not observed")
	}
}
