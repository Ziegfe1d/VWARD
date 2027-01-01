package main

import (
	"fmt"
	"os"
	"path/filepath"
	"testing"
)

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

func BenchmarkLayoutInspectionManyFiles(b *testing.B) {
	f := makeLayoutFixture(b, "legacy")
	for i := len(f.proof.Files); i < 64; i++ {
		rel := fmt.Sprintf("fixture-%02d", i)
		path := filepath.Join(f.paths.Legacy.Home, rel)
		if err := os.WriteFile(path, nil, 0600); err != nil {
			b.Fatal(err)
		}
		digest, err := fileDigest(path)
		if err != nil {
			b.Fatal(err)
		}
		f.proof.Files[filepath.Join("home", rel)] = layoutFileEvidence{SHA: digest, Mode: 0600}
	}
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
