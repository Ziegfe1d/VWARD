package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
)

func TestNativeLocalDirectDispatch(t *testing.T) {
	var udpCalls, tcpCalls atomic.Int32
	var proven atomic.Bool
	proven.Store(true)
	tcp, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer tcp.Close()
	udp, e := net.ListenPacket("udp4", tcp.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	defer udp.Close()
	ready := make(chan struct{}, 2)
	handler := func(tcp bool) dns.HandlerFunc {
		return func(w dns.ResponseWriter, q *dns.Msg) {
			if tcp {
				tcpCalls.Add(1)
			} else {
				udpCalls.Add(1)
			}
			if q.IsEdns0() != nil {
				t.Error("untrusted EDNS forwarded to native local")
			}
			r := new(dns.Msg).SetReply(q)
			if !tcp && q.Question[0].Qtype == dns.TypeAAAA {
				r.Truncated = true
			} else {
				r.Answer = []dns.RR{&dns.TXT{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeTXT, Class: dns.ClassINET, Ttl: 20}, Txt: []string{"native"}}}
			}
			_ = w.WriteMsg(r)
		}
	}
	us := &dns.Server{PacketConn: udp, Handler: handler(false), NotifyStartedFunc: func() { ready <- struct{}{} }}
	ts := &dns.Server{Listener: tcp, Handler: handler(true), NotifyStartedFunc: func() { ready <- struct{}{} }}
	go us.ActivateAndServe()
	go ts.ActivateAndServe()
	<-ready
	<-ready
	defer us.Shutdown()
	defer ts.Shutdown()
	native := &nativeLocalResolver{endpoint: tcp.Addr().String(), current: proven.Load}
	public := &productAdUpstream{}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.home.arpa\n"))
	gate := func(a netip.Addr, _ directTransportEvidence) (bool, filtermeter.ID) {
		return a.String() == "127.0.0.3", 11
	}
	p, e := newGuardedGlobalProxyNativeLocal(routerLoopback, 0, []upstream.Upstream{public}, nil, nil, nil, rules, "", gate, nil, nil, native)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ask := func(src string, proto proxy.Proto, name string, typ uint16, want int) {
		t.Helper()
		d := &net.Dialer{}
		if proto == proxy.ProtoUDP {
			d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(src)}
		} else {
			d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(src)}
		}
		c := &dns.Client{Net: string(proto), Timeout: 3 * time.Second, Dialer: d}
		q := new(dns.Msg).SetQuestion(name, typ)
		q.SetEdns0(1232, false)
		q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IPv4(192, 168, 4, 9)})
		r, _, err := c.Exchange(q, p.Addr(proto).String())
		if err != nil || r == nil || r.Rcode != want {
			t.Fatalf("%s %v %v want %v", name, r, err, want)
		}
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		ask("127.0.0.3", proto, "printer.home.arpa.", dns.TypeA, dns.RcodeSuccess)
		ask("127.0.0.3", proto, "printer.home.arpa.", dns.TypeAAAA, dns.RcodeSuccess)
		ask("127.0.0.3", proto, "1.4.168.192.in-addr.arpa.", dns.TypePTR, dns.RcodeSuccess)
		ask("127.0.0.3", proto, "1.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.0.f.c.ip6.arpa.", dns.TypePTR, dns.RcodeSuccess)
		ask("127.0.0.3", proto, "ads.home.arpa.", dns.TypeA, dns.RcodeNameError)
		ask("127.0.0.1", proto, "printer.home.arpa.", dns.TypeA, dns.RcodeRefused) // native recursive re-entry
		ask("127.0.0.4", proto, "printer.home.arpa.", dns.TypeA, dns.RcodeRefused) // unadmitted
	}
	if public.calls.Load() != 0 || udpCalls.Load() != 4 || tcpCalls.Load() != 5 {
		t.Fatalf("public=%d udp=%d tcp=%d", public.calls.Load(), udpCalls.Load(), tcpCalls.Load())
	}
	proven.Store(false)
	ask("127.0.0.3", proxy.ProtoUDP, "printer.home.arpa.", dns.TypeA, dns.RcodeServerFailure)
	if public.calls.Load() != 0 || udpCalls.Load() != 4 {
		t.Fatal("native loss leaked or retried")
	}
	ask("127.0.0.3", proxy.ProtoUDP, "plain.example.test.", dns.TypeA, dns.RcodeSuccess)
	if public.calls.Load() != 1 {
		t.Fatal("ordinary path unexpectedly changed")
	}
	// Direct access to the unchanged native resolver remains available even when
	// VWARD loses its independently verified ownership observation.
	r, _, err := (&dns.Client{Net: "udp", Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion("printer.home.arpa.", dns.TypeA), tcp.Addr().String())
	if err != nil || r == nil || r.Rcode != dns.RcodeSuccess {
		t.Fatal("native fallback altered", r, err)
	}
}

func TestNativeLocalSocketOwnershipFrames(t *testing.T) {
	h := "  sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"
	r := func(addr, state, uid, id string) string {
		return "0: " + addr + ":0035 " + strings.Repeat("0", len(addr)) + ":0000 " + state + " 00000000:00000000 00:00000000 00000000 " + uid + " 0 " + id + "\n"
	}
	z := "00000000"
	z6 := strings.Repeat("0", 32)
	for _, tc := range []struct {
		raw, proto string
		v6         bool
		want       string
		ok         bool
	}{
		{h + r(z, "07", "0", "42"), "udp", false, "42", true},
		{h + r(z, "0A", "0", "43"), "tcp", false, "43", true},
		{h + r(z6, "07", "0", "44"), "udp", true, "44", true},
		{h, "udp", true, "", true},
		{h + r(z, "07", "1000", "42"), "udp", false, "", false},
		{h + r(z, "07", "0", "42") + r(z, "07", "0", "43"), "udp", false, "", false},
		{h + r(z, "01", "0", "42"), "tcp", false, "", false},
		{h + r(z6, "07", "0", "44") + r(z6, "07", "0", "45"), "udp", true, "", false},
		{h + r(z, "07", "0", "0"), "udp", false, "", false},
		{strings.TrimSuffix(h+r(z, "07", "0", "42"), "\n"), "udp", false, "", false},
		{h + "malformed\n", "udp", false, "", false},
	} {
		got, e := nativeLocalSocketFamily(tc.raw, tc.proto, tc.v6)
		if (e == nil) != tc.ok || got != tc.want {
			t.Fatalf("socket %v %v, want %v", got, e, tc)
		}
	}
	if observedFirmwareNativeDNS() {
		t.Fatal("unrelated host claimed firmware ownership")
	}
}

func TestDirectRedirectObservationNeverAdmits(t *testing.T) {
	obs := observeDirectRedirect(func(path string, limit int) (string, error) {
		if strings.HasSuffix(path, "_targets") {
			return "TPROXY\nREDIRECT\n", nil
		}
		return "set\n", nil
	})
	if obs.IPv4.TProxy != "observed_loaded" || obs.IPv6.SetMatch != "observed_loaded" || obs.LeaseExpiry != "unverified" || obs.NonNATPath != "unverified" || obs.NativeLearning != "unverified" || obs.Reason != "non_nat_lease_and_native_learning_unverified" {
		t.Fatal(obs)
	}
	obs = observeDirectRedirect(func(path string, limit int) (string, error) {
		if strings.Contains(path, "ip6") {
			return "bad line\n", nil
		}
		return "REDIRECT\n", nil
	})
	if obs.IPv4.TProxy != "not_observed_loaded" || obs.IPv6.TProxy != "unavailable" || obs.Reason != "tproxy_or_set_match_not_observed" {
		t.Fatal(obs)
	}
}

func TestNativeLocalOwnerSnapshot(t *testing.T) {
	root := t.TempDir()
	write := func(path, data string) {
		t.Helper()
		p := filepath.Join(root, path)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(p, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
	}
	link := func(path, target string) {
		t.Helper()
		p := filepath.Join(root, path)
		if e := os.MkdirAll(filepath.Dir(p), 0700); e != nil {
			t.Fatal(e)
		}
		_ = os.Remove(p)
		if e := os.Symlink(target, p); e != nil {
			t.Fatal(e)
		}
	}
	header := "sl local_address rem_address st tx_queue rx_queue tr tm->when retrnsmt uid timeout inode\n"
	for i, n := range []string{"udp", "tcp", "udp6", "tcp6"} {
		z := strings.Repeat("0", 8)
		if strings.HasSuffix(n, "6") {
			z = strings.Repeat("0", 32)
		}
		state := "07"
		if strings.HasPrefix(n, "tcp") {
			state = "0A"
		}
		write("net/"+n, header+fmt.Sprintf("0: %s:0035 %s:0000 %s 00000000:00000000 00:00000000 00000000 0 0 %d\n", z, z, state, 100+i))
		link(fmt.Sprintf("5/fd/%d", i), fmt.Sprintf("socket:[%d]", 100+i))
	}
	write("5/comm", "ndnproxy\n")
	write("5/stat", "5 (ndnproxy) S "+strings.Repeat("0 ", 18)+"100\n")
	write("5/status", "Uid: 0 0 0 0\n")
	link("5/exe", "/bin/ndnproxy")
	check := func(want bool) {
		t.Helper()
		if got := observedFirmwareNativeDNSAt(root, func(s string) bool { return s == "/bin/ndnproxy" }); got != want {
			t.Fatalf("ownership=%v want %v", got, want)
		}
	}
	check(true)
	link("5/fd/3", "socket:[104]")
	check(false)
	link("5/fd/3", "socket:[103]")
	check(true)
	link("5/exe", "/opt/bin/ndnproxy")
	check(false)
	link("5/exe", "/bin/ndnproxy")
	check(true)
	write("5/status", "Uid: 0 0 0 1000\n")
	check(false)
	write("5/status", "Uid: 0 0 0 0\n")
	check(true)
	write("5/stat", "5 (ndnproxy) Z "+strings.Repeat("0 ", 18)+"100\n")
	check(false)
}
