package adaptive

import (
	"fmt"
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

var memberAreas = []string{"groups", "routes", "interfaces", "doh", "nameservers"}

type MemberTarget struct {
	Group           string
	Create, Covered bool
}

// MemberService distinguishes an unknown name from a catalogued name that
// automatic membership must leave alone.
func (c *ServiceCatalog) MemberService(raw string) (string, string) {
	host := normalizeName(raw)
	for name := host; name != ""; {
		if len(c.owners[name]) == 0 {
			_, name, _ = strings.Cut(name, ".")
			continue
		}
		if AdName(host) != "" || SharedCDN(host) != "" ||
			suffixOf(host, []string{"gstatic.com", "googleusercontent.com", "gvt1.com"}) != "" {
			return "", "advertising or shared infrastructure"
		}
		for _, label := range strings.FieldsFunc(host, func(r rune) bool { return r == '.' || r == '-' }) {
			switch label {
			case "ads", "analytics", "metrics", "telemetry", "tracking":
				return "", "advertising or analytics hostname"
			}
		}
		if service := c.ServiceForHost(host); service != "" {
			return service, ""
		}
		return "", "ambiguous or protected catalog name"
	}
	return "", ""
}

// ServiceMemberTarget derives the scope of one include from the catalog and
// current config. Scope is independent of historical ownership of the list.
func (c *ServiceCatalog) ServiceMemberTarget(m *ndm.Model, service, host, tunnel string,
	created func(*ndm.Model, string) bool) (MemberTarget, error) {
	for _, a := range memberAreas {
		if !m.Read[a] {
			return MemberTarget{}, fmt.Errorf("incomplete router configuration: %s", a)
		}
	}
	if !IsDNSAutoTunnel(strings.ToLower(tunnel)) ||
		!slices.ContainsFunc(m.Interfaces, func(name string) bool { return strings.EqualFold(name, tunnel) }) {
		return MemberTarget{}, fmt.Errorf("tunnel %s is absent from the configuration", tunnel)
	}
	id, reason := c.MemberService(host)
	if reason != "" {
		return MemberTarget{}, fmt.Errorf("domain %s: %s", host, reason)
	}
	if host != normalizeName(host) || service == "" || id != service {
		return MemberTarget{}, fmt.Errorf("domain %s lacks an unambiguous service", host)
	}
	names := make([]string, 0, len(m.Groups))
	for name := range m.Groups {
		names = append(names, name)
	}
	slices.Sort(names)
	requested := ServiceRouteGroup(service)
	var target MemberTarget
	for _, name := range names {
		if name == "AdaptiveAuto" {
			continue
		}
		group := m.Groups[name]
		matches := false
		var foreignDomain, foreignService string
		for _, included := range group.Include {
			if suffixOf(included, group.Exclude) != "" {
				continue
			}
			owner, _ := c.MemberService(included)
			switch owner {
			case service:
				matches = true
			case "":
			default:
				if foreignDomain == "" {
					foreignDomain, foreignService = included, owner
				}
			}
		}
		if !matches && !(name == requested && created(m, name)) {
			continue
		}
		if foreignDomain != "" {
			return MemberTarget{}, fmt.Errorf("group %s contains more than one service: %s belongs to %s", name, foreignDomain, foreignService)
		}
		if target.Group != "" {
			return MemberTarget{}, fmt.Errorf("conflicting groups %s and %s", target.Group, name)
		}
		target.Group = name
	}
	if target.Group == "" {
		if !m.ServiceGroupNameUnused(requested) {
			return MemberTarget{}, fmt.Errorf("group name %s is in use, referenced or unreadable", requested)
		}
		target = MemberTarget{Group: requested, Create: true}
	} else {
		group := m.Groups[target.Group]
		if len(group.Other) != 0 {
			return MemberTarget{}, fmt.Errorf("group %s has unsupported statements", target.Group)
		}
		for _, excluded := range group.Exclude {
			if domainsOverlap(host, excluded) {
				return MemberTarget{}, fmt.Errorf("group %s explicitly excludes %s", target.Group, excluded)
			}
		}
		routes := m.RoutesOf(target.Group)
		staged := len(routes) == 0 && target.Group == requested && created(m, target.Group)
		if !staged && (len(routes) != 1 || !strings.EqualFold(routes[0].Target, tunnel) ||
			(routes[0].Options != "auto" && routes[0].Options != "")) {
			return MemberTarget{}, fmt.Errorf("group %s has an incompatible route", target.Group)
		}
		target.Covered = suffixOf(host, group.Include) != ""
		if !target.Covered && len(group.Include)+len(group.Exclude) >= 300 {
			return MemberTarget{}, fmt.Errorf("group %s is at capacity", target.Group)
		}
	}
	for _, name := range names {
		if name == target.Group {
			continue
		}
		group := m.Groups[name]
		for _, included := range group.Include {
			if domainsOverlap(host, included) && suffixOf(host, group.Exclude) == "" &&
				suffixOf(included, group.Exclude) == "" {
				return MemberTarget{}, fmt.Errorf("domain %s overlaps %s in group %s", host, included, name)
			}
		}
	}
	if !target.Covered {
		for _, row := range m.DoH {
			if serviceRouteOverlaps(row.Domain, []string{host}, nil) {
				return MemberTarget{}, fmt.Errorf("domain %s overlaps Smart DNS for %s", host, row.Domain)
			}
		}
		for _, row := range m.NameServers {
			if serviceRouteOverlaps(row.Domain, []string{host}, nil) {
				return MemberTarget{}, fmt.Errorf("domain %s overlaps name server for %s", host, row.Domain)
			}
		}
	}
	return target, nil
}

func (c *ServiceCatalog) CommitServiceMember(r exec.Router, j *journal.Journal, op, service, host, tunnel string,
	mayAdd bool, allowed func(MemberTarget) error, afterSave func(*ndm.Model, *ndm.Model, string) error) (MemberTarget, error) {
	created := func(m *ndm.Model, group string) bool {
		g := m.Groups[group]
		return g != nil && j.SavedGroupMarker(group, memberMarker(g))
	}
	build := func(m *ndm.Model, created func(*ndm.Model, string) bool) (MemberTarget, error) {
		target, err := c.ServiceMemberTarget(m, service, host, tunnel, created)
		if err != nil {
			return target, err
		}
		return target, allowed(target)
	}
	model, err := r.Read(memberAreas)
	if err != nil {
		return MemberTarget{}, err
	}
	target, err := build(model, created)
	if err != nil || target.Covered {
		return target, err
	}
	if !mayAdd {
		return target, fmt.Errorf("no positive routing evidence for adding %s", host)
	}
	var marker string
	if target.Create {
		marker = "VWARD-" + op
	}
	p, err := plan.AddServiceMember(model, target.Group, host, marker)
	if err != nil {
		return target, err
	}
	// Continue the independent route proof only when it already identifies
	// this exact service group and pre-image. Membership grants no route rights.
	if target.Group == ServiceRouteGroup(service) {
		owned, err := RecoverServiceRouteOwnership(j, model, service)
		if err != nil {
			return target, err
		}
		if owned != nil {
			if j.State(op) != "absent" {
				return target, journal.ErrReused
			}
			if err := j.Gate(); err != nil {
				return target, err
			}
			post := model.Clone()
			for _, step := range p.Steps {
				if err := post.Apply(step.Cmd); err != nil {
					return target, err
				}
			}
			next := &OwnedServiceRoute{Policy: owned.Policy, Image: ServiceRouteImageFor(post, target.Group)}
			if err := saveServiceOwnership(j, service, serviceRouteOwnership{Operation: op, Before: owned, After: next}); err != nil {
				return target, err
			}
		}
	}
	area := "route:" + target.Group
	result, err := exec.RunWith(r, j, op, model, p, exec.Options{
		BeforeWriteRead: memberAreas,
		BeforeWrite: func(current *ndm.Model) error {
			next, err := build(current, created)
			if err != nil {
				return err
			}
			if next != target || model.Fingerprint(area) != current.Fingerprint(area) {
				return exec.ErrChanged
			}
			return nil
		},
		Verify: func(current *ndm.Model) error {
			next, err := build(current, func(m *ndm.Model, group string) bool {
				return (target.Create && group == target.Group && memberMarker(m.Groups[group]) == marker) ||
					created(m, group)
			})
			if err != nil {
				return err
			}
			if !next.Covered || next.Group != target.Group || model.Fingerprint(area) != current.Fingerprint(area) {
				return exec.ErrChanged
			}
			return nil
		},
		AfterSave: func(after *ndm.Model) error { return afterSave(model, after, target.Group) },
		Compensate: func(current *ndm.Model) ([]string, *ndm.Model) {
			group := current.Groups[target.Group]
			want := current.Clone()
			var undo []string
			if group == nil {
				if target.Create {
					return undo, want
				}
				return nil, nil
			}
			if slices.Contains(group.Include, host) {
				undo = append(undo, p.Steps[len(p.Steps)-1].Undo)
				if err := want.Apply(undo[0]); err != nil {
					return nil, nil
				}
			}
			// A partial creation is removable only when it is still empty and
			// has no route. Any concurrent owner edit keeps the group intact.
			if target.Create && current.GroupHasNoReferences(target.Group) &&
				(len(want.Groups[target.Group].Lines) == 0 || emptyMarkedGroup(want.Groups[target.Group], marker)) {
				undo = append(undo, p.Steps[0].Undo)
				if err := want.Apply(p.Steps[0].Undo); err != nil {
					return nil, nil
				}
			}
			return undo, want
		},
	})
	if err != nil {
		return target, err
	}
	if result.Outcome.State != "done" || !j.Saved(op) {
		return target, fmt.Errorf("operation %s: %s", op, result.Outcome.Reason)
	}
	return target, nil
}

func memberMarker(g *ndm.Group) string {
	if g == nil {
		return ""
	}
	return strings.Trim(g.Description, `"`)
}

func emptyMarkedGroup(g *ndm.Group, marker string) bool {
	return marker != "" && memberMarker(g) == marker && len(g.Lines) == 1 &&
		len(g.Include) == 0 && len(g.Exclude) == 0 && len(g.Other) == 0
}

// CanPruneServiceGroup is only a candidate check. The writer also requires
// a full read with no references and repeats both checks before deletion.
func CanPruneServiceGroup(j *journal.Journal, group string, g *ndm.Group) bool {
	marker := memberMarker(g)
	return emptyMarkedGroup(g, marker) && j.SavedGroupMarker(group, marker)
}

func PruneServiceGroup(r exec.Router, j *journal.Journal, op, group string, allowed func() error) error {
	model, err := r.Read(memberAreas)
	if err != nil {
		return err
	}
	check := func(m *ndm.Model) error {
		if !m.GroupHasNoReferences(group) || !CanPruneServiceGroup(j, group, m.Groups[group]) {
			return fmt.Errorf("group %s is referenced or is no longer an empty VWARD list", group)
		}
		return allowed()
	}
	if err := check(model); err != nil {
		return err
	}
	cmd := "object-group fqdn " + group
	marker := memberMarker(model.Groups[group])
	p := &plan.Plan{Steps: []plan.Step{{Area: "group:" + group, Cmd: "no " + cmd, Undo: cmd}}}
	out, err := exec.RunWith(r, j, op, model, p, exec.Options{
		BeforeWriteRead: memberAreas,
		BeforeWrite:     check,
		Compensate: func(current *ndm.Model) ([]string, *ndm.Model) {
			if current.Groups[group] != nil || len(current.RoutesOf(group)) != 0 {
				return nil, nil
			}
			return []string{cmd, cmd + " description " + fmt.Sprintf("%q", marker)}, model
		},
	})
	if err != nil {
		return err
	}
	if !out.Outcome.Saved || !j.Saved(op) {
		return fmt.Errorf("operation %s: %s", op, out.Outcome.Reason)
	}
	return nil
}
