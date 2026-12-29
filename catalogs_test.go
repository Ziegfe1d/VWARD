package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestCatalogSelectionAndBounds(t *testing.T) {
	c := defaults()
	raw := strings.ReplaceAll(catBase, "Telegram", "Roblox")
	raw = strings.ReplaceAll(raw, "telegram.org", "roblox.com")
	s, e := parseIPCategorySnapshotFor(raw, c, "roblox")
	if e != nil || !s.active {
		t.Fatalf("roblox not active: %+v %v", s, e)
	}
	s, e = parseIPCategorySnapshotFor(strings.Replace(raw, "Domain27 OpkgTun0", "Domain27 ISP", 1), c, "roblox")
	if e != nil || s.active {
		t.Fatalf("ISP active: %+v %v", s, e)
	}
	s, e = parseIPCategorySnapshotFor(strings.Replace(raw, "roblox.com", "wrong.invalid", 1), c, "roblox")
	if e != nil || s.active {
		t.Fatalf("label-only active: %+v %v", s, e)
	}
	f, e := parseCatalogIP("128.116.0.0/17\n209.206.40.0/21\n", "roblox")
	if e != nil || len(f.v4) != 2 {
		t.Fatalf("Roblox feed %+v %v", f, e)
	}
	for _, x := range []string{"0.0.0.0/0\n", "172.64.0.0/13\n", "10.0.0.0/16\n", "128.116.1.0/17\n", "128.116.0.0/17\n128.116.0.0/18\n"} {
		if _, e := parseCatalogIP(x, "roblox"); e == nil {
			t.Fatalf("accepted %q", x)
		}
	}
}
func TestCatalogIPIndependentLifecycle(t *testing.T) {
	c := defaults()
	raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Roblox"), "telegram.org", "roblox.com")
	f := &ipCatFixture{raw: raw}
	feed, _ := parseCatalogIP("128.116.0.0/17\n209.206.40.0/21\n", "roblox")
	own := filepath.Join(t.TempDir(), "state")
	external := ipRouteLine(feed.v4[0], c.NativeTunnel)
	f.raw += external + "\n!\n"
	r, e := syncIPCategoryFor(context.Background(), c, own, f.call, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, nil, "roblox", nil)
	if e != nil || r.added != 1 || r.external != 1 {
		t.Fatalf("add %+v %v", r, e)
	}
	f.raw = strings.Replace(f.raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
	r, e = syncIPCategoryFor(context.Background(), c, own, f.call, nil, func() bool { return true }, nil, "roblox", nil)
	if e != nil || r.removed != 1 || !strings.Contains(f.raw, external) {
		t.Fatalf("remove %+v %v", r, e)
	}
}
func TestCatalogIPCrossOwnership(t *testing.T) {
	c := defaults()
	raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Roblox"), "telegram.org", "roblox.com")
	f := &ipCatFixture{raw: raw}
	feed, _ := parseCatalogIP("128.116.0.0/17\n209.206.40.0/21\n", "roblox")
	r, e := syncIPCategoryFor(context.Background(), c, filepath.Join(t.TempDir(), "state"), f.call, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, nil, "roblox", []netip.Prefix{feed.v4[0]})
	if e == nil || r.added != 0 || f.count("ip route ") != 0 {
		t.Fatalf("cross ownership %+v %v", r, e)
	}
}
func TestCatalogDomainInputAndPlan(t *testing.T) {
	d, e := parseCatalogDomains("# comment\nroblox.com\nnew-roblox.example\nfull:tenant.shared.example\ninclude:other\nregexp:.*\nco.uk\ncloudfront.net\nwrong.ru\n", "itdog")
	if e != nil || strings.Join(d, " ") != "new-roblox.example roblox.com" {
		t.Fatalf("domain feed %v %v", d, e)
	}
	c := defaults()
	raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Roblox"), "telegram.org", "roblox.com")
	s, e := parseIPCategorySnapshotFor(raw, c, "roblox")
	if e != nil {
		t.Fatal(e)
	}
	g := s.groups["Domain27"]
	s.groups["Foreign"] = &fqdnList{ID: "Foreign", Includes: []string{"rbxcdn.com"}, Excludes: []string{"excluded.example"}, Target: "ISP"}
	got := planCatalogDomains(s.groups, g, c, []string{"roblox.com", "api.roblox.com", "rbxcdn.com", "excluded.example", "new-roblox.example", "blocked.ru"}, []string{"new-roblox.example"})
	if strings.Join(got, " ") != "new-roblox.example" {
		t.Fatalf("plan %v", got)
	}
	g.Includes = make([]string, 300)
	g.Includes[0] = "roblox.com"
	if got := planCatalogDomains(s.groups, g, c, []string{"new-roblox.example"}, []string{"new-roblox.example"}); len(got) != 0 {
		t.Fatal(got)
	}
}

func TestCatalogDomainNativeUpdate(t *testing.T) {
	t.Setenv("VWARD_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	c := defaults()
	raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Roblox"), "telegram.org", "roblox.com")
	f := &ipCatFixture{raw: raw}
	call := func(ctx context.Context, cmd string) (string, error) {
		if strings.HasPrefix(cmd, "object-group fqdn Domain27 include ") {
			f.commands = append(f.commands, cmd)
			d := strings.TrimPrefix(cmd, "object-group fqdn Domain27 include ")
			f.raw = strings.Replace(f.raw, " include roblox.com\n", " include roblox.com\n include "+d+"\n", 1)
			return "ok", nil
		}
		return f.call(ctx, cmd)
	}
	x := catalogDomainCacheEntry{primary: []string{"rbxcdn.com", "new-roblox.example", "api.roblox.com"}, confirmed: []string{"new-roblox.example"}}
	n, more, e := syncCatalogDomains(context.Background(), c, call, "roblox", x, func() bool { return true })
	if e != nil || n != 2 || more || f.count("system configuration save") != 1 {
		t.Fatalf("update %d %v %v %v", n, more, e, f.commands)
	}
	n, more, e = syncCatalogDomains(context.Background(), c, call, "roblox", x, func() bool { return true })
	if e != nil || n != 0 || more || f.count("system configuration save") != 1 {
		t.Fatalf("repeat %d %v %v %v", n, more, e, f.commands)
	}
}
func TestCatalogSharedRangesReject(t *testing.T) {
	guards, e := parseCatalogGuard("162.158.0.0/15\n172.64.0.0/13\n104.16.0.0/12\n2606:4700::/32\n")
	if e != nil || len(guards) != 3 {
		t.Fatalf("guard %v %v", guards, e)
	}
	good := ipCategoryFeed{v4: []netip.Prefix{netip.MustParsePrefix("128.116.0.0/17")}}
	if e := checkCatalogShared(good, guards); e != nil {
		t.Fatal(e)
	}
	bad := ipCategoryFeed{v4: []netip.Prefix{netip.MustParsePrefix("104.16.8.0/24")}}
	if e := checkCatalogShared(bad, guards); e == nil {
		t.Fatal("shared CDN routed")
	}
	if _, e := parseCatalogGuard("bad response"); e == nil {
		t.Fatal("malformed guard")
	}
}

type catalogTransport func(*http.Request) (*http.Response, error)

func (f catalogTransport) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestCatalogDailyCacheAndFailure(t *testing.T) {
	var count int
	fail := false
	cl := &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		count++
		if fail {
			return nil, fmt.Errorf("offline")
		}
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(catFeed)), Request: r}, nil
	})}
	c := catalogCache{}
	f, e := c.ip(context.Background(), cl, ipCatalogSpecs[0])
	if e != nil || len(f.v4) != 9 || count != 1 {
		t.Fatalf("first %v %d", e, count)
	}
	fail = true
	f, e = c.ip(context.Background(), cl, ipCatalogSpecs[0])
	if e != nil || count != 1 {
		t.Fatalf("should cache %v %d", e, count)
	}
	entry := c.ips["telegram"]
	entry.at = time.Now().Add(-25 * time.Hour)
	c.ips["telegram"] = entry
	if _, e = c.ip(context.Background(), cl, ipCatalogSpecs[0]); e == nil || count != 2 {
		t.Fatalf("expired source failure %v %d", e, count)
	}
}
func TestCatalogBatchStress(t *testing.T) {
	c := defaults()
	for seed := 0; seed < 12; seed++ {
		raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Meta"), "telegram.org", "facebook.com")
		f := &ipCatFixture{raw: raw}
		path := filepath.Join(t.TempDir(), "state")
		feed := ipCategoryFeed{}
		count := 30 + seed
		for i := 0; i < count; i++ {
			p := netip.MustParsePrefix(fmt.Sprintf("45.64.%d.0/24", i))
			feed.v4 = append(feed.v4, p)
		}
		manual := map[string]bool{}
		for i, p := range feed.v4 {
			if (i+seed)%7 == 0 {
				line := ipRouteLine(p, c.NativeTunnel)
				manual[line] = true
				f.raw += line + "\n!\n"
			}
		}
		fetch := func(context.Context) (ipCategoryFeed, error) { return feed, nil }
		permit := func() bool { return true }
		for i := 0; i < 8; i++ {
			r, e := syncIPCategoryFor(context.Background(), c, path, f.call, fetch, permit, nil, "meta", nil)
			if e != nil || r.added > 10 || r.removed != 0 {
				t.Fatalf("seed=%d add=%+v %v", seed, r, e)
			}
			if !r.more {
				break
			}
		}
		s, e := readCatalogIPState(path, c.NativeTunnel, "meta")
		if e != nil || len(s.Owned) != count-len(manual) {
			t.Fatalf("seed=%d state=%+v %v", seed, s, e)
		}
		f.raw = strings.Replace(f.raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
		for i := 0; i < 8; i++ {
			r, e := syncIPCategoryFor(context.Background(), c, path, f.call, nil, permit, nil, "meta", nil)
			if e != nil || r.removed > 10 || r.added != 0 {
				t.Fatalf("seed=%d remove=%+v %v", seed, r, e)
			}
			if !r.more {
				break
			}
		}
		s, e = readCatalogIPState(path, c.NativeTunnel, "meta")
		if e != nil || len(s.Owned) != 0 {
			t.Fatalf("remaining %v %v", s, e)
		}
		for line := range manual {
			if !strings.Contains(f.raw, line) {
				t.Fatal("manual route removed")
			}
		}
	}
}

func TestCatalogBackgroundDoesNotBlockAutoQueue(t *testing.T) {
	dir := t.TempDir()
	c := defaults()
	c.Runtime = filepath.Join(dir, "runtime")
	c.DomainSeconds = 1
	c.NDMC = filepath.Join(dir, "ndmc")
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	script := "#!/bin/sh\n[ \"$2\" = \"show running-config\" ] || exit 9\ncat <<'EOF'\n" + catBase + "EOF\n"
	if e := os.WriteFile(c.NDMC, []byte(script), 0700); e != nil {
		t.Fatal(e)
	}
	started := make(chan struct{}, 1)
	ended := make(chan struct{}, 1)
	var count atomic.Int32
	client := &http.Client{Transport: catalogTransport(func(r *http.Request) (*http.Response, error) {
		count.Add(1)
		started <- struct{}{}
		<-r.Context().Done()
		ended <- struct{}{}
		return nil, r.Context().Err()
	})}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	q := make(chan string, 4)
	dequeued := make(chan string, 4)
	finished := make(chan struct{})
	refresh := &atomic.Bool{}
	go func() {
		defer close(finished)
		autoDomainLoop(ctx, c, newAutoSeenBook("", time.Now()), q, func() uint64 { return 1 }, client, client, refresh, func(d string) time.Time { dequeued <- d; return time.Now() })
	}()
	select {
	case <-started:
	case <-time.After(5 * time.Second):
		t.Fatal("source refresh not started")
	}
	q <- "not-a-domain"
	select {
	case <-dequeued:
	case <-time.After(4 * time.Second):
		t.Fatal("auto queue blocked by catalog request")
	}
	if count.Load() != 1 {
		t.Fatalf("concurrent refreshes %d", count.Load())
	}
	cancel()
	select {
	case <-finished:
	case <-time.After(3 * time.Second):
		t.Fatal("worker did not stop")
	}
	select {
	case <-ended:
	case <-time.After(3 * time.Second):
		t.Fatal("source request did not cancel")
	}
}

func TestCatalogDomainFailedBatchRetainsPending(t *testing.T) {
	for _, tc := range []struct {
		name              string
		lostACK, external bool
	}{{"second write fails", false, false}, {"second write loses ACK", true, false}, {"foreign edit", true, true}} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
			c := defaults()
			raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Roblox"), "telegram.org", "roblox.com")
			f := &ipCatFixture{raw: raw}
			writes, saves := 0, 0
			call := func(ctx context.Context, cmd string) (string, error) {
				if strings.HasPrefix(cmd, "object-group fqdn Domain27 include ") {
					writes++
					if _, err := readCatalogPending(); err != nil {
						t.Errorf("receipt not durable before write: %v", err)
					}
					d := strings.TrimPrefix(cmd, "object-group fqdn Domain27 include ")
					if writes != 2 || tc.lostACK {
						f.raw = strings.Replace(f.raw, " include roblox.com\n", " include roblox.com\n include "+d+"\n", 1)
					}
					if writes == 2 {
						if tc.external {
							f.raw = strings.Replace(f.raw, " description Roblox", " description Roblox\n include external.example", 1)
						}
						return "", fmt.Errorf("write failure")
					}
					return "ok", nil
				}
				if cmd == "system configuration save" {
					saves++
				}
				return f.call(ctx, cmd)
			}
			feed := catalogDomainCacheEntry{primary: []string{"rbxcdn.com", "new-roblox.example", "another-roblox.example"}, confirmed: []string{"new-roblox.example", "another-roblox.example"}}
			n, _, e := syncCatalogDomains(context.Background(), c, call, "roblox", feed, func() bool { return true })
			if e == nil || n != 1 || saves != 0 {
				t.Fatalf("expected partial failure n=%d saves=%d err=%v", n, saves, e)
			}
			if !strings.Contains(f.raw, " include rbxcdn.com") {
				t.Fatal("fixture did not apply first addition")
			}
			pending := filepath.Join(dir, "catalog-domains.pending.json")
			if _, e = os.Stat(pending); e != nil {
				t.Errorf("no durable pending record after partial write: %v", e)
			}
			prior := f.raw
			_, _, e = syncCatalogDomains(context.Background(), c, call, "roblox", feed, func() bool { return true })
			if e == nil || writes != 2 || saves != 0 || f.raw != prior {
				t.Errorf("a later refresh continued partial batch: writes=%d saves=%d err=%v", writes, saves, e)
			}
			if _, e := runSelectiveCatalog(context.Background(), c, nil, &catalogCache{}, func() bool { return true }, true, true, true); e == nil || !strings.Contains(e.Error(), "незавершённое") {
				t.Fatal("catalog did not hold on pending", e)
			}
			if e := catalogPendingCLI(true); e != nil {
				t.Fatal(e)
			}
			if f.raw != prior || catalogPendingGuard() != nil {
				t.Fatal("release changed native state or did not clear marker")
			}
		})
	}
}

func TestCatalogDomainSaveAndReadbackFailure(t *testing.T) {
	for _, kind := range []string{"save", "readback"} {
		t.Run(kind, func(t *testing.T) {
			t.Setenv("VWARD_CONFIG", filepath.Join(t.TempDir(), "config.json"))
			c := defaults()
			raw := strings.ReplaceAll(strings.ReplaceAll(catBase, "Telegram", "Roblox"), "telegram.org", "roblox.com")
			f := &ipCatFixture{raw: raw}
			wrote := false
			saves := 0
			call := func(ctx context.Context, cmd string) (string, error) {
				if strings.HasPrefix(cmd, "object-group fqdn Domain27 include ") {
					wrote = true
					d := strings.TrimPrefix(cmd, "object-group fqdn Domain27 include ")
					f.raw = strings.Replace(f.raw, " include roblox.com\n", " include roblox.com\n include "+d+"\n", 1)
					return "ok", nil
				}
				if cmd == "show running-config" && wrote && kind == "readback" {
					return "", fmt.Errorf("readback unavailable")
				}
				if cmd == "system configuration save" {
					saves++
					return "", fmt.Errorf("save ACK lost")
				}
				return f.call(ctx, cmd)
			}
			feed := catalogDomainCacheEntry{primary: []string{"rbxcdn.com"}}
			_, _, e := syncCatalogDomains(context.Background(), c, call, "roblox", feed, func() bool { return true })
			if e == nil || catalogPendingGuard() == nil {
				t.Fatalf("expected hold %v", e)
			}
			if kind == "save" && saves != 1 || kind == "readback" && saves != 0 {
				t.Fatal("unexpected save count", saves)
			}
		})
	}
}
