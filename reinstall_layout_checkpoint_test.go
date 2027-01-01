package main

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type durableCheckpointFixture struct {
	root, anchor, observed string
	ctx                    layoutCheckpointContext
	states                 []string
	guard                  layoutAuthorityGuard
	native                 string
}

func makeDurableCheckpointFixture(t *testing.T) *durableCheckpointFixture {
	t.Helper()
	base := t.TempDir()
	root := filepath.Join(base, "private-checkpoints")
	if err := os.Mkdir(root, 0700); err != nil {
		t.Fatal(err)
	}
	f := &durableCheckpointFixture{
		root: root, anchor: filepath.Join(base, "independent-pin"),
		observed: filepath.Join(base, "observed-fixture"),
		guard:    layoutAuthorityGuard{LockConfirmed: true, LifecycleClear: true, ComponentsConfirmed: true},
		native:   fixtureNativeFingerprint,
	}
	for _, s := range []string{"old", "reserve", "canonical"} {
		f.states = append(f.states, fmt.Sprintf("%x", sha256.Sum256([]byte(s))))
	}
	proof := layoutCheckpointProof{Operation: "layout-proof", Schema: 1, ArtifactPin: strings.Repeat("b", 64),
		Native: f.native, States: f.states}
	raw, err := json.Marshal(proof)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "independent-proof.json"), raw, 0600); err != nil {
		t.Fatal(err)
	}
	pin := fmt.Sprintf("%x", sha256.Sum256(raw))
	// The separate fixture trust anchor is not derived from the journal.
	if err := os.WriteFile(f.anchor, []byte(pin), 0600); err != nil {
		t.Fatal(err)
	}
	f.setState(t, "old")
	f.ctx = layoutCheckpointContext{Root: root, Journal: "layout.pending", Proof: "independent-proof.json", ProofSHA: pin,
		Guard: func() (layoutAuthorityGuard, error) { return f.guard, nil },
		Observe: func() (string, string, error) {
			d, err := fileDigest(f.observed)
			return d, f.native, err
		}}
	return f
}

func (f *durableCheckpointFixture) setState(t *testing.T, data string) {
	t.Helper()
	if err := os.WriteFile(f.observed, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
}

// A new context after a simulated restart reads the independently persisted
// pin; it has no in-memory checkpoint oracle or previous phase token.
func (f *durableCheckpointFixture) restarted(t *testing.T) layoutCheckpointContext {
	t.Helper()
	pin, err := os.ReadFile(f.anchor)
	if err != nil {
		t.Fatal(err)
	}
	c := f.ctx
	c.ProofSHA = string(pin)
	return c
}

func TestDurableLayoutCheckpointRestart(t *testing.T) {
	f := makeDurableCheckpointFixture(t)
	if err := beginLayoutCheckpoint(f.ctx, layoutCheckpointIO{}); err != nil {
		t.Fatal(err)
	}
	for i, data := range []string{"reserve", "canonical"} {
		c := f.restarted(t)
		if got, err := recoverLayoutCheckpoint(c, layoutCheckpointIO{}); err != nil || got != i {
			t.Fatalf("restart checkpoint %d not confirmed: %v", i, err)
		}
		f.setState(t, data)
		if err := advanceLayoutCheckpoint(c, i, layoutCheckpointIO{}); err != nil {
			t.Fatal(err)
		}
	}
	before := layoutFixtureSnapshot(t, filepath.Dir(f.root))
	for i := 0; i < 2; i++ {
		got, err := recoverLayoutCheckpoint(f.restarted(t), layoutCheckpointIO{})
		if err != nil || got != 2 {
			t.Fatal("exact repeated checkpoint not verified")
		}
		assertLayoutUnchanged(t, filepath.Dir(f.root), before)
	}
	p := reinstallPaths{Home: filepath.Join(f.root, "old"), Journal: filepath.Join(f.root, f.ctx.Journal)}
	if err := p.recover(f.native); err == nil {
		t.Fatal("legacy recovery accepted new journal")
	}
	assertLayoutUnchanged(t, filepath.Dir(f.root), before)
}

func TestDurableLayoutCheckpointFaults(t *testing.T) {
	for _, variant := range []string{"initial-short", "initial-write-error", "initial-file-sync", "initial-dir-sync", "advance-short", "advance-write-error", "advance-file-sync", "advance-rename", "advance-dir-sync", "recover-file-sync", "recover-dir-sync"} {
		t.Run(variant, func(t *testing.T) {
			f := makeDurableCheckpointFixture(t)
			injected := errors.New("injected fixture I/O error")
			calls := 0
			ops := layoutCheckpointIO{}
			switch variant {
			case "initial-short", "advance-short":
				ops.Write = func(fd *os.File, b []byte) (int, error) {
					calls++
					return fd.Write(b[:len(b)/2]) // real partial write, no reported error
				}
			case "initial-write-error", "advance-write-error":
				ops.Write = func(fd *os.File, b []byte) (int, error) {
					calls++
					n, err := fd.Write(b[:len(b)/2])
					if err != nil {
						return n, err
					}
					return n, injected
				}
			case "initial-file-sync", "advance-file-sync", "recover-file-sync":
				ops.SyncFile = func(*os.File) error { calls++; return injected }
			case "initial-dir-sync", "advance-dir-sync", "recover-dir-sync":
				ops.SyncDir = func(*os.File) error { calls++; return injected }
			case "advance-rename":
				ops.Rename = func(*os.Root, string, string) error { calls++; return injected }
			}
			var err error
			if strings.HasPrefix(variant, "initial") {
				err = beginLayoutCheckpoint(f.ctx, ops)
			} else {
				if err := beginLayoutCheckpoint(f.ctx, layoutCheckpointIO{}); err != nil {
					t.Fatal(err)
				}
				if strings.HasPrefix(variant, "advance") {
					f.setState(t, "reserve")
					err = advanceLayoutCheckpoint(f.ctx, 0, ops)
				} else {
					_, err = recoverLayoutCheckpoint(f.restarted(t), ops)
				}
			}
			if err == nil || calls != 1 {
				t.Fatal("fault injection was not observed at exact operation")
			}
			before := layoutFixtureSnapshot(t, filepath.Dir(f.root))
			got, err := recoverLayoutCheckpoint(f.restarted(t), layoutCheckpointIO{})
			switch variant {
			case "initial-file-sync", "initial-dir-sync", "recover-file-sync", "recover-dir-sync":
				// Exact visible state can be verified and re-synced on the
				// fresh controlled host; this is not power-loss proof.
				if err != nil || got != 0 {
					t.Fatal("exact state after sync error not reverified")
				}
			case "advance-dir-sync":
				if err != nil || got != 1 {
					t.Fatal("exact renamed checkpoint not reverified")
				}
			default:
				if err == nil {
					t.Fatal("torn or pending checkpoint accepted")
				}
			}
			assertLayoutUnchanged(t, filepath.Dir(f.root), before)
		})
	}
}

func TestDurableLayoutCheckpointUncertainty(t *testing.T) {
	for _, variant := range []string{"no-proof", "proof-tamper", "proof-pin", "proof-overlimit", "proof-symlink", "journal-torn", "journal-duplicate", "journal-overlimit", "journal-symlink", "journal-hardlink", "journal-mode", "foreign-temp", "native-drift", "guard-drift", "mixed-state", "skip-phase"} {
		t.Run(variant, func(t *testing.T) {
			f := makeDurableCheckpointFixture(t)
			if err := beginLayoutCheckpoint(f.ctx, layoutCheckpointIO{}); err != nil {
				t.Fatal(err)
			}
			proof, journal := filepath.Join(f.root, f.ctx.Proof), filepath.Join(f.root, f.ctx.Journal)
			var err error
			switch variant {
			case "no-proof":
				err = os.Remove(proof)
			case "proof-tamper":
				err = os.WriteFile(proof, []byte("{}"), 0600)
			case "proof-pin":
				err = os.WriteFile(f.anchor, []byte(strings.Repeat("c", 64)), 0600)
			case "proof-overlimit":
				err = os.Truncate(proof, 32769)
			case "proof-symlink":
				target := filepath.Join(filepath.Dir(f.root), "proof-target")
				err = os.Rename(proof, target)
				if err == nil {
					err = os.Symlink(target, proof)
				}
			case "journal-symlink":
				target := filepath.Join(filepath.Dir(f.root), "journal-target")
				err = os.Rename(journal, target)
				if err == nil {
					err = os.Symlink(target, journal)
				}
			case "journal-hardlink":
				err = os.Link(journal, filepath.Join(filepath.Dir(f.root), "journal-alias"))
			case "journal-mode":
				err = os.Chmod(journal, 0644)
			case "journal-torn":
				err = os.WriteFile(journal, []byte("{"), 0600)
			case "journal-duplicate":
				b, e := os.ReadFile(journal)
				if e != nil {
					t.Fatal(e)
				}
				err = os.WriteFile(journal, []byte(strings.Replace(string(b), `"Schema":1`, `"Schema":1,"Schema":1`, 1)), 0600)
			case "journal-overlimit":
				err = os.Truncate(journal, 32769)
			case "foreign-temp":
				err = os.WriteFile(journal+".next", []byte("foreign"), 0600)
			case "native-drift":
				f.native = strings.Repeat("c", 64)
			case "guard-drift":
				f.guard.LifecycleClear = false
			case "mixed-state":
				f.setState(t, "unknown")
			case "skip-phase":
				f.setState(t, "canonical")
			}
			if err != nil {
				t.Fatal(err)
			}
			before := layoutFixtureSnapshot(t, filepath.Dir(f.root))
			c := f.restarted(t)
			if _, err := recoverLayoutCheckpoint(c, layoutCheckpointIO{}); err == nil {
				t.Fatal("uncertain checkpoint accepted")
			}
			if err := advanceLayoutCheckpoint(c, 0, layoutCheckpointIO{}); err == nil {
				t.Fatal("uncertain advance accepted")
			}
			assertLayoutUnchanged(t, filepath.Dir(f.root), before)
		})
	}
}

func TestDurableCheckpointTempDrift(t *testing.T) {
	f := makeDurableCheckpointFixture(t)
	if err := beginLayoutCheckpoint(f.ctx, layoutCheckpointIO{}); err != nil {
		t.Fatal(err)
	}
	f.setState(t, "reserve")
	c := f.restarted(t)
	count := 0
	observe := c.Observe
	c.Observe = func() (string, string, error) {
		count++
		if count == 2 {
			// Fixture simulates replacement of the just-written candidate
			// by identical bytes on a different inode before rename.
			tmp := filepath.Join(f.root, c.Journal+".next")
			b, err := os.ReadFile(tmp)
			if err != nil {
				return "", "", err
			}
			if err := os.Rename(tmp, filepath.Join(filepath.Dir(f.root), "old-temp")); err != nil {
				return "", "", err
			}
			if err := os.WriteFile(tmp, b, 0600); err != nil {
				return "", "", err
			}
		}
		return observe()
	}
	if err := advanceLayoutCheckpoint(c, 0, layoutCheckpointIO{}); err == nil {
		t.Fatal("replaced temp candidate accepted")
	}
	before := layoutFixtureSnapshot(t, filepath.Dir(f.root))
	if _, err := recoverLayoutCheckpoint(f.restarted(t), layoutCheckpointIO{}); err == nil {
		t.Fatal("pending temp accepted")
	}
	assertLayoutUnchanged(t, filepath.Dir(f.root), before)
}

func TestDurableCheckpointRejectsDuplicatePhaseDigests(t *testing.T) {
	for _, variant := range []string{"exact", "case-alias"} {
		t.Run(variant, func(t *testing.T) {
			f := makeDurableCheckpointFixture(t)
			other := f.states[0]
			if variant == "case-alias" {
				other = strings.ToUpper(other)
			}
			// A fresh independently persisted proof with two phases
			// describing the same observed digest is ambiguous.
			p := layoutCheckpointProof{Operation: "layout-proof", Schema: 1,
				ArtifactPin: strings.Repeat("b", 64), Native: f.native,
				States: []string{f.states[0], other, f.states[2]}}
			raw, err := json.Marshal(p)
			if err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(f.root, f.ctx.Proof), raw, 0600); err != nil {
				t.Fatal(err)
			}
			pin := fmt.Sprintf("%x", sha256.Sum256(raw))
			if err := os.WriteFile(f.anchor, []byte(pin), 0600); err != nil {
				t.Fatal(err)
			}
			c := f.restarted(t)
			before := layoutFixtureSnapshot(t, filepath.Dir(f.root))
			// No initial journal may be created from ambiguous proof.
			for i := 0; i < 2; i++ {
				if err := beginLayoutCheckpoint(c, layoutCheckpointIO{}); err == nil {
					t.Fatal("duplicate observed phase digest accepted")
				}
				assertLayoutUnchanged(t, filepath.Dir(f.root), before)
			}
			// Even a structurally valid legacy-shaped checkpoint from
			// the former implementation cannot authorize this proof.
			j := layoutCheckpointJournal{Operation: "layout-migration", Schema: 1, ProofSHA: pin, Index: 0, State: f.states[0]}
			if err := writeReinstallJSON(filepath.Join(f.root, c.Journal), j); err != nil {
				t.Fatal(err)
			}
			before = layoutFixtureSnapshot(t, filepath.Dir(f.root))
			for i := 0; i < 2; i++ {
				if _, err := recoverLayoutCheckpoint(c, layoutCheckpointIO{}); err == nil {
					t.Fatal("duplicate digest proof accepted on restart")
				}
				if err := advanceLayoutCheckpoint(c, 0, layoutCheckpointIO{}); err == nil {
					t.Fatal("ambiguous phase advance accepted")
				}
				assertLayoutUnchanged(t, filepath.Dir(f.root), before)
			}
		})
	}
}
