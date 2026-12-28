package main

import (
	"github.com/miekg/dns"
	"strings"
	"testing"
	"vward/internal/dnsfilter"
)

func TestADSBlockingIsolation(t *testing.T) {
	a, _, e := adsParseDomains(strings.NewReader("ads.example.net\nyoutube.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := adsParseDomains(strings.NewReader("tv.example.net\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	if adsBlocked(a, nil, "tv.example.net", nil) || !adsBlocked(a, b, "tv.example.net", nil) || !adsBlocked(a, nil, "ads.example.net", nil) || adsBlocked(a, b, "www.youtube.com", nil) {
		t.Fatal("policy leak or wrong allow")
	}
	q := new(dns.Msg).SetQuestion("alias.example.net.", dns.TypeA)
	ans := new(dns.Msg).SetReply(q)
	rr, _ := dns.NewRR("alias.example.net. 60 IN CNAME ads.example.net.")
	ans.Answer = []dns.RR{rr}
	if !adsBlocked(a, nil, "alias.example.net", ans) {
		t.Fatal("CNAME not blocked")
	}
}

func TestHonorProfileOnly(t *testing.T) {
	b, _, e := adsParseDomains(strings.NewReader("apm.yun.hihonor.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	h, e := dnsfilter.Parse(strings.NewReader(adsHonorRules))
	if e != nil {
		t.Fatal(e)
	}
	if adsBlocked(b, nil, "apm.yun.hihonor.com", nil) || !adsBlocked(b, h, "apm.yun.hihonor.com", nil) || adsBlocked(b, h, "account.hihonor.com", nil) {
		t.Fatal("HONOR isolation or essential service regression")
	}
}
