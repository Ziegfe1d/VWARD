package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

const freshOwnedVPN = "!\nsystem\n!\ninterface OpkgTun0\n description VWARD\n ip address 198.18.0.1 255.255.255.252\n security-level public\n ip tcp adjust-mss pmtu\n up\n!\nobject-group fqdn RU_Segment\n include ru\n include xn--p1ai\n!\nobject-group fqdn Auto_Domains\n!\ndns-proxy\n route object-group RU_Segment ISP auto\n route object-group Auto_Domains OpkgTun0 auto\n https upstream https://dns.google/dns-query dnsm\n https upstream https://cloudflare-dns.com/dns-query dnsm\n!\ninterface Wireguard0\n description External\n ip address 10.77.0.1 255.255.255.0\n up\n!\n"

func TestFreshVPNOwnedRetirementPlan(t *testing.T) {
	o, e := vpnOwnershipV2ForTest(freshOwnedVPN, true, false)
	if e != nil {
		t.Fatal(e)
	}
	cmds, after, e := vpnRemovalPlan(freshOwnedVPN, o)
	if e != nil || len(cmds) != 3 || strings.Contains(after, "OpkgTun0") || strings.Contains(after, "Auto_Domains") || !strings.Contains(after, "RU_Segment") || !strings.Contains(after, "dns.google/dns-query") || !strings.Contains(after, "Wireguard0") {
		t.Fatal(cmds, after, e)
	}
	// Legacy provenance is intentionally HOLD, even when the previous combined hash matched.
	legacy := vpnOwnership{Schema: 1, Google: true}
	owned, _, e := vpnOwnedProjection(freshOwnedVPN, legacy)
	if e != nil {
		t.Fatal(e)
	}
	legacy.Hash = fmt.Sprintf("%x", sha256.Sum256([]byte(owned)))
	if _, _, e = vpnRemovalPlan(freshOwnedVPN, legacy); e == nil {
		t.Fatal("legacy composite receipt accepted")
	}
	for _, raw := range []string{strings.Replace(freshOwnedVPN, "description VWARD", "description Changed", 1), freshOwnedVPN + "ip route 10.1.0.0/16 OpkgTun0\n!\n"} {
		if _, _, e = vpnRemovalPlan(raw, o); e == nil {
			t.Fatal("foreign reference accepted")
		}
	}
}
func TestFreshBothRetirementProjection(t *testing.T) {
	raw := strings.Replace(freshOwnedVPN, "dns-proxy\n", "dns-proxy\n filter engine public\n filter profile VWARD_ADS description VWARD ADS BASE\n filter profile VWARD_ADS dns53 upstream 192.168.9.1:15353\n filter assign interface profile Home VWARD_ADS\n", 1)
	o, e := vpnOwnershipV2ForTest(raw, true, true)
	if e != nil {
		t.Fatal(e)
	}
	lines, _ := adsConfigLines(raw)
	ao := adsOwnership{Schema: 1, Engine: true, Profiles: map[string][]string{"VWARD_ADS": adsProfileRows(lines, "VWARD_ADS")}, Assignments: []string{"filter assign interface profile Home VWARD_ADS"}}
	c := defaults()
	c.RouterDNS = "192.168.9.1"
	plan, e := makeRetirementProjection(raw, c, true, true, &o, ao)
	if e != nil || len(plan.ADS) != 3 || len(plan.VPN) != 3 || strings.Contains(plan.After, "VWARD_ADS") || strings.Contains(plan.After, "OpkgTun0") || !strings.Contains(plan.After, "Wireguard0") {
		t.Fatal(plan, e)
	}
	if _, e = makeRetirementProjection(raw+"ip name-server 192.168.9.1:15353\n!\n", c, true, true, &o, ao); e == nil {
		t.Fatal("foreign ADS port reference accepted")
	}
	if _, e = makeRetirementProjection(raw, c, true, true, &o, adsOwnership{}); e == nil {
		t.Fatal("unknown ADS ownership accepted")
	}
}
func TestFreshVPNReceiptFromShell(t *testing.T) {
	py, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("python3 shell fixture unavailable")
	}
	for _, preserved := range []bool{false, true} {
		t.Run(fmt.Sprint(preserved), func(t *testing.T) {
			dir := t.TempDir()
			cmd := exec.Command(py, "tests/vpn_owned_receipt.py", ".", dir)
			if preserved {
				cmd.Env = append(os.Environ(), "PRESERVED_RU=1")
			}
			if b, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("%v: %s", e, b)
			}
			t.Setenv("VWARD_CONFIG", filepath.Join(dir, "config.json"))
			o, e := readVPNOwnership()
			if e != nil {
				t.Fatal(e)
			}
			b, e := os.ReadFile(filepath.Join(dir, "running-config"))
			if e != nil {
				t.Fatal(e)
			}
			cmds, after, e := vpnRemovalPlan(string(b), o)
			if e != nil || len(cmds) != 3 || !strings.Contains(after, "Foreign") || !strings.Contains(after, "route object-group RU_Segment ISP auto") {
				t.Fatal(cmds, after, e)
			}
			if preserved && !strings.Contains(after, "include custom.ru") {
				t.Fatal("RU not retained", after)
			}
		})
	}

}

func TestFreshVPNForeignListsReadOnlyHold(t *testing.T) {
	py, e := exec.LookPath("python3")
	if e != nil {
		t.Skip("python fixture unavailable")
	}
	for _, flag := range []string{"FOREIGN_AUTO", "RU_INCOMPLETE"} {
		t.Run(flag, func(t *testing.T) {
			cmd := exec.Command(py, "tests/vpn_owned_receipt.py", ".", t.TempDir())
			cmd.Env = append(os.Environ(), flag+"=1")
			if b, e := cmd.CombinedOutput(); e != nil {
				t.Fatalf("%v: %s", e, b)
			}
		})
	}
}
