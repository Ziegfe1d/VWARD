package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// First dedicated service source. Native DNS routing remains responsible for
// all resolved FQDN addresses; do not install arbitrary shared CDN ranges.
const telegramIPSource = "https://core.telegram.org/resources/cidr.txt"
const ipCategoryLimit = 32
const ipCategoryMaxBody = 8192

type ipCategoryFeed struct {
	v4 []netip.Prefix
	v6 int
}

var ipCategoryForbidden = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("10.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("127.0.0.0/8"), netip.MustParsePrefix("169.254.0.0/16"), netip.MustParsePrefix("172.16.0.0/12"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"), netip.MustParsePrefix("192.168.0.0/16"),
	netip.MustParsePrefix("198.18.0.0/15"), netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("224.0.0.0/4"), netip.MustParsePrefix("240.0.0.0/4"),
}

func validIPCategoryPrefix(p netip.Prefix) bool {
	if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() || p.Bits() < 16 || !p.Addr().IsGlobalUnicast() {
		return false
	}
	for _, q := range ipCategoryForbidden {
		if p.Overlaps(q) {
			return false
		}
	}
	return true
}
func parseIPCategoryFeed(raw string) (ipCategoryFeed, error) {
	var f ipCategoryFeed
	if len(raw) == 0 || len(raw) > ipCategoryMaxBody {
		return f, errors.New("неверный размер официального IP-списка")
	}
	var total uint64
	seen := map[netip.Prefix]bool{}
	for _, line := range strings.Split(raw, "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		p, e := netip.ParsePrefix(line)
		if e != nil || p != p.Masked() || seen[p] || len(seen) >= ipCategoryLimit {
			return ipCategoryFeed{}, errors.New("неверная/повторная IP-подсеть")
		}
		for q := range seen {
			if p.Overlaps(q) {
				return ipCategoryFeed{}, errors.New("пересекающиеся подсети источника")
			}
		}
		seen[p] = true
		if p.Addr().Is6() && !p.Addr().Is4In6() && p.Addr().IsGlobalUnicast() && !p.Addr().IsPrivate() && p.Bits() >= 24 {
			f.v6++
			continue
		}
		if !validIPCategoryPrefix(p) {
			return ipCategoryFeed{}, errors.New("небезопасная IPv4-подсеть")
		}
		total += uint64(1) << uint(32-p.Bits())
		if total > 65536 {
			return ipCategoryFeed{}, errors.New("слишком широкий IP-список")
		}
		f.v4 = append(f.v4, p)
	}
	if len(f.v4) < 3 {
		return ipCategoryFeed{}, errors.New("неподтверждённый или сильно сокращённый IPv4-список")
	}
	return f, nil
}
func fetchTelegramIPCategory(ctx context.Context, client *http.Client) (ipCategoryFeed, error) {
	r, e := http.NewRequestWithContext(ctx, http.MethodGet, telegramIPSource, nil)
	if e != nil {
		return ipCategoryFeed{}, e
	}
	r.Header.Set("User-Agent", "VWARD/"+version)
	x, e := client.Do(r)
	if e != nil {
		return ipCategoryFeed{}, errors.New("официальный список Telegram недоступен")
	}
	defer x.Body.Close()
	if x.StatusCode != http.StatusOK || x.Request == nil || x.Request.URL.String() != telegramIPSource {
		return ipCategoryFeed{}, errors.New("неподтверждённый ответ источника Telegram")
	}
	b, e := io.ReadAll(io.LimitReader(x.Body, ipCategoryMaxBody+1))
	if e != nil {
		return ipCategoryFeed{}, errors.New("неполный ответ источника Telegram")
	}
	return parseIPCategoryFeed(string(b))
}

type categoryRoute struct {
	prefix      netip.Prefix
	row, target string
	exact       bool
}
type ipCategorySnapshot struct {
	active    bool
	lines     []string
	routes    []categoryRoute
	protected []netip.Prefix
	groups    map[string]*fqdnList
}

func telegramDomain(d string) bool { return serviceHost(d) == "telegram" }
func telegramDomainOverlap(d string) bool {
	if telegramDomain(d) {
		return true
	}
	for _, s := range serviceDomains {
		if s.name == "telegram" {
			for _, root := range strings.Fields(s.roots) {
				if covers(root, d) {
					return true
				}
			}
		}
	}
	return false
}
func parseIPCategorySnapshot(raw string, c configuration) (ipCategorySnapshot, error) {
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
			if telegramDomain(d) {
				matched = true
			}
			if telegramDomainOverlap(d) {
				overlap = true
			}
		}
		for _, d := range g.Excludes {
			if telegramDomainOverlap(d) {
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
		return s, errors.New("смешанные маршруты/исключения Telegram; IP-категория не изменена")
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
func ipRouteLine(p netip.Prefix, tun string) string {
	if p.Bits() == 32 {
		return "ip route " + p.Addr().String() + " " + tun + " auto"
	}
	return "ip route " + p.Addr().String() + " " + net.IP(net.CIDRMask(p.Bits(), 32)).String() + " " + tun + " auto"
}

type ipCategoryState struct {
	Schema  int
	Tunnel  string
	Owned   []string
	Pending bool
}

func readIPCategoryState(path, tun string) (ipCategoryState, error) {
	s := ipCategoryState{Schema: 1, Tunnel: tun}
	st, e := os.Lstat(path)
	if os.IsNotExist(e) {
		return s, nil
	}
	if e != nil || !st.Mode().IsRegular() || st.Size() > 8192 {
		return s, errors.New("неподтверждённый журнал IP-категорий")
	}
	b, e := os.ReadFile(path)
	if e != nil || len(b) > 8192 {
		return s, errors.New("журнал IP-категорий недоступен")
	}
	// A local receipt with duplicate/missing fields cannot establish ownership.
	scan := json.NewDecoder(strings.NewReader(string(b)))
	if tok, er := scan.Token(); er != nil || tok != json.Delim('{') {
		return s, errors.New("неверный журнал IP-категорий")
	}
	fields := map[string]bool{}
	for scan.More() {
		tok, er := scan.Token()
		k, ok := tok.(string)
		if er != nil || !ok || fields[k] || !slices.Contains([]string{"Schema", "Tunnel", "Owned", "Pending"}, k) {
			return s, errors.New("неоднозначный журнал IP-категорий")
		}
		fields[k] = true
		var raw json.RawMessage
		if er = scan.Decode(&raw); er != nil || string(raw) == "null" {
			return s, errors.New("неверный журнал IP-категорий")
		}
	}
	if tok, er := scan.Token(); er != nil || tok != json.Delim('}') || len(fields) != 4 {
		return s, errors.New("неполный журнал IP-категорий")
	}
	dec := json.NewDecoder(strings.NewReader(string(b)))
	dec.DisallowUnknownFields()
	if e = dec.Decode(&s); e != nil || s.Schema != 1 || s.Tunnel != tun || len(s.Owned) > ipCategoryLimit {
		return s, errors.New("неверный журнал IP-категорий")
	}
	if dec.Decode(new(any)) != io.EOF {
		return s, errors.New("неверный хвост журнала IP-категорий")
	}
	seen := map[netip.Prefix]bool{}
	for _, v := range s.Owned {
		p, e := netip.ParsePrefix(v)
		if e != nil || !validIPCategoryPrefix(p) || p.String() != v || seen[p] {
			return s, errors.New("неверная запись владения IP-маршрутом")
		}
		seen[p] = true
	}
	return s, nil
}
func writeIPCategoryState(path string, s ipCategoryState) error {
	if s.Owned == nil {
		s.Owned = []string{}
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".ip-owned-")
	if e != nil {
		return e
	}
	name := f.Name()
	defer os.Remove(name)
	e = json.NewEncoder(f).Encode(s)
	if e == nil {
		e = f.Sync()
	}
	ce := f.Close()
	if e == nil {
		e = ce
	}
	if e != nil {
		return e
	}
	if e = os.Rename(name, path); e != nil {
		return e
	}
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}

type ipCategoryResult struct {
	active                              bool
	added, removed, external, owned, v6 int
}

func (r ipCategoryResult) String() string {
	if !r.active {
		return fmt.Sprintf("IP Telegram: active=false removed=%d owned=%d; внешние маршруты сохранены", r.removed, r.owned)
	}
	return fmt.Sprintf("IP Telegram: active=%t added=%d removed=%d external=%d owned=%d IPv6_unsupported=%d", r.active, r.added, r.removed, r.external, r.owned, r.v6)
}
func readIPCategorySnapshot(ctx context.Context, c configuration, call ndmCall) (ipCategorySnapshot, error) {
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	raw, e := call(q, "show running-config")
	if e != nil {
		return ipCategorySnapshot{}, e
	}
	return parseIPCategorySnapshot(raw, c)
}
func categoryExact(s ipCategorySnapshot, p netip.Prefix) (string, error) {
	var row string
	for _, r := range s.routes {
		if !r.prefix.Overlaps(p) {
			continue
		}
		if r.prefix != p || !r.exact || row != "" {
			return "", errors.New("пересечение с существующим IP-маршрутом; изменения отменены")
		}
		row = r.row
	}
	return row, nil
}
func categoryProtected(s ipCategorySnapshot, p netip.Prefix, c configuration, local []netip.Prefix) bool {
	for _, q := range s.protected {
		if p.Overlaps(q) {
			return true
		}
	}
	for _, q := range local {
		if p.Overlaps(q) {
			return true
		}
	}
	for _, g := range s.groups {
		for _, v := range g.Includes {
			if q, ok := nativeItemPrefix(v); ok && p.Overlaps(q) && (!strings.EqualFold(g.RouteArgs, c.NativeTunnel+" auto") || g.References || g.RouteControls) {
				return true
			}
		}
		for _, v := range g.Excludes {
			if q, ok := nativeItemPrefix(v); ok && p.Overlaps(q) {
				return true
			}
		}
	}
	return false
}
func withoutCategoryRow(lines []string, row string) []string {
	out := make([]string, 0, len(lines))
	for _, line := range lines {
		if line != row {
			out = append(out, line)
		}
	}
	return out
}
func syncIPCategory(ctx context.Context, c configuration, path string, call ndmCall, fetch func(context.Context) (ipCategoryFeed, error), permit func() bool, local []netip.Prefix) (ipCategoryResult, error) {
	var r ipCategoryResult
	allowed := func() bool { return ctx.Err() == nil && permit != nil && permit() }
	s, e := readIPCategoryState(path, c.NativeTunnel)
	if e != nil {
		return r, e
	}
	if s.Pending {
		return r, errors.New("незавершённое изменение IP; проверка и vward ip release необходимы")
	}
	if !allowed() {
		return r, errors.New("VPN/состояние изменилось")
	}
	before, e := readIPCategorySnapshot(ctx, c, call)
	if e != nil {
		return r, e
	}
	r.active = before.active
	var feed ipCategoryFeed
	if before.active {
		feed, e = fetch(ctx)
		if e != nil {
			return r, e
		}
		if len(feed.v4) < 3 || len(feed.v4) > ipCategoryLimit {
			return r, errors.New("неподтверждённый IP-список")
		}
		r.v6 = feed.v6
	}
	desired := map[netip.Prefix]bool{}
	for _, p := range feed.v4 {
		if !validIPCategoryPrefix(p) || desired[p] {
			return r, errors.New("неверный IP-список")
		}
		desired[p] = true
	}
	owned := map[netip.Prefix]bool{}
	var add, remove []netip.Prefix
	for _, v := range s.Owned {
		p, _ := netip.ParsePrefix(v)
		row, err := categoryExact(before, p)
		if err != nil {
			return r, err
		}
		if row == "" {
			continue
		} // no longer ours; never adopt a competing route
		owned[p] = true
		if !desired[p] {
			remove = append(remove, p)
		}
	}
	// A surprising source shrink is never permission to delete many routes.
	if before.active && len(remove) > 2 && len(remove)*3 > len(owned) {
		return r, errors.New("резкое сокращение IP-списка; маршруты сохранены")
	}
	for _, p := range feed.v4 {
		if categoryProtected(before, p, c, local) {
			return r, errors.New("IP-категория пересекается с локальными или пользовательскими настройками")
		}
		row, err := categoryExact(before, p)
		if err != nil {
			return r, err
		}
		if row == "" {
			add = append(add, p)
		} else if !owned[p] {
			r.external++
		}
	}
	if len(add)+len(remove) == 0 {
		r.owned = len(owned)
		if len(owned) != len(s.Owned) {
			s.Owned = categoryOwnedStrings(owned)
			if e = writeIPCategoryState(path, s); e != nil {
				return r, e
			}
		}
		return r, nil
	}
	if !allowed() {
		return r, errors.New("VPN/состояние изменилось")
	}
	fresh, e := readIPCategorySnapshot(ctx, c, call)
	if e != nil || !slices.Equal(before.lines, fresh.lines) {
		return r, errors.New("конфигурация изменилась до записи")
	}
	s.Pending = true
	if e = writeIPCategoryState(path, s); e != nil {
		return r, e
	}
	mutate := func(p netip.Prefix, adding bool) error {
		if !allowed() {
			return errors.New("VPN/состояние изменилось; журнал сохранён")
		}
		row, err := categoryExact(before, p)
		if err != nil {
			return err
		}
		line := ipRouteLine(p, c.NativeTunnel)
		if adding && row != "" || !adding && row == "" {
			return errors.New("исходный маршрут изменился")
		}
		if !adding {
			line = "no " + strings.TrimSuffix(line, " auto")
		}
		q, stop := context.WithTimeout(ctx, 5*time.Second)
		defer stop()
		if _, err = call(q, line); err != nil {
			return err
		}
		post, err := readIPCategorySnapshot(ctx, c, call)
		if err != nil {
			return err
		}
		next, err := categoryExact(post, p)
		if err != nil {
			return err
		}
		if adding {
			if next == "" || !slices.Equal(before.lines, withoutCategoryRow(post.lines, next)) {
				return errors.New("добавление/посторонняя конфигурация не подтверждены")
			}
		} else if next != "" || !slices.Equal(withoutCategoryRow(before.lines, row), post.lines) {
			return errors.New("удаление/посторонняя конфигурация не подтверждены")
		}
		before = post
		if adding {
			owned[p] = true
			r.added++
		} else {
			delete(owned, p)
			r.removed++
		}
		return nil
	}
	for _, p := range add {
		if e = mutate(p, true); e != nil {
			return r, e
		}
	}
	for _, p := range remove {
		if e = mutate(p, false); e != nil {
			return r, e
		}
	}
	fresh, e = readIPCategorySnapshot(ctx, c, call)
	if e != nil || !slices.Equal(before.lines, fresh.lines) || !allowed() {
		return r, errors.New("конфигурация/VPN изменились перед сохранением; журнал сохранён")
	}
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if _, e = call(q, "system configuration save"); e != nil {
		return r, e
	}
	saved, e := readIPCategorySnapshot(ctx, c, call)
	if e != nil || !slices.Equal(before.lines, saved.lines) {
		return r, errors.New("конфигурация изменилась после сохранения; владение не подтверждено")
	}
	s.Pending = false
	s.Owned = categoryOwnedStrings(owned)
	r.owned = len(owned)
	if e = writeIPCategoryState(path, s); e != nil {
		return r, e
	}
	return r, nil
}
func categoryOwnedStrings(owned map[netip.Prefix]bool) []string {
	out := make([]string, 0, len(owned))
	for p := range owned {
		out = append(out, p.String())
	}
	slices.Sort(out)
	return out
}
func categoryLocalPrefixes() ([]netip.Prefix, error) {
	ifs, e := net.Interfaces()
	if e != nil {
		return nil, e
	}
	var out []netip.Prefix
	for _, i := range ifs {
		as, e := i.Addrs()
		if e != nil {
			return nil, e
		}
		for _, a := range as {
			p, e := netip.ParsePrefix(a.String())
			if e != nil {
				return nil, e
			}
			if p.Addr().Is4() {
				out = append(out, p.Masked())
			}
		}
	}
	return out, nil
}
func runIPCategory(c configuration, ctx context.Context, client *http.Client, fetch func(context.Context) (ipCategoryFeed, error), permit func() bool) (ipCategoryResult, error) {
	var r ipCategoryResult
	lock, e := lockNativeLists(c.Runtime)
	if e != nil {
		return r, e
	}
	defer lock.Close()
	if e = retirementGuard(); e != nil {
		return r, e
	}
	local, e := categoryLocalPrefixes()
	if e != nil {
		return r, errors.New("локальные IP-адреса не подтверждены")
	}
	if fetch == nil {
		fetch = func(ctx context.Context) (ipCategoryFeed, error) { return fetchTelegramIPCategory(ctx, client) }
	}
	return syncIPCategory(ctx, c, filepath.Join(filepath.Dir(configPath()), "ip-owned.json"), func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) }, fetch, permit, local)
}

// Reuses the existing auto worker tick. No extra goroutine, ticker, cron or
// network calls for ordinary DNS events. The feed cache is ephemeral only.
type ipCategoryCadence struct{ last, next time.Time }

func (t *ipCategoryCadence) due(now time.Time) bool {
	if !t.next.IsZero() && now.Before(t.next) {
		return false
	}
	t.last = now
	t.next = now.Add(15 * time.Minute)
	return true
}
func (t *ipCategoryCadence) changed(now time.Time) {
	earliest := t.last.Add(time.Minute)
	if earliest.Before(now) {
		earliest = now
	}
	if t.next.IsZero() || earliest.Before(t.next) {
		t.next = earliest
	}
}

type ipCategoryCache struct {
	at   time.Time
	feed ipCategoryFeed
}

func (c *ipCategoryCache) get(ctx context.Context, client *http.Client) (ipCategoryFeed, error) {
	now := time.Now()
	if !c.at.IsZero() && now.Sub(c.at) >= 0 && now.Sub(c.at) < 24*time.Hour {
		return c.feed, nil
	}
	f, e := fetchTelegramIPCategory(ctx, client)
	if e == nil {
		c.feed = f
		c.at = now
	}
	return f, e
}
func ipCategoryCLI(c configuration, args []string) error {
	if len(args) != 1 || !slices.Contains([]string{"status", "sync", "release"}, args[0]) {
		return errors.New("vward ip status | sync | release")
	}
	ctx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	path := filepath.Join(filepath.Dir(configPath()), "ip-owned.json")
	if args[0] == "sync" {
		status, e := request(c, "status")
		healthy := e == nil && strings.HasSuffix(status, "VPN=true")
		client := httpClient("", fmt.Sprintf("http://127.0.0.1:%d", c.ProbePort), 5*time.Second)
		// If VPN is unavailable, an explicit sync may still remove only
		// owned routes of a now inactive category. Never add in that state.
		fetch := func(ctx context.Context) (ipCategoryFeed, error) {
			if !healthy {
				return ipCategoryFeed{}, errors.New("VPN не подтверждён; активная IP-категория сохранена")
			}
			return fetchTelegramIPCategory(ctx, client)
		}
		r, e := runIPCategory(c, ctx, client, fetch, func() bool { return ctx.Err() == nil })
		if e == nil {
			fmt.Println(r.String())
		}
		return e
	}
	lock, e := lockNativeLists(c.Runtime)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = retirementGuard(); e != nil {
		return e
	}
	s, e := readIPCategoryState(path, c.NativeTunnel)
	if e != nil {
		return e
	}
	if args[0] == "release" {
		if !s.Pending {
			return errors.New("нет незавершённой операции; владение сохранено")
		}
		// Explicit recovery: abandon uncertain ownership, never remove router routes.
		if e = writeIPCategoryState(path, ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel}); e != nil {
			return e
		}
		fmt.Println("Журнал IP освобождён; все маршруты Keenetic сохранены как внешние")
		return nil
	}
	snap, e := readIPCategorySnapshot(ctx, c, func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) })
	if e != nil {
		return e
	}
	count := 0
	for _, str := range s.Owned {
		p, _ := netip.ParsePrefix(str)
		row, e := categoryExact(snap, p)
		if e != nil {
			return e
		}
		if row != "" {
			count++
		}
	}
	fmt.Printf("IP Telegram: active=%t owned=%d pending=%t; внешние маршруты не удаляются; IPv6 не настроен\n", snap.active, count, s.Pending)
	return nil
}
