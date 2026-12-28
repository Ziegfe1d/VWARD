package adaptive

import (
	"context"
	"crypto/tls"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

func local(t *testing.T, code int) (*NetProber, func()) {
	t.Helper()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(code) }))
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p := NewProber(2*time.Second, "")
	p.Port = port
	p.Lookup = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
	return p, srv.Close
}

func needRoot(t *testing.T) {
	if os.Geteuid() != 0 {
		t.Skip("binding a socket to a device needs root")
	}
}

func TestProbeOverDevice(t *testing.T) {
	needRoot(t)
	p, done := local(t, 403)
	defer done()
	if r := p.Probe(context.Background(), "site.example.com", "lo"); r.Verdict != Open {
		t.Fatalf("an HTTP answer (403) means it opens: %+v", r)
	}
	p451, done451 := local(t, 451)
	defer done451()
	if r := p451.Probe(context.Background(), "site.example.com", "lo"); r.Verdict != Blocked {
		t.Fatalf("451 is a block: %+v", r)
	}
	l, _ := net.Listen("tcp4", "127.0.0.1:0")
	_, port, _ := net.SplitHostPort(l.Addr().String())
	l.Close()
	p.Port = port
	if r := p.Probe(context.Background(), "site.example.com", "lo"); r.Verdict != Blocked {
		t.Fatalf("a refused connection is a failure: %+v", r)
	}
}

func TestProbeUnknownWhenItCannotRun(t *testing.T) {
	p, done := local(t, 200)
	defer done()
	if r := p.Probe(context.Background(), "site.example.com", "nosuchdev0"); r.Verdict != Unknown {
		t.Fatalf("a missing device says nothing about the site: %+v", r)
	}
	p.Lookup = func(context.Context, string) ([]net.IP, error) { return nil, &net.DNSError{Err: "no such host"} }
	if r := p.Probe(context.Background(), "site.example.com", "lo"); r.Verdict != Unknown {
		t.Fatalf("no address says nothing about the site: %+v", r)
	}
}

// A redirect to a «not available in your region» page is a refusal (claude.ai → anthropic.com/
// app-unavailable-in-region stayed direct, owner 12.11.2026); an ordinary redirect opens.
func TestProbeRegionRedirect(t *testing.T) {
	needRoot(t)
	for _, c := range []struct {
		loc  string
		want Verdict
	}{{"https://www.anthropic.com/app-unavailable-in-region", Blocked}, {"https://www.example.com/en/", Open}} {
		loc := c.loc
		srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", loc)
			w.WriteHeader(302)
		}))
		_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
		p := NewProber(2*time.Second, "")
		p.Port = port
		p.Lookup = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("127.0.0.1")}, nil }
		if r := p.Probe(context.Background(), "claude.ai", "lo"); r.Verdict != c.want {
			t.Fatalf("302 to %s: %+v, want %v", loc, r, c.want)
		}
		srv.Close()
	}
}

func TestGeoBlockPage(t *testing.T) {
	for loc, want := range map[string]bool{
		"https://www.anthropic.com/app-unavailable-in-region": true,
		"/unsupported_country":                                true,
		"https://example.com/login?next=/":                    false,
		"https://www.google.com/":                             false,
	} {
		if GeoBlockPage(loc) != want {
			t.Fatalf("%s: want %v", loc, want)
		}
	}
}

// A name DNS answers with 0.0.0.0 is filtered (an advert): unknown, never a route.
func TestProbeDNSBlocked(t *testing.T) {
	needRoot(t)
	p, done := local(t, 200)
	defer done()
	p.Lookup = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.ParseIP("0.0.0.0")}, nil }
	if r := p.Probe(context.Background(), "ad.doubleclick.net", "lo"); r.Verdict != Unknown || r.Why != "dns blocked" {
		t.Fatalf("0.0.0.0: %+v", r)
	}
}

// A TLS alert proves a peer answered, not that the requested HTTPS name works.
func TestProbeNoApplicationProtocol(t *testing.T) {
	if _, err := net.InterfaceByName("lo"); err != nil {
		t.Skip("loopback interface unavailable in host sandbox; run in isolated guest")
	}
	const host = "example.com"
	ctx := context.Background()
	// The test certificate covers host. First exercise a server that speaks only
	// a protocol the probe does not offer.
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.TLS.ServerName != host || r.Host != host {
			t.Errorf("wrong SNI/Host for ordinary probe: %q, %q", r.TLS.ServerName, r.Host)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer srv.Close()
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: srv.TLS.Certificates, NextProtos: []string{"vward-fixture-unoffered"}})
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		for {
			c, err := listener.Accept()
			if err != nil {
				return
			}
			c.(*tls.Conn).Handshake()
			c.Close()
		}
	}()
	_, port, _ := net.SplitHostPort(listener.Addr().String())
	p := NewProber(2*time.Second, "")
	p.Port = port
	p.Lookup = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.IPv4(127, 0, 0, 1)}, nil }
	if r := p.Probe(ctx, host, "lo"); r.Verdict != Unknown || r.Why != "tls: no application protocol" {
		t.Errorf("the TLS alert alone does not confirm HTTPS: %+v", r)
	}
	cfg := DefaultConfig()
	cfg.WanDev, cfg.TunnelDev = "lo", ""
	if r := New(cfg, p).Check(ctx, host); r.Outcome != ProbeUnknown {
		t.Errorf("direct service status misclassified the TLS alert: %+v", r)
	}
	// With two earlier positive direct checks, a third alert still must not
	// retire the existing route.
	// Without the explicit local DNS prerequisite, the old streak must be held.
	blocked := &Owned{Names: map[string]*Name{host: {Streak: 2}}}
	remove, events := Reconcile(ctx, blocked, p, "lo", DefaultReconcile(), time.Now())
	if len(remove) != 0 || len(events) != 1 || events[0].Event != "LOCAL_DNS_HOLD" || blocked.Names[host].Streak != 2 || !blocked.Names[host].LocalDNSHold {
		t.Fatalf("unverified local DNS changed route eligibility: remove=%v events=%v", remove, events)
	}
	// A separate healthy, explicit local resolver provides deterministic A/AAAA
	// proof; the HTTPS probe still uses the original loopback lookup fixture.
	pc, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer pc.Close()
	if err := pc.SetDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	go func() {
		buf := make([]byte, 4096)
		for i := 0; i < 2; i++ {
			n, addr, err := pc.ReadFrom(buf)
			if err != nil {
				return
			}
			pc.WriteTo(localAnswer(buf[:n], "healthy"), addr)
		}
	}()
	p.localDNSTarget = pc.LocalAddr().String()
	owned := &Owned{Names: map[string]*Name{host: {Streak: 2}}}
	remove, events = Reconcile(ctx, owned, p, "lo", DefaultReconcile(), time.Now())
	if len(remove) != 0 || len(events) != 1 || events[0].Event != "DIRECT_UNKNOWN" || owned.Names[host].Streak != 0 {
		t.Errorf("TLS alert removed or confirmed an existing route: remove=%v events=%v", remove, events)
	}
	// The same lookup and expected name with a compatible local listener do
	// get a genuine HTTP answer and keep the ordinary positive verdict.
	_, p.Port, _ = net.SplitHostPort(srv.Listener.Addr().String())
	if r := New(cfg, p).Check(ctx, host); r.Outcome != DirectOK || r.Why != "http 204" {
		t.Errorf("verified HTTP positive changed: %+v", r)
	}
}

func TestWANFunctionUsesItsOwnDNSAndRequestPath(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.RequestURI() == "/test-video?part=1" {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		w.WriteHeader(http.StatusNotFound)
	}))
	defer server.Close()
	_, port, err := net.SplitHostPort(server.Listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	p := NewProber(time.Second, "")
	p.Port = port
	p.Lookup = func(context.Context, string) ([]net.IP, error) {
		t.Error("functional probe used the router's resolver")
		return nil, nil
	}
	var calls int
	p.ViaLookup = func(_ context.Context, host, dev string) []net.IP {
		calls++
		if host != "example.com" || dev != "lo" {
			t.Errorf("unexpected lookup %s via %s", host, dev)
		}
		return []net.IP{net.IPv4(127, 0, 0, 1)}
	}
	if result := p.ProbeWANFunction(context.Background(), "example.com", "lo", "/test-video?part=1"); !serviceResponds(result) {
		t.Fatalf("functional path failed: %+v", result)
	}
	if result := p.ProbeWANFunction(context.Background(), "example.com", "lo", "//example.net"); result.Verdict != Unknown || calls != 1 {
		t.Fatalf("invalid path probed: %+v, calls=%d", result, calls)
	}
}

func TestBackgroundProbeLimitsIncomingTLS(t *testing.T) {
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Location", "https://example.com/"+strings.Repeat("x", 200<<10))
		w.WriteHeader(http.StatusFound)
	}))
	defer srv.Close()
	_, port, _ := net.SplitHostPort(srv.Listener.Addr().String())
	p := NewProber(3*time.Second, "")
	p.Port = port
	p.Lookup = func(context.Context, string) ([]net.IP, error) { return []net.IP{net.IPv4(127, 0, 0, 1)}, nil }
	control := p.probeAt(context.Background(), "site.example.com", "", "/", []net.IP{net.IPv4(127, 0, 0, 1)})
	if control.Verdict != Open || !strings.Contains(control.Why, "http 302") {
		t.Fatalf("unlimited positive control failed: %+v", control)
	}
	p.ReceiveLimit = 96 << 10
	// This tests the real HTTPS reader on loopback, not native interface
	// admission (the surrounding host sandbox may deny NETLINK_ROUTE).
	got := p.probeAt(context.Background(), "site.example.com", "", "/", []net.IP{net.IPv4(127, 0, 0, 1)})
	if got.Verdict != Unknown || !strings.Contains(got.Why, "background byte budget") {
		t.Fatalf("oversized TLS data accepted: %+v", got)
	}
}
