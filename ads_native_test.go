package main

import (
	"strings"
	"testing"
)

func TestADSNativePlanPreservesExisting(t *testing.T) {
	input := []string{"filter profile DnsProfile0 description NextDNS", "filter profile DnsProfile0 https upstream https://dns.nextdns.io/example", "filter assign interface profile Home DnsProfile0", "filter engine public"}
	cmds, owned, e := adsPlanOn(input, "192.168.1.1")
	if e != nil || owned {
		t.Fatal(e, owned)
	}
	joined := strings.Join(cmds, "\n")
	if strings.Contains(joined, "DnsProfile0") || strings.Contains(joined, "assign interface") || strings.Contains(joined, "filter engine") {
		t.Fatal(joined)
	}
	if !strings.Contains(joined, "VWARD_ADS dns53 upstream 192.168.1.1:15353") || strings.Contains(joined, "VWARD_ADS_TCL") || strings.Contains(joined, "VWARD_ADS_HONOR") {
		t.Fatal(joined)
	}
	if _, _, e := adsPlanOn(append(input, "filter profile VWARD_ADS dns53 upstream 8.8.8.8"), "192.168.1.1"); e == nil {
		t.Fatal("overwrote existing profile")
	}
	if _, _, e := adsPlanOn([]string{"filter engine opkg"}, "192.168.1.1"); e == nil {
		t.Fatal("overwrote other engine")
	}
}
func TestADSNativePlanReadback(t *testing.T) {
	var input []string
	for _, p := range adsProfiles[:3] {
		input = append(input, "filter profile "+p.name+" description VWARD ADS "+p.label, "filter profile "+p.name+" dns53 upstream "+map[string]string{"BASE": "192.168.1.1:15353", "HONOR": "192.168.1.1:15354", "TCL": "192.168.1.1:15355"}[p.label])
	}
	input = append(input, "filter engine public", "filter assign interface profile Home VWARD_ADS")
	if cmds, owned, e := adsPlanOn(input, "192.168.1.1"); e != nil || owned || len(cmds) != 0 {
		t.Fatal(cmds, e)
	}
}
func TestADSLanPlan(t *testing.T) {
	cmds, _, e := adsPlanOn(nil, "192.168.1.1")
	if e != nil {
		t.Fatal(e)
	}
	s := strings.Join(cmds, "\n")
	if !strings.Contains(s, "dns53 upstream 192.168.1.1:15353") || strings.Contains(s, "dns53 upstream 127.0.0.1:") {
		t.Fatal("Keenetic rejects loopback profile DNS", s)
	}
}
