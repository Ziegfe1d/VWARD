package adaptive

import (
	"fmt"
	"regexp"
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

var ruWANOperation = regexp.MustCompile(`^ruwan-[a-zA-Z0-9]{16,48}$`)

var ruWANAreas = []string{"groups", "routes", "interfaces", "doh", "nameservers"}

// CommitRUWAN applies or withdraws only the dedicated RU WAN group. The caller
// serializes writes with routing admission. admission must establish WAN identity
// and actual firmware capability for activation; no admission is synthesized.
func CommitRUWAN(r exec.Router, j *journal.Journal, op, wan string, enable bool, admission func(string) error) error {
	if !ruWANOperation.MatchString(op) {
		return fmt.Errorf("RU WAN: invalid operation ID")
	}
	if enable && admission == nil {
		return fmt.Errorf("RU WAN: firmware and WAN are unverified")
	}
	current, err := r.Read(ruWANAreas)
	if err != nil {
		return err
	}
	build := func(m *ndm.Model) (*plan.Plan, error) {
		for _, area := range ruWANAreas {
			if m == nil || !m.Read[area] {
				return nil, fmt.Errorf("RU WAN: incomplete %s", area)
			}
		}
		if enable {
			if err := admission(wan); err != nil {
				return nil, err
			}
		}
		if m.Groups[RUWANGroup] != nil || len(m.RoutesOf(RUWANGroup)) != 0 {
			undo, err := ruWANReceipt(j, m)
			if err != nil {
				return nil, err
			}
			if !enable {
				return undo, nil
			}
			bare := m.Clone()
			for _, step := range undo.Steps {
				if err := bare.Apply(step.Cmd); err != nil {
					return nil, err
				}
			}
			next := PreviewRUWAN(bare, wan)
			original := make([]string, 0, len(undo.Steps)-1)
			for i := len(undo.Steps) - 1; i >= 0; i-- {
				cmd := undo.Steps[i].Undo
				if !strings.HasPrefix(cmd, "object-group fqdn "+RUWANGroup+" description ") {
					original = append(original, cmd)
				}
			}
			if next.State != "candidate" || !slices.Equal(original, (&plan.Plan{Steps: next.Steps}).Commands()) {
				return nil, fmt.Errorf("RU WAN: existing policy no longer matches the current route plan")
			}
			return &plan.Plan{}, nil
		}
		if !enable {
			return &plan.Plan{}, nil
		}
		next := PreviewRUWAN(m, wan)
		if next.State != "candidate" {
			return nil, fmt.Errorf("RU WAN: %s: %s", next.State, next.Reason)
		}
		group := "object-group fqdn " + RUWANGroup
		if len(next.Steps) == 0 || next.Steps[0].Cmd != group {
			return nil, fmt.Errorf("RU WAN: plan has no group creation")
		}
		marker := plan.Step{Area: "group:" + RUWANGroup, Cmd: group + " description " + fmt.Sprintf("%q", op), Undo: "no " + group + " description"}
		p := &plan.Plan{Steps: slices.Insert(next.Steps, 1, marker)}
		if _, err := reverseRUWAN(p.Commands(), p.Undo(len(p.Steps))); err != nil {
			return nil, err
		}
		return p, nil
	}
	return runRUWANPlan(r, j, op, current, build)
}

func runRUWANPlan(r exec.Router, j *journal.Journal, op string, current *ndm.Model, build func(*ndm.Model) (*plan.Plan, error)) error {
	p, err := build(current)
	if err != nil || len(p.Steps) == 0 {
		return err
	}
	out, err := exec.RunWith(r, j, op, current, p, exec.Options{
		BeforeWriteRead: ruWANAreas,
		BeforeWrite: func(fresh *ndm.Model) error {
			want, err := build(fresh)
			if err != nil {
				return err
			}
			if !slices.Equal(want.Steps, p.Steps) {
				return exec.ErrChanged
			}
			return nil
		},
		Compensate: func(after *ndm.Model) ([]string, *ndm.Model) {
			prefix := current.Clone()
			for i, step := range p.Steps {
				if prefix.Apply(step.Cmd) != nil {
					return nil, nil
				}
				if ruWANImagesMatch(after, prefix, p) {
					return p.Undo(i + 1), current
				}
			}
			return nil, nil // unknown span: never overwrite potential external edits
		},
	})
	if err != nil {
		return err
	}
	if out.Outcome.State != "done" || !out.Outcome.Saved || !j.Saved(op) {
		return fmt.Errorf("RU WAN: %s: %s", out.Outcome.State, out.Outcome.Reason)
	}
	return nil
}

func ruWANImagesMatch(a, b *ndm.Model, p *plan.Plan) bool {
	for _, step := range p.Steps {
		if a.Fingerprint(step.Area) != b.Fingerprint(step.Area) {
			return false
		}
	}
	return true
}

func ruWANReceipt(j *journal.Journal, m *ndm.Model) (*plan.Plan, error) {
	group := m.Groups[RUWANGroup]
	if group == nil {
		return nil, fmt.Errorf("RU WAN: route has no owned group")
	}
	id, legacyIdentity, migrated := strings.Cut(strings.Trim(group.Description, "\""), " legacy:")
	if migrated && (legacyIdentity == "" || legacyIdentity != ruWANLegacyIdentity(m)) {
		return nil, fmt.Errorf("RU WAN: legacy route or group identity changed")
	}
	if !ruWANOperation.MatchString(id) || !j.Saved(id) {
		return nil, fmt.Errorf("RU WAN: no saved creation receipt")
	}
	p, err := j.Pending(id)
	groupArea, routeArea := "group:"+RUWANGroup, "route:"+RUWANGroup
	if err != nil || p.Pre[groupArea] != "absent" ||
		p.Post[groupArea] != m.Fingerprint(groupArea) || p.Post[routeArea] != m.Fingerprint(routeArea) {
		return nil, fmt.Errorf("RU WAN: owned configuration no longer matches its receipt")
	}
	undo, err := reverseRUWAN(p.Commands, p.Undo)
	if err != nil {
		return nil, err
	}
	bare := m.Clone()
	for _, step := range undo.Steps {
		if err := bare.Apply(step.Cmd); err != nil {
			return nil, err
		}
	}
	for _, step := range undo.Steps {
		if step.Area == "group:AdaptiveAuto" && migrated && legacyAdditiveRestore(m, bare, p, undo.Steps) {
			continue
		}
		if step.Area == "group:AdaptiveAuto" && !migrated {
			return nil, fmt.Errorf("RU WAN: missing legacy identity in receipt")
		}
		if p.Post[step.Area] != m.Fingerprint(step.Area) ||
			p.Pre[step.Area] != bare.Fingerprint(step.Area) {
			return nil, fmt.Errorf("RU WAN: receipt does not restore pre-install state")
		}
	}
	if bare.Groups[RUWANGroup] != nil || len(bare.RoutesOf(RUWANGroup)) != 0 {
		return nil, fmt.Errorf("RU WAN: receipt left unexpected native rules")
	}
	return undo, nil
}

func reverseRUWAN(commands, undo []string) (*plan.Plan, error) {
	if len(commands) != len(undo) || len(commands) < 3 {
		return nil, fmt.Errorf("RU WAN: malformed receipt")
	}
	area := func(cmd string) string {
		f := strings.Fields(strings.TrimPrefix(cmd, "no "))
		if len(f) > 2 && f[0] == "dns-proxy" && f[1] == "no" {
			f = append(f[:1], f[2:]...)
		}
		if len(f) >= 3 && f[0] == "object-group" && f[1] == "fqdn" && f[2] == RUWANGroup {
			return "group:" + RUWANGroup
		}
		if len(f) >= 5 && f[0] == "dns-proxy" && f[1] == "route" && f[2] == "object-group" && f[3] == RUWANGroup {
			return "route:" + RUWANGroup
		}
		return ""
	}
	p := &plan.Plan{}
	for i, cmd := range undo {
		back := commands[len(commands)-1-i]
		a := area(cmd)
		if a == "" || area(back) != a {
			prefix := "object-group fqdn AdaptiveAuto exclude "
			name, ok := strings.CutPrefix(back, prefix)
			if !ok || normalizeName(name) != name || name == "" || cmd != "no "+back {
				return nil, fmt.Errorf("RU WAN: receipt contains foreign changes")
			}
			a = "group:AdaptiveAuto"
		}
		p.Steps = append(p.Steps, plan.Step{Area: a, Cmd: cmd, Undo: back})
	}
	return p, nil
}

// RUWANStatus describes the native configuration, not measured packet egress.
func RUWANStatus(j *journal.Journal, model *ndm.Model) string {
	if model == nil || !model.Read["groups"] || !model.Read["routes"] {
		return "unknown"
	}
	if model.Groups[RUWANGroup] == nil && len(model.RoutesOf(RUWANGroup)) == 0 {
		return "off"
	}
	if _, err := ruWANReceipt(j, model); err != nil {
		return "conflict"
	}
	return "configured"
}
