package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
)

const fixtureNativeFingerprint = "aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"

type layoutFixture struct {
	root  string
	paths reinstallLayoutPaths
	proof layoutPlanEvidence
}

func makeLayoutFixture(t *testing.T, active string) layoutFixture {
	t.Helper()
	root := t.TempDir()
	homeParent := filepath.Join(root, "etc")
	shareParent := filepath.Join(root, "share")
	for _, p := range []string{homeParent, shareParent} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	journal := filepath.Join(homeParent, "reinstall.pending")
	paths := reinstallLayoutPaths{
		Legacy:           reinstallPaths{Home: filepath.Join(homeParent, "vward-v1"), Journal: journal},
		Canonical:        reinstallPaths{Home: filepath.Join(homeParent, "vward"), Journal: journal},
		LegacyShare:      filepath.Join(shareParent, "vward-v1"),
		CanonicalShare:   filepath.Join(shareParent, "vward"),
		LegacyRuntime:    filepath.Join(root, "runtime-old"),
		CanonicalRuntime: filepath.Join(root, "runtime-new"),
		LegacyLog:        filepath.Join(root, "log-old"),
		CanonicalLog:     filepath.Join(root, "log-new"),
	}
	home, share, rt, log := paths.Legacy.Home, paths.LegacyShare, paths.LegacyRuntime, paths.LegacyLog
	if active == "canonical" {
		home, share, rt, log = paths.Canonical.Home, paths.CanonicalShare, paths.CanonicalRuntime, paths.CanonicalLog
	}
	for _, p := range []string{home, share, filepath.Join(home, "ads")} {
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
	}
	proof := layoutPlanEvidence{Schema: layoutEvidenceSchema, Layout: active, Native: fixtureNativeFingerprint, Files: map[string]layoutFileEvidence{}}
	cfg, err := json.Marshal(map[string]any{"runtime": rt, "log": log, "subscription": "synthetic-only", "user_field": "keep"})
	if err != nil {
		t.Fatal(err)
	}
	for _, f := range []struct {
		key, path string
		data      []byte
		mode      os.FileMode
	}{
		{"home/config.json", filepath.Join(home, "config.json"), cfg, 0600},
		{"home/ads/custom.rules", filepath.Join(home, "ads", "custom.rules"), []byte("synthetic\n"), 0600},
		{"home/ads/enabled", filepath.Join(home, "ads", "enabled"), []byte("1\n"), 0600},
		{"home/ads-owned.json", filepath.Join(home, "ads-owned.json"), []byte("{}"), 0600},
		{"home/auto-seen.json", filepath.Join(home, "auto-seen.json"), []byte("{}"), 0600},
		{"home/install-owned", filepath.Join(home, "install-owned"), []byte("synthetic\n"), 0600},
		{"share/hardware-probe.sh", filepath.Join(share, "hardware-probe.sh"), []byte("synthetic probe file; never executed\n"), 0755},
	} {
		if err := os.WriteFile(f.path, f.data, f.mode); err != nil {
			t.Fatal(err)
		}
		digest, err := fileDigest(f.path)
		if err != nil {
			t.Fatal(err)
		}
		proof.Files[f.key] = layoutFileEvidence{SHA: digest, Mode: f.mode, Size: int64(len(f.data))}
	}
	// Foreign/log sentinels must not be changed by this read-only stage.
	for _, name := range []string{"foreign", "log-old"} {
		if err := os.WriteFile(filepath.Join(root, name), []byte("preserve"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	return layoutFixture{root, paths, proof}
}

type layoutFixtureEntry struct {
	Mode  os.FileMode
	Inode uint64
	Bytes string
}

func layoutFixtureSnapshot(t *testing.T, root string) map[string]layoutFixtureEntry {
	t.Helper()
	out := map[string]layoutFixtureEntry{}
	err := filepath.WalkDir(root, func(path string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := os.Lstat(path)
		if err != nil {
			return err
		}
		stat := st.Sys().(*syscall.Stat_t)
		var data []byte
		switch {
		case st.Mode().IsRegular():
			data, err = os.ReadFile(path)
		case st.Mode()&os.ModeSymlink != 0:
			var target string
			target, err = os.Readlink(path)
			data = []byte(target)
		}
		if err != nil {
			return err
		}
		out[path] = layoutFixtureEntry{st.Mode(), stat.Ino, string(data)}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return out
}

func assertLayoutUnchanged(t *testing.T, root string, before map[string]layoutFixtureEntry) {
	t.Helper()
	if after := layoutFixtureSnapshot(t, root); !reflect.DeepEqual(before, after) {
		t.Fatal("read-only plan changed paths, inode, mode or bytes")
	}
}

func TestLayoutPlanLegacyAndCanonical(t *testing.T) {
	for _, active := range []string{"legacy", "canonical"} {
		t.Run(active, func(t *testing.T) {
			f := makeLayoutFixture(t, active)
			before := layoutFixtureSnapshot(t, f.root)
			n := 0
			p, err := inspectReinstallLayout(f.paths, f.proof, func() (string, error) {
				n++
				return fixtureNativeFingerprint, nil
			})
			if err != nil || n != 1 {
				t.Fatalf("plan failed: %v fingerprint calls=%d", err, n)
			}
			if active == "legacy" {
				if p.Mode != "migrate" || p.HomeFrom != f.paths.Legacy.Home || p.HomeTo != f.paths.Canonical.Home ||
					p.ShareFrom != f.paths.LegacyShare || p.ShareTo != f.paths.CanonicalShare ||
					!reflect.DeepEqual(p.ConfigFields, []string{"runtime", "log"}) {
					t.Fatalf("incorrect legacy plan")
				}
			} else if p.Mode != "noop" || len(p.ConfigFields) != 0 {
				t.Fatal("canonical-only layout must be no-op")
			}
			assertLayoutUnchanged(t, f.root, before)
			again, err := inspectReinstallLayout(f.paths, f.proof, func() (string, error) { return fixtureNativeFingerprint, nil })
			if err != nil || !reflect.DeepEqual(p, again) {
				t.Fatal("repeat inspection changed plan")
			}
			assertLayoutUnchanged(t, f.root, before)
		})
	}
}

func TestLayoutPlanHoldsWithoutWrites(t *testing.T) {
	for _, variant := range []string{"both", "partial-target", "foreign", "symlink", "hardlink", "bad-mode", "bad-digest", "custom-path", "pending", "wrong-native", "fingerprint-error", "wrong-layout", "unknown-layout", "missing-probe", "duplicate-runtime", "duplicate-case-runtime", "noncanonical-runtime", "duplicate-user-field", "legacy-pending", "new-schema-pending", "unknown-evidence-schema", "unknown-config-schema", "bad-size", "foreign-directory"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			fp := func() (string, error) { return fixtureNativeFingerprint, nil }
			var err error
			switch variant {
			case "both":
				err = os.Mkdir(f.paths.Canonical.Home, 0700)
				if err == nil {
					err = os.Mkdir(f.paths.CanonicalShare, 0700)
				}
			case "partial-target":
				err = os.Mkdir(f.paths.CanonicalShare, 0700)
			case "foreign":
				err = os.WriteFile(filepath.Join(f.paths.Legacy.Home, "unconfirmed"), []byte("foreign"), 0600)
			case "symlink":
				err = os.Symlink(filepath.Join(f.root, "foreign"), filepath.Join(f.paths.Legacy.Home, "unconfirmed"))
			case "hardlink":
				err = os.Link(filepath.Join(f.paths.Legacy.Home, "config.json"), filepath.Join(f.root, "alias"))
			case "bad-mode":
				err = os.Chmod(filepath.Join(f.paths.Legacy.Home, "config.json"), 0644)
			case "bad-digest":
				ev := f.proof.Files["home/config.json"]
				ev.SHA = strings.Repeat("b", 64)
				f.proof.Files["home/config.json"] = ev
			case "custom-path":
				p := filepath.Join(f.paths.Legacy.Home, "config.json")
				err = os.WriteFile(p, []byte(`{"runtime":"/synthetic/custom","subscription":"keep"}`), 0600)
				if err == nil {
					d, er := fileDigest(p)
					err = er
					st, statErr := os.Stat(p)
					if statErr != nil {
						t.Fatal(statErr)
					}
					f.proof.Files["home/config.json"] = layoutFileEvidence{SHA: d, Mode: 0600, Size: st.Size()}
				}
			case "pending":
				err = os.WriteFile(f.paths.Legacy.Journal, []byte("{"), 0600)
			case "wrong-native":
				fp = func() (string, error) { return strings.Repeat("b", 64), nil }
			case "fingerprint-error":
				fp = func() (string, error) { return "", os.ErrPermission }
			case "duplicate-runtime", "duplicate-case-runtime", "noncanonical-runtime", "duplicate-user-field", "unknown-config-schema":
				p := filepath.Join(f.paths.Legacy.Home, "config.json")
				raw, er := json.Marshal(f.paths.LegacyRuntime)
				if er != nil {
					t.Fatal(er)
				}
				var body string
				switch variant {
				case "duplicate-runtime":
					body = `{"runtime":` + string(raw) + `,"runtime":` + string(raw) + `}`
				case "duplicate-case-runtime":
					body = `{"Runtime":` + string(raw) + `,"runtime":` + string(raw) + `}`
				case "noncanonical-runtime":
					body = `{"Runtime":` + string(raw) + `}`
				case "duplicate-user-field":
					body = `{"user_field":"first","user_field":"second"}`
				case "unknown-config-schema":
					body = `{"layout_schema":99}`
				}
				err = os.WriteFile(p, []byte(body), 0600)
				if err == nil {
					d, er := fileDigest(p)
					err = er
					st, statErr := os.Stat(p)
					if statErr != nil {
						t.Fatal(statErr)
					}
					f.proof.Files["home/config.json"] = layoutFileEvidence{SHA: d, Mode: 0600, Size: st.Size()}
				}
			case "legacy-pending":
				body, er := json.Marshal(reinstallJournal{Archive: filepath.Join(filepath.Dir(f.paths.Legacy.Home), ".vward-reserve-fixture", "previous"), Native: fixtureNativeFingerprint})
				if er != nil {
					t.Fatal(er)
				}
				err = os.WriteFile(f.paths.Legacy.Journal, body, 0600)
			case "new-schema-pending":
				err = os.WriteFile(f.paths.Legacy.Journal, []byte(`{"operation":"layout-migration","layout_schema":99,"migration":{}}`), 0600)
			case "unknown-layout":
				f.proof.Layout = "future-unknown"
			case "unknown-evidence-schema":
				f.proof.Schema = 99
			case "bad-size":
				ev := f.proof.Files["home/config.json"]
				ev.Size++
				f.proof.Files["home/config.json"] = ev
			case "foreign-directory":
				err = os.Mkdir(filepath.Join(f.paths.Legacy.Home, "unconfirmed-directory"), 0700)
			case "wrong-layout":
				f.proof.Layout = "canonical"
			case "missing-probe":
				err = os.Remove(filepath.Join(f.paths.LegacyShare, "hardware-probe.sh"))
			}
			if err != nil {
				t.Fatal(err)
			}
			before := layoutFixtureSnapshot(t, f.root)
			if _, err := inspectReinstallLayout(f.paths, f.proof, fp); err == nil {
				t.Fatal("ambiguous layout was not held")
			}
			assertLayoutUnchanged(t, f.root, before)
		})
	}
}

func TestLegacyRecoverRefusesNewJournalShape(t *testing.T) {
	f := makeLayoutFixture(t, "legacy")
	// New operation envelope deliberately lacks legacy top-level Archive and
	// Native fields. Old json.Unmarshal ignores unknown fields, so structural
	// incompatibility must cause rejection before legacy recovery mutates.
	body := []byte(`{"operation":"layout-migration","layout_schema":1,"migration":{"reserve":"synthetic","native":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}}`)
	if err := os.WriteFile(f.paths.Legacy.Journal, body, 0600); err != nil {
		t.Fatal(err)
	}
	before := layoutFixtureSnapshot(t, f.root)
	if err := f.paths.Legacy.recover(fixtureNativeFingerprint); err == nil {
		t.Fatal("legacy recovery accepted the new journal shape")
	}
	if _, err := inspectReinstallLayout(f.paths, f.proof, func() (string, error) { return fixtureNativeFingerprint, nil }); err == nil {
		t.Fatal("read-only planner accepted a pending journal")
	}
	assertLayoutUnchanged(t, f.root, before)
}
