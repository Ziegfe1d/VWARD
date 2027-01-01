package main

import (
	"strings"
	"testing"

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
