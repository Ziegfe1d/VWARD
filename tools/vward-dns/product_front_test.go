package main

import (
	"context"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestStockFrontColdCorruptOptionalFilterKeepsBoundRoutes(t *testing.T) {
	dir := t.TempDir()
	// A non-directory filter store is never an acceptable generation.
	store := filepath.Join(dir, "bad")
	if err := os.WriteFile(store, []byte("unverified"), 0600); err != nil {
		t.Fatal(err)
	}
	filter := newStockFrontFilter(store)
	if filter.snapshot().rules != nil || filter.stockReason() != "optional_filter_unavailable" {
		t.Fatal("filter falsely active or unreported")
	}
	a, b := &productAdUpstream{}, &productAdUpstream{}
	custom := func(u upstream.Upstream) *proxy.CustomUpstreamConfig {
		return proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
	}
	live := &frontLive{}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(a), vpn: custom(b), expires: time.Now().Add(time.Minute)})
	token, _ := newReceiptToken()
	p, e := newFrontProxy(0, live, filter, token)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ask := func(want int) {
		for _, name := range []string{"plain.test.", "a.vpn.test."} {
			for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
				r, _, err := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(name, dns.TypeA), p.Addr(proto).String())
				if err != nil || r == nil || r.Rcode != want {
					t.Fatal(name, proto, r, err)
				}
			}
		}
	}
	ask(dns.RcodeSuccess)
	if a.calls.Load() != 2 || b.calls.Load() != 2 {
		t.Fatal("ordinary or protected path changed")
	}
	live.hold()
	ask(dns.RcodeServerFailure)
	if a.calls.Load() != 2 || b.calls.Load() != 2 {
		t.Fatal("unverified route forwarded")
	}
	if err := os.Remove(store); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(store, 0700); err != nil {
		t.Fatal(err)
	}
	if err := filter.refresh(); err != nil || filter.stockReason() != "native_profile_read_only_client_unverified" {
		t.Fatal(err, filter.stockReason())
	}
}
func TestStockFrontAtomicTopologyAndLease(t *testing.T) {
	oldNormal, oldVPN, newNormal, newVPN := &productAdUpstream{}, &productAdUpstream{}, &productAdUpstream{}, &productAdUpstream{}
	makeDispatch := func(a, b upstream.Upstream, z string) *frontDispatch {
		return &frontDispatch{native: nativeFrontObservation{State: "observed", Ordinary: "8.8.8.8:53", OrdinaryServers: []string{"8.8.8.8:53"}, OrdinaryDevice: "wan0", VPNDevice: "tun0", VPNTunnel: "OpkgTun0", Zones: []string{z}}, selection: "none", ordinary: proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{a}}, false, 0, false), vpn: proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{b}}, false, 0, false), expires: time.Now().Add(time.Minute)}
	}
	l := &frontLive{}
	old := makeDispatch(oldNormal, oldVPN, "vpn.test")
	l.swap(old)
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.other.test\n"))
	filter := &globalFilterController{state: globalFilterState{rules: rules, generation: "manual"}}
	token, _ := newReceiptToken()
	p, e := newFrontProxy(0, l, filter, token)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	defer func() { l.routes.close() }()
	ask := func(name string, want int) {
		for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
			r, _, e := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(name, dns.TypeA), p.Addr(proto).String())
			if e != nil || r == nil || r.Rcode != want {
				t.Fatal(name, r, e)
			}
		}
	}
	ask("ads.other.test.", dns.RcodeNameError)
	ask("plain.other.test.", dns.RcodeSuccess)
	ask("first.vpn.test.", dns.RcodeSuccess)
	if oldNormal.calls.Load() != 2 || oldVPN.calls.Load() != 2 {
		t.Fatal("wrong first dispatch")
	}
	fresh := old.native
	fresh.ConfigSHA = strings.Repeat("a", 64)
	if !l.renew(fresh, "none") || l.routes != old {
		t.Fatal("unchanged reobservation restarted topology")
	}
	// Before admitting a changed full policy, no request may fall back.
	l.hold()
	ask("first.vpn.test.", dns.RcodeServerFailure)
	ask("plain.other.test.", dns.RcodeServerFailure)
	if oldNormal.calls.Load() != 2 || oldVPN.calls.Load() != 2 {
		t.Fatal("hold forwarded a query")
	}
	next := makeDispatch(newNormal, newVPN, "other.test")
	l.swap(next)
	ask("plain.other.test.", dns.RcodeSuccess)
	ask("first.vpn.test.", dns.RcodeSuccess)
	ask("ads.other.test.", dns.RcodeNameError)
	if newNormal.calls.Load() != 2 || newVPN.calls.Load() != 2 {
		t.Fatal("fresh topology not applied")
	}
	filter.replace(globalFilterState{generation: "off"})
	ask("ads.other.test.", dns.RcodeSuccess)
	if newVPN.calls.Load() != 4 {
		t.Fatal("filter off changed protected path")
	}
	l.mu.Lock()
	next.expires = time.Now().Add(-time.Second)
	l.mu.Unlock()
	ask("plain.other.test.", dns.RcodeServerFailure)
	if newVPN.calls.Load() != 4 {
		t.Fatal("expired route forwarded")
	}
}
func TestStockFrontIntentEmptyAndMalformed(t *testing.T) {
	for _, raw := range []string{"", "VWARD_DOH_INTENT_V1\t1", "VWARD_DOH_INTENT_V1\t0\n", "VWARD_DOH_INTENT_V1\t01\n", "VWARD_DOH_INTENT_V1\t1\nservice\ts1\tauto\n", "VWARD_DOH_INTENT_V1\t1\n\n"} {
		if frontNoBindings([]byte(raw)) {
			t.Fatal("false empty", raw)
		}
	}
	if !frontNoBindings([]byte("VWARD_DOH_INTENT_V1\t1\n")) {
		t.Fatal("explicit empty not admitted")
	}
}

func TestStockFrontDualSamePathAdmission(t *testing.T) {
	p := nativeFrontObservation{Ordinary: "89.207.216.1:53", OrdinaryServers: []string{"89.207.216.1:53", "95.131.144.199:53"}}
	var checked []string
	v, e := verifiedFrontOrdinary(p, nil, func(u upstream.Upstream) bool { checked = append(checked, u.Address()); return true })
	if e != nil || len(v) != 2 || len(checked) != 2 || checked[0] != p.OrdinaryServers[0] || checked[1] != p.OrdinaryServers[1] {
		t.Fatal(v, checked, e)
	}
	checked = nil
	v, e = verifiedFrontOrdinary(p, nil, func(u upstream.Upstream) bool { checked = append(checked, u.Address()); return len(checked) == 1 })
	if v != nil || e == nil || len(checked) != 2 {
		t.Fatal("unverified secondary admitted", v, e)
	}
	p.OrdinaryServers[1] = p.Ordinary
	if validFrontOrdinary(p) {
		t.Fatal("duplicate admitted")
	}
}

func TestStockFrontUpdateLock(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runtime")
	if e := frontUpdateCheckDir(dir); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	f, e := os.OpenFile(filepath.Join(dir, "listener.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer f.Close()
	if e = frontUpdateCheckDir(dir); e != nil {
		t.Fatal(e)
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e == nil {
		t.Fatal("active listener permitted incompatible update")
	}
	if e = unix.Flock(int(f.Fd()), unix.LOCK_UN); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e != nil {
		t.Fatal(e)
	}
	if e = os.Remove(filepath.Join(dir, "listener.lock")); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("/dev/null", filepath.Join(dir, "listener.lock")); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e == nil {
		t.Fatal("unverified lock accepted")
	}
}

func TestStockFrontDoHFallbackIncludesSecondProvider(t *testing.T) {
	a := nativeFrontObservation{State: "observed", ConfigSHA: strings.Repeat("a", 64), Ordinary: "89.207.216.1:53", OrdinaryServers: []string{"89.207.216.1:53", "95.131.144.199:53"}, OrdinaryDevice: "wan0", Zones: []string{}}
	b := a
	b.OrdinaryServers = []string{"89.207.216.1:53", "1.1.1.1:53"}
	if !frontSameNative(a, a) || frontSameNative(a, b) {
		t.Fatal("provider DHCP topology changed but old DoH fallback admission remains valid")
	}
}

func TestStockFrontMetricsHoldAndRelayAttribution(t *testing.T) {
	a, b := &productAdUpstream{}, &productAdUpstream{}
	custom := func(u upstream.Upstream) *proxy.CustomUpstreamConfig {
		return proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false)
	}
	live := &frontLive{}
	live.swap(&frontDispatch{native: nativeFrontObservation{Zones: []string{"vpn.test"}}, selection: "none", ordinary: custom(a), vpn: custom(b), expires: time.Now().Add(time.Minute)})
	rules, _ := dnsfilter.Parse(strings.NewReader("block suffix ads.example.test\nblock exact ads.vpn.test\nallow exact safe.ads.example.test\n"))
	filter := &globalFilterController{state: globalFilterState{rules: rules, generation: "manual"}}
	token, _ := newReceiptToken()
	p, e := newFrontProxy(0, live, filter, token)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ask := func(proto proxy.Proto, q *dns.Msg, want int) *dns.Msg {
		t.Helper()
		r, _, e := (&dns.Client{Net: string(proto), Timeout: time.Second}).Exchange(q, p.Addr(proto).String())
		if e != nil || r == nil || r.Rcode != want {
			t.Fatal(q.Question, r, e)
		}
		return r
	}
	for _, proto := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			for _, name := range []string{"ads.example.test.", "ads.vpn.test.", "alias.example.test.", "safe.ads.example.test.", "ordinary.test.", "x.vpn.test."} {
				q := new(dns.Msg).SetQuestion(name, qt)
				q.SetEdns0(1232, false)
				q.IsEdns0().Option = append(q.IsEdns0().Option, &dns.EDNS0_SUBNET{Code: dns.EDNS0SUBNET, Family: 1, SourceNetmask: 24, Address: []byte{192, 0, 2, 9}})
				want := dns.RcodeSuccess
				if name == "ads.example.test." || name == "ads.vpn.test." || name == "alias.example.test." {
					want = dns.RcodeNameError
				}
				ask(proto, q, want)
			}
		}
	}
	check := func(enabled bool) {
		r := ask(proxy.ProtoTCP, new(dns.Msg).SetQuestion(token+"."+filterStatsName, dns.TypeTXT), dns.RcodeSuccess)
		stats, e := parseScopedOrGlobalStats(r.Answer[0].(*dns.TXT).Txt)
		if e != nil || stats.Identity != "unverified" || stats.Enabled != enabled || stats.Total != 24 || stats.Blocked != 12 || stats.UnknownTotal != 24 || stats.UnknownBlocked != 12 || len(stats.Devices) != 0 {
			t.Fatalf("%+v %v", stats, e)
		}
	}
	check(true)
	live.hold()
	ask(proxy.ProtoUDP, new(dns.Msg).SetQuestion("x.vpn.test.", dns.TypeA), dns.RcodeServerFailure)
	check(true)
	filter.replace(globalFilterState{generation: "off"})
	check(false)
}

func TestStockFrontUpdateLockChecksSeparatePreview(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "runtime")
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	preview, e := os.OpenFile(filepath.Join(dir, "preview.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer preview.Close()
	if e = unix.Flock(int(preview.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e == nil {
		t.Error("active preview lock ignored when listener lock absent")
	}
	listener, e := os.OpenFile(filepath.Join(dir, "listener.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if e != nil {
		t.Fatal(e)
	}
	defer listener.Close()
	if e = unix.Flock(int(listener.Fd()), unix.LOCK_EX|unix.LOCK_NB); e != nil {
		t.Fatal("preview prevented separate production lock", e)
	}
	if e = unix.Flock(int(listener.Fd()), unix.LOCK_UN); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e == nil {
		t.Error("active preview lock ignored with unlocked listener")
	}
	if e = unix.Flock(int(preview.Fd()), unix.LOCK_UN); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e != nil {
		t.Fatal("idle locks block updater", e)
	}
	if e = os.Remove(filepath.Join(dir, "preview.lock")); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink("/dev/null", filepath.Join(dir, "preview.lock")); e != nil {
		t.Fatal(e)
	}
	if e = frontUpdateCheckDir(dir); e == nil {
		t.Fatal("unverified preview lock accepted")
	}
}
