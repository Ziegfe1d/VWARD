package main

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

// Only exact foreign members of explicitly bound service lists may move.
// Declaration origin is irrelevant. One operation per refresh; an ambiguous
// member, an unknown destination policy or an exclusion is never guessed.
func nativeLifecycleRequest(s lc.State) (lc.Request, lc.Result) {
	m, why := lc.ValidateSnapshot(s)
	if why != "" {
		return lc.Request{}, lc.Result{State: "hold", Reason: why}
	}
	cat, err := adaptive.NewServiceCatalog(s.Catalog)
	if err != nil {
		return lc.Request{}, lc.Result{State: "hold", Reason: "catalog_unavailable"}
	}
	groups := make([]string, 0, len(s.Bindings))
	for g := range s.Bindings {
		groups = append(groups, g)
	}
	sort.Strings(groups)
	for _, g := range groups {
		x := m.Groups[g]
		if x == nil {
			continue
		}
		for _, h := range x.Include {
			id, why := cat.MemberService(h)
			if why != "" || id == "" || id == s.Bindings[g] {
				continue
			}
			// The destination must already have an explicit service binding; an
			// inferred catalog affiliation does not grant route selection authority.
			found := false
			for _, bound := range s.Bindings {
				if id == bound {
					found = true
					break
				}
			}
			if !found {
				continue
			}
			req := lc.Request{Op: "move", Group: g, Domain: h}
			p := lc.Preview(s, req)
			if p.State == "planned" {
				return req, p
			}
		}
	}
	return lc.Request{}, lc.Result{State: "hold", Reason: "no_safe_exact_move"}
}

// A fresh complete configuration pair excludes unsaved edits; narrow RCI is
// still independently compared, so a truncated full read cannot authorize
// deletion. Local ownership claims and list preferences are conservative vetoes.
func nativeLifecycleImage(ctx context.Context, r *router.RCI, f *adaptiveFlags, inputs *serviceInputs, paths own.Paths) (lc.State, *ndm.Model, error) {
	empty := lc.State{}
	if inputs == nil || r.C.Addr != "127.0.0.1:79" {
		return empty, nil, fmt.Errorf("service_bindings_unavailable")
	}
	read := router.New(rci.New(r.C.Addr, true), true)
	read.C.Timeout = 2 * time.Second
	raw, err := domaininventory.NativeConfigurationPair(ctx, func() (string, error) { return domaininventory.NativeRunningConfiguration(ctx) })
	if err != nil {
		return empty, nil, err
	}
	m := ndm.ParseRunning(raw)
	narrow, err := read.Read([]string{"groups", "routes", "doh"})
	if err != nil || !sameLifecycleScope(m, narrow) {
		return empty, nil, fmt.Errorf("running_scope_changed")
	}
	entries, err := readServiceCatalogEntries(f.serviceCatalog)
	if err != nil {
		return empty, nil, err
	}
	sels, err := readServiceSelections(paths)
	if err != nil {
		return empty, nil, err
	}
	s := lc.State{Format: lc.Format, Complete: true, CatalogComplete: true, Generation: lc.Digest(raw), BaseRunning: raw, BaseSaved: raw, Catalog: entries, Bindings: map[string]string{}, Policies: map[string]lc.Policy{}, References: map[string][]string{}, Locks: map[string]bool{}, Pins: map[string]bool{}}
	for g := range m.Groups {
		s.References[g] = []string{}
		if !m.GroupHasOnlyRouteReference(g) || own.CheckAutomaticGroupCleanup(paths, g) != nil {
			s.Locks[g] = true
			s.References[g] = []string{"additional_or_unknown_reference"}
		}
	}
	for id, sel := range sels {
		if sel.pin != "auto" || s.Bindings[sel.group] != "" {
			s.Locks[sel.group] = true
			continue
		}
		rs := m.RoutesOf(sel.group)
		if len(rs) != 1 || rs[0].Options != "auto" || !strings.EqualFold(rs[0].Target, f.tunDev) {
			s.Locks[sel.group] = true
			continue
		}
		input, ok := inputs.byID[id]
		if !ok {
			continue
		}
		var required []string
		for _, d := range input.Dependencies {
			if d.Required && !d.Excluded {
				required = append(required, d.Host)
			}
		}
		if len(required) == 0 {
			continue
		}
		s.Bindings[sel.group] = id
		s.Policies[id] = lc.Policy{Mode: "auto", Target: rs[0].Target, Required: required}
	}
	return s, m, nil
}

// Saved readback, not a save ACK, authorizes the next phase. Only membership
// changes are allowed; never delete a list or retarget a route here. Unknown
// partial writes retain their journal and stop the normal writer.
func nativeLifecycleMove(ctx context.Context, r *router.RCI, j *journal.Journal, f *adaptiveFlags, inputs *serviceInputs, working *ndm.Model, enabled func() bool) lc.Result {
	hold := func(reason string) lc.Result { return lc.Result{State: "hold", Reason: reason} }
	paths := own.Default()
	if !enabled() || working == nil || j.Gate() != nil {
		return hold("mutation_not_admitted")
	}
	// Narrow gating avoids reading the full configuration every five minutes
	// unless a selected group actually contains an incompatible catalog member.
	sels, err := readServiceSelections(paths)
	if err != nil || len(sels) < 2 || inputs == nil {
		return hold("no_selected_move")
	}
	candidate := false
	for id, sel := range sels {
		if sel.pin != "auto" || working.Groups[sel.group] == nil {
			continue
		}
		for _, h := range working.Groups[sel.group].Include {
			other, why := inputs.catalog.MemberService(h)
			if why == "" && other != "" && other != id && sels[other].pin == "auto" {
				candidate = true
				break
			}
		}
	}
	if !candidate {
		return hold("no_selected_move")
	}
	s, m, err := nativeLifecycleImage(ctx, r, f, inputs, paths)
	if err != nil || !sameLifecycleScope(m, working) {
		return hold("native_inventory_unverified")
	}
	req, p := nativeLifecycleRequest(s)
	if p.State != "planned" {
		return p
	}
	wroteDestination := false
	for i, phase := range p.Phases {
		if !enabled() || ctx.Err() != nil {
			return hold("mode_changed")
		}
		fresh, pre, err := nativeLifecycleImage(ctx, r, f, inputs, paths)
		if err != nil || fresh.BaseRunning != s.BaseRunning || lc.Digest(fresh.Bindings) != lc.Digest(s.Bindings) || lc.Digest(fresh.Policies) != lc.Digest(s.Policies) || lc.Digest(fresh.Locks) != lc.Digest(s.Locks) {
			return hold("inventory_changed")
		}
		dest := phase.Group
		if fresh.Locks[dest] || fresh.Locks[req.Group] {
			return hold("reference_changed")
		}
		post := pre.Clone()
		var undo []string
		for _, cmd := range phase.Commands {
			parts := strings.Fields(strings.TrimPrefix(cmd, "no "))
			if len(parts) != 5 || parts[0] != "object-group" || parts[1] != "fqdn" || parts[3] != "include" || parts[2] != dest || strings.HasPrefix(cmd, "no ") || !lc.ValidHost(parts[4]) {
				return hold("unsupported_native_phase")
			}
			if err := post.Apply(cmd); err != nil {
				return hold("invalid_native_phase")
			}
			if strings.HasPrefix(cmd, "no ") {
				undo = append([]string{strings.TrimPrefix(cmd, "no ")}, undo...)
			} else {
				undo = append([]string{"no " + cmd}, undo...)
			}
		}
		// A bound HTTP probe through the configured tunnel is not independent
		// forwarding evidence for this client's service. Never remove the old
		// membership until native per-service route attribution can demonstrate
		// the saved destination is effective on its own. This production
		// reader does not yet expose that evidence. The destination remains
		// saved, the source untouched; repeats write nothing.
		if i > 0 {
			if wroteDestination {
				return lc.Result{State: "destination_saved", Reason: "forwarding_proof_unavailable"}
			}
			return hold("destination_saved_waiting_forwarding_proof")
		}
		// Reconfirm after potentially slow probes before borrowing the writer.
		last, _, checkErr := nativeLifecycleImage(ctx, r, f, inputs, paths)
		if checkErr != nil || lc.Digest(last) != lc.Digest(fresh) || !enabled() {
			return hold("inventory_changed")
		}
		if len(phase.Commands) == 0 {
			if err := lc.VerifyPhase(fresh, phase); err != nil {
				return hold("destination_readback_unconfirmed")
			}
			continue
		}
		areas := []string{"group:" + req.Group, "group:" + dest, "route:" + req.Group, "route:" + dest}
		before, after := map[string]string{}, map[string]string{}
		for _, a := range areas {
			before[a] = pre.Fingerprint(a)
			after[a] = post.Fingerprint(a)
		}
		op := fmt.Sprintf("native-list-%016x-%d", time.Now().UnixNano(), i)
		if j.Gate() != nil || j.Begin(journal.Pending{Op: op, Commands: phase.Commands, Undo: undo, Pre: before, Post: after, RequireSaveProof: true}) != nil {
			return hold("journal_blocked")
		}
		fail := func() lc.Result {
			_ = j.Finish(op, journal.Outcome{State: "unknown", Reason: "native lifecycle readback unconfirmed"})
			return hold("native_write_unconfirmed")
		}
		ack, err := r.Send(phase.Commands)
		if err != nil || !nativeLifecycleAck(ack, phase.Commands) {
			return fail()
		}
		got, err := r.Read([]string{"groups", "routes", "doh"})
		if err != nil || !sameLifecycleScope(post, got) {
			return fail()
		}
		for _, a := range areas {
			if got.Fingerprint(a) != after[a] {
				return fail()
			}
		}
		// Whole native frame, excluding only the intended membership rows,
		// must remain identical before the global save.
		rawAfter, readErr := domaininventory.NativeRunningConfiguration(ctx)
		fullAfter := ndm.ParseRunning(rawAfter)
		if readErr != nil || !sameLifecycleScope(post, fullAfter) || nativeOutsideMembers(rawAfter, req.Group, dest) != nativeOutsideMembers(fresh.BaseRunning, req.Group, dest) || !enabled() {
			return fail()
		}
		ack, err = r.Send([]string{"system configuration save"})
		if err != nil || !nativeLifecycleAck(ack, []string{"system configuration save"}) {
			return fail()
		}
		next, actual, err := nativeLifecycleImage(ctx, r, f, inputs, paths)
		if err != nil || lc.VerifyPhase(next, phase) != nil || !sameLifecycleScope(post, actual) || nativeOutsideMembers(next.BaseRunning, req.Group, dest) != nativeOutsideMembers(fresh.BaseRunning, req.Group, dest) {
			return fail()
		}
		for _, a := range areas {
			if actual.Fingerprint(a) != after[a] {
				return fail()
			}
		}
		if err := j.Finish(op, journal.Outcome{State: "done", Reason: "native saved phase verified", Saved: true, Applied: len(phase.Commands)}); err != nil {
			return fail()
		}
		s = next
		wroteDestination = true
	}
	return hold("destination_saved_waiting_forwarding_proof")
}

// Compare the entire raw config excluding only include rows in the two
// involved groups. Other syntax, exclusions and routes must remain untouched.
func nativeOutsideMembers(raw string, groups ...string) string {
	var b strings.Builder
	selected := false
	for _, line := range strings.Split(strings.ReplaceAll(raw, "\r\n", "\n"), "\n") {
		f := strings.Fields(line)
		if strings.HasPrefix(line, "!") {
			selected = false
		}
		if len(line) > 0 && line[0] != ' ' && line[0] != '\t' {
			selected = false
			if len(f) == 3 && f[0] == "object-group" && f[1] == "fqdn" {
				for _, g := range groups {
					if f[2] == g {
						selected = true
					}
				}
			}
		}
		if selected && len(f) == 2 && f[0] == "include" {
			continue
		}
		b.WriteString(line)
		b.WriteByte('\n')
	}
	return b.String()
}

func nativeLifecycleAck(got []rci.Result, want []string) bool {
	if len(want) == 0 || len(got) != len(want) {
		return false
	}
	for i, a := range got {
		if a.Command != want[i] || (a.Status != "ok" && a.Status != "message") || !nativePositiveStatus(a.Raw) {
			return false
		}
	}
	return true
}

// The result's Command is the client's position label, not a firmware echo.
// A positive status merely permits the independent native saved readback;
// it never proves the route or the persisted state. Every nested status must
// be a positive known token, not just the first one selected by the parser.
func nativePositiveStatus(raw json.RawMessage) bool {
	var x any
	if len(raw) == 0 || json.Unmarshal(raw, &x) != nil {
		return false
	}
	n := 0
	var walk func(any) bool
	walk = func(v any) bool {
		switch a := v.(type) {
		case map[string]any:
			for k, item := range a {
				if k == "status" {
					if status, ok := item.(string); ok {
						if status != "ok" && status != "message" {
							return false
						}
						n++
						continue
					}
					if _, ok := item.([]any); !ok {
						return false
					}
				}
				if !walk(item) {
					return false
				}
			}
		case []any:
			for _, item := range a {
				if !walk(item) {
					return false
				}
			}
		}
		return true
	}
	return walk(x) && n > 0
}
