package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func round3OutputScript(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(t.TempDir(), "ndmc")
	if e := os.WriteFile(p, []byte("#!/bin/sh\n"+body+"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	return p
}
func TestRound3NativeOutputLimit(t *testing.T) {
	const limit = 2 * 1024 * 1024
	for _, tc := range []struct {
		name, body string
		size       int
		fail       bool
	}{
		{"small", "printf 'ordinary readback\\n' ", 18, false},
		{"exact", fmt.Sprintf("head -c %d /dev/zero | tr '\\000' x", limit), limit, false},
		{"one over", fmt.Sprintf("head -c %d /dev/zero | tr '\\000' x", limit+1), 0, true},
		{"combined", fmt.Sprintf("head -c %d /dev/zero | tr '\\000' x; head -c 524288 /dev/zero | tr '\\000' y >&2", limit-524288+1), 0, true},
		{"truncated error", fmt.Sprintf("head -c %d /dev/zero | tr '\\000' x; printf 'error: lost acknowledgement' >&2", limit), 0, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := round3OutputScript(t, tc.body)
			ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
			defer cancel()
			out, e := nativeCommand(ctx, p, "show running-config")
			if (e != nil) != tc.fail || len(out) != tc.size {
				t.Fatalf("size=%d err=%v want bytes=%d error=%t", len(out), e, tc.size, tc.fail)
			}
		})
	}
}
func TestRound3OverflowReturnsPromptly(t *testing.T) {
	p := round3OutputScript(t, "head -c 3145728 /dev/zero | tr '\\000' x; sleep 2")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	start := time.Now()
	out, e := nativeCommand(ctx, p, "show running-config")
	elapsed := time.Since(start)
	t.Logf("elapsed=%v returned=%d err=%v", elapsed, len(out), e)
	if e == nil || out != "" || elapsed > 1500*time.Millisecond {
		t.Fatal("oversized command did not stop safely")
	}
}
func TestRound3NativeErrorMarkers(t *testing.T) {
	for _, s := range []string{"eRrOr: failure", "ERROR[123]", "Core::Configurator: not found: path"} {
		p := round3OutputScript(t, fmt.Sprintf("printf '%%s\\n' %q >&2", s))
		out, e := nativeCommand(context.Background(), p, "show running-config")
		if e == nil || out != "" {
			t.Fatal("missed marker", s)
		}
	}
	p := round3OutputScript(t, "printf 'not an actual native failure\\n'")
	out, e := nativeCommand(context.Background(), p, "show running-config")
	if e != nil || !strings.Contains(out, "not an actual") {
		t.Fatal(e, out)
	}
}

func TestRound3OversizeNeverMutates(t *testing.T) {
	dir := t.TempDir()
	log := filepath.Join(dir, "calls")
	p := round3OutputScript(t, fmt.Sprintf("printf '%%s\\n' \"$2\" >> %q\n[ \"$2\" = 'show running-config' ] || exit 9\nprintf '%%s\\n' '!' 'object-group fqdn Auto_Domains' '!' 'dns-proxy' ' route object-group Auto_Domains OpkgTun0 auto' '!'\nhead -c 2097152 /dev/zero | tr '\\000' '\\n'", log))
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	ok, e := appendDomain(ctx, p, "Auto_Domains", "OpkgTun0", "fresh.example.net")
	b, be := os.ReadFile(log)
	if ok || e == nil || be != nil || string(b) != "show running-config\n" {
		t.Fatal("oversized read allowed writer", ok, e, be, string(b))
	}
}
func TestRound3OversizeBurst(t *testing.T) {
	p := round3OutputScript(t, "head -c 33554432 /dev/zero | tr '\\000' x")
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	for i := 0; i < 8; i++ {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		out, e := nativeCommand(ctx, p, "show running-config")
		cancel()
		if out != "" || e == nil {
			t.Fatal("overlong output accepted", i, len(out), e)
		}
	}
	runtime.ReadMemStats(&after)
	per := (after.TotalAlloc - before.TotalAlloc) / 8
	t.Logf("8 synthetic 32MiB output attempts stopped; allocated per call=%d elapsed=%v", per, time.Since(start))
	if per > 10*1024*1024 {
		t.Fatal("allocation cap not effective", per)
	}
}
