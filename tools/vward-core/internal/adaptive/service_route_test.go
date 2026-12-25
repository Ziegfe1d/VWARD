package adaptive

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

const serviceRouteConfig = `object-group fqdn owner
    include direct.example.com
!
dns-proxy
    route object-group owner ISP auto
!
interface OpkgTun0
!
ip name-server 192.0.2.53 other.example.com
`

func TestServiceRouteTransaction(t *testing.T) {
	r := &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}
	j := &journal.Journal{Dir: t.TempDir()}
	decision := ServicePolicyDecision{Policy: ServiceAutomaticVPN, RequireVPN: true,
		Domains: []string{"api.video.example.com", "media.example.com"}, Exclude: []string{"ads.media.example.com"}}
	group := ServiceRouteGroup("video.example.com")
	b, err := BuildServiceRoute(r.m, "video.example.com", "OpkgTun0", decision, nil)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := exec.Run(r, j, "service-route-enter", r.m.Clone(), b)
	if err != nil || outcome.Outcome.State != "done" || !outcome.Outcome.Saved || outcome.Batches != 2 {
		t.Fatalf("activation: %+v %v", outcome, err)
	}
	routes := r.m.RoutesOf(group)
	if got := r.m.Groups[group]; len(got.Include) != 2 || len(got.Exclude) != 1 || len(routes) != 1 ||
		routes[0].Target != "OpkgTun0" || routes[0].Options != "auto reject" {
		t.Fatalf("incomplete group or wrong route: %+v %+v", got, routes)
	}
	if _, err := BuildServiceRoute(r.m, "video.example.com", "OpkgTun0", decision, nil); err == nil {
		t.Fatal("a matching group without ownership evidence was adopted")
	}
	owned := ServiceRouteImageFor(r.m, group)
	b, err = BuildServiceRoute(r.m, "video.example.com", "OpkgTun0", decision, &owned)
	if err != nil || len(b.Steps) != 0 {
		t.Fatalf("converged repeat changed the router: %+v %v", b, err)
	}
	b, err = BuildServiceRoute(r.m, "video.example.com", "OpkgTun0", ServicePolicyDecision{Policy: ServiceDirect}, &owned)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err = exec.Run(r, j, "service-route-leave", r.m.Clone(), b)
	if err != nil || outcome.Outcome.State != "done" || r.m.Groups[group] != nil || len(r.m.RoutesOf(group)) != 0 {
		t.Fatalf("release to provider: %+v %v", outcome, err)
	}
	before := ndm.ParseRunning(serviceRouteConfig)
	if r.m.Fingerprint("group:owner") != before.Fingerprint("group:owner") ||
		r.m.Fingerprint("route:owner") != before.Fingerprint("route:owner") || len(r.m.NameServers) != 1 {
		t.Fatal("foreign configuration changed")
	}
}

func TestServiceRouteRefusesOverlapAndRechecksBeforeWrite(t *testing.T) {
	r := &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}
	j := &journal.Journal{Dir: t.TempDir()}
	in := ServicePolicyDecision{Policy: ServiceAutomaticVPN, RequireVPN: true, Domains: []string{"api.video.example.com"}}
	conflict := func() { _ = r.m.Apply("object-group fqdn owner include video.example.com") }
	guard := func(cur *ndm.Model) error {
		_, err := BuildServiceRoute(cur, "video.example.com", "OpkgTun0", in, nil)
		return err
	}
	before := r.m.Clone()
	p, err := BuildServiceRoute(before, "video.example.com", "OpkgTun0", in, nil)
	if err != nil {
		t.Fatal(err)
	}
	dnsConflict := ndm.ParseRunning(serviceRouteConfig + "ip name-server 192.0.2.54 video.example.com\n")
	if _, err := BuildServiceRoute(dnsConflict, "video.example.com", "OpkgTun0", in, nil); err == nil {
		t.Fatal("foreign per-domain resolver was ignored")
	}
	r.before = conflict
	_, err = exec.RunWith(r, j, "service-route-race", before, p, exec.Options{BeforeWrite: guard, BeforeWriteRead: []string{"interfaces", "doh", "nameservers"}})
	if err == nil || !strings.Contains(err.Error(), "overlap") || len(r.batches) != 0 {
		t.Fatalf("foreign addition between plan and write was missed: %v %v", err, r.batches)
	}
}

type interruptedServiceRouter struct {
	*modelRouter
	failed bool
}

func (r *interruptedServiceRouter) Send(cmds []string) ([]rci.Result, error) {
	if !r.failed {
		r.failed = true
		_, _ = r.modelRouter.Send(cmds[:2])
		return nil, errors.New("interrupted batch")
	}
	return r.modelRouter.Send(cmds)
}

func TestServiceRoutePartialBatchRollsBack(t *testing.T) {
	r := &interruptedServiceRouter{modelRouter: &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}}
	j := &journal.Journal{Dir: t.TempDir()}
	decision := ServicePolicyDecision{Policy: ServiceAutomaticVPN, RequireVPN: true,
		Domains: []string{"api.video.example.com", "media.example.com"}}
	b, err := BuildServiceRoute(r.m, "video.example.com", "OpkgTun0", decision, nil)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := exec.Run(r, j, "service-route-partial", r.m.Clone(), b)
	if err != nil || outcome.Outcome.State != "failed" || !strings.Contains(outcome.Outcome.Reason, "compensated") ||
		r.m.Groups[ServiceRouteGroup("video.example.com")] != nil {
		t.Fatalf("partial batch was not rolled back: %+v %v", outcome, err)
	}
}

func TestServiceModeWithdrawalKeepsTrustedAndManualPolicy(t *testing.T) {
	r := &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}
	j := &journal.Journal{Dir: t.TempDir()}
	group := ServiceRouteGroup("video.example.com")
	for _, policy := range []ServicePolicy{ServiceAutomaticVPN, ServiceTrustedVPN, ServiceManualVPN} {
		in := ServicePolicyDecision{Policy: policy, RequireVPN: true, Domains: []string{"media.example.com"}}
		p, err := BuildServiceRoute(r.m, "video.example.com", "OpkgTun0", in, nil)
		if err != nil {
			t.Fatal(err)
		}
		if result, err := exec.Run(r, j, "enter-"+string(policy), r.m.Clone(), p); err != nil || result.Outcome.State != "done" {
			t.Fatalf("entry: %+v %v", result, err)
		}
		record := OwnedServiceRoute{Policy: policy, Image: ServiceRouteImageFor(r.m, group)}
		p, err = BuildServiceModeWithdrawal(r.m, "video.example.com", record)
		if err != nil || (len(p.Steps) != 0) != (policy == ServiceAutomaticVPN) {
			t.Fatalf("withdrawal of %s: %+v %v", policy, p, err)
		}
		r.m = ndm.ParseRunning(serviceRouteConfig)
	}
}

func TestServiceModeCapturedFailureToCompleteNightlyReturn(t *testing.T) {
	const service = "video.example.com"
	const api = "api.video.example.com"
	const media = "media.example.com"
	index, err := NewServiceCatalog([]CatalogService{{ID: service, Domains: []string{service, media}}})
	if err != nil {
		t.Fatal(err)
	}
	r := &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}
	j := &journal.Journal{Dir: t.TempDir()}
	in := ServicePolicyInput{Service: service, Dependencies: []ServiceDependency{
		{Host: api, Required: true}, {Host: media, Required: true},
	}}
	ok := ProbeResult{Open, "http 200"}
	d, err := index.DecideObserved(in, Result{Host: api, Outcome: Add, ServiceEvidence: ServiceEvidence{
		Direct: ProbeResult{Blocked, "http 451"}, VPN: ok,
	}})
	if err != nil || d.Policy != ServiceAutomaticVPN {
		t.Fatalf("entry decision: %+v %v", d, err)
	}
	apply := func(op string, decision ServicePolicyDecision, image *ServiceRouteImage) {
		t.Helper()
		p, err := BuildServiceRoute(r.m, service, "OpkgTun0", decision, image)
		if err != nil {
			t.Fatal(err)
		}
		out, err := exec.Run(r, j, op, r.m.Clone(), p)
		if err != nil || out.Outcome.State != "done" || !out.Outcome.Saved {
			t.Fatalf("%s: %+v %v", op, out, err)
		}
	}
	apply("group-enter", d, nil)
	group := ServiceRouteGroup(service)
	image := ServiceRouteImageFor(r.m, group)
	in.Policy, in.Nightly = ServiceAutomaticVPN, true
	in.CheckedAt = time.Unix(1000, 0)
	in.Probes = map[string]ServiceEvidence{media: {Direct: ok}}
	for i := 0; i < 4; i++ {
		d, err = index.Decide(in)
		if err != nil || d.Policy != ServiceAutomaticVPN || d.DirectStreak != 0 {
			t.Fatalf("partial round %d: %+v %v", i, d, err)
		}
		in.CheckedAt = in.CheckedAt.Add(time.Hour)
	}
	in.Probes[api] = ServiceEvidence{Direct: ok}
	for i := 0; i < 3; i++ {
		d, err = index.Decide(in)
		if err != nil || (d.Policy == ServiceDirect) != (i == 2) {
			t.Fatalf("complete round %d: %+v %v", i, d, err)
		}
		in.RecoveryScope, in.DirectStreak, in.LastSuccess = d.RecoveryScope, d.DirectStreak, d.LastSuccess
		in.CheckedAt = in.CheckedAt.Add(time.Hour)
	}
	apply("group-return", d, &image)
	if r.m.Groups[group] != nil || len(r.m.RoutesOf(group)) != 0 || len(r.m.RoutesOf("owner")) != 1 {
		t.Fatal("nightly return did not release only the automatic service")
	}
}

func TestServiceCommitRequiresExclusiveSupportAndChecksFreshRules(t *testing.T) {
	r := &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}
	j := &journal.Journal{Dir: t.TempDir()}
	in := ServicePolicyDecision{Policy: ServiceAutomaticVPN, RequireVPN: true, Domains: []string{"api.video.example.com"}}
	const service = "video.example.com"
	if _, err := CommitServiceRoute(r, j, "unverified", service, "OpkgTun0", in, false); err == nil || len(r.batches) != 0 {
		t.Fatalf("unverified exclusive route touched router: %v %v", err, r.batches)
	}
	record, err := CommitServiceRoute(r, j, "verified", service, "OpkgTun0", in, true)
	if err != nil || record == nil || record.Policy != ServiceAutomaticVPN ||
		record.Image != ServiceRouteImageFor(r.m, ServiceRouteGroup(service)) {
		t.Fatalf("saved route ownership: %+v %v", record, err)
	}
	r.m = ndm.ParseRunning(serviceRouteConfig)
	n := len(r.batches)
	j = &journal.Journal{Dir: t.TempDir()}
	reads := 0
	r.before = func() {
		reads++
		if reads == 2 {
			_ = r.m.Apply("object-group fqdn owner include video.example.com")
		}
	}
	if _, err = CommitServiceRoute(r, j, "overlap", service, "OpkgTun0", in, true); err == nil || len(r.batches) != n {
		t.Fatalf("fresh foreign edit was not preserved: %v %v", err, r.batches[n:])
	}
}

func TestServiceCommitOwnershipSurvivesProcessRestart(t *testing.T) {
	r := &modelRouter{m: ndm.ParseRunning(serviceRouteConfig)}
	path := t.TempDir()
	j := &journal.Journal{Dir: path}
	const service = "video.example.com"
	in := ServicePolicyDecision{Policy: ServiceAutomaticVPN, RequireVPN: true, Domains: []string{"media.example.com"}}
	if _, err := CommitServiceRoute(r, j, "enter", service, "OpkgTun0", in, true); err != nil {
		t.Fatal(err)
	}
	j = &journal.Journal{Dir: path}
	owned, err := RecoverServiceRouteOwnership(j, r.m, service)
	if err != nil || owned == nil || owned.Policy != ServiceAutomaticVPN {
		t.Fatalf("committed route lost its proof: %+v %v", owned, err)
	}
	edit := r.m.Clone()
	if err := edit.Apply("object-group fqdn " + ServiceRouteGroup(service) + " include foreign.example.com"); err != nil {
		t.Fatal(err)
	}
	if _, err := RecoverServiceRouteOwnership(j, edit, service); err == nil {
		t.Fatal("restart adopted an independently edited group")
	}
	leave := ServicePolicyDecision{Policy: ServicePerDomain}
	if _, err := CommitServiceRoute(r, j, "leave", service, "OpkgTun0", leave, false); err != nil {
		t.Fatal(err)
	}
	if owned, err := RecoverServiceRouteOwnership(j, r.m, service); err != nil || owned != nil {
		t.Fatalf("obsolete ownership survived withdrawal: %+v %v", owned, err)
	}
}

func TestKeenetic51GlobalExclusiveUsesDocumentedAutoReject(t *testing.T) {
	const service, tunnel = "video.example.com", "OpkgTun0"
	in := ServicePolicyDecision{Policy: ServiceAutomaticVPN, RequireVPN: true,
		Domains: []string{"media.example.com"}}
	m := ndm.ParseRunning(serviceRouteConfig)
	g := ServiceRouteGroup(service)
	p, err := BuildServiceRoute(m, service, tunnel, in, nil)
	if err != nil {
		t.Fatal(err)
	}
	for _, step := range p.Steps {
		if err := m.Apply(step.Cmd); err != nil {
			t.Fatal(err)
		}
	}
	routes := m.RoutesOf(g)
	if len(routes) != 1 || routes[0].Options != "auto reject" {
		t.Fatalf("global route must have KeeneticOS 5.1 auto reject, got %+v", routes)
	}
}

func TestKeenetic51GlobalExclusiveRequiresBothOptions(t *testing.T) {
	const tunnel = "OpkgTun0"
	d := ServicePolicyDecision{RequireVPN: true, Domains: []string{"media.example.com"}}
	for _, tc := range []struct {
		name, options string
		want          bool
	}{
		{"non-exclusive", "", false},
		{"floating", " auto", false},
		{"reject-without-auto", " reject", false},
		{"guarded", " auto reject", true},
		{"unknown", " auto reject future", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m := ndm.ParseRunning("object-group fqdn Video\n include media.example.com\n!\ndns-proxy\n route object-group Video " + tunnel + tc.options + "\n!\n")
			if err := VerifySelectedServiceRoute(m, "Video", tunnel, d); (err == nil) != tc.want {
				t.Fatalf("exclusive proof = %v, want %t (%v)", err == nil, tc.want, err)
			}
		})
	}
}
