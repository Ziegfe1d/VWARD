package main

import (
	"crypto/sha256"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func stageDir(t *testing.T) string {
	t.Helper()
	d := t.TempDir()
	if e := os.Chmod(d, 0700); e != nil {
		t.Fatal(e)
	}
	return d
}

var stageBudget = filterpack.Budget{RAMMiB: 256, Available: 240 << 20, FreeDisk: 100 << 20}

func stageGen(t *testing.T, dir, old, body string) string {
	t.Helper()
	raw, e := filterpack.Build([]filterpack.Feed{{Spec: filterpack.Spec{ID: "peter-lowe", SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Date: "2026-12-22", Bytes: len(body)}, Read: strings.NewReader(body)}}, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	h, e := filterpack.Publish(dir, old, raw, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	return h
}
func TestScopedIntentCASAndWithhold(t *testing.T) {
	d := stageDir(t)
	a := stageGen(t, d, "none", "old.example\n")
	v, e := filterpack.ReadIntent(d)
	if e != nil || v.Revision != "none" || v.Mode != "off" || v.Prepared != a || v.FirmwareWrite {
		t.Fatal(v, e)
	}
	if _, e = os.Stat(filepath.Join(d, "SCOPED-INTENT")); !os.IsNotExist(e) {
		t.Fatal("read created intent")
	}
	v, e = filterpack.SetIntent(d, "none", "on", a, stageBudget)
	if e != nil || v.Requested != a || v.Revision == "none" || v.State != "not_admitted" {
		t.Fatal(v, e)
	}
	if _, e = filterpack.SetIntent(d, "none", "off", "none", stageBudget); e == nil {
		t.Fatal("stale CAS")
	}
	b := stageGen(t, d, a, "new.example\n")
	called := false
	fn := func() error { called = true; return nil }
	if e = filterpack.WithIntent(d, v.Revision, "on", a, stageBudget, fn); e == nil || called {
		t.Fatal("prepared set substituted")
	}
	if _, e = filterpack.SetIntent(d, v.Revision, "on", a, stageBudget); e == nil {
		t.Fatal("old pin accepted")
	}
	v, e = filterpack.SetIntent(d, v.Revision, "on", b, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	if e = filterpack.WithIntent(d, v.Revision, "on", b, stageBudget, fn); e != nil || !called {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(d, "gen-"+b), []byte("torn"), 0600); e != nil {
		t.Fatal(e)
	}
	if e = filterpack.WithIntent(d, v.Revision, "on", b, stageBudget, fn); e == nil {
		t.Fatal("corrupt pin accepted")
	}
	v, e = filterpack.SetIntent(d, v.Revision, "off", "none", filterpack.Budget{})
	if e != nil || v.Mode != "off" || v.Requested != "none" {
		t.Fatal(v, e)
	}
}
