package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestProductMetricsOverWire(t *testing.T) {
	rules, _ := dnsfilter.Parse(strings.NewReader("block suffix ads.example.test\nallow exact safe.ads.example.test\n"))
	p, err := newProxyWithFilter(netip.MustParseAddr("127.0.0.2"), 0, []upstream.Upstream{&productAdUpstream{}}, []string{"example.test"}, "", rules)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if err = p.Start(ctx); err != nil {
		t.Fatal(err)
	}
	defer p.Shutdown(ctx)
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			c := &dns.Client{Net: string(proto), Timeout: time.Second}
			ep := p.Addr(proto).String()
			for _, q := range []string{"ads.example.test.", "alias.example.test.", "safe.ads.example.test.", "plain.example.test.", "outside.test."} {
				if _, _, err = c.Exchange(new(dns.Msg).SetQuestion(q, qt), ep); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
	q := new(dns.Msg).SetQuestion("filter-stats.vward-dns.invalid.", dns.TypeTXT)
	for i := 0; i < 2; i++ {
		res, _, e := (&dns.Client{Timeout: time.Second}).Exchange(q, p.Addr(proxy.ProtoUDP).String())
		if e != nil || len(res.Answer) != 1 {
			t.Fatalf("missing filter stats: %v %v", res, e)
		}
		s := res.Answer[0].(*dns.TXT).Txt[0]
		if s != "v1 enabled=1 total=16 blocked=8 unknown_total=16 unknown_blocked=8 client_identity=unverified" {
			t.Fatal(s)
		}
	}
}
func TestFilterProfileReviewCommand(t *testing.T) {
	s := "ads.example\n"
	var out strings.Builder
	e := reviewFilterProfile([]string{"-source", "peter-lowe", "-sha256", fmt.Sprintf("%x", sha256.Sum256([]byte(s)))}, strings.NewReader(s), &out)
	if e != nil || !strings.Contains(out.String(), "rules=1") || !strings.Contains(out.String(), "activation=none") {
		t.Fatal(e, out.String())
	}
}
