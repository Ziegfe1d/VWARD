package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
)

func TestServicePolicyPlanWithPublishedCatalog(t *testing.T) {
	const catalog = "../../components/console/data/services-catalog.json"
	const request = `{
	  "service":"instagram.com",
	  "policy":"manual_vpn",
	  "dependencies":[
	    {"host":"instagram.com","required":true},
	    {"host":"cdninstagram.com","required":true},
	    {"host":"facebook.com"},
	    {"host":"fbcdn.net"}
	  ]
	}`
	var output bytes.Buffer
	if err := servicePolicyPlan(catalog, strings.NewReader(request), &output); err != nil {
		t.Fatal(err)
	}
	var plan adaptive.ServicePolicyDecision
	if err := json.Unmarshal(output.Bytes(), &plan); err != nil {
		t.Fatal(err)
	}
	if !plan.RequireVPN || !slices.Equal(plan.Domains, []string{"cdninstagram.com", "instagram.com"}) ||
		!slices.Equal(plan.Unresolved, []string{"facebook.com", "fbcdn.net"}) {
		t.Fatalf("unexpected plan: %+v", plan)
	}
}

func TestServicePolicyPlanWithNativeSnapshot(t *testing.T) {
	const catalog = "../../components/console/data/services-catalog.json"
	const request = `{
	  "service":"instagram.com",
	  "policy":"trusted_vpn",
	  "dependencies":[
	    {"host":"instagram.com","required":true},
	    {"host":"cdninstagram.com","required":true}
	  ],
	  "native_config":"interface OpkgTun0\n!\n",
	  "tunnel":"OpkgTun0"
	}`
	var output bytes.Buffer
	if err := servicePolicyPlan(catalog, strings.NewReader(request), &output); err != nil {
		t.Fatal(err)
	}
	for _, command := range []string{"include instagram.com", "include cdninstagram.com", "OpkgTun0"} {
		if !strings.Contains(output.String(), command) {
			t.Fatalf("plan is missing %q: %s", command, output.String())
		}
	}
}

func TestServiceBindingsObserveOnlyInServiceMode(t *testing.T) {
	const catalog = "../../components/console/data/services-catalog.json"
	profile := filepath.Join(t.TempDir(), "bindings.json")
	if err := os.WriteFile(profile, []byte(`{"services":[{"id":"instagram.com","dependencies":[
	  {"host":"www.instagram.com","required":true},{"host":"cdninstagram.com","required":true}
	]}]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err := loadServiceInputs(catalog, profile)
	if err != nil {
		t.Fatal(err)
	}
	found := adaptive.Result{Host: "www.instagram.com", Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
		Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
		VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
	}}
	id, decision, err := inputs.observe(found, false, false)
	if err != nil || id != "instagram.com" || !decision.RequireVPN ||
		!slices.Equal(decision.Domains, []string{"cdninstagram.com", "www.instagram.com"}) {
		t.Fatalf("group decision: %s %+v %v", id, decision, err)
	}
	for _, mode := range []struct{ perDomain, disabled bool }{{true, false}, {false, true}} {
		id, decision, err = inputs.observe(found, mode.perDomain, mode.disabled)
		if err != nil || id != "" || decision.RequireVPN {
			t.Fatalf("disabled group decision in %+v: %s %+v %v", mode, id, decision, err)
		}
	}
	found.Host = "facebook.com"
	id, decision, err = inputs.observe(found, false, false)
	if err != nil || id != "" || decision.RequireVPN {
		t.Fatalf("shared name selected a service: %s %+v %v", id, decision, err)
	}
}

func TestBundledServiceBindingsWithoutLocalProfile(t *testing.T) {
	const catalog = "../../components/console/data/services-catalog.json"
	profile := filepath.Join(t.TempDir(), "bindings.json")
	inputs, err := loadServiceInputs(catalog, profile)
	if err != nil || inputs == nil {
		t.Fatalf("bundled service bindings: %v", err)
	}
	found := adaptive.Result{Host: "www.youtube.com", Outcome: adaptive.Add, ServiceEvidence: adaptive.ServiceEvidence{
		Direct: adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"},
		VPN:    adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"},
	}}
	id, decision, err := inputs.observe(found, false, false)
	if err != nil || id != "youtube.com" || decision.Incomplete ||
		!slices.Equal(decision.Domains, []string{"googlevideo.com", "youtube.com", "youtubei.googleapis.com", "ytimg.com"}) {
		t.Fatalf("bundled group decision: %s %+v %v", id, decision, err)
	}
	const tunnel = "OpkgTun0"
	request, err := inputs.routeObservation(found, false, tunnel)
	if err != nil || request.Kind != "discover" {
		t.Fatalf("bundled scope did not reach the runtime writer: %+v %v", request, err)
	}
	router := &serviceTestRouter{model: ndm.ParseRunning("interface OpkgTun0\n!\n")}
	paths := own.Paths{Etc: t.TempDir()}
	j := &journal.Journal{Dir: t.TempDir()}
	if err := applyServiceOperation(router, j, "unverified", inputs, paths, paths.Etc, request, false); err == nil || router.sends != 0 {
		t.Fatalf("bundle bypassed firmware admission: %v, sends=%d", err, router.sends)
	}
	if err := applyServiceOperation(router, j, "bundled-discover", inputs, paths, paths.Etc, request, true); err != nil {
		t.Fatal(err)
	}
	if err := adaptive.VerifySelectedServiceRoute(router.model, adaptive.ServiceRouteGroup(id), tunnel, decision); err != nil {
		t.Fatal(err)
	}
	// A router that intentionally supplies an empty profile keeps that choice.
	if err := os.WriteFile(profile, []byte(`{"services":[]}`), 0o600); err != nil {
		t.Fatal(err)
	}
	inputs, err = loadServiceInputs(catalog, profile)
	if err != nil {
		t.Fatal(err)
	}
	if id, _, err := inputs.observe(found, false, false); err != nil || id != "" {
		t.Fatalf("bundled profiles replaced an explicit local choice: %q %v", id, err)
	}
}

func TestTrustedServiceRequiresSelectedRouteAndOwnership(t *testing.T) {
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{
		{ID: "video.example.com", Domains: []string{"video.example.com", "media.example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		"video.example.com": {
			Service: "video.example.com", Dependencies: []adaptive.ServiceDependency{
				{Host: "video.example.com", Required: true}, {Host: "media.example.com", Required: true},
			},
		},
	}}
	model := ndm.ParseRunning("object-group fqdn Video\n include video.example.com\n!\ndns-proxy\n route object-group Video OpkgTun0 auto\n!\n")
	paths := own.Paths{Etc: t.TempDir(), Backup: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(paths.Etc, "services/owned"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte("video.example.com\tVideo\tauto\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	decisions, err := inputs.selectionPlan(paths, model, "opkgtun0")
	if err != nil || len(decisions.trusted) != 0 {
		t.Fatalf("unowned rule selected a policy: %+v %v", decisions, err)
	}
	sig, _ := model.Signature("Video")
	if err := os.WriteFile(filepath.Join(paths.Etc, "services/owned/Video"), []byte(sig), 0o600); err != nil {
		t.Fatal(err)
	}
	decisions, err = inputs.selectionPlan(paths, model, "opkgtun0")
	decision := decisions.trusted["video.example.com"]
	if err != nil || decision.Policy != adaptive.ServiceTrustedVPN ||
		!slices.Equal(decision.Domains, []string{"media.example.com", "video.example.com"}) {
		t.Fatalf("startup ignored trusted policy: %+v %v", decisions, err)
	}
}

func TestFreshServicePlanUsesRouterSnapshotOnly(t *testing.T) {
	const catalog = "../../components/console/data/services-catalog.json"
	const request = `{"service":"instagram.com","policy":"trusted_vpn","tunnel":"OpkgTun0",
	  "dependencies":[{"host":"instagram.com","required":true}]`
	var output bytes.Buffer
	reads := 0
	read := func() (*ndm.Model, error) {
		reads++
		return ndm.ParseRunning("interface OpkgTun0\n!\n"), nil
	}
	j := &journal.Journal{Dir: t.TempDir()}
	if err := servicePolicyPlanFrom(catalog, strings.NewReader(request+`,"native_config":"fake"}`), &output, read, j); err == nil || reads != 0 {
		t.Fatalf("caller supplied the configuration: reads=%d err=%v", reads, err)
	}
	if err := servicePolicyPlanFrom(catalog, strings.NewReader(request+"}"), &output, read, j); err != nil || reads != 1 ||
		!strings.Contains(output.String(), "include instagram.com") {
		t.Fatalf("fresh plan: reads=%d output=%s err=%v", reads, output.String(), err)
	}
}

func TestAdaptiveServiceRecoveryRequiresSameOwnedRouteAndCompleteRounds(t *testing.T) {
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{
		{ID: "video.example.com", Domains: []string{"video.example.com", "media.example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	const id = "video.example.com"
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{
		id: {Service: id, Dependencies: []adaptive.ServiceDependency{
			{Host: id, Required: true, ProbePath: "/feed"},
			{Host: "media.example.com", Required: true, ProbePath: "/segment"},
		}},
	}}
	nightly := newServiceRecoveryRounds(inputs)
	at := time.Date(2026, 12, 11, 0, 5, 0, 0, time.UTC)
	record := adaptive.OwnedServiceRoute{Policy: adaptive.ServiceAutomaticVPN, Image: adaptive.ServiceRouteImage{Route: "first"}}
	layout := map[string]adaptive.OwnedServiceRoute{id: record}
	failed := false
	calls := 0
	probe := func(_ context.Context, host, path string) adaptive.ProbeResult {
		calls++
		if failed && path == "/segment" {
			return adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"}
		}
		return adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
	}
	next := func(active bool, selections map[string]serviceSelection) adaptive.ServicePolicy {
		t.Helper()
		service, result, err := nightly.recheck(context.Background(), at, active, layout, selections, probe)
		at = at.Add(5 * time.Minute)
		if err != nil || (service != "" && service != id) {
			t.Fatalf("recheck: %q %+v %v", service, result, err)
		}
		return result.Policy
	}
	for i := 0; i < 2; i++ {
		if next(true, nil) != adaptive.ServiceAutomaticVPN {
			t.Fatal("released the route before three rounds")
		}
	}
	failed = true
	if next(true, nil) != adaptive.ServiceAutomaticVPN {
		t.Fatal("released the route during incomplete recovery")
	}
	failed = false
	beforeBackoff := calls
	if next(true, nil) != adaptive.ServiceUnknown || calls != beforeBackoff {
		t.Fatal("failed service immediately consumed another probe before backoff")
	}
	for i := 0; i < 2; i++ {
		if next(true, nil) != adaptive.ServiceAutomaticVPN {
			t.Fatal("counted a prior success after incomplete recovery")
		}
	}
	record.Image.Route = "changed"
	layout[id] = record
	if next(true, nil) != adaptive.ServiceAutomaticVPN {
		t.Fatal("counted success for a different route")
	}
	before := calls
	if next(true, map[string]serviceSelection{id: {}}) != adaptive.ServiceUnknown || calls != before {
		t.Fatal("probed a service explicitly selected in the panel")
	}
	for i := 0; i < 3; i++ {
		want := adaptive.ServiceAutomaticVPN
		if i == 2 {
			want = adaptive.ServiceDirect
		}
		if result := next(true, nil); result != want {
			t.Fatalf("round %d: %s, want %s", i, result, want)
		}
	}
	before = calls
	if next(false, nil) != adaptive.ServiceUnknown || calls != before {
		t.Fatal("ran group recovery in per-domain mode")
	}
	at = at.Add(12 * time.Hour)
	for i := 0; i < 3; i++ {
		want := adaptive.ServiceAutomaticVPN
		if i == 2 {
			want = adaptive.ServiceDirect
		}
		if got := next(true, nil); got != want {
			t.Fatalf("ordinary daytime recovery round %d: %s, want %s", i, got, want)
		}
	}
}

func TestAdaptiveServiceRecoveryFinishesSeriesBeforeNextService(t *testing.T) {
	ids := []string{"a.example.com", "b.example.com"}
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{
		{ID: ids[0], Domains: []string{ids[0]}}, {ID: ids[1], Domains: []string{ids[1]}},
	})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{}}
	routes := map[string]adaptive.OwnedServiceRoute{}
	for _, id := range ids {
		inputs.byID[id] = adaptive.ServicePolicyInput{Service: id,
			Dependencies: []adaptive.ServiceDependency{{Host: id, Required: true, ProbePath: "/sample"}}}
		routes[id] = adaptive.OwnedServiceRoute{Policy: adaptive.ServiceAutomaticVPN}
	}
	nightly := newServiceRecoveryRounds(inputs)
	at := time.Date(2026, 12, 11, 23, 55, 0, 0, time.UTC)
	probe := func(context.Context, string, string) adaptive.ProbeResult {
		return adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
	}
	for i, want := range []string{ids[0], ids[0], ids[0], ids[1]} {
		id, _, err := nightly.recheck(context.Background(), at.Add(time.Duration(i)*5*time.Minute), true, routes, nil, probe)
		if err != nil || id != want {
			t.Fatalf("round %d ran %q, want %q (err=%v)", i, id, want, err)
		}
	}
}

func TestAdaptiveServiceRecoveryExpiresOldSeriesAndBoundsEndpoints(t *testing.T) {
	const id = "a.example.com"
	hosts := []string{id}
	index, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: id, Domains: hosts}})
	if err != nil {
		t.Fatal(err)
	}
	input := adaptive.ServicePolicyInput{Service: id, Dependencies: []adaptive.ServiceDependency{{Host: id, Required: true, ProbePath: "/login"}}}
	inputs := &serviceInputs{catalog: index, byID: map[string]adaptive.ServicePolicyInput{id: input}}
	n := newServiceRecoveryRounds(inputs)
	route := map[string]adaptive.OwnedServiceRoute{id: {Policy: adaptive.ServiceAutomaticVPN}}
	calls := 0
	probe := func(context.Context, string, string) adaptive.ProbeResult {
		calls++
		return adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
	}
	at := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	for i, d := range []time.Duration{0, 5 * time.Minute, 2 * time.Hour, 2*time.Hour + 5*time.Minute, 2*time.Hour + 10*time.Minute} {
		_, r, e := n.recheck(context.Background(), at.Add(d), true, route, nil, probe)
		want := adaptive.ServiceAutomaticVPN
		if i == 4 {
			want = adaptive.ServiceDirect
		}
		if e != nil || r.Policy != want {
			t.Fatalf("round %d: %+v %v", i, r, e)
		}
	}
	for i := 1; i <= 9; i++ {
		input.Dependencies = append(input.Dependencies, adaptive.ServiceDependency{Host: id, Required: true, ProbePath: fmt.Sprintf("/fn/%d", i)})
	}
	inputs.byID[id] = input
	n = newServiceRecoveryRounds(inputs)
	before := calls
	_, r, e := n.recheck(context.Background(), at, true, route, nil, probe)
	if e == nil || r.Policy == adaptive.ServiceDirect || calls != before {
		t.Fatalf("oversized service started probes: calls=%d err=%v result=%+v", calls-before, e, r)
	}
}

func TestContinuousBackgroundQueueFairBudgetAndExplicitSelection(t *testing.T) {
	ids := []string{"a.example.com", "b.example.com", "c.example.com"}
	entries := []adaptive.CatalogService{}
	inputs := &serviceInputs{byID: map[string]adaptive.ServicePolicyInput{}}
	routes := map[string]adaptive.OwnedServiceRoute{}
	for _, id := range ids {
		entries = append(entries, adaptive.CatalogService{ID: id, Domains: []string{id}})
		inputs.byID[id] = adaptive.ServicePolicyInput{Service: id, Dependencies: []adaptive.ServiceDependency{{Host: id, Required: true, ProbePath: "/login"}}}
		routes[id] = adaptive.OwnedServiceRoute{Policy: adaptive.ServiceAutomaticVPN}
	}
	inputs.catalog, _ = adaptive.NewServiceCatalog(entries)
	n := newServiceRecoveryRounds(inputs)
	start := time.Date(2026, 12, 11, 12, 0, 0, 0, time.UTC)
	budget := backgroundBudget{refillAt: start.Add(-2 * time.Hour)}
	calls := map[string]int{}
	direct := false
	// a remains unavailable, b recovers, c is explicitly selected by user.
	for i := 0; i < 36; i++ {
		at := start.Add(time.Duration(i) * 5 * time.Minute)
		if i == 1 {
			n.pause() // e.g. lost WAN/DNS receipt before the queued service turn
			continue
		}
		if !budget.reserve(at) {
			continue
		}
		id, result, err := n.recheck(context.Background(), at, true, routes, map[string]serviceSelection{ids[2]: {}},
			func(_ context.Context, host, path string) adaptive.ProbeResult {
				calls[host]++
				if host == ids[0] {
					return adaptive.ProbeResult{Verdict: adaptive.Blocked, Why: "http 451"}
				}
				return adaptive.ProbeResult{Verdict: adaptive.Open, Why: "http 200"}
			})
		if err != nil {
			t.Fatal(err)
		}
		if result.Policy == adaptive.ServiceDirect {
			if id != ids[1] || calls[id] != 3 || direct {
				t.Fatalf("invalid direct proposal: %s %+v calls=%v", id, result, calls)
			}
			direct = true
			delete(routes, id) // exact tested decision consumed by the existing writer
		}
	}
	if !direct || calls[ids[0]] == 0 || calls[ids[2]] != 0 {
		t.Fatalf("fairness/explicit selection failed: %v, direct=%v", calls, direct)
	}
}
