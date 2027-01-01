package main

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"testing"

	"vward/internal/servicecatalog"
)

func scaleLegacyOverlap(d, svc string) bool {
	if servicecatalog.Host(d) == svc {
		return true
	}
	for _, s := range servicecatalog.Domains {
		if s.Name == svc {
			for _, root := range strings.Fields(s.Roots) {
				if covers(root, d) {
					return true
				}
			}
		}
	}
	return false
}
func scaleLegacySnapshot(raw string, c configuration, svc string) (ipCategorySnapshot, error) {
	var s ipCategorySnapshot
	if !safeGroup(c.NativeTunnel) || c.Tunnel == "" {
		return s, errors.New("неподтверждённый туннель")
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	raw = strings.TrimSuffix(strings.TrimRight(raw, "\n"), "\n\x1b[K")
	if strings.ContainsAny(raw, "\x00\r\x1b") || !strings.HasSuffix(strings.TrimRight(raw, "\n"), "\n!") {
		return s, errors.New("неполный running-config для IP-категорий")
	}
	m, e := parseNativeLists(raw)
	if e != nil {
		return s, e
	}
	s.groups = m
	// A native snapshot missing the reserved Auto group cannot prove that
	// service groups disappeared. Do not remove routes on a partial inventory.
	if !usableAuto(lookupFQDN(m, c.AutoGroup), c.AutoGroup, c.NativeTunnel) {
		return s, errors.New("основной Auto-список не подтверждён; IP-категория сохранена")
	}
	// Only a known actual service domain can activate the category. Auto
	// fallback is not permission to route an entire IP category.
	active, other, blocked := false, false, false
	for _, g := range m {
		matched, overlap := false, false
		for _, d := range g.Includes {
			if servicecatalog.Host(d) == svc {
				matched = true
			}
			if scaleLegacyOverlap(d, svc) {
				overlap = true
			}
		}
		for _, d := range g.Excludes {
			if scaleLegacyOverlap(d, svc) {
				blocked = true
			}
		}
		if !overlap {
			continue
		}
		if g.References || g.RouteControls || len(g.Excludes) > 0 {
			blocked = true
		}
		if autoNumber(g.ID, c.AutoGroup) > 0 {
			if g.Target != "" && !strings.EqualFold(g.Target, c.NativeTunnel) {
				other = true
			}
			continue
		}
		if matched && strings.EqualFold(g.RouteArgs, c.NativeTunnel+" auto") {
			active = true
		} else if g.Target != "" || matched {
			other = true
		}
	}
	if blocked || active && other {
		return s, fmt.Errorf("смешанные маршруты/исключения %s; IP-категория не изменена", svc)
	}
	if svc != "telegram" && svc != "__none" && active && catalogTarget(m, c, svc) == nil {
		return s, errors.New("неоднозначный профиль сервиса; IP сохранены")
	}
	s.active = active
	own := 0
	policy := false
	iface := false
	for _, line := range strings.Split(raw, "\n") {
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "!" {
			if len(f) != 1 {
				// Real Keenetic 5.2 snapshots have a leading ! $$$ metadata
				// header. Never accept this as an in-body closing marker.
				if len(s.lines) == 0 && strings.HasPrefix(line, "! $$$ ") {
					continue
				}
				return s, errors.New("неверный маркер конфигурации")
			}
			policy = false
			iface = false
			continue
		}
		s.lines = append(s.lines, line)
		top := line[0] != ' ' && line[0] != '\t'
		if top {
			policy = len(f) >= 3 && f[0] == "ip" && f[1] == "policy"
			iface = len(f) == 2 && f[0] == "interface"
			if iface && strings.EqualFold(f[1], c.NativeTunnel) {
				own++
			}
		}
		var args []string
		global := top && len(f) >= 3 && f[0] == "ip" && f[1] == "route"
		if len(f) >= 3 && f[0] == "ip" && f[1] == "route" {
			args = f[2:]
		} else if policy {
			if len(f) >= 3 && f[0] == "route" && f[1] != "object-group" {
				args = f[1:]
			}
			if top && len(f) >= 6 && f[3] == "route" && f[4] != "object-group" {
				args = f[4:]
			}
		}
		if len(args) > 0 {
			if args[0] == "default" {
				continue
			}
			p, n := tunnelPrefix(args, true)
			if !p.IsValid() || n >= len(args) || p != p.Masked() {
				return s, errors.New("неизвестный статический IPv4-маршрут")
			}
			if p.Bits() == 0 {
				continue
			}
			rest := args[n:]
			s.routes = append(s.routes, categoryRoute{p, line, strings.Join(rest, " "), global && len(rest) == 2 && strings.EqualFold(rest[0], c.NativeTunnel) && rest[1] == "auto"})
			continue
		}
		if iface && len(f) >= 3 && f[0] == "ip" && f[1] == "address" {
			if p, _ := tunnelPrefix(f[2:], false); p.IsValid() && p.Bits() > 0 {
				s.protected = append(s.protected, p.Masked())
			}
		}
		if len(f) >= 3 && f[0] == "ip" && f[1] == "name-server" {
			if a, e := netip.ParseAddr(f[2]); e == nil && a.Is4() {
				s.protected = append(s.protected, netip.PrefixFrom(a, 32))
			}
		}
		if len(f) >= 2 && f[0] == "allow-ips" {
			if p, _ := tunnelPrefix(f[1:], true); p.IsValid() && p.Bits() > 0 {
				s.protected = append(s.protected, p.Masked())
			}
		}
	}
	if own != 1 {
		return s, errors.New("штатный интерфейс VWARD не подтверждён")
	}
	if ck := inspectNativeTunnel(raw, c, nil); ck.conflict != "" || !ck.checked {
		return s, errors.New("конфигурация туннеля не подтверждена")
	}
	return s, nil
}

func TestScaleSnapshotEquivalence(t *testing.T) {
	c := defaults()
	raws := []string{catBase, scaleRaw(668, 138), scaleRaw(3000, 1000), scaleRaw(8000, 3000), strings.TrimSuffix(catBase, "!\n"), catBase + "\x1b[K"}
	for _, host := range []string{"telegram.org", "org", "api.telegram.org", "facebook.com", "fbcdn.net", "net", "roblox.com", "nflxvideo.net", "twitter.com", "x.com", "a.unknown.test", "1.2.3.4", "2001:db8::1", "10.0.0.0/8", "youtubei.googleapis.com", "googleapis.com", "chatgpt.com", "t.me"} {
		for _, kind := range []string{"include", "exclude"} {
			raws = append(raws, catBase+"object-group fqdn Foreign\n "+kind+" "+host+"\n!\ndns-proxy\n route object-group Foreign ISP auto\n!\n")
		}
	}
	for _, raw := range raws {
		for _, svc := range []string{"telegram", "meta", "twitter", "roblox", "netflix", "youtube", "chatgpt", "__none", "unknown"} {
			old, oe := scaleLegacySnapshot(raw, c, svc)
			// The new snapshot additionally carries the observed raw byte count.
			old.rawBytes = len(raw)
			new, ne := parseIPCategorySnapshotFor(raw, c, svc)
			if fmt.Sprint(oe) != fmt.Sprint(ne) || !reflect.DeepEqual(old, new) {
				t.Fatalf("snapshot parity selector=%s len=%d old=%v new=%v", svc, len(raw), oe, ne)
			}
		}
	}
	t.Logf("equivalence=%d", len(raws)*9)
}
func TestScaleSnapshotAllocationReduction(t *testing.T) {
	c := defaults()
	raw := scaleRaw(8000, 3000)
	bytes := func(fn func(string, configuration, string) (ipCategorySnapshot, error), svc string) uint64 {
		runtime.GC()
		var a, b runtime.MemStats
		runtime.ReadMemStats(&a)
		for i := 0; i < 5; i++ {
			if _, e := fn(raw, c, svc); e != nil {
				t.Fatal(e)
			}
		}
		runtime.ReadMemStats(&b)
		return (b.TotalAlloc - a.TotalAlloc) / 5
	}
	for _, svc := range []string{"meta", "telegram", "__none"} {
		old, new := bytes(scaleLegacySnapshot, svc), bytes(parseIPCategorySnapshotFor, svc)
		t.Logf("%s old=%d new=%d", svc, old, new)
		if svc != "__none" && new*100 > old*82 {
			t.Errorf("%s expected at least 18%% fewer allocated bytes", svc)
		}
	}
}
func TestScalePendingIPPreventsDomainSave(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	c := defaults()
	feed, _ := parseIPCategoryFeed(catFeed)
	f := &ipCatFixture{raw: scaleRaw(1000, 150), fail: ipRouteLine(feed.v4[0], c.NativeTunnel), failAfter: true}
	path := ipCatalogStatePath(dir, "telegram")
	_, e := syncIPCategory(context.Background(), c, path, f.call, func(context.Context) (ipCategoryFeed, error) { return feed, nil }, func() bool { return true }, nil)
	if e == nil {
		t.Fatal("did not lose ack")
	}
	state, e := readCatalogIPState(path, c.NativeTunnel, "telegram")
	if e != nil || !state.Pending {
		t.Fatal("pending not retained", e)
	}
	raw := f.raw
	f.commands = nil
	call := func(ctx context.Context, cmd string) (string, error) {
		if strings.HasPrefix(cmd, "object-group fqdn Domain27 include ") {
			f.commands = append(f.commands, cmd)
			d := strings.TrimPrefix(cmd, "object-group fqdn Domain27 include ")
			f.raw = strings.Replace(f.raw, " include telegram.org\n", " include telegram.org\n include "+d+"\n", 1)
			return "ok", nil
		}
		return f.call(ctx, cmd)
	}
	n, _, e := syncCatalogDomains(context.Background(), c, call, "telegram", catalogDomainCacheEntry{primary: []string{"t.me"}}, func() bool { return true })
	if e == nil || n != 0 || f.count("system configuration save") != 0 || f.raw != raw {
		t.Fatalf("pending IP allowed domain write: n=%d saves=%d err=%v", n, f.count("system configuration save"), e)
	}
	for _, svc := range []string{"telegram", "meta", "twitter", "roblox", "netflix"} {
		if er := os.Remove(path); er != nil && !errors.Is(er, os.ErrNotExist) {
			t.Fatal(er)
		}
		p := ipCatalogStatePath(dir, svc)
		if er := os.WriteFile(p, []byte("{broken"), 0600); er != nil {
			t.Fatal(er)
		}
		f.commands = nil
		_, _, e = syncCatalogDomains(context.Background(), c, call, "telegram", catalogDomainCacheEntry{primary: []string{"t.me"}}, func() bool { return true })
		if e == nil || len(f.commands) != 0 {
			t.Fatal("corrupt IP receipt permitted write", svc, e)
		}
		if er := os.Remove(p); er != nil {
			t.Fatal(er)
		}
	}
}

func BenchmarkScalePaired(b *testing.B) {
	c := defaults()
	raw := scaleRaw(8000, 3000)
	for _, svc := range []string{"telegram", "meta", "__none"} {
		for _, impl := range []struct {
			name string
			fn   func(string, configuration, string) (ipCategorySnapshot, error)
		}{{"before", scaleLegacySnapshot}, {"after", parseIPCategorySnapshotFor}} {
			b.Run(svc+"/"+impl.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					if _, e := impl.fn(raw, c, svc); e != nil {
						b.Fatal(e)
					}
				}
			})
		}
	}
}
