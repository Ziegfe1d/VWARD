package main

import (
	"context"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

func policyGateRules(t testing.TB, text string) *dnsfilter.Policy {
	t.Helper()
	p, e := dnsfilter.Parse(strings.NewReader(text))
	if e != nil {
		t.Fatal(e)
	}
	return p
}
func TestADSPolicyGateConsensus(t *testing.T) {
	base := policyGateRules(t, "block exact googleads.g.doubleclick.net\nblock suffix mixpanel.com\nblock suffix googleapis.com\nblock exact yandex.ru\n")
	extra := policyGateRules(t, "block exact device.tracker.test\nallow exact api.mixpanel.com\n")
	local := policyGateRules(t, "allow exact googleads.g.doubleclick.net\nallow exact yandex.ru\n")
	for _, tc := range []struct {
		name   string
		extras []*dnsfilter.Policy
		local  *dnsfilter.Policy
		want   bool
	}{
		{"googleads.g.doubleclick.net", []*dnsfilter.Policy{nil, extra}, nil, true},
		{"api.mixpanel.com", []*dnsfilter.Policy{nil, extra}, nil, false},
		{"device.tracker.test", []*dnsfilter.Policy{nil, extra}, nil, false},
		{"device.tracker.test", []*dnsfilter.Policy{extra}, nil, true},
		{"googleads.g.doubleclick.net", []*dnsfilter.Policy{nil, extra}, local, false},
		{"play.googleapis.com", []*dnsfilter.Policy{nil, extra}, nil, false},
		{"yandex.ru", []*dnsfilter.Policy{nil, extra}, local, false},
		{"googleads.g.doubleclick.net", nil, nil, false},
		{"unknown.test", []*dnsfilter.Policy{nil}, nil, false},
	} {
		got := adsPolicyConsensus(base, tc.extras, tc.local, tc.name)
		if got != tc.want {
			t.Errorf("%s: got=%t want=%t", tc.name, got, tc.want)
		}
	}
}
func TestADSPolicyGateLocalProtocol(t *testing.T) {
	q := newADSPolicyQuestion("ads.example.net")
	var calls atomic.Int32
	gate := func(d string) bool { calls.Add(1); return d == "ads.example.net" }
	for _, tc := range []struct {
		name string
		peer netip.Addr
		msg  *dns.Msg
		fn   func(string) bool
		want bool
	}{
		{"loopback", adsLoopback, q, gate, true},
		{"lan", netip.MustParseAddr("192.0.2.1"), q, gate, false},
		{"not-ready", adsLoopback, q, nil, false},
		{"unknown", adsLoopback, newADSPolicyQuestion("example.net"), gate, false},
		{"malformed", adsLoopback, new(dns.Msg).SetQuestion(adsPolicyName, dns.TypeTXT), gate, false},
		{"bad-type", adsLoopback, new(dns.Msg).SetQuestion(adsPolicyName, dns.TypeA), gate, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := adsPolicyReply(tc.msg, tc.peer, tc.fn)
			if got := adsPolicyBlockedResponse(r, tc.msg); got != tc.want {
				t.Fatalf("got=%t want=%t %+v", got, tc.want, r)
			}
		})
	}
	if calls.Load() != 2 {
		t.Fatal("unconfirmed request evaluated policy", calls.Load())
	}
}
func TestADSPolicyGateProxyNoUpstreamOrCounters(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Skipf("socket: %v", e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	primary := &privacyFake{name: "policy"}
	cnt := &adsCounters{}
	var ready atomic.Bool
	base := policyGateRules(t, "block exact ads.example.net\n")
	p, e := newADSProxyWithPolicyGate(adsLoopback, port, "test", base, nil, cnt, []upstream.Upstream{primary}, func(d string) bool { return ready.Load() && adsPolicyConsensus(base, []*dnsfilter.Policy{nil}, nil, d) })
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(context.Background())
	// Test the exact wire protocol and side effects independently of the
	// production worker's intentional short fail-open deadline. Under race
	// instrumentation or competing builds, waiting 80ms can expire even if
	// the listener returns the correct answer eventually.
	check := func(d, want string) {
		t.Helper()
		q := newADSPolicyQuestion(d)
		r, _, e := (&dns.Client{Net: "udp", Timeout: 2 * time.Second}).Exchange(q, fmt.Sprintf("127.0.0.1:%d", port))
		if e != nil || r == nil || r.Id != q.Id || !r.Response || r.Opcode != dns.OpcodeQuery || r.Truncated || r.Rcode != dns.RcodeSuccess || len(r.Question) != 1 || r.Question[0] != q.Question[0] || len(r.Answer) != 1 {
			t.Fatalf("policy protocol %q transport=%v reply=%v", d, e, r)
		}
		a, ok := r.Answer[0].(*dns.TXT)
		if !ok || a.Hdr.Name != adsPolicyName || a.Hdr.Rrtype != dns.TypeTXT || a.Hdr.Class != dns.ClassINET || a.Hdr.Ttl != 0 || len(a.Txt) != 1 || a.Txt[0] != want {
			t.Fatalf("policy protocol %q want=%q reply=%v", d, want, r)
		}
	}
	check("ads.example.net", adsPolicyAllowed)
	ready.Store(true)
	for i := 0; i < 100; i++ {
		check("ads.example.net", adsPolicyBlocked)
		check("ordinary.example.net", adsPolicyAllowed)
	}
	ready.Store(false)
	check("ads.example.net", adsPolicyAllowed)
	if primary.calls.Load() != 0 || cnt.queries.Load() != 0 || cnt.blocked.Load() != 0 {
		t.Fatal("control IPC triggered DNS upstream/statistics")
	}
}

// Production gate still uses the real 80ms deadline. Keep a bound local UDP
// socket silent (guaranteed no reply rather than a scheduling-dependent one),
// and verify absence/cancellation are fail-open, not a blocking decision.
func TestADSPolicyGateTimeoutAndCancelFailOpen(t *testing.T) {
	l, e := net.ListenPacket("udp4", "127.0.0.1:0")
	if e != nil {
		t.Skipf("socket: %v", e)
	}
	defer l.Close()
	port := l.LocalAddr().(*net.UDPAddr).Port
	start := time.Now()
	if queryADSPolicy(context.Background(), port, "ads.example.net") {
		t.Fatal("silent listener suppressed candidate")
	}
	// No upper wall-time assertion: CPU pauses may delay a correct timeout.
	// The bound listener must not produce an immediate fake block or bypass
	// the configured timeout before the query has a chance to receive data.
	if time.Since(start) < adsPolicyTimeout-10*time.Millisecond {
		t.Fatal("silent listener returned before configured timeout")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if queryADSPolicy(ctx, port, "ads.example.net") {
		t.Fatal("cancelled policy query suppressed candidate")
	}
}

func TestADSPolicyGateQueueFailOpenAndNoStaleSeen(t *testing.T) {
	c := defaults()
	ctx := context.Background()
	blocked := true
	calls := 0
	query := func(context.Context, int, string) bool { calls++; return blocked }
	seen := map[string]time.Time{}
	d := "ads.example.net"
	if markAutoCandidate(ctx, c, d, seen, query) {
		t.Fatal("confirmed gate not applied")
	}
	if len(seen) != 0 {
		t.Fatal("blocked entry added to seen")
	}
	blocked = false
	if !markAutoCandidate(ctx, c, d, seen, query) || seen[d].IsZero() {
		t.Fatal("stale block reused")
	}
	c.Components = "vpn"
	if autoADSShouldSuppress(ctx, c, d, query) {
		t.Fatal("VPN-only gate blocked")
	}
	if calls != 2 {
		t.Fatal("unexpected local query count", calls)
	}
}

func TestADSPolicyGateAutoWorker(t *testing.T) {
	// Existing logical BASE listener identity; this is a cloud fixture, never
	// the actual router. If a local process is using the port do not touch it.
	pr, ok := adsProfileByKind("BASE")
	if !ok {
		t.Fatal("BASE unavailable")
	}
	l, e := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", pr.port))
	if e != nil {
		t.Skipf("BASE fixture port unavailable: %v", e)
	}
	l.Close()
	cnt := &adsCounters{}
	primary := &privacyFake{name: "policy-worker"}
	var blocked atomic.Bool
	blocked.Store(true)
	var policyCalls atomic.Int32
	gate := func(d string) bool { policyCalls.Add(1); return d == "ads.example.net" && blocked.Load() }
	p, e := newADSProxyWithPolicyGate(adsLoopback, pr.port, "test", nil, nil, cnt, []upstream.Upstream{primary}, gate)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(context.Background()); e != nil {
		t.Skipf("BASE fixture listener unavailable: %v", e)
	}
	defer p.Shutdown(context.Background())
	c := defaults()
	c.Runtime = t.TempDir()
	c.DomainSeconds = 1
	t.Setenv("VWARD_CONFIG", filepath.Join(c.Runtime, "config.json"))
	calls := filepath.Join(c.Runtime, "native-calls")
	cfg := filepath.Join(c.Runtime, "native-config")
	if e = os.WriteFile(cfg, []byte(freshOwnedVPN), 0600); e != nil {
		t.Fatal(e)
	}
	c.NDMC = filepath.Join(c.Runtime, "ndmc")
	if e = os.WriteFile(c.NDMC, []byte("#!/bin/sh\nprintf '%s\\n' \"$2\" >> '"+calls+"'\ncat '"+cfg+"'\n"), 0700); e != nil {
		t.Fatal(e)
	}
	var probes atomic.Int32
	direct := &http.Client{Transport: autoOptTransport(func(r *http.Request) (*http.Response, error) {
		probes.Add(1)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: r}, nil
	})}
	queue := newAutoProbeQueue(128)
	book := newAutoSeenBook("", time.Now())
	// Existing owned observation remains fresh even if the gate later skips it.
	now := time.Now()
	book.entries["old.example.net"] = autoObservation{Group: c.AutoGroup, Seen: now.Add(-time.Hour).Unix()}
	queue.offer("old.example.net", func(d string) { book.observe(d, time.Now()) })
	if book.entries["old.example.net"].Seen < now.Unix() {
		t.Fatal("existing usage lost")
	}
	<-queue.ch
	queue.dequeued("old.example.net") // separate from fresh candidate
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		autoDomainLoop(ctx, c, book, queue.ch, func() uint64 { return 1 }, direct, direct, nil, queue.dequeued)
	}()
	defer func() { cancel(); <-done }()
	waitFor := func(fn func() bool) {
		t.Helper()
		until := time.Now().Add(4 * time.Second)
		for time.Now().Before(until) {
			if fn() {
				return
			}
			time.Sleep(10 * time.Millisecond)
		}
		t.Fatal("worker deadline")
	}
	queue.offer("ads.example.net", nil)
	waitFor(func() bool { return policyCalls.Load() == 1 })
	if probes.Load() != 0 {
		t.Fatal("blocked candidate probed")
	}
	if _, e = os.Stat(calls); !os.IsNotExist(e) {
		t.Fatal("blocked candidate accessed native config", e)
	}
	queue.offer("ads.example.net", nil)
	waitFor(func() bool { return policyCalls.Load() == 2 })
	if probes.Load() != 0 {
		t.Fatal("repeat blocked candidate probed")
	}
	// No cached verdict: re-observe immediately after an allow change.
	blocked.Store(false)
	queue.offer("ads.example.net", nil)
	waitFor(func() bool { return probes.Load() == 1 })
	got, e := os.ReadFile(calls)
	if e != nil || string(got) != "show running-config\n" {
		t.Fatalf("expected unchanged read-only native path: %q %v", got, e)
	}
	if primary.calls.Load() != 0 || cnt.queries.Load() != 0 || cnt.blocked.Load() != 0 {
		t.Fatal("policy calls affect DNS upstream/counters")
	}
}
func BenchmarkADSPolicyGateConsensus(b *testing.B) {
	base := policyGateRules(b, "block suffix mixpanel.com\nblock exact googleads.g.doubleclick.net\n")
	if path := os.Getenv("VWARD_ADS_BENCH_FIXTURE"); path != "" {
		p, _, e := adsLoadPinned(path, adsBase)
		if e != nil {
			b.Fatal(e)
		}
		base = p
		base.ExcludeZone("hihonor.com", "honor.com")
	}
	extras := make([]*dnsfilter.Policy, 0, len(adsProfiles))
	for _, pr := range adsProfiles {
		p, e := adsExtra(pr, base)
		if e != nil {
			b.Fatal(e)
		}
		extras = append(extras, p)
	}
	names := []string{"googleads.g.doubleclick.net", "api.mixpanel.com", "play.googleapis.com", "yandex.ru", "unknown.example.net"}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		_ = adsPolicyConsensus(base, extras, nil, names[i%len(names)])
	}
}
func BenchmarkADSPolicyGateLoopback(b *testing.B) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		b.Skip(e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	l.Close()
	cnt := &adsCounters{}
	primary := &privacyFake{name: "policy"}
	base := policyGateRules(b, "block exact ads.example.net\n")
	p, e := newADSProxyWithPolicyGate(adsLoopback, port, "test", base, nil, cnt, []upstream.Upstream{primary}, func(d string) bool { return adsPolicyConsensus(base, []*dnsfilter.Policy{nil}, nil, d) })
	if e != nil {
		b.Fatal(e)
	}
	if e = p.Start(context.Background()); e != nil {
		b.Fatal(e)
	}
	defer p.Shutdown(context.Background())
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if !queryADSPolicy(context.Background(), port, "ads.example.net") {
			b.Fatal("policy query failed")
		}
	}
	b.StopTimer()
	if primary.calls.Load() != 0 || cnt.queries.Load() != 0 {
		b.Fatal("upstream/counter access")
	}
}

func TestADSPolicyGatePinnedProfiles(t *testing.T) {
	path := os.Getenv("VWARD_ADS_BENCH_FIXTURE")
	if path == "" {
		t.Skip("pinned Pro fixture opt-in")
	}
	base, n, e := adsLoadPinned(path, adsBase)
	if e != nil {
		t.Fatal(e)
	}
	base.ExcludeZone("hihonor.com", "honor.com")
	extras := []*dnsfilter.Policy{}
	for _, pr := range adsProfiles {
		p, e := adsExtra(pr, base)
		if e != nil {
			t.Fatal(e)
		}
		extras = append(extras, p)
	}
	t.Logf("pinned pro entries=%d; all %d profile types; no user custom file read", n, len(extras))
	for d, want := range map[string]bool{"googleads.g.doubleclick.net": true, "pubads.g.doubleclick.net": true, "static.doubleclick.net": true, "api.mixpanel.com": true, "play.google.com": false, "www.youtube.com": false, "yandex.ru": false} {
		if got := adsPolicyConsensus(base, extras, nil, d); got != want {
			t.Fatalf("%s block=%t want=%t", d, got, want)
		}
	}
	local := policyGateRules(t, "allow exact googleads.g.doubleclick.net\n")
	if adsPolicyConsensus(base, extras, local, "googleads.g.doubleclick.net") {
		t.Fatal("all-profile gate ignored custom exception")
	}
}
