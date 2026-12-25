package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestBackgroundBudgetNoNightGateAndNoGrowth(t *testing.T) {
	start := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	// Previously idle for more than an hour: accumulated budget can be
	// consumed in daylight. A newly started process must earn it.
	b := backgroundBudget{refillAt: start.Add(-63 * time.Minute)}
	for i := 0; i < 3; i++ {
		if !b.reserve(start.Add(time.Duration(i) * 5 * time.Minute)) {
			t.Fatalf("quiet daytime attempt %d denied", i)
		}
	}
	if b.reserve(start.Add(11*time.Minute)) || b.reserve(start.Add(15*time.Minute)) {
		t.Fatal("unbounded burst")
	}
	if !b.reserve(start.Add(30 * time.Minute)) {
		t.Fatal("rolling refill absent")
	}
	var cold backgroundBudget
	if cold.reserve(start) || cold.reserve(start.Add(5*time.Minute)) {
		t.Fatal("restart minted immediate budget")
	}
	if !cold.reserve(start.Add(25 * time.Minute)) {
		t.Fatal("cold process never earns budget")
	}
	// One long-lived process followed by frequent restarts; any rolling 24h
	// stays at or below the old six-hour quota without an extra disk writer.
	all := backgroundBudget{refillAt: start.Add(-2 * time.Hour)}
	var admissions []time.Time
	for i := 0; i < 576; i++ {
		now := start.Add(time.Duration(i) * 5 * time.Minute)
		if i >= 288 && i%11 == 0 {
			all = backgroundBudget{refillAt: now}
		}
		if all.reserve(now) {
			admissions = append(admissions, now)
			count := 0
			for _, at := range admissions {
				if !at.After(now) && at.After(now.Add(-24*time.Hour)) {
					count++
				}
			}
			if count > 72 {
				t.Fatalf("extra daily service load after restart: %d", count)
			}
		}
	}
	if len(admissions) < 75 {
		t.Fatalf("scheduler stalled: %d", len(admissions))
	}
	slow := backgroundBudget{tick: 10 * time.Minute, refillAt: start.Add(-2 * time.Hour)}
	attempts := 0
	for i := 0; i < 144; i++ {
		if slow.reserve(start.Add(time.Duration(i) * 10 * time.Minute)) {
			attempts++
		}
	}
	if attempts > 36 || attempts < 28 {
		t.Fatalf("slower configured cadence exceeds its old nightly quota or stalls: %d", attempts)
	}
	if b.reserve(start.Add(-time.Hour)) {
		t.Fatal("backward wall clock opened new budget")
	}
}

func TestBackgroundLoadAdmitsOnlyFreshCounterReserve(t *testing.T) {
	at := time.Unix(1000, 0)
	prev := backgroundSample{at: at, memoryKiB: 48 * 1024, cpuTotal: 1000, cpuIdle: 500, wan: backgroundLink{index: 2, rx: 2000, tx: 3000}, lan: backgroundLink{index: 3, rx: 8000, tx: 9000}}
	next := prev
	next.at = at.Add(5 * time.Minute)
	next.cpuTotal += 30000
	next.cpuIdle += 25000
	next.wan.rx += 1024 * 100
	next.lan.tx += 1024 * 100
	if got := backgroundLoadReason(prev, next, 10*time.Minute); got != "" {
		t.Fatal(got)
	}
	for _, change := range []struct {
		name  string
		apply func(*backgroundSample)
	}{
		{"stale", func(s *backgroundSample) { s.at = at.Add(20 * time.Minute) }},
		{"counter reset", func(s *backgroundSample) { s.wan.tx = 0 }},
		{"new interface", func(s *backgroundSample) { s.lan.index++ }},
		{"low memory", func(s *backgroundSample) { s.memoryKiB = 16 * 1024 }},
		{"CPU pressure", func(s *backgroundSample) { s.cpuIdle = prev.cpuIdle + 10 }},
		{"traffic", func(s *backgroundSample) { s.lan.rx += 300 * 1024 * 1024 }},
	} {
		c := next
		change.apply(&c)
		if got := backgroundLoadReason(prev, c, 10*time.Minute); got == "" {
			t.Fatalf("%s allowed", change.name)
		}
	}
}

func TestBackgroundGuardNeedsFreshCompleteOwnedReceipt(t *testing.T) {
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	last := filepath.Join(dir, "last")
	good := fmt.Sprintf("HEALTHY\nbackground-v1 1000 wan0\n")
	for _, casev := range []struct {
		name, frame, stamp, device string
		now                        uint64
		want                       bool
	}{
		{"healthy", good, "1000\n", "wan0", 1060, true},
		{"old", good, "1000\n", "wan0", 1300, false},
		{"future", good, "1000\n", "wan0", 999, false},
		{"wrong interface", good, "1000\n", "wan1", 1060, false},
		{"incomplete", good, "1001\n", "wan0", 1060, false},
		{"old format", "HEALTHY\n", "1000\n", "wan0", 1060, false},
		{"failure", "DNS_ONLY_FAILURE\nbackground-v1 1000 wan0\n", "1000\n", "wan0", 1060, false},
		{"junk", good + "more\n", "1000\n", "wan0", 1060, false},
	} {
		if err := os.WriteFile(state, []byte(casev.frame), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(last, []byte(casev.stamp), 0600); err != nil {
			t.Fatal(err)
		}
		got := backgroundGuardReceipt(state, last, casev.device, casev.now)
		if got != casev.want {
			t.Fatalf("%s: %v", casev.name, got)
		}
	}
	os.WriteFile(state, []byte(good), 0600)
	os.WriteFile(last, []byte("1000\n"), 0600)
	if err := os.Chmod(state, 0666); err != nil {
		t.Fatal(err)
	}
	if backgroundGuardReceipt(state, last, "wan0", 1060) {
		t.Fatal("writable receipt admitted")
	}
	os.Remove(state)
	if err := os.Symlink(last, state); err != nil {
		t.Fatal(err)
	}
	if backgroundGuardReceipt(state, last, "wan0", 1060) {
		t.Fatal("symlink admitted")
	}
}
