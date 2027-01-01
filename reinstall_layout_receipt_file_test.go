package main

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"
)

func TestLayoutReceiptFileAdapter(t *testing.T) {
	for _, variant := range []string{"valid", "missing", "foreign-mode", "hardlink", "symlink", "fifo", "directory", "oversize", "invalid", "root-symlink", "root-mode", "relative-root", "nested-name", "absolute-name", "dot-name", "wrong-native"} {
		t.Run(variant, func(t *testing.T) {
			f := makeLayoutFixture(t, "legacy")
			root := filepath.Join(f.root, "receipt-private")
			if err := os.Mkdir(root, 0700); err != nil {
				t.Fatal(err)
			}
			name := "receipt.json"
			path := filepath.Join(root, name)
			if variant == "wrong-native" {
				f.proof.Native = strings.Repeat("b", 64)
			}
			raw, err := json.Marshal(f.proof)
			if err != nil {
				t.Fatal(err)
			}
			if variant != "missing" && variant != "fifo" && variant != "directory" {
				if err := os.WriteFile(path, raw, 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch variant {
			case "foreign-mode":
				err = os.Chmod(path, 0644)
			case "hardlink":
				err = os.Link(path, filepath.Join(f.root, "alias"))
			case "symlink":
				err = os.Rename(path, filepath.Join(f.root, "target"))
				if err == nil {
					err = os.Symlink(filepath.Join(f.root, "target"), path)
				}
			case "fifo":
				err = syscall.Mkfifo(path, 0600)
			case "directory":
				err = os.Mkdir(path, 0700)
			case "oversize":
				err = os.Truncate(path, 32769)
			case "invalid":
				err = os.WriteFile(path, []byte("{"), 0600)
			case "root-symlink":
				alias := filepath.Join(f.root, "root-alias")
				err = os.Symlink(root, alias)
				root = alias
			case "root-mode":
				err = os.Chmod(root, 0755)
			case "relative-root":
				root = "relative-fixture"
			case "nested-name":
				name = "../foreign"
			case "absolute-name":
				name = filepath.Join(f.root, "foreign")
			case "dot-name":
				name = "."
			}
			if err != nil {
				t.Fatal(err)
			}
			before := layoutFixtureSnapshot(t, f.root)
			for i := 0; i < 2; i++ {
				got, err := readLayoutReceiptAt(root, name)
				if variant == "valid" || variant == "wrong-native" {
					if err != nil || !reflect.DeepEqual(got, f.proof) {
						t.Fatalf("valid synthetic receipt decode failed: %v", err)
					}
				} else if err == nil || !reflect.DeepEqual(got, layoutPlanEvidence{}) {
					t.Fatal("unconfirmed file returned receipt evidence")
				}
				assertLayoutUnchanged(t, f.root, before)
			}
			// A parseable but unmatched native field is not authorization.
			if variant == "wrong-native" {
				got, err := readLayoutReceiptAt(root, name)
				if err != nil {
					t.Fatal(err)
				}
				if _, err := inspectReinstallLayout(f.paths, got, func() (string, error) { return fixtureNativeFingerprint, nil }); err == nil {
					t.Fatal("unmatched evidence authorized plan")
				}
				assertLayoutUnchanged(t, f.root, before)
			}
		})
	}
}

func TestLayoutVerifiedDescriptorMetadataDrift(t *testing.T) {
	for _, variant := range []string{"unchanged", "mode", "mtime", "replacement", "pre-open-replacement"} {
		t.Run(variant, func(t *testing.T) {
			dir := t.TempDir()
			path := filepath.Join(dir, "receipt")
			if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
				t.Fatal(err)
			}
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer root.Close()
			start, err := root.Lstat("receipt")
			if err != nil {
				t.Fatal(err)
			}
			replace := func() {
				t.Helper()
				if err := os.Rename(path, filepath.Join(dir, "original")); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			if variant == "pre-open-replacement" {
				replace()
			}
			before := layoutFixtureSnapshot(t, dir)
			n := 0
			err = withVerifiedLayoutFile(root, "receipt", start, layoutFileEvidence{Mode: 0600, Size: 7}, func(f *os.File) error {
				n++
				if body, err := io.ReadAll(f); err != nil || string(body) != "fixture" {
					t.Fatal("verified descriptor read differs")
				}
				switch variant {
				case "mode":
					if err := os.Chmod(path, 0644); err != nil {
						t.Fatal(err)
					}
				case "mtime":
					different := start.ModTime().Add(2 * time.Second)
					if err := os.Chtimes(path, different, different); err != nil {
						t.Fatal(err)
					}
				case "replacement":
					replace()
				}
				// Changes above are the fixture's, not the helper's.
				before = layoutFixtureSnapshot(t, dir)
				return nil
			})
			if variant == "unchanged" {
				if err != nil || n != 1 {
					t.Fatal("verified read failed")
				}
			} else if err == nil || variant == "pre-open-replacement" && n != 0 ||
				variant != "pre-open-replacement" && n != 1 {
				t.Fatal("metadata drift not held at expected stage")
			}
			assertLayoutUnchanged(t, dir, before)
		})
	}
}

func TestLayoutReceiptRootIdentity(t *testing.T) {
	base := t.TempDir()
	path := filepath.Join(base, "private")
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	st, err := os.Lstat(path)
	if err != nil {
		t.Fatal(err)
	}
	a := &layoutAreaInspection{path: path, start: st}
	if !layoutAreaStillMatches(a) {
		t.Fatal("initial root identity unconfirmed")
	}
	if err := os.Rename(path, filepath.Join(base, "previous")); err != nil {
		t.Fatal(err)
	}
	if err := os.Mkdir(path, 0700); err != nil {
		t.Fatal(err)
	}
	before := layoutFixtureSnapshot(t, base)
	if layoutAreaStillMatches(a) {
		t.Fatal("replaced root accepted")
	}
	assertLayoutUnchanged(t, base, before)
}

func readLayoutReceiptAt(string, string) (layoutPlanEvidence, error) {
	return layoutPlanEvidence{}, errors.New("receipt adapter not implemented")
}
func withVerifiedLayoutFile(*os.Root, string, os.FileInfo, layoutFileEvidence, func(*os.File) error) error {
	return errors.New("verified file helper not implemented")
}
