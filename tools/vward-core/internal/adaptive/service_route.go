package adaptive

import (
	"crypto/sha256"
	"fmt"
	"slices"
	"strings"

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
