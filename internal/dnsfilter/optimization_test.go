package dnsfilter

import (
	"bufio"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net/netip"
	"os"
	"runtime"
	"strings"
	"testing"

	"github.com/miekg/dns"
)

var perfBool bool
var perfPolicy *Policy
var perfCount int

func oldValidName(s string) bool {
	if len(s) > 253 || !strings.Contains(s, ".") {
		return false
	}
	if _, err := netip.ParseAddr(s); err == nil {
		return false
	}
	for _, l := range strings.Split(s, ".") {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return false
			}
		}
	}
	return true
}

func TestValidNameNoAllocForHostname(t *testing.T) {
	if n := testing.AllocsPerRun(1000, func() { perfBool = ValidName("sub.example.net") }); n != 0 || !perfBool {
		t.Fatalf("valid hostname allocations=%v accepted=%v", n, perfBool)
	}
}

func TestValidNameParityPinnedAndRandom(t *testing.T) {
	count := 0
	check := func(s string) {
		t.Helper()
		if got, want := ValidName(s), oldValidName(s); got != want {
			t.Fatalf("%q got=%v want=%v", s, got, want)
		}
		count++
	}
	if file, err := os.Open("../../../vward-ads-fixture/pro.txt"); err == nil {
		defer file.Close()
		scanner := bufio.NewScanner(file)
		for scanner.Scan() {
			s := NormalizeName(strings.TrimSpace(scanner.Text()))
			check(s)
			if strings.Contains(s, "_") {
				check(strings.ReplaceAll(s, "_", "a"))
			}
		}
		if e := scanner.Err(); e != nil {
			t.Fatal(e)
		}
	} else if !os.IsNotExist(err) {
		t.Fatal(err)
	} else {
		t.Log("pinned Pro fixture unavailable; using synthetic corpus")
	}
	for _, s := range []string{"a.b", "a", ".a", "a.", "a..b", "-a.b", "a-.b", "0.0.0.0", "255.255.255.255", "1.2.3.4", "001.002.003.004", "1.2.3", "999.999.999.999", "1.2.3.4.5", "::ffff:192.0.2.1", "a.3", "3.4", "A.b", "a._b", "a.é", "a.\x00", strings.Repeat("a", 63) + ".b", strings.Repeat("a", 64) + ".b", strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 61), strings.Repeat(strings.Repeat("a", 63)+".", 3) + strings.Repeat("b", 62)} {
		check(s)
	}
	r := rand.New(rand.NewSource(114))
	alphabet := "abcdefghijklmnopqrstuvwxyz0123456789.-_A\x00\xff"
	for i := 0; i < 100000; i++ {
		n := r.Intn(260)
		x := make([]byte, n)
		for j := range x {
			x[j] = alphabet[r.Intn(len(alphabet))]
		}
		check(string(x))
	}
	for i := 0; i < 10000; i++ {
		n := r.Intn(50)
		x := make([]byte, n)
		for j := range x {
			x[j] = "0123456789."[r.Intn(11)]
		}
		check(string(x))
	}
	t.Logf("parity %d names", count)
}

func pinnedBytes(b *testing.B) string {
	b.Helper()
	x, e := os.ReadFile("../../../vward-ads-fixture/pro.txt")
	if e != nil {
		b.Fatal(e)
	}
	return string(x)
}

func BenchmarkParsePinnedPro(b *testing.B) {
	s := pinnedBytes(b)
	b.ReportAllocs()
	b.SetBytes(int64(len(s)))
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		p, n, e := ParseDomains(strings.NewReader(s), 260000, 10000)
		if e != nil || n != 241597 {
			b.Fatal(n, e)
		}
		perfPolicy, perfCount = p, n
	}
}
func BenchmarkValidName(b *testing.B) {
	names := []string{"sub.example.net", "googleads.g.doubleclick.net", "www.youtube.com", "1.2.3.4", "a.1", "bad..host", "foo-bar.test"}
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		perfBool = ValidName(names[i%len(names)])
	}
}
func BenchmarkProDecision(b *testing.B) {
	s := pinnedBytes(b)
	p, n, e := ParseDomains(strings.NewReader(s), 260000, 10000)
	if e != nil || n != 241597 {
		b.Fatal(n, e)
	}
	p.ExcludeZone("honor.com", "hihonor.com")
	names := []string{"www.youtube.com.", "yandex.ru.", "googleads.g.doubleclick.net.", "www.example.com.", "deep.sub.example.com.", "ApM.YuN.HiHoNoR.CoM.", "x.googleads.g.doubleclick.net."}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		perfBool = p.BlocksQuery(names[i%len(names)])
	}
	runtime.KeepAlive(p)
}
func BenchmarkProAnswerOrdinary(b *testing.B) {
	s := pinnedBytes(b)
	p, n, e := ParseDomains(strings.NewReader(s), 260000, 10000)
	if e != nil || n != 241597 {
		b.Fatal(n, e)
	}
	p.ExcludeZone("honor.com", "hihonor.com")
	q := new(dns.Msg).SetQuestion("www.example.com.", dns.TypeA)
	a := new(dns.Msg).SetReply(q)
	rr, e := dns.NewRR("www.example.com. 180 IN A 192.0.2.1")
	if e != nil {
		b.Fatal(e)
	}
	a.Answer = []dns.RR{rr}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		perfBool = p.BlocksAnswer("www.example.com.", a)
	}
	runtime.KeepAlive(p)
}
func BenchmarkProAnswerAlias(b *testing.B) {
	s := pinnedBytes(b)
	p, n, e := ParseDomains(strings.NewReader(s), 260000, 10000)
	if e != nil || n != 241597 {
		b.Fatal(n, e)
	}
	p.ExcludeZone("honor.com", "hihonor.com")
	q := new(dns.Msg).SetQuestion("www.example.com.", dns.TypeA)
	a := new(dns.Msg).SetReply(q)
	for _, v := range []string{"www.example.com. 180 IN CNAME alias.example.com.", "alias.example.com. 180 IN CNAME googleads.g.doubleclick.net."} {
		rr, e := dns.NewRR(v)
		if e != nil {
			b.Fatal(e)
		}
		a.Answer = append(a.Answer, rr)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		perfBool = p.BlocksAnswer("www.example.com.", a)
	}
	runtime.KeepAlive(p)
}
func TestPinnedHeap(t *testing.T) {
	if runtime.GOARCH != "amd64" {
		t.Skip("memory budget based on amd64 measurement")
	}
	f, err := os.Open("../../../vward-ads-fixture/pro.txt")
	if os.IsNotExist(err) {
		t.Skip("pinned Pro fixture unavailable")
	}
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	p, n, e := ParseDomains(f, 260000, 10000)
	if e != nil || n != 241597 {
		t.Fatal(n, e)
	}
	p.ExcludeZone("honor.com", "hihonor.com")
	runtime.GC()
	runtime.ReadMemStats(&after)
	t.Logf("241597 name policy retained heap_delta=%d total_alloc_delta=%d objects_delta=%d", int64(after.HeapAlloc)-int64(before.HeapAlloc), after.TotalAlloc-before.TotalAlloc, int64(after.HeapObjects)-int64(before.HeapObjects))
	runtime.KeepAlive(p)
}

func oldBlocksAnswer(p *Policy, q string, msg *dns.Msg) bool {
	if p == nil || msg == nil || msg.Rcode != dns.RcodeSuccess || p.decision(q) == allow {
		return false
	}
	aliases := make(map[string][]string)
	for _, rr := range msg.Answer {
		if rr.Header().Class != dns.ClassINET {
			continue
		}
		var target string
		switch v := rr.(type) {
		case *dns.CNAME:
			target = v.Target
		case *dns.SVCB:
			if len(msg.Question) == 1 && msg.Question[0].Qtype == dns.TypeSVCB && v.Priority == 0 {
				target = v.Target
			}
		case *dns.HTTPS:
			if len(msg.Question) == 1 && msg.Question[0].Qtype == dns.TypeHTTPS && v.Priority == 0 {
				target = v.Target
			}
		}
		if target != "" && target != "." {
			name := NormalizeName(rr.Header().Name)
			aliases[name] = append(aliases[name], NormalizeName(target))
		}
	}
	visited := map[string]bool{NormalizeName(q): true}
	queue := []string{NormalizeName(q)}
	for len(queue) != 0 {
		name := queue[0]
		queue = queue[1:]
		for _, dest := range aliases[name] {
			if visited[dest] {
				continue
			}
			visited[dest] = true
			if p.BlocksQuery(dest) {
				return true
			}
			queue = append(queue, dest)
		}
	}
	return false
}

func TestSingleAliasNoAllocation(t *testing.T) {
	p, _, e := ParseDomains(strings.NewReader("tracker.example.net\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	q := new(dns.Msg).SetQuestion("a.example.net.", dns.TypeA)
	a := new(dns.Msg).SetReply(q)
	rr, e := dns.NewRR("a.example.net. 60 IN CNAME tracker.example.net.")
	if e != nil {
		t.Fatal(e)
	}
	a.Answer = []dns.RR{rr}
	if n := testing.AllocsPerRun(1000, func() { perfBool = p.BlocksAnswer("a.example.net.", a) }); n != 0 || !perfBool {
		t.Fatalf("one alias allocs=%v blocked=%t", n, perfBool)
	}
}

func TestAliasGraphParity(t *testing.T) {
	base, _, err := ParseDomains(strings.NewReader("tracker.test\nblock.test\n"), 10, 1)
	if err != nil {
		t.Fatal(err)
	}
	mixed, err := Parse(strings.NewReader("block suffix tracker.test\nallow exact a.tracker.test\nblock exact b.test\nallow suffix exempt.test\nblock suffix exempt.test\n"))
	if err == nil || mixed != nil {
		t.Fatal("conflicting test rules accepted")
	}
	mixed, err = Parse(strings.NewReader("block suffix tracker.test\nallow exact a.tracker.test\nblock exact b.test\nallow suffix exempt.test\nblock suffix extra.exempt.test\n"))
	if err != nil {
		t.Fatal(err)
	}
	policies := []*Policy{nil, base, mixed}
	names := []string{"a.test.", "b.test.", "Tracker.TEST.", "a.tracker.test.", "b.tracker.test.", "exempt.test.", "extra.exempt.test.", "c.test.", ".", "", "a.test.."}
	r := rand.New(rand.NewSource(11405))
	checks := 0
	for i := 0; i < 20000; i++ {
		qname := names[r.Intn(len(names))]
		qtype := []uint16{dns.TypeA, dns.TypeAAAA, dns.TypeHTTPS, dns.TypeSVCB}[r.Intn(4)]
		msg := new(dns.Msg)
		msg.Question = []dns.Question{{Name: qname, Qtype: qtype, Qclass: dns.ClassINET}}
		if r.Intn(5) == 0 {
			msg.Rcode = dns.RcodeNameError
		}
		if r.Intn(9) == 0 {
			msg.Question = nil
		}
		for j := r.Intn(12); j > 0; j-- {
			owner, target := names[r.Intn(len(names))], names[r.Intn(len(names))]
			class := uint16(dns.ClassINET)
			if r.Intn(7) == 0 {
				class = dns.ClassCHAOS
			}
			hdr := dns.RR_Header{Name: owner, Class: class, Ttl: 60}
			var rr dns.RR
			switch r.Intn(4) {
			case 0:
				hdr.Rrtype = dns.TypeCNAME
				rr = &dns.CNAME{Hdr: hdr, Target: target}
			case 1:
				hdr.Rrtype = dns.TypeSVCB
				rr = &dns.SVCB{Hdr: hdr, Priority: uint16(r.Intn(2)), Target: target}
			case 2:
				hdr.Rrtype = dns.TypeHTTPS
				rr = &dns.HTTPS{SVCB: dns.SVCB{Hdr: hdr, Priority: uint16(r.Intn(2)), Target: target}}
			default:
				hdr.Rrtype = dns.TypeA
				rr = &dns.A{Hdr: hdr}
			}
			msg.Answer = append(msg.Answer, rr)
		}
		for _, p := range policies {
			got, want := p.BlocksAnswer(qname, msg), oldBlocksAnswer(p, qname, msg)
			if got != want {
				t.Fatalf("case=%d q=%q type=%d got=%t want=%t msg=%v", i, qname, qtype, got, want, msg)
			}
			checks++
		}
	}
	t.Logf("alias graph parity %d decisions", checks)
}

func BenchmarkProAnswerSingleAlias(b *testing.B) {
	s := pinnedBytes(b)
	p, n, e := ParseDomains(strings.NewReader(s), 260000, 10000)
	if e != nil || n != 241597 {
		b.Fatal(n, e)
	}
	q := new(dns.Msg).SetQuestion("www.example.com.", dns.TypeA)
	a := new(dns.Msg).SetReply(q)
	rr, e := dns.NewRR("www.example.com. 180 IN CNAME googleads.g.doubleclick.net.")
	if e != nil {
		b.Fatal(e)
	}
	a.Answer = []dns.RR{rr}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		perfBool = p.BlocksAnswer("www.example.com.", a)
	}
	runtime.KeepAlive(p)
}

func TestDomainParserAllocationBudget(t *testing.T) {
	var source strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&source, "domain-%05d.example.test\n", i)
	}
	data := source.String()
	var e error
	n := testing.AllocsPerRun(1, func() { perfPolicy, perfCount, e = ParseDomains(strings.NewReader(data), 20000, 20000) })
	if e != nil || perfCount != 20000 {
		t.Fatal(perfCount, e)
	}
	runtime.KeepAlive(perfPolicy)
	perfPolicy = nil
	if n > 5000 {
		t.Fatalf("20k domains allocated %.0f objects, expected bounded chunks (<5000)", n)
	}
	t.Logf("20k domains allocated %.0f objects", n)
}

func oldParseDomains(r io.Reader, max, min int) (*Policy, int, error) {
	p := &Policy{exact: make(map[string]int), suffix: make(map[string]int)}
	limit := &io.LimitedReader{R: r, N: MaxRuleBytes + 1}
	scan := bufio.NewScanner(limit)
	scan.Buffer(make([]byte, 1024), 1024)
	for scan.Scan() {
		name := NormalizeName(strings.TrimSpace(scan.Text()))
		if name == "" || strings.HasPrefix(name, "#") || strings.HasPrefix(name, "!") {
			continue
		}
		if !oldValidName(name) && !oldValidName(strings.ReplaceAll(name, "_", "a")) {
			return nil, 0, errors.New("invalid domain list line")
		}
		p.suffix[name] = block
		if len(p.suffix) > max {
			return nil, 0, errors.New("domain list exceeds device capacity")
		}
	}
	if e := scan.Err(); e != nil {
		return nil, 0, e
	}
	if limit.N == 0 || len(p.suffix) < min {
		return nil, 0, errors.New("incomplete domain list")
	}
	return p, len(p.suffix), nil
}

type perfErrorReader struct{}

func (perfErrorReader) Read([]byte) (int, error) { return 0, errors.New("fixture read failure") }

func TestDomainParserChunkParity(t *testing.T) {
	longComment := func(n int) string { return "#" + strings.Repeat("q", n-1) + "\n" }
	var big strings.Builder
	for i := 0; i < 7000; i++ {
		fmt.Fprintf(&big, "domain-%05d.example.test\n", i)
		if i%17 == 0 {
			big.WriteString("# notes\r\n! comment\n\nDOMAIN-00000.EXAMPLE.TEST.\n")
		}
	}
	input := big.String()
	cases := []struct {
		name, data string
		max, min   int
		broken     bool
	}{
		{"empty", "", 10, 0, false}, {"empty_min", "\n# comment\r\n! ignore\n", 10, 1, false},
		{"normalize", "  Foo.Example.Test.\r\n\tfoo.example.test\n ! ignore\n# comment\nfoo_bar.test\n\u00a0bar.test\u2003\nlast.test", 10, 4, false},
		{"invalid", "ok.test\nno..bad\n", 10, 1, false}, {"invalid_utf8", "ok.test\n\xffbad.test\n", 10, 1, false},
		{"IP", "ok.test\n192.0.2.1\n", 10, 1, false}, {"numeric_domain", "001.002.003.004\n", 10, 1, false},
		{"duplicate", "foo.test\nFOO.TEST.\n", 1, 1, false}, {"too_many", "one.test\ntwo.test\n", 1, 1, false},
		{"too_few", "one.test\n", 10, 2, false}, {"chunk_boundary", input, 7000, 7000, false}, {"chunk_invalid", input + "invalid\n", 7000, 1, false},
		{"chunk_too_many", input + "extra.test\n", 7000, 1, false}, {"comment_1022", longComment(1022) + "ok.test", 10, 1, false}, {"comment_1023", longComment(1023) + "ok.test", 10, 1, false}, {"comment_1024", longComment(1024) + "ok.test", 10, 1, false}, {"comment_1025", longComment(1025) + "ok.test", 10, 1, false},
		{"max_size", strings.Repeat(longComment(1023), 16384) + "ok.test\n", 10, 1, false},
		{"read_error", input, 7000, 1, true}, {"read_error_after_invalid", input + "invalid\n", 7000, 1, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			reader := func() io.Reader {
				var r io.Reader = strings.NewReader(tc.data)
				if tc.broken {
					r = io.MultiReader(r, perfErrorReader{})
				}
				return r
			}
			got, n, e := ParseDomains(reader(), tc.max, tc.min)
			want, m, oldErr := oldParseDomains(reader(), tc.max, tc.min)
			if n != m || fmt.Sprint(e) != fmt.Sprint(oldErr) {
				t.Fatalf("count/err got=%d/%v want=%d/%v", n, e, m, oldErr)
			}
			if e != nil && got != nil {
				t.Fatal("failed parser returned partial policy")
			}
			if e == nil {
				if len(got.suffix) != len(want.suffix) {
					t.Fatal("length mismatch")
				}
				for key, val := range want.suffix {
					if got.suffix[key] != val || !got.BlocksQuery("sub."+key) {
						t.Fatal(key)
					}
				}
			}
		})
	}
}

func TestPinnedProParserExactParity(t *testing.T) {
	raw, e := os.ReadFile("../../../vward-ads-fixture/pro.txt")
	if os.IsNotExist(e) {
		t.Skip("pinned Pro fixture unavailable")
	}
	if e != nil {
		t.Fatal(e)
	}
	text := string(raw)
	got, n, e := ParseDomains(strings.NewReader(text), 260000, 10000)
	if e != nil || n != 241597 {
		t.Fatal(n, e)
	}
	want, m, e := oldParseDomains(strings.NewReader(text), 260000, 10000)
	if e != nil || m != n {
		t.Fatal(m, e)
	}
	verify := func(stage string) {
		t.Helper()
		if len(got.suffix) != len(want.suffix) {
			t.Fatalf("%s size differs", stage)
		}
		for key, val := range want.suffix {
			if got.suffix[key] != val || got.BlocksQuery(key) != want.BlocksQuery(key) || got.BlocksQuery("sub."+key) != want.BlocksQuery("sub."+key) {
				t.Fatalf("%s mismatch on %q", stage, key)
			}
		}
	}
	verify("before")
	a, b := got.ExcludeZone("honor.com", "hihonor.com"), want.ExcludeZone("honor.com", "hihonor.com")
	if a != b || a < 1 {
		t.Fatal(a, b)
	}
	verify("after")
	t.Logf("identical %d pinned keys, %d HONOR zone removals, every remaining key/subdomain match", n, a)
}

func BenchmarkPinnedParseCompare(b *testing.B) {
	raw := pinnedBytes(b)
	for _, tc := range []struct {
		name  string
		parse func(io.Reader, int, int) (*Policy, int, error)
	}{{"baseline", oldParseDomains}, {"candidate", ParseDomains}} {
		b.Run(tc.name, func(b *testing.B) {
			b.ReportAllocs()
			b.SetBytes(int64(len(raw)))
			for i := 0; i < b.N; i++ {
				p, n, e := tc.parse(strings.NewReader(raw), 260000, 10000)
				if e != nil || n != 241597 {
					b.Fatal(n, e)
				}
				perfPolicy, perfCount = p, n
			}
			perfPolicy = nil
		})
	}
}

func BenchmarkAliasCompare(b *testing.B) {
	s := pinnedBytes(b)
	p, n, e := ParseDomains(strings.NewReader(s), 260000, 10000)
	if e != nil || n != 241597 {
		b.Fatal(n, e)
	}
	for _, tc := range []struct {
		name string
		rr   []string
	}{{"direct", []string{"www.example.com. 180 IN A 192.0.2.1"}}, {"one", []string{"www.example.com. 180 IN CNAME googleads.g.doubleclick.net."}}, {"chain", []string{"www.example.com. 180 IN CNAME alias.example.com.", "alias.example.com. 180 IN CNAME googleads.g.doubleclick.net."}}} {
		q := new(dns.Msg).SetQuestion("www.example.com.", dns.TypeA)
		a := new(dns.Msg).SetReply(q)
		for _, v := range tc.rr {
			rr, e := dns.NewRR(v)
			if e != nil {
				b.Fatal(e)
			}
			a.Answer = append(a.Answer, rr)
		}
		b.Run(tc.name+"/baseline", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				perfBool = oldBlocksAnswer(p, "www.example.com.", a)
			}
		})
		b.Run(tc.name+"/candidate", func(b *testing.B) {
			b.ReportAllocs()
			for i := 0; i < b.N; i++ {
				perfBool = p.BlocksAnswer("www.example.com.", a)
			}
		})
	}
	runtime.KeepAlive(p)
}

func TestDomainParserSparseBatchRetainedHeap(t *testing.T) {
	// One unique name per ~32 KiB of repeated names must not retain entire
	// input through a single substring. Source itself is held before baseline.
	var source strings.Builder
	for i := 0; i < 300; i++ {
		fmt.Fprintf(&source, "unique-%03d.example.test\n", i)
		source.WriteString(strings.Repeat("duplicate.example.test\n", 1400))
	}
	raw := source.String()
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	p, n, e := ParseDomains(strings.NewReader(raw), 1000, 301)
	if e != nil || n != 301 {
		t.Fatal(n, e)
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	delta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	t.Logf("duplicate-heavy source=%d bytes unique=%d retained heap delta=%d bytes", len(raw), n, delta)
	if delta > 1024*1024 {
		t.Fatalf("sparse accepted keys retained disproportionate heap: %d bytes", delta)
	}
	if !p.BlocksQuery("unique-000.example.test.") || !p.BlocksQuery("unique-299.example.test.") || !p.BlocksQuery("sub.duplicate.example.test.") {
		t.Fatal("lost accepted key")
	}
	runtime.KeepAlive(p)
	runtime.KeepAlive(raw)
}

func TestMultiAliasAllocationBudget(t *testing.T) {
	p, _, e := ParseDomains(strings.NewReader("tracker.example.net\n"), 10, 1)
	if e != nil {
		t.Fatal(e)
	}
	q := new(dns.Msg).SetQuestion("a.example.net.", dns.TypeA)
	a := new(dns.Msg).SetReply(q)
	for _, v := range []string{"a.example.net. 60 IN CNAME b.example.net.", "b.example.net. 60 IN CNAME tracker.example.net."} {
		rr, e := dns.NewRR(v)
		if e != nil {
			t.Fatal(e)
		}
		a.Answer = append(a.Answer, rr)
	}
	no := testing.AllocsPerRun(1000, func() { perfBool = oldBlocksAnswer(p, "a.example.net.", a) })
	nn := testing.AllocsPerRun(1000, func() { perfBool = p.BlocksAnswer("a.example.net.", a) })
	if nn > no || !perfBool {
		t.Fatalf("multi alias allocations: old=%v new=%v blocked=%t", no, nn, perfBool)
	}
}

func TestFailedDomainParserReleasesBatches(t *testing.T) {
	var source strings.Builder
	for i := 0; i < 50000; i++ {
		fmt.Fprintf(&source, "domain-%05d.example.test\n", i)
	}
	// Each invalid case arrives after many valid retained batches. The old
	// and new API must return nil, not a partially accepted policy.
	raw := source.String()
	invalid := []string{raw + "invalid\n", raw + "#" + strings.Repeat("q", 1025) + "\n", raw + "extra.example.test\n"}
	runtime.GC()
	var before, after runtime.MemStats
	runtime.ReadMemStats(&before)
	for i := 0; i < 3; i++ {
		for j, s := range invalid {
			p, n, e := ParseDomains(strings.NewReader(s), 50000, 1)
			if e == nil || p != nil || n != 0 {
				t.Fatalf("case=%d p=%v count=%d error=%v", j, p, n, e)
			}
		}
	}
	runtime.GC()
	runtime.ReadMemStats(&after)
	delta := int64(after.HeapAlloc) - int64(before.HeapAlloc)
	if delta > 1024*1024 {
		t.Fatalf("failed parse retained excess heap: %d bytes", delta)
	}
	t.Logf("9 late failure cases retained %d bytes", delta)
	runtime.KeepAlive(invalid)
}
