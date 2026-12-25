package filtercmd

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCompileSavedIntent(t *testing.T) {
	catalog := []byte("VWARD_DOH_CATALOG_V1\t2\ns1\thttps://a.example/private/dns-query\ns2\thttps://b.example/private/dns-query\n")
	intents := []byte("VWARD_DOH_INTENT_V1\t5\nfirst\ts1\tauto\nsecond\ts2\twait\n")
	inventory := []byte(`{"schema":1,"services":[{"id":"first","domains":["one.test","api.one.test"]},{"id":"second","domains":["two.test"]},{"id":"other","domains":["outside.test"]}]}`)
	calls := 0
	bootstrap := func(h string) (netip.Addr, error) { calls++; return netip.MustParseAddr("192.0.2.1"), nil }
	all := func(d string) bool { return d != "outside.test" }
	raw, err := compileSavedIntent(intents, catalog, inventory, all, bootstrap)
	if err != nil {
		t.Fatal(err)
	}
	var plan serviceMapDocument
	if json.Unmarshal(raw, &plan) != nil || len(plan.Bindings) != 2 || len(plan.Servers) != 2 || calls != 2 || plan.Bindings[0].Mode != "auto" || plan.Bindings[1].Mode != "wait" || len(plan.Bindings[0].Domains) != 2 {
		t.Fatalf("invalid selected plan: %+v calls %d", plan, calls)
	}
	for _, tc := range []struct {
		intent, catalog, inventory []byte
		eligible                   func(string) bool
	}{
		{intents, catalog, inventory, func(d string) bool { return d == "one.test" }},
		{intents, catalog, []byte(strings.ReplaceAll(string(inventory), "outside.test", "one.test")), all},
		{[]byte(strings.ReplaceAll(string(intents), "first\ts1\tauto", "first\ts3\tauto")), catalog, inventory, all},
		{[]byte(strings.ReplaceAll(string(intents), "second\ts2\twait", "second\ts2\tthrough")), catalog, inventory, all},
	} {
		calls = 0
		if _, err = compileSavedIntent(tc.intent, tc.catalog, tc.inventory, tc.eligible, bootstrap); err == nil || calls != 0 {
			t.Fatalf("partial/foreign/malformed intent contacted bootstrap: %v %d", err, calls)
		}
	}
}

func TestSavedIntentSameHostSeparatePaths(t *testing.T) {
	catalog := []byte("VWARD_DOH_CATALOG_V1\t2\ns1\thttps://a.example/one\ns2\thttps://a.example/two\n")
	intents := []byte("VWARD_DOH_INTENT_V1\t5\nfirst\ts1\tauto\nsecond\ts2\tisp\n")
	inventory := []byte(`{"schema":1,"services":[{"id":"first","domains":["one.test"]},{"id":"second","domains":["two.test"]}]}`)
	calls := 0
	raw, e := compileSavedIntent(intents, catalog, inventory, func(string) bool { return true }, func(host string) (netip.Addr, error) {
		calls++
		if host != "a.example" {
			t.Fatal(host)
		}
		return netip.MustParseAddr("192.0.2.1"), nil
	})
	var doc serviceMapDocument
	if e != nil || json.Unmarshal(raw, &doc) != nil || calls != 1 || len(doc.Servers) != 2 || doc.Servers[0].URL == doc.Servers[1].URL || doc.Servers[0].Bootstrap != doc.Servers[1].Bootstrap {
		t.Fatalf("same host paths collapsed or re-resolved: %v %d %+v", e, calls, doc)
	}
}

func TestSavedIntentProductCatalogGPTClaude(t *testing.T) {
	inventory, e := os.ReadFile("../../../../components/console/data/services-catalog.json")
	if e != nil {
		t.Fatal(e)
	}
	catalog := []byte("VWARD_DOH_CATALOG_V1\t2\ns1\thttps://a.example/one\ns2\thttps://b.example/two\n")
	intents := []byte("VWARD_DOH_INTENT_V1\t5\nchatgpt.com\ts1\tauto\nclaude.ai\ts2\twait\n")
	raw, e := compileSavedIntent(intents, catalog, inventory, func(string) bool { return true }, func(string) (netip.Addr, error) { return netip.MustParseAddr("192.0.2.1"), nil })
	var doc serviceMapDocument
	if e != nil || json.Unmarshal(raw, &doc) != nil || len(doc.Bindings) != 2 || len(doc.Bindings[0].Domains) != 10 || len(doc.Bindings[1].Domains) != 21 {
		t.Fatalf("actual catalog plan: %v %+v", e, doc.Bindings)
	}
}

func TestSavedIntentRechecksAfterBootstrap(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "intent"), filepath.Join(dir, "catalog"), filepath.Join(dir, "inventory")
	intent := "VWARD_DOH_INTENT_V1\t5\nfirst\ts1\tauto\n"
	for path, raw := range map[string]string{a: intent, b: "VWARD_DOH_CATALOG_V1\t1\ns1\thttps://a.example/one\n", c: `{"schema":1,"services":[{"id":"first","domains":["one.test"]}]}`} {
		if e := os.WriteFile(path, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
	}
	plan, _, e := OpenIntentServicePlan(a, b, c, func(string) bool { return true }, &tls.Config{MinVersion: tls.VersionTLS12}, func(context.Context, string, string) (net.Conn, error) {
		t.Fatal("TLS opened before recheck")
		return nil, errors.New("no dial")
	}, func(string) (netip.Addr, error) {
		if e := os.WriteFile(a, []byte(strings.ReplaceAll(intent, "\t5\n", "\t6\n")), 0600); e != nil {
			t.Fatal(e)
		}
		return netip.MustParseAddr("192.0.2.1"), nil
	})
	if e == nil || plan != nil {
		t.Fatal("stale intent admitted after bootstrap")
	}
}

func TestSavedIntentNativeScopes(t *testing.T) {
	dir := t.TempDir()
	a, b, c := filepath.Join(dir, "intent"), filepath.Join(dir, "catalog"), filepath.Join(dir, "inventory")
	for p, v := range map[string]string{a: "VWARD_DOH_INTENT_V1\t1\nfirst\ts1\tauto\nsecond\ts1\tisp\nthird\ts1\twait\n", b: "VWARD_DOH_CATALOG_V1\t1\ns1\thttps://a.example/dns-query\n", c: `{"schema":1,"services":[{"id":"first","domains":["one.test","api.one.test"]},{"id":"second","domains":["two.test"]},{"id":"third","domains":["three.test","three.example"]}]}`} {
		if e := os.WriteFile(p, []byte(v), 0600); e != nil {
			t.Fatal(e)
		}
	}
	digest, scopes, e := SavedIntentNativeScopes(a, b, c, []string{"one.test", "three.test"})
	if e != nil || len(scopes) != 3 || scopes[0] != (NativeServiceScope{ID: "first", Mode: "auto", Exit: "vpn"}) || scopes[1].Exit != "isp" || scopes[2].Exit != "mixed" {
		t.Fatalf("bad independent scope: %v %+v", e, scopes)
	}
	want, e := CurrentIntentDigest(a, b, c)
	if e != nil || want != digest {
		t.Fatal("wrong selection", e)
	}
	_, scopes, e = SavedIntentNativeScopes(a, b, c, []string{"api.two.test"})
	if e != nil || scopes[1].Exit != "mixed" {
		t.Fatal("parent overlap exposed as provider", e, scopes)
	}
	if _, _, e = SavedIntentNativeScopes(a, b, c, []string{"*invalid zone"}); e == nil {
		t.Fatal("accepted invalid snapshot")
	}
}
