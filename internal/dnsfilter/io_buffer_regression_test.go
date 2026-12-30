package dnsfilter

import (
	"fmt"
	"io"
	"strings"
	"testing"
)

type measuredDomainReader struct {
	r        io.Reader
	calls, n int
}

func (r *measuredDomainReader) Read(b []byte) (int, error) {
	r.calls++
	n, e := r.r.Read(b)
	r.n += n
	return n, e
}
func TestDomainParserIOReadBudget(t *testing.T) {
	var b strings.Builder
	for i := 0; i < 20000; i++ {
		fmt.Fprintf(&b, "domain-%05d.example.test\n", i)
	}
	data := b.String()
	r := &measuredDomainReader{r: strings.NewReader(data)}
	p, n, e := ParseDomains(r, 20000, 20000)
	if e != nil || n != 20000 || !p.BlocksQuery("sub.domain-12345.example.test") || r.n != len(data) {
		t.Fatal(n, e, r.n, len(data))
	}
	t.Logf("bytes=%d underlying_reads=%d", r.n, r.calls)
	if r.calls > len(data)/(32*1024)+3 {
		t.Fatalf("too many underlying reads: %d", r.calls)
	}
}
