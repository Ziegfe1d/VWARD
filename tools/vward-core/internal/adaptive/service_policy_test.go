package adaptive

import (
	"slices"
	"testing"
	"time"
)

func TestServicePolicyChoosesWholeService(t *testing.T) {
	index, err := NewServiceCatalog([]CatalogService{
		{ID: "video.example.com", Domains: []string{"video.example.com", "media.example.com", "shared.example.com", "foreign.example.com", "ads.example.com"}},
		{ID: "social.example.com", Domains: []string{"social.example.com", "cdn.shared.example.com"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	scope := []ServiceDependency{
		{Host: "login.video.example.com", Required: true},
		{Host: "api.video.example.com", Required: true},
		{Host: "img.media.example.com", Required: true},
		{Host: "stream.media.example.com", Required: true},
		{Host: "shared.example.com"},
		{Host: "foreign.example.com"},
		{Host: "ads.example.com", Excluded: true},
	}
	input := ServicePolicyInput{
		Service: "video.example.com", Dependencies: scope, Conflicts: []string{"other.foreign.example.com"},
		Probes: map[string]ServiceEvidence{
			"api.video.example.com": {Direct: ProbeResult{Blocked, "http 451"}, VPN: ProbeResult{Open, "http 200"}},
		},
	}
	assert := func(want ServicePolicy, names []string) {
		t.Helper()
		got, err := index.Decide(input)
		if err != nil || got.Policy != want || !slices.Equal(got.Domains, names) {
			t.Fatalf("got %+v (%v), want %s %v", got, err, want, names)
		}
	}
	all := []string{"api.video.example.com", "img.media.example.com", "login.video.example.com", "stream.media.example.com"}
	assert(ServiceAutomaticVPN, all)
	scope[4].Required = true
	assert(ServiceUnknown, nil)
	scope[4].Required = false
	input.AutomaticDisabled = true
	assert(ServiceUnknown, nil)
	input.AutomaticDisabled = false
	input.PerDomain = true
	assert(ServicePerDomain, nil)
	input.PerDomain = false
	input.Probes = nil
	assert(ServiceUnknown, nil)
	input.Policy = ServiceTrustedVPN
	assert(ServiceTrustedVPN, all)
	input.TunnelDown = true
	got, err := index.Decide(input)
	if err != nil || !got.BlockWAN {
		t.Fatalf("trusted VPN allowed WAN fallback: %+v %v", got, err)
	}
	input.Policy = ServiceDirect
	assert(ServiceDirect, nil)
}

func TestServiceEvidenceAndNightlyRecovery(t *testing.T) {
	index, err := NewServiceCatalog([]CatalogService{
		{ID: "video.example.com", Domains: []string{"video.example.com", "media.example.com", "facebook.com", "fbcdn.net"}},
		{ID: "social.example.com", Domains: []string{"facebook.com", "fbcdn.net"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	ok := ProbeResult{Open, "http 200"}
	input := ServicePolicyInput{Service: "video.example.com", Dependencies: []ServiceDependency{
		{Host: "video.example.com", Required: true}, {Host: "media.example.com", Required: true},
		{Host: "ads.video.example.com", Excluded: true}, {Host: "facebook.com"}, {Host: "fbcdn.net"},
	}}
	for _, evidence := range []ServiceEvidence{
		{Direct: ProbeResult{Blocked, "tls: timeout"}, VPN: ok},
		{Direct: ProbeResult{Open, "http 200 wrong-cert"}, VPN: ok},
		{Direct: ProbeResult{Blocked, "http 451"}, VPN: ProbeResult{Open, "http 503"}},
		{Direct: ProbeResult{Blocked, "http 451"}, VPN: ProbeResult{Open, "http 404"}},
	} {
		input.Probes = map[string]ServiceEvidence{"video.example.com": evidence}
		got, err := index.Decide(input)
		if err != nil || got.Policy != ServiceUnknown {
			t.Fatalf("weak evidence changed the service: %+v %v", got, err)
		}
	}
	strong := ServiceEvidence{Direct: ProbeResult{Blocked, "http 451"}, VPN: ok}
	for _, name := range []string{"ads.video.example.com", "facebook.com", "fbcdn.net"} {
		input.Probes = map[string]ServiceEvidence{name: strong}
		got, err := index.Decide(input)
		if err != nil || got.Policy != ServiceUnknown {
			t.Fatalf("excluded or shared name changed the service: %+v %v", got, err)
		}
	}
	input.Policy = ServiceAutomaticVPN
	input.Nightly = true
	input.CheckedAt = time.Unix(1000, 0)
	input.Probes = map[string]ServiceEvidence{"media.example.com": {Direct: ok}}
	for i := 0; i < 3; i++ {
		got, err := index.Decide(input)
		if err != nil || got.Policy != ServiceAutomaticVPN || got.DirectStreak != 0 {
			t.Fatalf("partial recovery moved service: %+v %v", got, err)
		}
	}
	input.Probes["video.example.com"] = ServiceEvidence{Direct: ok}
	for _, want := range []ServicePolicy{ServiceAutomaticVPN, ServiceAutomaticVPN, ServiceDirect} {
		got, err := index.Decide(input)
		if err != nil || got.Policy != want {
			t.Fatalf("got %+v (%v), want %s", got, err, want)
		}
		input.DirectStreak, input.LastSuccess = got.DirectStreak, got.LastSuccess
		input.CheckedAt = input.CheckedAt.Add(4 * time.Minute)
	}
	input.Policy = ServiceManualVPN
	got, err := index.Decide(input)
	if err != nil || got.Policy != ServiceManualVPN {
		t.Fatalf("changed manual policy: %+v %v", got, err)
	}
}
