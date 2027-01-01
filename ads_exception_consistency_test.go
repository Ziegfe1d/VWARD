package main

import (
	"context"
	"net"
	"strings"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"

	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

// An exception applies consistently to a name when queried directly or
// encountered as a reachable alias. Exceptions remain scoped per name.
func TestADSExceptionConsistency(t *testing.T) {
	base, _, err := adsParseDomains(strings.NewReader("list.invalid\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := dnsfilter.Parse(strings.NewReader("allow exact device.list.invalid\nallow exact profile-query.invalid\nblock exact device-only.invalid\nblock exact allowed-device.invalid\nallow exact priority.invalid\n"))
	if err != nil {
		t.Fatal(err)
	}
	custom, err := dnsfilter.Parse(strings.NewReader("allow exact local.list.invalid\nallow exact allowed-device.invalid\nblock exact priority.invalid\nblock exact local-deny.invalid\nallow exact local-query.invalid\n"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, query string
		typ uint16
		rr []string
		profile, block bool
	}{
		{"direct-profile-exception", "device.list.invalid.", dns.TypeA, nil, true, false},
		{"direct-custom-exception", "local.list.invalid.", dns.TypeA, nil, false, false},
		{"direct-profile-scope", "device.list.invalid.", dns.TypeA, nil, false, true},
		{"alias-profile-exception", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME device.list.invalid."}, true, false},
		{"alias-custom-exception", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME local.list.invalid."}, false, false},
		{"alias-profile-scope", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME device.list.invalid."}, false, true},
		{"alias-custom-over-profile", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME allowed-device.invalid."}, true, false},
		{"alias-custom-deny-over-profile", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME priority.invalid."}, true, true},
		{"alias-profile-block", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME device-only.invalid."}, true, true},
		{"multi-hop-exception", "query.invalid.", dns.TypeA, []string{"mid.invalid. 60 IN CNAME local.list.invalid.", "query.invalid. 60 IN CNAME mid.invalid."}, true, false},
		{"multi-hop-independent-block", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME local.list.invalid.", "local.list.invalid. 60 IN CNAME other.list.invalid."}, true, true},
		{"unrelated-record", "query.invalid.", dns.TypeA, []string{"other.invalid. 60 IN CNAME other.list.invalid."}, true, false},
		{"cycle", "query.invalid.", dns.TypeA, []string{"query.invalid. 60 IN CNAME mid.invalid.", "mid.invalid. 60 IN CNAME query.invalid."}, true, false},
		{"https-exception", "query.invalid.", dns.TypeHTTPS, []string{"query.invalid. 60 IN HTTPS 0 local.list.invalid."}, true, false},
		{"svcb-exception", "query.invalid.", dns.TypeSVCB, []string{"query.invalid. 60 IN SVCB 0 device.list.invalid."}, true, false},
		{"https-service-mode", "query.invalid.", dns.TypeHTTPS, []string{"query.invalid. 60 IN HTTPS 1 other.list.invalid."}, true, false},
		{"original-custom-exception", "local-query.invalid.", dns.TypeA, []string{"local-query.invalid. 60 IN CNAME other.list.invalid."}, true, false},
		{"original-profile-exception", "profile-query.invalid.", dns.TypeA, []string{"profile-query.invalid. 60 IN CNAME other.list.invalid."}, true, false},
		{"original-profile-local-priority", "profile-query.invalid.", dns.TypeA, []string{"profile-query.invalid. 60 IN CNAME local-deny.invalid."}, true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var p *dnsfilter.Policy
			if tc.profile {
				p = profile
			}
			var r *dns.Msg
			if len(tc.rr) != 0 {
				r = auditReply(t, tc.query, tc.typ, dns.RcodeSuccess, tc.rr...)
			}
			if got := adsBlockedWithCustom(base, p, custom, tc.query, nil) || (adsAnswerNeedsPolicy(r) && adsBlockedWithCustom(base, p, custom, tc.query, r)); got != tc.block {
				t.Fatalf("blocked=%t, want %t", got, tc.block)
			}
		})
	}
}

type exceptionFixtureUpstream struct{}

func (*exceptionFixtureUpstream) Address() string { return "synthetic-exception-fixture" }
func (*exceptionFixtureUpstream) Close() error { return nil }
func (*exceptionFixtureUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	r := new(dns.Msg).SetReply(q)
	owner := q.Question[0].Name
	target := owner
	switch owner {
	case "local-alias.invalid.":
		target = "local.list.invalid."
	case "profile-alias.invalid.":
		target = "device.list.invalid."
	case "blocked-alias.invalid.":
		target = "other.list.invalid."
	}
	if target != owner {
		r.Answer = append(r.Answer, &dns.CNAME{Hdr: dns.RR_Header{Name: owner, Rrtype: dns.TypeCNAME, Class: dns.ClassINET, Ttl: 60}, Target: target})
	}
	r.Answer = append(r.Answer, &dns.A{Hdr: dns.RR_Header{Name: target, Rrtype: dns.TypeA, Class: dns.ClassINET, Ttl: 60}, A: net.IPv4(192, 0, 2, 1)})
	return r, nil
}

func TestADSExceptionConsistencyLive(t *testing.T) {
	base, _, err := adsParseDomains(strings.NewReader("list.invalid\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	profile, err := dnsfilter.Parse(strings.NewReader("allow exact device.list.invalid\n"))
	if err != nil {
		t.Fatal(err)
	}
	custom, err := dnsfilter.Parse(strings.NewReader("allow exact local.list.invalid\n"))
	if err != nil {
		t.Fatal(err)
	}
	l, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	port := l.Addr().(*net.TCPAddr).Port
	addr := l.Addr().String()
	l.Close()
	p, err := newADSProxy(adsLoopback, port, "test", base, profile, &adsCounters{}, []upstream.Upstream{&exceptionFixtureUpstream{}}, custom)
	if err != nil {
		t.Fatal(err)
	}
	if err = p.Start(context.Background()); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(context.Background())
	cases := []struct {
		name string
		want int
	}{
		{"local.list.invalid.", dns.RcodeSuccess},
		{"local-alias.invalid.", dns.RcodeSuccess},
		{"device.list.invalid.", dns.RcodeSuccess},
		{"profile-alias.invalid.", dns.RcodeSuccess},
		{"other.list.invalid.", dns.RcodeNameError},
		{"blocked-alias.invalid.", dns.RcodeNameError},
	}
	for i := 0; i < 2; i++ {
		for _, tc := range cases {
			for _, transport := range []string{"udp", "tcp"} {
				q := new(dns.Msg).SetQuestion(tc.name, dns.TypeA)
				res, _, err := (&dns.Client{Net: transport, Timeout: 2*time.Second}).Exchange(q, addr)
				if err != nil || res == nil || res.Rcode != tc.want {
					t.Errorf("%s %s: response=%v err=%v want RCODE=%d", tc.name, transport, res, err, tc.want)
				}
			}
		}
	}
}
