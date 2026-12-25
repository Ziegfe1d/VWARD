package main

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"sort"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

// A projected query must not load a selected DoH service plan with incomplete
// protected zones. Missing intent after recorded active selection is a HOLD.
func scopePreviewNoDoH() (string, error) {
	previous, e := frontDohEver()
	if e != nil {
		return "", e
	}
	raw, exists, e := frontPrivateInput(frontIntent)
	if e != nil {
		return "", e
	}
	return scopePreviewIntent(raw, exists, previous)
}
func scopePreviewIntent(raw []byte, exists, previous bool) (string, error) {
	if !exists && !previous {
		return "none", nil
	}
	if exists && frontNoBindings(raw) {
		return "none:" + fmt.Sprintf("%x", sha256.Sum256(raw)), nil
	}
	return "", errors.New("single-scope preview does not authorize selected DoH plans")
}

// A native FQDN route controls data forwarding, not proven native DNS
// egress. Never send a protected name to stock DNS under this diagnostic.
func scopeNativePreflightAllowed(p nativeFrontObservation, q string) bool {
	return p.State == "observed" && p.ScopeQuery == q && digestOK(p.ScopeDNSHash) && len(p.Zones) == 0 && p.VPNTunnel == "" && p.VPNDevice == ""
}

func scopePreviewFilterCurrent(f *globalFilterController, generation, name string) bool {
	return f.refresh() == nil && f.snapshot().generation == generation && generation != "hold" && !f.snapshot().rules.BlocksQuery(name)
}

// Admission is intentionally repeated just before exchange, not after a leaked
// request. This wrapper reuses the existing bound transport exchange, but
// performs only one exact wire request: no default example.com proof, retries,
// TCP fallback, unbound dial, additional endpoints or other qnames.
type scopePreviewUpstream struct {
	ctx   context.Context
	base  *tunnelUpstream
	args  stockPreviewArgs
	admit func() bool
	used  atomic.Bool
}

func (u *scopePreviewUpstream) Address() string { return u.base.Address() }
func (u *scopePreviewUpstream) Close() error    { return u.base.Close() }
func (u *scopePreviewUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	if q == nil || len(q.Question) != 1 || q.Opcode != dns.OpcodeQuery || q.Question[0].Qclass != dns.ClassINET || !strings.EqualFold(q.Question[0].Name, u.args.name) || q.Question[0].Qtype != u.args.qtype || !u.used.CompareAndSwap(false, true) || u.admit == nil || !u.admit() || u.ctx.Err() != nil {
		return nil, errors.New("single preview upstream admission refused")
	}
	ctx, cancel := context.WithTimeout(u.ctx, 3*time.Second)
	defer cancel()
	query := q.Copy()
	query.Id = dns.Id()
	r, e := u.base.exchange(ctx, u.args.transport, query)
	if e == nil && r != nil {
		r.Id = q.Id
	}
	return r, e
}
func buildScopedPreviewDispatch(ctx context.Context, p nativeFrontObservation, a stockPreviewArgs, admit func() bool) (*frontDispatch, error) {
	q := strings.TrimSuffix(a.name, ".")
	if p.ScopeQuery != q || !digestOK(p.ScopeDNSHash) || !validFrontOrdinary(p) || len(p.Zones) > 1 || (len(p.Zones) == 1 && p.Zones[0] != q) {
		return nil, errors.New("single preview scope unverified")
	}
	isVPN := len(p.Zones) == 1
	device, endpoint := p.OrdinaryDevice, p.OrdinaryServers[0]
	if isVPN {
		if p.VPNDevice == "" || p.VPNTunnel == "" {
			return nil, errors.New("protected preview path unverified")
		}
		device, endpoint = p.VPNDevice, resolvers[0]
	} else if p.VPNDevice != "" || p.VPNTunnel != "" {
		return nil, errors.New("ambiguous preview path")
	}
	dial, e := globalBoundDialer(device, isVPN)
	if e != nil {
		return nil, e
	}
	if _, e = globalPublicEndpoint(endpoint); e != nil {
		return nil, e
	}
	u := &scopePreviewUpstream{ctx: ctx, base: newTunnelUpstream(endpoint, dial), args: a, admit: admit}
	cfg := proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
	d := &frontDispatch{native: p, selection: "scope-preview", expires: time.Now().Add(90 * time.Second)}
	if isVPN {
		d.vpn = cfg
	} else {
		d.ordinary = cfg
	}
	return d, nil
}
func scopeNativeQuery(ctx context.Context, a stockPreviewArgs, admit func() bool) (*dns.Msg, error) {
	return scopeNativeQueryAt(ctx, a, admit, nativeLocalEndpoint)
}
func scopeNativeQueryAt(ctx context.Context, a stockPreviewArgs, admit func() bool, endpoint string) (*dns.Msg, error) {
	if admit == nil || !admit() {
		return nil, errors.New("native preview admission refused")
	}
	q := new(dns.Msg).SetQuestion(a.name, a.qtype)
	c := &dns.Client{Net: a.transport, Timeout: 3 * time.Second, Dialer: stockPreviewLocalDialer(routerLoopback, a.transport)}
	// Bound the entire native wire exchange after the independent admission.
	wireCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	r, _, e := c.ExchangeContext(wireCtx, q, endpoint)
	if e != nil || r == nil || r.Id != q.Id || !matchesQuestion(r, q.Question[0]) {
		return nil, errors.New("native preview query unverified")
	}
	return r, nil
}
func scopePublicAddressSet(r *dns.Msg, name string, qt uint16) ([]string, bool) {
	if r == nil || !r.Response || r.Truncated || r.Rcode != dns.RcodeSuccess || len(r.Question) != 1 || !strings.EqualFold(r.Question[0].Name, name) || r.Question[0].Qtype != qt || r.Question[0].Qclass != dns.ClassINET {
		return nil, false
	}
	set := map[string]bool{}
	for _, ans := range r.Answer {
		h := ans.Header()
		if h.Class != dns.ClassINET || !strings.EqualFold(h.Name, name) || h.Rrtype != qt {
			return nil, false
		}
		var addr netip.Addr
		var ok bool
		switch x := ans.(type) {
		case *dns.A:
			if qt != dns.TypeA {
				return nil, false
			}
			addr, ok = netip.AddrFromSlice(x.A)
			addr = addr.Unmap()
			if !ok || !addr.Is4() {
				return nil, false
			}
			if _, e := parseGlobalPublicEndpoint(netip.AddrPortFrom(addr, 53).String()); e != nil {
				return nil, false
			}
		case *dns.AAAA:
			if qt != dns.TypeAAAA {
				return nil, false
			}
			addr, ok = netip.AddrFromSlice(x.AAAA)
			if !ok || !addr.Is6() || addr.Is4In6() || !netip.MustParsePrefix("2000::/3").Contains(addr) || netip.MustParsePrefix("2001::/23").Contains(addr) || netip.MustParsePrefix("2001:db8::/32").Contains(addr) || netip.MustParsePrefix("3fff::/20").Contains(addr) {
				return nil, false
			}
		default:
			return nil, false
		}
		set[addr.String()] = true
	}
	var out []string
	for v := range set {
		out = append(out, v)
	}
	sort.Strings(out)
	return out, true
}
func equalPreviewAddresses(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}
	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}
	return true
}

// Real product request handler, local-only ephemeral socket; qname, qtype,
// protocol and request ID match the single explicit diagnostic request.
func runStockLANScopePreview(ctx context.Context, a stockPreviewArgs, dev string, live *frontLive, filter *globalFilterController) (*dns.Msg, error) {
	p, e := newFrontProxyAt(a.address, dev, 0, live, filter, "")
	if e != nil {
		return nil, e
	}
	q := new(dns.Msg).SetQuestion(a.name, a.qtype)
	handler := p.RequestHandler
	var admitted atomic.Bool
	p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
		if r.Req == nil {
			return errors.New("missing preview question")
		}
		if r.Addr.Addr().Unmap() != a.address || string(r.Proto) != a.transport || r.Req.Id != q.Id || len(r.Req.Question) != 1 || !strings.EqualFold(r.Req.Question[0].Name, a.name) || r.Req.Question[0].Qtype != a.qtype || r.Req.Question[0].Qclass != dns.ClassINET || !admitted.CompareAndSwap(false, true) {
			r.Res = new(dns.Msg).SetRcode(r.Req, dns.RcodeRefused)
			return nil
		}
		return handler(p, r)
	}
	if e = p.Start(ctx); e != nil {
		return nil, e
	}
	defer func() {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Shutdown(c)
	}()
	proto := proxy.Proto(a.transport)
	ep, e := netip.ParseAddrPort(p.Addr(proto).String())
	if e != nil || ep.Addr().Unmap() != a.address || ep.Port() == 53 || ep.Port() == 65155 || ep.Port() == 0 {
		return nil, errors.New("unexpected preview listener endpoint")
	}
	// An ordinary local source socket models the native sender; the locked
	// kernel BPF is the local-ingress guard, not a firmware compatibility proof.
	// A complete independent native scope is read again inside the single
	// upstream admission before the actual candidate wire exchange.
	c := &dns.Client{Net: a.transport, Timeout: 30 * time.Second, Dialer: stockPreviewLocalDialer(a.address, a.transport)}
	r, _, e := scopePreviewExchange(ctx, c, q, ep.String())
	if e != nil || r == nil || r.Id != q.Id || !matchesQuestion(r, q.Question[0]) {
		return nil, errors.New("local preview query unverified")
	}
	return r, nil
}

// Bound the local connection independently; miekg/dns copies a supplied
// Dialer and its configured Timeout also caps the subsequent DNS read. Keep
// the existing candidate read budget and use only a child deadline for dial.
func scopePreviewExchange(ctx context.Context, c *dns.Client, q *dns.Msg, endpoint string) (*dns.Msg, time.Duration, error) {
	dialCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	co, e := c.DialContext(dialCtx, endpoint)
	cancel()
	if e != nil {
		return nil, 0, e
	}
	defer co.Close()
	if e = ctx.Err(); e != nil {
		return nil, 0, e
	}
	return c.ExchangeWithConnContext(ctx, q, co)
}

// stockPreviewLocalDialer selects only the local source address, never a
// device or special mark. This models an ordinary stock-like sender.
func stockPreviewLocalDialer(address netip.Addr, transport string) *net.Dialer {
	var source net.Addr = &net.UDPAddr{IP: address.AsSlice()}
	if transport == "tcp" {
		source = &net.TCPAddr{IP: address.AsSlice()}
	}
	return &net.Dialer{LocalAddr: source}
}
