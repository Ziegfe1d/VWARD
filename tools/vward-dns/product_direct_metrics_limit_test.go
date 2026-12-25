package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
)

func TestExistingDirectMetrics64DeviceTCPFallback(t *testing.T) {
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	token, e := newReceiptToken()
	if e != nil {
		t.Fatal(e)
	}
	gate := func(a netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) {
		if !a.Is4() || !tr.tcp {
			return false, 0
		}
		v := a.As4()
		if v[0] != 127 || v[1] != 0 || v[2] != 1 || v[3] < 1 || v[3] > 64 {
			return false, 0
		}
		return true, filtermeter.ID(v[3])
	}
	reservation, e := net.Listen("tcp4", "127.0.0.2:0")
	if e != nil {
		t.Fatal(e)
	}
	port := reservation.Addr().(*net.TCPAddr).Port
	if e = reservation.Close(); e != nil {
		t.Fatal(e)
	}
	p, e := newProxyWithDirectPolicySource(netip.MustParseAddr("127.0.0.2"), port, []upstream.Upstream{&productAdUpstream{}}, []string{"example.test"}, "", func() *dnsfilter.Policy { return rules }, nil, token, gate)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	for i := 1; i <= 64; i++ {
		c := &dns.Client{Net: "tcp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(fmt.Sprintf("127.0.1.%d", i))}}}
		r, _, err := c.Exchange(new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeA), p.Addr(proxy.ProtoTCP).String())
		if err != nil || r == nil || r.Rcode != dns.RcodeNameError {
			t.Fatal(i, r, err)
		}
	}
	q := new(dns.Msg).SetQuestion(token+"."+filterStatsName, dns.TypeTXT)
	r, _, err := (&dns.Client{Net: "udp", Timeout: time.Second}).Exchange(q, p.Addr(proxy.ProtoUDP).String())
	if err != nil || r == nil || !r.Truncated {
		t.Fatalf("direct UDP report must be valid TC: %v %v", r, err)
	}
	dir := metricsTestDir(t)
	closeReport, err := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if err != nil {
		t.Fatal(err)
	}
	defer closeReport()
	report, err := readReport(dir)
	if err != nil || report.Total != 64 || report.Blocked != 64 || len(report.Devices) != 64 {
		t.Fatal(report, err)
	}
}
