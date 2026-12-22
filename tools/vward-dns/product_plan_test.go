package main

import (
	"encoding/json"
	"strings"
	"testing"
)

func TestProductProfilePlan(t *testing.T) {
	for _, row := range []struct{ in, base, addon, note string }{
		{`{"ram_mib":256,"vendor":"Realme","evidence":"owner","coverage":"partial"}`, "hagezi-light", "native.oppo-realme", "preview"},
		{`{"ram_mib":256,"vendor":"HONOR","evidence":"inventory","coverage":"partial","manual_base":"peter-lowe"}`, "peter-lowe", "", "manual"},
		{`{"ram_mib":512,"vendor":"realme","evidence":"oui","coverage":"partial"}`, "hagezi-normal", "", "preview"},
		{`{"ram_mib":128,"vendor":"realme","evidence":"inventory","coverage":"full"}`, "peter-lowe", "", "preview"},
		{`{"ram_mib":1024,"vendor":"realme","evidence":"inventory","coverage":"unknown"}`, "hagezi-pro", "", "preview"},
		{`{"ram_mib":256,"vendor":"realme","evidence":"inventory","coverage":"partial","declined":true}`, "hagezi-light", "", "preview"},
	} {
		var out strings.Builder
		e := reviewFilterPlan(nil, strings.NewReader(row.in), &out)
		if e != nil {
			t.Fatal(e)
		}
		var d struct{ Base, Addon, Mode, Activation string }
		if json.Unmarshal([]byte(out.String()), &d) != nil || d.Base != row.base || d.Addon != row.addon || d.Mode != row.note || d.Activation != "none" {
			t.Fatalf("%s => %s", row.in, out.String())
		}
	}
	for _, bad := range []string{"{}", `{"ram_mib":-1}`, `{"ram_mib":256,"inject":"x"}`, `{"ram_mib":256} {}`, strings.Repeat(" ", 4097)} {
		if reviewFilterPlan(nil, strings.NewReader(bad), &strings.Builder{}) == nil {
			t.Fatal("invalid input")
		}
	}
}
