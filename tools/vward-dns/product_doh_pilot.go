package main

import (
	"errors"
	"flag"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filtercmd"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

func pidText() string { return strconv.Itoa(os.Getpid()) }

// Finite current process identity prevents approvals surviving a crash/restart.
func pilotDoHApproval(dir string) string {
	f, n, e := filterpack.PrivateInput(dir, "doh-approved", 160)
	if e != nil {
		return ""
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 161))
	if e != nil || len(raw) != n {
		return ""
	}
	start, e := processIdentity(os.Getpid())
	if e != nil {
		return ""
	}
	prefix := pidText() + " " + start + " "
	s := strings.TrimSuffix(string(raw), "\n")
	if !strings.HasPrefix(s, prefix) || string(raw) != s+"\n" {
		return ""
	}
	rest := strings.Split(strings.TrimPrefix(s, prefix), " ")
	if len(rest) != 2 || !digestOK(rest[1]) {
		return ""
	}
	stamp, e := strconv.ParseInt(rest[0], 10, 64)
	now := time.Now().Unix()
	if e != nil || strconv.FormatInt(stamp, 10) != rest[0] || stamp > now || stamp < now-60 {
		return ""
	}
	return rest[1]
}
func pilotDoHSelection(args []string) error {
	f := flag.NewFlagSet("doh-pilot-selection", flag.ContinueOnError)
	scope := f.String("scope", "", "existing DNS scope")
	intent := f.String("service-intents", "", "saved intent")
	catalog := f.String("service-catalog", "", "saved endpoint catalog")
	inventory := f.String("service-inventory", "", "service inventory")
	if f.Parse(args) != nil || f.NArg() != 0 || *scope == "" || *intent == "" || *catalog == "" || *inventory == "" {
		return errors.New("complete scoped intent input required")
	}
	zones, e := readDoHScope(*scope)
	if e != nil {
		return e
	}
	h, e := filtercmd.SavedIntentSelection(*intent, *catalog, *inventory, func(d string) bool { return inScope(d, zones) })
	if e != nil {
		return e
	}
	fmt.Println(h)
	return nil
}

type dohPilotRuntime struct {
	dir         string
	scopeDigest string
	live        *filtercmd.ServicePlan
	build       func() (*filtercmd.ServicePlan, error)
	selection   func() (string, error)
	nextTry     time.Time
	attempted   string
	allowed     func(string) bool
	ordinary    upstream.Upstream
	lease       func(string) time.Time
	now         func() time.Time
	origins     map[string]bool
	fallback    map[string]*scopedFallbackState
	nextService int
}

func (r *dohPilotRuntime) poll() {
	wanted := pilotDoHApproval(r.dir)
	if wanted == "" {
		r.pollFallback()
		return
	}
	if wanted == r.live.Selection() {
		// A lost receipt is not a new policy. Only re-issue after a fresh
		// PID-bound approval and direct verification of every selected
		// endpoint, with desired bytes still identical. Never publish from
		// an ordinary/fallback query or from stale in-memory selection alone.
		if !pilotDoHApplied(r.dir, wanted) &&
			(wanted != r.attempted || !time.Now().Before(r.nextTry)) {
			r.attempted = wanted
			r.nextTry = time.Now().Add(30 * time.Second)
			if got, e := r.selection(); e == nil && got == wanted &&
				r.live.AllHealthy(r.allowed) && pilotDoHApproval(r.dir) == wanted {
				if got, e = r.selection(); e == nil && got == wanted &&
					pilotDoHRestartGuard(r.dir) && pilotDoHApproval(r.dir) == wanted {
					if got, e = r.selection(); e == nil && got == wanted {
						pilotDoHWriteApplied(r.dir, wanted)
					}
				}
			}
		}
		r.pollFallback()
		return
	}
	r.clearFallback()
	if wanted == r.attempted && time.Now().Before(r.nextTry) {
		return
	}
	r.attempted = wanted
	r.nextTry = time.Now().Add(30 * time.Second)
	candidate, e := r.build()
	if e != nil {
		return
	}
	defer candidate.Close()
	if candidate.Selection() != wanted || !candidate.AllHealthy(r.allowed) {
		return
	}
	// The approval and all current source bytes must still agree. Failed,
	// stale or incompatible candidates leave the live policy unchanged.
	if got, e := r.selection(); e != nil || got != wanted || pilotDoHApproval(r.dir) != wanted {
		return
	}
	// Persist the restart guard before the first active swap. Failure to
	// persist it must not allow the next listener to silently use ordinary DNS.
	if !pilotDoHRestartGuard(r.dir) {
		return
	}
	// Origin for Auto can only come from the actual ordinary DNS path
	// immediately before this first binding, never from a previous fallback.
	oldOrdinary := !r.live.Suspended() && len(r.live.Services()) == 0
	r.origins = map[string]bool{}
	r.fallback = map[string]*scopedFallbackState{}
	r.nextService = 0
	if oldOrdinary && r.ordinary != nil && r.lease != nil && r.lease(wanted).After(time.Now()) {
		for _, svc := range candidate.Services() {
			if svc.Mode == "auto" && candidate.OrdinaryHealthy(svc.ID, r.ordinary, r.allowed) {
				r.origins[svc.ID] = true
			}
		}
	}
	if got, e := r.selection(); e != nil || got != wanted || pilotDoHApproval(r.dir) != wanted {
		return
	}
	r.live.Replace(candidate)
	// Diagnostic only; users cannot mistake it for native route proof.
	pilotDoHWriteApplied(r.dir, wanted)
}

func pilotDoHApplied(dir, selection string) bool {
	start, e := processIdentity(os.Getpid())
	if e != nil {
		return false
	}
	f, n, e := filterpack.PrivateInput(dir, "doh-applied", 160)
	if e != nil {
		return false
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, 161))
	if e != nil || len(raw) != n || string(raw) != fmt.Sprintf("%s %s %s\n", pidText(), start, selection) {
		return false
	}
	g, nn, e := filterpack.PrivateInput(dir, "doh-hold", 5)
	if e != nil {
		return false
	}
	defer g.Close()
	guard, e := io.ReadAll(io.LimitReader(g, 6))
	return e == nil && nn == 5 && string(guard) == "hold\n"
}

func pilotDoHWriteApplied(dir, wanted string) {
	start, e := processIdentity(os.Getpid())
	if e != nil {
		return
	}
	f, e := os.CreateTemp(dir, ".doh-applied-")
	if e != nil {
		return
	}
	p := f.Name()
	defer os.Remove(p)
	if _, e = fmt.Fprintf(f, "%s %s %s\n", pidText(), start, wanted); e != nil {
		f.Close()
		return
	}
	if e = f.Close(); e != nil {
		return
	}
	_ = os.Rename(p, filepath.Join(dir, "doh-applied"))
}

func pilotDoHRestartGuard(dir string) bool {
	f, e := os.CreateTemp(dir, ".doh-hold-")
	if e != nil {
		return false
	}
	p := f.Name()
	defer os.Remove(p)
	if _, e = f.WriteString("hold\n"); e != nil {
		f.Close()
		return false
	}
	if e = f.Close(); e != nil {
		return false
	}
	return os.Rename(p, filepath.Join(dir, "doh-hold")) == nil
}
