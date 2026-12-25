package filterprofile

import "testing"

func TestAnchoredFormat(t *testing.T) {
	l := Limits{InputBytes: 1000, Rules: 5, RuleBytes: 200}
	c, e := read("vendor", "adblock-domain-anchor", "[Adblock Plus]\n! metadata\n||ads.example^\n", l)
	if e != nil || c.Rules() != "block suffix ads.example\n" {
		t.Fatal(c, e)
	}
	for _, bad := range []string{"!#if false\n||ads.example^\n!#endif", "@@||ads.example^", "||ads.example^$important", "ads.example", "||ads.example^/x", "*.ads.example", "#?#foo", "||ads.example^\n@@||safe.ads.example^"} {
		if _, e := read("vendor", "adblock-domain-anchor", bad, l); e == nil {
			t.Fatal(bad)
		}
	}
}
