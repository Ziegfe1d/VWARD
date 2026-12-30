package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestADSInstallFreshOwnershipPreflight(t *testing.T) {
	input := []string{"filter engine public", "filter profile Foreign description Foreign", "filter profile Foreign dns53 upstream 192.0.2.53", "filter assign interface profile Home Foreign"}
	if e := adsInstallCheckFrom(input, "192.168.9.1", true); e != nil {
		t.Fatal(e)
	}
	matching := append(append([]string{}, input...), "filter profile VWARD_ADS description VWARD ADS BASE", "filter profile VWARD_ADS dns53 upstream 192.168.9.1:15353")
	if e := adsInstallCheckFrom(matching, "192.168.9.1", true); e == nil {
		t.Fatal("fresh install adopted pre-existing matching profile")
	}
	if e := adsInstallCheckFrom(matching, "192.168.9.1", false); e != nil {
		t.Fatal("existing mode should not adopt/remove on read", e)
	}
	collision := append(append([]string{}, input...), "filter profile Foreign2 dns53 upstream 192.168.9.1:15353")
	if e := adsInstallCheckFrom(collision, "192.168.9.1", true); e == nil {
		t.Fatal("foreign port dependency accepted")
	}
}
func TestADSInstallPreflightEngine(t *testing.T) {
	if e := adsInstallCheckFrom([]string{"filter engine opkg"}, "192.168.9.1", true); e == nil || !strings.Contains(e.Error(), "другой DNS") {
		t.Fatal(e)
	}
}
func TestADSRemovalRequiresOwnership(t *testing.T) {
	lines := []string{"filter engine public", "filter profile VWARD_ADS description VWARD ADS BASE", "filter profile VWARD_ADS dns53 upstream 192.168.9.1:15353", "filter assign interface profile Home VWARD_ADS"}
	if _, e := adsRemovalPlan(lines, "192.168.9.1", adsOwnership{}); e == nil {
		t.Fatal("unowned profile accepted")
	}
	own := adsOwnership{Schema: 1, Engine: true, Profiles: map[string][]string{"VWARD_ADS": adsProfileRows(lines, "VWARD_ADS")}, Assignments: []string{"filter assign interface profile Home VWARD_ADS"}}
	cmds, e := adsRemovalPlan(lines, "192.168.9.1", own)
	if e != nil || strings.Join(cmds, "\n") != "dns-proxy no filter assign interface profile Home\ndns-proxy no filter profile VWARD_ADS\ndns-proxy no filter engine" {
		t.Fatal(cmds, e)
	}
	foreign := append(append([]string{}, lines...), "filter assign host profile 00:11:22:33:44:55 VWARD_ADS")
	if _, e := adsRemovalPlan(foreign, "192.168.9.1", own); e == nil {
		t.Fatal("foreign assignment would be removed")
	}
	changed := append(append([]string{}, lines...), "filter profile VWARD_ADS intercept enable")
	if _, e := adsRemovalPlan(changed, "192.168.9.1", own); e == nil {
		t.Fatal("changed profile accepted")
	}
	other := append(append([]string{}, lines...), "filter profile Foreign description Foreign", "filter profile Foreign dns53 upstream 192.0.2.53")
	cmds, e = adsRemovalPlan(other, "192.168.9.1", own)
	if e != nil || strings.Contains(strings.Join(cmds, "\n"), "no filter engine") {
		t.Fatal(cmds, e)
	}
	cmds, e = adsRemovalPlan([]string{"filter engine public", "filter profile Foreign description Foreign", "filter profile Foreign dns53 upstream 192.0.2.53"}, "192.168.9.1", adsOwnership{})
	if e != nil || len(cmds) != 0 {
		t.Fatal("no-op not recognized", cmds, e)
	}
}
func TestADSSaveBoundary(t *testing.T) {
	d := t.TempDir()
	n := filepath.Join(d, "ndmc")
	const mock = `#!/bin/sh
case "$2" in
 "show running-config"|"more running-config") printf '!\nsystem\n!\n';;
 "more startup-config") if [ "$BOUNDARY" = equal ];then printf '!\nsystem\n!\n';elif [ "$BOUNDARY" = different ];then printf '!\nsystem\n firmware other\n!\n';else exit 1;fi;;
 *) exit 99;;
esac
`
	if e := os.WriteFile(n, []byte(mock), 0700); e != nil {
		t.Fatal(e)
	}
	c := defaults()
	c.NDMC = n
	for _, tc := range []struct {
		mode, allow string
		ok          bool
	}{{"equal", "", true}, {"different", "", false}, {"denied", "", false}, {"different", "1", true}, {"denied", "1", true}} {
		t.Setenv("BOUNDARY", tc.mode)
		t.Setenv("VWARD_ALLOW_SAVE_CURRENT", tc.allow)
		if e := adsSavedBoundary(c); (e == nil) != tc.ok {
			t.Fatal(tc, e)
		}
	}
}
