package main

import (
	"context"
	"fmt"
	"math/rand"
	"net"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

func auditADSPolicies(t testing.TB) (base, extra, local *dnsfilter.Policy) {
	t.Helper()
	var e error
	path := os.Getenv("VWARD_ADS_BENCH_FIXTURE")
	if path != "" {
		base, _, e = adsLoadPinned(path, adsBase)
		if e != nil {
			t.Fatal(e)
		}
		base.ExcludeZone("honor.com", "hihonor.com")
	} else {
		base, _, e = adsParseDomains(strings.NewReader("tracker.example.invalid\ngoogleads.g.doubleclick.net\nwww.youtube.com\n"), 100, 1)
		if e != nil {
			t.Fatal(e)
		}
	}
	extra, e = dnsfilter.Parse(strings.NewReader("block exact device.example.invalid\nallow exact exception.tracker.example.invalid\nblock exact apm.yun.hihonor.com\n"))
	if e != nil {
		t.Fatal(e)
	}
	local, e = dnsfilter.Parse(strings.NewReader("allow exact customallow.example.invalid\nblock exact customdeny.example.invalid\nallow exact explicitallow.tracker.example.invalid"))
	if e != nil {
		t.Fatal(e)
	}
	return
}

func auditReply(t testing.TB, host string, typ uint16, rcode int, records ...string) *dns.Msg {
	t.Helper()
	q := new(dns.Msg).SetQuestion(host, typ)
	r := new(dns.Msg).SetRcode(q, rcode)
	for _, row := range records {
		rr, e := dns.NewRR(row)
		if e != nil {
			t.Fatal(e)
		}
		r.Answer = append(r.Answer, rr)
	}
	return r
}

func TestADSPostAnswerFastPathParity(t *testing.T) {
	base, extra, local := auditADSPolicies(t)
	tracker := "googleads.g.doubleclick.net."
	hosts := []string{"ordinary.example.invalid.", "www.youtube.com.", "apm.yun.hihonor.com.", "customallow.example.invalid.", "customdeny.example.invalid.", "exception.tracker.example.invalid.", "explicitallow.tracker.example.invalid."}
	targets := []string{tracker, "customdeny.example.invalid.", "device.example.invalid.", "ordinary.example.invalid.", "exception.tracker.example.invalid.", "."}
	rnd := rand.New(rand.NewSource(416))
	checked := 0
	for i := 0; i < 50000; i++ {
		h := hosts[rnd.Intn(len(hosts))]
		target := targets[rnd.Intn(len(targets))]
		if adsBlockedWithCustom(base, extra, local, h, nil) {
			continue
		}
		typ := []uint16{dns.TypeA, dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB, dns.TypeTXT}[rnd.Intn(5)]
		var records []string
		switch rnd.Intn(8) {
		case 0:
			records = []string{h + " 60 IN A 192.0.2.1", h + " 60 IN AAAA 2001:db8::1"}
		case 1:
			records = []string{h + " 60 IN CNAME " + target}
		case 2:
			records = []string{h + " 60 IN CNAME intermediate.example.invalid.", "intermediate.example.invalid. 60 IN CNAME " + target}
		case 3:
			records = []string{h + " 60 IN HTTPS 0 " + target}
		case 4:
			records = []string{h + " 60 IN SVCB 0 " + target}
		case 5:
			records = []string{h + " 60 IN HTTPS 1 " + target}
		case 6:
			records = []string{"different.example.invalid. 60 IN CNAME " + target}
		}
		r := auditReply(t, h, typ, []int{dns.RcodeSuccess, dns.RcodeSuccess, dns.RcodeNameError, dns.RcodeServerFailure}[rnd.Intn(4)], records...)
		want := adsBlockedWithCustom(base, extra, local, h, r)
		if got := adsAnswerNeedsPolicy(r) && adsBlockedWithCustom(base, extra, local, h, r); got != want {
			t.Fatalf("post-answer mismatch %v got=%v want=%v", r, got, want)
		}
		checked++
	}
	t.Logf("old/new post-answer decision parity on %d allowed-query responses", checked)
}

var adsPostAnswerSink bool

func BenchmarkADSFinalPostAnswer(b *testing.B) {
	base, extra, local := auditADSPolicies(b)
	h := "ordinary.example.invalid."
	cases := []struct {
		name  string
		reply *dns.Msg
	}{
		{"A", auditReply(b, h, dns.TypeA, dns.RcodeSuccess, h+" 60 IN A 192.0.2.1")},
		{"HTTPS-service", auditReply(b, h, dns.TypeHTTPS, dns.RcodeSuccess, h+" 60 IN HTTPS 1 . alpn=h2")},
		{"CNAME-allowed", auditReply(b, h, dns.TypeA, dns.RcodeSuccess, h+" 60 IN CNAME ordinary2.example.invalid.")},
		{"CNAME-block", auditReply(b, h, dns.TypeA, dns.RcodeSuccess, h+" 60 IN CNAME googleads.g.doubleclick.net.")},
		{"NXDOMAIN", auditReply(b, h, dns.TypeA, dns.RcodeNameError)},
	}
	for _, tc := range cases {
		for _, fast := range []bool{false, true} {
			b.Run(fmt.Sprintf("%s/fast=%v", tc.name, fast), func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					result := adsBlockedWithCustom(base, extra, local, h, nil)
					if !result {
						result = (!fast || adsAnswerNeedsPolicy(tc.reply)) && adsBlockedWithCustom(base, extra, local, h, tc.reply)
					}
					adsPostAnswerSink = result
				}
			})
		}
	}
}

type auditAliasUpstream struct{ calls atomic.Uint64 }

func (*auditAliasUpstream) Address() string { return "local-alias-fixture" }
func (*auditAliasUpstream) Close() error    { return nil }
func (a *auditAliasUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	a.calls.Add(1)
	r := new(dns.Msg).SetReply(q)
	h := q.Question[0].Name
	var record string
	switch h {
	case "cname.example.invalid.":
		record = h + " 60 IN CNAME googleads.g.doubleclick.net."
	case "svc.example.invalid.":
		record = h + " 60 IN SVCB 0 googleads.g.doubleclick.net."
	case "https.example.invalid.":
		record = h + " 60 IN HTTPS 0 customdeny.example.invalid."
	case "service.example.invalid.":
		record = h + " 60 IN HTTPS 1 customdeny.example.invalid."
	case "customallow.example.invalid.":
		record = h + " 60 IN CNAME googleads.g.doubleclick.net."
	default:
		record = h + " 60 IN A 192.0.2.1"
	}
	rr, e := dns.NewRR(record)
	if e != nil {
		return nil, e
	}
	r.Answer = []dns.RR{rr}
	// The upstream intentionally does not cache A/AAAA CNAME-only replies;
	// include the terminal address to exercise cached alias filtering.
	if cn, ok := rr.(*dns.CNAME); ok {
		terminal, err := dns.NewRR(cn.Target + " 60 IN A 192.0.2.2")
		if err != nil {
			return nil, err
		}
		r.Answer = append(r.Answer, terminal)
	}
	return r, nil
}
func TestADSPostAnswerLiveCacheParity(t *testing.T) {
	base, extra, local := auditADSPolicies(t)
	fixture := &auditAliasUpstream{}
	cnt := &adsCounters{}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	port := l.Addr().(*net.TCPAddr).Port
	addr := l.Addr().String()
	l.Close()
	p, e := newADSProxy(adsLoopback, port, "test", base, extra, cnt, []upstream.Upstream{fixture}, local)
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(context.Background()); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(context.Background())
	cases := []struct {
		h    string
		typ  uint16
		want int
	}{
		{"ordinary.example.invalid.", dns.TypeA, dns.RcodeSuccess},
		{"cname.example.invalid.", dns.TypeA, dns.RcodeNameError},
		{"svc.example.invalid.", dns.TypeSVCB, dns.RcodeNameError},
		{"https.example.invalid.", dns.TypeHTTPS, dns.RcodeNameError},
		{"service.example.invalid.", dns.TypeHTTPS, dns.RcodeSuccess},
		{"customallow.example.invalid.", dns.TypeA, dns.RcodeSuccess},
		{"googleads.g.doubleclick.net.", dns.TypeA, dns.RcodeNameError},
	}
	started := time.Now()
	const iterations = 100
	var expectedBlocked uint64
	for i := 0; i < iterations; i++ {
		for _, tc := range cases {
			for _, nt := range []string{"tcp", "udp"} {
				q := new(dns.Msg).SetQuestion(tc.h, tc.typ)
				r, _, e := (&dns.Client{Net: nt, Timeout: 2 * time.Second}).Exchange(q, addr)
				if e != nil || r == nil || r.Rcode != tc.want {
					t.Fatalf("%s %s: %v %v want=%v", tc.h, nt, r, e, tc.want)
				}
				if tc.want == dns.RcodeNameError {
					expectedBlocked++
				}
			}
		}
	}
	if cnt.queries.Load() != uint64(iterations*len(cases)*2) || cnt.blocked.Load() != expectedBlocked {
		t.Fatalf("bad counters %d/%d expected %d", cnt.queries.Load(), cnt.blocked.Load(), expectedBlocked)
	}
	if fixture.calls.Load() != uint64(len(cases)-1) {
		t.Fatalf("unexpected upstream calls %d", fixture.calls.Load())
	}
	t.Logf("%d live warm-cache UDP/TCP requests %d blocked, upstream calls=%d, wall=%s", cnt.queries.Load(), cnt.blocked.Load(), fixture.calls.Load(), time.Since(started))
}
