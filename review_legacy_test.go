package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/netip"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

// Model an existing installation with user-reported counts; addresses and
// device identifiers below are synthetic and never sent to any real router.
func reviewLegacyFixture(t *testing.T) (configuration, string, string) {
	t.Helper()
	dir := t.TempDir()
	path := filepath.Join(dir, "config.json")
	t.Setenv("VWARD_CONFIG", path)
	rawConfig := `{"subscription":"https://fixture.invalid/sub","country":"DE","wan":"eth3","lan":"br0","router_dns":"192.168.9.1","tunnel":"opkgtun0","native_tunnel":"OpkgTun0","auto_group":"Auto_Domains","unknown":{"keep":true}}`
	if e := os.WriteFile(path, []byte(rawConfig), 0600); e != nil {
		t.Fatal(e)
	}
	c, e := loadConfig()
	if e != nil {
		t.Fatal(e)
	}
	c.Runtime = filepath.Join(dir, "run")
	var b strings.Builder
	b.WriteString(catBase)
	// The user indicated 81+10+2+36 owned routes; model with disjoint valid /24s.
	for i, sp := range ipCatalogSpecs {
		n := []int{0, 81, 10, 2, 36}[i]
		owned := []string{}
		for j := 0; j < n; j++ {
			p := netip.MustParsePrefix(fmt.Sprintf("13.%d.%d.0/24", i+1, j+1))
			owned = append(owned, p.String())
			b.WriteString(ipRouteLine(p, c.NativeTunnel) + "\n!\n")
		}
		if e = writeIPCategoryState(ipCatalogStatePath(dir, sp.name), ipCategoryState{Schema: 1, Tunnel: c.NativeTunnel, Owned: owned}); e != nil {
			t.Fatal(e)
		}
	}
	// Nine external Telegram route prefixes; don't use the user's personal data.
	for j := 0; j < 9; j++ {
		p := netip.MustParsePrefix(fmt.Sprintf("14.1.%d.0/24", j+1))
		b.WriteString(ipRouteLine(p, c.NativeTunnel) + "\n!\n")
	}
	b.WriteString("object-group fqdn UserList\n description UserList\n include example.net\n!\ndns-proxy\n route object-group UserList ISP auto\n filter engine public\n")
	for _, p := range adsProfiles[:3] {
		fmt.Fprintf(&b, " filter profile %s description \"VWARD ADS %s\"\n filter profile %s dns53 upstream %s:%d\n filter profile %s intercept enable\n", p.name, p.label, p.name, c.RouterDNS, p.port, p.name)
	}
	b.WriteString(" filter assign interface profile Home VWARD_ADS\n!\n")
	return c, b.String(), rawConfig
}
func TestReviewLegacyCompatibilityHolds(t *testing.T) {
	c, raw, config := reviewLegacyFixture(t)
	if c.componentMode() != "all" || c.Components != "" {
		t.Fatal("legacy mode changed")
	}
	if e := catalogMutationGuard(c); e != nil {
		t.Fatal(e)
	}
	lines, e := adsConfigLines(raw)
	if e != nil {
		t.Fatal(e)
	}
	p, e := adsRequiredFrom(lines, c.RouterDNS)
	if e != nil || !slices.Equal(p, adsProfiles[:3]) {
		t.Fatal(p, e)
	}
	r, e := readADSOwnership()
	if e != nil || len(r.Profiles) != 0 {
		t.Fatal("legacy ownership claimed", r, e)
	}
	for _, tc := range []struct {
		name     string
		vpn, ads bool
	}{{"all", true, true}, {"vpn", true, false}, {"ads", false, true}} {
		if _, e := makeRetirementProjection(raw, c, tc.vpn, tc.ads, nil, r); e == nil {
			t.Fatalf("legacy uninstall %s accepted foreign settings", tc.name)
		}
	}
	b, e := os.ReadFile(configPath())
	if e != nil || string(b) != config {
		t.Fatal("legacy config rewritten", e)
	}
	if _, e = os.Stat(adsOwnershipPath()); !os.IsNotExist(e) {
		t.Fatal("legacy ownership file created")
	}
	t.Log("legacy selection all, BASE/HONOR/TCL confirmed, 129 owned and 9 external routes readable, legacy retirement correctly HOLD; config untouched")
}
func TestReviewUpgradeWindowNativeMutation(t *testing.T) {
	c, raw, _ := reviewLegacyFixture(t)
	dir := filepath.Dir(configPath())
	if e := os.Mkdir(filepath.Join(dir, ".upgrade-backup.fixture"), 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "upgrade.pending"), []byte("upgrade-in-progress\n"), 0600); e != nil {
		t.Fatal(e)
	}
	// Actual same engine invoked by the worker after the health token becomes ready.
	f := &ipCatFixture{raw: raw}
	call := func(ctx context.Context, s string) (string, error) {
		if strings.HasPrefix(s, "object-group fqdn Domain27 include ") {
			x := strings.TrimPrefix(s, "object-group fqdn Domain27 include ")
			f.commands = append(f.commands, s)
			f.raw = strings.Replace(f.raw, " include telegram.org\n", " include telegram.org\n include "+x+"\n", 1)
			return "OK", nil
		}
		return f.call(ctx, s)
	}
	lock, e := lockNativeLists(c.Runtime)
	if e != nil {
		t.Fatal(e)
	}
	defer lock.Close()
	if e = catalogMutationGuard(c); e != nil {
		t.Log("held correctly", e)
		return
	}
	feed := catalogDomainCacheEntry{at: time.Now(), primary: []string{"t.me"}, confirmed: []string{"t.me"}}
	n, _, e := syncCatalogDomains(context.Background(), c, call, "telegram", feed, func() bool { return true })
	if e == nil && n > 0 && f.count("system configuration save") > 0 {
		t.Fatalf("upgrade backup exists, yet native catalog committed n=%d calls=%v", n, f.commands)
	}
	if e == nil {
		t.Fatalf("expected upgrade HOLD, got n=%d calls=%v", n, f.commands)
	}
}

func TestReviewUpgradeMarkerFreshException(t *testing.T) {
	c, _, cfg := reviewLegacyFixture(t)
	dir := filepath.Dir(configPath())
	digest := fmt.Sprintf("%x", sha256.Sum256([]byte(cfg)))
	if e := os.WriteFile(filepath.Join(dir, "install.pending"), []byte("all "+digest+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := validateInstallReceipt(c); e != nil {
		t.Fatal(e)
	}
	if e := catalogMutationGuard(c); e == nil {
		t.Fatal("ordinary writer bypassed fresh pending")
	}
	if e := catalogMutationGuardMode(c, true); e != nil {
		t.Fatal("validated fresh install should remain possible", e)
	}
	if e := os.WriteFile(filepath.Join(dir, "upgrade.pending"), []byte("upgrade-in-progress\n"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := catalogMutationGuardMode(c, true); e == nil {
		t.Fatal("fresh install bypassed upgrade.pending")
	}
}
