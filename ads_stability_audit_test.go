package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

// This resolver is entirely in-process. No DNS or HTTP packets leave loopback.
type stabilityFixture struct {
	reserve bool
	recovered *atomic.Bool
	calls, unexpected atomic.Uint64
}

func (u *stabilityFixture) Address() string {
	if u.reserve {
		return "fixture-reserve"
	}
	return "fixture-primary"
}

func (*stabilityFixture) Close() error { return nil }

func (u *stabilityFixture) Exchange(q *dns.Msg) (*dns.Msg, error) {
	u.calls.Add(1)
	name := q.Question[0].Name
	fallback := strings.HasPrefix(name, "fallback-")
	bothfail := strings.HasPrefix(name, "bothfail-")
	timeout := strings.HasPrefix(name, "timeout-")
	recovery := name == "recovery.invalid." && !u.recovered.Load()
	if u.reserve && !(fallback || bothfail || timeout || recovery) {
		u.unexpected.Add(1)
	}
	if timeout {
		time.Sleep(12*time.Millisecond)
		return nil, context.DeadlineExceeded
	}
	if bothfail || recovery || fallback && !u.reserve {
		return nil, fmt.Errorf("injected fixture failure")
	}
	r := new(dns.Msg).SetReply(q)
	if strings.HasPrefix(name, "negative-") {
		r.Rcode = dns.RcodeNameError
		return r, nil
	}
	target := name
	switch {
	case strings.HasPrefix(name, "alias-local-"):
		target = "local.ads.invalid."
	case strings.HasPrefix(name, "alias-profile-"):
		target = "device.ads.invalid."
	case strings.HasPrefix(name, "alias-block-"):
		target = "ordinary.ads.invalid."
	}
	if target != name {
		r.Answer = append(r.Answer, &dns.CNAME{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60}, Target: target})
	}
	r.Answer = append(r.Answer, &dns.A{Hdr: dns.RR_Header{Name: target, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(192, 0, 2, 1)})
	return r, nil
}

type stabilityProfile struct {
	name, addr string
	counter *adsCounters
	primary, reserve *stabilityFixture
	requests, blocked, expectedReserve atomic.Uint64
}

type stabilityResources struct {
	goroutines, fd int
	heap uint64
}

func stabilityMeasure() stabilityResources {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return stabilityResources{runtime.NumGoroutine(), audit112FD(), m.HeapAlloc}
}

func TestADSExceptionStabilityEndurance(t *testing.T) {
	sec, err := strconv.Atoi(os.Getenv("ADS_STABILITY_SECONDS"))
	if err != nil || sec < 5 || sec > 180 {
		t.Skip("explicit bounded stability run required")
	}
	base, _, err := adsParseDomains(strings.NewReader("ads.invalid\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	device, err := dnsfilter.Parse(strings.NewReader("allow exact device.ads.invalid\nblock exact device-only.invalid\n"))
	if err != nil {
		t.Fatal(err)
	}
	local, err := dnsfilter.Parse(strings.NewReader("allow exact local.ads.invalid\nblock exact local-deny.invalid\n"))
	if err != nil {
		t.Fatal(err)
	}

	runtime.GC()
	before := stabilityMeasure()
	var profiles []*stabilityProfile
	var shutdown []func()
	defer func() {
		for _, f := range shutdown {
			f()
		}
	}()
	for i, label := range []string{"BASE", "TV"} {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		port := l.Addr().(*net.TCPAddr).Port
		addr := l.Addr().String()
		l.Close()
		recovered := new(atomic.Bool)
		primary := &stabilityFixture{recovered: recovered}
		reserve := &stabilityFixture{recovered: recovered, reserve: true}
		v := &stabilityProfile{name: label, addr: addr, counter: &adsCounters{}, primary: primary, reserve: reserve}
		var extra *dnsfilter.Policy
		if i == 1 {
			extra = device
		}
		p, err := newADSProxy(adsLoopback, port, label, base, extra, v.counter, []upstream.Upstream{primary, reserve}, local)
		if err != nil {
			t.Fatal(err)
		}
		if err := p.Start(context.Background()); err != nil {
			t.Fatal(err)
		}
		shutdown = append(shutdown, func() {
			if err := p.Shutdown(context.Background()); err != nil {
				t.Errorf("shutdown %s: %v", label, err)
			}
		})
		profiles = append(profiles, v)
	}

	var failures, rounds atomic.Uint64
	var kinds [15]atomic.Uint64
	query := func(p *stabilityProfile, transport, name string, want int, block, reserve bool) {
		p.requests.Add(1)
		if block {
			p.blocked.Add(1)
		}
		if reserve {
			p.expectedReserve.Add(1)
		}
		q := new(dns.Msg).SetQuestion(name, dns.TypeA)
		r, _, err := (&dns.Client{Net: transport, Timeout: 2*time.Second}).Exchange(q, p.addr)
		if err != nil || r == nil || r.Rcode != want || (want == dns.RcodeSuccess && len(r.Answer) == 0) {
			n := failures.Add(1)
			if n <= 10 {
				t.Errorf("%s %s %s: error=%v reply=%v want rcode=%d", p.name, transport, name, err, r, want)
			}
		}
	}

	// Explicit cold/warm cache checks, direct and aliased recovery.
	for _, p := range profiles {
		query(p, "udp", "warm.invalid.", dns.RcodeSuccess, false, false)
		coldCalls := p.primary.calls.Load()
		for _, transport := range []string{"udp", "tcp", "udp", "tcp"} {
			query(p, transport, "warm.invalid.", dns.RcodeSuccess, false, false)
		}
		if got := p.primary.calls.Load(); got != coldCalls {
			t.Errorf("%s warm cache queried upstream: %d -> %d", p.name, coldCalls, got)
		}
		query(p, "udp", "recovery.invalid.", dns.RcodeServerFailure, false, true)
		p.primary.recovered.Store(true)
		query(p, "tcp", "recovery.invalid.", dns.RcodeSuccess, false, false)
	}
	runtime.GC()
	warm := stabilityMeasure()
	start := time.Now()
	deadline := start.Add(time.Duration(sec)*time.Second)
	var wg sync.WaitGroup
	const workers = 6
	for w := 0; w < workers; w++ {
		w := w
		wg.Add(1)
		go func() {
			defer wg.Done()
			p := profiles[w%len(profiles)]
			tv := p.name == "TV"
			profileAllow, profileBlock := dns.RcodeNameError, dns.RcodeSuccess
			if tv {
				profileAllow, profileBlock = dns.RcodeSuccess, dns.RcodeNameError
			}
			for time.Now().Before(deadline) {
				round := rounds.Add(1)
				suffix := fmt.Sprintf("%d-%d.invalid.", w, round)
				cases := []struct{
					name string
					want int
					block, reserve bool
				}{
					{"warm.invalid.", dns.RcodeSuccess, false, false},
					{"cold-"+suffix, dns.RcodeSuccess, false, false},
					{"ordinary.ads.invalid.", dns.RcodeNameError, true, false},
					{"local.ads.invalid.", dns.RcodeSuccess, false, false},
					{"device.ads.invalid.", profileAllow, !tv, false},
					{"device-only.invalid.", profileBlock, tv, false},
					{"local-deny.invalid.", dns.RcodeNameError, true, false},
					{"alias-local-"+suffix, dns.RcodeSuccess, false, false},
					{"alias-profile-"+suffix, profileAllow, !tv, false},
					{"alias-block-"+suffix, dns.RcodeNameError, true, false},
					{"fallback-"+suffix, dns.RcodeSuccess, false, true},
					{"bothfail-"+suffix, dns.RcodeServerFailure, false, true},
					{"timeout-"+suffix, dns.RcodeServerFailure, false, true},
					{"negative-"+suffix, dns.RcodeNameError, false, false},
					{"healthy-"+suffix, dns.RcodeSuccess, false, false},
				}
				for i, tc := range cases {
					transport := "udp"
					if (int(round)+i+w)%2 == 0 {
						transport = "tcp"
					}
					kinds[i].Add(1)
					query(p, transport, tc.name, tc.want, tc.block, tc.reserve)
				}
			}
		}()
	}
	done := make(chan struct{})
	go func() { wg.Wait(); close(done) }()
	peak := warm
	ticker := time.NewTicker(5*time.Second)
	defer ticker.Stop()
sampling:
	for {
		select {
		case <-done:
			break sampling
		case <-ticker.C:
			m := stabilityMeasure()
			if m.heap > peak.heap { peak.heap = m.heap }
			if m.fd > peak.fd { peak.fd = m.fd }
			if m.goroutines > peak.goroutines { peak.goroutines = m.goroutines }
			t.Logf("sample elapsed=%s rounds=%d failures=%d heap=%d fd=%d goroutines=%d", time.Since(start).Round(time.Millisecond), rounds.Load(), failures.Load(), m.heap, m.fd, m.goroutines)
		}
	}
	elapsed := time.Since(start)
	runtime.GC()
	finalWarm := stabilityMeasure()
	var total uint64
	for _, p := range profiles {
		total += p.requests.Load()
		if p.counter.queries.Load() != p.requests.Load() || p.counter.blocked.Load() != p.blocked.Load() {
			t.Errorf("%s mismatched counters actual=%d/%d want=%d/%d", p.name, p.counter.queries.Load(), p.counter.blocked.Load(), p.requests.Load(), p.blocked.Load())
		}
		if p.reserve.unexpected.Load() != 0 || p.reserve.calls.Load() != p.expectedReserve.Load() {
			t.Errorf("%s reserve scope/count mismatch calls=%d want=%d unexpected=%d", p.name, p.reserve.calls.Load(), p.expectedReserve.Load(), p.reserve.unexpected.Load())
		}
		t.Logf("profile=%s requests=%d blocked=%d primary_calls=%d reserve_calls=%d expected_reserve=%d unexpected_reserve=%d", p.name, p.requests.Load(), p.blocked.Load(), p.primary.calls.Load(), p.reserve.calls.Load(), p.expectedReserve.Load(), p.reserve.unexpected.Load())
	}
	for i := range kinds {
		if got := kinds[i].Load(); got != rounds.Load() {
			t.Errorf("case %d count=%d want=%d", i, got, rounds.Load())
		}
	}
	if total != rounds.Load()*15+14 || rounds.Load() < 100 || failures.Load() != 0 {
		t.Errorf("incorrect/incomplete endurance result: rounds=%d queries=%d failures=%d", rounds.Load(), total, failures.Load())
	}
	for _, f := range shutdown {
		f()
	}
	shutdown = nil
	time.Sleep(100*time.Millisecond)
	runtime.GC()
	after := stabilityMeasure()
	t.Logf("END elapsed=%s workers=%d rounds=%d queries=%d failures=%d cases_each=%d rate=%.1f/s", elapsed.Round(time.Millisecond), workers, rounds.Load(), total, failures.Load(), rounds.Load(), float64(total)/elapsed.Seconds())
	t.Logf("resources baseline=%+v warm=%+v sampled_peak=%+v end_warm_gc=%+v shutdown_gc=%+v", before, warm, peak, finalWarm, after)
	if after.fd > before.fd+8 || after.goroutines > before.goroutines+8 {
		t.Errorf("retained resource counts after shutdown exceed tolerance: before=%+v after=%+v", before, after)
	}
}
