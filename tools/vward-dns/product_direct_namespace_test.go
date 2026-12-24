//go:build linux && vward_direct_namespace

package main

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
)

func TestDirectNamespaceClient(t *testing.T) {
	if os.Getenv("VWARD_DIRECT_CLIENT") != "1" {
		t.Skip("client child only")
	}
	actual, e := os.Readlink("/proc/self/ns/net")
	if e != nil || actual == os.Getenv("VWARD_DIRECT_PARENT_NS") || actual != os.Getenv("VWARD_DIRECT_CLIENT_NS") {
		t.Fatal("wrong client namespace")
	}
	proto, src, dst, want := os.Getenv("VWARD_DIRECT_PROTO"), os.Getenv("VWARD_DIRECT_SRC"), os.Getenv("VWARD_DIRECT_DST"), os.Getenv("VWARD_DIRECT_WANT")
	d := &net.Dialer{}
	if proto == "udp" {
		d.LocalAddr = &net.UDPAddr{IP: net.ParseIP(src)}
	} else {
		d.LocalAddr = &net.TCPAddr{IP: net.ParseIP(src)}
	}
	c := &dns.Client{Net: proto, Dialer: d, Timeout: 2 * time.Second}
	q := new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeAAAA)
	q.SetEdns0(1232, false)
	q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 32, Address: net.IPv4(192, 168, 9, 2)})
	r, _, e := c.Exchange(q, dst)
	if e != nil || r == nil || strconv.Itoa(r.Rcode) != want {
		t.Fatal(r, e, want)
	}
}
func TestDirectTwoInterfaceNamespace(t *testing.T) {
	if os.Getenv("VWARD_DIRECT_NS_TEST") != "1" {
		t.Skip("privileged namespace wrapper only")
	}
	parent := os.Getenv("VWARD_DIRECT_PARENT_NS")
	here, e := os.Readlink("/proc/self/ns/net")
	if parent == "" || e != nil || here == parent || os.Geteuid() != 0 {
		t.Fatal("not disposable privileged namespace")
	}
	run := func(name string, args ...string) string {
		t.Helper()
		out, e := exec.Command(name, args...).CombinedOutput()
		if e != nil {
			t.Fatalf("%s %v: %s (%v)", name, args, out, e)
		}
		return string(out)
	}
	if a := run("ip", "-o", "link", "show"); strings.Count(strings.TrimSpace(a), "\n") != 0 || !strings.Contains(a, " lo:") {
		t.Fatal("namespace not empty")
	}
	run("ip", "link", "set", "lo", "up")
	type peer struct{ pid, ns, src4, src6, router4, router6, ifname, mac string }
	var peers []peer
	for i := 0; i < 2; i++ {
		child := exec.Command("unshare", "--net", "sleep", "120")
		if e = child.Start(); e != nil {
			t.Fatal(e)
		}
		t.Cleanup(func() { _ = child.Process.Kill(); _ = child.Wait() })
		pid := strconv.Itoa(child.Process.Pid)
		var ns string
		for j := 0; j < 100; j++ {
			ns, _ = os.Readlink("/proc/" + pid + "/ns/net")
			if ns != "" && ns != here {
				break
			}
			time.Sleep(10 * time.Millisecond)
		}
		if ns == "" || ns == here || ns == parent {
			t.Fatal("unsafe client namespace")
		}
		p := peer{pid, ns, fmt.Sprintf("192.168.%d.2", 9+i), fmt.Sprintf("fd00:%d::2", 9+i), fmt.Sprintf("192.168.%d.1", 9+i), fmt.Sprintf("fd00:%d::1", 9+i), fmt.Sprintf("vwardlan%d", i), fmt.Sprintf("02:00:00:00:00:%02x", 11+i)}
		peers = append(peers, p)
		cli := func(args ...string) { run("nsenter", append([]string{"-t", pid, "-n"}, args...)...) }
		veth := fmt.Sprintf("vwardpeer%d", i)
		run("ip", "link", "add", p.ifname, "type", "veth", "peer", "name", veth)
		run("ip", "link", "set", veth, "netns", pid)
		run("ip", "link", "set", p.ifname, "up")
		cli("ip", "link", "set", "lo", "up")
		cli("ip", "link", "set", veth, "address", p.mac)
		cli("ip", "link", "set", veth, "up")
		run("ip", "addr", "add", p.router4+"/24", "dev", p.ifname)
		run("ip", "-6", "addr", "add", p.router6+"/64", "dev", p.ifname, "nodad")
		cli("ip", "addr", "add", p.src4+"/24", "dev", veth)
		cli("ip", "-6", "addr", "add", p.src6+"/64", "dev", veth, "nodad")
		// Actual ARP and NDP exchanges populate the kernel neighbor table.
		cli("ping", "-c", "1", "-W", "2", p.router4)
		cli("ping", "-6", "-c", "1", "-W", "2", p.router6)
	}
	a, b := peers[0], peers[1]
	bcli := func(args ...string) { run("nsenter", append([]string{"-t", b.pid, "-n"}, args...)...) }
	bcli("ip", "route", "add", "192.168.9.0/24", "via", b.router4)
	bcli("ip", "-6", "route", "add", "fd00:9::/64", "via", b.router6)
	dir := t.TempDir()
	if e = os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	inv := func(name, addr string) string {
		p := filepath.Join(dir, name)
		raw := fmt.Sprintf(`{"interface":"%s","expires":%d,"clients":[{"id":11,"address":"%s","mac":"%s"}],"relays":[]}`, a.ifname, time.Now().Add(time.Hour).Unix(), addr, a.mac)
		if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
		return p
	}
	a4 := netip.MustParseAddr(a.router4)
	a6 := netip.MustParseAddr(a.router6)
	gate, _, _, e := loadDirectPair(inv("ipv4", a.src4), a4, inv("ipv6", a.src6), a6)
	if e != nil {
		t.Fatal(e)
	}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	token, _ := newReceiptToken()
	p, e := newGuardedGlobalProxyDual(a4, a6, 0, []upstream.Upstream{&productAdUpstream{}}, nil, nil, nil, rules, token, gate, nil, nil, nil)
	if e != nil {
		t.Fatal(e)
	}
	idxA, e := net.InterfaceByName(a.ifname)
	if e != nil {
		t.Fatal(e)
	}
	idxB, e := net.InterfaceByName(b.ifname)
	if e != nil {
		t.Fatal(e)
	}
	var mu sync.Mutex
	seen := map[int]int{}
	handler := p.RequestHandler
	p.RequestHandler = func(p *proxy.Proxy, r *proxy.DNSContext) error {
		if r.Proto == proxy.ProtoUDP && r.Req.Question[0].Name == "ads.example.test." {
			mu.Lock()
			seen[r.UDPIngressIfIndex]++
			mu.Unlock()
		}
		return handler(p, r)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	ask := func(r peer, v6 bool, proto proxy.Proto, want int) {
		t.Helper()
		src := r.src4
		if v6 {
			src = r.src6
		}
		dst := ""
		for _, addr := range p.Addrs(proto) {
			ap, e := netip.ParseAddrPort(addr.String())
			if e == nil && ap.Addr().Is6() == v6 {
				dst = addr.String()
			}
		}
		if dst == "" {
			t.Fatal("missing listener address")
		}
		cmd := exec.Command("nsenter", "-t", r.pid, "-n", exe, "-test.run=^TestDirectNamespaceClient$", "-test.v")
		cmd.Env = append(os.Environ(), "VWARD_DIRECT_CLIENT=1", "VWARD_DIRECT_CLIENT_NS="+r.ns, "VWARD_DIRECT_PROTO="+string(proto), "VWARD_DIRECT_SRC="+src, "VWARD_DIRECT_DST="+dst, "VWARD_DIRECT_WANT="+strconv.Itoa(want))
		out, e := cmd.CombinedOutput()
		if e != nil {
			t.Fatal(string(out), e)
		}
	}
	for _, v6 := range []bool{false, true} {
		for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
			ask(a, v6, proto, dns.RcodeNameError)
			ask(b, v6, proto, dns.RcodeRefused)
		}
	}
	mu.Lock()
	if seen[idxA.Index] != 2 || seen[idxB.Index] != 2 {
		t.Error("actual ingress index mismatch", seen)
	}
	mu.Unlock()
	// The receipt uses the same private tmpfs contract as production. Keep
	// the direct inventory separate from the metrics receipt.
	metricsDir := metricsTestDir(t)
	release, e := publishReceipt(metricsDir, p.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(metricsDir)
	if e != nil || m.Total != 4 || m.Blocked != 4 || m.UnknownTotal != 0 || len(m.Devices) != 1 || m.Devices[0].ID != 11 || m.Devices[0].Total != 4 {
		t.Fatal("same explicit MAC, independent live ARP and NDP expected", m, e)
	}
	// A conflicting live L2 entry invalidates the previously corroborated
	// identity; it cannot inherit either v4 or other v6 device counters.
	run("ip", "-6", "neigh", "replace", a.src6, "lladdr", "02:00:00:00:00:99", "nud", "reachable", "dev", a.ifname)
	time.Sleep(2100 * time.Millisecond)
	if ok, id := gate(netip.MustParseAddr(a.src6), directTransportEvidence{index: idxA.Index}); ok || id != 0 {
		t.Fatal("contradictory live NDP identity admitted", ok, id)
	}
}
