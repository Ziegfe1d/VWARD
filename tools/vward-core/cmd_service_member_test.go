package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

const memberConfig = `interface OpkgTun0
!
object-group fqdn domain-list25
 description "YouTube"
 include youtube.com
 include youtubei.googleapis.com
 include googlevideo.com
 include ytimg.com
 include owner.example.org
 exclude private.youtube.com
!
object-group fqdn streaming
 include netflix.com
 include owner2.example.org
!
dns-proxy
 route object-group domain-list25 OpkgTun0 auto
 route object-group streaming OpkgTun0 auto
!
`

type memberTestRouter struct {
	serviceTestRouter
	onRead, onSend func(int, *ndm.Model)
	reads          int
	failSave       bool
	readErr        error
}

func (r *memberTestRouter) Read(areas []string) (*ndm.Model, error) {
	r.reads++
	if r.readErr != nil {
		return nil, r.readErr
	}
	if r.onRead != nil {
		r.onRead(r.reads, r.model)
	}
	return r.serviceTestRouter.Read(areas)
}

func (r *memberTestRouter) Send(cmds []string) ([]rci.Result, error) {
	out, err := r.serviceTestRouter.Send(cmds)
	if r.onSend != nil {
		r.onSend(r.sends, r.model)
	}
	if len(cmds) == 1 && cmds[0] == "system configuration save" && r.failSave {
		r.failSave = false
		return nil, fmt.Errorf("fixture save failure")
	}
	return out, err
}

func TestAutomaticServiceMember(t *testing.T) {
	index, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	const g = "domain-list25"
	for _, tc := range []struct {
		name, service, host, group, wantError string
		covered, created, optout              bool
		changeBefore, changeAfter, saveFails  bool
		extra                                 string
	}{
		{name: "Viva YouTube page", service: "youtube.com", host: "www.youtube.com", group: g, covered: true},
		{name: "Viva YouTube API", service: "youtube.com", host: "youtubei.googleapis.com", group: g, covered: true},
		{name: "Viva YouTube thumbnail", service: "youtube.com", host: "i.ytimg.com", group: g, covered: true},
		{name: "Viva YouTube media", service: "youtube.com", host: "r1---sn-example.googlevideo.com", group: g, covered: true},
		{name: "Viva media read timeout", service: "youtube.com", host: "r1---sn-example.googlevideo.com", wantError: "i/o timeout"},
		{name: "append to legacy YouTube", service: "youtube.com", host: "youtu.be", group: g},
		{name: "append to a second service", service: "netflix.com", host: "nflxvideo.net", group: "streaming"},
		{name: "create one group", service: "canva.com", host: "canva.com", created: true},
		{name: "dangling group reference", service: "canva.com", host: "canva.com", wantError: "referenced",
			extra: "ip policy custom\n object-group " + adaptive.ServiceRouteGroup("canva.com") + "\n!\n"},
		{name: "ambiguous groups", service: "youtube.com", host: "youtu.be", wantError: "conflicting groups",
			extra: "object-group fqdn other\n include youtu.be\n!\n"},
		{name: "catalogued analytics", service: "youtube.com", host: "video-analytics.google.com", wantError: "analytics"},
		{name: "catalogued shared CDN", service: "youtube.com", host: "www.gstatic.com", wantError: "shared infrastructure"},
		{name: "no name scope", service: "youtube.com", host: "cloudfront.net", wantError: "unambiguous"},
		{name: "incomplete read", service: "youtube.com", host: "youtu.be", wantError: "incomplete router configuration"},
		{name: "owner exception", service: "youtube.com", host: "private.youtube.com", wantError: "explicitly excludes"},
		{name: "owner forbids membership", service: "youtube.com", host: "youtu.be", wantError: "forbidden", optout: true},
		{name: "race before write", service: "youtube.com", host: "youtu.be", wantError: "changed", changeBefore: true},
		{name: "race after write", service: "youtube.com", host: "youtu.be", wantError: "compensated", changeAfter: true},
		{name: "save failure", service: "youtube.com", host: "youtu.be", wantError: "compensated", saveFails: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := &memberTestRouter{serviceTestRouter: serviceTestRouter{model: ndm.ParseRunning(memberConfig + tc.extra)}, failSave: tc.saveFails}
			if tc.name == "Viva media read timeout" {
				r.readErr = os.ErrDeadlineExceeded
			}
			if tc.name == "incomplete read" {
				r.model.Read["nameservers"] = false
			}
			if tc.changeBefore {
				r.onRead = func(read int, m *ndm.Model) {
					if read == 2 {
						_ = m.Apply("object-group fqdn " + g + " include concurrent.example.org")
					}
				}
			}
			if tc.changeAfter {
				r.onSend = func(send int, m *ndm.Model) {
					if send == 1 {
						_ = m.Apply("object-group fqdn " + g + " include concurrent.example.org")
						_ = m.Apply("object-group fqdn " + g + " exclude later.youtube.com")
					}
				}
			}
			j := &journal.Journal{Dir: t.TempDir()}
			paths, flags := own.Paths{Etc: t.TempDir()}, t.TempDir()
			if tc.optout {
				if err := os.Mkdir(filepath.Join(paths.Etc, "route-engine"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(paths.Etc, "route-engine/domain-lists.conf"), []byte("managed.domain-list25=0\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			req := serviceOperation{Kind: "member", Service: tc.service, Tunnel: "opkgtun0",
				Observed: adaptive.Result{Host: tc.host, Outcome: adaptive.Add}}
			target, err := applyServiceMember(r, j, "member-01", index, paths, flags, req)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) {
					t.Fatalf("want %q, got %v", tc.wantError, err)
				}
				if !tc.saveFails && !tc.changeAfter && r.sends != 0 {
					t.Fatalf("sent %d batches after refusal", r.sends)
				}
				if tc.changeAfter || tc.saveFails {
					if strings.Contains(r.model.Fingerprint("group:"+g), "include "+tc.host) {
						t.Fatal("added member was not compensated")
					}
				}
			} else {
				if err != nil || target.Create != tc.created || target.Covered != tc.covered ||
					(tc.group != "" && target.Group != tc.group) {
					t.Fatalf("target=%+v err=%v", target, err)
				}
				sends := r.sends
				repeat, err := applyServiceMember(r, j, "member-02", index, paths, flags, req)
				if err != nil || !repeat.Covered || repeat.Group != target.Group || r.sends != sends {
					t.Fatalf("repeat=%+v err=%v sends=%d before=%d", repeat, err, r.sends, sends)
				}
				if tc.created && len(r.model.RoutesOf(target.Group)) != 0 {
					t.Fatal("creating a list set a route")
				}
			}
			body := r.model.Fingerprint("group:" + g)
			if !strings.Contains(body, "include owner.example.org") || !strings.Contains(body, "exclude private.youtube.com") ||
				r.model.Fingerprint("route:"+g) != "OpkgTun0 auto" {
				t.Fatalf("lost owner state: %s", body)
			}
			if (tc.changeAfter || tc.changeBefore) && !strings.Contains(body, "include concurrent.example.org") {
				t.Fatal("lost parallel owner edit")
			}
			if tc.changeAfter && !strings.Contains(body, "exclude later.youtube.com") {
				t.Fatal("lost concurrent exclusion")
			}
		})
	}
}

func TestVivaInstagramMixedGroupExplainsRefusal(t *testing.T) {
	index, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	model := ndm.ParseRunning(`interface OpkgTun0
!
object-group fqdn domain-list17
 include instagram.com
 include facebook.com
 include facebook.net
 include cdninstagram.com
 include fbcdn.net
 include fbsbx.com
 include internalfb.com
 include fb.com
 include circlecrewpinkcrowd.com
 exclude private.instagram.com
!
dns-proxy
 route object-group domain-list17 OpkgTun0 auto
!
`)
	r := &serviceTestRouter{model: model}
	j := &journal.Journal{Dir: t.TempDir()}
	paths, flags := own.Paths{Etc: t.TempDir()}, t.TempDir()
	for _, observed := range []adaptive.Result{
		{Host: "www.instagram.com", Outcome: adaptive.Skip},
		{Host: "ig.me", Outcome: adaptive.Add},
	} {
		req := serviceOperation{Kind: "member", Service: "instagram.com", Tunnel: "opkgtun0", Observed: observed}
		_, err := applyServiceMember(r, j, "mixed", index, paths, flags, req)
		if err == nil || !strings.Contains(err.Error(), "fb.com belongs to facebook.com") {
			t.Fatalf("want actionable mixed group refusal, got %v", err)
		}
	}
	if r.sends != 0 || len(model.Groups) != 1 || model.Fingerprint("route:domain-list17") != "OpkgTun0 auto" ||
		!strings.Contains(model.Fingerprint("group:domain-list17"), "exclude private.instagram.com") {
		t.Fatal("mixed group refusal must preserve the whole configured group and route")
	}
}

func TestMemberRetirementAndEmptyCleanup(t *testing.T) {
	const service, host = "canva.com", "canva.com"
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: service, Domains: []string{host}}})
	if err != nil {
		t.Fatal(err)
	}
	j := &journal.Journal{Dir: t.TempDir()}
	paths, flags := own.Paths{Etc: t.TempDir()}, t.TempDir()
	r := &memberTestRouter{serviceTestRouter: serviceTestRouter{model: ndm.ParseRunning(memberConfig)}}
	req := serviceOperation{Kind: "member", Service: service, Tunnel: "opkgtun0",
		Observed: adaptive.Result{Host: host, Outcome: adaptive.Add}}
	target, err := applyServiceMember(r, j, "member-0010000000000000-01", index, paths, flags, req)
	if err != nil || !target.Create {
		t.Fatalf("target=%+v err=%v", target, err)
	}
	indexWithoutService, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: "youtube.com", Domains: []string{"youtube.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	ops := j.SavedMembershipOperations()
	if entry := index.RetirementCandidate(r.model, j, ops, "opkgtun0"); entry.Host != "" {
		t.Fatalf("attempted to retire active service %q", entry.Host)
	}
	item := indexWithoutService.RetirementCandidate(r.model, j, ops, "opkgtun0")
	if item.Host != host || item.Group != target.Group {
		t.Fatalf("retirement candidate=%+v", item)
	}
	now := time.Now()
	ok := adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
	unknown := adaptive.ProbeResult{Verdict: adaptive.Unknown, Why: "timeout"}
	var proof adaptive.MemberChecks
	if proof.Observe(item, now, ok) || proof.Observe(item, now.Add(5*time.Minute), unknown) ||
		proof.Observe(item, now.Add(10*time.Minute), ok) || proof.Observe(item, now.Add(15*time.Minute), ok) ||
		!proof.Observe(item, now.Add(20*time.Minute), ok) {
		t.Fatalf("unexpected evidence series: %+v", proof)
	}
	allow := func() error { return nil }
	keepClaim := func(*ndm.Model, *ndm.Model, string) error { return nil }
	if err := indexWithoutService.RetireMember(r, j, "retire-01", proof, now.Add(20*time.Minute), allow, keepClaim); err != nil {
		t.Fatal(err)
	}
	if len(r.model.Groups[target.Group].Include) != 0 {
		t.Fatal("the proven stale include was retained")
	}
	// The production reader sees a complete native snapshot, including
	// references that do not belong to dns-proxy.
	marker := r.model.Groups[target.Group].Description
	empty := fmt.Sprintf("object-group fqdn %s\n description %s\n!\n", target.Group, marker)
	r.model = ndm.ParseRunning(memberConfig + empty + "ip policy custom\n object-group " + target.Group + "\n!\n")
	if err := adaptive.PruneServiceGroup(r, j, "cleanup-referenced", target.Group, allow); err == nil {
		t.Fatal("pruned an externally referenced group")
	}
	r.model = ndm.ParseRunning(memberConfig + empty + "object-group fqdn owner-empty\n!\n")
	if err := adaptive.PruneServiceGroup(r, j, "cleanup-owner", "owner-empty", allow); err == nil {
		t.Fatal("pruned an empty owner group")
	}
	if err := adaptive.PruneServiceGroup(r, j, "cleanup-owned", target.Group, allow); err != nil {
		t.Fatal(err)
	}
	if r.model.Groups[target.Group] != nil || r.model.Groups["owner-empty"] == nil {
		t.Fatal("cleanup changed the wrong group")
	}
}

func TestServiceMemberContinuesOnlyExistingClaim(t *testing.T) {
	index, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, owned := range []bool{false, true} {
		m := ndm.ParseRunning(memberConfig)
		r := &memberTestRouter{serviceTestRouter: serviceTestRouter{model: m}}
		paths := own.Paths{Etc: t.TempDir()}
		claim := filepath.Join(paths.Etc, "services/owned/domain-list25")
		if owned {
			if err := os.MkdirAll(filepath.Dir(claim), 0700); err != nil {
				t.Fatal(err)
			}
			sig, _ := m.Signature("domain-list25")
			if err := os.WriteFile(claim, []byte(sig), 0600); err != nil {
				t.Fatal(err)
			}
		}
		req := serviceOperation{Kind: "member", Service: "youtube.com", Tunnel: "opkgtun0",
			Observed: adaptive.Result{Host: "youtu.be", Outcome: adaptive.Add}}
		if _, err := applyServiceMember(r, &journal.Journal{Dir: t.TempDir()}, "member-check-claim", index, paths, t.TempDir(), req); err != nil {
			t.Fatal(err)
		}
		if ok, why := own.Claim(paths, r.model, "domain-list25"); ok != owned {
			t.Fatalf("owned before=%t after=%t: %s", owned, ok, why)
		}
		if !owned {
			if _, err := os.Lstat(claim); !os.IsNotExist(err) {
				t.Fatalf("created a whole-group claim for a foreign list: %v", err)
			}
		}
	}
}

func TestServiceMembershipPreservesExistingExclusiveRouteProof(t *testing.T) {
	const service = "youtube.com"
	index, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	j := &journal.Journal{Dir: t.TempDir()}
	r := &memberTestRouter{serviceTestRouter: serviceTestRouter{
		model: ndm.ParseRunning("interface OpkgTun0\n!\n"),
	}}
	decision := adaptive.ServicePolicyDecision{Policy: adaptive.ServiceAutomaticVPN, RequireVPN: true,
		Domains: []string{service}}
	if _, err := adaptive.CommitServiceRoute(r, j, "verified-route", service, "OpkgTun0", decision, true); err != nil {
		t.Fatal(err)
	}
	req := serviceOperation{Kind: "member", Service: service, Tunnel: "opkgtun0",
		Observed: adaptive.Result{Host: "youtu.be", Outcome: adaptive.Add}}
	target, err := applyServiceMember(r, j, "member-after-route", index, own.Paths{Etc: t.TempDir()}, t.TempDir(), req)
	if err != nil || target.Group != adaptive.ServiceRouteGroup(service) {
		t.Fatalf("target=%+v err=%v", target, err)
	}
	if record, err := adaptive.RecoverServiceRouteOwnership(j, r.model, service); err != nil || record == nil {
		t.Fatalf("lost prior route proof: %+v %v", record, err)
	}
	if routes := r.model.RoutesOf(target.Group); len(routes) != 1 || routes[0].Target != "OpkgTun0" || routes[0].Options != "auto reject" {
		t.Fatalf("the membership operation changed the route: %+v", routes)
	}
}
