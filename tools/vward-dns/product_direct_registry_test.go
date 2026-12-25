package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtermeter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

const registryExample = `{"schema":2,"segment":"Bridge0","interface":"br0","address":"192.168.9.1","prefix":"192.168.9.0/24","identities":[{"id":11,"mac":"02:00:00:00:00:11"},{"id":22,"mac":"02:00:00:00:00:22"}],"relays":["192.168.9.4"]}`

var registryAddr = netip.MustParseAddr("192.168.9.1")
var registryPrefix = netip.MustParsePrefix("192.168.9.0/24")

func TestApprovedRegistryNativeRegistrationAndDHCPRenewal(t *testing.T) {
	r, e := parseDirectOwnerRegistry([]byte(registryExample), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	h := func(mac, ip string, active, registered bool) inventoryHost {
		return inventoryHost{MAC: mac, IP: ip, Active: active, Registered: registered}
	}
	rows := []inventoryHost{h("02:00:00:00:00:11", "192.168.9.2", true, true), h("02:00:00:00:00:22", "192.168.9.3", true, true), h("02:00:00:00:00:33", "192.168.9.5", true, true)}
	peers := map[netip.Addr]string{netip.MustParseAddr("192.168.9.2"): "02:00:00:00:00:11", netip.MustParseAddr("192.168.9.3"): "02:00:00:00:00:22", netip.MustParseAddr("192.168.9.5"): "02:00:00:00:00:33"}
	clients := registryClients(r, registryPrefix, registryAddr, rows, peers)
	if len(clients) != 2 || clients[netip.MustParseAddr("192.168.9.2")].id != 11 || clients[netip.MustParseAddr("192.168.9.3")].id != 22 {
		t.Fatal(clients)
	}
	rows[0].IP = "192.168.9.6"
	peers[netip.MustParseAddr("192.168.9.6")] = "02:00:00:00:00:11"
	renewed := registryClients(r, registryPrefix, registryAddr, rows, peers)
	if len(renewed) != 2 || renewed[netip.MustParseAddr("192.168.9.6")].id != 11 || renewed[netip.MustParseAddr("192.168.9.2")].id != 0 {
		t.Fatal(renewed)
	}
	for _, change := range []func([]inventoryHost, map[netip.Addr]string) []inventoryHost{
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost { x[0].Registered = false; return x },
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost { x[0].Active = false; return x },
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost {
			p[netip.MustParseAddr(x[0].IP)] = "02:00:00:00:00:22"
			return x
		},
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost {
			return append(x, h(x[0].MAC, "192.168.9.7", false, false))
		},
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost {
			return append(x, h("02:00:00:00:00:44", x[0].IP, true, true))
		},
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost {
			x[0].IP = "192.168.9.4"
			p[netip.MustParseAddr(x[0].IP)] = x[0].MAC
			return x
		}, // relay
		func(x []inventoryHost, p map[netip.Addr]string) []inventoryHost {
			x[0].IP = "192.168.10.2"
			p[netip.MustParseAddr(x[0].IP)] = x[0].MAC
			return x
		},
	} {
		c := append([]inventoryHost(nil), rows...)
		pm := map[netip.Addr]string{}
		for a, m := range peers {
			pm[a] = m
		}
		got := registryClients(r, registryPrefix, registryAddr, change(c, pm), pm)
		for _, row := range got {
			if row.id == 11 {
				t.Fatal("unverified client kept identity", got)
			}
		}
	}
}

func TestRegistryRejectsInvalidOrTransfer(t *testing.T) {
	if _, e := parseDirectOwnerRegistry([]byte(registryExample), netip.MustParsePrefix("192.168.9.0/25"), registryAddr); e == nil {
		t.Fatal("changed LAN prefix reused old scope")
	}
	r, e := parseDirectOwnerRegistry([]byte(registryExample), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	for _, bad := range []string{
		strings.Replace(registryExample, `"id":22`, `"id":11`, 1),
		strings.Replace(registryExample, "02:00:00:00:00:22", "02:00:00:00:00:11", 1),
		strings.Replace(registryExample, `"schema":2`, `"schema":1`, 1),
		strings.Replace(registryExample, `"schema":2`, `"schema":2,"unknown":true`, 1),
		strings.Replace(registryExample, `"schema":2`, `"schema":2,"Schema":2`, 1),
		strings.Replace(registryExample, "192.168.9.1", "192.168.9.255", 1),
		strings.Replace(registryExample, "192.168.9.4", "192.168.10.4", 1),
	} {
		if _, e := parseDirectOwnerRegistry([]byte(bad), registryPrefix, registryAddr); e == nil {
			t.Fatal("accepted", bad)
		}
	}
	changed, e := parseDirectOwnerRegistry([]byte(strings.Replace(registryExample, "02:00:00:00:00:22", "02:00:00:00:00:23", 1)), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	if registryExtends(r, changed) {
		t.Fatal("UID transfer permitted")
	}
	extended, e := parseDirectOwnerRegistry([]byte(strings.Replace(registryExample, `{"id":22,"mac":"02:00:00:00:00:22"}]`, `{"id":22,"mac":"02:00:00:00:00:22"},{"id":33,"mac":"02:00:00:00:00:33"}]`, 1)), registryPrefix, registryAddr)
	if e != nil || !registryExtends(r, extended) {
		t.Fatal("append refused", e)
	}
	if registryExtends(extended, r) {
		t.Fatal("removal silently reuses registry UID")
	}
}

func TestRegistryLeaseAndStableScope(t *testing.T) {
	now := time.Now()
	r, e := parseDirectOwnerRegistry([]byte(registryExample), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	old := netip.MustParseAddr("192.168.9.2")
	fresh := netip.MustParseAddr("192.168.9.6")
	clients := map[netip.Addr]directClient{old: {11, "02:00:00:00:00:11"}}
	fail := false
	observer := func(context.Context, *directOwnerRegistry, netip.Prefix, netip.Addr) (map[netip.Addr]directClient, error) {
		if fail {
			return nil, fmt.Errorf("native unavailable")
		}
		return clients, nil
	}
	live := &directRegistryLive{registry: r, prefix: registryPrefix, address: registryAddr, observe: observer}
	if e = live.refresh(context.Background(), now); e != nil {
		t.Fatal(e)
	}
	d := &directInventory{hash: sha256.Sum256([]byte(registryExample)), all: true, registry: live}
	original := directInventoryDigest(d, nil, true)
	if !digestOK(original) || directProfileIdentity(d, nil, true, 11) != original || directProfileIdentity(d, nil, true, 33) != "" {
		t.Fatal(original)
	}
	if snap := live.state.Load(); !snap.expires.After(now) || snap.clients[old].id != 11 {
		t.Fatal(snap)
	}
	clients = map[netip.Addr]directClient{fresh: {11, "02:00:00:00:00:11"}}
	if e = live.refresh(context.Background(), now.Add(time.Minute)); e != nil {
		t.Fatal(e)
	}
	if snap := live.state.Load(); snap.clients[old].id != 0 || snap.clients[fresh].id != 11 {
		t.Fatal(snap)
	}
	if directInventoryDigest(d, nil, true) != original || directProfileIdentity(d, nil, true, filtermeter.ID(11)) != original {
		t.Fatal("renewal changed profile scope")
	}
	fail = true
	if e = live.refresh(context.Background(), now.Add(2*time.Minute)); e == nil {
		t.Fatal("unavailable source renewed")
	}
	if snap := live.state.Load(); len(snap.clients) != 0 || snap.expires.After(now.Add(2*time.Minute)) {
		t.Fatal("stale attribution remained", snap)
	}
}

func TestRegistryEnrollmentDurableCAS(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	clients := map[netip.Addr]directClient{netip.MustParseAddr("192.168.9.2"): {11, "02:00:00:00:00:11"}, netip.MustParseAddr("192.168.9.3"): {22, "02:00:00:00:00:22"}}
	calls := 0
	failSecond := false
	observer := func(context.Context, *directOwnerRegistry, netip.Prefix, netip.Addr) (map[netip.Addr]directClient, error) {
		calls++
		if failSecond && calls == 2 {
			return nil, fmt.Errorf("readback unavailable")
		}
		return clients, nil
	}
	if e := os.Mkdir(filepath.Join(dir, "bad"), 0700); e != nil {
		t.Fatal(e)
	}
	badDir := filepath.Join(dir, "bad")
	failSecond = true
	if _, e := enrollDirectRegistry(context.Background(), badDir, "none", []byte(registryExample), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("missing second native proof enrolled")
	}
	if _, e := os.Lstat(filepath.Join(badDir, "DIRECT-REGISTRY")); !os.IsNotExist(e) {
		t.Fatal("failed enrollment created live file", e)
	}
	calls = 0
	failSecond = false
	first, e := enrollDirectRegistry(context.Background(), dir, "none", []byte(registryExample), registryPrefix, registryAddr, observer)
	if e != nil || !digestOK(first) || calls != 2 {
		t.Fatal(first, e, calls)
	}
	path := filepath.Join(dir, "DIRECT-REGISTRY")
	raw, e := readDirectFile(path)
	if e != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != first {
		t.Fatal(e)
	}
	if _, e = enrollDirectRegistry(context.Background(), dir, "none", []byte(registryExample), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("stale create accepted")
	}
	// Existing approved UID can be offline, but every newly added ID needs
	// both native proofs. Old identity cannot be repointed to another MAC.
	changed := strings.Replace(registryExample, "02:00:00:00:00:22", "02:00:00:00:00:23", 1)
	clients[netip.MustParseAddr("192.168.9.3")] = directClient{22, "02:00:00:00:00:23"}
	if _, e = enrollDirectRegistry(context.Background(), dir, first, []byte(changed), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("durable UID transferred")
	}
	extended := strings.Replace(registryExample, `{"id":22,"mac":"02:00:00:00:00:22"}]`, `{"id":22,"mac":"02:00:00:00:00:22"},{"id":33,"mac":"02:00:00:00:00:33"}]`, 1)
	clients = map[netip.Addr]directClient{}
	if _, e = enrollDirectRegistry(context.Background(), dir, first, []byte(extended), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("unobserved new device enrolled")
	}
	clients[netip.MustParseAddr("192.168.9.6")] = directClient{33, "02:00:00:00:00:33"}
	next, e := enrollDirectRegistry(context.Background(), dir, first, []byte(extended), registryPrefix, registryAddr, observer)
	if e != nil || next == first || !digestOK(next) {
		t.Fatal(next, e)
	}
	if _, e = enrollDirectRegistry(context.Background(), dir, first, []byte(extended), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("stale extend accepted")
	}
	raw, e = readDirectFile(path)
	if e != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != next {
		t.Fatal("wrong durable readback", e)
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	if _, e = enrollDirectRegistry(context.Background(), dir, next, []byte(extended), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("lost registry silently replaced")
	}
	foreign := filepath.Join(dir, "foreign")
	if e = os.WriteFile(foreign, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(foreign, path); e != nil {
		t.Fatal(e)
	}
	if _, e = enrollDirectRegistry(context.Background(), dir, next, []byte(extended), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("symlinked registry replaced")
	}
	if got, e := os.ReadFile(foreign); e != nil || !bytes.Equal(got, raw) {
		t.Fatal("foreign file changed", e)
	}
	if e = os.Remove(path); e != nil {
		t.Fatal(e)
	}
	malformed := []byte("{broken")
	if e = os.WriteFile(path, malformed, 0600); e != nil {
		t.Fatal(e)
	}
	if _, e = enrollDirectRegistry(context.Background(), dir, fmt.Sprintf("%x", sha256.Sum256(malformed)), []byte(extended), registryPrefix, registryAddr, observer); e == nil {
		t.Fatal("malformed registry overwritten")
	}
}

func TestRegistryRefreshIsNonblockingAndBounded(t *testing.T) {
	r, e := parseDirectOwnerRegistry([]byte(registryExample), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	entered, release, done := make(chan struct{}, 1), make(chan struct{}), make(chan struct{})
	var calls atomic.Int32
	observer := func(ctx context.Context, _ *directOwnerRegistry, _ netip.Prefix, _ netip.Addr) (map[netip.Addr]directClient, error) {
		calls.Add(1)
		entered <- struct{}{}
		select {
		case <-release:
			close(done)
			return map[netip.Addr]directClient{}, nil
		case <-ctx.Done():
			return nil, ctx.Err()
		}
	}
	l := &directRegistryLive{registry: r, prefix: registryPrefix, address: registryAddr, observe: observer}
	now := time.Now()
	old := &directRegistrySnapshot{clients: map[netip.Addr]directClient{netip.MustParseAddr("192.168.9.2"): {11, "02:00:00:00:00:11"}}, refreshAt: now.Add(-time.Second), expires: now.Add(time.Second)}
	l.state.Store(old)
	returned := make(chan *directRegistrySnapshot, 1)
	go func() { returned <- l.current(now) }()
	select {
	case got := <-returned:
		if got != old {
			t.Fatal(got)
		}
	case <-time.After(time.Second):
		t.Fatal("DNS caller blocked on native RCI")
	}
	<-entered
	for i := 0; i < 32; i++ {
		if got := l.current(now.Add(2 * time.Second)); got != nil {
			t.Fatal("expired identity returned", got)
		}
	}
	if calls.Load() != 1 {
		t.Fatal("duplicate refresh", calls.Load())
	}
	close(release)
	<-done
	until := time.Now().Add(time.Second)
	for l.state.Load() == old && time.Now().Before(until) {
		time.Sleep(time.Millisecond)
	}
	if l.state.Load() == old || len(l.state.Load().clients) != 0 {
		t.Fatal("old mapping persisted after fresh observation")
	}
}

func TestRegistryVendorProfilePersistsAfterRenewAndRestart(t *testing.T) {
	r, e := parseDirectOwnerRegistry([]byte(registryExample), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	feeds := []filterpack.Feed{}
	for _, v := range []struct{ id, content string }{{"hagezi-light", "||base.example.org^\n"}, {"native.oppo-realme", "||vendor.example.org^\n"}} {
		feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: v.id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(v.content))), Date: "2026-12-24", Bytes: len(v.content)}, Read: strings.NewReader(v.content)})
	}
	b := filterpack.Budget{RAMMiB: 512, Available: 512 << 20, FreeDisk: 512 << 20}
	raw, e := filterpack.Build(feeds, b)
	if e != nil {
		t.Fatal(e)
	}
	store := metricsTestDir(t)
	gen, e := filterpack.Publish(store, "none", raw, b)
	if e != nil {
		t.Fatal(e)
	}
	intent, e := filterpack.SetIntent(store, "none", "on", gen, b)
	if e != nil {
		t.Fatal(e)
	}
	hash := sha256.Sum256([]byte(registryExample))
	old := &directInventory{hash: hash, all: true, registry: &directRegistryLive{registry: r}, clients: map[netip.Addr]directClient{netip.MustParseAddr("192.168.9.2"): {11, "02:00:00:00:00:11"}}}
	scope := directProfileIdentity(old, nil, true, 11)
	if _, e = filterpack.SetDeviceProfile(store, "none", intent.Revision, gen, scope, 11, "native.oppo-realme", b); e != nil {
		t.Fatal(e)
	}
	packed, e := filterpack.Read(bytes.NewReader(raw), len(raw), b)
	if e != nil {
		t.Fatal(e)
	}
	// DHCP renewal and a process restart parse the same durable bytes, and
	// current live address proof changes only the address map, not scope.
	restart := &directInventory{hash: hash, all: true, registry: &directRegistryLive{registry: r}, clients: map[netip.Addr]directClient{netip.MustParseAddr("192.168.9.6"): {11, "02:00:00:00:00:11"}}}
	rt := &filterRuntime{store: store, inventoryDigest: directProfileIdentity(restart, nil, true, 11)}
	rt.setPacked(packed, nil, gen)
	if rt.inventoryDigest != scope || !rt.policyFor(11).BlocksQuery("vendor.example.org") || rt.policyFor(0).BlocksQuery("vendor.example.org") || !rt.policyFor(0).BlocksQuery("base.example.org") {
		t.Fatal("renewal lost vendor or assigned to unknown")
	}
	// Different approved MAC under same UID must never inherit the old binding.
	changedRaw := strings.Replace(registryExample, "02:00:00:00:00:11", "02:00:00:00:00:99", 1)
	changed, e := parseDirectOwnerRegistry([]byte(changedRaw), registryPrefix, registryAddr)
	if e != nil {
		t.Fatal(e)
	}
	other := &directInventory{hash: sha256.Sum256([]byte(changedRaw)), all: true, registry: &directRegistryLive{registry: changed}}
	rt = &filterRuntime{store: store, inventoryDigest: directProfileIdentity(other, nil, true, 11)}
	rt.setPacked(packed, nil, gen)
	if rt.inventoryDigest == scope || rt.policyFor(11).BlocksQuery("vendor.example.org") {
		t.Fatal("different device inherited vendor")
	}
}

func TestRegistryNativeSnapshotRejectsDiagnosticEnvelope(t *testing.T) {
	good := []byte(`{"host":[{"mac":"02:00:00:00:00:11","ip":"192.168.9.2","registered":true,"active":true}]}`)
	rows, e := parseRegistryNativeHosts(good)
	if e != nil || len(rows) != 1 || !rows[0].Registered {
		t.Fatal(rows, e)
	}
	for _, bad := range []string{
		`{"host":[],"status":[{"status":"error"}]}`,
		`{"hosts":[],"error":"partial response"}`,
		`{"hosts":[],"Warning":"stale snapshot"}`,
		`{"host":[],"Hosts":[]}`,
		`{"host":[],"HOST":[]}`,
	} {
		if _, e := parseRegistryNativeHosts([]byte(bad)); e == nil {
			t.Fatal("diagnostic/ambiguous native snapshot", bad)
		}
	}
}
