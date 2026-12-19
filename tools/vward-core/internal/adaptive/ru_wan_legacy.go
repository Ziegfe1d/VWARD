package adaptive

import (
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
)

const ruLegacyLimit = 32

// RUWANLegacyReview lists exact legacy includes eligible for optional owner
// approval. Their original ownership remains unknown even after approval.
type RUWANLegacyReview struct {
	Token    string   `json:"token"`
	Eligible []string `json:"eligible"`
}

// ReviewRUWANLegacy never changes or adopts the source group. It binds a
// reviewed selection to the freshly read native model and owner VPN list.
func ReviewRUWANLegacy(m *ndm.Model, wan string, protected []string) (RUWANLegacyReview, error) {
	for _, a := range ruWANAreas {
		if m == nil || !m.Read[a] {
			return RUWANLegacyReview{}, fmt.Errorf("RU WAN: incomplete %s", a)
		}
	}
	if m.DNSFilterMayApply || !ValidRUWANInterface(wan) || !slices.Contains(m.Interfaces, wan) ||
		m.Groups[RUWANGroup] != nil || len(m.RoutesOf(RUWANGroup)) != 0 {
		return RUWANLegacyReview{}, fmt.Errorf("RU WAN: no fresh unapplied route scope")
	}
	group := m.Groups["AdaptiveAuto"]
	routes := m.RoutesOf("AdaptiveAuto")
	if group == nil || len(group.Other) != 0 || len(routes) != 1 || routes[0].Options != "auto" ||
		!IsDNSAutoTunnel(strings.ToLower(routes[0].Target)) {
		return RUWANLegacyReview{}, fmt.Errorf("RU WAN: AdaptiveAuto routing is not an unambiguous automatic route")
	}
	roots := append([]string{"ru", "xn--p1ai"}, ruOtherSuffixes...)
	eligible := []string{}
	for i, host := range group.Include {
		if normalizeName(host) != host || host == "" || suffixOf(host, roots) == "" || slices.Contains(roots, host) || suffixOf(host, group.Exclude) != "" {
			continue
		}
		safe := true
		for k, other := range group.Include {
			if i != k && domainsOverlap(host, strings.TrimPrefix(other, "*.")) {
				safe = false
			}
		}
		for _, other := range protected {
			if domainsOverlap(host, strings.TrimPrefix(other, "*.")) {
				safe = false
			}
		}
		for n, g := range m.Groups {
			if n == "AdaptiveAuto" {
				continue
			}
			for _, other := range g.Include {
				if domainsOverlap(host, strings.TrimPrefix(other, "*.")) {
					safe = false
				}
			}
		}
		if safe {
			eligible = append(eligible, host)
		}
	}
	if len(eligible) == 0 || len(eligible) > ruLegacyLimit {
		return RUWANLegacyReview{}, fmt.Errorf("RU WAN: no bounded, unambiguous owner selection")
	}
	protected = slices.Clone(protected)
	slices.Sort(protected)
	slices.Sort(eligible)
	b, err := json.Marshal(struct {
		Model     *ndm.Model
		WAN       string
		Protected []string
	}{m.Clone(), wan, protected})
	if err != nil {
		return RUWANLegacyReview{}, err
	}
	return RUWANLegacyReview{Token: fmt.Sprintf("%x", sha256.Sum256(b)), Eligible: eligible}, nil
}

// CommitRUWANLegacy complements activation with exact exclusions for only
// owner-selected members. No include is deleted; unselected legacy coverage
// keeps its original VPN path. The shared lock and accepted firmware proof
// are provided by the caller, which must separately prove this native path.
func CommitRUWANLegacy(r exec.Router, j *journal.Journal, op, wan, token string, selection []string, admission func(string) error, protected func() ([]string, error)) error {
	if !ruWANOperation.MatchString(op) || admission == nil || protected == nil || len(selection) == 0 || len(selection) > ruLegacyLimit {
		return fmt.Errorf("RU WAN: explicit approval and firmware admission required")
	}
	current, err := r.Read(ruWANAreas)
	if err != nil {
		return err
	}
	return runRUWANPlan(r, j, op, current, func(m *ndm.Model) (*plan.Plan, error) {
		if err := admission(wan); err != nil {
			return nil, err
		}
		veto, err := protected()
		if err != nil {
			return nil, err
		}
		review, err := ReviewRUWANLegacy(m, wan, veto)
		if err != nil {
			return nil, err
		}
		if token != review.Token {
			return nil, exec.ErrChanged
		}
		picked := map[string]bool{}
		for _, host := range selection {
			if picked[host] || !slices.Contains(review.Eligible, host) {
				return nil, fmt.Errorf("RU WAN: unreviewed or duplicate selection")
			}
			picked[host] = true
		}
		next := m.Clone()
		preserve := map[string]bool{}
		p := &plan.Plan{}
		roots := append([]string{"ru", "xn--p1ai"}, ruOtherSuffixes...)
		for _, raw := range m.Groups["AdaptiveAuto"].Include {
			h := strings.TrimSuffix(strings.TrimPrefix(strings.ToLower(raw), "*."), ".")
			if picked[raw] {
				cmd := "object-group fqdn AdaptiveAuto exclude " + raw
				if err := next.Apply(cmd); err != nil {
					return nil, err
				}
				p.Steps = append(p.Steps, plan.Step{Area: "group:AdaptiveAuto", Cmd: cmd, Undo: "no " + cmd})
			} else if suffixOf(h, roots) != "" {
				// A name that is too broad or noncanonical cannot be represented safely
				// as a preserved exclusion. Refuse rather than route it differently.
				if normalizeName(h) != h || strings.HasPrefix(raw, "*.") || slices.Contains(roots, h) {
					return nil, fmt.Errorf("RU WAN: unselected scope cannot be preserved")
				}
				preserve[h] = true
			}
		}
		candidate := previewRUWAN(next, wan, preserve)
		if candidate.State != "candidate" {
			return nil, fmt.Errorf("RU WAN: %s: %s", candidate.State, candidate.Reason)
		}
		group := "object-group fqdn " + RUWANGroup
		if len(candidate.Steps) == 0 || candidate.Steps[0].Cmd != group {
			return nil, fmt.Errorf("RU WAN: plan has no group creation")
		}
		marker := plan.Step{Area: "group:" + RUWANGroup, Cmd: group + " description " + fmt.Sprintf("%q", op+" legacy:"+ruWANLegacyIdentity(m)), Undo: "no " + group + " description"}
		p.Steps = append(p.Steps, slices.Insert(candidate.Steps, 1, marker)...)
		if _, err := reverseRUWAN(p.Commands(), p.Undo(len(p.Steps))); err != nil {
			return nil, err
		}
		return p, nil
	})
}

// Bind the shared AdaptiveAuto route and group description independently from
// membership. A withdrawal may allow new disjoint includes, never a retargeted
// or renamed group.
func ruWANLegacyIdentity(m *ndm.Model) string {
	group := m.Groups["AdaptiveAuto"]
	if group == nil {
		return ""
	}
	id := sha256.Sum256([]byte(m.Fingerprint("route:AdaptiveAuto") + "\n" + group.Description))
	return base64.RawURLEncoding.EncodeToString(id[:16])
}

func legacyAdditiveRestore(m, bare *ndm.Model, receipt *journal.Pending, steps []plan.Step) bool {
	const area = "group:AdaptiveAuto"
	var picked []string
	for _, step := range steps {
		if step.Area == area {
			name, ok := strings.CutPrefix(step.Cmd, "no object-group fqdn AdaptiveAuto exclude ")
			if !ok || normalizeName(name) != name || name == "" {
				return false
			}
			picked = append(picked, name)
		}
	}
	if len(picked) == 0 {
		return false
	}
	old := map[string]int{}
	for _, line := range strings.Split(receipt.Post[area], "\n") {
		old[line]++
	}
	added := []string{}
	for _, line := range strings.Split(m.Fingerprint(area), "\n") {
		if old[line] > 0 {
			old[line]--
			continue
		}
		name, ok := strings.CutPrefix(line, "include ")
		if !ok || normalizeName(name) != name || name == "" {
			return false
		}
		for _, p := range picked {
			if domainsOverlap(name, p) {
				return false
			}
		}
		added = append(added, line)
	}
	for _, n := range old {
		if n != 0 {
			return false
		}
	}
	want := append(strings.Split(receipt.Pre[area], "\n"), added...)
	slices.Sort(want)
	return strings.Join(want, "\n") == bare.Fingerprint(area)
}
