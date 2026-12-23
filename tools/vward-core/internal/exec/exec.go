// Package exec runs one plan on the router as ONE batch: gate -> check that the affected
// areas did not change since the plan (CAS, right before sending) -> pending record ->
// one RCI request -> one read of the affected areas -> every step proven, or the areas
// put back to their pre-image (compensation), or the operation left «unknown» (blocks new
// ones). The same semantics as the shell executor: success only after the read proves it.
package exec

import (
	"errors"
	"fmt"
	"slices"
	"sort"
	"strings"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/plan"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

// Router: narrow reads of areas and one batch of commands.
type Router interface {
	Read(areas []string) (*ndm.Model, error)
	Send(cmds []string) ([]rci.Result, error)
}

type Result struct {
	Outcome journal.Outcome
	Reads   int
	Batches int
}

var ErrChanged = errors.New("exec: the router changed since the plan")

func areasOf(p *plan.Plan) []string {
	seen := map[string]bool{}
	var out []string
	for _, s := range p.Steps {
		if !seen[s.Area] {
			seen[s.Area] = true
			out = append(out, s.Area)
		}
	}
	sort.Strings(out)
	return out
}

func prints(m *ndm.Model, areas []string) map[string]string {
	out := map[string]string{}
	for _, a := range areas {
		out[a] = m.Fingerprint(a)
	}
	return out
}

func equal(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// Options of one run. NoSave: no «system configuration save» after a proven batch (a caller
// that writes often, Autopodbor, saves on its own schedule).
type Options struct {
	RequireSaveProof bool // keep an interrupted write blocked unless its final save was acknowledged
	NoSave           bool
	BeforeWrite      func(*ndm.Model) error // read-only recheck of policy inputs beyond the areas changed
	BeforeWriteRead  []string               // additional router areas needed by BeforeWrite
	// Compensate limits a shared-object transaction to its own changes. It
	// returns the expected fingerprint after applying the inverse commands.
	Compensate func(*ndm.Model) ([]string, *ndm.Model)
	Verify     func(*ndm.Model) error // confirm policy and references after a shared-object write
	AfterSave  func(*ndm.Model) error // advance pre-existing local proof before recording success
}

// Run executes p, planned from the model planned, and saves the configuration once proven.
func Run(r Router, j *journal.Journal, op string, planned *ndm.Model, p *plan.Plan) (*Result, error) {
	return RunWith(r, j, op, planned, p, Options{})
}

// RunWith: Run with options.
func RunWith(r Router, j *journal.Journal, op string, planned *ndm.Model, p *plan.Plan, opt Options) (*Result, error) {
	res := &Result{}
	if opt.RequireSaveProof && (opt.NoSave || opt.Compensate == nil) {
		return nil, errors.New("exec: durable writes require save and scoped compensation")
	}
	if len(p.Steps) == 0 {
		// A converged repeat: nothing read again, nothing written, no journal.
		res.Outcome = journal.Outcome{State: "done", Reason: "unchanged"}
		return res, nil
	}
	if err := j.Gate(); err != nil {
		return nil, err
	}
	areas := areasOf(p)
	pre := prints(planned, areas)
	expected := planned.Clone()
	for _, s := range p.Steps {
		if err := expected.Apply(s.Cmd); err != nil {
			return nil, err
		}
	}
	post := prints(expected, areas)
	// CAS right before the batch: only the affected areas, read narrowly.
	read := readAreas(areas)
	for _, area := range opt.BeforeWriteRead {
		if !slices.Contains(read, area) {
			read = append(read, area)
		}
	}
	now, err := r.Read(read)
	res.Reads++
	if err != nil {
		return nil, fmt.Errorf("exec: read before the batch: %w", err)
	}
	if !equal(prints(now, areas), pre) {
		return res, ErrChanged
	}
	if opt.BeforeWrite != nil {
		if err := opt.BeforeWrite(now); err != nil {
			return res, err
		}
	}
	if err := j.Begin(journal.Pending{Op: op, Commands: p.Commands(), Undo: p.Undo(len(p.Steps)), Pre: pre, Post: post, RequireSaveProof: opt.RequireSaveProof}); err != nil {
		return nil, err
	}
	results, sendErr := r.Send(p.Commands())
	res.Batches++
	var notes []string
	for _, x := range results {
		if x.Status == "error" {
			notes = append(notes, x.Command+": "+x.Message)
		}
	}
	afterRead := readAreas(areas)
	if opt.Verify != nil {
		afterRead = read
	}
	after, err := r.Read(afterRead)
	res.Reads++
	if err == nil {
		err = checkReadAreas(after, afterRead)
	}
	if err != nil {
		// No proof either way: unknown, blocks until recovery reads again.
		o := journal.Outcome{State: "unknown", Reason: "no read after the batch: " + err.Error(), Results: notes}
		res.Outcome = o
		return res, j.Finish(op, o)
	}
	got := prints(after, areas)
	switch {
	case equal(got, post):
		if opt.Verify != nil {
			if err := opt.Verify(after); err != nil {
				return compensate(r, j, op, res, planned, after, areas, p, opt, err.Error(), notes)
			}
		}
		o := journal.Outcome{State: "done", Reason: "verified", Applied: len(p.Steps), Results: notes}
		if !opt.NoSave {
			if sr, err := r.Send([]string{"system configuration save"}); err == nil && len(sr) == 1 && sr[0].Status != "error" {
				o.Saved = true
			}
			res.Batches++
		}
		if opt.RequireSaveProof && !o.Saved {
			// An unacknowledged save may have committed; never repeat or undo blindly.
			res.Outcome = journal.Outcome{State: "unknown", Reason: "durable save unverified", Results: notes}
			return res, j.Finish(op, res.Outcome)
		}
		if opt.Compensate != nil && !o.Saved && !opt.NoSave {
			return compensate(r, j, op, res, planned, after, areas, p, opt, "configuration save not confirmed", notes)
		}
		if o.Saved && opt.AfterSave != nil {
			if err := opt.AfterSave(after); err != nil {
				return compensate(r, j, op, res, planned, after, areas, p, opt, err.Error(), notes)
			}
		}
		res.Outcome = o
		return res, j.Finish(op, o)
	case equal(got, pre):
		why := "not applied"
		if sendErr != nil {
			why += ": " + sendErr.Error()
		}
		o := journal.Outcome{State: "failed", Reason: why, Results: notes}
		res.Outcome = o
		return res, j.Finish(op, o)
	}
	return compensate(r, j, op, res, planned, after, areas, p, opt, "partial batch", notes)
}

func compensate(r Router, j *journal.Journal, op string, res *Result, planned, after *ndm.Model,
	areas []string, p *plan.Plan, opt Options, reason string, notes []string) (*Result, error) {
	want := planned
	var back []string
	if opt.Compensate == nil {
		back = restore(after, planned, areas, touchedDoH(p))
	} else {
		back, want = opt.Compensate(after)
	}
	if len(back) > 0 {
		r.Send(back)
		res.Batches++
	}
	restoredRead := readAreas(areas)
	again, err := r.Read(restoredRead)
	res.Reads++
	o := journal.Outcome{State: "unknown", Reason: reason + ", compensation not proven", Results: notes}
	if err == nil && checkReadAreas(again, restoredRead) == nil && want != nil && equal(prints(again, areas), prints(want, areas)) {
		o.State, o.Reason = "failed", reason+", compensated"
		// A lost save reply can mean the changed configuration reached disk.
		if opt.Compensate != nil {
			saved, err := r.Send([]string{"system configuration save"})
			res.Batches++
			if err != nil || len(saved) != 1 || saved[0].Status == "error" {
				o.State, o.Reason = "unknown", reason+", compensation save not proven"
			}
		}
	}
	res.Outcome = o
	return res, j.Finish(op, o)
}

func checkReadAreas(model *ndm.Model, areas []string) error {
	for _, area := range areas {
		if !model.Read[area] {
			return fmt.Errorf("incomplete router configuration: %s", area)
		}
	}
	return nil
}

// ReadAreas: the router areas behind plan areas (recovery reads the same ones).
func ReadAreas(areas []string) []string { return readAreas(areas) }

// readAreas: the router areas behind plan areas.
func readAreas(areas []string) []string {
	need := map[string]bool{}
	for _, a := range areas {
		switch {
		case strings.HasPrefix(a, "group:"):
			need["groups"] = true
		case strings.HasPrefix(a, "route:"):
			need["routes"] = true
		case a == "doh":
			need["doh"] = true
		}
	}
	var out []string
	for k := range need {
		out = append(out, k)
	}
	sort.Strings(out)
	return out
}

// restore: commands taking the current image of the areas back to the pre-image.
// touchedDoH: the Smart DNS rows this plan adds or removes; only they are ever put back
// (the dns-proxy area is shared with the owner's rows, which compensation never touches).
func touchedDoH(p *plan.Plan) map[string]bool {
	out := map[string]bool{}
	for _, s := range p.Steps {
		if s.Area != "doh" {
			continue
		}
		raw := strings.TrimPrefix(strings.TrimPrefix(s.Cmd, "dns-proxy "), "no ")
		out[raw] = true
	}
	return out
}

func restore(cur, pre *ndm.Model, areas []string, doh map[string]bool) []string {
	var cmds []string
	for _, a := range areas {
		kind, name, _ := strings.Cut(a, ":")
		switch kind {
		case "group":
			pg, pok := pre.Groups[name]
			cg, cok := cur.Groups[name]
			if !pok {
				if cok {
					cmds = append(cmds, "no object-group fqdn "+name)
				}
				continue
			}
			have := map[string]bool{}
			if cok {
				for _, d := range cg.Include {
					have[d] = true
				}
			}
			want := map[string]bool{}
			for _, d := range pg.Include {
				want[d] = true
				if !have[d] {
					cmds = append(cmds, "object-group fqdn "+name+" include "+d)
				}
			}
			haveEx := map[string]bool{}
			if cok {
				for _, d := range cg.Exclude {
					haveEx[d] = true
				}
			}
			wantEx := map[string]bool{}
			for _, d := range pg.Exclude {
				wantEx[d] = true
				if !haveEx[d] {
					cmds = append(cmds, "object-group fqdn "+name+" exclude "+d)
				}
			}
			if cok {
				for _, d := range cg.Exclude {
					if !wantEx[d] {
						cmds = append(cmds, "no object-group fqdn "+name+" exclude "+d)
					}
				}
				for _, d := range cg.Include {
					if !want[d] {
						cmds = append(cmds, "no object-group fqdn "+name+" include "+d)
					}
				}
				if cg.Description != pg.Description {
					if pg.Description == "" {
						cmds = append(cmds, "no object-group fqdn "+name+" description")
					} else {
						cmds = append(cmds, "object-group fqdn "+name+" description "+pg.Description)
					}
				}
			}
		case "route":
			for _, r := range cur.RoutesOf(name) {
				if !hasRoute(pre.RoutesOf(name), r) {
					cmds = append(cmds, routeCmd("no ", r))
				}
			}
			for _, r := range pre.RoutesOf(name) {
				if !hasRoute(cur.RoutesOf(name), r) {
					cmds = append(cmds, routeCmd("", r))
				}
			}
		case "doh":
			p := map[string]bool{}
			for _, r := range pre.DoH {
				p[r.Raw] = true
			}
			c := map[string]bool{}
			for _, r := range cur.DoH {
				c[r.Raw] = true
				if !p[r.Raw] && doh[r.Raw] {
					cmds = append(cmds, "dns-proxy no "+r.Raw)
				}
			}
			for _, r := range pre.DoH {
				if !c[r.Raw] && doh[r.Raw] {
					cmds = append(cmds, "dns-proxy "+r.Raw)
				}
			}
		}
	}
	return cmds
}

func hasRoute(rs []ndm.Route, r ndm.Route) bool {
	for _, x := range rs {
		if x == r {
			return true
		}
	}
	return false
}

// routeCmd: options only with an added route (see plan.routeCmd, Viva 12.11.2026).
func routeCmd(no string, r ndm.Route) string {
	c := "dns-proxy " + no + "route object-group " + r.Group + " " + r.Target
	if r.Options != "" && no == "" {
		c += " " + r.Options
	}
	return c
}
