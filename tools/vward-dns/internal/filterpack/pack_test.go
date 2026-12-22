package filterpack

import (
	"bytes"
	"crypto/sha256"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"golang.org/x/sys/unix"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fixture(id, s string) Feed {
	return Feed{Spec: Spec{ID: id, SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(s))), Date: "2026-12-22", Bytes: len(s)}, Read: strings.NewReader(s)}
}
func budget(r int) Budget { return Budget{RAMMiB: r, Available: uint64(r) << 20, FreeDisk: 100 << 20} }
func TestPacked(t *testing.T) {
	f := []Feed{fixture("peter-lowe", "ads.example\nother.example\n"), fixture("native.oppo-realme", "[Adblock Plus]\n! comment\n||ads.example^\n||vendor.example^\n||vendor.example^\n")}
	raw, err := Build(f, budget(256))
	if err != nil {
		t.Fatal(err)
	}
	idx, err := Read(bytes.NewReader(raw), len(raw), budget(256))
	if err != nil {
		t.Fatal(err)
	}
	if idx.Names() != 3 || !idx.Blocks("x.ADS.example.") || idx.Blocks("x.other.example") || !idx.Blocks("other.example") || idx.Blocks("notads.example") {
		t.Fatal(idx.Names())
	}
	if len(idx.Sources("ads.example")) != 2 || len(idx.Sources("x.ads.example")) != 1 {
		t.Fatal("provenance/dedup")
	}
	p, _ := dnsfilter.Parse(strings.NewReader("allow suffix ads.example\nblock exact manual.example\n"))
	p = p.WithExternal(idx)
	if p.BlocksQuery("a.ads.example") || !p.BlocksQuery("manual.example") || !p.BlocksQuery("vendor.example") {
		t.Fatal("manual exceptions")
	}
	for _, bad := range [][]byte{raw[:len(raw)-1], append(bytes.Clone(raw), 0), bytes.Repeat([]byte{0}, len(raw)), append(bytes.Clone(raw[:len(raw)-1]), raw[len(raw)-1]^1)} {
		if _, e := Read(bytes.NewReader(bad), len(bad), budget(256)); e == nil {
			t.Fatal("accepted invalid pack")
		}
	}
	for _, bad := range []string{"||x.example^\n!#if ext\n||y.example^", "@@||x.example^", "*.x.example", ""} {
		if _, e := Build([]Feed{fixture("hagezi-light", bad)}, budget(256)); e == nil {
			t.Fatal("bad source")
		}
	}
}
func TestBudgetAndLarge(t *testing.T) {
	var s strings.Builder
	for i := 0; i < 103100; i++ {
		fmt.Fprintf(&s, "||a%d.example^\n", i)
	}
	raw := s.String()
	for _, m := range []int{128, 256, 512, 1024} {
		_, err := Build([]Feed{fixture("hagezi-light", raw)}, budget(m))
		if (m == 128) != (err != nil) {
			t.Fatalf("%d: %v", m, err)
		}
	}
	small := budget(256)
	small.Available = 8 << 20
	if _, e := Build([]Feed{fixture("hagezi-light", raw)}, small); e == nil {
		t.Fatal("unsafe resource admission")
	}
	r := fixture("peter-lowe", "x.example")
	r.SHA = strings.Repeat("0", 64)
	if _, e := Build([]Feed{r}, budget(256)); e == nil {
		t.Fatal("digest mismatch")
	}
}
func TestStore(t *testing.T) {
	dir := t.TempDir()
	if e := os.Chmod(dir, 0700); e != nil {
		t.Fatal(e)
	}
	b := budget(256)
	makeGen := func(n string) []byte {
		x, e := Build([]Feed{fixture("peter-lowe", n)}, b)
		if e != nil {
			t.Fatal(e)
		}
		return x
	}
	x := makeGen("one.example")
	y := makeGen("two.example")
	h, e := Publish(dir, "none", x, b)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = Publish(dir, "none", y, b); e == nil {
		t.Fatal("stale writer")
	}
	if _, e = Publish(dir, h, []byte("bad"), b); e == nil {
		t.Fatal("invalid replaced good")
	}
	a, src, e := Load(dir, b)
	if e != nil || !a.Blocks("one.example") || src != "current" {
		t.Fatal(e, src)
	}
	h2, e := Publish(dir, h, y, b)
	if e != nil {
		t.Fatal(e)
	}
	if e = os.WriteFile(filepath.Join(dir, "gen-"+h2), []byte("bad"), 0600); e != nil {
		t.Fatal(e)
	}
	a, src, e = Load(dir, b)
	if e != nil || !a.Blocks("one.example") || src != "previous" {
		t.Fatal("last known good", e, src)
	}
}

func TestInterruptedUpdateKeepsOldAndReusesVerifiedOrphan(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	b := budget(256)
	x, err := Build([]Feed{fixture("peter-lowe", "old.example")}, b)
	if err != nil {
		t.Fatal(err)
	}
	old, err := Publish(dir, "none", x, b)
	if err != nil {
		t.Fatal(err)
	}
	y, err := Build([]Feed{fixture("peter-lowe", "next.example")}, b)
	if err != nil {
		t.Fatal(err)
	}
	orphan := fmt.Sprintf("%x", sha256.Sum256(y))
	if err = os.WriteFile(filepath.Join(dir, "gen-"+orphan), y, 0600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(filepath.Join(dir, ".stage-interrupted"), []byte("partial"), 0600); err != nil {
		t.Fatal(err)
	}
	readOld := func() {
		t.Helper()
		p, which, e := Load(dir, b)
		if e != nil || which != "current" || !p.Blocks("old.example") {
			t.Fatalf("%s %v", which, e)
		}
	}
	readOld()
	low := b
	low.FreeDisk = 0
	if _, err = Publish(dir, old, y, low); err == nil {
		t.Fatal("disk guard")
	}
	readOld()
	d, err := dirfd(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer unix.Close(d)
	if err = unix.Flock(d, unix.LOCK_EX); err != nil {
		t.Fatal(err)
	}
	if _, err = Publish(dir, old, y, b); err == nil {
		t.Fatal("concurrent update accepted")
	}
	if err = unix.Flock(d, unix.LOCK_UN); err != nil {
		t.Fatal(err)
	}
	readOld()
	got, err := Publish(dir, old, y, b)
	if err != nil || got != orphan {
		t.Fatal("orphan reuse", got, err)
	}
	if err = os.WriteFile(filepath.Join(dir, "CURRENT"), []byte("incomplete"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, _, err = Load(dir, b); err == nil {
		t.Fatal("guessed unknown generation")
	}
}
