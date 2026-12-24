package dohpolicy

import "context"

// NativeView is returned only by an independent data-path/configuration adapter.
// Running and Saved are canonical native configuration image digests (not
// command ACKs). Foreign covers everything outside this exact service.
// RecoveryGuard means this backend can continuously restrict all packets and
// cached IPv4/IPv6 flows for this scope across command/process failure, without
// touching other services. An observed bound DNS socket never proves these.
type NativeView struct {
	Identity
	Route                                                                Route
	Egress, Running, Saved, Foreign                                      string
	PathVerified, Owned, ScopeComplete, ProviderPermitted, RecoveryGuard bool
}

type NativeChange struct {
	Identity
	Mode                Mode
	Origin              Origin
	Target              Route
	Egress              string
	Failures, Successes int
	ReturnTo            Proof
}

type NativePending struct {
	Token  string // opaque native ownership/CAS receipt; persists independently of controller
	Before NativeView
	Change NativeChange
}

// NativeBackend is a contract, not evidence that a firmware implements it.
// Begin must recheck the complete preimage and persist recovery before
// acquiring a scope-specific guard. For explicit ISP after three failures a
// guard may allow both approved exits; for VPN/return it must prohibit any
// unapproved exit. Write never changes the guard. Read obtains complete
// running, saved and packet readbacks separately, including exact guard identity.
// Finish atomically validates that readback before releasing guard and retiring
// the transaction. Restore compensates only its verified own delta under
// the still-present guard; never overwrites a foreign mutation. On error
// or crash the guard/journal cannot disappear. Read detects pending work in
// a fresh process. Context bounds must be honored by the actual adapter.
type NativeBackend interface {
	Read(context.Context, Identity) (NativeView, NativePending, error)
	Begin(context.Context, NativeChange, NativeView) (NativePending, error)
	Write(context.Context, NativePending) error
	Finish(context.Context, NativePending, NativeView) error
	Restore(context.Context, NativePending) error
}

type NativeOutcome struct {
	Route  Route
	Reason string
}

func (c NativeChange) allowed() bool {
	if c.Service == "" || c.Scope == "" || c.Generation == 0 || c.Egress == "" {
		return false
	}
	if c.Target == DoH {
		return c.Successes >= 3 && c.ReturnTo.matches(c.Identity, DoH) && c.Egress == c.ReturnTo.Egress
	}
	if c.Failures < 3 {
		return false
	}
	switch c.Mode {
	case ForceVPN:
		return c.Target == VPN
	case ForceProvider:
		return c.Target == Provider
	case Auto:
		return c.Origin.Source == BeforeDoH && !c.Origin.Mixed &&
			(c.Target == VPN || c.Target == Provider) && c.Origin.matches(c.Identity, c.Target) && c.Origin.Egress == c.Egress &&
			(c.Target != Provider || c.Origin.ProviderPermitted)
	}
	return false
}
func (v NativeView) valid(c NativeChange) bool {
	return v.Identity == c.Identity && (v.Route == VPN || v.Route == Provider || v.Route == DoH) && v.Egress != "" &&
		v.Running != "" && v.Running == v.Saved && v.Foreign != "" && v.PathVerified && v.Owned && v.ScopeComplete && v.RecoveryGuard &&
		(c.Target != Provider || v.ProviderPermitted)
}

// TryNativeChange is deliberately called with no backend by the stock front
// on an admitted opposite-exit request. It can only HOLD; DNS health, a CLI
// route row, and user mode selection cannot instantiate native capability.
// A future audited adapter can execute exactly this bounded contract.
func TryNativeChange(ctx context.Context, c NativeChange, b NativeBackend) NativeOutcome {
	hold := func(reason string) NativeOutcome { return NativeOutcome{WaitRoute, reason} }
	if !c.allowed() {
		return hold("native_change_not_authorized")
	}
	if b == nil {
		return hold("native_client_guard_unverified")
	}
	pre, pending, err := b.Read(ctx, c.Identity)
	if err != nil || ctx.Err() != nil {
		return hold("native_readback_unverified")
	}
	if pending.Token != "" {
		return hold("native_recovery_pending")
	}
	if !pre.valid(c) {
		return hold("native_preimage_or_guard_unverified")
	}
	if pre.Route == c.Target && pre.Egress == c.Egress {
		return NativeOutcome{c.Target, ""}
	}
	tx, err := b.Begin(ctx, c, pre)
	if err != nil || tx.Token == "" || tx.Before != pre || tx.Change != c || ctx.Err() != nil {
		return hold("native_begin_unverified")
	}
	// Verify the independently observed guarded preimage after Begin and
	// before the first native write. An ACK for guard installation is not proof.
	guarded, active, readErr := b.Read(ctx, c.Identity)
	if readErr != nil || active != tx || guarded != pre || ctx.Err() != nil {
		return hold("native_recovery_pending")
	}
	err = b.Write(ctx, tx)
	post, owner, readErr := b.Read(ctx, c.Identity)
	if readErr != nil || owner != tx || ctx.Err() != nil {
		return hold("native_recovery_pending")
	}
	if err != nil || !post.valid(c) || post.Foreign != pre.Foreign || post.Route != c.Target || post.Egress != c.Egress {
		// Restore cannot remove its guard or journal. In particular failure while
		// switching to VPN never silently reauthorizes the old provider route.
		if post.Identity != c.Identity || post.Foreign != pre.Foreign || !post.RecoveryGuard {
			return hold("native_recovery_pending")
		}
		if b.Restore(ctx, tx) != nil {
			return hold("native_recovery_pending")
		}
		restored, p, err := b.Read(ctx, c.Identity)
		if err != nil || p != tx || restored != pre {
			return hold("native_recovery_pending")
		}
		return hold("native_restored_guard_held")
	}
	if b.Finish(ctx, tx, post) != nil {
		return hold("native_commit_unverified")
	}
	// Independent post-release observation. No rollback based solely on a lost
	// commit ACK; recover only via the backend's persisted owner receipt.
	after, p, err := b.Read(ctx, c.Identity)
	if err != nil || p.Token != "" || after != post || ctx.Err() != nil {
		return hold("native_commit_unverified")
	}
	return NativeOutcome{c.Target, ""}
}

// ResumeNativeRecovery is the only recovery entry after loss of the controller.
// It cannot apply a new fallback, replay an old write, or infer permission
// from having a journal. With a matching independently held transaction it
// may restore its exact preimage; guard/journal remain until fresh proof of
// the original DoH service and three successes allow release. If recovery is
// for an ordinary preimage, a new audited decision is needed; do not guess.
func ResumeNativeRecovery(ctx context.Context, c NativeChange, b NativeBackend) NativeOutcome {
	hold := func(reason string) NativeOutcome { return NativeOutcome{WaitRoute, reason} }
	if b == nil || c.Service == "" || c.Scope == "" || c.Generation == 0 {
		return hold("native_client_guard_unverified")
	}
	current, p, err := b.Read(ctx, c.Identity)
	if err != nil || ctx.Err() != nil || p.Token == "" || p.Before.Identity != c.Identity || p.Change.Identity != c.Identity ||
		current.Identity != c.Identity || current.Foreign == "" || current.Foreign != p.Before.Foreign || !current.Owned || !current.ScopeComplete || !current.RecoveryGuard {
		return hold("native_recovery_pending")
	}
	if current != p.Before {
		if b.Restore(ctx, p) != nil {
			return hold("native_recovery_pending")
		}
		current, observed, err := b.Read(ctx, c.Identity)
		if err != nil || observed != p || current != p.Before {
			return hold("native_recovery_pending")
		}
	}
	if c.Target != DoH || !c.allowed() || p.Before.Route != DoH || p.Before.Egress != c.Egress || !p.Before.valid(c) {
		return hold("native_restored_guard_held")
	}
	if ctx.Err() != nil || b.Finish(ctx, p, p.Before) != nil {
		return hold("native_commit_unverified")
	}
	after, other, err := b.Read(ctx, c.Identity)
	if err != nil || other.Token != "" || after != p.Before || ctx.Err() != nil {
		return hold("native_commit_unverified")
	}
	return NativeOutcome{DoH, ""}
}
