package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Verify parser reuse uses the exact post-write, pre-save authoritative
// snapshot, not preview, and cannot be published with failed save/receipt.
func TestAutoNativeVerifiedReadback(t *testing.T) {
	for _, fail := range []string{"", "save", "readback", "permit"} {
		t.Run(fail, func(t *testing.T) {
			f := autoFixture()
			d := "fresh-native.example.net"
			var verified map[string]*fqdnList
			reads := 0
			call := func(ctx context.Context, cmd string) (string, error) {
				if cmd == "show running-config" {
					reads++
					if fail == "readback" && reads == 3 {
						return "", errors.New("readback fail")
					}
				}
				if cmd == "system configuration save" && fail == "save" {
					return "", errors.New("save fail")
				}
				return f.command(ctx, cmd)
			}
			permit := func() bool { return fail != "permit" || reads < 3 }
			out, e := autoDomainStepTxn(context.Background(), call, "Auto_Domains", "OpkgTun0", d, nil, permit, func(context.Context, string) bool { return true }, func() (io.Closer, error) { return nativeIOCloser{}, nil }, nil, &verified)
			if fail != "" {
				if e == nil || verified != nil || out != "" {
					t.Fatal("unconfirmed preview published", e, out, verified)
				}
				return
			}
			if e != nil || out != "Auto_Domains" || verified == nil || !strings.Contains(strings.Join(verified[out].Includes, " "), d) {
				t.Fatal(out, e, verified)
			}
			if reads != 3 {
				t.Fatal("native IO changed", reads)
			}
			now := time.Now()
			var cache autoPreviewCache
			cache.storeParsed(verified, now)
			m, e := cache.read(context.Background(), func(context.Context, string) (string, error) { return "", errors.New("unexpected read") }, now.Add(59*time.Second))
			if e != nil || m[out] != verified[out] {
				t.Fatal("did not reuse parsed readback", e)
			}
			if _, e = cache.read(context.Background(), func(context.Context, string) (string, error) { return "", errors.New("expected expiry") }, now.Add(time.Minute)); e == nil {
				t.Fatal("TTL extended")
			}
		})
	}
}

type nativeIOCloser struct{}

func (nativeIOCloser) Close() error { return nil }

func BenchmarkAutoNativePostSavePreview(b *testing.B) {
	var raw strings.Builder
	for i := 0; i < 32; i++ {
		fmt.Fprintf(&raw, "object-group fqdn g%d\n description G%d\n", i, i)
		for j := 0; j < 250; j++ {
			fmt.Fprintf(&raw, " include d%d.g%d.example.net\n", j, i)
		}
		raw.WriteString("!\n")
	}
	data := raw.String()
	parsed, e := parseNativeLists(data)
	if e != nil {
		b.Fatal(e)
	}
	at := time.Now()
	for _, reuse := range []bool{false, true} {
		b.Run(fmt.Sprintf("reuse=%v", reuse), func(b *testing.B) {
			b.ReportAllocs()
			var s autoPreviewCache
			for i := 0; i < b.N; i++ {
				if reuse {
					s.storeParsed(parsed, at)
				} else {
					s.store(data, at)
				}
			}
			if s.lists == nil {
				b.Fatal("missing snapshot")
			}
		})
	}
}

// Fixture only. Uses native-intent real filesystem receipts, with modeled
// ndmc latencies; no traffic or physical router. Optional slower scenario.
func TestAutoNativeLatencyModel(t *testing.T) {
	if os.Getenv("VWARD_NATIVE_LATENCY_MODEL") != "1" {
		t.Skip("opt-in latency model")
	}
	t.Setenv("VWARD_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	f := autoFixture()
	reads, writes, saves := 0, 0, 0
	var savedAt, writeAt time.Time
	legacy := os.Getenv("VWARD_NATIVE_LEGACY_PREVIEW") == "1"
	var lastRaw string
	book := newAutoSeenBook(filepath.Join(filepath.Dir(configPath()), "auto-seen.json"), time.Now())
	start := time.Now()
	call := func(ctx context.Context, cmd string) (string, error) {
		delay := 100 * time.Millisecond
		switch cmd {
		case "show running-config":
			reads++
		case "system configuration save":
			saves++
			delay = 4 * time.Second
		default:
			writes++
			delay = time.Second
		}
		select {
		case <-time.After(delay):
		case <-ctx.Done():
			return "", ctx.Err()
		}
		if cmd == "system configuration save" {
			savedAt = time.Now()
		} else if cmd != "show running-config" {
			writeAt = time.Now()
		}
		if cmd != "show running-config" {
			if p, e := readCatalogPending(); e != nil || p.Service != "native-auto" {
				t.Fatal("missing durable marker before write", e)
			}
		}
		raw, e := f.command(ctx, cmd)
		if cmd == "show running-config" && e == nil {
			lastRaw = raw
		}
		return raw, e
	}
	var cache autoPreviewCache
	for i := 0; i < 3; i++ {
		var m map[string]*fqdnList
		stamp := time.Now()
		out, e := autoDomainStepTxn(context.Background(), call, "Auto_Domains", "OpkgTun0", fmt.Sprintf("new%d.native.test", i), book, func() bool { return true }, func(context.Context, string) bool { return true }, func() (io.Closer, error) { return nativeIOCloser{}, nil }, &nativeListTxn{origin: "native-auto"}, &m, func(ctx context.Context) (map[string]*fqdnList, error) { return cache.read(ctx, call, time.Now()) })
		if e != nil || out != "Auto_Domains" {
			t.Fatal(out, e)
		}
		if e = catalogPendingGuard(); e != nil {
			t.Fatal(e)
		}
		if legacy {
			cache.store(lastRaw, time.Now())
		} else {
			cache.storeParsed(m, time.Now())
		}
		t.Logf("domain=%d apply=%v save=%v completion=%v", i, writeAt.Sub(stamp), savedAt.Sub(stamp), time.Since(stamp))
	}
	if reads != 7 || writes != 3 || saves != 3 {
		t.Fatal(reads, writes, saves)
	}
	t.Logf("legacy preview=%v; 3 new domains read=%d write=%d save=%d total=%v; 3 pending file create+fsync, 6 dir fsync, 3 unlink, 6 manual-epoch checks, 0 ownership disk flushes in txn", legacy, reads, writes, saves, time.Since(start))
}

// A successful native reply does not authorize caching when durable intent
// could not be released. Simulate a filesystem failure at that boundary.
func TestAutoNativeClearFailureDiscardsReadback(t *testing.T) {
	t.Setenv("VWARD_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	f := autoFixture()
	var verified map[string]*fqdnList
	call := func(ctx context.Context, cmd string) (string, error) {
		raw, e := f.command(ctx, cmd)
		if e == nil && cmd == "system configuration save" {
			p := catalogPendingPath()
			// Force clearCatalogPending's remove to fail; no external router touched.
			if e = os.Remove(p); e != nil {
				t.Fatal(e)
			}
			if e = os.Mkdir(p, 0700); e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(filepath.Join(p, "fixture-hold"), []byte("hold"), 0600); e != nil {
				t.Fatal(e)
			}
		}
		return raw, e
	}
	out, e := autoDomainStepTxn(context.Background(), call, "Auto_Domains", "OpkgTun0", "fresh.native.test", nil, func() bool { return true }, func(context.Context, string) bool { return true }, func() (io.Closer, error) { return nativeIOCloser{}, nil }, &nativeListTxn{origin: "native-auto"}, &verified)
	if e == nil || out != "" || verified != nil || catalogPendingGuard() == nil {
		t.Fatal("unconfirmed cache published", out, e, verified)
	}
}

// Document the existing save-ACK boundary, not a change to save semantics.
// ndmc rc0 is accepted for system configuration save even when the response
// contains no proof of persistence; exact synchronous ACK is supported only
// by other transaction origins today. Actual Keenetic timing != this model.
func TestAutoNativeSaveACKContract(t *testing.T) {
	for _, x := range []struct {
		cmd, reply string
		accepted   bool
	}{
		{"system configuration save", "", true},
		{"copy running-config startup-config", "Copied: running-config -> startup-config", false},
	} {
		t.Run(x.cmd, func(t *testing.T) {
			t.Setenv("VWARD_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			txn := nativeListTxn{origin: "native-auto"}
			call := func(context.Context, string) (string, error) { return x.reply, nil }
			if _, e := txn.call(context.Background(), "object-group fqdn Auto_Domains include fresh.native.test", call); e != nil {
				t.Fatal(e)
			}
			if _, e := txn.call(context.Background(), x.cmd, call); e != nil {
				t.Fatal(e)
			}
			if e := txn.finish(nil); (e == nil) != x.accepted {
				t.Fatal("unexpected ACK contract", e)
			}
			if (catalogPendingGuard() == nil) != x.accepted {
				t.Fatal("unexpected receipt disposition")
			}
		})
	}
}
