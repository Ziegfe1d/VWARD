package main

import (
	"context"
	"slices"
	"time"

	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// No mutation-capable lifecycle source is configured by the installed worker.
// The production narrow observer is separate and cannot supply an Apply. This private dependency can
// only be supplied by a Go caller; it is not read from flags, RCI, environment
// or a profile. Its positive implementation exists in tests only.
type lifecycleInventory struct {
	image     lc.State
	request   lc.Request
	collected time.Time
	pending   bool
}
type lifecycleSource interface {
	Inventory(context.Context) (lifecycleInventory, bool)
	ApplyFixture(context.Context, string) lc.Result
	RecoverFixture(context.Context) lc.Result
}

func lifecycleCycle(ctx context.Context, source lifecycleSource, working *ndm.Model, apply, legacy bool, now time.Time) lc.Result {
	hold := func(reason string) lc.Result { return lc.Result{State: "hold", Reason: reason} }
	if legacy {
		return hold("legacy_per_domain")
	}
	if source == nil {
		return hold("inventory_unavailable")
	}
	if working == nil || ctx.Err() != nil {
		return hold("running_unavailable")
	}
	in, ok := source.Inventory(ctx)
	if !ok {
		return hold("inventory_unavailable")
	}
	if in.request.Op == "portable-import" {
		return hold("explicit_import_only")
	}
	const life = 2 * time.Minute
	if in.collected.IsZero() || in.collected.After(now) || now.Sub(in.collected) > life {
		return hold("inventory_stale")
	}

	if in.pending {
		// In the unknown-ACK case running and saved must not be forced
		// equal. Recovery evaluates the exact private journal. It does
		// not dispatch until a verified matching checkpoint is found.
		if !in.image.Complete || !in.image.CatalogComplete || in.image.Generation == "" {
			return hold("incomplete_snapshot")
		}
		model, _, err := lc.Views(in.image)
		if err != nil || !sameLifecycleScope(model, working) {
			return hold("running_changed")
		}
		if !apply || ctx.Err() != nil {
			return hold("recovery_not_allowed")
		}
		return source.RecoverFixture(ctx)
	}

	model, why := lc.ValidateSnapshot(in.image)
	if why != "" {
		return hold(why)
	}
	if !sameLifecycleScope(model, working) {
		return hold("running_changed")
	}
	plan := lc.Preview(in.image, in.request)
	if plan.State != "planned" || !apply || ctx.Err() != nil {
		return plan
	}
	return source.ApplyFixture(ctx, plan.Seal)
}

// The normal refresh is narrow; at most compare those already-read fields
// if there is a separate complete inventory. Do not fetch a full config here.
func sameLifecycleScope(full, working *ndm.Model) bool {
	if full == nil || working == nil || !working.Read["groups"] || !working.Read["routes"] || !working.Read["doh"] ||
		len(full.Groups) != len(working.Groups) || len(full.Routes) != len(working.Routes) ||
		len(full.DoH) != len(working.DoH) || full.DNSFilterMayApply != working.DNSFilterMayApply {
		return false
	}
	for g, item := range full.Groups {
		actual := working.Groups[g]
		if actual == nil || !slices.Equal(item.Include, actual.Include) || !slices.Equal(item.Exclude, actual.Exclude) {
			return false
		}
	}
	for i, ref := range full.DoH {
		current := working.DoH[i]
		if ref.Domain != current.Domain || ref.URL != current.URL || ref.Iface != current.Iface {
			return false
		}
	}
	// The relative order of FQDN routes may carry policy semantics.
	return slices.Equal(full.Routes, working.Routes)
}
