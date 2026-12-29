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
func adsBlocked(base, extra *dnsfilter.Policy, name string, answer *dns.Msg) bool {
	if extra.AllowsQuery(name) {
		return false
	}
	if adsProtected(name) {
		// Only explicit HONOR telemetry rules override the vendor-wide allow.
		n := dnsfilter.NormalizeName(name)
		if covers(n, "hihonor.com") || covers(n, "honor.com") {
			return extra.BlocksQuery(name)
		}
		return false
	}
	if base.BlocksQuery(name) || extra.BlocksQuery(name) {
		return true
	}
	return answer != nil && (base.BlocksAnswer(name, answer) || extra.BlocksAnswer(name, answer))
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
func newADSProxy(lan netip.Addr, port int, tier string, base, extra *dnsfilter.Policy, cnt *adsCounters, servers []upstream.Upstream) (*proxy.Proxy, error) {
	if !lan.Is4() || lan.IsUnspecified() {
		return nil, fmt.Errorf("invalid ADS listen address")
	}
	udp := []*net.UDPAddr{{IP: adsLoopback.AsSlice(), Port: port}}
	tcp := []*net.TCPAddr{{IP: adsLoopback.AsSlice(), Port: port}}
	if lan != adsLoopback {
		udp = append(udp, &net.UDPAddr{IP: lan.AsSlice(), Port: port})
		tcp = append(tcp, &net.TCPAddr{IP: lan.AsSlice(), Port: port})
	}
	return proxy.New(&proxy.Config{
		UDPListenAddr: udp, TCPListenAddr: tcp,
		Logger:         slog.New(slog.DiscardHandler),
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: servers}, UpstreamMode: proxy.UpstreamModeParallel,
		MaxGoroutines: 32, CacheEnabled: true, CacheSizeBytes: 256 * 1024,
		RequestHandler: func(p *proxy.Proxy, r *proxy.DNSContext) error {
			q := r.Req
			if !adsAllowedPeer(r.Addr.Addr(), lan) || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET {
				r.Res = adsReply(q, dns.RcodeRefused)
				return nil
			}
			name := strings.ToLower(q.Question[0].Name)
			if name == adsHealthName && q.Question[0].Qtype == dns.TypeTXT {
				r.Res = new(dns.Msg).SetReply(q)
				r.Res.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 0}, Txt: []string{fmt.Sprintf("%s queries=%d blocked=%d", tier, cnt.queries.Load(), cnt.blocked.Load())}}}
				return nil
			}
			cnt.queries.Add(1)
			if adsBlocked(base, extra, name, nil) {
				cnt.blocked.Add(1)
				r.Res = adsReply(q, dns.RcodeNameError)
				return nil
			}
			e := p.Resolve(r)
			if e == nil && adsBlocked(base, extra, name, r.Res) {
				cnt.blocked.Add(1)
				r.Res = adsReply(q, dns.RcodeNameError)
			}
			return e
		},
	})
}
func adsUpstreams() ([]upstream.Upstream, error) {
	var all []upstream.Upstream
	for _, s := range []struct{ url, ip string }{{"https://dns.google/dns-query", "8.8.8.8"}, {"https://cloudflare-dns.com/dns-query", "1.1.1.1"}} {
		u, e := upstream.AddressToUpstream(s.url, &upstream.Options{Bootstrap: upstream.StaticResolver{netip.MustParseAddr(s.ip)}, Timeout: 5 * time.Second, RootCAs: roots(), Logger: slog.New(slog.DiscardHandler)})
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
