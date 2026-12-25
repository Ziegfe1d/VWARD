//go:build linux && vward_direct_namespace

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
)

// Run only inside the existing disposable privileged direct namespace lab.
// The native RCI schema is modeled by a real loopback HTTP server; producer,
// local interface/ARP reads, durable enrollment, registry lease, filters,
// client sockets and metrics are actual implementation entrypoints.
func testRegistryRenewalNamespace(t *testing.T, router netip.Addr, iface, pid, ns, src, mac string) {
	t.Helper()
	ctx := context.Background()
	here, e := os.Readlink("/proc/self/ns/net")
	if e != nil || here == os.Getenv("VWARD_DIRECT_PARENT_NS") || os.Geteuid() != 0 || ns == here {
		t.Fatal("not a disposable privileged namespace")
	}
	prefix, e := directLocalPrefix(iface, router)
	if e != nil {
		t.Fatal(e)
	}
	var hotspot atomic.Value
	hotspot.Store(src)
	var diagnostic atomic.Bool
	nativeHTTP := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		if r.Method != "GET" {
			w.WriteHeader(405)
			return
		}
		switch r.URL.Path {
		case "/rci/show/interface/system-name":
			if r.URL.Query().Get("name") != "Bridge0" {
				w.WriteHeader(400)
				return
			}
			_ = json.NewEncoder(w).Encode(iface)
		case "/rci/show/interface":
			if r.URL.Query().Get("name") != "Bridge0" {
				w.WriteHeader(400)
				return
			}
			_, _ = w.Write([]byte(`{"state":"up","link":"up","security-level":"private"}`))
		case "/rci/show/ip/hotspot":
			if diagnostic.Load() {
				_, _ = w.Write([]byte(`{"host":[],"status":[{"status":"error"}]}`))
				return
			}
			_ = json.NewEncoder(w).Encode(map[string]any{"host": []inventoryHost{{MAC: mac, IP: hotspot.Load().(string), Registered: true, Active: true}}})
		default:
			w.WriteHeader(404)
		}
	})
	// Actual fixed local native endpoint, safe only in this blank isolated NS.
	httpListener, e := net.Listen("tcp4", "127.0.0.1:79")
	if e != nil {
		t.Fatal(e)
	}
	httpServer := &http.Server{Handler: nativeHTTP, ReadHeaderTimeout: time.Second}
	go httpServer.Serve(httpListener)
	defer httpServer.Close()
	dir := metricsTestDir(t)
	raw := []byte(fmt.Sprintf(`{"schema":2,"segment":"Bridge0","interface":%q,"address":%q,"prefix":%q,"identities":[{"id":11,"mac":%q}],"relays":[]}`, iface, router.String(), prefix.String(), mac))
	digest, e := enrollDirectRegistry(ctx, dir, "none", raw, prefix, router, observeDirectRegistry)
	if e != nil || !digestOK(digest) {
		t.Fatal(digest, e)
	}
	path := filepath.Join(dir, filterpack.DirectRegistryFile)
	inventory, e := readPinnedDirectInventoryMode(path, router, true)
	if e != nil {
		t.Fatal(e)
	}
	if inventory.registry == nil {
		t.Fatal("registry producer bypassed")
	}
	scope := directProfileIdentity(inventory, nil, true, 11)
	if !digestOK(scope) {
		t.Fatal(scope)
	}
	b := filterpack.Budget{RAMMiB: 512, Available: 512 << 20, FreeDisk: 512 << 20}
	var feeds []filterpack.Feed
	for _, v := range []struct{ id, content string }{{"hagezi-light", "||base.example.org^\n"}, {"native.oppo-realme", "||vendor.example.org^\n"}} {
		feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: v.id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(v.content))), Date: "2026-12-24", Bytes: len(v.content)}, Read: strings.NewReader(v.content)})
	}
	packedBytes, e := filterpack.Build(feeds, b)
	if e != nil {
		t.Fatal(e)
	}
	gen, e := filterpack.Publish(dir, "none", packedBytes, b)
	if e != nil {
		t.Fatal(e)
	}
	intent, e := filterpack.SetIntent(dir, "none", "on", gen, b)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = filterpack.SetDeviceProfile(dir, "none", intent.Revision, gen, scope, 11, "native.oppo-realme", b); e != nil {
		t.Fatal(e)
	}
	packed, e := filterpack.Read(bytes.NewReader(packedBytes), len(packedBytes), b)
	if e != nil {
		t.Fatal(e)
	}
	runtime := &filterRuntime{store: dir, inventoryDigest: scope}
	runtime.setPacked(packed, nil, gen)
	f := &globalFilterController{state: globalFilterState{generation: gen, rules: runtime.policy(), live: runtime}}
	l, e := net.Listen("tcp4", "127.0.0.1:0")
	if e != nil {
		t.Fatal(e)
	}
	u, e := net.ListenPacket("udp4", l.Addr().String())
	if e != nil {
		t.Fatal(e)
	}
	var nativeCalls atomic.Int32
	h := dns.HandlerFunc(func(w dns.ResponseWriter, q *dns.Msg) {
		nativeCalls.Add(1)
		r := new(dns.Msg).SetReply(q)
		rr, _ := dns.NewRR(q.Question[0].Name + " 60 IN AAAA 2001:db8::1")
		r.Answer = []dns.RR{rr}
		_ = w.WriteMsg(r)
	})
	ready := make(chan struct{}, 2)
	us := &dns.Server{PacketConn: u, Handler: h, NotifyStartedFunc: func() { ready <- struct{}{} }}
	ts := &dns.Server{Listener: l, Handler: h, NotifyStartedFunc: func() { ready <- struct{}{} }}
	go us.ActivateAndServe()
	go ts.ActivateAndServe()
	<-ready
	<-ready
	defer us.Shutdown()
	defer ts.Shutdown()
	meter := filtermeter.New(64)
	backend := &stockIngressPath{endpoint: l.Addr().String(), owner: func() bool { return true }, admission: func() string { return strings.Repeat("a", 64) }}
	ingress, e := newStockIngressProxy(router, netip.Addr{}, 0, iface, inventory.peer, backend, f, "", meter)
	if e != nil {
		t.Fatal(e)
	}
	if e = ingress.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer ingress.Shutdown(ctx)
	exe, e := os.Executable()
	if e != nil {
		t.Fatal(e)
	}
	ask := func(source string, proto proxy.Proto, want int) {
		t.Helper()
		cmd := exec.Command("nsenter", "-t", pid, "-n", exe, "-test.run=^TestDirectNamespaceClient$", "-test.v")
		cmd.Env = append(os.Environ(), "VWARD_DIRECT_CLIENT=1", "VWARD_DIRECT_CLIENT_NS="+ns, "VWARD_DIRECT_NAME=vendor.example.org.", "VWARD_DIRECT_SRC="+source, "VWARD_DIRECT_PROTO="+string(proto), "VWARD_DIRECT_DST="+ingress.Addr(proto).String(), "VWARD_DIRECT_WANT="+fmt.Sprint(want))
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(string(out), e)
		}
	}
	ask(src, proxy.ProtoUDP, dns.RcodeNameError)
	// Real DHCP-like secondary address on the same approved client MAC.
	alias := router.Next().Next().Next().Next().Next().Next().Next().Next()
	if !prefix.Contains(alias) || alias.String() == src {
		t.Fatal("invalid fixture alias", alias)
	}
	cli := func(args ...string) {
		t.Helper()
		cmd := exec.Command("nsenter", append([]string{"-t", pid, "-n"}, args...)...)
		if out, e := cmd.CombinedOutput(); e != nil {
			t.Fatal(string(out), e)
		}
	}
	cli("ip", "addr", "add", fmt.Sprintf("%s/%d", alias, prefix.Bits()), "dev", "vwardpeer")
	defer cli("ip", "addr", "del", fmt.Sprintf("%s/%d", alias, prefix.Bits()), "dev", "vwardpeer")
	cli("ping", "-I", alias.String(), "-c", "1", "-W", "2", router.String())
	hotspot.Store(alias.String())
	ask(alias.String(), proxy.ProtoTCP, dns.RcodeSuccess) // before native lease refresh, unknown gets base
	renew := func() {
		t.Helper()
		readyBy := time.Now().Add(time.Second)
		for inventory.registry.refreshing.Load() && time.Now().Before(readyBy) {
			time.Sleep(time.Millisecond)
		}
		if inventory.registry.refreshing.Load() {
			t.Fatal("previous registry refresh not finished")
		}
		old := inventory.registry.state.Load()
		next := *old
		next.refreshAt = time.Now().Add(-time.Second)
		inventory.registry.state.Store(&next)
		_ = inventory.registry.current(time.Now())
		deadline := time.Now().Add(5 * time.Second)
		for inventory.registry.state.Load() == &next && time.Now().Before(deadline) {
			time.Sleep(10 * time.Millisecond)
		}
		if inventory.registry.state.Load() == &next {
			t.Fatal("registry refresh did not finish")
		}
	}
	renew()
	if got := inventory.registry.state.Load().clients[alias]; got.id != 11 || directProfileIdentity(inventory, nil, true, 11) != scope {
		t.Fatal("renewal changed identity", got)
	}
	ask(alias.String(), proxy.ProtoTCP, dns.RcodeNameError)
	ask(src, proxy.ProtoUDP, dns.RcodeSuccess)
	diagnostic.Store(true)
	renew()
	if len(inventory.registry.state.Load().clients) != 0 {
		t.Fatal("diagnostic native snapshot kept attribution")
	}
	ask(alias.String(), proxy.ProtoUDP, dns.RcodeSuccess)
	// Missing private registry cannot silently recreate enrollment.
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	inventory.mu.Lock()
	inventory.checked = time.Time{}
	inventory.mu.Unlock()
	ask(alias.String(), proxy.ProtoTCP, dns.RcodeRefused)
	if nativeCalls.Load() != 3 {
		t.Fatal("native requests", nativeCalls.Load())
	}
	token, _ := newReceiptToken()
	metrics, e := newStockIngressMetricsProxy(meter, f, token)
	if e != nil {
		t.Fatal(e)
	}
	if e = metrics.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer metrics.Shutdown(ctx)
	md := metricsTestDir(t)
	release, e := publishReceipt(md, metrics.Addr(proxy.ProtoUDP).String(), token)
	if e != nil {
		t.Fatal(e)
	}
	defer release()
	m, e := readReport(md)
	if e != nil || m.Total != 5 || m.Blocked != 2 || m.UnknownTotal != 3 || m.UnknownBlocked != 0 || len(m.Devices) != 1 || m.Devices[0] != (deviceMetrics{11, 2, 2}) {
		t.Fatal(m, e)
	}
}
