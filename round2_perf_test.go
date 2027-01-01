package main

import (
	"fmt"
	"math/rand"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"vward/internal/servicecatalog"
)

func round2LegacyPlan(m map[string]*fqdnList, g *fqdnList, c configuration, primary, confirmed []string) []string {
	if g == nil || catalogTarget(m, c, listService(g)) != g {
		return nil
	}
	room := nativeListLimit - len(g.Includes) - len(g.Excludes)
	if room <= 0 {
		return nil
	}
	svc := listService(g)
	var out []string
	for _, d := range primary {
		if !catalogDomainSafe(d) || (!slices.Contains(confirmed, d) && servicecatalog.Host(d) != svc) {
			continue
		}
		if v := servicecatalog.Host(d); v != "" && v != svc {
			continue
		}
		conflict := false
		for _, other := range m {
			for _, entries := range [][]string{other.Includes, other.Excludes} {
				for _, v := range entries {
					if covers(d, v) || covers(v, d) {
						conflict = true
						break
					}
				}
			}
			if conflict {
				break
			}
		}
		for _, v := range out {
			if covers(d, v) || covers(v, d) {
				conflict = true
				break
			}
		}
		if !conflict {
			out = append(out, d)
			if len(out) >= room {
				break
			}
		}
	}
	return out
}

func round2PlannerFixture(t testing.TB, n int) (map[string]*fqdnList, *fqdnList, configuration, []string) {
	t.Helper()
	c := defaults()
	s, e := parseIPCategorySnapshotFor(scaleRaw(8000, 3000), c, "telegram")
	if e != nil {
		t.Fatal(e)
	}
	g := s.groups["Domain27"]
	p := make([]string, n)
	for i := range p {
		p[i] = fmt.Sprintf("candidate-%d.example.net", i)
	}
	return s.groups, g, c, p
}
func TestRound2PlanParity(t *testing.T) {
	c := defaults()
	rng := rand.New(rand.NewSource(444))
	nodes := []string{"telegram.org", "t.me", "new.example.net", "a.new.example.net", "example.net", "net", "other.example.org", "api.t.me", "telegram.me", "x.org", "x.com", "facebook.com", "aaa.aaa.test", "aaa.test", "cloudflare.net", "1.2.3.4", "192.0.2.0/24", "2001:db8::1", "wrong.ru", "example.local", "a..net", "a.example.net.", "api.telegram.org"}
	for i := 0; i < 1000; i++ {
		m := map[string]*fqdnList{}
		g := &fqdnList{ID: "Domain27", Description: "Telegram", Target: c.NativeTunnel, RouteArgs: c.NativeTunnel + " auto", Includes: []string{"telegram.org"}}
		m[g.ID] = g
		// Vary capacity, existing parent/child, user exclusions and exact membership.
		for j := 0; j < rng.Intn(3)+1; j++ {
			k := fmt.Sprintf("User%d", j)
			v := &fqdnList{ID: k, Target: "ISP", RouteArgs: "ISP auto"}
			for n := 0; n < rng.Intn(12); n++ {
				d := nodes[rng.Intn(len(nodes))]
				if rng.Intn(2) == 0 {
					v.Includes = append(v.Includes, d)
				} else {
					v.Excludes = append(v.Excludes, d)
				}
			}
			m[k] = v
		}
		// Exercise the indexed branch with realistic large external inventories.
		if i%2 == 0 {
			for z := 0; z < 3; z++ {
				key := fmt.Sprintf("Large%d", z)
				x := &fqdnList{ID: key, Target: "ISP", RouteArgs: "ISP auto"}
				for k := 0; k < 200; k++ {
					x.Includes = append(x.Includes, fmt.Sprintf("d%d.z%d.example.invalid", k, z))
				}
				x.Excludes = []string{"candidate-0-0.example.net", "locked.example.net"}
				m[key] = x
			}
		}
		if i%7 == 0 {
			for x := 0; x < 295; x++ {
				g.Includes = append(g.Includes, fmt.Sprintf("occupied%d.example.invalid", x))
			}
		}
		if i%11 == 0 {
			g.RouteControls = true
		}
		var p, confirmed []string
		for j := 0; j < rng.Intn(40)+20; j++ {
			d := nodes[rng.Intn(len(nodes))]
			p = append(p, d)
			if rng.Intn(2) == 0 {
				confirmed = append(confirmed, d)
			}
		}
		// Distinct safe candidates keep crowded plans and ordering realistic.
		for j := 0; j < 20; j++ {
			d := fmt.Sprintf("candidate-%d-%d.example.net", i, j)
			p = append(p, d)
			confirmed = append(confirmed, d)
		}
		want, got := round2LegacyPlan(m, g, c, p, confirmed), planCatalogDomains(m, g, c, p, confirmed)
		if !slices.Equal(want, got) {
			t.Fatalf("seed step=%d got=%v want=%v", i, got, want)
		}
	}
	t.Log("1000 deterministic mixed plan cases")
}
func TestRound2PlannerSpeed(t *testing.T) {
	m, g, c, p := round2PlannerFixture(t, 300)
	timed := func(f func(map[string]*fqdnList, *fqdnList, configuration, []string, []string) []string) time.Duration {
		var times []time.Duration
		for i := 0; i < 3; i++ {
			st := time.Now()
			res := f(m, g, c, p, p)
			if len(res) != 299 {
				t.Fatalf("plan size=%d", len(res))
			}
			times = append(times, time.Since(st))
		}
		slices.Sort(times)
		return times[1]
	}
	before, after := timed(round2LegacyPlan), timed(planCatalogDomains)
	t.Logf("before=%v after=%v", before, after)
	if after*2 > before {
		t.Fatal("large catalog plan not at least 2x faster")
	}
}
func BenchmarkRound2Planner(b *testing.B) {
	for _, n := range []int{1, 8, 100, 300, 600} {
		b.Run(fmt.Sprint(n), func(b *testing.B) {
			m, g, c, p := round2PlannerFixture(b, n)
			for _, f := range []struct {
				name string
				fn   func(map[string]*fqdnList, *fqdnList, configuration, []string, []string) []string
			}{{"before", round2LegacyPlan}, {"after", planCatalogDomains}} {
				b.Run(f.name, func(b *testing.B) {
					b.ReportAllocs()
					for i := 0; i < b.N; i++ {
						if len(f.fn(m, g, c, p, p)) != min(n, 299) {
							b.Fatal("plan")
						}
					}
				})
			}
		})
	}
}
func TestRound2IPStatusAllocation(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	c := defaults()
	c.Runtime = dir
	c.NDMC = filepath.Join(dir, "ndmc")
	raw := scaleRawWithWidth(8000, 3000, 16)
	p := filepath.Join(dir, "native")
	if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	calls := filepath.Join(dir, "calls")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$2\" >> %q\n[ \"$2\" = 'show running-config' ] || exit 9\ncat %q\n", calls, p)
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	runtime.GC()
	var a, b runtime.MemStats
	runtime.ReadMemStats(&a)
	for i := 0; i < 3; i++ {
		if e := ipCategoryCLI(c, []string{"status"}); e != nil {
			t.Fatal(e)
		}
	}
	runtime.ReadMemStats(&b)
	alloc := (b.TotalAlloc - a.TotalAlloc) / 3
	count, e := os.ReadFile(calls)
	if e != nil || strings.Count(string(count), "show running-config") != 3 {
		t.Fatal("native reads", e, string(count))
	}
	t.Logf("per status allocated=%d reads=1", alloc)
	if alloc > 18*1024*1024 {
		t.Fatal("repeated full snapshot parsing exceeds allocation budget")
	}
}
