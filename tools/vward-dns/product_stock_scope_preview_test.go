package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

func TestSingleScopeRejectsActiveDoHAndCorruptFilter(t *testing.T) {
	for _, tc := range []struct {
		raw                    string
		exists, previous, want bool
	}{{"", false, false, true}, {"", false, true, false}, {"VWARD_DOH_INTENT_V1\t1\n", true, true, true}, {"invalid\n", true, false, false}, {"VWARD_DOH_INTENT_V1\t1\nservice\tx\n", true, false, false}} {
		_, e := scopePreviewIntent([]byte(tc.raw), tc.exists, tc.previous)
		if (e == nil) != tc.want {
			t.Fatalf("%+v %v", tc, e)
		}
	}
	store := stageDir(t)
	guard := t.TempDir()
	if e := os.WriteFile(filepath.Join(store, "SCOPED-INTENT"), []byte("malformed\n"), 0600); e != nil {
		t.Fatal(e)
	}
	f := newStockFrontFilterAtMode(store, guard, true)
	if scopePreviewFilterCurrent(f, "off", "example.com.") {
		t.Fatal("malformed filter incorrectly admitted as off")
	}
	if _, e := os.Stat(filepath.Join(guard, stockFilterGuard)); !os.IsNotExist(e) {
		t.Fatal("preview persisted guard", e)
	}
}
func TestSingleScopeUpstreamExactOneWire(t *testing.T) {
	native := labStartNative(t, 0)
	ctx, cancel := context.WithTimeout(context.Background(), time.Second*5)
	defer cancel()
	for _, transport := range []string{"udp", "tcp"} {
		var dials, gates atomic.Int32
		fake := func(ctx context.Context, network, target string) (net.Conn, error) {
			dials.Add(1)
			if network != transport+"4" || target != "192.0.2.1:53" {
				t.Fatalf("unexpected upstream route: %s %s", network, target)
			}
			return (&net.Dialer{}).DialContext(ctx, network, fmt.Sprintf("127.0.0.1:%d", native.port))
		}
		a := stockPreviewArgs{name: "example.com.", transport: transport, qtype: dns.TypeA}
		u := &scopePreviewUpstream{ctx: ctx, base: newTunnelUpstream("192.0.2.1:53", fake), args: a, admit: func() bool { gates.Add(1); return true }}
		for _, q := range []*dns.Msg{new(dns.Msg).SetQuestion("other.example.", dns.TypeA), new(dns.Msg).SetQuestion(a.name, dns.TypeAAAA)} {
			if _, e := u.Exchange(q); e == nil {
				t.Fatal("other name/type forwarded")
			}
		}
		q := new(dns.Msg).SetQuestion(a.name, a.qtype)
		r, e := u.Exchange(q)
		if e != nil || r == nil || r.Rcode != dns.RcodeSuccess {
			t.Fatal(r, e)
		}
		if _, e = u.Exchange(q); e == nil || dials.Load() != 1 || gates.Load() != 1 {
			t.Fatal("replay or hidden probe", dials.Load(), gates.Load(), e)
		}
		denied := &scopePreviewUpstream{ctx: ctx, base: newTunnelUpstream("192.0.2.1:53", fake), args: a, admit: func() bool { return false }}
		if _, e = denied.Exchange(q); e == nil || dials.Load() != 1 {
			t.Fatal("changed consent leaked", dials.Load(), e)
		}
		one, e := scopeNativeQueryAt(ctx, a, func() bool { return true }, fmt.Sprintf("127.0.0.1:%d", native.port))
		if e != nil || one == nil || len(one.Answer) != 1 {
			t.Fatal(one, e)
		}
		if _, e = scopeNativeQueryAt(ctx, a, func() bool { return false }, fmt.Sprintf("127.0.0.1:%d", native.port)); e == nil {
			t.Fatal("unconfirmed native query allowed")
		}
	}
}
func TestSingleScopePublicResponseNoAliasOrPrivate(t *testing.T) {
	for _, tc := range []struct {
		rr       string
		typecode uint16
		want     bool
	}{{"example.com. 30 IN A 93.184.216.34", dns.TypeA, true}, {"example.com. 1 IN A 192.168.1.1", dns.TypeA, false}, {"example.com. 40 IN CNAME other.example.", dns.TypeA, false}, {"other.example. 30 IN A 93.184.216.34", dns.TypeA, false}, {"example.com. 30 IN AAAA 2606:4700::1111", dns.TypeAAAA, true}, {"example.com. 30 IN AAAA fd00::1", dns.TypeAAAA, false}, {"example.com. 30 IN AAAA 2001:db8::1", dns.TypeAAAA, false}} {
		rr, e := dns.NewRR(tc.rr)
		if e != nil {
			t.Fatal(e)
		}
		r := new(dns.Msg).SetReply(new(dns.Msg).SetQuestion("example.com.", tc.typecode))
		r.Answer = []dns.RR{rr}
		set, ok := scopePublicAddressSet(r, "example.com.", tc.typecode)
		if ok != tc.want || (ok && len(set) != 1) {
			t.Fatalf("%s %v %v", tc.rr, set, ok)
		}
	}
}

func TestSingleScopeProtectedNativePreflightNeverAdmits(t *testing.T) {
	p := nativeFrontObservation{State: "observed", ScopeQuery: "example.com", ScopeDNSHash: strings.Repeat("a", 64), Zones: []string{}}
	if !scopeNativePreflightAllowed(p, "example.com") {
		t.Fatal("ordinary scope unexpectedly refused")
	}
	p.Zones = []string{"example.com"}
	p.VPNDevice = "tun0"
	p.VPNTunnel = "OpkgTun0"
	if scopeNativePreflightAllowed(p, "example.com") {
		t.Fatal("protected native DNS could leak to provider")
	}
	a := stockPreviewArgs{name: "example.com.", transport: "udp", qtype: dns.TypeA}
	// Real loopback packet tripwire: the denied call must not send any DNS bytes.
	udp, e := net.ListenUDP("udp4", &net.UDPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if e != nil {
		t.Fatal(e)
	}
	defer udp.Close()
	if _, e = scopeNativeQueryAt(context.Background(), a, func() bool { return scopeNativePreflightAllowed(p, "example.com") }, udp.LocalAddr().String()); e == nil {
		t.Fatal("native wire admitted without protected DNS egress proof")
	}
	if e = udp.SetReadDeadline(time.Now().Add(100 * time.Millisecond)); e != nil {
		t.Fatal(e)
	}
	var b [512]byte
	if n, _, e := udp.ReadFromUDP(b[:]); e == nil || n != 0 {
		t.Fatal("protected native DNS wire leaked", n, e)
	}
}

// The only positive LAN relay sender is our own diagnostic process, not native ndnproxy.
func TestStockPreviewLocalDialerOrdinary(t *testing.T) {
	for _, proto := range []string{"tcp", "udp"} {
		var addr string
		if proto == "tcp" {
			l, e := net.Listen("tcp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer l.Close()
			addr = l.Addr().String()
		} else {
			l, e := net.ListenPacket("udp4", "127.0.0.1:0")
			if e != nil {
				t.Fatal(e)
			}
			defer l.Close()
			addr = l.LocalAddr().String()
		}
		c, e := stockPreviewLocalDialer(netip.MustParseAddr("127.0.0.1"), proto).DialContext(context.Background(), proto+"4", addr)
		if e != nil {
			t.Fatal(e)
		}
		defer c.Close()
		if got := observedBoundInterface(c.(syscall.Conn)); got != "" {
			t.Fatalf("%s ordinary sender must remain unbound; actual bound device=%q", proto, got)
		}
	}
}

func TestStockLANLockedKernelFilter(t *testing.T) {
	// Real loopback kernel socket proof, not a non-lo firmware assertion.
	// Independent read-only ioctl works even when the sandbox blocks netlink.
	fd, err := unix.Socket(unix.AF_INET, unix.SOCK_DGRAM|unix.SOCK_CLOEXEC, 0)
	if err != nil {
		t.Skip("local kernel socket unavailable")
	}
	defer unix.Close(fd)
	ifr, err := unix.NewIfreq("lo")
	if err != nil {
		t.Fatal(err)
	}
	if err = unix.IoctlIfreq(fd, unix.SIOCGIFINDEX, ifr); err != nil {
		t.Skip("local kernel interface unavailable")
	}
	lc, err := stockLANListenConfig("lo", int(ifr.Uint32()))
	if err != nil {
		t.Fatal(err)
	}
	tcp, err := lc.Listen(context.Background(), "tcp4", "127.0.0.1:0")
	if err != nil {
		if os.Geteuid() != 0 && (errors.Is(err, unix.EPERM) || errors.Is(err, unix.EACCES)) {
			t.Skipf("unprivileged sandbox disallows BPF lock: %v", err)
		}
		t.Fatal(err)
	}
	defer tcp.Close()
	sender, err := net.DialTimeout("tcp4", tcp.Addr().String(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer sender.Close()
	accepted, err := tcp.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	if !stockLANFilterLocked(accepted.(syscall.Conn), "lo") {
		t.Fatal("TCP child filter guard not inherited")
	}
	udp, err := lc.ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer udp.Close()
	if !stockLANFilterLocked(udp.(syscall.Conn), "lo") || stockLANFilterLocked(udp.(syscall.Conn), "not-lo") {
		t.Fatal("UDP filter guard not locked or incorrect device admitted")
	}
	plain, err := directBoundListenConfig("lo").ListenPacket(context.Background(), "udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer plain.Close()
	if stockLANFilterLocked(plain.(syscall.Conn), "lo") {
		t.Fatal("unfiltered socket admitted")
	}
}

// A real local exhausted accept queue silently drops new SYNs. The custom
// DNS client's Timeout does not bound its connect phase; the separate dial
// deadline must end it before the overall parent/read deadline.
func TestStockPreviewConnectBudget(t *testing.T) {
	fd, e := unix.Socket(unix.AF_INET, unix.SOCK_STREAM|unix.SOCK_CLOEXEC, 0)
	if e != nil {
		t.Fatal(e)
	}
	defer unix.Close(fd)
	if e = unix.Bind(fd, &unix.SockaddrInet4{Addr: [4]byte{127, 0, 0, 1}}); e != nil {
		t.Fatal(e)
	}
	if e = unix.Listen(fd, 0); e != nil {
		t.Fatal(e)
	}
	sa, e := unix.Getsockname(fd)
	if e != nil {
		t.Fatal(e)
	}
	endpoint := fmt.Sprintf("127.0.0.1:%d", sa.(*unix.SockaddrInet4).Port)
	first, e := net.DialTimeout("tcp4", endpoint, time.Second)
	if e != nil {
		t.Fatal(e)
	}
	defer first.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	c := &dns.Client{Net: "tcp", Timeout: 30 * time.Second, Dialer: stockPreviewLocalDialer(routerLoopback, "tcp")}
	start := time.Now()
	_, _, e = scopePreviewExchange(ctx, c, new(dns.Msg).SetQuestion("example.com.", dns.TypeA), endpoint)
	if elapsed := time.Since(start); e == nil || elapsed < 2500*time.Millisecond || elapsed > 4500*time.Millisecond {
		t.Fatalf("connect budget unverified elapsed=%v err=%v", elapsed, e)
	}
	nativeCtx, nativeCancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer nativeCancel()
	start = time.Now()
	_, e = scopeNativeQueryAt(nativeCtx, stockPreviewArgs{name: "example.com.", qtype: dns.TypeA, transport: "tcp"}, func() bool { return true }, endpoint)
	if elapsed := time.Since(start); e == nil || elapsed < 2500*time.Millisecond || elapsed > 4500*time.Millisecond {
		t.Fatalf("native total wire budget unverified elapsed=%v err=%v", elapsed, e)
	}
}

func TestStockPreviewConnectDoesNotShortenReadBudget(t *testing.T) {
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	defer l.Close()
	done := make(chan error, 1)
	go func() {
		conn, e := l.Accept()
		if e != nil {
			done <- e
			return
		}
		defer conn.Close()
		dc := &dns.Conn{Conn: conn}
		_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
		q, e := dc.ReadMsg()
		if e != nil {
			done <- e
			return
		}
		// Longer than the connect allowance; still within the candidate read allowance.
		time.Sleep(3200 * time.Millisecond)
		done <- dc.WriteMsg(new(dns.Msg).SetReply(q))
	}()
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	c := &dns.Client{Net: "tcp", Timeout: 30 * time.Second, Dialer: stockPreviewLocalDialer(routerLoopback, "tcp")}
	start := time.Now()
	q := new(dns.Msg).SetQuestion("example.com.", dns.TypeA)
	r, _, e := scopePreviewExchange(ctx, c, q, l.Addr().String())
	if e != nil || r == nil || r.Id != q.Id || time.Since(start) < 3*time.Second {
		t.Fatalf("candidate read budget shortened: %v %v elapsed=%v", r, e, time.Since(start))
	}
	if e = <-done; e != nil {
		t.Fatal(e)
	}
}
