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

	"vward/internal/nativecapacity"
	"vward/internal/servicecatalog"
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

func validIPCategoryPrefix(p netip.Prefix) bool { return validCatalogPrefix(p, 16) }
func validCatalogPrefix(p netip.Prefix, minBits int) bool {
	if !p.IsValid() || !p.Addr().Is4() || p != p.Masked() || p.Bits() < minBits || !p.Addr().IsGlobalUnicast() {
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
	rawBytes  int
	active    bool
	lines     []string
	routes    []categoryRoute
	protected []netip.Prefix
	groups    map[string]*fqdnList
}

// A root may match a parent entry (e.g. "org") for overlap checks.
// Build that compact lookup once, not once for every domain on every read.
var catalogRootAncestors = func() map[string]map[string]bool {
	out := map[string]map[string]bool{}
	for _, svc := range servicecatalog.Domains {
		ancestors := out[svc.Name]
		if ancestors == nil {
			ancestors = map[string]bool{}
			out[svc.Name] = ancestors
		}
		for _, root := range strings.Fields(svc.Roots) {
			for d := root; ; {
				ancestors[d] = true
				pos := strings.IndexByte(d, '.')
				if pos < 0 {
					break
				}
				d = d[pos+1:]
			}
		}
	}
	return out
}()

func catalogDomainOverlap(d, svc string) bool {
	return servicecatalog.Host(d) == svc || catalogRootAncestors[svc][d]
}

// Select a service from an already validated, immutable native inventory.
// Writers still obtain their own authoritative snapshot under domains.lock.
func selectIPCategory(m map[string]*fqdnList, c configuration, svc string) (bool, error) {
	// Only a known actual service domain can activate the category. Auto
	// fallback is not permission to route an entire IP category.
	active, other, blocked := false, false, false
	for _, g := range m {
		// Reserved geometry-only selector never activates a service.
		if svc == "__none" {
			break
		}
		matched, overlap := false, false
		for _, d := range g.Includes {
			if servicecatalog.Host(d) == svc {
				matched, overlap = true, true
			} else if catalogRootAncestors[svc][d] {
				overlap = true
			}
		}
		for _, d := range g.Excludes {
			if catalogDomainOverlap(d, svc) {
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
		return false, fmt.Errorf("смешанные маршруты/исключения %s; IP-категория не изменена", svc)
	}
	if svc != "telegram" && svc != "__none" && active && catalogTarget(m, c, svc) == nil {
		return false, errors.New("неоднозначный профиль сервиса; IP сохранены")
	}
	return active, nil
}

func parseIPCategorySnapshot(raw string, c configuration) (ipCategorySnapshot, error) {
	return parseIPCategorySnapshotFor(raw, c, "telegram")
}
func parseIPCategorySnapshotFor(raw string, c configuration, svc string) (ipCategorySnapshot, error) {
	return parseIPCategorySnapshotMode(raw, c, svc, false)
}

func parseIPCategorySnapshotMode(raw string, c configuration, svc string, retiring bool) (ipCategorySnapshot, error) {
	s := ipCategorySnapshot{rawBytes: len(raw)}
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
	auto := lookupFQDN(m, c.AutoGroup)
	// Dry retirement uses exact owned route receipts, not an operational
	// Auto route. Shared Auto may remain attached to a foreign policy;
	// preserve it and still require an observed Auto group and full inventory.
	if auto == nil || (!retiring && !usableAuto(auto, c.AutoGroup, c.NativeTunnel)) {
		return s, errors.New("основной Auto-список не подтверждён; IP-категория сохранена")
	}
	active, e := selectIPCategory(m, c, svc)
	if e != nil {
		return s, e
	}
	s.active = active
	own := 0
	policy := false
	iface := false
	for _, line := range strings.Split(raw, "\n") {
		// Indented FQDN membership is already parsed above. Keep its exact
		// text for native readback comparison without allocating Fields.
		if len(line) > 0 && (line[0] == ' ' || line[0] == '\t') {
			member := strings.TrimLeft(line, " \t")
			if strings.HasPrefix(member, "include ") || strings.HasPrefix(member, "exclude ") {
				s.lines = append(s.lines, line)
				continue
			}
		}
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
	return readCatalogIPState(path, tun, "telegram")
}
func readCatalogIPState(path, tun, svc string) (ipCategoryState, error) {
	bounds := catalogIPBounds(svc)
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
	if e = dec.Decode(&s); e != nil || s.Schema != 1 || s.Tunnel != tun || len(s.Owned) > bounds.limit {
		return s, errors.New("неверный журнал IP-категорий")
	}
	if dec.Decode(new(any)) != io.EOF {
		return s, errors.New("неверный хвост журнала IP-категорий")
	}
	seen := map[netip.Prefix]bool{}
	var total uint64
	for _, v := range s.Owned {
		p, e := netip.ParsePrefix(v)
		if e != nil || !validCatalogPrefix(p, bounds.minBits) || p.String() != v || seen[p] {
			return s, errors.New("неверная запись владения IP-маршрутом")
		}
		for q := range seen {
			if p.Overlaps(q) {
				return s, errors.New("пересекающееся владение IP-маршрутами")
			}
		}
		total += uint64(1) << uint(32-p.Bits())
		if total > bounds.total {
			return s, errors.New("превышен объём владения IP-маршрутами")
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
	active, more                        bool
	service                             string
	added, removed, external, owned, v6 int
}

func (r ipCategoryResult) String() string {
	name := r.service
	if name == "" || name == "telegram" {
		name = "Telegram"
	}
	if !r.active {
		return fmt.Sprintf("IP %s: active=false removed=%d owned=%d; внешние маршруты сохранены", name, r.removed, r.owned)
	}
	return fmt.Sprintf("IP %s: active=%t added=%d removed=%d external=%d owned=%d IPv6_unsupported=%d more=%t", name, r.active, r.added, r.removed, r.external, r.owned, r.v6, r.more)
}
func readIPCategorySnapshot(ctx context.Context, c configuration, call ndmCall) (ipCategorySnapshot, error) {
	return readIPCategorySnapshotFor(ctx, c, call, "telegram")
}
func readIPCategorySnapshotFor(ctx context.Context, c configuration, call ndmCall, svc string) (ipCategorySnapshot, error) {
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	raw, e := call(q, "show running-config")
	if e != nil {
		return ipCategorySnapshot{}, e
	}
	return parseIPCategorySnapshotFor(raw, c, svc)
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
	return syncIPCategoryFor(ctx, c, path, call, fetch, permit, local, "telegram", nil)
}
func syncIPCategoryFor(ctx context.Context, c configuration, path string, call ndmCall, fetch func(context.Context) (ipCategoryFeed, error), permit func() bool, local []netip.Prefix, svc string, others []netip.Prefix) (ipCategoryResult, error) {
	r := ipCategoryResult{service: svc}
	bounds := catalogIPBounds(svc)
	allowed := func() bool { return ctx.Err() == nil && permit != nil && permit() }
	s, e := readCatalogIPState(path, c.NativeTunnel, svc)
	if e != nil {
		return r, e
	}
	if s.Pending {
		return r, errors.New("незавершённое изменение IP; проверка и vward ip release необходимы")
	}
	if !allowed() {
		return r, errors.New("VPN/состояние изменилось")
	}
	before, e := readIPCategorySnapshotFor(ctx, c, call, svc)
	if e != nil {
		return r, e
	}
	r.active = before.active
	var feed ipCategoryFeed
	if before.active {
		if fetch == nil {
			return r, errors.New("источник не подготовлен")
		}
		feed, e = fetch(ctx)
		if e != nil {
			return r, e
		}
		if len(feed.v4) < bounds.minCount || len(feed.v4) > bounds.limit {
			return r, errors.New("неподтверждённый IP-список")
		}
		r.v6 = feed.v6
	}
	desired := map[netip.Prefix]bool{}
	var total uint64
	for _, p := range feed.v4 {
		if !validCatalogPrefix(p, bounds.minBits) || desired[p] {
			return r, errors.New("неверный IP-список")
		}
		for q := range desired {
			if p.Overlaps(q) {
				return r, errors.New("пересекающиеся IP источника")
			}
		}
		for _, q := range others {
			if p.Overlaps(q) {
				return r, errors.New("IP принадлежит другой категории")
			}
		}
		total += uint64(1) << uint(32-p.Bits())
		if total > bounds.total {
			return r, errors.New("слишком широкий IP-список")
		}
		desired[p] = true
	}
	owned := map[netip.Prefix]bool{}
	var add, remove []netip.Prefix
	for _, v := range s.Owned {
		p, _ := netip.ParsePrefix(v)
		for _, q := range others {
			if p.Overlaps(q) {
				return r, errors.New("владение IP пересекается с другой категорией")
			}
		}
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
	// Bound startup/config writes; continuation uses the existing worker.
	if svc != "telegram" {
		var ownedTotal uint64
		for p := range owned {
			ownedTotal += uint64(1) << uint(32-p.Bits())
		}
		for _, p := range add {
			ownedTotal += uint64(1) << uint(32-p.Bits())
		}
		if len(owned)+len(add) > bounds.limit || ownedTotal > bounds.total {
			return r, errors.New("недостаточно места для безопасной замены IP-маршрутов")
		}
		const maxBatch = 10
		if len(add)+len(remove) > maxBatch {
			r.more = true
			if len(add) >= maxBatch {
				add = add[:maxBatch]
				remove = nil
			} else {
				remove = remove[:maxBatch-len(add)]
			}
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
	fresh, e := readIPCategorySnapshotFor(ctx, c, call, svc)
	if e != nil || !slices.Equal(before.lines, fresh.lines) {
		return r, errors.New("конфигурация изменилась до записи")
	}
	if len(add) > 0 {
		if e = nativecapacity.GrowthAllowed(fresh.rawBytes); e != nil {
			return r, e
		}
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
		post, err := readIPCategorySnapshotFor(ctx, c, call, svc)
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
	fresh, e = readIPCategorySnapshotFor(ctx, c, call, svc)
	if e != nil || !slices.Equal(before.lines, fresh.lines) || !allowed() {
		return r, errors.New("конфигурация/VPN изменились перед сохранением; журнал сохранён")
	}
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	defer stop()
	if _, e = call(q, "system configuration save"); e != nil {
		return r, e
	}
	saved, e := readIPCategorySnapshotFor(ctx, c, call, svc)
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

func catalogCLIRefresh(c configuration, ip, domains bool) error {
	ctx, stop := context.WithTimeout(context.Background(), 150*time.Second)
	defer stop()
	status, e := request(c, "status")
	healthy := e == nil && strings.HasSuffix(status, "VPN=true")
	client := httpClient("", fmt.Sprintf("http://127.0.0.1:%d", c.ProbePort), 5*time.Second)
	var cache catalogCache
	permit := func() bool {
		if ctx.Err() != nil {
			return false
		}
		if !healthy {
			return true
		}
		v, e := request(c, "status")
		return e == nil && v == status
	}
	r, e := runSelectiveCatalog(ctx, c, client, &cache, permit, ip, domains, healthy)
	for _, line := range r.lines {
		fmt.Println(line)
	}
	if r.more {
		fmt.Println("Обновление ограничено одной безопасной серией; продолжение при следующей проверке")
		_, _ = request(c, "ip-refresh")
	}
	if e == nil && domains && !r.changed {
		fmt.Println("Доменные списки: нет безопасных новых записей")
	}
	return e
}
func ipCategoryCLI(c configuration, args []string) error {
	if len(args) == 1 && args[0] == "ipv6-check" {
		return ipv6CheckCLI(c)
	}
	if len(args) == 1 && args[0] == "sync" {
		return catalogCLIRefresh(c, true, false)
	}
	if len(args) < 1 || len(args) > 2 || (args[0] != "status" && args[0] != "release") || len(args) == 2 && args[0] != "release" {
		return errors.New("vward ip status | sync | release [service] | ipv6-check")
	}
	ctx, stop := context.WithTimeout(context.Background(), 90*time.Second)
	defer stop()
	dir := filepath.Dir(configPath())
	lock, e := lockNativeLists(c.Runtime)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = retirementGuard(); e != nil {
		return e
	}
	if args[0] == "release" {
		svc := "telegram"
		if len(args) == 2 {
			svc = args[1]
		}
		if !slices.ContainsFunc(ipCatalogSpecs, func(s ipCatalogSpec) bool { return s.name == svc }) {
			return errors.New("неизвестная IP-категория")
		}
		path := ipCatalogStatePath(dir, svc)
		s, e := readCatalogIPState(path, c.NativeTunnel, svc)
		if e != nil {
			return e
		}
		if !s.Pending {
			return errors.New("нет незавершённой операции; владение сохранено")
		}
		if e = writeIPCategoryState(path, ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel}); e != nil {
			return e
		}
		fmt.Println("Журнал IP освобождён; все маршруты Keenetic сохранены как внешние")
		return nil
	}
	call := func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) }
	_, snap, e := readCatalogRaw(ctx, c, call)
	if e != nil {
		return e
	}
	var errs []error
	for _, spec := range ipCatalogSpecs {
		s, e := readCatalogIPState(ipCatalogStatePath(dir, spec.name), c.NativeTunnel, spec.name)
		if e != nil {
			errs = append(errs, fmt.Errorf("%s: %w", spec.name, e))
			continue
		}
		active, e := selectIPCategory(snap.groups, c, spec.name)
		if e != nil {
			errs = append(errs, fmt.Errorf("%s: %w", spec.name, e))
			continue
		}
		count := 0
		valid := true
		for _, str := range s.Owned {
			p, _ := netip.ParsePrefix(str)
			row, e := categoryExact(snap, p)
			if e != nil {
				errs = append(errs, fmt.Errorf("%s: %w", spec.name, e))
				valid = false
				break
			}
			if row != "" {
				count++
			}
		}
		if valid {
			fmt.Printf("IP %s: active=%t owned=%d pending=%t; внешние маршруты не удаляются; IPv6-категории VWARD не настроены\n", spec.name, active, count, s.Pending)
		}
	}
	return errors.Join(errs...)
}
