package main

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"vward/internal/nativecapacity"
	"vward/internal/servicecatalog"
)

const autoSoftLimit = 270
const autoMaxGroups = 32
const autoPruneBatch = 4

func autoNumber(id, base string) int {
	if strings.EqualFold(id, base) {
		return 1
	}
	if !strings.HasPrefix(strings.ToLower(id), strings.ToLower(base)+"_") {
		return 0
	}
	s := id[len(base)+1:]
	n, e := strconv.Atoi(s)
	if e != nil || n < 2 || n > autoMaxGroups || strconv.Itoa(n) != s {
		return 0
	}
	return n
}
func autoID(base string, n int) string {
	if n == 1 {
		return base
	}
	return base + "_" + strconv.Itoa(n)
}
func autoGuarded(g *fqdnList) bool { return g.References || g.RouteControls }

func usableAuto(g *fqdnList, base, tun string) bool {
	if g == nil || !safeGroup(g.ID) || autoNumber(g.ID, base) == 0 || autoGuarded(g) || !strings.EqualFold(g.Target, tun) || !strings.EqualFold(g.RouteArgs, tun+" auto") {
		return false
	}
	n := len(g.Includes) + len(g.Excludes)
	if n > nativeListLimit {
		return false
	}
	if n < 2 {
		return true
	}
	// Preserve exact duplicate detection across include/exclude and native
	// serialization order, but use a fixed-size stack copy instead of two
	// allocated slices and a growing map. Never mutate the readback snapshot.
	var members [nativeListLimit]string
	copy(members[:], g.Includes)
	copy(members[len(g.Includes):], g.Excludes)
	entries := members[:n]
	slices.Sort(entries)
	for i := 1; i < n; i++ {
		if entries[i-1] == entries[i] {
			return false
		}
	}
	return true
}
func autoHost(d string) bool {
	if _, ip := nativeItemPrefix(d); ip {
		return false
	}
	return validHost(d) && !covers(d, "ru") && !covers(d, "xn--p1ai") && !covers(d, "local") && !covers(d, "lan") && !covers(d, "localhost")
}

type autoChoice struct {
	dest, source string
	fallback     bool
}

// Keep service policy selection shared by preflight and final verification.
func autoServiceTarget(m map[string]*fqdnList, svc, tun, d string) (*fqdnList, bool) {
	var target *fqdnList
	matches := 0
	protected := false
	if svc != "" {
		for _, g := range m {
			if listService(g) != svc {
				continue
			}
			matches++
			if !strings.EqualFold(g.Target, tun) || autoGuarded(g) || !safeGroup(g.ID) || overlapsExcluded(g, d) {
				protected = true
				continue
			}
			target = g
		}
		if protected {
			return nil, true
		}
		if matches != 1 || target == nil || len(target.Includes)+len(target.Excludes) >= nativeListLimit && !slices.Contains(target.Includes, d) {
			target = nil
		}
	}
	return target, false
}

func chooseAuto(m map[string]*fqdnList, base, tun, d string) autoChoice {
	if !autoHost(d) || !safeGroup(base) || !safeGroup(tun) {
		return autoChoice{}
	}
	target, protected := autoServiceTarget(m, servicecatalog.Host(d), tun, d)
	if protected {
		return autoChoice{}
	}
	source := ""
	for _, g := range m {
		if overlapsExcluded(g, d) {
			return autoChoice{}
		}
		for _, v := range g.Includes {
			if _, ip := nativeItemPrefix(v); ip {
				continue
			}
			if !covers(d, v) && !covers(v, d) {
				continue
			}
			if v == d && target != nil && usableAuto(g, base, tun) {
				if source != "" {
					return autoChoice{}
				}
				source = g.ID
				continue
			}
			if v == d && target != nil && g.ID == target.ID {
				continue
			}
			return autoChoice{}
		}
	}
	if target != nil {
		if slices.Contains(target.Includes, d) && source == "" {
			return autoChoice{}
		}
		return autoChoice{dest: target.ID, source: source}
	}
	// No matching service or multiple VPN aliases: only fresh domains may fall back.
	return autoChoice{fallback: true}
}
func applyAutoDomain(ctx context.Context, call ndmCall, base, tun, d string, book *autoSeenBook, now time.Time, permit func() bool, expectedMove ...autoChoice) (string, error) {
	return applyAutoDomainReadback(ctx, call, base, tun, d, book, now, permit, nil, expectedMove...)
}

// Publish only confirmed parsed readback, not a preliminary snapshot. The
// caller still owns nativeListTxn.finish and must discard output on error.
func applyAutoDomainReadback(ctx context.Context, call ndmCall, base, tun, d string, book *autoSeenBook, now time.Time, permit func() bool, verified *map[string]*fqdnList, expectedMove ...autoChoice) (string, error) {
	if verified != nil {
		*verified = nil
	}
	d = strings.TrimSuffix(strings.ToLower(d), ".")
	if !autoHost(d) || !safeGroup(base) || !safeGroup(tun) || permit == nil || !permit() {
		return "", nil
	}
	m, rawBytes, e := readNativeListsMeasured(ctx, call)
	if e != nil {
		return "", e
	}
	if book != nil {
		book.sync(m, base, tun, now)
	}
	plan := chooseAuto(m, base, tun, d)
	// A move skips probes only because the exact source already carries VPN
	// policy. A stale cached source may not turn into an unprobed fresh add.
	if len(expectedMove) > 0 && expectedMove[0].source != "" &&
		(plan.source != expectedMove[0].source || plan.dest != expectedMove[0].dest) {
		return "", nil
	}
	if !plan.fallback && plan.dest == "" {
		return "", nil
	}
	// Reserve before pruning/creating groups or adding a destination. A
	// duplicate transfer with an existing destination can still shrink.
	if dest := lookupFQDN(m, plan.dest); plan.fallback || dest == nil || !slices.Contains(dest.Includes, d) {
		if e := nativecapacity.GrowthAllowed(rawBytes); e != nil {
			return "", e
		}
	}
	changed := false
	save := func() error {
		if !changed {
			return nil
		}
		if !permit() || ctx.Err() != nil {
			return errors.New("VPN/состояние изменилось перед сохранением")
		}
		_, err := call(ctx, "system configuration save")
		return err
	}
	mutate := func(s string) (map[string]*fqdnList, error) {
		if !permit() || ctx.Err() != nil {
			return nil, errors.New("VPN/состояние изменилось")
		}
		_, err := call(ctx, s)
		if err != nil {
			return nil, err
		}
		n, err := readNativeLists(ctx, call)
		if err != nil {
			return nil, err
		}
		return n, nil
	}
	// Auto list threshold uses include+exclude count. Prune at most four exact
	// stale, readable VWARD entries per transaction, and only when capacity needed.
	if plan.fallback {
		if !usableAuto(lookupFQDN(m, base), base, tun) {
			return "", errors.New("основной Auto-список не подтверждён")
		}
		for n := 1; n <= autoMaxGroups; n++ {
			g := lookupFQDN(m, autoID(base, n))
			if !usableAuto(g, base, tun) {
				continue
			}
			if len(g.Includes)+len(g.Excludes) < autoSoftLimit {
				plan.dest = g.ID
				break
			}
			removed := 0
			if book != nil {
				for _, v := range append([]string{}, g.Includes...) {
					if removed >= autoPruneBatch || len(g.Includes)+len(g.Excludes) < autoSoftLimit || !autoHost(v) || overlapsExcluded(g, v) || !book.stale(v, now, g.ID) {
						continue
					}
					before := g.RouteArgs
					next, err := mutate("no object-group fqdn " + g.ID + " include " + v)
					if err != nil {
						// A lost ACK can mean the entry was removed. Do not retain
						// the old receipt for an unknown future reincarnation.
						book.forget(v)
						return "", err
					}
					post := lookupFQDN(next, g.ID)
					if !usableAuto(post, base, tun) || post.RouteArgs != before || slices.Contains(post.Includes, v) {
						book.forget(v)
						return "", errors.New("удаление Auto не подтверждено")
					}
					changed = true
					removed++
					m = next
					g = post
					// A DNS query observed while the command was in flight protects the entry.
					if !book.stale(v, time.Now(), g.ID) {
						next, err = mutate("object-group fqdn " + g.ID + " include " + v)
						if err != nil {
							book.forget(v)
							return "", err
						}
						post = lookupFQDN(next, g.ID)
						if !usableAuto(post, base, tun) || post.RouteArgs != before || !slices.Contains(post.Includes, v) {
							book.forget(v)
							return "", errors.New("восстановление активного Auto не подтверждено")
						}
						m = next
						g = post
					} else {
						book.forget(v)
					}
				}
			}
			if len(g.Includes)+len(g.Excludes) < autoSoftLimit || removed > 0 && len(g.Includes)+len(g.Excludes) < nativeListLimit {
				plan.dest = g.ID
				break
			}
		}
		if plan.dest == "" {
			// Do not repair a partial/unrouted existing group or choose a conflicting ID.
			// Preserve the user's explicit configured base route if it was changed.
			if !usableAuto(lookupFQDN(m, base), base, tun) {
				return "", errors.New("основной Auto-список не подтверждён")
			}
			for n := 2; n <= autoMaxGroups; n++ {
				id := autoID(base, n)
				if !safeGroup(id) {
					return "", errors.New("неверный ID Auto")
				}
				if existing := lookupFQDN(m, id); existing != nil {
					if !usableAuto(existing, base, tun) {
						return "", errors.New("дополнительный Auto-список не подтверждён")
					}
					continue
				}
				next, err := mutate("object-group fqdn " + id)
				if err != nil {
					return "", err
				}
				post := lookupFQDN(next, id)
				if post == nil || post.RouteArgs != "" || autoGuarded(post) || len(post.Includes)+len(post.Excludes) != 0 {
					return "", errors.New("создание Auto не подтверждено")
				}
				next, err = mutate("dns-proxy route object-group " + id + " " + tun + " auto")
				if err != nil {
					return "", err
				}
				post = lookupFQDN(next, id)
				if !usableAuto(post, base, tun) || len(post.Includes)+len(post.Excludes) != 0 {
					return "", errors.New("маршрут Auto не подтверждён")
				}
				changed = true
				m = next
				plan.dest = post.ID
				break
			}
			if plan.dest == "" {
				return "", errors.New("достигнут предел Auto-списков")
			}
		}
	}
	dest := lookupFQDN(m, plan.dest)
	if dest == nil || autoGuarded(dest) || !strings.EqualFold(dest.Target, tun) || overlapsExcluded(dest, d) || !safeGroup(dest.ID) {
		return "", errors.New("назначение Auto не подтверждено")
	}
	// Re-evaluate the authoritative group state before the only added domain.
	check := chooseAuto(m, base, tun, d)
	if plan.fallback && !check.fallback || !plan.fallback && (check.dest != plan.dest || check.source != plan.source) {
		return "", errors.New("списки изменились")
	}
	added := false
	if !slices.Contains(dest.Includes, d) {
		if len(dest.Includes)+len(dest.Excludes) >= nativeListLimit {
			return "", errors.New("лимит 300 записей")
		}
		next, err := mutate("object-group fqdn " + dest.ID + " include " + d)
		if err != nil {
			return "", err
		}
		post := lookupFQDN(next, dest.ID)
		if post == nil || post.RouteArgs != dest.RouteArgs || autoGuarded(post) || !slices.Contains(post.Includes, d) || overlapsExcluded(post, d) || len(post.Includes)+len(post.Excludes) > nativeListLimit {
			return "", errors.New("добавление FQDN не подтверждено")
		}
		changed = true
		added = true
		m = next
		dest = post
	}
	if plan.source != "" {
		src := lookupFQDN(m, plan.source)
		if !usableAuto(src, base, tun) || !slices.Contains(src.Includes, d) || overlapsExcluded(src, d) {
			return "", errors.New("исходный Auto изменился")
		}
		if verify := chooseAuto(m, base, tun, d); verify.dest != dest.ID || verify.source != src.ID {
			return "", errors.New("перенос не подтверждён")
		}
		next, err := mutate("no object-group fqdn " + src.ID + " include " + d)
		// The native removal may have happened even if its ACK/readback was
		// lost. Re-read once while the same VPN permission and deadline hold.
		// Never repeat the destructive command or report failed ACK as success.
		book.forget(d)
		if err != nil {
			if !permit() || ctx.Err() != nil {
				return "", err
			}
			var re error
			next, re = readNativeLists(ctx, call)
			if re != nil {
				return "", fmt.Errorf("перенос Auto не подтверждён; повторное чтение: %w", re)
			}
		}
		post := lookupFQDN(next, src.ID)
		target := lookupFQDN(next, dest.ID)
		if err != nil || !usableAuto(post, base, tun) || post.RouteArgs != src.RouteArgs || slices.Contains(post.Includes, d) || target == nil || autoGuarded(target) || target.RouteArgs != dest.RouteArgs || !slices.Contains(target.Includes, d) || overlapsExcluded(target, d) {
			// Roll back only our own exact removal, when both group routes and
			// memberships are otherwise unchanged. A competing policy/route/edit
			// must HOLD, never overwrite the new native state.
			if usableAuto(post, base, tun) && post.RouteArgs == src.RouteArgs && post.Description == src.Description &&
				!slices.Contains(post.Includes, d) && !overlapsExcluded(post, d) &&
				slices.Equal(post.Includes, withoutAutoEntry(src.Includes, d)) && slices.Equal(post.Excludes, src.Excludes) &&
				target != nil && !autoGuarded(target) && target.RouteArgs == dest.RouteArgs && target.Description == dest.Description &&
				!slices.Contains(target.Includes, d) && !overlapsExcluded(target, d) &&
				slices.Equal(target.Includes, withoutAutoEntry(dest.Includes, d)) && slices.Equal(target.Excludes, dest.Excludes) {
				if rollback := chooseAuto(next, base, tun, d); rollback.dest == dest.ID && rollback.source == "" {
					restored, re := mutate("object-group fqdn " + post.ID + " include " + d)
					if re != nil {
						return "", fmt.Errorf("перенос Auto не подтверждён; восстановление не проверено: %w", re)
					}
					g := lookupFQDN(restored, src.ID)
					if !usableAuto(g, base, tun) || g.RouteArgs != src.RouteArgs || !slices.Contains(g.Includes, d) || overlapsExcluded(g, d) {
						return "", errors.New("перенос Auto не подтверждён; исходная запись не восстановлена")
					}
					return "", errors.New("перенос Auto не подтверждён; исходная запись восстановлена")
				}
			}
			return "", errors.New("перенос Auto не подтверждён")
		}
		changed = true
		m = next
	}
	// Native UI changes do not share domains.lock. The final readback must
	// confirm global membership and exclusion safety, not just the destination.
	// On a competing change, HOLD: do not persist or grant automatic ownership;
	// no compensating write is safe without native compare-and-swap.
	if !autoFinalConfirmed(m, plan, tun, d) {
		return "", errors.New("конфликт FQDN после изменения; runtime не подтверждён, сохранение отменено")
	}
	if e = save(); e != nil {
		return "", fmt.Errorf("изменения runtime, сохранение не подтверждено: %w", e)
	}
	if book != nil {
		book.sync(m, base, tun, now)
		if added && plan.fallback && usableAuto(lookupFQDN(m, plan.dest), base, tun) {
			book.record(plan.dest, d, now)
		}
		book.observe(d, now)
	}
	if verified != nil {
		*verified = m
	}
	return plan.dest, nil
}

func withoutAutoEntry(entries []string, d string) []string {
	return slices.DeleteFunc(slices.Clone(entries), func(v string) bool { return v == d })
}

// autoFinalConfirmed accepts one exact destination entry; any additional
// ancestor, descendant or equal FQDN, including a non-routed user list,
// remains a competing policy just as in chooseAuto's admission checks.
func autoFinalConfirmed(m map[string]*fqdnList, plan autoChoice, tun, d string) bool {
	target, protected := autoServiceTarget(m, servicecatalog.Host(d), tun, d)
	if protected || plan.fallback && target != nil || !plan.fallback && (target == nil || target.ID != plan.dest) {
		return false
	}
	count := 0
	for _, g := range m {
		if overlapsExcluded(g, d) {
			return false
		}
		for _, v := range g.Includes {
			if !covers(d, v) && !covers(v, d) {
				continue
			}
			if _, ip := nativeItemPrefix(v); ip {
				continue
			}
			if g.ID != plan.dest || d != v || autoGuarded(g) || !strings.EqualFold(g.Target, tun) || len(g.Includes)+len(g.Excludes) > nativeListLimit {
				return false
			}
			count++
			if count > 1 {
				return false
			}
		}
	}
	return count == 1
}
