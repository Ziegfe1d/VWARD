package main

import (
	"strings"
	"testing"
	"vward/internal/dnsfilter"
)

// Runs the same parser on all five immutable built-in profile strings.
// The isolated CI repeats this benchmark against the exact earlier source.
var benchStaticPolicy *dnsfilter.Policy

func BenchmarkADSStaticRulesCompile(b *testing.B) {
	rules := []string{adsHonorRules, adsSamsungRules, adsLGRules, adsTCLRules, adsTVTypeRules}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		for _, raw := range rules {
			p, err := dnsfilter.Parse(strings.NewReader(raw))
			if err != nil {
				b.Fatal(err)
			}
			benchStaticPolicy = p
		}
	}
}
