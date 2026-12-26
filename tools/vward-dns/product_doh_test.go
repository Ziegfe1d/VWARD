package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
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
	"github.com/miekg/dns"
)

func TestPackagedDoHPlanEntry(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "doh")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	catalog := filepath.Join(dir, "catalog")
	request := filepath.Join(dir, "request")
	scope := filepath.Join(dir, "scope")
	const two = "VWARD_DOH_CATALOG_V1\t2\ns1\thttps://one.ab.test/one-private/dns-query\ns2\thttps://two.ab.test/two-private/dns-query\n"
	write := func(path, value string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(value), 0600); err != nil {
			t.Fatal(err)
		}
	}
	write(scope, "probe=one.ab.test\nab.test\n")
	for _, n := range []int{1, 2} {
		t.Run(fmt.Sprint(n), func(t *testing.T) {
			plan := filepath.Join(dir, fmt.Sprintf("plan-%d", n))
			raw, bootstraps, bindings := two, "{\"id\":\"s1\",\"bootstrap\":\"192.0.2.1\"}", "{\"id\":\"first\",\"server\":\"s1\",\"domains\":[\"one.ab.test\"]}"
			if n == 1 {
				raw = strings.TrimSuffix(two, "s2\thttps://two.ab.test/two-private/dns-query\n")
			} else {
				bootstraps += ",{\"id\":\"s2\",\"bootstrap\":\"192.0.2.2\"}"
				bindings += ",{\"id\":\"second\",\"server\":\"s2\",\"domains\":[\"two.ab.test\"]}"
			}
			write(catalog, raw)
			write(request, fmt.Sprintf(`{"schema":1,"revision":2,"upstreams":[%s],"bindings":[%s]}`, bootstraps, bindings))
			if err := run([]string{"prepare-service-plan", "-catalog", catalog, "-request", request, "-output", plan}); err != nil {
				t.Fatal(err)
			}
			args := []string{"doh-plan-check", "-service-plan", plan, "-service-catalog", catalog, "-scope", scope}
			if err := run(args); err != nil {
				t.Fatalf("valid exact plan: %v", err)
			}
			write(catalog, strings.Replace(raw, "one-private", "changed-private", 1))
			if err := run(args); err == nil || strings.Contains(err.Error(), "changed-private") {
				t.Fatalf("stale plan accepted or private endpoint published: %v", err)
			}
			write(catalog, raw)
			write(scope, "probe=by.test\nby.test\n")
			if err := run(args); err == nil {
				t.Fatal("DoH plan expanded the admitted scope")
			}
			write(scope, "probe=one.ab.test\nab.test\n")
		})
	}
	if err := run([]string{"doh-plan-check", "-scope", scope}); err != nil {
		t.Fatalf("unconfigured resolver cannot report zero bindings: %v", err)
	}
}

func TestPackagedDoHLiveTLSAndFilter(t *testing.T) { standaloneDoHTLS(t, false) }

// Bridges the ordinary authenticated CGI's *pending* choices into an
// independently supplied test-only listener scope. Not a native admission.
func TestCGIPendingChoiceFeedsIsolatedTLS(t *testing.T) {
	for _, tool := range []string{"python3", "jq", "sh"} {
		if _, err := exec.LookPath(tool); err != nil {
			t.Skip("CGI dependency missing", tool)
		}
	}
	standaloneDoHTLS(t, true)
}

func standaloneDoHTLS(t *testing.T, cgi bool) {
	type endpoint struct {
		server   *httptest.Server
		calls    atomic.Int32
		fail     atomic.Bool
		negative atomic.Bool
	}
	mk := func(id int, wantPath string) *endpoint {
		ep := &endpoint{}
		ep.server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ep.calls.Add(1)
			if r.Method != "POST" || r.URL.Path != wantPath || r.Header.Get("Content-Type") != "application/dns-message" {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			if ep.fail.Load() {
				w.WriteHeader(http.StatusServiceUnavailable)
				return
			}
			data, e := io.ReadAll(io.LimitReader(r.Body, 65536))
			q := new(dns.Msg)
			if e != nil || q.Unpack(data) != nil || q.Id != 0 || len(q.Question) != 1 {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			answer := new(dns.Msg).SetReply(q)
			if ep.negative.Load() {
				answer.Rcode = dns.RcodeNameError
				data, e = answer.Pack()
				if e != nil {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				w.Header().Set("Content-Type", "application/dns-message")
				_, _ = w.Write(data)
				return
			}
			hdr := dns.RR_Header{Name: q.Question[0].Name, Rrtype: q.Question[0].Qtype, Class: dns.ClassINET}
			if q.Question[0].Qtype == dns.TypeA {
				answer.Answer = []dns.RR{&dns.A{Hdr: hdr, A: net.IPv4(192, 0, 2, byte(id))}}
			} else {
				answer.Answer = []dns.RR{&dns.AAAA{Hdr: hdr, AAAA: net.ParseIP(fmt.Sprintf("2001:db8::%x", id))}}
			}
			data, e = answer.Pack()
			if e != nil {
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/dns-message")
			_, _ = w.Write(data)
		}))
		ep.server.EnableHTTP2 = true
		ep.server.StartTLS()
		t.Cleanup(ep.server.Close)
		return ep
	}
	first, second := mk(1, "/one-private/dns-query"), mk(2, "/two-private/dns-query")
	roots := x509.NewCertPool()
	roots.AddCert(first.server.Certificate())
	roots.AddCert(second.server.Certificate())
	dial := func(ctx context.Context, network, target string) (net.Conn, error) {
		var addr string
		switch target {
		case "192.0.2.1:443":
			addr = first.server.Listener.Addr().String()
		case "192.0.2.2:443":
			addr = second.server.Listener.Addr().String()
		default:
			return nil, errors.New("unexpected stand target")
		}
		return (&net.Dialer{}).DialContext(ctx, network, addr)
	}
	d := filepath.Join(t.TempDir(), "doh")
	if err := os.Mkdir(d, 0700); err != nil {
		t.Fatal(err)
	}
	catalog, request, plan, rules := filepath.Join(d, "catalog"), filepath.Join(d, "request"), filepath.Join(d, "plan"), filepath.Join(d, "rules")
	save := func(f, s string) {
		t.Helper()
		if err := os.WriteFile(f, []byte(s), 0600); err != nil {
			t.Fatal(err)
		}
	}
	if cgi {
		script := filepath.Join("..", "..", "tests", "repository", "check-doh-production-intent.py")
		if msg, e := exec.Command("python3", script, "--isolated-plan-fixture", d).CombinedOutput(); e != nil {
			t.Fatalf("product CGI fixture: %v: %s", e, msg)
		}
	} else {
		save(catalog, "VWARD_DOH_CATALOG_V1\t2\ns1\thttps://example.com/one-private/dns-query\ns2\thttps://example.com/two-private/dns-query\n")
		save(request, `{"schema":1,"revision":2,"upstreams":[{"id":"s1","bootstrap":"192.0.2.1"},{"id":"s2","bootstrap":"192.0.2.2"}],"bindings":[{"id":"first","server":"s1","domains":["one.ab.test"]},{"id":"second","server":"s2","domains":["two.ab.test"]}]}`)
	}
	save(rules, "block suffix ads.ab.test\nblock exact ads.one.ab.test\nblock exact ads.two.ab.test\n")
	if err := run([]string{"prepare-service-plan", "-catalog", catalog, "-request", request, "-output", plan}); err != nil {
		t.Fatal(err)
	}
	var scoped *filtercmd.ServicePlan
	var n int
	var err error
	if cgi {
		// Use the ordinary product compiler, from exact persisted CGI files. Only
		// the existing route boundary and bound bootstrap lookup are stand inputs.
		scoped, n, err = filtercmd.OpenIntentServicePlan(filepath.Join(d, "intent"), catalog, filepath.Join(d, "inventory"), func(name string) bool { return inScope(name, []string{"ab.test"}) }, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, dial, func(host string) (netip.Addr, error) {
			switch host {
			case "one.example.com":
				return netip.MustParseAddr("192.0.2.1"), nil
			case "two.example.com":
				return netip.MustParseAddr("192.0.2.2"), nil
			}
			return netip.Addr{}, errors.New("unexpected bootstrap host")
		})
	} else {
		scoped, n, err = openScopedDoH(plan, catalog, []string{"ab.test"}, dial, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots})
	}
	if err != nil || n != 2 {
		t.Fatalf("two scopes: %d %v", n, err)
	}
	defer scoped.Close()
	policy, err := loadProductFilter(rules)
	if err != nil {
		t.Fatal(err)
	}
	ordinary := &testUpstream{}
	p, err := newProxyWithServicePlan(routerLoopback, 0, []upstream.Upstream{ordinary}, []string{"ab.test"}, "", policy, scoped)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(ctx)
	ask := func(host string, qt uint16, transport proxy.Proto, want, server int) {
		t.Helper()
		c := &dns.Client{Net: string(transport), Timeout: 4 * time.Second}
		q := new(dns.Msg).SetQuestion(host, qt)
		r, _, e := c.Exchange(q, p.Addr(transport).String())
		if e != nil || r == nil || r.Rcode != want || r.Id != q.Id {
			t.Fatalf("%s %s type %d: want %d got %v %v", host, transport, qt, want, r, e)
		}
		if want != dns.RcodeSuccess && len(r.Answer) > 0 {
			t.Fatal("failed response includes an address")
		}
		if server != 0 {
			if len(r.Answer) != 1 {
				t.Fatalf("selected resolver did not return one address: %v", r)
			}
			if qt == dns.TypeA && r.Answer[0].(*dns.A).A.String() != fmt.Sprintf("192.0.2.%d", server) ||
				qt == dns.TypeAAAA && r.Answer[0].(*dns.AAAA).AAAA.String() != fmt.Sprintf("2001:db8::%x", server) {
				t.Fatalf("answer from a different upstream: %v", r)
			}
		}
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			ask("one.ab.test.", qt, proto, 0, 1)
			ask("two.ab.test.", qt, proto, 0, 2)
			ask("plain.ab.test.", qt, proto, 0, 0)
			ask("ads.one.ab.test.", qt, proto, 3, 0)
			ask("ads.two.ab.test.", qt, proto, 3, 0)
			ask("ads.ab.test.", qt, proto, 3, 0)
		}
	}
	if first.calls.Load() != 4 || second.calls.Load() != 4 || ordinary.exchanges.Load() != 4 {
		t.Fatal("protected blocks reached an upstream")
	}
	first.fail.Store(true)
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		ask("one.ab.test.", dns.TypeA, proto, 2, 0)
	}
	if first.calls.Load() != 6 || second.calls.Load() != 4 || ordinary.exchanges.Load() != 4 {
		t.Fatal("selected DoH failure sent to a different DNS path")
	}
	first.fail.Store(false)
	ask("one.ab.test.", dns.TypeAAAA, proxy.ProtoTCP, 0, 1)
	untrusted, _, err := openScopedDoH(plan, catalog, []string{"ab.test"}, dial, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: x509.NewCertPool()})
	if err != nil {
		t.Fatal(err)
	}
	defer untrusted.Close()
	rejected, err := newProxyWithServicePlan(routerLoopback, 0, []upstream.Upstream{ordinary}, []string{"ab.test"}, "", policy, untrusted)
	if err != nil {
		t.Fatal(err)
	}
	if err = rejected.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer rejected.Shutdown(ctx)
	q := new(dns.Msg).SetQuestion("one.ab.test.", dns.TypeA)
	reply, _, e := (&dns.Client{Timeout: 4 * time.Second}).Exchange(q, rejected.Addr(proxy.ProtoUDP).String())
	if e != nil || reply == nil || reply.Rcode != dns.RcodeServerFailure || ordinary.exchanges.Load() != 4 {
		t.Fatalf("untrusted certificate did not fail closed: %v %v", reply, e)
	}

	// The health producer probes each selected service independently via TLS,
	// with no mutation and no ordinary DNS queries. A failed endpoint must
	// not contaminate the health of its neighbor or be marked client-proof.
	first.fail.Store(true)
	one, e := scoped.ProbeService("first")
	if e != nil || one.Healthy || one.ClientPathVerified || len(one.Plan) != 64 {
		t.Fatalf("first health: %+v %v", one, e)
	}
	two, e := scoped.ProbeService("second")
	if e != nil || !two.Healthy || two.ClientPathVerified || two.Plan != one.Plan || two.Server == one.Server || (cgi && (one.IntentGeneration != 2 || one.Mode != "auto" || two.Mode != "wait")) {
		t.Fatalf("second health: %+v %v", two, e)
	}
	first.fail.Store(false)
	recovered, e := scoped.ProbeService("first")
	if e != nil || !recovered.Healthy || recovered.Plan != one.Plan || ordinary.exchanges.Load() != 4 {
		t.Fatalf("recovery health: %+v %v", recovered, e)
	}
	if _, e = scoped.ProbeService("not-selected"); e == nil {
		t.Fatal("unknown service probed")
	}
	// Authenticated local split health checks the selected DoH directly.
	token, _ := newReceiptToken()
	nonce, _ := splitNonce()
	sq := new(dns.Msg).SetQuestion(splitQName(token, nonce, 0), dns.TypeTXT)
	sm := answerSplit(sq.Question[0], sq, routerLoopback, token, "one.ab.test.", []string{"ab.test"}, policy, scoped, []upstream.Upstream{ordinary}, new(splitHealthGate))
	if result, err := verifySplitAnswer(token, nonce, 0, sq, sm); err != nil || result != "allowed;fresh_upstream=yes" || ordinary.exchanges.Load() != 4 {
		t.Fatalf("DoH split health: %s %v", result, err)
	}

	if cgi {
		intent, inv := filepath.Join(d, "intent"), filepath.Join(d, "inventory")
		eligible := func(name string) bool { return inScope(name, []string{"ab.test"}) }
		active := filtercmd.NewSuspendedServicePlan()
		defer active.Close()
		build := func() (*filtercmd.ServicePlan, error) {
			p, _, e := filtercmd.OpenIntentServicePlan(intent, catalog, inv, eligible, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots}, dial, func(host string) (netip.Addr, error) {
				switch host {
				case "one.example.com":
					return netip.MustParseAddr("192.0.2.1"), nil
				case "two.example.com":
					return netip.MustParseAddr("192.0.2.2"), nil
				}
				return netip.Addr{}, errors.New("bad bootstrap")
			})
			return p, e
		}
		selection := func() (string, error) { return filtercmd.SavedIntentSelection(intent, catalog, inv, eligible) }
		r := &dohPilotRuntime{dir: d, live: active, build: build, selection: selection}
		r.poll()
		if active.Selection() != "" {
			t.Fatal("intent applied without stock approval")
		}
		start, e := processIdentity(os.Getpid())
		if e != nil {
			t.Fatal(e)
		}
		approve := func() string {
			t.Helper()
			h, e := selection()
			if e != nil {
				t.Fatal(e)
			}
			save(filepath.Join(d, "doh-approved"), fmt.Sprintf("%s %s %s %s\n", pidText(), start, strconv.FormatInt(time.Now().Unix(), 10), h))
			return h
		}
		dyn, e := newProxyWithServicePlan(routerLoopback, 0, []upstream.Upstream{ordinary}, []string{"ab.test"}, "", policy, active)
		if e != nil {
			t.Fatal(e)
		}
		if e = dyn.Start(ctx); e != nil {
			t.Fatal(e)
		}
		defer dyn.Shutdown(ctx)
		asks := func(host string, qt uint16) (*dns.Msg, error) {
			q := new(dns.Msg).SetQuestion(host, qt)
			m, _, e := (&dns.Client{Timeout: 4 * time.Second}).Exchange(q, dyn.Addr(proxy.ProtoUDP).String())
			return m, e
		}
		fBefore, sBefore, oBefore := first.calls.Load(), second.calls.Load(), ordinary.exchanges.Load()
		for host, want := range map[string]int{"ads.one.ab.test.": dns.RcodeNameError, "one.ab.test.": dns.RcodeServerFailure} {
			m, e := asks(host, dns.TypeA)
			if e != nil || m == nil || m.Rcode != want {
				t.Fatalf("restart hold failed %s: %v %v", host, m, e)
			}
		}
		if first.calls.Load() != fBefore || second.calls.Load() != sBefore || ordinary.exchanges.Load() != oBefore {
			t.Fatal("restart hold leaked outbound DNS")
		}
		old := approve()
		r.poll()
		if active.Selection() != old {
			t.Fatal("approved intent not activated")
		}
		f0, s0, o0 := first.calls.Load(), second.calls.Load(), ordinary.exchanges.Load()
		var wg sync.WaitGroup
		errch := make(chan error, 40)
		for i := 0; i < 20; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for _, h := range []string{"ads.one.ab.test.", "one.ab.test."} {
					m, e := asks(h, dns.TypeA)
					if e != nil || m == nil || h == "ads.one.ab.test." && m.Rcode != dns.RcodeNameError || h == "one.ab.test." && (len(m.Answer) != 1 || m.Answer[0].(*dns.A).A.String() != "192.0.2.1") {
						errch <- fmt.Errorf("%s %v %v", h, m, e)
					}
				}
			}()
		}
		wg.Wait()
		close(errch)
		for er := range errch {
			t.Fatal(er)
		}
		if first.calls.Load()-f0 != 20 || second.calls.Load() != s0 || ordinary.exchanges.Load() != o0 {
			t.Fatal("filter or selected route leaked outside selected endpoint")
		}
		// A crash or interrupted tmpfs write can lose the applied receipt
		// while the exact selected generation remains in memory. An ACK
		// may only be recovered through a current PID-bound approval and
		// fresh proof of all the selected endpoints, not an ordinary query.
		ack := filepath.Join(d, "doh-applied")
		guard := filepath.Join(d, "doh-hold")
		wantAck := fmt.Sprintf("%s %s %s\n", pidText(), start, old)
		for _, path := range []string{ack, guard, filepath.Join(d, "doh-approved")} {
			if e := os.Remove(path); e != nil {
				t.Fatal(e)
			}
		}
		notAck := func() {
			t.Helper()
			if _, e := os.Stat(ack); !os.IsNotExist(e) {
				t.Fatal("unproved applied ACK", e)
			}
			if active.Selection() != old || ordinary.exchanges.Load() != o0 {
				t.Fatal("receipt recovery changed live selection or ordinary path")
			}
		}
		r.nextTry = time.Time{}
		r.poll()
		notAck() // missing fresh approval
		approve()
		second.fail.Store(true) // one of two selected endpoints unavailable
		r.poll()
		notAck()
		second.fail.Store(false)
		rawIntent, e := os.ReadFile(intent)
		if e != nil {
			t.Fatal(e)
		}
		save(intent, "VWARD_DOH_INTENT_V1\t99\nfirst\ts2\twait\nsecond\ts1\twait\n")
		r.nextTry = time.Time{}
		r.poll()
		notAck() // approved digest no longer matches desired bytes
		if e := os.WriteFile(intent, rawIntent, 0600); e != nil {
			t.Fatal(e)
		}
		approve()
		r.nextTry = time.Time{}
		r.poll()
		if raw, e := os.ReadFile(ack); e != nil || string(raw) != wantAck {
			t.Fatalf("valid exact live selection did not restore applied ACK: %q %v", raw, e)
		}
		if raw, e := os.ReadFile(guard); e != nil || string(raw) != "hold\n" {
			t.Fatalf("restart guard not restored: %q %v", raw, e)
		}
		if active.Selection() != old || ordinary.exchanges.Load() != o0 {
			t.Fatal("valid ACK recovery changed live DNS")
		}
		save(intent, "VWARD_DOH_INTENT_V1\t3\nfirst\ts2\tauto\nsecond\ts1\twait\n")
		next := approve()
		first.fail.Store(true)
		r.poll()
		if active.Selection() != old {
			t.Fatal("failed candidate replaced last-known-good")
		}
		first.fail.Store(false)
		r.nextTry = time.Time{}
		r.poll()
		if active.Selection() != next {
			t.Fatal("healthy recovered candidate not atomically activated")
		}
		m, e := asks("one.ab.test.", dns.TypeA)
		if e != nil || m == nil || len(m.Answer) != 1 || m.Answer[0].(*dns.A).A.String() != "192.0.2.2" || ordinary.exchanges.Load() != o0 {
			t.Fatal("updated assignment not used", m, e)
		}
		// A stale receipt for the prior complete scope cannot silently expand or clear it.
		save(intent, "VWARD_DOH_INTENT_V1\t4\nunknown\ts2\tauto\n")
		if _, e = selection(); e == nil {
			t.Fatal("unknown service admitted")
		}
		r.poll()
		if active.Selection() != next {
			t.Fatal("invalid intent changed running scope")
		}
		save(intent, "VWARD_DOH_INTENT_V1\t5\n")
		cleared := approve()
		r.poll()
		if active.Selection() != cleared || active.Select("one.ab.test.") != nil {
			t.Fatal("explicit clear did not restore existing scoped ordinary resolver")
		}

		// Real DNS/TLS data path with a separate simulated, admitted tunnel
		// resolver. The default resolver remains a distinct leakage control.
		fallbackOrdinary := &testUpstream{}
		r.ordinary = fallbackOrdinary
		r.allowed = func(name string) bool { return !policy.BlocksQuery(name) }
		clock := time.Now()
		r.now = func() time.Time { return clock }
		leaseValid := true
		r.lease = func(sel string) time.Time {
			if leaseValid && sel != "" {
				return time.Now().Add(90 * time.Second)
			}
			return time.Time{}
		}
		tick := func() { clock = clock.Add(30 * time.Second); r.pollFallback() }
		wantReport := func(want string) {
			t.Helper()
			raw, e := os.ReadFile(filepath.Join(r.dir, "doh-dns-fallback"))
			if want == "" {
				if !os.IsNotExist(e) {
					t.Fatalf("unexpected observation %s %v", raw, e)
				}
				return
			}
			var v fallbackReport
			if e != nil || json.Unmarshal(raw, &v) != nil || len(v.States) != 1 || v.States["first"] != want || v.Selection != active.Selection() || v.NativeRouteChanged || v.Until <= time.Now().Unix() || v.Until > time.Now().Unix()+60 {
				t.Fatalf("invalid observation %s %v", raw, e)
			}
		}
		wantIP := func(host, ip string) {
			t.Helper()
			m, e := asks(host, dns.TypeA)
			if e != nil || m == nil || len(m.Answer) != 1 || m.Answer[0].(*dns.A).A.String() != ip {
				t.Fatalf("%s want %s: %v %v", host, ip, m, e)
			}
		}
		wantFail := func(host string) {
			t.Helper()
			m, e := asks(host, dns.TypeA)
			if e != nil || m == nil || m.Rcode != dns.RcodeServerFailure || len(m.Answer) != 0 {
				t.Fatalf("%s should wait: %v %v", host, m, e)
			}
		}
		save(intent, "VWARD_DOH_INTENT_V1\t6\nfirst\ts2\tvpn\nsecond\ts1\twait\n")
		vpnSelection := approve()
		r.poll()
		if active.Selection() != vpnSelection {
			t.Fatal("VPN fallback configuration not selected")
		}
		first.fail.Store(true)
		second.fail.Store(true)
		defaultCount := ordinary.exchanges.Load()
		tick()
		wantFail("one.ab.test.")
		tick()
		wantFail("one.ab.test.")
		tick()
		fcount, scount := first.calls.Load(), second.calls.Load()
		before := fallbackOrdinary.exchanges.Load()
		wantIP("one.ab.test.", "203.0.113.8")
		wantReport("vpn_dns")
		if fallbackOrdinary.exchanges.Load() != before+1 || first.calls.Load() != fcount || second.calls.Load() != scount {
			t.Fatal("fallback used other upstream")
		}
		before = fallbackOrdinary.exchanges.Load()
		wantFail("two.ab.test.")
		m, e = asks("ads.one.ab.test.", dns.TypeA)
		if e != nil || m == nil || m.Rcode != dns.RcodeNameError || fallbackOrdinary.exchanges.Load() != before {
			t.Fatal("Wait or filter sent ordinary fallback")
		}
		leaseValid = false
		tick()
		wantReport("")
		wantFail("one.ab.test.")
		leaseValid = true
		tick()
		tick()
		tick()
		wantIP("one.ab.test.", "203.0.113.8")
		second.fail.Store(false)
		second.negative.Store(true)
		tick()
		tick()
		tick()
		wantIP("one.ab.test.", "203.0.113.8")
		second.negative.Store(false)
		tick()
		wantIP("one.ab.test.", "203.0.113.8")
		tick()
		wantIP("one.ab.test.", "203.0.113.8")
		tick()
		wantIP("one.ab.test.", "192.0.2.2")
		wantReport("doh")
		if ordinary.exchanges.Load() != defaultCount {
			t.Fatal("default DNS leaked during failure/recovery")
		}
		first.fail.Store(false)
		// Switching to Auto while a DoH plan is already active cannot invent
		// an ordinary pre-DoH origin. Three failures remain held.
		save(intent, "VWARD_DOH_INTENT_V1\t7\nfirst\ts2\tauto\nsecond\ts1\twait\n")
		approve()
		r.poll()
		if r.origins["first"] {
			t.Fatal("prior DoH was mistaken for ordinary origin")
		}
		second.fail.Store(true)
		tick()
		tick()
		tick()
		wantFail("one.ab.test.")
		second.fail.Store(false)
		// A genuine explicit clear reinstates the existing ordinary path. The
		// observed bound ordinary resolver then gives Auto a valid DNS origin.
		save(intent, "VWARD_DOH_INTENT_V1\t8\n")
		approve()
		r.poll()
		save(intent, "VWARD_DOH_INTENT_V1\t9\nfirst\ts2\tauto\nsecond\ts1\twait\n")
		approve()
		r.poll()
		if !r.origins["first"] {
			t.Fatal("verified pre-DoH DNS path origin was not recorded")
		}
		second.fail.Store(true)
		tick()
		tick()
		tick()
		wantIP("one.ab.test.", "203.0.113.8")
		fallbackOrdinary.failed.Store(true)
		tick()
		wantFail("one.ab.test.")
		fallbackOrdinary.failed.Store(false)
		second.fail.Store(false)
		// The actual stock front resolver: every scenario uses the selected TLS
		// endpoint and two separate ordinary resolver fixtures. Native receipts
		// are test-only, same policy digest across the pre-selection and current
		// scope, not router/client evidence.
		for _, scenario := range []struct {
			vpn   bool
			mode  string
			admit bool
		}{
			{false, "isp", true}, {false, "auto", true}, {true, "vpn", true}, {true, "auto", true}, {true, "isp", false}, {false, "vpn", false}, {false, "wait", false},
		} {
			save(intent, "VWARD_DOH_INTENT_V1\t10\nfirst\ts2\t"+scenario.mode+"\nsecond\ts1\twait\n")
			chosen, e := build()
			if e != nil {
				t.Fatal(e)
			}
			native := nativeFrontObservation{State: "observed", ConfigSHA: strings.Repeat("a", 64), Ordinary: "8.8.8.8:53", OrdinaryDevice: "wan0", VPNDevice: "tun0", VPNTunnel: "OpkgTun0"}
			if scenario.vpn {
				native.Zones = []string{"ab.test"}
			} else {
				native.Zones = []string{"other.test"}
			}
			normal, vpn := &testUpstream{}, &testUpstream{}
			prev := &frontDispatch{native: native, normalUp: normal, vpnUp: vpn, expires: time.Now().Add(time.Minute)}
			dispatch := &frontDispatch{native: native, plan: chosen, selection: chosen.Selection(), normalUp: normal, vpnUp: vpn, dohViaVPN: scenario.vpn, expires: time.Now().Add(time.Minute)}
			allow := func(n string) bool { return !policy.BlocksQuery(n) }
			fs := prepareFrontDoHFallback(dispatch, prev, allow)
			if (fs != nil) != scenario.admit {
				t.Fatalf("unexpected origin %v %v %v", scenario, fs, scenario.admit)
			}
			if prepareFrontDoHFallback(dispatch, nil, allow) != nil {
				t.Fatal("restart invented origin")
			}
			// A live generic ordinary resolver is insufficient when the
			// selected service's actual name cannot be resolved on it.
			if scenario.admit {
				same := normal
				if scenario.vpn {
					same = vpn
				}
				same.failed.Store(true)
				if prepareFrontDoHFallback(dispatch, prev, allow) != nil {
					t.Fatal("unconfirmed ordinary service invented origin")
				}
				same.failed.Store(false)
			}
			mismatch := *prev
			mismatch.native.ConfigSHA = strings.Repeat("b", 64)
			if prepareFrontDoHFallback(dispatch, &mismatch, allow) != nil {
				t.Fatal("changed native route invented origin")
			}
			// Exercise the real restart handoff with independent newly opened
			// TLS clients. Disk never lends the second service or a health vote.
			if scenario.admit {
				work := t.TempDir()
				if e = os.Chmod(work, 0700); e != nil {
					t.Fatal(e)
				}
				dev := "wan0"
				if scenario.vpn {
					dev = "tun0"
				}
				dispatch.statusDevice, dispatch.statusIndex = dev, 4
				key := frontOriginKey(dispatch, frontOwner{"LAN", "Profile"}, "unchanged", "test-boot")
				if e = saveFrontOrigin(work, key, fs.origin, time.Now()); e != nil {
					t.Fatal(e)
				}
				chosen.Close()
				second.fail.Store(true)
				reopened, err := build()
				if err != nil {
					t.Fatal(err)
				}
				dispatch.plan = reopened
				confirmed := 0
				err = admitFrontSelection(dispatch, nil, true, work, key, allow, func() bool { confirmed++; return true })
				if err != nil || confirmed != 1 || dispatch.fallback == nil || !dispatch.fallback.origin["first"] || dispatch.fallback.origin["second"] || len(dispatch.fallback.states) > 0 {
					t.Fatal("failed handoff", err, confirmed, dispatch.fallback)
				}
				fs = dispatch.fallback
				fair := &frontDoHFallback{origin: fs.origin, states: map[string]*scopedFallbackState{}}
				tickAt := time.Now()
				votes := map[string]int{}
				for i := 0; i < 4; i++ {
					id, _, _ := fair.sample(dispatch, tickAt.Add(time.Duration(i)*31*time.Second), allow, func() bool { return true })
					votes[id]++
				}
				if votes["first"] != 2 || votes["second"] != 2 {
					t.Fatalf("starved scheduled service: %v", votes)
				}
				if admitFrontSelection(dispatch, nil, true, work, "", allow, func() bool { return true }) == nil || admitFrontSelection(dispatch, nil, true, work, key, allow, func() bool { return false }) == nil {
					t.Fatal("stale handoff accepted")
				}
				dispatch.fallback = fs
				second.fail.Store(false)
			}
			if fs == nil {
				fs = &frontDoHFallback{origin: map[string]bool{}, states: map[string]*scopedFallbackState{}}
				dispatch.fallback = fs
			}
			l := &frontLive{}
			l.swap(dispatch)
			fc := &globalFilterController{state: globalFilterState{rules: policy, generation: "manual"}}
			fp, e := newFrontProxy(0, l, fc, "")
			if e != nil {
				t.Fatal(e)
			}
			if e = fp.Start(ctx); e != nil {
				t.Fatal(e)
			}
			askFront := func(host, want string) {
				t.Helper()
				for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
					m, _, e := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(host, dns.TypeA), fp.Addr(proto).String())
					if e != nil || m == nil {
						t.Fatal(e)
					}
					if want == "fail" {
						if m.Rcode != dns.RcodeServerFailure {
							t.Fatal(m)
						}
					} else if want == "block" {
						if m.Rcode != dns.RcodeNameError {
							t.Fatal(m)
						}
					} else if len(m.Answer) != 1 || m.Answer[0].(*dns.A).A.String() != want {
						t.Fatalf("want %s got %v", want, m)
					}
				}
			}
			currentTime := time.Now()
			verified := true
			sample := func() {
				currentTime = currentTime.Add(30 * time.Second)
				if fs != nil {
					// One tick per admitted service within the observation period.
					for j := 0; j < 2; j++ {
						id, on, lease := fs.sample(dispatch, currentTime, allow, func() bool { return verified })
						l.mu.Lock()
						applyFrontDoHFallback(dispatch, id, on, lease)
						l.mu.Unlock()
					}
				}
			}
			askFront("one.ab.test.", "192.0.2.2")
			second.fail.Store(true)
			first.fail.Store(true)
			normalBefore, vpnBefore := normal.exchanges.Load(), vpn.exchanges.Load()
			sample()
			askFront("one.ab.test.", "fail")
			sample()
			askFront("one.ab.test.", "fail")
			sample()
			if scenario.admit {
				// The actual TLS/DNS fallback sampler publishes the observed
				// exit only under its exact source, owner and finite lease.
				dispatch.fallback = fs
				dispatch.nativeChecked = time.Now()
				owner := frontOwner{"LAN", "Profile"}
				report, ok := buildFrontDoHReport(dispatch, owner, "stamp", "fixture", 3, time.Now())
				want := "provider_dns"
				if scenario.vpn {
					want = "vpn_dns"
				}
				if !ok || report.States["first"] != want || !validateFrontDoHReport(report, owner, dispatch.selection, "stamp", time.Now().Unix()) {
					t.Fatalf("bad receipt %+v", report)
				}
				if validateFrontDoHReport(report, owner, dispatch.selection, "changed", time.Now().Unix()) || validateFrontDoHReport(report, owner, dispatch.selection, "stamp", report.Until) {
					t.Fatal("stale receipt accepted")
				}
				report.VPN = !report.VPN
				if validateFrontDoHReport(report, owner, dispatch.selection, "stamp", time.Now().Unix()) {
					t.Fatal("opposite exit receipt accepted")
				}
				askFront("one.ab.test.", "203.0.113.8")
			} else {
				askFront("one.ab.test.", "fail")
				if fs != nil && ((scenario.mode == "isp" && scenario.vpn) || (scenario.mode == "vpn" && !scenario.vpn)) {
					if fs.observed["first"].state != "cross_exit_hold" {
						t.Fatalf("confirmed opposite exit unavailable: %+v", fs.observed)
					}
					dispatch.nativeChecked = time.Now()
					owner := frontOwner{"LAN", "Profile"}
					report, ok := buildFrontDoHReport(dispatch, owner, "stamp", "fixture", 3, time.Now())
					if !ok || !validateFrontDoHReport(report, owner, dispatch.selection, "stamp", time.Now().Unix()) || report.States["first"] != "cross_exit_hold" {
						t.Fatalf("cross-exit unavailable receipt unverified: %+v", report)
					}
					second.fail.Store(false)
					sample()
					askFront("one.ab.test.", "192.0.2.2")
					if fs.observed["first"].state != "doh" {
						t.Fatal("selected DoH recovery not reported")
					}
				}
			}
			askFront("two.ab.test.", "fail")
			askFront("ads.one.ab.test.", "block")
			if scenario.vpn && normal.exchanges.Load() != normalBefore || !scenario.vpn && vpn.exchanges.Load() != vpnBefore {
				t.Fatal("front cross-exit DNS leak")
			}
			if scenario.admit {
				l.mu.Lock()
				applyFrontDoHFallback(dispatch, "first", true, time.Now().Add(-time.Second))
				l.mu.Unlock()
				askFront("one.ab.test.", "fail")
				sample()
				askFront("one.ab.test.", "203.0.113.8")
				verified = false
				sample()
				askFront("one.ab.test.", "fail")
				verified = true
				sample()
				sample()
				sample()
				askFront("one.ab.test.", "203.0.113.8")
				second.fail.Store(false)
				sample()
				askFront("one.ab.test.", "203.0.113.8")
				sample()
				askFront("one.ab.test.", "203.0.113.8")
				sample()
				askFront("one.ab.test.", "192.0.2.2")
				if fs.observed["first"].state != "doh" {
					t.Fatal("confirmed return not reported")
				}
			}
			if scenario.mode == "wait" {
				monitor := &frontDoHFallback{origin: map[string]bool{}, states: map[string]*scopedFallbackState{}}
				for i := 0; i < 6; i++ {
					currentTime = currentTime.Add(30 * time.Second)
					id, on, _ := monitor.sample(dispatch, currentTime, allow, func() bool { return false })
					if id == "" || on {
						t.Fatal("Wait probe enabled fallback")
					}
				}
				if monitor.observed["first"].state != "wait" {
					t.Fatal("observed Wait not reported")
				}
			}
			first.fail.Store(false)
			second.fail.Store(false)
			_ = fp.Shutdown(ctx)
			dispatch.close()
		}
	}
}

func TestIntentRuntimeRejectsIncompleteArguments(t *testing.T) {
	for _, args := range [][]string{
		{"serve", "-service-intents", "/tmp/intents", "-service-catalog", "/tmp/catalog"},
		{"serve", "-service-inventory", "/tmp/inventory", "-service-catalog", "/tmp/catalog"},
		{"serve", "-service-intents", "/tmp/intents", "-service-inventory", "/tmp/inventory", "-service-catalog", "/tmp/catalog", "-service-plan="},
		{"probe", "-service-intents", "/tmp/intents", "-service-inventory", "/tmp/inventory", "-service-catalog", "/tmp/catalog"},
	} {
		if e := run(args); e == nil || !strings.Contains(e.Error(), "current intents") {
			t.Fatalf("invalid runtime arguments: %v: %v", args, e)
		}
	}
}
