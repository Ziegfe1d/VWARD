package plan

import "testing"

// Keenetic 5.1.8 refuses «dns-proxy no route object-group G T auto» over RCI and keeps the
// route (Viva 12.11.2026, the tunnel switch left every list on the dead tunnel): a removal
// carries no options, an addition keeps them.
func TestRouteRemovalWithoutOptions(t *testing.T) {
	if got := routeCmd("no ", "domain-list0", "OpkgTun4", "auto"); got != "dns-proxy no route object-group domain-list0 OpkgTun4" {
		t.Fatalf("removal: %q", got)
	}
	if got := routeCmd("", "domain-list0", "OpkgTun0", "auto"); got != "dns-proxy route object-group domain-list0 OpkgTun0 auto" {
		t.Fatalf("addition: %q", got)
	}
}

func TestKeenetic51GlobalExclusiveAllowlist(t *testing.T) {
	const group = "VwardService-example"
	const prefix = "dns-proxy route object-group " + group + " OpkgTun0 "
	authorized := Desired{OwnedGroups: map[string]bool{group: true}, GlobalExclusiveGroups: map[string]bool{group: true}}
	for _, tc := range []struct {
		cmd  string
		want Desired
		ok   bool
	}{
		{prefix + "auto reject", authorized, true},
		{prefix + "auto reject", Desired{OwnedGroups: map[string]bool{group: true}}, false},
		{prefix + "auto reject", Desired{RouteGroups: map[string]bool{group: true}}, false},
		{prefix + "reject auto", authorized, false},
		{prefix + "auto reject future", authorized, false},
		{"dns-proxy no route object-group " + group + " OpkgTun0 auto reject", authorized, false},
		{"dns-proxy no route object-group " + group + " OpkgTun0", authorized, true},
	} {
		if err := Check(tc.cmd, tc.want); (err == nil) != tc.ok {
			t.Errorf("%s: allowed=%v want=%v (%v)", tc.cmd, err == nil, tc.ok, err)
		}
	}
}
