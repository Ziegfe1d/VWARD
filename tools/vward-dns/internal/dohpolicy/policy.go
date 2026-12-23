// Package dohpolicy evaluates a DoH failover request without changing routes
// or manufacturing proof. A guarded controller must establish and read back
// the actual client path before using a decision.
package dohpolicy

type Mode string

const (
	Auto          Mode = "auto"
	ForceVPN      Mode = "vpn"
	ForceProvider Mode = "isp"
	Wait          Mode = "wait"
)

type Route string

const (
	WaitRoute Route = "wait"
	VPN       Route = "vpn"
	Provider  Route = "isp"
	DoH       Route = "dns"
)

// Identity identifies the service, full policy scope and a single deployment
// generation. Domain-level proof cannot substitute for whole-service scope.
type Identity struct {
	Service    string
	Scope      string
	Generation uint64
}

// Proof must come from the trust boundary that observes the live client data
// path and ownership. A router configuration row or upstream probe alone is
// deliberately insufficient. This package never reads or constructs a Proof.
type Proof struct {
	Identity
	Route                               Route
	Egress                              string
	Owned, Live, IPv4, IPv6, CacheGuard bool
	// Separate same-scope policy admission, not inferred from a reachable WAN
	// interface or the requested fallback. Unknown and protected both deny.
	ProviderPermitted bool
}

type ProofSource uint8

const (
	BeforeDoH ProofSource = iota + 1
	FromFallback
)

// Origin is the actual route before the current DoH binding was applied,
// not an upstream's route, the service card state or the last fallback.
type Origin struct {
	Proof
	Source ProofSource
	Mixed  bool
}

func (p Proof) matches(s Identity, route Route) bool {
	return s.Service != "" && s.Scope != "" && s.Generation != 0 && p.Identity == s &&
		p.Route == route && p.Egress != "" && p.Owned && p.Live && p.IPv4 && p.IPv6 && p.CacheGuard
}

// Resolve selects an admissible route after a confirmed upstream failure.
// WaitRoute grants no permission to switch or use unguarded provider traffic.
func Resolve(service Identity, mode Mode, origin Origin, vpn, provider Proof) Route {
	if mode == "" {
		mode = ForceVPN
	}
	switch mode {
	case ForceVPN:
		if vpn.matches(service, VPN) {
			return VPN
		}
	case ForceProvider:
		if provider.ProviderPermitted && provider.matches(service, Provider) {
			return Provider
		}
	case Auto:
		if origin.Source != BeforeDoH || origin.Mixed {
			break
		}
		switch origin.Route {
		case VPN:
			if origin.matches(service, VPN) && vpn.matches(service, VPN) && origin.Egress == vpn.Egress {
				return VPN
			}
		case Provider:
			if origin.matches(service, Provider) && provider.ProviderPermitted && provider.matches(service, Provider) && origin.Egress == provider.Egress {
				return Provider
			}
		}
	}
	return WaitRoute
}

// CanRestore admits return to DoH only once the separately measured health
// threshold and a full, current data-path readback both agree.
func CanRestore(service Identity, p Proof, consecutiveSuccesses int) bool {
	return consecutiveSuccesses >= 3 && p.matches(service, DoH)
}
