package main

import (
	"net/netip"
	"testing"
)

func TestStockLANEndpointValidation(t *testing.T) {
	for _, tc := range []struct{ addr, iface string }{
		{"0.0.0.0", "lo"}, {"::1", "lo"}, {"::ffff:192.168.9.1", "lo"},
		{"8.8.8.8", "lo"}, {"192.168.9.1", "lo"}, {"192.168.9.1", "missing-vward"},
		{"127.0.0.2", "lo"}, {"127.0.0.1", "lo"},
	} {
		if p, err := newFrontProxyAt(netip.MustParseAddr(tc.addr), tc.iface, 0, &frontLive{}, &globalFilterController{}, ""); err == nil || p != nil {
			t.Fatalf("unverified endpoint admitted: %+v", tc)
		}
	}
}
