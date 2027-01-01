// Package dnsfilter provides VWARD's immutable domain-rule policy shared by its DNS listeners.
package dnsfilter

import (
	"bufio"
	"bytes"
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
	// Plain block-only domain lists use a separate set, with no value per key.
	domains map[string]struct{}
}

func NormalizeName(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

// Validate ASCII DNS labels without allocating temporary label slices or
// attempting an IP parse for ordinary hostnames. A numeric dotted candidate
// still uses netip to preserve the original IPv4 rejection semantics.
func ValidName(s string) bool {
	if len(s) == 0 || len(s) > 253 {
		return false
	}
	start := 0
	numeric := true
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c == '.' {
			if i == start || i-start > 63 || s[start] == '-' || s[i-1] == '-' {
				return false
			}
			start = i + 1
			continue
		}
		if c >= '0' && c <= '9' {
			continue
		}
		numeric = false
		if !(c >= 'a' && c <= 'z' || c == '-') {
			return false
		}
	}
	if start == 0 || start == len(s) || len(s)-start > 63 || s[start] == '-' || s[len(s)-1] == '-' {
		return false
	}
	if numeric {
		if _, err := netip.ParseAddr(s); err == nil {
			return false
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
	if p.domains != nil {
		for tail := name; ; {
			if _, present := p.domains[tail]; present {
				return block
			}
			_, next, found := strings.Cut(tail, ".")
			if !found {
				return noRule
			}
			tail = next
		}
	}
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
	return MatchAnswerAliases(q, msg, p.BlocksQuery)
}

// MatchAnswerAliases visits only reachable DNS alias targets and reports
// whether any target matches. The caller supplies its policy precedence.
func MatchAnswerAliases(q string, msg *dns.Msg, matches func(string) bool) bool {
	if msg == nil || msg.Rcode != dns.RcodeSuccess {
		return false
	}
	// Most replies have no alias or one CNAME. Avoid allocating the graph
	// until a second edge actually requires it; the graph traversal below
	// is retained for branching chains and cycles.
	aliases := make(map[string][]string)
	var firstOwner, firstTarget string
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
			name, dest := NormalizeName(rr.Header().Name), NormalizeName(target)
			if firstTarget == "" {
				firstOwner, firstTarget = name, dest
				continue
			}
			if len(aliases) == 0 {
				aliases[firstOwner] = append(aliases[firstOwner], firstTarget)
			}
			aliases[name] = append(aliases[name], dest)
		}
	}
	if firstTarget == "" {
		return false
	}
	name := NormalizeName(q)
	if len(aliases) == 0 {
		return firstOwner == name && firstTarget != name && matches(firstTarget)
	}
	visited := map[string]bool{name: true}
	queue := []string{name}
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		for _, dest := range aliases[name] {
			if visited[dest] {
				continue
			}
			visited[dest] = true
			if matches(dest) {
				return true
			}
			queue = append(queue, dest)
		}
	}
	return false
}

// QueryDecision returns the explicit decision in a single policy lookup.
func (p *Policy) QueryDecision(name string) (allowed, blocked bool) {
	d := p.decision(name)
	return d == allow, d == block
}

// BlocksQuery reports a local block before any transport or resolver is selected.
func (p *Policy) BlocksQuery(name string) bool { return p.decision(name) == block }

// AllowsQuery reports an explicit exception; absence of a rule is not permission.
func (p *Policy) AllowsQuery(name string) bool { return p.decision(name) == allow }

// ParseDomains loads a trusted plain domain list into VWARD's suffix policy.
// Do not silently truncate lists: a failed refresh keeps the previous file.
func ParseDomains(r io.Reader, max, min int) (*Policy, int, error) {
	p := &Policy{domains: make(map[string]struct{})}
	limit := &io.LimitedReader{R: r, N: MaxRuleBytes + 1}
	// Keep the original 1 KiB maximum token size while amortizing source
	// reads over a bounded 32 KiB buffer, inside the original byte limit.
	scan := bufio.NewScanner(bufio.NewReaderSize(limit, 32*1024))
	scan.Buffer(make([]byte, 1024), 1024)
	// Retain immutable, bounded batches of domain text rather than one
	// heap object for each of the hundreds of thousands of suffix keys.
	// Scanner limits and all validation stay identical; the reused byte
	// buffer is copied to an immutable string before any map key refers to it.
	const batchSize = 32 * 1024
	batch := make([]byte, 0, batchSize)
	var accepted []string
	flush := func() error {
		retainedBytes := 0
		for line := range strings.SplitSeq(string(batch), "\n") {
			name := NormalizeName(strings.TrimSpace(line))
			if name == "" {
				continue
			}
			if !ValidName(name) && !ValidName(strings.ReplaceAll(name, "_", "a")) {
				return errors.New("invalid domain list line")
			}
			if _, present := p.domains[name]; present {
				continue
			}
			p.domains[name] = struct{}{}
			accepted = append(accepted, name)
			retainedBytes += len(name)
			if len(p.domains) > max {
				return errors.New("domain list exceeds device capacity")
			}
		}
		// A sparse batch (e.g. duplicate-heavy input) must not keep its
		// entire backing string alive through only a few accepted keys.
		// Delete before reinsertion so no old key storage can be retained.
		if retainedBytes < len(batch)/2 {
			for _, name := range accepted {
				delete(p.domains, name)
				p.domains[strings.Clone(name)] = struct{}{}
			}
		}
		clear(accepted)
		accepted = accepted[:0]
		batch = batch[:0]
		return nil
	}
	for scan.Scan() {
		// Drop comments before retaining a batch, so comment-heavy input
		// cannot keep unrelated text alive through a single domain key.
		line := bytes.TrimSpace(scan.Bytes())
		if len(line) == 0 || line[0] == '#' || line[0] == '!' {
			continue
		}
		if len(batch)+len(line)+1 > batchSize {
			if err := flush(); err != nil {
				return nil, 0, err
			}
		}
		batch = append(batch, line...)
		batch = append(batch, '\n')
	}
	if err := flush(); err != nil {
		return nil, 0, err
	}
	if err := scan.Err(); err != nil {
		return nil, 0, err
	}
	if limit.N == 0 || len(p.domains) < min {
		return nil, 0, errors.New("incomplete domain list")
	}
	return p, len(p.domains), nil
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
	for d := range p.domains {
		for _, z := range zones {
			if d == z || strings.HasSuffix(d, "."+z) {
				delete(p.domains, d)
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
			if base.suffixBlock(tail) {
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
	for d := range p.domains {
		for tail := d; ; {
			if base.suffixBlock(tail) {
				delete(p.domains, d)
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

func (p *Policy) suffixBlock(name string) bool {
	if p.domains != nil {
		_, present := p.domains[name]
		return present
	}
	return p.suffix[name] == block
}
