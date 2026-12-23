package main

import (
	"context"
	"errors"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"os"
	"sync"
	"time"
)

type globalFilterState struct {
	rules      *dnsfilter.Policy
	generation string
	live       *filterRuntime
}
type globalFilterController struct {
	mu              sync.RWMutex
	state           globalFilterState
	store           string
	inventoryDigest string
	manual          *dnsfilter.Policy
	updateMu        sync.Mutex
	lastAttempt     string
	retryAfter      time.Time
	componentMarker string
	stockOptional   bool
	refreshFailed   bool // guarded by mu
}

func (f *globalFilterController) snapshot() globalFilterState {
	f.mu.RLock()
	defer f.mu.RUnlock()
	return f.state
}
func (f *globalFilterController) replace(s globalFilterState) {
	f.mu.Lock()
	f.state = s
	f.mu.Unlock()
}

// A consent change only affects the filter pointer. The immutable ordinary,
// VPN and selected DoH dispatch stays intact; explicit off never drops routing.
// A malformed or unconfirmed update retains the last valid policy.
func newStockFrontFilter(store string) *globalFilterController {
	f := &globalFilterController{state: globalFilterState{generation: "off"}, store: store, componentMarker: nativeMarkerForStore(store), stockOptional: true}
	// Only the optional filter may degrade; the route and selected DoH admission
	// is independent and still mandatory. Never load a different generation.
	_ = f.refresh()
	return f
}
func (f *globalFilterController) stockReason() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.refreshFailed {
		if f.state.rules != nil {
			return "filter_update_held_previous_verified"
		}
		return "optional_filter_unavailable"
	}
	return "native_profile_read_only_client_unverified"
}
func (f *globalFilterController) refresh() (result error) {
	f.updateMu.Lock()
	defer f.updateMu.Unlock()
	if f.stockOptional {
		defer func() { f.mu.Lock(); f.refreshFailed = result != nil; f.mu.Unlock() }()
		if _, err := os.Lstat(f.store); os.IsNotExist(err) && f.snapshot().rules == nil {
			return nil
		}
	}
	if !nativeComponentAllowed(f.componentMarker) {
		f.replace(globalFilterState{generation: "off"})
		f.lastAttempt = ""
		return nil
	}
	if f.store == "" {
		return nil
	}
	v, e := filterpack.ReadIntent(f.store)
	if e != nil {
		f.refreshBindings()
		return e
	}
	if v.Mode == "off" {
		return filterpack.WithIntent(f.store, v.Revision, "off", "none", filterpack.Budget{}, func() error { f.replace(globalFilterState{generation: "off"}); return nil })
	}
	if v.Mode != "on" || v.Requested != v.Prepared {
		f.refreshBindings()
		return errors.New("selected global generation unavailable")
	}
	f.refreshBindings() // invalidate previous vendor choices before attempting a new generation
	if f.snapshot().generation == v.Requested {
		return nil
	}
	// A corrupt large generation is not reparsed every tick. Explicit off and
	// a new consent revision still take effect without this retry delay.
	if f.lastAttempt == v.Revision && time.Now().Before(f.retryAfter) {
		return errors.New("global filter update held for retry")
	}
	f.lastAttempt = v.Revision
	f.retryAfter = time.Now().Add(15 * time.Second)
	b, e := localFilterBudget(f.store, 0)
	if e != nil {
		return e
	}
	return f.activatePinned(v.Revision, v.Requested, b)
}
func (f *globalFilterController) run(ctx context.Context) {
	if f.store == "" {
		return
	}
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_ = f.refresh()
		}
	}
}

// Initial admission and reload share the same exact consent transaction. Keep
// metadata IO for device bindings outside the lock that publishes the pack.
func (f *globalFilterController) activatePinned(rev, gen string, b filterpack.Budget) error {
	err := filterpack.UseApproved(f.store, rev, gen, b, func(p *filterpack.Packed) error {
		live := &filterRuntime{store: f.store, inventoryDigest: f.inventoryDigest}
		live.setPackedBase(p, f.manual, gen)
		f.replace(globalFilterState{rules: live.policy(), generation: gen, live: live})
		return nil
	})
	if err == nil {
		f.refreshBindings()
	}
	return err
}

func (f *globalFilterController) startConsentCurrent(rev, gen string) bool {
	v, err := filterpack.ReadIntent(f.store)
	return err == nil && v.Mode == "on" && v.Revision == rev && v.Requested == gen && v.Prepared == gen
}
func (f *globalFilterController) refreshBindings() {
	s := f.snapshot()
	if s.live != nil {
		s.live.refreshDeviceBindings()
	}
}
