package main

import (
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestFreshNetworkDoesNotGuess(t *testing.T) {
	c := defaults()
	if c.WAN != "" || c.LAN != "" || c.RouterDNS != "" {
		t.Fatalf("fresh guesses: %s %s %s", c.WAN, c.LAN, c.RouterDNS)
	}
}
func TestExistingNetworkPreserved(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("VWARD_CONFIG", path)
	b := []byte(`{"subscription":"https://example.invalid/x","wan":"wan.custom","lan":"lan.custom","router_dns":"10.47.2.1","tunnel":"mytun","native_tunnel":"OpkgTun8"}`)
	if e := os.WriteFile(path, b, 0600); e != nil {
		t.Fatal(e)
	}
	c, e := loadConfig()
	if e != nil || c.WAN != "wan.custom" || c.LAN != "lan.custom" || c.RouterDNS != "10.47.2.1" || c.Tunnel != "mytun" || c.NativeTunnel != "OpkgTun8" {
		t.Fatalf("unexpected %v %v", c, e)
	}
	after, _ := os.ReadFile(path)
	if string(after) != string(b) {
		t.Fatal("config rewritten")
	}
	for _, raw := range []string{`{"subscription":"https://example.invalid/x"}`, `{"subscription":"https://example.invalid/x","wan":"","lan":"x","router_dns":"10.0.0.1"}`} {
		os.WriteFile(path, []byte(raw), 0600)
		if _, e := loadConfig(); e == nil {
			t.Fatalf("accepted incomplete: %s", raw)
		}
	}
}

const routeHeader = "Iface Destination Gateway Flags RefCnt Use Metric Mask MTU Window IRTT\n"
const freshNative = `Interface, name = "Home"
  id: Bridge0
  interface-name: Home
  type: Bridge
  state: up
  link: up
  security-level: private
  global: no
  address: 10.77.42.1
  mask: 255.255.255.0
  ipv6:
    address: fe80::1
Interface, name = "ISP"
  id: GigabitEthernet1
  interface-name: ISP
  type: GigabitEthernet
  state: up
  link: up
  security-level: public
  global: yes
  address: 100.64.0.2
  mask: 255.252.0.0
Interface, name = "Reserve"
  id: PPPoE1
  interface-name: Reserve
  type: PPPoE
  state: up
  link: up
  security-level: public
  global: yes
  address: 203.0.113.8
  mask: 255.255.255.255
`
const wanRoute = "uplink.12 00000000 01005664 0003 0 0 10 00000000 0 0 0\n"
const backupRoute = "ppp7 00000000 00000000 0001 0 0 20 00000000 0 0 0\n"

func fixtureLinks() []localInterface {
	return []localInterface{{"home-lan", net.FlagUp, []netip.Prefix{netip.MustParsePrefix("10.77.42.1/24")}}, {"uplink.12", net.FlagUp, []netip.Prefix{netip.MustParsePrefix("100.64.0.2/14")}}, {"ppp7", net.FlagUp, []netip.Prefix{netip.MustParsePrefix("203.0.113.8/32")}}}
}
func TestFreshNetworkSelection(t *testing.T) {
	for _, tc := range []struct{ name, routes, want string }{{"single", wanRoute, "uplink.12"}, {"two-priority", wanRoute + backupRoute, "uplink.12"}, {"ppp-preferred", strings.Replace(wanRoute, " 10 ", " 30 ", 1) + backupRoute, "ppp7"}} {
		t.Run(tc.name, func(t *testing.T) {
			w, l, d, e := selectFreshNetwork(freshNative, routeHeader+tc.routes, fixtureLinks())
			if e != nil || w != tc.want || l != "home-lan" || d != "10.77.42.1" {
				t.Fatalf("%q %q %q %v", w, l, d, e)
			}
		})
	}
}
func TestFreshNetworkRefusal(t *testing.T) {
	for _, tc := range []struct {
		name, native, routes string
		edit                 func([]localInterface) []localInterface
	}{
		{"tie", freshNative, wanRoute + strings.Replace(backupRoute, " 20 ", " 10 ", 1), nil},
		{"no-default", freshNative, "", nil},
		{"down-route", freshNative, strings.Replace(wanRoute, "0003", "0002", 1), nil},
		{"reject-route", freshNative, strings.Replace(wanRoute, "0003", "0203", 1), nil},
		{"bad-metric", freshNative, strings.Replace(wanRoute, " 10 ", " xx ", 1), nil},
		{"VPN-default", strings.Replace(freshNative, "type: GigabitEthernet", "type: OpkgTun", 1), wanRoute, nil},
		{"not-public", strings.Replace(freshNative, "security-level: public", "security-level: private", 1), wanRoute, nil},
		{"not-global", strings.Replace(freshNative, "global: yes", "global: no", 1), wanRoute, nil},
		{"unknown-type", strings.Replace(freshNative, "type: GigabitEthernet", "type: Unknown", 1), wanRoute, nil},
		{"home-renamed", strings.Replace(freshNative, "interface-name: Home", "interface-name: Elsewhere", 1), wanRoute, nil},
		{"home-wrong-mask", strings.Replace(freshNative, "255.255.255.0", "255.255.0.0", 1), wanRoute, nil},
		{"bad-mask", strings.Replace(freshNative, "255.255.255.0", "255.0.255.0", 1), wanRoute, nil},
		{"duplicate-home-field", strings.Replace(freshNative, "interface-name: Home", "interface-name: Home\n  interface-name: Other", 1), wanRoute, nil},
		{"partial-native", strings.Split(freshNative, "Interface, name = \"Reserve\"")[0] + "Interface, name = \"Reserve\"\n  id: PPPoE1", wanRoute, nil},
		{"home-linkdown", freshNative, wanRoute, func(a []localInterface) []localInterface { a[0].flags = 0; return a }},
		{"wan-address-mismatch", freshNative, wanRoute, func(a []localInterface) []localInterface { a[1].addresses = nil; return a }},
		{"ambiguous-linux-home", freshNative, wanRoute, func(a []localInterface) []localInterface {
			return append(a, localInterface{"duplicate", net.FlagUp, a[0].addresses})
		}},
		{"ambiguous-linux-wan", freshNative, wanRoute, func(a []localInterface) []localInterface {
			return append(a, localInterface{"duplicate", net.FlagUp, a[1].addresses})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			a := fixtureLinks()
			if tc.edit != nil {
				a = tc.edit(a)
			}
			w, l, d, e := selectFreshNetwork(tc.native, routeHeader+tc.routes, a)
			if e == nil || w != "" || l != "" || d != "" {
				t.Fatalf("accepted %q %q %q %v", w, l, d, e)
			}
		})
	}
}
