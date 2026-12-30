package main

import (
	"strings"
	"testing"
)

func TestIPRetirementSharedAuto(t *testing.T) {
	for _, kind := range []string{"shared", "shared-foreign-only", "missing", "partial", "overlap"} {
		t.Run(kind, func(t *testing.T) {
			c, raw, rows := ipRetireFixture(t, false)
			shared := "ip policy Other\n dns-proxy route object-group Auto_Domains Wireguard0 auto\n!\n"
			raw += shared
			switch kind {
			case "shared-foreign-only":
				raw = strings.Replace(raw, " route object-group Auto_Domains OpkgTun0 auto\n", "", 1)
			case "missing":
				raw = strings.Replace(raw, "object-group fqdn Auto_Domains\n!\n", "", 1)
			case "partial":
				raw = strings.TrimSuffix(raw, "!\n")
			case "overlap":
				raw += "ip policy Split\n ip route 13.2.1.0 255.255.255.0 Wireguard0 auto\n!\n"
			}
			if _, e := parseIPCategorySnapshotFor(raw, c, "__none"); e == nil {
				t.Fatal("operational parser unexpectedly allows shared Auto")
			}
			cmds, projected, receipts, e := projectOwnedIPRetirement(raw, c)
			if kind == "shared" || kind == "shared-foreign-only" {
				if e != nil || len(cmds) != 129 || len(receipts) != 4 {
					t.Fatalf("shared Auto rejected: %d %d %v", len(cmds), len(receipts), e)
				}
				want := raw
				for _, row := range rows {
					want = strings.Replace(want, row+"\n!\n", "", 1)
				}
				if projected != want || !strings.Contains(projected, shared) {
					t.Fatal("shared/foreign configuration changed")
				}
			} else if e == nil || len(cmds) != 0 || len(receipts) != 0 {
				t.Fatal("unsafe retirement accepted", kind, e)
			}
		})
	}
}
