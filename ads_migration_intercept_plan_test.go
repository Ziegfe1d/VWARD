package main

import (
	"fmt"
	"testing"
)

func TestMigrationInterceptCompatibility(t *testing.T) {
	const lan = "192.168.9.1"
	for _, tc := range []struct {
		name                                       string
		source, other, existing, existingIntercept bool
		expected                                   int
	}{
		{"same-enabled", true, true, false, false, 2},
		{"shared-different", true, false, false, false, 1},
		{"matching-target", true, true, true, true, 2},
		{"mismatching-target", true, true, true, false, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			lines := []string{"filter engine public"}
			own := adsOwnership{Schema: 1, Profiles: map[string][]string{}}
			for _, p := range adsProfiles {
				if p.label != "BASE" && p.label != "TCL" && p.label != "SAMSUNG" && !(p.label == "TV" && tc.existing) {
					continue
				}
				lines = append(lines, "filter profile "+p.name+" description VWARD ADS "+p.label, fmt.Sprintf("filter profile %s dns53 upstream %s:%d", p.name, lan, p.port))
				if (p.label == "TCL" && tc.source) || (p.label == "SAMSUNG" && tc.other) || (p.label == "TV" && tc.existingIntercept) {
					lines = append(lines, "filter profile "+p.name+" intercept enable")
				}
				own.Profiles[p.name] = adsProfileRows(lines, p.name)
			}
			p, e := planADSMigration(lines, lan, own, false)
			if e != nil || len(p.retire) != tc.expected {
				t.Fatalf("plan %+v; err %v, want %d retire", p, e, tc.expected)
			}
		})
	}
}
