package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const removalMock = `#!/usr/bin/env python3
import os,sys,pathlib
p=pathlib.Path(os.environ["RETIRE_RAW"]);saved=pathlib.Path(os.environ["RETIRE_SAVED"]);log=pathlib.Path(os.environ["RETIRE_CALLS"]);cmd=sys.argv[2];log.open("a").write(cmd+"\n")
raw=p.read_text()
if cmd in ("show running-config","more running-config"):print(raw,end="");sys.exit(0)
if cmd=="more startup-config":print(saved.read_text(),end="");sys.exit(0)
if cmd=="copy running-config startup-config":saved.write_text(raw);print("Copied: running-config -> startup-config");sys.exit(0)
out=[];scope="";drop=False
for l in raw.splitlines():
 a=l.strip()
 if l and not l[0].isspace():
  if a=="!":
   if drop:drop=False;continue
   scope="";out.append(l);continue
  scope=a
  if (cmd=="no "+a and (a.startswith("object-group fqdn ") or a=="interface OpkgTun0")) or (cmd.startswith("no ip route ") and a==cmd[3:]+" auto"):drop=True;continue
 if drop:continue
 if scope=="dns-proxy" and l and l[0].isspace():
  if cmd.startswith("dns-proxy no route object-group ") and a.startswith(cmd[len("dns-proxy no "):]+" "):continue
  if cmd.startswith("dns-proxy no https upstream ") and (a==cmd[len("dns-proxy no "):] or a.startswith(cmd[len("dns-proxy no "):]+" ")):continue
  if cmd.startswith("dns-proxy no filter profile ") and (a==cmd[len("dns-proxy no "):] or a.startswith(cmd[len("dns-proxy no "):]+" ")):continue
  if cmd.startswith("dns-proxy no filter assign ") and a.startswith(cmd[len("dns-proxy no "):]+" "):continue
  if cmd=="dns-proxy no filter engine" and a.startswith("filter engine "):continue
 out.append(l)
written="\n".join(out)+"\n"
if cmd==os.environ.get("RETIRE_FOREIGN_ON"):
 written=written.replace("object-group fqdn Auto_Domains\n!","object-group fqdn Auto_Domains\n include new-manual.example\n!")
p.write_text(written)
if cmd==os.environ.get("RETIRE_FAIL"):sys.exit(9)
print("confirmed")
`

func removalFixture(t *testing.T, raw string) (configuration, string, string) {
	t.Helper()
	d := t.TempDir()
	n := filepath.Join(d, "ndmc")
	p := filepath.Join(d, "raw")
	s := filepath.Join(d, "saved")
	l := filepath.Join(d, "calls")
	for _, f := range []string{p, s} {
		if e := os.WriteFile(f, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.WriteFile(n, []byte(removalMock), 0700); e != nil {
		t.Fatal(e)
	}
	t.Setenv("RETIRE_RAW", p)
	t.Setenv("RETIRE_SAVED", s)
	t.Setenv("RETIRE_CALLS", l)
	t.Setenv("VWARD_CONFIG", filepath.Join(d, "config.json"))
	t.Setenv("RETIRE_FAIL", "")
	c := defaults()
	c.NDMC = n
	c.Runtime = filepath.Join(d, "runtime")
	c.RouterDNS = "192.168.9.1"
	return c, p, l
}
func TestOwnedVPNRemovalActualCommandSequence(t *testing.T) {
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			c, p, l := removalFixture(t, freshOwnedVPN)
			o, e := vpnOwnershipV2ForTest(freshOwnedVPN, true, true)
			if e != nil {
				t.Fatal(e)
			}
			if e = os.WriteFile(vpnOwnershipPath(), []byte("VWARD_VPN_OWNED_2 "+o.Hash+" "+o.AutoHash+" "+o.RouteHash+"\n"), 0600); e != nil {
				t.Fatal(e)
			}
			plan, e := makeRetirementProjection(freshOwnedVPN, c, true, false, &o, adsOwnership{})
			if e != nil {
				t.Fatal(e)
			}
			if fail {
				t.Setenv("RETIRE_FAIL", plan.VPN[0])
			}
			_, e = applyOwnedVPNRemoval(c, plan, true, false, func(configuration) error { return nil })
			calls, _ := os.ReadFile(l)
			raw, _ := os.ReadFile(p)
			if fail {
				if e == nil || strings.Contains(string(calls), "copy running-config startup-config") {
					t.Fatal(e, string(calls))
				}
				if _, e = os.Stat(catalogPendingPath()); e != nil {
					t.Fatal("missing durable marker", e)
				}
				if _, e = os.Stat(vpnOwnershipPath()); e != nil {
					t.Fatal("ownership discarded on lost ack", e)
				}
			} else {
				if e != nil || !strings.Contains(string(raw), "Wireguard0") || strings.Contains(string(raw), "OpkgTun0") || strings.Count(string(calls), "copy running-config startup-config") != 1 {
					t.Fatal(e, string(raw), string(calls))
				}
				if _, e = os.Stat(catalogPendingPath()); !os.IsNotExist(e) {
					t.Fatal("pending not cleared", e)
				}
				if _, e = os.Stat(vpnOwnershipPath()); !os.IsNotExist(e) {
					t.Fatal("ownership not released", e)
				}
			}
		})
	}
}
func TestOwnedADSRemovalActualCommandSequence(t *testing.T) {
	raw := "!\nsystem\n!\ndns-proxy\n filter engine public\n filter profile VWARD_ADS description VWARD ADS BASE\n filter profile VWARD_ADS dns53 upstream 192.168.9.1:15353\n filter assign interface profile Home VWARD_ADS\n filter profile Foreign description Foreign\n filter profile Foreign dns53 upstream 192.0.2.53\n!\n"
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			c, p, l := removalFixture(t, raw)
			lines, e := adsConfigLines(raw)
			if e != nil {
				t.Fatal(e)
			}
			ao := adsOwnership{Schema: 1, Profiles: map[string][]string{"VWARD_ADS": adsProfileRows(lines, "VWARD_ADS")}, Assignments: []string{"filter assign interface profile Home VWARD_ADS"}}
			if e = writeADSOwnership(ao); e != nil {
				t.Fatal(e)
			}
			if fail {
				t.Setenv("RETIRE_FAIL", "dns-proxy no filter assign interface profile Home")
			}
			e = adsNativeOffWith(c, func(configuration) error { return nil })
			calls, _ := os.ReadFile(l)
			out, _ := os.ReadFile(p)
			if fail {
				if e == nil || strings.Contains(string(calls), "copy running-config startup-config") {
					t.Fatal(e, string(calls))
				}
				if _, e = os.Stat(catalogPendingPath()); e != nil {
					t.Fatal(e)
				}
			} else {
				if e != nil || strings.Contains(string(out), "VWARD_ADS") || !strings.Contains(string(out), "Foreign") || !strings.Contains(string(out), "filter engine public") || strings.Count(string(calls), "copy running-config startup-config") != 1 {
					t.Fatal(e, string(out), string(calls))
				}
				if _, e = os.Stat(catalogPendingPath()); !os.IsNotExist(e) {
					t.Fatal(e)
				}
			}
		})
	}
}

func TestV2OwnedIPAndSharedAutoActualRetirement(t *testing.T) {
	ownRow := "ip route 13.2.1.0 255.255.255.0 OpkgTun0 auto"
	external := "ip route 15.1.1.0 255.255.255.0 Wireguard0 auto"
	policy := "ip policy Other\n dns-proxy route object-group Auto_Domains Wireguard0 auto\n!\n"
	raw := freshOwnedVPN + ownRow + "\n!\n" + external + "\n!\n" + policy
	c, p, l := removalFixture(t, raw)
	o, e := vpnOwnershipV2ForTest(freshOwnedVPN, true, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(vpnOwnershipPath(), []byte("VWARD_VPN_OWNED_2 "+o.Hash+" "+o.AutoHash+" "+o.RouteHash+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	receipt := ipCatalogStatePath(filepath.Dir(configPath()), "meta")
	if e = writeIPCategoryState(receipt, ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel, Owned: []string{"13.2.1.0/24"}}); e != nil {
		t.Fatal(e)
	}
	plan, e := makeRetirementProjection(raw, c, true, false, &o, adsOwnership{})
	if e != nil || len(plan.VPN) != 3 || len(plan.IPReceipts) != 1 {
		t.Fatal(plan, e)
	}
	if _, e = makeRetirementProjection(raw+"ip route 14.1.1.0 255.255.255.0 OpkgTun0 auto\n!\n", c, true, false, &o, adsOwnership{}); e == nil {
		t.Fatal("external OpkgTun0 accepted")
	}
	if _, e = makeRetirementProjection(raw, c, true, false, nil, adsOwnership{}); e == nil {
		t.Fatal("legacy missing ownership accepted")
	}
	_, e = applyOwnedVPNRemoval(c, plan, true, false, func(configuration) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	out, _ := os.ReadFile(p)
	calls, _ := os.ReadFile(l)
	for _, keep := range []string{external, policy, "object-group fqdn RU_Segment", "route object-group RU_Segment ISP auto", "object-group fqdn Auto_Domains"} {
		if !strings.Contains(string(out), keep) {
			t.Fatal("lost foreign", keep, string(out))
		}
	}
	if strings.Contains(string(out), "OpkgTun0") || strings.Count(string(calls), "copy running-config startup-config") != 1 {
		t.Fatal(string(out), string(calls))
	}
	if _, e = os.Stat(receipt); !os.IsNotExist(e) {
		t.Fatal("receipt retained", e)
	}
}

func TestV2AutoRetirementLateManualEditHolds(t *testing.T) {
	c, p, l := removalFixture(t, freshOwnedVPN)
	o, e := vpnOwnershipV2ForTest(freshOwnedVPN, true, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(vpnOwnershipPath(), []byte("VWARD_VPN_OWNED_2 "+o.Hash+" "+o.AutoHash+" "+o.RouteHash+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	plan, e := makeRetirementProjection(freshOwnedVPN, c, true, false, &o, adsOwnership{})
	if e != nil {
		t.Fatal(e)
	}
	t.Setenv("RETIRE_FOREIGN_ON", "dns-proxy no route object-group Auto_Domains OpkgTun0")
	if _, e = applyOwnedVPNRemoval(c, plan, true, false, func(configuration) error { return nil }); e == nil {
		t.Fatal("manual mutation did not HOLD")
	}
	raw, _ := os.ReadFile(p)
	calls, _ := os.ReadFile(l)
	if !strings.Contains(string(raw), "include new-manual.example") || strings.Contains(string(calls), "no object-group fqdn Auto_Domains") || strings.Contains(string(calls), "copy running-config startup-config") {
		t.Fatal(string(raw), string(calls))
	}
	if _, e = os.Stat(catalogPendingPath()); e != nil {
		t.Fatal("durable journal missing", e)
	}
}
