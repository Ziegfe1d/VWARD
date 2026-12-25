package adaptive

import (
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"slices"
	"testing"
)

func TestExplicitVPNRetainsRequiredRussianServiceDependency(t *testing.T) {
	c, err := NewServiceCatalog([]CatalogService{{ID: "video", Domains: []string{"example.ru", "video.example.org"}}})
	if err != nil {
		t.Fatal(err)
	}
	in := ServicePolicyInput{Service: "video", Policy: ServiceManualVPN, Dependencies: []ServiceDependency{{Host: "example.ru", Required: true}, {Host: "video.example.org", Required: true}}}
	got, err := c.Decide(in)
	if err != nil || got.Incomplete || len(got.Domains) != 2 {
		t.Fatalf("explicit VPN scope: %+v %v", got, err)
	}
	in.Policy = ServiceAutomaticVPN
	got, err = c.Decide(in)
	if err != nil || !got.Incomplete {
		t.Fatalf("automatic cannot capture RU: %+v %v", got, err)
	}
	if c.ServiceForHost("example.ru") != "" {
		t.Fatal("RU unexpectedly became automatic candidate")
	}
	m := ndm.ParseRunning("interface OpkgTun0\n!\nobject-group fqdn Video\n include video.example.org\n!\nobject-group fqdn VwardRUWAN\n include ru\n exclude example.ru\n!\ndns-proxy\n route object-group Video OpkgTun0 auto reject\n route object-group VwardRUWAN PPPoE0\n!\n")
	target, err := c.serviceMemberTarget(m, "video", "example.ru", "OpkgTun0", manualExclusiveScope, func(*ndm.Model, string) bool { return false })
	if err != nil || target.Group != "Video" || target.Covered {
		t.Fatalf("explicit protected selection: %+v %v", target, err)
	}
	m.Groups["VwardRUWAN"].Exclude = nil
	if _, err := c.serviceMemberTarget(m, "video", "example.ru", "OpkgTun0", manualExclusiveScope, func(*ndm.Model, string) bool { return false }); err == nil {
		t.Fatal("conflicting RU WAN scope must HOLD")
	}
}

func TestExplicitVPNCommitScopeWithExistingRUWAN(t *testing.T) {
	c, err := NewServiceCatalog([]CatalogService{{ID: "video", Domains: []string{"example.ru", "video.example.org"}}})
	if err != nil {
		t.Fatal(err)
	}
	in := ServicePolicyInput{Service: "video", Policy: ServiceManualVPN, Dependencies: []ServiceDependency{{Host: "example.ru", Required: true}, {Host: "video.example.org", Required: true}}}
	decision, err := c.Decide(in)
	if err != nil || decision.Incomplete {
		t.Fatal(err, decision)
	}
	for _, allow := range []bool{false, true} {
		cfg := "interface OpkgTun0\n!\nobject-group fqdn Video\n include video.example.org\n!\nobject-group fqdn VwardRUWAN\n include ru\n"
		if allow {
			cfg += " exclude example.ru\n"
		}
		cfg += "!\ndns-proxy\n route object-group Video OpkgTun0 auto reject\n route object-group VwardRUWAN PPPoE0\n!\n"
		r := &modelRouter{m: ndm.ParseRunning(cfg)}
		before := r.m.Fingerprint("group:VwardRUWAN") + r.m.Fingerprint("route:VwardRUWAN")
		err := c.CommitServiceScope(r, &journal.Journal{Dir: t.TempDir()}, "ru-scope", "video", "OpkgTun0", decision, func(*ndm.Model, MemberTarget) error { return nil }, func(*ndm.Model, *ndm.Model, string) error { return nil })
		if !allow {
			if err == nil || len(r.batches) != 0 {
				t.Fatal("overlapping native WAN scope wrote", err, r.batches)
			}
			continue
		}
		if err != nil || !slices.Contains(r.m.Groups["Video"].Include, "example.ru") {
			t.Fatal("manual VPN scope not applied", err, r.batches)
		}
		if before != r.m.Fingerprint("group:VwardRUWAN")+r.m.Fingerprint("route:VwardRUWAN") {
			t.Fatal("WAN group changed")
		}
	}
}

func TestExplicitVPNDoesNotClaimSharedCDNOrForeignService(t *testing.T) {
	c, err := NewServiceCatalog([]CatalogService{
		{ID: "video", Domains: []string{"example.ru", "shared.cloudfront.net", "common.example.ru"}},
		{ID: "other", Domains: []string{"common.example.ru"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	in := ServicePolicyInput{Service: "video", Policy: ServiceManualVPN, Dependencies: []ServiceDependency{{Host: "example.ru", Required: true}, {Host: "common.example.ru", Required: true}, {Host: "shared.cloudfront.net", Required: true}}}
	got, err := c.Decide(in)
	if err != nil || !got.Incomplete || !slices.Contains(got.Unresolved, "common.example.ru") || !slices.Contains(got.Unresolved, "shared.cloudfront.net") {
		t.Fatal("ambiguous/shared scope must hold", got, err)
	}
}
