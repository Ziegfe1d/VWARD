// Package domainlifecycle makes plans from independently verified inputs.
// It does not open files, attach to Keenetic or issue write commands.
package domainlifecycle

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"sort"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

type Observation struct {
	Generation, Path, Result string
	At                       int64
	Verified                 bool
}

type Policy struct {
	Mode, Target, Provider string
	Required               []string
	Checks                 map[string][]Observation
}

type Retirement struct {
	// Distinct observations of the same complete generation, from the
	// positive dependency/reference inventory, never mere lookup failure.
	Generation string
	Image      string
	Reads      []string
	Verdict    string
}

type State struct {
	Format          string
	Complete        bool
	Authority       string `json:"local_authority,omitempty"`
	CatalogComplete bool   `json:"catalog_complete"`
	Generation      string
	ObservedAt      int64 `json:"observed_at"`
	Catalog         []adaptive.CatalogService
	Policies        map[string]Policy
	Bindings        map[string]string
	References      map[string][]string
	AdoptedManual   map[string]bool `json:"adopted_manual,omitempty"`
	Locks           map[string]bool
	// Pins record an explicit decision about one name, not merely its inclusion.
	Pins map[string]bool
	// Conflicts contains validated upstream topology refusals from the fixture.
	// An unresolved shared address or CNAME is not a classification.
	Conflicts   map[string]string
	Retire      map[string]Retirement
	BaseRunning string `json:"base_running"`
	BaseSaved   string `json:"base_saved"`
	Running     []string
	Saved       []string
}

type PortableMembers struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}
type Request struct {
	Op, Service, Group, Domain string
	Portable                   *PortableMembers `json:"portable,omitempty"`
}
type Phase struct {
	Commands []string `json:"commands"`
	// When present, read back a working target before advancing the journal.
	Group, Target     string
	Required          []string
	RouteOptions      string `json:"route_options,omitempty"`
	ImportFingerprint string `json:"import_fingerprint,omitempty"`
}
type Result struct {
	State  string  `json:"state"`
	Reason string  `json:"reason,omitempty"`
	Seal   string  `json:"seal,omitempty"`
	Phases []Phase `json:"phases,omitempty"`
}

var nameRE = regexp.MustCompile("^[A-Za-z0-9][A-Za-z0-9_.-]{0,63}$")
var labelRE = regexp.MustCompile("^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$")

func ValidHost(h string) bool {
	if len(h) > 253 || !strings.Contains(h, ".") || !strings.ContainsAny(h, "abcdefghijklmnopqrstuvwxyz") {
		return false
	}
	for _, part := range strings.Split(h, ".") {
		if !labelRE.MatchString(part) {
			return false
		}
	}
	return true
}
func reserved(g string) bool      { return strings.EqualFold(g, "AdaptiveAuto") }
func holds(h, parent string) bool { return h == parent || strings.HasSuffix(h, "."+parent) }
func overlaps(a, b string) bool   { return a != "" && b != "" && (holds(a, b) || holds(b, a)) }
func excluded(g *ndm.Group, h string) bool {
	if g == nil {
		return false
	}
	for _, x := range g.Exclude {
		if overlaps(h, x) {
			return true
		}
	}
	return false
}
func covers(g *ndm.Group, h string) bool {
	if g == nil {
		return false
	}
	for _, x := range g.Exclude {
		if holds(h, x) {
			return false
		}
	}
	for _, x := range g.Include {
		if holds(h, x) {
			return true
		}
	}
	return false
}
func hold(reason string) Result { return Result{State: "hold", Reason: reason} }
func ImageForRetirement(s State) string {
	s.Retire = nil
	return Digest(s)
}
func ProofScope(image string, m *ndm.Model, group string) string {
	return Digest([]string{image, m.Fingerprint("group:" + group), m.Fingerprint("route:" + group)})
}
func noChange() Result        { return Result{State: "unchanged", Reason: "already_current"} }
func ready(p ...Phase) Result { return Result{State: "planned", Phases: p} }

func project(raw string, cmds []string) (*ndm.Model, error) {
	m := ndm.ParseRunning(raw)
	for _, cmd := range cmds {
		if err := m.Apply(cmd); err != nil {
			return nil, err
		}
	}
	return m, nil
}
func Views(s State) (*ndm.Model, *ndm.Model, error) {
	run, e := project(s.BaseRunning, s.Running)
	if e != nil {
		return nil, nil, e
	}
	saved, e := project(s.BaseSaved, s.Saved)
	return run, saved, e
}

type planner struct {
	s     State
	m     *ndm.Model
	cat   *adaptive.ServiceCatalog
	image string
}

func Decide(s State, r Request) Result {
	m, why := ValidateSnapshot(s)
	if why != "" {
		return hold(why)
	}
	c, e := adaptive.NewServiceCatalog(s.Catalog)
	if e != nil {
		return hold("catalog_unavailable")
	}
	p := planner{s, m, c, ImageForRetirement(s)}
	if r.Op == "inspect" {
		if _, why := p.classify(r.Domain); why != "" {
			return hold(why)
		}
		return noChange()
	}
	switch r.Op {
	case "ensure":
		return p.ensure(r.Service)
	case "move":
		return p.move(r.Group, r.Domain)
	case "retire":
		return p.retire(r.Group, r.Domain)
	case "prune":
		return p.prune(r.Group)
	case "auto-return":
		return p.direct(r.Service)
	case "portable-import":
		return p.portableImport(r)
	default:
		return hold("invalid_operation")
	}
}
func (p planner) classify(h string) (string, string) {
	if !ValidHost(h) {
		return "", "invalid_domain"
	}
	if p.s.Conflicts[h] != "" {
		return "", "shared_dependency_conflict"
	}
	id, why := p.cat.MemberService(h)
	if why != "" {
		return "", "ambiguous_domain"
	}
	if id == "" {
		return "", "unconfirmed_domain"
	}
	return id, ""
}
func (p planner) identify(g string) (string, bool) {
	if id := p.s.Bindings[g]; id != "" {
		return id, true
	}
	var id string
	for _, h := range p.m.Groups[g].Include {
		if excluded(p.m.Groups[g], h) {
			continue
		}
		s, _ := p.classify(h)
		if s == "" {
			continue
		}
		if id != "" && id != s {
			return "", false
		}
		id = s
	}
	return id, true
}
func (p planner) policy(id string) (Policy, string) {
	v, ok := p.s.Policies[id]
	if !ok || (v.Mode != "auto" && v.Mode != "vpn" && v.Mode != "provider") ||
		!nameRE.MatchString(v.Target) || !slices.Contains(p.m.Interfaces, v.Target) || len(v.Required) == 0 {
		return v, "unknown_target_policy"
	}
	for _, h := range v.Required {
		if actual, why := p.classify(h); why != "" || actual != id {
			return v, "unknown_required_coverage"
		}
	}
	return v, ""
}
func (p planner) selectGroup(id string, v Policy, opt ...string) (string, bool, string) {
	var candidates []string
	for g := range p.m.Groups {
		if reserved(g) {
			continue
		}
		s, clean := p.identify(g)
		if !clean {
			// A mixed unbound group that touches this scope must not cause
			// creation of a second group.
			for _, h := range p.m.Groups[g].Include {
				if hID, _ := p.classify(h); hID == id && !excluded(p.m.Groups[g], h) {
					return "", false, "ambiguous_target"
				}
			}
		}
		if s == id {
			candidates = append(candidates, g)
		}
	}
	sort.Strings(candidates)
	if len(candidates) > 1 {
		return "", false, "ambiguous_target"
	}
	if len(candidates) == 0 {
		g := adaptive.ServiceRouteGroup(id)
		for existing := range p.m.Groups {
			if strings.EqualFold(g, existing) {
				return "", false, "target_name_conflict"
			}
		}
		if !p.m.ServiceGroupNameUnused(g) {
			return "", false, "target_name_conflict"
		}
		return g, true, ""
	}
	g := candidates[0]
	if !nameRE.MatchString(g) || len(p.m.Groups[g].Other) > 0 {
		return "", false, "unknown_group_statements"
	}
	if p.s.Locks[g] {
		return "", false, "explicit_group_lock"
	}
	if !matchRoute(p.m, g, v.Target, opt...) {
		return "", false, "incompatible_route"
	}
	return g, false, ""
}
func matchRoute(m *ndm.Model, g, target string, opt ...string) bool {
	rs := m.RoutesOf(g)
	// Exclusive is accepted only for an explicitly matched membership-only read.
	want := "auto"
	if len(opt) > 1 {
		return false
	}
	if len(opt) == 1 && opt[0] != "" {
		want = opt[0]
	}
	return (want == "auto" || want == ndm.GlobalDNSRouteExclusiveOptions) && len(rs) == 1 && rs[0].Target == target && rs[0].Options == want
}
func add(g, h string) string      { return "object-group fqdn " + g + " include " + h }
func newRoute(g, t string) string { return "dns-proxy route object-group " + g + " " + t + " auto" }
func routeRem(g, t string) string { return "dns-proxy no route object-group " + g + " " + t + " auto" }
func createGroup(g string) string { return "object-group fqdn " + g }

func (p planner) conflict(domain, target, source, released string) string {
	for _, ref := range p.m.DoH {
		if overlaps(domain, ref.Domain) {
			return "native_dns_conflict"
		}
	}
	for _, ref := range p.m.NameServers {
		if overlaps(domain, ref.Domain) {
			return "native_dns_conflict"
		}
	}
	for g, item := range p.m.Groups {
		if g == target {
			continue
		}
		for _, h := range item.Include {
			if !overlaps(h, domain) {
				continue
			}
			narrowest := h
			if holds(domain, h) {
				narrowest = domain
			}
			if !covers(item, narrowest) {
				continue
			}
			// A move may remove the *exact included* source entry, never a
			// covering parent or a separate related rule.
			if g == source && h == released {
				continue
			}
			return "overlapping_group"
		}
	}
	return ""
}
func (p planner) ensure(id string) Result {
	v, why := p.policy(id)
	if why != "" {
		return hold(why)
	}
	g, new, why := p.selectGroup(id, v)
	if why != "" {
		return hold(why)
	}
	var steps []string
	if new {
		steps = []string{createGroup(g), newRoute(g, v.Target)}
	}
	members, why := p.missingMembers(g, "", "", v.Required)
	if why != "" {
		return hold(why)
	}
	for _, h := range members {
		steps = append(steps, add(g, h))
	}
	if len(steps) == 0 {
		return noChange()
	}
	return ready(Phase{Commands: steps, Group: g, Target: v.Target, Required: v.Required})
}

// Order broad domains first, so an already proven parent covers children
// without writing redundant rows. Check precision of every required domain
// independently, even when its parent is already present.
func (p planner) missingMembers(group, source, released string, required []string) ([]string, string) {
	names := slices.Clone(required)
	sort.Slice(names, func(i, j int) bool {
		if len(names[i]) != len(names[j]) {
			return len(names[i]) < len(names[j])
		}
		return names[i] < names[j]
	})
	x := p.m.Groups[group]
	var members []string
	for _, h := range names {
		if excluded(x, h) {
			return nil, "explicit_exclusion"
		}
		if why := p.conflict(h, group, source, released); why != "" {
			return nil, why
		}
		if !covers(x, h) && !slices.ContainsFunc(members, func(parent string) bool { return holds(h, parent) }) {
			if p.pinned(group, h) {
				return nil, "explicit_domain_policy"
			}
			members = append(members, h)
		}
	}
	count := len(members)
	if x != nil {
		count += len(x.Include) + len(x.Exclude)
	}
	if count > 300 {
		return nil, "group_capacity"
	}
	return members, ""
}

func (p planner) pinned(group, name string) bool {
	for key, set := range p.s.Pins {
		if !set {
			continue
		}
		g, h, scoped := strings.Cut(key, ":")
		if !scoped && overlaps(g, name) || scoped && g == group && overlaps(h, name) {
			return true
		}
	}
	return false
}
func (p planner) move(src, h string, opt ...string) Result {
	id, why := p.classify(h)
	if why != "" {
		return hold(why)
	}
	v, why := p.policy(id)
	if why != "" {
		return hold(why)
	}
	source := p.m.Groups[src]
	if !nameRE.MatchString(src) || reserved(src) || source == nil {
		return hold("unknown_source")
	}
	if p.s.Locks[src] || p.pinned(src, h) || len(p.s.References[src]) > 0 {
		return hold("explicit_source_policy")
	}
	if len(source.Other) > 0 {
		return hold("unknown_group_statements")
	}
	if excluded(source, h) {
		return hold("explicit_exclusion")
	}
	g, new, why := p.selectGroup(id, v, opt...)
	if why != "" {
		return hold(why)
	}
	if !slices.Contains(source.Include, h) {
		if !new && covers(p.m.Groups[g], h) {
			return noChange()
		}
		return hold("source_membership_unconfirmed")
	}
	srcID, noAmbiguity := p.identify(src)
	if srcID == id && noAmbiguity && g == src {
		return noChange()
	}
	if srcID == "" || !noAmbiguity || !matchRoute(p.m, src, v.Target, opt...) {
		return hold("source_policy_unconfirmed")
	}
	srcPolicy, why := p.policy(srcID)
	if why != "" || srcPolicy.Target != v.Target {
		return hold("source_policy_unconfirmed")
	}
	if slices.ContainsFunc(srcPolicy.Required, func(required string) bool { return overlaps(required, h) }) {
		return hold("required_by_source")
	}
	required := []string{h}
	if new {
		required = append(required, v.Required...)
	}
	members, why := p.missingMembers(g, src, h, required)
	if why != "" {
		return hold(why)
	}
	var first []string
	if new {
		first = []string{createGroup(g), newRoute(g, v.Target)}
	}
	for _, member := range members {
		first = append(first, add(g, member))
	}
	// A no-write first phase still records independent saved/route evidence.
	return ready(Phase{Commands: first, Group: g, Target: v.Target, Required: required},
		Phase{Commands: []string{"no " + add(src, h)}, Group: g, Target: v.Target, Required: required})
}

// PreviewMembershipStage never returns a route change or a source removal. Only
// existing explicitly selected groups with identical target and route options qualify.
func PreviewMembershipStage(s State, r Request) Result {
	m, why := ValidateSnapshot(s)
	if why != "" {
		return hold(why)
	}
	if r.Op != "move" || s.Bindings[r.Group] == "" {
		return hold("binding_unverified")
	}
	rs := m.RoutesOf(r.Group)
	if len(rs) != 1 {
		return hold("source_policy_unconfirmed")
	}
	cat, e := adaptive.NewServiceCatalog(s.Catalog)
	if e != nil {
		return hold("catalog_unavailable")
	}
	p := planner{s, m, cat, ImageForRetirement(s)}
	id, why := p.classify(r.Domain)
	if why != "" {
		return hold(why)
	}
	plan := p.move(r.Group, r.Domain, rs[0].Options)
	if plan.State != "planned" {
		return plan
	}
	if len(plan.Phases) != 2 {
		return hold("unverified_move_plan")
	}
	out := plan.Phases[0]
	if id == "" || s.Bindings[out.Group] != id || out.Group == r.Group || len(s.References[out.Group]) != 0 || len(out.Required) != 1 || out.Required[0] != r.Domain || len(out.Commands) > 1 || (len(out.Commands) == 1 && out.Commands[0] != add(out.Group, r.Domain)) {
		return hold("not_exact_existing_destination")
	}
	out.RouteOptions = rs[0].Options
	return ready(out)
}

func (p planner) retired(key string) bool {
	v := p.s.Retire[key]
	g, _, _ := strings.Cut(key, ":")
	return v.Generation == p.s.Generation && v.Image == ProofScope(p.image, p.m, g) &&
		v.Verdict == "no_active_consumer" && len(v.Reads) == 2 &&
		v.Reads[0] != "" && v.Reads[1] != "" && v.Reads[0] != v.Reads[1]
}

func (p planner) memberCanRetire(g, h string) string {
	if !ValidHost(h) {
		return "invalid_domain"
	}
	if p.pinned(g, h) || excluded(p.m.Groups[g], h) {
		return "explicit_exclusion"
	}
	for _, policy := range p.s.Policies {
		for _, required := range policy.Required {
			if overlaps(h, required) {
				return "active_dependency"
			}
		}
	}
	if why := p.conflict(h, g, "", ""); why != "" {
		return why
	}
	if !p.retired(g + ":" + h) {
		return "retirement_unconfirmed"
	}
	return ""
}
func (p planner) retire(g, h string) Result {
	x := p.m.Groups[g]
	if reserved(g) || !nameRE.MatchString(g) || x == nil {
		return hold("unknown_source")
	}
	if !slices.Contains(x.Include, h) {
		return noChange()
	}
	if p.s.Locks[g] || len(p.s.References[g]) > 0 {
		return hold("active_group_reference")
	}
	if len(x.Other) > 0 {
		return hold("unknown_group_statements")
	}
	if why := p.memberCanRetire(g, h); why != "" {
		return hold(why)
	}
	return ready(Phase{Commands: []string{"no " + add(g, h)}})
}
func (p planner) prune(g string) Result {
	if reserved(g) || !nameRE.MatchString(g) {
		return hold("unknown_source")
	}
	x := p.m.Groups[g]
	if x == nil {
		return noChange()
	}
	if p.s.Locks[g] || len(p.s.References[g]) > 0 || !p.m.GroupHasNoReferences(g) {
		return hold("active_group_reference")
	}
	for id := range p.s.Policies {
		if actual, unambiguous := p.identify(g); !unambiguous || actual == id {
			return hold("active_group_policy")
		}
	}
	if len(x.Exclude) > 0 || len(x.Other) > 0 {
		return hold("explicit_group_policy")
	}
	if !p.retired(g) {
		return hold("retirement_unconfirmed")
	}
	var clean []string
	for _, h := range x.Include {
		if why := p.memberCanRetire(g, h); why != "" {
			return hold(why)
		}
		clean = append(clean, "no "+add(g, h))
	}
	if len(clean) == 0 {
		return ready(Phase{Commands: []string{"no " + createGroup(g)}})
	}
	return ready(Phase{Commands: clean}, Phase{Commands: []string{"no " + createGroup(g)}})
}
func (p planner) direct(id string) Result {
	v, why := p.policy(id)
	if why != "" {
		return hold(why)
	}
	if v.Mode != "auto" {
		return hold("explicit_route_policy")
	}
	if v.Provider == v.Target || !nameRE.MatchString(v.Provider) || !slices.Contains(p.m.Interfaces, v.Provider) {
		return hold("unknown_provider")
	}
	// A previously committed whole-service return is an idempotent no-op.
	want := v
	want.Target = v.Provider
	if g, new, why := p.selectGroup(id, want); why == "" && !new && matchRoute(p.m, g, v.Provider) {
		return noChange()
	}
	g, new, why := p.selectGroup(id, v)
	if why != "" || new {
		return hold("source_policy_unconfirmed")
	}
	for _, h := range p.m.Groups[g].Include {
		actual, why := p.classify(h)
		if why != "" || actual != id || p.pinned(g, h) || excluded(p.m.Groups[g], h) {
			return hold("mixed_or_pinned_service")
		}
		if why := p.conflict(h, g, "", ""); why != "" {
			return hold(why)
		}
	}
	if len(p.m.Groups[g].Exclude) > 0 || len(p.s.References[g]) > 0 {
		return hold("mixed_or_pinned_service")
	}
	for _, h := range v.Required {
		if !covers(p.m.Groups[g], h) || !independentChecks(v.Checks[h], p.s.Generation, v.Provider, p.s.ObservedAt) {
			return hold("whole_service_not_verified")
		}
	}
	return ready(Phase{Commands: []string{routeRem(g, v.Target), newRoute(g, v.Provider)}, Group: g, Target: v.Provider, Required: v.Required})
}
func independentChecks(xs []Observation, g, path string, now int64) bool {
	if len(xs) != 3 {
		return false
	}
	for i, x := range xs {
		if !x.Verified || x.Result != "https_ok" || x.Generation != g || x.Path != path || x.At < 1 || x.At > now {
			return false
		}
		if i > 0 && (x.At-xs[i-1].At < 240 || x.At-xs[i-1].At > 900) {
			return false
		}
	}
	return now-xs[2].At <= 300
}

// portableTarget checks detached manual provenance; a map absence is not
// positive proof of an empty reverse index. Installed worker code never
// supplies a writable fixture source for this explicit operation.
func portableTarget(s State, m *ndm.Model, group string) string {
	g := m.Groups[group]
	if !nameRE.MatchString(group) || reserved(group) || g == nil || !s.AdoptedManual[group] {
		return "manual_target_unverified"
	}
	refs, known := s.References[group]
	if !known || refs == nil {
		return "references_unverified"
	}
	if len(refs) != 0 || s.Locks[group] || len(g.Other) != 0 || !m.GroupHasNoReferences(group) {
		return "target_referenced"
	}
	for name, value := range s.Bindings {
		if strings.EqualFold(name, group) || strings.EqualFold(value, group) {
			return "target_referenced"
		}
	}
	return ""
}

func (p planner) portableImport(r Request) Result {
	if r.Portable == nil || r.Service != "" || r.Domain != "" ||
		len(r.Portable.Include)+len(r.Portable.Exclude) > 300 {
		return hold("invalid_portable_rules")
	}
	if why := portableTarget(p.s, p.m, r.Group); why != "" {
		return hold(why)
	}
	group := p.m.Groups[r.Group]
	target := p.m.Clone()
	seen := make(map[string]bool)
	var commands []string
	for _, set := range []struct {
		kind                   string
		values, same, opposite []string
	}{
		{"include", r.Portable.Include, group.Include, group.Exclude},
		{"exclude", r.Portable.Exclude, group.Exclude, group.Include},
	} {
		values := slices.Clone(set.values)
		slices.Sort(values)
		for _, name := range values {
			if !ValidHost(name) || seen[name] {
				return hold("invalid_portable_rules")
			}
			seen[name] = true
			if slices.Contains(set.opposite, name) || p.pinned(r.Group, name) {
				return hold("portable_rule_conflict")
			}
			if slices.Contains(set.same, name) {
				continue
			}
			cmd := "object-group fqdn " + r.Group + " " + set.kind + " " + name
			if err := target.Apply(cmd); err != nil {
				return hold("invalid_portable_rules")
			}
			commands = append(commands, cmd)
		}
	}
	if len(group.Include)+len(group.Exclude)+len(commands) > 300 {
		return hold("group_capacity")
	}
	if len(commands) == 0 {
		return noChange()
	}
	return ready(Phase{Commands: commands, Group: r.Group, ImportFingerprint: target.Fingerprint("group:" + r.Group)})
}

func VerifyPhase(s State, p Phase) error {
	m, n, err := Views(s)
	if err != nil || !slices.Equal(s.Running, s.Saved) {
		return fmt.Errorf("saved readback mismatch")
	}
	if p.ImportFingerprint != "" {
		for _, state := range []*ndm.Model{m, n} {
			if portableTarget(s, state, p.Group) != "" || state.Fingerprint("group:"+p.Group) != p.ImportFingerprint {
				return fmt.Errorf("portable import readback is not confirmed")
			}
		}
	}
	if p.Target != "" && (!matchRoute(m, p.Group, p.Target, p.RouteOptions) || !matchRoute(n, p.Group, p.Target, p.RouteOptions)) {
		return fmt.Errorf("target path is not confirmed")
	}
	for _, h := range p.Required {
		if !covers(m.Groups[p.Group], h) || !covers(n.Groups[p.Group], h) {
			return fmt.Errorf("target domain is not confirmed")
		}
	}
	for _, cmd := range p.Commands {
		f := strings.Fields(cmd)
		if len(f) < 4 || f[0] != "no" || f[1] != "object-group" || f[2] != "fqdn" {
			continue
		}
		for _, x := range []*ndm.Model{m, n} {
			g := x.Groups[f[3]]
			switch {
			case len(f) == 4:
				if g != nil || len(x.RoutesOf(f[3])) != 0 {
					return fmt.Errorf("group deletion is not confirmed")
				}
			case len(f) == 6 && f[4] == "include":
				if g == nil || slices.Contains(g.Include, f[5]) {
					return fmt.Errorf("member removal is not confirmed")
				}
			default:
				return fmt.Errorf("unrecognized removal")
			}
		}
	}
	return nil
}

// Scope is model readback, not a packet observation. Conflicting or unknown rules
// never produce a positive route, and DHCP/DNS settings are not consulted.
func Scope(m *ndm.Model, domain string) (string, string) {
	var target string
	for g, item := range m.Groups {
		if !covers(item, domain) {
			continue
		}
		for _, path := range m.RoutesOf(g) {
			if path.Options != "auto" || !slices.Contains(m.Interfaces, path.Target) {
				return "", "unverified"
			}
			if target != "" && target != path.Target {
				return "", "ambiguous"
			}
			target = path.Target
		}
	}
	if target == "" {
		return "", "unmatched"
	}
	return target, "agreed"
}

const Format = "vward-domain-list-lab-v1"

func Digest(v any) string {
	b, _ := json.Marshal(v)
	return fmt.Sprintf("%x", sha256.Sum256(b))
}
func Seal(s State, r Request, result Result) string {
	return Digest([]any{Format, s, r, result})
}
func Preview(s State, r Request) Result {
	p := Decide(s, r)
	if p.State == "planned" {
		p.Seal = Seal(s, r, p)
	}
	return p
}

// ValidateSnapshot rejects an incomplete, unusable or unsaved pair of images.
// This does not create an inventory or authorize a worker to read it from disk.
func ValidateSnapshot(s State) (*ndm.Model, string) {
	if s.Format != Format || !s.Complete || !strings.HasSuffix(s.BaseRunning, "\n!\n") || !strings.HasSuffix(s.BaseSaved, "\n!\n") {
		return nil, "incomplete_snapshot"
	}
	if !s.CatalogComplete || s.Generation == "" {
		return nil, "catalog_unavailable"
	}
	if s.BaseRunning != s.BaseSaved || !slices.Equal(s.Running, s.Saved) {
		return nil, "unsaved_snapshot"
	}
	m, _, e := Views(s)
	if e != nil {
		return nil, "incomplete_snapshot"
	}
	for _, k := range []string{"groups", "routes", "interfaces", "doh", "nameservers", "iproutes"} {
		if !m.Read[k] {
			return nil, "incomplete_snapshot"
		}
	}
	return m, ""
}
