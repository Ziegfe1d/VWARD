package domaininventory

import (
	"context"
	"fmt"
	"net/netip"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// RuntimeGroup is a bounded observation of the documented, named native FQDN
// object. It proves address ownership by this object, not client forwarding.
// A complete read requires both group totals to match unique address records.
type RuntimeGroup struct{ entries map[string]runtimeEntry }
type runtimeEntry struct {
	kind, parent       string
	deadline, failures [2]int
	addr               map[netip.Addr]runtimeAddress
}
type runtimeAddress struct{ ttl, age int }

func NativeRuntimeGroup(ctx context.Context, group string) (RuntimeGroup, error) {
	if !name.MatchString(group) {
		return RuntimeGroup{}, errShape
	}
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, "/bin/ndmc", "-c", "show object-group fqdn "+group)
	cmd.Env = []string{"LC_ALL=C", "PATH=/opt/bin:/opt/sbin:/usr/sbin:/usr/bin:/sbin:/bin"}
	var out limitedOutput
	var diag errorOutput
	cmd.Stdout = &out
	cmd.Stderr = &diag
	cmd.WaitDelay = 250 * time.Millisecond
	if e := cmd.Run(); e != nil || diag.seen || out.over || c.Err() != nil {
		return RuntimeGroup{}, fmt.Errorf("runtime_group_unavailable")
	}
	return ParseRuntimeGroup(out.buf.String(), group)
}

// ParseRuntimeGroup recognizes only the documented KeeneticOS 5.1 named group
// sample (3.154.90) plus optional empty address sections. Unknown or repeated
// fields, multiple groups, truncation, nonzero exclusions and count mismatch hold.
func ParseRuntimeGroup(raw, group string) (RuntimeGroup, error) {
	bad := func() (RuntimeGroup, error) { return RuntimeGroup{}, errShape }
	if !name.MatchString(group) || len(raw) > maxBytes || !utf8.ValidString(raw) || !strings.HasSuffix(raw, "\n") {
		return bad()
	}
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	lines := strings.Split(raw, "\n")
	if len(lines) > maxLines {
		return bad()
	}
	for _, c := range raw {
		if c < 32 && c != '\t' && c != '\n' || c == 127 {
			return bad()
		}
	}
	res := RuntimeGroup{entries: map[string]runtimeEntry{}}
	uniq := [2]map[netip.Addr]bool{{}, {}}
	seen := map[string]bool{}
	gname := ""
	totals := [2]int{-1, -1}
	host := ""
	entry := runtimeEntry{}
	entrySeen := map[string]bool{}
	fam := -1
	var ip netip.Addr
	var addr runtimeAddress
	addrSeen := map[string]bool{}
	excluded := false
	number := func(v string) (int, bool) { n, e := strconv.Atoi(v); return n, e == nil && n >= 0 && n <= 2147483647 }
	flushAddr := func() bool {
		if !ip.IsValid() {
			return len(addrSeen) == 0
		}
		_, duplicate := entry.addr[ip]
		if host == "" || !addrSeen["ttl"] || !addrSeen["last-updated"] || fam < 0 || ip.Is4() != (fam == 0) || ip.Is4In6() || !ip.IsGlobalUnicast() || duplicate {
			return false
		}
		entry.addr[ip] = addr
		uniq[fam][ip] = true
		ip = netip.Addr{}
		addr = runtimeAddress{}
		addrSeen = map[string]bool{}
		return true
	}
	flushEntry := func() bool {
		if !flushAddr() {
			return false
		}
		if host == "" {
			return len(entrySeen) == 0
		}
		if _, ok := res.entries[host]; ok {
			return false
		}
		for _, k := range []string{"fqdn", "type", "deadline4", "deadline6", "fail-counter4", "fail-counter6"} {
			if !entrySeen[k] {
				return false
			}
		}
		if entry.kind == "runtime" {
			if entry.parent == "" || !strings.HasSuffix(host, "."+entry.parent) {
				return false
			}
		} else if entry.kind != "config" || entry.parent != "" {
			return false
		}
		res.entries[host] = entry
		host = ""
		entrySeen = map[string]bool{}
		entry = runtimeEntry{}
		fam = -1
		return true
	}
	validHost := func(s string) bool {
		if s == "" || len(s) > 253 || s != strings.ToLower(s) || !strings.Contains(s, ".") {
			return false
		}
		for _, l := range strings.Split(s, ".") {
			if l == "" || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
				return false
			}
			for _, c := range l {
				if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
					return false
				}
			}
		}
		return true
	}
	for _, line := range lines {
		if len(line) > maxLine {
			return bad()
		}
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			return bad()
		}
		v = strings.TrimSpace(v)
		switch k {
		case "group":
			if seen[k] || v != "" {
				return bad()
			}
			seen[k] = true
		case "group-name", "enabled", "ipv4-addresses", "ipv6-addresses", "ipv4-addresses-count", "ipv6-addresses-count":
			if !seen["group"] || host != "" || seen[k] || excluded {
				return bad()
			}
			seen[k] = true
			if k == "group-name" {
				gname = v
			} else if k == "enabled" {
				if v != "yes" {
					return bad()
				}
			} else {
				f := 0
				if strings.HasPrefix(k, "ipv6") {
					f = 1
				}
				n, o := number(v)
				if !o || totals[f] != -1 {
					return bad()
				}
				totals[f] = n
			}
		case "entry":
			if gname != group || !seen["enabled"] || totals[0] < 0 || totals[1] < 0 || excluded || v != "" || !flushEntry() {
				return bad()
			}
			entry = runtimeEntry{addr: map[netip.Addr]runtimeAddress{}}
			entrySeen = map[string]bool{"entry": true}
		case "fqdn", "type", "parent", "deadline4", "deadline6", "fail-counter4", "fail-counter6":
			if !entrySeen["entry"] || entrySeen[k] || fam != -1 || excluded {
				return bad()
			}
			entrySeen[k] = true
			switch k {
			case "fqdn":
				if !validHost(v) {
					return bad()
				}
				host = v
			case "type":
				entry.kind = v
			case "parent":
				if !validHost(v) {
					return bad()
				}
				entry.parent = v
			default:
				n, o := number(v)
				if !o {
					return bad()
				}
				f := 0
				if strings.HasSuffix(k, "6") {
					f = 1
				}
				if strings.HasPrefix(k, "deadline") {
					entry.deadline[f] = n
				} else {
					entry.failures[f] = n
				}
			}
		case "ipv4", "ipv6":
			if host == "" || excluded || v != "" || !flushAddr() {
				return bad()
			}
			fam = 0
			if k == "ipv6" {
				fam = 1
			}
		case "address":
			if host == "" || fam < 0 || excluded || !flushAddr() {
				return bad()
			}
			a, e := netip.ParseAddr(v)
			if e != nil {
				return bad()
			}
			ip = a
			addrSeen["address"] = true
		case "ttl", "last-updated":
			if !ip.IsValid() || addrSeen[k] || excluded {
				return bad()
			}
			n, o := number(v)
			if !o {
				return bad()
			}
			addrSeen[k] = true
			if k == "ttl" {
				addr.ttl = n
			} else {
				addr.age = n
			}
		case "excluded-ipv4", "excluded-ipv6":
			if v != "" || seen[k] || !flushEntry() {
				return bad()
			}
			seen[k] = true
			excluded = true
		default:
			return bad()
		}
	}
	if !flushEntry() || gname != group || !seen["enabled"] || !seen["excluded-ipv4"] || !seen["excluded-ipv6"] || totals[0] != len(uniq[0]) || totals[1] != len(uniq[1]) {
		return bad()
	}
	return res, nil
}

// SameMemberCoverage is strictly stronger than same aggregate IP set: exact
// configured parent and every current descendant must have the same fresh IPs
// in both groups. Positive A and AAAA evidence is required; expired, shared,
// partial, or absent rows are not absence proofs. No client-path claim.
func SameMemberCoverage(src, dst RuntimeGroup, host string) bool {
	sub := func(n string) bool { return n == host || strings.HasSuffix(n, "."+host) }
	if src.entries[host].kind != "config" || dst.entries[host].kind != "config" {
		return false
	}
	filter := func(g RuntimeGroup) (map[string][]netip.Addr, bool) {
		out := map[string][]netip.Addr{}
		all := map[netip.Addr]int{}
		fams := [2]bool{}
		for n, e := range g.entries {
			for ip := range e.addr {
				all[ip]++
			}
			if !sub(n) {
				continue
			}
			if n != host && (e.kind != "runtime" || e.parent != host) {
				return nil, false
			}
			out[n] = []netip.Addr{}
			for ip, a := range e.addr {
				f := 0
				if !ip.Is4() {
					f = 1
				}
				if a.ttl-a.age < 120 || e.deadline[f] < 120 || e.failures[f] != 0 {
					return nil, false
				}
				fams[f] = true
				out[n] = append(out[n], ip)
			}
			slices.SortFunc(out[n], func(a, b netip.Addr) int { return a.Compare(b) })
		}
		for _, ips := range out {
			for _, ip := range ips {
				if all[ip] != 1 {
					return nil, false
				}
			}
		}
		return out, fams[0] && fams[1]
	}
	a, ok := filter(src)
	b, ok2 := filter(dst)
	if !ok || !ok2 || len(a) != len(b) {
		return false
	}
	for n, ips := range a {
		other, ok := b[n]
		if !ok || !slices.Equal(ips, other) {
			return false
		}
	}
	return true
}

// IncludesMatch refuses runtime snapshots which omit configuration entries
// that have no cached addresses. Counts alone would not reveal truncation.
func (g RuntimeGroup) IncludesMatch(includes []string) bool {
	var configured []string
	for h, e := range g.entries {
		if e.kind == "config" {
			configured = append(configured, h)
		}
	}
	expected := slices.Clone(includes)
	slices.Sort(expected)
	slices.Sort(configured)
	return slices.Equal(expected, configured)
}

// CompetesWithMember detects a shared address in a different native group.
// A positive result is a veto, not ownership/inactivity proof.
func (g RuntimeGroup) CompetesWithMember(other RuntimeGroup, host string) bool {
	ips := map[netip.Addr]bool{}
	for h, e := range g.entries {
		if h == host || strings.HasSuffix(h, "."+host) {
			for ip := range e.addr {
				ips[ip] = true
			}
		}
	}
	for _, e := range other.entries {
		for ip := range e.addr {
			if ips[ip] {
				return true
			}
		}
	}
	return false
}
