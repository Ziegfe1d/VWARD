package dnsfilter

import (
	"fmt"
	"runtime"
	"strings"
	"testing"
)

// Independent synthetic plain-domain reference. This exercises the public
// parser and policy API, including whole-label matching and legacy exclusions.
func TestCompactBaseParity(t *testing.T) {
	const input = "# comment\nexample.test\nEXAMPLE.TEST.\nsub.other.test\nlegacy_vendor.test\n"
	p, n, err := ParseDomains(strings.NewReader(input), 10, 3)
	if err != nil || n != 3 {
		t.Fatalf("parse n=%d err=%v", n, err)
	}
	for q, want := range map[string]bool{
		"example.test.": true, "one.EXAMPLE.TEST.": true,
		"notexample.test.": false, "example.test.evil.test.": false,
		"sub.other.test": true, "one.sub.other.test": true,
		"other.test": false, "legacy_vendor.test": true,
	} {
		a, b := p.QueryDecision(q)
		if a || b != want || p.BlocksQuery(q) != want || p.AllowsQuery(q) {
			t.Errorf("%s allowed=%t blocked=%t want=%t", q, a, b, want)
		}
	}
	extra, err := Parse(strings.NewReader("block exact child.example.test\nblock suffix x.example.test\nallow exact y.example.test\nblock suffix unrelated.test\n"))
	if err != nil { t.Fatal(err) }
	if removed := extra.PruneCovered(p); removed != 2 {
		t.Fatalf("pruning covered rules got %d want 2", removed)
	}
	if !extra.AllowsQuery("y.example.test") || !extra.BlocksQuery("unrelated.test") {
		t.Fatal("pruning changed unrelated rule or exception")
	}
	if removed := p.ExcludeZone("example.test"); removed != 1 || p.BlocksQuery("one.example.test") {
		t.Fatalf("zone removal got %d or left an active rule", removed)
	}
	if !p.BlocksQuery("one.sub.other.test") { t.Fatal("unrelated base rule was removed") }
	p2, _, err := ParseDomains(strings.NewReader("a.sub.other.test\nunrelated.test\n"),10,1)
	if err != nil { t.Fatal(err) }
	if removed := p2.PruneCovered(p); removed != 1 || p2.BlocksQuery("a.sub.other.test") || !p2.BlocksQuery("unrelated.test") {
		t.Fatalf("compact-to-compact prune removed=%d", removed)
	}
}

func TestCompactBaseRetainedMemory(t *testing.T) {
	const n=240000
	var source strings.Builder
	source.Grow(n*26)
	for i:=0;i<n;i++ {
		fmt.Fprintf(&source,"ads-%06d.zone-%02d.test\n",i,i%99)
	}
	input := source.String()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	p, count, err := ParseDomains(strings.NewReader(input),n,n)
	if err != nil || count != n { t.Fatalf("parse n=%d err=%v",count,err) }
	runtime.GC()
	runtime.ReadMemStats(&after)
	for _,i := range []int{0,1,100,99999,239999} {
		q:=fmt.Sprintf("child.ads-%06d.zone-%02d.test.",i,i%99)
		if !p.BlocksQuery(q) {t.Fatalf("missing %s",q)}
	}
	t.Logf("BASE_MEMORY entries=%d retained_bytes=%d retained_objects=%d",count,int64(after.HeapAlloc)-int64(before.HeapAlloc),int64(after.HeapObjects)-int64(before.HeapObjects))
	runtime.KeepAlive(p)
	runtime.KeepAlive(input)
}

func TestCompactBaseFullUniverse(t *testing.T) {
	const n = 240000
	var source strings.Builder
	source.Grow(n*26)
	for i:=0;i<n;i++ { fmt.Fprintf(&source,"ads-%06d.zone-%02d.test\n",i,i%99) }
	p,count,err:=ParseDomains(strings.NewReader(source.String()),n,n)
	if err!=nil || count!=n { t.Fatalf("parse n=%d err=%v", count,err) }
	for i:=0;i<n;i++ {
		name:=fmt.Sprintf("ads-%06d.zone-%02d.test",i,i%99)
		if !p.BlocksQuery(name) || !p.BlocksQuery("child."+strings.ToUpper(name)+".") || p.BlocksQuery("not-"+name) {
			t.Fatalf("parity failed for %s", name)
		}
	}
	t.Logf("BASE_PARITY checks=%d entries=%d",3*n,n)
}

func TestCompactBaseLimits(t *testing.T) {
	for _,tc:=range []struct{name,input string; max,min int}{
		{"capacity","a.test\nb.test\n",1,1},
		{"incomplete","a.test\n",3,2},
		{"invalid","bad name.test\n",10,1},
		{"oversized-token",strings.Repeat("x",1024)+".test\n",10,1},
	} {
		t.Run(tc.name,func(t *testing.T){
			p,_,err:=ParseDomains(strings.NewReader(tc.input),tc.max,tc.min)
			if err==nil||p!=nil{t.Fatal("invalid/incomplete source accepted")}
		})
	}
}
