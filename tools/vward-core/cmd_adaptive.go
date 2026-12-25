package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

// eventLog: one line per event, «date|EVENT|host|why», the shell engine's format; the file
// goes to .1 at 512 KiB. Lines are kept in memory and written together (owner 12.11.2026: fewer
// writes to the USB drive): when 64 are waiting, when the oldest waits flushEvery, on flush()
// (the service calls it every few minutes and at stop) and at once for a start, a stop and a
// failure. A power cut loses at most those few minutes of the journal, never a decision.
type eventLog struct {
	mu    sync.Mutex
	path  string
	buf   []string
	since time.Time
	every time.Duration
}

const logBatch = 64

// urgentEvent: written at once (the process may end right after, the owner wants to see it now).
func urgentEvent(event string) bool {
	return event == "START" || event == "STOP" || event == "SERVICE_LIST_VERIFIED" || event == "SERVICE_LIST_DEFERRED" || event == "JOURNAL_BLOCKED" || strings.HasSuffix(event, "_FAILED")
}

func (l *eventLog) flush() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.flushLocked()
}

func (l *eventLog) flushLocked() {
	if len(l.buf) == 0 {
		return
	}
	if st, err := os.Stat(l.path); err == nil && st.Size() > 512<<10 {
		os.Rename(l.path, l.path+".1")
	}
	f, err := os.OpenFile(l.path, os.O_WRONLY|os.O_CREATE|os.O_APPEND, 0o644)
	if err != nil {
		for _, line := range l.buf {
			fmt.Fprintln(os.Stderr, line)
		}
		l.buf = l.buf[:0]
		return
	}
	f.WriteString(strings.Join(l.buf, "\n") + "\n")
	f.Close()
	l.buf = l.buf[:0]
}

func (l *eventLog) put(event, host, why string) {
	// The zone written out: a static program on the router may not know the local zone, and the
	// Panel's merged journal orders lines by time (a line without a zone is taken as local).
	line := time.Now().Format("2006-01-02T15:04:05-0700") + "|" + event + "|" + host
	if why != "" {
		line += "|" + strings.ReplaceAll(why, "\n", " ")
	}
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.path == "" || l.path == "-" {
		fmt.Println(line)
		return
	}
	if len(l.buf) == 0 {
		l.since = time.Now()
	}
	l.buf = append(l.buf, line)
	every := l.every
	if every <= 0 {
		every = 5 * time.Minute
	}
	if urgentEvent(event) || len(l.buf) >= logBatch || time.Since(l.since) >= every {
		l.flushLocked()
	}
}

type adaptiveFlags struct {
	rciAddr, lan, wan, tunDev, group, jdir, logPath, dns       string
	ownedPath, shellPersist, observeIf, adsIf, adsOnIf, hints  string
	dnsBlockOff, dnsAutoPath, dnsAutoOff                       string
	serviceCatalog, serviceBindings, perDomainIf, serviceEntry string
	apply, reconcile                                           bool
	workers, limit                                             int
	batch, saveEvery, refresh, timeout, reconcileTick          time.Duration
}

func parseAdaptive(name string, args []string) (*adaptiveFlags, *flag.FlagSet) {
	f := &adaptiveFlags{}
	fs := flag.NewFlagSet(name, flag.ExitOnError)
	fs.StringVar(&f.rciAddr, "rci", "127.0.0.1:79", "RCI address")
	fs.StringVar(&f.lan, "lan", "br0", "device where the devices' DNS queries are seen")
	fs.StringVar(&f.wan, "wan", "", "the provider's device (empty: the default route's)")
	fs.StringVar(&f.tunDev, "tunnel-dev", "", "the VPN's device (opkgtun4, nwg0...)")
	fs.StringVar(&f.group, "group", "AdaptiveAuto", "the group Keenetic routes to the VPN")
	fs.StringVar(&f.jdir, "journal", defaultJournal, "journal directory")
	fs.StringVar(&f.logPath, "log", "/opt/var/log/vward-core-adaptive.log", "event log (- : stdout)")
	fs.StringVar(&f.dns, "dns", "", "resolver for the checks (empty: the router's)")
	fs.BoolVar(&f.apply, "apply", false, "write into the group (without: observation, nothing sent)")
	fs.StringVar(&f.observeIf, "observe-if", "", "files, comma-separated: while one of them exists nothing is written (Autopodbor switched off in the Panel)")
	fs.StringVar(&f.adsIf, "ads-sandbox-if", "", "file: while it exists adverts and counters are named in the journal (sandbox, nothing changes)")
	fs.StringVar(&f.adsOnIf, "ads-on-if", "", "file: while it exists adverts and counters are not sent to the VPN (the owner's «Вкл»; names already in the group stay)")
	fs.StringVar(&f.dnsBlockOff, "dnsblock-off-if", "", "file: while it exists the sandbox of «blocked by name» is off (default: on - a name the router's DNS has no address for is asked through the tunnel and checked through the VPN, only told)")
	fs.StringVar(&f.dnsAutoPath, "dns-auto-state", "", "atomic list of confirmed DNS-through-VPN names")
	fs.StringVar(&f.dnsAutoOff, "dns-auto-off-if", "", "file disabling automatic DNS through VPN")
	fs.StringVar(&f.hints, "hints", "/opt/etc/vward/route-engine/hints-catalog.tsv", "the domain sources of blocked sites (itdog, Re:filter, antifilter; v2fly left out); empty: none")
	fs.StringVar(&f.serviceCatalog, "service-catalog", "/opt/share/vward/console/services-catalog.json", "service membership catalog")
	fs.StringVar(&f.serviceBindings, "service-bindings", "", "local functional service bindings; use the bundled scope if the file is absent")
	fs.StringVar(&f.perDomainIf, "per-domain-if", "", "file selecting legacy per-domain routing")
	fs.StringVar(&f.serviceEntry, "service-entry", "", "installed admission entry for grouped route writes")
	fs.BoolVar(&f.reconcile, "reconcile", true, "take names out again once they open directly (3 checks in a row)")
	fs.StringVar(&f.ownedPath, "owned", "/opt/var/lib/vward/core-adaptive/owned.json", "the names Autopodbor added itself")
	fs.StringVar(&f.shellPersist, "shell-persist", "/opt/var/lib/vward/route-engine/adaptive-persist.txt", "the shell engine's list, taken over once")
	fs.IntVar(&f.workers, "workers", 3, "names checked at the same time")
	fs.IntVar(&f.limit, "limit", 290, "names the group may hold (Keenetic keeps 300)")
	fs.DurationVar(&f.batch, "batch", 10*time.Second, "names found within this go as one batch")
	fs.DurationVar(&f.saveEvery, "save-every", 30*time.Minute, "configuration saved at most this often")
	fs.DurationVar(&f.refresh, "refresh", 5*time.Minute, "the router's groups read again this often")
	fs.DurationVar(&f.reconcileTick, "reconcile-tick", 5*time.Minute, "how often the names due for a check are looked at")
	fs.DurationVar(&f.timeout, "timeout", 3*time.Second, "one check (connection, TLS, answer), as the shell engine's 3 s")
	fs.Parse(args)
	if f.wan == "" {
		f.wan = adaptive.DefaultRouteDev()
	}
	return f, fs
}

func checkHost(args []string) {
	f, fs := parseAdaptive("check-host", args)
	if fs.NArg() != 1 || f.tunDev == "" || f.wan == "" {
		fmt.Fprintln(os.Stderr, "usage: vward-core check-host --tunnel-dev DEV [--wan DEV] HOST")
		os.Exit(2)
	}
	r := router.New(rci.New(f.rciAddr, true), true)
	cfg := adaptive.DefaultConfig()
	cfg.Group, cfg.WanDev, cfg.TunnelDev = f.group, f.wan, f.tunDev
	cfg.DNSBlock = func() bool { return f.dnsBlockOff == "" || !anyExists([]string{f.dnsBlockOff}) }
	e := adaptive.New(cfg, adaptive.NewProber(f.timeout, f.dns))
	if m, err := r.Read([]string{"groups", "routes", "doh"}); err == nil {
		e.SetConfig(m)
	} else {
		fmt.Printf("ROUTER=UNREAD\tWHY=%v\n", err)
	}
	if f.hints != "" {
		hs := &adaptive.Hints{Path: f.hints}
		if _, err := hs.Reload(); err == nil {
			e.SetHints(hs.Set())
			fmt.Printf("HINTS=%d\n", hs.Len())
		}
	}
	t0 := time.Now()
	res := e.Check(context.Background(), fs.Arg(0))
	fmt.Printf("HOST=%s\nRESULT=%s\nWHY=%s\nMS=%s\n", res.Host, res.Outcome, res.Why, ms(time.Since(t0)))
	if res.DNSBlock != "" {
		fmt.Printf("SANDBOX_DNS_BLOCK=%s\n", res.DNSBlock)
	}
}

func runAdaptive(args []string) {
	f, _ := parseAdaptive("adaptive", args)
	if f.tunDev == "" || f.wan == "" {
		fmt.Fprintln(os.Stderr, "adaptive: --tunnel-dev is needed, and --wan when there is no default route")
		os.Exit(2)
	}
	lock, err := os.OpenFile("/tmp/vward-core-adaptive.lock", os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil || syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		fmt.Fprintln(os.Stderr, "adaptive: already running")
		os.Exit(1)
	}
	defer lock.Close()
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	if err := runAdaptiveWorker(ctx, f, nil, nil); err != nil {
		os.Exit(1)
	}
}

// runAdaptiveWorker is the installed adaptive worker; the two dependencies
// are process-local seams for isolated tests. Normal CLI supplies neither.
func runAdaptiveWorker(parent context.Context, f *adaptiveFlags, openCapture func() (dnsCapture, error), source lifecycleSource) error {
	ctx, stop := context.WithCancel(parent)
	defer stop()
	log := &eventLog{path: f.logPath}
	r := router.New(rci.New(f.rciAddr, !f.apply), true)
	j := &journal.Journal{Dir: f.jdir}
	cfg := adaptive.DefaultConfig()
	cfg.Group, cfg.WanDev, cfg.TunnelDev = f.group, f.wan, f.tunDev
	cfg.DNSAuto = f.dnsAutoPath != "" && f.apply && adaptive.IsDNSAutoTunnel(f.tunDev)
	autoDNSOn := func() bool {
		return cfg.DNSAuto && (f.dnsAutoOff == "" || !anyExists([]string{f.dnsAutoOff}))
	}
	cfg.DNSBlock = func() bool {
		return autoDNSOn() || f.dnsBlockOff == "" || !anyExists([]string{f.dnsBlockOff})
	}
	e := adaptive.New(cfg, adaptive.NewProber(f.timeout, f.dns))
	w := &adaptive.Writer{R: r, J: j, Group: f.group, Limit: f.limit, Observe: !f.apply, SaveEvery: f.saveEvery, KeepOps: 50}
	// The Panel's switch (adaptive.disabled) is a file: looked at with every batch, so «выкл» stops
	// the writes within seconds and «вкл» brings them back, without a restart (before fix.39 the
	// running core went on writing until its next start).
	observeIf := splitList(f.observeIf)
	blocked, paused := false, f.apply && anyExists(observeIf)
	modeOf := func() string {
		if !f.apply || blocked || paused {
			return "observe"
		}
		return "apply"
	}
	w.Observe = modeOf() == "observe"
	log.put("START", "-", fmt.Sprintf("mode=%s lan=%s wan=%s tunnel=%s group=%s", modeOf(), f.lan, f.wan, f.tunDev, f.group))
	if err := j.Gate(); err != nil {
		log.put("JOURNAL_BLOCKED", "-", err.Error()+" (vward-core recover)")
		blocked, w.Observe = true, true
	}
	_, ownedErr := os.Stat(f.ownedPath)
	firstStart := os.IsNotExist(ownedErr)
	owned, err := adaptive.LoadOwned(f.ownedPath)
	if err != nil {
		log.put("OWNED_UNREAD", f.ownedPath, err.Error()+" (starting an empty list)")
	}
	var omu sync.Mutex // owned, the writer and the mode: one change at a time
	var applyOn atomic.Bool
	// syncMode (omu held): the switch file read again.
	syncMode := func() {
		if p := f.apply && anyExists(observeIf); p != paused {
			paused = p
			if p {
				log.put("MODE", "-", "observe: Autopodbor is switched off, nothing is written")
			} else {
				log.put("MODE", "-", modeOf())
			}
		}
		w.Observe = modeOf() == "observe"
		applyOn.Store(!w.Observe)
	}
	// «Реклама и счётчики» in the sandbox (owner 13.11.2026; the rule «сначала песочница»): the
	// names of ads.txt are only named - what would not be sent to the VPN and what would be
	// taken out of it. Nothing is changed: they are added and kept as before.
	var ads, adsAct atomic.Bool
	adsKnown := false
	// syncAds (omu held): the sandbox's file read again; the names marked for the Panel.
	syncAds := func() {
		// «Вкл» (fix.39.5, owner 17.11.2026): new adverts and counters are not added; the marks stay.
		act := f.adsOnIf != "" && anyExists([]string{f.adsOnIf})
		on := act || (f.adsIf != "" && anyExists([]string{f.adsIf}))
		turned := on != ads.Load() || act != adsAct.Load() || !adsKnown
		ads.Store(on)
		adsAct.Store(act)
		adsKnown = true
		if owned.Mark(on) {
			if err := owned.Save(); err != nil {
				log.put("OWNED_UNSAVED", f.ownedPath, err.Error())
			}
		}
		if turned && act {
			log.put("AD_MODE", "-", "on: adverts and counters are not sent to the VPN; the names already in the group stay")
		} else if turned && on {
			names := owned.Ads()
			log.put("SANDBOX_AD_GROUP", "-", fmt.Sprintf("would take out of the VPN %d of %d%s", len(names), len(owned.Names), someNames(names, 12)))
		}
	}
	const ownedEvery = 30 * time.Minute
	ownedSaved := time.Now()
	inGroup := func(m *ndm.Model) map[string]bool {
		out := map[string]bool{}
		if g, ok := m.Groups[f.group]; ok {
			for _, d := range g.Include {
				out[d] = true
			}
		}
		return out
	}
	// The names of the domain sources: read at start and again when the nightly update rewrote
	// the file (looked at with every reread of the router's groups).
	hs := &adaptive.Hints{Path: f.hints}
	reloadHints := func() {
		if f.hints == "" {
			return
		}
		changed, err := hs.Reload()
		if err != nil {
			log.put("HINTS_UNREAD", f.hints, err.Error())
			return
		}
		if changed {
			e.SetHints(hs.Set())
			log.put("HINTS", "-", fmt.Sprintf("names=%d", hs.Len()))
		}
	}
	reloadHints()
	var checkEmptyMemberGroup func(*ndm.Model)
	var refreshMu sync.Mutex
	var lastNativeRouteSummary string
	observeNativeRoutes := func(m *ndm.Model) {
		summary := adaptive.NativeRouteSummary(m)
		if summary != lastNativeRouteSummary {
			log.put("NATIVE_ROUTE_OBSERVATION", "-", summary)
			lastNativeRouteSummary = summary
		}
	}
	refresh := func() *ndm.Model {
		refreshMu.Lock()
		defer refreshMu.Unlock()
		m, err := r.Read([]string{"groups", "routes", "doh"})
		if err != nil {
			if f.dnsAutoPath != "" {
				_ = os.Remove(f.dnsAutoPath)
			}
			log.put("ROUTER_UNREAD", "-", err.Error())
			observeNativeRoutes(nil)
			return nil
		}
		e.SetConfig(m)
		observeNativeRoutes(m)
		omu.Lock()
		if gone := owned.Forget(inGroup(m), time.Now()); len(gone) > 0 {
			for _, h := range gone {
				log.put("OWNER_REMOVED", h, "taken out of "+f.group+" by the owner: not put back for 30 days")
				e.Refuse(h, adaptive.RefuseFor)
			}
			owned.Save()
		}
		syncMode()
		var dnsTargets []string
		if autoDNSOn() && modeOf() == "apply" {
			dnsTargets = e.DNSAutoTargets(owned)
		}
		if err := adaptive.SaveDNSAutoTargets(f.dnsAutoPath, f.tunDev, dnsTargets); err != nil {
			log.put("DNS_AUTO_STATE_FAILED", "-", err.Error())
		}
		omu.Unlock()
		if _, ok := m.Groups[f.group]; !ok || len(m.RoutesOf(f.group)) == 0 {
			log.put("NO_ROUTE", f.group, "the group is missing or not routed to the VPN: nothing is added")
		}
		if checkEmptyMemberGroup != nil {
			checkEmptyMemberGroup(m)
		}
		return m
	}
	initial := refresh()
	for initial == nil {
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(30 * time.Second):
			initial = refresh()
		}
	}
	for h, left := range owned.StillRefused(time.Now()) {
		e.Refuse(h, left)
	}
	if m, err := r.Read([]string{"groups"}); err == nil {
		omu.Lock()
		if n := owned.ImportShell(f.shellPersist, inGroup(m), time.Now()); n > 0 {
			log.put("OWNED_IMPORTED", f.shellPersist, fmt.Sprintf("%d names the shell engine added", n))
			owned.Save()
		}
		// The first start: the names already in the group are rechecked as the shell engine did;
		// the list is saved even when empty, so names added by hand later are never taken.
		if firstStart {
			n := owned.AdoptGroup(inGroup(m), time.Now())
			log.put("OWNED_ADOPTED", f.group, fmt.Sprintf("%d names already in the group, rechecked from now on", n))
			owned.Save()
		}
		omu.Unlock()
	}
	omu.Lock()
	syncAds()
	omu.Unlock()
	serviceInputs, err := loadServiceInputs(f.serviceCatalog, f.serviceBindings)
	if err != nil {
		log.put("SERVICE_BINDINGS_UNREAD", "-", err.Error())
	}
	var memberCatalog *adaptive.ServiceCatalog
	if serviceInputs != nil {
		memberCatalog = serviceInputs.catalog
	} else if err == nil {
		memberCatalog, err = readServiceCatalog(f.serviceCatalog)
		if err != nil {
			log.put("SERVICE_CATALOG_UNREAD", "-", err.Error())
		}
	}
	var memberMu sync.Mutex
	memberSeen := make(map[string]time.Time)
	var memberNext time.Time
	tryMember := func(id string, observed adaptive.Result) {
		memberMu.Lock()
		now := time.Now()
		key := memberObservationKey(id, observed)
		if now.Before(memberSeen[key]) {
			memberMu.Unlock()
			return
		}
		if now.Before(memberNext) {
			memberMu.Unlock()
			if observed.Outcome != adaptive.Skip {
				e.Forget(observed.Host)
			}
			return
		}
		if len(memberSeen) >= 1024 {
			clear(memberSeen)
		}
		memberSeen[key] = now.Add(5 * time.Minute)
		memberNext = now.Add(f.batch)
		memberMu.Unlock()
		if !applyOn.Load() || f.serviceEntry == "" {
			log.put("WOULD_USE_SERVICE_LIST", id, observed.Host)
			return
		}
		omu.Lock()
		msg, err := dispatchServiceOperationOutput(f.serviceEntry, serviceOperation{
			Kind: "member", Service: id, Tunnel: f.tunDev, Observed: observed,
		})
		omu.Unlock()
		if err != nil {
			var deferred *serviceOperationDeferred
			if errors.As(err, &deferred) {
				log.put("SERVICE_LIST_DEFERRED", id, "host="+observed.Host+" reason="+deferred.reason)
				return
			}
			log.put("SERVICE_LIST_FAILED", id, observed.Host+" "+err.Error())
			return
		}
		log.put("SERVICE_LIST_VERIFIED", id, msg)
		if strings.HasSuffix(msg, "result=added") {
			refresh()
		}
	}
	perDomain := func() bool {
		return f.perDomainIf != "" && anyExists([]string{f.perDomainIf})
	}
	var memberCleanupAt time.Time // protected by refreshMu
	checkEmptyMemberGroup = func(m *ndm.Model) {
		if perDomain() || !applyOn.Load() || f.serviceEntry == "" || time.Now().Before(memberCleanupAt) {
			return
		}
		for _, group := range m.GroupOrder {
			if len(m.RoutesOf(group)) != 0 || !adaptive.CanPruneServiceGroup(j, group, m.Groups[group]) {
				continue
			}
			memberCleanupAt = time.Now().Add(f.refresh)
			omu.Lock()
			err := dispatchServiceOperation(f.serviceEntry, serviceOperation{Kind: "member-cleanup", Group: group})
			omu.Unlock()
			if err != nil {
				log.put("SERVICE_LIST_CLEANUP_FAILED", group, err.Error())
			} else {
				log.put("SERVICE_LIST_REMOVED", group, "empty and unreferenced")
			}
			return
		}
	}
	applyService := func(request serviceOperation, admission ...func() bool) bool {
		if !applyOn.Load() || f.serviceEntry == "" {
			log.put("WOULD_ROUTE_SERVICE", request.Service, request.Kind)
			return false
		}
		omu.Lock()
		// The background decision may have waited behind a native writer.
		// Re-evaluate the exact same admission while owning the old lock.
		for _, check := range admission {
			if !check() {
				omu.Unlock()
				log.put("SERVICE_ROUTE_HELD", request.Service, "background admission changed")
				return false
			}
		}
		err := dispatchServiceOperation(f.serviceEntry, request)
		omu.Unlock()
		if err != nil {
			log.put("SERVICE_ROUTE_FAILED", request.Service, err.Error())
			return false
		}
		if request.Kind == "complete" {
			log.put("SERVICE_LIST_VERIFIED", request.Service, "group="+request.Group+" route=auto")
		} else {
			log.put("SERVICE_ROUTE_VERIFIED", request.Service, request.Kind)
		}
		return true
	}
	serviceSnapshot := router.New(rci.New(f.rciAddr, true), true)
	syncServices := func() {
		if serviceInputs == nil {
			return
		}
		model, err := serviceSnapshot.Read([]string{"groups", "routes"})
		if err != nil {
			log.put("SERVICE_SELECTIONS_UNREAD", "-", err.Error())
			return
		}
		changed := false
		if perDomain() {
			for id, record := range newServiceRecoveryRounds(serviceInputs).owned(j, model) {
				changed = applyService(serviceOperation{Kind: "withdraw", Service: id, Tunnel: f.tunDev, Image: &record.Image}) || changed
			}
		} else if plan, err := serviceInputs.selectionPlan(own.Default(), model, f.tunDev); err != nil {
			log.put("SERVICE_SELECTIONS_UNREAD", "-", err.Error())
		} else {
			for id, reason := range plan.refused {
				log.put("SERVICE_ROUTE_FAILED", id, reason.Error())
			}
			for _, request := range plan.operations {
				changed = applyService(request) || changed
			}
		}
		if changed {
			refresh()
		}
	}
	var lastLifecycle string
	var lifecycleHeldKey string
	var lifecycleHeldAt time.Time
	runLifecycle := func(model *ndm.Model) {
		// A live narrow read exists even without the independent inventory needed
		// for mutations. Reuse it for an origin-neutral observation, with no network
		// work under the writer lock and no way to promote the result to Apply.
		if source == nil {
			if f.apply && !perDomain() && serviceInputs != nil {
				// A failed runtime proof must not repeatedly fetch the full
				// configuration every refresh. Existing cadence only; changed
				// native membership bypasses this in-memory 15-minute backoff.
				if lifecycleHeldKey != "" && time.Since(lifecycleHeldAt) < 15*time.Minute {
					selections, e := readServiceSelections(own.Default())
					if e == nil && nativeLifecycleCandidateKey(model, serviceInputs, selections, f.tunDev) == lifecycleHeldKey {
						return
					}
				}
				omu.Lock()
				syncMode()
				result := nativeLifecycleMove(ctx, r, j, f, serviceInputs, model, func() bool { syncMode(); return applyOn.Load() && !perDomain() })
				if j.Gate() != nil {
					blocked = true
					syncMode()
				}
				omu.Unlock()
				if result.State == "hold" && nativeLifecycleHoldBackoff(result.Reason) && model != nil {
					selections, e := readServiceSelections(own.Default())
					lifecycleHeldKey = ""
					if e == nil {
						lifecycleHeldKey = nativeLifecycleCandidateKey(model, serviceInputs, selections, f.tunDev)
					}
					lifecycleHeldAt = time.Now()
				} else {
					lifecycleHeldKey = ""
				}
				if result.State == "hold" && (nativeLifecycleHoldBackoff(result.Reason) || result.Reason == "native_write_unconfirmed") {
					if lastLifecycle != result.Reason {
						log.put("DOMAIN_LIST_LIFECYCLE_HELD", "-", "reason="+result.Reason)
						lastLifecycle = result.Reason
					}
					return
				}
				if result.State == "destination_saved" || result.State == "moved" {
					event := "DOMAIN_LIST_DESTINATION_SAVED"
					if result.State == "moved" {
						event = "DOMAIN_LIST_SAME_PATH_MOVED"
					}
					log.put(event, "-", result.Reason)
					refresh() // invalidate the worker model after the native write
					return
				}
			}
			reason := "running_inventory_unverified"
			var classify func(string) (string, string)
			if memberCatalog != nil {
				classify = memberCatalog.MemberService
			}
			if obs, ok := domaininventory.CurrentSummary(model, classify); ok {
				reason = "saved_and_reference_inventory_unverified " + obs
			}
			if legacy := perDomain(); legacy {
				reason += " mode=per_domain"
			}
			if reason != lastLifecycle {
				log.put("DOMAIN_LIST_LIFECYCLE_HELD", "-", "reason="+reason)
				lastLifecycle = reason
			}
			return
		}
		omu.Lock()
		syncMode()
		result := lifecycleCycle(ctx, source, model, applyOn.Load(), perDomain(), time.Now())
		omu.Unlock()
		state := strings.ToUpper(result.State)
		if result.State == "hold" {
			state = "HELD"
		}
		key := state + ":" + result.Reason
		if key != lastLifecycle || result.State == "committed" {
			log.put("DOMAIN_LIST_LIFECYCLE_"+state, "-", "reason="+result.Reason)
			lastLifecycle = key
		}
	}
	syncServices()
	runLifecycle(initial)
	if openCapture == nil {
		openCapture = func() (dnsCapture, error) {
			capture, err := adaptive.OpenCapture(f.lan)
			if err != nil {
				return nil, err
			}
			return capture, nil
		}
	}
	capt, err := openCapture()
	if err != nil {
		log.put("CAPTURE_FAILED", f.lan, err.Error())
		log.flush()
		return err
	}

	names := make(chan string, 512)
	captureDone := make(chan struct{})
	go func() {
		defer close(captureDone)
		recent := map[string]time.Time{}
		last := time.Now()
		err := readCapture(ctx, capt, openCapture, 5*time.Second, func(event, detail string) {
			log.put(event, f.lan, detail)
		}, func(n string) {
			now := time.Now()
			if now.Sub(last) > time.Minute {
				for h, t := range recent {
					if now.Sub(t) > 30*time.Second {
						delete(recent, h)
					}
				}
				last = now
			}
			if now.Sub(recent[n]) < 30*time.Second {
				return
			}
			recent[n] = now
			select {
			case names <- n:
			default: // a burst: the name comes again with its next query
			}
		})
		if err != nil {
			stop()
		}
	}()

	var mu sync.Mutex
	pending := map[string]string{} // name -> why it did not open directly
	pendingDNS := map[string]bool{}
	// A name found while no write happened for a batch's time is written at once (fix.39.2: the
	// first blocked site waited up to 10 s for the ticker); the ones that follow within the batch
	// time go together, as before - at most one write a batch time.
	kick := make(chan struct{}, 1)
	// An hour's summary (owner 12.11.2026): whether Autopodbor works at all is seen in the journal
	// even when nothing changes - names seen, checked, and how the checks ended.
	stats := map[string]int{}
	count := func(k string, n int) { mu.Lock(); stats[k] += n; mu.Unlock() }
	last := map[string]adaptive.Outcome{}
	checkConfiguredDNS := func(host string) {
		if applyOn.Load() && autoDNSOn() && e.CheckConfiguredDNS(ctx, host) {
			refresh()
		}
	}
	var foregroundChecks atomic.Int32
	var wg sync.WaitGroup
	for i := 0; i < f.workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-ctx.Done():
					return
				case n := <-names:
					foregroundChecks.Add(1)
					res := e.Check(ctx, n)
					foregroundChecks.Add(-1)
					count("seen", 1)
					byDomain := perDomain()
					id, reason, handled := routeCapturedEvidence(res, byDomain, memberCatalog, checkConfiguredDNS)
					request, err := serviceInputs.routeObservation(res, byDomain, f.tunDev)
					if err != nil {
						log.put("SERVICE_ROUTE_FAILED", res.Host, err.Error())
						continue
					}
					if request.Kind != "" {
						if applyService(request) {
							refresh()
						} else {
							e.Forget(res.Host)
						}
						continue
					}
					if id != "" {
						tryMember(id, res)
					}
					if reason != "" && res.Outcome != adaptive.Skip {
						log.put("SERVICE_LIST_SKIPPED", res.Host, reason)
					}
					if handled {
						continue
					}
					// The owner's «Вкл»: an advert or a counter is not added to the group.
					skipAd := res.Outcome == adaptive.Add && res.Ad != "" && adsAct.Load()
					mu.Lock()
					stats["checked"]++
					stats[string(res.Outcome)]++
					if last[res.Host] != res.Outcome {
						log.put(string(res.Outcome), res.Host, res.Why)
						last[res.Host] = res.Outcome
						if skipAd {
							stats["ads_skipped"]++
							log.put("AD_SKIP", res.Host, "not sent to the VPN: an advert or a counter ("+res.Ad+")")
						} else if res.Outcome == adaptive.Add && res.Ad != "" && ads.Load() {
							stats["ads_would_skip"]++
							log.put("SANDBOX_AD_SKIP", res.Host, "would not send to the VPN: an advert or a counter ("+res.Ad+")")
						}
						if d, why, ok := strings.Cut(res.DNSBlock, "|"); ok {
							stats["dnsblock_would"]++
							log.put("SANDBOX_DNS_BLOCK", res.Host, "would send to the VPN with its DNS through the tunnel ("+d+"): "+why)
						}
					}
					dnsConfirmed := res.DNSAuto && autoDNSOn()
					if (res.Outcome == adaptive.Add && !skipAd) || dnsConfirmed {
						pending[res.Host] = res.Direct
						if dnsConfirmed {
							pending[res.Host] = res.Why
						}
						pendingDNS[res.Host] = dnsConfirmed
						select {
						case kick <- struct{}{}:
						default:
						}
					}
					if len(last) > 4096 {
						last = map[string]adaptive.Outcome{}
					}
					mu.Unlock()
				}
			}
		}()
	}

	if f.reconcile {
		rc := adaptive.DefaultReconcile()
		rc.TunnelDev = f.tunDev
		rc.DNSBlock = cfg.DNSBlock
		prober := adaptive.NewProber(f.timeout, f.dns)
		prober.ReceiveLimit = 96 << 10
		var serviceRounds *serviceRecoveryRounds
		var serviceRouter *router.RCI
		if serviceInputs != nil {
			serviceRounds = newServiceRecoveryRounds(serviceInputs)
			serviceRouter = router.New(rci.New(f.rciAddr, true), true)
		}
		memberRouter := router.New(rci.New(f.rciAddr, true), false)
		var memberChecks adaptive.MemberChecks
		var vpnDownSaid time.Time
		var loadPrevious backgroundSample
		serviceBudget := backgroundBudget{tick: f.reconcileTick, refillAt: time.Now()}
		var nextEmptyServiceRead time.Time
		var lastBackgroundReason string
		backgroundForegroundQuiet := func() bool { return foregroundChecks.Load() == 0 && len(names) == 0 }
		backgroundPermit := func() bool { return backgroundForegroundQuiet() && backgroundHealth(f.wan) }
		invalidateBackground := func() {
			if serviceRounds != nil {
				serviceRounds.pause()
			}
			memberChecks = adaptive.MemberChecks{}
			omu.Lock()
			for _, n := range owned.Names {
				n.Streak, n.LastOK, n.VPNFail, n.LastVPNFail = 0, time.Time{}, 0, time.Time{}
			}
			omu.Unlock()
		}
		backgroundNotice := func(reason string) {
			if reason == lastBackgroundReason {
				return
			}
			lastBackgroundReason = reason
			if reason == "" {
				log.put("BACKGROUND_RECHECK_READY", "-", "fresh low-load WAN/DNS observation")
			} else {
				log.put("BACKGROUND_RECHECK_HOLD", "-", reason)
			}
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			tick := time.NewTicker(f.reconcileTick)
			defer tick.Stop()
			for {
				select {
				case <-ctx.Done():
					return
				case <-tick.C:
				}
				// Read only kernel counters and the existing WAN guard's
				// completed receipt. First/stale/overloaded sample is HOLD.
				sample, sampleErr := backgroundReadSample(f.wan, f.lan)
				reason := "load_sample_unknown"
				if sampleErr == nil {
					reason = backgroundLoadReason(loadPrevious, sample, 2*f.reconcileTick)
					loadPrevious = sample
				} else {
					loadPrevious = backgroundSample{}
				}
				health := backgroundHealth(f.wan)
				invalid := !health || reason == "load_sample_unknown" || reason == "load_sample_stale" || reason == "cpu_sample_unknown" || reason == "interface_sample_unknown"
				if !health {
					reason = "wan_dns_unverified"
					// Avoid permanent phase-lock with the once-a-minute WAN
					// guard. Delay this same ticker, never create another
					// wake or poll. Ordinary sampling resumes next tick.
					if !backgroundMarkerAbsent("/tmp/vward-wan-guard.lock.d") {
						tick.Reset(f.reconcileTick + 17*time.Second)
					}
				} else if reason == "" && !backgroundForegroundQuiet() {
					reason = "foreground_busy"
				}
				backgroundNotice(reason)
				if reason != "" {
					// A temporary resource pause costs no confirmations; an
					// invalid health/counter frame invalidates all evidence.
					// Expiry is also checked before the next permitted round.
					if invalid {
						invalidateBackground()
					}
					continue
				}
				tick.Reset(f.reconcileTick)
				// The new whole-day work consumes a pre-existing batch's
				// turn instead of adding probes to it. Reserve before RCI,
				// including a failed/unavailable read; empty queue backs off.
				now := time.Now()
				serviceActive := serviceRounds != nil && !perDomain() && !anyExists(observeIf)
				if serviceRounds != nil && !serviceActive {
					serviceRounds.pause()
				}
				serviceTurn := serviceActive && !now.Before(nextEmptyServiceRead) && serviceBudget.reserve(now)
				if serviceTurn {
					var routes map[string]adaptive.OwnedServiceRoute
					var selections map[string]serviceSelection
					model, readErr := serviceRouter.Read([]string{"groups", "routes"})
					if readErr == nil {
						selections, readErr = readServiceSelections(own.Default())
					}
					if readErr != nil || !backgroundPermit() || perDomain() || anyExists(observeIf) {
						serviceRounds.pause()
						nextEmptyServiceRead = now.Add(10 * time.Minute)
						continue
					}
					routes = serviceRounds.recoverable(j, model)
					roundCtx, cancel := context.WithTimeout(ctx, 30*time.Second)
					id, decision, err := serviceRounds.recheck(roundCtx, now, true, routes, selections,
						func(ctx context.Context, host, path string) adaptive.ProbeResult {
							if !backgroundPermit() || perDomain() || anyExists(observeIf) {
								return adaptive.ProbeResult{Verdict: adaptive.Unknown, Why: "background admission changed"}
							}
							return prober.ProbeWANFunction(ctx, host, f.wan, path)
						})
					cancel()
					if err != nil {
						log.put("SERVICE_RECHECK_FAILED", id, err.Error())
					} else if id == "" {
						delay := 30 * time.Minute
						if len(routes) > 0 {
							delay = 10 * time.Minute
						}
						nextEmptyServiceRead = now.Add(delay)
					} else if decision.Policy == adaptive.ServiceDirect {
						// This remains only a proposal to the established,
						// independently verified native writer. No new writer.
						if !backgroundPermit() || perDomain() || anyExists(observeIf) {
							serviceRounds.pause()
							continue
						}
						record := routes[id]
						if applyService(serviceOperation{Kind: "return", Service: id, Tunnel: f.tunDev, Image: &record.Image}, func() bool {
							syncMode()
							return applyOn.Load() && backgroundPermit() && !perDomain() && !anyExists(observeIf)
						}) {
							refresh()
						}
					}
					continue
				}

				omu.Lock()
				// The checks themselves run without the lock held for long: a copy of what is due.
				snap := &adaptive.Owned{Names: map[string]*adaptive.Name{}}
				for h, n := range owned.Names {
					c := *n
					// Do not combine old confirmations across a long pause.
					if c.LastOK.After(now) || now.Sub(c.LastOK) > 2*rc.Every {
						c.Streak, c.LastOK = 0, time.Time{}
					}
					if c.LastVPNFail.After(now) || now.Sub(c.LastVPNFail) > 2*rc.Every {
						c.VPNFail, c.LastVPNFail = 0, time.Time{}
					}
					snap.Names[h] = &c
				}
				omu.Unlock()
				// The streak before this round: a name that stays blocked (it was 0 and is 0) is no news.
				prev := make(map[string]int, len(snap.Names))
				for h, n := range snap.Names {
					prev[h] = n.Streak
				}
				remove, ev := adaptive.Reconcile(ctx, snap, prober, f.wan, rc, time.Now())
				if ctx.Err() != nil || !backgroundPermit() {
					// A failed/time-limited round does not lend a successful
					// prefix to a writer after telemetry became invalid.
					invalidateBackground()
					continue
				}
				omu.Lock()
				if !backgroundPermit() {
					omu.Unlock()
					invalidateBackground()
					continue
				}
				for h, n := range snap.Names {
					if cur, ok := owned.Names[h]; ok {
						cur.Streak, cur.LastOK, cur.Checked = n.Streak, n.LastOK, n.Checked
						cur.Why, cur.VPNFail, cur.LastVPNFail = n.Why, n.VPNFail, n.LastVPNFail
					}
				}
				// A VPN that does not answer its control sites: said once an hour, not every round.
				if maintLog(prev, ev, rc.Threshold, log.put) && time.Since(vpnDownSaid) >= time.Hour {
					vpnDownSaid = time.Now()
					log.put("MAINT_VPN_DOWN", "-", "the control sites do not open through the VPN: names that fail through it are not counted")
				}
				syncMode()
				dnsChanged := false
				if autoDNSOn() && modeOf() == "apply" {
					for _, event := range ev {
						if name := owned.Names[event.Host]; event.Event == "DNS_AUTO_CONFIRMED" && name != nil && name.DNSVia != f.tunDev {
							name.DNSVia = f.tunDev
							dnsChanged = true
						}
					}
				}
				if len(remove) > 0 {
					lines := removalLines(ev)
					b, err := w.Remove(remove, time.Now())
					switch {
					case err != nil:
						count("write_failed", 1)
						log.put("REMOVE_FAILED", strings.Join(remove, ","), err.Error())
					case b != nil:
						for _, h := range b.Removed {
							l := lines[h]
							if l.drop {
								count("dropped", 1)
								log.put("DROPPED", h, l.why)
							} else {
								count("removed", 1)
								log.put("REMOVED", h, l.why)
							}
							delete(owned.Names, h)
							e.Forget(h)
						}
						for _, h := range b.Would {
							if l := lines[h]; l.drop {
								log.put("WOULD_DROP", h, l.why)
							} else {
								log.put("WOULD_REMOVE", h, l.why)
							}
						}
					}
				}
				// Save routine maintenance on the existing USB cadence, and removals at once.
				// DNS evidence is published to the runtime snapshot below without waiting for USB.
				if len(remove) > 0 || time.Since(ownedSaved) >= ownedEvery {
					owned.Save()
					ownedSaved = time.Now()
				}
				omu.Unlock()
				if dnsChanged || len(remove) > 0 {
					refresh()
				}
				var operations []string
				if memberCatalog != nil && backgroundPermit() && !perDomain() && applyOn.Load() && f.serviceEntry != "" && f.wan != "" {
					operations = j.SavedMembershipOperations()
				}
				if len(operations) != 0 {
					model, err := memberRouter.Read(nil)
					if err != nil {
						memberChecks = adaptive.MemberChecks{}
						log.put("SERVICE_LIST_RECHECK_FAILED", "-", err.Error())
					} else {
						entry := memberCatalog.RetirementCandidate(model, j, operations, f.tunDev)
						etc := filepath.Dir(f.perDomainIf)
						if entry.Host == "" || checkMemberRetirement(own.Default(), etc, entry.Group) != nil {
							memberChecks = adaptive.MemberChecks{}
						} else {
							if !backgroundPermit() {
								memberChecks = adaptive.MemberChecks{}
								continue
							}
							memberCtx, memberCancel := context.WithTimeout(ctx, 10*time.Second)
							result := prober.ProbeWANFunction(memberCtx, entry.Host, f.wan, "/")
							finished := memberCtx.Err() == nil
							memberCancel()
							if !finished || !backgroundPermit() {
								memberChecks = adaptive.MemberChecks{}
								continue
							}
							ready := memberChecks.Observe(entry, time.Now(), result)
							log.put("SERVICE_LIST_RECHECK", entry.Host,
								fmt.Sprintf("group=%s direct=%s checks=%d", entry.Group, result.Verdict, memberChecks.Count))
							if ready && backgroundPermit() {
								omu.Lock()
								syncMode()
								if !applyOn.Load() || perDomain() || !backgroundPermit() {
									omu.Unlock()
									memberChecks = adaptive.MemberChecks{}
									continue
								}
								err := dispatchServiceOperation(f.serviceEntry, serviceOperation{Kind: "member-retire", Checks: &memberChecks})
								omu.Unlock()
								memberChecks = adaptive.MemberChecks{}
								if err != nil {
									log.put("SERVICE_LIST_RETIRE_FAILED", entry.Host, err.Error())
								} else {
									log.put("SERVICE_LIST_RETIRED", entry.Host, entry.Group)
									refresh()
								}
							}
						}
					}
				} else {
					memberChecks = adaptive.MemberChecks{}
				}

			}
		}()
	}

	batch := time.NewTicker(f.batch)
	defer batch.Stop()
	reread := time.NewTicker(f.refresh)
	defer reread.Stop()
	hourly := time.NewTicker(time.Hour)
	defer hourly.Stop()
	summary := func() {
		mu.Lock()
		s := stats
		stats = map[string]int{}
		mu.Unlock()
		n := 0
		if m, err := r.Read([]string{"groups"}); err == nil && m.Groups[f.group] != nil {
			n = len(m.Groups[f.group].Include)
		}
		omu.Lock()
		owns := len(owned.Names)
		omu.Unlock()
		omu.Lock()
		mode := modeOf()
		omu.Unlock()
		log.put("STATS", "-", fmt.Sprintf("mode=%s seen=%d checked=%d direct_ok=%d vpn_only=%d vpn_fail=%d unknown=%d isp_unreliable=%d added=%d removed=%d write_failed=%d group=%d/%d own=%d dropped=%d ads_would_skip=%d",
			mode, s["seen"], s["checked"], s[string(adaptive.DirectOK)], s[string(adaptive.Add)],
			s[string(adaptive.TunnelFail)]+s[string(adaptive.TunnelUnstable)], s[string(adaptive.ProbeUnknown)],
			s[string(adaptive.ISPUnreliable)], s["added"], s["removed"], s["write_failed"], n, f.limit, owns, s["dropped"], s["ads_would_skip"]))
	}
	var lastBatch time.Time
	runBatch := func() {
		mu.Lock()
		var hosts []string
		why, dnsProof := pending, pendingDNS
		for h := range pending {
			hosts = append(hosts, h)
		}
		pending, pendingDNS = map[string]string{}, map[string]bool{}
		mu.Unlock()
		omu.Lock()
		syncMode()
		syncAds()
		if !autoDNSOn() {
			allowed := hosts[:0]
			for _, h := range hosts {
				if !dnsProof[h] {
					allowed = append(allowed, h)
				}
			}
			hosts = allowed
		}
		if len(hosts) > 0 {
			lastBatch = time.Now()
			tunnel := ""
			for _, h := range hosts {
				if dnsProof[h] {
					tunnel = f.tunDev
					break
				}
			}
			b, err := w.AddForTunnel(hosts, time.Now(), tunnel)
			switch {
			case err != nil:
				count("write_failed", 1)
				log.put("ADD_FAILED", strings.Join(hosts, ","), err.Error())
				for _, h := range hosts {
					e.Forget(h)
				}
			case b != nil:
				count("added", len(b.Added))
				for _, h := range b.Added {
					log.put("ADDED", h, f.group)
					name := &adaptive.Name{Added: time.Now(), Why: why[h]}
					if dnsProof[h] {
						name.DNSVia = f.tunDev
					}
					owned.Names[h] = name
				}
				if len(b.Added) > 0 {
					owned.Mark(ads.Load())
					if err := owned.Save(); err != nil {
						log.put("OWNED_UNSAVED", f.ownedPath, err.Error())
					}
				}
				for _, h := range b.Would {
					log.put("WOULD_ADD", h, f.group)
				}
				if len(b.Added) == 0 && len(b.Would) == 0 && b.Why != "" {
					log.put("ADD_SKIPPED", strings.Join(hosts, ","), b.Why)
				}
			}
		}
		saved, ferr := w.Flush(time.Now(), false)
		added := len(hosts) > 0
		omu.Unlock()
		if added {
			refresh()
		}
		if ferr != nil {
			log.put("SAVE_FAILED", "-", ferr.Error())
		} else if saved {
			log.put("SAVED", "-", "")
		}
	}
	for {
		select {
		case <-ctx.Done():
			if f.dnsAutoPath != "" {
				defer os.Remove(f.dnsAutoPath)
			}
			<-captureDone
			wg.Wait()
			summary()
			omu.Lock()
			defer omu.Unlock()
			if saved, err := w.Flush(time.Now(), true); err != nil {
				log.put("SAVE_FAILED", "-", err.Error())
			} else if saved {
				log.put("SAVED", "-", "at stop")
			}
			if err := owned.Save(); err != nil {
				log.put("OWNED_UNSAVED", f.ownedPath, err.Error())
			}
			log.put("STOP", "-", "")
			log.flush()
			return nil
		case <-reread.C:
			syncServices()
			runLifecycle(refresh())
			reloadHints()
			e.Prune()
			log.flush()
		case <-hourly.C:
			summary()
		case <-batch.C:
			runBatch()
		case <-kick:
			if writeNow(lastBatch, time.Now(), f.batch) {
				runBatch()
			}
		}
	}
}

// maintLog writes a reconcile round: one line a name only when something changed; a name that
// stays blocked (its streak was 0 and is 0) goes into one line a round with the count (owner's
// diagnostics 13.11.2026: the journal was nearly all «MAINT_DIRECT_FAIL … streak=0/3»). A check
// that failed through the VPN too is a step to removal: a line. Removals are written where the
// name is taken out. It returns whether the round found the VPN itself not working.
func maintLog(prev map[string]int, ev []adaptive.ReconcileEvent, threshold int, put func(code, host, detail string)) bool {
	still, unknown, vpnDown := 0, 0, false
	for _, x := range ev {
		switch x.Event {
		case "REMOVE", "DROP", "DNS_AUTO_CONFIRMED":
			continue
		case "VPN_DOWN":
			vpnDown = true
			continue
		case "VPN_FAIL":
			put("MAINT_NO_PATH", x.Host, fmt.Sprintf("fails=%d/%d %s", x.Streak, threshold, x.Why))
			continue
		case "SANDBOX_DNS_BLOCK":
			// The same line as for a new name (the Panel counts both): what would be done.
			if d, why, ok := strings.Cut(x.Why, "|"); ok {
				put("SANDBOX_DNS_BLOCK", x.Host, "would send to the VPN with its DNS through the tunnel ("+d+"): "+why)
			}
			continue
		}
		if (x.Event == "DIRECT_FAIL" || x.Event == "DIRECT_UNKNOWN") && prev[x.Host] == 0 && !strings.Contains(x.Why, "wrong-cert") {
			if x.Event == "DIRECT_FAIL" {
				still++
			} else {
				unknown++
			}
			continue
		}
		put("MAINT_"+x.Event, x.Host, fmt.Sprintf("streak=%d/%d %s", x.Streak, threshold, x.Why))
	}
	if still+unknown > 0 {
		put("MAINT_STILL_BLOCKED", "-", fmt.Sprintf("still=%d unknown=%d", still, unknown))
	}
	return vpnDown
}

// removal: how a name taken out is written - REMOVED (opens directly again; or DNS filters it)
// or DROPPED (opens through neither path).
type removal struct {
	drop bool
	why  string
}

func removalLines(ev []adaptive.ReconcileEvent) map[string]removal {
	out := map[string]removal{}
	for _, x := range ev {
		switch {
		case x.Event == "DROP":
			out[x.Host] = removal{true, "opens neither directly nor through the VPN: " + x.Why}
		case x.Event == "REMOVE" && x.Why == "dns blocked":
			out[x.Host] = removal{false, "dns blocked"}
		case x.Event == "REMOVE":
			out[x.Host] = removal{false, "opened directly 3 times in a row"}
		}
	}
	return out
}

const ownerListReason = "in the owner's list "

// An already configured route can need DNS repair even when service-list
// verification is unavailable, rate limited, or reports coverage without a write.
func routeCapturedEvidence(res adaptive.Result, perDomain bool, catalog *adaptive.ServiceCatalog,
	checkConfiguredDNS func(string)) (id, reason string, handled bool) {
	configured := res.Outcome == adaptive.Skip || res.Outcome == adaptive.Known
	if configured {
		checkConfiguredDNS(res.Host)
	}
	ownerList := res.Outcome == adaptive.Skip && strings.HasPrefix(res.Why, ownerListReason)
	if !perDomain && (res.Outcome == adaptive.Add || res.DNSAuto || ownerList) {
		if catalog == nil {
			return "", "", true
		}
		id, reason = catalog.MemberService(res.Host)
	}
	return id, reason, configured || res.Outcome == adaptive.Cached || id != "" || reason != ""
}

// Coverage observations are read-only and can share a verification window.
// Evidence for adding a new name still receives its own check per hostname.
func memberObservationKey(id string, observed adaptive.Result) string {
	if observed.Outcome == adaptive.Skip {
		return id + "/" + strings.TrimPrefix(observed.Why, ownerListReason)
	}
	return observed.Host
}

func splitList(s string) []string {
	var out []string
	for _, p := range strings.Split(s, ",") {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func anyExists(paths []string) bool {
	for _, p := range paths {
		if _, err := os.Stat(p); err == nil {
			return true
		}
	}
	return false
}

// someNames: «: a, b, c» with at most max names and how many more.
func someNames(names []string, max int) string {
	if len(names) == 0 {
		return ""
	}
	more := ""
	if len(names) > max {
		more = fmt.Sprintf(" and %d more", len(names)-max)
		names = names[:max]
	}
	return ": " + strings.Join(names, ", ") + more
}

// writeNow: a name found now is written at once when the last write was a batch time ago or
// more (or never); else it waits for the ticker with the names that follow.
func writeNow(last, now time.Time, every time.Duration) bool {
	return last.IsZero() || now.Sub(last) >= every
}
