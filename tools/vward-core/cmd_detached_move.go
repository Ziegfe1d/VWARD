package main

import (
	"context"
	"fmt"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/listops"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"slices"
	"strings"
)

func detachedOverlap(a, b string) bool {
	return a != "" && b != "" && (a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a))
}

// A detached transfer changes list contents only: both objects have no native
// references or routes; neither is selected/managed locally. No client route
// or actual forwarding receipt is claimed or altered. All ambiguous overlaps
// and exclusions are refused; the operation refers to one exact include.
func detachedMovePlan(m *ndm.Model, op listops.Op) (bool, error) {
	if m == nil || !lc.ValidHost(op.Domain) || strings.EqualFold(op.Group, op.Src) {
		return false, fmt.Errorf("invalid_move")
	}
	for _, g := range []string{op.Src, op.Group} {
		if _, e := detachedListPlan(m, listops.Op{Kind: "remove", Group: g, Domain: op.Domain}); e != nil {
			return false, e
		}
	}
	source, dest := m.Groups[op.Src], m.Groups[op.Group]
	for n, g := range m.Groups {
		if g == nil || len(g.Other) != 0 {
			return false, fmt.Errorf("unknown_group_statements")
		}
		seen := map[string]bool{}
		for _, d := range g.Include {
			if !lc.ValidHost(d) || seen[d] {
				return false, fmt.Errorf("invalid_or_duplicate_member")
			}
			seen[d] = true
			if detachedOverlap(d, op.Domain) && !((n == op.Src || n == op.Group) && d == op.Domain) {
				return false, fmt.Errorf("shared_or_parent_membership")
			}
		}
		for _, d := range g.Exclude {
			if !lc.ValidHost(d) || seen[d] {
				return false, fmt.Errorf("invalid_or_duplicate_member")
			}
			seen[d] = true
			if detachedOverlap(d, op.Domain) {
				return false, fmt.Errorf("overlapping_exclusion")
			}
		}
	}
	for _, d := range m.DoH {
		if detachedOverlap(d.Domain, op.Domain) {
			return false, fmt.Errorf("native_dns_reference")
		}
	}
	for _, d := range m.NameServers {
		if detachedOverlap(d.Domain, op.Domain) {
			return false, fmt.Errorf("native_dns_reference")
		}
	}
	if !slices.Contains(source.Include, op.Domain) {
		if slices.Contains(dest.Include, op.Domain) {
			return true, nil
		}
		return false, fmt.Errorf("exact_source_member_missing")
	}
	return false, nil
}

// Two independently persisted transactions. The source CAS uses the exact
// verified destination post-image, not a stale request. If any save/ACK is
// uncertain the existing journal blocks additional writes; never roll back a
// proven destination after an uncertain source removal (last copy risk).
func runDetachedMove(ctx context.Context, b detachedListBackend, j *journal.Journal, op listops.Op, local func(string) error) *listops.Result {
	out := &listops.Result{}
	finish := func(state, why string) *listops.Result { out.State = state; out.Why = why; return out }
	allowed := func(_ string) error {
		if e := local(op.Src); e != nil {
			return e
		}
		return local(op.Group)
	}
	if j.Gate() != nil {
		return finish("blocked", "journal_blocked")
	}
	if allowed("") != nil {
		return finish("refused", "local_reference_unverified")
	}
	raw, before, e := b.Snapshot(ctx)
	out.Reads++
	if e != nil {
		return finish("refused", "native_inventory_unverified")
	}
	done, e := detachedMovePlan(before, op)
	if e != nil {
		return finish("refused", e.Error())
	}
	if done {
		return finish("unchanged", "")
	}
	targetOp := listops.Op{Kind: "add", Group: op.Group, Domain: op.Domain}
	p := runDetachedListCAS(ctx, b, j, targetOp, allowed, raw)
	out.Op = p.Op
	out.Reads += p.Reads
	out.Batches += p.Batches
	out.Steps = append(out.Steps, p.Steps...)
	if p.State != "changed" && p.State != "unchanged" {
		return finish(p.State, "destination_not_confirmed: "+p.Why)
	}
	// The two groups and all other state must still match before source removal.
	next, post, e := b.Snapshot(ctx)
	out.Reads++
	expected := before.Clone()
	_ = expected.Apply("object-group fqdn " + op.Group + " include " + op.Domain)
	if e != nil || post == nil || !sameLifecycleScope(expected, post) || expected.Fingerprint("group:"+op.Group) != post.Fingerprint("group:"+op.Group) || detachedOutside(next, op.Group) != detachedOutside(raw, op.Group) || allowed("") != nil {
		return finish("refused", "destination_saved_source_held")
	}
	done, e = detachedMovePlan(post, op)
	if e != nil || done {
		return finish("refused", "destination_saved_source_changed")
	}
	p = runDetachedListCAS(ctx, b, j, listops.Op{Kind: "remove", Group: op.Src, Domain: op.Domain}, allowed, next)
	out.Op = p.Op
	out.Reads += p.Reads
	out.Batches += p.Batches
	out.Steps = append(out.Steps, p.Steps...)
	if p.State != "changed" {
		return finish(p.State, "destination_saved_source_unconfirmed: "+p.Why)
	}
	return finish("changed", "")
}
