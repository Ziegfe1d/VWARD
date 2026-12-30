package main

import (
	"fmt"
	"slices"
	"strings"
	"testing"
)

func migrationMatrixFixture(owned bool) ([]string, adsOwnership) {
	const lan = "192.168.9.1"
	lines := []string{"filter engine public"}
	own := adsOwnership{Schema: 1, Profiles: map[string][]string{}}
	for i, p := range adsProfiles[:5] {
		lines = append(lines, "filter profile "+p.name+" description VWARD ADS "+p.label, fmt.Sprintf("filter profile %s dns53 upstream %s:%d", p.name, lan, p.port))
		if owned {
			own.Profiles[p.name] = adsProfileRows(lines, p.name)
		}
		if i > 0 {
			a := fmt.Sprintf("filter assign host profile 00:11:22:33:44:%02x %s", i, p.name)
			lines = append(lines, a)
			if owned {
				own.Assignments = append(own.Assignments, a)
			}
		}
	}
	return lines, own
}

func TestMigrationRepeatMatrix(t *testing.T) {
	const lan = "192.168.9.1"
	cases := []struct {
		name                          string
		owned                         bool
		add                           []string
		custom                        bool
		created, moved, retired, held int
	}{
		{"unknown-all", false, nil, false, 0, 0, 0, 4},
		{"owned-all", true, nil, false, 2, 4, 4, 0},
		{"custom-HONOR", true, nil, true, 1, 3, 3, 1},
		{"existing-foreign-target", true, []string{"filter profile VWARD_ADS_TV description VWARD ADS TV", "filter profile VWARD_ADS_TV dns53 upstream 192.168.9.1:15358"}, false, 1, 1, 1, 3},
		{"target-port-collision", true, []string{"filter profile Foreign dns53 upstream 127.0.0.1:15358"}, false, 1, 1, 1, 3},
		{"no-free-slot", true, []string{"filter profile Foreign1 description X", "filter profile Foreign2 description Y", "filter profile Foreign3 description Z"}, false, 0, 0, 0, 4},
		{"foreign-intercept", true, []string{"filter profile VWARD_ADS_TCL intercept enable"}, false, 2, 3, 3, 1},
		{"foreign-assignment", true, []string{"filter assign host profile 00:11:22:33:44:9f VWARD_ADS_TCL"}, false, 2, 4, 3, 1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			lines, own := migrationMatrixFixture(tc.owned)
			lines = append(lines, tc.add...)
			old := slices.Clone(lines)
			p, e := planADSMigration(lines, lan, own, tc.custom)
			if e != nil || len(p.create) != tc.created || len(p.moves) != tc.moved || len(p.retire) != tc.retired || len(p.holds) != tc.held {
				t.Fatalf("got plan: %+v, %v; want %d/%d/%d/%d", p, e, tc.created, tc.moved, tc.retired, tc.held)
			}
			if !slices.Equal(old, lines) {
				t.Fatal("planner mutated snapshot")
			}
			for _, mv := range p.moves {
				oldFields := strings.Fields(mv.old)
				newFields := strings.Fields(mv.new)
				if !slices.Equal(oldFields[:5], newFields[:5]) {
					t.Fatalf("changed assignment scope: %+v", mv)
				}
				if oldFields[5] == "VWARD_ADS_HONOR" && newFields[5] != "VWARD_ADS_MOBILE" || oldFields[5] != "VWARD_ADS_HONOR" && newFields[5] != "VWARD_ADS_TV" {
					t.Fatal("wrong destination", mv)
				}
			}
		})
	}
}
