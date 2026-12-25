package dohpolicy

import (
	"sync"
	"time"
)

// Controller holds one deployment only. An outcome is not a route assertion:
// the production adapter must supply independent, fresh whole-service proofs
// and apply the chosen transition with a subsequent native readback.
type Controller struct {
	mu                  sync.Mutex
	identity            Identity
	mode                Mode
	origin              Origin
	effective           Route
	last                time.Time
	successes, failures int
}

const sampleInterval = 30 * time.Second

// Observation is a fresh direct selected-endpoint exchange for this exact
// deployment. It does not assert anything about native client routing.
type Observation struct {
	Identity
	Sampled time.Time
	Healthy bool
}

func NewController(s Identity, m Mode, o Origin) *Controller {
	return &Controller{identity: s, mode: m, origin: o, effective: WaitRoute}
}
func (c *Controller) Current() Route { c.mu.Lock(); defer c.mu.Unlock(); return c.effective }

// Reconcile never invokes apply on Wait or on stale/missing target evidence.
// The callback must perform a transactional, compare-and-verify native route
// change; its error or mismatched proof leaves status unverified. It must not
// call this Controller recursively. Health must be a selected DoH exchange,
// never ordinary DNS liveness or an advertisement block.
func (c *Controller) Reconcile(now time.Time, observation Observation, vpn, provider, doh Proof, apply func(Route) (Proof, error)) Route {
	c.mu.Lock()
	defer c.mu.Unlock()
	if observation.Identity != c.identity || now.IsZero() || observation.Sampled.IsZero() || observation.Sampled.After(now) || now.Sub(observation.Sampled) > 10*time.Second {
		c.effective = WaitRoute
		c.successes, c.failures = 0, 0
		return WaitRoute
	}
	sampled := observation.Sampled
	healthy := observation.Healthy
	if !c.last.IsZero() && sampled.Sub(c.last) < sampleInterval {
		// No additional vote. Still require a fresh exact route observation.
		switch c.effective {
		case VPN:
			if vpn.matches(c.identity, VPN) {
				return VPN
			}
		case Provider:
			if provider.ProviderPermitted && provider.matches(c.identity, Provider) {
				return Provider
			}
		case DoH:
			if healthy && doh.matches(c.identity, DoH) {
				return DoH
			}
		}
		c.effective = WaitRoute
		return WaitRoute
	}
	// Do not accumulate measurements across long gaps or backwards time.
	if !c.last.IsZero() && sampled.Sub(c.last) > 3*sampleInterval {
		c.successes, c.failures = 0, 0
	}
	c.last = sampled
	if healthy {
		if c.successes < 3 {
			c.successes++
		}
		c.failures = 0
	} else {
		if c.failures < 3 {
			c.failures++
		}
		c.successes = 0
	}
	var wanted Route
	var target Proof
	switch {
	case healthy && CanRestore(c.identity, doh, c.successes):
		wanted, target = DoH, doh
	case !healthy && c.failures >= 3:
		wanted = Resolve(c.identity, c.mode, c.origin, vpn, provider)
		if wanted == VPN {
			target = vpn
		} else if wanted == Provider {
			target = provider
		}
	default:
		// While on fallback, keep the already admitted ordinary path until recovery
		// is independently confirmed. Never label failed DoH as available.
		if c.effective == VPN && vpn.matches(c.identity, VPN) {
			return VPN
		}
		if c.effective == Provider && provider.ProviderPermitted && provider.matches(c.identity, Provider) {
			return Provider
		}
		if healthy && c.effective == DoH && doh.matches(c.identity, DoH) {
			return DoH
		}
		c.effective = WaitRoute
		return WaitRoute
	}
	if wanted == WaitRoute || apply == nil {
		c.effective = WaitRoute
		return WaitRoute
	}
	if wanted == c.effective {
		return wanted
	}
	verified, err := apply(wanted)
	if err != nil || !verified.matches(c.identity, wanted) || verified.Egress != target.Egress || (wanted == Provider && !verified.ProviderPermitted) {
		c.effective = WaitRoute
		return WaitRoute
	}
	c.effective = wanted
	return wanted
}
