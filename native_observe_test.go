package main

import (
	"net/netip"
	"strings"
	"testing"

	"vward/internal/nativeobserve"
)

func TestNativeObserveLegacyWrapperParity(t *testing.T) {
	c := defaults()
	for _, raw := range []string{
		nativeOwnTunnel,
		strings.Replace(nativeOwnTunnel, "description VWARD", "description Legacy existing", 1),
		nativeOwnTunnel + strings.Replace(nativeUserTunnel, "10.77.0.1/24", "198.18.0.2/32", 1),
		nativeOwnTunnel + "\x1b[K",
		strings.TrimSuffix(nativeOwnTunnel, "!\n"),
	} {
		local := []localInterface{{name: c.Tunnel, addresses: []netip.Prefix{netip.MustParsePrefix("198.18.0.1/30")}}}
		got := inspectNativeTunnel(raw, c, local)
		want := nativeobserve.InspectNativeTunnel(nativeobserve.TunnelInput{
			Raw: raw, NativeName: c.NativeTunnel, LocalName: c.Tunnel,
			Local: []nativeobserve.LocalInterface{{Name: c.Tunnel, Prefixes: local[0].addresses}},
		})
		if got.checked != want.Checked || got.conflict != want.Conflict || got.warning != want.Warning {
			t.Fatal("legacy wrapper changed shared parser result")
		}
	}
}
