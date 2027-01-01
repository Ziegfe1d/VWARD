package adspolicy

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

// The digests below were captured from the unchanged public 1.0.27 source,
// including rule order, literal newlines and final newlines.
func TestPinnedRuleBytes(t *testing.T) {
	if BaseSHA256 != "58fb72665de1d168c376f692c3c7a4d3adca6c062849e74bf96da6a7b3fab754" {
		t.Fatal("base list digest changed")
	}
	cases := []struct {
		name, raw, digest string
		bytes, lines      int
	}{
		{"HonorRules", HonorRules, "b467886dd39d23c7ef117d46158665c7b4312a4419b936f572bc97cbe2701a46", 207, 6},
		{"SamsungRules", SamsungRules, "d777b5afe75680501ad25cdc423b7892ec3a8c555070c6ef498c534f5a192a28", 1275, 34},
		{"LGRules", LGRules, "2dfc8c3661d6c76790eabb320582444da03982aee6d6b23a00f93a9f202a22b3", 567, 16},
		{"TCLRules", TCLRules, "0df1aea3ddb5faf8e6df114744842ea86201ae6331159e88505c8f383e1b4317", 136, 4},
		{"TVTypeRules", TVTypeRules, "180e5b29d60fd39398e2851218400c13fce6d77354c4e9df6f84bad7109ae36d", 215, 6},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			if len(c.raw) != c.bytes || strings.Count(c.raw, "\n") != c.lines {
				t.Fatal("rule length/line count changed")
			}
			if got := fmt.Sprintf("%x", sha256.Sum256([]byte(c.raw))); got != c.digest {
				t.Fatalf("rule digest changed: %s", got)
			}
		})
	}
}
