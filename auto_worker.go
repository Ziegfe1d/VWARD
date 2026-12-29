package main

import (
	"context"
	"errors"
	"io"
	"log"
	"net/http"
	"time"
)

// Capture updates the small set of existing Auto entries before the bounded
// probe queue. Queue backpressure must not drop usage evidence.
func publishDNSHost(d string, out chan<- string, observe func(string)) {
	if d == "" {
		return
	}
	if observe != nil {
		observe(d)
	}
	select {
	case out <- d:
	default:
	}
}
func autoDomainStep(ctx context.Context, call ndmCall, base, tun, d string, book *autoSeenBook, permit func() bool, needsVPN func(context.Context, string) bool, lock func() (io.Closer, error), preview ...ndmCall) (string, error) {
	if !autoHost(d) || !permit() {
		return "", nil
	}
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	reader := call
	if len(preview) > 0 && preview[0] != nil {
		reader = preview[0]
	}
	m, e := readNativeLists(q, reader)
	stop()
	if e != nil {
		return "", e
	}
	// Preliminary native data may be cached and predate an automatic
	// write. Only applyAutoDomain's authoritative locked read may reconcile
	// ownership receipts; a stale preview can only choose whether to probe.
	choice := chooseAuto(m, base, tun, d)
	if !choice.fallback && choice.dest == "" {
		return "", nil
	}
	// Already-routed exact Auto entries may move between lists on the same
	// confirmed VPN without a redundant probe. Fresh entries still require WAN
	// failure and VPN success.
	if choice.source == "" && !needsVPN(ctx, d) {
		return "", nil
	}
	if !permit() {
		return "", nil
	}
	guard, e := lock()
	if e != nil {
		return "", nil
	}
	defer guard.Close()
	q, stop = context.WithTimeout(ctx, 15*time.Second)
	defer stop()
	return applyAutoDomain(q, call, base, tun, d, book, time.Now(), permit, choice)
}
func autoDomainLoop(ctx context.Context, c configuration, book *autoSeenBook, domains <-chan string, vpnGeneration func() uint64, direct, via *http.Client) {
	tick := time.NewTicker(time.Duration(c.DomainSeconds) * time.Second)
	defer tick.Stop()
	flush := time.NewTicker(time.Hour)
	defer flush.Stop()
	seen := map[string]time.Time{}
	call := func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) }
	var snapshot string
	var snapshotAt time.Time
	// Preserve previous one-minute preliminary cache; authoritative mutation
	// always reads the real router again under domains.lock.
	preview := func(ctx context.Context, cmd string) (string, error) {
		if cmd != "show running-config" {
			return "", errors.New("неверная команда предпросмотра")
		}
		if snapshot != "" && time.Since(snapshotAt) < time.Minute {
			return snapshot, nil
		}
		data, e := call(ctx, cmd)
		if e == nil {
			if _, e = parseNativeLists(data); e == nil {
				snapshot, snapshotAt = data, time.Now()
			}
		}
		if e != nil {
			snapshot = ""
		}
		return data, e
	}
	for {
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			book.flush(time.Now(), false, false)
		case <-tick.C:
			select {
			case d := <-domains:
				token := vpnGeneration()
				if token&1 == 0 || !autoHost(d) {
					continue
				}
				if t, ok := seen[d]; ok && time.Since(t) < 10*time.Minute {
					continue
				}
				if len(seen) >= 1024 {
					seen = map[string]time.Time{}
				}
				seen[d] = time.Now()
				permit := func() bool { return ctx.Err() == nil && vpnGeneration() == token }
				probeVPN := func(ctx context.Context, d string) bool {
					if !permit() || probe(ctx, direct, "https://"+d+"/", false) || !permit() {
						return false
					}
					return probe(ctx, via, "https://"+d+"/", false) && permit()
				}
				dest, e := autoDomainStep(ctx, call, c.AutoGroup, c.NativeTunnel, d, book, permit, probeVPN, func() (io.Closer, error) { return lockNativeLists(c.Runtime) }, preview)
				if e != nil {
					snapshot = ""
					log.Print("Route: ", e)
				} else if dest != "" {
					snapshot = ""
					log.Printf("Domains: %s -> %s", d, dest)
				}
			default:
			}
		}
	}
}
