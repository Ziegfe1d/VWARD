package filterprofile

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func read(id, format, s string, lim Limits) (*Candidate, error) {
	return Inspect(Source{ID: id, Format: format, Digest: fmt.Sprintf("%x", sha256.Sum256([]byte(s)))}, strings.NewReader(s), lim)
}
func TestFeed(t *testing.T) {
	l := Limits{InputBytes: 1000, Rules: 3, RuleBytes: 200}
	a, e := read("fixture", "hosts-exact", "# comment\nADS.EXAMPLE.\nads.example\nx.ads.example\n", l)
	if e != nil || a.Unique() != 2 || a.Rules() != "block exact ads.example\nblock exact x.ads.example\n" {
		t.Fatal(a, e)
	}
	for _, s := range []string{"", "! Title: Adblock\n||ads.example^", "*.ads.example", "ads.example/path", "0.0.0.0 ads.example", "ads.example\n@@||x.example^", "a.b\nc.d\ne.f\ng.h", "a.b\n" + strings.Repeat("#a\n", 400)} {
		if _, e := read("fixture", "hosts-exact", s, l); e == nil {
			t.Errorf("accepted invalid/overbudget: %.30s", s)
		}
	}
	if _, e := Inspect(Source{"fixture", "hosts-exact", strings.Repeat("0", 64)}, strings.NewReader("a.b"), l); e == nil {
		t.Fatal("corrupt source")
	}
	if _, e := read("fixture", "unknown", "a.b", l); e == nil {
		t.Fatal("unknown format")
	}
	if _, e := read("fixture", "domains-suffix", "a.b", Limits{100, 5, 5}); e == nil {
		t.Fatal("serialized size")
	}
	b, e := read("fixture", "domains-suffix", "a.b\na.b\n", l)
	if e != nil || b.Rules() != "block suffix a.b\n" {
		t.Fatal(b, e)
	}
}
func TestRecommendations(t *testing.T) {
	for _, r := range []struct {
		id                         string
		trusted, disabled, covered bool
		want                       string
	}{{"Realme", true, false, false, "native.oppo-realme"}, {"OPPO", true, false, false, "native.oppo-realme"}, {"HONOR", true, false, false, ""}, {"realme", false, false, false, ""}, {"realme", true, true, false, ""}, {"realme", true, false, true, ""}, {"brand-unknown", true, false, false, ""}} {
		if got := VendorSuggestion(r.id, r.trusted, r.disabled, r.covered); got != r.want {
			t.Fatal(r, got)
		}
	}
	for _, r := range []struct {
		ram  int
		want string
	}{{0, ""}, {128, "peter-lowe"}, {256, "hagezi-light"}, {512, "hagezi-normal"}, {1024, "hagezi-pro"}} {
		if got := BaseCandidate(r.ram); got != r.want {
			t.Fatal(r, got)
		}
	}
}
func TestCoverage(t *testing.T) {
	l := Limits{1000, 10, 500}
	base, _ := read("base", "domains-suffix", "ads.example", l)
	exact, _ := read("base", "hosts-exact", "ads.example", l)
	overlay, _ := read("vendor", "domains-suffix", "x.ads.example\nother.example", l)
	if Uncovered(overlay, base) != 1 || Uncovered(overlay, exact) != 2 || Uncovered(exact, base) != 0 || Uncovered(base, exact) != 1 {
		t.Fatal("lost scope/overlap")
	}
}
