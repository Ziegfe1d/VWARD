package filtercmd

import (
	"context"
	"errors"
	"fmt"
	"net/netip"
	"strings"
	"time"
)

// scopedBackend deliberately exposes only a single scoped DNS rule. Its
// implementation must establish running, live and startup observations and
// hold the shared administration/route-change lock throughout the operation.
type scopedBackend interface {
	observe(context.Context, filterBinding) (bindingViews, error)
	set(context.Context, filterBinding, bool) error
	prove(context.Context, filterBinding, bool) error
}

type bindingViews struct{ running, live, startup ruleState }

type ruleState uint8

const (
	missingRule ruleState = iota
	ownedRule
	foreignRule
)

type filterBinding struct {
	Domain   string
	Endpoint netip.AddrPort
	Proof    netip.Addr
}

type bindingJournal interface {
	remember(filterBinding) error
	clear() error
}

func (b filterBinding) validate() error {
	// Initial native verification is intentionally restricted to an isolated
	// reserved namespace and benchmark addresses. No household DNS is eligible.
	if b.Domain != hostname(b.Domain) || !validName(b.Domain) ||
		!strings.HasSuffix(b.Domain, ".vward-filter.test") ||
		b.Endpoint.Addr() != loopback || b.Endpoint.Port() < 1024 ||
		!netip.MustParsePrefix("198.18.0.0/15").Contains(b.Proof) {
		return errors.New("unsafe filter binding scope, endpoint or proof")
	}
	return nil
}

func (b filterBinding) rule() string { return "ip name-server " + b.Endpoint.String() + " " + b.Domain }

func restoreBinding(ctx context.Context, d scopedBackend, j bindingJournal, rule filterBinding) error {
	if err := rule.validate(); err != nil {
		return err
	}
	view, err := d.observe(ctx, rule)
	if err != nil {
		return err
	}
	if view.running == foreignRule || view.live == foreignRule || view.startup != missingRule {
		return errors.New("scope conflict or persisted record; recovery retained")
	}
	if view.running == ownedRule || view.live == ownedRule {
		_ = d.set(ctx, rule, false) // A lost reply is not proof of failure.
	}
	view, err = d.observe(ctx, rule)
	if err != nil {
		return err
	}
	if view != (bindingViews{}) {
		return errors.New("rollback not confirmed")
	}
	return j.clear()
}

func trialBinding(ctx context.Context, d scopedBackend, j bindingJournal, rule filterBinding) (err error) {
	if err = rule.validate(); err != nil {
		return err
	}
	before, err := d.observe(ctx, rule)
	if err != nil {
		return err
	}
	if before != (bindingViews{}) {
		return errors.New("scope already configured")
	}
	if err = d.prove(ctx, rule, false); err != nil {
		return fmt.Errorf("local proof failed: %w", err)
	}
	// Refresh after probing: no DNS command may use a stale snapshot.
	view, err := d.observe(ctx, rule)
	if err != nil {
		return err
	}
	if view != before {
		return errors.New("scope changed during preflight")
	}
	if err = j.remember(rule); err != nil {
		return err
	}
	observed := false
	defer func() {
		if !observed {
			err = errors.Join(err, errors.New("write outcome unknown: recovery retained"))
			return
		}
		cleanup, cancel := context.WithTimeout(context.Background(), 20*time.Second)
		defer cancel()
		if cleanupErr := restoreBinding(cleanup, d, j, rule); cleanupErr != nil {
			err = errors.Join(err, fmt.Errorf("manual recovery required: %w", cleanupErr))
		}
	}()
	_ = d.set(ctx, rule, true)
	view, err = d.observe(ctx, rule)
	if err != nil {
		return err
	}
	observed = view.running == ownedRule || view.live == ownedRule
	if view != (bindingViews{running: ownedRule, live: ownedRule, startup: missingRule}) {
		return errors.New("binding not confirmed in both running and live state")
	}
	if err = d.prove(ctx, rule, true); err != nil {
		return fmt.Errorf("forwarded proof failed: %w", err)
	}
	return nil
}
