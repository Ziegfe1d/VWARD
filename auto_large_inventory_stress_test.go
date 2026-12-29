package main

import (
	"context"
	"fmt"
	"math/rand"
	"slices"
	"testing"
	"time"
)

// Model 29 mixed service/user groups plus a nearly full Auto group. Seeded
// sequential operations mimic the one auto worker, and verify exact saved
// destination, untouched preexisting memberships and 300-entry limits.
func TestAutoLargeInventorySeededStress(t *testing.T) {
	const seeds = 5
	const steps = 100
	started := time.Now()
	totalSuccess, totalHold, totalSaves := 0, 0, 0
	for seed := 0; seed < seeds; seed++ {
		rng := rand.New(rand.NewSource(int64(seed + 101)))
		f := autoFixture()
		prior := map[string]struct {
			includes, excludes []string
			route              string
		}{}
		for n := 0; n < 29; n++ {
			id := fmt.Sprintf("external-%d", n)
			route := "OpkgTun0 auto"
			target := "OpkgTun0"
			if n%2 == 0 {
				route = "ISP auto"
				target = "ISP"
			}
			g := &fqdnList{ID: id, Description: id, Target: target, RouteArgs: route}
			for i := 0; i < 269; i++ {
				g.Includes = append(g.Includes, fmt.Sprintf("d%d.g%d.stress.test", i, n))
			}
			g.Excludes = []string{fmt.Sprintf("locked.g%d.stress.test", n)}
			f.groups[id] = g
			prior[id] = struct {
				includes, excludes []string
				route              string
			}{slices.Clone(g.Includes), slices.Clone(g.Excludes), route}
		}
		g := f.groups["Auto_Domains"]
		for i := 0; i < 269; i++ {
			g.Includes = append(g.Includes, fmt.Sprintf("pre%d.auto.stress.test", i))
		}
		f.groups["domain-list7"].Includes = []string{"already.youtube.com"}
		f.groups["domain-list19"].Excludes = []string{"excluded.instagram.com"}
		f.groups["domain-list22"].RouteArgs = "ISP auto"
		f.groups["domain-list22"].Target = "ISP"
		now := time.Now()
		book := newAutoSeenBook("", now)
		for i := 0; i < steps; i++ {
			kind := rng.Intn(10)
			d := fmt.Sprintf("fresh-%d-%d.external.test", seed, i)
			expect := ""
			switch kind {
			case 0:
				d = fmt.Sprintf("new-%d-%d.youtube.com", seed, i)
				expect = "domain-list7"
			case 1:
				d = fmt.Sprintf("new-%d-%d.instagram.com", seed, i)
				expect = "domain-list19"
			case 2:
				d = fmt.Sprintf("d%d.g%d.stress.test", rng.Intn(269), rng.Intn(29))
			case 3:
				d = fmt.Sprintf("sub.locked.g%d.stress.test", rng.Intn(29))
			case 4:
				d = "api.brawlstars.com"
			case 5:
				d = "new.example.ru"
			case 6:
				d = "excluded.instagram.com"
			case 7:
				d = "already.youtube.com"
			default:
				expect = "Auto"
			}
			f.commands = nil
			out, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", d, book, now, func() bool { return true })
			saves := lateConflictCountCommand(f.commands, "system configuration save")
			totalSaves += saves
			if e != nil {
				t.Fatalf("unexpected error seed=%d step=%d kind=%d d=%s e=%v", seed, i, kind, d, e)
			}
			if expect == "" {
				if out != "" || saves != 0 {
					t.Fatalf("protected domain changed d=%s out=%s commands=%v", d, out, f.commands)
				}
				totalHold++
			} else {
				if !(out == expect || expect == "Auto" && autoNumber(out, "Auto_Domains") > 0) || saves != 1 || !hasEntry(f, out, d) {
					t.Fatalf("wrong apply seed=%d step=%d d=%s dest=%s want=%s commands=%v", seed, i, d, out, expect, f.commands)
				}
				totalSuccess++
			}
			for id, group := range f.groups {
				if len(group.Includes)+len(group.Excludes) > 300 {
					t.Fatalf("overflow %s", id)
				}
			}
		}
		for id, p := range prior {
			group := f.groups[id]
			if !slices.Equal(group.Includes, p.includes) || !slices.Equal(group.Excludes, p.excludes) || group.RouteArgs != p.route {
				t.Fatalf("external policy touched %s", id)
			}
		}
		for i := 0; i < 269; i++ {
			if !hasEntry(f, "Auto_Domains", fmt.Sprintf("pre%d.auto.stress.test", i)) {
				t.Fatal("manual legacy entry lost")
			}
		}
	}
	t.Logf("seeds=%d operations=%d accepted=%d protected_noop=%d saves=%d elapsed=%v", seeds, seeds*steps, totalSuccess, totalHold, totalSaves, time.Since(started))
}

func TestAutoAll32GroupsAtSoftLimitWithoutOwnership(t *testing.T) {
	f := autoFixture()
	now := time.Now()
	book := newAutoSeenBook("", now)
	for n := 1; n <= autoMaxGroups; n++ {
		id := autoID("Auto_Domains", n)
		g := &fqdnList{ID: id, Target: "OpkgTun0", RouteArgs: "OpkgTun0 auto"}
		for i := 0; i < 269; i++ {
			g.Includes = append(g.Includes, fmt.Sprintf("d%d.g%d.full.test", i, n))
		}
		g.Excludes = []string{fmt.Sprintf("locked.g%d.full.test", n)}
		f.groups[id] = g
	}
	out, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "new.overflow.test", book, now, func() bool { return true })
	if e == nil || out != "" || len(f.commands) != 1 {
		t.Fatalf("max group overflow attempted unsafe changes: %q %v %v", out, e, f.commands)
	}
	t.Logf("32 x 270 = %d checked; one read, zero writes: %v", 32*270, e)
}
