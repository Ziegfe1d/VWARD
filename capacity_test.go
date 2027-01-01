package main

import (
	"context"
	"fmt"
	"net/netip"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"vward/internal/nativecapacity"
)

// Synthetic external configuration, no live router commands. The number of
// lines is deliberately huge, with a complete CLI framing marker.
func capacityPadding() string {
	var b strings.Builder
	for i := 0; b.Len() < 520*1024; i++ {
		fmt.Fprintf(&b, "ip route 11.%d.%d.0 255.255.255.0 ISP auto\n!\n", i/256, i%256)
	}
	return b.String()
}
func TestCapacityAutoHolds(t *testing.T) {
	f := autoFixture()
	f.extra = capacityPadding()
	_, e := applyAutoDomain(context.Background(), f.command, "Auto_Domains", "OpkgTun0", "capacity.example.net", nil, time.Now(), func() bool { return true })
	if e == nil || len(f.commands) != 1 {
		t.Fatalf("growth passed: %v, commands=%v", e, f.commands)
	}
}
func TestCapacityManualHoldsAndDeletionAllowed(t *testing.T) {
	for _, args := range [][]string{{"add", "domain-list7", "capacity.example.net"}, {"create", "new", "New", "vpn"}, {"edit", "domain-list7", "old.example.net", "capacity.example.net"}, {"exclude", "domain-list7", "capacity.example.net"}, {"rename", "domain-list7", "Much longer description"}, {"route", "Unrouted", "vpn"}, {"move", "domain-list7", "System", "old.example.net"}} {
		t.Run(args[0], func(t *testing.T) {
			f := fixture()
			f.extra = capacityPadding()
			f.groups["Unrouted"] = &fqdnList{ID: "Unrouted"}
			_, e := manageLists(context.Background(), f.command, "OpkgTun0", args)
			if e == nil || len(f.commands) != 1 {
				t.Fatalf("growth passed: %v commands=%v", e, f.commands)
			}
		})
	}
	for _, args := range [][]string{{"remove", "domain-list7", "old.example.net"}, {"list"}, {"clear", "domain-list7"}, {"delete", "domain-list7"}, {"unexclude", "domain-list7", "private.example.com"}, {"route", "domain-list7", "none"}, {"rename", "domain-list7", "Short"}} {
		t.Run(args[0], func(t *testing.T) {
			f := fixture()
			f.extra = capacityPadding()
			_, e := manageLists(context.Background(), f.command, "OpkgTun0", args)
			if e != nil {
				t.Fatal(e)
			}
		})
	}
}
func TestCapacityCatalogHoldsBeforePending(t *testing.T) {
	d := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(d, "config.json"))
	c := defaults()
	c.Runtime = d
	f := &round2Native{ipCatFixture: ipCatFixture{raw: catBase + capacityPadding()}}
	feed := catalogDomainCacheEntry{primary: []string{"t.me"}, confirmed: []string{"t.me"}}
	_, _, e := syncCatalogDomains(context.Background(), c, f.native, "telegram", feed, func() bool { return true })
	if e == nil || len(f.attempts) != 1 || catalogPendingGuard() != nil {
		t.Fatalf("growth passed: %v commands=%v pending=%v", e, f.attempts, catalogPendingGuard())
	}
}
func TestCapacityIPHoldsBeforePending(t *testing.T) {
	d := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(d, "config.json"))
	c := defaults()
	c.Runtime = d
	f := &ipCatFixture{raw: catBase + capacityPadding()}
	path := ipCatalogStatePath(d, "telegram")
	feed, e := parseIPCategoryFeed(catFeed)
	if e != nil {
		t.Fatal(e)
	}
	_, e = syncIPCategory(context.Background(), c, path, f.call, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, []netip.Prefix(nil))
	s, se := readIPCategoryState(path, c.NativeTunnel)
	if e == nil || f.count("ip route ") != 0 || f.count("system configuration save") != 0 || se != nil || s.Pending {
		t.Fatalf("growth passed: %v commands=%v pending=%v readErr=%v", e, f.commands, s.Pending, se)
	}
}

func TestCapacityBoundary(t *testing.T) {
	for _, tc := range []struct {
		n       int
		blocked bool
	}{{nativecapacity.SoftBudget - nativecapacity.Reserve - 1, false}, {nativecapacity.SoftBudget - nativecapacity.Reserve, false}, {nativecapacity.SoftBudget - nativecapacity.Reserve + 1, true}, {nativecapacity.SoftBudget, true}} {
		if got := nativecapacity.GrowthAllowed(tc.n) != nil; got != tc.blocked {
			t.Fatalf("bytes=%d blocked=%t want=%t", tc.n, got, tc.blocked)
		}
	}
}

func TestCapacityIPDeletionPreservesExternal(t *testing.T) {
	d := t.TempDir()
	c := defaults()
	c.Runtime = d
	p := netip.MustParsePrefix("91.108.56.0/22")
	external := capacityPadding()
	before := strings.Replace(catBase, "Domain27 OpkgTun0", "Domain27 ISP", 1) + external
	f := &ipCatFixture{raw: before + ipRouteLine(p, c.NativeTunnel) + "\n!\n"}
	path := ipCatalogStatePath(d, "telegram")
	if e := writeIPCategoryState(path, ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel, Owned: []string{p.String()}}); e != nil {
		t.Fatal(e)
	}
	r, e := syncIPCategory(context.Background(), c, path, f.call, nil, func() bool { return true }, nil)
	if e != nil || r.removed != 1 || f.raw != before || f.count("system configuration save") != 1 {
		t.Fatalf("cleanup blocked or config changed: %+v %v", r, e)
	}
}

func TestCapacityManualSaveFailureNotSuccess(t *testing.T) {
	f := fixture()
	f.extra = capacityPadding()
	f.fail = "system configuration save"
	_, e := manageLists(context.Background(), f.command, "OpkgTun0", []string{"remove", "domain-list7", "old.example.net"})
	if e == nil || !strings.Contains(e.Error(), "сохранение не подтверждено") || !strings.Contains(f.extra, "11.0.0.0") {
		t.Fatalf("failure not reported: %v", e)
	}
}
