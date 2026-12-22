package filtermeter

import (
	"net/netip"
	"testing"
	"time"
)

func TestSourceIdentity(t *testing.T) {
	at := time.Unix(1000, 0)
	a := netip.MustParseAddr("192.0.2.1")
	b := netip.MustParseAddr("2001:db8::1")
	c := netip.MustParseAddr("192.0.2.2")
	rows := []Lease{{1, a, at.Add(time.Minute)}, {1, b, at.Add(time.Minute)}, {2, c, at.Add(time.Minute)}}
	snap, e := NewInventory(rows, at.Add(time.Minute))
	if e != nil {
		t.Fatal(e)
	}
	for _, p := range []netip.Addr{a, b} {
		if snap.lookup(p, at, true) != 1 || snap.lookup(p, at, false) != 0 || snap.lookup(p, at.Add(time.Minute), true) != 0 {
			t.Fatal(p)
		}
	}
	if snap.lookup(c, at, true) != 2 || snap.lookup(netip.MustParseAddr("::1"), at, true) != 0 {
		t.Fatal("identity scope")
	}
	conflict := append(rows, Lease{3, a, at.Add(time.Minute)})
	s, e := NewInventory(conflict, at.Add(time.Minute))
	if e != nil || s.lookup(a, at, true) != 0 || s.lookup(b, at, true) != 1 {
		t.Fatal("ambiguous device")
	}
	s, e = NewInventory([]Lease{{3, a, at.Add(time.Minute)}}, at.Add(time.Minute))
	if e != nil || s.lookup(a, at, true) != 3 || s.lookup(b, at, true) != 0 {
		t.Fatal("stale DHCP ownership")
	}
	rows2 := make([]Lease, 2049)
	if _, e = NewInventory(rows2, at.Add(time.Minute)); e == nil {
		t.Fatal("unbounded inventory")
	}
}
