package main

// Integrated filesystem-only transaction contract. All writes are test-owned
// temporary fixtures. This is NOT a production journal-driven recovery API.
import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"sort"
	"testing"
)

type layoutTxnFixtureOp struct {
	name string
	do   func() error
	undo func() error
}

type layoutTxnFixtureCheckpoint struct {
	Operation string `json:"operation"`
	Schema    int    `json:"layout_schema"`
	State     struct {
		Pin, Native, Snapshot string
		Completed             int
	} `json:"layout"`
}

type layoutTxnFixtureRun struct {
	f        layoutAuthorityFixture
	begin    layoutAuthoritySnapshot
	before   map[string]layoutFixtureEntry
	journal  string
	temp     string
	reserve  string
	ops      []layoutTxnFixtureOp
	proof    layoutPlanEvidence
	expected map[int]string // independent in-memory fixture oracle, not recovered from journal
}

// Fixture paths only, no real paths or default configuration.
func newLayoutTxnFixtureRun(t *testing.T) *layoutTxnFixtureRun {
	t.Helper()
	f := makeLayoutAuthorityFixture(t, "legacy")
	a, err := f.observe()
	if err != nil {
		t.Fatal(err)
	}
	r := &layoutTxnFixtureRun{f: f, begin: a, before: layoutFixtureSnapshot(t, f.f.root),
		journal: f.input.Paths.Legacy.Journal,
		temp:    f.input.Paths.Legacy.Journal + ".fixture-next",
		reserve: filepath.Join(f.f.root, "fixture-reserve"), expected: make(map[int]string),
		proof: layoutPlanEvidence{Schema: 1, Layout: "canonical", Native: f.native, Files: map[string]layoutFileEvidence{}}}
	p := f.input.Paths
	h, sh := filepath.Join(r.reserve, "home"), filepath.Join(r.reserve, "share")
	add := func(name string, do, undo func() error) {
		r.ops = append(r.ops, layoutTxnFixtureOp{name, do, undo})
	}
	mkdir := func(name, path string) {
		add(name, func() error {
			if err := os.Mkdir(path, 0700); err != nil {
				return err
			}
			return syncRetirementDir(filepath.Dir(path))
		}, func() error {
			if err := os.Remove(path); err != nil {
				return err
			}
			return syncRetirementDir(filepath.Dir(path))
		})
	}
	rename := func(name, from, to string) {
		add(name, func() error {
			if err := os.Rename(from, to); err != nil {
				return err
			}
			if err := syncRetirementDir(filepath.Dir(from)); err != nil {
				return err
			}
			return syncRetirementDir(filepath.Dir(to))
		}, func() error {
			if err := os.Rename(to, from); err != nil {
				return err
			}
			if err := syncRetirementDir(filepath.Dir(to)); err != nil {
				return err
			}
			return syncRetirementDir(filepath.Dir(from))
		})
	}
	syncDir := func(name, path string) {
		add(name, func() error { return syncRetirementDir(path) }, nil)
	}
	mkdir("reserve-create", r.reserve)
	syncDir("reserve-parent-sync", f.f.root)
	rename("home-reserve-rename", p.Legacy.Home, h)
	syncDir("home-old-parent-sync", filepath.Dir(p.Legacy.Home))
	syncDir("home-reserve-sync", r.reserve)
	rename("share-reserve-rename", p.LegacyShare, sh)
	syncDir("share-old-parent-sync", filepath.Dir(p.LegacyShare))
	syncDir("share-reserve-sync", r.reserve)
	mkdir("canonical-home-create", p.Canonical.Home)
	mkdir("canonical-share-create", p.CanonicalShare)
	mkdir("canonical-ads-create", filepath.Join(p.Canonical.Home, "ads"))
	names := make([]string, 0, len(f.input.Inventory.Files))
	for key := range f.input.Inventory.Files {
		names = append(names, key)
	}
	sort.Strings(names)
	for _, key := range names {
		ev := f.input.Inventory.Files[key]
		area, rel, ok := splitLayoutFixtureKey(key)
		if !ok {
			t.Fatal("invalid fixture path")
		}
		old, from, to := filepath.Join(p.Legacy.Home, rel), filepath.Join(h, rel), filepath.Join(p.Canonical.Home, rel)
		if area == "share" {
			old, from, to = filepath.Join(p.LegacyShare, rel), filepath.Join(sh, rel), filepath.Join(p.CanonicalShare, rel)
		}
		data, err := os.ReadFile(old)
		if err != nil {
			t.Fatal(err)
		}
		newData := data
		if key == "home/config.json" {
			var config map[string]json.RawMessage
			if err := json.Unmarshal(data, &config); err != nil {
				t.Fatal(err)
			}
			for _, field := range a.Plan.ConfigFields {
				value := p.CanonicalRuntime
				if field == "log" {
					value = p.CanonicalLog
				}
				config[field], err = json.Marshal(value)
				if err != nil {
					t.Fatal(err)
				}
			}
			newData, err = json.Marshal(config)
			if err != nil {
				t.Fatal(err)
			}
		}
		r.proof.Files[key] = layoutFileEvidence{SHA: fmt.Sprintf("%x", sha256.Sum256(newData)), Mode: ev.Mode, Size: int64(len(newData))}
		add("copy-"+key, func() error {
			actual, err := os.ReadFile(from)
			if err != nil || !reflect.DeepEqual(actual, data) {
				return errors.New("fixture reserve changed")
			}
			fd, err := os.OpenFile(to, os.O_CREATE|os.O_EXCL|os.O_WRONLY, ev.Mode)
			if err != nil {
				return err
			}
			n, err := fd.Write(newData)
			if err == nil && n == len(newData) {
				err = fd.Sync()
			}
			ce := fd.Close()
			if err != nil || n != len(newData) {
				return errors.New("fixture copy incomplete")
			}
			if ce != nil {
				return ce
			}
			return syncRetirementDir(filepath.Dir(to))
		}, func() error {
			if err := os.Remove(to); err != nil {
				return err
			}
			return syncRetirementDir(filepath.Dir(to))
		})
		add("sync-"+key, func() error {
			fd, err := os.Open(to)
			if err != nil {
				return err
			}
			err = fd.Sync()
			ce := fd.Close()
			if err != nil {
				return err
			}
			return ce
		}, nil)
	}
	syncDir("canonical-ads-sync", filepath.Join(p.Canonical.Home, "ads"))
	syncDir("canonical-home-sync", p.Canonical.Home)
	syncDir("canonical-home-parent-sync", filepath.Dir(p.Canonical.Home))
	syncDir("canonical-share-sync", p.CanonicalShare)
	syncDir("canonical-share-parent-sync", filepath.Dir(p.CanonicalShare))
	rename("log-rename", p.LegacyLog, p.CanonicalLog)
	syncDir("log-parent-sync", f.f.root)
	return r
}

func (r *layoutTxnFixtureRun) snap(t *testing.T) string {
	t.Helper()
	m := layoutFixtureSnapshot(t, r.f.f.root)
	// Journal and its temporary replacement are managed by the one
	// transaction. Directory inode/mode remains captured.
	delete(m, r.journal)
	delete(m, r.temp)
	b, err := json.Marshal(m)
	if err != nil {
		t.Fatal(err)
	}
	return fmt.Sprintf("%x", sha256.Sum256(b))
}

func (r *layoutTxnFixtureRun) record(t *testing.T, completed int) layoutTxnFixtureCheckpoint {
	t.Helper()
	j := layoutTxnFixtureCheckpoint{Operation: "layout-migration-fixture", Schema: 1}
	j.State.Pin = fmt.Sprintf("%x", r.begin.pin)
	j.State.Native = r.f.native
	j.State.Snapshot = r.snap(t)
	j.State.Completed = completed
	return j
}

func (r *layoutTxnFixtureRun) fresh(t *testing.T, fail string) error {
	t.Helper()
	b, err := r.f.observe()
	if err != nil || !sameLayoutAuthority(r.begin, b) {
		return errors.New("fixture pre-write drift")
	}
	j := r.record(t, 0)
	if fail == "journal-write" {
		return errors.New("injected fixture initial journal write failure")
	}
	if err := writeReinstallJSON(r.journal, j); err != nil {
		return err
	}
	r.expected[0] = j.State.Snapshot
	return nil
}

func (r *layoutTxnFixtureRun) checked(t *testing.T) (layoutTxnFixtureCheckpoint, error) {
	t.Helper()
	var got layoutTxnFixtureCheckpoint
	bad := errors.New("fixture checkpoint unconfirmed")
	if r.f.guard != (layoutAuthorityGuard{LockConfirmed: true, LifecycleClear: true, ComponentsConfirmed: true}) ||
		r.f.native != r.f.input.Inventory.Native {
		return got, bad
	}
	if _, err := os.Lstat(r.temp); !os.IsNotExist(err) {
		return got, bad
	}
	var raw json.RawMessage
	if err := readReinstallJSON(r.journal, &raw); err != nil {
		return got, err
	}
	obj, err := strictLayoutReceiptObject(raw, []string{"operation", "layout_schema", "layout"}, 3)
	if err != nil {
		return got, err
	}
	if _, err := strictLayoutReceiptObject(obj["layout"], []string{"Pin", "Native", "Snapshot", "Completed"}, 4); err != nil {
		return got, err
	}
	if err := json.Unmarshal(raw, &got); err != nil {
		return got, err
	}
	encoded, err := json.Marshal(r.f.input)
	if err != nil || sha256.Sum256(encoded) != r.begin.pin {
		return got, bad
	}
	if want, ok := r.expected[got.State.Completed]; !ok || want != got.State.Snapshot {
		return got, bad
	}
	if got.Operation != "layout-migration-fixture" || got.Schema != 1 ||
		got.State.Pin != fmt.Sprintf("%x", r.begin.pin) || got.State.Native != r.f.native ||
		got.State.Snapshot != r.snap(t) || got.State.Completed < 0 || got.State.Completed > len(r.ops) {
		return got, bad
	}
	return got, nil
}

func (r *layoutTxnFixtureRun) checkpoint(t *testing.T, completed int, fail string) error {
	t.Helper()
	j := r.record(t, completed)
	if fail == "checkpoint-write" {
		return errors.New("injected fixture write failure")
	}
	if err := writeReinstallJSON(r.temp, j); err != nil {
		return err
	}
	if fail == "checkpoint-rename" {
		return errors.New("injected fixture checkpoint rename failure")
	}
	if err := os.Rename(r.temp, r.journal); err != nil {
		return err
	}
	if fail == "checkpoint-sync" {
		return errors.New("injected fixture directory sync failure")
	}
	if err := syncRetirementDir(filepath.Dir(r.journal)); err != nil {
		return err
	}
	r.expected[completed] = j.State.Snapshot
	return nil
}

func (r *layoutTxnFixtureRun) resume(t *testing.T, failAt int, fail string) error {
	t.Helper()
	j, err := r.checked(t)
	if err != nil {
		return err
	}
	for i := j.State.Completed; i < len(r.ops); i++ {
		if i == failAt && fail == "operation" {
			return errors.New("injected fixture operation failure: " + r.ops[i].name)
		}
		if err := r.ops[i].do(); err != nil {
			return err
		}
		phaseFail := ""
		if i == failAt {
			phaseFail = fail
		}
		if err := r.checkpoint(t, i+1, phaseFail); err != nil {
			return err
		}
	}
	return nil
}

func (r *layoutTxnFixtureRun) rollback(t *testing.T, failAt int) error {
	t.Helper()
	j, err := r.checked(t)
	if err != nil {
		return err
	}
	for i := j.State.Completed - 1; i >= 0; i-- {
		if i == failAt {
			return errors.New("injected fixture rollback operation failure: " + r.ops[i].name)
		}
		if undo := r.ops[i].undo; undo != nil {
			if err := undo(); err != nil {
				return err
			}
		}
		if err := r.checkpoint(t, i, ""); err != nil {
			return err
		}
	}
	if err := os.Remove(r.journal); err != nil {
		return err
	}
	return syncRetirementDir(filepath.Dir(r.journal))
}

func (r *layoutTxnFixtureRun) finish(t *testing.T, fail string) error {
	t.Helper()
	j, err := r.checked(t)
	if err != nil || j.State.Completed != len(r.ops) {
		return errors.New("fixture not complete")
	}
	// Prior to removing the only journal, check all staged data against the
	// expected canonical proof and originals against the retained inventory.
	p := r.f.input.Paths
	observed := layoutPlanEvidence{Schema: 1, Layout: "canonical", Native: r.f.native, Files: map[string]layoutFileEvidence{}}
	for key, ev := range r.proof.Files {
		area, rel, _ := splitLayoutFixtureKey(key)
		to, old := filepath.Join(p.Canonical.Home, rel), filepath.Join(r.reserve, "home", rel)
		if area == "share" {
			to, old = filepath.Join(p.CanonicalShare, rel), filepath.Join(r.reserve, "share", rel)
		}
		d, err := fileDigest(to)
		st, se := os.Lstat(to)
		orig, oe := fileDigest(old)
		if err != nil || se != nil || oe != nil || d != ev.SHA || st.Mode().Perm() != ev.Mode ||
			st.Size() != ev.Size || orig != r.f.input.Inventory.Files[key].SHA {
			return errors.New("fixture verification failed")
		}
		observed.Files[key] = layoutFileEvidence{SHA: d, Mode: st.Mode().Perm(), Size: st.Size()}
	}
	if fail == "finish-remove" {
		return errors.New("injected fixture journal removal failure")
	}
	if err := os.Remove(r.journal); err != nil {
		return err
	}
	if fail == "finish-sync" {
		return errors.New("injected fixture finish sync failure")
	}
	if err := syncRetirementDir(filepath.Dir(r.journal)); err != nil {
		return err
	}
	r.f.input.Inventory, r.f.input.Receipt = r.proof, observed
	return nil
}

func TestLayoutIntegratedTransactionFaultBoundaries(t *testing.T) {
	// Test every ordered operation before it executes. Both directions start
	// from an exactly matching durable checkpoint, never guessed state.
	template := newLayoutTxnFixtureRun(t)
	for i, op := range template.ops {
		t.Run(op.name, func(t *testing.T) {
			for _, action := range []string{"resume", "rollback"} {
				t.Run(action, func(t *testing.T) {
					r := newLayoutTxnFixtureRun(t)
					if err := r.fresh(t, ""); err != nil {
						t.Fatal(err)
					}
					if err := r.resume(t, i, "operation"); err == nil {
						t.Fatal("injected operation unexpectedly completed")
					}
					j, err := r.checked(t)
					if err != nil || j.State.Completed != i {
						t.Fatal("checkpoint not exact after injected failure")
					}
					before := layoutFixtureSnapshot(t, r.f.f.root)
					if err := r.f.input.Paths.Legacy.recover(r.f.native); err == nil {
						t.Fatal("legacy recovery accepted transaction marker")
					}
					assertLayoutUnchanged(t, r.f.f.root, before)
					if action == "rollback" {
						if i > 0 {
							if err := r.rollback(t, i-1); err == nil {
								t.Fatal("injected inverse operation unexpectedly completed")
							}
							assertLayoutUnchanged(t, r.f.f.root, before)
						}
						if err := r.rollback(t, -1); err != nil {
							t.Fatal(err)
						}
						assertLayoutUnchanged(t, r.f.f.root, r.before)
						a, err := r.f.observe()
						if err != nil || a.Plan.Mode != "migrate" {
							t.Fatal("restored fixture not inspectable")
						}
					} else {
						if err := r.resume(t, -1, ""); err != nil {
							t.Fatal(err)
						}
						if err := r.finish(t, ""); err != nil {
							t.Fatal(err)
						}
						done := layoutFixtureSnapshot(t, r.f.f.root)
						for n := 0; n < 2; n++ {
							a, err := r.f.observe()
							if err != nil || a.Plan.Mode != "noop" {
								t.Fatal("canonical-only repeat not noop")
							}
							assertLayoutUnchanged(t, r.f.f.root, done)
						}
						p := r.f.input.Paths
						if done[p.CanonicalLog] != r.before[p.LegacyLog] ||
							done[filepath.Join(r.f.f.root, "foreign")] != r.before[filepath.Join(r.f.f.root, "foreign")] {
							t.Fatal("log/foreign sentinel changed")
						}
						for _, roots := range [][2]string{{p.Legacy.Home, filepath.Join(r.reserve, "home")}, {p.LegacyShare, filepath.Join(r.reserve, "share")}} {
							for originalPath, originalEntry := range r.before {
								rel, err := filepath.Rel(roots[0], originalPath)
								if err == nil && filepath.IsLocal(rel) {
									if got, ok := done[filepath.Join(roots[1], rel)]; !ok || got != originalEntry {
										t.Fatal("retained reserve changed")
									}
								}
							}
						}
					}
				})
			}
		})
	}
}

func TestLayoutIntegratedCheckpointFaults(t *testing.T) {
	template := newLayoutTxnFixtureRun(t)
	for i, op := range template.ops {
		t.Run(op.name, func(t *testing.T) {
			for _, fail := range []string{"checkpoint-write", "checkpoint-rename", "checkpoint-sync"} {
				t.Run(fail, func(t *testing.T) {
					r := newLayoutTxnFixtureRun(t)
					if err := r.fresh(t, ""); err != nil {
						t.Fatal(err)
					}
					if err := r.resume(t, i, "operation"); err == nil {
						t.Fatal("missing boundary fault")
					}
					old := r.snap(t)
					if err := r.resume(t, i, fail); err == nil {
						t.Fatal("missing checkpoint fault")
					}
					before := layoutFixtureSnapshot(t, r.f.f.root)
					j, err := r.checked(t)
					if fail == "checkpoint-write" && r.snap(t) == old {
						// A repeated sync-only step can leave the prior exact
						// checkpoint valid. No speculative state is adopted.
						if err != nil || j.State.Completed != i {
							t.Fatal("exact previous checkpoint lost")
						}
						if err := r.rollback(t, -1); err != nil {
							t.Fatal(err)
						}
						assertLayoutUnchanged(t, r.f.f.root, r.before)
						return
					}
					if err == nil {
						t.Fatal("uncertain checkpoint accepted")
					}
					if err := r.resume(t, -1, ""); err == nil {
						t.Fatal("uncertain resume accepted")
					}
					if err := r.rollback(t, -1); err == nil {
						t.Fatal("uncertain rollback accepted")
					}
					assertLayoutUnchanged(t, r.f.f.root, before)
				})
			}
		})
	}
}

func TestLayoutIntegratedTransactionUncertain(t *testing.T) {
	for _, variant := range []string{"prewrite-drift", "journal-write", "torn-journal", "foreign-target", "native-drift", "guard-drift", "manifest-drift", "partial-copy", "forged-checkpoint", "finish-remove", "finish-sync"} {
		t.Run(variant, func(t *testing.T) {
			r := newLayoutTxnFixtureRun(t)
			if variant == "prewrite-drift" {
				if err := os.WriteFile(filepath.Join(r.f.input.Paths.Legacy.Home, "config.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if variant == "prewrite-drift" || variant == "journal-write" {
				before := layoutFixtureSnapshot(t, r.f.f.root)
				if err := r.fresh(t, variant); err == nil {
					t.Fatal("first write not held")
				}
				assertLayoutUnchanged(t, r.f.f.root, before)
				return
			}
			if err := r.fresh(t, ""); err != nil {
				t.Fatal(err)
			}
			if variant == "finish-remove" || variant == "finish-sync" {
				if err := r.resume(t, -1, ""); err != nil {
					t.Fatal(err)
				}
				if err := r.finish(t, variant); err == nil {
					t.Fatal("finish fault not injected")
				}
				if variant == "finish-remove" {
					if err := r.finish(t, ""); err != nil {
						t.Fatal(err)
					}
					if a, err := r.f.observe(); err != nil || a.Plan.Mode != "noop" {
						t.Fatal("verified finish retry failed")
					}
					return
				}
			} else {
				// Stop just before a known copy operation, then construct
				// only the named uncertain condition in the fixture.
				copyAt := 0
				for i, op := range r.ops {
					if op.name == "copy-home/ads-owned.json" {
						copyAt = i
						break
					}
				}
				if copyAt == 0 {
					t.Fatal("fixture copy boundary missing")
				}
				if err := r.resume(t, copyAt, "operation"); err == nil {
					t.Fatal("fixture copy fault not injected")
				}
				switch variant {
				case "torn-journal":
					if err := os.WriteFile(r.journal, []byte(`{"operation":`), 0600); err != nil {
						t.Fatal(err)
					}
				case "foreign-target", "forged-checkpoint":
					if err := os.WriteFile(filepath.Join(r.f.input.Paths.Canonical.Home, "foreign"), []byte("keep"), 0600); err != nil {
						t.Fatal(err)
					}
					if variant == "forged-checkpoint" {
						j := r.record(t, copyAt)
						if err := writeReinstallJSON(r.temp, j); err != nil {
							t.Fatal(err)
						}
						if err := os.Rename(r.temp, r.journal); err != nil {
							t.Fatal(err)
						}
					}
				case "native-drift":
					r.f.native = "changed"
				case "guard-drift":
					r.f.guard.LifecycleClear = false
				case "manifest-drift":
					r.f.input.Manifest.Source = "changed"
				case "partial-copy":
					if err := os.WriteFile(filepath.Join(r.f.input.Paths.Canonical.Home, "ads-owned.json"), []byte("{"), 0600); err != nil {
						t.Fatal(err)
					}
				}
			}
			before := layoutFixtureSnapshot(t, r.f.f.root)
			if err := r.resume(t, -1, ""); err == nil {
				t.Fatal("uncertain state resumed")
			}
			if err := r.rollback(t, -1); err == nil {
				t.Fatal("uncertain state rolled back")
			}
			if err := r.finish(t, ""); err == nil {
				t.Fatal("uncertain state finished")
			}
			assertLayoutUnchanged(t, r.f.f.root, before)
		})
	}
}
