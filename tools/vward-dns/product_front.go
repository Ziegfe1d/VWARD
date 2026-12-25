package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
)

const frontCore = "/opt/share/vward/core/vward-core"
const frontIntent = "/opt/etc/vward/doh-service-intents.private"
const frontCatalog = "/opt/etc/vward/doh-catalog.private"
const frontBundled = "/opt/share/vward/console/services-catalog.json"
const frontFetched = "/opt/var/lib/vward/services/catalog.json"
const frontFilterStore = "/opt/var/lib/vward/ads-privacy-guard/filter-generations"
const frontStateDir = "/opt/var/lib/vward/dns-front"
const frontStatsDir = "/tmp/vward-filter-metrics"
const frontRuntimeDir = "/tmp/vward-dns-front"
const frontRenew = 5 * time.Minute
const frontLeaseTime = 12 * time.Minute

type frontOwner struct {
	Segment string `json:"segment"`
	Profile string `json:"profile"`
}
type nativeFrontObservation struct {
	State              string   `json:"state"`
	Reason             string   `json:"reason"`
	ConfigSHA          string   `json:"config_sha256"`
	Ordinary           string   `json:"ordinary"`
	OrdinaryServers    []string `json:"ordinary_servers"`
	OrdinaryDevice     string   `json:"ordinary_device"`
	VPNTunnel          string   `json:"vpn_tunnel"`
	VPNDevice          string   `json:"vpn_device"`
	Zones              []string `json:"zones"`
	LANDevice          string   `json:"lan_device,omitempty"`
	LANAddress         string   `json:"lan_address,omitempty"`
	ScopeQuery         string   `json:"scope_query,omitempty"`
	ScopeDNSHash       string   `json:"scope_dns_hash,omitempty"`
	ClientPathVerified bool     `json:"client_path_verified"`
	WriteAuthorized    bool     `json:"write_authorized"`
}

type frontLimited struct{ bytes.Buffer }

func (b *frontLimited) Write(p []byte) (int, error) {
	if len(p) > 32768-b.Len() {
		return 0, errors.New("native plan exceeded bound")
	}
	return b.Buffer.Write(p)
}
func frontName(s string) bool {
	if len(s) < 1 || len(s) > 32 {
		return false
	}
	for i, c := range s {
		if !(c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' || i > 0 && (c == '_' || c == '-' || c == '.')) {
			return false
		}
	}
	return true
}
func readNativeFront(ctx context.Context, owner frontOwner) (nativeFrontObservation, error) {
	no := errors.New("native profile or complete routing configuration unverified")
	if !frontName(owner.Segment) || !frontName(owner.Profile) {
		return nativeFrontObservation{}, no
	}
	return readNativeFrontPlan(ctx, []string{"dns-front-plan", owner.Segment, owner.Profile}, netip.Addr{}, "")
}

func readNativeLANFront(ctx context.Context, segment string, address netip.Addr) (nativeFrontObservation, error) {
	if !frontName(segment) || !address.Is4() || !address.IsPrivate() {
		return nativeFrontObservation{}, errors.New("invalid LAN selection")
	}
	return readNativeFrontPlan(ctx, []string{"dns-front-lan-plan", segment, address.String()}, address, "")
}

func readNativeLANScopeFront(ctx context.Context, segment string, address netip.Addr, q string) (nativeFrontObservation, error) {
	if !frontName(segment) || !address.Is4() || !address.IsPrivate() || !validHost(q) || globalLocalName(q) {
		return nativeFrontObservation{}, errors.New("invalid single scope")
	}
	return readNativeFrontPlan(ctx, []string{"dns-front-lan-plan", segment, address.String(), q}, address, q)
}
func readNativeFrontPlan(ctx context.Context, args []string, address netip.Addr, scope string) (nativeFrontObservation, error) {
	no := errors.New("native profile or complete routing configuration unverified")
	var coreStat unix.Stat_t
	if unix.Lstat(frontCore, &coreStat) != nil || coreStat.Mode&unix.S_IFMT != unix.S_IFREG || coreStat.Mode&0022 != 0 || coreStat.Mode&0100 == 0 || coreStat.Uid != uint32(os.Geteuid()) {
		return nativeFrontObservation{}, no
	}
	c, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	cmd := exec.CommandContext(c, frontCore, args...)
	var out frontLimited
	cmd.Stdout = &out
	cmd.Stderr = io.Discard
	cmd.WaitDelay = time.Second
	if e := cmd.Run(); e != nil {
		return nativeFrontObservation{}, no
	}
	var p nativeFrontObservation
	d := json.NewDecoder(bytes.NewReader(out.Bytes()))
	if !uniqueTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return p, no
	}
	d = json.NewDecoder(bytes.NewReader(out.Bytes()))
	d.DisallowUnknownFields()
	if d.Decode(&p) != nil || p.State != "observed" || !digestOK(p.ConfigSHA) || p.ClientPathVerified || p.WriteAuthorized || p.Zones == nil || len(p.Zones) > 64 || p.OrdinaryDevice == "" || (len(p.Zones) > 0) != (p.VPNDevice != "") || (p.VPNDevice != "") != (p.VPNTunnel != "") || p.OrdinaryDevice == p.VPNDevice {
		return p, no
	}
	for i, z := range p.Zones {
		if !validHost(z) || i > 0 && z <= p.Zones[i-1] {
			return p, no
		}
		for _, t := range p.Zones[:i] {
			if inScope(z, []string{t}) || inScope(t, []string{z}) {
				return p, no
			}
		}
	}
	if !validFrontOrdinary(p) {
		return p, no
	}
	if scope != "" {
		if p.ScopeQuery != scope || !digestOK(p.ScopeDNSHash) || len(p.Zones) > 1 || (len(p.Zones) == 1 && p.Zones[0] != scope) {
			return p, no
		}
	} else if p.ScopeQuery != "" || p.ScopeDNSHash != "" {
		return p, no
	}
	if address.IsValid() {
		if p.LANAddress != address.String() || p.LANDevice == p.OrdinaryDevice || p.LANDevice == p.VPNDevice {
			return p, no
		}
		if _, err := directLocalPrefix(p.LANDevice, address); err != nil {
			return p, no
		}
	} else if p.LANAddress != "" || p.LANDevice != "" {
		return p, no
	}
	return p, nil
}

// The saved CGI files are private owned settings; missing is the documented
// empty intent only if the parent is owned and not externally writable.
func frontPrivateInput(path string) ([]byte, bool, error) {
	no := errors.New("saved DoH input unverified")
	var dir unix.Stat_t
	if unix.Lstat(filepath.Dir(path), &dir) != nil || dir.Mode&unix.S_IFMT != unix.S_IFDIR || dir.Mode&0022 != 0 || dir.Uid != uint32(os.Geteuid()) {
		return nil, false, no
	}
	fd, e := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if errors.Is(e, unix.ENOENT) {
		return nil, false, nil
	}
	if e != nil {
		return nil, false, no
	}
	f := os.NewFile(uintptr(fd), "private intent")
	defer f.Close()
	var st, after unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) || st.Size < 1 || st.Size > 128<<10 {
		return nil, false, no
	}
	raw, e := io.ReadAll(io.LimitReader(f, 128<<10+1))
	if e != nil || int64(len(raw)) != st.Size || unix.Fstat(fd, &after) != nil || st.Size != after.Size || st.Ctim != after.Ctim || st.Mtim != after.Mtim {
		return nil, false, no
	}
	return raw, true, nil
}
func frontNoBindings(raw []byte) bool {
	if len(raw) == 0 || raw[len(raw)-1] != '\n' {
		return false
	}
	s := strings.TrimSuffix(string(raw), "\n")
	f := strings.Split(s, "\t")
	if len(f) != 2 || f[0] != "VWARD_DOH_INTENT_V1" {
		return false
	}
	n, e := strconv.ParseUint(f[1], 10, 32)
	return e == nil && n > 0 && n <= 99999999 && strconv.FormatUint(n, 10) == f[1]
}
func frontDoHChoice(zones []string, previousActive bool) (string, string, []filtercmd.NativeServiceScope, error) {
	raw, exists, e := frontPrivateInput(frontIntent)
	if e != nil {
		return "", "", nil, e
	}
	if !exists {
		if previousActive {
			return "", "", nil, errors.New("previously selected DoH intent missing")
		}
		return "none", "", nil, nil
	}
	if frontNoBindings(raw) {
		return "none:" + fmt.Sprintf("%x", sha256.Sum256(raw)), "", nil, nil
	}
	inv := frontBundled
	if _, e := os.Lstat(frontFetched); e == nil {
		inv = frontFetched
	} else if !os.IsNotExist(e) {
		return "", "", nil, e
	}
	selection, scopes, e := filtercmd.SavedIntentNativeScopes(frontIntent, frontCatalog, inv, zones)
	if e != nil || len(scopes) == 0 {
		return "", "", nil, errors.New("selected service crosses native protected scope or is incomplete")
	}
	for _, scope := range scopes {
		if scope.Exit == "mixed" {
			return "", "", nil, errors.New("selected service crosses native protected scope or is incomplete")
		}
	}
	return selection, inv, scopes, nil
}

func equalFrontScopes(a, b []filtercmd.NativeServiceScope) bool {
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
func frontBootstrap(u upstream.Upstream) func(string) (netip.Addr, error) {
	return func(host string) (netip.Addr, error) {
		q := new(dns.Msg).SetQuestion(dns.Fqdn(host), dns.TypeA)
		r, e := u.Exchange(q)
		if e != nil || r == nil || r.Rcode != dns.RcodeSuccess {
			return netip.Addr{}, errors.New("selected DoH bootstrap unavailable")
		}
		name := q.Question[0].Name
		seen := map[string]bool{}
		for i := 0; i < 8; i++ {
			if seen[name] {
				break
			}
			seen[name] = true
			next := ""
			for _, rr := range r.Answer {
				switch a := rr.(type) {
				case *dns.A:
					if strings.EqualFold(a.Hdr.Name, name) {
						if ip, ok := netip.AddrFromSlice(a.A); ok {
							ap, e := parseGlobalPublicEndpoint(netip.AddrPortFrom(ip.Unmap(), 443).String())
							if e == nil {
								return ap.Addr(), nil
							}
						}
					}
				case *dns.CNAME:
					if strings.EqualFold(a.Hdr.Name, name) {
						if next != "" && !strings.EqualFold(next, a.Target) {
							return netip.Addr{}, errors.New("ambiguous DoH bootstrap")
						}
						next = strings.ToLower(a.Target)
					}
				}
			}
			if next == "" {
				break
			}
			name = next
		}
		return netip.Addr{}, errors.New("selected DoH bootstrap unavailable")
	}
}

type frontDispatch struct {
	nativeChecked   time.Time
	statusDevice    string
	statusIndex     int
	native          nativeFrontObservation
	selection       string
	ordinary, vpn   *proxy.CustomUpstreamConfig
	plan            *filtercmd.ServicePlan
	expires         time.Time
	normalUp, vpnUp upstream.Upstream
	dohViaVPN       bool
	mixedRoutes     map[string]bool // non-nil only when both existing exits are in use
	mixedVPNDevice  string
	mixedVPNIndex   int
	dohInventory    string
	fallback        *frontDoHFallback
}

func (d *frontDispatch) close() {
	if d == nil {
		return
	}
	if d.plan != nil {
		d.plan.Close()
	}
	if d.ordinary != nil {
		_ = d.ordinary.Close()
	}
	if d.vpn != nil {
		_ = d.vpn.Close()
	}
}
func (d *frontDispatch) choose(name string) *proxy.CustomUpstreamConfig {
	if d.plan != nil {
		if p := d.plan.Select(name); p != nil {
			return p
		}
	}
	if inScope(name, d.native.Zones) {
		return d.vpn
	}
	return d.ordinary
}

type frontLive struct {
	reporting bool
	mu        sync.RWMutex
	routes    *frontDispatch
	held      bool
}

func (l *frontLive) hold() {
	l.mu.Lock()
	l.held = true
	if d := l.routes; d != nil && d.fallback != nil {
		for id := range d.fallback.states {
			applyFrontDoHFallback(d, id, false, time.Time{})
		}
		d.fallback.states = map[string]*scopedFallbackState{}
		d.fallback.observed = nil
		if l.reporting {
			clearFrontDoHReport()
		}
	}
	l.mu.Unlock()
}
func (l *frontLive) swap(d *frontDispatch) {
	l.mu.Lock()
	old := l.routes
	l.routes = d
	l.held = false
	if l.reporting {
		clearFrontDoHReport()
	}
	l.mu.Unlock()
	if old != d {
		old.close()
	}
}
func (l *frontLive) read() (d *frontDispatch, release func(), ok bool) {
	l.mu.RLock()
	d = l.routes
	if l.held || d == nil || !time.Now().Before(d.expires) {
		l.mu.RUnlock()
		return nil, func() {}, false
	}
	return d, l.mu.RUnlock, true
}
func (l *frontLive) renew(p nativeFrontObservation, selection string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	d := l.routes
	if d == nil || d.selection != selection || d.native.Ordinary != p.Ordinary || strings.Join(d.native.OrdinaryServers, "\n") != strings.Join(p.OrdinaryServers, "\n") || d.native.OrdinaryDevice != p.OrdinaryDevice || d.native.VPNDevice != p.VPNDevice || d.native.VPNTunnel != p.VPNTunnel || strings.Join(d.native.Zones, "\n") != strings.Join(p.Zones, "\n") {
		return false
	}
	if d.plan != nil && (d.native.ConfigSHA != p.ConfigSHA || !d.mixedInterfaceVerified(p)) {
		return false
	}
	d.native = p
	d.nativeChecked = time.Now()
	d.expires = time.Now().Add(frontLeaseTime)
	l.held = false
	return true
}
func validFrontOrdinary(p nativeFrontObservation) bool {
	if len(p.OrdinaryServers) < 1 || len(p.OrdinaryServers) > 2 || p.OrdinaryServers[0] != p.Ordinary {
		return false
	}
	for i, endpoint := range p.OrdinaryServers {
		if _, e := parseGlobalPublicEndpoint(endpoint); e != nil || (i > 0 && endpoint == p.Ordinary) {
			return false
		}
	}
	return true
}
func verifiedFrontOrdinary(p nativeFrontObservation, dial dialContext, proof func(upstream.Upstream) bool) ([]upstream.Upstream, error) {
	if !validFrontOrdinary(p) {
		return nil, errors.New("ordinary DNS inventory unverified")
	}
	var servers []upstream.Upstream
	for _, endpoint := range p.OrdinaryServers {
		u := newTunnelUpstream(endpoint, dial)
		if !proof(u) {
			_ = u.Close()
			for _, old := range servers {
				_ = old.Close()
			}
			return nil, errors.New("ordinary DNS path unverified")
		}
		servers = append(servers, u)
	}
	return servers, nil
}
func buildFrontDispatch(p nativeFrontObservation, selection, inv string, scopes []filtercmd.NativeServiceScope, filter *globalFilterController) (*frontDispatch, error) {
	var includesWAN, includesVPN bool
	for _, scope := range scopes {
		switch scope.Exit {
		case "vpn":
			includesVPN = true
		case "isp":
			includesWAN = true
		default:
			return nil, errors.New("service crosses native scope")
		}
	}
	dohVPN := includesVPN && !includesWAN
	normalDial, e := globalBoundDialer(p.OrdinaryDevice, false)
	if e != nil {
		return nil, e
	}
	ordinary, e := verifiedFrontOrdinary(p, normalDial, globalUpstreamProof)
	if e != nil {
		return nil, e
	}
	normal := ordinary[0]
	d := &frontDispatch{native: p, selection: selection, normalUp: normal, dohViaVPN: dohVPN, dohInventory: inv, ordinary: proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: ordinary}, false, 0, false)}
	success := false
	defer func() {
		if !success {
			d.close()
		}
	}()
	var vdial dialContext
	var vpnUp upstream.Upstream
	if p.VPNDevice != "" {
		vdial, e = globalBoundDialer(p.VPNDevice, true)
		if e != nil {
			return nil, e
		}
		servers := []upstream.Upstream{}
		for _, a := range resolvers {
			u := newTunnelUpstream(a, vdial)
			servers = append(servers, u)
			if vpnUp == nil && globalUpstreamProof(u) {
				vpnUp = u
			}
		}
		if vpnUp == nil {
			return nil, errors.New("protected DNS path unverified")
		}
		d.vpnUp = vpnUp
		d.vpn = proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: servers}, false, 0, false)
	}
	if digestOK(selection) {
		dial := normalDial
		var bootstrap upstream.Upstream = normal
		eligible := func(n string) bool {
			if inScope(n, p.Zones) {
				return false
			}
			for _, z := range p.Zones {
				if inScope(z, []string{n}) {
					return false
				}
			}
			return true
		}
		if dohVPN {
			dial = vdial
			bootstrap = vpnUp
			eligible = func(n string) bool { return inScope(n, p.Zones) }
		}
		if dial == nil || bootstrap == nil {
			return nil, errors.New("selected DoH egress unverified")
		}
		dev, index, err := frontDoHInterface(p, dohVPN)
		if err != nil {
			return nil, err
		}
		d.statusDevice, d.statusIndex = dev, index
		if includesWAN && includesVPN {
			if vdial == nil || vpnUp == nil {
				return nil, errors.New("second selected DoH path unverified")
			}
			dev2, idx2, err := frontDoHInterface(p, true)
			if err != nil {
				return nil, err
			}
			d.mixedVPNDevice, d.mixedVPNIndex = dev2, idx2
			paths := map[string]filtercmd.NativeDNSPath{"isp": {Dial: filtercmd.DialContext(normalDial), Bootstrap: frontBootstrap(normal)}, "vpn": {Dial: filtercmd.DialContext(vdial), Bootstrap: frontBootstrap(vpnUp)}}
			var checked []filtercmd.NativeServiceScope
			d.plan, checked, e = filtercmd.OpenRoutedIntentServicePlan(frontIntent, frontCatalog, inv, p.Zones, paths, &tls.Config{MinVersion: tls.VersionTLS12})
			if e != nil || !equalFrontScopes(scopes, checked) {
				return nil, errors.New("selected DoH scopes changed")
			}
			d.mixedRoutes = map[string]bool{}
			for _, sc := range scopes {
				d.mixedRoutes[sc.ID] = sc.Exit == "vpn"
			}
		} else {
			d.plan, _, e = filtercmd.OpenIntentServicePlan(frontIntent, frontCatalog, inv, eligible, &tls.Config{MinVersion: tls.VersionTLS12}, filtercmd.DialContext(dial), frontBootstrap(bootstrap))
		}
		if e != nil || d.plan.Selection() != selection {
			return nil, errors.New("selected DoH path unverified")
		}
		dev, index, err = frontDoHInterface(p, dohVPN)
		if err != nil || dev != d.statusDevice || index != d.statusIndex || !d.mixedInterfaceVerified(p) {
			return nil, errors.New("selected DoH interface identity changed")
		}
	}
	d.expires = time.Now().Add(frontLeaseTime)
	success = true
	return d, nil
}

type deniedFrontUpstream struct{}

func (deniedFrontUpstream) Address() string { return "no-unverified-fallback" }
func (deniedFrontUpstream) Close() error    { return nil }
func (deniedFrontUpstream) Exchange(*dns.Msg) (*dns.Msg, error) {
	return nil, errors.New("no unverified fallback")
}

func newFrontProxy(port int, live *frontLive, filter *globalFilterController, token string) (*proxy.Proxy, error) {
	return newFrontProxyAt(routerLoopback, "", port, live, filter, token)
}

// A LAN-addressed stock relay is intentionally local-process-only. Merely
// binding to the router's LAN address would also let clients bypass native :53.
// This constructor does not authorize or configure a native upstream, and
// does not prove that a particular firmware forwards or mirrors DNS answers.
func newFrontProxyAt(address netip.Addr, lanDevice string, port int, live *frontLive, filter *globalFilterController, token string) (*proxy.Proxy, error) {
	var listen *net.ListenConfig
	var lanIndex int
	if address == routerLoopback {
		if lanDevice != "" {
			return nil, errors.New("unexpected stock relay interface")
		}
	} else {
		if !address.Is4() || !address.IsPrivate() || address.Is4In6() {
			return nil, errors.New("stock relay requires local private IPv4 address")
		}
		if _, err := directLocalPrefix(lanDevice, address); err != nil {
			return nil, err
		}
		lo, err := net.InterfaceByName("lo")
		if err != nil || lo.Index <= 0 || lo.Flags&(net.FlagUp|net.FlagLoopback) != net.FlagUp|net.FlagLoopback {
			return nil, errors.New("stock relay requires active kernel loopback")
		}
		lan, err := net.InterfaceByName(lanDevice)
		if err != nil || lan.Index <= 0 || lan.Index == lo.Index || lan.Flags&net.FlagUp == 0 {
			return nil, errors.New("stock relay requires active LAN interface")
		}
		lanIndex = lan.Index
		listen, err = stockLANListenConfig(lanDevice, lo.Index)
		if err != nil {
			return nil, err
		}
	}
	meter := filtermeter.New(0)
	return proxy.New(&proxy.Config{PlainDNSListenConfig: listen, UDPListenAddr: []*net.UDPAddr{{IP: address.AsSlice(), Port: port}}, TCPListenAddr: []*net.TCPAddr{{IP: address.AsSlice(), Port: port}}, UpstreamConfig: &proxy.UpstreamConfig{Upstreams: []upstream.Upstream{deniedFrontUpstream{}}}, MaxGoroutines: maxDNSQueries, Logger: slog.New(slog.DiscardHandler), RequestHandler: func(p *proxy.Proxy, r *proxy.DNSContext) error {
		refuse := func(code int) error { r.Res = new(dns.Msg).SetRcode(r.Req, code); return nil }
		source := r.Addr.Addr().Unmap()
		admitted := source == routerLoopback
		if lanIndex > 0 {
			tr := observeDirectTransport(r, address)
			// The locked BPF checks actual skb ingress independently from
			// route-derived UDP pktinfo (LAN index). Require BOTH, with no
			// fallback on absent or contradictory metadata.
			bound, ok := r.Conn.(syscall.Conn)
			admitted = source == address && ok && stockLANFilterLocked(bound, lanDevice) &&
				((r.Proto == proxy.ProtoTCP && tr.tcp && tr.iface == lanDevice) ||
					(r.Proto == proxy.ProtoUDP && tr.index == lanIndex && r.UDPIngressDestination == address))
		}
		if !admitted || r.Req.Opcode != dns.OpcodeQuery || len(r.Req.Question) != 1 || r.Req.Question[0].Qclass != dns.ClassINET {
			return refuse(dns.RcodeRefused)
		}
		name := strings.ToLower(r.Req.Question[0].Name)
		if name == "vward-dns.invalid." || strings.HasSuffix(name, ".vward-dns.invalid.") {
			if source == routerLoopback && token != "" && name == token+"."+filterStatsName && r.Req.Question[0].Qtype == dns.TypeTXT {
				state := filter.snapshot()
				r.Res = globalStatsAnswer(r.Req, meter, state.rules != nil, false, state.generation)
				fitMetricsWire(r)
				return nil
			}
			return refuse(dns.RcodeRefused)
		}
		route, done, ok := live.read()
		if !ok {
			return refuse(dns.RcodeServerFailure)
		}
		defer done()
		state := filter.snapshot()
		if _, ok := dns.IsDomainName(name); !ok || globalLocalName(name) {
			return refuse(dns.RcodeRefused)
		}
		if state.generation == "hold" {
			// This local relay listener was asked to filter. A missing policy is
			// not a block decision, and cannot authorize an unfiltered retry.
			return refuse(dns.RcodeServerFailure)
		}
		blocked := false
		if state.rules != nil {
			defer func() { meter.Record(0, blocked) }()
		}
		if state.rules.BlocksQuery(name) {
			blocked = true
			r.Res = filteredNameError(r.Req)
			return nil
		}
		r.CustomUpstreamConfig = route.choose(name)
		if r.CustomUpstreamConfig == nil {
			return refuse(dns.RcodeServerFailure)
		}
		e := p.Resolve(r)
		if e == nil && state.rules.BlocksAnswer(name, r.Res) {
			blocked = true
			r.Res = filteredNameError(r.Req)
			return nil
		}
		return e
	}})
}

func frontDir(dir string) error {
	if e := os.Mkdir(dir, 0700); e != nil && !os.IsExist(e) {
		return e
	}
	var st unix.Stat_t
	if unix.Lstat(dir, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&07777 != 0700 || st.Uid != uint32(os.Geteuid()) {
		return errors.New("private front directory required")
	}
	return nil
}
func frontAtomic(dir, name string, raw []byte) error {
	if e := frontDir(dir); e != nil {
		return e
	}
	f, e := os.CreateTemp(dir, ".front-")
	if e != nil {
		return e
	}
	p := f.Name()
	defer os.Remove(p)
	if _, e = f.Write(raw); e != nil {
		f.Close()
		return e
	}
	if e = f.Sync(); e != nil {
		f.Close()
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	if e = os.Rename(p, filepath.Join(dir, name)); e != nil {
		return e
	}
	df, e := os.Open(dir)
	if e != nil {
		return e
	}
	defer df.Close()
	return df.Sync()
}
func frontReadOwner() (frontOwner, error) {
	var o frontOwner
	raw, e := readGlobalFile(filepath.Join(frontStateDir, "selection"), 512)
	if e != nil {
		return o, e
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(d, 0) || d.Decode(new(any)) != io.EOF {
		return o, errors.New("invalid front selection")
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(&o) != nil || !frontName(o.Segment) || !frontName(o.Profile) {
		return o, errors.New("invalid front selection")
	}
	return o, nil
}
func frontWriteStatus(state, reason string) {
	b, _ := json.Marshal(struct {
		State              string `json:"state"`
		Reason             string `json:"reason"`
		Checked            int64  `json:"checked"`
		ClientPathVerified bool   `json:"client_path_verified"`
		WriteAuthorized    bool   `json:"write_authorized"`
	}{state, reason, time.Now().Unix(), false, false})
	_ = frontAtomic(frontRuntimeDir, "status", append(b, '\n'))
}
func frontLock(name string) (*os.File, error) {
	if e := frontDir(frontRuntimeDir); e != nil {
		return nil, e
	}
	fd, e := unix.Open(filepath.Join(frontRuntimeDir, name), unix.O_RDWR|unix.O_CREAT|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0600)
	if e != nil {
		return nil, e
	}
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) {
		unix.Close(fd)
		return nil, errors.New("front lock not owned")
	}
	if e = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		unix.Close(fd)
		return nil, e
	}
	return os.NewFile(uintptr(fd), name), nil
}
func frontDohEver() (bool, error) {
	f, n, e := filterpack.PrivateInput(frontStateDir, "selected-before", 16)
	if errors.Is(e, unix.ENOENT) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 17))
	if e != nil || len(b) != n || string(b) != "active\n" {
		return false, errors.New("invalid prior DoH receipt")
	}
	return true, nil
}
func frontInputsStamp(active ...bool) string { // Metadata only; a change triggers hold/reobservation, never a partial policy.
	paths := []string{frontIntent, filepath.Join(frontStateDir, "selection")}
	if len(active) == 0 || active[0] {
		paths = append(paths, frontCatalog, frontFetched, frontBundled)
	}
	var b strings.Builder
	for _, p := range paths {
		var st unix.Stat_t
		e := unix.Lstat(p, &st)
		if e != nil {
			fmt.Fprintf(&b, "%s:%v\n", p, e)
			continue
		}
		fmt.Fprintf(&b, "%s:%d:%d:%d:%d:%d:%d\n", p, st.Dev, st.Ino, st.Size, st.Mode, st.Ctim.Sec, st.Ctim.Nsec)
	}
	return b.String()
}
func refreshFront(ctx context.Context, o frontOwner, live *frontLive, filter *globalFilterController) error {
	// A coherent owner selection, native route snapshot and saved service
	// assignment are all needed. A previous active DoH intent cannot disappear
	// and turn into ordinary resolution on restart.
	stamp := frontInputsStamp()
	current, e := frontReadOwner()
	if e != nil || current != o {
		return errors.New("front selection changed")
	}
	p, e := readNativeFront(ctx, o)
	if e != nil {
		return e
	}
	checked := time.Now()
	old, e := frontDohEver()
	if e != nil {
		return e
	}
	selection, inv, scopes, e := frontDoHChoice(p.Zones, old)
	if e != nil {
		return e
	}
	if stamp != frontInputsStamp() {
		return errors.New("front sources changed")
	}
	if live.renew(p, selection) {
		return nil
	}
	// An observed replacement must not leave the previous temporary fallback
	// lease active during candidate construction and independent readback.
	live.hold()
	d, e := buildFrontDispatch(p, selection, inv, scopes, filter)
	if e != nil {
		return e
	}
	// Same-boot handoff is possible only for a selection previously admitted
	// with a measured ordinary service origin. A stored origin does not
	// restore an active fallback, or authorize a different service or exit.
	d.nativeChecked = checked
	recordOrigin := false
	originKey := ""
	if d.plan != nil {
		allowed := func(n string) bool { return !filter.snapshot().rules.BlocksQuery(n) }
		originKey = frontOriginKey(d, o, stamp, frontBoot())
		prev := live.routes
		if err := admitFrontSelection(d, prev, old, frontRuntimeDir, originKey, allowed, func() bool {
			current, err := readNativeFront(ctx, o)
			dev, idx, ie := frontDoHInterface(current, d.dohViaVPN)
			return err == nil && ie == nil && frontSameNative(current, d.native) && dev == d.statusDevice && idx == d.statusIndex && d.mixedInterfaceVerified(current)
		}); err != nil {
			d.close()
			return err
		}
		recordOrigin = prev != nil && prev.plan == nil && d.fallback != nil
		d.nativeChecked = time.Now()
	}
	if d.plan != nil && d.fallback == nil {
		d.fallback = &frontDoHFallback{origin: map[string]bool{}, states: map[string]*scopedFallbackState{}}
	}
	if stamp != frontInputsStamp() {
		d.close()
		return errors.New("front sources changed")
	}
	again, _, checkedScopes, e := frontDoHChoice(p.Zones, old)
	if e != nil || again != selection || !equalFrontScopes(scopes, checkedScopes) {
		d.close()
		return errors.New("front selection changed")
	}
	if digestOK(selection) && !old {
		if e = frontAtomic(frontStateDir, "selected-before", []byte("active\n")); e != nil {
			d.close()
			return e
		}
	}
	// Persist only fresh pre-selection evidence after final CAS. Refusing an
	// optional receipt never permits ordinary DNS or a native route write.
	if recordOrigin && originKey != "" {
		_ = saveFrontOrigin(frontRuntimeDir, originKey, d.fallback.origin, time.Now())
	}
	if stamp != frontInputsStamp() {
		d.close()
		return errors.New("front inputs changed during admission")
	}
	live.swap(d)
	return nil
}

// The updater publishes its request before testing the listener lock. A
// starter checks both sides of lock acquisition, closing the race.
func frontUpdateBarrier() bool {
	for _, p := range []string{"/tmp/vward-update-requested", "/tmp/vward-update.lock"} {
		if _, e := os.Lstat(p); e == nil || !os.IsNotExist(e) {
			return true
		}
	}
	return false
}
func frontUpdateCheckDir(dir string) error {
	var st unix.Stat_t
	if e := unix.Lstat(dir, &st); errors.Is(e, unix.ENOENT) {
		return nil
	} else if e != nil || st.Mode&unix.S_IFMT != unix.S_IFDIR || st.Mode&07777 != 0700 || st.Uid != uint32(os.Geteuid()) {
		return errors.New("front runtime unverified")
	}
	// The diagnostic owns a separate ephemeral lock; it must not block the
	// production listener's supervisor or recovery. Update request is published
	// before this check, and both starters check that barrier before and after
	// acquiring their own lock, so checking each independently is sufficient.
	for _, name := range []string{"listener.lock", "preview.lock"} {
		if e := frontUpdateCheckLock(dir, name); e != nil {
			return e
		}
	}
	return nil
}
func frontUpdateCheckLock(dir, name string) error {
	fd, e := unix.Open(filepath.Join(dir, name), unix.O_RDONLY|unix.O_NOFOLLOW|unix.O_CLOEXEC|unix.O_NONBLOCK, 0)
	if errors.Is(e, unix.ENOENT) {
		return nil
	}
	if e != nil {
		return e
	}
	defer unix.Close(fd)
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode&unix.S_IFMT != unix.S_IFREG || st.Mode&07777 != 0600 || st.Nlink != 1 || st.Uid != uint32(os.Geteuid()) {
		return errors.New("front lock unverified")
	}
	if e = unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB); e != nil {
		if name == "listener.lock" {
			return errors.New("front listener active or unverified")
		}
		return errors.New("front preview active or unverified")
	}
	return nil
}
func frontUpdateCheck(args []string) error {
	if len(args) != 0 {
		return errors.New("unexpected arguments")
	}
	return frontUpdateCheckDir(frontRuntimeDir)
}
func serveStockFront(args []string) error {
	if len(args) != 0 {
		return errors.New("stock front uses verified owner selection only")
	}
	if frontUpdateBarrier() {
		return errors.New("update barrier active")
	}
	o, e := frontReadOwner()
	if e != nil {
		return e
	}
	lock, e := frontLock("listener.lock")
	if e != nil {
		return e
	}
	defer lock.Close()
	if frontUpdateBarrier() {
		return errors.New("update barrier active")
	}
	clearFrontDoHReport()
	defer clearFrontDoHReport()
	frontWriteStatus("starting", "native_read_pending")
	if e = frontDir(frontStatsDir); e != nil {
		frontWriteStatus("hold", "private_receipt_unverified")
		return e
	}
	filter := newStockFrontFilter(frontFilterStore)
	live := &frontLive{reporting: true}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	defer func() {
		live.mu.Lock()
		d := live.routes
		live.routes = nil
		live.held = true
		live.mu.Unlock()
		d.close()
	}()
	if e = refreshFront(ctx, o, live, filter); e != nil {
		frontWriteStatus("hold", "native_or_dns_path_unverified")
		return e
	}
	token, e := newReceiptToken()
	if e != nil {
		return e
	}
	p, e := newFrontProxy(globalPort, live, filter, token)
	if e != nil {
		return e
	}
	if e = p.Start(ctx); e != nil {
		frontWriteStatus("hold", "optional_port_unavailable")
		return e
	}
	release, e := publishReceipt(frontStatsDir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		_ = p.Shutdown(ctx)
		frontWriteStatus("hold", "private_receipt_unavailable")
		return e
	}
	defer release()
	go filter.run(ctx)
	frontWriteStatus("observed_local", filter.stockReason())
	active := func() bool {
		live.mu.RLock()
		defer live.mu.RUnlock()
		return live.routes != nil && digestOK(live.routes.selection)
	}
	stamp := frontInputsStamp(active())
	next := time.Now().Add(frontRenew)
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-ticker.C:
			now := time.Now()
			current := frontInputsStamp(active())
			if current != stamp {
				live.hold()
				frontWriteStatus("hold", "saved_input_changed")
				stamp = current
				if next.After(now.Add(15 * time.Second)) {
					next = now.Add(15 * time.Second)
				}
			}
			if now.Before(next) {
				if current == stamp {
					if pollFrontDoHFallback(ctx, o, live, filter, stamp) {
						frontWriteStatus("hold", "fresh_native_or_dns_path_unverified")
						next = now.Add(15 * time.Second)
					}
				}
				continue
			}
			if e = refreshFront(ctx, o, live, filter); e != nil {
				live.hold()
				frontWriteStatus("hold", "fresh_native_or_dns_path_unverified")
				next = time.Now().Add(time.Minute)
			} else {
				stamp = frontInputsStamp(active())
				frontWriteStatus("observed_local", filter.stockReason())
				next = time.Now().Add(frontRenew)
			}
		}
	}
	frontWriteStatus("standby", "foreground_stopped_profile_unchanged")
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return p.Shutdown(shutdown)
}

func frontOptIn(args []string) error {
	if len(args) != 3 || args[2] != "CONFIRM_OWNER_PROFILE" || !frontName(args[0]) || !frontName(args[1]) {
		return errors.New("usage: front-opt-in SEGMENT PROFILE CONFIRM_OWNER_PROFILE")
	}
	o := frontOwner{args[0], args[1]}
	if current, e := frontReadOwner(); e == nil && current != o {
		return errors.New("different front selection already recorded")
	}
	if _, e := readNativeFront(context.Background(), o); e != nil {
		return e
	}
	if e := frontDir(frontStateDir); e != nil {
		return e
	}
	if _, e := os.Lstat(filepath.Join(frontStateDir, "selection")); e == nil {
		current, e := frontReadOwner()
		if e != nil || current != o {
			return errors.New("existing private selection held")
		}
		fmt.Println("front_opt_in=already_recorded;native_binding=unchanged")
		return nil
	} else if !os.IsNotExist(e) {
		return e
	}
	b, _ := json.Marshal(o)
	if e := frontAtomic(frontStateDir, "selection", append(b, '\n')); e != nil {
		return e
	}
	fmt.Println("front_opt_in=recorded;native_binding=unchanged;client_path=unverified")
	return nil
}

func frontSupervise(args []string) error {
	for _, p := range []string{"/tmp/vward-update-requested", "/tmp/vward-update.lock"} {
		if _, e := os.Lstat(p); e == nil || !os.IsNotExist(e) {
			return errors.New("update barrier active")
		}
	}
	if len(args) != 0 {
		return errors.New("unexpected arguments")
	}
	if _, e := frontReadOwner(); e != nil {
		return e
	}
	launch, e := frontLock("launch.lock")
	if e != nil {
		return nil
	}
	defer launch.Close()
	listener, e := frontLock("listener.lock")
	if e != nil {
		if errors.Is(e, unix.EWOULDBLOCK) || errors.Is(e, unix.EAGAIN) {
			return nil
		}
		return e
	}
	listener.Close()
	// Prevent repeated costly failed native reads when the owner profile is
	// stale or unsupported. This is local tmpfs scheduling metadata only.
	if b, e := readGlobalFile(filepath.Join(frontRuntimeDir, "attempt"), 64); e == nil {
		n, e := strconv.ParseInt(strings.TrimSpace(string(b)), 10, 64)
		now := time.Now().Unix()
		if e == nil && n <= now && now-n < 300 {
			return nil
		}
	}
	if e = frontAtomic(frontRuntimeDir, "attempt", []byte(strconv.FormatInt(time.Now().Unix(), 10)+"\n")); e != nil {
		return e
	}
	exe, e := os.Executable()
	if e != nil {
		return e
	}
	cmd := exec.Command(exe, "serve-front")
	null, e := os.OpenFile("/dev/null", os.O_RDWR, 0)
	if e != nil {
		return e
	}
	defer null.Close()
	cmd.Stdin = null
	cmd.Stdout = null
	cmd.Stderr = null
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	if e = cmd.Start(); e != nil {
		return e
	}
	return cmd.Process.Release()
}
func frontStatus(args []string) error {
	if len(args) != 0 {
		return errors.New("unexpected arguments")
	}
	if _, e := frontReadOwner(); e != nil {
		fmt.Println(`{"state":"not_opted_in","client_path_verified":false,"write_authorized":false}`)
		return nil
	}
	// A stale local status may never masquerade as an observed live process.
	if receipt, e := getReceipt(frontStatsDir); e == nil && receipt.Endpoint == "127.0.0.1:65155" && stockFrontPID(receipt.PID) {
		if m, e := readReport(frontStatsDir); e == nil && m.Scope == "global_listener" {
			fmt.Println(`{"state":"observed_local","client_path_verified":false,"write_authorized":false}`)
			return nil
		}
	}
	fmt.Println(`{"state":"hold","reason":"foreground_or_fresh_path_unverified","client_path_verified":false,"write_authorized":false}`)
	return nil
}

func stockFrontPID(pid int) bool {
	f, e := os.Open(fmt.Sprintf("/proc/%d/cmdline", pid))
	if e != nil {
		return false
	}
	defer f.Close()
	b, e := io.ReadAll(io.LimitReader(f, 4097))
	if e != nil || len(b) > 4096 {
		return false
	}
	args := strings.Split(strings.TrimSuffix(string(b), "\x00"), "\x00")
	return len(args) == 2 && args[1] == "serve-front"
}
