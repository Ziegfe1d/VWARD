package main

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
)

type matrixProber struct {
	blockedHost string
}

func (p matrixProber) Probe(_ context.Context, host, device string) adaptive.ProbeResult {
	if host == p.blockedHost && device == "ISP" {
		return adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"}
	}
	return adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
}

// The two HTTP listeners identify which simulated egress actually received the
// client connection. FQDN routing consumes the applied model, not the planner
// output. Auto fallback here is a fixture assumption, not a KeeneticOS claim.
type matrixClient struct {
	wan, vpn string
}

func newMatrixClient(t *testing.T) matrixClient {
	t.Helper()
	exit := func(name string) string {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			fmt.Fprint(w, name)
		}))
		t.Cleanup(s.Close)
		return s.URL
	}
	return matrixClient{wan: exit("WAN"), vpn: exit("VPN")}
}

func (c matrixClient) request(t *testing.T, model *ndm.Model, host string, tunnelUp bool) string {
	t.Helper()
	match := func(names []string) bool {
		for _, name := range names {
			if host == name || strings.HasSuffix(host, "."+name) {
				return true
			}
		}
		return false
	}
	egress := c.wan
	for _, route := range model.Routes {
		group := model.Groups[route.Group]
		if group == nil || !match(group.Include) || match(group.Exclude) {
			continue
		}
		if !strings.EqualFold(route.Target, "OpkgTun0") {
			continue
		}
		if tunnelUp {
			egress = c.vpn
		} else if route.Options == "auto reject" {
			return "DROP"
		}
	}
	res, err := http.Get(egress)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	b, err := io.ReadAll(res.Body)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func TestIssue190ServiceMatrix(t *testing.T) {
	index, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	client := newMatrixClient(t)

	for _, svc := range []struct {
		id, api, media string
	}{
		{"instagram.com", "i.instagram.com", "cdninstagram.com"},
		{"youtube.com", "youtubei.googleapis.com", "googlevideo.com"},
		{"chatgpt.com", "oaistatic.com", "files.oaiusercontent.com"},
		{"netflix.com", "api.netflix.com", "nflxvideo.net"},
	} {
		for _, tc := range []struct {
			manual, selected, hints bool
		}{
			{false, false, false}, {true, false, false},
			{true, true, false}, {false, true, false},
			{false, false, true}, {true, false, true},
			{true, true, true}, {false, true, true},
		} {
			name := fmt.Sprintf("%s/manual=%t/selected=%t/hints=%t", svc.id, tc.manual, tc.selected, tc.hints)
			t.Run(name, func(t *testing.T) {
				const group, tunnel = "OwnerService", "OpkgTun0"
				hosts := []string{svc.id, svc.api, svc.media}
				input := adaptive.ServicePolicyInput{Service: svc.id}
				for _, host := range hosts {
					input.Dependencies = append(input.Dependencies, adaptive.ServiceDependency{Host: host, Required: true})
				}
				inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{svc.id: input}}
				running := "interface OpkgTun0\n!\n"
				if tc.manual || tc.selected {
					running += "object-group fqdn " + group + "\n include " + svc.id + "\n"
					if !tc.manual {
						running += " include " + svc.api + "\n include " + svc.media + "\n"
					}
					running += " exclude private." + svc.id + "\n!\ndns-proxy\n route object-group " + group + " " + tunnel + " auto reject\n!\n"
				}
				router := &serviceTestRouter{model: ndm.ParseRunning(running)}
				j := &journal.Journal{Dir: t.TempDir()}
				paths := own.Paths{Etc: t.TempDir()}
				if tc.selected {
					pin := tunnel
					if tc.manual {
						pin = "auto"
					}
					owned := filepath.Join(paths.Etc, "services/owned")
					if err := os.MkdirAll(owned, 0o700); err != nil {
						t.Fatal(err)
					}
					if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte(svc.id+"\t"+group+"\t"+pin+"\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					// When the user already owned a list, service-on was a
					// reference. Only a VWARD-created group has this proof.
					if !tc.manual {
						signature, _ := router.model.Signature(group)
						if err := os.WriteFile(filepath.Join(owned, group), []byte(signature), 0o600); err != nil {
							t.Fatal(err)
						}
					}
				}
				decisions, err := inputs.selectionPlan(paths, router.model, tunnel)
				if err != nil {
					t.Fatal(err)
				}
				if request, found := decisions.operations[svc.id]; found {
					decision := decisions.trusted[svc.id]
					err = applyServiceOperation(router, j, "selected", inputs, paths, paths.Etc, request, true)
					t.Logf("known policy=%s domains=%v verify=%v", decision.Policy, decision.Domains, err)
				}
				for _, host := range hosts {
					got := client.request(t, router.model, host, true)
					if tc.selected && got != "VPN" {
						t.Errorf("known policy first request %s exits %s", host, got)
					}
				}
				cfg := adaptive.DefaultConfig()
				cfg.WanDev, cfg.TunnelDev, cfg.Retry = "ISP", tunnel, 0
				engine := adaptive.New(cfg, matrixProber{blockedHost: svc.media})
				engine.SetConfig(router.model)
				if tc.hints {
					hints := &adaptive.Hints{Path: filepath.Join(paths.Etc, "hints.tsv")}
					if err := os.WriteFile(hints.Path, []byte(svc.media+"|itdog|blocked\n"), 0o600); err != nil {
						t.Fatal(err)
					}
					if _, err := hints.Reload(); err != nil || hints.Len() != 1 {
						t.Fatalf("read nightly fixture: %v", err)
					}
					engine.SetHints(hints.Set())
				}
				res := engine.Check(context.Background(), svc.media)
				detected, decision, err := inputs.observe(res, false, false)
				if err != nil {
					t.Fatal(err)
				}
				id, reason, handled := routeCapturedEvidence(res, false, index, func(string) {})
				t.Logf("captured=%s probe=%s planner=%s/%s/%v worker=%s/%q/%t",
					res.Host, res.Outcome, detected, decision.Policy, decision.Domains, id, reason, handled)
				request, err := inputs.routeObservation(res, false, tunnel)
				if err != nil {
					t.Fatal(err)
				}
				if request.Kind != "" {
					if err := applyServiceOperation(router, j, "discovered", inputs, paths, paths.Etc, request, true); err != nil {
						t.Errorf("apply captured group: %v", err)
					}
					sends := router.sends
					if err := applyServiceOperation(router, j, "repeat", inputs, paths, paths.Etc, request, true); err != nil || sends != router.sends {
						t.Errorf("repeat changed the applied rules: sends %d -> %d, err=%v", sends, router.sends, err)
					}
				} else if id != "" {
					op := serviceOperation{Kind: "member", Service: id, Tunnel: tunnel, Observed: res}
					target, err := applyServiceMember(router, j, "member-01", index, paths, paths.Etc, op)
					t.Logf("command readback target=%+v err=%v writes=%d", target, err, router.sends)
				}
				for _, host := range hosts {
					got, down := client.request(t, router.model, host, true), client.request(t, router.model, host, false)
					t.Logf("client host=%s tunnel up=%s down=%s", host, got, down)
					if got != "VPN" || down != "DROP" {
						t.Errorf("whole-service route: %s up=%s down=%s, want VPN/DROP", host, got, down)
					}
				}
				wanHosts := []string{"telegram.org", "example.org"}
				if tc.manual || tc.selected {
					wanHosts = append(wanHosts, "private."+svc.id)
				}
				for _, host := range wanHosts {
					if got := client.request(t, router.model, host, false); got != "WAN" {
						t.Errorf("WAN control %s exits %s", host, got)
					}
				}
			})
		}
	}
}

func TestIssue190ExistingServiceScope(t *testing.T) {
	index, err := readServiceCatalog("../../components/console/data/services-catalog.json")
	if err != nil {
		t.Fatal(err)
	}
	const id, tunnel = "instagram.com", "OpkgTun0"
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		id: {Service: id, Dependencies: []adaptive.ServiceDependency{
			{Host: id, Required: true},
			{Host: "ig.me", Required: true},
			{Host: "cdninstagram.com", Required: true},
		}},
	}}
	const base = "interface OpkgTun0\n!\nobject-group fqdn OwnerService\n include instagram.com\n"
	const vpn = " route object-group OwnerService OpkgTun0 auto reject\n"
	foreign := "object-group fqdn Separate\n include fb.com\n!\n"
	for _, tc := range []struct {
		name, entries, groups, routes, wantError string
		incomplete                               bool
	}{
		{name: "partial overlap", routes: vpn},
		{name: "fully covered", entries: " include ig.me\n include cdninstagram.com\n", routes: vpn},
		{name: "foreign entry in compatible group", entries: " include fb.com\n", routes: vpn},
		{name: "foreign conflict outside service", entries: " include fb.com\n", groups: foreign, routes: vpn + " route object-group Separate ISP\n"},
		{name: "conflicting required domain", groups: strings.ReplaceAll(foreign, "fb.com", "cdninstagram.com"), routes: vpn + " route object-group Separate ISP\n", wantError: "conflicting groups"},
		{name: "legacy automatic overlap on the same tunnel",
			groups:    "object-group fqdn AdaptiveAuto\n include feed.instagram.com\n!\n",
			routes:    vpn + " route object-group AdaptiveAuto OpkgTun0 auto\n",
			wantError: "instagram.com overlaps feed.instagram.com in group AdaptiveAuto"},
		{name: "different exit", routes: strings.ReplaceAll(vpn, tunnel, "ISP"), wantError: "lacks the confirmed exclusive route"},
		{name: "old failover exit", routes: strings.ReplaceAll(vpn, "auto reject", "auto"), wantError: "lacks the confirmed exclusive route"},
		{name: "required exclusion", entries: " exclude cdninstagram.com\n", routes: vpn, wantError: "explicitly excludes cdninstagram.com"},
		{name: "incomplete RCI", routes: vpn, incomplete: true, wantError: "incomplete router configuration"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			model := ndm.ParseRunning(base + tc.entries + " exclude private.instagram.com\n!\n" + tc.groups + "dns-proxy\n" + tc.routes + "!\n")
			if tc.incomplete {
				delete(model.Read, "routes")
			}
			r := &serviceTestRouter{model: model}
			paths := own.Paths{Etc: t.TempDir()}
			j := &journal.Journal{Dir: t.TempDir()}
			before := model.Fingerprint("group:OwnerService")
			otherGroup := model.Fingerprint("group:Separate")
			otherRoute := model.Fingerprint("route:Separate")
			ownerRoute := model.Fingerprint("route:OwnerService")
			request := serviceOperation{Kind: "discover", Service: id, Tunnel: tunnel, Observed: adaptive.Result{
				Host: "cdninstagram.com", Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
					Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
					VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
				},
			}}
			err := applyServiceOperation(r, j, "discovered", inputs, paths, paths.Etc, request, true)
			if tc.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), tc.wantError) || r.sends != 0 ||
					r.model.Fingerprint("group:OwnerService") != before {
					t.Fatalf("conflict resulted in a write or the wrong result: %v, sends=%d", err, r.sends)
				}
			} else {
				if err != nil {
					t.Fatal(err)
				}
				decision, err := index.Decide(adaptive.ServicePolicyInput{
					Service: id, Policy: adaptive.ServiceAutomaticVPN, Dependencies: inputs.byID[id].Dependencies,
				})
				if err != nil {
					t.Fatal(err)
				}
				if err := adaptive.VerifySelectedServiceRoute(r.model, "OwnerService", tunnel, decision); err != nil {
					t.Fatal(err)
				}
				g := r.model.Groups["OwnerService"]
				if len(g.Exclude) != 1 || g.Exclude[0] != "private.instagram.com" ||
					(strings.Contains(tc.entries, "fb.com") && !strings.Contains(strings.Join(g.Include, " "), "fb.com")) {
					t.Fatalf("manual entries changed: %+v", g)
				}
				if _, exists := r.model.Groups[adaptive.ServiceRouteGroup(id)]; exists {
					t.Fatal("duplicate service group")
				}
			}
			if r.model.Fingerprint("group:Separate") != otherGroup || r.model.Fingerprint("route:Separate") != otherRoute ||
				r.model.Fingerprint("route:OwnerService") != ownerRoute {
				t.Fatal("service scope operation changed an existing route or unrelated group")
			}
		})
	}
}
