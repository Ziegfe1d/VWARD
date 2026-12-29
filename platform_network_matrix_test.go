package main

import (
	"fmt"
	"net"
	"net/netip"
	"strings"
	"testing"
)

func TestPlatformWANMatrix(t *testing.T) {
	// Each pair models distinct route priority selection incl. equal lowest metric ambiguity.
	for _, a := range []int{0, 1, 10, 100, 65536} {
		for _, b := range []int{0, 1, 10, 100, 65536} {
			t.Run(fmt.Sprintf("metric-%d-%d", a, b), func(t *testing.T) {
				x := strings.Replace(wanRoute, " 10 ", fmt.Sprintf(" %d ", a), 1)
				y := strings.Replace(backupRoute, " 20 ", fmt.Sprintf(" %d ", b), 1)
				w, l, d, e := selectFreshNetwork(freshNative, routeHeader+x+y, fixtureLinks())
				if a == b {
					if e == nil {
						t.Fatal("tie accepted")
					}
					return
				}
				want := "uplink.12"
				if b < a {
					want = "ppp7"
				}
				if e != nil || w != want || l != "home-lan" || d != "10.77.42.1" {
					t.Fatalf("%v %v %v %v", w, l, d, e)
				}
			})
		}
	}
	for _, kind := range []string{"GigabitEthernet", "FastEthernet", "Ethernet", "VLAN", "PPPoE", "UsbLte", "UsbModem", "LTE", "WifiStation", "Wireguard", "OpenVPN", "OpkgTun", "Bridge", "IPsec", "unknown"} {
		t.Run("kind-"+kind, func(t *testing.T) {
			raw := strings.Replace(freshNative, "GigabitEthernet\n", ""+kind+"\n", 1)
			w, _, _, e := selectFreshNetwork(raw, routeHeader+wanRoute, fixtureLinks())
			valid := kind != "Wireguard" && kind != "OpenVPN" && kind != "OpkgTun" && kind != "Bridge" && kind != "IPsec" && kind != "unknown"
			if valid {
				if e != nil || w != "uplink.12" {
					t.Fatalf("expected WAN: %q %v", w, e)
				}
			} else if e == nil {
				t.Fatal("accepted nonprovider")
			}
		})
	}
	for _, bad := range []string{"0.0.0.0", "127.0.0.1", "169.254.0.1", "224.0.0.1", "255.255.255.255", "::1", "10.77.42.256", "10.77.42.1/24", ""} {
		t.Run("bad-home-"+bad, func(t *testing.T) {
			raw := strings.Replace(freshNative, "10.77.42.1", bad, 1)
			links := fixtureLinks()
			if p, e := netip.ParsePrefix(bad + "/24"); e == nil {
				links[0].addresses = []netip.Prefix{p}
			}
			if _, _, _, e := selectFreshNetwork(raw, routeHeader+wanRoute, links); e == nil {
				t.Fatal("accepted invalid Home")
			}
		})
	}
	for _, flag := range []net.Flags{0, net.FlagLoopback, net.FlagUp | net.FlagLoopback, net.FlagRunning, net.FlagBroadcast} {
		t.Run(fmt.Sprintf("wan-flags-%d", flag), func(t *testing.T) {
			links := fixtureLinks()
			links[1].flags = flag
			if _, _, _, e := selectFreshNetwork(freshNative, routeHeader+wanRoute, links); e == nil {
				t.Fatal("accepted inactive WAN")
			}
		})
	}
}
