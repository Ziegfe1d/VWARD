package adaptive

import "testing"

func TestRUWANPolicy(t *testing.T) {
	s := RUWANPolicy{Enabled: true, OtherZones: []string{"vk.com", "yandex.net", "cloudfront.net"}}
	for _, tc := range []struct {
		name, host string
		enabled    bool
		current    RUWANRoute
		want       RUWANDecision
	}{
		{"default off", "www.ozon.ru", false, RUWANAutomatic, RUWANUnchanged},
		{"RU zone", "www.ozon.ru", true, RUWANAutomatic, RUWANViaProvider},
		{"IDN zone", "сайт.РФ.", true, RUWANAutomatic, RUWANViaProvider},
		{"punycode zone", "XN--80ASWG.XN--P1AI.", true, RUWANAutomatic, RUWANViaProvider},
		{"explicit suffix", "cdn.vk.com", true, RUWANAutomatic, RUWANViaProvider},
		{"similarly named site", "wrongvk.com", true, RUWANAutomatic, RUWANUnchanged},
		{"suffix not at end", "vk.com.other.org", true, RUWANAutomatic, RUWANUnchanged},
		{"dot boundary", "myru.com", true, RUWANAutomatic, RUWANUnchanged},
		{"SU not added", "example.su", true, RUWANAutomatic, RUWANUnchanged},
		{"bare zone", "ru", true, RUWANAutomatic, RUWANUnchanged},
		{"not a hostname", "https://site.ru", true, RUWANAutomatic, RUWANUnchanged},
		{"extra root separator", "www.ozon.ru..", true, RUWANAutomatic, RUWANUnchanged},
		{"invalid labels", "broken..ru", true, RUWANAutomatic, RUWANUnchanged},
		{"invalid IDN label", "x%y.рф", true, RUWANAutomatic, RUWANUnchanged},
		{"shared CDN", "foo.cloudfront.net", true, RUWANAutomatic, RUWANUnchanged},
		{"router control plane", "domain.keenetic.pro", true, RUWANAutomatic, RUWANUnchanged},
		{"manual only VPN", "www.ozon.ru", true, RUWANManualVPN, RUWANPreserve},
		{"manual policy", "www.ozon.ru", true, RUWANManual, RUWANPreserve},
		{"missing snapshot", "www.ozon.ru", true, RUWANUnknown, RUWANDeferred},
		{"unrecognized snapshot state", "www.ozon.ru", true, RUWANRoute(200), RUWANDeferred},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := s
			p.Enabled = tc.enabled
			if got := p.Decide(tc.host, tc.current); got != tc.want {
				t.Fatalf("Decide(%q, %v) = %v, want %v", tc.host, tc.current, got, tc.want)
			}
		})
	}
}
