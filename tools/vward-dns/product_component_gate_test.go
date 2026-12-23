package main

import (
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestNativeComponentMarkerLifetime(t *testing.T) {
	dir := t.TempDir()
	marker := filepath.Join(dir, "disabled")
	policy, e := dnsfilter.Parse(strings.NewReader("block exact ads.test\n"))
	if e != nil {
		t.Fatal(e)
	}
	f := &filterRuntime{componentMarker: marker}
	f.setManual(policy)
	for _, v := range []struct {
		body    string
		allowed bool
	}{
		{"", true},
		{"disabled by install.sh 2026-12-20T12:15:00+0300: AdGuard Home not found\n", true},
		{"disabled by install.sh 2026-12-20T12:15:00+0300: legacy AdGuard Home not found\n", true},
		{"disabled from VWARD Panel 2026-12-23T12:15:00+0300\n", false},
		{"disabled by install.sh 2026-12-20T12:15:00+0300: AdGuard Home not found\nextra\n", false},
		{"", true},
	} {
		if v.body == "" {
			_ = os.Remove(marker)
		} else if e = os.WriteFile(marker, []byte(v.body), 0600); e != nil {
			t.Fatal(e)
		}
		f.refreshComponentGate()
		if nativeComponentAllowed(marker) != v.allowed || f.policy().BlocksQuery("ads.test.") != v.allowed {
			t.Fatal(v)
		}
	}
	if e = os.Symlink("/dev/null", marker); e != nil {
		t.Fatal(e)
	}
	f.refreshComponentGate()
	global := &globalFilterController{componentMarker: marker, state: globalFilterState{rules: policy, generation: "manual"}}
	if e = global.refresh(); e != nil || global.snapshot().rules != nil || global.snapshot().generation != "off" {
		t.Fatal("global component disable not honored", e)
	}
	if f.policy() != nil {
		t.Fatal("symlink disable not honored")
	}
}
