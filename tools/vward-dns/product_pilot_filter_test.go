package main

import (
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"os"
	"path/filepath"
	"testing"
)

func TestPilotConsentSelection(t *testing.T) {
	d := stageDir(t)
	a := stageGen(t, d, "none", "old.example\n")
	if g, e := pilotFilterGeneration(d, stageBudget); e != nil || g != "off" {
		t.Fatal(g, e)
	}
	v, e := filterpack.SetIntent(d, "none", "on", a, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	if g, e := pilotFilterGeneration(d, stageBudget); e != nil || g != a {
		t.Fatal(g, e)
	}
	b := stageGen(t, d, a, "new.example\n")
	if g, e := pilotFilterGeneration(d, stageBudget); e == nil || g != "" {
		t.Fatal("new staged generation selected without consent", g, e)
	}
	v, e = filterpack.SetIntent(d, v.Revision, "on", b, stageBudget)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(d, "gen-"+b), []byte("torn"), 0600); e != nil {
		t.Fatal(e)
	}
	if g, e := pilotFilterGeneration(d, stageBudget); e == nil || g != "" {
		t.Fatal("corruption selected", g, e)
	}
	if _, e = filterpack.SetIntent(d, v.Revision, "off", "none", stageBudget); e != nil {
		t.Fatal(e)
	}
	if g, e := pilotFilterGeneration(d, stageBudget); e != nil || g != "off" {
		t.Fatal(g, e)
	}
}
