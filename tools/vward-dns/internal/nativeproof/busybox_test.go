package nativeproof

import (
	"net/netip"
	"strings"
	"testing"
)

const bbRules4 = "0:\tfrom all lookup local \n120:\tfrom 192.0.2.2 to 198.51.100.27 iif lan0 lookup 135 \n32766:\tfrom all lookup main \n32767:\tfrom all lookup default \n"
const bbRoutes4 = "unreachable default \n198.51.100.27 via 198.18.1.2 dev tunnel0 \n"
const bbRules6 = "0:\tfrom all lookup local \n120:\tfrom fd00:1::2 to 2001:db8:40::27 iif lan0 lookup 135 \n32766:\tfrom all lookup main \n"
const bbRoutes6 = "2001:db8:40::27 via fd00:2::2 dev tunnel0  metric 1024 \nunreachable default dev lo  metric 1024 \n"

func addr(s string) netip.Addr { return netip.MustParseAddr(s) }

func TestObservedBusyBoxTablesNeverAuthorizeAttachment(t *testing.T) {
	s4 := Scope{Source: addr("192.0.2.2"), Destination: addr("198.51.100.27"), Gateway: addr("198.18.1.2"), Incoming: "lan0", Egress: "tunnel0", Table: 135, Priority: 120}
	s6 := Scope{Source: addr("fd00:1::2"), Destination: addr("2001:db8:40::27"), Gateway: addr("fd00:2::2"), Incoming: "lan0", Egress: "tunnel0", Table: 135, Priority: 120}
	exact4, exact6 := Snapshot{bbRules4, bbRoutes4}, Snapshot{bbRules6, bbRoutes6}
	for _, c := range []struct {
		name          string
		scope         Scope
		first, second Snapshot
		want          string
	}{
		{"actual-busybox4", s4, exact4, exact4, "table_shape_matched"},
		{"actual-busybox6", s6, exact6, exact6, "table_shape_matched"},
		{"wrong-input", s4, Snapshot{strings.ReplaceAll(bbRules4, "lan0", "guest0"), bbRoutes4}, Snapshot{strings.ReplaceAll(bbRules4, "lan0", "guest0"), bbRoutes4}, "scope_unobserved"},
		{"no-iif-observed", s4, Snapshot{strings.ReplaceAll(bbRules4, " iif lan0", ""), bbRoutes4}, Snapshot{strings.ReplaceAll(bbRules4, " iif lan0", ""), bbRoutes4}, "scope_unobserved"},
		{"changed-while-reading", s4, exact4, Snapshot{bbRules4, strings.ReplaceAll(bbRoutes4, "tunnel0", "wan0")}, "snapshot_changed"},
		{"wrong-family", s6, exact4, exact4, "rule_unverified"},
		{"no-v6-guard", s6, Snapshot{bbRules6, strings.ReplaceAll(bbRoutes6, "unreachable", "throw")}, Snapshot{bbRules6, strings.ReplaceAll(bbRoutes6, "unreachable", "throw")}, "guard_unobserved"},
		{"vpn-loss", s6, Snapshot{bbRules6, "unreachable default dev lo metric 1024 \n"}, Snapshot{bbRules6, "unreachable default dev lo metric 1024 \n"}, "egress_unobserved"},
		{"higher-priority-unknown-rule", s4, Snapshot{strings.ReplaceAll(bbRules4, "120:", "90: from all fwmark 0x1 lookup 136\n120:"), bbRoutes4}, Snapshot{strings.ReplaceAll(bbRules4, "120:", "90: from all fwmark 0x1 lookup 136\n120:"), bbRoutes4}, "rule_unverified"},
		{"qualifier-cannot-be-guessed", s4, Snapshot{bbRules4, strings.ReplaceAll(bbRoutes4, "tunnel0", "tunnel0 linkdown")}, Snapshot{bbRules4, strings.ReplaceAll(bbRoutes4, "tunnel0", "tunnel0 linkdown")}, "route_unverified"},
		{"truncated-route-stream", s4, Snapshot{bbRules4, strings.TrimSuffix(bbRoutes4, "\n")}, Snapshot{bbRules4, strings.TrimSuffix(bbRoutes4, "\n")}, "route_unverified"},
		{"large-route-stream", s4, Snapshot{bbRules4, strings.Repeat(bbRoutes4, 2049)}, Snapshot{bbRules4, strings.Repeat(bbRoutes4, 2049)}, "route_unverified"},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Assess(c.scope, c.first, c.second)
			if got.Reason != c.want || got.ClientVerified || got.AttachAllowed || got.OwnershipVerified {
				t.Fatalf("got %+v, want %s and no authorization", got, c.want)
			}
		})
	}
}
