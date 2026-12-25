package filterpack

import (
	"bytes"
	"testing"
)

func TestVendorCoverageBoundaries(t *testing.T) {
	b := budget(256)
	for _, tc := range []struct {
		base, body string
		expect     int
	}{
		{"hagezi-light", "||ads.example^\n", 1},
		{"hagezi-light", "||example.net^\n||ads.example^\n", 0},
		{"peter-lowe", "ads.example\nother.example.net\n", 2},
	} {
		r, e := Build([]Feed{fixture(tc.base, tc.body), fixture("native.oppo-realme", "||ads.example^\n||other.example.net^")}, b)
		if e != nil {
			t.Fatal(e)
		}
		p, e := Read(bytes.NewReader(r), len(r), b)
		if e != nil {
			t.Fatal(e)
		}
		if n, ok := p.UncoveredVendor(tc.base, "native.oppo-realme"); !ok || n != tc.expect {
			t.Fatalf("%v %v", n, ok)
		}
		if _, ok := p.UncoveredVendor(tc.base, "native.apple"); ok {
			t.Fatal("missing vendor classified as covered")
		}
	}
}
