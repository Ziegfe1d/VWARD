package main

import (
	"net"
	"net/netip"
	"strings"
	"testing"
)

const nativeOwnTunnel = `!
interface OpkgTun0
    description VWARD
    ip address 198.18.0.1 255.255.255.252
    security-level public
    ip tcp adjust-mss pmtu
    up
!
object-group fqdn Auto_Domains
 include example.invalid
!
dns-proxy
 route object-group Auto_Domains OpkgTun0 auto
!
`
const nativeUserTunnel = `interface Wireguard0
    description Synthetic
    ip address 10.77.0.1/24
    rename UserVPN
    up
!
`

func TestRuntimeTunnelCoexist(t *testing.T) {
	cfg := defaults()
	cases := []struct {
		name, raw               string
		local                   []localInterface
		conflict, checked, warn bool
	}{
		{name: "canonical", raw: nativeOwnTunnel, checked: true},
		{name: "legacy-description", raw: strings.Replace(nativeOwnTunnel, "description VWARD", "description Legacy existing", 1), checked: true, warn: true},
		{name: "legacy-custom-address", raw: strings.Replace(nativeOwnTunnel, "198.18.0.1 255.255.255.252", "10.87.0.1/30", 1), checked: true, warn: true},
		{name: "custom-address-overlap", raw: strings.Replace(nativeOwnTunnel, "198.18.0.1 255.255.255.252", "10.77.0.5/30", 1) + nativeUserTunnel, conflict: true},
		{name: "nonoverlap", raw: nativeOwnTunnel + nativeUserTunnel, checked: true},
		{name: "new-subnet", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "10.77.0.1/24", "198.18.0.2/32", 1), conflict: true},
		{name: "new-covering-subnet", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "10.77.0.1/24", "198.18.9.1/16", 1), conflict: true},
		{name: "adjacent", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "10.77.0.1/24", "198.18.0.5/30", 1), checked: true},
		{name: "alias", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "rename UserVPN", "rename opkgtun0", 1), conflict: true},
		{name: "duplicate-own", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "interface Wireguard0", "interface opkgtun0", 1), conflict: true},
		{name: "legacy-case", raw: strings.Replace(nativeOwnTunnel, "interface OpkgTun0", "interface opkgtun0", 1), checked: true, warn: true},
		{name: "own-static", raw: nativeOwnTunnel + "ip route 198.18.0.0/30 OpkgTun0 auto reject\n!\n", checked: true},
		{name: "own-gateway-static", raw: nativeOwnTunnel + "ip route 198.18.0.0/30 198.18.0.2 OpkgTun0\n!\n", checked: true},
		{name: "own-alias-static", raw: strings.Replace(nativeOwnTunnel, "    description VWARD", "    rename VWARD_ALIAS\n    description VWARD", 1) + "ip route 198.18.0.0/30 VWARD_ALIAS\n!\n", checked: true},
		{name: "own-policy", raw: nativeOwnTunnel + "ip policy Synthetic\n    route 198.18.0.0 255.255.255.252 OpkgTun0\n!\n", checked: true},
		{name: "foreign-static", raw: nativeOwnTunnel + nativeUserTunnel + "ip route 198.18.0.0/30 Wireguard0\n!\n", conflict: true},
		{name: "foreign-static-alias", raw: nativeOwnTunnel + nativeUserTunnel + "ip route 198.18.0.7 /29 UserVPN\n!\n", conflict: true},
		{name: "foreign-policy", raw: nativeOwnTunnel + nativeUserTunnel + "ip policy Synthetic\n    route 198.18.0.0 255.255.255.252 Wireguard0\n!\n", conflict: true},
		{name: "foreign-policy-inline", raw: nativeOwnTunnel + nativeUserTunnel + "ip policy Synthetic route 198.18.0.0/30 Wireguard0\n!\n", conflict: true},
		{name: "foreign-gateway-unknown", raw: nativeOwnTunnel + "ip route 198.18.0.0/30 192.0.2.1\n!\n", warn: true},
		{name: "gateway-metric-not-interface", raw: nativeOwnTunnel + "interface GigabitEthernet1/0\n    rename 0\n!\nip route 198.18.0.0/30 192.0.2.1 0\n!\n", warn: true},
		{name: "unknown-route-target", raw: nativeOwnTunnel + "ip route 198.18.0.0/30 Unknown\n!\n", warn: true},
		{name: "default-route-user", raw: nativeOwnTunnel + nativeUserTunnel + "ip route default Wireguard0\n!\n", checked: true},
		{name: "default-cidr-route-user", raw: nativeOwnTunnel + nativeUserTunnel + "ip route 0.0.0.0/0 Wireguard0\n!\n", checked: true},
		{name: "foreign-peer-default", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "    up", "    wireguard peer synthetic\n        allow-ips 0.0.0.0/0\n        allow-ips ::/0\n    !\n    up", 1), checked: true},
		{name: "foreign-peer-range", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "    up", "    wireguard peer synthetic\n        allow-ips 198.18.0.0 255.254.0.0\n    !\n    up", 1), conflict: true},
		{name: "sstp-pool", raw: nativeOwnTunnel + "sstp-server\n    pool-range 198.17.255.254 10\n!\n", conflict: true},
		{name: "pptp-default-possible", raw: nativeOwnTunnel + "vpn-server\n    pool-range 198.17.255.254\n!\n", warn: true},
		{name: "pptp-explicit-overlap", raw: nativeOwnTunnel + "vpn-server\n    pool-range 198.17.255.254 10\n!\n", conflict: true},
		{name: "ike-pool", raw: nativeOwnTunnel + "crypto map Synthetic\n    virtual-ip range 198.18.0.2 8\n!\n", conflict: true},
		{name: "sstp-ordinary", raw: nativeOwnTunnel + "sstp-server\n    pool-range 172.16.3.2 100\n!\n", checked: true},
		{name: "foreign-ipv6", raw: nativeOwnTunnel + strings.Replace(nativeUserTunnel, "    up", "    ipv6 address 2001:db8:5::1/64\n    up", 1) + "ipv6 route 2001:db8::/32 Wireguard0\n!\n", checked: true},
		{name: "foreign-fqdn-policy", raw: nativeOwnTunnel + nativeUserTunnel + "object-group fqdn Corporate\n include corporate.invalid\n include 2001:db8::/32\n!\nip policy Corporate\n dns-proxy\n  route object-group Corporate Wireguard0 auto reject\n!\n", checked: true},
		{name: "connected-own", raw: nativeOwnTunnel, local: []localInterface{{"opkgtun0", net.FlagUp, []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}}}, checked: true},
		{name: "dynamic-foreign-overlap", raw: nativeOwnTunnel + nativeUserTunnel, local: []localInterface{{"wg0", net.FlagUp, []netip.Prefix{netip.MustParsePrefix("198.18.0.3/32")}}}, conflict: true},
		{name: "truncated", raw: strings.TrimSuffix(nativeOwnTunnel, "!\n"), warn: true},
		{name: "empty", raw: "", warn: true},
		{name: "crlf", raw: strings.ReplaceAll(nativeOwnTunnel, "\n", "\r\n"), checked: true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			r := inspectNativeTunnel(tc.raw, cfg, tc.local)
			if (r.conflict != "") != tc.conflict || r.checked != tc.checked || (r.warning != "") != tc.warn {
				t.Fatalf("unexpected result: %+v", r)
			}
		})
	}
}

// KeeneticOS 5.2.2 ndmc appends ESC[K on its own line after the
// last frame marker. It is not part of the configuration.
func TestRuntimeTunnelTerminalTrailer(t *testing.T) {
	cfg := defaults()
	foreign := strings.Replace(nativeUserTunnel, "10.77.0.1/24", "198.18.0.2/32", 1)
	for _, tc := range []struct {
		name, raw         string
		checked, conflict bool
	}{
		{"actual-trailer", nativeOwnTunnel + "\x1b[K", true, false},
		{"trailer-crlf", strings.ReplaceAll(nativeOwnTunnel, "\n", "\r\n") + "\x1b[K\r\n", true, false},
		{"conflict-with-trailer", nativeOwnTunnel + foreign + "\x1b[K", false, true},
		{"missing-marker", strings.TrimSuffix(nativeOwnTunnel, "!\n") + "\x1b[K", false, false},
		{"inline-trailer", strings.TrimSuffix(nativeOwnTunnel, "\n") + "\x1b[K", false, false},
		{"unknown-trailer", nativeOwnTunnel + "\x1b[0m", false, false},
		{"double-trailer", nativeOwnTunnel + "\x1b[K\n\x1b[K", false, false},
		{"embedded-control", strings.Replace(nativeOwnTunnel, "description VWARD", "description VWARD\x1b[K", 1), false, false},
		{"trailing-command", nativeOwnTunnel + "\x1b[K\ninterface Unknown", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r := inspectNativeTunnel(tc.raw, cfg, nil)
			if r.checked != tc.checked || (r.conflict != "") != tc.conflict || (!tc.checked && !tc.conflict && r.warning == "") {
				t.Fatalf("unexpected result: %+v", r)
			}
		})
	}
}
