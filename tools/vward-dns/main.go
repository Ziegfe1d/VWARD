// vward-dns is the local resolver for VWARD's per-domain DNS pilot.
package main

import (
	"context"
	_ "embed"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

const (
	defaultPort   = 65153
	probeDeadline = 7 * time.Second
	healthName    = "health.vward-dns.invalid."
	faultsName    = "faults.vward-dns.invalid."
	maxDNSQueries = 16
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
	first  atomic.Uint64
	second atomic.Uint64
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
	if response == nil || response.Rcode != dns.RcodeSuccess || len(response.Question) != 1 {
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

	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()

	query := request.Copy()
	query.Id = dns.Id()
	for _, transport := range []string{"udp", "tcp"} {
		response, err := u.exchange(ctx, transport, query)
		if err != nil {
			return nil, err
		}
		if response.Truncated && transport == "udp" {
			continue
		}
		if response.Truncated || (response.Rcode != dns.RcodeSuccess && response.Rcode != dns.RcodeNameError) {
			return nil, upstreamReplyError{rcode: response.Rcode, truncated: response.Truncated}
		}
		response.Id = request.Id

		return response, nil
	}

	return nil, errors.New("no complete DNS response")
}

func (u *tunnelUpstream) exchange(ctx context.Context, transport string, query *dns.Msg) (*dns.Msg, error) {
	conn, err := u.dial(ctx, transport+"4", u.address)
	if err != nil {
		return nil, err
	}
	defer conn.Close()

	client := &dns.Client{Net: transport, Timeout: 2500 * time.Millisecond}
	response, _, err := client.ExchangeWithConnContext(ctx, query, &dns.Conn{Conn: conn})
	if err != nil {
		return nil, err
	}
	if transport == "udp" && response.Response && response.Truncated {
		return response, nil
	}
	if !response.Response || len(response.Question) != 1 ||
		!strings.EqualFold(response.Question[0].Name, query.Question[0].Name) ||
		response.Question[0].Qtype != query.Question[0].Qtype ||
		response.Question[0].Qclass != query.Question[0].Qclass {
		return nil, errors.New("upstream response does not match the query")
	}

	return response, nil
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

// checkDNSPath proves a remote DNS response without the system resolver.
// Some VPNs filter UDP/53. Report an outage only if TCP also fails.
func checkDNSPath(u *tunnelUpstream) int {
	udp := probeDNSPath(u, "udp")
	if udp == 0 {
		return 0
	}
	tcp := probeDNSPath(u, "tcp")
	if tcp == 0 || (udp == 1 && tcp == 1) {
		return tcp
	}
	return 2
}

func probeDNSPath(u *tunnelUpstream, transport string) int {
	ctx, cancel := context.WithTimeout(context.Background(), 2500*time.Millisecond)
	defer cancel()
	query := new(dns.Msg).SetQuestion("example.com.", dns.TypeA)
	response, err := u.exchange(ctx, transport, query)
	if err != nil {
		var netErr net.Error
		if (errors.As(err, &netErr) && netErr.Timeout()) || errors.Is(err, syscall.ENETUNREACH) ||
			errors.Is(err, syscall.EHOSTUNREACH) || errors.Is(err, syscall.ECONNREFUSED) {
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
	stats := &pilotStats{}
	faults := &dnsFaults{}
	return proxy.New(&proxy.Config{
		UDPListenAddr:  []*net.UDPAddr{{IP: address.AsSlice(), Port: port}},
		TCPListenAddr:  []*net.TCPAddr{{IP: address.AsSlice(), Port: port}},
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: servers},
		// Two sequential timeouts can outlast the downstream DNS forwarder.
		UpstreamMode:  proxy.UpstreamModeParallel,
		MaxGoroutines: maxDNSQueries,
		Logger:        slog.New(slog.DiscardHandler),
		RequestHandler: func(p *proxy.Proxy, request *proxy.DNSContext) error {
			questions := request.Req.Question
			peer := request.Addr.Addr().Unmap()
			if (peer != address && peer != routerLoopback) ||
				request.Req.Opcode != dns.OpcodeQuery || len(questions) != 1 ||
				questions[0].Qclass != dns.ClassINET {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)
				if peer == address || peer == routerLoopback {
					faults.record(request, "request_refused", 0)
				}

				return nil
			}
			if strings.EqualFold(questions[0].Name, healthName) && questions[0].Qtype == dns.TypeTXT {
				request.Res = new(dns.Msg).SetReply(request.Req)
				request.Res.Answer = []dns.RR{&dns.TXT{
					Hdr: dns.RR_Header{Name: healthName, Rrtype: dns.TypeTXT, Class: dns.ClassINET},
					Txt: []string{fmt.Sprintf("%d %d", stats.first.Load(), stats.second.Load())},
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
			start := time.Now()
			err := p.Resolve(request)
			if err == nil {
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

func serve(device string, address netip.Addr, port int, zones []string, probeName string) error {
	dial, err := tunnelDialer(device)
	if err != nil {
		return err
	}
	servers := make([]upstream.Upstream, 0, len(resolvers))
	for _, resolver := range resolvers {
		servers = append(servers, newTunnelUpstream(resolver, dial))
	}

	server, err := newProxy(address, port, servers, zones, probeName)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	if err = server.Start(ctx); err != nil {
		return err
	}
	fmt.Printf("vward-dns listening on %s:%d, tunnel=%s\n", address, port, device)
	<-ctx.Done()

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
		query := new(dns.Msg).SetQuestion(host, dns.TypeA)
		client := &dns.Client{Timeout: probeDeadline}
		response, _, err := client.Exchange(query, address)
		if err != nil {
			return fmt.Errorf("%s: %w", host, err)
		}
		if response.Truncated {
			client.Net = "tcp"
			response, _, err = client.Exchange(query, address)
			if err != nil {
				return fmt.Errorf("%s over TCP: %w", host, err)
			}
		}
		ok := false
		for _, answer := range response.Answer {
			if a, isA := answer.(*dns.A); isA && a.A.IsGlobalUnicast() && !a.A.IsPrivate() {
				ok = true
				break
			}
		}
		if response.Rcode != dns.RcodeSuccess || !ok {
			return fmt.Errorf("%s: no public IPv4 answer (DNS status %d)", host, response.Rcode)
		}
		fmt.Printf("dns-ok %s\n", host)
	}

	return nil
}

func health(address string) error {
	query := new(dns.Msg).SetQuestion(healthName, dns.TypeTXT)
	client := &dns.Client{Timeout: time.Second}
	response, _, err := client.Exchange(query, address)
	if err != nil {
		return err
	}
	if response.Rcode != dns.RcodeSuccess || len(response.Answer) != 1 {
		return errors.New("vward-dns health record missing")
	}
	record, ok := response.Answer[0].(*dns.TXT)
	if !ok || !strings.EqualFold(record.Hdr.Name, healthName) || len(record.Txt) != 1 {
		return errors.New("invalid vward-dns health record")
	}
	fields := strings.Fields(record.Txt[0])
	if len(fields) != 2 {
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

func run(args []string) error {
	if len(args) == 1 && args[0] == "domains" {
		fmt.Println(strings.Join(domains, "\n"))

		return nil
	}
	if len(args) == 0 || (args[0] != "serve" && args[0] != "probe" && args[0] != "health" && args[0] != "faults") {
		return errors.New("usage: vward-dns domains | serve -tunnel DEVICE | probe | health | faults [-address IPv4] [-port PORT]")
	}
	cmd := flag.NewFlagSet(args[0], flag.ContinueOnError)
	port := cmd.Int("port", defaultPort, "DNS port")
	host := cmd.String("address", routerLoopback.String(), "local DNS IPv4 address")
	device := cmd.String("tunnel", "", "Linux tunnel interface")
	scopePath := cmd.String("scope", "", "validated DNS scope file")
	if err := cmd.Parse(args[1:]); err != nil {
		return err
	}
	if cmd.NArg() != 0 || *port < 1 || *port > 65535 {
		return errors.New("invalid port or extra arguments")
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
		return health(endpoint)
	}
	if args[0] == "faults" {
		return printFaults(endpoint)
	}
	if *device == "" || *port < 1024 || *port == 65053 {
		return errors.New("a tunnel and an unreserved DNS port are required")
	}

	return serve(*device, address, *port, zones, probeName)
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
