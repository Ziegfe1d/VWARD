package filterpack

import "strings"

// UncoveredVendor measures rules from two sources present in this exact
// verified generation. Missing source is unknown, never zero. Count only vendor
// names not fully covered by the base at that same exact/suffix semantics.
func (p *Packed) UncoveredVendor(base, vendor string) (int, bool) {
	if p == nil || strings.HasPrefix(base, "native.") || !strings.HasPrefix(vendor, "native.") {
		return 0, false
	}
	var bm, vm uint16
	for i, s := range p.specs {
		if s.ID == base {
			bm = 1 << i
		}
		if s.ID == vendor {
			vm = 1 << i
		}
	}
	if bm == 0 || vm == 0 {
		return 0, false
	}
	// Using matching() for a vendor suffix would permit a same-name exact
	// base rule to overstate coverage. HaGeZi natives are suffix rules; Peter
	// Lowe has only exact rules, so it cannot cover any of those suffixes.
	bo, _ := Provenance(base)
	if bo.Format != "suffix" {
		n := 0
		for i := range p.offsets {
			_, m := p.entry(i)
			if (m.exact|m.suffix)&vm != 0 {
				n++
			}
		}
		return n, true
	}
	n := 0
	for i := range p.offsets {
		k, m := p.entry(i)
		if (m.exact|m.suffix)&vm != 0 && p.matching(string(k))&bm == 0 {
			n++
		}
	}
	return n, true
}
