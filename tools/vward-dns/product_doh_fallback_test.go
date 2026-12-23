package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestScopedFallbackHysteresisAndPermissions(t *testing.T) {
	now := time.Unix(1000, 0)
	for _, tc := range []struct {
		mode         string
		origin, want bool
	}{{"vpn", false, true}, {"auto", true, true}, {"auto", false, false}, {"wait", true, false}, {"isp", true, false}} {
		var state scopedFallbackState
		for i := 0; i < 3; i++ {
			state.observe(now.Add(time.Duration(i)*30*time.Second), tc.mode, tc.origin, true, true, false, true)
		}
		if state.on != tc.want {
			t.Fatalf("%s origin=%v: got %v want %v", tc.mode, tc.origin, state.on, tc.want)
		}
		if tc.want {
			for i := 3; i < 5; i++ {
				state.observe(now.Add(time.Duration(i)*30*time.Second), tc.mode, tc.origin, true, true, true, true)
				if !state.on {
					t.Fatal("returned before 3 healthy samples")
				}
			}
			state.observe(now.Add(5*30*time.Second), tc.mode, tc.origin, true, true, true, true)
			if state.on {
				t.Fatal("did not restore exact endpoint")
			}
		}
	}
	var s scopedFallbackState
	for i := 0; i < 3; i++ {
		s.observe(now, "vpn", false, true, true, false, true)
	}
	if s.on {
		t.Fatal("replay counted")
	}
	for i := 1; i < 3; i++ {
		s.observe(now.Add(time.Duration(i)*30*time.Second), "vpn", false, true, true, false, true)
	}
	if !s.on {
		t.Fatal("3 spaced failures failed")
	}
	s.observe(now.Add(61*time.Second), "vpn", false, false, true, false, true)
	if s.on {
		t.Fatal("stale native scope lease authorized fallback")
	}
	for i := 0; i < 4; i++ {
		s.observe(now.Add(time.Duration(i+3)*30*time.Second), "vpn", false, true, true, false, false)
	}
	if s.on {
		t.Fatal("unproven ordinary DNS enabled")
	}
}

func TestVPNReceiptExactScopeAndExpiry(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	start, e := processIdentityCurrent()
	if e != nil {
		t.Fatal(e)
	}
	h, scope := strings.Repeat("a", 64), strings.Repeat("b", 64)
	p := filepath.Join(dir, "doh-vpn-approved")
	for _, tc := range []struct {
		pid, start     string
		stamp          int64
		selection, dev string
		idx            int
		scope          string
		ok             bool
	}{
		{pidText(), start, time.Now().Unix(), h, "opkgtun0", 14, scope, true},
		{"1", start, time.Now().Unix(), h, "opkgtun0", 14, scope, false},
		{pidText(), "1", time.Now().Unix(), h, "opkgtun0", 14, scope, false},
		{pidText(), start, time.Now().Unix() - 91, h, "opkgtun0", 14, scope, false},
		{pidText(), start, time.Now().Unix() + 10, h, "opkgtun0", 14, scope, false},
		{pidText(), start, time.Now().Unix(), h, "opkgtun1", 14, scope, false},
		{pidText(), start, time.Now().Unix(), h, "opkgtun0", 15, scope, false},
		{pidText(), start, time.Now().Unix(), h, "opkgtun0", 14, strings.Repeat("c", 64), false},
	} {
		if e = os.WriteFile(p, []byte(fmt.Sprintf("%s %s %d %s %s %d %s\n", tc.pid, tc.start, tc.stamp, tc.selection, tc.dev, tc.idx, tc.scope)), 0600); e != nil {
			t.Fatal(e)
		}
		if got := pilotVPNLease(dir, h, "opkgtun0", scope, 14); got.After(time.Now()) != tc.ok {
			t.Fatalf("receipt %+v approved=%v", tc, got)
		}
	}
}
