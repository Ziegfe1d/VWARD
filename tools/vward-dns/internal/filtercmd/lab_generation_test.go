//go:build linux && vward_doh_lab

package filtercmd

import (
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

const labTestCatalog = "VWARD_DOH_CATALOG_V1\t2\ns1\thttps://first.example:8443/private1/dns-query\ns2\thttps://second.example:8444/private2/dns-query\n"
const labTestInventory = `{"schema":1,"services":{"alpha.example":["alpha.example","media.alpha.test"],"beta.example":["beta.example"]},"bootstraps":{"s1":"127.0.0.1","s2":"::1"}}`

type labTestUpstream struct {
	id    string
	fails *bool
}

func (u labTestUpstream) Address() string { return u.id }
func (u labTestUpstream) Close() error    { return nil }
func (u labTestUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	if *u.fails && u.id == "s2" {
		return nil, fmt.Errorf("offline")
	}
	r := new(dns.Msg).SetReply(q)
	typ, ip := "A", "192.0.2.9"
	if q.Question[0].Qtype == dns.TypeAAAA {
		typ, ip = "AAAA", "2001:db8::9"
	}
	a, _ := dns.NewRR(fmt.Sprintf("%s 15 IN %s %s", q.Question[0].Name, typ, ip))
	r.Answer = []dns.RR{a}
	return r, nil
}

func TestLabGenerationCASRollback(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	catalog, inventory := filepath.Join(dir, "catalog"), filepath.Join(dir, "inventory")
	for p, body := range map[string]string{catalog: labTestCatalog, inventory: labTestInventory} {
		if err := os.WriteFile(p, []byte(body), 0600); err != nil {
			t.Fatal(err)
		}
	}
	fail := false
	makeUpstream := func(id string, _ *url.URL, _ netip.Addr) (upstream.Upstream, error) {
		return labTestUpstream{id, &fail}, nil
	}
	g, err := openLabGeneration(dir, catalog, inventory, makeUpstream)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { g.close() }()
	initial := g.status()
	if !initial.OK || initial.Generation != 0 || len(initial.Bindings) != 0 || initial.CatalogRevision != 2 {
		t.Fatalf("bad initial: %+v", initial)
	}
	req := labCommand{Op: "bind", Service: "alpha.example", Server: "s1", Mode: "auto", Token: initial.Token, CatalogRevision: 2}
	got := g.apply(req)
	if !got.OK || got.Generation != 1 || got.Bindings["alpha.example"].Mode != "auto" || g.current.selectFor("a.media.alpha.test.") == nil {
		t.Fatalf("single not live: %+v", got)
	}
	if replay := g.apply(req); replay.Error != "stale_generation" {
		t.Fatalf("accepted replay: %+v", replay)
	}
	old, _ := os.ReadFile(filepath.Join(dir, "generation.json"))
	req = labCommand{Op: "bind-all", Server: "s2", Mode: "wait", Token: got.Token, CatalogRevision: 2}
	if bad := g.apply(req); bad.Error != "confirmation_required" {
		t.Fatalf("bulk without confirmation: %+v", bad)
	}
	req.Confirm = true
	fail = true
	if bad := g.apply(req); bad.Error != "upstream_unverified" {
		t.Fatalf("bulk false success: %+v", bad)
	}
	now, _ := os.ReadFile(filepath.Join(dir, "generation.json"))
	if string(now) != string(old) || g.status().Token != got.Token || g.current.selectFor("beta.example.") != nil {
		t.Fatal("failed generation changed active readback")
	}
	fail = false
	both := g.apply(req)
	if !both.OK || both.Generation != 2 || len(both.Bindings) != 2 || both.Bindings["beta.example"].Mode != "wait" {
		t.Fatalf("bulk not atomic: %+v", both)
	}
	if second, e := openLabGeneration(dir, catalog, inventory, makeUpstream); e == nil {
		second.close()
		t.Fatal("second supervisor accepted ownership")
	}
	g.close()
	g, err = openLabGeneration(dir, catalog, inventory, makeUpstream)
	if err != nil {
		t.Fatal(err)
	}
	if now := g.status(); !now.OK || now.Token != both.Token || g.current.selectFor("beta.example.") == nil {
		t.Fatalf("restart did not read persisted generation: %+v", now)
	}
	if err = os.WriteFile(catalog, []byte(labTestCatalog+"s3\thttps://other.example/dns-query\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if refused := g.status(); refused.Error != "catalog_unverified" {
		t.Fatalf("inconsistent readback not refused: %+v", refused)
	}
}
