package main

// These are filesystem scenario fixtures, not a recovery implementation.
// The only product calls are current read-only planner and legacy journal helpers.
import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

type layoutTransactionFixtureJournal struct {
	Operation string `json:"operation"`
	Schema    int    `json:"layout_schema"`
	Migration struct {
		Reserve string `json:"reserve"`
		Native  string `json:"native"`
	} `json:"migration"`
}

func TestLayoutTransactionFixture(t *testing.T) {
	// Each row constructs a fresh synthetic tree. No active device paths,
	// native commands, services or real process state are used.
	for _, boundary := range []string{"journal", "home-reserved", "both-reserved", "both-staged", "committed"} {
		t.Run(boundary, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			fp := func() (string, error) { return fixtureNativeFingerprint, nil }
			before := layoutFixtureSnapshot(t, f.root)
			p, err := inspectReinstallLayout(f.paths, f.proof, fp)
			if err != nil || p.Mode != "migrate" {
				t.Fatal("initial synthetic plan not confirmed")
			}
			reserve := filepath.Join(f.root, "reserve")
			must := func(err error) {
				t.Helper()
				if err != nil {
					t.Fatal(err)
				}
			}
			must(os.Mkdir(reserve, 0700))
			j := layoutTransactionFixtureJournal{Operation: "layout-migration", Schema: 1}
			j.Migration.Reserve = reserve
			j.Migration.Native = fixtureNativeFingerprint
			must(writeReinstallJSON(f.paths.Legacy.Journal, j))
			var readback layoutTransactionFixtureJournal
			must(readReinstallJSON(f.paths.Legacy.Journal, &readback))
			if !reflect.DeepEqual(j, readback) {
				t.Fatal("journal readback differs")
			}
			pending := layoutFixtureSnapshot(t, f.root)
			if err := writeReinstallJSON(f.paths.Legacy.Journal, j); err == nil {
				t.Fatal("second journal writer overwrote existing journal")
			}
			assertLayoutUnchanged(t, f.root, pending)

			// Construct known boundary states using only the fixture tree.
			h, sh := filepath.Join(reserve, "home"), filepath.Join(reserve, "share")
			homeMoved := boundary != "journal"
			shareMoved := boundary == "both-reserved" || boundary == "both-staged" || boundary == "committed"
			staged := boundary == "both-staged" || boundary == "committed"
			if homeMoved {
				must(os.Rename(p.HomeFrom, h))
				must(syncRetirementDir(filepath.Dir(p.HomeFrom)))
				must(syncRetirementDir(reserve))
			}
			if shareMoved {
				must(os.Rename(p.ShareFrom, sh))
				must(syncRetirementDir(filepath.Dir(p.ShareFrom)))
				must(syncRetirementDir(reserve))
			}
			if staged {
				// Copy the small known synthetic data into the staged paths.
				// The originals remain in reserve, byte- and inode-identical.
				for key, ev := range f.proof.Files {
					area, rel, ok := splitLayoutFixtureKey(key)
					if !ok {
						t.Fatal("bad fixture path")
					}
					src, dst := filepath.Join(h, rel), filepath.Join(p.HomeTo, rel)
					if area == "share" {
						src, dst = filepath.Join(sh, rel), filepath.Join(p.ShareTo, rel)
					}
					data, err := os.ReadFile(src)
					must(err)
					must(os.MkdirAll(filepath.Dir(dst), 0700))
					if key == "home/config.json" {
						var config map[string]json.RawMessage
						must(json.Unmarshal(data, &config))
						for _, field := range p.ConfigFields {
							value := f.paths.CanonicalRuntime
							if field == "log" {
								value = f.paths.CanonicalLog
							}
							config[field], err = json.Marshal(value)
							must(err)
						}
						data, err = json.Marshal(config)
						must(err)
					}
					must(os.WriteFile(dst, data, ev.Mode))
				}
				must(os.Rename(f.paths.LegacyLog, f.paths.CanonicalLog))
			}
			// At every pending boundary neither current inspection nor the old
			// recovery reader may change a single path, inode, mode or byte.
			pending = layoutFixtureSnapshot(t, f.root)
			if _, err := inspectReinstallLayout(f.paths, f.proof, fp); err == nil {
				t.Fatal("planner accepted pending transaction")
			}
			if err := f.paths.Legacy.recover(fixtureNativeFingerprint); err == nil {
				t.Fatal("legacy reader accepted new journal")
			}
			assertLayoutUnchanged(t, f.root, pending)
			if boundary == "committed" {
				// Only the fixture constructs the successful end state. This
				// does not assert a product finish/recovery implementation.
				must(os.Remove(f.paths.Legacy.Journal))
				proof := layoutPlanEvidence{Schema: 1, Layout: "canonical", Native: fixtureNativeFingerprint, Files: map[string]layoutFileEvidence{}}
				for key, ev := range f.proof.Files {
					area, rel, _ := splitLayoutFixtureKey(key)
					dst := filepath.Join(p.HomeTo, rel)
					src := filepath.Join(h, rel)
					if area == "share" {
						dst, src = filepath.Join(p.ShareTo, rel), filepath.Join(sh, rel)
					}
					original, err := fileDigest(src)
					must(err)
					if original != ev.SHA {
						t.Fatal("reserve data changed")
					}
					digest, err := fileDigest(dst)
					must(err)
					st, err := os.Lstat(dst)
					must(err)
					if st.Mode().Perm() != ev.Mode || key != "home/config.json" && digest != ev.SHA {
						t.Fatal("staged persistent file changed")
					}
					proof.Files[key] = layoutFileEvidence{SHA: digest, Mode: ev.Mode, Size: st.Size()}
				}
				// Check the opaque user fields explicitly; only the two path
				// values may differ.
				var oldConfig, newConfig map[string]json.RawMessage
				oldRaw, err := os.ReadFile(filepath.Join(h, "config.json"))
				must(err)
				newRaw, err := os.ReadFile(filepath.Join(p.HomeTo, "config.json"))
				must(err)
				must(json.Unmarshal(oldRaw, &oldConfig))
				must(json.Unmarshal(newRaw, &newConfig))
				for _, field := range p.ConfigFields {
					delete(oldConfig, field)
					delete(newConfig, field)
				}
				if !reflect.DeepEqual(oldConfig, newConfig) {
					t.Fatal("opaque user configuration changed")
				}
				snapshot := layoutFixtureSnapshot(t, f.root)
				for _, roots := range [][2]string{{p.HomeFrom, h}, {p.ShareFrom, sh}} {
					for originalPath, originalEntry := range before {
						rel, err := filepath.Rel(roots[0], originalPath)
						if err != nil || !filepath.IsLocal(rel) {
							continue
						}
						if got, ok := snapshot[filepath.Join(roots[1], rel)]; !ok || got != originalEntry {
							t.Fatal("reserve path/inode/mode/data differs from original")
						}
					}
				}
				for i := 0; i < 2; i++ {
					got, err := inspectReinstallLayout(f.paths, proof, fp)
					if err != nil || got.Mode != "noop" {
						t.Fatal("canonical-only repeat was not noop")
					}
					assertLayoutUnchanged(t, f.root, snapshot)
				}
				if snapshot[f.paths.CanonicalLog] != before[f.paths.LegacyLog] ||
					snapshot[filepath.Join(f.root, "foreign")] != before[filepath.Join(f.root, "foreign")] {
					t.Fatal("log or foreign sentinel changed")
				}
				return
			}
			// Undo only fixture-owned objects just created above. This is
			// explicit fixture reconstruction, not journal-driven recovery.
			if staged {
				must(os.RemoveAll(p.HomeTo))
				must(os.RemoveAll(p.ShareTo))
				must(os.Rename(f.paths.CanonicalLog, f.paths.LegacyLog))
			}
			if shareMoved {
				must(os.Rename(sh, p.ShareFrom))
			}
			if homeMoved {
				must(os.Rename(h, p.HomeFrom))
			}
			must(os.Remove(reserve))
			must(os.Remove(f.paths.Legacy.Journal))
			assertLayoutUnchanged(t, f.root, before)
			got, err := inspectReinstallLayout(f.paths, f.proof, fp)
			if err != nil || !reflect.DeepEqual(got, p) {
				t.Fatal("restored fixture did not reproduce initial plan")
			}
			assertLayoutUnchanged(t, f.root, before)
		})
	}
}

func splitLayoutFixtureKey(key string) (string, string, bool) {
	area, rel, ok := strings.Cut(key, "/")
	return area, rel, ok && (area == "home" || area == "share") && rel != "" && filepath.IsLocal(rel) && filepath.Clean(rel) == rel
}

func TestLayoutTransactionFixtureUncertain(t *testing.T) {
	for _, variant := range []string{"torn", "foreign-target", "native-drift", "native-error"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			fp := func() (string, error) { return fixtureNativeFingerprint, nil }
			switch variant {
			case "torn":
				if err := os.WriteFile(f.paths.Legacy.Journal, []byte(`{"operation":`), 0600); err != nil {
					t.Fatal(err)
				}
			case "foreign-target":
				if err := os.Mkdir(f.paths.Canonical.Home, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(f.paths.Canonical.Home, "foreign"), []byte("keep"), 0600); err != nil {
					t.Fatal(err)
				}
			case "native-drift":
				fp = func() (string, error) { return strings.Repeat("b", 64), nil }
			case "native-error":
				fp = func() (string, error) { return "", os.ErrPermission }
			}
			before := layoutFixtureSnapshot(t, f.root)
			if _, err := inspectReinstallLayout(f.paths, f.proof, fp); err == nil {
				t.Fatal("uncertain layout accepted")
			}
			if err := f.paths.Legacy.recover(fixtureNativeFingerprint); err == nil {
				t.Fatal("legacy recovery accepted uncertainty")
			}
			assertLayoutUnchanged(t, f.root, before)
		})
	}
}
