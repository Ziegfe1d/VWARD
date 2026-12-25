package domaininventory

import (
	"fmt"
	"strings"
	"testing"
)

// Faithful shape/count of user's 20 Dec `show ip name-server`: 17 scoped
// Dns::Manager rows, 2 DHCP sources, 9 pairs of scoped InterfaceSpecific rows.
// Some public scopes are retained and other names are synthetic; a complete actual
// running/saved config has not been supplied and is not fabricated as fact.
func mixedScopeFixture() (string, string) {
	cfg := strings.Replace(nativeFrontFixture, " filter engine public\n filter profile MyFilter\n filter profile MyFilter dns53 upstream 127.0.0.1:65155\n filter assign interface profile Bridge0 MyFilter\n", "", 1)
	live := nativeDHCPFixture + strings.Replace(nativeDHCPFixture, "89.207.216.1", "95.131.144.199", 1)
	known := []string{"old-00.example.test", "youtube.com", "googlevideo.com", "instagram.com", "api.whatsapp.com", "ytimg.com", "youtube-nocookie.com", "cdninstagram.com", "graph.whatsapp.com", "ggpht.com", "youtu.be"}
	for i := 0; i < 17; i++ {
		name := fmt.Sprintf("old-%02d.example.test", i)
		if i < len(known) {
			name = known[i]
		}
		port := 65153
		if strings.Contains(name, "whatsapp.com") || i >= len(known) && i%2 == 1 {
			port = 65154
		}
		live += fmt.Sprintf("server:\n address: 192.168.1.1\n port: %d\n domain: %s\n global: 0\n service: Dns::Manager\n interface:\n", port, name)
		cfg += fmt.Sprintf("ip name-server 192.168.1.1:%d %s\n!\n", port, name)
	}
	for _, name := range []string{"crazedns.ru", "ndss.keenetic.net", "ndss.keenetic.ru", "netcraze.cloud", "netcraze.club", "netcraze.io", "netcraze.link", "netcraze.pro", "netcraze.ru"} {
		for _, ip := range []string{"1.0.0.1", "77.88.8.1"} {
			live += fmt.Sprintf("server:\n address: %s\n domain: %s\n global: 700\n service: Dns::InterfaceSpecific-GigabitEthernet1\n interface: GigabitEthernet1\n", ip, name)
		}
	}
	// Actual user reportedly has 175 include rows; create a known large group
	// with strictly parsed synthetic entries (no implication of same domains).
	var rows strings.Builder
	for i := 0; i < 175; i++ {
		fmt.Fprintf(&rows, " include blocked-%03d.example.test\n", i)
	}
	cfg = strings.Replace(cfg, " include i.youtube.com\n", " include i.youtube.com\n"+rows.String(), 1)
	cfg = strings.Replace(cfg, "dns-proxy\n", "object-group fqdn PreviewProof\n include scope-proof.example.net\n!\ndns-proxy\n route object-group PreviewProof OpkgTun0 auto reject\n", 1)
	return cfg, live
}
func TestSingleScopeMixedInventory(t *testing.T) {
	cfg, live := mixedScopeFixture()
	if _, err := parseFrontDHCP(live); err == nil {
		t.Fatal("legacy whole-plan accepted mixed rows")
	}
	for _, tc := range []struct {
		name, wantTunnel string
		wantZones        int
	}{{"example.com", "", 0}, {"scope-proof.example.net", "OpkgTun0", 1}, {"www.scope-proof.example.net", "OpkgTun0", 1}} {
		proof, err := parseFrontScopedDNS(live, tc.name)
		if err != nil {
			t.Fatal(tc.name, err)
		}
		if proof.dhcp.address != "89.207.216.1:53" || proof.dhcp.secondary != "95.131.144.199:53" || len(proof.scoped) != 35 || proof.digest == "" {
			t.Fatalf("%+v", proof)
		}
		p, err := parseFrontRoutesAt(cfg, "Bridge0", "", &proof, tc.name)
		if err != nil || p.tunnel != tc.wantTunnel || len(p.zones) != tc.wantZones || (len(p.zones) == 1 && p.zones[0] != tc.name) {
			t.Fatalf("%s %+v %v", tc.name, p, err)
		}
	}
	for _, q := range []string{"old-00.example.test", "a.old-00.example.test", "example.test", "ndss.keenetic.net", "youtube.com", "www.youtube.com", "example.com.invalid", "printer.home.arpa"} {
		if _, err := parseFrontScopedDNS(live, q); err == nil {
			t.Fatal("unsafe overlap/nonpublic admitted", q)
		}
	}
	for _, bad := range []string{live + nativeDHCPFixture, strings.Replace(live, "Dns::Manager", "Unknown::Manager", 1), strings.Replace(live, " domain: old-00.example.test", " domain:", 1), strings.Replace(live, " global: 0", " global: 700", 1), strings.Replace(live, "interface: GigabitEthernet1", "interface: OpkgTun0", 1), strings.TrimSuffix(live, "\n")} {
		if _, err := parseFrontScopedDNS(bad, "example.com"); err == nil {
			t.Fatal("unconfirmed live inventory accepted")
		}
	}
	proof, _ := parseFrontScopedDNS(live, "example.com")
	for _, bad := range []string{cfg + "ip name-server 8.8.8.8\n!\n", cfg + "ip name-server 1.1.1.1 other.example.net\n!\n", cfg + "ip name-server 192.168.1.1:65153 old-00.example.test extra\n!\n", cfg + "ip host example.com 192.168.1.33\n!\n", cfg + "ip dhcp pool _WEBADMIN\n domain example.com\n!\n", cfg + "ip dhcp pool _WEBADMIN\n update-dns\n!\n", cfg + "ip dhcp pool _WEBADMIN option 15 example.com\n!\n", cfg + "ip policy Special\n!\n", strings.Replace(cfg, " auto reject", " unsupported", 1), strings.Replace(cfg, " include youtube.com", " include 192.0.2.1", 1)} {
		if _, err := parseFrontRoutesAt(bad, "Bridge0", "", &proof, "example.com"); err == nil {
			t.Fatal("ambiguous/overlapping config accepted", bad[len(bad)-min(100, len(bad)):])
		}
	}
	// Disjoint explicitly scoped local names can be accounted for without
	// assuming every configured name is public; no edits to the source string.
	local := cfg + "ip host printer.company.internal 192.168.1.33\n!\nip dhcp pool _WEBADMIN\n domain company.internal\n!\n"
	if _, err := parseFrontRoutesAt(local, "Bridge0", "", &proof, "example.com"); err != nil {
		t.Fatal(err)
	}
	diff, err := parseFrontScopedDNS(strings.Replace(live, "1.0.0.1", "1.1.1.1", 1), "example.com")
	if err != nil || diff.digest == proof.digest {
		t.Fatal("changed unrelated row not reflected in full read digest", err)
	}
}

func TestSingleScopeBoundaryAndRouteProof(t *testing.T) {
	cfg, live := mixedScopeFixture()
	live = strings.Replace(live, "domain: old-00.example.test", "domain: example.com", 1)
	cfg = strings.Replace(cfg, "65153 old-00.example.test", "65153 example.com", 1)
	proof, e := parseFrontScopedDNS(live, "notexample.com")
	if e != nil {
		t.Fatal("label boundary incorrectly overlaps", e)
	}
	if _, e = parseFrontRoutesAt(cfg, "Bridge0", "", &proof, "notexample.com"); e != nil {
		t.Fatal(e)
	}
	for _, q := range []string{"example.com", "a.example.com", "com"} {
		if _, e = parseFrontScopedDNS(live, q); e == nil {
			t.Fatal("overlapping label accepted", q)
		}
	}
	if _, e = parseFrontRoutesAt(cfg, "Bridge0", "", &proof, "other.com"); e == nil {
		t.Fatal("proof reused for unrelated query")
	}
	noTunnel := strings.Replace(cfg, "interface OpkgTun0\n!\n", "", 1)
	if _, e = parseFrontRoutesAt(noTunnel, "Bridge0", "", &proof, "notexample.com"); e == nil {
		t.Fatal("unconfirmed configured route target")
	}
	relaxed := strings.Replace(cfg, "route object-group PreviewProof OpkgTun0 auto reject", "route object-group PreviewProof OpkgTun0 auto", 1)
	if _, e = parseFrontRoutesAt(relaxed, "Bridge0", "", &proof, "notexample.com"); e != nil {
		t.Fatal("recognized unrelated auto route not accounted", e)
	}
	protected, e := parseFrontScopedDNS(live, "scope-proof.example.net")
	if e != nil {
		t.Fatal(e)
	}
	if _, e = parseFrontRoutesAt(relaxed, "Bridge0", "", &protected, "scope-proof.example.net"); e == nil {
		t.Fatal("unconfirmed exclusive protection")
	}
	if _, e = parseFrontRoutesAt(cfg+"ip dhcp pool _WEBADMIN update-dns\n!\n", "Bridge0", "", &proof, "notexample.com"); e == nil {
		t.Fatal("unknown native runtime hostname inventory admitted")
	}
}
