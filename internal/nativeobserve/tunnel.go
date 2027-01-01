// Package nativeobserve contains the existing pure IPv4 tunnel conflict
// parser. Callers supply snapshots; it never discovers interfaces or accesses
// native state, configuration files, services, or the network.
package nativeobserve

import (
	"bufio"
	"encoding/binary"
	"net"
	"net/netip"
	"strconv"
	"strings"
)

// LocalInterface describes supplied local interface prefixes only.
type LocalInterface struct {
	Name string
	Prefixes []netip.Prefix
}

// TunnelInput carries only the fields used by the existing parser.
type TunnelInput struct {
	Raw, NativeName, LocalName string
	Local []LocalInterface
}

// TunnelResult is a checked IPv4 configuration-conflict result, not a
// measured client path, ownership grant, or actual VPN connectivity.
type TunnelResult struct {
	Conflict, Warning string
	Checked bool
}

func SafeGroup(g string) bool {
	if len(g) == 0 || len(g) > 64 {
		return false
	}
	for _, c := range g {
		if !(c >= 'A' && c <= 'Z' || c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func KnownNativeInterface(name string) bool {
	for _, part := range strings.Split(name, "/") {
		if !SafeGroup(part) {
			return false
		}
	}
	return true
}

type tunnelRange struct{ lo, hi uint64 }

func tunnelIPv4(a netip.Addr) (uint64, bool) {
	if !a.Is4() {
		return 0, false
	}
	b := a.As4()
	return uint64(binary.BigEndian.Uint32(b[:])), true
}
func tunnelPrefixRange(p netip.Prefix) (tunnelRange, bool) {
	if !p.IsValid() || !p.Addr().Is4() {
		return tunnelRange{}, false
	}
	lo, _ := tunnelIPv4(p.Masked().Addr())
	return tunnelRange{lo, lo + (uint64(1) << uint(32-p.Bits())) - 1}, true
}
func (r tunnelRange) overlaps(q tunnelRange) bool { return r.lo <= q.hi && q.lo <= r.hi }
func tunnelMask(s string) (int, bool) {
	if strings.HasPrefix(s, "/") {
		n, e := strconv.Atoi(s[1:])
		return n, e == nil && n >= 0 && n <= 32
	}
	a, e := netip.ParseAddr(s)
	if e != nil || !a.Is4() {
		return 0, false
	}
	b := a.As4()
	bits, total := net.IPMask(b[:]).Size()
	return bits, total == 32
}

// Documented 5.2 IPv4 destination: CIDR, address/mask, or host route. The
// returned count isolates the explicit route target from the destination.
func TunnelPrefix(f []string, host bool) (netip.Prefix, int) {
	if len(f) == 0 || f[0] == "default" {
		return netip.Prefix{}, 0
	}
	if p, e := netip.ParsePrefix(f[0]); e == nil {
		if p.Addr().Is4() {
			return p, 1
		}
		return netip.Prefix{}, 0
	}
	a, e := netip.ParseAddr(f[0])
	if e != nil || !a.Is4() {
		return netip.Prefix{}, 0
	}
	if len(f) > 1 {
		if n, ok := tunnelMask(f[1]); ok {
			return netip.PrefixFrom(a, n), 2
		}
	}
	if host {
		return netip.PrefixFrom(a, 32), 1
	}
	return netip.Prefix{}, 0
}
func tunnelPool(f []string, defaultSize uint64) (tunnelRange, bool) {
	if len(f) == 0 {
		return tunnelRange{}, false
	}
	a, e := netip.ParseAddr(f[0])
	if e != nil {
		return tunnelRange{}, false
	}
	lo, ok := tunnelIPv4(a)
	if !ok {
		return tunnelRange{}, false
	}
	hi := lo + defaultSize - 1
	if len(f) > 1 {
		if n, e := strconv.ParseUint(f[1], 10, 32); e == nil && n > 0 {
			hi = lo + n - 1
		} else if a, e := netip.ParseAddr(f[1]); e == nil {
			if n, ok := tunnelIPv4(a); ok {
				hi = n
			} else {
				return tunnelRange{}, false
			}
		} else {
			return tunnelRange{}, false
		}
	}
	if hi < lo || hi > 1<<32-1 {
		return tunnelRange{}, false
	}
	return tunnelRange{lo, hi}, true
}
func TunnelName(s string) string { return strings.Trim(s, `"`) }
func InspectNativeTunnel(in TunnelInput) TunnelResult {
	raw := in.Raw
	local := in.Local
	unknown := TunnelResult{Warning: "принадлежность/IPv4 интерфейса VWARD не подтверждены"}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	if !SafeGroup(in.NativeName) || in.LocalName == "" || strings.ContainsAny(raw, "\x00\r") {
		return unknown
	}
	// ndmc on KeeneticOS 5.2.2 emits an isolated terminal erase-to-end
	// sequence after the final frame. Strip only that exact suffix; any
	// other escape still makes the snapshot unverified.
	raw = strings.TrimSuffix(strings.TrimRight(raw, "\n"), "\n\x1b[K")
	if strings.Contains(raw, "\x1b") {
		return TunnelResult{Warning: "неподтверждённый управляющий символ running-config; конфликты не проверены"}
	}
	lines := strings.Split(strings.TrimSpace(raw), "\n")
	if len(lines) < 2 || lines[len(lines)-1] != "!" {
		return TunnelResult{Warning: "неполный running-config; конфликты не проверены"}
	}
	ownName := in.NativeName
	var own []netip.Prefix
	var foreign, ambiguous []tunnelRange
	type routeCandidate struct {
		r      tunnelRange
		target string
	}
	var routes []routeCandidate
	// Distinguish physical IDs and aliases observed in this snapshot.
	nativeNames := map[string]uint8{}
	count, desc, security, up, mss := 0, 0, false, false, false
	iface, server := "", ""
	policy, dhcp := false, false
	var duplicate, unverified bool
	addPrefix := func(p netip.Prefix, skipDefault bool) {
		if r, ok := tunnelPrefixRange(p); ok && (!skipDefault || p.Bits() != 0) {
			foreign = append(foreign, r)
		}
	}
	addPool := func(f []string, n uint64) {
		if r, ok := tunnelPool(f, n); ok {
			foreign = append(foreign, r)
		}
	}
	poolSize := func(s string) uint64 {
		switch s {
		case "sstp-server":
			return 10
		}
		return 1
	}
	isServer := func(s string) bool { return s == "sstp-server" || s == "vpn-server" || s == "oc-server" }
	addRoute := func(f []string) {
		p, n := TunnelPrefix(f, true)
		r, ok := tunnelPrefixRange(p)
		if !ok || p.Bits() == 0 {
			return
		}
		// Skip optional IP gateway, then use an explicit interface token. A
		// gateway-only route is not proof of a foreign interface.
		if n < len(f) {
			if a, e := netip.ParseAddr(f[n]); e == nil && a.Is4() {
				n++
			}
		}
		target := ""
		if n < len(f) && KnownNativeInterface(TunnelName(f[n])) && f[n] != "auto" && f[n] != "reject" {
			// A bare integer may be the optional metric, not an interface.
			if _, e := strconv.ParseUint(f[n], 10, 32); e != nil {
				target = strings.ToLower(TunnelName(f[n]))
			}
		}
		routes = append(routes, routeCandidate{r, target})
	}
	scan := bufio.NewScanner(strings.NewReader(raw))
	scan.Buffer(make([]byte, 4096), 1024*1024)
	for scan.Scan() {
		line := scan.Text()
		f := strings.Fields(line)
		if len(f) == 0 {
			continue
		}
		top := line[0] != ' ' && line[0] != '\t'
		if top {
			iface, server = "", ""
			policy, dhcp = false, false
			if f[0] == "interface" && len(f) >= 2 {
				iface = TunnelName(f[1])
				tag := uint8(2)
				if strings.EqualFold(iface, ownName) {
					tag = 1
					count++
					if count > 1 {
						duplicate = true
					}
					if iface != ownName || len(f) != 2 {
						unverified = true
					}
				}
				nativeNames[strings.ToLower(iface)] |= tag
			}
			if isServer(f[0]) && len(f) == 1 {
				server = f[0]
			}
			policy = len(f) == 3 && f[0] == "ip" && f[1] == "policy"
			dhcp = len(f) == 4 && f[0] == "ip" && f[1] == "dhcp" && f[2] == "pool"
		}
		ownIface := strings.EqualFold(iface, ownName)
		if !top && iface != "" {
			if len(f) == 2 && f[0] == "rename" {
				alias := strings.ToLower(TunnelName(f[1]))
				tag := uint8(2)
				if ownIface {
					tag = 1
				} else if strings.EqualFold(alias, ownName) {
					duplicate = true
				}
				nativeNames[alias] |= tag
			}
			if len(f) >= 3 && f[0] == "ip" && (f[1] == "address" || f[1] == "alias") {
				p, _ := TunnelPrefix(f[2:], false)
				if ownIface {
					if p.IsValid() {
						own = append(own, p)
					}
				} else {
					addPrefix(p, false)
				}
			}
			if !ownIface && f[0] == "allow-ips" {
				p, _ := TunnelPrefix(f[1:], false)
				addPrefix(p, true)
			}
			if ownIface {
				switch f[0] {
				case "description":
					if len(f) == 2 && TunnelName(f[1]) == "VWARD" {
						desc++
					}
				case "security-level":
					security = len(f) == 2 && f[1] == "public"
				case "up":
					up = true
				case "down":
					up = false
				case "ip":
					if len(f) == 4 && f[1] == "tcp" && f[2] == "adjust-mss" && f[3] == "pmtu" {
						mss = true
					}
				}
			}
		}
		if len(f) >= 3 && f[0] == "ip" && f[1] == "route" {
			addRoute(f[2:])
		}
		if !top && policy && f[0] == "route" {
			addRoute(f[1:])
		}
		if len(f) >= 5 && f[0] == "ip" && f[1] == "policy" && f[3] == "route" {
			addRoute(f[4:])
		}
		if server != "" && !top {
			switch f[0] {
			case "pool-range":
				addPool(f[1:], poolSize(server))
				if server == "vpn-server" && len(f) == 2 {
					if r, ok := tunnelPool(f[1:], 64); ok {
						ambiguous = append(ambiguous, r)
					}
				}
			case "static-ip":
				p, _ := TunnelPrefix(f[len(f)-1:], true)
				addPrefix(p, false)
			}
		}
		if len(f) >= 3 && isServer(f[0]) {
			switch f[1] {
			case "pool-range":
				addPool(f[2:], poolSize(f[0]))
				if f[0] == "vpn-server" && len(f) == 3 {
					if r, ok := tunnelPool(f[2:], 64); ok {
						ambiguous = append(ambiguous, r)
					}
				}
			case "static-ip":
				p, _ := TunnelPrefix(f[len(f)-1:], true)
				addPrefix(p, false)
			}
		}
		if len(f) >= 3 && (f[0] == "l2tp-server" || f[0] == "virtual-ip") {
			switch f[1] {
			case "range":
				addPool(f[2:], 1)
			case "static-ip":
				p, _ := TunnelPrefix(f[len(f)-1:], true)
				addPrefix(p, false)
			}
		}
		if dhcp && !top && f[0] == "range" {
			addPool(f[1:], 1)
		}
	}
	if scan.Err() != nil {
		return TunnelResult{Warning: "running-config не прочитан полностью"}
	}
	if duplicate {
		return TunnelResult{Conflict: "имя/псевдоним интерфейса VWARD неоднозначен"}
	}
	if count != 1 || len(own) == 0 {
		return unknown
	}
	for _, q := range routes {
		switch nativeNames[q.target] {
		case 1: // known own interface/alias; preserve
		case 2:
			foreign = append(foreign, q.r)
		default:
			ambiguous = append(ambiguous, q.r)
		}
	}
	for _, i := range local {
		if i.Name == in.LocalName {
			continue
		}
		for _, p := range i.Prefixes {
			addPrefix(p, false)
		}
	}
	for _, p := range own {
		r, ok := tunnelPrefixRange(p)
		if !ok || p.Bits() == 0 {
			continue
		}
		for _, q := range foreign {
			if r.overlaps(q) {
				return TunnelResult{Conflict: "другая IPv4-подсеть, маршрут или пул пересекает подсеть VWARD"}
			}
		}
		for _, q := range ambiguous {
			if r.overlaps(q) {
				unknown.Warning = "неподтверждённое направление маршрута или размер пула пересекает подсеть VWARD"
				return unknown
			}
		}
	}
	if own[0].Bits() == 0 {
		return unknown
	}
	if desc != 1 || !security || !up || !mss || len(own) != 1 || own[0] != netip.MustParsePrefix("198.18.0.1/30") || unverified {
		return TunnelResult{Checked: true, Warning: "принадлежность существующего интерфейса VWARD не подтверждена"}
	}
	return TunnelResult{Checked: true}
}
