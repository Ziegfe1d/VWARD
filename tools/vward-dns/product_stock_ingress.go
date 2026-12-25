package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
)

// The LAN ingress role filters and meters before the stock DNS cache, then
// delegates an unblocked query to that stock resolver. Unlike its upstream role
// (newFrontProxy), this listener must never be selected as a native upstream.
// Admission is independent of socket ownership: a current route/DoH/cache
// contract must positively permit the entire stock path. A digest is checked
// before and after each exchange, not a held lock across the nested relay.
type stockIngressPath struct {
	endpoint  string
	admission func() string
	owner     func() bool
}

func (s *stockIngressPath) revision() string {
	if s == nil || s.admission == nil || s.owner == nil {
		return ""
	}
	// Never send a native forwarding request to another LAN address, the public
	// network, or this local ingress port. Production chooses nativeLocalEndpoint.
	ep, e := netip.ParseAddrPort(s.endpoint)
	if e != nil || ep.Addr() != routerLoopback || ep.Port() == 0 {
		return ""
	}
	v := s.admission()
	if !digestOK(v) {
		return ""
	}
	return v
}
func (s *stockIngressPath) resolve(q *dns.Msg, proto proxy.Proto, revision string) (*dns.Msg, error) {
	no := errors.New("stock ingress path unavailable")
	if q == nil || !digestOK(revision) || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET {
		return nil, no
	}
	// Local names use this same bounded exchange and omit all EDNS options.
	// Avoid a redundant initial full owner scan in addition to the fresh
	// proofs immediately before and after the network request.
	localName := globalLocalName(q.Question[0].Name)
	// Preserve DNSSEC's DO/CD semantics but NEVER forward caller-selected ECS,
	// cookies, padding, NSID or other options. No alternate resolver / transport
	// policy is permitted. UDP truncation may retry the same verified TCP owner.
	out := new(dns.Msg).SetQuestion(q.Question[0].Name, q.Question[0].Qtype)
	out.RecursionDesired = q.RecursionDesired
	out.CheckingDisabled = q.CheckingDisabled
	if opt := q.IsEdns0(); !localName && opt != nil {
		out.SetEdns0(1232, opt.Do())
	}
	send := func(network string) (*dns.Msg, error) {
		if s.revision() != revision || !s.owner() {
			return nil, no
		}
		d := &net.Dialer{Timeout: time.Second}
		if network == "tcp" {
			d.LocalAddr = &net.TCPAddr{IP: routerLoopback.AsSlice()}
		} else {
			d.LocalAddr = &net.UDPAddr{IP: routerLoopback.AsSlice()}
		}
		c := &dns.Client{Net: network, Dialer: d, Timeout: time.Second}
		queryCtx, cancel := context.WithTimeout(context.Background(), time.Second)
		defer cancel()
		r, _, err := c.ExchangeContext(queryCtx, out, s.endpoint)
		if err != nil || r == nil || r.Id != out.Id || r.Opcode != dns.OpcodeQuery || !matchesQuestion(r, q.Question[0]) || r.IsTsig() != nil || s.revision() != revision || !s.owner() {
			return nil, no
		}
		return r, nil
	}
	network := "udp"
	if proto == proxy.ProtoTCP {
		network = "tcp"
	} else if proto != proxy.ProtoUDP {
		return nil, no
	}
	r, e := send(network)
	if e != nil {
		return nil, e
	}
	if r.Truncated && network == "udp" {
		r, e = send("tcp")
		if e != nil {
			return nil, e
		}
	}
	if r.Truncated {
		return nil, no
	}
	r.Id = q.Id
	// Avoid returning private upstream EDNS options or signed metadata that is
	// no longer valid for this transaction. DNSSEC records themselves remain.
	for i := len(r.Extra) - 1; i >= 0; i-- {
		if opt, ok := r.Extra[i].(*dns.OPT); ok {
			opt.Option = nil
			if q.IsEdns0() == nil {
				r.Extra = append(r.Extra[:i], r.Extra[i+1:]...)
			}
		}
	}
	return r, nil
}

func newStockIngressProxy(address, address6 netip.Addr, port int, iface string, direct directPeerGate, path *stockIngressPath, filter *globalFilterController, token string, meter *filtermeter.Meter) (*proxy.Proxy, error) {
	no := errors.New("explicit stock ingress and verified LAN binding required")
	if !address.Is4() || (!address.IsPrivate() && address != routerLoopback) || (address6.IsValid() && (!address6.Is6() || address6.Is4In6() || (!directLANAddress(address6) && !(address == routerLoopback && address6.IsLoopback())))) || iface == "" || len(iface) > 15 || direct == nil || path == nil || filter == nil || port < 0 || port > 65535 || port == 53 || meter == nil {
		return nil, no
	}
	udp := []*net.UDPAddr{{IP: address.AsSlice(), Port: port}}
	tcp := []*net.TCPAddr{{IP: address.AsSlice(), Port: port}}
	if address6.IsValid() {
		udp = append(udp, &net.UDPAddr{IP: address6.AsSlice(), Port: port})
		tcp = append(tcp, &net.TCPAddr{IP: address6.AsSlice(), Port: port})
	}
	return proxy.New(&proxy.Config{
		PlainDNSListenConfig: directBoundListenConfig(iface), UDPListenAddr: udp, TCPListenAddr: tcp,
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: []upstream.Upstream{deniedFrontUpstream{}}},
		MaxGoroutines:  maxDNSQueries, Logger: slog.New(slog.DiscardHandler),
		RequestHandler: func(_ *proxy.Proxy, r *proxy.DNSContext) error {
			respond := func(code int) error { r.Res = new(dns.Msg).SetRcode(r.Req, code); return nil }
			if r.Req.Opcode != dns.OpcodeQuery || r.Req.IsTsig() != nil || len(r.Req.Question) != 1 || r.Req.Question[0].Qclass != dns.ClassINET {
				return respond(dns.RcodeRefused)
			}
			q := r.Req.Question[0]
			name := strings.ToLower(q.Name)
			peer := r.Addr.Addr().Unmap()
			local := peer == routerLoopback || peer == address || peer == address6 || peer.IsLoopback() && peer.Is6()
			if name == "vward-dns.invalid." || strings.HasSuffix(name, ".vward-dns.invalid.") {
				// Private metrics challenge only; the upstream role cannot cause a loop
				// through the ingress even if a native upstream is misconfigured.
				if peer == routerLoopback && token != "" && name == token+"."+filterStatsName && q.Qtype == dns.TypeTXT {
					state := filter.snapshot()
					r.Res = globalStatsAnswer(r.Req, meter, state.rules != nil, true, state.generation)
					fitMetricsWire(r)
					return nil
				}
				return respond(dns.RcodeRefused)
			}
			if local {
				return respond(dns.RcodeRefused)
			}
			if _, ok := dns.IsDomainName(name); !ok {
				return respond(dns.RcodeRefused)
			}
			dst := address
			if peer.Is6() {
				dst = address6
			}
			tr := observeDirectTransport(r, dst)
			allowed, id := direct(peer, tr)
			if !allowed || !tr.verified() {
				return respond(dns.RcodeRefused)
			}
			revision := path.revision()
			state := filter.snapshot()
			if revision == "" || state.generation == "hold" {
				return respond(dns.RcodeServerFailure)
			}
			rules := state.rules
			if state.live != nil {
				rules = state.live.policyFor(id)
			}
			blocked := false
			if rules != nil {
				defer func() { meter.Record(id, blocked) }()
			}
			if rules.BlocksQuery(name) {
				blocked = true
				r.Res = filteredNameError(r.Req)
				return nil
			}
			reply, e := path.resolve(r.Req, r.Proto, revision)
			if e != nil {
				return respond(dns.RcodeServerFailure)
			}
			// Device or policy revocation while native DNS was in flight is
			// not permission to release an answer under the old decision.
			allowedNow, idNow := direct(peer, tr)
			latest := filter.snapshot()
			latestRules := latest.rules
			if latest.live != nil {
				latestRules = latest.live.policyFor(idNow)
			}
			if !allowedNow || idNow != id || latest.generation == "hold" || latest.generation != state.generation || latestRules != rules {
				return respond(dns.RcodeServerFailure)
			}
			if rules.BlocksAnswer(name, reply) {
				blocked = true
				r.Res = filteredNameError(r.Req)
				return nil
			}
			r.Res = reply
			return nil
		}})
}

// A narrow concrete admission path for an explicitly addressed LAN listener.
// Existing native observation rejects custom DNS profiles, scoped/unknown DNS
// rows and custom route policies. Only ordinary-only is admitted here, so a
// native-origin query cannot silently lose a selected VPN/DoH path. A general
// two-role deployment still needs an independent native relay/cache contract.
// This command never advertises the port, redirects packets, or changes :53.
func stockIngressOrdinaryRevision(p nativeFrontObservation, iface string, address netip.Addr, ordinary, wan, selection string) string {
	if p.State != "observed" || !digestOK(p.ConfigSHA) || p.ClientPathVerified || p.WriteAuthorized || p.Zones == nil || len(p.Zones) != 0 || p.VPNTunnel != "" || p.VPNDevice != "" || p.ScopeQuery != "" || p.ScopeDNSHash != "" || p.LANDevice != iface || p.LANAddress != address.String() || p.Ordinary != ordinary || p.OrdinaryDevice != wan || p.OrdinaryDevice == p.LANDevice || !validFrontOrdinary(p) {
		return ""
	}
	if selection != "none" && !(strings.HasPrefix(selection, "none:") && digestOK(strings.TrimPrefix(selection, "none:"))) {
		return ""
	}
	raw, e := json.Marshal(p)
	if e != nil {
		return ""
	}
	return frontStampDigest("VWARD-STOCK-INGRESS-ORDINARY-V1\n" + string(raw) + "\n" + selection)
}

func serveOrdinaryStockIngress(segment string, address netip.Addr, port int, iface string, direct directPeerGate, filter *globalFilterController, statsDir, ordinary, wan string, guard *globalGuard) error {
	no := errors.New("ordinary stock ingress admission unavailable")
	if !frontName(segment) || !address.Is4() || !address.IsPrivate() || direct == nil || guard == nil || !guard.current() || frontUpdateBarrier() || !frontSelectionAbsentAt(frontStateDir) {
		return no
	}
	lock, e := frontLock("listener.lock")
	if e != nil {
		return e
	}
	defer lock.Close()
	if frontUpdateBarrier() || !frontSelectionAbsentAt(frontStateDir) || !observedFirmwareNativeDNS() {
		return no
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	type proof struct {
		revision, stamp string
		expires         time.Time
	}
	var lease atomic.Pointer[proof]
	refresh := func() bool {
		if !guard.current() || frontUpdateBarrier() || !frontSelectionAbsentAt(frontStateDir) {
			return false
		}
		stamp := frontInputsStamp(false)
		plan, e := readNativeLANFront(ctx, segment, address)
		if e != nil {
			return false
		}
		old, e := frontDohEver()
		if e != nil {
			return false
		}
		selection, _, scopes, e := frontDoHChoice(plan.Zones, old)
		if e != nil || len(scopes) != 0 {
			return false
		}
		revision := stockIngressOrdinaryRevision(plan, iface, address, ordinary, wan, selection)
		if revision == "" || stamp != frontInputsStamp(false) || !guard.current() || frontUpdateBarrier() || !frontSelectionAbsentAt(frontStateDir) || !observedFirmwareNativeDNS() {
			return false
		}
		if prev := lease.Load(); prev != nil && (prev.revision != revision || prev.stamp != stamp) {
			return false
		}
		lease.Store(&proof{revision, stamp, time.Now().Add(frontLeaseTime)})
		return true
	}
	if !refresh() {
		return no
	}
	path := &stockIngressPath{endpoint: nativeLocalEndpoint, owner: observedFirmwareNativeDNS, admission: func() string {
		p := lease.Load()
		if p == nil || !time.Now().Before(p.expires) || !guard.current() || frontUpdateBarrier() || p.stamp != frontInputsStamp(false) {
			return ""
		}
		return p.revision
	}}
	token, e := newReceiptToken()
	if e != nil {
		return e
	}
	meter := filtermeter.New(64)
	p, e := newStockIngressProxy(address, netip.Addr{}, port, iface, direct, path, filter, "", meter)
	if e != nil {
		return e
	}
	if e = p.Start(ctx); e != nil {
		return e
	}
	shutdown := func(p *proxy.Proxy) {
		c, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = p.Shutdown(c)
	}
	defer shutdown(p)
	metrics, e := newStockIngressMetricsProxy(meter, filter, token)
	if e != nil {
		return e
	}
	if e = metrics.Start(ctx); e != nil {
		return e
	}
	defer shutdown(metrics)
	release, e := publishReceipt(statsDir, metrics.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		return e
	}
	defer release()
	go filter.run(ctx)
	fmt.Println("stock DNS ingress locally ready; native_binding=unchanged; transparent_delivery=not_admitted")
	// One bounded native read at the existing front renewal cadence, never per
	// page or per query. Changes/expiration stop the role without a native write.
	ticker := time.NewTicker(frontRenew)
	defer ticker.Stop()
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
			if path.admission() == "" {
				lease.Store(nil)
				return no
			}
		case <-ticker.C:
			if !refresh() {
				lease.Store(nil)
				return no
			}
		}
	}
}

// A LAN-device-bound socket need not accept a packet from loopback even when
// the destination is one of the LAN interface's local addresses. This private
// stats-only loopback endpoint shares the exact ingress meter; no second
// resolver or upstream path is created. The challenge is never answered on LAN.
func newStockIngressMetricsProxy(meter *filtermeter.Meter, filter *globalFilterController, token string) (*proxy.Proxy, error) {
	if meter == nil || filter == nil || len(token) != 32 {
		return nil, errors.New("private ingress metrics unavailable")
	}
	// The existing receipt advertises one numeric endpoint; UDP truncation
	// must retry TCP on that exact port. An availability race is handled by
	// exclusive Start failure, never REUSEPORT or a different receipt port.
	reservation, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		return nil, err
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	if err = reservation.Close(); err != nil {
		return nil, err
	}
	return proxy.New(&proxy.Config{
		PlainDNSListenConfig: &net.ListenConfig{},
		UDPListenAddr:        []*net.UDPAddr{{IP: routerLoopback.AsSlice(), Port: port}},
		TCPListenAddr:        []*net.TCPAddr{{IP: routerLoopback.AsSlice(), Port: port}},
		UpstreamConfig:       &proxy.UpstreamConfig{Upstreams: []upstream.Upstream{deniedFrontUpstream{}}},
		MaxGoroutines:        4, Logger: slog.New(slog.DiscardHandler),
		RequestHandler: func(_ *proxy.Proxy, r *proxy.DNSContext) error {
			if r.Addr.Addr().Unmap() == routerLoopback && r.Req.Opcode == dns.OpcodeQuery && r.Req.IsTsig() == nil && len(r.Req.Question) == 1 {
				q := r.Req.Question[0]
				if q.Qclass == dns.ClassINET && q.Qtype == dns.TypeTXT && strings.EqualFold(q.Name, token+"."+filterStatsName) {
					state := filter.snapshot()
					r.Res = globalStatsAnswer(r.Req, meter, state.rules != nil, true, state.generation)
					fitMetricsWire(r)
					return nil
				}
			}
			r.Res = new(dns.Msg).SetRcode(r.Req, dns.RcodeRefused)
			return nil
		}})
}
