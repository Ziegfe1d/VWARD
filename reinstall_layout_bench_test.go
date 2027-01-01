package main

import "testing"

func BenchmarkLayoutInspection(b *testing.B) {
	f := makeLayoutFixture(b, "legacy")
	fp := func() (string, error) { return fixtureNativeFingerprint, nil }
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, err := inspectReinstallLayout(f.paths, f.proof, fp)
		if err != nil || p.Mode != "migrate" {
			b.Fatal("synthetic read-only inspection failed")
		}
	}
}
