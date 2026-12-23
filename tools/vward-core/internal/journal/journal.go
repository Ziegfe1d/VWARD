// Package journal is the write-ahead journal of routing operations, with the semantics of
// the shell journal (vward-routing-journal.sh): one directory per operation, records
// written atomically (temp + fsync + rename); «pending» is written BEFORE anything is sent
// and holds the pre-image and the expected post-image of every affected area. The state of
// an operation: resolved > unknown > done|failed > pending > plan. A pending or unknown
// operation blocks every new one (Gate). An operation id is used once: never replayed.
package journal

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
)

type Journal struct{ Dir string }

type Pending struct {
	Op               string            `json:"op"`
	Commands         []string          `json:"commands"`
	Undo             []string          `json:"undo"`
	Pre              map[string]string `json:"pre"`                          // area -> fingerprint before
	Post             map[string]string `json:"post"`                         // area -> expected fingerprint after
	RequireSaveProof bool              `json:"require_save_proof,omitempty"` // do not infer a persisted result from the running config
}

type Outcome struct {
	State   string   `json:"state"` // done | failed | unknown
	Reason  string   `json:"reason"`
	Applied int      `json:"applied"` // steps proven by the read after the batch
	Results []string `json:"results,omitempty"`
	Saved   bool     `json:"saved"` // «system configuration save» acknowledged
}

var opRe = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]{0,63}$`)

var (
	ErrBlocked = errors.New("journal: a pending or unknown operation blocks new ones")
	ErrReused  = errors.New("journal: operation id already used")
)

func (j *Journal) dir(op string) string { return filepath.Join(j.Dir, op) }

func writeAtomic(path string, data []byte) error {
	tmp := path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Sync(); err != nil {
		f.Close()
		os.Remove(tmp)
		return err
	}
	if err := f.Close(); err != nil {
		os.Remove(tmp)
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		return err
	}
	d, err := os.Open(filepath.Dir(path))
	if err == nil {
		d.Sync()
		d.Close()
	}
	return nil
}

// State of one operation.
func (j *Journal) State(op string) string {
	if !opRe.MatchString(op) {
		return "unknown"
	}
	d := j.dir(op)
	for _, s := range []string{"resolved", "unknown", "done", "failed", "pending", "plan"} {
		if _, err := os.Lstat(filepath.Join(d, s)); err == nil {
			if s == "unknown" || s == "done" || s == "failed" {
				return outcomeState(filepath.Join(d, s), s)
			}
			return s
		}
	}
	return "absent"
}

func outcomeState(path, def string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return "unknown"
	}
	var o Outcome
	if json.Unmarshal(b, &o) != nil || o.State != def {
		return "unknown" // a corrupt or contradictory record
	}
	return def
}

// Gate: no pending or unknown operation anywhere.
func (j *Journal) Gate() error {
	ents, err := os.ReadDir(j.Dir)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	for _, e := range ents {
		if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
			continue
		}
		switch j.State(e.Name()) {
		case "pending", "unknown", "plan":
			return fmt.Errorf("%w: %s", ErrBlocked, e.Name())
		}
	}
	return nil
}

// Begin: the operation directory and its pending record, before anything is sent.
func (j *Journal) Begin(p Pending) error {
	if !opRe.MatchString(p.Op) {
		return fmt.Errorf("journal: invalid operation id %q", p.Op)
	}
	if err := os.MkdirAll(j.Dir, 0o700); err != nil {
		return err
	}
	if err := j.Gate(); err != nil {
		return err
	}
	if err := os.Mkdir(j.dir(p.Op), 0o700); err != nil {
		if errors.Is(err, os.ErrExist) {
			return ErrReused
		}
		return err
	}
	b, _ := json.MarshalIndent(p, "", " ")
	if err := writeAtomic(filepath.Join(j.dir(p.Op), "pending"), b); err != nil {
		return err
	}
	if p.RequireSaveProof {
		// The operation directory itself must survive a restart, not only
		// the bytes of its pending record. Refuse before any router write
		// if the filesystem could not persist the new directory entries.
		for _, path := range []string{j.dir(p.Op), j.Dir, filepath.Dir(j.Dir)} {
			dir, err := os.Open(path)
			if err != nil {
				return err
			}
			err = dir.Sync()
			dir.Close()
			if err != nil {
				return err
			}
		}
	}
	return nil
}

// Finish: the outcome record (done, failed or unknown).
func (j *Journal) Finish(op string, o Outcome) error {
	switch o.State {
	case "done", "failed", "unknown":
	default:
		return fmt.Errorf("journal: invalid outcome %q", o.State)
	}
	b, _ := json.MarshalIndent(o, "", " ")
	return writeAtomic(filepath.Join(j.dir(op), o.State), b)
}

// Pending record of an operation (recovery reads it after a crash).
func (j *Journal) Pending(op string) (*Pending, error) {
	b, err := os.ReadFile(filepath.Join(j.dir(op), "pending"))
	if err != nil {
		return nil, err
	}
	var p Pending
	if err := json.Unmarshal(b, &p); err != nil {
		return nil, err
	}
	return &p, nil
}

// Open: operations that are pending (a crash between send and outcome) or unknown, oldest name first.
func (j *Journal) Open() []string {
	ents, _ := os.ReadDir(j.Dir)
	var out []string
	for _, e := range ents {
		if e.IsDir() {
			if s := j.State(e.Name()); s == "pending" || s == "unknown" {
				out = append(out, e.Name())
			}
		}
	}
	sort.Strings(out)
	return out
}

// Resolve: later evidence closes an unknown or pending operation (done|failed), never a replay.
func (j *Journal) Resolve(op, state, reason string) error {
	if state != "done" && state != "failed" {
		return fmt.Errorf("journal: resolve to %q", state)
	}
	b, _ := json.Marshal(Outcome{State: state, Reason: reason})
	return writeAtomic(filepath.Join(j.dir(op), "resolved"), b)
}

// Prune: of the closed operations (done, failed, resolved) whose id starts with prefix, only
// the newest keep stay (ids sort by time: «PREFIX-UNIXTIME-...»). Open ones always stay.
func (j *Journal) Prune(prefix string, keep int) error {
	ents, err := os.ReadDir(j.Dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	var closed []string
	for _, e := range ents {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), prefix) {
			continue
		}
		switch j.State(e.Name()) {
		case "done", "failed", "resolved":
			closed = append(closed, e.Name())
		}
	}
	sort.Strings(closed)
	for len(closed) > keep {
		if err := os.RemoveAll(j.dir(closed[0])); err != nil {
			return err
		}
		closed = closed[1:]
	}
	return nil
}

// Saved verifies the durable completion record for an operation that called
// system configuration save. A recovery decision alone does not prove a save.
func (j *Journal) Saved(op string) bool {
	if j.State(op) != "done" {
		return false
	}
	b, err := os.ReadFile(filepath.Join(j.dir(op), "done"))
	var o Outcome
	return err == nil && json.Unmarshal(b, &o) == nil && o.State == "done" && o.Saved
}

// SavedGroupMarker returns the private journal's proof of creation for a
// group carrying the corresponding marker in its live description.
func (j *Journal) SavedGroupMarker(group, marker string) bool {
	op, ok := strings.CutPrefix(marker, "VWARD-")
	if !ok || !strings.HasPrefix(op, "member-") || !j.Saved(op) {
		return false
	}
	p, err := j.Pending(op)
	cmd := "object-group fqdn " + group
	return err == nil && p.Pre["group:"+group] == "absent" && len(p.Commands) == 3 &&
		p.Commands[0] == cmd && p.Commands[1] == cmd+" description "+fmt.Sprintf("%q", marker)
}

// SavedMembershipOperations lists saved membership insertions, newest first.
// Other routing operations and unfinished receipts do not grant removal rights.
func (j *Journal) SavedMembershipOperations() []string {
	dirs, _ := os.ReadDir(j.Dir)
	var out []string
	for i := len(dirs) - 1; i >= 0; i-- {
		entry := dirs[i]
		op := entry.Name()
		_, timestamp, _ := strings.Cut(op, "-")
		timestamp, _, _ = strings.Cut(timestamp, "-")
		if entry.IsDir() && strings.HasPrefix(op, "member-") && len(timestamp) == 16 && j.Saved(op) {
			out = append(out, op)
		}
	}
	return out
}
