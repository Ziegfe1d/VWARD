package main

import (
	"context"
	"crypto/x509"
	"encoding/base64"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"runtime"
	"runtime/pprof"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
	"vward/internal/dnsfilter"
)

type auditMeasure struct {
	kind   string
	micros int64
	good   bool
}

func auditFD109() int {
	f, e := os.ReadDir("/proc/self/fd")
	if e != nil {
		return -1
	}
	return len(f)
}
func auditPercentile(a []int64, p int) int64 {
	if len(a) == 0 {
		return 0
	}
	sort.Slice(a, func(i, j int) bool { return a[i] < a[j] })
	return a[(len(a)-1)*p/100]
}
func auditDiag109(label string, fixturePorts, dnsPorts map[int]bool) {
	fdtypes := map[string]int{}
	fds, _ := os.ReadDir("/proc/self/fd")
	for _, f := range fds {
		fd, _ := strconv.Atoi(f.Name())
		target, _ := os.Readlink("/proc/self/fd/" + f.Name())
		kind := "other"
		if strings.HasPrefix(target, "socket:") {
			kind = "other-socket"
			local, _ := syscall.Getsockname(fd)
			peer, _ := syscall.Getpeername(fd)
			lp, pp := 0, 0
			if a, ok := local.(*syscall.SockaddrInet4); ok {
				lp = a.Port
			}
			if a, ok := peer.(*syscall.SockaddrInet4); ok {
				pp = a.Port
			}
			if fixturePorts[lp] {
				kind = "fixture-server"
			} else if fixturePorts[pp] {
				kind = "DoH-client"
			} else if dnsPorts[lp] {
				kind = "DNS-listener-or-server"
			} else if dnsPorts[pp] {
				kind = "DNS-client"
			}
		} else if strings.HasPrefix(target, "pipe:") {
			kind = "pipe"
		} else if strings.HasPrefix(target, "anon_inode:") {
			kind = "inode"
		}
		fdtypes[kind]++
	}
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fmt.Printf("DIAG label=%s fds=%v goroutines=%d heap=%d\n", label, fdtypes, runtime.NumGoroutine(), m.HeapAlloc)
	name := "../final111-stacks-" + os.Getenv("AUDIT_HTTP2") + "-" + label + ".txt"
	f, e := os.Create(name)
	if e == nil {
		pprof.Lookup("goroutine").WriteTo(f, 2)
		f.Close()
	}
}
func TestADS111RealDNS(t *testing.T) {
	if os.Getenv("AUDIT_SECONDS") == "" {
		t.Skip("explicit soak only")
	}
	sec := 1800
	if os.Getenv("AUDIT109_QUICK") == "1" {
		sec = 10
	}
	if n, e := strconv.Atoi(os.Getenv("AUDIT_SECONDS")); e == nil && n > 0 {
		sec = n
	}
	b, n, e := adsLoadPinned("../vward-ads-fixture/pro.txt", adsBase)
	if e != nil || n != 241597 || b.ExcludeZone("hihonor.com", "honor.com") < 1 {
		t.Fatal(n, e)
	}
	var calls [2]atomic.Uint64
	var proto [3]atomic.Uint64
	var servers []*httptest.Server
	var us []upstream.Upstream
	fixturePorts := map[int]bool{}
	dnsPorts := map[int]bool{}
	for i := 0; i < 2; i++ {
		i := i
		s := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			calls[i].Add(1)
			proto[r.ProtoMajor].Add(1)
			var raw []byte
			var e error
			if r.Method == "GET" {
				raw, e = base64.RawURLEncoding.DecodeString(r.URL.Query().Get("dns"))
			} else {
				raw, e = io.ReadAll(io.LimitReader(r.Body, 65535))
			}
			q := new(dns.Msg)
			if e != nil || q.Unpack(raw) != nil || len(q.Question) != 1 {
				http.Error(w, "bad", 400)
				return
			}
			name := q.Question[0].Name
			if strings.HasPrefix(name, "timeout-") {
				select {
				case <-r.Context().Done():
					return
				case <-time.After(350 * time.Millisecond):
				}
				return
			}
			if strings.HasPrefix(name, "fail-") || i == 0 && strings.HasPrefix(name, "fallback0-") || i == 1 && strings.HasPrefix(name, "fallback1-") {
				http.Error(w, "fixture down", 503)
				return
			}
			reply := new(dns.Msg).SetReply(q)
			typ := "A 192.0.2.1"
			if q.Question[0].Qtype == dns.TypeAAAA {
				typ = "AAAA 2001:db8::1"
			}
			rr, _ := dns.NewRR(name + " 30 IN " + typ)
			reply.Answer = []dns.RR{rr}
			raw, e = reply.Pack()
			if e != nil {
				http.Error(w, "bad", 500)
				return
			}
			w.Header().Set("Content-Type", "application/dns-message")
			w.Write(raw)
		}))
		s.EnableHTTP2 = os.Getenv("AUDIT_HTTP2") == "1"
		s.StartTLS()
		servers = append(servers, s)
		fixturePorts[s.Listener.Addr().(*net.TCPAddr).Port] = true
	}
	defer func() {
		for _, u := range us {
			u.Close()
		}
		for _, s := range servers {
			s.Close()
		}
	}()
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	var addr []string
	var counters []*adsCounters
	var extras []*dnsfilter.Policy
	for _, profile := range adsProfiles {
		l, e := net.Listen("tcp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		a := l.Addr().String()
		port := l.Addr().(*net.TCPAddr).Port
		l.Close()
		dnsPorts[port] = true
		extra, e := adsExtra(profile, b)
		if e != nil {
			t.Fatal(e)
		}
		extras = append(extras, extra)
		cnt := &adsCounters{}
		var localUs []upstream.Upstream
		for _, s := range servers {
			pool := x509.NewCertPool()
			pool.AddCert(s.Certificate())
			u, e := upstream.AddressToUpstream(s.URL+"/dns-query", &upstream.Options{Timeout: 180 * time.Millisecond, DisableDoHRetry: true, RootCAs: pool, Logger: slog.New(slog.DiscardHandler)})
			if e != nil {
				t.Fatal(e)
			}
			localUs = append(localUs, u)
			us = append(us, u)
		}
		p, e := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, profile.label, b, extra, cnt, localUs)
		if e != nil {
			t.Fatal(e)
		}
		if e = p.Start(ctx); e != nil {
			t.Fatal(e)
		}
		defer p.Shutdown(context.Background())
		addr = append(addr, a)
		counters = append(counters, cnt)
	}
	// Independently assert the APM block in both compatible device profiles.
	for i, x := range extras {
		honor := adsBlocked(b, x, "apm.yun.hihonor.com", nil)
		if honor != (adsProfiles[i].label == "HONOR" || adsProfiles[i].label == "MOBILE") {
			t.Fatalf("HONOR filter leak %d: %v", i, honor)
		}
		if adsBlocked(b, x, "www.youtube.com", nil) {
			t.Fatal("protected domain blocked", i)
		}
	}
	runtime.GC()
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	fd0, g0 := auditFD109(), runtime.NumGoroutine()
	fmt.Printf("START sec=%d domains=%d heap=%d fd=%d goroutines=%d\n", sec, n, m.HeapAlloc, fd0, g0)
	auditDiag109("start", fixturePorts, dnsPorts)
	maxFD, maxG := fd0, g0
	maxHeap := m.HeapAlloc
	samples := map[string][]int64{}
	counts := map[string]int{}
	errcount, total := 0, 0
	start := time.Now()
	round := 0
	domains := []string{"apm.yun.hihonor.com.", "events.cid.samba.tv.", "samsungads.com.", "lgsmartad.com.", "acr0.samsungcloudsolution.com.", "aic.cdpbeacon.lgtvcommon.com.", "www.youtube.com."}
	for time.Since(start) < time.Duration(sec)*time.Second || round < sec {
		round++
		tick := time.Now()
		var wg sync.WaitGroup
		queue := make(chan auditMeasure, 80)
		for j, a := range addr {
			for _, nt := range []string{"udp", "tcp"} {
				phase := "normal"
				switch round % 40 {
				case 10, 11, 12:
					phase = "fallback0"
				case 20, 21, 22:
					phase = "fallback1"
				case 30, 31, 32:
					phase = "fail"
				case 35, 36, 37:
					phase = "timeout"
				}
				for _, d := range []struct {
					name, kind string
					want       int
				}{{fmt.Sprintf("%s-%d-%d.example.invalid.", phase, round, j), phase, func() int {
					if phase == "fail" || phase == "timeout" {
						return dns.RcodeServerFailure
					}
					return dns.RcodeSuccess
				}()}, {domains[(round+j)%len(domains)], "vendor", func() int {
					if adsBlocked(b, extras[j], domains[(round+j)%len(domains)], nil) {
						return dns.RcodeNameError
					}
					return dns.RcodeSuccess
				}()}, {"www.youtube.com.", "protected", dns.RcodeSuccess}} {
					j, a, nt, d := j, a, nt, d
					wg.Add(1)
					go func() {
						defer wg.Done()
						q := new(dns.Msg).SetQuestion(d.name, dns.TypeA)
						if (round+j)%2 == 0 {
							q.Question[0].Qtype = dns.TypeAAAA
						}
						st := time.Now()
						r, _, e := (&dns.Client{Net: nt, Timeout: 1500 * time.Millisecond}).Exchange(q, a)
						good := e == nil && r != nil && r.Rcode == d.want && (d.want != dns.RcodeSuccess || len(r.Answer) == 1)
						if !good {
							fmt.Printf("MISMATCH round=%d profile=%d net=%s name=%s want=%d err=%v reply=%v\n", round, j, nt, d.name, d.want, e, r)
						}
						queue <- auditMeasure{d.kind, time.Since(st).Microseconds(), good}
					}()
				}
			}
		}
		// Drain concurrently with workers: with 8 profiles the final soak
		// produces 88 measurements, more than the old 80-item buffer.
		go func() {
			wg.Wait()
			close(queue)
		}()
		for v := range queue {
			total++
			counts[v.kind]++
			samples[v.kind] = append(samples[v.kind], v.micros)
			if !v.good {
				errcount++
			}
		}
		fd, g := auditFD109(), runtime.NumGoroutine()
		if fd > maxFD {
			maxFD = fd
		}
		if g > maxG {
			maxG = g
		}
		if round%30 == 0 || round == 1 {
			runtime.ReadMemStats(&m)
			if m.HeapAlloc > maxHeap {
				maxHeap = m.HeapAlloc
			}
			fmt.Printf("SAMPLE elapsed=%s rounds=%d queries=%d mismatches=%d heap=%d fd=%d goroutines=%d\n", time.Since(start).Round(time.Millisecond), round, total, errcount, m.HeapAlloc, fd, g)
		}
		if remain := time.Second - time.Since(tick); remain > 0 {
			time.Sleep(remain)
		}
	}
	elapsed := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&m)
	fmt.Printf("END elapsed=%s rounds=%d queries=%d qps=%.2f mismatches=%d heap_peak_sample=%d heap_after_GC=%d fd=%d/%d/%d g=%d/%d/%d calls=%d+%d\n", elapsed, round, total, float64(total)/elapsed.Seconds(), errcount, maxHeap, m.HeapAlloc, fd0, maxFD, auditFD109(), g0, maxG, runtime.NumGoroutine(), calls[0].Load(), calls[1].Load())
	var all []int64
	for _, k := range []string{"normal", "fallback0", "fallback1", "fail", "timeout", "vendor", "protected"} {
		v := samples[k]
		all = append(all, v...)
		fmt.Printf("LATENCY kind=%s count=%d p50=%dus p95=%dus p99=%dus max=%dus\n", k, counts[k], auditPercentile(v, 50), auditPercentile(v, 95), auditPercentile(v, 99), auditPercentile(v, 100))
	}
	fmt.Printf("LATENCY total p50=%dus p95=%dus p99=%dus max=%dus\n", auditPercentile(all, 50), auditPercentile(all, 95), auditPercentile(all, 99), auditPercentile(all, 100))
	for i, c := range counters {
		fmt.Printf("COUNTERS profile=%s queries=%d blocked=%d\n", adsProfiles[i].label, c.queries.Load(), c.blocked.Load())
		if c.queries.Load() != uint64(round*6) {
			t.Errorf("counter mismatch %s", adsProfiles[i].label)
		}
	}
	fmt.Printf("PROTOCOL h1=%d h2=%d\n", proto[1].Load(), proto[2].Load())
	auditDiag109("end", fixturePorts, dnsPorts)
	if os.Getenv("AUDIT_IDLE") == "1" {
		time.Sleep(time.Minute)
		runtime.GC()
		auditDiag109("idle60", fixturePorts, dnsPorts)
		time.Sleep(time.Minute)
		runtime.GC()
		auditDiag109("idle120", fixturePorts, dnsPorts)
	}
	if errcount != 0 {
		t.Errorf("%d mismatches", errcount)
	}
}
