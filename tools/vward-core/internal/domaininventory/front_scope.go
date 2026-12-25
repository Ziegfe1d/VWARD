package domaininventory

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"sort"
	"strconv"
	"strings"
)

// One-query projection only. These rows grant no ownership or right to delete
// a native setting. Every scoped row is retained in the complete observation.
type frontScopedRow struct{ endpoint, domain, iface string }
type frontScopedDNS struct {
	dhcp   frontDHCP
	scoped map[frontScopedRow]bool
	digest string
	query  string
}

func frontDomainOverlap(a, b string) bool {
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}
func frontScopeNameOK(q string) bool {
	if !hostOK(q) {
		return false
	}
	for _, s := range []string{"localhost", "local", "lan", "internal", "arpa", "invalid", "test", "example"} {
		if q == s || strings.HasSuffix(q, "."+s) {
			return false
		}
	}
	return true
}
func scopedEndpoint(raw, port string) (string, bool) {
	ip, e := netip.ParseAddr(raw)
	if e != nil || !ip.Is4() || !ip.IsGlobalUnicast() && !ip.IsLoopback() || ip.String() != raw {
		return "", false
	}
	if port == "" {
		port = "53"
	}
	p, e := strconv.ParseUint(port, 10, 16)
	if e != nil || p == 0 || strconv.FormatUint(p, 10) != port {
		return "", false
	}
	return netip.AddrPortFrom(ip, uint16(p)).String(), true
}
func parseFrontScopedDNS(raw, q string) (frontScopedDNS, error) {
	no := errors.New("single-query DNS inventory unverified")
	if !frontScopeNameOK(q) || !strings.HasSuffix(raw, "\n") || len(raw) > maxBytes {
		return frontScopedDNS{}, no
	}
	rows, e := parseFrontDNSRows(raw, 256)
	if e != nil {
		return frontScopedDNS{}, no
	}
	result := frontScopedDNS{scoped: map[frontScopedRow]bool{}, query: q}
	var dhcp []map[string]string
	var canon []string
	priorities := map[string]uint64{}
	for _, r := range rows {
		// The documented row fields distinguish an interface scope from an
		// ordinary resolver. Missing domain/interface is not evidence of empty.
		for _, key := range []string{"address", "domain", "global", "service", "interface"} {
			if _, ok := r[key]; !ok {
				return frontScopedDNS{}, no
			}
		}
		iface, domain, service := r["interface"], r["domain"], r["service"]
		g, e := strconv.ParseUint(r["global"], 10, 32)
		if e != nil || strconv.FormatUint(g, 10) != r["global"] {
			return frontScopedDNS{}, no
		}
		ep, ok := scopedEndpoint(r["address"], r["port"])
		if !ok {
			return frontScopedDNS{}, no
		}
		canon = append(canon, fmt.Sprintf("%s\t%s\t%s\t%d\t%s", ep, domain, iface, g, service))
		if domain == "" {
			if iface == "" || service != "Dhcp::Client-"+iface || g == 0 {
				return frontScopedDNS{}, no
			}
			if prev, ok := priorities[iface]; ok && prev != g {
				return frontScopedDNS{}, no
			}
			priorities[iface] = g
			dhcp = append(dhcp, r)
			continue
		}
		if !hostOK(domain) || frontDomainOverlap(domain, q) {
			return frontScopedDNS{}, no
		}
		switch {
		case service == "Dns::Manager" && iface == "" && g == 0:
		case iface != "" && frontSegment.MatchString(iface) && service == "Dns::InterfaceSpecific-"+iface && g != 0:
			ap, _ := netip.ParseAddrPort(ep)
			if ap.Port() != 53 || ap.Addr().IsPrivate() || ap.Addr().IsLoopback() {
				return frontScopedDNS{}, no
			}
		default:
			return frontScopedDNS{}, no
		}
		key := frontScopedRow{ep, domain, iface}
		if result.scoped[key] {
			return frontScopedDNS{}, no
		}
		result.scoped[key] = true
	}
	if len(dhcp) == 0 || len(dhcp) > 2 {
		return frontScopedDNS{}, no
	}
	result.dhcp, e = frontDHCPFromRows(dhcp)
	if e != nil {
		return frontScopedDNS{}, no
	}
	// Interface-specific scoped endpoints are proven only on the same observed
	// ordinary WAN with the same priority, not an unknown or protected exit.
	for _, r := range rows {
		if r["domain"] != "" && r["interface"] != "" {
			g, _ := strconv.ParseUint(r["global"], 10, 32)
			if r["interface"] != result.dhcp.iface || g != priorities[result.dhcp.iface] {
				return frontScopedDNS{}, no
			}
		}
	}
	sort.Strings(canon)
	for i := 1; i < len(canon); i++ {
		if canon[i] == canon[i-1] {
			return frontScopedDNS{}, no
		}
	}
	result.digest = fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(canon, "\n"))))
	return result, nil
}
func readFrontScopedDNS(ctx context.Context, q string) (frontScopedDNS, error) {
	raw, e := readFrontNameServers(ctx)
	if e != nil {
		return frontScopedDNS{}, e
	}
	return parseFrontScopedDNS(raw, q)
}

// Cross-check each explicit config row against the fresh effective native
// inventory. Extra observed runtime/vendor scopes are permitted only after
// their exact known shape and disjoint domain are verified above. No row is
// removed from configuration, even in the candidate's parsed model.
func scopedConfigRow(f []string, proof *frontScopedDNS, q string, seen map[frontScopedRow]bool) bool {
	if len(f) != 4 && len(f) != 6 || f[0] != "ip" || f[1] != "name-server" || !hostOK(f[3]) || frontDomainOverlap(f[3], q) {
		return false
	}
	a, p := f[2], ""
	if strings.Contains(a, ":") {
		var ok bool
		a, p, ok = strings.Cut(a, ":")
		if !ok || p == "" {
			return false
		}
	}
	ep, ok := scopedEndpoint(a, p)
	if !ok {
		return false
	}
	iface := ""
	if len(f) == 6 {
		if f[4] != "on" || !frontSegment.MatchString(f[5]) {
			return false
		}
		iface = f[5]
	}
	key := frontScopedRow{ep, f[3], iface}
	if !proof.scoped[key] || seen[key] {
		return false
	}
	seen[key] = true
	return true
}

// Explicit static host records and DHCP option 15 are independent local
// naming scopes. Unknown relevant forms or active dynamic DHCP-to-DNS updates
// do not justify bypassing native DNS. The actual native query is also
// preflighted by vward-dns before any candidate request.
func frontLocalScopeDisjoint(raw, q string) bool {
	validLocal := func(x string) bool {
		if hostOK(x) {
			return true
		}
		if len(x) == 0 || len(x) > 63 || x[0] == '-' || x[len(x)-1] == '-' {
			return false
		}
		for _, c := range x {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
		return true
	}
	checkName := func(x string) bool { return validLocal(x) && !frontDomainOverlap(x, q) }
	section := ""
	for _, l := range strings.Split(raw, "\n") {
		f := strings.Fields(l)
		if len(f) == 0 {
			continue
		}
		if f[0] == "!" {
			section = ""
			continue
		}
		outer := l[0] != ' ' && l[0] != '\t'
		if outer {
			section = ""
		}
		if len(f) >= 2 && f[0] == "ip" && f[1] == "host" {
			if !outer || len(f) != 4 || !checkName(f[2]) {
				return false
			}
			ip, e := netip.ParseAddr(f[3])
			if e != nil || !ip.IsValid() {
				return false
			}
			continue
		}
		if len(f) >= 2 && f[0] == "no" && f[1] == "ip" && len(f) >= 3 && f[2] == "host" {
			return false
		}
		if len(f) >= 3 && f[0] == "ip" && f[1] == "dhcp" && f[2] == "pool" {
			if !outer || len(f) < 4 || !frontSegment.MatchString(strings.TrimPrefix(f[3], "_")) {
				return false
			}
			section = "dhcp"
			f = f[4:]
			if len(f) == 0 {
				continue
			}
		}
		if section != "dhcp" {
			for _, tok := range f {
				if tok == "update-dns" || tok == "domain-name" || tok == "dns-domain" || tok == "dns-search" {
					return false
				}
			}
		}
		if section == "dhcp" {
			switch f[0] {
			case "domain":
				if len(f) != 2 || !checkName(f[1]) {
					return false
				}
			case "update-dns":
				return false
			case "option":
				if len(f) < 2 {
					return false
				}
				code, e := strconv.ParseUint(f[1], 10, 8)
				if e != nil || strconv.FormatUint(code, 10) != f[1] || code == 15 || code == 119 || strings.Contains(strings.Join(f, " "), "domain") {
					return false
				}
			case "domain-name", "dns-domain", "dns-search":
				return false
			case "no":
				if len(f) > 1 && f[1] == "domain" {
					return false
				}
			}
		}
	}
	return true
}
