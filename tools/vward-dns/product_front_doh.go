package main

import (
	"context"
	"strings"
	"time"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dohpolicy"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
)

// Only the already-admitted service's existing DNS egress can become a
// fallback. We never infer client packet routing from resolver answers.
type frontDoHFallback struct {
	originUntil time.Time // zero for an uninterrupted, locally observed pre-selection
	origin      map[string]bool
	states      map[string]*scopedFallbackState
	next        int
	observed    map[string]frontDNSObservation
}

type frontDNSObservation struct {
	state string
	until time.Time
}

func (f *frontDoHFallback) record(id, state string, until time.Time) {
	if f.observed == nil {
		f.observed = map[string]frontDNSObservation{}
	}
	if state == "" {
		delete(f.observed, id)
		return
	}
	f.observed[id] = frontDNSObservation{state, until}
}
func frontSameNative(a, b nativeFrontObservation) bool {
	return digestOK(a.ConfigSHA) && a.ConfigSHA == b.ConfigSHA && a.State == "observed" && b.State == "observed" && a.Ordinary == b.Ordinary && strings.Join(a.OrdinaryServers, "\n") == strings.Join(b.OrdinaryServers, "\n") && a.OrdinaryDevice == b.OrdinaryDevice && a.VPNDevice == b.VPNDevice && a.VPNTunnel == b.VPNTunnel && strings.Join(a.Zones, "\n") == strings.Join(b.Zones, "\n")
}
func frontEligibleFallback(mode string, vpn bool) bool {
	return mode == "auto" || vpn && mode == "vpn" || !vpn && mode == "isp"
}

// A same-exit Auto origin is not permission to move to the other exit.
func explicitCrossExit(mode string, viaVPN bool) bool {
	return mode == "vpn" && !viaVPN || mode == "isp" && viaVPN
}

func nativeCrossExitChange(h filtercmd.ServiceHealth, d *frontDispatch, mode string, failures int) dohpolicy.NativeChange {
	target, device := dohpolicy.VPN, d.native.VPNDevice
	if mode == "isp" {
		target, device = dohpolicy.Provider, d.native.OrdinaryDevice
	}
	return dohpolicy.NativeChange{
		Identity: h.Observation().Identity, Mode: dohpolicy.Mode(mode),
		Target: target, Egress: device, Failures: failures,
	}
}

func (d *frontDispatch) serviceVPN(id string) bool {
	if d.mixedRoutes != nil {
		return d.mixedRoutes[id]
	}
	return d.dohViaVPN
}
func (d *frontDispatch) mixedInterfaceVerified(p nativeFrontObservation) bool {
	if d.mixedRoutes == nil {
		return true
	}
	dev, idx, e := frontDoHInterface(p, false)
	if e != nil || dev != d.statusDevice || idx != d.statusIndex {
		return false
	}
	dev, idx, e = frontDoHInterface(p, true)
	return e == nil && dev == d.mixedVPNDevice && idx == d.mixedVPNIndex
}
func frontOrdinary(d *frontDispatch, id string) upstream.Upstream {
	return chooseFrontOrdinary(d, d.serviceVPN(id))
}
func chooseFrontOrdinary(d *frontDispatch, vpn bool) upstream.Upstream {
	if vpn {
		return d.vpnUp
	}
	return d.normalUp
}
func prepareFrontDoHFallback(d, prev *frontDispatch, allowed func(string) bool) *frontDoHFallback {
	if d == nil || d.plan == nil || prev == nil || prev.plan != nil || !frontSameNative(d.native, prev.native) || !time.Now().Before(prev.expires) {
		return nil
	}
	f := &frontDoHFallback{origin: map[string]bool{}, states: map[string]*scopedFallbackState{}}
	for _, svc := range d.plan.Services() {
		if frontEligibleFallback(svc.Mode, d.serviceVPN(svc.ID)) && d.plan.OrdinaryHealthy(svc.ID, chooseFrontOrdinary(prev, d.serviceVPN(svc.ID)), allowed) {
			f.origin[svc.ID] = true
		}
	}
	if len(f.origin) == 0 {
		return nil
	}
	return f
}

// Sample one service per tick, with the same hysteresis as the scoped VPN
// listener. On the third failure and each active renewal, check the exact
// saved selection and fresh independently read native plan again. Until then
// the selected DoH remains the only upstream. Lease expires per query.
func (f *frontDoHFallback) sample(d *frontDispatch, now time.Time, allowed func(string) bool, verified func() bool) (id string, on bool, lease time.Time) {
	if f == nil || d.plan == nil {
		return
	}
	svcs := d.plan.Services()
	for i := 0; i < len(svcs); i++ {
		ix := (f.next + i) % len(svcs)
		svc := svcs[ix]
		st := f.states[svc.ID]
		if st == nil {
			st = &scopedFallbackState{}
			f.states[svc.ID] = st
		}
		if !st.last.IsZero() && now.Sub(st.last) < 30*time.Second {
			continue
		}
		f.next = (ix + 1) % len(svcs)
		h, e := d.plan.ProbeServiceAllowed(svc.ID, allowed)
		if !f.origin[svc.ID] || !frontEligibleFallback(svc.Mode, d.serviceVPN(svc.ID)) || (!f.originUntil.IsZero() && !time.Now().Before(f.originUntil)) {
			state := ""
			if e == nil && h.Observed && h.Healthy && h.Usable {
				state = "doh"
				st.failures = 0
			} else if e == nil && h.Observed && !h.Healthy && (svc.Mode == "wait" || svc.Mode == "auto" || explicitCrossExit(svc.Mode, d.serviceVPN(svc.ID))) {
				if now.Sub(st.last) > 90*time.Second {
					st.failures = 0
				}
				if st.failures < 3 {
					st.failures++
				}
				if st.failures >= 3 {
					if svc.Mode == "wait" {
						state = "wait"
					} else if svc.Mode == "auto" {
						state = "auto_origin_hold"
					} else if verified() {
						// Existing native route readback explicitly has no client
						// path proof or write authorization. No supported adapter
						// can yet furnish a cache/flow guard for the opposite exit.
						// Invoke the same transaction admission contract rather
						// than infer a change from the ordinary upstream health.
						change := nativeCrossExitChange(h, d, svc.Mode, st.failures)
						result := dohpolicy.TryNativeChange(context.Background(), change, nil)
						if result.Route == dohpolicy.WaitRoute {
							state = "cross_exit_hold"
						}
					}
				}
			} else {
				st.failures = 0
			}
			st.last = now
			f.record(svc.ID, state, time.Now().Add(45*time.Second))
			return svc.ID, false, time.Time{}
		}
		observed := e == nil && h.Observed
		ordinary := true
		if observed && (!h.Healthy || st.on) {
			ordinary = d.plan.OrdinaryHealthy(svc.ID, frontOrdinary(d, svc.ID), allowed)
		}
		// Use the common same-path state machine. Already checked the actual mode
		// and corresponding prior ordinary service above, never authorize Wait or
		// an explicit opposite exit.
		if observed && h.Healthy && !h.Usable {
			st.last = now
			st.failures, st.successes = 0, 0
			if !ordinary {
				st.on = false
			}
		} else {
			st.observe(now, "auto", true, true, observed, h.Healthy, ordinary)
		}
		if st.on {
			if (!f.originUntil.IsZero() && !time.Now().Before(f.originUntil)) || !verified() {
				*st = scopedFallbackState{}
			} else {
				lease = time.Now().Add(45 * time.Second)
				if !f.originUntil.IsZero() && lease.After(f.originUntil) {
					lease = f.originUntil
				}
				if lease.After(d.expires) {
					lease = d.expires
				}
			}
		}
		state := ""
		if st.on && lease.After(time.Now()) {
			state = "provider_dns"
			if d.serviceVPN(svc.ID) {
				state = "vpn_dns"
			}
		} else if observed && h.Healthy && h.Usable {
			state = "doh"
		}
		until := time.Now().Add(45 * time.Second)
		if st.on && lease.Before(until) {
			until = lease
		}
		f.record(svc.ID, state, until)
		return svc.ID, st.on, lease
	}
	return
}
func applyFrontDoHFallback(d *frontDispatch, id string, on bool, lease time.Time) {
	if id == "" || d.plan == nil {
		return
	}
	var u upstream.Upstream
	if on {
		u = frontOrdinary(d, id)
	}
	if d.serviceVPN(id) {
		d.plan.SetScopedOrdinary(id, u, lease)
	} else {
		d.plan.SetScopedProviderOrdinary(id, u, lease)
	}
}
func pollFrontDoHFallback(ctx context.Context, o frontOwner, live *frontLive, filter *globalFilterController, stamp string) bool {
	d, release, ok := live.read()
	if !ok {
		return false
	}
	if d.fallback == nil {
		release()
		return false
	}
	// Scheduler is sole mutator; read lock protects lifetime during probes,
	// and write lock serializes config swap with all client exchanges.
	device, index, e := frontDoHInterface(d.native, d.dohViaVPN)
	if e != nil || d.statusDevice != "" && (d.statusDevice != device || d.statusIndex != index) || !d.mixedInterfaceVerified(d.native) {
		release()
		live.hold()
		return true
	}
	d.statusDevice, d.statusIndex = device, index
	proofFailed := false
	validate := func() bool {
		if frontInputsStamp(true) != stamp {
			proofFailed = true
			return false
		}
		current, e := frontReadOwner()
		if e != nil || current != o {
			proofFailed = true
			return false
		}
		p, e := readNativeFront(ctx, o)
		if e != nil || !frontSameNative(p, d.native) || !d.mixedInterfaceVerified(p) {
			proofFailed = true
			return false
		}
		selection, e := filtercmd.CurrentIntentDigest(frontIntent, frontCatalog, d.dohInventory)
		valid := e == nil && selection == d.selection && frontInputsStamp(true) == stamp
		proofFailed = !valid
		if valid {
			d.nativeChecked = time.Now()
		}
		return valid
	}
	id, on, lease := d.fallback.sample(d, time.Now(), func(n string) bool { return !filter.snapshot().rules.BlocksQuery(n) }, validate)
	if id != "" && !proofFailed && time.Since(d.nativeChecked) > 60*time.Second {
		validate()
	}
	observedDevice, observedIndex, err := frontDoHInterface(d.native, d.dohViaVPN)
	if err != nil || observedDevice != device || observedIndex != index || !d.mixedInterfaceVerified(d.native) {
		proofFailed = true
	}
	release()
	if proofFailed {
		live.hold()
		return true
	}
	if id == "" {
		return false
	}
	live.mu.Lock()
	defer live.mu.Unlock()
	if live.routes != d || live.held || frontInputsStamp(true) != stamp || !time.Now().Before(d.expires) {
		return false
	}
	applyFrontDoHFallback(d, id, on, lease)
	writeFrontDoHReport(d, o, stamp, device, index)
	return false
}
