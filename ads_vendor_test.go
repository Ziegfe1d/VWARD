package main

import (
	"fmt"
	"strings"
	"testing"
	"vward/internal/dnsfilter"
)

func TestADSRequestedVendorFreshOnlyBase(t *testing.T) {
	cmds, _, e := adsPlanOn(nil, "192.168.1.1")
	s := strings.Join(cmds, "\n")
	if e != nil || strings.Contains(s, "VWARD_ADS_TCL") || strings.Contains(s, "VWARD_ADS_HONOR") || !strings.Contains(s, "VWARD_ADS dns53 upstream") {
		t.Fatal(e, s)
	}
}
func TestADSRequestedVendorSevenForeignSlots(t *testing.T) {
	var lines []string
	for i := 0; i < 7; i++ {
		lines = append(lines, fmt.Sprintf("filter profile foreign%d description X", i))
	}
	if _, _, e := adsPlanOn(lines, "192.168.1.1"); e != nil {
		t.Fatal(e)
	}
}
func TestADSRequestedVendorForeignCollision(t *testing.T) {
	if _, _, e := adsPlanOn([]string{"filter profile VWARD_ADS description Foreign"}, "192.168.1.1"); e == nil {
		t.Fatal("foreign empty profile adopted")
	}
}
func TestADSRequestedVendorSpecificAllow(t *testing.T) {
	b, _, e := adsParseDomains(strings.NewReader("cdpbeacon.lgtvcommon.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	x, e := dnsfilter.Parse(strings.NewReader("allow exact aic.cdpbeacon.lgtvcommon.com"))
	if e != nil {
		t.Fatal(e)
	}
	if adsBlocked(b, x, "aic.cdpbeacon.lgtvcommon.com", nil) {
		t.Fatal("LG exact allow did not override BASE")
	}
	if !adsBlocked(b, nil, "aic.cdpbeacon.lgtvcommon.com", nil) || !adsBlocked(b, x, "x.cdpbeacon.lgtvcommon.com", nil) {
		t.Fatal("cross-vendor allow leak")
	}
}

func legacyProfiles() []string {
	var lines []string
	for _, p := range adsProfiles[:3] {
		lines = append(lines, "filter profile "+p.name+" description VWARD ADS "+p.label, fmt.Sprintf("filter profile %s dns53 upstream 192.168.1.1:%d", p.name, p.port))
	}
	return append(lines, "filter engine public", "filter assign interface profile Home VWARD_ADS", "filter assign host profile aa:bb:cc:dd:ee:ff VWARD_ADS_TCL")
}
func TestADSRequestedVendorMigration(t *testing.T) {
	lines := legacyProfiles()
	ps, e := adsRequiredFrom(lines, "192.168.1.1")
	if e != nil || len(ps) != 3 || ps[0].port != 15353 || ps[1].port != 15354 || ps[2].port != 15355 {
		t.Fatal(ps, e)
	}
	cmd, own, e := adsPlanOn(lines, "192.168.1.1")
	if e != nil || own || len(cmd) != 0 {
		t.Fatal(cmd, own, e)
	}
	samsung, _ := adsProfileByKind("samsung")
	cmd, own, e = adsPlanSelected(lines, "192.168.1.1", samsung, false)
	if e != nil || own || len(cmd) != 3 || !strings.Contains(strings.Join(cmd, " "), "VWARD_ADS_SAMSUNG dns53 upstream 192.168.1.1:15356") {
		t.Fatal(cmd, own, e)
	}
	for _, c := range cmd {
		if strings.Contains(c, "TCL") || strings.Contains(c, "HONOR") || strings.Contains(c, "assign") {
			t.Fatal(c)
		}
	}
	lines = append(lines, "filter profile VWARD_ADS_SAMSUNG description VWARD ADS SAMSUNG", "filter profile VWARD_ADS_SAMSUNG dns53 upstream 192.168.1.1:15356")
	cmd, own, e = adsPlanSelected(lines, "192.168.1.1", samsung, false)
	if e != nil || own || len(cmd) != 0 {
		t.Fatal(cmd, own, e)
	}
}
func TestADSRequestedVendorOtherProfileNotAdopted(t *testing.T) {
	lines := append(legacyProfiles(), "filter profile VWARD_ADS_SAMSUNG description Foreign", "filter profile VWARD_ADS_SAMSUNG dns53 upstream 9.9.9.9", "filter assign host profile 00:11:22:33:44:55 VWARD_ADS_SAMSUNG")
	ps, e := adsRequiredFrom(lines, "192.168.1.1")
	if e != nil || len(ps) != 3 {
		t.Fatal(ps, e)
	}
	s, _ := adsProfileByKind("samsung")
	if _, _, e = adsPlanSelected(lines, "192.168.1.1", s, false); e == nil {
		t.Fatal("foreign profile adopted")
	}
}
func TestADSRequestedVendorSamePortAmbiguous(t *testing.T) {
	lines := append(legacyProfiles(), "filter profile VWARD_ADS_SAMSUNG description Foreign", "filter profile VWARD_ADS_SAMSUNG dns53 upstream 192.168.1.1:15356")
	if _, e := adsRequiredFrom(lines, "192.168.1.1"); e == nil {
		t.Fatal("ambiguous listener allowed")
	}
}
func TestADSRequestedVendorPinnedRules(t *testing.T) {
	b, n, e := adsLoad("../vward-ads-fixture/normal.txt", 260000, 10000)
	if e != nil {
		t.Fatal(e)
	}
	if n != 196097 || b.ExcludeZone("hihonor.com", "honor.com") != 7 {
		t.Fatal("wrong fixture")
	}
	s, _ := adsProfileByKind("samsung")
	l, _ := adsProfileByKind("lg")
	c, _ := adsProfileByKind("tcl")
	sp, e := adsExtra(s, b)
	if e != nil {
		t.Fatal(e)
	}
	lp, e := adsExtra(l, b)
	if e != nil {
		t.Fatal(e)
	}
	cp, e := adsExtra(c, b)
	if e != nil {
		t.Fatal(e)
	}
	if !adsBlocked(b, sp, "samsungads.com", nil) || !adsBlocked(b, lp, "lgsmartad.com", nil) || !adsBlocked(b, cp, "events.cid.samba.tv", nil) {
		t.Fatal("specific filters")
	}
	if sp.BlocksQuery("lgsmartad.com") || lp.BlocksQuery("samsungads.com") || cp.BlocksQuery("samsungads.com") {
		t.Fatal("cross vendor rule leaked")
	}
	if adsBlocked(b, sp, "acr0.samsungcloudsolution.com", nil) || !adsBlocked(b, lp, "acr0.samsungcloudsolution.com", nil) || adsBlocked(b, lp, "aic.cdpbeacon.lgtvcommon.com", nil) || !adsBlocked(b, sp, "aic.cdpbeacon.lgtvcommon.com", nil) {
		t.Fatal("exceptions not isolated")
	}
}
func TestADSRequestedVendorScopedReadback(t *testing.T) {
	raw := "ip policy Other\n    dns-proxy\n      filter profile VWARD_ADS description Foreign\n!\ndns-proxy\n    filter engine public\n!"
	lines, e := adsConfigLines(raw)
	if e != nil || len(lines) != 1 || lines[0] != "filter engine public" {
		t.Fatal(lines, e)
	}
	if _, e = adsConfigLines("bad response"); e == nil {
		t.Fatal("garbage accepted")
	}
}
func TestADSRequestedVendorRemove(t *testing.T) {
	lines := legacyProfiles()
	p, _ := adsProfileByKind("tcl")
	if _, e := adsPlanRemove(lines, "192.168.1.1", p); e == nil {
		t.Fatal("assigned removed")
	}
	h, _ := adsProfileByKind("honor")
	cmd, e := adsPlanRemove(lines, "192.168.1.1", h)
	if e != nil || cmd != "dns-proxy no filter profile VWARD_ADS_HONOR" {
		t.Fatal(cmd, e)
	}
	s, _ := adsProfileByKind("samsung")
	cmd, e = adsPlanRemove(lines, "192.168.1.1", s)
	if e != nil || cmd != "" {
		t.Fatal(cmd, e)
	}
	if _, e = adsPlanRemove(append(lines, "filter profile VWARD_ADS_SAMSUNG description Foreign"), "192.168.1.1", s); e == nil {
		t.Fatal("foreign removed")
	}
}
func TestADSRequestedVendorCustomPortReference(t *testing.T) {
	lines := append(legacyProfiles(), "filter profile UserCustom description Foreign", "filter profile UserCustom dns53 upstream 192.168.1.1:15355")
	if _, e := adsRequiredFrom(lines, "192.168.1.1"); e == nil {
		t.Fatal("custom named profile depends on our listener")
	}
}
