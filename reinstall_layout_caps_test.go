package main

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"syscall"
	"testing"
)

// Sparse files keep the synthetic oversized cases inexpensive in disk space.
// Their proof digests are computed from zero bytes, not read from the fixture.
type layoutZeroReader struct{}

func (layoutZeroReader) Read(b []byte) (int, error) {
	clear(b)
	return len(b), nil
}

func addLayoutSparseProof(t *testing.T, f layoutFixture, rel string, size int64) {
	t.Helper()
	p := filepath.Join(f.paths.Legacy.Home, rel)
	if err := os.MkdirAll(filepath.Dir(p), 0700); err != nil {
		t.Fatal(err)
	}
	fd, err := os.OpenFile(p, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	err = fd.Truncate(size)
	if closeErr := fd.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		t.Fatal(err)
	}
	h := sha256.New()
	if n, err := io.Copy(h, io.LimitReader(layoutZeroReader{}, size)); err != nil || n != size {
		t.Fatal("synthetic hash failed")
	}
	f.proof.Files[filepath.Join("home", rel)] = layoutFileEvidence{SHA: fmt.Sprintf("%x", h.Sum(nil)), Mode: 0600, Size: size}
}

type layoutCapEntry struct {
	Mode  os.FileMode
	Inode uint64
	Size  int64
}

// Do not read oversized fixture data merely to prove the planner did not write.
func layoutCapSnapshot(t *testing.T, root string) map[string]layoutCapEntry {
	t.Helper()
	m := map[string]layoutCapEntry{}
	err := filepath.WalkDir(root, func(p string, _ os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		st, err := os.Lstat(p)
		if err != nil {
			return err
		}
		m[p] = layoutCapEntry{st.Mode(), st.Sys().(*syscall.Stat_t).Ino, st.Size()}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	return m
}

func TestLayoutPlanRejectsUnboundedEvidence(t *testing.T) {
	for _, variant := range []string{"file-size", "aggregate", "file-count", "depth", "entry-count"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			switch variant {
			case "file-size":
				addLayoutSparseProof(t, f, "oversize", 16<<20+1)
			case "aggregate":
				for i := 0; i < 4; i++ {
					addLayoutSparseProof(t, f, fmt.Sprintf("big-%d", i), 16<<20)
				}
			case "file-count":
				for i := len(f.proof.Files); i <= 64; i++ {
					addLayoutSparseProof(t, f, fmt.Sprintf("extra-%d", i), 0)
				}
			case "depth":
				addLayoutSparseProof(t, f, "a/b/c/d/too-deep", 0)
			case "entry-count":
				for i := 0; i < 32; i++ {
					addLayoutSparseProof(t, f, fmt.Sprintf("branch-%d/a/b/file", i), 0)
				}
			}
			before := layoutCapSnapshot(t, f.root)
			callbacks := 0
			if _, err := inspectReinstallLayout(f.paths, f.proof, func() (string, error) {
				callbacks++
				return fixtureNativeFingerprint, nil
			}); err == nil || callbacks != 0 {
				t.Fatal("out-of-budget evidence reached accepted plan or fingerprint")
			}
			if !reflect.DeepEqual(before, layoutCapSnapshot(t, f.root)) {
				t.Fatal("out-of-budget fixture modified")
			}
		})
	}
}

func layoutBudgetProof() layoutPlanEvidence {
	return layoutPlanEvidence{
		Schema: layoutEvidenceSchema,
		Files: map[string]layoutFileEvidence{
			"home/config.json":        {SHA: fixtureNativeFingerprint, Mode: 0600},
			"share/hardware-probe.sh": {SHA: fixtureNativeFingerprint, Mode: 0755},
		},
	}
}

func budgetFile(size int64) layoutFileEvidence {
	return layoutFileEvidence{SHA: fixtureNativeFingerprint, Mode: 0600, Size: size}
}

func TestLayoutEvidenceCaps(t *testing.T) {
	accept := func(t *testing.T, p layoutPlanEvidence) {
		t.Helper()
		if _, err := validateLayoutEvidence(p); err != nil {
			t.Fatal("exact metadata budget was rejected")
		}
	}
	reject := func(t *testing.T, p layoutPlanEvidence) {
		t.Helper()
		if _, err := validateLayoutEvidence(p); err == nil {
			t.Fatal("over-budget metadata accepted")
		}
	}
	t.Run("per-file", func(t *testing.T) {
		p := layoutBudgetProof()
		p.Files["home/data"] = budgetFile(layoutInspectMaxFileBytes)
		accept(t, p)
		p.Files["home/data"] = budgetFile(layoutInspectMaxFileBytes + 1)
		reject(t, p)
		p.Files["home/data"] = budgetFile(1<<63 - 1)
		reject(t, p)
		p.Files["home/data"] = budgetFile(-1)
		reject(t, p)
	})
	t.Run("config", func(t *testing.T) {
		p := layoutBudgetProof()
		p.Files["home/config.json"] = budgetFile(layoutInspectConfigMax)
		accept(t, p)
		p.Files["home/config.json"] = budgetFile(layoutInspectConfigMax + 1)
		reject(t, p)
	})
	t.Run("aggregate", func(t *testing.T) {
		p := layoutBudgetProof()
		for i := 0; i < 4; i++ {
			p.Files[fmt.Sprintf("home/data%d", i)] = budgetFile(layoutInspectMaxFileBytes)
		}
		accept(t, p)
		p.Files["home/config.json"] = budgetFile(1)
		reject(t, p)
	})
	t.Run("file-count", func(t *testing.T) {
		p := layoutBudgetProof()
		for i := len(p.Files); i < layoutInspectMaxFiles; i++ {
			p.Files[fmt.Sprintf("home/data%d", i)] = budgetFile(0)
		}
		accept(t, p)
		p.Files["home/extra"] = budgetFile(0)
		reject(t, p)
	})
	t.Run("depth", func(t *testing.T) {
		p := layoutBudgetProof()
		p.Files["home/a/b/c/file"] = budgetFile(0)
		accept(t, p)
		delete(p.Files, "home/a/b/c/file")
		p.Files["home/a/b/c/d/file"] = budgetFile(0)
		reject(t, p)
	})
	t.Run("entry-count", func(t *testing.T) {
		p := layoutBudgetProof()
		// 2 roots + 2 initial files + 31 chains of 3 directories and 1
		// file = exactly 128 entries, without creating any files.
		for i := 0; i < 31; i++ {
			p.Files[fmt.Sprintf("home/branch%d/a/b/file", i)] = budgetFile(0)
		}
		accept(t, p)
		p.Files["home/extra"] = budgetFile(0)
		reject(t, p)
	})
	t.Run("file-directory-overlap", func(t *testing.T) {
		p := layoutBudgetProof()
		p.Files["home/a"] = budgetFile(0)
		p.Files["home/a/file"] = budgetFile(0)
		reject(t, p)
	})
}

func TestLayoutPreflightDoesNotHash(t *testing.T) {
	f := makeLayoutFixture(t, "legacy")
	before := layoutFixtureSnapshot(t, f.root)
	// Incorrect digest with matching metadata: metadata pass MUST NOT hash.
	e := f.proof.Files["home/config.json"]
	e.SHA = fixtureNativeFingerprint
	f.proof.Files["home/config.json"] = e
	dirs, err := validateLayoutEvidence(f.proof)
	if err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(f.paths.Legacy.Home)
	if err != nil {
		t.Fatal(err)
	}
	checked := map[string]bool{}
	entries := 0
	home, err := preflightLayoutArea("home", f.paths.Legacy.Home, st, f.proof.Files, dirs, checked, &entries)
	if err != nil {
		t.Fatal("metadata unexpectedly read the content digest")
	}
	defer home.root.Close()
	st, err = os.Lstat(f.paths.LegacyShare)
	if err != nil {
		t.Fatal(err)
	}
	share, err := preflightLayoutArea("share", f.paths.LegacyShare, st, f.proof.Files, dirs, checked, &entries)
	if err != nil {
		t.Fatal(err)
	}
	defer share.root.Close()
	if len(checked) != len(f.proof.Files) || entries != len(f.proof.Files)+len(dirs) {
		t.Fatal("metadata count mismatch")
	}
	if _, err := readLayoutArea(home); err == nil {
		t.Fatal("content pass accepted wrong digest")
	}
	assertLayoutUnchanged(t, f.root, before)
}
