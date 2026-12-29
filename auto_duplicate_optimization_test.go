package main

import (
	"fmt"
	"math/rand"
	"slices"
	"strings"
	"testing"
)

func usableAutoOriginal(g *fqdnList, base, tun string) bool {
	if g == nil || !safeGroup(g.ID) || autoNumber(g.ID, base) == 0 || autoGuarded(g) || !strings.EqualFold(g.Target, tun) || !strings.EqualFold(g.RouteArgs, tun+" auto") {
		return false
	}
	if len(g.Includes)+len(g.Excludes) > nativeListLimit {
		return false
	}
	seen := map[string]bool{}
	for _, d := range append(append([]string{}, g.Includes...), g.Excludes...) {
		if seen[d] {
			return false
		}
		seen[d] = true
	}
	return true
}

func TestUsableAutoDuplicateOptimizationParity(t *testing.T) {
	rng := rand.New(rand.NewSource(20261229))
	total := 0
	for n := 0; n <= nativeListLimit+1; n++ {
		for scenario := 0; scenario < 10; scenario++ {
			g := &fqdnList{ID: "Auto_Domains", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
			for i := 0; i < n; i++ {
				d := fmt.Sprintf("d%d.example.net", i)
				if i%3 == 0 {
					g.Excludes = append(g.Excludes, d)
				} else {
					g.Includes = append(g.Includes, d)
				}
			}
			switch scenario {
			case 1:
				if len(g.Includes) > 0 {
					g.Excludes = append(g.Excludes, g.Includes[0])
				}
			case 2:
				if len(g.Excludes) > 0 {
					g.Includes = append(g.Includes, g.Excludes[0])
				}
			case 3:
				if len(g.Includes) > 1 {
					g.Includes[0] = g.Includes[len(g.Includes)-1]
				}
			case 4:
				if len(g.Excludes) > 1 {
					g.Excludes[0] = g.Excludes[len(g.Excludes)-1]
				}
			case 5:
				g.References = true
			case 6:
				g.RouteControls = true
			case 7:
				g.RouteArgs = "ISP auto"
				g.Target = "ISP"
			case 8:
				g.ID = "Auto_Domains_33"
			case 9:
				g.ID = "auto_domains_32"
			}
			rng.Shuffle(len(g.Includes), func(i, j int) { g.Includes[i], g.Includes[j] = g.Includes[j], g.Includes[i] })
			rng.Shuffle(len(g.Excludes), func(i, j int) { g.Excludes[i], g.Excludes[j] = g.Excludes[j], g.Excludes[i] })
			inc, exc := slices.Clone(g.Includes), slices.Clone(g.Excludes)
			a, b := usableAutoOriginal(g, "Auto_Domains", "OpkgTun0"), usableAuto(g, "Auto_Domains", "OpkgTun0")
			if a != b || !slices.Equal(inc, g.Includes) || !slices.Equal(exc, g.Excludes) {
				t.Fatalf("parity/nonmutation failed n=%d scenario=%d original=%v new=%v", n, scenario, a, b)
			}
			total++
		}
	}
	t.Logf("duplicate/route/limit/order parity %d cases plus nil", total)
	if usableAuto(nil, "Auto_Domains", "OpkgTun0") != usableAutoOriginal(nil, "Auto_Domains", "OpkgTun0") {
		t.Fatal("nil changed")
	}
}

func BenchmarkUsableAutoDuplicateCheck(b *testing.B) {
	for _, n := range []int{8, 29, 270, 300} {
		g := &fqdnList{ID: "Auto_Domains", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
		for i := 0; i < n; i++ {
			d := fmt.Sprintf("d%d.example.net", i)
			if i%3 == 0 {
				g.Excludes = append(g.Excludes, d)
			} else {
				g.Includes = append(g.Includes, d)
			}
		}
		rng := rand.New(rand.NewSource(42))
		rng.Shuffle(len(g.Includes), func(i, j int) { g.Includes[i], g.Includes[j] = g.Includes[j], g.Includes[i] })
		rng.Shuffle(len(g.Excludes), func(i, j int) { g.Excludes[i], g.Excludes[j] = g.Excludes[j], g.Excludes[i] })
		for _, c := range []struct {
			name string
			fn   func(*fqdnList, string, string) bool
		}{{"before", usableAutoOriginal}, {"candidate", usableAuto}} {
			b.Run(fmt.Sprintf("n%d/%s", n, c.name), func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if !c.fn(g, "Auto_Domains", "OpkgTun0") {
						b.Fatal("valid group rejected")
					}
				}
			})
		}
	}
}

func TestUsableAutoDuplicateOptimizationAllocations(t *testing.T) {
	for _, n := range []int{8, 29, 270, 300} {
		g := &fqdnList{ID: "Auto_Domains", Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
		for i := 0; i < n; i++ {
			d := fmt.Sprintf("d%d.example.net", i)
			if i%3 == 0 {
				g.Excludes = append(g.Excludes, d)
			} else {
				g.Includes = append(g.Includes, d)
			}
		}
		old := testing.AllocsPerRun(100, func() {
			if !usableAutoOriginal(g, "Auto_Domains", "OpkgTun0") {
				panic("fixture invalid")
			}
		})
		got := testing.AllocsPerRun(100, func() {
			if !usableAuto(g, "Auto_Domains", "OpkgTun0") {
				panic("fixture invalid")
			}
		})
		t.Logf("n=%d baseline=%g candidate=%g allocs", n, old, got)
		if got != 0 {
			t.Errorf("n=%d allocs=%g expected zero", n, got)
		}
	}
}
