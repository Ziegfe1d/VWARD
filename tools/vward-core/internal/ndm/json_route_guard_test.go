package ndm

import "testing"

func TestUnverifiedNativeDNSShapeCannotMarkAreasRead(t *testing.T) {
	for _, raw := range []string{
		`null`, `{"status":"error"}`, `{"route":null}`, `{"https":null}`, `{"https":"unknown"}`,
		`{"route":[{"object-group":"G","interface":"VPN","auto":"true"}]}`,
		`{"route":[{"object-group":"G","interface":"VPN","reject":1}]}`,
		`{"route":[{"object-group":"G","interface":"VPN","policy":"Policy0"}]}`,
		`{"https":{"upstream":null}}`, `{"route":[],"route":[{"object-group":"G","interface":"VPN"}]}`,
	} {
		m := newModel()
		if err := DNSProxyFromRCI([]byte(raw), m); err == nil || m.Read["routes"] || m.Read["doh"] {
			t.Errorf("unsafe admission: %s (%v)", raw, err)
		}
	}
}

func TestRunningTransportErrorsAreNotEmptyConfiguration(t *testing.T) {
	for _, raw := range []string{`{"status":"error","message":["interface OpkgTun0","!"]}`, `{"message":["error: unavailable"]}`, `["Core::Configurator error[7405602]: argument parse error."]`, `{"message":["interface OpkgTun0","!"],"message":["!"]}`, "\n", `null`, `{"message":["\u0000"]}`} {
		if _, err := RunningFromRCI([]byte(raw)); err == nil {
			t.Errorf("unverified transport accepted: %s", raw)
		}
	}
}
