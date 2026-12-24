package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/miekg/dns"
)

// Same catalog ID/hostname on two already admitted exits, with independent
// bootstrap paths and real TLS + UDP/TCP client traffic. The dial functions
// are isolated fixture boundaries, not claims about Keenetic packet routing.
func TestFrontMixedNativeDNSPools(t *testing.T) {
	type endpoint struct {
		srv    *httptest.Server
		calls  atomic.Int32
		failed atomic.Bool
		shared atomic.Bool
	}
	mk := func(id byte) *endpoint {
		e := &endpoint{}
		e.srv = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			e.calls.Add(1)
			if e.failed.Load() {
				w.WriteHeader(503)
				return
			}
			if r.URL.Path != "/dns-query" || r.Method != "POST" {
				w.WriteHeader(400)
				return
			}
			raw, err := io.ReadAll(io.LimitReader(r.Body, 65536))
			q := new(dns.Msg)
			if err != nil || q.Unpack(raw) != nil || len(q.Question) != 1 {
				w.WriteHeader(400)
				return
			}
			answerID := id
			if e.shared.Load() {
				answerID = 9
			}
			m := new(dns.Msg).SetReply(q)
			hdr := dns.RR_Header{Name: q.Question[0].Name, Rrtype: q.Question[0].Qtype, Class: dns.ClassINET}
			if q.Question[0].Qtype == dns.TypeA {
				m.Answer = []dns.RR{&dns.A{Hdr: hdr, A: net.IPv4(192, 0, 2, answerID)}}
			} else {
				m.Answer = []dns.RR{&dns.AAAA{Hdr: hdr, AAAA: net.ParseIP(fmt.Sprintf("2001:db8::%x", answerID))}}
			}
			body, _ := m.Pack()
			w.Header().Set("Content-Type", "application/dns-message")
			w.Write(body)
		}))
		e.srv.EnableHTTP2 = true
		e.srv.StartTLS()
		t.Cleanup(e.srv.Close)
		return e
	}
	normal, vpn := mk(1), mk(2)
	roots := x509.NewCertPool()
	roots.AddCert(normal.srv.Certificate())
	roots.AddCert(vpn.srv.Certificate())
	path := func(ep *endpoint, ip string, boot *atomic.Int32) filtercmd.NativeDNSPath {
		return filtercmd.NativeDNSPath{Dial: func(ctx context.Context, network, target string) (net.Conn, error) {
			if target != ip+":443" {
				return nil, errors.New("wrong bootstrap egress")
			}
			return (&net.Dialer{}).DialContext(ctx, network, ep.srv.Listener.Addr().String())
		}, Bootstrap: func(host string) (netip.Addr, error) {
			boot.Add(1)
			if host != "example.com" {
				return netip.Addr{}, errors.New("wrong host")
			}
			return netip.MustParseAddr(ip), nil
		}}
	}
	var bootWAN, bootVPN atomic.Int32
	paths := map[string]filtercmd.NativeDNSPath{"isp": path(normal, "192.0.2.1", &bootWAN), "vpn": path(vpn, "192.0.2.2", &bootVPN)}
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	a, b, c := filepath.Join(dir, "intent"), filepath.Join(dir, "catalog"), filepath.Join(dir, "inventory")
	original := "VWARD_DOH_INTENT_V1\t1\nfirst\ts1\tauto\nsecond\ts1\tauto\n"
	save := func(p, s string) {
		t.Helper()
		if e := os.WriteFile(p, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	save(a, original)
	save(b, "VWARD_DOH_CATALOG_V1\t1\ns1\thttps://example.com/dns-query\n")
	save(c, `{"schema":1,"services":[{"id":"first","domains":["one.test"]},{"id":"second","domains":["two.test"]}]}`)
	cfg := &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}
	build := func() (*filtercmd.ServicePlan, []filtercmd.NativeServiceScope, error) {
		return filtercmd.OpenRoutedIntentServicePlan(a, b, c, []string{"two.test"}, paths, cfg)
	}
	first, scopes, e := build()
	if e != nil || len(scopes) != 2 || scopes[0].Exit != "isp" || scopes[1].Exit != "vpn" || bootWAN.Load() != 1 || bootVPN.Load() != 1 {
		t.Fatal(e, scopes, bootWAN.Load(), bootVPN.Load())
	}
	defer first.Close()
	selection, e := filtercmd.CurrentIntentDigest(a, b, c)
	if e != nil || selection != first.Selection() {
		t.Fatal("durable selection mismatch")
	}
	ordinaryWAN, ordinaryVPN := &testUpstream{}, &testUpstream{}
	native := nativeFrontObservation{State: "observed", ConfigSHA: strings.Repeat("a", 64), OrdinaryDevice: "wan0", VPNDevice: "tun0", VPNTunnel: "OpkgTun0", Zones: []string{"two.test"}}
	old := &frontDispatch{native: native, normalUp: ordinaryWAN, vpnUp: ordinaryVPN, expires: time.Now().Add(time.Minute)}
	active := &frontDispatch{native: native, plan: first, selection: selection, normalUp: ordinaryWAN, vpnUp: ordinaryVPN, mixedRoutes: map[string]bool{"first": false, "second": true}, statusDevice: "wan0", statusIndex: 4, mixedVPNDevice: "tun0", mixedVPNIndex: 5, expires: time.Now().Add(time.Minute), nativeChecked: time.Now()}
	allow := func(string) bool { return true }
	active.fallback = prepareFrontDoHFallback(active, old, allow)
	if active.fallback == nil || !active.fallback.origin["first"] || !active.fallback.origin["second"] {
		t.Fatal("per-service origin not admitted")
	}
	key := frontOriginKey(active, frontOwner{"LAN", "Profile"}, "stamp", "boot")
	if e = saveFrontOrigin(dir, key, active.fallback.origin, time.Now()); e != nil {
		t.Fatal(e)
	}
	cp := *active
	cp.mixedVPNIndex++
	if ids, _ := readFrontOrigin(dir, frontOriginKey(&cp, frontOwner{"LAN", "Profile"}, "stamp", "boot"), time.Now()); len(ids) != 0 {
		t.Fatal("changed VPN identity lent origin")
	}
	l := &frontLive{}
	l.swap(active)
	fc := &globalFilterController{state: globalFilterState{generation: "manual"}}
	listener, e := newFrontProxy(0, l, fc, "")
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = listener.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer listener.Shutdown(ctx)
	ask := func(name, want string) {
		t.Helper()
		for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
			for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
				m, _, e := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(name, qt), listener.Addr(proto).String())
				if e != nil || m == nil {
					t.Fatal(e, m)
				}
				if want == "fail" {
					if m.Rcode != dns.RcodeServerFailure || len(m.Answer) != 0 {
						t.Fatal(name, m)
					}
					continue
				}
				if m.Rcode != dns.RcodeSuccess {
					t.Fatal(name, m)
				}
				if want == "ordinary" {
					continue
				}
				if len(m.Answer) != 1 {
					t.Fatal(name, m)
				}
				if qt == dns.TypeA && m.Answer[0].(*dns.A).A.String() != "192.0.2."+want || qt == dns.TypeAAAA && m.Answer[0].(*dns.AAAA).AAAA.String() != "2001:db8::"+want {
					t.Fatal(name, m)
				}
			}
		}
	}
	ask("one.test.", "1")
	ask("two.test.", "2")
	normal.failed.Store(true)
	vBefore := vpn.calls.Load()
	ask("one.test.", "fail")
	if vpn.calls.Load() != vBefore {
		t.Fatal("failed ISP contacted VPN")
	}
	ask("two.test.", "2")
	// Equal address answers can never be used to infer which service used
	// which exit. Here the two transport counters remain distinct; native
	// packet routing is not inferred, nor is either shared IP moved.
	normal.failed.Store(false)
	normal.shared.Store(true)
	vpn.shared.Store(true)
	n0, v0 := normal.calls.Load(), vpn.calls.Load()
	ask("one.test.", "9")
	if normal.calls.Load() != n0+4 || vpn.calls.Load() != v0 {
		t.Fatal("same IP contaminated ISP pool")
	}
	ask("two.test.", "9")
	if normal.calls.Load() != n0+4 || vpn.calls.Load() != v0+4 {
		t.Fatal("same IP contaminated VPN pool")
	}
	normal.shared.Store(false)
	vpn.shared.Store(false)
	normal.failed.Store(true)
	// Three spaced hard failures; only the affected service receives its own
	// ordinary resolver, while the other endpoint continues answering TLS.
	base := time.Now()
	for i := 0; i < 6; i++ {
		id, on, lease := active.fallback.sample(active, base.Add(time.Duration(i)*31*time.Second), allow, func() bool { return true })
		l.mu.Lock()
		applyFrontDoHFallback(active, id, on, lease)
		l.mu.Unlock()
	}
	ow, ov := ordinaryWAN.exchanges.Load(), ordinaryVPN.exchanges.Load()
	ask("one.test.", "ordinary")
	if ordinaryWAN.exchanges.Load() != ow+4 || ordinaryVPN.exchanges.Load() != ov {
		t.Fatal("ordinary path cross leak")
	}
	ask("two.test.", "2")
	receipt, ok := buildFrontDoHReport(active, frontOwner{"LAN", "Profile"}, "stamp", "wan0", 4, time.Now())
	if !ok || receipt.ScopeExits["first"] != "isp" || receipt.ScopeExits["second"] != "vpn" || !validateFrontDoHReport(receipt, frontOwner{"LAN", "Profile"}, selection, "stamp", time.Now().Unix()) {
		t.Fatal("mixed report invalid", receipt, ok)
	}
	receipt.ScopeExits["first"] = "vpn"
	if validateFrontDoHReport(receipt, frontOwner{"LAN", "Profile"}, selection, "stamp", time.Now().Unix()) {
		t.Fatal("false mixed egress report")
	}
	// A restart rebuilds each pool but carries no counters, and the changed
	// native topology never lends the old receipt to another service.
	restarted, _, e := build()
	if e != nil {
		t.Fatal(e)
	}
	defer restarted.Close()
	rd := *active
	rd.plan = restarted
	rd.fallback = nil
	if e = admitFrontSelection(&rd, nil, true, dir, key, allow, func() bool { return true }); e != nil || rd.fallback == nil || len(rd.fallback.states) > 0 {
		t.Fatal("restart", e)
	}
	normal.failed.Store(false)
	for i := 6; i < 12; i++ {
		id, on, lease := active.fallback.sample(active, base.Add(time.Duration(i)*31*time.Second), allow, func() bool { return true })
		l.mu.Lock()
		applyFrontDoHFallback(active, id, on, lease)
		l.mu.Unlock()
	}
	ask("one.test.", "1")
	ask("two.test.", "2")
	// A single mixed service or parent/child overlap is not an admissible
	// whole service. Reject before contacting either bootstrap.
	bw, bv := bootWAN.Load(), bootVPN.Load()
	for _, zones := range [][]string{{"api.one.test", "two.test"}, {"two.test", "*bad"}} {
		if candidate, _, e := filtercmd.OpenRoutedIntentServicePlan(a, b, c, zones, paths, cfg); e == nil || candidate != nil {
			t.Fatal("ambiguous native scope admitted")
		}
	}
	if bootWAN.Load() != bw || bootVPN.Load() != bv {
		t.Fatal("invalid scopes contacted bootstrap")
	}
	// Candidate rejected before publication when one scoped bootstrap fails or
	// the saved generation changes; old complete selection remains callable.
	broken := map[string]filtercmd.NativeDNSPath{"isp": paths["isp"], "vpn": {Dial: paths["vpn"].Dial, Bootstrap: func(string) (netip.Addr, error) { return netip.Addr{}, errors.New("offline") }}}
	if candidate, _, e := filtercmd.OpenRoutedIntentServicePlan(a, b, c, native.Zones, broken, cfg); e == nil || candidate != nil {
		t.Fatal("partial candidate installed")
	}
	mut := paths["vpn"]
	mut.Bootstrap = func(s string) (netip.Addr, error) {
		save(a, strings.Replace(original, "\t1\n", "\t2\n", 1))
		return netip.MustParseAddr("192.0.2.2"), nil
	}
	broken["vpn"] = mut
	if candidate, _, e := filtercmd.OpenRoutedIntentServicePlan(a, b, c, native.Zones, broken, cfg); e == nil || candidate != nil {
		t.Fatal("stale candidate installed")
	}
	save(a, original)
	ask("one.test.", "1")
	ask("two.test.", "2")
	// Native transition in the opposite direction remains explicitly held:
	// healthy TLS on a different exit is not packet proof or a route write.
	changed := strings.Replace(original, "first\ts1\tauto", "first\ts1\tvpn", 1)
	save(a, changed)
	op, _, e := build()
	if e != nil {
		t.Fatal(e)
	}
	defer op.Close()
	other := *active
	other.plan = op
	other.selection = op.Selection()
	other.fallback = prepareFrontDoHFallback(&other, old, allow)
	if other.fallback == nil || other.fallback.origin["first"] || !other.fallback.origin["second"] {
		t.Fatal("opposite-exit mode borrowed origin")
	}
	normal.failed.Store(true)
	ow, ov = ordinaryWAN.exchanges.Load(), ordinaryVPN.exchanges.Load()
	for i := 0; i < 6; i++ {
		id, on, lease := other.fallback.sample(&other, base.Add(time.Duration(i)*31*time.Second), allow, func() bool { return true })
		applyFrontDoHFallback(&other, id, on, lease)
	}
	if other.fallback.observed["first"].state != "cross_exit_hold" || ordinaryWAN.exchanges.Load() != ow || ordinaryVPN.exchanges.Load() != ov {
		t.Fatal("unproven native cross exit active", other.fallback.observed)
	}
	if ordinary, err := op.ExchangeEffective(new(dns.Msg).SetQuestion("one.test.", dns.TypeA)); err == nil || ordinary != nil {
		t.Fatal("cross-exit leaked selected traffic")
	}
	if healthy, err := op.ExchangeEffective(new(dns.Msg).SetQuestion("two.test.", dns.TypeA)); err != nil || healthy == nil || healthy.Rcode != dns.RcodeSuccess {
		t.Fatal("held service broke independent VPN service")
	}

}
