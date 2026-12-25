package domaininventory

import (
	"strings"
	"testing"
)

const sampleRuntime = `group:
 group-name: GroupA
 enabled: yes
 ipv4-addresses: 1
 ipv6-addresses: 1
 entry:
  fqdn: one.example.org
  type: config
  deadline4: 300
  deadline6: 300
  fail-counter4: 0
  fail-counter6: 0
  ipv4:
   address: 203.0.113.1
   ttl: 300
   last-updated: 2
  ipv6:
   address: 2001:db8::1
   ttl: 300
   last-updated: 2
 excluded-ipv4:
 excluded-ipv6:
`

func TestRuntimeGroupCoverage(t *testing.T) {
	a, e := ParseRuntimeGroup(sampleRuntime, "GroupA")
	if e != nil {
		t.Fatal(e)
	}
	b, e := ParseRuntimeGroup(strings.ReplaceAll(sampleRuntime, "GroupA", "GroupB"), "GroupB")
	if e != nil {
		t.Fatal(e)
	}
	if !SameMemberCoverage(a, b, "one.example.org") {
		t.Fatal("same fresh exact member not recognized")
	}
	for _, bad := range []string{
		strings.Replace(sampleRuntime, "ttl: 300", "ttl: 12", 1),
		strings.Replace(sampleRuntime, "deadline4: 300", "deadline4: 1", 1),
		strings.Replace(sampleRuntime, "fail-counter4: 0", "fail-counter4: 1", 1),
		strings.Replace(sampleRuntime, "ipv6-addresses: 1", "ipv6-addresses: 2", 1),
		strings.Replace(sampleRuntime, "203.0.113.1", "203.0.113.2", 1),
	} {
		c, e := ParseRuntimeGroup(strings.ReplaceAll(bad, "GroupA", "GroupB"), "GroupB")
		if e == nil && SameMemberCoverage(a, c, "one.example.org") {
			t.Fatal("unsafe runtime accepted")
		}
	}
	for _, bad := range []string{sampleRuntime[:len(sampleRuntime)-10], sampleRuntime + sampleRuntime, strings.Replace(sampleRuntime, "enabled: yes", "enabled: no", 1), strings.Replace(sampleRuntime, "excluded-ipv4:", "excluded-ipv4:\n address: 203.0.113.1", 1)} {
		if _, e := ParseRuntimeGroup(bad, "GroupA"); e == nil {
			t.Fatal("unverified frame accepted")
		}
	}
}
