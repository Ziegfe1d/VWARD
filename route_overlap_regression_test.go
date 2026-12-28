package main

import "testing"

func TestAuditProtectedChildOverlap(t *testing.T) {
	config := "!\nobject-group fqdn Auto_Domains\n!\nobject-group fqdn Protected\n include api.example.com\n!\nobject-group fqdn Unrouted\n include api.unrouted.net\n!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n route object-group Protected ISP auto\n!\n"
	r := parseRoutes(config)
	for _, d := range []string{"example.com", "api.example.com", "www.api.example.com"} {
		if eligible(r, d, "Auto_Domains", "OpkgTun0") {
			t.Errorf("overlaps explicitly routed domain: %s", d)
		}
	}
	for _, d := range []string{"unrelated.com", "notexample.com", "unrouted.net"} {
		if !eligible(r, d, "Auto_Domains", "OpkgTun0") {
			t.Errorf("disjoint/unrouted domain unexpectedly denied: %s", d)
		}
	}
}
