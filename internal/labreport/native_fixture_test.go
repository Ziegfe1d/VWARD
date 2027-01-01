package labreport

import (
	"bytes"
	"strings"
	"testing"

	"vward/internal/diagnostic"
)

// Fixed synthetic data only. No configuration collection or file input.
const diagnosticTunnelFixture = `!
interface OpkgTun0
    description VWARD
    ip address 198.18.0.1 255.255.255.252
    security-level public
    ip tcp adjust-mss pmtu
    up
!
`

func TestDiagnosticDerivedFromNativeFixture(t *testing.T) {
	conflict := diagnosticTunnelFixture + "interface Wireguard0\n    ip address 198.18.0.2/32\n    up\n!\n"
	for _, tc := range []struct {
		name, raw string
		complete bool
		at uint64
		want diagnostic.State
	}{
		{"checked", diagnosticTunnelFixture, true, 1000, diagnostic.Positive},
		{"conflict", conflict, true, 1000, diagnostic.Negative},
		{"warning", strings.Replace(diagnosticTunnelFixture, "description VWARD", "description Legacy existing", 1), true, 1000, diagnostic.Unknown},
		{"incomplete", diagnosticTunnelFixture, false, 1000, diagnostic.Unknown},
		{"malformed", strings.TrimSuffix(diagnosticTunnelFixture, "!\n"), true, 1000, diagnostic.Unknown},
		{"oversize", strings.Repeat("x", 64*1024+1), true, 1000, diagnostic.Unknown},
		{"future", diagnosticTunnelFixture, true, 1001, diagnostic.Unknown},
		{"zero-time", diagnosticTunnelFixture, true, 0, diagnostic.Unknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got := fixtureTunnelObservation(tc.raw, tc.complete, 1000, tc.at)
			if got.Value != tc.want {
				t.Fatalf("unexpected typed diagnostic observation: %+v", got)
			}
			r, err := diagnostic.Build(diagnostic.Snapshot{AsOf: 1000, Mode: diagnostic.ModeVPN, TunnelIPv4ConflictFree: got})
			if err != nil {
				t.Fatal(err)
			}
			b, err := r.JSON()
			if err != nil || bytes.Contains(b, []byte("OpkgTun0")) || bytes.Contains(b, []byte("198.18.")) ||
				bytes.Contains(b, []byte("Legacy existing")) {
				t.Fatal("raw synthetic parser input escaped diagnostic")
			}
		})
	}
	stale := fixtureTunnelObservation(diagnosticTunnelFixture, true, 1000, 699)
	if stale.Value != diagnostic.Positive || stale.At != 699 || stale.Reason != diagnostic.Observed {
		t.Fatal("existing logical stale fixture changed")
	}
	r, err := Diagnostic()
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.JSON()
	if err != nil || !bytes.Contains(b, []byte(`"tunnel_ipv4_conflict_free":{"state":"unknown","reason":"stale"`)) {
		t.Fatal("existing diagnostic byte semantics changed")
	}
}
