package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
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
		server *httptest.Server
		calls  atomic.Int32
		fail   atomic.Bool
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
	scoped, n, err := openScopedDoH(plan, catalog, []string{"ab.test"}, dial, &tls.Config{MinVersion: tls.VersionTLS12, RootCAs: roots})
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
}
