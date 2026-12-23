package dohpolicy

import "testing"

func TestFallbackKeepsConfirmedOriginAndNeverGuesses(t *testing.T) {
	service := Identity{Service: "alpha.example", Scope: "whole/10", Generation: 7}
	proof := func(route Route, egress string) Proof {
		return Proof{Identity: service, Route: route, Egress: egress, Owned: true, Live: true, IPv4: true, IPv6: true, CacheGuard: true, ProviderPermitted: route == Provider}
	}
	vpn, wan := proof(VPN, "tun0"), proof(Provider, "wan0")
	prior := func(p Proof) Origin { return Origin{Proof: p, Source: BeforeDoH} }
	mixed := prior(wan)
	mixed.Mixed = true
	foreign := prior(wan)
	foreign.Service = "beta.example"
	changed := prior(wan)
	changed.Scope = "domain/10"
	stale := prior(wan)
	stale.Generation = 6
	cached := prior(wan)
	cached.Source = FromFallback
	loss := vpn
	loss.Live = false
	no6 := vpn
	no6.IPv6 = false
	noCache := wan
	noCache.CacheGuard = false
	foreignTarget := wan
	foreignTarget.Owned = false
	otherEgress := wan
	otherEgress.Egress = "wan1"
	for _, c := range []struct {
		name     string
		mode     Mode
		origin   Origin
		vpn, wan Proof
		want     Route
	}{
		{"default-vpn", "", Origin{}, vpn, wan, VPN},
		{"prior-vpn", Auto, prior(vpn), vpn, wan, VPN},
		{"prior-wan", Auto, prior(wan), vpn, wan, Provider},
		{"no-proof", Auto, Origin{}, vpn, wan, WaitRoute},
		{"mixed-origin", Auto, mixed, vpn, wan, WaitRoute},
		{"wrong-service", Auto, foreign, vpn, wan, WaitRoute},
		{"scope-changed", Auto, changed, vpn, wan, WaitRoute},
		{"generation-changed", Auto, stale, vpn, wan, WaitRoute},
		{"fallback-not-origin", Auto, cached, vpn, wan, WaitRoute},
		{"wan-has-changed", Auto, prior(wan), vpn, otherEgress, WaitRoute},
		{"vpn-loss-never-wan", Auto, prior(vpn), loss, wan, WaitRoute},
		{"explicit-vpn-loss-never-wan", ForceVPN, prior(wan), loss, wan, WaitRoute},
		{"explicit-provider", ForceProvider, prior(vpn), vpn, wan, Provider},
		{"wait-never-switches", Wait, prior(wan), vpn, wan, WaitRoute},
		{"v6-not-proven", ForceVPN, prior(vpn), no6, wan, WaitRoute},
		{"cache-not-guarded", ForceProvider, prior(wan), vpn, noCache, WaitRoute},
		{"foreign-provider-path", ForceProvider, prior(wan), vpn, foreignTarget, WaitRoute},
		{"unknown-mode", Mode("guess"), prior(wan), vpn, wan, WaitRoute},
	} {
		t.Run(c.name, func(t *testing.T) {
			got := Resolve(service, c.mode, c.origin, c.vpn, c.wan)
			if got != c.want {
				t.Fatalf("got %q, want %q", got, c.want)
			}
		})
	}
}

func TestRecoveryRequiresFreshFullProofAndHysteresis(t *testing.T) {
	s := Identity{Service: "alpha.example", Scope: "whole/10", Generation: 7}
	p := Proof{Identity: s, Route: DoH, Egress: "owned-doh-2", Owned: true, Live: true, IPv4: true, IPv6: true, CacheGuard: true}
	for i := 0; i < 3; i++ {
		if CanRestore(s, p, i) {
			t.Fatalf("premature restore after %d successes", i)
		}
	}
	if !CanRestore(s, p, 3) {
		t.Fatal("fresh full DoH proof after three successful queries refused")
	}
	p.Generation++
	if CanRestore(s, p, 3) {
		t.Fatal("restored from a different deployment revision")
	}
}

func TestProviderRequiresIndependentServicePermission(t *testing.T) {
	id := Identity{Service: "protected.example", Scope: "whole", Generation: 3}
	wire := Proof{Identity: id, Route: Provider, Egress: "wan0", Owned: true, Live: true, IPv4: true, IPv6: true, CacheGuard: true}
	old := Origin{Proof: wire, Source: BeforeDoH}
	for _, mode := range []Mode{Auto, ForceProvider} {
		if actual := Resolve(id, mode, old, Proof{}, wire); actual != WaitRoute {
			t.Errorf("%s granted %s with no independent policy allowing provider", mode, actual)
		}
	}
}
