package main

import (
	"context"
	"net"
	"slices"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

func TestCoveredServiceStillChecksConfiguredDNS(t *testing.T) {
	catalog, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		host, group, id string
	}{
		{"youtubei.googleapis.com", "domain-list25", "youtube.com"},
		{"i.ytimg.com", "domain-list25", "youtube.com"},
		{"www.instagram.com", "domain-list17", "instagram.com"},
		{"www.example.org", "OwnerList", ""},
	} {
		res := adaptive.Result{Host: tc.host, Outcome: adaptive.Skip, Why: ownerListReason + tc.group}
		var checked string
		checkDNS := func(h string) { checked = h }
		for _, mode := range []struct {
			perDomain bool
			index     *adaptive.ServiceCatalog
			want      string
		}{
			{false, catalog, tc.id},
			{false, nil, ""},
			{true, catalog, ""},
		} {
			checked = ""
			id, reason, handled := routeCapturedEvidence(res, mode.perDomain, mode.index, checkDNS)
			if checked != tc.host || id != mode.want || reason != "" || !handled {
				t.Fatalf("%s: DNS=%q service=%q reason=%q handled=%v", tc.host, checked, id, reason, handled)
			}
		}
	}
}

func TestServiceCoverageDoesNotConsumeNewMembershipEvidence(t *testing.T) {
	const service = "youtube.com"
	covered := adaptive.Result{Host: "a.googlevideo.com", Outcome: adaptive.Skip, Why: ownerListReason + "domain-list25"}
	key := memberObservationKey(service, covered)
	covered.Host = "b.googlevideo.com"
	if memberObservationKey(service, covered) != key {
		t.Fatal("covered subdomains repeated the same full configuration read")
	}
	covered.Why = ownerListReason + "other"
	if memberObservationKey(service, covered) == key {
		t.Fatal("a different group reused the previous group's check")
	}
	newMember := adaptive.Result{Host: "a.googlevideo.com", Outcome: adaptive.Add}
	if memberObservationKey(service, newMember) == key {
		t.Fatal("a coverage observation suppressed new membership evidence")
	}
	catalog, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	checkDNS := func(host string) { t.Fatalf("unconfigured name %s used configured DNS", host) }
	id, _, handled := routeCapturedEvidence(newMember, false, catalog, checkDNS)
	if id != service || !handled {
		t.Fatalf("new membership: service=%q handled=%v", id, handled)
	}
	newMember.Host = "unlisted.example.org"
	id, _, handled = routeCapturedEvidence(newMember, false, catalog, checkDNS)
	if id != "" || handled {
		t.Fatalf("uncatalogued name did not reach AdaptiveAuto: service=%q handled=%v", id, handled)
	}
}

type vivaResolver struct{}

func (vivaResolver) NameMissing(_ context.Context, host string) bool {
	return host != "telegram.org"
}

func (vivaResolver) Probe(context.Context, string, string) adaptive.ProbeResult {
	return adaptive.ProbeResult{Verdict: adaptive.Unknown}
}

func (vivaResolver) LookupVia(_ context.Context, _ string, dev string) []net.IP {
	if dev != "opkgtun0" {
		return nil
	}
	return []net.IP{net.IPv4(192, 0, 2, 1)}
}

func (vivaResolver) ProbeAt(context.Context, string, string, []net.IP) adaptive.ProbeResult {
	return adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
}

func TestVivaConfiguredRoutesRestoreDNSOnlyOnVPN(t *testing.T) {
	catalog, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	cfg := adaptive.DefaultConfig()
	cfg.DNSAuto, cfg.TunnelDev = true, "opkgtun0"
	cfg.DNSBlock = func() bool { return true }
	engine := adaptive.New(cfg, vivaResolver{})
	model := ndm.ParseRunning(`object-group fqdn domain-list25
 include youtube.com
 include youtubei.googleapis.com
 include ytimg.com
 include googlevideo.com
!
object-group fqdn domain-list17
 include instagram.com
 include cdninstagram.com
!
object-group fqdn domain-list11
 include brawlstarsgame.com
!
object-group fqdn domain-list27
 include telegram.org
!
object-group fqdn Direct
 include example.org
!
dns-proxy
 route object-group domain-list25 OpkgTun0 auto
 route object-group domain-list17 OpkgTun0 auto
 route object-group domain-list11 OpkgTun0 auto
 route object-group domain-list27 OpkgTun0 auto
!
`)
	engine.SetConfig(model)
	ctx := context.Background()
	want := []string{"brawlstarsgame.com", "i.ytimg.com", "redirector.googlevideo.com", "www.instagram.com", "youtubei.googleapis.com"}
	for _, host := range append(slices.Clone(want), "telegram.org", "example.org") {
		res := engine.Check(ctx, host)
		if res.Outcome != adaptive.Skip {
			t.Fatalf("configured route for %s was lost: %+v", host, res)
		}
		routeCapturedEvidence(res, false, catalog, func(h string) { engine.CheckConfiguredDNS(ctx, h) })
	}
	if got := engine.DNSAutoTargets(&adaptive.Owned{}); !slices.Equal(got, want) {
		t.Fatalf("DNS recovery targets = %v, want %v", got, want)
	}
}
