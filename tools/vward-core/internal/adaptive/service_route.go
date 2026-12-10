package adaptive

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

// ServiceRouteImage is the configuration image associated with a previously
// verified ownership record. An image read from an arbitrary group grants no
// authority to adopt it.
type ServiceRouteImage struct {
	Group string `json:"group"`
	Route string `json:"route"`
}

type OwnedServiceRoute struct {
	Policy ServicePolicy     `json:"policy"`
	Image  ServiceRouteImage `json:"image"`
}

// BuildServiceModeWithdrawal removes a grouped automatic assignment when the
// owner returns to per-domain routing, or before downgrading it. An explicit
// VPN policy retains its route.
func BuildServiceModeWithdrawal(model *ndm.Model, service string, record OwnedServiceRoute) (*plan.Plan, error) {
	if record.Policy != ServiceAutomaticVPN {
		return &plan.Plan{}, nil
	}
	return BuildServiceRoute(model, service, "", ServicePolicyDecision{Policy: ServiceDirect}, &record.Image)
}

// CommitServiceRoute uses the full configuration reader and the existing
// journal. The caller serializes running-config changes. exclusiveVerified
// must apply to the requested tunnel on this firmware.
func CommitServiceRoute(r exec.Router, j *journal.Journal, op, service, tunnel string, decision ServicePolicyDecision, exclusiveVerified bool) (*OwnedServiceRoute, error) {
	if decision.RequireVPN && !exclusiveVerified {
		return nil, fmt.Errorf("service route: exclusive routing is unverified")
	}
	scope := []string{"groups", "routes", "interfaces", "doh", "nameservers"}
	model, err := r.Read(scope)
	if err != nil {
		return nil, err
	}
	record, err := RecoverServiceRouteOwnership(j, model, service)
	if err != nil {
		return nil, err
	}
	var image *ServiceRouteImage
	if record != nil {
		image = &record.Image
	}
	build := func(m *ndm.Model) (*plan.Plan, error) {
		if decision.Policy == ServicePerDomain && record != nil {
			return BuildServiceModeWithdrawal(m, service, *record)
		}
		return BuildServiceRoute(m, service, tunnel, decision, image)
	}
	p, err := build(model)
	if err != nil || len(p.Steps) == 0 {
		return record, err
	}
	post := model.Clone()
	for _, step := range p.Steps {
		if err := post.Apply(step.Cmd); err != nil {
			return record, err
		}
	}
	group := ServiceRouteGroup(service)
	var next *OwnedServiceRoute
	if post.Groups[group] != nil {
		next = &OwnedServiceRoute{Policy: decision.Policy, Image: ServiceRouteImageFor(post, group)}
	}
	if j.State(op) != "absent" {
		return record, journal.ErrReused
	}
	if err := j.Gate(); err != nil {
		return record, err
	}
	if err := saveServiceOwnership(j, service, serviceRouteOwnership{Operation: op, Before: record, After: next}); err != nil {
		return record, err
	}
	outcome, err := exec.RunWith(r, j, op, model, p, exec.Options{
		BeforeWriteRead: scope,
		BeforeWrite: func(current *ndm.Model) error {
			_, err := build(current)
			return err
		},
	})
	if err != nil {
		return record, err
	}
	if outcome.Outcome.State != "done" || !j.Saved(op) {
		return record, fmt.Errorf("service route: operation %s state %s, saved=%t", op, outcome.Outcome.State, outcome.Outcome.Saved)
	}
	return next, nil
}

func ServiceRouteGroup(service string) string {
	sum := sha256.Sum256([]byte(service))
	return fmt.Sprintf("VwardService-%x", sum[:8])
}

func ServiceRouteImageFor(model *ndm.Model, group string) ServiceRouteImage {
	return ServiceRouteImage{
		Group: fmt.Sprintf("%x", sha256.Sum256([]byte(model.Fingerprint("group:"+group)))),
		Route: fmt.Sprintf("%x", sha256.Sum256([]byte(model.Fingerprint("route:"+group)))),
	}
}

// BuildServiceRoute plans an isolated group for one service. The route with
// empty options is the candidate exclusive syntax for the fixture. A live
// caller must establish support on the target firmware and serialize writes.
func BuildServiceRoute(model *ndm.Model, service, tunnel string, decision ServicePolicyDecision, owned *ServiceRouteImage) (*plan.Plan, error) {
	if service == "" || !model.Read["groups"] || !model.Read["routes"] {
		return nil, fmt.Errorf("service route: service, groups and routes are required")
	}
	group := ServiceRouteGroup(service)
	current := model.Groups[group]
	routes := model.RoutesOf(group)
	if current != nil || len(routes) != 0 {
		if current == nil || owned == nil || *owned != ServiceRouteImageFor(model, group) {
			return nil, fmt.Errorf("service route: %s has no matching ownership record", group)
		}
		if len(routes) > 1 || (len(routes) == 1 && routes[0].Options != "") {
			return nil, fmt.Errorf("service route: %s has an unsupported existing policy", group)
		}
		if len(current.Other) != 0 {
			return nil, fmt.Errorf("service route: %s contains unsupported statements", group)
		}
	}
	desired := plan.Group{Name: group}
	switch {
	case vpnPolicy(decision.Policy) && decision.RequireVPN:
		if !model.Read["interfaces"] || !model.Read["doh"] || !model.Read["nameservers"] ||
			!slices.Contains(model.Interfaces, tunnel) ||
			!IsDNSAutoTunnel(strings.ToLower(tunnel)) {
			return nil, fmt.Errorf("service route: tunnel is unverified")
		}
		if len(decision.Domains) == 0 || len(decision.Domains)+len(decision.Exclude) > 300 {
			return nil, fmt.Errorf("service route: group scope is empty or exceeds capacity")
		}
		for _, name := range append(slices.Clone(decision.Domains), decision.Exclude...) {
			if name == "" || normalizeName(name) != name {
				return nil, fmt.Errorf("service route: invalid group name entry %q", name)
			}
		}
		for _, name := range decision.Exclude {
			if suffixOf(name, decision.Domains) == "" || slices.Contains(decision.Domains, name) {
				return nil, fmt.Errorf("service route: exclusion outside group scope or at its root")
			}
		}
		for other, foreign := range model.Groups {
			if other == group {
				continue
			}
			for _, name := range foreign.Include {
				if serviceRouteOverlaps(name, decision.Domains, decision.Exclude) {
					return nil, fmt.Errorf("service route: group overlap with %s in %s", name, other)
				}
			}
		}
		for _, row := range model.DoH {
			if serviceRouteOverlaps(row.Domain, decision.Domains, decision.Exclude) {
				return nil, fmt.Errorf("service route: Smart DNS overlap with %s", row.Domain)
			}
		}
		for _, row := range model.NameServers {
			if serviceRouteOverlaps(row.Domain, decision.Domains, decision.Exclude) {
				return nil, fmt.Errorf("service route: name server overlap with %s", row.Domain)
			}
		}
		desired.Target, desired.Include, desired.Exclude = tunnel, decision.Domains, decision.Exclude
		desired.SetExclude = true
	case decision.Policy == ServiceDirect && !decision.RequireVPN:
		desired.Delete = true
		if current == nil {
			return &plan.Plan{}, nil
		}
	default:
		return &plan.Plan{}, nil
	}
	want := plan.Desired{Groups: []plan.Group{desired}, OwnedGroups: map[string]bool{group: true}}
	result, err := plan.Build(model, want, nil)
	if err != nil {
		return nil, err
	}
	if len(result.Refused) != 0 {
		return nil, fmt.Errorf("service route: group plan refused: %s", strings.Join(result.Refused, ", "))
	}
	return result, nil
}

// A root server entry applies globally. Domain-specific rules are the ones
// that would overlap a proposed service group.
func serviceRouteOverlaps(name string, domains, exclude []string) bool {
	name = strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(name), "*."), ".")
	if name == "" || suffixOf(name, exclude) != "" {
		return false
	}
	for _, planned := range domains {
		if domainsOverlap(name, planned) {
			return true
		}
	}
	return false
}
