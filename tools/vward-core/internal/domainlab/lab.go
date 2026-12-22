// Package domainlab persists synthetic snapshots in a private local directory.
// It cannot access the router and is not imported by the installed worker.
package domainlab

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"slices"
	"strings"
	"syscall"

	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
)

const maxRecord = 2 << 20

type Journal struct {
	Format    string
	Before    lc.State
	Request   lc.Request
	Expected  string
	Result    lc.Result
	Completed int
	Unknown   bool
}

type Lab struct{ path, pending string }

func hold(reason string) lc.Result {
	return lc.Result{State: "hold", Reason: reason}
}
func noChange() lc.Result {
	return lc.Result{State: "unchanged", Reason: "already_current"}
}
func strict(path string, v any) error {
	st, e := os.Lstat(path)
	if e != nil {
		return e
	}
	if !st.Mode().IsRegular() || !ownInfo(st) || st.Mode().Perm()&0022 != 0 || st.Size() > maxRecord || st.Size() < 1 {
		return fmt.Errorf("unusable fixture file")
	}
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	now, e := f.Stat()
	if e != nil || !os.SameFile(st, now) {
		return fmt.Errorf("fixture file changed")
	}
	b, e := io.ReadAll(io.LimitReader(f, maxRecord+1))
	if e != nil || len(b) > maxRecord {
		return fmt.Errorf("oversized fixture")
	}
	d := json.NewDecoder(bytes.NewReader(b))
	d.DisallowUnknownFields()
	if e = d.Decode(v); e != nil {
		return e
	}
	if d.Decode(new(any)) != io.EOF {
		return fmt.Errorf("extra fixture data")
	}
	return nil
}
func syncDir(path string) error {
	d, e := os.Open(filepath.Dir(path))
	if e != nil {
		return e
	}
	defer d.Close()
	return d.Sync()
}
func atomic(path string, v any) error {
	b, e := json.MarshalIndent(v, "", "  ")
	if e != nil || len(b) > maxRecord {
		return fmt.Errorf("fixture image too large")
	}
	f, e := os.CreateTemp(filepath.Dir(path), ".domain-list-lab-")
	if e != nil {
		return e
	}
	defer os.Remove(f.Name())
	_, w := f.Write(append(b, '\n'))
	if e = errors.Join(w, f.Sync(), f.Close()); e != nil {
		return e
	}
	if e = os.Rename(f.Name(), path); e != nil {
		return e
	}
	return syncDir(path)
}
func ownInfo(i os.FileInfo) bool {
	st, ok := i.Sys().(*syscall.Stat_t)
	return ok && st.Uid == uint32(os.Geteuid())
}
func lock(path string) (*os.File, error) {
	i, e := os.Lstat(path)
	if e != nil || !i.IsDir() || !ownInfo(i) || i.Mode().Perm()&0077 != 0 {
		return nil, fmt.Errorf("require private owned fixture directory")
	}
	f, e := os.Open(path)
	if e != nil {
		return nil, e
	}
	now, e := f.Stat()
	if e != nil || !os.SameFile(now, i) {
		f.Close()
		return nil, fmt.Errorf("fixture directory changed")
	}
	if e = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); e != nil {
		f.Close()
		return nil, e
	}
	return f, nil
}
func (l Lab) read() (lc.State, error) {
	var v lc.State
	if e := strict(l.path, &v); e != nil {
		return v, e
	}
	if v.Format != lc.Format {
		return v, fmt.Errorf("not a domain-list lab fixture")
	}
	return v, nil
}
func (l Lab) journal() (*Journal, error) {
	var j Journal
	e := strict(l.pending, &j)
	if os.IsNotExist(e) {
		return nil, nil
	}
	if e != nil || j.Format != lc.Format || j.Before.Format != lc.Format || j.Expected == "" ||
		j.Result.State != "planned" || j.Completed < 0 || j.Completed > len(j.Result.Phases) {
		return nil, fmt.Errorf("invalid recovery snapshot")
	}
	if !reflect.DeepEqual(j.Result, lc.Decide(j.Before, j.Request)) {
		return nil, fmt.Errorf("recovery plan disagrees with preimage")
	}
	checkpoint := j.Before
	checkpoint.Running = slices.Clone(j.Before.Running)
	for _, p := range j.Result.Phases[:j.Completed] {
		checkpoint.Running = append(checkpoint.Running, p.Commands...)
	}
	checkpoint.Saved = slices.Clone(checkpoint.Running)
	if lc.Digest(checkpoint) != j.Expected {
		return nil, fmt.Errorf("recovery checkpoint disagrees with verified phases")
	}
	return &j, nil
}
func (l Lab) finish() error {
	if e := os.Remove(l.pending); e != nil {
		return e
	}
	return syncDir(l.pending)
}
func (l Lab) apply(r lc.Request, token, fault string) lc.Result {
	j, e := l.journal()
	if e != nil || j != nil {
		return hold("pending_recovery")
	}
	s, e := l.read()
	if e != nil {
		return hold("invalid_fixture")
	}
	p := lc.Decide(s, r)
	if lc.Seal(s, r, p) != token {
		return hold("snapshot_changed")
	}
	if p.State != "planned" {
		return p
	}
	j = &Journal{Format: lc.Format, Before: s, Request: r, Expected: lc.Digest(s), Result: p}
	if e = atomic(l.pending, j); e != nil {
		return hold("journal_unavailable")
	}
	return l.advance(j, fault)
}
func (l Lab) recover() lc.Result {
	j, e := l.journal()
	if e != nil {
		return hold("pending_recovery")
	}
	if j == nil {
		return noChange()
	}
	if j.Unknown {
		return hold("unknown_ack")
	}
	return l.advance(j, "")
}
func (l Lab) advance(j *Journal, fault string) lc.Result {
	s, e := l.read()
	if e != nil || lc.Digest(s) != j.Expected {
		return hold("snapshot_changed")
	}
	for i := j.Completed; i < len(j.Result.Phases); i++ {
		p := j.Result.Phases[i]
		start, e := l.read()
		if e != nil || lc.Digest(start) != j.Expected {
			return hold("snapshot_changed")
		}
		now := start
		now.Running = append(slices.Clone(start.Running), p.Commands...)
		// Validate the real NDM command model before touching the supplied
		// fixture file. A generated command cannot alter unrelated sections.
		before, _, e0 := lc.Views(start)
		after, _, e1 := lc.Views(now)
		if e0 != nil || e1 != nil || !reflect.DeepEqual(before.DoH, after.DoH) ||
			!reflect.DeepEqual(before.NameServers, after.NameServers) ||
			!reflect.DeepEqual(before.IPRoutes, after.IPRoutes) ||
			!reflect.DeepEqual(before.Interfaces, after.Interfaces) ||
			!reflect.DeepEqual(before.DNSOther, after.DNSOther) || before.DNSFilterMayApply != after.DNSFilterMayApply {
			return hold("unsafe_fixture_mutation")
		}
		// The pending journal is written *before* dispatch. A process kill
		// in the interval can never be inferred to be an acknowledged save.
		j.Unknown = true
		if e = atomic(l.pending, j); e != nil {
			return hold("journal_unavailable")
		}
		if observed, e := l.read(); e != nil || lc.Digest(observed) != j.Expected {
			return hold("snapshot_changed")
		}
		if e = atomic(l.path, now); e != nil {
			return hold("unknown_ack")
		}
		if fault == "lost-ack" || (fault == "lost-ack-second" && i == 1) {
			return hold("unknown_ack")
		}
		if fault == "fail-save" || (fault == "fail-save-second" && i == 1) {
			// This fixture can positively observe no save and exact
			// unchanged preimage. Never compensate an unknown acknowledgement.
			actual, e := l.read()
			if e != nil || lc.Digest(actual) != lc.Digest(now) || !slices.Equal(actual.Saved, start.Saved) {
				return hold("unknown_ack")
			}
			if e = atomic(l.path, j.Before); e != nil {
				return hold("rollback_unverified")
			}
			actual, e = l.read()
			if e != nil || lc.Digest(actual) != lc.Digest(j.Before) || l.finish() != nil {
				return hold("rollback_unverified")
			}
			return lc.Result{State: "rolled_back", Reason: "save_failed"}
		}
		actual, e := l.read()
		if e != nil || lc.Digest(actual) != lc.Digest(now) {
			return hold("snapshot_changed")
		}
		now.Saved = slices.Clone(now.Running)
		if e = atomic(l.path, now); e != nil {
			return hold("unknown_ack")
		}
		actual, e = l.read()
		if fault == "readback" || e != nil || lc.Digest(actual) != lc.Digest(now) || lc.VerifyPhase(actual, p) != nil {
			return hold("target_readback_mismatch")
		}
		j.Expected = lc.Digest(actual)
		j.Completed = i + 1
		j.Unknown = false
		if e = atomic(l.pending, j); e != nil {
			return hold("unknown_ack")
		}
		if i == 0 && fault == "after-first-save" {
			return lc.Result{State: "interrupted", Reason: "between_verified_phases"}
		}
	}
	actual, e := l.read()
	if e != nil || lc.Digest(actual) != j.Expected {
		return hold("snapshot_changed")
	}
	if l.finish() != nil {
		return hold("cleanup_unverified")
	}
	return lc.Result{State: "committed"}
}

func Process(args []string) (any, int) {
	ret := func(p lc.Result, inspect bool) (any, int) {
		if inspect || p.State == "committed" || p.State == "unchanged" {
			return p, 0
		}
		return p, 1
	}
	if len(args) < 2 {
		return hold("usage"), 2
	}
	path, e := filepath.Abs(args[1])
	if e != nil {
		return hold("invalid_fixture"), 1
	}
	f, e := lock(filepath.Dir(path))
	if e != nil {
		return hold("fixture_busy_or_not_private"), 1
	}
	defer f.Close()
	l := Lab{path, path + ".pending"}
	s, e := l.read()
	if e != nil {
		return hold("invalid_fixture"), 1
	}
	switch args[0] {
	case "view":
		if len(args) != 2 {
			return hold("usage"), 2
		}
		m, n, e := lc.Views(s)
		if e != nil {
			return hold("invalid_fixture"), 1
		}
		var evidence = make(map[string]string, len(m.Groups))
		image := lc.ImageForRetirement(s)
		if s.Complete && s.CatalogComplete && s.Generation != "" && s.BaseRunning == s.BaseSaved &&
			slices.Equal(s.Running, s.Saved) && strings.HasSuffix(s.BaseRunning, "\n!\n") {
			for g := range m.Groups {
				evidence[g] = lc.ProofScope(image, m, g)
			}
		}
		return map[string]any{"running": m, "saved": n, "evidence": evidence}, 0
	case "scope":
		if len(args) != 3 || !lc.ValidHost(args[2]) {
			return hold("invalid_domain"), 2
		}
		m, n, e := lc.Views(s)
		if e != nil || !s.Complete || !strings.HasSuffix(s.BaseSaved, "\n!\n") || !strings.HasSuffix(s.BaseRunning, "\n!\n") {
			return hold("incomplete_snapshot"), 1
		}
		rt, rr := lc.Scope(m, args[2])
		st, sr := lc.Scope(n, args[2])
		return map[string]string{"evidence": "model_only", "running": rt, "saved": st,
			"running_status": rr, "saved_status": sr}, 0
	case "plan":
		if len(args) != 3 {
			return hold("usage"), 2
		}
		var r lc.Request
		if strict(args[2], &r) != nil {
			return hold("invalid_request"), 1
		}
		if j, e := l.journal(); e != nil || j != nil {
			return ret(hold("pending_recovery"), true)
		}
		return ret(lc.Preview(s, r), true)
	case "apply":
		if len(args) < 4 || len(args) > 5 {
			return hold("usage"), 2
		}
		fault := ""
		if len(args) == 5 {
			fault = args[4]
		}
		if fault != "" && fault != "fail-save" && fault != "fail-save-second" &&
			fault != "lost-ack" && fault != "lost-ack-second" && fault != "after-first-save" && fault != "readback" {
			return hold("unknown_fixture_fault"), 2
		}
		var r lc.Request
		if strict(args[2], &r) != nil {
			return hold("invalid_request"), 1
		}
		return ret(l.apply(r, args[3], fault), false)
	case "recover":
		if len(args) != 2 {
			return hold("usage"), 2
		}
		return ret(l.recover(), false)
	default:
		return hold("usage"), 2
	}
}
