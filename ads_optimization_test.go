package main

import (
	"strings"
	"testing"

	"github.com/miekg/dns"
	"vward/internal/dnsfilter"
)

func TestADSOptimizedCustomPrecedence(t *testing.T) {
	// The exact same policy pipeline used by each live ADS listener. The
	// base contains only trusted suffix blocks; device and custom overrides
	// remain distinct maps with their original precedence.
	base, n, e := adsParseDomains(strings.NewReader("ads.example.test\ntracker.example.test\n"), 10, 1)
	if e != nil || n != 2 {
		t.Fatal(n, e)
	}
	extra, e := dnsfilter.Parse(strings.NewReader("allow exact vendor.ads.example.test\nblock exact device.example.test"))
	if e != nil {
		t.Fatal(e)
	}
	local, e := dnsfilter.Parse(strings.NewReader("allow exact ads.example.test\nallow exact allowed-alias.example.test\nblock exact denied.example.test\nblock exact www.youtube.com"))
	if e != nil {
		t.Fatal(e)
	}
	for _, tc := range []struct {
		name    string
		typ     uint16
		records []string
		want    bool
	}{
		{"ads.example.test.", dns.TypeA, nil, false}, // exact local allow over suffix block
		{"sub.ads.example.test.", dns.TypeA, nil, true},
		{"vendor.ads.example.test.", dns.TypeA, nil, false}, // device exception
		{"device.example.test.", dns.TypeA, nil, true},
		{"denied.example.test.", dns.TypeA, nil, true},
		{"www.youtube.com.", dns.TypeA, nil, true}, // explicit custom override
		{"allowed-alias.example.test.", dns.TypeA, []string{"allowed-alias.example.test. 60 IN CNAME tracker.example.test."}, false},
		{"foo.example.test.", dns.TypeA, []string{"foo.example.test. 60 IN CNAME denied.example.test."}, true},
		{"foo.example.test.", dns.TypeA, []string{"foo.example.test. 60 IN CNAME alias.example.test.", "alias.example.test. 60 IN CNAME tracker.example.test."}, true},
		{"foo.example.test.", dns.TypeHTTPS, []string{"foo.example.test. 60 IN HTTPS 0 denied.example.test."}, true},
		{"foo.example.test.", dns.TypeSVCB, []string{"foo.example.test. 60 IN SVCB 0 tracker.example.test."}, true},
		{"foo.example.test.", dns.TypeHTTPS, []string{"foo.example.test. 60 IN HTTPS 1 denied.example.test."}, false},
		{"foo.example.test.", dns.TypeA, []string{"other.example.test. 60 IN CNAME denied.example.test."}, false},
		{"x.youtube.com.", dns.TypeA, []string{"x.youtube.com. 60 IN CNAME denied.example.test."}, false}, // protected query with local alias deny
		{"foo.example.test.", dns.TypeA, []string{"foo.example.test. 60 IN CNAME foo.example.test."}, false},
	} {
		var msg *dns.Msg
		if len(tc.records) > 0 {
			msg = new(dns.Msg).SetReply(new(dns.Msg).SetQuestion(tc.name, tc.typ))
			for _, text := range tc.records {
				rr, e := dns.NewRR(text)
				if e != nil {
					t.Fatal(e)
				}
				msg.Answer = append(msg.Answer, rr)
			}
		}
		if got := adsBlockedWithCustom(base, extra, local, tc.name, msg); got != tc.want {
			t.Fatalf("%s %v blocked=%t want=%t", tc.name, tc.records, got, tc.want)
		}
	}
}
