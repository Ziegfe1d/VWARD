package main

import (
	"fmt"
	"os"
	"runtime"
	"syscall"
	"testing"
	"time"
)

func scaleCPU() float64 {
	var u syscall.Rusage
	if syscall.Getrusage(syscall.RUSAGE_SELF, &u) != nil {
		return 0
	}
	return float64(u.Utime.Sec+u.Stime.Sec) + float64(u.Utime.Usec+u.Stime.Usec)/1e6
}
func TestScaleADSUnderInventoryLoad(t *testing.T) {
	if os.Getenv("VWARD_SCALE_DNS") != "1" {
		t.Skip("explicit combined soak only")
	}
	raw := scaleRawWithWidth(8000, 3000, 16)
	c := defaults()
	stop := make(chan struct{})
	done := make(chan struct {
		n   int
		err error
		max time.Duration
	}, 1)
	start := time.Now()
	cpu := scaleCPU()
	go func() {
		ticker := time.NewTicker(100 * time.Millisecond)
		defer ticker.Stop()
		n := 0
		var max time.Duration
		for {
			select {
			case <-stop:
				done <- struct {
					n   int
					err error
					max time.Duration
				}{n, nil, max}
				return
			case <-ticker.C:
				at := time.Now()
				s, e := parseIPCategorySnapshotFor(raw, c, []string{"telegram", "meta", "__none"}[n%3])
				if e != nil || len(s.routes) != 3000 || len(s.groups) != 503 {
					done <- struct {
						n   int
						err error
						max time.Duration
					}{n, fmt.Errorf("inventory mismatch: %v", e), max}
					return
				}
				if !chooseAuto(s.groups, c.AutoGroup, c.NativeTunnel, "fresh.example.net").fallback {
					done <- struct {
						n   int
						err error
						max time.Duration
					}{n, fmt.Errorf("lookup mismatch"), max}
					return
				}
				if d := time.Since(at); d > max {
					max = d
				}
				n++
			}
		}
	}()
	defer func() {
		close(stop)
		r := <-done
		var m runtime.MemStats
		runtime.GC()
		runtime.ReadMemStats(&m)
		elapsed := time.Since(start)
		t.Logf("COMBINED snapshots=%d maximum=%v elapsed=%v total_cpu=%.2fs avg_one_core=%.1f%% heap_after_gc=%d sys=%d error=%v", r.n, r.max, elapsed, scaleCPU()-cpu, 100*(scaleCPU()-cpu)/elapsed.Seconds(), m.HeapAlloc, m.Sys, r.err)
		if r.err != nil || r.n < 100 {
			t.Fatal("combined inventory load failed", r.err)
		}
	}()
	TestADS112FinalDNS(t)
}
