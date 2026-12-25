package main

import (
	"bytes"
	"encoding/json"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

func TestStockPreviewExplicitReadOnlyArguments(t *testing.T) {
	good := []string{"Bridge0", "192.168.9.1", "example.com", "CONFIRM_DNS_QUERY", "SINGLE_SCOPE", "A", "udp"}
	a, e := parseStockPreview(good)
	if e != nil || a.name != "example.com." || a.address.String() != good[1] {
		t.Fatalf("%+v %v", a, e)
	}
	for _, bad := range [][]string{nil, good[:3], good[:4], {"Bridge0", "192.168.9.1", "example.com", "CONFIRM_READ_ONLY", "SINGLE_SCOPE", "A", "udp"}, {"Bridge0", "192.168.9.1", "example.com", "CONFIRM_DNS_QUERY", "FULL_SCOPE", "A", "udp"}, {"Bridge0", "192.168.9.1", "192.168.1.3", "CONFIRM_DNS_QUERY", "SINGLE_SCOPE", "A", "udp"}, {"Bridge0", "192.168.9.1", "printer.home.arpa", "CONFIRM_DNS_QUERY", "SINGLE_SCOPE", "A", "udp"}, {"Bridge0", "192.168.9.1", "example.com", "CONFIRM_DNS_QUERY", "SINGLE_SCOPE", "TXT", "udp"}, {"Bridge0", "192.168.9.1", "example.com", "CONFIRM_DNS_QUERY", "SINGLE_SCOPE", "A", "tls"}, {"Bridge0", "127.0.0.1", "example.com", "CONFIRM_DNS_QUERY"}, {"Bridge0", "8.8.8.8", "example.com", "CONFIRM_DNS_QUERY"}, {"Bridge0", "192.168.9.1", "printer.home.arpa", "CONFIRM_DNS_QUERY"}, {"Bridge0", "192.168.9.1", "printer", "CONFIRM_DNS_QUERY"}, {"Bridge0", "192.168.9.1", "token.vward-dns.invalid", "CONFIRM_DNS_QUERY"}, {"Bridge0", "192.168.9.1", "example.com", "YES"}} {
		var out bytes.Buffer
		if e := frontLANPreviewCLI(bad, &out); e == nil || out.Len() != 0 {
			t.Fatalf("bad args accepted: %v %s %v", bad, out.String(), e)
		}
	}
}
func TestStockPreviewGuardDoesNotPersistChanges(t *testing.T) {
	dir := stageDir(t)
	gen := stageGen(t, dir, "none", "ads.example.test\n")
	if _, e := filterpack.SetIntent(dir, "none", "on", gen, stageBudget); e != nil {
		t.Fatal(e)
	}
	guard := t.TempDir()
	path := filepath.Join(guard, stockFilterGuard)
	if e := os.WriteFile(path, []byte("off\n"), 0600); e != nil {
		t.Fatal(e)
	}
	c := newStockFrontFilterAtMode(dir, guard, true)
	if c.snapshot().generation != gen || !c.snapshot().rules.BlocksQuery("ads.example.test.") {
		t.Fatal("approved filter not loaded", c.snapshot().generation)
	}
	if raw, e := os.ReadFile(path); e != nil || string(raw) != "off\n" {
		t.Fatal("preview mutated guard", string(raw), e)
	}
	// Same exact positive intent but missing its approved generation must hold.
	if e := os.Remove(filepath.Join(dir, "gen-"+gen)); e != nil {
		t.Fatal(e)
	}
	c = newStockFrontFilterAtMode(dir, guard, true)
	if c.snapshot().generation != "hold" {
		t.Fatal("missing generation did not hold", c.snapshot().generation)
	}
	raw, e := os.ReadFile(path)
	if e != nil || string(raw) != "off\n" {
		t.Fatal("preview mutated guard on failure", string(raw), e)
	}
}
func TestStockNativeOwnerDiagnosticNeverAuthorizes(t *testing.T) {
	var out bytes.Buffer
	if e := frontNativeOwnerCLI([]string{"unsafe"}, &out); e == nil || out.Len() != 0 {
		t.Fatal("unexpected argument accepted")
	}
	if e := frontNativeOwnerCLI(nil, &out); e != nil {
		t.Fatal(e)
	}
	var data map[string]bool
	if json.Unmarshal(out.Bytes(), &data) != nil || len(data) != 2 || data["write_authorized"] {
		t.Fatalf("%s", out.Bytes())
	}
	if _, ok := data["native_port53_observed"]; !ok {
		t.Fatal("missing socket observation")
	}
}

// The real wrapper anchors at /. Unit fixtures instead explicitly designate
// their private temporary root, never treating a writable /tmp ancestor as
// trusted production state.
func testPreviewAbsence(t *testing.T, root string) func(string) bool {
	t.Helper()
	fd, e := unix.Open(root, unix.O_RDONLY|unix.O_DIRECTORY|unix.O_NOFOLLOW|unix.O_CLOEXEC, 0)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { unix.Close(fd) })
	return func(path string) bool {
		rel, e := filepath.Rel(root, path)
		return e == nil && frontSelectionAbsentFrom(fd, rel, uint32(os.Geteuid()))
	}
}

func TestStockPreviewSelectionAbsence(t *testing.T) {
	root := t.TempDir()
	absent := testPreviewAbsence(t, root)
	dir := filepath.Join(root, "front")
	if !absent(dir) || !absent(filepath.Join(dir, "missing-child")) {
		t.Fatal("absent store should allow diagnostic")
	}
	if e := os.Mkdir(dir, 0700); e != nil {
		t.Fatal(e)
	}
	if !absent(dir) {
		t.Fatal("verified empty private store should allow diagnostic")
	}
	sel := filepath.Join(dir, "selection")
	for _, data := range []string{`{"segment":"Bridge0","profile":"Owner"}`, "corrupt", ""} {
		if e := os.WriteFile(sel, []byte(data), 0600); e != nil {
			t.Fatal(e)
		}
		if absent(dir) {
			t.Fatal("existing enrolled/ambiguous selection ignored")
		}
		if e := os.Remove(sel); e != nil {
			t.Fatal(e)
		}
	}
	if e := os.Symlink(filepath.Join(root, "missing"), sel); e != nil {
		t.Fatal(e)
	}
	if absent(dir) {
		t.Fatal("dangling selection considered absent")
	}
	if e := os.Remove(sel); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(dir, 0755); e != nil {
		t.Fatal(e)
	}
	if absent(dir) {
		t.Fatal("unverified store considered absent")
	}
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	alias := filepath.Join(root, "alias")
	if e := os.Symlink(dir, alias); e != nil {
		t.Fatal(e)
	}
	if absent(alias) || absent(filepath.Join(alias, "missing-child")) {
		t.Fatal("symlink store considered absent")
	}
	dangling := filepath.Join(root, "dangling-parent")
	if e := os.Symlink(filepath.Join(root, "missing-parent"), dangling); e != nil {
		t.Fatal(e)
	}
	if absent(filepath.Join(dangling, "front")) {
		t.Fatal("dangling parent treated as known absence")
	}
	untrusted := filepath.Join(root, "untrusted-parent")
	if e := os.Mkdir(untrusted, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(untrusted, 0777); e != nil {
		t.Fatal(e)
	}
	if absent(filepath.Join(untrusted, "front")) {
		t.Fatal("untrusted parent treated as known absence")
	}
	nonDir := filepath.Join(root, "regular")
	if e := os.WriteFile(nonDir, nil, 0600); e != nil {
		t.Fatal(e)
	}
	if absent(nonDir) || absent(filepath.Join(nonDir, "front")) {
		t.Fatal("invalid path considered absent")
	}
}

func TestStockPreviewRejectsIntermediateTrustGap(t *testing.T) {
	root := t.TempDir()
	absent := testPreviewAbsence(t, root)
	real := filepath.Join(root, "real")
	if e := os.Mkdir(real, 0700); e != nil {
		t.Fatal(e)
	}
	deep := filepath.Join(real, "deeper")
	if e := os.Mkdir(deep, 0700); e != nil {
		t.Fatal(e)
	}
	alias := filepath.Join(root, "alias")
	if e := os.Symlink(real, alias); e != nil {
		t.Fatal(e)
	}
	writable := filepath.Join(root, "writable")
	if e := os.Mkdir(writable, 0700); e != nil {
		t.Fatal(e)
	}
	if e := os.Chmod(writable, 0777); e != nil {
		t.Fatal(e)
	}
	if e := os.Mkdir(filepath.Join(writable, "deeper"), 0700); e != nil {
		t.Fatal(e)
	}
	for name, path := range map[string]string{"symlink-existing": filepath.Join(alias, "deeper"), "symlink-missing": filepath.Join(alias, "deeper", "missing"), "writable-existing": filepath.Join(writable, "deeper"), "writable-missing": filepath.Join(writable, "deeper", "missing")} {
		t.Run(name, func(t *testing.T) {
			if absent(path) {
				t.Fatal("intermediate trust violation considered absent")
			}
		})
	}
}

func TestStockPreviewAbsoluteRootRejectsWritableAncestor(t *testing.T) {
	// Absolute production traversal must refuse a world-writable ancestor,
	// even if its direct child is private. The anchored fixture above covers
	// positive absence with a trusted complete root.
	var st unix.Stat_t
	if e := unix.Lstat("/tmp", &st); e != nil || st.Mode&0022 == 0 {
		t.Skip("no writable /tmp ancestor")
	}
	d, e := os.MkdirTemp("/tmp", "vward-scope-ancestor-")
	if e != nil {
		t.Fatal(e)
	}
	defer os.RemoveAll(d)
	if frontSelectionAbsentAt(filepath.Join(d, "missing")) {
		t.Fatal("absolute path trusted writable ancestor")
	}
}
