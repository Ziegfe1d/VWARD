package main

import (
	"os"
	"path/filepath"
	"testing"
)

func TestReinstallArchiveRecovery(t *testing.T) {
	root := t.TempDir()
	p := reinstallPaths{Home: filepath.Join(root, "vward-v1"), Journal: filepath.Join(root, "pending"), Xray: filepath.Join(root, "xray"), Entries: []retirementEntry{{active: filepath.Join(root, "vward"), saved: "vward"}}}
	write := func(path, s string) {
		t.Helper()
		if e := os.MkdirAll(filepath.Dir(path), 0700); e != nil {
			t.Fatal(e)
		}
		if e := os.WriteFile(path, []byte(s), 0600); e != nil {
			t.Fatal(e)
		}
	}
	write(filepath.Join(p.Home, "config.json"), "private-config")
	write(filepath.Join(p.Home, "retired", "state"), retireState)
	write(filepath.Join(p.Home, "retired", "vward"), "binary")
	if e := p.recordRetirement("ads", false, true, "-"); e != nil {
		t.Fatal(e)
	}
	if _, e := p.inspect(); e != nil {
		t.Fatal(e)
	}
	a, e := p.archive("native-check")
	if e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(p.Home); !os.IsNotExist(e) {
		t.Fatal("not archived", e)
	}
	if e := p.recover("changed-native"); e == nil {
		t.Fatal("changed native accepted")
	}
	write(p.Entries[0].active, "foreign")
	if e := p.recover("native-check"); e == nil {
		t.Fatal("foreign active accepted")
	}
	if e := os.Remove(p.Entries[0].active); e != nil {
		t.Fatal(e)
	}
	if e := p.recover("native-check"); e != nil {
		t.Fatal(e)
	}
	if _, e := p.inspect(); e != nil {
		t.Fatal(e)
	}
	if _, e := os.Stat(a); !os.IsNotExist(e) {
		t.Fatal("archive moved unexpectedly", e)
	}
}
