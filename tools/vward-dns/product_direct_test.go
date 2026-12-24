package main

import (
	"context"
	"encoding/json"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDirectPeerMetricsThroughResolver(t *testing.T) {
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	token, _ := newReceiptToken()
	// Test adapter supplies independently proven identities; actual transport peer
	// is selected by dnsproxy, not by an EDNS claim or a request parameter.
	gate := func(a netip.Addr, transport directTransportEvidence) (bool, filtermeter.ID) {
		switch a.String() {
		case "127.0.0.3":
			if transport.tcp {
				return true, 11
			}
			return true, 0
		case "127.0.0.4":
			if transport.tcp {
				return true, 22
			}
			return true, 0
		}
		return false, 0
	}
	p, e := newProxyWithDirectPolicySource(netip.MustParseAddr("127.0.0.2"), 0, []upstream.Upstream{&productAdUpstream{}}, []string{"example.test"}, "", func() *dnsfilter.Policy { return rules }, nil, token, gate)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ep := p.Addr(proxy.ProtoTCP).String()
	for _, a := range []string{"127.0.0.3", "127.0.0.4", "127.0.0.1"} {
		c := &dns.Client{Net: "tcp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.ParseIP(a)}}}
		for _, q := range []string{"ads.example.test.", "plain.example.test."} {
			r, _, e := c.Exchange(new(dns.Msg).SetQuestion(q, dns.TypeA), ep)
			if e != nil {
				t.Fatal(e)
			}
			if q == "ads.example.test." && r.Rcode != dns.RcodeNameError {
				t.Fatal(r)
			}
		}
	}
	q := new(dns.Msg).SetQuestion(token+"."+filterStatsName, dns.TypeTXT)
	r, _, e := (&dns.Client{Net: "tcp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)}}}).Exchange(q, ep)
	if e != nil || len(r.Answer) != 1 {
		t.Fatal(r, e)
	}
	chunks := r.Answer[0].(*dns.TXT).Txt
	if len(chunks) != 3 || chunks[1] != "11 2 1" || chunks[2] != "22 2 1" {
		t.Fatal(chunks)
	}
	m, e := parseDirectStats(chunks)
	if e != nil || m.Total != 6 || m.UnknownTotal != 2 || m.UnknownBlocked != 1 || len(m.Devices) != 2 {
		t.Fatal(m, e)
	}
	// The status query must never be readable by a directly connected client.
	c := &dns.Client{Net: "tcp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.TCPAddr{IP: net.IPv4(127, 0, 0, 3)}}}
	r, _, e = c.Exchange(q, ep)
	if e != nil || r.Rcode != dns.RcodeRefused {
		t.Fatal(r, e)
	}
	// UDP can still be filtered, but is deliberately not attributed as identity.
	u := &dns.Client{Net: "udp", Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 3)}}}
	r, _, e = u.Exchange(new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeA), p.Addr(proxy.ProtoUDP).String())
	if e != nil || r.Rcode != dns.RcodeNameError {
		t.Fatal(r, e)
	}
	dir := metricsTestDir(t)
	release, e := publishReceipt(dir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	actual, e := readReport(dir)
	if e != nil || actual.Total != 7 || actual.UnknownTotal != 3 || actual.UnknownBlocked != 2 || len(actual.Devices) != 2 {
		t.Fatal(actual, e)
	}
	if _, e = exec.LookPath("jq"); e != nil {
		t.Skip("CGI requires jq")
	}
	exe, _ := os.Executable()
	wrapper := filepath.Join(dir, "fixture")
	if e = os.WriteFile(wrapper, []byte("#!/bin/sh\nexec \"$VWARD_REPORT_TEST_BINARY\" -test.run=^TestReportFixtureCmd$ -- \"$@\"\n"), 0700); e != nil {
		t.Fatal(e)
	}
	root, _ := filepath.Abs("../..")
	cmd := exec.Command("sh", filepath.Join(root, "web/cgi-bin/api.cgi"))
	cmd.Env = append(os.Environ(), "VWARD_REPORT_FIXTURE_CMD=1", "VWARD_REPORT_TEST_BINARY="+exe, "VWARD_FILTER_STATS_DIR="+dir, "VWARD_DNS_BIN="+wrapper, "QUERY_STRING=action=ads-data&view=filter-metrics", "HTTP_X_VWARD_REQUEST=console", "REQUEST_METHOD=GET", "VWARD_CONSOLE_AUTH_CONF="+filepath.Join(dir, "auth"), "VWARD_CONSOLE_CACHE_DIR="+filepath.Join(dir, "cache"), "VWARD_COMPONENT_STATE="+filepath.Join(dir, "components"), "VWARD_RCI_BASE=http://127.0.0.1:1", "JQ=/usr/bin/jq")
	out, e := cmd.Output()
	if e != nil {
		t.Fatal(e)
	}
	_, raw, ok := strings.Cut(string(out), "\n\n")
	if !ok {
		t.Fatal(string(out))
	}
	var got struct {
		FilterMetrics *metricsReport `json:"filter_metrics"`
	}
	if e = json.Unmarshal([]byte(raw), &got); e != nil || got.FilterMetrics == nil || got.FilterMetrics.Total != 7 || len(got.FilterMetrics.Devices) != 2 {
		t.Fatal(raw, e)
	}
}

func TestDirectInventoryEvidenceValidation(t *testing.T) {
	now := time.Now()
	ip := netip.MustParseAddr("192.168.9.1")
	prefix := netip.MustParsePrefix("192.168.9.0/24")
	raw := fmt.Sprintf(`{"interface":"br0","expires":%d,"clients":[{"id":11,"address":"192.168.9.2","mac":"02:00:00:00:00:11"},{"id":22,"address":"192.168.9.3","mac":"02:00:00:00:00:22"}],"relays":["192.168.9.4"]}`, now.Add(time.Hour).Unix())
	d, e := parseDirectInventory([]byte(raw), prefix, ip, now)
	if e != nil || len(d.clients) != 2 || !d.relays[netip.MustParseAddr("192.168.9.4")] {
		t.Fatal(d, e)
	}
	for _, bad := range []string{strings.Replace(raw, "192.168.9.2", "192.168.9.1", 1), strings.Replace(raw, "192.168.9.2", "192.168.9.4", 1), strings.Replace(raw, "192.168.9.2", "192.168.10.2", 1), strings.Replace(raw, "02:00:00:00:00:11", "02:00:00:00:00:22", 1), strings.Replace(raw, "\"id\":22", "\"id\":11", 1), strings.Replace(raw, "\"id\":22", "\"id\":22,\"id\":33", 1)} {
		if _, e = parseDirectInventory([]byte(bad), prefix, ip, now); e == nil {
			t.Fatal("ambiguous binding accepted", bad)
		}
	}
	a := netip.MustParseAddr("192.168.9.2")
	b := netip.MustParseAddr("192.168.9.3")
	arp := parseDirectARP([]byte("192.168.9.2 0x1 0x2 02:00:00:00:00:11 * br0\n192.168.9.3 0x1 0x2 02:00:00:00:00:22 * br1\n"), "br0")
	if arp[a] != "02:00:00:00:00:11" || arp[b] != "" {
		t.Fatal(arp)
	}
	arp = parseDirectARP([]byte("192.168.9.2 0x1 0x2 02:00:00:00:00:11 * br0\n192.168.9.2 0x1 0x2 02:00:00:00:00:22 * br0\n"), "br0")
	if arp[a] != "" {
		t.Fatal(arp)
	}
}

func TestDirectPeerUnknownAndRevocation(t *testing.T) {
	a := netip.MustParseAddr("192.168.9.2")
	b := netip.MustParseAddr("192.168.9.3")
	relay := netip.MustParseAddr("192.168.9.4")
	d := &directInventory{address: netip.MustParseAddr("192.168.9.1"), expires: time.Now().Add(time.Minute), clients: map[netip.Addr]directClient{a: {11, "02:00:00:00:00:11"}, b: {22, "02:00:00:00:00:22"}}, relays: map[netip.Addr]bool{relay: true}, checked: time.Now(), valid: true, peers: map[netip.Addr]string{a: "02:00:00:00:00:11", b: "02:00:00:00:00:22"}}
	for _, x := range []struct {
		a            netip.Addr
		tcp, allowed bool
		id           filtermeter.ID
	}{{a, true, true, 11}, {b, true, true, 22}, {a, false, true, 0}, {relay, true, false, 0}, {d.address, true, false, 0}, {netip.MustParseAddr("127.0.0.1"), true, false, 0}} {
		ok, id := d.peer(x.a, directTransportEvidence{tcp: x.tcp})
		if ok != x.allowed || id != x.id {
			t.Fatal(x, ok, id)
		}
	}
	delete(d.peers, a)
	if ok, id := d.peer(a, directTransportEvidence{tcp: true}); !ok || id != 0 {
		t.Fatal("source address alone identified", ok, id)
	}
	d.peers[a] = "02:00:00:00:00:ff"
	if ok, id := d.peer(a, directTransportEvidence{tcp: true}); ok || id != 0 {
		t.Fatal("contradictory link-layer identity", ok, id)
	}
	d.expires = time.Now().Add(-time.Second)
	if ok, id := d.peer(b, directTransportEvidence{tcp: true}); ok || id != 0 {
		t.Fatal("expired inventory", ok, id)
	}
}

func TestDirectMetricsRejectsInconsistentReports(t *testing.T) {
	head := "v2 enabled=1 total=6 blocked=3 unknown_total=2 unknown_blocked=1"
	for _, chunks := range [][]string{{head, "11 2 1", "11 2 1"}, {head, "11 2 1", "22 3 1"}, {head, "11 2 1", "22 2 0"}, {head, "11 2 1", "22 2 1 rawIP"}, {head, "0 2 1", "22 2 1"}, {head, "11 2 1", "22 18446744073709551615 1"}} {
		if _, e := parseDirectStats(chunks); e == nil {
			t.Fatal("bad metrics accepted", chunks)
		}
	}
}
