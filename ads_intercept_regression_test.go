package main

import (
	"strings"
	"testing"
)

// Exact readback from user's KeeneticOS 5.1.10 (2026-12-28 23:03Z).
const adsPhysicalIntercept = `dns-proxy
    filter profile VWARD_ADS description "VWARD ADS BASE"
    filter profile VWARD_ADS dns53 upstream 192.168.1.1:15353
    filter profile VWARD_ADS intercept enable
    filter profile VWARD_ADS_HONOR description "VWARD ADS HONOR"
    filter profile VWARD_ADS_HONOR dns53 upstream 192.168.1.1:15354
    filter profile VWARD_ADS_HONOR intercept enable
    filter profile VWARD_ADS_TCL description "VWARD ADS TCL"
    filter profile VWARD_ADS_TCL dns53 upstream 192.168.1.1:15355
    filter profile VWARD_ADS_TCL intercept enable
    filter assign interface profile Home VWARD_ADS
    filter engine public
!`

func TestADSPhysicalInterceptMigration(t *testing.T) {
	lines, e := adsConfigLines(adsPhysicalIntercept)
	if e != nil {
		t.Fatal(e)
	}
	ps, e := adsRequiredFrom(lines, "192.168.1.1")
	if e != nil || len(ps) != 3 || ps[0].port != 15353 || ps[1].port != 15354 || ps[2].port != 15355 {
		t.Fatal(ps, e)
	}
	cmds, own, e := adsPlanOn(lines, "192.168.1.1")
	if e != nil || own || len(cmds) != 0 {
		t.Fatal(cmds, own, e)
	}
}
func TestADSPhysicalInterceptStrictNegative(t *testing.T) {
	for _, tc := range []struct{ name, replacement string }{
		{"duplicate", "intercept enable\n    filter profile VWARD_ADS intercept enable"},
		{"unknown", "intercept unexpected"},
		{"noEnable", "intercept no enable"},
		{"extra", "intercept enable unexpected"},
		{"unsupported", "intercept disable"},
		{"unknownSetting", "unknown enable"},
		{"empty", "intercept"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			raw := strings.Replace(adsPhysicalIntercept, "intercept enable", tc.replacement, 1)
			lines, e := adsConfigLines(raw)
			if e != nil {
				t.Fatal(e)
			}
			if _, e = adsRequiredFrom(lines, "192.168.1.1"); e == nil {
				t.Fatal("unconfirmed native row accepted")
			}
		})
	}
}
func TestADSPhysicalInterceptOwnershipAndRemove(t *testing.T) {
	lines, e := adsConfigLines(adsPhysicalIntercept)
	if e != nil {
		t.Fatal(e)
	}
	st := adsReadState(lines)
	// adsNativeOff uses exactly this identity predicate before unassign/deletion.
	for _, p := range adsProfiles[:3] {
		if !adsProfileMatches(st, p, "192.168.1.1") {
			t.Fatal("legacy profile not identified", p)
		}
	}
	h, _ := adsProfileByKind("honor")
	cmd, e := adsPlanRemove(lines, "192.168.1.1", h)
	if e != nil || cmd != "dns-proxy no filter profile VWARD_ADS_HONOR" {
		t.Fatal(cmd, e)
	}
	lines = append(lines, "filter assign host profile aa:bb:cc:dd:ee:ff VWARD_ADS_HONOR")
	if _, e = adsPlanRemove(lines, "192.168.1.1", h); e == nil {
		t.Fatal("assigned profile removed")
	}
	s, _ := adsProfileByKind("samsung")
	lines = append(lines, "filter profile VWARD_ADS_SAMSUNG description VWARD ADS SAMSUNG", "filter profile VWARD_ADS_SAMSUNG dns53 upstream 192.168.1.1:15356", "filter profile VWARD_ADS_SAMSUNG intercept enable")
	pending, own, e := adsPlanSelected(lines, "192.168.1.1", s, false)
	if e != nil || own || len(pending) != 0 {
		t.Fatal(pending, own, e)
	}
	for _, bad := range []string{"filter profile VWARD_ADS_SAMSUNG description Foreign", "filter profile VWARD_ADS_SAMSUNG dns53 upstream 9.9.9.9", "filter profile VWARD_ADS_SAMSUNG intercept enable"} {
		if adsProfileMatches(adsReadState(append(lines, bad)), s, "192.168.1.1") {
			t.Fatal("ambiguous profile classified as ours", bad)
		}
	}
}
