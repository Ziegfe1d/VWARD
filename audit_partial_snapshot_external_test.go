package main

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

func TestAuditOpenDNSSectionTruncation(t *testing.T) {
	// Last native stanza is visibly truncated (no terminator), while earlier
	// stanza delimiters make framed=true. Protected group route appears later.
	partial := "!\nobject-group fqdn Auto_Domains\n!\nobject-group fqdn Provider\n include example.com\n!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n"
	full := partial + " route object-group Provider ISP auto\n!\n"
	d := "www.example.com"
	if eligible(parseRoutes(full), d, "Auto_Domains", "OpkgTun0") {
		t.Fatal("positive control should protect provider route")
	}
	r := parseRoutes(partial)
	fmt.Printf("partial_parse_error=%v protected_target=%q eligible=%t\n", r.Err, r.Target["Provider"], eligible(r, d, "Auto_Domains", "OpkgTun0"))
	ndmc, log := auditNDMC(t, partial)
	ok, e := appendDomain(context.Background(), ndmc, "Auto_Domains", "OpkgTun0", d)
	calls := auditWrites(log)
	fmt.Printf("append ok=%t error=%v calls=%q\n", ok, e, calls)
	if strings.Contains(calls, "include "+d) {
		t.Fatal("RED: visibly truncated DNS stanza permits conflicting Auto_Domains insertion attempt")
	}
}
