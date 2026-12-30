package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestFailoverConfigCompatibility(t *testing.T) {
	p := filepath.Join(t.TempDir(), "config.json")
	t.Setenv("VWARD_CONFIG", p)
	for _, tc := range []struct {
		name, extra string
		wantErr     bool
	}{
		{"legacy", "", false},
		{"disabled", `,"auto_server":false`, false},
		{"cross-country", `,"auto_server":true,"auto_country":true,"max_health_latency_ms":800`, false},
		{"invalid-cross", `,"auto_server":false,"auto_country":true`, true},
		{"invalid-low", `,"max_health_latency_ms":1`, true},
		{"invalid-high", `,"max_health_latency_ms":5001`, true},
		{"negative", `,"max_health_latency_ms":-10`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := `{"subscription":"https://example.invalid/sub","wan":"eth3","lan":"br0","router_dns":"192.168.9.1"` + tc.extra + "}"
			if e := os.WriteFile(p, []byte(b), 0600); e != nil {
				t.Fatal(e)
			}
			c, e := loadConfig()
			if (e != nil) != tc.wantErr {
				t.Fatalf("invalid policy validation %v", e)
			}
			if e != nil {
				return
			}
			if tc.name == "legacy" && !c.AutoServer {
				t.Fatal("old config changed default")
			}
			if tc.name == "disabled" && c.AutoServer {
				t.Fatal("explicit false ignored")
			}
			if tc.name == "cross-country" && (!c.AutoCountry || c.MaxHealthLatencyMS != 800) {
				t.Fatal("explicit policy lost")
			}
		})
	}
}
