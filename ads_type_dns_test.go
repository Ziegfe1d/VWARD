package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

// Eight simultaneous listeners share the same base; only local fake upstream
// replies are used. No physical router, real external DNS, or external traffic.
func TestADSTypeMixedLocalDNSStress(t *testing.T) {
	probe, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Skipf("local socket unavailable: %v", e)
	}
	probe.Close()
	base, _, e := adsParseDomains(strings.NewReader("ads.example.invalid\naic.cdpbeacon.lgtvcommon.com\nacr0.samsungcloudsolution.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	type instance struct {
		profile adsProfile
		addr    string
		srv     *proxy.Proxy
		count   *adsCounters
	}
	var all []instance
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	defer func() {
		for _, x := range all {
			_ = x.srv.Shutdown(context.Background())
		}
	}()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	gBefore := runtime.NumGoroutine()
	for _, pr := range adsProfiles {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		port := l.Addr().(*net.TCPAddr).Port
		addr := l.Addr().String()
		l.Close()
		extra, e := adsExtra(pr, base)
		if e != nil {
			t.Fatal(e)
		}
		counter := &adsCounters{}
		srv, e := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, adsHealthTier(pr), base, extra, counter, []upstream.Upstream{adsFakeUpstream{}})
		if e != nil {
			t.Fatal(e)
		}
		if e = srv.Start(ctx); e != nil {
			t.Fatal(e)
		}
		all = append(all, instance{pr, addr, srv, counter})
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	gAfter := runtime.NumGoroutine()
	heap := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	started := time.Now()
	var wg sync.WaitGroup
	errCh := make(chan error, len(all))
	const repeat = 20
	for _, x := range all {
		wg.Add(1)
		go func() {
			defer wg.Done()
			kind := x.profile.label
			checks := []struct {
				name    string
				blocked bool
			}{
				{"ads.example.invalid.", true}, {"www.youtube.com.", false}, {"yandex.ru.", false}, {"events.cid.samba.tv.", kind == "TV" || kind == "TCL"}, {"www.events.cid.samba.tv.", kind == "TCL"}, {"apm.yun.hihonor.com.", kind == "HONOR" || kind == "MOBILE"}, {"acr0.samsungcloudsolution.com.", kind != "TV" && kind != "SAMSUNG"}, {"aic.cdpbeacon.lgtvcommon.com.", kind != "TV" && kind != "LG"}}
			var blocked uint64
			for i := 0; i < repeat; i++ {
				for _, nt := range []string{"udp", "tcp"} {
					for _, q := range checks {
						r, _, e := (&dns.Client{Net: nt, Timeout: 2 * time.Second}).Exchange(new(dns.Msg).SetQuestion(q.name, dns.TypeA), x.addr)
						if e != nil || r == nil || q.blocked && r.Rcode != dns.RcodeNameError || !q.blocked && (r.Rcode != dns.RcodeSuccess || len(r.Answer) == 0) {
							errCh <- fmt.Errorf("%s %s %s blocked=%t: %v %v", kind, nt, q.name, q.blocked, r, e)
							return
						}
						if q.blocked {
							blocked++
						}
					}
				}
			}
			total := uint64(repeat * 2 * len(checks))
			if x.count.queries.Load() != total || x.count.blocked.Load() != blocked {
				errCh <- fmt.Errorf("%s counters %d/%d, expected %d/%d", kind, x.count.queries.Load(), x.count.blocked.Load(), total, blocked)
			}
		}()
	}
	wg.Wait()
	close(errCh)
	for e := range errCh {
		t.Fatal(e)
	}
	t.Logf("%d simultaneous profiles, %d UDP/TCP queries, wall=%s, initial live proxy heap delta=%d bytes, goroutines delta=%d", len(all), len(all)*repeat*2*8, time.Since(started), heap, gAfter-gBefore)
}
