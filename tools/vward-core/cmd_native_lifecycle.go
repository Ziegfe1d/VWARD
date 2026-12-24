package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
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
	if _, ok := domaininventory.CurrentSummary(m, nil); !ok {
		return lc.Request{}, lc.Result{State: "hold", Reason: "native_inventory_unverified"}
	}
	incumbents := map[string]bool{}
	for _, id := range s.Bindings {
		incumbents[id] = true
	}
	checks := 0
	var savedReq lc.Request
	var saved lc.Result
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
			if !incumbents[id] || s.Locks[g] {
				continue
			}
			// Bound deep overlap, membership and retirement-image work on constrained routers.
			checks++
			if checks > 16 {
				return lc.Request{}, lc.Result{State: "hold", Reason: "candidate_budget_exceeded"}
			}
			if nativeStageExcluded(m, h) {
				continue
			}
			req := lc.Request{Op: "move", Group: g, Domain: h}
			p := lc.PreviewMembershipStage(s, req)
			if p.State == "planned" {
				if len(p.Phases[0].Commands) > 0 {
					return req, p
				}
				if saved.State == "" {
					savedReq, saved = req, p
				}
			}
		}
	}
	if saved.State != "" {
		return savedReq, saved
	}
	return lc.Request{}, lc.Result{State: "hold", Reason: "no_safe_exact_move"}
}

// A documented exclusion, including a narrower subdomain, is never
// reinterpreted as permission to broaden another group's route.
func nativeStageExcluded(m *ndm.Model, host string) bool {
	for _, g := range m.Groups {
		for _, d := range g.Exclude {
			if detachedOverlap(d, host) {
				return true
			}
		}
	}
	return false
}

// A fresh complete configuration pair excludes unsaved edits; narrow RCI is
// still independently compared, so a truncated full read cannot authorize
// deletion. Local ownership claims and list preferences are conservative vetoes.
func nativeLifecycleImage(raw string, m *ndm.Model, f *adaptiveFlags, paths own.Paths, claimBase *ndm.Model) (lc.State, error) {
	empty := lc.State{}
	// Panel authority and device policy must be readable from their normal
	// owner-controlled locations; ignore neither a broken symlink nor ambiguity.
	if _, e := detachedDir(paths.Etc, true); e != nil {
		return empty, e
	}
	for _, n := range []string{"services", "services/owned", "route-engine", "route-engine/domain-lists", "route-engine/domain-lists.dns"} {
		if _, e := detachedDir(filepath.Join(paths.Etc, n), false); e != nil {
			return empty, e
		}
	}
	for _, n := range []string{"services/enabled.tsv", "route-engine/domain-lists.conf"} {
		if _, e := detachedFile(filepath.Join(paths.Etc, n), false, false); e != nil {
			return empty, e
		}
	}
	device, e := detachedFile(filepath.Join(paths.Etc, "device.conf"), true, true)
	if e != nil {
		return empty, e
	}
	profile, e := detachedAssignments(device)
	if e != nil || !detachedName.MatchString(profile["vward_policy_group"]) || !strings.EqualFold(profile["vward_tunnel_interface"], f.tunDev) || (profile["vward_rci_base"] != "" && profile["vward_rci_base"] != "http://127.0.0.1:79/rci") {
		return empty, fmt.Errorf("device_profile_unverified")
	}
	prefText, e := detachedFile(filepath.Join(paths.Etc, "route-engine/domain-lists.conf"), false, false)
	if e != nil {
		return empty, e
	}
	prefs, e := detachedAssignments(prefText)
	if e != nil {
		return empty, e
	}
	for k, v := range prefs {
		if v != "1" && v != "0" {
			return empty, fmt.Errorf("list_preferences_unverified")
		}
		if k == "service_adopt" {
			if v == "0" {
				return empty, fmt.Errorf("automatic_membership_disabled")
			}
			continue
		}
		kind, g, ok := strings.Cut(k, ".")
		if !ok || (kind != "managed" && kind != "watch") || !detachedName.MatchString(g) {
			return empty, fmt.Errorf("list_preferences_unverified")
		}
	}
	inputs, err := loadServiceInputs(f.serviceCatalog, f.serviceBindings)
	if err != nil || inputs == nil {
		return empty, fmt.Errorf("service_bindings_unavailable")
	}
	entries, err := readServiceCatalogEntries(f.serviceCatalog)
	if err != nil {
		return empty, err
	}
	sels, err := readServiceSelections(paths)
	if err != nil {
		return empty, err
	}
	s := lc.State{Format: lc.Format, Complete: true, CatalogComplete: true, Generation: lc.Digest(raw), BaseRunning: raw, BaseSaved: raw, Catalog: entries, Bindings: map[string]string{}, Policies: map[string]lc.Policy{}, References: map[string][]string{}, Locks: map[string]bool{}, Pins: map[string]bool{}}
	intentFile := filepath.Join(paths.Etc, "doh-service-intents.private")
	intents, e := detachedFile(intentFile, false, true)
	if e != nil {
		return empty, e
	}
	if intents == "" {
		if _, e := os.Lstat(intentFile); !os.IsNotExist(e) {
			return empty, fmt.Errorf("doh_intent_unverified")
		}
	}
	endpoints, e := detachedFile(filepath.Join(paths.Etc, "doh-catalog.private"), false, true)
	if e != nil {
		return empty, e
	}
	activeCatalog := entries
	if intents != "" {
		const ap = "/opt/var/lib/vward/services/catalog.json"
		st, ae := os.Lstat(ap)
		if ae == nil {
			if !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 {
				return empty, fmt.Errorf("doh_catalog_unverified")
			}
			activeCatalog, ae = readServiceCatalogEntries(ap)
		}
		if ae != nil && !os.IsNotExist(ae) {
			return empty, ae
		}
	}
	if m == nil {
		return empty, fmt.Errorf("native_inventory_unverified")
	}
	sels = deriveLifecycleSelections(m, inputs, sels, f.tunDev)
	if claimBase == nil {
		claimBase = m
	}
	for g := range m.Groups {
		s.References[g] = []string{}
		if !m.GroupHasOnlyRouteReference(g) {
			s.Locks[g] = true
			s.References[g] = []string{"additional_or_unknown_reference"}
		}
	}
	counts := map[string]int{}
	for _, sel := range sels {
		counts[strings.ToLower(sel.group)]++
	}
	claims := map[string]bool{}
	for id, sel := range sels {
		if strings.EqualFold(sel.group, profile["vward_policy_group"]) || !detachedName.MatchString(sel.group) || prefs["managed."+strings.ToLower(sel.group)] == "0" || prefs["watch."+strings.ToLower(sel.group)] != "" || m.Groups[sel.group] == nil || counts[strings.ToLower(sel.group)] != 1 || (sel.pin != "auto" && !strings.EqualFold(sel.pin, f.tunDev)) || s.Bindings[sel.group] != "" || own.CheckStagedMembership(paths, claimBase, sel.group) != nil {
			s.Locks[sel.group] = true
			continue
		}
		claims[sel.group], _ = own.Claim(paths, claimBase, sel.group)
		rs := m.RoutesOf(sel.group)
		if len(rs) != 1 || (rs[0].Options != "auto" && rs[0].Options != ndm.GlobalDNSRouteExclusiveOptions) || !strings.EqualFold(rs[0].Target, f.tunDev) {
			s.Locks[sel.group] = true
			continue
		}
		input, ok := inputs.byID[id]
		if !ok {
			continue
		}
		var required []string
		guardNames := slices.Clone(m.Groups[sel.group].Include)
		for _, d := range input.Dependencies {
			if d.Excluded {
				s.Pins[sel.group+":"+d.Host] = true
				continue
			}
			guardNames = append(guardNames, d.Host)
			if d.Required {
				required = append(required, d.Host)
			}
		}
		if len(required) == 0 || bootstrapDoHGuard(intents, endpoints, activeCatalog, id, guardNames) != nil {
			s.Locks[sel.group] = true
			continue
		}
		s.Bindings[sel.group] = id
		s.Policies[id] = lc.Policy{Mode: "auto", Target: rs[0].Target, Required: required}
	}
	s.Authority = lc.Digest([]any{selsToStrings(sels), inputs.byID, intents, endpoints, activeCatalog, claims, profile["vward_policy_group"], profile["vward_tunnel_interface"], prefs})
	return s, nil
}

func selsToStrings(sels map[string]serviceSelection) map[string]string {
	out := map[string]string{}
	for id, sel := range sels {
		out[id] = sel.group + "\t" + sel.pin
	}
	return out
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
	if err != nil || inputs == nil {
		return hold("no_selected_move")
	}
	key := nativeLifecycleCandidateKey(working, inputs, sels, f.tunDev)
	if key == "candidate_budget_exceeded" {
		return hold(key)
	}
	if key == "" {
		return hold("no_selected_move")
	}
	// Even a destination-only insert is a native write. Use the same S91
	// admission, update barrier and route lock as ordinary service operations.
	if f.serviceEntry == "" || r.C.Addr != "127.0.0.1:79" || !enabled() {
		return hold("routing_admission_unavailable")
	}
	out, e := dispatchServiceOperationOutput(f.serviceEntry, serviceOperation{Kind: "stage-list-destination", Tunnel: f.tunDev})
	if e != nil {
		return hold("routing_admission_unavailable")
	}
	state, reason, ok := strings.Cut(out, " ")
	if !ok {
		return hold("stage_receipt_unverified")
	}
	if state == "destination_saved" && reason == "forwarding_proof_unavailable" || state == "moved" && reason == "same_path_membership_verified" {
		return lc.Result{State: state, Reason: reason}
	}
	if state == "hold" {
		switch reason {
		case "destination_saved_waiting_forwarding_proof", "native_write_unconfirmed", "inventory_changed", "native_inventory_unverified", "no_safe_exact_move", "candidate_budget_exceeded", "parent_coverage_only", "journal_blocked", "local_authority_unverified", "mode_changed", "native_phase_budget_unverified":
			return hold(reason)
		}
	}
	return hold("stage_receipt_unverified")
}

// Under the stock S91 lock. The destination is independently saved before
// any exact same-path retirement is considered. No caller-supplied proof.
type nativeStageBackend interface {
	detachedListBackend
	Saved(context.Context) (string, error)
}

func (b nativeDetachedBackend) Saved(ctx context.Context) (string, error) {
	return domaininventory.NativeSavedConfiguration(ctx)
}

func (b nativeDetachedBackend) Runtime(ctx context.Context, group string) (domaininventory.RuntimeGroup, error) {
	return domaininventory.NativeRuntimeGroup(ctx, group)
}

type nativeRuntimeBackend interface {
	Runtime(context.Context, string) (domaininventory.RuntimeGroup, error)
}

func runNativeDestination(ctx context.Context, b nativeStageBackend, j *journal.Journal, view func(string, *ndm.Model, *ndm.Model) (lc.State, error), enabled func() bool, advance func(*ndm.Model, *ndm.Model, string) error) lc.Result {
	started := time.Now()
	hold := func(s string) lc.Result { return lc.Result{State: "hold", Reason: s} }
	if !enabled() || ctx.Err() != nil {
		return hold("mode_changed")
	}
	if j.Gate() != nil {
		return hold("journal_blocked")
	}
	// Admit from the complete running frame and independent flash. The
	// final running re-read below brackets both flash observations, so no
	// additional leading running frame is necessary before planning.
	raw, pre, e := b.Running(ctx)
	if e != nil || pre == nil {
		return hold("native_inventory_unverified")
	}
	firstFlash, e := b.Saved(ctx)
	if e != nil || firstFlash != raw {
		return hold("native_inventory_unverified")
	}
	s, e := view(raw, pre, nil)
	if e != nil {
		return hold("local_authority_unverified")
	}
	req, p := nativeLifecycleRequest(s)
	if p.State != "planned" {
		return p
	}
	if len(p.Phases) != 1 {
		return hold("no_safe_exact_move")
	}
	phase := p.Phases[0]
	dst := phase.Group
	cmd := "object-group fqdn " + dst + " include " + req.Domain
	if dst == req.Group || !pre.GroupHasOnlyRouteReference(dst) || !pre.GroupHasOnlyRouteReference(req.Group) {
		return hold("inventory_changed")
	}
	removal := len(phase.Commands) == 0
	changedGroup := dst
	undo := "no " + cmd
	var runtime nativeRuntimeBackend
	var sourceRuntime domaininventory.RuntimeGroup
	competitors := map[string]bool{}
	noCompetingAddress := func(src domaininventory.RuntimeGroup) bool {
		for group := range competitors {
			g := pre.Groups[group]
			if g == nil {
				return false
			}
			o, e := runtime.Runtime(ctx, group)
			if e != nil || !o.IncludesMatch(g.Include) || src.CompetesWithMember(o, req.Domain) {
				return false
			}
		}
		return true
	}
	if removal {
		if pre.Groups[dst] == nil || !slices.Contains(pre.Groups[dst].Include, req.Domain) {
			return hold("parent_coverage_only")
		}
		if lc.VerifyPhase(s, phase) != nil {
			return hold("inventory_changed")
		}
		var ok bool
		runtime, ok = b.(nativeRuntimeBackend)
		if !ok {
			return hold("destination_saved_waiting_forwarding_proof")
		}
		sourceRuntime, e = runtime.Runtime(ctx, req.Group)
		if e != nil {
			return hold("destination_saved_waiting_forwarding_proof")
		}
		other, e := runtime.Runtime(ctx, dst)
		if e != nil || !sourceRuntime.IncludesMatch(pre.Groups[req.Group].Include) || !other.IncludesMatch(pre.Groups[dst].Include) || !domaininventory.SameMemberCoverage(sourceRuntime, other, req.Domain) {
			return hold("destination_saved_waiting_forwarding_proof")
		}
		// The planner already proved identical target AND route options; no
		// route is retargeted here. Reject potentially conflicting other active
		// native policies with shared addresses. Bounds avoid repeated wide reads.
		// Different route policies require a negative overlap observation of
		// each group. Refuse unbounded reads or unknown native references.
		for _, route := range pre.Routes {
			if route.Group != req.Group && route.Group != dst && (route.Target != phase.Target || route.Options != phase.RouteOptions) {
				competitors[route.Group] = true
			}
		}
		if len(competitors) > 4 {
			return hold("destination_saved_waiting_forwarding_proof")
		}
		if !noCompetingAddress(sourceRuntime) {
			return hold("destination_saved_waiting_forwarding_proof")
		}

		changedGroup = req.Group
		undo = "object-group fqdn " + req.Group + " include " + req.Domain
		cmd = "no " + undo
		phase.Commands = []string{cmd}
	} else if len(phase.Commands) != 1 || cmd != phase.Commands[0] {
		return hold("no_safe_exact_move")
	}
	next := pre.Clone()
	if next.Apply(cmd) != nil {
		return hold("inventory_changed")
	}
	preSig, postSig := map[string]string{}, map[string]string{}
	for _, a := range []string{"group:" + req.Group, "group:" + dst, "route:" + req.Group, "route:" + dst} {
		preSig[a] = pre.Fingerprint(a)
		postSig[a] = next.Fingerprint(a)
	}
	// Local authority is independent of the raw model. Re-evaluate the exact
	// scope rather than accepting an older catalog, PIN, binding or ownership file.
	if removal {
		// Re-observe both independently, then re-read configuration immediately before admission.
		a, e := runtime.Runtime(ctx, req.Group)
		if e != nil {
			return hold("destination_saved_waiting_forwarding_proof")
		}
		z, e := runtime.Runtime(ctx, dst)
		if e != nil || !a.IncludesMatch(pre.Groups[req.Group].Include) || !z.IncludesMatch(pre.Groups[dst].Include) || !domaininventory.SameMemberCoverage(sourceRuntime, a, req.Domain) || !domaininventory.SameMemberCoverage(a, z, req.Domain) || !noCompetingAddress(a) || !enabled() {
			return hold("destination_saved_waiting_forwarding_proof")
		}
		sourceRuntime = a
	}
	// Re-read flash then the exact current running frame immediately before
	// admission. Together with the initial running+flash read, these bracket
	// both flash observations with two identical complete running frames.
	flash2, e := b.Saved(ctx)
	if e != nil || flash2 != raw {
		return hold("inventory_changed")
	}
	raw2, m2, e := b.Running(ctx)
	if e != nil || raw2 != raw || !enabled() || ctx.Err() != nil {
		return hold("inventory_changed")
	}
	s2, e := view(raw2, m2, nil)
	if e != nil || lc.Digest(s2) != lc.Digest(s) {
		return hold("inventory_changed")
	}
	// Do not start a mutation when the real preflight has consumed nearly
	// all continuation budget. Reserve at least the observed read cost plus
	// two existing 2-second native sends. Never raise timeouts to force it.
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < time.Since(started)+4*time.Second {
		return hold("native_phase_budget_unverified")
	}
	op := fmt.Sprintf("native-list-%016x", time.Now().UnixNano())
	if j.Begin(journal.Pending{Op: op, Commands: []string{cmd}, Undo: []string{undo}, Pre: preSig, Post: postSig, RequireSaveProof: true}) != nil {
		return hold("journal_blocked")
	}
	unknown := func() lc.Result {
		_ = j.Finish(op, journal.Outcome{State: "unknown", Reason: "native membership or saved readback unverified"})
		return hold("native_write_unconfirmed")
	}
	send := func(c string) bool {
		ack, e := b.Send([]string{c})
		return e == nil && nativeLifecycleAck(ack, []string{c})
	}
	if !enabled() || ctx.Err() != nil {
		if j.Finish(op, journal.Outcome{State: "failed", Reason: "canceled before send"}) != nil {
			return hold("journal_blocked")
		}
		return hold("mode_changed")
	}
	if !send(cmd) {
		return unknown()
	}
	check := func(x string, m *ndm.Model) bool {
		if m == nil || !sameLifecycleScope(next, m) || !m.GroupHasOnlyRouteReference(dst) || !m.GroupHasOnlyRouteReference(req.Group) || nativeOutsideMembers(raw, changedGroup) != nativeOutsideMembers(x, changedGroup) {
			return false
		}
		for a, w := range postSig {
			if m.Fingerprint(a) != w {
				return false
			}
		}
		actual, e := view(x, m, pre)
		if e != nil || lc.VerifyPhase(actual, phase) != nil {
			return false
		}
		actual.BaseRunning = s.BaseRunning
		actual.BaseSaved = s.BaseSaved
		actual.Generation = s.Generation
		return lc.Digest(s) == lc.Digest(actual)
	}
	// Check fresh destination runtime before the final running and saved CAS.
	// Do not globally save if another writer has replaced either image.
	if removal {
		z, e := runtime.Runtime(ctx, dst)
		if e != nil || !z.IncludesMatch(next.Groups[dst].Include) || !domaininventory.SameMemberCoverage(sourceRuntime, z, req.Domain) || !noCompetingAddress(sourceRuntime) {
			return unknown()
		}
	}
	preFlash, e := b.Saved(ctx)
	if e != nil || preFlash != raw || !enabled() || ctx.Err() != nil {
		return unknown()
	}
	run, live, e := b.Running(ctx)
	if e != nil || !check(run, live) || !enabled() || ctx.Err() != nil {
		return unknown()
	}
	if !send("system configuration save") {
		return unknown()
	}
	// The verified running frame immediately before the save is the first
	// bracket. Read independent flash after ACK, then unchanged running and
	// its narrow RCI view. A fresh trailing read detects unrelated edits.
	saved, e := b.Saved(ctx)
	if e != nil || saved != run {
		return unknown()
	}
	after, persist, e := b.Running(ctx)
	if e != nil || after != run || !check(after, persist) || !enabled() || ctx.Err() != nil {
		return unknown()
	}
	if removal {
		z, e := runtime.Runtime(ctx, dst)
		if e != nil || !z.IncludesMatch(next.Groups[dst].Include) || !domaininventory.SameMemberCoverage(sourceRuntime, z, req.Domain) || !noCompetingAddress(sourceRuntime) {
			return unknown()
		}
	}
	if e = advance(pre, persist, changedGroup); e != nil {
		return unknown()
	}
	reason := "destination durably verified; source retained"
	if removal {
		reason = "same-path destination ownership retained after exact source retirement"
	}
	if j.Finish(op, journal.Outcome{State: "done", Reason: reason, Saved: true, Applied: 1}) != nil {
		return unknown()
	}
	if removal {
		return lc.Result{State: "moved", Reason: "same_path_membership_verified"}
	}
	return lc.Result{State: "destination_saved", Reason: "forwarding_proof_unavailable"}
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
