package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

// All traffic remains loopback. Native mutations are deliberately not invoked;
// the queue can fill while the serialized worker is busy, but usage evidence
// must survive. Actual 8-profile listeners use the shared control policy.
func TestV121MixedGateBackpressure(t *testing.T) {
	base, _, err := adsParseDomains(strings.NewReader("ads.example.invalid\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	if path := os.Getenv("VWARD_ADS_BENCH_FIXTURE"); path != "" {
		b, _, e := adsLoadPinned(path, adsBase)
		if e != nil {
			t.Fatal(e)
		}
		b.ExcludeZone("hihonor.com", "honor.com")
		base = b
	}
	local := policyGateRules(t, "block exact private-ad.test\nallow exact googleads.g.doubleclick.net\n")
	var extras []*dnsfilter.Policy
	for _, profile := range adsProfiles {
		p, e := adsExtra(profile, base)
		if e != nil {
			t.Fatal(e)
		}
		extras = append(extras, p)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var addresses []string
	var counters []*adsCounters
	fake := &privacyFake{name: "local-only"}
	group := &adsPolicyGroup{base: base, local: local, extras: extras}
	group.ready.Store(true)
	for i, profile := range adsProfiles {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		p := l.Addr().(*net.TCPAddr).Port
		a := l.Addr().String()
		l.Close()
		count := &adsCounters{}
		var gate func(string) bool
		if profile.label == "BASE" {
			gate = group.blocked
		}
		srv, e := newADSProxyWithPolicyGate(adsLoopback, p, profile.label, base, extras[i], count, []upstream.Upstream{fake}, gate, local)
		if e != nil {
			t.Fatal(e)
		}
		if e = srv.Start(ctx); e != nil {
			t.Fatal(e)
		}
		defer srv.Shutdown(context.Background())
		addresses = append(addresses, a)
		counters = append(counters, count)
	}
	q := newAutoProbeQueue(128)
	now := time.Now()
	state := filepath.Join(t.TempDir(), "usage.json")
	book := newAutoSeenBook(state, now)
	book.record("Auto_Domains", "seen.test", now)
	st, e := os.Stat(state)
	if e != nil {
		t.Fatal(e)
	}
	old, e := os.ReadFile(state)
	if e != nil {
		t.Fatal(e)
	}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	gBefore := runtime.NumGoroutine()
	started := time.Now()
	var ru0, ru1 syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru0)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	var queries atomic.Int64
	for i, a := range addresses {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < 250; j++ {
				// All profiles block local custom rule; custom allow overrides shared
				// Pro, protected DNS is unaffected, and unknown queries can warm cache.
				for k, d := range []string{"private-ad.test.", "googleads.g.doubleclick.net.", "www.youtube.com.", "ordinary.example.invalid."} {
					want := dns.RcodeSuccess
					if k == 0 {
						want = dns.RcodeNameError
					}
					nt := "udp"
					if (j+k)%2 == 0 {
						nt = "tcp"
					}
					r, _, e := (&dns.Client{Net: nt, Timeout: 3 * time.Second}).Exchange(new(dns.Msg).SetQuestion(d, dns.TypeA), a)
					if e != nil || r == nil || r.Rcode != want {
						errs <- fmt.Errorf("profile %d %q wanted %d: %v %v", i, d, want, e, r)
						return
					}
					queries.Add(1)
				}
			}
		}()
	}
	const offers = 100000
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < offers; i++ {
			d := fmt.Sprintf("burst-%d.seen.test", i)
			q.offer(d, func(s string) { book.observe(s, now.Add(time.Hour)) })
			// Regular flush check must not rewrite within its 24-hour cadence.
			if i%100 == 0 {
				book.flush(now.Add(time.Hour), false, false)
			}
		}
	}()
	var gateQueries atomic.Int64
	wg.Add(1)
	go func() {
		defer wg.Done()
		for j := 0; j < 500; j++ {
			for k, d := range []string{"private-ad.test", "googleads.g.doubleclick.net", "ordinary.example.invalid", "apm.yun.hihonor.com"} {
				z := newADSPolicyQuestion(d)
				r, _, e := (&dns.Client{Net: "udp", Timeout: 3 * time.Second}).Exchange(z, addresses[0])
				if e != nil || r == nil || r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1 || adsPolicyBlockedResponse(r, z) != (k == 0) {
					errs <- fmt.Errorf("gate %s: %v %v", d, e, r)
					return
				}
				gateQueries.Add(1)
			}
		}
	}()
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	if len(q.ch) != 128 || len(q.pending) != 128 {
		t.Fatalf("queue limits: %d / %d", len(q.ch), len(q.pending))
	}
	if len(book.entries) != 1 || book.entries["seen.test"].Seen != now.Add(time.Hour).Unix() {
		t.Fatalf("usage evidence lost: %v", book.entries)
	}
	st2, e := os.Stat(state)
	if e != nil || !os.SameFile(st, st2) || !st.ModTime().Equal(st2.ModTime()) {
		t.Fatal("state was replaced or rewritten in 24h", e)
	}
	newState, e := os.ReadFile(state)
	if e != nil || string(newState) != string(old) {
		t.Fatal("state unexpectedly rewritten inside 24h", e)
	}
	for i, c := range counters {
		if c.queries.Load() != 1000 || c.blocked.Load() != 250 {
			t.Errorf("counter %d: %d / %d", i, c.queries.Load(), c.blocked.Load())
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &ru1)
	cpu := time.Duration(ru1.Utime.Nano() - ru0.Utime.Nano() + ru1.Stime.Nano() - ru0.Stime.Nano())
	t.Logf("profiles=%d dns_queries=%d gate_queries=%d auto_offers=%d queue=%d usage_entries=%d upstream_calls=%d elapsed=%s process_cpu=%s heap_before=%d heap_after=%d goroutines_before=%d goroutines_after=%d state_bytes=%d unchanged=true", len(addresses), queries.Load(), gateQueries.Load(), offers, len(q.ch), len(book.entries), fake.calls.Load(), time.Since(started), cpu, before.HeapAlloc, after.HeapAlloc, gBefore, runtime.NumGoroutine(), len(newState))
}
