package main

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

func TestPilotScope(t *testing.T) {
	for _, name := range []string{"YouTube.com.", "r1.googlevideo.com.", "www.instagram.com."} {
		if !selected(name) {
			t.Fatalf("pilot omitted %s", name)
		}
	}
	for _, name := range []string{"notyoutube.com.", "youtube.com.example.", "example.org."} {
		if selected(name) {
			t.Fatalf("unexpected DNS scope: %s", name)
		}
	}
	if _, err := tunnelDialer("lo"); err == nil {
		t.Fatal("loopback unexpectedly accepted as a VPN")
	}
	for _, address := range []string{"0.0.0.0", "::", "224.0.0.1", "invalid"} {
		if err := run([]string{"probe", "-address", address}); err == nil || err.Error() != "a specific IPv4 DNS address is required" {
			t.Fatalf("invalid DNS address %q was accepted: %v", address, err)
		}
	}
}

func TestPathProbeClassifiesRemoteAnswers(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		rc   int
	}{
		{"network timeout", context.DeadlineExceeded, 1},
		{"local error", errors.New("bind denied"), 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			u := &tunnelUpstream{address: "8.8.8.8:53", dial: func(context.Context, string, string) (net.Conn, error) {
				return nil, tc.err
			}}
			if got := checkDNSPath(u); got != tc.rc {
				t.Fatalf("got %d, want %d", got, tc.rc)
			}
		})
	}
}

func TestPilotExchange(t *testing.T) {
	packet, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp4", packet.LocalAddr().String())
	if err != nil {
		packet.Close()
		t.Fatal(err)
	}
	handler := dns.HandlerFunc(func(writer dns.ResponseWriter, req *dns.Msg) {
		reply := new(dns.Msg).SetReply(req)
		if _, isUDP := writer.RemoteAddr().(*net.UDPAddr); isUDP {
			reply.Truncated = true
		} else {
			reply.Answer = []dns.RR{ipv4Answer(req)}
		}
		_ = writer.WriteMsg(reply)
	})
	for _, server := range []*dns.Server{
		{PacketConn: packet, Handler: handler},
		{Listener: listener, Handler: handler},
	} {
		ready := make(chan struct{})
		server.NotifyStartedFunc = func() { close(ready) }
		go func() { _ = server.ActivateAndServe() }()
		<-ready
		t.Cleanup(func() { _ = server.Shutdown() })
	}

	var networks []string
	dialer := &net.Dialer{}
	bound := newTunnelUpstream(packet.LocalAddr().String(), func(ctx context.Context, network, addr string) (net.Conn, error) {
		networks = append(networks, network)
		return dialer.DialContext(ctx, network, addr)
	})
	request := new(dns.Msg).SetQuestion("www.youtube.com.", dns.TypeA)
	response, err := bound.Exchange(request)
	if err != nil || len(response.Answer) != 1 || response.Id != request.Id {
		t.Fatalf("DNS over UDP then TCP: %v %v", response, err)
	}
	if len(networks) != 2 || networks[0] != "udp4" || networks[1] != "tcp4" {
		t.Fatalf("both transports must use the supplied VPN dialer: %v", networks)
	}
	if got := checkDNSPath(bound); got != 0 {
		t.Fatalf("the matching remote DNS answer must prove the path: %d", got)
	}
	bound.dial = func(ctx context.Context, network, addr string) (net.Conn, error) {
		if network == "udp4" {
			return nil, context.DeadlineExceeded
		}
		return dialer.DialContext(ctx, network, addr)
	}
	if got := checkDNSPath(bound); got != 0 {
		t.Fatalf("UDP filtering must still allow a TCP answer to prove the path: %d", got)
	}
}

func startUDPResolver(t *testing.T, handler dns.HandlerFunc) string {
	t.Helper()
	packet, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ready := make(chan struct{})
	server := &dns.Server{PacketConn: packet, Handler: handler, NotifyStartedFunc: func() { close(ready) }}
	go func() { _ = server.ActivateAndServe() }()
	<-ready
	t.Cleanup(func() { _ = server.Shutdown() })
	return packet.LocalAddr().String()
}

func ipv4Answer(req *dns.Msg) *dns.A {
	return &dns.A{
		Hdr: dns.RR_Header{Name: req.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60},
		A:   net.IPv4(203, 0, 113, 8),
	}
}

func TestProbeRetriesTemporaryFailures(t *testing.T) {
	for _, tc := range []struct {
		name    string
		rcodes  []int
		want    int32
		success bool
	}{
		{"recovery", []int{dns.RcodeServerFailure, dns.RcodeRefused}, 3, true},
		{"outage", []int{dns.RcodeServerFailure, dns.RcodeServerFailure, dns.RcodeServerFailure}, 3, false},
		{"nxdomain", []int{dns.RcodeNameError}, 1, false},
		{"nodata", []int{dns.RcodeSuccess}, 1, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			address := startUDPResolver(t, func(w dns.ResponseWriter, req *dns.Msg) {
				n := int(attempts.Add(1)) - 1
				res := new(dns.Msg).SetReply(req)
				if n < len(tc.rcodes) {
					res.Rcode = tc.rcodes[n]
				} else {
					res.Answer = []dns.RR{ipv4Answer(req)}
				}
				_ = w.WriteMsg(res)
			})
			err := probe(address, "www.youtube.com.")
			if got := attempts.Load(); (err == nil) != tc.success || got != tc.want {
				t.Fatalf("probe success=%v after %d requests, error=%v", err == nil, got, err)
			}
		})
	}
}

func TestTunnelExchangeRetriesTemporaryUDPFailure(t *testing.T) {
	for _, initial := range []struct {
		name string
		drop bool
	}{
		{"servfail", false},
		{"timeout", true},
	} {
		t.Run(initial.name, func(t *testing.T) { testTunnelUDPRetry(t, initial.drop) })
	}
}

func testTunnelUDPRetry(t *testing.T, drop bool) {
	t.Helper()
	var attempts atomic.Int32
	address := startUDPResolver(t, func(w dns.ResponseWriter, req *dns.Msg) {
		res := new(dns.Msg).SetReply(req)
		if attempts.Add(1) == 1 {
			if drop {
				return
			}
			res.Rcode = dns.RcodeServerFailure
		} else {
			res.Answer = []dns.RR{ipv4Answer(req)}
		}
		_ = w.WriteMsg(res)
	})
	dialer := &net.Dialer{}
	var networks []string
	u := newTunnelUpstream(address, func(ctx context.Context, network, addr string) (net.Conn, error) {
		networks = append(networks, network)
		return dialer.DialContext(ctx, network, addr)
	})
	req := new(dns.Msg).SetQuestion("www.youtube.com.", dns.TypeA)
	res, err := u.Exchange(req)
	if err != nil || len(res.Answer) != 1 || res.Id != req.Id {
		t.Fatalf("wanted a matching answer after the upstream recovered, got %v, %v", res, err)
	}
	if got := attempts.Load(); got != 2 || len(networks) != 2 || networks[0] != "udp4" || networks[1] != "udp4" {
		t.Fatalf("expected two UDP exchanges on the supplied dialer, got %d via %v", got, networks)
	}
}

func TestForwardingProofRequiresPublicIPv4Answer(t *testing.T) {
	query := new(dns.Msg).SetQuestion("www.youtube.com.", dns.TypeA)
	stats := &pilotStats{}
	stats.count(new(dns.Msg).SetReply(query), "")
	res := new(dns.Msg).SetReply(query)
	answer := ipv4Answer(query)
	answer.A = net.IPv4(192, 168, 1, 2)
	res.Answer = []dns.RR{answer}
	stats.count(res, "")
	if got := stats.first.Load(); got != 0 {
		t.Fatalf("empty or private DNS answers incremented the proof counter: %d", got)
	}
	res.Answer = []dns.RR{ipv4Answer(query)}
	stats.count(res, "")
	if got := stats.first.Load(); got != 1 {
		t.Fatalf("public A answer did not increment the proof counter: %d", got)
	}
}

func TestTunnelDNSFailureFitsForwarderDeadline(t *testing.T) {
	var servers []upstream.Upstream
	for range 2 {
		// Keep both UDP and TCP sockets open without answers. Ordinary DNS
		// now reserves time for TCP, so a UDP-only sink would get an immediate
		// TCP connection refusal rather than reproduce a full upstream timeout.
		sink, err := net.ListenPacket("udp4", "127.0.0.1:0")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = sink.Close() })
		tcpSink, err := net.Listen("tcp4", sink.LocalAddr().String())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = tcpSink.Close() })
		dialer := &net.Dialer{}
		servers = append(servers, newTunnelUpstream(sink.LocalAddr().String(), dialer.DialContext))
	}

	p, err := newProxy(routerLoopback, 0, servers, []string{"example.org"}, "www.example.org.")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(ctx) })
	client := &dns.Client{Timeout: 4 * time.Second}
	query := new(dns.Msg).SetQuestion("www.example.org.", dns.TypeA)
	started := time.Now()
	reply, _, err := client.Exchange(query, p.Addr(proxy.ProtoUDP).String())
	if err != nil {
		t.Fatalf("no DNS response before the forwarder's deadline (%s): %v", time.Since(started), err)
	}
	if reply.Rcode != dns.RcodeServerFailure {
		t.Fatalf("both VPN resolvers timed out: want SERVFAIL, got %v", reply)
	}
	t.Logf("SERVFAIL took %s", time.Since(started))
	client.Net = "tcp"
	status, _, err := client.Exchange(new(dns.Msg).SetQuestion(faultsName, dns.TypeTXT), p.Addr(proxy.ProtoTCP).String())
	if err != nil || len(status.Answer) != 1 || strings.Count(status.Answer[0].(*dns.TXT).Txt[0], "=timeout") != 2 {
		t.Fatalf("expected both upstream timeouts in fault history: %v, %v", status, err)
	}
}

type testUpstream struct {
	exchanges atomic.Int32
	failed    atomic.Bool
}

func (*testUpstream) Address() string { return "test resolver" }
func (*testUpstream) Close() error    { return nil }

func (u *testUpstream) Exchange(req *dns.Msg) (*dns.Msg, error) {
	u.exchanges.Add(1)
	if u.failed.Load() {
		return nil, errors.New("test tunnel unavailable")
	}
	res := new(dns.Msg).SetReply(req)
	if req.Question[0].Qtype == dns.TypeA {
		res.Answer = []dns.RR{ipv4Answer(req)}
	}
	return res, nil
}

func TestPilotListener(t *testing.T) {
	healthy := &testUpstream{}
	failed := &testUpstream{}
	failed.failed.Store(true)
	// Use a second loopback address to exercise an explicit bind without
	// depending on the build machine's LAN configuration.
	address := netip.MustParseAddr("127.0.0.2")
	p, err := newProxy(address, 0, []upstream.Upstream{failed, healthy}, domains, "")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(ctx) })

	tcp := p.Addr(proxy.ProtoTCP).(*net.TCPAddr)
	udp := p.Addr(proxy.ProtoUDP).(*net.UDPAddr)
	if !tcp.IP.Equal(address.AsSlice()) || !udp.IP.Equal(address.AsSlice()) {
		t.Fatalf("pilot must listen only on %s: got %s and %s", address, tcp.IP, udp.IP)
	}

	query := func(client *dns.Client, address, name string, kind uint16) *dns.Msg {
		t.Helper()
		res, _, queryErr := client.Exchange(new(dns.Msg).SetQuestion(name, kind), address)
		if queryErr != nil {
			t.Fatal(queryErr)
		}

		return res
	}
	client := &dns.Client{Timeout: 2 * time.Second}
	otherIP := net.IPv4(127, 0, 0, 3)
	otherUDP := &dns.Client{Timeout: 2 * time.Second, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: otherIP}}}
	otherTCP := &dns.Client{Net: "tcp", Timeout: 2 * time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: otherIP}}}
	if res := query(otherUDP, udp.String(), "www.youtube.com.", dns.TypeA); res.Rcode != dns.RcodeRefused {
		t.Fatalf("UDP DNS from a client other than the router was allowed: %v", res)
	}
	if res := query(otherTCP, tcp.String(), healthName, dns.TypeTXT); res.Rcode != dns.RcodeRefused {
		t.Fatalf("TCP health check from a client other than the router was allowed: %v", res)
	}
	if res := query(otherTCP, tcp.String(), forwardingName, dns.TypeTXT); res.Rcode != dns.RcodeRefused {
		t.Fatalf("TCP forwarding counters exposed to a client other than the router: %v", res)
	}
	if res := query(otherTCP, tcp.String(), faultsName, dns.TypeTXT); res.Rcode != dns.RcodeRefused || len(res.Answer) != 0 {
		t.Fatalf("fault history escaped the router: %v", res)
	}
	if res := query(client, udp.String(), "example.org.", dns.TypeA); res.Rcode != dns.RcodeRefused {
		t.Fatalf("unrelated DNS query was allowed: %v", res)
	}
	if healthy.exchanges.Load() != 0 || failed.exchanges.Load() != 0 {
		t.Fatal("unrelated request reached an upstream")
	}
	if res := query(client, udp.String(), "www.youtube.com.", dns.TypeA); res.Rcode != dns.RcodeSuccess {
		t.Fatal(res)
	}
	client.Net = "tcp"
	if res := query(client, tcp.String(), "www.instagram.com.", dns.TypeAAAA); res.Rcode != dns.RcodeSuccess {
		t.Fatal(res)
	}
	if res := query(client, tcp.String(), "www.instagram.com.", dns.TypeA); res.Rcode != dns.RcodeSuccess {
		t.Fatal(res)
	}
	res := query(client, tcp.String(), healthName, dns.TypeTXT)
	if len(res.Answer) != 1 || res.Answer[0].(*dns.TXT).Txt[0] != "1 1" {
		t.Fatalf("service counters incorrect: %v", res)
	}
	healthy.failed.Store(true)
	if res := query(client, tcp.String(), "www.youtube.com.", dns.TypeA); res.Rcode != dns.RcodeServerFailure {
		t.Fatalf("VPN outage must fail this pilot request: %v", res)
	}
	res = query(client, tcp.String(), forwardingName, dns.TypeTXT)
	if len(res.Answer) != 1 || res.Answer[0].(*dns.TXT).Txt[0] != "1 1 1" {
		t.Fatalf("forwarding failure was not recorded: %v", res)
	}
	for range 20 {
		query(client, tcp.String(), "www.youtube.com.", dns.TypeA)
	}
	res = query(client, tcp.String(), faultsName, dns.TypeTXT)
	if len(res.Answer) != 19 {
		t.Fatalf("expected 16 faults and three reply outcomes: got %d", len(res.Answer))
	}
	for _, rr := range res.Answer[:16] {
		line := rr.(*dns.TXT).Txt[0]
		if !strings.Contains(line, "name=www.youtube.com type=1") || !strings.Contains(line, "rcode=2") ||
			strings.Count(line, "test resolver=exchange_failed") != 2 {
			t.Fatalf("missing query or upstream outcome: %q", line)
		}
	}
	var emptyReplies int
	for _, rr := range res.Answer[16:] {
		line := rr.(*dns.TXT).Txt[0]
		if !strings.Contains(line, "reason=answered") || !strings.Contains(line, "addresses=") {
			t.Fatalf("missing retained DNS reply: %q", line)
		}
		if strings.HasSuffix(line, "addresses=-") {
			emptyReplies++
			if !strings.Contains(line, "type=28") {
				t.Fatalf("an empty reply must be the AAAA request: %q", line)
			}
		}
	}
	if emptyReplies != 1 {
		t.Fatalf("expected the empty AAAA response to stay visible: %d", emptyReplies)
	}
}

func TestConfiguredScope(t *testing.T) {
	scope, name, err := parseScope("probe=www.example.org\nexample.org\nexample.net\n")
	if err != nil || name != "www.example.org." || !inScope("cdn.example.net.", scope) ||
		inScope("notexample.org.", scope) || inScope("www.youtube.com.", scope) {
		t.Fatalf("unexpected scope: %v %q %v", scope, name, err)
	}
	for _, invalid := range []string{
		"probe=www.example.org\nother.net\n",
		"probe=www.example.org\nexample.org\nexample.org\n",
		"probe=www.example.org\nexample.org\nexample.org;reboot\n",
		"probe=www.example.org\n*\n",
	} {
		if _, _, err := parseScope(invalid); err == nil {
			t.Errorf("admitted invalid scope %q", invalid)
		}
	}
}

func TestConfiguredResolverForwardsOnlySelectedZones(t *testing.T) {
	address := netip.MustParseAddr("127.0.0.2")
	server := &testUpstream{}
	p, err := newProxy(address, 0, []upstream.Upstream{server}, []string{"example.org"}, "www.example.org.")
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err := p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(ctx) })
	endpoint := p.Addr(proxy.ProtoUDP).String()
	client := &dns.Client{Timeout: time.Second}
	query := func(name string, kind uint16) *dns.Msg {
		t.Helper()
		response, _, err := client.Exchange(new(dns.Msg).SetQuestion(name, kind), endpoint)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	if got := query("www.example.org.", dns.TypeA); got.Rcode != dns.RcodeSuccess {
		t.Fatalf("configured zone was refused: %v", got)
	}
	if got := query("www.youtube.com.", dns.TypeA); got.Rcode != dns.RcodeRefused {
		t.Fatalf("default zone was forwarded with the custom scope: %v", got)
	}
	if server.exchanges.Load() != 1 {
		t.Fatalf("unexpected upstream request count: %d", server.exchanges.Load())
	}
	if got := query(healthName, dns.TypeTXT); len(got.Answer) != 1 || got.Answer[0].(*dns.TXT).Txt[0] != "1 0" {
		t.Fatalf("configured probe counter incorrect: %v", got)
	}
}

// When UDP is blocked, the path check and actual scoped resolver must use the
// same bounded retry sequence and the same bound dialer for both protocols.
func TestScopedExchangeMatchesBasicPathWhenUDPIsSilent(t *testing.T) {
	packet, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = packet.Close() })
	listener, err := net.Listen("tcp4", packet.LocalAddr().String())
	if err != nil {
		t.Fatal(err)
	}
	server := &dns.Server{Listener: listener, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, req *dns.Msg) {
		reply := new(dns.Msg).SetReply(req)
		reply.Answer = []dns.RR{ipv4Answer(req)}
		_ = w.WriteMsg(reply)
	})}
	ready := make(chan struct{})
	server.NotifyStartedFunc = func() { close(ready) }
	go func() { _ = server.ActivateAndServe() }()
	<-ready
	t.Cleanup(func() { _ = server.Shutdown() })
	// The UDP socket is deliberately left open without a reply, not refused.
	dialer := &net.Dialer{}
	var networks []string
	u := newTunnelUpstream(packet.LocalAddr().String(), func(ctx context.Context, network, addr string) (net.Conn, error) {
		if addr != packet.LocalAddr().String() {
			t.Fatalf("unexpected upstream %s", addr)
		}
		networks = append(networks, network)
		return dialer.DialContext(ctx, network, addr)
	})
	start := time.Now()
	if rc := checkDNSPath(u); rc != 0 {
		t.Fatalf("basic path rc=%d", rc)
	}
	pathNetworks := append([]string(nil), networks...)
	if time.Since(start) > 3*time.Second {
		t.Fatal("basic check exceeded DNS budget")
	}
	networks = nil
	start = time.Now()
	request := new(dns.Msg).SetQuestion("www.instagram.com.", dns.TypeA)
	reply, err := u.Exchange(request)
	if err != nil || reply == nil || reply.Id != request.Id || !hasPublicIPv4(reply) {
		t.Fatalf("ordinary DNS did not recover over TCP: reply=%v err=%v (path-check %v ordinary %v)", reply, err, pathNetworks, networks)
	}
	if strings.Join(pathNetworks, ",") != "udp4,udp4,tcp4" || strings.Join(networks, ",") != strings.Join(pathNetworks, ",") {
		t.Fatalf("path and real DNS must agree on transport retries: %v vs %v", pathNetworks, networks)
	}
	if time.Since(start) > 3*time.Second {
		t.Fatal("ordinary DNS exceeded DNS budget")
	}
}

func TestScopedExchangeNeverRetriesExplicitOrMalformedResponseOverTCP(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*dns.Msg)
		wantNX bool
	}{
		{"nxdomain", func(r *dns.Msg) { r.Rcode = dns.RcodeNameError }, true},
		{"refused", func(r *dns.Msg) { r.Rcode = dns.RcodeRefused }, false},
		{"wrong-question", func(r *dns.Msg) { r.Question[0].Name = "unrelated.example." }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			address := startUDPResolver(t, func(w dns.ResponseWriter, req *dns.Msg) {
				reply := new(dns.Msg).SetReply(req)
				tc.mutate(reply)
				_ = w.WriteMsg(reply)
			})
			dialer := &net.Dialer{}
			var networks []string
			u := newTunnelUpstream(address, func(ctx context.Context, n, a string) (net.Conn, error) {
				networks = append(networks, n)
				if a != address {
					t.Fatalf("unexpected upstream: %s", a)
				}
				return dialer.DialContext(ctx, n, a)
			})
			reply, err := u.Exchange(new(dns.Msg).SetQuestion("www.instagram.com.", dns.TypeA))
			if tc.wantNX {
				if err != nil || reply == nil || reply.Rcode != dns.RcodeNameError {
					t.Fatalf("NXDOMAIN lost: %v %v", reply, err)
				}
			} else if err == nil {
				t.Fatalf("unexpected acceptance: %v", reply)
			}
			if strings.Join(networks, ",") != "udp4" {
				t.Fatalf("explicit denial/malformed response retried: %v", networks)
			}
		})
	}
}
