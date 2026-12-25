package main

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func TestDirectProfileScopeMatchesListener(t *testing.T) {
	now := time.Now()
	inv := func(addr, pfx, peer, mac string, id int) *directInventory {
		raw := fmt.Sprintf(`{"interface":"br0","expires":%d,"clients":[{"id":%d,"address":"%s","mac":"%s"}],"relays":[]}`, now.Add(time.Hour).Unix(), id, peer, mac)
		d, e := parseDirectInventory([]byte(raw), netip.MustParsePrefix(pfx), netip.MustParseAddr(addr), now)
		if e != nil {
			t.Fatal(e)
		}
		return d
	}
	a := inv("192.168.9.1", "192.168.9.0/24", "192.168.9.2", "02:00:00:00:00:01", 11)
	b := inv("fd00:9::1", "fd00:9::/64", "fd00:9::2", "02:00:00:00:00:01", 11)
	wrong := inv("fd00:9::1", "fd00:9::/64", "fd00:9::2", "02:00:00:00:00:02", 11)
	digests := map[string]bool{}
	for _, v := range []struct {
		b   *directInventory
		all bool
	}{{nil, false}, {b, false}, {nil, true}, {b, true}} {
		d := directInventoryDigest(a, v.b, v.all)
		if !digestOK(d) || digests[d] || directProfileIdentity(a, v.b, v.all, 11) != d || directProfileIdentity(a, v.b, v.all, 22) != "" {
			t.Fatal("scope mismatch", d)
		}
		digests[d] = true
	}
	if directProfileIdentity(a, wrong, true, 11) != "" || directProfileIdentity(a, wrong, false, 11) != "" {
		t.Fatal("conflicting pair admitted")
	}
	// Commit real persisted profile intent for the composite scope. Each family
	// requires its own live MAC evidence before selecting the same vendor policy.
	data := []struct{ id, content string }{{"hagezi-light", "||base.example.org^\n"}, {"native.oppo-realme", "||vendor.example.org^\n"}}
	var feeds []filterpack.Feed
	for _, f := range data {
		feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: f.id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(f.content))), Date: "2026-12-24", Bytes: len(f.content)}, Read: strings.NewReader(f.content)})
	}
	budget := filterpack.Budget{RAMMiB: 512, Available: 512 << 20, FreeDisk: 512 << 20}
	raw, e := filterpack.Build(feeds, budget)
	if e != nil {
		t.Fatal(e)
	}
	dir := metricsTestDir(t)
	gen, e := filterpack.Publish(dir, "none", raw, budget)
	if e != nil {
		t.Fatal(e)
	}
	intent, e := filterpack.SetIntent(dir, "none", "on", gen, budget)
	if e != nil {
		t.Fatal(e)
	}
	scope := directProfileIdentity(a, b, true, 11)
	if _, e = filterpack.SetDeviceProfile(dir, "none", intent.Revision, strings.Repeat("0", 64), scope, 11, "native.oppo-realme", budget); e == nil {
		t.Fatal("stale generation")
	}
	if _, e = filterpack.SetDeviceProfile(dir, "none", intent.Revision, gen, scope, 11, "native.oppo-realme", budget); e != nil {
		t.Fatal(e)
	}
	packed, e := filterpack.Read(bytes.NewReader(raw), len(raw), budget)
	if e != nil {
		t.Fatal(e)
	}
	manual, _ := dnsfilter.Parse(strings.NewReader(""))
	live := &filterRuntime{store: dir, inventoryDigest: scope}
	live.setPacked(packed, manual, gen)
	for _, v := range []*directInventory{a, b} {
		v.all = true
		v.ifindex = 7
		v.checked = now
		v.valid = true
		v.peers = map[netip.Addr]string{}
		for peer, row := range v.clients {
			v.peers[peer] = row.mac
			ok, id := v.peer(peer, directTransportEvidence{index: 7})
			if !ok || id != 11 || !live.policyFor(id).BlocksQuery("vendor.example.org") {
				t.Fatal("family vendor not selected", peer, ok, id)
			}
			delete(v.peers, peer)
			ok, id = v.peer(peer, directTransportEvidence{index: 7})
			if !ok || id != 0 || live.policyFor(id).BlocksQuery("vendor.example.org") || !live.policyFor(id).BlocksQuery("base.example.org") {
				t.Fatal("unverified family acquired vendor or lost base", peer, ok, id)
			}
		}
	}
	stale := &filterRuntime{store: dir, inventoryDigest: directInventoryDigest(a, b, false)}
	stale.setPacked(packed, manual, gen)
	if stale.policyFor(11).BlocksQuery("vendor.example.org") {
		t.Fatal("different direct scope acquired policy")
	}

}
