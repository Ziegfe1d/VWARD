package ndm

import (
	"fmt"
	"strings"
	"testing"
)

const idx = "eec3073e15e4e77c29b3c17ddc66a41c"
const idx2 = "4e6a4fc5fab8b15b55fa4c2a7e3ddbb2"

func TestNativeRouteMetadataAudit(t *testing.T) {
	row := func(g, extra string) string {
		return `{"group":"` + g + `","interface":"OpkgTun0","auto":true` + extra + `}`
	}
	wrap := func(rows ...string) string { return `{"route":[` + strings.Join(rows, ",") + `]}` }
	meta := `,"index":"` + idx + `","comment":""`
	cases := []struct {
		name, raw, opts string
		good            bool
		count           int
	}{
		{"legacy", wrap(row("G", "")), "auto", true, 1},
		{"index-only", wrap(row("G", `,"index":"`+idx+`"`)), "auto", true, 1},
		{"empty-comment-only", wrap(row("G", `,"comment":""`)), "auto", true, 1},
		{"forum-typed", wrap(row("G", meta)), "auto", true, 1},
		{"strict-reject", wrap(row("G", meta+`,"reject":true`)), "auto reject", true, 1},
		{"distinct-groups", wrap(row("G", meta), row("H", `,"index":"`+idx2+`","comment":""`)), "auto", true, 2},
		{"single-row-object", `{"route":` + row("G", meta) + `}`, "auto", true, 1},
		{"empty-explicit", `{"route":[]}`, "", true, 0},
		{"meta-invalid-number", wrap(row("G", `,"index":7`)), "", false, 0},
		{"meta-invalid-null", wrap(row("G", `,"index":null`)), "", false, 0},
		{"meta-short", wrap(row("G", `,"index":"x"`)), "", false, 0},
		{"meta-nonhex", wrap(row("G", `,"index":"zzzzzzzzzzzzzzzzzzzzzzzzzzzzzzzz"`)), "", false, 0},
		{"meta-empty-index", wrap(row("G", `,"index":""`)), "", false, 0},
		{"meta-comment-nonempty", wrap(row("G", `,"comment":"user label"`)), "", false, 0},
		{"meta-comment-null", wrap(row("G", `,"comment":null`)), "", false, 0},
		{"meta-comment-object", wrap(row("G", `,"comment":{"reject":true}`)), "", false, 0},
		{"meta-comment-newline", wrap(row("G", `,"comment":"x\ny"`)), "", false, 0},
		{"meta-index-duplicate", wrap(row("G", meta), row("H", meta)), "", false, 0},
		{"meta-index-case-duplicate", wrap(row("G", meta), row("H", `,"index":"`+strings.ToUpper(idx)+`","comment":""`)), "", false, 0},
		{"meta-multi-priority", wrap(row("G", meta), row("G", `,"index":"`+idx2+`","reject":true`)), "", false, 0},
		{"meta-mixed-legacy-multi", wrap(row("G", meta), row("G", "")), "", false, 0},
		{"meta-alias-group-case", wrap(row("G", meta), row("g", "")), "", false, 0},
		{"meta-unknown-policy", wrap(row("G", meta+`,"policy":"Policy0"`)), "", false, 0},
		{"meta-ambiguous-alias", wrap(row("G", meta+`,"object-group":"G"`)), "", false, 0},
		{"meta-target-gateway", wrap(row("G", meta+`,"gateway":"192.0.2.1"`)), "", false, 0},
		{"string-auto", `{"route":[{"group":"G","interface":"OpkgTun0","auto":"true"}]}`, "", false, 0},
		{"number-reject", wrap(row("G", `,"reject":1`)), "", false, 0},
		{"meta-bad-token", wrap(row("G\\nroute", meta)), "", false, 0},
		{"meta-duplicate-key", wrap(row("G", meta+`,"index":"`+idx2+`"`)), "", false, 0},
		{"missing-target", `{"route":[{"group":"G","index":"` + idx + `"}]}`, "", false, 0},
		{"null-row", wrap(row("G", meta), "null"), "", false, 0},
		{"route-null", `{"route":null}`, "", false, 0},
		{"error-envelope", `{"status":"error","route":[]}`, "", false, 0},
		{"duplicate-route-key", `{"route":[],"route":[]}`, "", false, 0},
		{"doh-null", `{"route":[],"https":{"upstream":null}}`, "", false, 0},
		{"truncated", `{"route":[` + row("G", meta), "", false, 0},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			m := newModel()
			m.Read["routes"] = true
			m.Read["doh"] = true
			err := DNSProxyFromRCI([]byte(c.raw), m)
			opt := ""
			if len(m.Routes) > 0 {
				opt = m.Routes[0].Options
			}
			ok := err == nil && m.Read["routes"] && m.Read["doh"]
			t.Logf("ok=%v routes=%d routeRead=%v dohRead=%v opts=%q error=%v", ok, len(m.Routes), m.Read["routes"], m.Read["doh"], opt, err)
			if c.good {
				if !ok || len(m.Routes) != c.count || opt != c.opts {
					t.Fatal("expected safe known metadata read", fmt.Sprint(err))
				}
			} else if err == nil || m.Read["routes"] || m.Read["doh"] {
				t.Fatal("unsafe acceptance", fmt.Sprint(err))
			}
		})
	}
}
