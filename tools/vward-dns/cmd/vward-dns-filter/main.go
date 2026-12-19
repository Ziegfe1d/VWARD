// vward-dns-filter is a stand-only opt-in local DNS filter. It does not
// configure the router, change DNS bindings, or replace a running resolver.
package main

import (
	"bufio"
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
	"strings"
	"syscall"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

const maxRules = 20000
const maxRuleBytes = 2 << 20
const (
	noRule = iota
	allow
	block
)

var loopback = netip.MustParseAddr("127.0.0.1")

type policy struct {
	exact  map[string]int
	suffix map[string]int
}

func hostname(s string) string { return strings.ToLower(strings.TrimSuffix(s, ".")) }

func validName(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func parseRules(r io.Reader) (*policy, error) {
	p := &policy{exact: make(map[string]int), suffix: make(map[string]int)}
	limit := &io.LimitedReader{R: r, N: maxRuleBytes + 1}
	scan := bufio.NewScanner(limit)
	scan.Buffer(make([]byte, 1024), 1024)
	line, count := 0, 0
	for scan.Scan() {
		line++
		fields := strings.Fields(scan.Text())
		if len(fields) == 0 || strings.HasPrefix(fields[0], "#") {
			continue
		}
		if len(fields) != 3 {
			return nil, fmt.Errorf("invalid syntax on line %d", line)
		}
		act := noRule
		if fields[0] == "allow" {
			act = allow
		}
		if fields[0] == "block" {
			act = block
		}
		m := p.exact
		if fields[1] == "suffix" {
			m = p.suffix
		}
		name := hostname(fields[2])
		if act == noRule || fields[1] != "exact" && fields[1] != "suffix" || !validName(name) {
			return nil, fmt.Errorf("invalid rule on line %d", line)
		}
		if old, ok := m[name]; ok && old != act {
			return nil, fmt.Errorf("conflicting duplicate on line %d", line)
		}
		m[name] = act
		count++
		if count > maxRules {
			return nil, errors.New("too many filter rules")
		}
	}
	if err := scan.Err(); err != nil {
		return nil, err
	}
	if limit.N == 0 {
		return nil, errors.New("filter file too large")
	}
	return p, nil
}

// Exceptions take precedence over blocks. Match suffixes by DNS label, not
// raw string suffix. Scope remains limited to rules explicitly supplied.
func (p *policy) decision(q string) int {
	name := hostname(q)
	result := p.exact[name]
	for tail := name; ; {
		a := p.suffix[tail]
		if a == allow {
			return allow
		}
		if a == block && result == noRule {
			result = block
		}
		_, next, found := strings.Cut(tail, ".")
		if !found {
			break
		}
		tail = next
	}
	return result
}

func (p *policy) blockReply(q string, msg *dns.Msg) bool {
	if msg == nil || msg.Rcode != dns.RcodeSuccess || p.decision(q) == allow {
		return false
	}
	aliases := make(map[string][]string)
	for _, rr := range msg.Answer {
		if cn, ok := rr.(*dns.CNAME); ok && cn.Hdr.Class == dns.ClassINET {
			name := hostname(cn.Hdr.Name)
			aliases[name] = append(aliases[name], hostname(cn.Target))
		}
	}
	visited := map[string]bool{hostname(q): true}
	queue := []string{hostname(q)}
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		for _, dest := range aliases[name] {
			if visited[dest] {
				continue
			}
			visited[dest] = true
			switch p.decision(dest) {
			case block:
				return true
			}
			queue = append(queue, dest)
		}
	}
	return false
}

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
	q := r.Req
	if r.Addr.Addr().Unmap() != loopback || q.Opcode != dns.OpcodeQuery || len(q.Question) != 1 || q.Question[0].Qclass != dns.ClassINET {
		r.Res = response(q, dns.RcodeRefused)
		return nil
	}
	name := q.Question[0].Name
	if p.decision(name) == block {
		r.Res = response(q, dns.RcodeNameError)
		return nil
	}
	err := resolve(r)
	if err == nil && p.blockReply(name, r.Res) {
		r.Res = response(q, dns.RcodeNameError)
	}
	return err
}

func newFilterProxy(port int, p *policy, servers []upstream.Upstream) (*proxy.Proxy, error) {
	return proxy.New(&proxy.Config{
		UDPListenAddr:  []*net.UDPAddr{{IP: loopback.AsSlice(), Port: port}},
		TCPListenAddr:  []*net.TCPAddr{{IP: loopback.AsSlice(), Port: port}},
		UpstreamConfig: &proxy.UpstreamConfig{Upstreams: servers},
		UpstreamMode:   proxy.UpstreamModeParallel,
		MaxGoroutines:  32,
		Logger:         slog.New(slog.DiscardHandler),
		RequestHandler: func(s *proxy.Proxy, r *proxy.DNSContext) error { return handler(p, s.Resolve, r) },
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

func run(args []string) error {
	if len(args) != 0 {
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
	server, err := newFilterProxy(*port, p, []upstream.Upstream{nextServer})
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

func main() {
	if err := run(os.Args[1:]); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
