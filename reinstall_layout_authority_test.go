package main

import (
	"crypto/sha256"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"
)

type layoutAuthorityFixture struct {
	f      layoutFixture
	input  layoutAuthorityInputs
	guard  layoutAuthorityGuard
	native string
}

func makeLayoutAuthorityFixture(t *testing.T, active string) layoutAuthorityFixture {
	t.Helper()
	f := makeLayoutFixture(t, active)
	dir := filepath.Join(f.root, "immutable-release-fixture")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	manifest := layoutAuthorityManifest{
		Version: "1.0.27", PackageID: "mipsle-softfloat", Source: strings.Repeat("a", 40), Mode: "all",
		Files: map[string]layoutFileEvidence{},
	}
	for name, data := range map[string]string{
		"vward": "synthetic release binary", "xray": "synthetic release dependency",
		"init": "synthetic init", "hardware-probe.sh": "synthetic probe file; never executed\n",
	} {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(data), 0755); err != nil {
			t.Fatal(err)
		}
		manifest.Files["artifact/"+name] = layoutFileEvidence{SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(data))), Mode: 0755, Size: int64(len(data))}
	}
	home := f.paths.Legacy.Home
	if active == "canonical" {
		home = f.paths.Canonical.Home
	}
	marker := manifest.Files["artifact/xray"].SHA + "\n"
	if err := os.WriteFile(filepath.Join(home, "install-owned"), []byte(marker), 0600); err != nil {
		t.Fatal(err)
	}
	f.proof.Files["home/install-owned"] = layoutFileEvidence{SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(marker))), Mode: 0600, Size: int64(len(marker))}
	// Two separate copies model independently supplied trusted inventory and
	// untrusted receipt. Actual authoritative source is not implemented here.
	copyProof := func(p layoutPlanEvidence) layoutPlanEvidence {
		q := p
		q.Files = make(map[string]layoutFileEvidence, len(p.Files))
		for k, v := range p.Files {
			q.Files[k] = v
		}
		return q
	}
	return layoutAuthorityFixture{
		f: f,
		input: layoutAuthorityInputs{Paths: f.paths, ArtifactRoot: dir, Manifest: manifest,
			Inventory: copyProof(f.proof), Receipt: copyProof(f.proof)},
		guard:  layoutAuthorityGuard{LockConfirmed: true, LifecycleClear: true, ComponentsConfirmed: true},
		native: fixtureNativeFingerprint,
	}
}

func (f *layoutAuthorityFixture) observe() (layoutAuthoritySnapshot, error) {
	return prepareLayoutAuthority(f.input, func() (layoutAuthorityGuard, error) { return f.guard, nil },
		func() (string, error) { return f.native, nil })
}

func TestLayoutAuthorityFixtureAcceptsIndependentEvidence(t *testing.T) {
	for _, active := range []string{"legacy", "canonical"} {
		t.Run(active, func(t *testing.T) {
			f := makeLayoutAuthorityFixture(t, active)
			before := layoutFixtureSnapshot(t, f.f.root)
			a, err := f.observe()
			if err != nil {
				t.Fatalf("independent confirmed fixture denied: %v", err)
			}
			want := "migrate"
			if active == "canonical" {
				want = "noop"
			}
			if a.Plan.Mode != want {
				t.Fatal("wrong observed plan")
			}
			b, err := f.observe()
			if err != nil || !sameLayoutAuthority(a, b) {
				t.Fatal("unchanged read-only snapshot differs")
			}
			assertLayoutUnchanged(t, f.f.root, before)
		})
	}
}

func TestLayoutAuthorityFixtureRefusesAmbiguity(t *testing.T) {
	for _, variant := range []string{"manifest-missing", "source", "arch", "version", "mode", "artifact-digest", "artifact-foreign", "artifact-root-alias", "marker-digest", "receipt-forged", "receipt-missing", "native-drift", "lock-missing", "pending-guard", "component-unknown", "journal", "both-layouts", "foreign-file"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutAuthorityFixture(t, "legacy")
			switch variant {
			case "manifest-missing":
				delete(f.input.Manifest.Files, "artifact/vward")
			case "source":
				f.input.Manifest.Source = "unknown"
			case "arch":
				f.input.Manifest.PackageID = "unknown"
			case "version":
				f.input.Manifest.Version = "unknown"
			case "mode":
				f.input.Manifest.Mode = "unknown"
			case "artifact-digest":
				p := filepath.Join(f.input.ArtifactRoot, "vward")
				if err := os.WriteFile(p, []byte("changed"), 0755); err != nil {
					t.Fatal(err)
				}
			case "artifact-foreign":
				if err := os.WriteFile(filepath.Join(f.input.ArtifactRoot, "foreign"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			case "artifact-root-alias":
				f.input.ArtifactRoot = f.input.Paths.Legacy.Home
			case "marker-digest":
				// Even matching independently supplied data cannot replace
				// the artifact-derived install-owned marker check.
				body := strings.Repeat("b", 64) + "\n"
				p := filepath.Join(f.input.Paths.Legacy.Home, "install-owned")
				if err := os.WriteFile(p, []byte(body), 0600); err != nil {
					t.Fatal(err)
				}
				e := layoutFileEvidence{SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Mode: 0600, Size: int64(len(body))}
				f.input.Inventory.Files["home/install-owned"] = e
				f.input.Receipt.Files["home/install-owned"] = e
			case "receipt-forged":
				p := filepath.Join(f.input.Paths.Legacy.Home, "foreign")
				if err := os.WriteFile(p, []byte("foreign"), 0600); err != nil {
					t.Fatal(err)
				}
				f.input.Receipt.Files["home/foreign"] = layoutFileEvidence{SHA: fmt.Sprintf("%x", sha256.Sum256([]byte("foreign"))), Mode: 0600, Size: 7}
			case "receipt-missing":
				delete(f.input.Receipt.Files, "home/config.json")
			case "native-drift":
				f.native = strings.Repeat("b", 64)
			case "lock-missing":
				f.guard.LockConfirmed = false
			case "pending-guard":
				f.guard.LifecycleClear = false
			case "component-unknown":
				f.guard.ComponentsConfirmed = false
			case "journal":
				if err := os.WriteFile(f.input.Paths.Legacy.Journal, []byte("{"), 0600); err != nil {
					t.Fatal(err)
				}
			case "both-layouts":
				if err := os.Mkdir(f.input.Paths.Canonical.Home, 0700); err != nil {
					t.Fatal(err)
				}
			case "foreign-file":
				if err := os.WriteFile(filepath.Join(f.input.Paths.Legacy.Home, "foreign"), nil, 0600); err != nil {
					t.Fatal(err)
				}
			}
			before := layoutFixtureSnapshot(t, f.f.root)
			got, err := f.observe()
			if err == nil || !reflect.DeepEqual(got, layoutAuthoritySnapshot{}) {
				t.Fatal("unconfirmed fixture returned authority")
			}
			assertLayoutUnchanged(t, f.f.root, before)
		})
	}
}

func TestLayoutAuthorityPrewriteDriftFixture(t *testing.T) {
	for _, variant := range []string{"unchanged", "identical-home-replacement", "identical-artifact-replacement", "identical-directory-files", "mtime", "mode", "native", "guard", "manifest-identity"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutAuthorityFixture(t, "legacy")
			a, err := f.observe()
			if err != nil {
				t.Fatal("initial synthetic plan denied")
			}
			replace := func(p string) {
				t.Helper()
				data, err := os.ReadFile(p)
				if err != nil {
					t.Fatal(err)
				}
				st, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				// Move original to a foreign sentinel outside inspected
				// directories, recreate identical bytes/mode with a new inode.
				if err := os.Rename(p, filepath.Join(f.f.root, "old-fixture")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(p, data, st.Mode().Perm()); err != nil {
					t.Fatal(err)
				}
			}
			switch variant {
			case "identical-home-replacement":
				replace(filepath.Join(f.input.Paths.Legacy.Home, "config.json"))
			case "identical-artifact-replacement":
				replace(filepath.Join(f.input.ArtifactRoot, "vward"))
			case "identical-directory-files":
				old := filepath.Join(f.input.Paths.Legacy.Home, "ads")
				saved := filepath.Join(f.f.root, "old-directory")
				if err := os.Rename(old, saved); err != nil {
					t.Fatal(err)
				}
				if err := os.Mkdir(old, 0700); err != nil {
					t.Fatal(err)
				}
				for _, name := range []string{"custom.rules", "enabled"} {
					if err := os.Rename(filepath.Join(saved, name), filepath.Join(old, name)); err != nil {
						t.Fatal(err)
					}
				}
			case "mtime":
				p := filepath.Join(f.input.Paths.Legacy.Home, "config.json")
				st, err := os.Stat(p)
				if err != nil {
					t.Fatal(err)
				}
				ts := st.ModTime().Add(2 * time.Second)
				if err := os.Chtimes(p, ts, ts); err != nil {
					t.Fatal(err)
				}
			case "mode":
				if err := os.Chmod(filepath.Join(f.input.Paths.Legacy.Home, "config.json"), 0644); err != nil {
					t.Fatal(err)
				}
			case "native":
				f.native = strings.Repeat("b", 64)
			case "guard":
				f.guard.LifecycleClear = false
			case "manifest-identity":
				f.input.Manifest.Source = strings.Repeat("b", 40)
			}
			before := layoutFixtureSnapshot(t, f.f.root)
			b, err := f.observe()
			same := err == nil && sameLayoutAuthority(a, b)
			if same != (variant == "unchanged") {
				t.Fatal("pre-write comparison did not detect fixture drift")
			}
			assertLayoutUnchanged(t, f.f.root, before)
		})
	}
}

func TestLayoutAuthorityGuardChangesDuringRead(t *testing.T) {
	f := makeLayoutAuthorityFixture(t, "legacy")
	before := layoutFixtureSnapshot(t, f.f.root)
	n := 0
	got, err := prepareLayoutAuthority(f.input, func() (layoutAuthorityGuard, error) {
		n++
		g := f.guard
		if n > 1 {
			g.LifecycleClear = false
		}
		return g, nil
	}, func() (string, error) { return f.native, nil })
	if err == nil || n != 2 || !reflect.DeepEqual(got, layoutAuthoritySnapshot{}) {
		t.Fatal("late guard drift not held")
	}
	assertLayoutUnchanged(t, f.f.root, before)
}

func TestLayoutAuthorityFixtureComponentModes(t *testing.T) {
	for _, mode := range []string{"vpn", "ads"} {
		t.Run(mode, func(t *testing.T) {
			f := makeLayoutAuthorityFixture(t, "legacy")
			f.input.Manifest.Mode = mode
			if mode == "ads" {
				delete(f.input.Manifest.Files, "artifact/xray")
				if err := os.Remove(filepath.Join(f.input.ArtifactRoot, "xray")); err != nil {
					t.Fatal(err)
				}
				body := []byte("-\n")
				if err := os.WriteFile(filepath.Join(f.input.Paths.Legacy.Home, "install-owned"), body, 0600); err != nil {
					t.Fatal(err)
				}
				e := layoutFileEvidence{SHA: fmt.Sprintf("%x", sha256.Sum256(body)), Mode: 0600, Size: int64(len(body))}
				f.input.Inventory.Files["home/install-owned"] = e
				f.input.Receipt.Files["home/install-owned"] = e
			}
			before := layoutFixtureSnapshot(t, f.f.root)
			if got, err := f.observe(); err != nil || got.Plan.Mode != "migrate" {
				t.Fatal("confirmed synthetic component mode denied")
			}
			assertLayoutUnchanged(t, f.f.root, before)
		})
	}
}
