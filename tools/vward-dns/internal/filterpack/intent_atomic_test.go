package filterpack

import (
	"os"
	"testing"
)

func TestUseApprovedKeepsSelectionLockedThroughPublication(t *testing.T) {
	d := t.TempDir()
	if e := os.Chmod(d, 0700); e != nil {
		t.Fatal(e)
	}
	b := budget(256)
	raw, e := Build([]Feed{fixture("peter-lowe", "ads.example\n")}, b)
	if e != nil {
		t.Fatal(e)
	}
	h, e := Publish(d, "none", raw, b)
	if e != nil {
		t.Fatal(e)
	}
	v, e := SetIntent(d, "none", "on", h, b)
	if e != nil {
		t.Fatal(e)
	}
	invoked := false
	e = UseApproved(d, v.Revision, h, b, func(p *Packed) error {
		invoked = true
		if p == nil || !p.Shared().Blocks("ads.example") {
			t.Fatal("unverified rules")
		}
		if _, e := SetIntent(d, v.Revision, "off", "none", Budget{}); e == nil {
			t.Fatal("consent changed while policy was being published")
		}
		return nil
	})
	if e != nil || !invoked {
		t.Fatal(e, invoked)
	}
	if _, e = SetIntent(d, v.Revision, "off", "none", Budget{}); e != nil {
		t.Fatal(e)
	}
	if e = UseApproved(d, v.Revision, h, b, func(*Packed) error { t.Fatal("published revoked policy"); return nil }); e == nil {
		t.Fatal("stale policy was admitted")
	}
}
