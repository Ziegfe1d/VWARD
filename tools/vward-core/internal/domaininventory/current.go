package domaininventory

import (
	"fmt"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// CurrentSummary reuses a completed normal narrow refresh, not a second RCI
// read. Counts are not an inventory of firmware or external references.
func CurrentSummary(m *ndm.Model, classify func(string) (string, string)) (string, bool) {
	if m == nil || !m.Read["groups"] || !m.Read["routes"] || !m.Read["doh"] || len(m.Groups) > 1024 || len(m.Routes) > 4096 {
		return "", false
	}
	include, exclude, total := 0, 0, 0
	seen := map[string]bool{}
	for k, g := range m.Groups {
		id := strings.ToLower(k)
		if g == nil || !name.MatchString(k) || g.Name != k || seen[id] || len(g.Include)+len(g.Exclude) > 300 || len(g.Other) > 0 {
			return "", false
		}
		seen[id] = true
		include += len(g.Include)
		exclude += len(g.Exclude)
		total += len(g.Include) + len(g.Exclude)
		if total > 8192 {
			return "", false
		}
	}
	// Excluded subtrees cannot constitute affirmative service membership. Hold
	// partial parent-child overlaps as well; do not infer an automatic relocation.
	mixed := -1
	if classify != nil {
		mixed = 0
		budget := 0
		for _, g := range m.Groups {
			owner := ""
			for _, h := range g.Include {
				if len(h) > 253 {
					return "", false
				}
				skip := false
				for _, x := range g.Exclude {
					budget++
					if budget > 65536 {
						return "", false
					}
					if h == x || strings.HasSuffix(h, "."+x) || strings.HasSuffix(x, "."+h) {
						skip = true
						break
					}
				}
				if skip {
					continue
				}
				id, why := classify(h)
				if why != "" || id == "" {
					continue
				}
				if owner != "" && owner != id {
					mixed++
					break
				}
				owner = id
			}
		}
	}
	return fmt.Sprintf("live_groups=%d live_include=%d live_exclude=%d live_routes=%d mixed_service_groups=%d complete_references=0 saved_verified=0 write_authorized=0", len(m.Groups), include, exclude, len(m.Routes), mixed), true
}
