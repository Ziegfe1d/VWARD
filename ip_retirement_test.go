package main

import (
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func ipRetireFixture(t *testing.T, foreign bool) (configuration, string, []string) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
	c := defaults()
	c.Runtime = filepath.Join(dir, "runtime")
	raw := freshOwnedVPN + "object-group fqdn UserList\n include example.net\n!\ndns-proxy\n route object-group UserList Wireguard0 auto\n!\n"
	var ownedRows []string
	for i, spec := range ipCatalogSpecs {
		n := []int{0, 81, 10, 2, 36}[i]
		owned := []string{}
		for j := 0; j < n; j++ {
			p := netip.MustParsePrefix(fmt.Sprintf("13.%d.%d.0/24", i+1, j+1))
			owned = append(owned, p.String())
			row := ipRouteLine(p, c.NativeTunnel)
			ownedRows = append(ownedRows, row)
			raw += row + "\n!\n"
		}
		if e := writeIPCategoryState(ipCatalogStatePath(dir, spec.name), ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel, Owned: owned}); e != nil {
			t.Fatal(e)
		}
	}
	if foreign {
		for j := 0; j < 9; j++ {
			raw += ipRouteLine(netip.MustParsePrefix(fmt.Sprintf("14.1.%d.0/24", j+1)), c.NativeTunnel) + "\n!\n"
		}
	}
	raw += "ip route 15.1.1.0 255.255.255.0 Wireguard0 auto\n!\n"
	return c, raw, ownedRows
}

func TestIPRetirementProjection129(t *testing.T) {
	for _, foreign := range []bool{false, true} {
		t.Run(fmt.Sprint(foreign), func(t *testing.T) {
			c, raw, rows := ipRetireFixture(t, foreign)
			cmds, projected, receipts, e := projectOwnedIPRetirement(raw, c)
			if e != nil || len(cmds) != 129 || len(receipts) != 4 {
				t.Fatalf("projection count: %d %d %v", len(cmds), len(receipts), e)
			}
			want := raw
			for i, r := range rows {
				want = strings.Replace(want, r+"\n!\n", "", 1)
				if cmds[i] != "no "+strings.TrimSuffix(r, " auto") {
					t.Fatal("wrong native grammar", cmds[i])
				}
			}
			if projected != want {
				t.Fatal("foreign config changed")
			}
			if _, e = vpnRemovalPlanForIPRetireTest(projected); (e != nil) != foreign {
				t.Fatalf("foreign tunnel references must HOLD: %v", e)
			}
			for _, r := range receipts {
				if s, e := readCatalogIPState(ipCatalogStatePath(filepath.Dir(configPath()), r.service), c.NativeTunnel, r.service); e != nil || len(s.Owned) == 0 {
					t.Fatal("preflight removed receipt", r, e)
				}
			}
			t.Logf("owned=%d foreign=%t preserved all user lists and other tunnel routes; receipts unchanged before save", len(cmds), foreign)
		})
	}
}

// Check the residual foreign IPv4 dependency after only the owned static routes
// are projected and our own DNS/tunnel stanzas are removed separately.
func vpnRemovalPlanForIPRetireTest(projected string) (string, error) {
	rest := strings.Replace(projected, freshOwnedVPN, "!\nsystem\n!\ninterface Wireguard0\n description External\n ip address 10.77.0.1 255.255.255.0\n up\n!\n", 1)
	return rest, retirementNativeSafeMode(rest, "OpkgTun0", true, false)
}

func TestIPRetirementAmbiguityHolds(t *testing.T) {
	for _, kind := range []string{"changed-target", "overlap-policy", "duplicate-row", "duplicate-receipt", "pending", "bad-receipt", "partial", "stale-only"} {
		t.Run(kind, func(t *testing.T) {
			c, raw, rows := ipRetireFixture(t, false)
			p := ipCatalogStatePath(filepath.Dir(configPath()), "meta")
			state, e := readCatalogIPState(p, c.NativeTunnel, "meta")
			if e != nil {
				t.Fatal(e)
			}
			switch kind {
			case "changed-target":
				raw = strings.Replace(raw, rows[0], strings.Replace(rows[0], c.NativeTunnel, "Wireguard0", 1), 1)
			case "overlap-policy":
				raw += "ip policy Split\n ip route 13.2.1.0 255.255.255.0 Wireguard0 auto\n!\n"
			case "duplicate-row":
				raw += rows[0] + "\n!\n"
			case "duplicate-receipt":
				other := ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel, Owned: []string{state.Owned[0]}}
				if e = writeIPCategoryState(ipCatalogStatePath(filepath.Dir(configPath()), "telegram"), other); e != nil {
					t.Fatal(e)
				}
			case "pending":
				state.Pending = true
				if e = writeIPCategoryState(p, state); e != nil {
					t.Fatal(e)
				}
			case "bad-receipt":
				if e = os.WriteFile(p, []byte("broken"), 0600); e != nil {
					t.Fatal(e)
				}
			case "partial":
				raw = strings.TrimSuffix(raw, "!\n")
			case "stale-only":
				raw = strings.Replace(raw, rows[0]+"\n!\n", "", 1)
			}
			before, _ := os.ReadFile(p)
			cmds, projected, receipts, e := projectOwnedIPRetirement(raw, c)
			after, _ := os.ReadFile(p)
			if !slices.Equal(before, after) {
				t.Fatal("preflight changed receipt")
			}
			if kind == "stale-only" {
				if e != nil || len(cmds) != 128 || len(receipts) != 4 || strings.Contains(projected, rows[0]) {
					t.Fatal("stale route not handled", len(cmds), len(receipts), e)
				}
				return
			}
			if e == nil || len(cmds) != 0 || len(receipts) != 0 {
				t.Fatalf("ambiguous outcome accepted: %s %d %d %v", kind, len(cmds), len(receipts), e)
			}
		})
	}
}

func TestIPRetirementCleanupOnlyConfirmed(t *testing.T) {
	for _, kind := range []string{"confirmed", "missing-pending", "changed-receipt", "foreign-origin"} {
		t.Run(kind, func(t *testing.T) {
			c, raw, _ := ipRetireFixture(t, false)
			_, _, receipts, e := projectOwnedIPRetirement(raw, c)
			if e != nil {
				t.Fatal(e)
			}
			if kind != "missing-pending" {
				origin := "native-vpn-retire"
				if kind == "foreign-origin" {
					origin = "native-auto"
				}
				if e = writeCatalogPending(catalogDomainPending{Service: origin, Group: "native-lists"}); e != nil {
					t.Fatal(e)
				}
			}
			if kind == "changed-receipt" {
				p := ipCatalogStatePath(filepath.Dir(configPath()), "meta")
				s, _ := readCatalogIPState(p, c.NativeTunnel, "meta")
				s.Owned = s.Owned[:len(s.Owned)-1]
				if e = writeIPCategoryState(p, s); e != nil {
					t.Fatal(e)
				}
			}
			e = releaseOwnedIPRetirement(c, receipts)
			for _, r := range receipts {
				_, se := os.Stat(ipCatalogStatePath(filepath.Dir(configPath()), r.service))
				if (kind == "confirmed") != os.IsNotExist(se) {
					t.Fatal("incorrect receipt cleanup", kind, r.service, e, se)
				}
			}
			if (e == nil) != (kind == "confirmed") {
				t.Fatal(kind, e)
			}
			if _, e = os.Stat(ipCatalogStatePath(filepath.Dir(configPath()), "telegram")); e != nil {
				t.Fatal("empty external Telegram receipt removed", e)
			}
			if kind == "confirmed" {
				if e = catalogPendingGuard(); e == nil {
					t.Fatal("global pending was cleared prematurely")
				}
			}
		})
	}
}
