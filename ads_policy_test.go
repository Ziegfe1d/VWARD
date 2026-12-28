package main

import (
	"os"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestADSDefault(t *testing.T) {
	if adsBase.Name != "normal" || !strings.HasSuffix(adsBase.URL, "/multi-onlydomains.txt") {
		t.Fatal(adsBase)
	}
}
func TestADSListParser(t *testing.T) {
	p, n, e := adsParseDomains(strings.NewReader("# header\nads.example.net\ntracker.example.net\nads.example.net\n"), 5, 1)
	if e != nil || n != 2 || !p.BlocksQuery("x.ads.example.net") || p.BlocksQuery("notads.example.net") {
		t.Fatal(n, e)
	}
	if _, _, e = adsParseDomains(strings.NewReader("<html>403</html>\n"), 5, 1); e == nil {
		t.Fatal("HTML accepted")
	}
	if _, _, e = adsParseDomains(strings.NewReader("ads.example.net\nx.example.net\n"), 1, 1); e == nil {
		t.Fatal("cap ignored")
	}
}

func TestADSRealLists(t *testing.T) {
	for _, tc := range []struct {
		path     string
		max, min int
	}{{"../vward-ads-fixture/normal.txt", 260000, 10000}, {"../vward-ads-fixture/tcl.txt", 10000, 10}} {
		f, e := os.Open(tc.path)
		if e != nil {
			t.Skip("live source fixture unavailable")
		}
		p, n, e := adsParseDomains(f, tc.max, tc.min)
		f.Close()
		if e != nil || p == nil {
			t.Fatal(tc.path, n, e)
		}
		t.Log(tc.path, n)
	}
}

func TestADSNormalLoad(t *testing.T) {
	f, e := os.Open("../vward-ads-fixture/normal.txt")
	if e != nil {
		t.Skip("live source fixture unavailable")
	}
	defer f.Close()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	start := time.Now()
	p, n, e := adsParseDomains(f, adsBase.Max, adsBase.Min)
	if e != nil {
		t.Fatal(e)
	}
	load := time.Since(start)
	runtime.GC()
	runtime.ReadMemStats(&after)
	start = time.Now()
	for i := 0; i < 100000; i++ {
		if !p.BlocksQuery("googleads.g.doubleclick.net") || p.BlocksQuery("not-a-real-domain.example") {
			t.Fatal("unexpected result")
		}
	}
	t.Logf("Normal=%d, load=%s, heap delta=%d bytes, 200k lookups=%s", n, load, int64(after.HeapAlloc)-int64(before.HeapAlloc), time.Since(start))
	runtime.KeepAlive(p)
}

func TestADSUniqueProfiles(t *testing.T) {
	a, _, e := adsParseDomains(strings.NewReader("ads.example.net\nsub.hihonor.com\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	b, _, e := adsParseDomains(strings.NewReader("ads.example.net\nx.ads.example.net\nnew.example.net\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	if a.ExcludeZone("hihonor.com") != 1 || a.BlocksQuery("sub.hihonor.com") {
		t.Fatal("vendor not isolated")
	}
	if n := b.PruneCovered(a); n != 2 || b.BlocksQuery("x.ads.example.net") || !b.BlocksQuery("new.example.net") {
		t.Fatal("dedupe", n)
	}
}
func TestADSRealUniqueRules(t *testing.T) {
	a, n, e := adsLoad("../vward-ads-fixture/normal.txt", 260000, 10000)
	if e != nil {
		t.Skipf("normal fixture: %v", e)
	}
	b, m, e := adsLoad("../vward-ads-fixture/tcl.txt", 10000, 10)
	if e != nil {
		t.Fatal(e)
	}
	h := a.ExcludeZone("hihonor.com", "honor.com")
	d := b.PruneCovered(a)
	if d < 1 || d >= m {
		t.Fatal("profile overlap not handled")
	}
	t.Logf("base=%d (out %d HONOR), TCL=%d (removed %d), HONOR isolated", n-h, h, m-d, d)
}
