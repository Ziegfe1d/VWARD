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
