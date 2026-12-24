package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"net"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestDevicePolicySharesPackedGeneration(t *testing.T) {
	feeds := []filterpack.Feed{}
	for _, v := range []struct{ id, data string }{{"hagezi-light", "||base.example.org^\n"}, {"native.oppo-realme", "||oppo.example.org^\n||safe.oppo.example.org^\n"}, {"native.samsung", "||samsung.example.org^\n"}} {
		feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: v.id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(v.data))), Date: "2026-12-23", Bytes: len(v.data)}, Read: strings.NewReader(v.data)})
	}
	b := filterpack.Budget{RAMMiB: 512, Available: 512 << 20, FreeDisk: 512 << 20}
	raw, e := filterpack.Build(feeds, b)
	if e != nil {
		t.Fatal(e)
	}
	p, e := filterpack.Read(bytes.NewReader(raw), len(raw), b)
	if e != nil {
		t.Fatal(e)
	}
	manual, e := dnsfilter.Parse(strings.NewReader("allow suffix safe.oppo.example.org\n"))
	if e != nil {
		t.Fatal(e)
	}
	v, ok := p.Vendor("native.oppo-realme")
	if !ok {
		t.Fatal("vendor unavailable")
	}
	oppo := manual.WithExternal(v)
	if !oppo.BlocksQuery("base.example.org") || !oppo.BlocksQuery("oppo.example.org") || oppo.BlocksQuery("samsung.example.org") || oppo.BlocksQuery("safe.oppo.example.org") {
		t.Fatal("bad scoped rules or manual precedence")
	}
	if p.Shared().Blocks("oppo.example.org") {
		t.Fatal("vendor leaked")
	}
	if _, ok := p.Vendor("native.vivo"); ok {
		t.Fatal("unapproved vendor")
	}
}

func TestDeviceProfilesActualListeners(t *testing.T) {
	feeds := []filterpack.Feed{}
	for _, v := range []struct{ id, data string }{{"hagezi-light", "||base.example.org^\n"}, {"native.oppo-realme", "||oppo.example.org^\n||safe.oppo.example.org^\n"}, {"native.samsung", "||samsung.example.org^\n"}} {
		feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: v.id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(v.data))), Date: "2026-12-23", Bytes: len(v.data)}, Read: strings.NewReader(v.data)})
	}
	b := filterpack.Budget{RAMMiB: 512, Available: 512 << 20, FreeDisk: 512 << 20}
	raw, e := filterpack.Build(feeds, b)
	if e != nil {
		t.Fatal(e)
	}
	dir := metricsTestDir(t)
	gen, e := filterpack.Publish(dir, "none", raw, b)
	if e != nil {
		t.Fatal(e)
	}
	intent, e := filterpack.SetIntent(dir, "none", "on", gen, b)
	if e != nil {
		t.Fatal(e)
	}
	inv := fmt.Sprintf("%x", sha256.Sum256([]byte("independent test inventory")))
	bind, e := filterpack.SetDeviceProfile(dir, "none", intent.Revision, gen, inv, 11, "native.oppo-realme", b)
	if e != nil {
		t.Fatal(e)
	}
	bind, e = filterpack.SetDeviceProfile(dir, bind.Revision, intent.Revision, gen, inv, 22, "native.samsung", b)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = filterpack.SetDeviceProfile(dir, "none", intent.Revision, gen, inv, 22, "none", b); e == nil {
		t.Fatal("stale CAS accepted")
	}
	if _, e = filterpack.SetDeviceProfile(dir, bind.Revision, intent.Revision, gen, inv, 22, "native.vivo", b); e == nil {
		t.Fatal("unapproved vendor accepted")
	}
	p, e := filterpack.Read(bytes.NewReader(raw), len(raw), b)
	if e != nil {
		t.Fatal(e)
	}
	manual, e := dnsfilter.Parse(strings.NewReader("allow suffix safe.oppo.example.org\n"))
	if e != nil {
		t.Fatal(e)
	}
	live := &filterRuntime{store: dir, inventoryDigest: inv}
	live.setPacked(p, manual, gen)
	f := &globalFilterController{store: dir, inventoryDigest: inv, manual: manual}
	if e = f.activatePinned(intent.Revision, gen, b); e != nil {
		t.Fatal(e)
	}
	// The production admission adapter is tested separately; adversarially return
	// a UID even for UDP here to verify the stock listener cannot trust it.
	gate := func(a netip.Addr, transport directTransportEvidence) (bool, filtermeter.ID) {
		switch a.String() {
		case "127.0.0.3":
			return true, 11
		case "127.0.0.4":
			return true, 22
		}
		return true, 0
	}
	token, _ := newReceiptToken()
	sc, e := newProxyWithPeerPolicySource(netip.MustParseAddr("127.0.0.2"), 0, []upstream.Upstream{&productAdUpstream{}}, []string{"example.org"}, "", live.policyFor, nil, token, gate)
	if e != nil {
		t.Fatal(e)
	}
	gl, e := newGuardedGlobalProxy(netip.MustParseAddr("127.0.0.1"), 0, []upstream.Upstream{&productAdUpstream{}}, nil, nil, nil, live.policy(), token, gate, nil, f, gen)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	for _, pr := range []*proxy.Proxy{sc, gl} {
		if e = pr.Start(ctx); e != nil {
			t.Fatal(e)
		}
		defer pr.Shutdown(ctx)
	}
	check := func(pr *proxy.Proxy, ip, transport, name string, blocked bool) {
		t.Helper()
		c := &dns.Client{Net: transport, Timeout: time.Second, Dialer: &net.Dialer{}}
		proto := proxy.ProtoTCP
		if transport == "tcp" {
			c.Dialer.LocalAddr = &net.TCPAddr{IP: net.ParseIP(ip)}
		} else {
			c.Dialer.LocalAddr = &net.UDPAddr{IP: net.ParseIP(ip)}
			proto = proxy.ProtoUDP
		}
		r, _, e := c.Exchange(new(dns.Msg).SetQuestion(name+".", dns.TypeA), pr.Addr(proto).String())
		want := dns.RcodeSuccess
		if blocked {
			want = dns.RcodeNameError
		}
		if e != nil || r.Rcode != want {
			t.Fatalf("%s %s %s expected %d: %v %v", ip, transport, name, want, r, e)
		}
	}
	for _, pr := range []*proxy.Proxy{sc, gl} {
		for _, x := range []struct {
			ip, net       string
			oppo, samsung bool
		}{{"127.0.0.3", "tcp", true, false}, {"127.0.0.4", "tcp", false, true}, {"127.0.0.1", "tcp", false, false}, {"127.0.0.3", "udp", false, false}, {"127.0.0.4", "udp", false, false}} {
			check(pr, x.ip, x.net, "base.example.org", true)
			check(pr, x.ip, x.net, "oppo.example.org", x.oppo)
			check(pr, x.ip, x.net, "samsung.example.org", x.samsung)
			check(pr, x.ip, x.net, "safe.oppo.example.org", false)
		}
	}
	bind, e = filterpack.SetDeviceProfile(dir, bind.Revision, intent.Revision, gen, inv, 11, "none", b)
	if e != nil {
		t.Fatal(e)
	}
	live.refreshDeviceBindings()
	if e = f.refresh(); e != nil {
		t.Fatal(e)
	}
	for _, pr := range []*proxy.Proxy{sc, gl} {
		check(pr, "127.0.0.3", "tcp", "oppo.example.org", false)
		check(pr, "127.0.0.4", "tcp", "samsung.example.org", true)
	}
	stale := &filterRuntime{store: dir, inventoryDigest: gen}
	stale.setPacked(p, manual, gen)
	if stale.policyFor(22).BlocksQuery("samsung.example.org") {
		t.Fatal("stale identity received vendor rules")
	}
	_, e = filterpack.SetIntent(dir, intent.Revision, "off", "none", b)
	if e != nil {
		t.Fatal(e)
	}
	live.refreshDeviceBindings()
	if e = f.refresh(); e != nil {
		t.Fatal(e)
	}
	check(sc, "127.0.0.4", "tcp", "samsung.example.org", false)
	check(gl, "127.0.0.4", "tcp", "samsung.example.org", false)
	check(gl, "127.0.0.4", "tcp", "base.example.org", false)
}
