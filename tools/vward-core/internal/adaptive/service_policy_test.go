package adaptive

import (
	"context"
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
		{Direct: ProbeResult{Blocked, "http 451"}, VPN: ProbeResult{Open, "http 302"}},
		{Direct: ProbeResult{Blocked, "http 451 wrong-cert"}, VPN: ok},
		{Direct: ProbeResult{Blocked, "tls: timeout"}, DirectRetry: ProbeResult{Blocked, "http 451 wrong-cert"}, VPN: ok, VPNRetry: ok, DirectControl: true},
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
		input.RecoveryScope, input.DirectStreak, input.LastSuccess = got.RecoveryScope, got.DirectStreak, got.LastSuccess
		input.CheckedAt = input.CheckedAt.Add(4 * time.Minute)
	}
	input.Policy = ServiceManualVPN
	got, err := index.Decide(input)
	if err != nil || got.Policy != ServiceManualVPN {
		t.Fatalf("changed manual policy: %+v %v", got, err)
	}
}

func TestServiceRecoveryCannotReuseEvidenceAfterRequiredScopeChanges(t *testing.T) {
	index, err := NewServiceCatalog([]CatalogService{{ID: "video.example.com",
		Domains: []string{"video.example.com", "media.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	good := ServiceEvidence{Direct: ProbeResult{Open, "http 200"}}
	input := ServicePolicyInput{
		Service: "video.example.com", Policy: ServiceAutomaticVPN, Nightly: true,
		Dependencies: []ServiceDependency{{Host: "video.example.com", Required: true}},
		Probes:       map[string]ServiceEvidence{"video.example.com": good, "media.example.com": good},
		CheckedAt:    time.Unix(1000, 0), DirectStreak: 2, LastSuccess: time.Unix(700, 0),
		RecoveryScope: "old-scope",
	}
	out, err := index.Decide(input)
	if err != nil || out.Policy != ServiceAutomaticVPN || out.DirectStreak != 1 {
		t.Fatalf("scope change reused previous checks: %+v %v", out, err)
	}
	input.RecoveryScope, input.DirectStreak, input.LastSuccess = out.RecoveryScope, 2, out.LastSuccess
	input.CheckedAt = input.CheckedAt.Add(4 * time.Minute)
	input.Dependencies = append(input.Dependencies, ServiceDependency{Host: "media.example.com", Required: true, Excluded: true})
	out, err = index.Decide(input)
	if err != nil || out.Policy != ServiceAutomaticVPN || out.DirectStreak != 0 {
		t.Fatalf("excluded mandatory dependency counted as recovered: %+v %v", out, err)
	}
}

func TestServiceCatalogUniqueBinding(t *testing.T) {
	index, err := NewServiceCatalog([]CatalogService{
		{ID: "video.example.com", Domains: []string{"video.example.com", "media.example.com", "shared.example.com"}},
		{ID: "other.example.com", Domains: []string{"other.example.com", "cdn.shared.example.com", "cloudfront.net"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	for host, want := range map[string]string{
		"www.video.example.com":  "video.example.com",
		"api.media.example.com":  "video.example.com",
		"shared.example.com":     "",
		"cdn.shared.example.com": "",
		"cdn.cloudfront.net":     "",
		"video.example.com.test": "",
	} {
		if got := index.ServiceForHost(host); got != want {
			t.Errorf("%s matched %q, want %q", host, got, want)
		}
	}
}

func TestServiceDecisionConsumesCapturedProbeEvidence(t *testing.T) {
	answers := serviceProbeScript{
		"ppp0 api.video.example.com":     {Blocked, "http 451"},
		"opkgtun4 api.video.example.com": {Open, "http 200"},
		"ppp0 ya.ru":                     {Open, "http 200"},
	}
	cfg := DefaultConfig()
	cfg.WanDev, cfg.TunnelDev, cfg.Retry = "ppp0", "opkgtun4", time.Millisecond
	e := New(cfg, answers)
	index, err := NewServiceCatalog([]CatalogService{{ID: "video.example.com",
		Domains: []string{"video.example.com", "media.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	in := ServicePolicyInput{Service: "video.example.com", Dependencies: []ServiceDependency{
		{Host: "api.video.example.com", Required: true}, {Host: "media.example.com", Required: true},
	}}
	result := e.Check(context.Background(), "api.video.example.com")
	got, err := index.DecideObserved(in, result)
	if err != nil || got.Policy != ServiceAutomaticVPN ||
		!slices.Equal(got.Domains, []string{"api.video.example.com", "media.example.com"}) {
		t.Fatalf("capture did not propose the complete group: %+v %v", got, err)
	}
	in.PerDomain = true
	got, err = index.DecideObserved(in, result)
	if err != nil || got.Policy != ServicePerDomain || len(got.Domains) != 0 {
		t.Fatalf("per-domain mode took a service decision: %+v %v", got, err)
	}
	in.PerDomain = false
	result.Host = "other.video.example.com"
	got, err = index.DecideObserved(in, result)
	if err != nil || got.Policy != ServiceUnknown {
		t.Fatalf("unconfirmed dependency changed the service: %+v %v", got, err)
	}
}

func TestNightlyServiceChecksOnlyRequiredWANFunctions(t *testing.T) {
	index, err := NewServiceCatalog([]CatalogService{{ID: "video.example.com",
		Domains: []string{"video.example.com", "media.example.com"}}})
	if err != nil {
		t.Fatal(err)
	}
	in := ServicePolicyInput{
		Service: "video.example.com", Policy: ServiceAutomaticVPN, CheckedAt: time.Unix(1000, 0),
		Dependencies: []ServiceDependency{
			{Host: "video.example.com", Required: true, ProbePath: "/feed"},
			{Host: "media.example.com", Required: true, ProbePath: "/test-video"},
			{Host: "img.media.example.com"},
		},
	}
	var calls []string
	probe := func(_ context.Context, host, path string) ProbeResult {
		calls = append(calls, host+path)
		return ProbeResult{Open, "http 200"}
	}
	out, err := index.RecheckService(context.Background(), in, probe)
	if err != nil || out.DirectStreak != 1 || !slices.Equal(calls, []string{"media.example.com/test-video", "video.example.com/feed"}) {
		t.Fatalf("nightly round used wrong functional probes: %v %+v %v", calls, out, err)
	}
	in.RecoveryScope, in.LastSuccess, in.DirectStreak = out.RecoveryScope, out.LastSuccess, 2
	in.CheckedAt = in.CheckedAt.Add(time.Hour)
	in.Dependencies[1].ProbePath = ""
	out, err = index.RecheckService(context.Background(), in, probe)
	if err != nil || out.Policy != ServiceAutomaticVPN || out.DirectStreak != 0 {
		t.Fatalf("missing functional endpoint allowed WAN: %+v %v", out, err)
	}
	in.Policy = ServiceManualVPN
	n := len(calls)
	out, err = index.RecheckService(context.Background(), in, probe)
	if err != nil || out.Policy != ServiceManualVPN || len(calls) != n {
		t.Fatalf("nightly checked a manual pin: %+v %v %v", out, err, calls[n:])
	}
}
