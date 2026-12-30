package main

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"
)

type scaleCase struct{ domains, routes int }

var scaleCases = []scaleCase{{668, 138}, {1000, 150}, {3000, 1000}, {8000, 3000}}

func scaleRaw(n, r int) string { return scaleRawWithWidth(n, r, 269) }
func scaleRawWithWidth(n, r, width int) string {
	var b strings.Builder
	b.WriteString(catBase)
	b.WriteString("object-group fqdn MetaScale\n description Meta\n include facebook.com\n!\n")
	for g, i := 0, 2; i < n; g++ {
		fmt.Fprintf(&b, "object-group fqdn Scale%d\n description External%d\n", g, g)
		for j := 0; j < width && i < n; j++ {
			fmt.Fprintf(&b, " include d%d.g%d.scale.test\n", j, g)
			i++
		}
		b.WriteString("!\n")
	}
	b.WriteString("dns-proxy\n route object-group MetaScale OpkgTun0 auto\n")
	for g, i := 0, 2; i < n; g, i = g+1, i+width {
		target := "ISP"
		if g%2 == 1 {
			target = "OpkgTun0"
		}
		fmt.Fprintf(&b, " route object-group Scale%d %s auto\n", g, target)
	}
	b.WriteString("!\n")
	for i := 0; i < r; i++ {
		// Synthetic native configuration only; never executed on networking hardware.
		fmt.Fprintf(&b, "ip route 11.%d.%d.0 255.255.255.0 ISP auto\n!\n", i/256, i%256)
	}
	return b.String()
}
func scaleCandidates() []string {
	v := make([]string, 100)
	for i := range v {
		v[i] = fmt.Sprintf("candidate-%d.example.net", i)
	}
	return v
}
func TestScaleNativeLarge(t *testing.T) {
	c := defaults()
	feed, e := parseIPCategoryFeed(catFeed)
	if e != nil {
		t.Fatal(e)
	}
	for _, x := range scaleCases {
		t.Run(fmt.Sprintf("D%d_R%d", x.domains, x.routes), func(t *testing.T) {
			raw := scaleRaw(x.domains, x.routes)
			snap, e := parseIPCategorySnapshotFor(raw, c, "telegram")
			if e != nil || !snap.active || len(snap.routes) != x.routes {
				t.Fatalf("bad snapshot: active=%v routes=%d err=%v", snap.active, len(snap.routes), e)
			}
			count := 0
			for _, g := range snap.groups {
				count += len(g.Includes)
				if len(g.Includes)+len(g.Excludes) > 300 {
					t.Fatal("overflow")
				}
			}
			if count != x.domains {
				t.Fatalf("domains %d!=%d", count, x.domains)
			}
			if got := chooseAuto(snap.groups, c.AutoGroup, c.NativeTunnel, "d0.g0.scale.test"); got.dest != "" || got.fallback {
				t.Fatal("existing domain altered")
			}
			if got := chooseAuto(snap.groups, c.AutoGroup, c.NativeTunnel, "fresh.example.net"); !got.fallback {
				t.Fatal("unknown not selected")
			}
			primary := scaleCandidates()
			if got := planCatalogDomains(snap.groups, snap.groups["Domain27"], c, primary, primary); len(got) != len(primary) {
				t.Fatalf("plan length %d", len(got))
			}
			f := &ipCatFixture{raw: raw}
			manual := ipRouteLine(feed.v4[0], c.NativeTunnel)
			f.raw += manual + "\n!\n"
			path := filepath.Join(t.TempDir(), "state")
			fetch := func(context.Context) (ipCategoryFeed, error) { return feed, nil }
			permit := func() bool { return true }
			start := time.Now()
			res, e := syncIPCategory(context.Background(), c, path, f.call, fetch, permit, nil)
			elapsed := time.Since(start)
			if e != nil || res.added != 8 || res.external != 1 || f.count("system configuration save") != 1 {
				t.Fatalf("sync %+v %v", res, e)
			}
			reads, writes := f.count("show running-config"), f.count("ip route ")
			f.commands = nil
			start = time.Now()
			res, e = syncIPCategory(context.Background(), c, path, f.call, fetch, permit, nil)
			repeat := time.Since(start)
			if e != nil || res.added != 0 || res.owned != 8 || f.count("ip route ") != 0 || f.count("system configuration save") != 0 {
				t.Fatalf("repeat %+v %v", res, e)
			}
			repeatReads := f.count("show running-config")
			f.raw = strings.Replace(f.raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
			f.commands = nil
			res, e = syncIPCategory(context.Background(), c, path, f.call, fetch, permit, nil)
			if e != nil || res.removed != 8 || !strings.Contains(f.raw, manual) || f.count("no ip route ") != 8 {
				t.Fatalf("delete %+v %v", res, e)
			}
			startRaw := strings.Replace(raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
			if f.raw != startRaw+manual+"\n!\n" {
				t.Fatal("foreign config altered")
			}
			t.Logf("domains=%d groups=%d external_routes=%d bytes=%d add=%v reads=%d writes=%d save=1 no_change=%v reads=%d writes=0 save=0 preserved=%d", count, len(snap.groups), x.routes, len(raw), elapsed, reads, writes, repeat, repeatReads, x.routes+1)
		})
	}
}
func BenchmarkScaleInventory(b *testing.B) {
	c := defaults()
	for _, x := range scaleCases {
		b.Run(fmt.Sprintf("D%d_R%d", x.domains, x.routes), func(b *testing.B) {
			raw := scaleRaw(x.domains, x.routes)
			s, e := parseIPCategorySnapshotFor(raw, c, "telegram")
			if e != nil {
				b.Fatal(e)
			}
			primary := scaleCandidates()
			b.Run("NativeParse", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, e := parseNativeLists(raw); e != nil {
						b.Fatal(e)
					}
				}
			})
			for _, svc := range []string{"telegram", "meta", "__none"} {
				b.Run("Snapshot_"+svc, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						if _, e := parseIPCategorySnapshotFor(raw, c, svc); e != nil {
							b.Fatal(e)
						}
					}
				})
			}
			b.Run("ChooseAuto", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if !chooseAuto(s.groups, c.AutoGroup, c.NativeTunnel, "fresh.example.net").fallback {
						b.Fatal("choice")
					}
				}
			})
			b.Run("CatalogPlan100", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if len(planCatalogDomains(s.groups, s.groups["Domain27"], c, primary, primary)) != 100 {
						b.Fatal("plan")
					}
				}
			})
			p := netip.MustParsePrefix("149.154.160.0/20")
			b.Run("CheckRoute", func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, e := categoryExact(s, p); e != nil || categoryProtected(s, p, c, nil) {
						b.Fatal("route", e)
					}
				}
			})
		})
	}
}
func TestScaleRepeatedSnapshots(t *testing.T) {
	c := defaults()
	raw := scaleRaw(8000, 3000)
	runtime.GC()
	var m0, m1 runtime.MemStats
	runtime.ReadMemStats(&m0)
	samples := make([]time.Duration, 0, 120)
	start := time.Now()
	for i := 0; i < 120; i++ {
		at := time.Now()
		s, e := parseIPCategorySnapshotFor(raw, c, []string{"telegram", "meta", "__none"}[i%3])
		if e != nil || len(s.routes) != 3000 {
			t.Fatal(e)
		}
		if !chooseAuto(s.groups, c.AutoGroup, c.NativeTunnel, "fresh.example.net").fallback {
			t.Fatal("lookup")
		}
		samples = append(samples, time.Since(at))
	}
	runtime.GC()
	runtime.ReadMemStats(&m1)
	slices.Sort(samples)
	t.Logf("snapshots=%d elapsed=%v p50=%v p95=%v p99=%v heap_before=%d heap_after=%d heap_delta=%d alloc_total=%d", len(samples), time.Since(start), samples[59], samples[113], samples[118], m0.HeapAlloc, m1.HeapAlloc, int64(m1.HeapAlloc)-int64(m0.HeapAlloc), m1.TotalAlloc-m0.TotalAlloc)
}

func TestScaleManyGroups(t *testing.T) {
	c := defaults()
	for _, width := range []int{80, 32, 16} {
		t.Run(fmt.Sprintf("width%d", width), func(t *testing.T) {
			raw := scaleRawWithWidth(8000, 3000, width)
			at := time.Now()
			s, e := parseIPCategorySnapshotFor(raw, c, "telegram")
			if e != nil || !s.active || len(s.routes) != 3000 {
				t.Fatal(e)
			}
			parse := time.Since(at)
			expected := (7998+width-1)/width + 3
			if len(s.groups) != expected {
				t.Fatalf("groups %d != %d", len(s.groups), expected)
			}
			at = time.Now()
			for i := 0; i < 100; i++ {
				d := fmt.Sprintf("fresh%d.example.net", i)
				if !chooseAuto(s.groups, c.AutoGroup, c.NativeTunnel, d).fallback {
					t.Fatal("lookup", i)
				}
			}
			t.Logf("groups=%d domains=8000 routes=3000 parse=%v 100lookups=%v", len(s.groups), parse, time.Since(at))
		})
	}
}

func TestScaleAutoQueueFlood(t *testing.T) {
	q := newAutoProbeQueue(128)
	start := time.Now()
	for i := 0; i < 100000; i++ {
		q.offer(fmt.Sprintf("f%d.example.net", i%10000), nil)
	}
	if len(q.ch) != 128 || len(q.pending) != 128 {
		t.Fatalf("queue exceeded capacity or lost pending entries: %d %d", len(q.ch), len(q.pending))
	}
	elapsed := time.Since(start)
	// Consume one slot and retry an earlier dropped name.
	d := <-q.ch
	if q.dequeued(d).IsZero() {
		t.Fatal("missing timestamp")
	}
	q.offer("f9999.example.net", nil)
	if len(q.pending) != 128 {
		t.Fatal("previously dropped name not retryable")
	}
	seen := map[string]bool{}
	for len(q.ch) > 0 {
		d = <-q.ch
		if seen[d] || q.dequeued(d).IsZero() {
			t.Fatal("duplicate or lost queue entry", d)
		}
		seen[d] = true
	}
	if len(q.pending) != 0 || !seen["f9999.example.net"] {
		t.Fatal("queue stuck")
	}
	t.Logf("offers=100000 unique=10000 bounded=128 retry=true elapsed=%v pending_after=%d", elapsed, len(q.pending))
}
