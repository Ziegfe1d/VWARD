package main

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
	"vward/internal/dnsfilter"
)

func TestADSTypeProfileRegistryAndPolicy(t *testing.T) {
	expected := []string{"BASE", "HONOR", "TCL", "SAMSUNG", "LG", "TV", "MOBILE", "IOT"}
	if len(adsProfiles) != len(expected) {
		t.Fatal(adsProfiles)
	}
	for i, label := range expected {
		p, ok := adsProfileByKind(strings.ToLower(label))
		if !ok || p.label != label || p.port != 15353+i {
			t.Fatal(label, p, ok)
		}
	}
	base, _, e := adsParseDomains(strings.NewReader("ads.example.invalid\naic.cdpbeacon.lgtvcommon.com\nacr0.samsungcloudsolution.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	tests := map[string]map[string]bool{
		"tv":     {"events.cid.samba.tv": true, "www.events.cid.samba.tv": false, "aic.cdpbeacon.lgtvcommon.com": false, "acr0.samsungcloudsolution.com": false, "samsungads.com": false, "apm.yun.hihonor.com": false},
		"mobile": {"apm.yun.hihonor.com": true, "www.apm.yun.hihonor.com": false, "cloud.hihonor.com": false, "events.cid.samba.tv": false, "samsungads.com": false},
		"iot":    {"apm.yun.hihonor.com": false, "events.cid.samba.tv": false, "cloud.hihonor.com": false, "aic.cdpbeacon.lgtvcommon.com": true},
	}
	for kind, x := range tests {
		p, _ := adsProfileByKind(kind)
		extra, e := adsExtra(p, base)
		if e != nil {
			t.Fatal(e)
		}
		for d, want := range x {
			if got := adsBlocked(base, extra, d, nil); got != want {
				t.Fatal(kind, d, got, want)
			}
		}
		if !adsBlocked(base, extra, "ads.example.invalid", nil) || adsBlocked(base, extra, "www.youtube.com", nil) || adsBlocked(base, extra, "yandex.ru", nil) {
			t.Fatal("base/ordinary services changed", kind)
		}
	}
	local, _ := dnsfilter.Parse(strings.NewReader("allow exact apm.yun.hihonor.com"))
	p, _ := adsProfileByKind("mobile")
	extra, _ := adsExtra(p, base)
	if adsBlockedWithCustom(base, extra, local, "apm.yun.hihonor.com", nil) {
		t.Fatal("user exception lost")
	}
}
func TestADSTypeProfileMixedNativeAndReservedForeign(t *testing.T) {
	lines := legacyProfiles()
	ps, e := adsRequiredFrom(lines, "192.168.1.1")
	if e != nil || len(ps) != 3 {
		t.Fatal(ps, e)
	}
	p, _ := adsProfileByKind("tv")
	foreign := append(append([]string(nil), lines...), "filter profile Foreign description Foreign", "filter profile Foreign dns53 upstream 192.168.1.1:15358")
	if ps, e = adsRequiredFrom(foreign, "192.168.1.1"); e != nil || len(ps) != 3 {
		t.Fatal("unused future port blocked legacy upgrade", ps, e)
	}
	if _, _, e = adsPlanSelected(foreign, "192.168.1.1", p, false); e == nil {
		t.Fatal("foreign TV port accepted")
	}
	loopback := append(append([]string(nil), lines...), "filter profile Foreign description Foreign", "filter profile Foreign dns53 upstream 127.0.0.1:15358")
	if _, _, e = adsPlanSelected(loopback, "192.168.1.1", p, false); e == nil {
		t.Fatal("foreign loopback TV port accepted")
	}
	if ps, e = adsRequiredFrom(loopback, "192.168.1.1"); e != nil || len(ps) != 3 {
		t.Fatal("unused loopback port disrupted legacy", ps, e)
	}

	sameName := append(append([]string(nil), lines...), "filter profile VWARD_ADS_TV description Foreign", "filter profile VWARD_ADS_TV dns53 upstream 192.168.1.1:15358")
	if ps, e = adsRequiredFrom(sameName, "192.168.1.1"); e != nil || len(ps) != 3 {
		t.Fatal("foreign future ID disrupted legacy", ps, e)
	}
	if _, _, e = adsPlanSelected(sameName, "192.168.1.1", p, false); e == nil {
		t.Fatal("same-name foreign adopted")
	}
	oldType := adsOwnership{Schema: 1, Profiles: map[string][]string{p.name: {"filter profile VWARD_ADS_TV description VWARD ADS TV", "filter profile VWARD_ADS_TV dns53 upstream 192.168.1.1:15358"}}}
	if _, e = adsRequiredFrom(sameName, "192.168.1.1", oldType); e == nil {
		t.Fatal("changed owned TV listener could be stranded")
	}
	if _, e = adsRequiredFrom(foreign, "192.168.1.1", oldType); e == nil {
		t.Fatal("foreign reference to previously owned TV port could be stranded")
	}

	cmds, _, e := adsPlanSelected(lines, "192.168.1.1", p, false)
	if e != nil || len(cmds) != 3 || !strings.Contains(strings.Join(cmds, " "), "VWARD_ADS_TV dns53 upstream 192.168.1.1:15358") {
		t.Fatal(cmds, e)
	}
	// All eight known profiles coexist, while an additional profile cannot be created.
	all := []string{"filter engine public"}
	own := adsOwnership{Schema: 1, Profiles: map[string][]string{}, Engine: true}
	for _, p := range adsProfiles {
		all = append(all, "filter profile "+p.name+" description VWARD ADS "+p.label, fmt.Sprintf("filter profile %s dns53 upstream 192.168.1.1:%d", p.name, p.port))
		own.Profiles[p.name] = adsProfileRows(all, p.name)
	}
	if _, e = adsRequiredFrom(all, "192.168.1.1"); e == nil {
		t.Fatal("unknown exact new profile adopted")
	}
	ps, e = adsRequiredFrom(all, "192.168.1.1", own)
	if e != nil || len(ps) != 8 {
		t.Fatal(ps, e)
	}
	t.Setenv("VWARD_CONFIG", filepath.Join(t.TempDir(), "config.json"))
	if e = writeADSOwnership(own); e != nil {
		t.Fatal(e)
	}
	if got, e := readADSOwnership(); e != nil || len(got.Profiles) != 8 {
		t.Fatal(got, e)
	}
	if _, e = adsPlanRemove(append(append([]string(nil), all...), "filter profile Foreign description Foreign", "filter profile Foreign dns53 upstream 192.168.1.1:15358"), "192.168.1.1", p); e == nil {
		t.Fatal("selective removal of referenced new port accepted")
	}
	if cmds, e := adsRemovalPlan(all, "192.168.1.1", own); e != nil || len(cmds) != 9 {
		t.Fatal(cmds, e)
	}
	if e = retirementNativeSafeMode("!\nsystem\n!\nip name-server 192.0.2.1:15360\n!\n", "OpkgTun0", false, true); e == nil {
		t.Fatal("new listener port dependency missed")
	}
	if _, e = os.Stat(adsOwnershipPath()); e != nil {
		t.Fatal(e)
	}
}

func TestADSTypeProfileSharedProStress(t *testing.T) {
	path := os.Getenv("VWARD_ADS_BENCH_FIXTURE")
	if path == "" {
		t.Skip("pinned Pro fixture opt-in")
	}
	base, n, e := adsLoadPinned(path, adsBase)
	if e != nil {
		t.Fatal(e)
	}
	base.ExcludeZone("hihonor.com", "honor.com")
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	extras := make([]*dnsfilter.Policy, 0, len(adsProfiles))
	start := time.Now()
	for _, p := range adsProfiles {
		x, e := adsExtra(p, base)
		if e != nil {
			t.Fatal(e)
		}
		extras = append(extras, x)
	}
	prep := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	delta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	if delta > 1024*1024 {
		t.Fatalf("type policies duplicated/retained excessive heap: %d bytes", delta)
	}
	start = time.Now()
	queries := 0
	for i := 0; i < 50000; i++ {
		for j, p := range adsProfiles {
			if !adsBlocked(base, extras[j], "googleads.g.doubleclick.net", nil) || adsBlocked(base, extras[j], "www.youtube.com", nil) || adsBlocked(base, extras[j], "yandex.ru", nil) {
				t.Fatal("wrong ordinary service policy", p)
			}
			queries += 3
		}
	}
	t.Logf("shared pinned Pro=%d, %d extras built=%s, retained extra heap delta=%d bytes, %d decisions=%s", n, len(extras), prep, delta, queries, time.Since(start))
	runtime.KeepAlive(base)
	runtime.KeepAlive(extras)
}

func TestADSTypeMixedNativeRetirementActual(t *testing.T) {
	// Seven known profiles and one unrelated foreign profile; assignments
	// deliberately span legacy/new types. No physical router or upstream.
	for _, fail := range []bool{false, true} {
		t.Run(fmt.Sprint(fail), func(t *testing.T) {
			raw := "!\nsystem\n!\ndns-proxy\n filter engine public\n"
			own := adsOwnership{Schema: 1, Engine: true, Profiles: map[string][]string{}}
			for _, p := range adsProfiles {
				if p.label == "LG" {
					continue
				}
				raw += fmt.Sprintf(" filter profile %s description VWARD ADS %s\n filter profile %s dns53 upstream 192.168.9.1:%d\n", p.name, p.label, p.name, p.port)
			}
			raw += " filter assign interface profile Home VWARD_ADS\n filter assign host profile 02:00:00:00:00:01 VWARD_ADS_HONOR\n filter assign host profile 02:00:00:00:00:02 VWARD_ADS_TV\n filter assign host profile 02:00:00:00:00:03 VWARD_ADS_IOT\n filter profile Foreign description Foreign\n filter profile Foreign dns53 upstream 192.0.2.53\n!\n"
			c, p, l := removalFixture(t, raw)
			lines, e := adsConfigLines(raw)
			if e != nil {
				t.Fatal(e)
			}
			for _, pr := range adsProfiles {
				if rows := adsProfileRows(lines, pr.name); len(rows) > 0 {
					own.Profiles[pr.name] = rows
				}
			}
			for _, line := range lines {
				if adsAssignmentSafe(line) {
					own.Assignments = append(own.Assignments, line)
				}
			}
			if e = writeADSOwnership(own); e != nil {
				t.Fatal(e)
			}
			if fail {
				t.Setenv("RETIRE_FAIL", "dns-proxy no filter profile VWARD_ADS_TV")
			}
			e = adsNativeOffWith(c, func(configuration) error { return nil })
			calls, _ := os.ReadFile(l)
			out, _ := os.ReadFile(p)
			if fail {
				if e == nil || strings.Contains(string(calls), "copy running-config startup-config") {
					t.Fatal(e, string(calls))
				}
				if _, e = os.Stat(catalogPendingPath()); e != nil {
					t.Fatal("pending lost", e)
				}
				if o, e := readADSOwnership(); e != nil || len(o.Profiles) != 7 {
					t.Fatal("ownership discarded", o, e)
				}
			} else {
				if e != nil || strings.Contains(string(out), "VWARD_ADS") || !strings.Contains(string(out), "filter profile Foreign dns53 upstream 192.0.2.53") || !strings.Contains(string(out), "filter engine public") || strings.Count(string(calls), "copy running-config startup-config") != 1 {
					t.Fatal(e, string(out), string(calls))
				}
				if o, e := readADSOwnership(); e != nil || len(o.Profiles) != 0 {
					t.Fatal(o, e)
				}
			}
		})
	}
}
func TestADSTypeHealthDoesNotAdoptForeignPort(t *testing.T) {
	p, _ := adsProfileByKind("tv")
	for _, s := range []string{"arbitrary TXT", "pro/HONOR/profile-v2/v1.0.20 queries=1 blocked=0"} {
		if adsHealthMatches(p, s, false) || adsHealthMatches(p, s, true) {
			t.Fatal("unrelated health accepted", s)
		}
	}
	if !adsHealthMatches(p, adsHealthTier(p)+" queries=1 blocked=0", true) {
		t.Fatal("current type rejected")
	}
}
