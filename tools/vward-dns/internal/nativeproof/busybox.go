// Package nativeproof compares bounded read-only BusyBox snapshots. A matching
// table shape is configuration evidence, never authority to attach a client,
// write a route, or claim that cached packets cannot use a different path.
package nativeproof

import (
	"net/netip"
	"strconv"
	"strings"
)

const maxRead = 128 << 10
const maxLines = 2048

type Scope struct {
	Source, Destination, Gateway netip.Addr
	Incoming, Egress             string
	Priority, Table              uint32
}

type Snapshot struct{ Rules, Routes string }

type Observation struct {
	Reason                                           string
	ClientVerified, AttachAllowed, OwnershipVerified bool
}

type parsedRule struct {
	priority                  uint64
	from, to, incoming, table string
}

type parsedRoute struct {
	kind string
	dest netip.Prefix
	dev  string
	via  netip.Addr
}

func word(s string) bool {
	if len(s) == 0 || len(s) > 15 {
		return false
	}
	for i := range s {
		c := s[i]
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

func validAddr(a netip.Addr, v4 bool) bool {
	return a.IsValid() && a.Is4() == v4 && !a.Is4In6() && a.Zone() == ""
}

func prefix(raw string) (p netip.Prefix, ok bool) {
	if a, e := netip.ParseAddr(raw); e == nil {
		return netip.PrefixFrom(a, a.BitLen()), true
	}
	p, e := netip.ParsePrefix(raw)
	return p, e == nil && p.Masked() == p
}

func lines(raw string) ([][]string, bool) {
	if len(raw) == 0 || len(raw) > maxRead || raw[len(raw)-1] != '\n' {
		return nil, false
	}
	for o := 0; o < len(raw); o++ {
		c := raw[o]
		if c != '\n' && c != '\t' && (c < 32 || c > 126) {
			return nil, false
		}
	}
	ss := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(ss) > maxLines {
		return nil, false
	}
	ls := make([][]string, 0, len(ss))
	for _, l := range ss {
		if len(l) > 2048 {
			return nil, false
		}
		f := strings.Fields(l)
		if len(f) == 0 {
			return nil, false
		}
		ls = append(ls, f)
	}
	return ls, true
}

func decimal(s string) (uint64, bool) {
	n, e := strconv.ParseUint(s, 10, 32)
	return n, e == nil && strconv.FormatUint(n, 10) == s
}

func rule(f []string, v4 bool) (r parsedRule, ok bool) {
	if len(f) < 5 || len(f)%2 != 1 || !strings.HasSuffix(f[0], ":") || f[1] != "from" {
		return r, false
	}
	n, valid := decimal(strings.TrimSuffix(f[0], ":"))
	if !valid {
		return r, false
	}
	r.priority = n
	for i := 1; i < len(f); i += 2 {
		k, v := f[i], f[i+1]
		switch k {
		case "from", "to":
			var out *string
			if k == "from" {
				out = &r.from
			} else {
				out = &r.to
			}
			if *out != "" {
				return r, false
			}
			if v != "all" {
				p, good := prefix(v)
				if !good || !validAddr(p.Addr(), v4) {
					return r, false
				}
				if p.Bits() == p.Addr().BitLen() {
					v = p.Addr().String()
				}
			}
			*out = v
		case "iif":
			if r.incoming != "" || !word(v) {
				return r, false
			}
			r.incoming = v
		case "table", "lookup":
			if r.table != "" {
				return r, false
			}
			_, good := decimal(v)
			if !good && v != "main" && v != "local" && v != "default" {
				return r, false
			}
			r.table = v
		default:
			return r, false
		}
	}
	return r, r.from != "" && r.table != ""
}

func route(f []string, v4 bool, table string) (r parsedRoute, ok bool) {
	switch f[0] {
	case "unreachable", "throw", "prohibit", "blackhole", "unicast", "local", "broadcast", "anycast", "multicast":
		r.kind = f[0]
		f = f[1:]
	default:
		r.kind = "unicast"
	}
	if len(f) == 0 || len(f)%2 != 1 {
		return r, false
	}
	if f[0] != "default" {
		p, good := prefix(f[0])
		if !good || !validAddr(p.Addr(), v4) {
			return r, false
		}
		r.dest = p
	}
	seen := map[string]bool{}
	for i := 1; i < len(f); i += 2 {
		k, v := f[i], f[i+1]
		if seen[k] {
			return r, false
		}
		seen[k] = true
		switch k {
		case "dev":
			if !word(v) {
				return r, false
			}
			r.dev = v
		case "via":
			a, e := netip.ParseAddr(v)
			if e != nil || !validAddr(a, v4) {
				return r, false
			}
			r.via = a
		case "metric":
			if _, good := decimal(v); !good {
				return r, false
			}
		case "table":
			if v != table {
				return r, false
			}
		case "proto":
			if v != "kernel" && v != "static" && v != "boot" && v != "unspec" {
				return r, false
			}
		case "scope":
			if v != "host" && v != "link" && v != "global" {
				return r, false
			}
		case "pref":
			if v != "low" && v != "medium" && v != "high" {
				return r, false
			}
		default:
			return r, false
		}
	}
	return r, true
}

func (s Scope) valid() bool {
	v4 := s.Source.Is4()
	return validAddr(s.Source, v4) && validAddr(s.Destination, v4) && validAddr(s.Gateway, v4) &&
		word(s.Incoming) && word(s.Egress) && s.Incoming != s.Egress && s.Table > 0 && s.Table < 253 &&
		s.Priority > 0 && s.Priority < 32766
}

// Assess requires a stable pair of the exact scoped table reads and reports the
// limited positive marker only for a host-to-host scope with a real terminal
// default in that table. There is no full scan, FIB lookup, or mutation here.
func Assess(scope Scope, before, after Snapshot) Observation {
	no := func(s string) Observation { return Observation{Reason: s} }
	v4 := scope.Source.Is4()
	if !scope.valid() {
		return no("scope_unverified")
	}
	if before != after {
		return no("snapshot_changed")
	}
	rs, ok := lines(before.Rules)
	if !ok {
		return no("rule_unverified")
	}
	targetTable := strconv.FormatUint(uint64(scope.Table), 10)
	priority := uint64(scope.Priority)
	scoped := 0
	seenPriority := map[uint64]bool{}
	for _, f := range rs {
		r, valid := rule(f, v4)
		if !valid || seenPriority[r.priority] {
			return no("rule_unverified")
		}
		seenPriority[r.priority] = true
		if r.priority < priority {
			if r.priority != 0 || r.from != "all" || r.to != "" || r.incoming != "" || r.table != "local" {
				return no("rule_unverified")
			}
		}
		if r.priority == priority && r.from == scope.Source.String() && r.to == scope.Destination.String() &&
			r.incoming == scope.Incoming && r.table == targetTable {
			scoped++
		}
	}
	if scoped != 1 {
		return no("scope_unobserved")
	}
	fl, ok := lines(before.Routes)
	if !ok {
		return no("route_unverified")
	}
	terminal, egress, exact := 0, 0, 0
	for _, f := range fl {
		row, valid := route(f, v4, targetTable)
		if !valid {
			return no("route_unverified")
		}
		if !row.dest.IsValid() {
			if (row.kind == "unreachable" || row.kind == "blackhole" || row.kind == "prohibit") &&
				(row.dev == "" || row.dev == "lo") && !row.via.IsValid() {
				terminal++
			} else {
				return no("guard_unobserved")
			}
			continue
		}
		if row.dest.Bits() != scope.Destination.BitLen() || row.dest.Addr() != scope.Destination {
			continue
		}
		exact++
		if row.kind == "unicast" && row.dev == scope.Egress && row.via == scope.Gateway {
			egress++
		}
	}
	if terminal != 1 {
		return no("guard_unobserved")
	}
	if exact != 1 || egress != 1 {
		return no("egress_unobserved")
	}
	return no("table_shape_matched")
}
