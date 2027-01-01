package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"golang.org/x/net/publicsuffix"

	"vward/internal/nativecapacity"
	"vward/internal/servicecatalog"
)

const catalogRaw = "https://raw.githubusercontent.com/"

type catalogBound struct {
	minCount, limit, minBits int
	total                    uint64
}
type ipCatalogSpec struct {
	name   string
	urls   []string
	bounds catalogBound
}

var ipCatalogSpecs = []ipCatalogSpec{
	{"telegram", []string{telegramIPSource}, catalogBound{3, 32, 16, 65536}},
	{"meta", []string{catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/meta.lst", catalogRaw + "Loyalsoldier/geoip/release/text/facebook.txt"}, catalogBound{3, 128, 14, 524288}},
	{"twitter", []string{catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/twitter.lst", catalogRaw + "Loyalsoldier/geoip/release/text/twitter.txt"}, catalogBound{3, 32, 16, 65536}},
	{"roblox", []string{catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/roblox.lst"}, catalogBound{2, 16, 16, 65536}},
	{"netflix", []string{catalogRaw + "Loyalsoldier/geoip/release/text/netflix.txt"}, catalogBound{3, 128, 16, 524288}},
}

func catalogIPBounds(svc string) catalogBound {
	for _, s := range ipCatalogSpecs {
		if s.name == svc {
			return s.bounds
		}
	}
	return catalogBound{3, 32, 16, 65536}
}
func parseCatalogIP(raw, svc string) (ipCategoryFeed, error) {
	if svc == "telegram" {
		return parseIPCategoryFeed(raw)
	}
	b := catalogIPBounds(svc)
	var f ipCategoryFeed
	if len(raw) == 0 || len(raw) > 32768 {
		return f, errors.New("неверный размер IP-категории")
	}
	seen := map[netip.Prefix]bool{}
	var total uint64
	for _, line := range strings.Split(raw, "\n") {
		d := strings.TrimSpace(line)
		if d == "" || strings.HasPrefix(d, "#") {
			continue
		}
		p, e := netip.ParsePrefix(d)
		if e != nil || p != p.Masked() || seen[p] || len(seen) >= 256 {
			return ipCategoryFeed{}, errors.New("неверная/повторная IP-подсеть")
		}
		for q := range seen {
			if p.Overlaps(q) {
				return ipCategoryFeed{}, errors.New("пересекающиеся IP-подсети")
			}
		}
		seen[p] = true
		if p.Addr().Is6() && !p.Addr().Is4In6() && p.Addr().IsGlobalUnicast() && !p.Addr().IsPrivate() && p.Bits() >= 24 {
			f.v6++
			continue
		}
		if !validCatalogPrefix(p, b.minBits) {
			return ipCategoryFeed{}, errors.New("небезопасная IPv4-подсеть")
		}
		total += uint64(1) << uint(32-p.Bits())
		if total > b.total || len(f.v4) >= b.limit {
			return ipCategoryFeed{}, errors.New("слишком широкая IP-категория")
		}
		f.v4 = append(f.v4, p)
	}
	if len(f.v4) < b.minCount {
		return ipCategoryFeed{}, errors.New("слишком короткий IP-список")
	}
	return f, nil
}

// For the two cross-checked categories, take only ranges covered by both
// independent inputs, not their union; never widen a network.
func intersectCatalogIP(a, b ipCategoryFeed, svc string) (ipCategoryFeed, error) {
	var f ipCategoryFeed
	seen := map[netip.Prefix]bool{}
	for _, p := range a.v4 {
		for _, q := range b.v4 {
			if !p.Overlaps(q) {
				continue
			}
			x := p
			if q.Bits() > p.Bits() {
				x = q
			}
			if !seen[x] {
				seen[x] = true
				f.v4 = append(f.v4, x)
			}
		}
	}
	if len(f.v4) < catalogIPBounds(svc).minCount || len(f.v4) > catalogIPBounds(svc).limit {
		return ipCategoryFeed{}, errors.New("IP-источники не согласуются")
	}
	f.v6 = max(a.v6, b.v6)
	return f, nil
}
func fetchCatalogText(ctx context.Context, client *http.Client, u string, limit int) (string, error) {
	req, e := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if e != nil {
		return "", e
	}
	req.Header.Set("User-Agent", "VWARD/"+version)
	r, e := client.Do(req)
	if e != nil {
		return "", errors.New("источник недоступен")
	}
	defer r.Body.Close()
	if r.StatusCode != http.StatusOK || r.Request == nil || r.Request.URL.String() != u {
		return "", errors.New("неподтверждённый ответ источника")
	}
	b, e := io.ReadAll(io.LimitReader(r.Body, int64(limit+1)))
	if e != nil || len(b) == 0 || len(b) > limit {
		return "", errors.New("неполный/превышенный ответ источника")
	}
	return string(b), nil
}

type catalogCacheEntry struct {
	at   time.Time
	feed ipCategoryFeed
}
type catalogCache struct {
	ips     map[string]catalogCacheEntry
	domains map[string]catalogDomainCacheEntry
	guardAt time.Time
	guard   []netip.Prefix
}

func (c *catalogCache) ip(ctx context.Context, cl *http.Client, s ipCatalogSpec) (ipCategoryFeed, error) {
	now := time.Now()
	if x, ok := c.ips[s.name]; ok && now.Sub(x.at) >= 0 && now.Sub(x.at) < 24*time.Hour {
		return x.feed, nil
	}
	var f ipCategoryFeed
	for i, u := range s.urls {
		var v ipCategoryFeed
		var e error
		if s.name == "telegram" {
			v, e = fetchTelegramIPCategory(ctx, cl)
		} else {
			var text string
			text, e = fetchCatalogText(ctx, cl, u, 32768)
			if e == nil {
				v, e = parseCatalogIP(text, s.name)
			}
		}
		if e != nil {
			return ipCategoryFeed{}, e
		}
		if i == 0 {
			f = v
		} else {
			f, e = intersectCatalogIP(f, v, s.name)
			if e != nil {
				return ipCategoryFeed{}, e
			}
		}
	}
	if s.name != "telegram" {
		guard, e := c.shared(ctx, cl)
		if e != nil {
			return ipCategoryFeed{}, e
		}
		if e = checkCatalogShared(f, guard); e != nil {
			return ipCategoryFeed{}, e
		}
	}
	if c.ips == nil {
		c.ips = map[string]catalogCacheEntry{}
	}
	c.ips[s.name] = catalogCacheEntry{now, f}
	return f, nil
}
func ipCatalogStatePath(dir, svc string) string {
	if svc == "telegram" {
		return filepath.Join(dir, "ip-owned.json")
	}
	return filepath.Join(dir, "ip-owned-"+svc+".json")
}
func catalogOtherOwned(dir, tun, svc string) ([]netip.Prefix, error) {
	var out []netip.Prefix
	for _, s := range ipCatalogSpecs {
		if s.name == svc {
			continue
		}
		st, e := readCatalogIPState(ipCatalogStatePath(dir, s.name), tun, s.name)
		if e != nil || st.Pending {
			return nil, errors.New("владение другой IP-категории не подтверждено")
		}
		for _, v := range st.Owned {
			p, _ := netip.ParsePrefix(v)
			out = append(out, p)
		}
	}
	return out, nil
}

type domainCatalogSpec struct{ name, itdog, v2fly string }

var domainCatalogSpecs = []domainCatalogSpec{
	{"telegram", "telegram", "telegram"}, {"meta", "meta", ""}, {"youtube", "youtube", "youtube"}, {"discord", "discord", "discord"},
	{"twitter", "twitter", "twitter"}, {"roblox", "roblox", "roblox"}, {"tiktok", "tiktok", ""}, {"google-ai", "google_ai", ""}, {"hdrezka", "hdrezka", ""},
	{"netflix", "", "netflix"}, {"spotify", "", "spotify"}, {"signal", "", "signal"}, {"reddit", "", "reddit"}, {"twitch", "", "twitch"}, {"chatgpt", "", "openai"}, {"claude", "", "anthropic"}, {"supercell", "", "supercell"},
}

// These general shared suffixes cannot be mapped as a service. Tenant hostnames
// can be added only if explicitly in a service source, not a broader parent.
var catalogSharedSuffixes = []string{"google.com", "googleapis.com", "googleusercontent.com", "amazonaws.com", "cloudfront.net", "cloudflare.com", "cloudflare.net", "akamaized.net", "akamai.net", "edgekey.net", "edgesuite.net", "fastly.net", "github.com", "githubusercontent.com", "azureedge.net", "windows.net", "microsoft.com", "apple.com", "gvt1.com", "byteoversea.com"}

func catalogDomainSafe(d string) bool {
	if !autoHost(d) {
		return false
	}
	if _, e := publicsuffix.EffectiveTLDPlusOne(d); e != nil {
		return false
	}
	for _, r := range catalogSharedSuffixes {
		if covers(r, d) {
			return false
		}
	}
	return true
}
func parseCatalogDomains(raw, source string) ([]string, error) {
	if len(raw) == 0 || len(raw) > 65536 {
		return nil, errors.New("неверный размер списка доменов")
	}
	m := map[string]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(strings.SplitN(line, "#", 2)[0])
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		d := strings.ToLower(strings.TrimSuffix(strings.TrimPrefix(f[0], "domain:"), "."))
		if strings.ContainsAny(d, ":*") || !catalogDomainSafe(d) {
			continue
		}
		// A full/regexp/include expression is intentionally not transformed into
		// a broader FQDN suffix. Country-conditioned entries are not imported.
		if source == "v2fly" && len(f) > 1 {
			continue
		}
		if source == "itdog" && len(f) > 1 {
			continue
		}
		m[d] = true
		if len(m) > 600 {
			return nil, errors.New("слишком большой список доменов")
		}
	}
	if len(m) == 0 {
		return nil, errors.New("пустой список допустимых доменов")
	}
	out := make([]string, 0, len(m))
	for d := range m {
		out = append(out, d)
	}
	slices.Sort(out)
	return out, nil
}
func catalogTarget(m map[string]*fqdnList, c configuration, svc string) *fqdnList {
	var g *fqdnList
	for _, v := range m {
		if listService(v) != svc {
			continue
		}
		if g != nil || !safeGroup(v.ID) || autoNumber(v.ID, c.AutoGroup) > 0 || autoGuarded(v) || !strings.EqualFold(v.RouteArgs, c.NativeTunnel+" auto") {
			return nil
		}
		g = v
	}
	if g != nil {
		for _, d := range g.Includes {
			if servicecatalog.Host(d) == svc {
				return g
			}
		}
	}
	return nil
}

// For larger candidate batches, compare the native inventory once. The
// temporary index is sized by the bounded source feed, not by router size.
// Small plans (including the authoritative single-command recheck) retain
// the simple scan to avoid allocating a map.
func catalogPlanOverlap(m map[string]*fqdnList, primary []string) map[string]bool {
	blocked := make(map[string]bool, len(primary))
	ancestors := make(map[string][]string, len(primary))
	for _, d := range primary {
		if _, ok := blocked[d]; ok {
			continue
		}
		blocked[d] = false
		for k := d; ; {
			ancestors[k] = append(ancestors[k], d)
			i := strings.IndexByte(k, '.')
			if i < 0 {
				break
			}
			k = k[i+1:]
		}
	}
	for _, g := range m {
		for _, entries := range [][]string{g.Includes, g.Excludes} {
			for _, v := range entries {
				for _, d := range ancestors[v] {
					blocked[d] = true
				}
				for k := v; ; {
					if _, ok := blocked[k]; ok {
						blocked[k] = true
					}
					i := strings.IndexByte(k, '.')
					if i < 0 {
						break
					}
					k = k[i+1:]
				}
			}
		}
	}
	return blocked
}
func planCatalogDomains(m map[string]*fqdnList, g *fqdnList, c configuration, primary, confirmed []string) []string {
	if g == nil || catalogTarget(m, c, listService(g)) != g {
		return nil
	}
	room := nativeListLimit - len(g.Includes) - len(g.Excludes)
	if room <= 0 {
		return nil
	}
	svc := listService(g)
	// Keep near-full and one-entry plans cheap.
	var overlap map[string]bool
	if len(primary) > 16 && room >= 8 {
		total := 0
		for _, v := range m {
			total += len(v.Includes) + len(v.Excludes)
		}
		if total > 512 {
			overlap = catalogPlanOverlap(m, primary)
		}
	}
	var out []string
	for _, d := range primary {
		if !catalogDomainSafe(d) || (!slices.Contains(confirmed, d) && servicecatalog.Host(d) != svc) {
			continue
		}
		if v := servicecatalog.Host(d); v != "" && v != svc {
			continue
		}
		conflict := false
		if overlap != nil {
			conflict = overlap[d]
		} else {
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
		}
		if conflict {
			continue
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

type catalogDomainCacheEntry struct {
	at                 time.Time
	primary, confirmed []string
}

func (c *catalogCache) domain(ctx context.Context, cl *http.Client, s domainCatalogSpec) (catalogDomainCacheEntry, error) {
	now := time.Now()
	if x, ok := c.domains[s.name]; ok && now.Sub(x.at) >= 0 && now.Sub(x.at) < 24*time.Hour {
		return x, nil
	}
	var x catalogDomainCacheEntry
	x.at = now
	for _, src := range []struct{ name, url string }{{"itdog", s.itdog}, {"v2fly", s.v2fly}} {
		if src.url == "" {
			continue
		}
		u := catalogRaw
		if src.name == "itdog" {
			u += "itdoginfo/allow-domains/main/Services/" + src.url + ".lst"
		} else {
			u += "v2fly/domain-list-community/master/data/" + src.url
		}
		raw, e := fetchCatalogText(ctx, cl, u, 65536)
		if e != nil {
			return x, e
		}
		d, e := parseCatalogDomains(raw, src.name)
		if e != nil {
			return x, e
		}
		if x.primary == nil {
			x.primary = d
		} else {
			agree := []string{}
			for _, v := range d {
				if slices.Contains(x.primary, v) {
					agree = append(agree, v)
				}
			}
			x.primary = append(x.primary, d...)
			slices.Sort(x.primary)
			x.primary = slices.Compact(x.primary)
			x.confirmed = agree
		}
	}
	if s.itdog == "" || s.v2fly == "" {
		x.confirmed = x.primary
	}
	if c.domains == nil {
		c.domains = map[string]catalogDomainCacheEntry{}
	}
	c.domains[s.name] = x
	return x, nil
}

// Read the same strict native framing and tunnel geometry as IP sync. When
// svc=="__none", only inventory/geometry is checked; service conflicts are
// assessed independently so one broken category cannot block all others.
func readCatalogRaw(ctx context.Context, c configuration, call ndmCall) (string, ipCategorySnapshot, error) {
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	raw, e := call(q, "show running-config")
	if e != nil {
		return "", ipCategorySnapshot{}, e
	}
	s, e := parseIPCategorySnapshotFor(raw, c, "__none")
	return raw, s, e
}
func withoutCatalogDomain(lines []string, id, d string) ([]string, bool) {
	out := make([]string, 0, len(lines))
	in := false
	found := 0
	for _, line := range lines {
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
			in = line == "object-group fqdn "+id
		}
		if in && strings.TrimSpace(line) == "include "+d {
			found++
			continue
		}
		out = append(out, line)
	}
	return out, found == 1
}
func syncCatalogDomains(ctx context.Context, c configuration, call ndmCall, svc string, feed catalogDomainCacheEntry, permit func() bool) (int, bool, error) {
	if e := catalogMutationGuard(c); e != nil {
		return 0, false, e
	}
	allowed := func() bool { return ctx.Err() == nil && permit != nil && permit() }
	if !allowed() {
		return 0, false, errors.New("VPN/состояние изменилось")
	}
	_, before, e := readCatalogRaw(ctx, c, call)
	if e != nil {
		return 0, false, e
	}
	g := catalogTarget(before.groups, c, svc)
	plan := planCatalogDomains(before.groups, g, c, feed.primary, feed.confirmed)
	if len(plan) == 0 {
		return 0, false, nil
	}
	more := len(plan) > 10
	if more {
		plan = plan[:10]
	}
	if e := nativecapacity.GrowthAllowed(before.rawBytes); e != nil {
		return 0, false, e
	}
	if e := beginCatalogPending(svc, g.ID, plan); e != nil {
		return 0, false, e
	}
	n := 0
	for _, d := range plan {
		if !allowed() {
			return n, false, errors.New("состояние изменилось; сохранение не подтверждено")
		}
		// Re-evaluate the exact candidate from the fresh complete readback.
		g = catalogTarget(before.groups, c, svc)
		if len(planCatalogDomains(before.groups, g, c, []string{d}, feed.confirmed)) != 1 {
			return n, false, errors.New("список изменился перед записью")
		}
		q, stop := context.WithTimeout(ctx, 5*time.Second)
		_, e = call(q, "object-group fqdn "+g.ID+" include "+d)
		stop()
		if e != nil {
			return n, false, e
		}
		_, post, e := readCatalogRaw(ctx, c, call)
		if e != nil {
			return n, false, e
		}
		clean, ok := withoutCatalogDomain(post.lines, g.ID, d)
		next := lookupFQDN(post.groups, g.ID)
		if !ok || !slices.Equal(clean, before.lines) || !sameNativeContents(next, g, nativeAdded(g.Includes, d)) {
			return n, false, errors.New("добавление/посторонняя настройка не подтверждены")
		}
		n++
		before = post
	}
	_, fresh, e := readCatalogRaw(ctx, c, call)
	if e != nil || !slices.Equal(before.lines, fresh.lines) || !allowed() {
		return n, false, errors.New("состояние изменилось перед сохранением")
	}
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	_, e = call(q, "system configuration save")
	stop()
	if e != nil {
		return n, false, e
	}
	_, saved, e := readCatalogRaw(ctx, c, call)
	if e != nil || !slices.Equal(saved.lines, before.lines) {
		return n, false, errors.New("сохранение доменного списка не подтверждено")
	}
	if e := clearCatalogPending(); e != nil {
		return n, false, e
	}
	return n, more, nil
}

type catalogRefreshResult struct {
	changed, more bool
	lines         []string
}

func runSelectiveCatalog(ctx context.Context, c configuration, client *http.Client, cache *catalogCache, permit func() bool, ip, domain, fetchOK bool) (catalogRefreshResult, error) {
	var r catalogRefreshResult
	if e := catalogMutationGuard(c); e != nil {
		return r, e
	}
	allowed := func() bool { return ctx.Err() == nil && permit != nil && permit() }
	if !allowed() {
		return r, errors.New("VPN/состояние изменилось")
	}
	if e := retirementGuard(); e != nil {
		return r, e
	}
	call := func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) }
	_, initial, e := readCatalogRaw(ctx, c, call)
	if e != nil {
		return r, e
	}
	dir := filepath.Dir(configPath())
	var errs []error
	record := func(svc string, e error) { errs = append(errs, fmt.Errorf("%s: %w", svc, e)) }
	if ip {
		for _, spec := range ipCatalogSpecs {
			if !allowed() {
				return r, errors.Join(append(errs, errors.New("VPN/состояние изменилось"))...)
			}
			active, e := selectIPCategory(initial.groups, c, spec.name)
			if e != nil {
				record(spec.name, e)
				continue
			}
			path := ipCatalogStatePath(dir, spec.name)
			state, e := readCatalogIPState(path, c.NativeTunnel, spec.name)
			if e != nil {
				record(spec.name, e)
				continue
			}
			if state.Pending {
				record(spec.name, errors.New("незавершённое изменение IP; vward ip release "+spec.name))
				continue
			}
			if !active && len(state.Owned) == 0 {
				r.lines = append(r.lines, ipCategoryResult{service: spec.name}.String())
				continue
			}
			var feed ipCategoryFeed
			if active {
				if !fetchOK {
					record(spec.name, errors.New("VPN не подтверждён; активная категория сохранена"))
					continue
				}
				// Network I/O is outside the native writer lock.
				feed, e = cache.ip(ctx, client, spec)
				if e != nil {
					record(spec.name, e)
					continue
				}
			}
			lock, e := lockNativeLists(c.Runtime)
			if e != nil {
				record(spec.name, e)
				r.more = true
				continue
			}
			if e = retirementGuard(); e != nil {
				lock.Close()
				return r, e
			}
			if e = catalogMutationGuard(c); e != nil {
				lock.Close()
				return r, e
			}
			local, e := categoryLocalPrefixes()
			if e != nil {
				lock.Close()
				record(spec.name, errors.New("локальные IP-адреса не подтверждены"))
				continue
			}
			others, e := catalogOtherOwned(dir, c.NativeTunnel, spec.name)
			if e != nil {
				lock.Close()
				record(spec.name, e)
				continue
			}
			fn := func(context.Context) (ipCategoryFeed, error) {
				if !active {
					return ipCategoryFeed{}, errors.New("профиль изменился; обновление отложено")
				}
				return feed, nil
			}
			res, e := syncIPCategoryFor(ctx, c, path, call, fn, allowed, local, spec.name, others)
			if e != nil {
				record(spec.name, e)
				// Do not continue to domain writes after a lost IP acknowledgement.
				hold := catalogMutationGuard(c)
				lock.Close()
				if hold != nil {
					return r, errors.Join(append(errs, hold)...)
				}
				continue
			}
			lock.Close()
			r.lines = append(r.lines, res.String())
			if res.added+res.removed > 0 {
				// At most one native batch per cycle. The next cycle re-reads all
				// native configuration and resumes from actual state, not from stale plans.
				r.changed = true
				r.more = true
				return r, errors.Join(errs...)
			}
		}
	}
	if domain && !fetchOK {
		return r, errors.Join(append(errs, errors.New("VPN не подтверждён; доменные списки сохранены"))...)
	}
	if domain {
		// Every domain catalog operation grows the configuration. Avoid
		// downloading feeds and reacquiring the native lock at the budget.
		if e := nativecapacity.GrowthAllowed(initial.rawBytes); e != nil {
			return r, errors.Join(append(errs, e)...)
		}
		for _, spec := range domainCatalogSpecs {
			if !allowed() {
				return r, errors.Join(append(errs, errors.New("VPN/состояние изменилось"))...)
			}
			g := catalogTarget(initial.groups, c, spec.name)
			if g == nil || len(g.Includes)+len(g.Excludes) >= nativeListLimit {
				continue
			}
			feed, e := cache.domain(ctx, client, spec)
			if e != nil {
				record(spec.name, e)
				continue
			}
			if len(planCatalogDomains(initial.groups, g, c, feed.primary, feed.confirmed)) == 0 {
				continue
			}
			lock, e := lockNativeLists(c.Runtime)
			if e != nil {
				record(spec.name, e)
				r.more = true
				continue
			}
			if e = retirementGuard(); e != nil {
				lock.Close()
				return r, e
			}
			// syncCatalogDomains checks the complete mutation guard itself,
			// immediately under this same lock, before any native mutation.
			// Do not reread all five durable IP receipts twice here.
			n, more, e := syncCatalogDomains(ctx, c, call, spec.name, feed, allowed)
			lock.Close()
			if e != nil {
				record(spec.name, e)
				if p := catalogMutationGuard(c); p != nil {
					return r, errors.Join(append(errs, p)...)
				}
				continue
			}
			if n > 0 {
				r.lines = append(r.lines, fmt.Sprintf("Домены %s: добавлено=%d more=%t", spec.name, n, more))
				r.changed = true
				r.more = true
				return r, errors.Join(errs...)
			}
		}
	}
	return r, errors.Join(errs...)
}

// These are exclusion datasets only. They are never installed as routes.
var catalogGuardURLs = []string{
	catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/cloudflare.lst",
	catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/cloudfront.lst",
	catalogRaw + "Loyalsoldier/geoip/release/text/fastly.txt",
	catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/digitalocean.lst",
	catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/hetzner.lst",
	catalogRaw + "itdoginfo/allow-domains/main/Subnets/IPv4/ovh.lst",
}

func parseCatalogGuard(raw string) ([]netip.Prefix, error) {
	if len(raw) == 0 || len(raw) > 32768 {
		return nil, errors.New("неверный размер защитного списка")
	}
	var out []netip.Prefix
	for _, line := range strings.Split(raw, "\n") {
		d := strings.TrimSpace(line)
		if d == "" || strings.HasPrefix(d, "#") {
			continue
		}
		p, e := netip.ParsePrefix(d)
		if e != nil || p != p.Masked() || !p.Addr().IsGlobalUnicast() || p.Addr().IsPrivate() || p.Bits() < 8 {
			return nil, errors.New("неверная защитная сеть")
		}
		if p.Addr().Is4() {
			out = append(out, p)
			if len(out) > 2048 {
				return nil, errors.New("слишком большой защитный список")
			}
		}
	}
	if len(out) == 0 {
		return nil, errors.New("пустой защитный список")
	}
	return out, nil
}
func checkCatalogShared(feed ipCategoryFeed, guards []netip.Prefix) error {
	for _, p := range feed.v4 {
		for _, q := range guards {
			if p.Overlaps(q) {
				return errors.New("IP-категория пересекается с сетями общего CDN/хостинга")
			}
		}
	}
	return nil
}
func (c *catalogCache) shared(ctx context.Context, cl *http.Client) ([]netip.Prefix, error) {
	now := time.Now()
	if len(c.guard) > 0 && now.Sub(c.guardAt) >= 0 && now.Sub(c.guardAt) < 24*time.Hour {
		return c.guard, nil
	}
	var all []netip.Prefix
	for _, u := range catalogGuardURLs {
		raw, e := fetchCatalogText(ctx, cl, u, 32768)
		if e != nil {
			return nil, errors.New("защитный источник CDN недоступен")
		}
		x, e := parseCatalogGuard(raw)
		if e != nil {
			return nil, e
		}
		all = append(all, x...)
		if len(all) > 4096 {
			return nil, errors.New("превышен лимит защитных сетей")
		}
	}
	c.guardAt = now
	c.guard = all
	return all, nil
}
