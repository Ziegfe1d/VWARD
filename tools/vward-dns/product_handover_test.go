package main

import (
	"context"
	"net"
	"net/netip"
	"syscall"
	"testing"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

func TestScopedListenerMustNotReuseForeignSocket(t *testing.T) {
	ctx := context.Background()
	p, err := newProxyWithPolicySource(netip.MustParseAddr("127.0.0.1"), 0,
		[]upstream.Upstream{&splitFixture{}}, []string{"example"}, "fixture.example.",
		func() *dnsfilter.Policy { return nil }, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(ctx)
	// The attempted competing listener has the same SO_REUSEPORT flags used
	// by the old dnsproxy dependency. It must not be able to share the port.
	lc := net.ListenConfig{Control: func(_, _ string, raw syscall.RawConn) error {
		var sockErr error
		err := raw.Control(func(fd uintptr) {
			if e := unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); e != nil {
				sockErr = e
				return
			}
			sockErr = unix.SetsockoptInt(int(fd), unix.SOL_SOCKET, unix.SO_REUSEPORT, 1)
		})
		if err != nil {
			return err
		}
		return sockErr
	}}
	if second, e := lc.ListenPacket(ctx, "udp4", p.Addr(proxy.ProtoUDP).String()); e == nil {
		second.Close()
		t.Fatal("foreign UDP listener joined scoped socket")
	}
	if second, e := lc.Listen(ctx, "tcp4", p.Addr(proxy.ProtoTCP).String()); e == nil {
		second.Close()
		t.Fatal("foreign TCP listener joined scoped socket")
	}
}

func TestHandoverSuspendedPolicyIsNotFailedUpstream(t *testing.T) {
	plan := filtercmd.NewSuspendedServicePlan()
	defer plan.Close()
	key, err := newReceiptToken()
	if err != nil {
		t.Fatal(err)
	}
	nonce, err := splitNonce()
	if err != nil {
		t.Fatal(err)
	}
	q := new(dns.Msg).SetQuestion(splitQName(key, nonce, 0), dns.TypeTXT)
	u := new(splitFixture)
	m := answerSplit(q.Question[0], q, routerLoopback, key, "fixture.example.", []string{"example"}, nil, plan, []upstream.Upstream{u}, new(splitHealthGate))
	got, err := verifySplitAnswer(key, nonce, 0, q, m)
	if err != nil || got != "policy_wait;fresh_upstream=no" || u.n.Load() != 0 {
		t.Fatalf("held policy falsely forwarded: %q, %v, %d", got, err, u.n.Load())
	}
}

func TestHandoverPolicyCheckRejectsNonPolicyResponses(t *testing.T) {
	for _, rc := range []int{dns.RcodeNameError, dns.RcodeServerFailure, dns.RcodeSuccess} {
		l, e := net.ListenPacket("udp4", "127.0.0.1:0")
		if e != nil {
			t.Fatal(e)
		}
		srv := &dns.Server{PacketConn: l, Handler: dns.HandlerFunc(func(w dns.ResponseWriter, m *dns.Msg) {
			r := new(dns.Msg).SetRcode(m, rc)
			_ = w.WriteMsg(r)
		})}
		go srv.ActivateAndServe()
		got := probePolicyBlocked(l.LocalAddr().String(), "fixture.example.")
		_ = srv.Shutdown()
		if (got == nil) != (rc == dns.RcodeNameError) {
			t.Fatalf("rcode %d: unexpected policy result %v", rc, got)
		}
	}
}
