package adaptive

import (
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

const (
	ruWANLegacyGroup = "AdaptiveAuto"
	ruWANLegacyLimit = 32
)

// RUWANLegacyPreview is a private offline model. It is deliberately not a
// plan.Plan, a receipt or a policy writer's input. A candidate is not proof of
// routing, IPv4/IPv6 coverage, shared-IP precedence or persisted state on a router.
type RUWANLegacyPreview struct {
	State           string   `json:"state"`
	Reason          string   `json:"reason,omitempty"`
	Eligible        []string `json:"eligible,omitempty"`
	Selected        []string `json:"selected,omitempty"`
	Preserved       []string `json:"preserved,omitempty"`
	ModeledUndo     bool     `json:"modeled_undo"`
	WriteAuthorized bool     `json:"write_authorized"`
	PacketPath      string   `json:"packet_path"`
}

// PreviewRUWANLegacy models an exact selection only after checking both supplied
// images and a veto inventory. It does not authenticate those inputs or access
// the device. Exact text (except line endings) avoids silently normalizing away
// unknown dependencies or changes in sections the model doesn't own.
func PreviewRUWANLegacy(running, startup, wan string, protected, selected []string) RUWANLegacyPreview {
	result := RUWANLegacyPreview{State: "hold", PacketPath: "unverified"}
	hold := func(reason string) RUWANLegacyPreview { result.Reason = reason; return result }
	if strings.TrimSpace(running) == "" || strings.TrimSpace(startup) == "" ||
		strings.ContainsRune(running, 0) || strings.ContainsRune(startup, 0) {
		return hold("snapshot_incomplete")
	}
	if strings.ReplaceAll(running, "\r\n", "\n") != strings.ReplaceAll(startup, "\r\n", "\n") {
		return hold("snapshot_mismatch")
	}
	if protected == nil || len(protected) > 300 {
		return hold("protected_inventory_unreadable")
	}
	for _, name := range protected {
		if name == "" || normalizeName(name) != name {
			return hold("protected_inventory_unreadable")
		}
	}
	m := ndm.ParseRunning(running)
	for _, area := range []string{"groups", "routes", "interfaces", "doh", "nameservers", "iproutes"} {
		if !m.Read[area] {
			return hold("snapshot_incomplete")
		}
	}
	if !validRUWANInterface(wan) || !slices.Contains(m.Interfaces, wan) {
		return hold("wan_unknown")
	}
	if !m.ServiceGroupNameUnused(RUWANGroup) {
		return hold("target_occupied")
	}
	if m.DNSFilterMayApply || len(m.DNSOther) != 0 {
		return hold("dns_policy_unknown")
	}
	group := m.Groups[ruWANLegacyGroup]
	routes := m.RoutesOf(ruWANLegacyGroup)
	if !m.GroupHasOnlyRouteReference(ruWANLegacyGroup) || len(group.Other) != 0 ||
		len(group.Include)+len(group.Exclude) > 300 || routes[0].Options != "auto" ||
		!IsDNSAutoTunnel(strings.ToLower(routes[0].Target)) || !slices.Contains(m.Interfaces, routes[0].Target) {
		return hold("legacy_scope_unknown")
	}

	roots := append([]string{"ru", "xn--p1ai"}, ruOtherSuffixes...)
	scope := func(raw string) string {
		return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(raw), "*."), ".")
	}
	var veto []string
	veto = append(veto, group.Exclude...)
	veto = append(veto, protected...)
	for name, g := range m.Groups {
		if name != ruWANLegacyGroup {
			veto = append(veto, g.Include...)
		}
	}
	for _, row := range m.DoH {
		if row.Domain != "" {
			veto = append(veto, row.Domain)
		}
	}
	for _, row := range m.NameServers {
		if row.Domain != "" {
			veto = append(veto, row.Domain)
		}
	}

	eligible := []string{}
	for i, name := range group.Include {
		h := scope(name)
		if !serviceRouteOverlaps(h, roots, nil) {
			continue
		}
		if suffixOf(h, roots) == "" || slices.Contains(roots, h) || normalizeName(name) != name {
			return hold("overlap_unmodeled")
		}
		if (RUWANPolicy{Enabled: true}).Decide(name, RUWANAutomatic) != RUWANViaProvider {
			continue
		}
		blocked := false
		for k, other := range group.Include {
			if k != i && domainsOverlap(name, scope(other)) {
				blocked = true
				break
			}
		}
		for _, other := range veto {
			if domainsOverlap(name, scope(other)) {
				blocked = true
				break
			}
		}
		if !blocked {
			eligible = append(eligible, name)
		}
	}
	if len(eligible) > ruWANLegacyLimit {
		return hold("review_budget")
	}
	slices.Sort(eligible)
	if len(selected) == 0 {
		if len(eligible) == 0 {
			return hold("no_reviewable_selection")
		}
		result.State, result.Eligible = "review", eligible
		return result
	}
	if len(selected) > ruWANLegacyLimit {
		return hold("selection_unreviewed")
	}
	picked := make(map[string]bool, len(selected))
	for _, name := range selected {
		if picked[name] || !slices.Contains(eligible, name) {
			return hold("selection_unreviewed")
		}
		picked[name] = true
	}

	projection := previewRUWAN(m, wan, picked, protected)
	if projection.State != "candidate" {
		return hold("overlap_unmodeled")
	}
	// The commands below only touch a clone. An actual live transition would
	// require admission and atomic/barrier semantics, not reuse this sequence.
	post := m.Clone()
	for _, name := range selected {
		if err := post.Apply("object-group fqdn " + ruWANLegacyGroup + " exclude " + name); err != nil {
			return hold("projection_failed")
		}
	}
	for _, step := range projection.Steps {
		if err := post.Apply(step.Cmd); err != nil {
			return hold("projection_failed")
		}
	}
	target := post.RoutesOf(RUWANGroup)
	if len(target) != 1 || target[0].Target != wan || post.Groups[RUWANGroup] == nil ||
		!slices.Equal(post.Groups[RUWANGroup].Exclude, projection.Excluded) ||
		!slices.Equal(group.Include, post.Groups[ruWANLegacyGroup].Include) || !ruWANUntouched(m, post) {
		return hold("projection_failed")
	}
	for _, name := range selected {
		if !slices.Contains(post.Groups[ruWANLegacyGroup].Exclude, name) ||
			slices.Contains(post.Groups[RUWANGroup].Exclude, name) {
			return hold("projection_failed")
		}
	}
	for i := len(projection.Steps) - 1; i >= 0; i-- {
		if err := post.Apply(projection.Steps[i].Undo); err != nil {
			return hold("rollback_unverified")
		}
	}
	for _, name := range selected {
		if err := post.Apply("no object-group fqdn " + ruWANLegacyGroup + " exclude " + name); err != nil {
			return hold("rollback_unverified")
		}
	}
	if post.Groups[RUWANGroup] != nil || len(post.RoutesOf(RUWANGroup)) != 0 || !ruWANUntouched(m, post) ||
		m.Fingerprint("group:"+ruWANLegacyGroup) != post.Fingerprint("group:"+ruWANLegacyGroup) {
		return hold("rollback_unverified")
	}
	result.State, result.Eligible, result.Preserved, result.ModeledUndo = "candidate", eligible, projection.Excluded, true
	result.Selected = slices.Clone(selected)
	slices.Sort(result.Selected)
	return result
}

func ruWANUntouched(before, after *ndm.Model) bool {
	if !slices.Equal(before.DoH, after.DoH) || !slices.Equal(before.NameServers, after.NameServers) ||
		!slices.Equal(before.IPRoutes, after.IPRoutes) || !slices.Equal(before.Interfaces, after.Interfaces) ||
		!slices.Equal(before.DNSOther, after.DNSOther) || before.DNSFilterMayApply != after.DNSFilterMayApply {
		return false
	}
	for group := range before.Groups {
		if before.Fingerprint("route:"+group) != after.Fingerprint("route:"+group) ||
			group != ruWANLegacyGroup && before.Fingerprint("group:"+group) != after.Fingerprint("group:"+group) {
			return false
		}
	}
	return true
}
