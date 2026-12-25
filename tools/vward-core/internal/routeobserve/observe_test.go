package routeobserve

import (
	"net/netip"
	"testing"
)

func TestLookupObservation(t *testing.T) {
	dst := netip.MustParseAddr("198.51.100.5")
	src := netip.MustParseAddr("192.168.1.9")
	for _, tc := range []struct {
		raw string
		ok  bool
	}{
		{"198.51.100.5 from 192.168.1.9 via 192.168.1.1 dev opkgtun0\n", true},
		{"198.51.100.5 from 192.168.1.9 dev opkgtun0\n    cache\n", true},
		{"198.51.100.5 from 192.168.1.9 dev eth1\n", false},
		{"198.51.100.5 from 192.168.1.8 dev opkgtun0\n", false},
		{"198.51.100.5 from 192.168.1.9 dev opkgtun0 dev eth1\n", false},
		{"unreachable 198.51.100.5 from 192.168.1.9 dev opkgtun0\n", false},
		{"198.51.100.5 from 192.168.1.9 dev opkgtun0", false},
		{"198.51.100.5 from 192.168.1.9 dev opkgtun0\nerror unknown\n", false},
	} {
		if got := assess(tc.raw, dst, src, "opkgtun0"); got != tc.ok {
			t.Errorf("%q got %v want %v", tc.raw, got, tc.ok)
		}
	}
}
