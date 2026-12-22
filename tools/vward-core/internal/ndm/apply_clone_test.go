package ndm

import "testing"

func TestCloneKeepsReadOnlyDNSObservations(t *testing.T) {
	original := ParseRunning("ip hotspot host test filter strict\ndns-proxy\n tls upstream resolver.example\n!\n")
	if !original.DNSFilterMayApply || len(original.DNSOther) != 1 {
		t.Fatal("test setup did not observe filter and DNS row")
	}
	clone := original.Clone()
	if !clone.DNSFilterMayApply || len(clone.DNSOther) != 1 || clone.DNSOther[0] != original.DNSOther[0] {
		t.Fatal("model clone lost observed DNS filter or unknown row")
	}
	clone.DNSOther[0] = "different fixture row"
	if original.DNSOther[0] == clone.DNSOther[0] {
		t.Fatal("DNS rows are not independently copied")
	}
}
