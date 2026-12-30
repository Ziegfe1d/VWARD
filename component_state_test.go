package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestComponentConfigModes(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	t.Setenv("VWARD_CONFIG", p)
	for _, tc := range []struct {
		name, raw    string
		mode         string
		vpn, ads, ok bool
	}{
		{"ads-only", `{"components":"ads","lan":"br0","router_dns":"192.168.9.1"}`, "ads", false, true, true},
		{"vpn-only", `{"components":"vpn","subscription":"https://fixture.invalid/s","wan":"eth3","lan":"br0","router_dns":"192.168.9.1"}`, "vpn", true, false, true},
		{"all", `{"components":"all","subscription":"https://fixture.invalid/s","wan":"eth3","lan":"br0","router_dns":"192.168.9.1"}`, "all", true, true, true},
		{"legacy", `{"subscription":"https://fixture.invalid/s","wan":"eth3","lan":"br0","router_dns":"192.168.9.1"}`, "all", true, true, true},
		{"unknown", `{"components":"other","subscription":"https://fixture.invalid/s","wan":"eth3","lan":"br0","router_dns":"192.168.9.1"}`, "", false, false, false},
		{"ads-only-invalid-lan", `{"components":"ads","router_dns":"192.168.9.1"}`, "", false, false, false},
		{"missing-vpn-subscription", `{"components":"vpn","wan":"eth3","lan":"br0","router_dns":"192.168.9.1"}`, "", false, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if e := os.WriteFile(p, []byte(tc.raw), 0600); e != nil {
				t.Fatal(e)
			}
			c, e := loadConfig()
			if (e == nil) != tc.ok {
				t.Fatalf("config validity %v, want %v", e, tc.ok)
			}
			if tc.ok && (c.componentMode() != tc.mode || c.hasVPN() != tc.vpn || c.hasADS() != tc.ads) {
				t.Fatalf("mode mismatch")
			}
			got, _ := os.ReadFile(p)
			if string(got) != tc.raw {
				t.Fatal("config rewritten on read")
			}
		})
	}
}
func TestADSOnlyLANWithVPNDefault(t *testing.T) {
	raw := freshNative
	l, d, e := selectFreshLAN(raw, fixtureLinks())
	if e != nil || l != "home-lan" || d != "10.77.42.1" {
		t.Fatalf("LAN discovery: %q %q %v", l, d, e)
	}
	links := fixtureLinks()
	links[0].flags = 0
	if _, _, e = selectFreshLAN(raw, links); e == nil {
		t.Fatal("accepted disconnected Home")
	}
}
func TestComponentSelectionPreservesUnknownConfig(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	t.Setenv("VWARD_CONFIG", p)
	raw := []byte(`{"subscription":"https://fixture.invalid/s","wan":"eth3","lan":"br0","router_dns":"192.168.9.1","custom_field":{"nested":123},"country":"DE"}`)
	if e := os.WriteFile(p, raw, 0600); e != nil {
		t.Fatal(e)
	}
	if e := setComponentMode("ads"); e != nil {
		t.Fatal(e)
	}
	b, e := os.ReadFile(p)
	if e != nil {
		t.Fatal(e)
	}
	var got map[string]any
	if e = json.Unmarshal(b, &got); e != nil {
		t.Fatal(e)
	}
	if got["components"] != "ads" || got["subscription"] != "https://fixture.invalid/s" || got["custom_field"].(map[string]any)["nested"] != float64(123) {
		t.Fatal("user config lost")
	}
	c, e := loadConfig()
	if e != nil || c.componentMode() != "ads" {
		t.Fatal(e)
	}
}
func TestCountryPersistenceDoesNotReinstallRemovedComponent(t *testing.T) {
	dir := t.TempDir()
	p := filepath.Join(dir, "config.json")
	t.Setenv("VWARD_CONFIG", p)
	if e := os.WriteFile(p, []byte(`{"components":"vpn","subscription":"https://fixture.invalid/s","wan":"eth3","lan":"br0","router_dns":"192.168.9.1","country":"DE","unknown":"preserve"}`), 0600); e != nil {
		t.Fatal(e)
	}
	if e := setConfigCountry("FI"); e != nil {
		t.Fatal(e)
	}
	c, e := loadConfig()
	if e != nil || c.Country != "FI" || c.componentMode() != "vpn" {
		t.Fatal(c, e)
	}
	b, _ := os.ReadFile(p)
	if !strings.Contains(string(b), "preserve") {
		t.Fatal("unrelated field lost")
	}
}
