package main

import (
	"context"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

const adsHealthName = "vward-ads.health.invalid."

type adsCounters struct{ queries, blocked atomic.Uint64 }

func adsProtected(name string) bool {
	name = dnsfilter.NormalizeName(name)
	for _, d := range []string{"youtube.com", "youtube-nocookie.com", "googlevideo.com", "ytimg.com", "chatgpt.com", "openai.com", "play.google.com", "googleapis.com", "gstatic.com", "netcraze.cloud", "netcraze.ru", "netcraze.io", "netcraze.pro", "netcraze.link", "netcraze.club", "keenetic.net", "keenetic.ru", "crazedns.ru", "honor.com", "hihonor.com"} {
		if covers(name, d) {
			return true
		}
	}
	return false
}

// Only exact telemetry endpoints present in the pinned base list may
// override the broader service allow; no Google service suffix is blocked.
func adsKnownTelemetry(name string) bool {
	switch dnsfilter.NormalizeName(name) {
	case "clientmetrics-pa.googleapis.com", "clienttracing-pa.googleapis.com",
		"firebaselogging-pa.googleapis.com", "play-services-telemetry.googleapis.com",
		"mobilecrashreporting.googleapis.com", "crashlyticsreports-pa.googleapis.com":
		return true
	}
	return false
}
func adsBlocked(base, extra *dnsfilter.Policy, name string, answer *dns.Msg) bool {
	return adsBlockedWithCustom(base, extra, nil, name, answer)
}

func adsQueryBlocked(base, extra *dnsfilter.Policy, name string) bool {
	extraAllows, extraBlocks := extra.QueryDecision(name)
	if extraAllows {
		return false
	}
	if adsProtected(name) {
		if adsKnownTelemetry(name) && base.BlocksQuery(name) {
			return true
		}
		// Only explicit HONOR telemetry rules override the vendor-wide allow.
		n := dnsfilter.NormalizeName(name)
		if covers(n, "hihonor.com") || covers(n, "honor.com") {
			return extraBlocks
		}
		return false
	}
	return extraBlocks || base.BlocksQuery(name)
}

// Exact user exceptions take priority across the shared base and device rules.
func adsBlockedWithCustom(base, extra, local *dnsfilter.Policy, name string, answer *dns.Msg) bool {
	localAllows, localBlocks := local.QueryDecision(name)
	if localAllows || localBlocks {
		return localBlocks
	}
	if adsQueryBlocked(base, extra, name) {
		return true
	}
	if answer == nil || adsProtected(name) {
		return false
	}
	// Keep exceptions on the original query scoped as before. Evaluate
	// each reachable answer name against the same ordered policy layers,
	// rather than allowing a lower-priority list to overturn an exception
	// for that same name. An exception on one name does not exempt others.
	profileAllowsQuery := extra.AllowsQuery(name)
	baseAllowsQuery := base.AllowsQuery(name)
	return dnsfilter.MatchAnswerAliases(name, answer, func(target string) bool {
		allowed, blocked := local.QueryDecision(target)
		if allowed || blocked {
			return blocked
		}
		if profileAllowsQuery {
			return false
		}
		allowed, blocked = extra.QueryDecision(target)
		if allowed || blocked {
			return blocked
		}
		return !baseAllowsQuery && base.BlocksQuery(target)
	})
}

// After a query has passed the immutable local policies, only an alias can
// change its verdict. Avoid traversing those policies again for ordinary
// A/AAAA/TXT and HTTPS service-mode replies, including cache hits.
func adsAnswerNeedsPolicy(r *dns.Msg) bool {
	if r == nil || r.Rcode != dns.RcodeSuccess {
		return false
	}
	var typ uint16
	if len(r.Question) == 1 {
		typ = r.Question[0].Qtype
	}
	for _, rr := range r.Answer {
		switch v := rr.(type) {
		case *dns.CNAME:
			return true
		case *dns.SVCB:
			if typ == dns.TypeSVCB && v.Priority == 0 {
				return true
			}
		case *dns.HTTPS:
			if typ == dns.TypeHTTPS && v.Priority == 0 {
				return true
			}
		}
	}
	return false
}

func adsReply(q *dns.Msg, rcode int) *dns.Msg {
	r := new(dns.Msg).SetRcode(q, rcode)
	r.RecursionAvailable = true
	return r
}

var adsLoopback = netip.MustParseAddr("127.0.0.1")

func adsAllowedPeer(peer, lan netip.Addr) bool {
	peer = peer.Unmap()
	return peer == adsLoopback || peer == lan.Unmap()
}

// Only upstream transport failures or SERVFAIL activate the configured
// reserve. Valid negative answers are not repeated to another provider.
type adsPrimary struct{ upstream.Upstream }

func (u adsPrimary) Exchange(q *dns.Msg) (*dns.Msg, error) {
	r, err := u.Upstream.Exchange(q)
	if err != nil {
		return nil, err
	}
	if r == nil || r.Rcode == dns.RcodeServerFailure {
		return nil, fmt.Errorf("primary DNS unavailable")
	}
	return r, nil
}

func newADSProxy(lan netip.Addr, port int, tier string, base, extra *dnsfilter.Policy, cnt *adsCounters, servers []upstream.Upstream, custom ...*dnsfilter.Policy) (*proxy.Proxy, error) {
	return newADSProxyWithPolicyGate(lan, port, tier, base, extra, cnt, servers, nil, custom...)
}

func newADSProxyWithPolicyGate(lan netip.Addr, port int, tier string, base, extra *dnsfilter.Policy, cnt *adsCounters, servers []upstream.Upstream, gate func(string) bool, custom ...*dnsfilter.Policy) (*proxy.Proxy, error) {
	if !lan.Is4() || lan.IsUnspecified() {
		return nil, fmt.Errorf("invalid ADS listen address")
	}
	udp := []*net.UDPAddr{{IP: adsLoopback.AsSlice(), Port: port}}
	tcp := []*net.TCPAddr{{IP: adsLoopback.AsSlice(), Port: port}}
	if lan != adsLoopback {
		udp = append(udp, &net.UDPAddr{IP: lan.AsSlice(), Port: port})
		tcp = append(tcp, &net.TCPAddr{IP: lan.AsSlice(), Port: port})
	}
	var local *dnsfilter.Policy
	if len(custom) > 0 {
		local = custom[0]
	}
	if len(servers) == 0 || len(servers) > 2 {
		return nil, fmt.Errorf("invalid ADS upstreams")
	}
	primary := []upstream.Upstream{servers[0]}
	var fallback *proxy.UpstreamConfig
	if len(servers) == 2 {
		primary[0] = adsPrimary{servers[0]}
		fallback = &proxy.UpstreamConfig{Upstreams: servers[1:]}
	}
	return proxy.New(&proxy.Config{
		UDPListenAddr: udp, TCPListenAddr: tcp,
		Logger:         slog.New(slog.DiscardHandler),
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: primary}, Fallbacks: fallback, UpstreamMode: proxy.UpstreamModeLoadBalance,
		MaxGoroutines: 32, CacheEnabled: true, CacheSizeBytes: 256 * 1024,
		RequestHandler: func(p *proxy.Proxy, r *proxy.DNSContext) error {
			q := r.Req
			if !adsAllowedPeer(r.Addr.Addr(), lan) || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET {
				r.Res = adsReply(q, dns.RcodeRefused)
				return nil
			}
			name := strings.ToLower(q.Question[0].Name)
			if name == adsPolicyName {
				r.Res = adsPolicyReply(q, r.Addr.Addr(), gate)
				return nil
			}
			if name == adsHealthName && q.Question[0].Qtype == dns.TypeTXT {
				r.Res = new(dns.Msg).SetReply(q)
				r.Res.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 0}, Txt: []string{fmt.Sprintf("%s queries=%d blocked=%d", tier, cnt.queries.Load(), cnt.blocked.Load())}}}
				return nil
			}
			cnt.queries.Add(1)
			if adsBlockedWithCustom(base, extra, local, name, nil) {
				cnt.blocked.Add(1)
				r.Res = adsReply(q, dns.RcodeNameError)
				return nil
			}
			e := p.Resolve(r)
			if e == nil && adsAnswerNeedsPolicy(r.Res) && adsBlockedWithCustom(base, extra, local, name, r.Res) {
				cnt.blocked.Add(1)
				r.Res = adsReply(q, dns.RcodeNameError)
			}
			return e
		},
	})
}
func adsUpstreams() ([]upstream.Upstream, error) {
	var all []upstream.Upstream
	for _, s := range []struct{ url, ip string }{{"https://cloudflare-dns.com/dns-query", "1.1.1.1"}, {"https://dns.google/dns-query", "8.8.8.8"}} {
		u, e := upstream.AddressToUpstream(s.url, &upstream.Options{Bootstrap: upstream.StaticResolver{netip.MustParseAddr(s.ip)}, Timeout: 2500 * time.Millisecond, DisableDoHRetry: true, RootCAs: roots(), Logger: slog.New(slog.DiscardHandler)})
		if e != nil {
			for _, x := range all {
				_ = x.Close()
			}
			return nil, e
		}
		all = append(all, u)
	}
	return all, nil
}
func adsCheck(port int) (string, error) { return adsCheckAt("127.0.0.1", port) }
func adsCheckAt(host string, port int) (string, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	q := new(dns.Msg).SetQuestion(adsHealthName, dns.TypeTXT)
	r, _, e := (&dns.Client{Timeout: 2 * time.Second}).ExchangeContext(ctx, q, net.JoinHostPort(host, fmt.Sprint(port)))
	if e != nil || r == nil || r.Rcode != dns.RcodeSuccess {
		return "", fmt.Errorf("ADS не отвечает")
	}
	for _, a := range r.Answer {
		if t, ok := a.(*dns.TXT); ok && len(t.Txt) == 1 {
			return t.Txt[0], nil
		}
	}
	return "", fmt.Errorf("ADS не отвечает")
}
