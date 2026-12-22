// Package filtercmd holds the existing scoped DoH planner and optional
// acceptance frontend. It does not authorize or change client DNS routes.
package filtercmd

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"io"
	"log/slog"
	"net"
	"net/netip"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
)

const maxRules = dnsfilter.MaxRules
const maxRuleBytes = dnsfilter.MaxRuleBytes

var loopback = netip.MustParseAddr("127.0.0.1")

type policy = dnsfilter.Policy

func hostname(s string) string                { return dnsfilter.NormalizeName(s) }
func validName(s string) bool                 { return dnsfilter.ValidName(s) }
func parseRules(r io.Reader) (*policy, error) { return dnsfilter.Parse(r) }

type loopUpstream struct{ endpoint string }

func (u loopUpstream) Address() string { return u.endpoint }
func (u loopUpstream) Close() error    { return nil }
func (u loopUpstream) Exchange(query *dns.Msg) (*dns.Msg, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	client := &dns.Client{Net: "udp"}
	reply, _, err := client.ExchangeContext(ctx, query, u.endpoint)
	if err != nil {
		return nil, err
	}
	if reply == nil {
		return nil, errors.New("empty DNS reply")
	}
	if reply.Truncated {
		client.Net = "tcp"
		reply, _, err = client.ExchangeContext(ctx, query, u.endpoint)
	}
	return reply, err
}

func response(q *dns.Msg, code int) *dns.Msg {
	m := new(dns.Msg).SetRcode(q, code)
	m.RecursionAvailable = true
	return m
}

func handler(p *policy, resolve func(*proxy.DNSContext) error, r *proxy.DNSContext) error {
	return loopbackHandler(p, resolve, r, false)
}

func loopbackHandler(p *policy, resolve func(*proxy.DNSContext) error, r *proxy.DNSContext, dual bool) error {
	q := r.Req
	peer := r.Addr.Addr().Unmap()
	if (peer != loopback && !(dual && peer == netip.IPv6Loopback())) || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET {
		r.Res = response(q, dns.RcodeRefused)
		return nil
	}
	name := q.Question[0].Name
	if p.BlocksQuery(name) {
		r.Res = response(q, dns.RcodeNameError)
		return nil
	}
	err := resolve(r)
	if err == nil && p.BlocksAnswer(name, r.Res) {
		r.Res = response(q, dns.RcodeNameError)
	}
	return err
}

func newFilterProxy(port int, p *policy, servers []upstream.Upstream) (*proxy.Proxy, error) {
	return newFilterProxyScoped(port, p, servers, nil)
}

func newFilterProxyScoped(port int, p *policy, servers []upstream.Upstream, scoped *serviceMap) (*proxy.Proxy, error) {
	return newLoopbackProxy(port, p, servers, false, func(s *proxy.Proxy, q *proxy.DNSContext) error {
		// A selected binding gets exactly one upstream, no cache and no
		// alternate resolver even if its TLS/HTTP stream fails.
		q.CustomUpstreamConfig = scoped.selectFor(q.Req.Question[0].Name)
		return s.Resolve(q)
	})
}

func newLoopbackProxy(port int, p *policy, servers []upstream.Upstream, dual bool, resolve proxy.RequestHandler) (*proxy.Proxy, error) {
	udp := []*net.UDPAddr{{IP: loopback.AsSlice(), Port: port}}
	tcp := []*net.TCPAddr{{IP: loopback.AsSlice(), Port: port}}
	if dual {
		ip := netip.IPv6Loopback().AsSlice()
		udp = append(udp, &net.UDPAddr{IP: ip, Port: port})
		tcp = append(tcp, &net.TCPAddr{IP: ip, Port: port})
	}
	return proxy.New(&proxy.Config{
		UDPListenAddr:  udp,
		TCPListenAddr:  tcp,
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: servers},
		UpstreamMode:   proxy.UpstreamModeParallel,
		MaxGoroutines:  32,
		Logger:         slog.New(slog.DiscardHandler),
		RequestHandler: func(s *proxy.Proxy, r *proxy.DNSContext) error {
			return loopbackHandler(p, func(q *proxy.DNSContext) error { return resolve(s, q) }, r, dual)
		},
	})
}

func upstreamFor(raw, bootstrap string, listenPort int) (upstream.Upstream, error) {
	if strings.HasPrefix(raw, "https://") {
		endpoint, ip, err := parseDoHEndpoint(raw, bootstrap)
		if err != nil {
			return nil, err
		}
		return &dohUpstream{endpoint: endpoint, client: newDoHClient(endpoint, ip, &tls.Config{MinVersion: tls.VersionTLS12})}, nil
	}
	addr, err := netip.ParseAddrPort(raw)
	if bootstrap != "" || err != nil || addr.Addr() != loopback || addr.Port() < 1024 || int(addr.Port()) == listenPort {
		return nil, errors.New("use a distinct high loopback upstream port or explicit DoH with static bootstrap")
	}
	return loopUpstream{endpoint: addr.String()}, nil
}

// Run is the legacy opt-in frontend; the product resolver uses only the
// narrow plan API and the tagged Linux dispatcher, not this entry point.
func Run(args []string) error { return run(args) }

func run(args []string) error {
	if handled, err := labDispatch(args); handled {
		return err
	}
	if len(args) != 0 {
		if args[0] == "prepare-service-plan" {
			return prepareServicePlan(args[1:])
		}
		if args[0] == "migrate-managed" {
			return runManagedMigration(args[1:])
		}
		if args[0] == "binding-trial" || args[0] == "binding-restore" {
			return runBinding(args)
		}
		if args[0] == "status" || args[0] == "stop" {
			return runControl(args)
		}
		if args[0] == "start" {
			args = args[1:]
		}
	}

	fs := flag.NewFlagSet("vward-dns-filter", flag.ContinueOnError)
	control := fs.String("control", "", "optional private Unix socket for status and stop")
	port := fs.Int("port", 0, "explicit high loopback listen port")
	next := fs.String("upstream", "", "independent 127.0.0.1:HIGH_PORT or HTTPS /dns-query")
	bootstrap := fs.String("bootstrap", "", "static IP for HTTPS upstream; no DNS bootstrap")
	rules := fs.String("rules", "", "local three-column rules: allow|block exact|suffix domain")
	servicePlan := fs.String("service-plan", "", "owned private prepared JSON plan for scoped DoH service rules")
	serviceCatalog := fs.String("service-catalog", "", "owned private catalog snapshot used by the scoped plan")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 || *port < 1024 || *port > 65535 || *rules == "" {
		return errors.New("requires an explicit high -port and -rules")
	}
	nextServer, err := upstreamFor(*next, *bootstrap, *port)
	if err != nil {
		return err
	}
	defer nextServer.Close()
	f, err := os.Open(*rules)
	if err != nil {
		return err
	}
	p, err := parseRules(f)
	_ = f.Close()
	if err != nil {
		return err
	}
	var scoped *serviceMap
	if *servicePlan != "" {
		data, planErr := checkedPreparedInput(*servicePlan, *serviceCatalog)
		if planErr != nil {
			return planErr
		}
		scoped, err = compileServiceMap(bytes.NewReader(data), func(_ string, endpoint *url.URL, ip netip.Addr) (upstream.Upstream, error) {
			return &dohUpstream{endpoint: endpoint, client: newDoHClient(endpoint, ip, &tls.Config{MinVersion: tls.VersionTLS12})}, nil
		})
		if err != nil {
			return err
		}
		defer scoped.close()
	} else if *serviceCatalog != "" {
		return errors.New("a prepared service plan is required")
	}
	server, err := newFilterProxyScoped(*port, p, []upstream.Upstream{nextServer}, scoped)
	if err != nil {
		return err
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	var ctl *net.UnixListener
	if *control != "" {
		ctl, err = listenControl(*control)
		if err != nil {
			return err
		}
		defer ctl.Close()
	}
	if err = server.Start(ctx); err != nil {
		return err
	}
	if ctl != nil {
		go controlLoop(ctl, stop)
	}
	<-ctx.Done()
	shutdown, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	return server.Shutdown(shutdown)
}
