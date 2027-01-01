package labreport

import (
	"vward/internal/diagnostic"
	"vward/internal/nativeobserve"
)

// Fixed synthetic snapshot only; no external source or CLI input.
const nativeFixtureRaw = `!
interface OpkgTun0
    description VWARD
    ip address 198.18.0.1 255.255.255.252
    security-level public
    ip tcp adjust-mss pmtu
    up
!
`

const maxNativeFixture = 64 * 1024

// fixtureTunnelObservation reduces the existing parser's result to a typed
// IPv4 conflict observation. No raw fields or warning strings are returned.
// Positive means checked absence of conflicts only, not connectivity/path.
func fixtureTunnelObservation(raw string, complete bool, asOf, at uint64) diagnostic.Observation {
	if !complete || len(raw) == 0 || len(raw) > maxNativeFixture || asOf == 0 || at == 0 || at > asOf {
		return diagnostic.Observation{}
	}
	r := nativeobserve.InspectNativeTunnel(nativeobserve.TunnelInput{
		Raw: raw, NativeName: "OpkgTun0", LocalName: "opkgtun0",
	})
	switch {
	case r.Conflict != "":
		return diagnostic.Observation{Value: diagnostic.Negative, Reason: diagnostic.Observed, At: at}
	case r.Checked && r.Warning == "":
		return diagnostic.Observation{Value: diagnostic.Positive, Reason: diagnostic.Observed, At: at}
	default:
		// In particular, checked with ownership warning is not clear.
		return diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Unavailable, At: at}
	}
}
