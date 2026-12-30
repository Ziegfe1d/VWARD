package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"
)

// All route and network operations in these tests are fixtures. The helper
// never calls actual ndmc, touches router state or contacts external hosts.
func latencyFixture(t testing.TB, interval int) configuration {
	t.Helper()
	c := defaults()
	c.Components = "vpn"
	c.DomainSeconds = interval
	c.Runtime = t.TempDir()
	c.NDMC = filepath.Join(c.Runtime, "ndmc")
	raw := freshOwnedVPN
	if e := os.WriteFile(c.NDMC, []byte("#!/bin/sh\n[ \"$2\" = \"show running-config\" ] || exit 9\ncat <<'EOF'\n"+raw+"EOF\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return c
}
func latencyResponse(r *http.Request, status int) (*http.Response, error) {
	return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader("")), Header: make(http.Header), Request: r}, nil
}
func latencyClient(fn autoOptTransport) *http.Client { return &http.Client{Transport: fn} }
func startLatencyLoop(t testing.TB, c configuration, queue *autoProbeQueue, token func() uint64, direct, via *http.Client, release func(string) time.Time) (context.CancelFunc, <-chan struct{}) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	go func() {
		defer close(done)
		autoDomainLoop(ctx, c, newAutoSeenBook("", time.Now()), queue.ch, token, direct, via, nil, release)
	}()
	return cancel, done
}
func TestAutoLatencyImmediateIdleAndRate(t *testing.T) {
	c := latencyFixture(t, 5)
	q := newAutoProbeQueue(128)
	var viaCalls atomic.Int32
	checks := make(chan time.Time, 4)
	direct := latencyClient(func(r *http.Request) (*http.Response, error) { checks <- time.Now(); return latencyResponse(r, 200) })
	via := latencyClient(func(r *http.Request) (*http.Response, error) { viaCalls.Add(1); return latencyResponse(r, 200) })
	cancel, done := startLatencyLoop(t, c, q, func() uint64 { return 1 }, direct, via, q.dequeued)
	defer func() { cancel(); <-done }()
	start := time.Now()
	q.offer("first.example.net", nil)
	q.offer("second.example.net", nil)
	var first time.Time
	select {
	case first = <-checks:
	case <-time.After(1500 * time.Millisecond):
		t.Fatal("idle first candidate still waits for periodic tick")
	}
	if first.Sub(start) > time.Second {
		t.Fatal("first candidate delayed", first.Sub(start))
	}
	select {
	case second := <-checks:
		if second.Sub(first) < 4500*time.Millisecond {
			t.Fatal("sustained work rate exceeded", second.Sub(first))
		}
	case <-time.After(6500 * time.Millisecond):
		t.Fatal("backlog starved")
	}
	if viaCalls.Load() != 0 {
		t.Fatal("ISP accessible candidate caused VPN probes")
	}
}

// Opt-in side-by-side exact default interval, same phase pattern. All
// requests target fictional domains and use in-memory fake HTTP transport.
func TestAutoLatencyMeasure(t *testing.T) {
	if os.Getenv("VWARD_AUTO_LATENCY_MEASURE") != "1" {
		t.Skip("timed fixture opt-in")
	}
	const n = 10
	type sample struct {
		i                 int
		delay, processing time.Duration
		via               int32
	}
	results := make(chan sample, n)
	var memBefore, memAfter runtime.MemStats
	runtime.GC()
	runtime.ReadMemStats(&memBefore)
	var usageBefore, usageAfter syscall.Rusage
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &usageBefore)
	wall := time.Now()
	for i := 0; i < n; i++ {
		c := latencyFixture(t, 5)
		q := newAutoProbeQueue(128)
		var viaCalls atomic.Int32
		offered := make(chan time.Time, 1)
		dequeued := make(chan time.Time, 1)
		direct := latencyClient(func(r *http.Request) (*http.Response, error) {
			a := <-offered
			startCheck := <-dequeued
			if i%2 == 0 {
				time.Sleep(10 * time.Millisecond)
				results <- sample{i, startCheck.Sub(a), time.Since(startCheck), 0}
				return latencyResponse(r, 200)
			}
			time.Sleep(100 * time.Millisecond)
			// Hand off to VPN response to measure complete two-path decision.
			offered <- a
			dequeued <- startCheck
			return nil, errors.New("simulated direct unavailable")
		})
		via := latencyClient(func(r *http.Request) (*http.Response, error) {
			viaCalls.Add(1)
			a := <-offered
			startCheck := <-dequeued
			time.Sleep(30 * time.Millisecond)
			results <- sample{i, startCheck.Sub(a), time.Since(startCheck), viaCalls.Load()}
			return nil, errors.New("simulated VPN unavailable")
		})
		release := func(d string) time.Time { a := q.dequeued(d); dequeued <- time.Now(); return a }
		cancel, done := startLatencyLoop(t, c, q, func() uint64 { return 1 }, direct, via, release)
		t.Cleanup(func() { cancel(); <-done })
		go func(i int, q *autoProbeQueue, o chan time.Time) {
			time.Sleep(time.Duration(i) * 500 * time.Millisecond)
			o <- time.Now()
			q.offer(fmt.Sprintf("test%d.example.net", i), nil)
		}(i, q, offered)
	}
	var delays, processing []float64
	viaTotal := int32(0)
	for i := 0; i < n; i++ {
		select {
		case s := <-results:
			delays = append(delays, float64(s.delay.Microseconds())/1000)
			processing = append(processing, float64(s.processing.Microseconds())/1000)
			viaTotal += s.via
		case <-time.After(8 * time.Second):
			t.Fatal("missing latency sample")
		}
	}
	sort.Float64s(delays)
	sort.Float64s(processing)
	runtime.ReadMemStats(&memAfter)
	_ = syscall.Getrusage(syscall.RUSAGE_SELF, &usageAfter)
	cpuMS := float64(usageAfter.Utime.Nano()+usageAfter.Stime.Nano()-usageBefore.Utime.Nano()-usageBefore.Stime.Nano()) / 1e6
	t.Logf("interval=5s n=%d phase=0..4.5s queue_ms p50=%.3f p95=%.3f processing_ms p50=%.3f p95=%.3f via=%d wall_ms=%d total_alloc_delta=%d heap_alloc_delta=%d cpu_self_ms=%.3f", n, delays[4], delays[9], processing[4], processing[9], viaTotal, time.Since(wall).Milliseconds(), memAfter.TotalAlloc-memBefore.TotalAlloc, int64(memAfter.HeapAlloc)-int64(memBefore.HeapAlloc), cpuMS)
	if viaTotal != 5 {
		t.Fatal("extra VPN probes", viaTotal)
	}
}

func TestAutoLatencyVPNGenerationAndFlood(t *testing.T) {
	c := latencyFixture(t, 5)
	q := newAutoProbeQueue(128)
	var gen atomic.Uint64
	gen.Store(1)
	started := make(chan struct{}, 1)
	releaseProbe := make(chan struct{})
	var directCalls, viaCalls atomic.Int32
	direct := latencyClient(func(r *http.Request) (*http.Response, error) {
		directCalls.Add(1)
		started <- struct{}{}
		select {
		case <-releaseProbe:
		case <-r.Context().Done():
		}
		return nil, errors.New("simulated direct failure")
	})
	via := latencyClient(func(r *http.Request) (*http.Response, error) { viaCalls.Add(1); return latencyResponse(r, 200) })
	cancel, done := startLatencyLoop(t, c, q, gen.Load, direct, via, q.dequeued)
	defer func() { cancel(); <-done }()
	q.offer("first.example.net", nil)
	select {
	case <-started:
	case <-time.After(time.Second):
		t.Fatal("initial probe did not start")
	}
	for i := 0; i < 100000; i++ {
		q.offer(fmt.Sprintf("d%d.example.net", i%1000), nil)
	}
	q.mu.Lock()
	pending := len(q.pending)
	q.mu.Unlock()
	if pending != 128 || len(q.ch) != 128 {
		t.Fatalf("queue flood not bounded %d/%d", pending, len(q.ch))
	}
	gen.Store(2)
	close(releaseProbe)
	time.Sleep(100 * time.Millisecond)
	if directCalls.Load() != 1 || viaCalls.Load() != 0 {
		t.Fatal("stale generation started VPN probe", directCalls.Load(), viaCalls.Load())
	}
	begin := time.Now()
	cancel()
	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("cooldown cancellation blocked")
	}
	if time.Since(begin) > time.Second {
		t.Fatal("cancellation too slow")
	}
}

func TestAutoLatencyDownCadence(t *testing.T) {
	c := latencyFixture(t, 1)
	q := newAutoProbeQueue(128)
	var gen atomic.Uint64
	checked := make(chan string, 4)
	removed := make(chan string, 4)
	direct := latencyClient(func(r *http.Request) (*http.Response, error) {
		checked <- r.URL.Hostname()
		return latencyResponse(r, 200)
	})
	cancel, done := startLatencyLoop(t, c, q, gen.Load, direct, direct, func(d string) time.Time { removed <- d; return q.dequeued(d) })
	defer func() { cancel(); <-done }()
	q.offer("down1.example.net", nil)
	q.offer("down2.example.net", nil)
	select {
	case <-removed:
		t.Fatal("down queue consumed immediately")
	case <-time.After(150 * time.Millisecond):
	}
	select {
	case d := <-removed:
		if d != "down1.example.net" {
			t.Fatal(d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("down discard cadence lost")
	}
	if len(q.ch) != 1 {
		t.Fatal("down discard drained more than one")
	}
	select {
	case <-checked:
		t.Fatal("VPN down started probe")
	default:
	}
	gen.Store(3)
	select {
	case d := <-checked:
		if d != "down2.example.net" {
			t.Fatal(d)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("healthy queue did not resume")
	}
}

func TestAutoLatencyImmediateNativeSave(t *testing.T) {
	c := latencyFixture(t, 5)
	q := newAutoProbeQueue(128)
	t.Setenv("VWARD_CONFIG", filepath.Join(c.Runtime, "config.json"))
	script := `#!/bin/sh
set -eu
cd "$(dirname "$0")"
printf '%s\n' "$2" >> commands
case "$2" in
 'show running-config')
   printf 'object-group fqdn Auto_Domains\n description Auto_Domains\n'
   if [ -f members ]; then while IFS= read -r d; do printf ' include %s\n' "$d"; done < members; fi
   printf '!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n!\n';;
 'object-group fqdn Auto_Domains include '*)
   printf '%s\n' "${2##* }" >> members;;
 'system configuration save')
   printf 'saved\n' >> saves;;
 *) exit 9;;
esac
`
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	var directCalls, viaCalls atomic.Int32
	direct := latencyClient(func(r *http.Request) (*http.Response, error) {
		directCalls.Add(1)
		return nil, errors.New("simulated direct unavailable")
	})
	via := latencyClient(func(r *http.Request) (*http.Response, error) { viaCalls.Add(1); return latencyResponse(r, 200) })
	cancel, done := startLatencyLoop(t, c, q, func() uint64 { return 1 }, direct, via, q.dequeued)
	defer func() { cancel(); <-done }()
	start := time.Now()
	q.offer("new.example.net", nil)
	elapsed := optWaitSaves(t, c.Runtime, 1, 1500*time.Millisecond)
	cmds := optRead(t, c.Runtime, "commands")
	if directCalls.Load() != 1 || viaCalls.Load() != 1 || strings.Count(cmds, "show running-config\n") != 3 || strings.Count(cmds, "system configuration save\n") != 1 || optRead(t, c.Runtime, "members") != "new.example.net\n" {
		t.Fatal("native safety/read/write pattern changed", cmds, directCalls.Load(), viaCalls.Load())
	}
	t.Logf("default 5s first learned domain durable simulated save after %v; R3/W1/S1; ISP=1 VPN=1; total elapsed=%v", elapsed, time.Since(start))
}
