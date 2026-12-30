package main

import (
	"context"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Simulates CLI failures only, using isolated fixture storage and native text.
// Do not contact a router or change OS routing.
type round2Native struct {
	ipCatFixture
	attempts []string
	fault    int
	mode     string
	cancel   context.CancelFunc
}

func (f *round2Native) native(ctx context.Context, cmd string) (string, error) {
	f.attempts = append(f.attempts, cmd)
	inject := len(f.attempts) == f.fault
	if inject && f.mode == "before" {
		return "", fmt.Errorf("synthetic transport error")
	}
	if inject && f.mode == "truncated" {
		return "object-group fqdn Incomplete\n include lost.example.net\n", nil
	}
	var out string
	var e error
	if strings.HasPrefix(cmd, "object-group fqdn Domain27 include ") {
		d := strings.TrimPrefix(cmd, "object-group fqdn Domain27 include ")
		f.raw = strings.Replace(f.raw, " include telegram.org\n", " include telegram.org\n include "+d+"\n", 1)
		out = "ok"
	} else {
		out, e = f.ipCatFixture.call(ctx, cmd)
	}
	if inject {
		switch f.mode {
		case "after":
			return "", fmt.Errorf("synthetic lost acknowledgement")
		case "cancel":
			f.cancel()
		case "foreign":
			f.raw += "ip route 12.255.255.0 255.255.255.0 ISP auto\n!\n"
		}
	}
	return out, e
}
func round2Attempt(t *testing.T, typ string, stage int, mode string, trace []string) int {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	c := defaults()
	c.Runtime = dir
	c.NDMC = "/no-real-ndmc"
	feed, e := parseIPCategoryFeed(catFeed)
	if e != nil {
		t.Fatal(e)
	}
	manual := ipRouteLine(feed.v4[0], c.NativeTunnel)
	initial := scaleRaw(1000, 150) + manual + "\n!\n"
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	f := &round2Native{ipCatFixture: ipCatFixture{raw: initial}, fault: stage, mode: mode, cancel: cancel}
	allow := func() bool { return ctx.Err() == nil }
	fetch := func(context.Context) (ipCategoryFeed, error) { return feed, nil }
	df := catalogDomainCacheEntry{primary: []string{"t.me", "telegram.me", "tdesktop.com", "telegram.dog"}}
	path := ipCatalogStatePath(dir, "telegram")
	if typ == "ip" {
		_, e = syncIPCategory(ctx, c, path, f.native, fetch, allow, nil)
	} else {
		_, _, e = syncCatalogDomains(ctx, c, f.native, "telegram", df, allow)
	}
	if stage == 0 {
		if e != nil {
			t.Fatal(e)
		}
		trace = append(trace[:0], f.attempts...)
		return len(f.attempts)
	}
	if e == nil {
		t.Fatalf("fault not detected %s %d %s trace=%v", typ, stage, mode, f.attempts)
	}
	if !strings.Contains(f.raw, manual) {
		t.Fatal("manual route lost")
	}
	for i := 0; i < 150; i++ {
		v := fmt.Sprintf("ip route 11.%d.%d.0 255.255.255.0 ISP auto", i/256, i%256)
		if !strings.Contains(f.raw, v) {
			t.Fatal("external route lost", v)
		}
	}
	if mode == "foreign" && !strings.Contains(f.raw, "ip route 12.255.255.0 255.255.255.0 ISP auto") {
		t.Fatal("foreign change lost")
	}
	pending := false
	if typ == "ip" {
		s, er := readCatalogIPState(path, c.NativeTunnel, "telegram")
		if er != nil || len(s.Owned) != 0 {
			t.Fatal("unconfirmed ownership admitted", s, er)
		}
		pending = s.Pending
	} else {
		_, er := readCatalogPending()
		pending = er == nil
		if er != nil && !os.IsNotExist(er) {
			t.Fatal(er)
		}
	}
	if f.raw != initial && !pending {
		t.Fatalf("changed native configuration has no pending guard type=%s stage=%d mode=%s", typ, stage, mode)
	}
	if pending {
		before := f.raw
		n := len(f.attempts)
		if typ == "ip" {
			_, _, e = syncCatalogDomains(context.Background(), c, f.native, "telegram", df, func() bool { return true })
		} else {
			_, e = runSelectiveCatalog(context.Background(), c, nil, &catalogCache{}, func() bool { return true }, true, true, true)
		}
		if e == nil || f.raw != before || len(f.attempts) != n {
			t.Fatal("pending failed to block following mutation", e)
		}
	}
	return 1
}
func TestRound2FaultMatrix(t *testing.T) {
	total := 0
	for _, typ := range []string{"ip", "domain"} {
		// Expected trace from current transaction structure: derive a successful
		// trace separately to avoid guessing which positions are read/write/save.
		c := defaults()
		feed, _ := parseIPCategoryFeed(catFeed)
		dir := t.TempDir()
		t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
		f := &round2Native{ipCatFixture: ipCatFixture{raw: scaleRaw(1000, 150) + ipRouteLine(feed.v4[0], c.NativeTunnel) + "\n!\n"}}
		if typ == "ip" {
			if _, e := syncIPCategory(context.Background(), c, ipCatalogStatePath(dir, "telegram"), f.native, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, nil); e != nil {
				t.Fatal(e)
			}
		} else {
			if _, _, e := syncCatalogDomains(context.Background(), c, f.native, "telegram", catalogDomainCacheEntry{primary: []string{"t.me", "telegram.me", "tdesktop.com", "telegram.dog"}}, func() bool { return true }); e != nil {
				t.Fatal(e)
			}
		}
		for i, cmd := range f.attempts {
			modes := []string{"before", "after"}
			if cmd == "show running-config" {
				modes = append(modes, "truncated")
			} else if cmd != "system configuration save" {
				modes = append(modes, "cancel", "foreign")
			}
			for _, mode := range modes {
				t.Run(fmt.Sprintf("%s/%02d/%s", typ, i+1, mode), func(t *testing.T) { total += round2Attempt(t, typ, i+1, mode, nil) })
			}
		}
	}
	t.Logf("fault scenarios=%d", total)
}
func TestRound2RepeatedCatalogNoVPN(t *testing.T) {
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
	var cache catalogCache
	at := time.Now()
	for i := 0; i < 30; i++ {
		res, e := runSelectiveCatalog(context.Background(), c, nil, &cache, func() bool { return true }, true, true, false)
		if e == nil || res.changed || res.more {
			t.Fatal("VPN-down refresh mutated or false success", res, e)
		}
	}
	log, e := os.ReadFile(calls)
	if e != nil || strings.Count(string(log), "show running-config") != 30 {
		t.Fatal(e, string(log))
	}
	current, e := os.ReadFile(p)
	if e != nil || string(current) != raw {
		t.Fatal("VPN down changed config", e)
	}
	t.Logf("30 VPN-unconfirmed passes: reads=30 writes=0 save=0 elapsed=%v", time.Since(at))
	// Also verify runtime protection of active routes over local overlap.
	s, e := parseIPCategorySnapshotFor(raw, c, "telegram")
	if e != nil {
		t.Fatal(e)
	}
	if !categoryProtected(s, netip.MustParsePrefix("149.154.160.0/20"), c, []netip.Prefix{netip.MustParsePrefix("149.154.160.1/32")}) {
		t.Fatal("local overlap accepted")
	}
}

func TestRound2HealthyNoChangeAllCategories(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	c := defaults()
	c.Runtime = dir
	c.NDMC = filepath.Join(dir, "ndmc")
	raw := scaleRawWithWidth(8000, 3000, 16)
	now := time.Now()
	tg, _ := parseIPCategoryFeed(catFeed)
	cache := catalogCache{ips: map[string]catalogCacheEntry{"telegram": {at: now, feed: tg}}}
	for i, s := range []struct{ name, title, host string }{{"meta", "Meta", "facebook.com"}, {"twitter", "Twitter", "twitter.com"}, {"roblox", "Roblox", "roblox.com"}, {"netflix", "Netflix", "netflix.com"}} {
		if s.name != "meta" {
			id := "Extra_" + s.name
			raw += fmt.Sprintf("object-group fqdn %s\n description %s\n include %s\n!\ndns-proxy\n route object-group %s OpkgTun0 auto\n!\n", id, s.title, s.host, id)
		}
		var f ipCategoryFeed
		for j := 0; j < 3; j++ {
			p := netip.MustParsePrefix(fmt.Sprintf("13.%d.%d.0/24", i+1, j+1))
			f.v4 = append(f.v4, p)
		}
		cache.ips[s.name] = catalogCacheEntry{at: now, feed: f}
	}
	for _, entry := range cache.ips {
		for _, p := range entry.feed.v4 {
			raw += ipRouteLine(p, c.NativeTunnel) + "\n!\n"
		}
	}
	p := filepath.Join(dir, "native")
	if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
		t.Fatal(e)
	}
	calls := filepath.Join(dir, "calls")
	script := fmt.Sprintf("#!/bin/sh\nprintf '%%s\\n' \"$2\" >> %q\n[ \"$2\" = 'show running-config' ] || exit 9\ncat %q\n", calls, p)
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	at := time.Now()
	holds := 0
	for i := 0; i < 10; i++ {
		res, e := runSelectiveCatalog(context.Background(), c, nil, &cache, func() bool { return true }, true, false, true)
		if e != nil && strings.Contains(e.Error(), "локальные IP-адреса не подтверждены") && !res.changed && !res.more {
			// The sandbox denies kernel interface enumeration. Verify the
			// real production entry point holds; never bypass it in code.
			holds++
			continue
		}
		if e != nil || res.changed || res.more || len(res.lines) != 5 {
			t.Fatalf("healthy noop: %+v %v", res, e)
		}
		for _, l := range res.lines {
			if !strings.Contains(l, "active=true") {
				t.Fatal("not active", l)
			}
		}
	}
	trace, e := os.ReadFile(calls)
	expectedReads := 60 - 5*holds
	if e != nil || strings.Count(string(trace), "show running-config") != expectedReads {
		t.Fatal("unexpected production native read count", e, string(trace))
	}
	current, e := os.ReadFile(p)
	if e != nil || string(current) != raw {
		t.Fatal("noop changed config", e)
	}
	t.Logf("production cycles=%d kernel-interface HOLD=%d reads=%d writes=0 save=0 elapsed=%v", 10, holds, expectedReads, time.Since(at))
	// Independently exercise the actual transaction engine with explicit
	// synthetic on-router LAN geometry, not an artificial production waiver.
	f := &ipCatFixture{raw: raw}
	local := []netip.Prefix{netip.MustParsePrefix("192.168.1.0/24")}
	at = time.Now()
	for i := 0; i < 10; i++ {
		for _, spec := range ipCatalogSpecs {
			feed := cache.ips[spec.name].feed
			r, e := syncIPCategoryFor(context.Background(), c, ipCatalogStatePath(dir, spec.name), f.call, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, local, spec.name, nil)
			if e != nil || !r.active || r.added != 0 || r.removed != 0 || r.external != len(feed.v4) || r.owned != 0 {
				t.Fatal("model noop", spec.name, r, e)
			}
		}
	}
	if len(f.commands) != 50 || f.count("show running-config") != 50 || f.raw != raw {
		t.Fatal("model made unexpected native changes")
	}
	t.Logf("10 full five-category healthy engine cycles: reads=50 writes=0 save=0 elapsed=%v", time.Since(at))
}
