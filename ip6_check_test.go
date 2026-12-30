package main

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"
)

const ipv6CheckConfig = `! $$$ Synthetic metadata
interface OpkgTun0
 description VWARD
 ip address 198.18.0.1 255.255.255.252
 ipv6 address fd00:1234::1/64
 up
!
interface Wireguard0
 ipv6 address fd00:5678::1/64
!
ipv6 route 2001:db8:40::/48 OpkgTun0
!
ipv6 route 2001:db8:50::/48 Wireguard0
!
ip policy Synthetic
 ipv6 route 2001:db8:60::/48 Wireguard0 auto reject
!
`
const ipv6CheckRoutes = `route6:
 destination: ::/0
 gateway: fe80::1
 interface: ISP
 metric: 1024
 flags: U
 rejecting: no
 proto: boot
 floating: no
 static: no
route6:
 destination: 2001:db8:40::/48
 gateway: ::
 interface: OpkgTun0
 metric: 256
 flags: U
 rejecting: no
 proto: boot
 floating: no
 static: yes
route6:
 destination: 2001:db8:50::/48
 gateway: ::
 interface: Wireguard0
 metric: 256
 flags: U
 rejecting: yes
 proto: boot
 floating: no
 static: yes
`

func TestIPv6CheckNativeEvidence(t *testing.T) {
	c := defaults()
	x, e := inspectIPv6Config(ipv6CheckConfig+"\x1b[K", c.NativeTunnel)
	if e != nil || x.tunAddress != 1 || x.globalRoutes != 2 || x.policyRoutes != 1 || x.ownRoutes != 1 || x.otherRoutes != 2 {
		t.Fatalf("evidence=%+v err=%v", x, e)
	}
	for _, raw := range []string{"", strings.TrimSuffix(ipv6CheckConfig, "!\n"), ipv6CheckConfig + "\x1b[H", strings.Replace(ipv6CheckConfig, "2001:db8:40::/48", "not-a-prefix", 1), ipv6CheckConfig + "interface OpkgTun0\n!\n", strings.Replace(ipv6CheckConfig, " ipv6 route 2001:db8:60::/48 Wireguard0 auto reject", " ipv6 route default", 1), strings.Replace(ipv6CheckConfig, "2001:db8:40::/48 OpkgTun0", "2001:db8:40::/48 OpkgTun0 extra", 1)} {
		if _, e := inspectIPv6Config(raw, c.NativeTunnel); e == nil {
			t.Fatalf("unsafe config accepted")
		}
	}
}
func TestIPv6CheckRouteEvidence(t *testing.T) {
	c := defaults()
	x, e := inspectIPv6Routes(ipv6CheckRoutes+"\x1b[K", c.NativeTunnel)
	if e != nil || x.total != 3 || x.defaultRoutes != 1 || x.ownRoutes != 1 || x.otherRoutes != 2 || x.rejectRoutes != 1 {
		t.Fatalf("evidence=%+v err=%v", x, e)
	}
	for _, raw := range []string{"", "error: unsupported", "route6:\n destination: ::/0\n", strings.Replace(ipv6CheckRoutes, "destination: ::/0", "destination: 1.2.3.4/32", 1), strings.Replace(ipv6CheckRoutes, "interface: ISP", "interface: ISP\n interface: duplicated", 1), strings.Replace(ipv6CheckRoutes, "rejecting: no", "rejecting: unknown", 1), strings.Replace(ipv6CheckRoutes, "metric: 1024", "metric: unknown", 1), strings.Replace(ipv6CheckRoutes, " static: yes\n", "", 1)} {
		if _, e := inspectIPv6Routes(raw, c.NativeTunnel); e == nil {
			t.Fatalf("unsafe route output accepted")
		}
	}
}
func TestIPv6CheckReadOnlyRedactsAndHolds(t *testing.T) {
	c := defaults()
	c.LAN = "fixture-lan"
	c.Tunnel = "fixture-tun"
	local := func(name string) (localInterface, error) {
		if name != c.LAN && name != c.Tunnel {
			return localInterface{}, errors.New("unexpected read")
		}
		a := netip.MustParsePrefix("fd00:ab12::1/64")
		if name == c.LAN {
			a = netip.MustParsePrefix("2001:db8:abcd::1/64")
		}
		return localInterface{name: name, flags: net.FlagUp, addresses: []netip.Prefix{a, netip.MustParsePrefix("fe80::1245/64")}}, nil
	}
	for _, variant := range []string{"complete", "native-fail", "runtime-empty"} {
		var stdout bytes.Buffer
		var calls []string
		call := func(_ context.Context, cmd string) (string, error) {
			calls = append(calls, cmd)
			switch cmd {
			case "show running-config":
				if variant == "native-fail" {
					return "", errors.New("private fd00:aaaa::1")
				}
				return ipv6CheckConfig, nil
			case "show ipv6 route":
				if variant == "runtime-empty" {
					return "", nil
				}
				return ipv6CheckRoutes, nil
			}
			t.Fatalf("unexpected native command: %s", cmd)
			return "", nil
		}
		e := reportIPv6Check(context.Background(), &stdout, c, call, local)
		s := stdout.String()
		if e == nil || !strings.Contains(e.Error(), "HOLD") || !strings.Contains(s, "IPv6") || len(calls) != 2 {
			t.Fatalf("diagnostic did not hold: %s %v %+v", s, e, calls)
		}
		for _, secret := range []string{"fd00:", "2001:", "fe80:", "OpkgTun0", "fixture-", "Wireguard0"} {
			if strings.Contains(s, secret) || strings.Contains(e.Error(), secret) {
				t.Fatalf("echoed private data")
			}
		}
		if variant == "complete" && (!strings.Contains(s, "native=confirmed") || !strings.Contains(s, "runtime=confirmed") || !strings.Contains(s, "tun_nonlink=1")) {
			t.Fatalf("missing evidence: %s", s)
		}
		if variant == "native-fail" && !strings.Contains(s, "native=unknown") {
			t.Fatalf("missing native uncertainty")
		}
		if variant == "runtime-empty" && !strings.Contains(s, "runtime=unknown") {
			t.Fatalf("missing runtime uncertainty")
		}
	}
}
