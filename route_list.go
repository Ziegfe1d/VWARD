package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"
	"time"
	"unicode"

	"vward/internal/nativecapacity"
	"vward/internal/servicecatalog"
)

const nativeListLimit = 300
const listsHelp = "domains sync | pending | release | list | show ID | create ID NAME [vpn|isp|none] | rename ID NAME | route ID vpn|isp|none | add ID ITEM | remove ID ITEM | exclude ID ITEM | unexclude ID ITEM | move FROM TO ITEM | edit ID OLD NEW | clear ID | delete ID"

type fqdnList struct {
	ID, Description, Target, RouteArgs string
	Includes, Excludes                 []string
	References, PolicyReferences       bool
	RouteControls                      bool
}
type ndmCall func(context.Context, string) (string, error)

func normalizeListItem(s string) (string, error) {
	// Only actual IP/CIDR candidates need netip parsing. Ordinary DNS
	// labels need no temporary parser error or split-slice allocation.
	if strings.IndexByte(s, '/') >= 0 {
		if p, e := netip.ParsePrefix(s); e == nil {
			return p.Masked().String(), nil
		}
	}
	if possibleIPLiteral(s) {
		if ip, e := netip.ParseAddr(s); e == nil && ip.Zone() == "" {
			return ip.String(), nil
		}
	}
	s = strings.TrimSuffix(strings.ToLower(s), ".")
	if !validDNSLabels(s) {
		return "", errors.New("неверный домен/IP")
	}
	return s, nil
}
func possibleIPLiteral(s string) bool {
	if strings.IndexByte(s, ':') >= 0 {
		return true
	}
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c != '.' && (c < '0' || c > '9') {
			return false
		}
	}
	return true
}
func labelArgument(s string) (string, error) {
	if s == "" || len(s) > 240 || strings.ContainsAny(s, "\"\\") {
		return "", errors.New("неверное название списка")
	}
	for _, c := range s {
		if unicode.IsControl(c) {
			return "", errors.New("неверное название списка")
		}
	}
	return `"` + s + `"`, nil
}
func parseNativeLists(raw string) (map[string]*fqdnList, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, errors.New("пустой ответ ndmc")
	}
	out := map[string]*fqdnList{}
	names := map[string]string{}
	routes := map[string]string{}
	refs := map[string]bool{} // value records a policy-scoped reference
	policy := false
	routeControls := false
	var group *fqdnList
	dns := false
	framed, recognized := false, false
	s := bufio.NewScanner(strings.NewReader(raw))
	s.Buffer(make([]byte, 4096), 1024*1024)
	for s.Scan() {
		rawLine := s.Text()
		line := strings.TrimSpace(rawLine)
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		if f[0] == "!" {
			framed = true
			group = nil
			dns = false
			policy = false
			continue
		}
		top := rawLine[0] != ' ' && rawLine[0] != '\t'
		if top {
			group = nil
			dns = false
			policy = len(f) >= 3 && f[0] == "ip" && f[1] == "policy"
			switch f[0] {
			case "object-group", "dns-proxy", "interface", "system", "ip", "user", "hostname":
				recognized = true
			}
		}
		if top && len(f) == 3 && f[0] == "object-group" && f[1] == "fqdn" {
			key := strings.ToLower(f[2])
			if _, dup := names[key]; dup {
				return nil, errors.New("повтор FQDN-группы")
			}
			names[key] = f[2]
			group = &fqdnList{ID: f[2]}
			out[f[2]] = group
			dns = false
			continue
		}
		if top && len(f) == 1 && f[0] == "dns-proxy" {
			group = nil
			dns = true
			continue
		}
		if group != nil {
			switch f[0] {
			case "description":
				group.Description = strings.Trim(strings.TrimSpace(strings.TrimPrefix(line, "description")), `"`)
				continue
			case "include", "exclude":
				if len(f) != 2 {
					return nil, errors.New("неизвестный формат FQDN-записи")
				}
				item, e := normalizeListItem(f[1])
				if e != nil {
					return nil, e
				}
				if f[0] == "include" {
					group.Includes = append(group.Includes, item)
				} else {
					group.Excludes = append(group.Excludes, item)
				}
				continue
			}
		}
		// Native rule indices refer to configuration order, not group IDs. Until
		// actual 5.2 serialization is verified, keep the configured target visible
		// but never assume route enablement or renumber native rules.
		if (dns && len(f) >= 2 && f[0] == "route" && f[1] == "rule") || (top && len(f) >= 3 && f[0] == "dns-proxy" && f[1] == "route" && f[2] == "rule") {
			routeControls = true
			continue
		}
		if dns && len(f) >= 4 && f[0] == "route" && f[1] == "object-group" {
			k := strings.ToLower(f[2])
			if _, dup := routes[k]; dup {
				return nil, errors.New("повтор FQDN-маршрута")
			}
			routes[k] = strings.Join(f[3:], " ")
			if !knownRouteArgs(f[3:]) {
				routeControls = true
			}
			continue
		}
		for i, tok := range f {
			if tok == "object-group" && i+1 < len(f) {
				j := i + 1
				if f[j] == "fqdn" && j+1 < len(f) {
					j++
				}
				k := strings.ToLower(f[j])
				refs[k] = refs[k] || policy
			}
		}
	}
	if e := s.Err(); e != nil {
		return nil, e
	}
	if !framed || !recognized || group != nil || dns || policy {
		return nil, errors.New("неполный running-config")
	}
	for k, r := range routes {
		name, ok := names[k]
		if !ok {
			return nil, errors.New("FQDN-маршрут без группы")
		}
		out[name].RouteArgs = r
		out[name].Target = strings.Fields(r)[0]
	}
	for k, scoped := range refs {
		if name, ok := names[k]; ok {
			out[name].References = true
			out[name].PolicyReferences = scoped
		}
	}
	if routeControls && len(out) == 0 {
		return nil, errors.New("неподтверждённые правила DNS-маршрутизации")
	}
	for _, g := range out {
		g.RouteControls = routeControls
	}
	return out, nil
}

// Recognize the documented interface or gateway [+ interface] form and
// auto/reject options. Unknown fields (e.g. disabled metadata) fail closed.
func knownNativeInterface(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if !safeGroup(part) {
			return false
		}
	}
	return true
}
func knownRouteArgs(f []string) bool {
	if len(f) == 0 {
		return false
	}
	i := 1
	if _, e := netip.ParseAddr(f[0]); e == nil {
		if i < len(f) && f[i] != "auto" && f[i] != "reject" {
			if !knownNativeInterface(f[i]) {
				return false
			}
			i++
		}
	} else if !knownNativeInterface(f[0]) {
		return false
	}
	if i < len(f) && f[i] == "auto" {
		i++
		if i < len(f) && f[i] == "reject" {
			i++
		}
	}
	return i == len(f)
}
func nativeScope(g *fqdnList) string {
	var parts []string
	if g.PolicyReferences {
		parts = append(parts, "политики Keenetic")
	} else if g.References {
		parts = append(parts, "внешняя настройка Keenetic")
	}
	if g.RouteControls {
		parts = append(parts, "активность/порядок DNS-маршрутов не подтверждены")
	}
	if len(parts) == 0 {
		return ""
	}
	return " | " + strings.Join(parts, "; ")
}
func readNativeLists(ctx context.Context, call ndmCall) (map[string]*fqdnList, error) {
	m, _, e := readNativeListsMeasured(ctx, call)
	return m, e
}
func readNativeListsMeasured(ctx context.Context, call ndmCall) (map[string]*fqdnList, int, error) {
	r, e := call(ctx, "show running-config")
	if e != nil {
		return nil, 0, e
	}
	m, e := parseNativeLists(r)
	return m, len(r), e
}
func lookupFQDN(m map[string]*fqdnList, id string) *fqdnList {
	for k, g := range m {
		if strings.EqualFold(id, k) {
			return g
		}
	}
	return nil
}
func routeSelector(s, tun string) (string, error) {
	switch strings.ToLower(s) {
	case "vpn":
		s = tun
	case "isp":
		s = "ISP"
	case "none":
		return "", nil
	}
	if !safeGroup(s) {
		return "", errors.New("неверный интерфейс")
	}
	return s, nil
}
func removeRouteCommand(g *fqdnList) (string, error) {
	if g.RouteArgs == "" || !safeGroup(g.ID) {
		return "", errors.New("маршрут не найден")
	}
	base := "dns-proxy no route object-group " + g.ID
	var fields []string
	for _, v := range strings.Fields(g.RouteArgs) {
		if v != "auto" && v != "reject" {
			fields = append(fields, v)
		}
	}
	// Viva KN-1913 actually rejects the group-only form for interface routes.
	// For gateway+interface remove by interface, never pass the gateway to no route.
	if len(fields) == 1 {
		if safeGroup(fields[0]) {
			return base + " " + fields[0], nil
		}
		if _, e := netip.ParseAddr(fields[0]); e == nil {
			return base, nil
		}
	}
	if len(fields) == 2 {
		if _, e := netip.ParseAddr(fields[0]); e == nil && safeGroup(fields[1]) {
			return base + " " + fields[1], nil
		}
	}
	return "", errors.New("неизвестная форма маршрута")
}
func nativeItemPrefix(s string) (netip.Prefix, bool) {
	// Ordinary FQDNs cannot be IPs. Avoid allocating parser errors for
	// every domain in large native lists. Retain netip's exact semantics
	// for IPv4, IPv6 (including zones) and CIDR.
	if strings.IndexByte(s, '/') >= 0 {
		if p, e := netip.ParsePrefix(s); e == nil {
			return p, true
		}
	} else if strings.IndexByte(s, ':') < 0 {
		for i := 0; i < len(s); i++ {
			if c := s[i]; c != '.' && (c < '0' || c > '9') {
				return netip.Prefix{}, false
			}
		}
	}
	if a, e := netip.ParseAddr(s); e == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	return netip.Prefix{}, false
}
func overlapsExcluded(g *fqdnList, item string) bool {
	p, isIP := nativeItemPrefix(item)
	for _, x := range g.Excludes {
		q, otherIP := nativeItemPrefix(x)
		if isIP && otherIP && p.Overlaps(q) {
			return true
		}
		if !isIP && !otherIP && (covers(item, x) || covers(x, item)) {
			return true
		}
	}
	return false
}

// Compare exact native semantics without depending on the serialization order
// of include/exclude entries. Duplicate counts are preserved by comparison.
func sameNativeItems(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	aa, bb := slices.Clone(a), slices.Clone(b)
	slices.Sort(aa)
	slices.Sort(bb)
	return slices.Equal(aa, bb)
}
func sameNativeMetadata(a, b *fqdnList) bool {
	return a != nil && b != nil && a.ID == b.ID && a.Description == b.Description &&
		a.RouteArgs == b.RouteArgs && a.References == b.References &&
		a.PolicyReferences == b.PolicyReferences && a.RouteControls == b.RouteControls
}
func sameNativeContents(post, before *fqdnList, includes []string) bool {
	return sameNativeMetadata(post, before) && sameNativeItems(post.Includes, includes) &&
		sameNativeItems(post.Excludes, before.Excludes)
}
func nativeAdded(entries []string, d string) []string {
	if slices.Contains(entries, d) {
		return entries
	}
	return append(slices.Clone(entries), d)
}
func manageLists(ctx context.Context, call ndmCall, tun string, args []string) (string, error) {
	if len(args) == 0 || args[0] == "help" {
		return listsHelp, nil
	}
	cmd := args[0]
	arity := map[string][]int{"list": {1}, "show": {2}, "create": {3, 4}, "rename": {3}, "route": {3}, "add": {3}, "remove": {3}, "exclude": {3}, "unexclude": {3}, "move": {4}, "edit": {4}, "clear": {2}, "delete": {2}}
	if !slices.Contains(arity[cmd], len(args)) {
		return "", errors.New(listsHelp)
	}
	m, rawBytes, e := readNativeListsMeasured(ctx, call)
	if e != nil {
		return "", e
	}
	changed := false
	sharedEdit := false
	apply := func(s string) error {
		_, e := call(ctx, s)
		if e == nil {
			changed = true
		}
		return e
	}
	refresh := func(id string) (*fqdnList, error) {
		state, e := readNativeLists(ctx, call)
		if e != nil {
			return nil, e
		}
		return lookupFQDN(state, id), nil
	}
	checked := func(id string) (*fqdnList, error) {
		g, e := refresh(id)
		if e != nil {
			return nil, e
		}
		if g == nil {
			return nil, fmt.Errorf("список %s не найден", id)
		}
		return g, nil
	}
	finish := func(s string) (string, error) {
		if changed {
			if _, e := call(ctx, "system configuration save"); e != nil {
				return "", fmt.Errorf("изменения в runtime применены; сохранение не подтверждено: %w", e)
			}
		}
		if sharedEdit {
			s += " | Общая группа: изменение затрагивает все использующие её политики/настройки Keenetic"
		}
		return s, nil
	}
	if cmd == "list" {
		keys := make([]string, 0, len(m))
		for k := range m {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		var lines []string
		for _, k := range keys {
			g := m[k]
			lines = append(lines, fmt.Sprintf("%s | %s | %s | %d/%d (+%d исключений)", g.ID, g.Description, g.Target, len(g.Includes)+len(g.Excludes), nativeListLimit, len(g.Excludes))+nativeScope(g))
		}
		return strings.Join(lines, "\n"), nil
	}
	id := args[1]
	if !safeGroup(id) {
		return "", errors.New("неверный ID списка")
	}
	g := lookupFQDN(m, id)
	if cmd == "create" {
		if g != nil {
			return "", errors.New("список уже существует")
		}
		label, e := labelArgument(args[2])
		if e != nil {
			return "", e
		}
		target := ""
		if len(args) == 4 {
			target, e = routeSelector(args[3], tun)
			if e != nil {
				return "", e
			}
		}
		if target != "" {
			for _, existing := range m {
				if existing.RouteControls {
					return "", errors.New("активность/порядок DNS-маршрутов не подтверждены; маршруты не изменены")
				}
			}
		}
		if e = nativecapacity.GrowthAllowed(rawBytes); e != nil {
			return "", e
		}
		if e = apply("object-group fqdn " + id); e != nil {
			return "", e
		}
		created, e := checked(id)
		if e != nil {
			return "", e
		}
		if created.Description != "" || created.RouteArgs != "" || created.References || target != "" && created.RouteControls ||
			len(created.Includes)+len(created.Excludes) != 0 {
			return "", errors.New("создание не подтверждено: ID уже занят")
		}
		if e = apply("object-group fqdn " + id + " description " + label); e != nil {
			return "", e
		}
		named, e := checked(id)
		if e != nil {
			return "", e
		}
		if named.Description != args[2] || named.RouteArgs != "" || named.References || target != "" && named.RouteControls ||
			len(named.Includes)+len(named.Excludes) != 0 {
			return "", errors.New("создание не подтверждено: список изменился")
		}
		if target != "" {
			if e = apply("dns-proxy route object-group " + id + " " + target + " auto"); e != nil {
				return "", e
			}
		}
		g, e = checked(id)
		if e != nil {
			return "", e
		}
		expectedRoute := ""
		if target != "" {
			expectedRoute = target + " auto"
		}
		if g.Description != args[2] || !strings.EqualFold(g.RouteArgs, expectedRoute) ||
			g.References || target != "" && g.RouteControls || len(g.Includes)+len(g.Excludes) != 0 {
			return "", errors.New("создание списка не подтверждено")
		}
		return finish("Создан: " + id)
	}
	if g == nil {
		return "", errors.New("список не найден")
	}
	id = g.ID
	sharedEdit = g.References && cmd != "show"
	if cmd == "route" && (g.References || g.RouteControls) || cmd == "delete" && g.RouteControls {
		return "", errors.New("внешние ссылки или активность DNS-маршрута не подтверждены; маршруты не изменены")
	}
	setItem := func(group *fqdnList, item string, exclude, add bool) error {
		collection := group.Includes
		action := "include"
		if exclude {
			collection = group.Excludes
			action = "exclude"
		}
		have := slices.Contains(collection, item)
		if have == add {
			return nil
		}
		if add && len(group.Includes)+len(group.Excludes) >= nativeListLimit {
			return errors.New("лимит 300 записей")
		}
		prefix := ""
		if !add {
			prefix = "no "
		}
		if e := apply(prefix + "object-group fqdn " + group.ID + " " + action + " " + item); e != nil {
			return e
		}
		post, e := checked(group.ID)
		if e != nil {
			return e
		}
		v := post.Includes
		if exclude {
			v = post.Excludes
		}
		if slices.Contains(v, item) != add {
			return errors.New("изменение списка не подтверждено")
		}
		return nil
	}
	switch cmd {
	case "show":
		return fmt.Sprintf("%s | %s | %s\ninclude: %s\nexclude: %s", id, g.Description, g.RouteArgs+nativeScope(g), strings.Join(g.Includes, "\ninclude: "), strings.Join(g.Excludes, "\nexclude: ")), nil
	case "rename":
		label, e := labelArgument(args[2])
		if e != nil {
			return "", e
		}
		if g.Description == args[2] {
			return "Без изменений", nil
		}
		if len(args[2]) > len(g.Description) {
			if e = nativecapacity.GrowthAllowed(rawBytes); e != nil {
				return "", e
			}
		}
		if e = apply("object-group fqdn " + id + " description " + label); e != nil {
			return "", e
		}
		post, e := checked(id)
		if e != nil {
			return "", e
		}
		if post.Description != args[2] {
			return "", errors.New("название не подтверждено")
		}
		return finish("Переименован: " + id)
	case "route":
		target, e := routeSelector(args[2], tun)
		if e != nil {
			return "", e
		}
		if strings.EqualFold(g.Target, target) {
			return "Без изменений", nil
		}
		expected := ""
		if target == "" {
			c, e := removeRouteCommand(g)
			if e != nil {
				return "", e
			}
			if e = apply(c); e != nil {
				return "", e
			}
		} else {
			opts := " auto"
			if slices.Contains(strings.Fields(g.RouteArgs), "reject") {
				opts += " reject"
			}
			expected = target + opts
			if len(expected) > len(g.RouteArgs) {
				if e = nativecapacity.GrowthAllowed(rawBytes); e != nil {
					return "", e
				}
			}
			if e = apply("dns-proxy route object-group " + id + " " + expected); e != nil {
				return "", e
			}
		}
		post, e := checked(id)
		if e != nil {
			return "", e
		}
		if !strings.EqualFold(post.RouteArgs, expected) {
			return "", errors.New("маршрут или его параметры не подтверждены")
		}
		return finish("Маршрут изменён: " + id)
	case "add", "remove", "exclude", "unexclude":
		item, e := normalizeListItem(args[2])
		if e != nil {
			return "", e
		}
		if cmd == "add" && !slices.Contains(g.Includes, item) || cmd == "exclude" && !slices.Contains(g.Excludes, item) {
			if e = nativecapacity.GrowthAllowed(rawBytes); e != nil {
				return "", e
			}
		}
		if e = setItem(g, item, cmd == "exclude" || cmd == "unexclude", cmd == "add" || cmd == "exclude"); e != nil {
			return "", e
		}
		return finish("Список: " + id)
	case "move", "edit":
		dest := g
		oldRaw, newRaw := args[2], args[3]
		if cmd == "move" {
			if !safeGroup(args[2]) {
				return "", errors.New("неверный ID назначения")
			}
			dest = lookupFQDN(m, args[2])
			if dest == nil {
				return "", errors.New("список назначения не найден")
			}
			sharedEdit = sharedEdit || dest.References
			oldRaw = args[3]
			newRaw = oldRaw
		}
		old, e := normalizeListItem(oldRaw)
		if e != nil {
			return "", e
		}
		next, e := normalizeListItem(newRaw)
		if e != nil {
			return "", e
		}
		if !slices.Contains(g.Includes, old) {
			return "", errors.New("запись в исходном списке не найдена")
		}
		if g.ID == dest.ID && old == next {
			return "Без изменений", nil
		}
		if overlapsExcluded(dest, next) {
			return "", errors.New("запись пересекается с исключением целевого списка")
		}
		if !slices.Contains(dest.Includes, next) {
			if e = nativecapacity.GrowthAllowed(rawBytes); e != nil {
				return "", e
			}
		}
		if g.ID == dest.ID && !slices.Contains(dest.Includes, next) && len(g.Includes)+len(g.Excludes) >= nativeListLimit {
			// At capacity, only the exact old entry may be temporarily removed.
			removed := withoutAutoEntry(g.Includes, old)
			removeErr := setItem(g, old, false, false)
			current, re := checked(id)
			if re != nil {
				return "", fmt.Errorf("замена не подтверждена; новое состояние не прочитано: %w", re)
			}
			if !sameNativeContents(current, g, removed) {
				return "", errors.New("замена не подтверждена; исходное состояние изменилось")
			}
			restore := func(post *fqdnList) error {
				if !sameNativeContents(post, g, removed) {
					return errors.New("состояние изменилось")
				}
				if re := setItem(post, old, false, true); re != nil {
					return re
				}
				restored, re := checked(id)
				if re != nil {
					return re
				}
				if !sameNativeContents(restored, g, g.Includes) {
					return errors.New("восстановление не подтверждено")
				}
				return nil
			}
			if removeErr != nil {
				if re = restore(current); re != nil {
					return "", fmt.Errorf("удаление не подтверждено; восстановление: %w", re)
				}
				return "", fmt.Errorf("удаление не подтверждено; старая запись восстановлена: %w", removeErr)
			}
			addErr := setItem(current, next, false, true)
			post, re := checked(id)
			if re != nil {
				return "", fmt.Errorf("замена не подтверждена; восстановление не проверено: %w", re)
			}
			if sameNativeContents(post, g, nativeAdded(removed, next)) {
				return finish("Запись заменена")
			}
			if re = restore(post); re != nil {
				return "", fmt.Errorf("замена не подтверждена; восстановление: %w", re)
			}
			if addErr != nil {
				return "", fmt.Errorf("замена не удалась; старая запись восстановлена: %w", addErr)
			}
			return "", errors.New("замена не подтверждена; старая запись восстановлена")
		}
		if e = setItem(dest, next, false, true); e != nil {
			return "", e
		}
		postDest, e := checked(dest.ID)
		if e != nil {
			return "", e
		}
		if !sameNativeContents(postDest, dest, nativeAdded(dest.Includes, next)) || overlapsExcluded(postDest, next) {
			return "", errors.New("назначение не подтверждено; исходная запись не удалена")
		}
		orig, e := checked(id)
		if e != nil {
			return "", e
		}
		expectedOrig := g
		if id == dest.ID {
			expectedOrig = postDest
		}
		if !sameNativeContents(orig, expectedOrig, expectedOrig.Includes) {
			return "", errors.New("исходный список изменился; запись не удалена")
		}
		removed := withoutAutoEntry(orig.Includes, old)
		removeErr := setItem(orig, old, false, false)
		// Even after a lost ACK, retry only observation, not the destructive
		// removal. Compensation requires exact metadata/membership of both
		// groups, including any external policy references and exclusions.
		final, re := readNativeLists(ctx, call)
		if re != nil && ctx.Err() == nil {
			final, re = readNativeLists(ctx, call)
		}
		if re != nil {
			return "", fmt.Errorf("итоговый перенос не подтверждён: %w", re)
		}
		srcFinal, destFinal := lookupFQDN(final, id), lookupFQDN(final, dest.ID)
		if id == dest.ID {
			if removeErr == nil && sameNativeContents(srcFinal, orig, removed) {
				return finish("Запись заменена")
			}
		} else if removeErr == nil && sameNativeContents(srcFinal, orig, removed) &&
			sameNativeContents(destFinal, postDest, postDest.Includes) && !overlapsExcluded(destFinal, next) {
			return finish("Запись перенесена")
		}
		canRestore := false
		if id == dest.ID {
			canRestore = sameNativeContents(srcFinal, orig, withoutAutoEntry(removed, next))
		} else {
			canRestore = sameNativeContents(srcFinal, orig, removed) &&
				sameNativeContents(destFinal, postDest, withoutAutoEntry(postDest.Includes, next))
		}
		if canRestore && !slices.Contains(srcFinal.Includes, old) {
			if re = setItem(srcFinal, old, false, true); re != nil {
				return "", fmt.Errorf("перенос не подтверждён; восстановление исходной записи: %w", re)
			}
			restored, re := checked(id)
			if re != nil || !sameNativeContents(restored, orig, nativeAdded(srcFinal.Includes, old)) {
				return "", errors.New("перенос не подтверждён; восстановление не подтверждено")
			}
			return "", errors.New("перенос не подтверждён; исходная запись восстановлена")
		}
		return "", errors.New("перенос не подтверждён; исходный список повторно проверен")

	case "clear":
		if len(g.Includes) > 0 {
			if e = apply("no object-group fqdn " + id + " include"); e != nil {
				return "", e
			}
		}
		if len(g.Excludes) > 0 {
			if e = apply("no object-group fqdn " + id + " exclude"); e != nil {
				return "", e
			}
		}
		post, e := checked(id)
		if e != nil {
			return "", e
		}
		if len(post.Includes)+len(post.Excludes) != 0 || post.RouteArgs != g.RouteArgs || post.Description != g.Description {
			return "", errors.New("очистка не подтверждена")
		}
		return finish("Очищен: " + id)
	case "delete":
		if g.References {
			return "", errors.New("список используется другой настройкой Keenetic")
		}
		if g.RouteArgs != "" {
			c, e := removeRouteCommand(g)
			if e != nil {
				return "", e
			}
			if e = apply(c); e != nil {
				return "", e
			}
			post, e := checked(id)
			if e != nil {
				return "", e
			}
			if post.RouteArgs != "" || post.References || post.RouteControls || post.Description != g.Description || !slices.Equal(post.Includes, g.Includes) || !slices.Equal(post.Excludes, g.Excludes) {
				return "", errors.New("отвязка маршрута не подтверждена")
			}
		}
		// Restore only the exact group we detached, never a competing change
		// or a missing group after a lost acknowledgement.
		restore := func(post *fqdnList) error {
			if g.RouteArgs == "" || post == nil || post.RouteArgs != "" ||
				post.References || post.RouteControls || post.Description != g.Description ||
				!slices.Equal(post.Includes, g.Includes) || !slices.Equal(post.Excludes, g.Excludes) {
				return errors.New("исходный маршрут не восстановлен: состояние изменилось")
			}
			if _, re := call(ctx, "dns-proxy route object-group "+id+" "+g.RouteArgs); re != nil {
				return re
			}
			p, re := checked(id)
			if re != nil {
				return re
			}
			if p.RouteArgs != g.RouteArgs || p.References || p.RouteControls || p.Description != g.Description ||
				!slices.Equal(p.Includes, g.Includes) || !slices.Equal(p.Excludes, g.Excludes) {
				return errors.New("восстановление маршрута не подтверждено")
			}
			return nil
		}
		if e = apply("no object-group fqdn " + id); e != nil {
			if g.RouteArgs != "" {
				post, re := refresh(id)
				if re == nil {
					re = restore(post)
				}
				if re != nil {
					return "", fmt.Errorf("удаление не подтверждено; восстановление не подтверждено: %w", re)
				}
			}
			return "", e
		}
		post, e := refresh(id)
		if e != nil {
			return "", e
		}
		if post != nil {
			if g.RouteArgs != "" {
				if re := restore(post); re != nil {
					return "", fmt.Errorf("удаление не подтверждено; восстановление не подтверждено: %w", re)
				}
			}
			return "", errors.New("удаление списка не подтверждено")
		}
		return finish("Удалён: " + id)
	}
	return "", errors.New(listsHelp)
}

// A single lock shared by CLI edits and the existing auto-append. The daemon
// takes it non-blocking, so a bulk edit cannot suspend VPN health checks.
func lockNativeLists(runtime string) (*os.File, error) {
	if e := privateRuntime(runtime, true); e != nil {
		return nil, e
	}
	f, e := runtimeFile(filepath.Join(runtime, "domains.lock"), os.O_CREATE|os.O_RDWR)
	if e != nil {
		return nil, e
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, errors.New("списки заняты")
	}
	return f, nil
}

// Only manual changes to reserved Auto groups can transfer ownership of
// an automatically inserted entry. Other native list edits do not invalidate
// the Auto receipt inventory.
func manualTouchesAuto(cmd, base string) bool {
	f := strings.Fields(cmd)
	for i, v := range f {
		if v == "object-group" && i+1 < len(f) {
			j := i + 1
			if f[j] == "fqdn" {
				j++
			}
			return j < len(f) && autoNumber(f[j], base) > 0
		}
	}
	return false
}
func domainsCLI(c configuration, args []string) error {
	if len(args) == 1 && args[0] == "sync" {
		return catalogCLIRefresh(c, false, true)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	lock, e := lockNativeLists(c.Runtime)
	if e != nil {
		return e
	}
	defer lock.Close()
	if e = retirementGuard(); e != nil {
		return e
	}
	if len(args) == 1 && (args[0] == "pending" || args[0] == "release") {
		return catalogPendingCLI(args[0] == "release")
	}
	if len(args) > 0 && (args[0] == "list" || args[0] == "show") {
		if e := catalogMutationGuard(c); e != nil {
			fmt.Fprintln(os.Stderr, e)
		}
	}
	if len(args) > 0 && args[0] != "list" && args[0] != "show" && args[0] != "help" {
		if e = catalogMutationGuard(c); e != nil {
			return e
		}
	}
	epochRotated := false
	txn := nativeListTxn{origin: "native-manual"}
	s, e := manageLists(ctx, func(ctx context.Context, cmd string) (string, error) {
		if !epochRotated && manualTouchesAuto(cmd, c.AutoGroup) {
			if e := rotateManualEpoch(filepath.Join(filepath.Dir(configPath()), "auto-seen.json")); e != nil {
				return "", fmt.Errorf("ручное изменение не начато: подтверждение владения Auto недоступно: %w", e)
			}
			epochRotated = true
		}
		return txn.call(ctx, cmd, func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) })
	}, c.NativeTunnel, args)
	e = txn.finish(e)
	if e == nil {
		fmt.Println(s)
		if txn.saved {
			_ = lock.Close()
			// The auto worker already observes native state periodically.
			// A successful CLI change asks it to check earlier, without
			// waiting on DNS/IP network work or adding another process.
			if conn, err := net.DialTimeout("unix", socketPath(c), 100*time.Millisecond); err == nil {
				_ = conn.SetDeadline(time.Now().Add(150 * time.Millisecond))
				_, _ = fmt.Fprintln(conn, "ip-refresh")
				// Control sends a reply only while the client is still open.
				var b [64]byte
				_, _ = conn.Read(b[:])
				_ = conn.Close()
			}
		}
	}
	return e
}

func listService(g *fqdnList) string {
	d, i := servicecatalog.Label(g.Description), servicecatalog.Label(g.ID)
	if d != "" {
		if i != "" && i != d {
			return ""
		}
		return d
	}
	if strings.TrimSpace(g.Description) == "" {
		return i
	}
	return ""
}
