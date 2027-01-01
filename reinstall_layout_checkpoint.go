package main

// Unwired layout checkpoint persistence. All roots and independent proof pins
// are supplied explicitly. This authenticates neither a caller nor actual
// installed ownership. No component, native, or user-file mutation occurs here.
import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"syscall"
)

type layoutCheckpointProof struct {
	Operation           string
	Schema              int
	ArtifactPin, Native string
	States              []string
}

type layoutCheckpointJournal struct {
	Operation string
	Schema    int
	ProofSHA  string
	Index     int
	State     string
}

type layoutCheckpointContext struct {
	Root, Journal, Proof, ProofSHA string
	Guard                          func() (layoutAuthorityGuard, error)
	Observe                        func() (string, string, error)
}

// Only actual I/O boundaries are injectable. Defaults perform real local file
// operations. This is not a new lifecycle service or production fault API.
type layoutCheckpointIO struct {
	Write             func(*os.File, []byte) (int, error)
	SyncFile, SyncDir func(*os.File) error
	Rename            func(*os.Root, string, string) error
}

func (o layoutCheckpointIO) defaults() layoutCheckpointIO {
	if o.Write == nil {
		o.Write = (*os.File).Write
	}
	if o.SyncFile == nil {
		o.SyncFile = (*os.File).Sync
	}
	if o.SyncDir == nil {
		o.SyncDir = (*os.File).Sync
	}
	if o.Rename == nil {
		o.Rename = (*os.Root).Rename
	}
	return o
}

var errLayoutCheckpoint = errors.New("unconfirmed layout checkpoint; evidence retained")

type layoutCheckpointSession struct {
	ctx   layoutCheckpointContext
	root  *os.Root
	start os.FileInfo
	proof layoutCheckpointProof
}

func checkpointBasename(name string) bool {
	return filepath.IsLocal(name) && filepath.Base(name) == name && name != "."
}

func openLayoutCheckpoint(c layoutCheckpointContext) (*layoutCheckpointSession, error) {
	if !filepath.IsAbs(c.Root) || filepath.Clean(c.Root) != c.Root ||
		!checkpointBasename(c.Journal) || !checkpointBasename(c.Proof) ||
		c.Proof == c.Journal || c.Proof == c.Journal+".next" || !hexDigest(c.ProofSHA) ||
		c.Guard == nil || c.Observe == nil {
		return nil, errLayoutCheckpoint
	}
	g, err := c.Guard()
	if err != nil || !layoutAuthorityGuardClear(g) {
		return nil, errLayoutCheckpoint
	}
	start, err := os.Lstat(c.Root)
	if err != nil || !layoutPrivateDir(start) {
		return nil, errLayoutCheckpoint
	}
	root, err := os.OpenRoot(c.Root)
	if err != nil {
		return nil, err
	}
	s := &layoutCheckpointSession{ctx: c, root: root, start: start}
	opened, err := root.Stat(".")
	if err != nil || !layoutPrivateDir(opened) || !os.SameFile(start, opened) || !start.ModTime().Equal(opened.ModTime()) {
		root.Close()
		return nil, errLayoutCheckpoint
	}
	if _, err := root.Lstat(c.Journal + ".next"); !os.IsNotExist(err) {
		root.Close()
		return nil, errLayoutCheckpoint
	}
	proof, err := s.readProof()
	if err != nil {
		root.Close()
		return nil, err
	}
	s.proof = proof
	return s, nil
}

func (s *layoutCheckpointSession) rootMatches() bool {
	st, err := os.Lstat(s.ctx.Root)
	return err == nil && layoutPrivateDir(st) && os.SameFile(s.start, st)
}

// Read exactly the observed bounded regular file, using the shared descriptor
// verification instead of legacy path ReadFile. Returned metadata is checked
// again before replacing an existing journal.
func (s *layoutCheckpointSession) readFile(name string) ([]byte, os.FileInfo, error) {
	st, err := s.root.Lstat(name)
	if err != nil {
		return nil, nil, err
	}
	e := layoutFileEvidence{Mode: 0600, Size: st.Size()}
	if e.Size < 0 || e.Size > layoutReceiptInputMax || !layoutSameDevice(s.start, st) || !layoutFileMatches(st, e) {
		return nil, nil, errLayoutCheckpoint
	}
	var b []byte
	err = withVerifiedLayoutFile(s.root, name, st, e, func(f *os.File) error {
		p, err := io.ReadAll(io.LimitReader(f, e.Size+1))
		if err != nil {
			return err
		}
		if int64(len(p)) != e.Size {
			return errLayoutCheckpoint
		}
		b = p
		return nil
	})
	if err != nil {
		return nil, nil, err
	}
	return b, st, nil
}

func (s *layoutCheckpointSession) readProof() (layoutCheckpointProof, error) {
	var zero layoutCheckpointProof
	b, _, err := s.readFile(s.ctx.Proof)
	if err != nil {
		return zero, err
	}
	if fmt.Sprintf("%x", sha256.Sum256(b)) != s.ctx.ProofSHA {
		return zero, errLayoutCheckpoint
	}
	if _, err := strictLayoutReceiptObject(b, []string{"Operation", "Schema", "ArtifactPin", "Native", "States"}, 5); err != nil {
		return zero, err
	}
	var p layoutCheckpointProof
	if err := json.Unmarshal(b, &p); err != nil {
		return zero, err
	}
	if p.Operation != "layout-proof" || p.Schema != 1 || !hexDigest(p.ArtifactPin) || !hexDigest(p.Native) ||
		len(p.States) == 0 || len(p.States) > 64 {
		return zero, errLayoutCheckpoint
	}
	// A recoverable phase must have independently observable, distinct
	// state evidence. Sync-only steps with identical observations are not
	// separate durable phases. Compare decoded bytes (including case aliases).
	seen := make(map[[32]byte]struct{}, len(p.States))
	for _, state := range p.States {
		var digest [32]byte
		if len(state) != 64 {
			return zero, errLayoutCheckpoint
		}
		if _, err := hex.Decode(digest[:], []byte(state)); err != nil {
			return zero, errLayoutCheckpoint
		}
		if _, duplicate := seen[digest]; duplicate {
			return zero, errLayoutCheckpoint
		}
		seen[digest] = struct{}{}
	}
	return p, nil
}

func (s *layoutCheckpointSession) readJournal() (layoutCheckpointJournal, os.FileInfo, error) {
	var zero layoutCheckpointJournal
	b, st, err := s.readFile(s.ctx.Journal)
	if err != nil {
		return zero, nil, err
	}
	if _, err := strictLayoutReceiptObject(b, []string{"Operation", "Schema", "ProofSHA", "Index", "State"}, 5); err != nil {
		return zero, nil, err
	}
	var j layoutCheckpointJournal
	if err := json.Unmarshal(b, &j); err != nil {
		return zero, nil, err
	}
	if j.Operation != "layout-migration" || j.Schema != 1 || j.ProofSHA != s.ctx.ProofSHA ||
		j.Index < 0 || j.Index >= len(s.proof.States) || j.State != s.proof.States[j.Index] {
		return zero, nil, errLayoutCheckpoint
	}
	return j, st, nil
}

func (s *layoutCheckpointSession) verify(index int) error {
	if index < 0 || index >= len(s.proof.States) || !s.rootMatches() {
		return errLayoutCheckpoint
	}
	g, err := s.ctx.Guard()
	if err != nil || !layoutAuthorityGuardClear(g) {
		return errLayoutCheckpoint
	}
	// Recheck independent proof, not data authenticated by the journal.
	if _, err := s.readProof(); err != nil {
		return err
	}
	state, native, err := s.ctx.Observe()
	if err != nil || state != s.proof.States[index] || native != s.proof.Native {
		return errLayoutCheckpoint
	}
	final, err := s.ctx.Guard()
	if err != nil || final != g || !s.rootMatches() {
		return errLayoutCheckpoint
	}
	return nil
}

func (s *layoutCheckpointSession) journal(index int) layoutCheckpointJournal {
	return layoutCheckpointJournal{Operation: "layout-migration", Schema: 1, ProofSHA: s.ctx.ProofSHA, Index: index, State: s.proof.States[index]}
}

// Existing O_EXCL/write/fsync lifecycle pattern, with exact byte count checks
// and rooted descriptor. A failed/torn marker is deliberately retained.
func (s *layoutCheckpointSession) writeExclusive(name string, j layoutCheckpointJournal, ops layoutCheckpointIO) (os.FileInfo, error) {
	b, err := json.Marshal(j)
	if err != nil || len(b) > layoutReceiptInputMax {
		return nil, errLayoutCheckpoint
	}
	f, err := s.root.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0600)
	if err != nil {
		return nil, err
	}
	st, err := f.Stat()
	if err == nil && (!layoutSameDevice(s.start, st) || !layoutFileMatches(st, layoutFileEvidence{Mode: 0600, Size: 0})) {
		err = errLayoutCheckpoint
	}
	if err == nil {
		n, writeErr := ops.Write(f, b)
		err = writeErr
		if err == nil && n != len(b) {
			err = io.ErrShortWrite
		}
	}
	if err == nil {
		err = ops.SyncFile(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return nil, err
	}
	observed, observedInfo, err := s.readFile(name)
	if err != nil || !os.SameFile(st, observedInfo) || string(observed) != string(b) {
		return nil, errLayoutCheckpoint
	}
	return observedInfo, nil
}

func (s *layoutCheckpointSession) syncDir(ops layoutCheckpointIO) error {
	f, err := s.root.Open(".")
	if err != nil {
		return err
	}
	st, err := f.Stat()
	if err == nil && (!layoutPrivateDir(st) || !os.SameFile(s.start, st)) {
		err = errLayoutCheckpoint
	}
	if err == nil {
		err = ops.SyncDir(f)
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}

func (s *layoutCheckpointSession) confirm(j layoutCheckpointJournal) error {
	if _, err := s.root.Lstat(s.ctx.Journal + ".next"); !os.IsNotExist(err) {
		return errLayoutCheckpoint
	}
	got, _, err := s.readJournal()
	if err != nil || got != j {
		return errLayoutCheckpoint
	}
	return s.verify(j.Index)
}

func beginLayoutCheckpoint(c layoutCheckpointContext, ioOps layoutCheckpointIO) error {
	s, err := openLayoutCheckpoint(c)
	if err != nil {
		return err
	}
	defer s.root.Close()
	if err := s.verify(0); err != nil {
		return err
	}
	ops := ioOps.defaults()
	j := s.journal(0)
	if _, err := s.writeExclusive(c.Journal, j, ops); err != nil {
		return err
	}
	if err := s.syncDir(ops); err != nil {
		return err
	}
	return s.confirm(j)
}

func advanceLayoutCheckpoint(c layoutCheckpointContext, previous int, ioOps layoutCheckpointIO) error {
	s, err := openLayoutCheckpoint(c)
	if err != nil {
		return err
	}
	defer s.root.Close()
	old, oldInfo, err := s.readJournal()
	if err != nil || old.Index != previous || previous >= len(s.proof.States)-1 {
		return errLayoutCheckpoint
	}
	next := s.journal(previous + 1)
	if err := s.verify(next.Index); err != nil {
		return err
	}
	ops := ioOps.defaults()
	temp := c.Journal + ".next"
	tempInfo, err := s.writeExclusive(temp, next, ops)
	if err != nil {
		return err
	}
	got, atPath, err := s.readJournal()
	if err != nil || got != old || !os.SameFile(oldInfo, atPath) || oldInfo.Size() != atPath.Size() || !oldInfo.ModTime().Equal(atPath.ModTime()) {
		return errLayoutCheckpoint
	}
	if err := s.verify(next.Index); err != nil {
		return err
	}
	nextBytes, err := json.Marshal(next)
	if err != nil {
		return err
	}
	tempBytes, currentTemp, err := s.readFile(temp)
	if err != nil || !os.SameFile(tempInfo, currentTemp) || !tempInfo.ModTime().Equal(currentTemp.ModTime()) ||
		string(tempBytes) != string(nextBytes) {
		return errLayoutCheckpoint
	}
	if err := ops.Rename(s.root, temp, c.Journal); err != nil {
		return err
	}
	if err := s.syncDir(ops); err != nil {
		return err
	}
	return s.confirm(next)
}

// On a fresh session only independently proven exact visible state is
// accepted. Re-sync the confirmed descriptor and directory; this is a host
// durability attempt, not a proof of device power-loss behavior.
func recoverLayoutCheckpoint(c layoutCheckpointContext, ioOps layoutCheckpointIO) (int, error) {
	s, err := openLayoutCheckpoint(c)
	if err != nil {
		return -1, err
	}
	defer s.root.Close()
	j, st, err := s.readJournal()
	if err != nil {
		return -1, err
	}
	if err := s.verify(j.Index); err != nil {
		return -1, err
	}
	ops := ioOps.defaults()
	e := layoutFileEvidence{Mode: 0600, Size: st.Size()}
	if err := withVerifiedLayoutFile(s.root, c.Journal, st, e, ops.SyncFile); err != nil {
		return -1, err
	}
	if err := s.syncDir(ops); err != nil {
		return -1, err
	}
	if err := s.confirm(j); err != nil {
		return -1, err
	}
	return j.Index, nil
}
