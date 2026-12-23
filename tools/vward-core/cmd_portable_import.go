package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/exec"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/router"
)

type importMembers struct {
	Include []string `json:"include"`
	Exclude []string `json:"exclude"`
}
type importPlan struct {
	Version int           `json:"version"`
	Target  string        `json:"target"`
	Before  importMembers `json:"before"`
	Add     importMembers `json:"add"`
}
type importResult struct {
	Token  string        `json:"token,omitempty"`
	Result string        `json:"result"`
	Add    importMembers `json:"add"`
}

var importGroupName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)
var importLabel = regexp.MustCompile(`^[a-z0-9]([a-z0-9-]{0,61}[a-z0-9])?$`)

func importDomains(v importMembers) bool {
	if v.Include == nil || v.Exclude == nil || len(v.Include)+len(v.Exclude) > 1000 {
		return false
	}
	seen := map[string]bool{}
	for _, names := range [][]string{v.Include, v.Exclude} {
		for _, name := range names {
			if len(name) > 253 || !strings.Contains(name, ".") || !strings.ContainsAny(name, "abcdefghijklmnopqrstuvwxyz-") || seen[name] {
				return false
			}
			for _, label := range strings.Split(name, ".") {
				if !importLabel.MatchString(label) {
					return false
				}
			}
			seen[name] = true
		}
	}
	return true
}
func importRead(in io.Reader) (importPlan, error) {
	var p importPlan
	raw, err := io.ReadAll(io.LimitReader(in, 256*1024+1))
	if err != nil {
		return p, err
	}
	if len(raw) > 256*1024 {
		return p, errors.New("import plan too large")
	}
	d := json.NewDecoder(strings.NewReader(string(raw)))
	d.DisallowUnknownFields()
	if err := d.Decode(&p); err != nil {
		return p, err
	}
	if err := d.Decode(new(any)); err != io.EOF {
		return p, errors.New("invalid plan suffix")
	}
	if p.Version != 1 || !importGroupName.MatchString(p.Target) || strings.EqualFold(p.Target, "AdaptiveAuto") ||
		!importDomains(p.Before) || !importDomains(p.Add) ||
		len(p.Before.Include)+len(p.Before.Exclude)+len(p.Add.Include)+len(p.Add.Exclude) > 300 {
		return p, errors.New("invalid import plan")
	}
	for _, n := range append(slices.Clone(p.Add.Include), p.Add.Exclude...) {
		if slices.Contains(p.Before.Include, n) || slices.Contains(p.Before.Exclude, n) {
			return p, errors.New("overlapping import plan")
		}
	}
	return p, nil
}
func importTarget(m *ndm.Model, g string) bool {
	return m != nil && m.GroupHasNoReferences(g) && len(m.Groups[g].Other) == 0
}
func sameImportMembers(a, b []string) bool {
	x, y := slices.Clone(a), slices.Clone(b)
	slices.Sort(x)
	slices.Sort(y)
	return slices.Equal(x, y)
}
func portableImport(r exec.Router, j *journal.Journal, p importPlan, confirm, owner string) (importResult, error) {
	result := importResult{Add: p.Add}
	if owner == "" {
		return result, errors.New("missing owner evidence")
	}
	if err := j.Gate(); err != nil {
		return result, err
	}
	m, err := r.Read(nil)
	if err != nil {
		return result, err
	}
	g := p.Target
	area := "group:" + g
	if !importTarget(m, g) || !sameImportMembers(m.Groups[g].Include, p.Before.Include) || !sameImportMembers(m.Groups[g].Exclude, p.Before.Exclude) {
		return result, errors.New("import target changed or ineligible")
	}
	pre := m.Fingerprint(area)
	epoch := ""
	if x, ok := r.(interface{ epoch() string }); ok {
		epoch = x.epoch()
	}
	seal, _ := json.Marshal([]any{"portable-import-v1", p, pre, owner, epoch})
	token := fmt.Sprintf("%x", sha256.Sum256(seal))
	if confirm == "" {
		result.Token, result.Result = token, "preview"
		return result, nil
	}
	if confirm != token {
		return result, errors.New("stale import confirmation")
	}
	if len(p.Add.Include)+len(p.Add.Exclude) == 0 {
		result.Result = "unchanged"
		return result, nil
	}
	tx := &plan.Plan{}
	for _, row := range []struct {
		kind   string
		values []string
	}{{"include", p.Add.Include}, {"exclude", p.Add.Exclude}} {
		for _, host := range row.values {
			cmd := "object-group fqdn " + g + " " + row.kind + " " + host
			tx.Steps = append(tx.Steps, plan.Step{Area: area, Cmd: cmd, Undo: "no " + cmd})
		}
	}
	allowed := func(cur *ndm.Model) error {
		if !importTarget(cur, g) {
			return errors.New("import target is no longer isolated")
		}
		return nil
	}
	back := func(cur *ndm.Model) ([]string, *ndm.Model) {
		if allowed(cur) != nil {
			return nil, nil
		}
		clone := cur.Clone()
		var cmds []string
		for i := len(tx.Steps) - 1; i >= 0; i-- {
			s := tx.Steps[i]
			w := strings.Fields(s.Cmd)
			v := cur.Groups[g].Include
			if w[3] == "exclude" {
				v = cur.Groups[g].Exclude
			}
			if !slices.Contains(v, w[4]) {
				continue
			}
			if clone.Apply(s.Undo) != nil {
				return nil, nil
			}
			cmds = append(cmds, s.Undo)
		}
		if clone.Fingerprint(area) != pre {
			return nil, nil
		}
		return cmds, m
	}
	out, err := exec.RunWith(r, j, fmt.Sprintf("portable-import-%d", time.Now().UnixNano()), m, tx, exec.Options{
		RequireSaveProof: true, BeforeWrite: allowed, Verify: allowed, Compensate: back,
	})
	if err != nil {
		return result, err
	}
	if out == nil || out.Outcome.State != "done" || !out.Outcome.Saved {
		if out != nil && out.Outcome.State == "unknown" {
			return result, journal.ErrBlocked
		}
		return result, errors.New("import write did not persist")
	}
	result.Result = "changed"
	return result, nil
}

// Called only by the console helper under its eligibility and writer locks.
func portableImportCLI(confirm, owner, journalDir string) {
	p, err := importRead(os.Stdin)
	if err != nil {
		fmt.Println(`{"ok":false,"error":"portable_plan_invalid"}`)
		return
	}
	r := router.New(rci.New("127.0.0.1:79", confirm == ""), false)
	native := &nativeImportRouter{group: p.Target, read: domaininventory.ReadImportConfiguration, send: r.Send}
	res, err := portableImport(native, &journal.Journal{Dir: journalDir}, p, confirm, owner)
	if err != nil {
		code := "portable_import_refused"
		if errors.Is(err, journal.ErrBlocked) {
			code = "portable_import_recovery_required"
		}
		fmt.Printf("{\"ok\":false,\"error\":%q}\n", code)
		return
	}
	_ = json.NewEncoder(os.Stdout).Encode(struct {
		OK bool `json:"ok"`
		importResult
	}{true, res})
}
