package filtercmd

import (
	"context"
	"strings"
	"sync/atomic"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"testing"

	"github.com/miekg/dns"
)

func TestStrictRulesAndExceptions(t *testing.T) {
	f, err := parseRules(strings.NewReader("block suffix ads.example\nallow exact login.ads.example\nblock exact banner.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host    string
		blocked bool
	}{
		{"ADS.Example.", true}, {"sub.ads.example.", true}, {"notads.example.", false},
		{"login.ads.example.", false}, {"x.login.ads.example.", true}, {"banner.example.", true}, {"x.banner.example.", false},
	} {
		if got := f.BlocksQuery(tc.host); got != tc.blocked {
			t.Errorf("%s: blocked=%v", tc.host, got)
		}
	}
	for _, bad := range []string{"block suffix example\n", "block regex example.test\n", "block exact 127.0.0.1\n", "block exact x..example\n", "block exact a.test\nallow exact a.test\n"} {
		if _, err := parseRules(strings.NewReader(bad)); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestDNSCNAME(t *testing.T) {
	f, err := parseRules(strings.NewReader("block suffix ads.example\nallow exact safe.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	q := new(dns.Msg).SetQuestion("www.example.", dns.TypeA)
	reply := new(dns.Msg).SetReply(q)
	rr := func(s string) dns.RR {
		r, e := dns.NewRR(s)
		if e != nil {
			t.Fatal(e)
		}
		return r
	}
	reply.Answer = []dns.RR{rr("unrelated.example. 60 IN CNAME track.ads.example."), rr("www.example. 60 IN CNAME hop.example.")}
	if f.BlocksAnswer(q.Question[0].Name, reply) {
		t.Fatal("unrelated answer blocked query")
	}
	reply.Answer = append(reply.Answer, rr("hop.example. 60 IN CNAME track.ads.example."))
	if !f.BlocksAnswer(q.Question[0].Name, reply) {
		t.Fatal("reachable blocked alias passed")
	}
	reply.Answer = []dns.RR{rr("safe.example. 60 IN CNAME track.ads.example.")}
	if f.BlocksAnswer("safe.example.", reply) {
		t.Fatal("explicit allow did not override CNAME filtering")
	}
}

type fakeUpstream struct{ calls atomic.Int32 }

func (*fakeUpstream) Address() string { return "test-resolver" }
func (*fakeUpstream) Close() error    { return nil }
func (u *fakeUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	u.calls.Add(1)
	return new(dns.Msg).SetReply(q), nil
}

func TestFilterListener(t *testing.T) {
	f, err := parseRules(strings.NewReader("block suffix ads.example\nallow exact keep.ads.example\n"))
	if err != nil {
		t.Fatal(err)
	}
	u := &fakeUpstream{}
	p, err := newFilterProxy(0, f, []upstream.Upstream{u})
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = p.Shutdown(ctx) })
	for _, tc := range []struct {
		transport string
		proto     proxy.Proto
	}{
		{"udp", proxy.ProtoUDP}, {"tcp", proxy.ProtoTCP},
	} {
		c := &dns.Client{Net: tc.transport, Timeout: 2 * time.Second}
		for _, q := range []struct {
			name  string
			rcode int
		}{
			{"track.ads.example.", dns.RcodeNameError}, {"keep.ads.example.", dns.RcodeSuccess}, {"plain.example.", dns.RcodeSuccess},
		} {
			res, _, e := c.Exchange(new(dns.Msg).SetQuestion(q.name, dns.TypeA), p.Addr(tc.proto).String())
			if e != nil || res == nil || res.Rcode != q.rcode {
				t.Fatalf("%s %s: %v %v", tc.transport, q.name, res, e)
			}
		}
	}
	if got := u.calls.Load(); got != 4 {
		t.Fatalf("expected 4 unfiltered upstream requests, got %d", got)
	}
}
