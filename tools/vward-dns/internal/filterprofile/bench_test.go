package filterprofile

import (
	"crypto/sha256"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"strings"
	"testing"
)

func BenchmarkTwoGenerations(b *testing.B) {
	var in strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&in, "ad%d.example.test\n", i)
	}
	raw := in.String()
	s := Source{"local", "hosts-exact", fmt.Sprintf("%x", sha256.Sum256([]byte(raw)))}
	l := Limits{dnsfilter.MaxRuleBytes, dnsfilter.MaxRules, dnsfilter.MaxRuleBytes}
	previous, _ := Inspect(s, strings.NewReader(raw), l)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		next, e := Inspect(s, strings.NewReader(raw), l)
		if e != nil || len(previous.names) != len(next.names) {
			b.Fatal(e)
		}
		previous = next
	}
}
