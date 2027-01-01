package main

import (
	"context"
	"io"
	"log"
	"net/http"
	"sync"
	"sync/atomic"
	"time"

	"vward/internal/servicecatalog"
)

// Capture updates the small set of existing Auto entries before the bounded
// probe queue. Queue backpressure must not drop usage evidence.
func publishDNSHost(d string, out chan<- string, observe func(string), enqueue ...func(string)) {
	if d == "" {
		return
	}
	if observe != nil {
		observe(d)
	}
	if !autoHost(d) {
		return
	}
	if len(enqueue) > 0 && enqueue[0] != nil {
		enqueue[0](d)
		return
	}
	select {
	case out <- d:
	default:
	}
}
func autoDomainStep(ctx context.Context, call ndmCall, base, tun, d string, book *autoSeenBook, permit func() bool, needsVPN func(context.Context, string) bool, lock func() (io.Closer, error), preview ...nativeListReader) (string, error) {
	return autoDomainStepTxn(ctx, call, base, tun, d, book, permit, needsVPN, lock, nil, nil, preview...)
}
func autoDomainStepTxn(ctx context.Context, call ndmCall, base, tun, d string, book *autoSeenBook, permit func() bool, needsVPN func(context.Context, string) bool, lock func() (io.Closer, error), txn *nativeListTxn, verified *map[string]*fqdnList, preview ...nativeListReader) (string, error) {
	if verified != nil {
		*verified = nil
	}
	if !autoHost(d) || !permit() {
		return "", nil
	}
	q, stop := context.WithTimeout(ctx, 5*time.Second)
	reader := func(ctx context.Context) (map[string]*fqdnList, error) { return readNativeLists(ctx, call) }
	if len(preview) > 0 && preview[0] != nil {
		reader = preview[0]
	}
	m, e := reader(q)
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
	if txn != nil {
		underlying := call
		call = func(ctx context.Context, cmd string) (string, error) { return txn.call(ctx, cmd, underlying) }
	}
	dest, e := applyAutoDomainReadback(q, call, base, tun, d, book, time.Now(), permit, verified, choice)
	if txn != nil {
		if e = txn.finish(e); e != nil {
			if verified != nil {
				*verified = nil
			}
			return "", e
		}
	}
	return dest, e
}
func autoDomainLoop(ctx context.Context, c configuration, book *autoSeenBook, domains <-chan string, vpnGeneration func() uint64, direct, via *http.Client, refresh *atomic.Bool, dequeue ...func(string) time.Time) {
	interval := time.Duration(c.DomainSeconds) * time.Second
	tick := time.NewTicker(interval)
	defer tick.Stop()
	// The existing worker can receive the first domain immediately after
	// idle, but subsequent candidate batches still start no faster than the
	// configured interval. One reusable timer only; no extra worker or probe.
	cooldown := time.NewTimer(interval)
	cooldown.Stop()
	defer cooldown.Stop()
	var nextCandidate time.Time
	flush := time.NewTicker(time.Hour)
	defer flush.Stop()
	seen := map[string]time.Time{}
	release := func(d string) time.Time {
		if len(dequeue) > 0 && dequeue[0] != nil {
			return dequeue[0](d)
		}
		return time.Time{}
	}
	call := func(ctx context.Context, cmd string) (string, error) { return nativeCommand(ctx, c.NDMC, cmd) }
	// The cached data is parsed list metadata, never a full config string.
	// It is read-only and restricted to the same one-minute preview window.
	var snapshot autoPreviewCache
	var ipTick ipCategoryCadence
	var catalog catalogCache
	type catalogDone struct {
		result catalogRefreshResult
		err    error
	}
	var catalogJob chan catalogDone
	preview := func(ctx context.Context) (map[string]*fqdnList, error) {
		return snapshot.read(ctx, call, time.Now())
	}
	for {
		var input <-chan string
		var resume <-chan time.Time
		if vpnGeneration()&1 != 0 {
			if wait := time.Until(nextCandidate); wait > 0 {
				cooldown.Reset(wait)
				resume = cooldown.C
			} else {
				input = domains
			}
		}
		var first string
		select {
		case <-ctx.Done():
			return
		case <-flush.C:
			book.flush(time.Now(), false, false)
			continue
		case <-resume:
			continue
		case <-tick.C:
			token := vpnGeneration()
			if token&1 == 0 {
				// Retain the previous one-item discard cadence while VPN is down.
				select {
				case candidate, ok := <-domains:
					if !ok {
						return
					}
					release(candidate)
				default:
				}
				continue
			}
			// Run only on the existing worker with a bounded native cadence.
			// A domain-manager notification advances the next check, never
			// performs network I/O on the daemon control thread.
			if refresh != nil {
				now := time.Now()
				if refresh.Swap(false) {
					ipTick.changed(now)
				}
				// A single transient refresh job keeps network downloads outside
				// the DNS/auto-domain worker and the native writer lock.
				if catalogJob != nil {
					select {
					case done := <-catalogJob:
						catalogJob = nil
						if done.err != nil {
							log.Print("Catalog: ", done.err)
						}
						if done.result.changed {
							for _, line := range done.result.lines {
								log.Print(line)
							}
							snapshot = autoPreviewCache{}
						}
						if done.result.more {
							ipTick.changed(time.Now())
						}
					default:
					}
				}
				if catalogJob == nil && ipTick.due(now) {
					job := make(chan catalogDone, 1)
					catalogJob = job
					go func(token uint64) {
						q, stop := context.WithTimeout(ctx, 150*time.Second)
						defer stop()
						r, e := runSelectiveCatalog(q, c, via, &catalog, func() bool { return q.Err() == nil && vpnGeneration() == token }, true, true, true)
						job <- catalogDone{r, e}
					}(token)
				}
			}
			continue
		case candidate, ok := <-input:
			if !ok {
				return
			}
			first = candidate
		}
		// Charge the bounded dequeue batch, even when all entries are cheap
		// duplicates or blocked by ADS. Continuous DNS traffic cannot turn the
		// immediate-idle wake into an unthrottled loop.
		nextCandidate = time.Now().Add(interval)
		token := vpnGeneration()
		if token&1 == 0 || ctx.Err() != nil {
			release(first)
			continue
		}
		// The first candidate has already been received by select. Drain only
		// bounded cheap entries as before, and keep the original FIFO order.
		d := ""
		var queuedAt time.Time
		candidate := first
	drain:
		for i := 0; i < cap(domains)+1; i++ {
			if i > 0 {
				if ctx.Err() != nil {
					break
				}
				select {
				case more, ok := <-domains:
					if !ok {
						return
					}
					candidate = more
				default:
					break drain
				}
			}
			stamp := release(candidate)
			if !autoHost(candidate) {
				continue
			}
			if t, ok := seen[candidate]; ok && time.Since(t) < 10*time.Minute {
				continue
			}
			d, queuedAt = candidate, stamp
			break
		}
		if d == "" || ctx.Err() != nil {
			continue
		}
		if !markAutoCandidate(ctx, c, d, seen, queryADSPolicy) {
			continue
		}
		permit := func() bool { return ctx.Err() == nil && vpnGeneration() == token }
		probeVPN := func(ctx context.Context, d string) bool {
			if !permit() || probe(ctx, direct, "https://"+d+"/", false) || !permit() {
				return false
			}
			return probe(ctx, via, "https://"+d+"/", false) && permit()
		}
		// Keep the last authoritative readback only for the next preliminary
		// decision after a successful save. Every writer still reads the
		// actual router under domains.lock, before and after mutation.
		var verified map[string]*fqdnList
		var lastReadAt time.Time
		authoritative := func(ctx context.Context, cmd string) (string, error) {
			data, e := call(ctx, cmd)
			if cmd == "show running-config" && e == nil {
				lastReadAt = time.Now()
			}
			return data, e
		}
		started := time.Now()
		dest, e := autoDomainStepTxn(ctx, authoritative, c.AutoGroup, c.NativeTunnel, d, book, permit, probeVPN, func() (io.Closer, error) {
			l, e := lockNativeLists(c.Runtime)
			if e != nil {
				return nil, e
			}
			if e = catalogMutationGuard(c); e != nil {
				l.Close()
				return nil, e
			}
			return l, nil
		}, &nativeListTxn{origin: "native-auto"}, &verified, preview)
		if e != nil {
			snapshot = autoPreviewCache{}
			log.Print("Route: ", e)
		} else if dest != "" {
			snapshot.storeParsed(verified, lastReadAt)
			if refresh != nil && servicecatalog.Host(d) != "" {
				ipTick.changed(time.Now())
			}
			processing := time.Since(started)
			// One existing success log line; record queue versus actual
			// probe/read/write/save latency without any extra I/O.
			if queuedAt.IsZero() {
				log.Printf("Domains: %s -> %s processing_ms=%d", d, dest, processing.Milliseconds())
			} else {
				log.Printf("Domains: %s -> %s queue_ms=%d processing_ms=%d", d, dest, started.Sub(queuedAt).Milliseconds(), processing.Milliseconds())
			}
		}
	}
}

type nativeListReader func(context.Context) (map[string]*fqdnList, error)

// Only the auto worker owns this cache. Neither preview nor chooseAuto
// can mutate its groups. No authoritative writer reads it.
type autoPreviewCache struct {
	lists map[string]*fqdnList
	at    time.Time
}

func (s *autoPreviewCache) read(ctx context.Context, call ndmCall, now time.Time) (map[string]*fqdnList, error) {
	if s.lists != nil && now.Sub(s.at) >= 0 && now.Sub(s.at) < time.Minute {
		return s.lists, nil
	}
	m, e := readNativeLists(ctx, call)
	if e != nil {
		*s = autoPreviewCache{}
		return nil, e
	}
	// Anchor to the start of this read (conservatively no extra TTL).
	s.lists, s.at = m, now
	return m, nil
}
func (s *autoPreviewCache) store(raw string, at time.Time) {
	m, e := parseNativeLists(raw)
	if e != nil || at.IsZero() {
		*s = autoPreviewCache{}
		return
	}
	s.storeParsed(m, at)
}

// Reuse the already validated map. Never mutate it or use as authority for
// native writes; its age is anchored to the exact original native read.
func (s *autoPreviewCache) storeParsed(m map[string]*fqdnList, at time.Time) {
	if m == nil || at.IsZero() {
		*s = autoPreviewCache{}
		return
	}
	s.lists, s.at = m, at
}

// autoProbeQueue admits at most one pending item per domain. It adds no
// goroutine, timer, or unbounded history; skipped packets still update usage.
type autoProbeQueue struct {
	ch      chan string
	mu      sync.Mutex
	pending map[string]time.Time
}

func newAutoProbeQueue(size int) *autoProbeQueue {
	return &autoProbeQueue{ch: make(chan string, size), pending: make(map[string]time.Time, size)}
}
func (q *autoProbeQueue) offer(d string, observe func(string)) {
	publishDNSHost(d, q.ch, observe, func(d string) {
		q.mu.Lock()
		defer q.mu.Unlock()
		if _, exists := q.pending[d]; exists {
			return
		}
		select {
		case q.ch <- d:
			q.pending[d] = time.Now()
		default:
			// A genuinely full queue must not leave an entry pending forever.
		}
	})
}
func (q *autoProbeQueue) dequeued(d string) time.Time {
	q.mu.Lock()
	stamp := q.pending[d]
	delete(q.pending, d)
	q.mu.Unlock()
	return stamp
}
