// vward-dns is the local resolver for VWARD's per-domain DNS pilot.
package main

import (
	"context"
	"crypto/tls"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
)

const (
	defaultPort     = 65153
	upstreamTimeout = 2500 * time.Millisecond
	probeDeadline   = 7 * time.Second
	healthName      = "health.vward-dns.invalid."
	forwardingName  = "forwarding.vward-dns.invalid."
	faultsName      = "faults.vward-dns.invalid."
	maxDNSQueries   = 16
)

//go:embed domains.txt
var mediaDomains string

var domains = strings.Fields(mediaDomains)

var resolvers = []string{"8.8.8.8:53", "1.1.1.1:53"}
var routerLoopback = netip.AddrFrom4([4]byte{127, 0, 0, 1})

func selected(name string) bool { return inScope(name, domains) }

func inScope(name string, zones []string) bool {
	name = strings.ToLower(strings.TrimSuffix(name, "."))
	for _, domain := range zones {
		if name == domain || strings.HasSuffix(name, "."+domain) {
			return true
		}
	}

	return false
}

func validHost(host string) bool {
	if len(host) > 253 || !strings.Contains(host, ".") {
		return false
	}
	for _, label := range strings.Split(host, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, c := range label {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func parseScope(raw string) ([]string, string, error) {
	lines := strings.Split(strings.TrimSuffix(raw, "\n"), "\n")
	if len(lines) < 2 || len(lines) > 65 {
		return nil, "", errors.New("DNS scope must contain one probe and 1 to 64 zones")
	}
	host, ok := strings.CutPrefix(lines[0], "probe=")
	if !ok || !validHost(host) {
		return nil, "", errors.New("invalid DNS scope probe host")
	}
	zones := lines[1:]
	for i, zone := range zones {
		if !validHost(zone) || inScope(zone, zones[:i]) {
			return nil, "", errors.New("invalid or overlapping DNS zone")
		}
		for _, previous := range zones[:i] {
			if inScope(previous, []string{zone}) {
				return nil, "", errors.New("overlapping DNS zones")
			}
		}
	}
	if !inScope(host, zones) {
		return nil, "", errors.New("DNS probe must be inside the configured scope")
	}
	return zones, dns.Fqdn(host), nil
}

type dialContext func(context.Context, string, string) (net.Conn, error)

type pilotStats struct {
	first    atomic.Uint64
	second   atomic.Uint64
	failures atomic.Uint64
}

// DNS faults live in RAM and are visible only through the same local-only
// listener as the health check. DNS retry floods cannot grow a log on disk.
type dnsFaults struct {
	mu        sync.Mutex
	entries   [16]string
	next      int
	replies   [8]string
	replyNext int
}

type upstreamReplyError struct {
	rcode     int
	truncated bool
}

func (e upstreamReplyError) Error() string {
	return fmt.Sprintf("upstream DNS status %d, truncated=%t", e.rcode, e.truncated)
}

func dnsFailure(err error) string {
	var netErr net.Error
	var replyErr upstreamReplyError
	switch {
	case err == nil:
		return "answered"
	case errors.Is(err, context.DeadlineExceeded), errors.As(err, &netErr) && netErr.Timeout():
		return "timeout"
	case errors.Is(err, syscall.ECONNREFUSED):
		return "connection_refused"
	case errors.As(err, &replyErr):
		if replyErr.truncated {
			return "truncated"
		}
		return fmt.Sprintf("rcode_%d", replyErr.rcode)
	default:
		return "exchange_failed"
	}
}

func (f *dnsFaults) record(request *proxy.DNSContext, reason string, elapsed time.Duration) {
	entry := fmt.Sprintf("%s reason=%s", time.Now().UTC().Format(time.RFC3339), reason)
	if reason == "upstream" {
		q := request.Req.Question[0]
		name := strings.TrimSuffix(strings.ToLower(q.Name), ".")
		if len(name) > 85 || !validHost(name) {
			name = "-"
		}
		entry += fmt.Sprintf(" name=%s type=%d client_id=%d rcode=%d elapsed_ms=%d",
			name, q.Qtype, request.Req.Id, request.Res.Rcode, elapsed.Milliseconds())
		if stats := request.QueryStatistics(); stats != nil {
			for _, up := range stats.Main() {
				entry += fmt.Sprintf(" %s=%s", up.Address, dnsFailure(up.Error))
			}
		}
	}
	f.mu.Lock()
	f.entries[f.next] = entry
	f.next = (f.next + 1) % len(f.entries)
	f.mu.Unlock()
}

func (f *dnsFaults) recordReply(request *proxy.DNSContext, elapsed time.Duration) {
	q := request.Req.Question[0]
	if q.Qtype != dns.TypeA && q.Qtype != dns.TypeAAAA {
		return
	}
	name := strings.TrimSuffix(strings.ToLower(q.Name), ".")
	if len(name) > 85 || !validHost(name) {
		return
	}
	var addresses []string
	for _, record := range request.Res.Answer {
		switch a := record.(type) {
		case *dns.A:
			addresses = append(addresses, a.A.String())
		case *dns.AAAA:
			addresses = append(addresses, a.AAAA.String())
		}
		if len(addresses) == 2 {
			break
		}
	}
	value := strings.Join(addresses, ",")
	if value == "" {
		value = "-"
	}
	entry := fmt.Sprintf("%s reason=answered name=%s type=%d client_id=%d elapsed_ms=%d addresses=%s",
		time.Now().UTC().Format(time.RFC3339), name, q.Qtype, request.Req.Id, elapsed.Milliseconds(), value)
	f.mu.Lock()
	defer f.mu.Unlock()
	f.replies[f.replyNext] = entry
	f.replyNext = (f.replyNext + 1) % len(f.replies)
}

func (f *dnsFaults) answer(query *dns.Msg) *dns.Msg {
	reply := new(dns.Msg).SetReply(query)
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, ring := range []struct {
		entries []string
		next    int
	}{{f.entries[:], f.next}, {f.replies[:], f.replyNext}} {
		for i := range ring.entries {
			entry := ring.entries[(ring.next+i)%len(ring.entries)]
			if entry == "" {
				continue
			}
			reply.Answer = append(reply.Answer, &dns.TXT{
				Hdr: dns.RR_Header{Name: faultsName, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
				Txt: []string{entry},
			})
		}
	}
	return reply
}

func (s *pilotStats) count(response *dns.Msg, probeName string) {
	if response == nil || len(response.Question) != 1 ||
		response.Question[0].Qtype != dns.TypeA || !hasPublicIPv4(response) {
		return
	}
	name := strings.ToLower(response.Question[0].Name)
	if probeName != "" {
		if name == probeName {
			s.first.Add(1)
		}
		return
	}
	switch name {
	case "www.youtube.com.":
		s.first.Add(1)
	case "www.instagram.com.":
		s.second.Add(1)
	}
}

func hasPublicIPv4(response *dns.Msg) bool {
	if !response.Response || response.Truncated || response.Rcode != dns.RcodeSuccess {
		return false
	}
	for _, answer := range response.Answer {
		if a, ok := answer.(*dns.A); ok && a.A.IsGlobalUnicast() && !a.A.IsPrivate() {
			return true
		}
	}
	return false
}

func retryableDNSIO(err error) bool {
	var netErr net.Error
	return (errors.As(err, &netErr) && netErr.Timeout()) ||
		errors.Is(err, syscall.ENETDOWN) || errors.Is(err, syscall.ENETUNREACH) ||
		errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ENODEV) ||
		errors.Is(err, syscall.ECONNREFUSED) || errors.Is(err, syscall.ECONNRESET)
}

func waitRetry(ctx context.Context, delay time.Duration) bool {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-timer.C:
		return ctx.Err() == nil
	case <-ctx.Done():
		return false
	}
}

// tunnelUpstream keeps both the initial UDP exchange and its TCP retry on the
// same interface. There is no unbound retry or system-resolver bootstrap.
type tunnelUpstream struct {
	address string
	dial    dialContext
	pending chan struct{}
}

func newTunnelUpstream(address string, dial dialContext) *tunnelUpstream {
	return &tunnelUpstream{address: address, dial: dial, pending: make(chan struct{}, maxDNSQueries)}
}

func (u *tunnelUpstream) Address() string { return u.address }
func (u *tunnelUpstream) Close() error    { return nil }

func (u *tunnelUpstream) Exchange(request *dns.Msg) (*dns.Msg, error) {
	// Parallel exchange can return before the other upstream finishes. Bound
	// those pending exchanges independently of the listener's request limit.
	select {
	case u.pending <- struct{}{}:
		defer func() { <-u.pending }()
	default:
		return nil, errors.New("tunnel DNS upstream busy")
	}

	return u.exchangeOrdinary(request)
}

func retryOrdinaryUDP(response *dns.Msg, err error) bool {
	return retryableDNSIO(err) ||
		(err == nil && response != nil && !response.Truncated && response.Rcode == dns.RcodeServerFailure)
}

// Keep the original total upstream deadline, including both UDP attempts
// and TCP. Reserve a share for TCP even if both UDP requests are silently
// dropped. Every attempt uses this upstream's same interface-bound dialer.
func (u *tunnelUpstream) exchangeOrdinary(request *dns.Msg) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(context.Background(), upstreamTimeout)
	defer cancel()

	query := request.Copy()
	query.Id = dns.Id()
	first, finishFirst := context.WithTimeout(ctx, upstreamTimeout/3)
	response, err := u.exchange(first, "udp", query)
	finishFirst()
	if retryOrdinaryUDP(response, err) && waitRetry(ctx, 100*time.Millisecond) {
		query.Id = dns.Id()
		second, finishSecond := context.WithTimeout(ctx, upstreamTimeout/3)
		response, err = u.exchange(second, "udp", query)
		finishSecond()
	}
	// A genuine DNS SERVFAIL is still the existing two-UDP retry policy.
	// Use TCP only for transport loss or truncation, not an explicit reply.
	if (retryableDNSIO(err) || (err == nil && response.Truncated)) && ctx.Err() == nil {
		query.Id = dns.Id()
		response, err = u.exchange(ctx, "tcp", query)
	}
	if err != nil {
		return nil, err
	}
	if response.Truncated || (response.Rcode != dns.RcodeSuccess && response.Rcode != dns.RcodeNameError) {
		return nil, upstreamReplyError{rcode: response.Rcode, truncated: response.Truncated}
	}
	response.Id = request.Id
	return response, nil
}

func (u *tunnelUpstream) exchange(ctx context.Context, transport string, query *dns.Msg) (*dns.Msg, error) {
	conn, err := u.dial(ctx, transport+"4", u.address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	client := &dns.Client{Net: transport, Timeout: upstreamTimeout}
	response, _, err := client.ExchangeWithConnContext(ctx, query, &dns.Conn{Conn: conn})
	if err != nil {
		return nil, err
	}
	if transport == "udp" && response.Response && response.Truncated {
		return response, nil
	}
	if !matchesQuestion(response, query.Question[0]) {
		return nil, errors.New("upstream response does not match the query")
	}

	return response, nil
}

func matchesQuestion(response *dns.Msg, question dns.Question) bool {
	return response.Response && len(response.Question) == 1 &&
		strings.EqualFold(response.Question[0].Name, question.Name) &&
		response.Question[0].Qtype == question.Qtype && response.Question[0].Qclass == question.Qclass
}

func tunnelDialer(device string) (dialContext, error) {
	iface, err := net.InterfaceByName(device)
	if err != nil {
		return nil, err
	}
	if iface.Flags&net.FlagPointToPoint == 0 || iface.Flags&net.FlagLoopback != 0 {
		return nil, fmt.Errorf("%s is not a point-to-point tunnel", device)
	}
	return interfaceDialer(device), nil
}

func interfaceDialer(device string) dialContext {
	dialer := &net.Dialer{Control: func(_, _ string, socket syscall.RawConn) error {
		var bindErr error
		err := socket.Control(func(fd uintptr) {
			bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, device)
		})

		return errors.Join(err, bindErr)
	}}

	return dialer.DialContext
}

// checkDNSPath uses the same bounded ordinary transport as the scoped
// resolver. It proves an example.com answer, not arbitrary services or HTTPS.
func checkDNSPath(u *tunnelUpstream) int {
	query := new(dns.Msg).SetQuestion("example.com.", dns.TypeA)
	response, err := u.exchangeOrdinary(query)
	if err != nil {
		if retryableDNSIO(err) {
			return 1
		}
		return 2
	}
	if !response.Truncated && response.Rcode == dns.RcodeSuccess {
		for _, answer := range response.Answer {
			if a, ok := answer.(*dns.A); ok && strings.EqualFold(a.Hdr.Name, query.Question[0].Name) &&
				a.A.IsGlobalUnicast() && !a.A.IsPrivate() {
				return 0
			}
		}
	}
	return 2
}

func dnsPathCommand(args []string) int {
	if len(args) != 1 {
		return 2
	}
	iface, err := net.InterfaceByName(args[0])
	if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
		return 2
	}
	return checkDNSPath(&tunnelUpstream{address: "8.8.8.8:53", dial: interfaceDialer(iface.Name)})
}

func newProxy(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string) (*proxy.Proxy, error) {
	return newProxyWithFilter(address, port, servers, zones, probeName, nil)
}

func newProxyWithFilter(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string, rules *dnsfilter.Policy) (*proxy.Proxy, error) {
	return newProxyWithServicePlan(address, port, servers, zones, probeName, rules, nil)
}

func newProxyWithServicePlan(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string, rules *dnsfilter.Policy, plan *filtercmd.ServicePlan) (*proxy.Proxy, error) {
	return newProxyWithPolicySource(address, port, servers, zones, probeName, func() *dnsfilter.Policy { return rules }, plan, "")
}
func newProxyWithPolicySource(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string, policy func() *dnsfilter.Policy, plan *filtercmd.ServicePlan, receipt string, observed ...string) (*proxy.Proxy, error) {
	return newProxyWithDirectPolicySource(address, port, servers, zones, probeName, policy, plan, receipt, nil, observed...)
}
func newProxyWithDirectPolicySource(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string, policy func() *dnsfilter.Policy, plan *filtercmd.ServicePlan, receipt string, direct directPeerGate, observed ...string) (*proxy.Proxy, error) {
	return newProxyWithPeerPolicySource(address, port, servers, zones, probeName, func(filtermeter.ID) *dnsfilter.Policy { return policy() }, plan, receipt, direct, observed...)
}
func newProxyWithPeerPolicySource(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string, policy func(filtermeter.ID) *dnsfilter.Policy, plan *filtercmd.ServicePlan, receipt string, direct directPeerGate, observed ...string) (*proxy.Proxy, error) {
	stats := &pilotStats{}
	// This listener sees the forwarder only. Never attribute it to a LAN client.
	limit := 0
	if direct != nil {
		limit = 64
	}
	meter := filtermeter.New(limit)
	faults := &dnsFaults{}
	splitGate := new(splitHealthGate)
	localState := ""
	if len(observed) == 1 && (digestOK(observed[0]) || observed[0] == "off") {
		if receipt != "" {
			if st, e := processIdentity(os.Getpid()); e == nil {
				localState = observed[0] + " " + scopeID(zones, probeName) + " " + strconv.Itoa(os.Getpid()) + " " + st
			}
		}
	}

	return proxy.New(&proxy.Config{
		// A scoped listener must exclusively own its two sockets.  The
		// dependency default enables SO_REUSEPORT, which would permit a stale
		// old process and its replacement to silently answer the same scope.
		PlainDNSListenConfig: &net.ListenConfig{},
		UDPListenAddr:        []*net.UDPAddr{{IP: address.AsSlice(), Port: port}},
		TCPListenAddr:        []*net.TCPAddr{{IP: address.AsSlice(), Port: port}},
		UpstreamConfig:       &proxy.UpstreamConfig{Upstreams: servers},
		// Two sequential timeouts can outlast the downstream DNS forwarder.
		UpstreamMode:  proxy.UpstreamModeParallel,
		MaxGoroutines: maxDNSQueries,
		Logger:        slog.New(slog.DiscardHandler),
		RequestHandler: func(p *proxy.Proxy, request *proxy.DNSContext) error {
			releasePlan := plan.Hold()
			defer releasePlan()
			questions := request.Req.Question
			peer := request.Addr.Addr().Unmap()
			local := peer == address || peer == routerLoopback
			allowed, id := local, filtermeter.ID(0)
			if !local && direct != nil {
				transport := observeDirectTransport(request, address)
				allowed, id = direct(peer, transport)
				if !transport.verified() {
					id = 0
				}
			}
			if !allowed ||
				request.Req.Opcode != dns.OpcodeQuery || len(questions) != 1 ||
				questions[0].Qclass != dns.ClassINET {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)
				if peer == address || peer == routerLoopback {
					faults.record(request, "request_refused", 0)
				}

				return nil
			}
			name := strings.ToLower(questions[0].Name)
			if !local && (name == healthName || name == forwardingName || name == faultsName || name == filterStatsName || strings.HasSuffix(name, "."+filterStatsName) || name == pairZone || strings.HasSuffix(name, "."+pairZone) || name == splitZone || strings.HasSuffix(name, "."+splitZone)) {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)
				return nil
			}
			if name == pairZone || strings.HasSuffix(name, "."+pairZone) {
				request.Res = pairAnswer(request.Req, peer, receipt, localState)
				return nil
			}
			rules := policy(id)
			if strings.HasSuffix(name, "."+splitZone) || name == splitZone {
				request.Res = answerSplit(questions[0], request.Req, peer, receipt, probeName, zones, rules, plan, servers, splitGate)
				return nil
			}

			if (name == filterStatsName || (receipt != "" && name == receipt+"."+filterStatsName)) && questions[0].Qtype == dns.TypeTXT {
				if direct != nil {
					if peer != routerLoopback || receipt == "" || name != receipt+"."+filterStatsName {
						request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)
						return nil
					}
					request.Res = directStatsAnswer(request.Req, meter, rules != nil)
					fitMetricsWire(request)
				} else {
					request.Res = filterStatsAnswer(request.Req, meter, rules != nil)
					fitMetricsWire(request)
				}
				return nil
			}
			if (name == healthName || name == forwardingName) && questions[0].Qtype == dns.TypeTXT {
				counters := fmt.Sprintf("%d %d", stats.first.Load(), stats.second.Load())
				if name == forwardingName {
					counters += " " + strconv.FormatUint(stats.failures.Load(), 10)
				}
				request.Res = new(dns.Msg).SetReply(request.Req)
				request.Res.Answer = []dns.RR{&dns.TXT{
					Hdr: dns.RR_Header{Name: name, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
					Txt: []string{counters},
				}}

				return nil
			}
			if strings.EqualFold(questions[0].Name, faultsName) && questions[0].Qtype == dns.TypeTXT {
				request.Res = faults.answer(request.Req)
				return nil
			}
			if !inScope(questions[0].Name, zones) {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)
				faults.record(request, "outside_scope", 0)

				return nil
			}
			// A block is a policy response, not an upstream fault. Preserve the
			// scoped listener's existing peer, health and domain admission.
			blocked := false
			if rules != nil {
				defer func() { meter.Record(id, blocked) }()
			}
			if rules.BlocksQuery(name) {
				blocked = true
				request.Res = filteredNameError(request.Req)
				return nil
			}
			if plan.Suspended() {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeServerFailure)
				return nil
			}
			start := time.Now()
			// A selected service uses its exact DoH endpoint, or a separately
			// admitted DNS-only fallback inside this same existing VPN scope.
			// No native route change or alternate DoH server.
			request.CustomUpstreamConfig = plan.Select(name)
			err := p.Resolve(request)
			if err == nil && rules.BlocksAnswer(name, request.Res) {
				blocked = true
				request.Res = filteredNameError(request.Req)
				return nil
			}
			if err != nil {
				stats.failures.Add(1)
			} else {
				stats.count(request.Res, probeName)
			}
			if request.Res != nil {
				if request.Res.Rcode != dns.RcodeSuccess {
					faults.record(request, "upstream", time.Since(start))
				} else {
					faults.recordReply(request, time.Since(start))
				}
			}

			return err
		},
	})
}

func serve(device string, address netip.Addr, port int, zones []string, probeName string, rules *dnsfilter.Policy, planPath, catalogPath, packDir, statsDir, expectedGeneration string, intentPath, inventoryPath, dohApproval string, dohHold bool, direct directPeerGate, directDigest string) error {
	dial, err := tunnelDialer(device)
	if err != nil {
		return err
	}
	servers := make([]upstream.Upstream, 0, len(resolvers))
	for _, resolver := range resolvers {
		servers = append(servers, newTunnelUpstream(resolver, dial))
	}

	var plan *filtercmd.ServicePlan
	var dohRuntime *dohPilotRuntime
	if dohApproval != "" {
		plan = &filtercmd.ServicePlan{}
		if dohHold {
			plan = filtercmd.NewSuspendedServicePlan()
		}
		defer plan.Close()
		iface, e := net.InterfaceByName(device)
		if e != nil {
			return e
		}
		index := iface.Index
		scope := scopedCanonicalHash(zones, probeName)
		dohRuntime = &dohPilotRuntime{dir: dohApproval, scopeDigest: scope, live: plan, ordinary: strictOrdinary(device, index, dial), lease: func(selection string) time.Time {
			cur, e := net.InterfaceByName(device)
			if e != nil || cur.Index != index || cur.Flags&net.FlagPointToPoint == 0 || cur.Flags&net.FlagLoopback != 0 || cur.Flags&net.FlagUp == 0 {
				return time.Time{}
			}
			return pilotVPNLease(dohApproval, selection, device, scope, index)
		}, build: func() (*filtercmd.ServicePlan, error) {
			p, _, e := openScopedIntent(intentPath, catalogPath, inventoryPath, zones, dial)
			return p, e
		}, selection: func() (string, error) {
			return filtercmd.CurrentIntentDigest(intentPath, catalogPath, inventoryPath)
		}}
	} else if intentPath != "" {
		plan, _, err = openScopedIntent(intentPath, catalogPath, inventoryPath, zones, dial)
		if err != nil {
			return err
		}
		defer plan.Close()
	} else if planPath != "" {
		plan, _, err = openScopedDoH(planPath, catalogPath, zones, filtercmd.DialContext(dial), &tls.Config{MinVersion: tls.VersionTLS12})
		if err != nil {
			return err
		}
		defer plan.Close()
	}
	return serveScoped(device, address, port, zones, probeName, rules, plan, packDir, statsDir, expectedGeneration, servers, scopedRuntimeOptions{Direct: direct, DoH: dohRuntime, InventoryDigest: directDigest})
}

// Shared product lifecycle. Only serve() constructs upstreams in a shipped binary;
// tests may substitute a loopback upstream without weakening tunnel admission.
type scopedRuntimeOptions struct {
	Direct          directPeerGate
	DoH             *dohPilotRuntime
	InventoryDigest string
}

func serveScoped(device string, address netip.Addr, port int, zones []string, probeName string, rules *dnsfilter.Policy, plan *filtercmd.ServicePlan, packDir, statsDir, expectedGeneration string, servers []upstream.Upstream, options ...scopedRuntimeOptions) error {
	var err error
	var live filterRuntime
	if len(options) == 1 {
		live.inventoryDigest = options[0].InventoryDigest
	}
	live.store = packDir
	live.componentMarker = nativeMarkerForStore(packDir)
	live.refreshComponentGate()
	live.setManual(rules)
	var reload chan os.Signal
	if packDir != "" {
		b, e := localFilterBudget(packDir, 0)
		if e != nil {
			return e
		}
		if e = live.reloadConfigured(packDir, b, rules, expectedGeneration); e != nil {
			return e
		}
		reload = make(chan os.Signal, 1)
		signal.Notify(reload, syscall.SIGHUP)
		defer signal.Stop(reload)
	}
	token := ""
	if statsDir != "" {
		token, err = newReceiptToken()
		if err != nil {
			return err
		}
	}
	observed := expectedGeneration
	if rules != nil {
		observed = ""
	} else if packDir == "" {
		observed = "off"
	}
	var gate directPeerGate
	if len(options) > 1 {
		return errors.New("invalid listener settings")
	}
	if len(options) == 1 {
		gate = options[0].Direct
	}
	server, err := newProxyWithPeerPolicySource(address, port, servers, zones, probeName, live.policyFor, plan, token, gate, observed)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err = server.Start(ctx); err != nil {
		return err
	}
	if statsDir != "" {
		release, e := publishReceipt(statsDir, server.Addr(proxy.ProtoUDP).String(), token)
		if e != nil {
			_ = server.Shutdown(ctx)
			return e
		}
		defer release()
	}
	fmt.Printf("vward-dns listening on %s:%d, tunnel=%s\n", address, port, device)
	var dohTick <-chan time.Time
	var dohRuntime *dohPilotRuntime
	if len(options) == 1 && options[0].DoH != nil {
		dohRuntime = options[0].DoH
		dohRuntime.allowed = func(name string) bool { return !live.policy().BlocksQuery(name) }
		tick := time.NewTicker(5 * time.Second)
		defer tick.Stop()
		dohTick = tick.C
	}
	var bindingTick <-chan time.Time
	if (digestOK(live.inventoryDigest) || live.componentMarker != "") && packDir != "" {
		ticker := time.NewTicker(time.Second)
		defer ticker.Stop()
		bindingTick = ticker.C
	}
loop:
	for {
		select {
		case <-ctx.Done():
			break loop
		case <-dohTick:
			dohRuntime.poll()
		case <-bindingTick:
			live.refreshComponentGate()
			live.refreshDeviceBindings()
		case <-reload:
			b, e := localFilterBudget(packDir, 0)
			if e == nil {
				e = live.reloadConfigured(packDir, b, rules, expectedGeneration)
			}
			if e != nil {
				fmt.Fprintln(os.Stderr, "filter reload rejected; previous policy retained")
			}
		}
	}

	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	return server.Shutdown(shutdown)
}

// Probe both services and YouTube's media DNS dependencies through the pilot or Keenetic :53.
func probe(address, probeName string) error {
	hosts := []string{
		"www.instagram.com.", "www.youtube.com.", "i.ytimg.com.", "redirector.googlevideo.com.",
	}
	if probeName != "" {
		hosts = []string{probeName}
	}
	for _, host := range hosts {
		ctx, cancel := context.WithTimeout(context.Background(), probeDeadline)
		err := probeHost(ctx, address, host)
		cancel()
		if err != nil {
			return fmt.Errorf("%s: %w", host, err)
		}
		fmt.Printf("dns-ok %s\n", host)
	}

	return nil
}

func probeHost(ctx context.Context, address, host string) error {
	var err error
	for attempt := 1; attempt <= 3; attempt++ {
		query := new(dns.Msg).SetQuestion(host, dns.TypeA)
		// Both tunnel upstreams can consume their full exchange budgets.
		client := &dns.Client{Timeout: 2 * upstreamTimeout}
		response, _, exchangeErr := client.ExchangeContext(ctx, query, address)
		if exchangeErr == nil && response.Response && response.Truncated {
			client.Net = "tcp"
			response, _, exchangeErr = client.ExchangeContext(ctx, query, address)
		}
		if exchangeErr != nil {
			err = exchangeErr
			if !retryableDNSIO(err) {
				return err
			}
		} else {
			if !matchesQuestion(response, query.Question[0]) || response.Truncated {
				return errors.New("DNS probe response does not match the query or is truncated")
			}
			if hasPublicIPv4(response) {
				return nil
			}
			err = fmt.Errorf("no public IPv4 answer (DNS status %d)", response.Rcode)
			if response.Rcode != dns.RcodeServerFailure && response.Rcode != dns.RcodeRefused {
				return err
			}
		}
		if attempt == 3 || !waitRetry(ctx, 250*time.Millisecond) {
			break
		}
	}

	return err
}

func health(address string, forwarding bool) error {
	name, size := healthName, 2
	if forwarding {
		name, size = forwardingName, 3
	}
	query := new(dns.Msg).SetQuestion(name, dns.TypeTXT)
	client := &dns.Client{Timeout: time.Second}
	response, _, err := client.Exchange(query, address)
	if err != nil {
		return err
	}
	if !matchesQuestion(response, query.Question[0]) || response.Truncated ||
		response.Rcode != dns.RcodeSuccess || len(response.Answer) != 1 {
		return errors.New("vward-dns health record missing")
	}
	record, ok := response.Answer[0].(*dns.TXT)
	if !ok || !strings.EqualFold(record.Hdr.Name, name) || len(record.Txt) != 1 {
		return errors.New("invalid vward-dns health record")
	}
	fields := strings.Fields(record.Txt[0])
	if len(fields) != size {
		return errors.New("invalid vward-dns counters")
	}
	for _, field := range fields {
		if _, err = strconv.ParseUint(field, 10, 64); err != nil {
			return err
		}
	}
	fmt.Println(strings.Join(fields, " "))

	return nil
}

func printFaults(address string) error {
	query := new(dns.Msg).SetQuestion(faultsName, dns.TypeTXT)
	client := &dns.Client{Net: "tcp", Timeout: time.Second}
	response, _, err := client.Exchange(query, address)
	if err != nil {
		return err
	}
	if response.Rcode != dns.RcodeSuccess {
		return fmt.Errorf("vward-dns fault status %d", response.Rcode)
	}
	for _, rr := range response.Answer {
		record, ok := rr.(*dns.TXT)
		if !ok || !strings.EqualFold(record.Hdr.Name, faultsName) || len(record.Txt) != 1 {
			return errors.New("invalid vward-dns fault record")
		}
		fmt.Println(record.Txt[0])
	}
	return nil
}

const componentVersion = "0.1.0"

func run(args []string) error {
	if len(args) > 0 {
		switch args[0] {
		case "front-lan-preview":
			return frontLANPreviewCLI(args[1:], os.Stdout)
		case "front-native-owner":
			return frontNativeOwnerCLI(args[1:], os.Stdout)
		case "front-direct-preview":
			return directPreviewCLI(args[1:], os.Stdout)
		case "front-opt-in":
			return frontOptIn(args[1:])
		case "serve-front":
			return serveStockFront(args[1:])
		case "front-supervise":
			return frontSupervise(args[1:])
		case "front-update-check":
			return frontUpdateCheck(args[1:])
		case "front-status":
			return frontStatus(args[1:])
		case "front-doh-status":
			return frontDoHStatus(args[1:])
		}
	}
	if len(args) > 0 && args[0] == "filter-direct-registry-enroll" {
		return directRegistryEnrollCLI(args[1:], os.Stdin, os.Stdout)
	}
	if len(args) > 0 && args[0] == "filter-device-profile" {
		return deviceProfileCLI(args[1:])
	}
	if len(args) > 0 && args[0] == "serve-global" {
		return globalServeCLI(args[1:])
	}
	if len(args) > 0 && args[0] == "global-proof" {
		return globalProofCLI(args[1:])
	}
	if len(args) > 0 && args[0] == "scope-pair-check" {
		return pairCLI(args[1:])
	}
	if len(args) > 0 && (args[0] == "filter-intent-show" || args[0] == "filter-intent-set" || args[0] == "filter-pilot-selection") {
		return filterIntentCLI(args)
	}
	if handled, err := filtercmd.DispatchLab(args); handled {
		return err
	}
	if len(args) != 0 && args[0] == "prepare-service-plan" {
		return filtercmd.PrepareServicePlan(args[1:])
	}
	if len(args) != 0 && args[0] == "doh-fallback-status" {
		return fallbackStatus(args[1:])
	}
	if len(args) != 0 && args[0] == "doh-pilot-selection" {
		return pilotDoHSelection(args[1:])
	}
	if len(args) != 0 && args[0] == "doh-scope-health" {
		return scopedDoHHealth(args[1:])
	}
	if len(args) != 0 && args[0] == "doh-plan-check" {
		return checkScopedDoH(args[1:])
	}
	if len(args) > 0 && args[0] == "handover-policy-check" {
		return handoverPolicyCheck(args[1:])
	}
	if len(args) > 0 && args[0] == "scope-health" {
		return splitHealthCLI(args[1:])
	}
	if len(args) == 3 && args[0] == "filter-report" && args[1] == "-stats-dir" {
		r, e := readReport(args[2])
		if e != nil {
			return e
		}
		return printReport(r)
	}
	if len(args) > 0 && args[0] == "filter-source-offer" {
		return sourceOfferCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "filter-sources-update" {
		return sourceUpdateCommand(args[1:])
	}
	if len(args) > 0 && args[0] == "filter-generation-prepare" {
		return prepareGeneration(args[1:])
	}
	if len(args) > 0 && args[0] == "filter-inventory-plan" {
		return reviewFilterInventory(args[1:], os.Stdin, os.Stdout)
	}
	if len(args) > 0 && args[0] == "filter-profile-plan" {
		return reviewFilterPlan(args[1:], os.Stdin, os.Stdout)
	}
	if len(args) > 0 && args[0] == "filter-profile-review" {
		return reviewFilterProfile(args[1:], os.Stdin, os.Stdout)
	}
	if len(args) == 1 && args[0] == "filter-capability" {
		fmt.Println(productFilterCapability)
		return nil
	}
	if len(args) != 0 && args[0] == "filter-check" {
		return productFilterCheck(args[1:])
	}
	if len(args) == 1 && args[0] == "version" {
		fmt.Printf("vward-dns %s %s/%s\n", componentVersion, runtime.GOOS, runtime.GOARCH)
		return nil
	}
	if len(args) == 1 && args[0] == "domains" {
		fmt.Println(strings.Join(domains, "\n"))

		return nil
	}
	if len(args) == 0 || (args[0] != "serve" && args[0] != "probe" && args[0] != "health" && args[0] != "faults") {
		return errors.New("usage: vward-dns version | domains | serve -tunnel DEVICE [-filter-rules FILE] [-service-plan FILE -service-catalog FILE] | prepare-service-plan | doh-plan-check | probe | health | faults [-address IPv4] [-port PORT] | filter-capability | filter-check -filter-rules FILE")
	}
	cmd := flag.NewFlagSet(args[0], flag.ContinueOnError)
	port := cmd.Int("port", defaultPort, "DNS port")
	host := cmd.String("address", routerLoopback.String(), "local DNS IPv4 address")
	device := cmd.String("tunnel", "", "Linux tunnel interface")
	scopePath := cmd.String("scope", "", "validated DNS scope file")
	filterRules := cmd.String("filter-rules", "", "explicit private VWARD rules for this scoped listener only")
	statsDir := cmd.String("filter-stats-dir", "", "explicit private tmpfs directory for live scoped metrics")
	directInventory := cmd.String("direct-client-inventory", "", "explicit private direct LAN transport bindings; no DHCP or route writes")
	selected := cmd.String("filter-generation", "", "exact owner-approved generation for this explicit filter store")
	pilotConsent := cmd.Bool("filter-pilot-consent", false, "require stored owner consent for the exact generation")
	packDir := cmd.String("filter-store", "", "explicit private compiled filter directory")
	planPath, catalogPath := scopedDoHFlags(cmd)
	intentPath := cmd.String("service-intents", "", "current private owner DoH assignments")
	inventoryPath := cmd.String("service-inventory", "", "trusted service catalog snapshot")
	dohApproval := cmd.String("service-approval-dir", "", "approved scoped supervisor runtime directory")
	dohHold := cmd.Bool("service-hold-until-approval", false, "hold previously active scoped DNS until reapproved")
	var forwarding bool
	if args[0] == "health" {
		cmd.BoolVar(&forwarding, "forwarding", false, "include upstream forwarding failures")
	}
	if err := cmd.Parse(args[1:]); err != nil {
		return err
	}
	if cmd.NArg() != 0 || *port < 1 || *port > 65535 {
		return errors.New("invalid port or extra arguments")
	}
	intentRequested, planRequested := false, false
	cmd.Visit(func(f *flag.Flag) {
		if f.Name == "service-plan" {
			planRequested = true
		}
		if f.Name == "service-intents" || f.Name == "service-inventory" {
			intentRequested = true
		}
	})
	if *dohHold && *dohApproval == "" {
		return errors.New("DoH hold requires supervisor approval directory")
	}
	if *dohApproval != "" && !intentRequested {
		return errors.New("DoH approval requires current intent paths")
	}
	if intentRequested {
		if args[0] != "serve" || *intentPath == "" || *inventoryPath == "" || *catalogPath == "" || planRequested {
			return errors.New("current intents, service inventory and catalog required for scoped serve")
		}
	} else if err := validateScopedDoHFlags(cmd, *planPath, *catalogPath, args[0] == "serve"); err != nil {
		return err
	}
	directFlag := false
	cmd.Visit(func(f *flag.Flag) { directFlag = directFlag || f.Name == "direct-client-inventory" })
	if directFlag && (args[0] != "serve" || *directInventory == "" || *statsDir == "") {
		return errors.New("direct inventory requires explicit scoped filtered serve and metrics")
	}
	statsFlag := false
	cmd.Visit(func(f *flag.Flag) { statsFlag = statsFlag || f.Name == "filter-stats-dir" })
	if statsFlag && (args[0] != "serve" || *statsDir == "") {
		return errors.New("metrics receipt is explicit and only for serve")
	}
	storeFlag := false
	cmd.Visit(func(f *flag.Flag) { storeFlag = storeFlag || f.Name == "filter-store" })
	if storeFlag && (args[0] != "serve" || *packDir == "") {
		return errors.New("filter store is explicit and only for serve")
	}
	selectedFlag := false
	cmd.Visit(func(f *flag.Flag) { selectedFlag = selectedFlag || f.Name == "filter-generation" })
	if selectedFlag {
		if args[0] != "serve" || *packDir == "" || len(*selected) != 64 || strings.Trim(*selected, "0123456789abcdef") != "" {
			return errors.New("filter generation requires serve, an explicit store, and a lowercase SHA-256")
		}
	}
	if *pilotConsent {
		if args[0] != "serve" || !selectedFlag || !storeFlag {
			return errors.New("pilot consent requires serve and an explicit generation")
		}
		b, e := localFilterBudget(*packDir, 0)
		if e != nil {
			return e
		}
		g, e := pilotFilterGeneration(*packDir, b)
		if e != nil || g != *selected {
			return errors.New("pilot filter consent changed")
		}
	}
	filterRequested := false
	cmd.Visit(func(f *flag.Flag) { filterRequested = filterRequested || f.Name == "filter-rules" })
	if filterRequested {
		if args[0] != "serve" {
			return errors.New("filter rules are only for serve or filter-check")
		}
		if *filterRules == "" {
			return invalidFilterInput
		}
	}
	address, err := netip.ParseAddr(*host)
	if err != nil || !address.Is4() || (!address.IsGlobalUnicast() && address != routerLoopback) {
		return errors.New("a specific IPv4 DNS address is required")
	}
	zones, probeName := domains, ""
	if *scopePath != "" {
		raw, readErr := os.ReadFile(*scopePath)
		if readErr != nil {
			return readErr
		}
		zones, probeName, err = parseScope(string(raw))
		if err != nil {
			return err
		}
	}
	endpoint := net.JoinHostPort(address.String(), strconv.Itoa(*port))
	if args[0] == "probe" {
		return probe(endpoint, probeName)
	}
	if args[0] == "health" {
		return health(endpoint, forwarding)
	}
	if args[0] == "faults" {
		return printFaults(endpoint)
	}
	if *device == "" || *port < 1024 || *port == 65053 {
		return errors.New("a tunnel and an unreserved DNS port are required")
	}

	var rules *dnsfilter.Policy
	if filterRequested {
		rules, err = loadProductFilter(*filterRules)
		if err != nil {
			return err
		}
	}
	var gate directPeerGate
	var directDigest string
	if *directInventory != "" {
		if args[0] != "serve" || *statsDir == "" || (rules == nil && *selected == "") {
			return errors.New("direct inventory requires explicit scoped filtered serve and metrics")
		}
		gate, directDigest, err = loadDirectInventoryPinned(*directInventory, address)
		if err != nil {
			return err
		}
	}
	return serve(*device, address, *port, zones, probeName, rules, *planPath, *catalogPath, *packDir, *statsDir, *selected, *intentPath, *inventoryPath, *dohApproval, *dohHold, gate, directDigest)
}

func main() {
	if len(os.Args) > 1 && os.Args[1] == "check-path" {
		os.Exit(dnsPathCommand(os.Args[2:]))
	}
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
