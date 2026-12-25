package main

import (
	"context"
	"errors"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"io"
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
	mu                  sync.RWMutex
	state               globalFilterState
	store               string
	inventoryDigest     string
	manual              *dnsfilter.Policy
	updateMu            sync.Mutex
	lastAttempt         string
	retryAfter          time.Time
	componentMarker     string
	stockOptional       bool
	previewReadOnly     bool
	guardDir, guardMode string // independent local continuity receipt, serialized by updateMu
	guardRetry          time.Time
	refreshFailed       bool // guarded by mu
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
	guardDir := ""
	if store == frontFilterStore {
		guardDir = frontStateDir
	}
	return newStockFrontFilterAt(store, guardDir)
}

const stockFilterGuard = "filter-required.v1"

func newStockFrontFilterAt(store, guardDir string) *globalFilterController {
	return newStockFrontFilterAtMode(store, guardDir, false)
}
func newStockFrontFilterAtMode(store, guardDir string, previewReadOnly bool) *globalFilterController {
	f := &globalFilterController{guardDir: guardDir, previewReadOnly: previewReadOnly, state: globalFilterState{generation: "off"}, store: store, componentMarker: nativeMarkerForStore(store), stockOptional: true}
	if guardDir != "" {
		r, n, e := filterpack.PrivateInput(guardDir, stockFilterGuard, 4)
		switch {
		case e == nil:
			b, err := io.ReadAll(io.LimitReader(r, 5))
			r.Close()
			if err == nil && len(b) == n && string(b) == "off\n" {
				f.guardMode = "off"
			} else {
				f.guardMode = "unknown"
				if err == nil && len(b) == n && string(b) == "on\n" {
					f.guardMode = "on"
				}
				f.state.generation = "hold"
			}
		case !os.IsNotExist(e):
			f.guardMode = "unknown"
			f.state.generation = "hold"
		}
	}

	// With no filter enrollment routing is independent. A verified positive
	// intent whose exact generation is missing holds this listener, not Keenetic DNS.
	_ = f.refresh()
	return f
}

// Never creates a firmware profile. The content is only the last operator
// mode, not a DNS permission or generation. Write once per observed mode
// transition, retaining the registered listener's conservative state on error.
func (f *globalFilterController) rememberMode(mode string) error {
	if f.guardDir == "" || f.guardMode == mode {
		return nil
	}
	if f.previewReadOnly {
		f.guardMode = mode
		return nil
	}
	if time.Now().Before(f.guardRetry) {
		return errors.New("filter continuity write pending")
	}
	if e := frontAtomic(f.guardDir, stockFilterGuard, []byte(mode+"\n")); e != nil {
		f.guardRetry = time.Now().Add(15 * time.Second)
		return e
	}
	f.guardMode = mode
	f.guardRetry = time.Time{}
	return nil
}
func (f *globalFilterController) requirePolicy() {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.state.rules == nil {
		f.state.generation = "hold"
	}
}

func (f *globalFilterController) stockReason() string {
	f.mu.RLock()
	defer f.mu.RUnlock()
	if f.state.generation == "hold" {
		return "filter_required_generation_unavailable"
	}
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
		if _, err := os.Lstat(f.store); os.IsNotExist(err) && f.snapshot().generation == "off" && f.guardMode != "on" && f.guardMode != "unknown" {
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
		if f.stockOptional && (f.guardMode == "on" || f.guardMode == "unknown") {
			f.requirePolicy()
		}
		f.refreshBindings()
		return e
	}
	if f.stockOptional && v.Mode == "on" {
		// Observed positive owner intent is not optional. Until UseApproved
		// publishes its exact index, never forward unchecked traffic. Retain
		// an already verified in-memory policy throughout a failed update.
		f.requirePolicy()
		if e = f.rememberMode("on"); e != nil {
			return e
		}
	}
	if v.Mode == "off" {
		if f.stockOptional && v.Revision == "none" && (f.snapshot().generation != "off" || f.guardMode == "on" || f.guardMode == "unknown") {
			f.requirePolicy()
			return errors.New("missing filter intent is not an explicit disable")
		}
		err := filterpack.WithIntent(f.store, v.Revision, "off", "none", filterpack.Budget{}, func() error { f.replace(globalFilterState{generation: "off"}); return nil })
		if err == nil && f.stockOptional && v.Revision != "none" {
			return f.rememberMode("off")
		}
		return err
	}
	if v.Mode != "on" || (!f.stockOptional && v.Requested != v.Prepared) {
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
	use := filterpack.UseApproved
	if f.stockOptional {
		use = filterpack.ResumeStockApproved
	}
	err := use(f.store, rev, gen, b, func(p *filterpack.Packed) error {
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
