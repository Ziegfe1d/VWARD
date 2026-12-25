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

func TestExplicitGenerationNeverFollowsPreparedOrFallback(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	b := filterpack.Budget{RAMMiB: 256, Available: 240 << 20, FreeDisk: 100 << 20}
	mk := func(domain, expected string) string {
		body := domain + "\n"
		raw, e := filterpack.Build([]filterpack.Feed{{Spec: filterpack.Spec{ID: "peter-lowe", SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Date: "2026-12-22", Bytes: len(body)}, Read: strings.NewReader(body)}}, b)
		if e != nil {
			t.Fatal(e)
		}
		h, e := filterpack.Publish(dir, expected, raw, b)
		if e != nil {
			t.Fatal(e)
		}
		return h
	}
	old := mk("old.example", "none")
	live := new(filterRuntime)
	if e := live.reloadPinned(dir, b, nil, old); e != nil || !live.policy().BlocksQuery("old.example") {
		t.Fatal(e)
	}
	h := mk("new.example", old)
	if e := live.reloadPinned(dir, b, nil, old); e == nil || !live.policy().BlocksQuery("old.example") || live.policy().BlocksQuery("new.example") {
		t.Fatal("staging changed the active rule")
	}
	if e := live.reloadPinned(dir, b, nil, h); e != nil || !live.policy().BlocksQuery("new.example") {
		t.Fatal(e)
	}
	if e := os.WriteFile(filepath.Join(dir, "gen-"+h), []byte("torn"), 0600); e != nil {
		t.Fatal(e)
	}
	if e := live.reloadPinned(dir, b, nil, h); e == nil || !live.policy().BlocksQuery("new.example") || live.policy().BlocksQuery("old.example") {
		t.Fatal("corruption selected an unapproved prior policy")
	}
	if e := live.reloadPinned(dir, b, nil, "NONE"); e == nil {
		t.Fatal("invalid approval admitted")
	}
}

func TestPinnedGenerationCLIAdmission(t *testing.T) {
	pin := strings.Repeat("a", 64)
	for _, a := range [][]string{{"probe", "-filter-generation", pin}, {"serve", "-filter-generation", pin}, {"serve", "-filter-generation", "", "-filter-store", "/x"}, {"serve", "-filter-generation", strings.ToUpper(pin), "-filter-store", "/x"}} {
		if e := run(a); e == nil || !strings.Contains(e.Error(), "filter generation requires") {
			t.Errorf("invalid args %#v not stopped before any tunnel operation: %v", a, e)
		}
	}
	if e := run([]string{"serve", "-tunnel", "lo", "-port", "16553", "-filter-store", "/x", "-filter-generation", pin}); e == nil || (!strings.Contains(e.Error(), "not a point-to-point tunnel") && !strings.Contains(e.Error(), "operation not permitted")) {
		t.Errorf("new CLI must not weaken native tunnel admission: %v", e)
	}
}
