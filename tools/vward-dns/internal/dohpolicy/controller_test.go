package dohpolicy

import (
	"errors"
	"testing"
	"time"
)

func TestControllerAdmissionFailureAndReturn(t *testing.T) {
	id := Identity{Service: "one", Scope: "scope", Generation: 1}
	proof := func(r Route, e string) Proof {
		return Proof{Identity: id, Route: r, Egress: e, Owned: true, Live: true, IPv4: true, IPv6: true, CacheGuard: true, ProviderPermitted: r == Provider}
	}
	p := proof(DoH, "doh1")
	vpn := proof(VPN, "tun0")
	c := NewController(id, Auto, Origin{Proof: vpn, Source: BeforeDoH})
	if c.Current() != WaitRoute {
		t.Fatal("claimed active from intent")
	}
	base := time.Unix(1000, 0)
	call := func(r Route) (Proof, error) {
		switch r {
		case DoH:
			return p, nil
		case VPN:
			return vpn, nil
		}
		return Proof{}, errors.New("no link")
	}
	tick := func(i int, healthy bool) Route {
		now := base.Add(time.Duration(i) * 30 * time.Second)
		return c.Reconcile(now, Observation{Identity: id, Sampled: now, Healthy: healthy}, vpn, Proof{}, p, call)
	}
	if tick(0, true) != WaitRoute || tick(1, true) != WaitRoute || tick(2, true) != DoH {
		t.Fatal("initial admission requires observations and readback")
	}
	if tick(3, false) != WaitRoute || tick(4, false) != WaitRoute || tick(5, false) != VPN {
		t.Fatal("failed endpoint should switch only after spaced failures")
	}
	if tick(6, true) != VPN || tick(7, true) != VPN || tick(8, true) != DoH {
		t.Fatal("return must use same DoH proof after three successes")
	}
}

func TestControllerNoNativeReceiptNeverWrites(t *testing.T) {
	id := Identity{Service: "one", Scope: "scope", Generation: 1}
	c := NewController(id, ForceProvider, Origin{})
	base := time.Unix(1000, 0)
	for i := 0; i < 20; i++ {
		now := base.Add(time.Duration(i) * 30 * time.Second)
		if c.Reconcile(now, Observation{Identity: id, Sampled: now, Healthy: i < 10}, Proof{}, Proof{}, Proof{}, func(Route) (Proof, error) { t.Fatal("write without proof"); return Proof{}, nil }) != WaitRoute {
			t.Fatal("unverified route claimed")
		}
	}
}

func TestControllerRejectsWrongGenerationReplayAndFailedReadback(t *testing.T) {
	id := Identity{Service: "one", Scope: "scope", Generation: 1}
	other := id
	other.Generation++
	p := Proof{Identity: id, Route: DoH, Egress: "doh1", Owned: true, Live: true, IPv4: true, IPv6: true, CacheGuard: true}
	c := NewController(id, Wait, Origin{})
	now := time.Unix(1000, 0)
	calls := 0
	apply := func(Route) (Proof, error) { calls++; bad := p; bad.Identity = other; return bad, nil }
	for i := 0; i < 5; i++ {
		if c.Reconcile(now, Observation{Identity: other, Sampled: now, Healthy: true}, Proof{}, Proof{}, p, apply) != WaitRoute {
			t.Fatal("wrong generation")
		}
		now = now.Add(30 * time.Second)
	}
	for i := 0; i < 5; i++ {
		c.Reconcile(now, Observation{Identity: id, Sampled: now.Add(-time.Hour), Healthy: true}, Proof{}, Proof{}, p, apply)
	}
	for i := 0; i < 5; i++ {
		c.Reconcile(now, Observation{Identity: id, Sampled: now, Healthy: true}, Proof{}, Proof{}, p, apply)
	}
	if calls != 0 {
		t.Fatal("replay or foreign generation triggered writes")
	}
	for i := 0; i < 2; i++ {
		now = now.Add(30 * time.Second)
		if c.Reconcile(now, Observation{Identity: id, Sampled: now, Healthy: true}, Proof{}, Proof{}, p, apply) != WaitRoute {
			t.Fatal("invalid readback active")
		}
	}
	if calls != 1 {
		t.Fatalf("want one guarded attempt: %d", calls)
	}
}
