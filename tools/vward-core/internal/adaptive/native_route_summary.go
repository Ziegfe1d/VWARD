package adaptive

import (
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"slices"
	"strings"
)

// NativeRouteSummary reuses a current narrow RCI snapshot. It never queries
// DNS, flash or routes per packet, and does not infer a client path from a row.
func NativeRouteSummary(m *ndm.Model) string {
	const proof = "saved=unverified effective=not_checked client_path=unverified"
	if m == nil || !m.Read["groups"] || !m.Read["routes"] {
		return "config=unread " + proof
	}
	exclusive, ordinary, unsupported, dangling := 0, 0, 0, 0
	for _, route := range m.Routes {
		if m.Groups[route.Group] == nil {
			dangling++
		}
		switch route.Options {
		case ndm.GlobalDNSRouteExclusiveOptions:
			exclusive++
		case "", "auto":
			ordinary++
		default:
			unsupported++
		}
	}
	ru := "absent"
	gr := m.Groups[RUWANGroup]
	routes := m.RoutesOf(RUWANGroup)
	if gr != nil || len(routes) > 0 {
		ru = "scope_hold"
		if gr != nil && len(gr.Other) == 0 && slices.Contains(gr.Include, "ru") && slices.Contains(gr.Include, "xn--p1ai") {
			ru = "target_hold"
			if len(routes) == 1 && validRUWANInterface(routes[0].Target) && (routes[0].Options == "" || routes[0].Options == "auto") {
				ru = "root_scope_observed"
				// Existing competing intent: never claim that a native WAN row wins
				// against VPN or a third-party list. Exclusion must cover the entire
				// foreign domain; overlap below an excluded child remains ambiguous.
				for name, g := range m.Groups {
					if strings.EqualFold(name, RUWANGroup) {
						continue
					}
					for _, r := range m.RoutesOf(name) {
						if strings.EqualFold(r.Target, routes[0].Target) {
							continue
						}
						for _, h := range g.Include {
							if serviceRouteOverlaps(h, gr.Include, gr.Exclude) {
								ru = "overlap_hold"
							}
						}
					}
				}
			}
		}
	}
	return fmt.Sprintf("config=observed exclusive=%d ordinary=%d unsupported=%d dangling=%d ru_config=%s %s", exclusive, ordinary, unsupported, dangling, ru, proof)
}
