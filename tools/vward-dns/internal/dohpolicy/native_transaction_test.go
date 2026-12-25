package dohpolicy

import (
	"context"
	"errors"
	"testing"
)

type changeFixture struct {
	current, old NativeView
	pending      NativePending
	calls        []string
	fail         string
	leaked, held bool
}

func (f *changeFixture) Read(_ context.Context, id Identity) (NativeView, NativePending, error) {
	f.calls = append(f.calls, "read")
	return f.current, f.pending, nil
}
func (f *changeFixture) Begin(_ context.Context, c NativeChange, p NativeView) (NativePending, error) {
	f.calls = append(f.calls, "begin")
	if f.current != p || f.pending.Token != "" {
		return NativePending{}, errors.New("changed")
	}
	f.old = p
	f.held = true
	f.pending = NativePending{Token: "durable", Before: p, Change: c}
	if f.fail == "guard-drift" {
		f.current.Foreign = "foreign-change"
	}
	return f.pending, nil
}
func (f *changeFixture) Write(_ context.Context, p NativePending) error {
	f.calls = append(f.calls, "write")
	if !f.held || f.pending != p {
		f.leaked = true
		return errors.New("no hold")
	}
	f.current.Route = p.Change.Target
	f.current.Running = "changed"
	f.current.Saved = "changed"
	f.current.Egress = p.Change.Egress
	switch f.fail {
	case "foreign":
		f.current.Foreign = "foreign-changed"
	case "unsaved":
		f.current.Saved = "old"
	case "lost":
		return errors.New("lost ack")
	case "bad-egress":
		f.current.Egress = "wrong"
	}
	return nil
}
func (f *changeFixture) Finish(_ context.Context, p NativePending, v NativeView) error {
	f.calls = append(f.calls, "finish")
	if f.current != v || !f.held || f.pending != p {
		return errors.New("changed")
	}
	if f.fail == "finish" {
		return errors.New("ack uncertain")
	}
	f.held = false
	f.pending = NativePending{}
	return nil
}
func (f *changeFixture) Restore(_ context.Context, p NativePending) error {
	f.calls = append(f.calls, "restore")
	if !f.held || f.pending != p || f.current.Foreign != p.Before.Foreign {
		return errors.New("ambiguous")
	}
	f.current = p.Before
	return nil // guard and journal retained; restore is not a permission to release traffic
}
func TestNativeControlledTransactions(t *testing.T) {
	id := Identity{"test", "full-scope", 1}
	for _, target := range []Route{VPN, Provider} {
		mode := ForceVPN
		before := Provider
		if target == Provider {
			mode = ForceProvider
			before = VPN
		}
		view := NativeView{Identity: id, Route: before, Egress: "before", Running: "old", Saved: "old", Foreign: "same", PathVerified: true, Owned: true, ScopeComplete: true, ProviderPermitted: true, RecoveryGuard: true}
		c := NativeChange{Identity: id, Mode: mode, Target: target, Egress: "after", Failures: 3}
		for _, errMode := range []string{"", "lost", "unsaved", "foreign", "bad-egress", "finish", "guard-drift"} {
			t.Run(string(target)+"/"+errMode, func(t *testing.T) {
				f := &changeFixture{current: view, fail: errMode}
				got := TryNativeChange(context.Background(), c, f)
				if f.leaked {
					t.Fatal("write without guard")
				}
				if errMode == "guard-drift" {
					for _, call := range f.calls {
						if call == "write" {
							t.Fatal("guard readback ignored")
						}
					}
				}
				if errMode == "" {
					if got.Route != target || f.held || f.pending.Token != "" || f.current.Route != target {
						t.Fatal(got, f)
					}
				} else {
					if got.Route != WaitRoute || !f.held || f.pending.Token == "" {
						t.Fatal(got, f)
					}
					// New controller must detect outstanding native transaction even if
					// previous process lost its memory. No blind write or finish.
					n := len(f.calls)
					got = TryNativeChange(context.Background(), c, f)
					if got.Route != WaitRoute || len(f.calls) != n+1 || f.calls[n] != "read" {
						t.Fatal("restart retried", got, f.calls)
					}
				}
			})
		}
		for _, s := range []string{"no-path", "no-guard", "no-owner", "wrong-service", "no-save", "too-early", "wait", "unproven-auto", "no-provider"} {
			t.Run(string(target)+"/"+s, func(t *testing.T) {
				v, r := view, c
				switch s {
				case "no-path":
					v.PathVerified = false
				case "no-guard":
					v.RecoveryGuard = false
				case "no-owner":
					v.Owned = false
				case "wrong-service":
					v.Service = "other"
				case "no-save":
					v.Saved = "different"
				case "too-early":
					r.Failures = 2
				case "wait":
					r.Mode = Wait
				case "unproven-auto":
					r.Mode = Auto
				case "no-provider":
					v.ProviderPermitted = false
					if target != Provider {
						return
					}
				}
				f := &changeFixture{current: v}
				got := TryNativeChange(context.Background(), r, f)
				if got.Route != WaitRoute || len(f.calls) > 1 {
					t.Fatal("write without proof", got, f.calls)
				}
			})
		}
	}
}

func TestNativeCrossAutoReturnRecovery(t *testing.T) {
	id := Identity{"test", "full-scope", 1}
	proof := func(route Route, egress string) Proof {
		return Proof{Identity: id, Route: route, Egress: egress, Owned: true, Live: true, IPv4: true, IPv6: true, CacheGuard: true, ProviderPermitted: true}
	}
	for _, target := range []Route{VPN, Provider} {
		for _, mode := range []Mode{Auto, ForceVPN, ForceProvider} {
			if mode == ForceVPN && target != VPN || mode == ForceProvider && target != Provider {
				continue
			}
			t.Run(string(target)+"/"+string(mode), func(t *testing.T) {
				original := NativeView{Identity: id, Route: DoH, Egress: "doh-exit", Running: "old", Saved: "old", Foreign: "same", PathVerified: true, Owned: true, ScopeComplete: true, ProviderPermitted: true, RecoveryGuard: true}
				c := NativeChange{Identity: id, Mode: mode, Origin: Origin{Proof: proof(target, "ordinary-exit"), Source: BeforeDoH}, Target: target, Egress: "ordinary-exit", Failures: 3}
				ret := NativeChange{Identity: id, Mode: mode, Target: DoH, Egress: original.Egress, ReturnTo: proof(DoH, original.Egress), Successes: 3}
				f := &changeFixture{current: original}
				if result := TryNativeChange(context.Background(), c, f); result.Route != target {
					t.Fatal(result)
				}
				if result := TryNativeChange(context.Background(), ret, f); result.Route != DoH {
					t.Fatal(result)
				}
				// Fail while leaving original selected DoH: compensate under guard,
				// new process sees journal, insufficient fresh successes cannot release.
				f = &changeFixture{current: original, fail: "lost"}
				if result := TryNativeChange(context.Background(), c, f); result.Reason != "native_restored_guard_held" || !f.held {
					t.Fatal(result)
				}
				f.fail = ""
				ret.Successes = 2
				if result := ResumeNativeRecovery(context.Background(), ret, f); result.Route != WaitRoute || !f.held {
					t.Fatal(result)
				}
				alien := ret
				alien.Service = "other"
				alien.Successes = 3
				if result := ResumeNativeRecovery(context.Background(), alien, f); result.Route != WaitRoute || !f.held {
					t.Fatal(result)
				}
				ret.Successes = 3
				if result := ResumeNativeRecovery(context.Background(), ret, f); result.Route != DoH || f.held || f.pending.Token != "" || f.current != original {
					t.Fatal(result, f)
				}
				if mode == Auto {
					for _, kind := range []string{"post-fallback", "other-service", "mixed", "stale"} {
						bad := c
						switch kind {
						case "post-fallback":
							bad.Origin.Source = FromFallback
						case "other-service":
							bad.Origin.Service = "different"
						case "mixed":
							bad.Origin.Mixed = true
						case "stale":
							bad.Origin.Generation++
						}
						f = &changeFixture{current: original}
						if result := TryNativeChange(context.Background(), bad, f); result.Route != WaitRoute || len(f.calls) > 0 {
							t.Fatal(kind, result)
						}
					}
				}
			})
		}
	}
}
