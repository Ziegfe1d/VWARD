package adaptive

import (
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

const RUWANGroup = ndm.RUWANGroupName

type RUWANPreview struct {
	State    string      `json:"state"`
	Reason   string      `json:"reason,omitempty"`
	Excluded []string    `json:"excluded,omitempty"`
	Steps    []plan.Step `json:"steps,omitempty"`
}

// PreviewRUWAN computes the first-install transaction for a saved snapshot.
// A candidate is only a model result: it does not prove that the target
// firmware accepts public suffixes, exclusion precedence, or WAN egress.
// Existing VWARD groups need a separate journal-backed ownership check.
func PreviewRUWAN(m *ndm.Model, wan string) RUWANPreview {
	return previewRUWAN(m, wan, nil, nil)
}

// Legacy selections and explicit protected names only enter via the private
// offline model. They are not consulted by any on-router architectural gate.
func previewRUWAN(m *ndm.Model, wan string, picked map[string]bool, protected []string) RUWANPreview {
	if m == nil {
		return RUWANPreview{State: "unknown", Reason: "configuration missing"}
	}
	for _, area := range []string{"groups", "routes", "interfaces", "doh", "nameservers"} {
		if !m.Read[area] {
			return RUWANPreview{State: "unknown", Reason: "area not read: " + area}
		}
	}
	// The requested WAN must be an exact existing interface from trusted
	// device context. Tunnels and arbitrary CLI text are not allowed.
	if !slices.Contains(m.Interfaces, wan) || !validRUWANInterface(wan) {
		return RUWANPreview{State: "unknown", Reason: "WAN interface not established"}
	}
	if !m.ServiceGroupNameUnused(RUWANGroup) {
		return RUWANPreview{State: "conflict", Reason: "RU WAN group already exists without ownership proof"}
	}
	if m.DNSFilterMayApply || len(m.DNSOther) != 0 {
		return RUWANPreview{State: "unknown", Reason: "active DNS filtering may change the observed path"}
	}
	roots := append([]string{"ru", "xn--p1ai"}, ruOtherSuffixes...)
	scope := func(raw string) string {
		return strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(raw), "*."), ".")
	}
	for _, route := range m.Routes {
		if m.Groups[route.Group] == nil {
			return RUWANPreview{State: "unknown", Reason: "route references missing group: " + route.Group}
		}
	}
	exclusions := map[string]bool{}
	for _, name := range protected {
		if serviceRouteOverlaps(name, roots, nil) {
			if suffixOf(name, roots) == name {
				return RUWANPreview{State: "conflict", Reason: "protected root overlaps RU WAN"}
			}
			exclusions[name] = true
		}
	}
	for _, group := range m.GroupOrder {
		g := m.Groups[group]
		routes := m.RoutesOf(group)
		for _, raw := range g.Include {
			name := scope(raw)
			if name == "" || !serviceRouteOverlaps(name, roots, nil) {
				continue
			}
			if len(routes) == 1 && routes[0].Target == wan {
				continue
			}
			if strings.EqualFold(group, ruWANLegacyGroup) {
				if picked == nil {
					return RUWANPreview{State: "conflict", Reason: "legacy automatic membership requires migration: " + name}
				}
				if picked[raw] {
					continue
				}
			}
			root := suffixOf(name, roots)
			if root == "" || root == name || normalizeName(name) != name || len(g.Other) != 0 {
				return RUWANPreview{State: "conflict", Reason: "protected scope overlaps RU WAN: " + group + " / " + name}
			}
			exclusions[name] = true
		}
	}
	for _, row := range m.DoH {
		if serviceRouteOverlaps(row.Domain, roots, nil) && !exclusions[scope(row.Domain)] {
			return RUWANPreview{State: "conflict", Reason: "domain-specific DoH needs verified precedence: " + row.Domain}
		}
	}
	for _, row := range m.NameServers {
		if serviceRouteOverlaps(row.Domain, roots, nil) && !exclusions[scope(row.Domain)] {
			return RUWANPreview{State: "conflict", Reason: "domain-specific DNS needs verified precedence: " + row.Domain}
		}
	}
	if len(roots)+len(exclusions) > 300 {
		return RUWANPreview{State: "conflict", Reason: "group exceeds native capacity"}
	}
	exclude := make([]string, 0, len(exclusions))
	for x := range exclusions {
		exclude = append(exclude, x)
	}
	slices.Sort(exclude)
	want := plan.Desired{Groups: []plan.Group{{Name: RUWANGroup, Include: roots, Exclude: exclude,
		SetExclude: true, Target: wan}}, OwnedGroups: map[string]bool{RUWANGroup: true}}
	result, err := plan.Build(m, want, nil)
	if err != nil {
		return RUWANPreview{State: "conflict", Reason: err.Error()}
	}
	if len(result.Refused) != 0 {
		return RUWANPreview{State: "conflict", Reason: strings.Join(result.Refused, "; ")}
	}
	return RUWANPreview{State: "candidate", Excluded: exclude, Steps: result.Steps}
}

func validRUWANInterface(wan string) bool {
	// Limit to recognized physical or provider link types. A LAN bridge,
	// VPN or policy name may be present in running-config but is not a WAN.
	for _, prefix := range []string{"PPPoE", "IPoE", "GigabitEthernet", "FastEthernet", "UsbLte", "UsbModem"} {
		n, ok := strings.CutPrefix(wan, prefix)
		if !ok || n == "" || len(n) > 8 || strings.HasPrefix(n, ".") || strings.HasSuffix(n, ".") || strings.Count(n, ".") > 1 {
			continue
		}
		if strings.IndexFunc(n, func(r rune) bool { return (r < '0' || r > '9') && r != '.' }) < 0 {
			return true
		}
	}
	return false
}
