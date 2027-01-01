package nativecapacity

import (
	"fmt"
	"testing"
)

// Exact previous implementation, retained only as a regression and benchmark
// oracle. These tests are synthetic and never access a router.
func legacyGrowthAllowed(rawBytes int) error {
	const nativeGrowthSoftBudget = 448 * 1024
	const nativeGrowthReserve = 4 * 1024
	if rawBytes > nativeGrowthSoftBudget-nativeGrowthReserve {
		return fmt.Errorf("мягкий бюджет VWARD: running-config %d байт, рост приостановлен (ориентир %d байт с запасом %d; не точный лимит прошивки)", rawBytes, nativeGrowthSoftBudget, nativeGrowthReserve)
	}
	return nil
}

func TestGrowthCompatibility(t *testing.T) {
	if SoftBudget != 448*1024 || Reserve != 4*1024 {
		t.Fatalf("capacity constants changed: %d / %d", SoftBudget, Reserve)
	}
	maxInt := int(^uint(0) >> 1)
	for _, rawBytes := range []int{-maxInt - 1, -1, 0, 1, 444*1024 - 1, 444 * 1024, 444*1024 + 1, 448 * 1024, 512 * 1024, maxInt} {
		got, want := GrowthAllowed(rawBytes), legacyGrowthAllowed(rawBytes)
		if (got == nil) != (want == nil) {
			t.Fatalf("bytes=%d got=%v want=%v", rawBytes, got, want)
		}
		if got != nil && got.Error() != want.Error() {
			t.Fatalf("bytes=%d exact error differs: %q != %q", rawBytes, got, want)
		}
	}
}

// Use a package sink and a runtime-supplied value so both paths do the same
// work. Benchmarks compare host time/allocations, not a physical router.
var benchmarkError error

func BenchmarkLegacyCapacity(b *testing.B) {
	for _, tc := range []struct {
		name string
		n    int
	}{{"allow", 444 * 1024}, {"hold", 444*1024 + 1}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchmarkError = legacyGrowthAllowed(tc.n)
			}
		})
	}
}

func BenchmarkMovedCapacity(b *testing.B) {
	for _, tc := range []struct {
		name string
		n    int
	}{{"allow", 444 * 1024}, {"hold", 444*1024 + 1}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				benchmarkError = GrowthAllowed(tc.n)
			}
		})
	}
}
