package main

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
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
	decisions, err := inputs.trusted(paths, model, "opkgtun0")
	if err != nil || len(decisions) != 0 {
		t.Fatalf("unowned rule selected a policy: %+v %v", decisions, err)
	}
	sig, _ := model.Signature("Video")
	if err := os.WriteFile(filepath.Join(paths.Etc, "services/owned/Video"), []byte(sig), 0o600); err != nil {
		t.Fatal(err)
	}
	decisions, err = inputs.trusted(paths, model, "opkgtun0")
	decision := decisions["video.example.com"]
	if err != nil || decision.Policy != adaptive.ServiceTrustedVPN ||
		!slices.Equal(decision.Domains, []string{"media.example.com", "video.example.com"}) {
		t.Fatalf("startup ignored trusted policy: %+v %v", decisions, err)
	}
}
