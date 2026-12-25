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
	return commitServiceRoute(r, j, op, service, tunnel, decision, exclusiveVerified, nil, false, nil)
}

// CommitServiceRouteIf retains the VWARD group on withdrawal, and requires
// the ownership image on which a runtime withdrawal decision was based.
func CommitServiceRouteIf(r exec.Router, j *journal.Journal, op, service, tunnel string, decision ServicePolicyDecision, exclusiveVerified bool, expected *ServiceRouteImage, currentMode func() error) (*OwnedServiceRoute, error) {
	if (decision.Policy == ServiceDirect || decision.Policy == ServicePerDomain) && expected == nil {
		return nil, fmt.Errorf("service route: withdrawal requires an ownership image")
	}
	return commitServiceRoute(r, j, op, service, tunnel, decision, exclusiveVerified, expected, true, currentMode)
}

func commitServiceRoute(r exec.Router, j *journal.Journal, op, service, tunnel string, decision ServicePolicyDecision, exclusiveVerified bool, expected *ServiceRouteImage, retain bool, currentMode func() error) (*OwnedServiceRoute, error) {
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
	if expected != nil && (record == nil || record.Image != *expected || record.Policy != ServiceAutomaticVPN) {
		return nil, fmt.Errorf("service route: automatic ownership changed since the WAN check")
	}
	var image *ServiceRouteImage
	if record != nil {
		image = &record.Image
	}
	group := ServiceRouteGroup(service)
	staged := record == nil && decision.RequireVPN && untouchedStagedServiceGroup(j, model, group)
	if staged {
		pre := ServiceRouteImageFor(model, group)
		image = &pre
	}
	build := func(m *ndm.Model) (*plan.Plan, error) {
		for _, area := range scope {
			if !m.Read[area] {
				return nil, fmt.Errorf("service route: incomplete configuration area %s", area)
			}
		}
		if currentMode != nil {
			if err := currentMode(); err != nil {
				return nil, err
			}
		}
		if staged && !untouchedStagedServiceGroup(j, m, group) {
			return nil, fmt.Errorf("service route: staged group %s changed", group)
		}
		if retain && expected != nil {
			if m.Groups[group] == nil || *expected != ServiceRouteImageFor(m, group) {
				return nil, fmt.Errorf("service route: automatic ownership changed before withdrawal")
			}
			// Remove only the automatically managed members and route.
			// Empty groups are left for the separate list lifecycle.
			return plan.Build(m, plan.Desired{Groups: []plan.Group{{Name: group, SetExclude: true}},
				OwnedGroups: map[string]bool{group: true}, GlobalExclusiveGroups: map[string]bool{group: true}}, nil)
		}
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
	var next *OwnedServiceRoute
	if post.Groups[group] != nil {
		policy := decision.Policy
		if policy == ServicePerDomain {
			policy = ServiceDirect
		}
		next = &OwnedServiceRoute{Policy: policy, Image: ServiceRouteImageFor(post, group)}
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

// BuildServiceRoute plans a global Default-policy group for one service.
// The caller still needs target firmware/egress evidence and serialized writes;
// the documented options alone do not prove the actual traffic path.
func BuildServiceRoute(model *ndm.Model, service, tunnel string, decision ServicePolicyDecision, owned *ServiceRouteImage) (*plan.Plan, error) {
	return buildServiceRoute(model, ServiceRouteGroup(service), tunnel, decision, owned)
}

// VerifySelectedServiceRoute reuses an existing service group while keeping
// its membership proof and any owner exclusions intact.
func VerifySelectedServiceRoute(model *ndm.Model, group, tunnel string, decision ServicePolicyDecision) error {
	if !decision.RequireVPN || len(decision.Domains) == 0 {
		return fmt.Errorf("service route: selected service has no verified scope")
	}
	if !model.Read["groups"] || !model.Read["routes"] {
		return fmt.Errorf("service route: selected group state is incomplete")
	}
	current := model.Groups[group]
	routes := model.RoutesOf(group)
	if current == nil || len(routes) != 1 || !strings.EqualFold(routes[0].Target, tunnel) || routes[0].Options != ndm.GlobalDNSRouteExclusiveOptions {
		return fmt.Errorf("service route: selected group lacks a verified exclusive route")
	}
	for _, name := range decision.Domains {
		if suffixOf(name, current.Include) == "" || suffixOf(name, current.Exclude) != "" {
			return fmt.Errorf("service route: selected group does not cover %s", name)
		}
	}
	for _, name := range decision.Exclude {
		if suffixOf(name, current.Include) != "" && suffixOf(name, current.Exclude) == "" {
			return fmt.Errorf("service route: selected group lacks exclusion %s", name)
		}
	}
	return nil
}

// VerifyServiceRecoveryScope confirms that the known functions still describe
// the whole group. Membership learned after the bindings were prepared must
// remain routed until the service can be evaluated with that dependency.
func VerifyServiceRecoveryScope(model *ndm.Model, service string, decision ServicePolicyDecision) error {
	group := ServiceRouteGroup(service)
	routes := model.RoutesOf(group)
	if decision.Incomplete || len(routes) != 1 {
		return fmt.Errorf("service route: %s has incomplete recovery scope", service)
	}
	if err := VerifySelectedServiceRoute(model, group, routes[0].Target, decision); err != nil {
		return err
	}
	current := model.Groups[group]
	for _, host := range current.Include {
		if suffixOf(host, current.Exclude) == "" && suffixOf(host, decision.Domains) == "" {
			return fmt.Errorf("service route: recovery scope does not include %s in %s", host, group)
		}
	}
	return nil
}

func buildServiceRoute(model *ndm.Model, group, tunnel string, decision ServicePolicyDecision, owned *ServiceRouteImage) (*plan.Plan, error) {
	if group == "" || !model.Read["groups"] || !model.Read["routes"] {
		return nil, fmt.Errorf("service route: service, groups and routes are required")
	}
	current := model.Groups[group]
	routes := model.RoutesOf(group)
	if current != nil || len(routes) != 0 {
		if current == nil || owned == nil || *owned != ServiceRouteImageFor(model, group) {
			return nil, fmt.Errorf("service route: %s has no matching ownership record", group)
		}
		if len(routes) > 1 || (len(routes) == 1 && routes[0].Options != ndm.GlobalDNSRouteExclusiveOptions) {
			return nil, fmt.Errorf("service route: %s has an unsupported existing policy", group)
		}
		if len(current.Other) != 0 {
			return nil, fmt.Errorf("service route: %s contains unsupported statements", group)
		}
	}
	desired := plan.Group{Name: group}
	switch {
	case vpnPolicy(decision.Policy) && decision.RequireVPN:
		if decision.Incomplete {
			return nil, fmt.Errorf("service route: required scope is incomplete")
		}
		i := slices.IndexFunc(model.Interfaces, func(name string) bool { return strings.EqualFold(name, tunnel) })
		if !model.Read["interfaces"] || !model.Read["doh"] || !model.Read["nameservers"] ||
			i < 0 || !IsDNSAutoTunnel(strings.ToLower(tunnel)) {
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
		desired.Target, desired.Include, desired.Exclude = model.Interfaces[i], decision.Domains, decision.Exclude
		desired.Options, desired.SetExclude = ndm.GlobalDNSRouteExclusiveOptions, true
	case decision.Policy == ServiceDirect && !decision.RequireVPN:
		desired.Delete = true
		if current == nil {
			return &plan.Plan{}, nil
		}
	default:
		return &plan.Plan{}, nil
	}
	want := plan.Desired{Groups: []plan.Group{desired}, OwnedGroups: map[string]bool{group: true}, GlobalExclusiveGroups: map[string]bool{group: true}}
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
