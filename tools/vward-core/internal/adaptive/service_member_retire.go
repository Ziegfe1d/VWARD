package adaptive

import (
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

type MemberRetirement struct {
	Operation string
	Group     string
	Host      string
	Tunnel    string
}

type MemberChecks struct {
	Entry MemberRetirement
	First time.Time
	Last  time.Time
	Count int
}

// Observe requires three independent TLS/HTTP successes at the existing
// maintenance cadence. A different target or any unknown resets the series.
func (s *MemberChecks) Observe(entry MemberRetirement, now time.Time, result ProbeResult) bool {
	if !serviceResponds(result) {
		*s = MemberChecks{}
		return false
	}
	if s.Entry != entry || s.Last.IsZero() || now.Sub(s.Last) > 15*time.Minute {
		*s = MemberChecks{Entry: entry, First: now, Last: now, Count: 1}
		return false
	}
	if now.Sub(s.Last) >= 4*time.Minute {
		s.Count++
		s.Last = now
	}
	return s.Count >= 3
}

// RetirementCandidate only considers the members of a verifiable post-image.
// A changed group, ambiguous service scope, or exclusive policy retains it.
func (c *ServiceCatalog) RetirementCandidate(m *ndm.Model, j *journal.Journal, operations []string, tunnel string) MemberRetirement {
	for _, area := range memberAreas {
		if !m.Read[area] {
			return MemberRetirement{}
		}
	}
	for _, op := range operations {
		p, err := j.Pending(op)
		if err != nil {
			continue
		}
		for area, after := range p.Post {
			group, ok := strings.CutPrefix(area, "group:")
			if !ok || m.Fingerprint(area) != after {
				continue
			}
			// A receipt is authority for the exact include it inserted, never
			// for existing members present in the receipt's pre-image.
			for _, cmd := range p.Commands {
				host, added := strings.CutPrefix(cmd, "object-group fqdn "+group+" include ")
				if added && c.canRetire(m, j, group, host, tunnel) {
					return MemberRetirement{Operation: op, Group: group, Host: host, Tunnel: tunnel}
				}
			}
		}
	}
	return MemberRetirement{}
}

func (c *ServiceCatalog) canRetire(m *ndm.Model, j *journal.Journal, group, host, tunnel string) bool {
	g := m.Groups[group]
	routes := m.RoutesOf(group)
	staged := len(routes) == 0 && j.SavedGroupMarker(group, memberMarker(g))
	automatic := len(routes) == 1 && routes[0].Options == "auto" && strings.EqualFold(routes[0].Target, tunnel)
	if host == "" || normalizeName(host) != host || c.conflicts("", host) ||
		g == nil || !slices.Contains(g.Include, host) || suffixOf(host, g.Exclude) != "" ||
		(!staged && !automatic) {
		return false
	}
	for name, other := range m.Groups {
		if name == group {
			continue
		}
		for _, included := range other.Include {
			if domainsOverlap(host, included) {
				return false
			}
		}
	}
	for _, row := range m.DoH {
		if serviceRouteOverlaps(row.Domain, []string{host}, nil) {
			return false
		}
	}
	for _, row := range m.NameServers {
		if serviceRouteOverlaps(row.Domain, []string{host}, nil) {
			return false
		}
	}
	return true
}

func (c *ServiceCatalog) RetireMember(r exec.Router, j *journal.Journal, op string, proof MemberChecks,
	now time.Time, allowed func() error, afterSave func(*ndm.Model, *ndm.Model, string) error) error {
	item := proof.Entry
	if proof.Count < 3 || proof.First.IsZero() || proof.Last.Sub(proof.First) < 8*time.Minute ||
		now.Before(proof.Last) || now.Sub(proof.Last) > 5*time.Minute {
		return fmt.Errorf("member retirement lacks fresh direct checks")
	}
	if !strings.HasPrefix(item.Operation, "member-") || !j.Saved(item.Operation) {
		return fmt.Errorf("member retirement lacks a saved insertion receipt")
	}
	receipt, err := j.Pending(item.Operation)
	cmd := "object-group fqdn " + item.Group + " include " + item.Host
	if err != nil || !slices.Contains(receipt.Commands, cmd) {
		return fmt.Errorf("member retirement receipt does not cover the record")
	}
	area := "group:" + item.Group
	check := func(m *ndm.Model) error {
		for _, a := range memberAreas {
			if !m.Read[a] {
				return fmt.Errorf("incomplete router configuration: %s", a)
			}
		}
		if m.Fingerprint(area) != receipt.Post[area] || !c.canRetire(m, j, item.Group, item.Host, item.Tunnel) {
			return fmt.Errorf("member retirement evidence no longer matches %s", item.Group)
		}
		return allowed()
	}
	before, err := r.Read(memberAreas)
	if err != nil {
		return err
	}
	if err := check(before); err != nil {
		return err
	}
	p := &plan.Plan{Steps: []plan.Step{{Area: area, Cmd: "no " + cmd, Undo: cmd}}}
	route := "route:" + item.Group
	out, err := exec.RunWith(r, j, op, before, p, exec.Options{
		BeforeWriteRead: memberAreas,
		BeforeWrite:     check,
		Verify: func(after *ndm.Model) error {
			if before.Fingerprint(route) != after.Fingerprint(route) {
				return exec.ErrChanged
			}
			return allowed()
		},
		AfterSave: func(after *ndm.Model) error { return afterSave(before, after, item.Group) },
		Compensate: func(current *ndm.Model) ([]string, *ndm.Model) {
			g := current.Groups[item.Group]
			// An owner may have replaced the group or excluded this name.
			if g == nil || current.Fingerprint(route) != before.Fingerprint(route) ||
				suffixOf(item.Host, g.Exclude) != "" {
				return nil, nil
			}
			want := current.Clone()
			if err := want.Apply(cmd); err != nil {
				return nil, nil
			}
			return []string{cmd}, want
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
