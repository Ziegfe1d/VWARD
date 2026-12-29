package main

import (
	"context"
	"fmt"
	"slices"
	"testing"
)

func TestOfflineDeleteRollbackExternalState(t *testing.T) {
	for _, scenario := range []string{"unchanged", "changed-route", "changed-entry", "new-policy", "deleted-lost-ack", "unreadable"} {
		t.Run(scenario, func(t *testing.T) {
			f := fixture()
			g := f.groups["domain-list7"]
			failRead := false
			call := func(c context.Context, s string) (string, error) {
				if s == "no object-group fqdn domain-list7" {
					f.commands = append(f.commands, s)
					switch scenario {
					case "changed-route":
						g.Target = "ISP"
						g.RouteArgs = "ISP auto"
					case "changed-entry":
						g.Includes = append(g.Includes, "other.example.net")
					case "new-policy":
						f.extra = "ip policy User\n    dns-proxy route object-group domain-list7 ISP auto\n!\n"
					case "deleted-lost-ack":
						delete(f.groups, g.ID)
					case "unreadable":
						failRead = true
					}
					return "", fmt.Errorf("delete failed/lost ACK")
				}
				if failRead && s == "show running-config" {
					return "", fmt.Errorf("unreadable")
				}
				// A restoration write must not be attempted on a deleted object.
				if f.groups[g.ID] == nil && s == "dns-proxy route object-group domain-list7 OpkgTun0 auto" {
					f.commands = append(f.commands, s)
					return "", fmt.Errorf("missing group")
				}
				return f.command(c, s)
			}
			_, e := manageLists(context.Background(), call, "OpkgTun0", []string{"delete", g.ID})
			if e == nil {
				t.Fatal("unconfirmed deletion succeeded")
			}
			restored := slices.Contains(f.commands, "dns-proxy route object-group domain-list7 OpkgTun0 auto")
			if restored != (scenario == "unchanged") {
				t.Fatalf("restore=%v scenario=%s commands=%v", restored, scenario, f.commands)
			}
			if scenario == "changed-route" && g.RouteArgs != "ISP auto" {
				t.Fatal("external route overwritten")
			}
			if slices.Contains(f.commands, "system configuration save") {
				t.Fatal("failed deletion saved")
			}
		})
	}
}
