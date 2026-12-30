package main

import (
	"context"
	"fmt"
	"net/netip"
	"sync/atomic"
	"time"

	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

// This is a private control message over the existing BASE loopback listener,
// not an upstream DNS query. The EDNS payload keeps the question itself short
// even for a 253-byte host. Neither the payload nor result is logged.
const (
	adsPolicyName    = "vward-ads.policy.invalid."
	adsPolicyOption  = 65001 // local/experimental EDNS option
	adsPolicyBlocked = "VWARD-POLICY-v1/" + version + "/blocked"
	adsPolicyAllowed = "VWARD-POLICY-v1/" + version + "/allow-or-unknown"
	adsPolicyTimeout = 80 * time.Millisecond
)

// Query-only consensus across all policies of the running ADS instance.
// Answer/CNAME-only blocks cannot be predicted without a real DNS request.
// The shared base and per-profile extras are immutable after ADS startup.
func adsPolicyConsensus(base *dnsfilter.Policy, extras []*dnsfilter.Policy, local *dnsfilter.Policy, d string) bool {
	if len(extras) == 0 || !dnsfilter.ValidName(d) {
		return false
	}
	// These policies and protected zones are common to every profile. Evaluate
	// them once; only the per-profile allow/block decisions vary.
	if local.AllowsQuery(d) {
		return false
	}
	if local.BlocksQuery(d) {
		return true
	}
	var baseBlocks bool
	if adsProtected(d) {
		baseBlocks = adsKnownTelemetry(d) && base.BlocksQuery(d)
		// For protected non-HONOR names without known telemetry, no extra
		// profile can block, regardless of its individual rules.
		if !baseBlocks && !covers(d, "hihonor.com") && !covers(d, "honor.com") {
			return false
		}
	} else {
		baseBlocks = base.BlocksQuery(d)
	}
	for _, extra := range extras {
		if extra.AllowsQuery(d) || (!baseBlocks && !extra.BlocksQuery(d)) {
			return false
		}
	}
	return true
}

type adsPolicyGroup struct {
	base, local *dnsfilter.Policy
	extras      []*dnsfilter.Policy
	ready       atomic.Bool
}

func (g *adsPolicyGroup) blocked(d string) bool {
	return g.ready.Load() && adsPolicyConsensus(g.base, g.extras, g.local, d)
}
func newADSPolicyQuestion(d string) *dns.Msg {
	q := new(dns.Msg).SetQuestion(adsPolicyName, dns.TypeTXT)
	q.SetEdns0(1232, false)
	q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_LOCAL{Code: adsPolicyOption, Data: []byte(d)})
	return q
}
func adsPolicyReply(q *dns.Msg, peer netip.Addr, gate func(string) bool) *dns.Msg {
	reject := func() *dns.Msg { return adsReply(q, dns.RcodeRefused) }
	if peer.Unmap() != adsLoopback || gate == nil || q.Response || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0] != (dns.Question{Name: adsPolicyName, Qtype: dns.TypeTXT, Qclass: dns.ClassINET}) {
		return reject()
	}
	opt := q.IsEdns0()
	if opt == nil || len(q.Extra) != 1 || len(q.Answer) != 0 || len(q.Ns) != 0 || len(opt.Option) != 1 {
		return reject()
	}
	payload, ok := opt.Option[0].(*dns.EDNS0_LOCAL)
	if !ok || payload.Code != adsPolicyOption || len(payload.Data) > 253 {
		return reject()
	}
	d := string(payload.Data)
	if !dnsfilter.ValidName(d) {
		return reject()
	}
	value := adsPolicyAllowed
	if gate(d) {
		value = adsPolicyBlocked
	}
	a := new(dns.Msg).SetReply(q)
	a.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: adsPolicyName, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 0}, Txt: []string{value}}}
	return a
}
func adsPolicyBlockedResponse(r, q *dns.Msg) bool {
	if r == nil || q == nil || r.Id != q.Id || !r.Response || r.Opcode != dns.OpcodeQuery || r.Truncated || r.Rcode != dns.RcodeSuccess || len(q.Question) != 1 || len(r.Question) != 1 || r.Question[0] != q.Question[0] || len(r.Answer) != 1 {
		return false
	}
	a, ok := r.Answer[0].(*dns.TXT)
	return ok && a.Hdr.Name == adsPolicyName && a.Hdr.Rrtype == dns.TypeTXT && a.Hdr.Class == dns.ClassINET && a.Hdr.Ttl == 0 && len(a.Txt) == 1 && a.Txt[0] == adsPolicyBlocked
}
func queryADSPolicy(ctx context.Context, port int, d string) bool {
	if ctx.Err() != nil || !dnsfilter.ValidName(d) {
		return false
	}
	q := newADSPolicyQuestion(d)
	r, _, e := (&dns.Client{Net: "udp", Timeout: adsPolicyTimeout}).ExchangeContext(ctx, q, fmt.Sprintf("127.0.0.1:%d", port))
	return e == nil && ctx.Err() == nil && adsPolicyBlockedResponse(r, q)
}
func autoADSShouldSuppress(ctx context.Context, c configuration, d string, query func(context.Context, int, string) bool) bool {
	if !c.hasADS() || ctx.Err() != nil || query == nil {
		return false
	}
	p, ok := adsProfileByKind("BASE")
	return ok && query(ctx, p.port, d) && ctx.Err() == nil
}

// Blocked observations are deliberately not cached in seen: a live custom
// allow/restart is respected on the next observation. Existing usage book
// observation happens at capture, before queue/admission and this check.
func markAutoCandidate(ctx context.Context, c configuration, d string, seen map[string]time.Time, query func(context.Context, int, string) bool) bool {
	if ctx.Err() != nil || autoADSShouldSuppress(ctx, c, d, query) || ctx.Err() != nil {
		return false
	}
	if len(seen) >= 1024 {
		clear(seen)
	}
	seen[d] = time.Now()
	return true
}
