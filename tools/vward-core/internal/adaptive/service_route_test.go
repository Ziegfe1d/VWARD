package adaptive

import (
	"errors"
	"strings"
	"testing"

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
		routes[0].Target != "OpkgTun0" || routes[0].Options != "" {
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
