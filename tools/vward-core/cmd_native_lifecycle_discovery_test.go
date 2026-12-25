package main

import (
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

func TestDiscoverUnboundCanonicalSelection(t *testing.T) {
	catalog := []adaptive.CatalogService{{ID: "source.example.org", Domains: []string{"source.example.org"}}, {ID: "destination.example.org", Domains: []string{"destination.example.org"}}, {ID: "facebook.com", Domains: []string{"facebook.com"}}, {ID: "meta.example.org", Domains: []string{"facebook.com"}}, {ID: "cdn.example.org", Domains: []string{"cloudfront.net"}}}
	for _, tc := range []struct {
		name, extra string
		mutate      func(string) string
		count       int
	}{
		{"existing manually named", "", nil, 2},
		{"generic UI group with description", "", func(s string) string {
			s = strings.ReplaceAll(s, "Source", "domain-list25")
			return strings.Replace(s, "object-group fqdn domain-list25\n", "object-group fqdn domain-list25\n description \"source\"\n", 1)
		}, 2},
		{"conflicting name and description", "", func(s string) string {
			return strings.Replace(s, "object-group fqdn Source\n", "object-group fqdn Source\n description \"destination\"\n", 1)
		}, 1},
		{"mislabelled", "", func(s string) string {
			return strings.ReplaceAll(s, "object-group fqdn Source\n include source.example.org", "object-group fqdn Source\n include unrelated.example.org")
		}, 1},
		{"name only", "", func(s string) string { return strings.Replace(s, " include source.example.org\n", "", 1) }, 1},
		{"duplicate alias", "object-group fqdn source.example.org\n include source.example.org\n!\ndns-proxy\n route object-group source.example.org OpkgTun0 auto\n!\n", nil, 1},
		{"different exit", "", func(s string) string { return strings.Replace(s, "Source OpkgTun0 auto", "Source ISP auto", 1) }, 1},
		{"ambiguous Meta ownership", "object-group fqdn Facebook\n include facebook.com\n!\ndns-proxy\n route object-group Facebook OpkgTun0 auto\n!\n", nil, 2},
		{"shared CDN", "object-group fqdn cdn\n include cloudfront.net\n!\ndns-proxy\n route object-group cdn OpkgTun0 auto\n!\n", nil, 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cat, e := adaptive.NewServiceCatalog(catalog)
			if e != nil {
				t.Fatal(e)
			}
			inputs := &serviceInputs{catalog: cat, byID: map[string]adaptive.ServicePolicyInput{}}
			for _, c := range catalog {
				inputs.byID[c.ID] = adaptive.ServicePolicyInput{Service: c.ID}
			}
			raw := "interface OpkgTun0\n!\ninterface ISP\n!\nobject-group fqdn Source\n include source.example.org\n include destination.example.org\n!\nobject-group fqdn Destination\n include destination.example.org\n!\ndns-proxy\n route object-group Source OpkgTun0 auto\n route object-group Destination OpkgTun0 auto\n!\n" + tc.extra
			if tc.mutate != nil {
				raw = tc.mutate(raw)
			}
			m := ndm.ParseRunning(raw)
			got := deriveLifecycleSelections(m, inputs, nil, "OpkgTun0")
			// Same actual admission called by nativeLifecycleMove; mismatched
			// route or source identity must not trigger full config reads.
			wantCandidate := tc.name == "existing manually named" || tc.name == "generic UI group with description" || tc.name == "ambiguous Meta ownership" || tc.name == "shared CDN"
			if gotCandidate := nativeLifecycleCandidate(m, inputs, nil, "OpkgTun0"); gotCandidate != wantCandidate {
				t.Fatalf("narrow candidate=%v want=%v", gotCandidate, wantCandidate)
			}
			if len(got) != tc.count {
				t.Fatalf("unexpected selections: %+v", got)
			}
		})
	}
}

func TestLifecycleKeyOnlyRelevantGeneration(t *testing.T) {
	cat, e := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: "source.example.org", Domains: []string{"source.example.org"}}, {ID: "destination.example.org", Domains: []string{"destination.example.org"}}})
	if e != nil {
		t.Fatal(e)
	}
	inputs := &serviceInputs{catalog: cat, byID: map[string]adaptive.ServicePolicyInput{"source.example.org": {Service: "source.example.org"}, "destination.example.org": {Service: "destination.example.org"}}}
	raw := "interface OpkgTun0\n!\nobject-group fqdn Source\n include source.example.org\n include destination.example.org\n!\nobject-group fqdn Destination\n include destination.example.org\n!\ndns-proxy\n route object-group Source OpkgTun0 auto\n route object-group Destination OpkgTun0 auto\n!\n"
	key := func(raw string) string {
		return nativeLifecycleCandidateKey(ndm.ParseRunning(raw), inputs, nil, "OpkgTun0")
	}
	base := key(raw)
	if base == "" {
		t.Fatal("candidate missing")
	}
	if got := key(raw + "object-group fqdn Unrelated\n include random.example.net\n!\n"); got != base {
		t.Fatal("unrelated group defeated retry backoff")
	}
	if got := key(strings.Replace(raw, "object-group fqdn Destination\n include destination.example.org", "object-group fqdn Destination\n include destination.example.org\n include fresh.example.net", 1)); got == base || got == "" {
		t.Fatal("relevant destination change not detected")
	}
	if got := key(strings.Replace(raw, "Source OpkgTun0 auto", "Source OpkgTun0 auto reject", 1)); got != "" {
		t.Fatal("different route permitted candidate")
	}
}
