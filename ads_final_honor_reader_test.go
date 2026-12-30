package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"vward/internal/dnsfilter"
)

func TestADSLegacyHonorStreamParity(t *testing.T) {
	h := t.TempDir()
	f := filepath.Join(h, "honor.rules")
	pr, _ := adsProfileByKind("honor")
	for _, tc := range []struct {
		name, body string
		bad        bool
	}{
		{"empty", "", false}, {"rules", "allow exact custom.hihonor.com\nblock exact telemetry.hihonor.com", false},
		{"conflict", "allow exact apm.yun.hihonor.com", true}, {"scanner-limit", strings.Repeat("a", 1025), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if e := os.WriteFile(f, []byte(tc.body), 0600); e != nil {
				t.Fatal(e)
			}
			old, oe := dnsfilter.Parse(strings.NewReader(adsHonorRules + "\n" + tc.body))
			p, e := adsExtraAt(pr, nil, h)
			if (e != nil) != tc.bad || (oe != nil) != tc.bad {
				t.Fatalf("old/new error=%v/%v want=%v", oe, e, tc.bad)
			}
			if tc.bad {
				return
			}
			for _, name := range []string{"apm.yun.hihonor.com", "telemetry.hihonor.com", "custom.hihonor.com", "other.hihonor.com"} {
				if old.BlocksQuery(name) != p.BlocksQuery(name) || old.AllowsQuery(name) != p.AllowsQuery(name) {
					t.Fatalf("policy disagreement %s", name)
				}
			}
		})
	}
	if e := os.Remove(f); e != nil {
		t.Fatal(e)
	}
	p, e := adsExtraAt(pr, nil, h)
	if e != nil || !p.BlocksQuery("apm.yun.hihonor.com") {
		t.Fatal("missing optional file", e)
	}
	// Sparse malformed local file: old behavior rejected only after reading
	// all bytes; streaming must reject the first oversized token immediately.
	fp, e := os.Create(f)
	if e != nil {
		t.Fatal(e)
	}
	if e = fp.Truncate(32 * 1024 * 1024); e != nil {
		t.Fatal(e)
	}
	fp.Close()
	if _, e = adsExtraAt(pr, nil, h); e == nil {
		t.Fatal("oversized malformed legacy rules accepted")
	}
	mob, _ := adsProfileByKind("mobile")
	if p, e = adsExtraAt(mob, nil, h); e != nil || !p.BlocksQuery("apm.yun.hihonor.com") {
		t.Fatal("MOBILE inherited legacy custom", e)
	}
}
func BenchmarkADSLegacyHonorMalformedFile(b *testing.B) {
	h := b.TempDir()
	f := filepath.Join(h, "honor.rules")
	fp, e := os.Create(f)
	if e != nil {
		b.Fatal(e)
	}
	if e = fp.Truncate(8 * 1024 * 1024); e != nil {
		b.Fatal(e)
	}
	fp.Close()
	pr, _ := adsProfileByKind("honor")
	b.Run("old-readall", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			data, e := os.ReadFile(f)
			if e != nil {
				b.Fatal(e)
			}
			if _, e = dnsfilter.Parse(strings.NewReader(adsHonorRules + "\n" + string(data))); e == nil {
				b.Fatal("malformed accepted")
			}
		}
	})
	b.Run("stream", func(b *testing.B) {
		b.ReportAllocs()
		for i := 0; i < b.N; i++ {
			if _, e := adsExtraAt(pr, nil, h); e == nil {
				b.Fatal("malformed accepted")
			}
		}
	})
}
