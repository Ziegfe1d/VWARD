package domaininventory

import (
	"context"
	"fmt"
	"strings"
	"testing"
)

// Config/ACK being equal is NOT native learned address or client path proof.
// This is the exact current core reader, with controlled firmware transcripts.
func TestStockRouteRuntimeMismatchControls(t *testing.T) {
	receipt := collect(context.Background(), "Yt", func(context.Context, view) ([]byte, error) { return []byte(nativeFrontFixture), nil })
	if receipt.State != "observed_equal" || receipt.WriteAuthorized || receipt.CompleteReferences || receipt.Running == nil || receipt.Running.RouteMentions != 1 {
		t.Fatalf("config observation not separated from authority: %+v", receipt)
	}
	const parent = "one.example.org"
	mk := func(group, a, aaaa string, ttl, age, deadline, fail int) string {
		return fmt.Sprintf("group:\n group-name: %s\n enabled: yes\n ipv4-addresses: 1\n ipv6-addresses: 1\n entry:\n  fqdn: %s\n  type: config\n  deadline4: %d\n  deadline6: 300\n  fail-counter4: %d\n  fail-counter6: 0\n  ipv4:\n   address: %s\n   ttl: %d\n   last-updated: %d\n  ipv6:\n   address: %s\n   ttl: 300\n   last-updated: 2\n excluded-ipv4:\n excluded-ipv6:\n", group, parent, deadline, fail, a, ttl, age, aaaa)
	}
	src, e := ParseRuntimeGroup(mk("Source", "198.51.100.27", "2001:db8:40::27", 300, 2, 300, 0), "Source")
	if e != nil {
		t.Fatal(e)
	}
	dstGood := mk("Destination", "198.51.100.27", "2001:db8:40::27", 300, 3, 300, 0)
	controls := []struct {
		name, raw string
		want      bool
	}{
		{"same_fresh_addresses", dstGood, true},
		{"different_A_even_with_same_configuration", mk("Destination", "198.51.100.99", "2001:db8:40::27", 300, 3, 300, 0), false},
		{"different_AAAA_even_with_same_configuration", mk("Destination", "198.51.100.27", "2001:db8:40::99", 300, 3, 300, 0), false},
		{"stale_cached_answer", mk("Destination", "198.51.100.27", "2001:db8:40::27", 300, 240, 300, 0), false},
		{"native_timer_expired", mk("Destination", "198.51.100.27", "2001:db8:40::27", 300, 3, 0, 0), false},
		{"native_failure_counter", mk("Destination", "198.51.100.27", "2001:db8:40::27", 300, 3, 300, 1), false},
		{"no_runtime_addresses", "group:\n group-name: Destination\n enabled: yes\n ipv4-addresses: 0\n ipv6-addresses: 0\n excluded-ipv4:\n excluded-ipv6:\n", false},
		{"no_IPv6_observation", strings.Replace(strings.Replace(dstGood, "ipv6-addresses: 1", "ipv6-addresses: 0", 1), "  ipv6:\n   address: 2001:db8:40::27\n   ttl: 300\n   last-updated: 2\n", "", 1), false},
	}
	for _, c := range controls {
		t.Run(c.name, func(t *testing.T) {
			dst, e := ParseRuntimeGroup(c.raw, "Destination")
			if e != nil {
				t.Fatalf("fixture malformed rather than rejected evidence: %v", e)
			}
			if got := SameMemberCoverage(src, dst, parent); got != c.want {
				t.Fatalf("runtime proof got %v want %v", got, c.want)
			}
			if !src.IncludesMatch([]string{parent}) {
				t.Fatal("source inventory changed")
			}
		})
	}
	// The true case proves fresh native group equivalence only. It cannot
	// prove the actual client egress; receipt above remains read-only.
}
