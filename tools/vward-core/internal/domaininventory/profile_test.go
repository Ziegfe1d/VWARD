package domaininventory

import (
	"strings"
	"testing"
)

func TestExistingFrontProfile(t *testing.T) {
	base := "! $$$ Model: Fixture\n! $$$ Version: 5.1\n! $$$ Agent: default\nsystem\n hostname fixture\n!\ninterface Bridge0\n security-level private\n!\ndns-proxy\n filter engine public\n filter profile MyFilter\n filter profile MyFilter dns53 upstream 127.0.0.1:65155\n filter assign interface profile Bridge0 MyFilter\n!\n"
	for _, tc := range []struct{ name, raw, state string }{
		{"owner-assigned", base, "assigned"},
		{"other-port", strings.Replace(base, "65155", "65154", 1), "hold"},
		{"routed-others", strings.Replace(base, " filter engine", " route object-group SomeList OpkgTun0 auto\n filter engine", 1), "assigned"},
		{"per-host-override", strings.Replace(base, " filter engine", " filter assign host profile 00:11:22:33:44:55 Other\n filter engine", 1), "exceptions"},
		{"scoped-legacy", base + "ip name-server 192.168.1.1:65153 youtube.com\n!\n", "exceptions"},
		{"second-upstream", strings.Replace(base, " filter assign", " filter profile MyFilter dns53 upstream 1.1.1.1\n filter assign", 1), "hold"},
		{"insecure-net", strings.Replace(base, "security-level private", "security-level public", 1), "hold"},
		{"truncated", strings.TrimSuffix(base, "!\n"), "hold"},
		{"wrong-section", strings.Replace(base, "dns-proxy\n", "\n", 1), "hold"},
		{"wrong-profile", strings.Replace(base, "Bridge0 MyFilter", "Bridge0 Other", 1), "hold"},
		{"no-owner-binding", strings.Replace(base, " filter assign interface profile Bridge0 MyFilter\n", "", 1), "hold"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			v := existingFrontProfile(tc.raw, "Bridge0", "MyFilter")
			if v.State != tc.state || v.ClientPathVerified || v.WriteAuthorized {
				t.Fatalf("%+v", v)
			}
		})
	}
}
