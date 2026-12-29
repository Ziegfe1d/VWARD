package main

import (
	"fmt"
	"strings"
	"testing"
)

func TestAuditADSNativeTruncatedSnapshot(t *testing.T) {
	prefix := "!\ninterface Home\n!\ndns-proxy\n filter engine public\n filter profile VWARD_ADS description VWARD ADS BASE\n filter profile VWARD_ADS dns53 upstream 192.168.1.1:15353\n filter profile VWARD_ADS_TCL description VWARD ADS TCL\n filter profile VWARD_ADS_TCL dns53 upstream 192.168.1.1:15355\n"
	full := prefix + " filter assign host profile aa:bb:cc:dd:ee:ff VWARD_ADS_TCL\n!\n"
	p, _ := adsProfileByKind("tcl")
	lines, e := adsConfigLines(full)
	if e != nil {
		t.Fatal(e)
	}
	if cmd, e := adsPlanRemove(lines, "192.168.1.1", p); e == nil || cmd != "" {
		t.Fatal("assigned profile incorrectly removable", cmd, e)
	}
	for _, s := range []struct{ name, raw string }{{"EOF", prefix}, {"next-top", prefix + "interface Guest\n!\n"}, {"quoted-intercept-5.1", "!\ninterface Home\n!\n" + strings.TrimSuffix(adsPhysicalIntercept, "!")}, {"nested-policy-5.2", "ip policy Other\n    dns-proxy\n      filter profile VWARD_ADS description Foreign\n!\n" + prefix}} {
		t.Run(s.name, func(t *testing.T) {
			lines, e := adsConfigLines(s.raw)
			if e == nil {
				cmd, e := adsPlanRemove(lines, "192.168.1.1", p)
				fmt.Printf("TRUNCATED ACCEPTED remove=%q err=%v\n", cmd, e)
				t.Fatal("partial native ADS config accepted")
			}
		})
	}
	// Use only fake ndmc subprocesses; candidate must reject before any native mutation.
	for _, op := range []struct {
		name string
		run  func(configuration) error
	}{{"remove", func(c configuration) error { return adsProfileRemove(c, "tcl") }}, {"on", adsNativeOn}, {"off", adsNativeOff}} {
		t.Run(op.name, func(t *testing.T) {
			ndmc, log := auditNDMC(t, prefix)
			e := op.run(configuration{NDMC: ndmc, RouterDNS: "192.168.1.1"})
			calls := auditWrites(log)
			if e == nil || calls != "show running-config\n" {
				t.Fatalf("mutation attempt error=%v calls=%q", e, calls)
			}
		})
	}
}
