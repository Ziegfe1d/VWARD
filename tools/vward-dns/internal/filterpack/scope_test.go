package filterpack

import (
	"bytes"
	"testing"
)

func TestVendorCannotBecomeShared(t *testing.T) {
	b := budget(256)
	r, e := Build([]Feed{fixture("peter-lowe", "base.example"), fixture("native.oppo-realme", "||one.example^\n||base.example^")}, b)
	if e != nil {
		t.Fatal(e)
	}
	p, e := Read(bytes.NewReader(r), len(r), b)
	if e != nil {
		t.Fatal(e)
	}
	if !p.Shared().Blocks("base.example") || p.Shared().Blocks("one.example") || p.Shared().Blocks("x.base.example") {
		t.Fatal("vendor extra changed shared scope")
	}
	if !p.Blocks("one.example") {
		t.Fatal("compiled inventory is incomplete")
	}
}
