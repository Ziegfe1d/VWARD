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
	"sync/atomic"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

const (
	defaultPort     = 65153
	upstreamTimeout = 2500 * time.Millisecond
	probeDeadline   = 7 * time.Second
	healthName      = "health.vward-dns.invalid."
	forwardingName  = "forwarding.vward-dns.invalid."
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
}

func (u *tunnelUpstream) Address() string { return u.address }
func (u *tunnelUpstream) Close() error    { return nil }

func (u *tunnelUpstream) Exchange(request *dns.Msg) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(context.Background(), upstreamTimeout)
	defer cancel()

	query := request.Copy()
	query.Id = dns.Id()
	// Give a lost UDP request one more chance without extending the time
	// available to this resolver or changing the TCP truncation fallback.
	first, finishFirst := context.WithTimeout(ctx, upstreamTimeout/2)
	response, err := u.exchange(first, "udp", query)
	finishFirst()
	if (retryableDNSIO(err) || (err == nil && !response.Truncated && response.Rcode == dns.RcodeServerFailure)) &&
		waitRetry(ctx, 100*time.Millisecond) {
		query.Id = dns.Id()
		response, err = u.exchange(ctx, "udp", query)
	}
	if err == nil && response.Truncated {
		response, err = u.exchange(ctx, "tcp", query)
	}
	if err != nil {
		return nil, err
	}
	if response.Truncated || (response.Rcode != dns.RcodeSuccess && response.Rcode != dns.RcodeNameError) {
		return nil, fmt.Errorf("upstream DNS status %d or truncated TCP response", response.Rcode)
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

	dialer := &net.Dialer{Control: func(_, _ string, socket syscall.RawConn) error {
		var bindErr error
		err := socket.Control(func(fd uintptr) {
			bindErr = syscall.SetsockoptString(int(fd), syscall.SOL_SOCKET, syscall.SO_BINDTODEVICE, device)
		})

		return errors.Join(err, bindErr)
	}}

	return dialer.DialContext, nil
}

func newProxy(address netip.Addr, port int, servers []upstream.Upstream, zones []string, probeName string) (*proxy.Proxy, error) {
	stats := &pilotStats{}
	return proxy.New(&proxy.Config{
		UDPListenAddr:  []*net.UDPAddr{{IP: address.AsSlice(), Port: port}},
		TCPListenAddr:  []*net.TCPAddr{{IP: address.AsSlice(), Port: port}},
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: servers},
		MaxGoroutines:  16,
		Logger:         slog.New(slog.DiscardHandler),
		RequestHandler: func(p *proxy.Proxy, request *proxy.DNSContext) error {
			questions := request.Req.Question
			peer := request.Addr.Addr().Unmap()
			if (peer != address && peer != routerLoopback) ||
				request.Req.Opcode != dns.OpcodeQuery || len(questions) != 1 ||
				questions[0].Qclass != dns.ClassINET {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)

				return nil
			}
			name := strings.ToLower(questions[0].Name)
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
			if !inScope(questions[0].Name, zones) {
				request.Res = new(dns.Msg).SetRcode(request.Req, dns.RcodeRefused)

				return nil
			}
			err := p.Resolve(request)
			if err != nil {
				stats.failures.Add(1)
			} else {
				stats.count(request.Res, probeName)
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
		servers = append(servers, &tunnelUpstream{address: resolver, dial: dial})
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

func run(args []string) error {
	if len(args) == 1 && args[0] == "domains" {
		fmt.Println(strings.Join(domains, "\n"))

		return nil
	}
	if len(args) == 0 || (args[0] != "serve" && args[0] != "probe" && args[0] != "health") {
		return errors.New("usage: vward-dns domains | serve -tunnel DEVICE | probe | health [-address IPv4] [-port PORT]")
	}
	cmd := flag.NewFlagSet(args[0], flag.ContinueOnError)
	port := cmd.Int("port", defaultPort, "DNS port")
	host := cmd.String("address", routerLoopback.String(), "local DNS IPv4 address")
	device := cmd.String("tunnel", "", "Linux tunnel interface")
	scopePath := cmd.String("scope", "", "validated DNS scope file")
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
	if *device == "" || *port < 1024 || *port == 65053 {
		return errors.New("a tunnel and an unreserved DNS port are required")
	}

	return serve(*device, address, *port, zones, probeName)
}

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
