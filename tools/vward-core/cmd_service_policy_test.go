package main

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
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
