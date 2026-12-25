package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/miekg/dns"
)

// Full unchanged owner-discovery function reading real temporary filesystem
// objects. Never claims /proc contents are firmware observations.
func stockOwnerPerfFixture(t *testing.T, otherPIDs, otherSockets int) (string, func(int)) {
	t.Helper()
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
		var b strings.Builder
		b.WriteString(header)
		fmt.Fprintf(&b, "0: %s:0035 %s:0000 %s 00000000:00000000 00:00000000 00000000 0 0 %d\n", z, z, state, 100+i)
		for j := 0; j < otherSockets; j++ {
			fmt.Fprintf(&b, "%d: %s:ABCD %s:0000 %s 00000000:00000000 00:00000000 00000000 0 0 %d\n", j+1, z, z, state, 1000+i*otherSockets+j)
		}
		write("net/"+n, b.String())
	}
	addOwner := func(pid int) {
		p := fmt.Sprint(pid)
		write(p+"/comm", "ndnproxy\n")
		write(p+"/stat", p+" (ndnproxy) S "+strings.Repeat("0 ", 18)+"100\n")
		write(p+"/status", "Uid: 0 0 0 0\n")
		link(p+"/exe", "/bin/ndnproxy")
		for i := 0; i < 4; i++ {
			link(fmt.Sprintf("%d/fd/%d", pid, i), fmt.Sprintf("socket:[%d]", 100+i))
		}
	}
	addOwner(5)
	for j := 0; j < otherPIDs; j++ {
		write(fmt.Sprintf("%d/comm", 100+j), "worker\n")
	}
	return root, addOwner
}

func TestStockOwnerSameInodeSecondProcessRejected(t *testing.T) {
	root, add := stockOwnerPerfFixture(t, 4, 4)
	verify := func(s string) bool { return s == "/bin/ndnproxy" }
	if !observedFirmwareNativeDNSAt(root, verify) {
		t.Fatal("initial owner missing")
	}
	add(7) // exact same four inodes, same executable, another owner
	if observedFirmwareNativeDNSAt(root, verify) {
		t.Fatal("shared inode second native owner admitted")
	}
}

func TestStockIngressConcurrentOwnerCost(t *testing.T) {
	root, _ := stockOwnerPerfFixture(t, 128, 64)
	verify := func(s string) bool { return s == "/bin/ndnproxy" }
	if !observedFirmwareNativeDNSAt(root, verify) {
		t.Fatal("owner fixture unavailable")
	}
	var ownerCalls, probesNS, admissionCalls atomic.Int64
	owner := func() bool {
		ownerCalls.Add(1)
		start := time.Now()
		ok := observedFirmwareNativeDNSAt(root, verify)
		probesNS.Add(time.Since(start).Nanoseconds())
		return ok
	}
	ctx := context.Background()
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	u, e := net.ListenPacket("udp4", l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	ready := make(chan struct{}, 2)
	h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		r := new(dns.Msg).SetReply(q)
		rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN A 192.0.2.1")
		r.Answer = []dns.RR{rr}
		_ = w.WriteMsg(r)
	})
	us := &dns.Server{PacketConn: u, Handler: h, NotifyStartedFunc: func() { ready <- struct{}{} }}
	ts := &dns.Server{Listener: l, Handler: h, NotifyStartedFunc: func() { ready <- struct{}{} }}
	go us.ActivateAndServe()
	go ts.ActivateAndServe()
	<-ready
	<-ready
	defer us.Shutdown()
	defer ts.Shutdown()
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact base.example.test\n"))
	filter := &globalFilterController{state: globalFilterState{generation: strings.Repeat("a", 64), rules: rules}}
	gate := func(a netip.Addr, tr directTransportEvidence) (bool, filtermeter.ID) {
		return a.String() == "127.0.0.3" && tr.verified(), 11
	}
	path := &stockIngressPath{endpoint: l.Addr().String(), owner: owner, admission: func() string { admissionCalls.Add(1); return strings.Repeat("b", 64) }}
	p, e := newStockIngressProxy(routerLoopback, netip.Addr{}, 0, "lo", gate, path, filter, "", filtermeter.New(64))
	if e != nil {
		t.Fatal(e)
	}
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	type sample struct {
		k   int
		d   time.Duration
		err error
	}
	samples := make(chan sample, 96)
	start := time.Now()
	var wg sync.WaitGroup
	// 8 simultaneous clients, 32 public + 32 private local + 32 blocked.
	for worker := 0; worker < 8; worker++ {
		wg.Add(1)
		go func(worker int) {
			defer wg.Done()
			for i := 0; i < 12; i++ {
				k := i % 3
				name := []string{"plain.example.test.", "printer.home.arpa.", "base.example.test."}[k]
				proto := proxy.ProtoUDP
				var local net.Addr = &net.UDPAddr{IP: net.IPv4(127, 0, 0, 3)}
				if (i/3+worker)%2 == 1 {
					proto = proxy.ProtoTCP
					local = &net.TCPAddr{IP: net.IPv4(127, 0, 0, 3)}
				}
				c := &dns.Client{Net: string(proto), Timeout: 2 * time.Second, Dialer: &net.Dialer{LocalAddr: local, Timeout: 2 * time.Second}}
				when := time.Now()
				r, _, err := c.Exchange(new(dns.Msg).SetQuestion(name, dns.TypeA), p.Addr(proto).String())
				d := time.Since(when)
				code := dns.RcodeSuccess
				if k == 2 {
					code = dns.RcodeNameError
				}
				if err == nil && (r == nil || r.Rcode != code) {
					err = fmt.Errorf("query %s returned %v", name, r)
				}
				samples <- sample{k, d, err}
			}
		}(worker)
	}
	wg.Wait()
	close(samples)
	var durations [3][]time.Duration
	for s := range samples {
		if s.err != nil {
			t.Error(s.err)
		}
		durations[s.k] = append(durations[s.k], s.d)
	}
	for i, d := range durations {
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		if len(d) != 32 {
			t.Fatal("sample count", len(d))
		}
		t.Logf("%s n=%d p50=%s p95=%s max=%s", []string{"public", "local", "blocked"}[i], len(d), d[len(d)/2], d[(95*len(d)+99)/100-1], d[len(d)-1])
	}
	t.Logf("8 workers wall=%s full_owner_probes=%d plan_checks=%d mean_owner_probe=%s fixture=128_other_pids,64_other_rows_each_socket_table", time.Since(start), ownerCalls.Load(), admissionCalls.Load(), time.Duration(probesNS.Load()/max(ownerCalls.Load(), 1)))
	if ownerCalls.Load() != 128 || admissionCalls.Load() != 224 {
		t.Fatal("redundant owner or admission scan", ownerCalls.Load(), admissionCalls.Load())
	}
}
