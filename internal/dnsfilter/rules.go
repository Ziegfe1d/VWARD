// Package dnsfilter provides VWARD's immutable domain-rule policy shared by its DNS listeners.
package dnsfilter

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"net/netip"
	"strings"

	"github.com/miekg/dns"
)

const MaxRules = 350000
const MaxRuleBytes = 16 << 20
const (
	noRule = iota
	allow
	block
)

type Policy struct {
	exact  map[string]int
	suffix map[string]int
}

func NormalizeName(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

func ValidName(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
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

func Parse(r io.Reader) (*Policy, error) {
	p := &Policy{exact: make(map[string]int), suffix: make(map[string]int)}
	limit := &io.LimitedReader{R: r, N: MaxRuleBytes + 1}
	scan := bufio.NewScanner(limit)
	scan.Buffer(make([]byte, 1024), 1024)
	line, count := 0, 0
	for scan.Scan() {
		line++
		fields := strings.Fields(scan.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid syntax on line %d", line)
		}
		act := noRule
		if fields[0] == "allow" {
			act = allow
		}
		if fields[0] == "block" {
			act = block
		}
		m := p.exact
		if fields[1] == "suffix" {
			m = p.suffix
		}
		name := NormalizeName(fields[2])
		if act == noRule || fields[1] != "exact" && fields[1] != "suffix" || !ValidName(name) {
			return nil, fmt.Errorf("invalid rule on line %d", line)
		}
		if old, ok := m[name]; ok && old != act {
			return nil, fmt.Errorf("conflicting duplicate on line %d", line)
		}
		m[name] = act
		count++
		if count > MaxRules {
			return nil, errors.New("too many filter rules")
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if limit.N == 0 {
		return nil, errors.New("filter file too large")
	}
	return p, nil
}

// Exceptions take precedence over blocks. Match suffixes by DNS label, not
// raw string suffix. Scope remains limited to rules explicitly supplied.
func (p *Policy) decision(q string) int {
	if p == nil {
		return noRule
	}
	name := NormalizeName(q)
	result := p.exact[name]
	for tail := name; ; {
		a := p.suffix[tail]
		if a == allow {
			return allow
		}
		if a == block && result == noRule {
			result = block
		}
		_, next, found := strings.Cut(tail, ".")
		if !found {
			break
		}
		tail = next
	}
	return result
}

func (p *Policy) BlocksAnswer(q string, msg *dns.Msg) bool {
	if p == nil || msg == nil || msg.Rcode != dns.RcodeSuccess || p.decision(q) == allow {
		return false
	}
	aliases := make(map[string][]string)
	for _, rr := range msg.Answer {
		if rr.Header().Class != dns.ClassINET {
			continue
		}
		var target string
		switch v := rr.(type) {
		case *dns.CNAME:
			target = v.Target
		case *dns.SVCB:
			if len(msg.Question) == 1 && msg.Question[0].Qtype == dns.TypeSVCB && v.Priority == 0 {
				target = v.Target
			}
		case *dns.HTTPS:
			if len(msg.Question) == 1 && msg.Question[0].Qtype == dns.TypeHTTPS && v.Priority == 0 {
				target = v.Target
			}
		}
		if target != "" && target != "." {
			name := NormalizeName(rr.Header().Name)
			aliases[name] = append(aliases[name], NormalizeName(target))
		}
	}
	visited := map[string]bool{NormalizeName(q): true}
	queue := []string{NormalizeName(q)}
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		for _, dest := range aliases[name] {
			if visited[dest] {
				continue
			}
			visited[dest] = true
			if p.BlocksQuery(dest) {
				return true
			}
			queue = append(queue, dest)
		}
	}
	return false
}

// BlocksQuery reports a local block before any transport or resolver is selected.
func (p *Policy) BlocksQuery(name string) bool { return p.decision(name) == block }

// AllowsQuery reports an explicit exception; absence of a rule is not permission.
func (p *Policy) AllowsQuery(name string) bool { return p.decision(name) == allow }

// ParseDomains loads a trusted plain domain list into VWARD's suffix policy.
// Do not silently truncate lists: a failed refresh keeps the previous file.
func ParseDomains(r io.Reader, max, min int) (*Policy, int, error) {
	p := &Policy{exact: make(map[string]int), suffix: make(map[string]int)}
	limit := &io.LimitedReader{R: r, N: MaxRuleBytes + 1}
	scan := bufio.NewScanner(limit)
	scan.Buffer(make([]byte, 1024), 1024)
	for scan.Scan() {
		name := NormalizeName(strings.TrimSpace(scan.Text()))
		if name == "" || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "!") {
			continue
		}
		if !ValidName(name) && !ValidName(strings.ReplaceAll(name, "_", "a")) {
			return nil, 0, errors.New("invalid domain list line")
		}
		p.suffix[name] = block
		if len(p.suffix) > max {
			return nil, 0, errors.New("domain list exceeds device capacity")
		}
	}
	if err := scan.Err(); err != nil {
		return nil, 0, err
	}
	if limit.N == 0 || len(p.suffix) < min {
		return nil, 0, errors.New("incomplete domain list")
	}
	return p, len(p.suffix), nil
}

// ExcludeZone removes vendor rules that belong in a device-specific profile.
// It does not remove unrelated parents or modify the downloaded source file.
func (p *Policy) ExcludeZone(zones ...string) int {
	n := 0
	for d := range p.suffix {
		for _, z := range zones {
			if d == z || strings.HasSuffix(d, "."+z) {
				delete(p.suffix, d)
				n++
				break
			}
		}
	}
	return n
}

// PruneCovered removes only redundant suffix block rules already fully
// covered by the shared domain list. Base lists contain blocks only.
func (p *Policy) PruneCovered(base *Policy) int {
	if p == nil || base == nil {
		return 0
	}
	n := 0
	for d, a := range p.exact {
		if a == block && base.BlocksQuery(d) {
			delete(p.exact, d)
			n++
		}
	}
	for d, a := range p.suffix {
		if a != block {
			continue
		}
		for tail := d; ; {
			if base.suffix[tail] == block {
				delete(p.suffix, d)
				n++
				break
			}
			_, next, ok := strings.Cut(tail, ".")
			if !ok {
				break
			}
			tail = next
		}
	}
	return n
}
