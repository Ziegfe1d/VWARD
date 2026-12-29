package main

import (
	"context"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

type adsFakeUpstream struct{}

func (adsFakeUpstream) Address() string { return "fake" }
func (adsFakeUpstream) Close() error    { return nil }
func (adsFakeUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	r := new(dns.Msg).SetReply(q)
	if q.Question[0].Qtype == dns.TypeA {
		rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN A 192.0.2.1")
		r.Answer = []dns.RR{rr}
	}
	return r, nil
}
func TestADSProxyLocal(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Skipf("socket unavailable: %v", e)
	}
	addr := l.Addr().String()
	port := l.Addr().(*net.TCPAddr).Port
	_ = l.Close()
	base, _, e := adsParseDomains(strings.NewReader("ads.example.net\n"), 5, 1)
	if e != nil {
		t.Fatal(e)
	}
	p, e := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, "light/BASE", base, nil, &adsCounters{}, []upstream.Upstream{adsFakeUpstream{}})
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(context.Background())
	for _, nt := range []string{"udp", "tcp"} {
		for _, name := range []string{"ads.example.net.", "normal.example.net."} {
			q := new(dns.Msg).SetQuestion(name, dns.TypeA)
			r, _, e := (&dns.Client{Net: nt, Timeout: 2 * time.Second}).Exchange(q, addr)
			if e != nil {
				t.Fatal(e)
			}
			if name == "ads.example.net." && r.Rcode != dns.RcodeNameError {
				t.Fatal("not blocked")
			}
			if name == "normal.example.net." && (r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1) {
				t.Fatal("normal query broken")
			}
		}
	}
	if s, e := adsCheck(port); e != nil || !strings.Contains(s, "blocked=") {
		t.Fatal(s, e)
	}
}

func TestADSRouterOnly(t *testing.T) {
	lan := netip.MustParseAddr("192.168.1.1")
	for _, a := range []string{"127.0.0.1", "192.168.1.1"} {
		if !adsAllowedPeer(netip.MustParseAddr(a), lan) {
			t.Fatal(a)
		}
	}
	for _, a := range []string{"192.168.1.45", "100.86.111.87", "1.1.1.1"} {
		if adsAllowedPeer(netip.MustParseAddr(a), lan) {
			t.Fatal("unexpected client", a)
		}
	}
}
func TestADSRequestedVendorLocalDNS(t *testing.T) {
	base, _, e := adsParseDomains(strings.NewReader("cdpbeacon.lgtvcommon.com\nacr0.samsungcloudsolution.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	for _, kind := range []string{"base", "samsung", "lg", "tcl"} {
		t.Run(kind, func(t *testing.T) {
			l, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Skipf("socket unavailable: %v", e)
			}
			port := l.Addr().(*net.TCPAddr).Port
			addr := l.Addr().String()
			l.Close()
			pr, _ := adsProfileByKind(kind)
			extra, e := adsExtra(pr, base)
			if e != nil {
				t.Fatal(e)
			}
			p, e := newADSProxy(netip.MustParseAddr("127.0.0.1"), port, adsHealthTier(pr), base, extra, &adsCounters{}, []upstream.Upstream{adsFakeUpstream{}})
			if e != nil {
				t.Fatal(e)
			}
			if e = p.Start(ctx); e != nil {
				t.Fatal(e)
			}
			defer p.Shutdown(context.Background())
			for _, nt := range []string{"udp", "tcp"} {
				for _, q := range []struct {
					name    string
					blocked bool
				}{
					{"aic.cdpbeacon.lgtvcommon.com.", kind != "lg"},
					{"acr0.samsungcloudsolution.com.", kind != "samsung"},
					{"x.cdpbeacon.lgtvcommon.com.", true},
					{"lgsmartad.com.", kind == "lg"},
					{"samsungads.com.", kind == "samsung"},
					{"events.cid.samba.tv.", kind == "tcl"},
					{"normal.example.net.", false},
				} {
					m := new(dns.Msg).SetQuestion(q.name, dns.TypeA)
					r, _, e := (&dns.Client{Net: nt, Timeout: 2 * time.Second}).Exchange(m, addr)
					if e != nil || r == nil || q.blocked && r.Rcode != dns.RcodeNameError || !q.blocked && (r.Rcode != dns.RcodeSuccess || len(r.Answer) != 1) {
						t.Fatalf("%s %s blocked=%v response=%v err=%v", nt, q.name, q.blocked, r, e)
					}
				}
			}
			if h, e := adsCheckAt("127.0.0.1", port); e != nil || !strings.HasPrefix(h, adsHealthTier(pr)+" ") {
				t.Fatal(h, e)
			}
		})
	}
}
func TestADSRequestedVendorPortConflict(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Skipf("socket unavailable: %v", e)
	}
	defer l.Close()
	pr := adsProfile{port: l.Addr().(*net.TCPAddr).Port}
	if e = adsCheckPort(netip.MustParseAddr("127.0.0.2"), pr); e == nil {
		t.Fatal("busy port not detected")
	}
}
