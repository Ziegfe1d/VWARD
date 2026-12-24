package main

import (
	"maps"
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// deriveLifecycleSelections is only in-memory candidate identification for a
// membership-only transaction. Existing native route policy is the authority;
// no enable, owner claim, route create, or local preference is written. A name
// alone is not evidence. Unbound lists must have a unique catalog alias and
// exact unique canonical anchor already included. Ambiguous duplicate aliases
// or groups never become inferred candidates. Independent full authority/CAS
// checks in nativeLifecycleImage still run before any real mutation.
func deriveLifecycleSelections(m *ndm.Model, inputs *serviceInputs, selected map[string]serviceSelection, tunnel string) map[string]serviceSelection {
	if m == nil || inputs == nil || inputs.catalog == nil || len(m.Groups) > 1024 {
		return selected
	}
	out := maps.Clone(selected)
	if out == nil {
		out = map[string]serviceSelection{}
	}
	aliases := map[string]string{}
	ambiguous := map[string]bool{}
	for _, id := range inputs.catalog.ServiceIDs() {
		names := []string{strings.ToLower(id)}
		if lc.ValidHost(id) {
			first, _, _ := strings.Cut(id, ".")
			names = append(names, first)
		}
		for _, n := range names {
			if prev := aliases[n]; prev != "" && prev != id {
				ambiguous[n] = true
			}
			aliases[n] = id
		}
	}
	selectedGroups := map[string]bool{}
	for _, sel := range selected {
		selectedGroups[strings.ToLower(sel.group)] = true
	}
	candidate := map[string]string{}
	dups := map[string]bool{}
	for name, g := range m.Groups {
		if g == nil {
			continue
		}
		alias := strings.ToLower(name)
		// Keenetic UI may assign a generic object name (domain-list25)
		// and preserve the user's exact display name in description. Either
		// is only a hint; conflicting recognized identities are a veto.
		description := strings.TrimSpace(g.Description)
		if len(description) >= 2 && description[0] == '"' && description[len(description)-1] == '"' {
			description = description[1 : len(description)-1]
		}
		description = strings.ToLower(description)
		id := aliases[alias]
		other := aliases[description]
		if ambiguous[alias] || ambiguous[description] || (id != "" && other != "" && id != other) {
			continue
		}
		if id == "" {
			id = other
		}
		if id == "" || inputs.byID[id].Service == "" || selectedGroups[alias] || selected[id].group != "" || !detachedName.MatchString(name) || len(g.Other) > 0 {
			continue
		}
		routes := m.RoutesOf(name)
		if len(routes) != 1 || !strings.EqualFold(routes[0].Target, tunnel) || (routes[0].Options != "auto" && routes[0].Options != ndm.GlobalDNSRouteExclusiveOptions) || !adaptive.IsDNSAutoTunnel(strings.ToLower(tunnel)) {
			continue
		}
		anchor := id
		if !lc.ValidHost(id) {
			anchor = ""
			for _, d := range inputs.byID[id].Dependencies {
				if !d.Required || d.Excluded {
					continue
				}
				if anchor != "" && anchor != d.Host {
					anchor = ""
					break
				}
				anchor = d.Host
			}
		}
		if !lc.ValidHost(anchor) || !slices.Contains(g.Include, anchor) {
			continue
		}
		excluded := false
		for _, x := range g.Exclude {
			if detachedOverlap(x, anchor) {
				excluded = true
				break
			}
		}
		owner, why := inputs.catalog.MemberService(anchor)
		if excluded || owner != id || why != "" {
			continue
		}
		if prev := candidate[id]; prev != "" && prev != name {
			dups[id] = true
		}
		candidate[id] = name
	}
	for id, g := range candidate {
		if !dups[id] {
			out[id] = serviceSelection{group: g, pin: "auto"}
		}
	}
	return out
}

// nativeLifecycleCandidate is the actual narrow worker admission gate. No
// additional router reads occur unless one valid exact mixed member has an
// existing same-target/same-option destination. Full checks remain mandatory.
func nativeLifecycleCandidate(working *ndm.Model, inputs *serviceInputs, selected map[string]serviceSelection, tunnel string) bool {
	key := nativeLifecycleCandidateKey(working, inputs, selected, tunnel)
	return key != "" && key != "candidate_budget_exceeded"
}

// The key covers the actual relevant candidate generation only. Unrelated
// runtime group churn does not defeat backoff. A change to source/destination
// contents, routes, local service identity or eligible exact candidate does.
func nativeLifecycleCandidateKey(working *ndm.Model, inputs *serviceInputs, selected map[string]serviceSelection, tunnel string) string {
	if _, ok := domaininventory.CurrentSummary(working, nil); !ok || inputs == nil {
		return ""
	}
	sels := deriveLifecycleSelections(working, inputs, selected, tunnel)
	if len(sels) < 2 {
		return ""
	}
	eligible := func(sel serviceSelection) (ndm.Route, bool) {
		if sel.group == "" || (sel.pin != "auto" && !strings.EqualFold(sel.pin, tunnel)) || working.Groups[sel.group] == nil {
			return ndm.Route{}, false
		}
		rs := working.RoutesOf(sel.group)
		if len(rs) != 1 || !strings.EqualFold(rs[0].Target, tunnel) || (rs[0].Options != "auto" && rs[0].Options != ndm.GlobalDNSRouteExclusiveOptions) {
			return ndm.Route{}, false
		}
		return rs[0], true
	}
	var keys []string
	for id, sel := range sels {
		src, ok := eligible(sel)
		if !ok {
			continue
		}
		for _, h := range working.Groups[sel.group].Include {
			other, why := inputs.catalog.MemberService(h)
			if !lc.ValidHost(h) || why != "" || other == "" || other == id {
				continue
			}
			dst, ok := eligible(sels[other])
			if ok && dst.Group != src.Group && dst.Target == src.Target && dst.Options == src.Options && !nativeStageExcluded(working, h) {
				if len(keys) >= 16 {
					return "candidate_budget_exceeded"
				}
				keys = append(keys, lc.Digest([]any{id, other, sel.pin, sels[other].pin, h, src.Group, dst.Group, working.Fingerprint("group:" + src.Group), working.Fingerprint("group:" + dst.Group), src, dst}))
			}
		}
	}
	if len(keys) == 0 {
		return ""
	}
	slices.Sort(keys)
	return lc.Digest(keys)
}

// Back off an unchanged candidate that reached expensive native admission or
// readback. A narrow no-candidate result does not delay a newly eligible list.
func nativeLifecycleHoldBackoff(reason string) bool {
	switch reason {
	case "destination_saved_waiting_forwarding_proof", "native_inventory_unverified", "inventory_changed", "local_authority_unverified", "routing_admission_unavailable", "stage_receipt_unverified", "candidate_budget_exceeded", "parent_coverage_only", "no_safe_exact_move", "native_phase_budget_unverified":
		return true
	}
	return false
}
