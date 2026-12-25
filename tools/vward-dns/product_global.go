package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
)

const globalPort = 65155

var globalReserved = func() []netip.Prefix {
	var p []netip.Prefix
	for _, s := range strings.Fields("0.0.0.0/8 10.0.0.0/8 100.64.0.0/10 127.0.0.0/8 169.254.0.0/16 172.16.0.0/12 192.0.0.0/24 192.0.2.0/24 192.88.99.0/24 192.168.0.0/16 198.18.0.0/15 198.51.100.0/24 203.0.113.0/24 224.0.0.0/4 240.0.0.0/4") {
		p = append(p, netip.MustParsePrefix(s))
	}
	return p
}()

// Returning to native loopback DNS after it forwarded to this listener would
// permit recursion. Only explicit numeric public upstreams are allowed.
func parseGlobalPublicEndpoint(s string) (netip.AddrPort, error) {
	no := errors.New("ordinary DNS requires explicit public IPv4 upstream and port")
	ap, e := netip.ParseAddrPort(s)
	if e != nil || !ap.Addr().Is4() || ap.Port() == 0 || !ap.Addr().IsGlobalUnicast() {
		return netip.AddrPort{}, no
	}
	for _, p := range globalReserved {
		if p.Contains(ap.Addr()) {
			return netip.AddrPort{}, no
		}
	}
	return ap, nil
}
func globalPublicEndpoint(s string) (netip.AddrPort, error) {
	ap, e := parseGlobalPublicEndpoint(s)
	if e != nil {
		return netip.AddrPort{}, e
	}
	no := errors.New("ordinary DNS local interface inventory unavailable or endpoint is local")
	locals, e := net.InterfaceAddrs()
	if e != nil {
		return netip.AddrPort{}, no
	}
	for _, a := range locals {
		if ip, e := netip.ParsePrefix(a.String()); e == nil && ip.Addr().Unmap() == ap.Addr() {
			return netip.AddrPort{}, no
		}
	}
	return ap, nil
}

// Explicit egress remains bound for every UDP, TCP or TLS exchange; invalid
// replacements and unavailable interfaces fail without an unbound fallback.
func globalBoundDialer(device string, vpn bool) (dialContext, error) {
	no := errors.New("selected DNS egress is unavailable or has the wrong interface kind")
	admitted := func(i *net.Interface) bool {
		return i.Flags&net.FlagUp != 0 && i.Flags&net.FlagLoopback == 0 && (i.Flags&net.FlagPointToPoint != 0) == vpn
	}
	first, e := net.InterfaceByName(device)
	if e != nil || !admitted(first) {
		return nil, no
	}
	underlying := interfaceDialer(device)
	return func(ctx context.Context, network, target string) (net.Conn, error) {
		if _, e := globalPublicEndpoint(target); e != nil {
			return nil, e
		}
		current, e := net.InterfaceByName(device)
		if e != nil || current.Index != first.Index || !admitted(current) {
			return nil, no
		}
		return underlying(ctx, network, target)
	}, nil
}

// Every request is filtered before dispatch. Ordinary, scoped VPN, and selected
// DoH have separate immutable upstream sets, no fallback between them.
func newGlobalProxy(address netip.Addr, port int, ordinary, vpn []upstream.Upstream, vpnZones []string, plan *filtercmd.ServicePlan, rules *dnsfilter.Policy, token string, direct directPeerGate, observed ...string) (*proxy.Proxy, error) {
	return newGuardedGlobalProxy(address, port, ordinary, vpn, vpnZones, plan, rules, token, direct, nil, nil, observed...)
}
func newGuardedGlobalProxy(address netip.Addr, port int, ordinary, vpn []upstream.Upstream, vpnZones []string, plan *filtercmd.ServicePlan, rules *dnsfilter.Policy, token string, direct directPeerGate, guard *globalGuard, filter *globalFilterController, observed ...string) (*proxy.Proxy, error) {
	return newGuardedGlobalProxyNativeLocal(address, port, ordinary, vpn, vpnZones, plan, rules, token, direct, guard, filter, nil, observed...)
}
func newGuardedGlobalProxyNativeLocal(address netip.Addr, port int, ordinary, vpn []upstream.Upstream, vpnZones []string, plan *filtercmd.ServicePlan, rules *dnsfilter.Policy, token string, direct directPeerGate, guard *globalGuard, filter *globalFilterController, native *nativeLocalResolver, observed ...string) (*proxy.Proxy, error) {
	return newGuardedGlobalProxyDual(address, netip.Addr{}, port, ordinary, vpn, vpnZones, plan, rules, token, direct, guard, filter, native, observed...)
}
func newGuardedGlobalProxyDual(address, address6 netip.Addr, port int, ordinary, vpn []upstream.Upstream, vpnZones []string, plan *filtercmd.ServicePlan, rules *dnsfilter.Policy, token string, direct directPeerGate, guard *globalGuard, filter *globalFilterController, native *nativeLocalResolver, observed ...string) (*proxy.Proxy, error) {
	if len(ordinary) != 1 || (len(vpnZones) > 0) != (len(vpn) > 0) {
		return nil, errors.New("global DNS requires exactly one ordinary upstream and explicit VPN scope binding")
	}
	if address != routerLoopback && (!address.Is4() || !address.IsPrivate() || direct == nil) {
		return nil, errors.New("global DNS requires loopback or explicitly admitted private LAN listener")
	}
	if address6.IsValid() && (!address6.Is6() || address6.Is4In6() || direct == nil || (!directLANAddress(address6) && !(address == routerLoopback && address6.IsLoopback()))) {
		return nil, errors.New("IPv6 direct listener not admitted")
	}
	udpAddrs := []*net.UDPAddr{{IP: address.AsSlice(), Port: port}}
	tcpAddrs := []*net.TCPAddr{{IP: address.AsSlice(), Port: port}}
	if address6.IsValid() {
		udpAddrs = append(udpAddrs, &net.UDPAddr{IP: address6.AsSlice(), Port: port})
		tcpAddrs = append(tcpAddrs, &net.TCPAddr{IP: address6.AsSlice(), Port: port})
	}
	var vpnConfig *proxy.CustomUpstreamConfig
	if len(vpn) > 0 {
		vpnConfig = proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: vpn}, false, 0, false)
	}
	limit := 0
	if direct != nil {
		limit = 64
	}
	meter := filtermeter.New(limit)
	generation := "off"
	if rules != nil {
		generation = "manual"
	}
	if len(observed) == 1 && digestOK(observed[0]) && rules != nil {
		generation = observed[0]
	}
	if filter == nil {
		filter = &globalFilterController{state: globalFilterState{rules: rules, generation: generation}}
	}
	return proxy.New(&proxy.Config{UDPListenAddr: udpAddrs, TCPListenAddr: tcpAddrs, UpstreamConfig: &proxy.UpstreamConfig{Upstreams: ordinary}, UpstreamMode: proxy.UpstreamModeParallel, MaxGoroutines: maxDNSQueries, Logger: slog.New(slog.DiscardHandler), RequestHandler: func(p *proxy.Proxy, req *proxy.DNSContext) error {
		refuse := func() error { req.Res = new(dns.Msg).SetRcode(req.Req, dns.RcodeRefused); return nil }
		peer := req.Addr.Addr().Unmap()
		local := peer == routerLoopback || peer == address || peer == address6
		allowed, id := local, filtermeter.ID(0)
		if !local && direct != nil {
			localAddress := address
			if peer.Is6() {
				localAddress = address6
			}
			transport := observeDirectTransport(req, localAddress)
			allowed, id = direct(peer, transport)
			if !transport.verified() {
				id = 0
			}
		}
		if !allowed || req.Req.Opcode != dns.OpcodeQuery || len(req.Req.Question) != 1 || req.Req.Question[0].Qclass != dns.ClassINET {
			return refuse()
		}
		if !guard.current() {
			req.Res = new(dns.Msg).SetRcode(req.Req, dns.RcodeServerFailure)
			return nil
		}
		state := filter.snapshot()
		rules := state.rules
		if state.live != nil {
			rules = state.live.policyFor(id)
		}
		generation := state.generation
		q := req.Req.Question[0]
		name := strings.ToLower(q.Name)
		// Control namespace is never sent upstream. Private receipt only exposes
		// local observed counts, never native activation.
		if name == "vward-dns.invalid." || strings.HasSuffix(name, ".vward-dns.invalid.") {
			if peer == routerLoopback && q.Qtype == dns.TypeTXT && token != "" && name == token+"."+filterStatsName {
				req.Res = globalStatsAnswer(req.Req, meter, rules != nil, direct != nil, generation)
				fitMetricsWire(req)
				return nil
			}
			return refuse()
		}
		if _, ok := dns.IsDomainName(name); !ok {
			return refuse()
		}
		if globalLocalName(name) && (native == nil || direct == nil || local) {
			return refuse()
		}
		blocked := false
		if rules != nil {
			defer func() { meter.Record(id, blocked) }()
		}
		if rules.BlocksQuery(name) {
			blocked = true
			req.Res = filteredNameError(req.Req)
			return nil
		}
		if globalLocalName(name) {
			r, err := native.resolve(req.Req, req.Proto)
			if err != nil {
				req.Res = new(dns.Msg).SetRcode(req.Req, dns.RcodeServerFailure)
				return nil
			}
			req.Res = r
			if rules.BlocksAnswer(name, r) {
				blocked = true
				req.Res = filteredNameError(req.Req)
			}
			return nil
		}
		req.CustomUpstreamConfig = plan.Select(name)
		if req.CustomUpstreamConfig == nil && inScope(name, vpnZones) {
			req.CustomUpstreamConfig = vpnConfig
		}
		e := p.Resolve(req)
		if e == nil && rules.BlocksAnswer(name, req.Res) {
			blocked = true
			req.Res = filteredNameError(req.Req)
			return nil
		}
		return e
	}})
}

func globalServeCLI(args []string) error {
	f := flag.NewFlagSet("serve-global", flag.ContinueOnError)
	addr := f.String("address", "127.0.0.1", "specific local DNS address")
	addr6 := f.String("address6", "", "optional admitted IPv6 LAN address on the same interface")
	port := f.Int("port", globalPort, "fixed optional global DNS port")
	ordinary := f.String("ordinary", "", "explicit documented external numeric DNS endpoint")
	ordinaryInterface := f.String("ordinary-interface", "", "explicit ordinary non-tunnel egress")
	routePolicy := f.String("route-policy", "", "complete private protected-route snapshot")
	vpnTunnel := f.String("vpn-tunnel", "", "explicit protected DNS tunnel")
	vpnScope := f.String("vpn-scope", "", "owned private VPN DNS scope")
	planPath, catalogPath := scopedDoHFlags(f)
	dohEgress := f.String("doh-egress", "", "explicit selected DoH transport: ordinary or vpn")
	rulesPath := f.String("filter-rules", "", "owned explicit rule file")
	store := f.String("filter-store", "", "owned compiled filter store")
	generation := f.String("filter-generation", "", "exact owner-approved generation")
	off := f.Bool("filter-disabled", false, "explicitly disabled filter; no policy implicit")
	statsDir := f.String("filter-stats-dir", "", "owned private tmpfs receipt directory")
	inventory := f.String("direct-client-inventory", "", "optional explicitly trusted direct LAN inventory")
	inventory6 := f.String("direct-client-inventory6", "", "optional explicitly trusted IPv6 inventory for the same LAN")
	allLAN := f.Bool("direct-lan-all", false, "explicit admitted LAN prefix, unknown clients use base filter")
	nativeLocal := f.Bool("native-local", false, "resolve local names only via verified firmware DNS on direct listener")
	nativeIngress := f.String("native-ingress", "", "explicit alternate LAN ingress for verified ordinary-only native DNS segment; no redirection")
	if e := f.Parse(args); e != nil {
		return e
	}
	nativeIngressRequested := false
	f.Visit(func(v *flag.Flag) {
		if v.Name == "native-ingress" {
			nativeIngressRequested = true
		}
	})
	if nativeIngressRequested && *nativeIngress == "" {
		return errors.New("explicit nonempty native ingress segment required")
	}
	if f.NArg() != 0 || *port != globalPort || *statsDir == "" || *ordinaryInterface == "" || *routePolicy == "" {
		return errors.New("explicit global configuration and reserved optional global port required")
	}
	host, e := netip.ParseAddr(*addr)
	if e != nil || host != routerLoopback && (!host.Is4() || !host.IsPrivate() || *inventory == "") {
		return errors.New("private global DNS listener not admitted")
	}
	var host6 netip.Addr
	if (*addr6 != "") != (*inventory6 != "") {
		return errors.New("both IPv6 address and direct inventory required")
	}
	if *addr6 != "" {
		host6, e = netip.ParseAddr(*addr6)
		if e != nil || !host6.Is6() || !directLANAddress(host6) || host == routerLoopback || *inventory == "" {
			return errors.New("dual-direct LAN listener not admitted")
		}
	}
	ep, e := globalPublicEndpoint(*ordinary)
	if e != nil {
		return e
	}
	if e = validateScopedDoHFlags(f, *planPath, *catalogPath, true); e != nil {
		return e
	}
	if (*planPath != "") != (*dohEgress != "") || (*dohEgress != "" && *dohEgress != "ordinary" && *dohEgress != "vpn") {
		return errors.New("selected DoH requires explicit transport")
	}
	if (*vpnTunnel != "") != (*vpnScope != "" || *dohEgress == "vpn") || *vpnTunnel == *ordinaryInterface {
		return errors.New("VPN DNS requires separate explicit tunnel and scope or selected DoH binding")
	}
	// A selected pack may carry explicitly supplied manual rules/exceptions.
	// Off remains exclusive; a blank/malformed generation is never admitted.
	if (*store != "") != (*generation != "") || (*store != "" && !digestOK(*generation)) || (*off && (*store != "" || *rulesPath != "")) || (!*off && *store == "" && *rulesPath == "") {
		return errors.New("choose exactly one explicit filter policy mode")
	}

	if nativeIngressRequested && (!*allLAN || *nativeLocal || !frontName(*nativeIngress) || host6.IsValid() || host == routerLoopback || *vpnTunnel != "" || *vpnScope != "" || *planPath != "" || *catalogPath != "" || *dohEgress != "" || (!*off && *store == "")) {
		return errors.New("stock ingress requires verified ordinary-only IPv4 LAN, approved filter pack or explicit off, no protected or DoH scope")
	}
	guard, e := loadGlobalGuard(*routePolicy, globalRouteArgs{*ordinary, *ordinaryInterface, *vpnTunnel, *vpnScope, *planPath, *catalogPath, *dohEgress})
	if e != nil {
		return e
	}
	var rules *dnsfilter.Policy
	var manual *dnsfilter.Policy
	var startupRev string
	if *rulesPath != "" {
		manual, e = loadProductFilter(*rulesPath)
		rules = manual
		if e != nil {
			return e
		}
	}
	var direct directPeerGate
	var directDigest, strictIface string
	if *allLAN && (*inventory == "" || host == routerLoopback) {
		return errors.New("all-LAN requires explicit non-loopback inventory")
	}
	if *inventory != "" {
		if host == routerLoopback {
			return errors.New("direct inventory requires private LAN address")
		}
		if *allLAN {
			direct, directDigest, strictIface, e = loadDirectAll(*inventory, host, *inventory6, host6)
		} else if host6.IsValid() {
			direct, directDigest, _, e = loadDirectPair(*inventory, host, *inventory6, host6)
		} else {
			direct, directDigest, e = loadDirectInventoryPinned(*inventory, host)
		}
		if e != nil {
			return e
		}
	}
	var native *nativeLocalResolver
	if *nativeLocal {
		if direct == nil || !observedFirmwareNativeDNS() {
			return errors.New("native local DNS owner unverified")
		}
		native = &nativeLocalResolver{endpoint: nativeLocalEndpoint, current: observedFirmwareNativeDNS}
	}
	gen := "off"
	if rules != nil {
		gen = "manual"
	}
	filter := &globalFilterController{state: globalFilterState{rules: rules, generation: gen}, store: *store, inventoryDigest: directDigest, manual: manual}
	if *store != "" {
		b, err := localFilterBudget(*store, 0)
		if err != nil {
			return err
		}
		v, err := filterpack.ReadIntent(*store)
		if err != nil || v.Mode != "on" || v.Requested != *generation || v.Prepared != *generation {
			return errors.New("global filter consent not verified")
		}
		startupRev = v.Revision
		if err = filter.activatePinned(startupRev, *generation, b); err != nil {
			return err
		}
		rules = filter.snapshot().rules
	}
	if *nativeIngress != "" {
		if !guard.current() || (*store != "" && !filter.startConsentCurrent(startupRev, *generation)) {
			return errors.New("stock ingress policy or filter consent changed")
		}
		return serveOrdinaryStockIngress(*nativeIngress, host, *port, strictIface, direct, filter, *statsDir, *ordinary, *ordinaryInterface, guard)
	}
	dial, e := globalBoundDialer(*ordinaryInterface, false)
	if e != nil {
		return e
	}
	normal := newTunnelUpstream(ep.String(), dial)

	var vdial dialContext
	var vpnZones []string
	var vpnServers []upstream.Upstream
	if *vpnTunnel != "" {
		vdial, e = globalBoundDialer(*vpnTunnel, true)
		if e != nil {
			return e
		}
	}
	if *vpnScope != "" {
		if !filepath.IsAbs(*vpnScope) || filepath.Clean(*vpnScope) != *vpnScope {
			return errors.New("private VPN scope required")
		}
		fi, n, e := filterpack.PrivateInput(filepath.Dir(*vpnScope), filepath.Base(*vpnScope), 17000)
		if e != nil {
			return e
		}
		raw, e := io.ReadAll(io.LimitReader(fi, 17001))
		fi.Close()
		if e != nil || len(raw) != n {
			return errors.New("invalid private VPN scope")
		}
		vpnZones, _, e = parseScope(string(raw))
		if e != nil {
			return e
		}
		for _, resolver := range resolvers {
			vpnServers = append(vpnServers, newTunnelUpstream(resolver, vdial))
		}
	}
	var plan *filtercmd.ServicePlan
	if *planPath != "" {
		d := dial
		if *dohEgress == "vpn" {
			d = vdial
		}
		plan, _, e = filtercmd.OpenServicePlan(*planPath, *catalogPath, validHost, &tls.Config{MinVersion: tls.VersionTLS12}, filtercmd.DialContext(d))
		if e != nil {
			return e
		}
		defer plan.Close()
	}
	if !globalUpstreamProof(normal) {
		return errors.New("explicit ordinary DNS path did not answer")
	}
	if len(vpnServers) > 0 {
		healthy := false
		for _, u := range vpnServers {
			if globalUpstreamProof(u) {
				healthy = true
				break
			}
		}
		if !healthy {
			return errors.New("explicit VPN DNS path did not answer")
		}
	}
	if *store != "" && !filter.startConsentCurrent(startupRev, *generation) {
		return errors.New("global filter consent changed during network checks")
	}
	token, e := newReceiptToken()
	if e != nil {
		return e
	}
	if !guard.current() {
		return errors.New("global route snapshot changed")
	}
	p, e := newGuardedGlobalProxyDual(host, host6, *port, []upstream.Upstream{normal}, vpnServers, vpnZones, plan, rules, token, direct, guard, filter, native, *generation)
	if e != nil {
		return e
	}
	if *allLAN {
		p.PlainDNSListenConfig = directBoundListenConfig(strictIface)
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if e = p.Start(ctx); e != nil {
		return e
	}
	release, e := publishReceipt(*statsDir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		_ = p.Shutdown(ctx)
		return e
	}
	defer release()
	go filter.run(ctx)
	fmt.Println("global DNS local listener ready; native_binding=not_admitted")
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return p.Shutdown(shutdown)
}

func globalUpstreamProof(u upstream.Upstream) bool {
	q := new(dns.Msg).SetQuestion("example.com.", dns.TypeA)
	r, e := u.Exchange(q)
	return e == nil && r != nil && matchesQuestion(r, q.Question[0]) && hasPublicIPv4(r)
}

// Local path receipt only. This command deliberately does not assert native
// DNS profile activation, and does not change it.
func globalProofCLI(args []string) error {
	f := flag.NewFlagSet("global-proof", flag.ContinueOnError)
	dir := f.String("stats-dir", "", "private receipt directory")
	gen := f.String("generation", "", "expected approved generation")
	if e := f.Parse(args); e != nil {
		return e
	}
	if f.NArg() != 0 || *dir == "" || !digestOK(*gen) {
		return errors.New("exact global receipt and generation required")
	}
	before, e := getReceipt(*dir)
	if e != nil || before.Endpoint != "127.0.0.1:65155" {
		return errors.New("fixed global endpoint not verified")
	}
	m, e := readReport(*dir)
	if e != nil || m.Scope != "global_listener" || !m.Enabled || m.Generation != *gen {
		return errors.New("global filter generation not verified")
	}
	after, e := getReceipt(*dir)
	if e != nil || before != after {
		return errors.New("global receipt changed")
	}
	fmt.Println("local_global_filter=verified;native_binding=not_admitted")
	return nil
}

// An explicit public ordinary resolver is not a native local name service.
// Never disclose single-label names or standard local-only suffixes to it.
func globalLocalName(name string) bool {
	n := strings.TrimSuffix(strings.ToLower(name), ".")
	if n == "" || !strings.Contains(n, ".") {
		return true
	}
	for _, suffix := range []string{"localhost", "local", "home.arpa", "lan", "internal"} {
		if n == suffix || strings.HasSuffix(n, "."+suffix) {
			return true
		}
	}
	// Recognize IPv6 host and delegation reverse names without sending a
	// private address to a public upstream. Unspecified low nibbles of a
	// partial name are zero-filled, so a private delegation is also local.
	if strings.HasSuffix(n, ".ip6.arpa") {
		rev := strings.Split(strings.TrimSuffix(n, ".ip6.arpa"), ".")
		if len(rev) > 32 {
			return true
		}
		var ip [16]byte
		for i := range rev {
			label := rev[len(rev)-1-i]
			digit, e := strconv.ParseUint(label, 16, 4)
			if e != nil || len(label) != 1 {
				return true
			}
			if i%2 == 0 {
				ip[i/2] = byte(digit) << 4
			} else {
				ip[i/2] |= byte(digit)
			}
		}
		a := netip.AddrFrom16(ip)
		if a.Is4In6() {
			for _, p := range globalReserved {
				if p.Contains(a.Unmap()) {
					return true
				}
			}
		}
		return a.IsPrivate() || !a.IsGlobalUnicast()
	}
	if strings.HasSuffix(n, ".in-addr.arpa") {
		rev := strings.Split(strings.TrimSuffix(n, ".in-addr.arpa"), ".")
		if len(rev) == 4 {
			ip, e := netip.ParseAddr(rev[3] + "." + rev[2] + "." + rev[1] + "." + rev[0])
			if e != nil {
				return true
			}
			for _, p := range globalReserved {
				if p.Contains(ip) {
					return true
				}
			}
		}
	}
	return false
}
