package main

import (
	"os"
	"strings"
	"testing"
)

const routerHeaderFixture = "! $$$ Agent: cli\n! $$$ Last change: Thu, 31 Dec 2026 06:52:43 GMT\n! $$$ Md5 checksum: 0123456789abcdef0123456789abcdef\n! $$$ Model: Viva\n! $$$ Username: admin\n! $$$ Version: 5.02.C.2.0-1\n"

func TestMetadataLifecycleReview(t *testing.T) {
	raw := "!\nsystem\n!\n"
	if e := retirementNativeSafeMode(raw, "OpkgTun0", true, true); e != nil {
		t.Fatal("baseline", e)
	}
	if e := retirementNativeSafeMode(routerHeaderFixture+raw, "OpkgTun0", true, true); e != nil {
		t.Error("valid native header", e)
	}
	a, e := retirementComparable(routerHeaderFixture + raw)
	if e != nil {
		t.Fatal(e)
	}
	b, e := retirementComparable(strings.Replace(routerHeaderFixture, "0123456789abcdef0123456789abcdef", "1123456789abcdef0123456789abcdef", 1) + raw)
	if e != nil {
		t.Fatal(e)
	}
	if a != b {
		t.Error("legitimate checksum change rejected")
	}
	c, e := retirementComparable(routerHeaderFixture + strings.Replace(raw, "system", "hostname local", 1))
	if e != nil {
		t.Fatal(e)
	}
	if a == c {
		t.Error("real config change lost")
	}
	d, e := retirementComparable(strings.Replace(routerHeaderFixture, "Username: admin", "Username: other", 1) + raw)
	if e != nil {
		t.Fatal(e)
	}
	if a == d {
		t.Error("stable metadata changed unnoticed")
	}
	for name, invalid := range map[string]string{
		"malformed-md5":  strings.Replace(routerHeaderFixture, "0123456789abcdef0123456789abcdef", "invalid", 1) + raw,
		"malformed-time": strings.Replace(routerHeaderFixture, "Thu, 31 Dec 2026 06:52:43 GMT", "bad", 1) + raw,
		"unknown-header": strings.Replace(routerHeaderFixture, "Username: admin", "Unknown: value", 1) + raw,
		"duplicate-md5":  strings.Replace(routerHeaderFixture, "! $$$ Model:", "! $$$ Md5 checksum: 0123456789abcdef0123456789abcdef\n! $$$ Model:", 1) + raw,
		"mid-body":       raw + routerHeaderFixture,
	} {
		if e := retirementNativeSafeMode(invalid, "OpkgTun0", true, true); e == nil {
			t.Errorf("%s unexpectedly accepted", name)
		}
	}
}

func TestMetadataOwnedRetirement(t *testing.T) {
	raw := routerHeaderFixture + freshOwnedVPN
	c, p, l := removalFixture(t, raw)
	// Keep sample metadata stable except checksum; fixture writes actual ACK.
	mock := strings.Replace(removalMock, "p.write_text(written)", `written=written.replace("0123456789abcdef0123456789abcdef","1123456789abcdef0123456789abcdef")
p.write_text(written)`, 1)
	mock = strings.Replace(mock, "Copied: running-config -> startup-config", `Core::FileSystem::Repository: Copied \"flash:startup-config\".`, 1)
	if e := os.WriteFile(c.NDMC, []byte(mock), 0700); e != nil {
		t.Fatal(e)
	}
	o, e := vpnOwnershipV2ForTest(raw, true, true)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(vpnOwnershipPath(), []byte("VWARD_VPN_OWNED_2 "+o.Hash+" "+o.AutoHash+" "+o.RouteHash+"\n"), 0600); e != nil {
		t.Fatal(e)
	}
	plan, e := makeRetirementProjection(raw, c, true, false, &o, adsOwnership{})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = applyOwnedVPNRemoval(c, plan, true, false, func(configuration) error { return nil }); e != nil {
		t.Fatal(e)
	}
	got, _ := os.ReadFile(p)
	calls, _ := os.ReadFile(l)
	if strings.Contains(string(got), "OpkgTun0") || !strings.Contains(string(got), "Wireguard0") || !strings.Contains(string(got), "RU_Segment") || strings.Count(string(calls), "copy running-config startup-config") != 1 {
		t.Fatal("unexpected retirement result")
	}
	if _, e = os.Stat(catalogPendingPath()); !os.IsNotExist(e) {
		t.Fatal("pending not clear", e)
	}
}
