// Package adaptive is Autopodbor (AdaptiveAuto) in the routing core: the devices' DNS
// queries are seen on the LAN bridge, a new name is checked directly and through the VPN, and
// one that opens only through the VPN goes into the group Keenetic routes to the VPN. The
// rules are the shell engine's (vward-route-engine.sh handle_new/add_adaptive):
//
//   - the direct check fails twice (a second later) before anything happens;
//   - the direct path itself must work: the control sites answer directly (else nothing is
//     proven about this site);
//   - the VPN must open it twice;
//   - «could not check» (Unknown) is never a reason for a route;
//   - .ru, .рф, .su and the Russian services stay on the provider; names of the owner's lists
//     and Smart DNS names are never taken.
//
// Faster than the shell engine: no process per check, the VPN checks start as soon as the
// first direct check fails, alongside the second direct check and the control sites; a site
// that opens directly is never checked through the VPN.
package adaptive

import (
	"context"
	"net"
	"strings"
	"sync"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// Prober checks whether host answers through one device.
type Prober interface {
	Probe(ctx context.Context, host, dev string) ProbeResult
}

// TunnelResolver: a Prober that can also ask a name through the tunnel and check the site at the addresses
// found there (the name the provider's DNS blocks, 16.11.2026).
type TunnelResolver interface {
	LookupVia(ctx context.Context, host, dev string) []net.IP
	ProbeAt(ctx context.Context, host, dev string, ips []net.IP) ProbeResult
}

type Config struct {
	Group      string        // the group Keenetic routes to the VPN (AdaptiveAuto)
	WanDev     string        // the provider's device (direct checks)
	TunnelDev  string        // the VPN's device
	AllowRU    bool          // .ru and the Russian services may go too (off: the owner's rule)
	Skip       []string      // names never taken (and their subdomains)
	Retry      time.Duration // between the two checks of one path
	OKFor      time.Duration // a site that opened directly is not checked again for this long
	FailFor    time.Duration // a site the VPN did not open either
	UnknownFor time.Duration // a check that could not tell
	Control    []string      // sites that must open directly for a direct failure to count
	ControlFor time.Duration // how long the control answer holds
	// DNSBlock: the sandbox of «blocked by name» is on (owner 16.11.2026): a name the router's DNS has no
	// address for is asked through the tunnel and checked through the VPN; the result is only told
	// (Result.DNSBlock), nothing changes. nil: off.
	DNSBlock func() bool
	DNSAuto  bool // allow DNS-only discovery for names already routed to this VPN
}

func DefaultConfig() Config {
	return Config{Group: "AdaptiveAuto", Retry: time.Second, OKFor: 6 * time.Hour, FailFor: time.Hour,
		UnknownFor: 10 * time.Minute, Control: []string{"ya.ru", "vk.com"}, ControlFor: 2 * time.Minute}
}

type Outcome string

const (
	Skip              Outcome = "SKIP"           // not a name for Autopodbor
	Known             Outcome = "IN_GROUP"       // already in the group
	Cached            Outcome = "CACHED"         // checked recently
	DirectOK          Outcome = "DIRECT_OK"      // opens directly
	ISPUnreliable     Outcome = "ISP_UNRELIABLE" // the direct path itself does not work now
	TunnelFail        Outcome = "ISP_FAIL_VPN_FAIL"
	TunnelUnstable    Outcome = "ISP_FAIL_VPN_UNSTABLE"
	ProtocolUnchecked Outcome = "PROTOCOL_UNCHECKED"
	ProbeUnknown      Outcome = "PROBE_UNKNOWN" // could not tell: nothing happens
	Add               Outcome = "AUTO_VPN"      // opens only through the VPN: into the group
)

type Result struct {
	Host    string
	Outcome Outcome
	Why     string
	Direct  string // AUTO_VPN: why the name did not open directly («connect: timeout»)
	Ad      string // AUTO_VPN: the name is an advert or a counter (AdName's entry)
	// DNSBlock (sandbox): the router's DNS has no address, the tunnel's has and the site opens through the
	// VPN - what would be done, «DOMAIN|why»; the outcome stays PROBE_UNKNOWN.
	DNSBlock        string
	DNSAuto         bool // verified negative resolver answer in addition to the VPN checks
	ServiceEvidence ServiceEvidence
}

type memo struct {
	until time.Time
	res   Result
}

type Engine struct {
	cfg Config
	p   Prober
	Now func() time.Time

	mu          sync.Mutex
	seen        map[string]memo
	group       map[string]bool // the names of cfg.Group
	other       map[string]string
	smart       map[string]bool
	skip        map[string]bool
	hints       map[string]bool // the names of the domain sources (Hints)
	ctrl        memo
	ctrlBusy    chan struct{}
	dnsPolicy   dnsAutoPolicy
	dnsObserved map[string]dnsObservation
}

func New(cfg Config, p Prober) *Engine {
	e := &Engine{cfg: cfg, p: p, Now: time.Now, seen: map[string]memo{}, group: map[string]bool{},
		other: map[string]string{}, smart: map[string]bool{}, skip: map[string]bool{}, ctrlBusy: make(chan struct{}, 1), dnsObserved: map[string]dnsObservation{}}
	for _, s := range cfg.Skip {
		if n := normalizeName(s); n != "" {
			e.skip[n] = true
		}
	}
	return e
}

// SetConfig: what the router holds now (read every few minutes and after every write).
func (e *Engine) SetConfig(m *ndm.Model) {
	group, other, smart := map[string]bool{}, map[string]string{}, map[string]bool{}
	for name, g := range m.Groups {
		for _, d := range g.Include {
			if name == e.cfg.Group {
				group[d] = true
			} else {
				other[d] = name
			}
		}
	}
	for _, r := range m.DoH {
		if r.Domain != "" {
			smart[r.Domain] = true
		}
	}
	var dnsPolicy dnsAutoPolicy
	if e.cfg.DNSAuto {
		dnsPolicy = readDNSAutoPolicy(m, e.cfg.TunnelDev)
	}
	e.mu.Lock()
	for name := range e.dnsObserved {
		if !dnsPolicy.allows(name) {
			delete(e.dnsObserved, name)
		}
	}
	e.dnsPolicy = dnsPolicy
	e.group, e.other, e.smart = group, other, smart
	e.mu.Unlock()
}

// SetHints: the names of the domain sources (shared, not changed by the engine).
func (e *Engine) SetHints(set map[string]bool) {
	e.mu.Lock()
	e.hints = set
	e.mu.Unlock()
}

// InGroup: the group now holds this name or a parent of it.
func (e *Engine) InGroup(host string) bool {
	e.mu.Lock()
	defer e.mu.Unlock()
	return coveredBy(host, e.group) != ""
}

func (e *Engine) remember(r Result, d time.Duration) Result {
	e.mu.Lock()
	e.seen[r.Host] = memo{until: e.Now().Add(d), res: r}
	e.mu.Unlock()
	return r
}

// Refuse: a name the owner took out of the group is not put back for d.
func (e *Engine) Refuse(host string, d time.Duration) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.seen[host] = memo{until: e.Now().Add(d), res: Result{Host: host, Outcome: Skip, Why: "taken out by the owner"}}
	delete(e.dnsObserved, host)
}

// Forget a name (after a write that failed: it is checked again later).
func (e *Engine) Forget(host string) {
	e.mu.Lock()
	delete(e.seen, host)
	e.mu.Unlock()
}

// Prune drops expired results (memory stays bounded).
func (e *Engine) Prune() {
	now := e.Now()
	e.mu.Lock()
	for h, m := range e.seen {
		if now.After(m.until) {
			delete(e.seen, h)
		}
	}
	e.mu.Unlock()
}

// Check decides one asked name. It blocks for the checks it needs.
func (e *Engine) Check(ctx context.Context, raw string) Result {
	h := normalizeName(raw)
	if h == "" {
		return Result{Host: raw, Outcome: Skip, Why: "not a public name"}
	}
	if ntpPool(h) {
		return Result{Host: h, Outcome: ProtocolUnchecked, Why: ntpUnchecked}
	}
	if !e.cfg.AllowRU && ruZone(h) {
		return Result{Host: h, Outcome: Skip, Why: "ru zone stays on the provider"}
	}
	if routerOwn(h) {
		return Result{Host: h, Outcome: Skip, Why: "the router's own service (KeenDNS, cloud) stays on the provider"}
	}
	e.mu.Lock()
	switch {
	case coveredBy(h, e.skip) != "":
		e.mu.Unlock()
		return Result{Host: h, Outcome: Skip, Why: "skip list"}
	case coveredBy(h, e.group) != "":
		e.mu.Unlock()
		return Result{Host: h, Outcome: Known, Why: "in " + e.cfg.Group}
	case coveredBy(h, e.smart) != "":
		e.mu.Unlock()
		return Result{Host: h, Outcome: Skip, Why: "Smart DNS name"}
	}
	for n := h; n != ""; {
		if g, ok := e.other[n]; ok {
			e.mu.Unlock()
			return Result{Host: h, Outcome: Skip, Why: "in the owner's list " + g}
		}
		_, rest, ok := cut(n)
		if !ok {
			break
		}
		n = rest
	}
	if m, ok := e.seen[h]; ok && e.Now().Before(m.until) {
		e.mu.Unlock()
		if m.res.Outcome == Skip {
			return m.res
		}
		r := m.res
		r.Outcome, r.Why = Cached, string(m.res.Outcome)
		return r
	}
	hinted := e.cfg.TunnelDev != "" && coveredBy(h, e.hints) != ""
	e.mu.Unlock()
	if hinted {
		return e.checkHinted(ctx, h)
	}

	d1 := e.p.Probe(ctx, h, e.cfg.WanDev)
	if d1.Verdict != Open || serverError(d1) {
		d1.Verdict = d1.verifiedVerdict()
	}
	switch d1.Verdict {
	case Open:
		// A direct 403 or a certificate not for this name: the VPN asked once - another answer
		// there is a refusal of this path or a spoof (api.anthropic.com, owner 16.11.2026; a
		// provider's stub page), into the group as any blocked site.
		if Suspect(d1) && e.cfg.TunnelDev != "" {
			v := e.p.Probe(ctx, h, e.cfg.TunnelDev)
			if RefusedHere(d1, v) {
				return e.remember(Result{Host: h, Outcome: Add, Why: "direct: " + d1.Why + " refused; vpn: " + v.Why, Direct: d1.Why + " refused", Ad: AdName(h)}, e.cfg.FailFor)
			}
			if WrongCert(d1) {
				// Neither an unreachable VPN nor another wrong certificate
				// establishes that the requested name opens directly.
				return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "direct: " + d1.Why + "; vpn: " + v.Why + " (certificate mismatch)"}, e.cfg.UnknownFor)
			}
		}
		if WrongCert(d1) {
			return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "direct: " + d1.Why + " (certificate mismatch; no tunnel verification)"}, e.cfg.UnknownFor)
		}
		return e.remember(Result{Host: h, Outcome: DirectOK, Why: d1.Why}, e.cfg.OKFor)
	case Unknown:
		return e.remember(e.dnsBlocked(ctx, Result{Host: h, Outcome: ProbeUnknown, Why: "direct: " + d1.Why}, d1), e.cfg.UnknownFor)
	}
	// The first direct check failed: the VPN checks start now, alongside the second direct
	// check and the control sites.
	type pair struct{ a, b ProbeResult }
	vpn := make(chan pair, 1)
	go func() {
		a := e.p.Probe(ctx, h, e.cfg.TunnelDev)
		if a.verifiedVerdict() != Open {
			vpn <- pair{a, ProbeResult{}}
			return
		}
		sleep(ctx, e.cfg.Retry)
		vpn <- pair{a, e.p.Probe(ctx, h, e.cfg.TunnelDev)}
	}()
	sleep(ctx, e.cfg.Retry)
	d2 := e.p.Probe(ctx, h, e.cfg.WanDev)
	d2.Verdict = d2.verifiedVerdict()
	ctl := Verdict(Open)
	if d2.Verdict == Blocked {
		ctl = e.control(ctx)
	}
	v := <-vpn
	switch {
	case d2.Verdict == Open:
		return e.remember(Result{Host: h, Outcome: DirectOK, Why: "second direct check: " + d2.Why}, e.cfg.OKFor)
	case d2.Verdict == Unknown:
		return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "direct retry: " + d2.Why}, e.cfg.UnknownFor)
	case ctl == Blocked:
		return e.remember(Result{Host: h, Outcome: ISPUnreliable, Why: "the control sites do not open directly either"}, e.cfg.UnknownFor)
	case ctl == Unknown:
		return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "control sites could not be checked"}, e.cfg.UnknownFor)
	case v.a.verifiedVerdict() == Unknown:
		return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "vpn: " + v.a.Why}, e.cfg.UnknownFor)
	case v.a.verifiedVerdict() == Blocked:
		return e.remember(Result{Host: h, Outcome: TunnelFail, Why: "direct: " + d1.Why + "; vpn: " + v.a.Why}, e.cfg.FailFor)
	case v.b.verifiedVerdict() == Unknown:
		return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "vpn retry: " + v.b.Why}, e.cfg.UnknownFor)
	case v.b.verifiedVerdict() == Blocked:
		return e.remember(Result{Host: h, Outcome: TunnelUnstable, Why: "vpn retry: " + v.b.Why}, e.cfg.FailFor)
	}
	return e.remember(Result{Host: h, Outcome: Add, Why: "direct: " + d1.Why + "; vpn: " + v.a.Why, Direct: d1.Why, Ad: AdName(h),
		ServiceEvidence: ServiceEvidence{Direct: d1, DirectRetry: d2, VPN: v.a, VPNRetry: v.b, DirectControl: ctl == Open}}, e.cfg.FailFor)
}

// checkHinted: a name of the domain sources. Directly and through the VPN at the same time; a
// site that opens directly is decided at once (the VPN's answer is not waited for); a refusal
// directly with the control sites open and an answer through the VPN - into the group, without
// the retry a second later and the second VPN check of an unknown name.
func (e *Engine) checkHinted(ctx context.Context, h string) Result {
	vpn := make(chan ProbeResult, 1)
	go func() { vpn <- e.p.Probe(ctx, h, e.cfg.TunnelDev) }()
	d := e.p.Probe(ctx, h, e.cfg.WanDev)
	if d.Verdict != Open || serverError(d) {
		d.Verdict = d.verifiedVerdict()
	}
	switch d.Verdict {
	case Open:
		if Suspect(d) {
			v := <-vpn
			if RefusedHere(d, v) {
				return e.remember(Result{Host: h, Outcome: Add, Why: "direct: " + d.Why + " refused; vpn: " + v.Why + "; source lists", Direct: d.Why + " refused", Ad: AdName(h)}, e.cfg.FailFor)
			}
			if WrongCert(d) {
				return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "direct: " + d.Why + "; vpn: " + v.Why + " (certificate mismatch; source lists)"}, e.cfg.UnknownFor)
			}
		}
		return e.remember(Result{Host: h, Outcome: DirectOK, Why: d.Why}, e.cfg.OKFor)
	case Unknown:
		return e.remember(e.dnsBlocked(ctx, Result{Host: h, Outcome: ProbeUnknown, Why: "direct: " + d.Why}, d), e.cfg.UnknownFor)
	}
	ctl := e.control(ctx)
	v := <-vpn
	switch {
	case ctl == Blocked:
		return e.remember(Result{Host: h, Outcome: ISPUnreliable, Why: "the control sites do not open directly either"}, e.cfg.UnknownFor)
	case ctl == Unknown:
		return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "control sites could not be checked"}, e.cfg.UnknownFor)
	case v.verifiedVerdict() == Open:
		return e.remember(Result{Host: h, Outcome: Add, Why: "direct: " + d.Why + "; vpn: " + v.Why + "; source lists", Direct: d.Why, Ad: AdName(h),
			ServiceEvidence: ServiceEvidence{Direct: d, VPN: v, DirectControl: true}}, e.cfg.FailFor)
	case v.verifiedVerdict() == Blocked:
		return e.remember(Result{Host: h, Outcome: TunnelFail, Why: "direct: " + d.Why + "; vpn: " + v.Why}, e.cfg.FailFor)
	}
	return e.remember(Result{Host: h, Outcome: ProbeUnknown, Why: "vpn: " + v.Why}, e.cfg.UnknownFor)
}

// dnsBlocked (sandbox, 16.11.2026): the router's DNS has no address for the name - the provider's DNS
// blocks by name (www.instagram.com, rutracker.org «имени нет» on the owner's router). The name is asked
// through the tunnel; an address there and the site opening through the VPN at it is told in DNSBlock:
// the domain (without «www.») and why. Adverts and counters are not looked at. Nothing changes.
func (e *Engine) dnsBlocked(ctx context.Context, r Result, d ProbeResult) Result {
	if e.cfg.DNSBlock == nil || !e.cfg.DNSBlock() || e.cfg.TunnelDev == "" || d.Why != "no address" || AdName(r.Host) != "" {
		return r
	}
	tr, ok := e.p.(TunnelResolver)
	if !ok {
		return r
	}
	ips := tr.LookupVia(ctx, r.Host, e.cfg.TunnelDev)
	if len(ips) == 0 {
		return r
	}
	v := tr.ProbeAt(ctx, r.Host, e.cfg.TunnelDev, ips)
	if v.verifiedVerdict() != Open || HTTPCode(v.Why) == "" {
		return r
	}
	r.DNSBlock = strings.TrimPrefix(r.Host, "www.") + "|the router's DNS has no address; through the tunnel " + ips[0].String() + "; vpn: " + v.Why
	r.DNSAuto = confirmedMissing(ctx, e.p, r.Host)
	// DNSAuto checks the router resolver. It does not identify a WAN DNS response.
	r.ServiceEvidence = ServiceEvidence{Direct: d, VPN: v}
	return r
}

// control: do the control sites open directly? One check at a time, the answer held for
// ControlFor. Open when one opens; Blocked when all fail; Unknown otherwise.
func (e *Engine) control(ctx context.Context) Verdict {
	e.ctrlBusy <- struct{}{}
	defer func() { <-e.ctrlBusy }()
	e.mu.Lock()
	if e.Now().Before(e.ctrl.until) {
		v := e.ctrl.res.Outcome
		e.mu.Unlock()
		return verdictOf(v)
	}
	e.mu.Unlock()
	res := Blocked
	for _, c := range e.cfg.Control {
		switch e.p.Probe(ctx, c, e.cfg.WanDev).verifiedVerdict() {
		case Open:
			res = Open
		case Unknown:
			if res == Blocked {
				res = Unknown
			}
		}
		if res == Open {
			break
		}
	}
	e.mu.Lock()
	e.ctrl = memo{until: e.Now().Add(e.cfg.ControlFor), res: Result{Outcome: Outcome(res.String())}}
	e.mu.Unlock()
	return res
}

func verdictOf(o Outcome) Verdict {
	switch string(o) {
	case "open":
		return Open
	case "blocked":
		return Blocked
	}
	return Unknown
}

func cut(n string) (string, string, bool) {
	for i := 0; i < len(n); i++ {
		if n[i] == '.' {
			rest := n[i+1:]
			if !containsDot(rest) {
				return "", "", false
			}
			return n[:i], rest, true
		}
	}
	return "", "", false
}

func containsDot(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] == '.' {
			return true
		}
	}
	return false
}

func sleep(ctx context.Context, d time.Duration) {
	if d <= 0 {
		return
	}
	t := time.NewTimer(d)
	defer t.Stop()
	select {
	case <-ctx.Done():
	case <-t.C:
	}
}
