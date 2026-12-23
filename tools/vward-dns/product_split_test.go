package main

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
)

type splitFixture struct {
	n         atomic.Int32
	fail      bool
	unrelated bool
	cname     bool
}

func (*splitFixture) Address() string { return "loopback-test-only" }
func (*splitFixture) Close() error    { return nil }
func (u *splitFixture) Exchange(q *dns.Msg) (*dns.Msg, error) {
	u.n.Add(1)
	if u.fail {
		return nil, errors.New("offline")
	}
	m := new(dns.Msg).SetReply(q)
	name := q.Question[0].Name
	if u.cname {
		cn, _ := dns.NewRR(name + " 15 IN CNAME track.example.")
		m.Answer = append(m.Answer, cn)
		name = "track.example."
	}
	if u.unrelated {
		name = "unrelated.example."
	}
	a, _ := dns.NewRR(name + " 15 IN A 203.0.113.1")
	m.Answer = append(m.Answer, a)
	return m, nil
}
func TestSplitHealthControlLive(t *testing.T) {
	for _, tc := range []struct {
		name, rules, want string
		u                 *splitFixture
		calls             int32
	}{
		{"policy", "block exact fixture.example\n", "policy_blocked_qname;fresh_upstream=no", &splitFixture{}, 0},
		{"positive", "", "allowed;fresh_upstream=yes", &splitFixture{}, 1}, {"cname", "block exact track.example\n", "policy_blocked_cname;fresh_upstream=yes", &splitFixture{cname: true}, 1}, {"down", "", "unverified;fresh_upstream=no", &splitFixture{fail: true}, 1}, {"unrelated", "", "unverified;fresh_upstream=no", &splitFixture{unrelated: true}, 1}} {
		t.Run(tc.name, func(t *testing.T) {
			secret := "0123456789abcdef0123456789abcdef"
			nonce, e := splitNonce()
			if e != nil {
				t.Fatal(e)
			}
			rules, e := dnsfilter.Parse(strings.NewReader(tc.rules))
			if e != nil {
				t.Fatal(e)
			}
			p, e := newProxyWithPolicySource(netip.MustParseAddr("127.0.0.1"), 0, []upstream.Upstream{tc.u}, []string{"example"}, "fixture.example.", func() *dnsfilter.Policy { return rules }, nil, secret)
			if e != nil {
				t.Fatal(e)
			}
			ctx := context.Background()
			if e = p.Start(ctx); e != nil {
				t.Fatal(e)
			}
			defer p.Shutdown(ctx)
			addr := p.Addr(proxy.ProtoUDP).String()
			accepted := 0
			for _, key := range []string{"bad-secret", secret, secret} {
				id := int(tc.u.n.Load())
				q := new(dns.Msg).SetQuestion(splitQName(key, nonce, 0), dns.TypeTXT)
				reply, _, e := (&dns.Client{Timeout: time.Second}).Exchange(q, addr)
				if e != nil {
					t.Fatal(e)
				}
				if key != secret {
					if reply.Rcode != dns.RcodeRefused || int(tc.u.n.Load()) != id {
						t.Fatal("untrusted request reached upstream")
					}
					continue
				}
				if reply.Rcode == dns.RcodeRefused {
					if len(reply.Answer) != 0 {
						t.Fatal("refusal has answer")
					}
					continue
				}
				accepted++
				s, e := verifySplitAnswer(secret, nonce, 0, q, reply)
				if e != nil || s != tc.want {
					t.Fatalf("want %s got %s: %v", tc.want, s, e)
				}
				if _, e = verifySplitAnswer(secret, "abcdef0123456789abcdef0123456789", 0, q, reply); e == nil {
					t.Fatal("stale reply accepted")
				}
				if _, e = verifySplitAnswer("wrong", nonce, 0, q, reply); e == nil {
					t.Fatal("untrusted reply accepted")
				}
			}
			if accepted != 1 {
				t.Fatalf("auth/replay: accepted %d replies", accepted)
			}
			if tc.u.n.Load() != tc.calls {
				t.Fatal(fmt.Sprintf("fresh calls: got %d want %d", tc.u.n.Load(), tc.calls))
			}
		})
	}
}

func TestSplitRegisteredListenerActualWire(t *testing.T) {
	// The only allowed upstream dial target is this local UDP server. No router,
	// real DNS provider, system resolver or service is contacted.
	udp, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	target := udp.LocalAddr().String()
	var calls, foreign atomic.Int32
	wire := &dns.Server{PacketConn: udp, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		if len(q.Question) != 1 || q.Question[0].Name != "www.youtube.com." || q.Question[0].Qtype != dns.TypeA {
			foreign.Add(1)
		}
		calls.Add(1)
		m := new(dns.Msg).SetReply(q)
		m.Answer = []dns.RR{ipv4Answer(q)}
		_ = w.WriteMsg(m)
	})}
	ready := make(chan struct{})
	wire.NotifyStartedFunc = func() { close(ready) }
	go func() { _ = wire.ActivateAndServe() }()
	<-ready
	defer wire.Shutdown()
	u := newTunnelUpstream(target, func(c context.Context, n, a string) (net.Conn, error) {
		if a != target || n != "udp4" {
			return nil, errors.New("nonfixture target denied")
		}
		return (&net.Dialer{}).DialContext(c, n, a)
	})
	ctx := context.Background()
	rules, e := dnsfilter.Parse(strings.NewReader("block exact www.instagram.com.\n"))
	if e != nil {
		t.Fatal(e)
	}
	key, e := newReceiptToken()
	if e != nil {
		t.Fatal(e)
	}
	srv, e := newProxyWithPolicySource(netip.MustParseAddr("127.0.0.1"), 0, []upstream.Upstream{u}, []string{"instagram.com", "youtube.com"}, "", func() *dnsfilter.Policy { return rules }, nil, key)
	if e != nil {
		t.Fatal(e)
	}
	if e = srv.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer srv.Shutdown(ctx)
	dir := metricsTestDir(t)
	ep := srv.Addr(proxy.ProtoUDP).String()
	release, e := publishReceipt(dir, ep, key)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	if got, e := readSplitReceipt(dir, 0); e != nil || got != "policy_blocked_qname;fresh_upstream=no" || calls.Load() != 0 {
		t.Fatal("blocked ordinary name reached the wire", got, e, calls.Load())
	}
	time.Sleep(2100 * time.Millisecond)
	if got, e := readSplitReceipt(dir, 1); e != nil || got != "allowed;fresh_upstream=yes" || calls.Load() != 1 || foreign.Load() != 0 {
		t.Fatal("missing fresh wire evidence", got, e, calls.Load(), foreign.Load())
	}
	m, e := readReport(dir)
	if e != nil || m.Total != 0 || m.Blocked != 0 {
		t.Fatal("health probes polluted ad totals", m, e)
	}
	q := new(dns.Msg).SetQuestion("www.instagram.com.", dns.TypeA)
	rep, _, e := (&dns.Client{Timeout: time.Second}).Exchange(q, ep)
	if e != nil || rep.Rcode != dns.RcodeNameError || calls.Load() != 1 {
		t.Fatal("normal client bypassed block")
	}
	m, e = readReport(dir)
	if e != nil || m.Total != 1 || m.Blocked != 1 {
		t.Fatal("normal block no longer counted", m, e)
	}
	release()
	if _, e = readSplitReceipt(dir, 0); e == nil {
		t.Fatal("retired listener receipt accepted")
	}
}
func TestSplitSelectedDoHNeverFallsBack(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	catalog := filepath.Join(dir, "catalog")
	request := filepath.Join(dir, "request")
	planpath := filepath.Join(dir, "plan")
	if e := os.WriteFile(catalog, []byte("VWARD_DOH_CATALOG_V1\t2\ns1\thttps://one.ab.test/private/dns-query\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(request, []byte(`{"schema":1,"revision":2,"upstreams":[{"id":"s1","bootstrap":"192.0.2.1"}],"bindings":[{"id":"first","server":"s1","domains":["one.ab.test"]}]}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := run([]string{"prepare-service-plan", "-catalog", catalog, "-request", request, "-output", planpath}); e != nil {
		t.Fatal(e)
	}
	var dials atomic.Int32
	plan, _, e := openScopedDoH(planpath, catalog, []string{"ab.test"}, func(context.Context, string, string) (net.Conn, error) {
		dials.Add(1)
		return nil, errors.New("no external communication")
	}, &tls.Config{MinVersion: tls.VersionTLS12})
	if e != nil {
		t.Fatal(e)
	}
	defer plan.Close()
	key, _ := newReceiptToken()
	n, _ := splitNonce()
	q := new(dns.Msg).SetQuestion(splitQName(key, n, 0), dns.TypeTXT)
	u := new(splitFixture)
	m := answerSplit(q.Question[0], q, routerLoopback, key, "one.ab.test.", []string{"ab.test"}, nil, plan, []upstream.Upstream{u}, new(splitHealthGate))
	s, e := verifySplitAnswer(key, n, 0, q, m)
	if e != nil || s != "unverified;fresh_upstream=no" || u.n.Load() != 0 || dials.Load() != 1 {
		t.Fatal("selected DoH bypassed/fell back", s, e, u.n.Load(), dials.Load())
	}
	m = answerSplit(q.Question[0], q, netip.MustParseAddr("192.0.2.7"), key, "one.ab.test.", []string{"ab.test"}, nil, nil, []upstream.Upstream{u}, new(splitHealthGate))
	if m.Rcode != dns.RcodeRefused || u.n.Load() != 0 {
		t.Fatal("non-local transport reached control")
	}
}

func TestSplitObservationDoesNotAuthorizeChanges(t *testing.T) {
	for _, tc := range []struct {
		s     string
		fresh bool
	}{{"policy_blocked_qname;fresh_upstream=no", false}, {"unverified;fresh_upstream=no", false}, {"policy_blocked_cname;fresh_upstream=yes", true}, {"allowed;fresh_upstream=yes", true}} {
		var b strings.Builder
		e := writeSplitObservation(&b, tc.s)
		if (e == nil) != tc.fresh || !strings.Contains(b.String(), `"firmware_path_verified":false`) || !strings.Contains(b.String(), `"write_authorized":false`) || !strings.Contains(b.String(), fmt.Sprintf(`"fresh_upstream_response":%t`, tc.fresh)) {
			t.Fatalf("misleading evidence: %q, %v", b.String(), e)
		}
	}
}
func TestSplitFreshnessGate(t *testing.T) {
	now := time.Unix(1_799_999_999, 0)
	n := func(delta int64, i int) string { return fmt.Sprintf("%08x%024x", uint32(now.Unix()+delta), i) }
	var g splitHealthGate
	if g.enter(n(-13, 4), now) || g.enter(n(3, 5), now) || g.enter(strings.Repeat("z", 32), now) {
		t.Fatal("bad time admitted")
	}
	a := n(0, 0)
	if !g.enter(a, now) {
		t.Fatal("fresh rejected")
	}
	if g.enter(n(0, 3), now.Add(3*time.Second)) {
		t.Fatal("second outstanding probe")
	}
	g.leave()
	if g.enter(n(0, 3), now.Add(time.Second)) || g.enter(a, now.Add(3*time.Second)) {
		t.Fatal("rate or replay not enforced")
	}
	if !g.enter(n(2, 2), now.Add(3*time.Second)) {
		t.Fatal("next fresh check denied")
	}
	g.leave()
}
