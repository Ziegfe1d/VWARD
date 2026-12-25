package domaininventory

import (
	"strings"
	"testing"
)

const nativeFrontFixture = "! $$$ Model: Fixture\n! $$$ Version: 5.1\n! $$$ Agent: default\nsystem\n hostname fixture\n!\ninterface Bridge0\n security-level private\n!\ninterface GigabitEthernet1\n security-level public\n!\ninterface OpkgTun0\n!\nobject-group fqdn Yt\n include youtube.com\n include i.youtube.com\n!\ndns-proxy\n filter engine public\n filter profile MyFilter\n filter profile MyFilter dns53 upstream 127.0.0.1:65155\n filter assign interface profile Bridge0 MyFilter\n route object-group Yt OpkgTun0 auto reject\n!\n"
const nativeDHCPFixture = "server:\n address: 89.207.216.1\n domain:\n global: 700\n service: Dhcp::Client-GigabitEthernet1\n interface: GigabitEthernet1\n"

func TestFrontPlanCompleteProtectedConfiguration(t *testing.T) {
	p, e := parseFrontRoutes(nativeFrontFixture, "Bridge0", "MyFilter")
	if e != nil || p.tunnel != "OpkgTun0" || len(p.zones) != 1 || p.zones[0] != "youtube.com" {
		t.Fatal(p, e)
	}
	for _, raw := range []string{strings.Replace(nativeFrontFixture, "auto reject", "auto", 1), strings.Replace(nativeFrontFixture, " include i.youtube.com", " exclude i.youtube.com", 1), strings.Replace(nativeFrontFixture, " route object-group Yt", " route object-group Missing", 1), nativeFrontFixture + "ip name-server 192.168.1.1:65153 youtube.com\n!\n", strings.Replace(nativeFrontFixture, " filter engine", " https upstream https://dns.example.test/dns-query\n filter engine", 1), nativeFrontFixture + "ip policy Special\n dns-proxy route object-group Yt OpkgTun0 auto reject\n!\n"} {
		if _, e = parseFrontRoutes(raw, "Bridge0", "MyFilter"); e == nil {
			t.Fatal("incomplete policy accepted", raw)
		}
	}
}
func TestFrontPlanDHCPSource(t *testing.T) {
	d, e := parseFrontDHCP(nativeDHCPFixture)
	if e != nil || d.address != "89.207.216.1:53" || d.iface != "GigabitEthernet1" {
		t.Fatal(d, e)
	}
	second := strings.Replace(nativeDHCPFixture, "89.207.216.1", "95.131.144.199", 1)
	both, e := parseFrontDHCP(nativeDHCPFixture + second)
	if e != nil || both.secondary != "95.131.144.199:53" {
		t.Fatal(both, e)
	}
	for _, raw := range []string{nativeDHCPFixture + strings.ReplaceAll(second, "GigabitEthernet1", "GigabitEthernet2"), nativeDHCPFixture + nativeDHCPFixture, strings.Replace(nativeDHCPFixture, "domain:\n", "domain: example.test\n", 1), strings.Replace(nativeDHCPFixture, "89.207.216.1", "127.0.0.1", 1), strings.Replace(nativeDHCPFixture, "interface: GigabitEthernet1", "interface: OpkgTun0", 1), strings.Replace(nativeDHCPFixture, "Dhcp::Client", "Dns::Manager", 1)} {
		if _, e = parseFrontDHCP(raw); e == nil {
			t.Fatal("unconfirmed ordinary resolver", raw)
		}
	}
}

func TestPreviewNativeRoutePlanWithoutNewProfile(t *testing.T) {
	noProfile := strings.Replace(nativeFrontFixture, " filter engine public\n filter profile MyFilter\n filter profile MyFilter dns53 upstream 127.0.0.1:65155\n filter assign interface profile Bridge0 MyFilter\n", "", 1)
	p, err := parseFrontRoutes(noProfile, "Bridge0", "")
	if err != nil || p.tunnel != "OpkgTun0" || len(p.zones) != 1 || p.zones[0] != "youtube.com" {
		t.Fatalf("%+v %v", p, err)
	}
	for _, raw := range []string{nativeFrontFixture, noProfile + "ip name-server 192.168.1.1:65155\n!\n", noProfile + "ip name-server 192.168.1.1:65153 youtube.com\n!\n", strings.Replace(noProfile, " route object-group Yt OpkgTun0 auto reject", " filter profile Foreign\n route object-group Yt OpkgTun0 auto reject", 1)} {
		if _, err := parseFrontRoutes(raw, "Bridge0", ""); err == nil {
			t.Fatal("unverified native DNS accepted")
		}
	}
}
