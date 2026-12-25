package main

import (
	"context"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
	"net/netip"
	"os"
	"strings"
	"testing"
	"time"
)

// Metrics receipts deliberately require a private, owned tmpfs. The ordinary
// Go tempfile directory can be a disk filesystem on a GitHub runner.
func metricsTestDir(t *testing.T) string {
	t.Helper()
	for _, base := range []string{os.TempDir(), "/dev/shm", "/run/shm", "/tmp"} {
		var st unix.Statfs_t
		if unix.Statfs(base, &st) != nil || st.Type != unix.TMPFS_MAGIC {
			continue
		}
		dir, err := os.MkdirTemp(base, "vward-metrics-test-")
		if err != nil {
			continue
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
		return dir
	}
	t.Fatal("no writable tmpfs available for real metrics receipt test")
	return ""
}

func TestProductReport(t *testing.T) {
	dir := metricsTestDir(t)
	nonce, err := newReceiptToken()
	if err != nil {
		t.Fatal(err)
	}
	rules, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\n"))
	p, e := newProxyWithPolicySource(netip.MustParseAddr("127.0.0.2"), 0, []upstream.Upstream{&productAdUpstream{}}, []string{"example.test"}, "", func() *dnsfilter.Policy { return rules }, nil, nonce)
	if e != nil {
		t.Fatal(e)
	}
	ctx := context.Background()
	if e = p.Start(ctx); e != nil {
		t.Fatal(e)
	}
	defer p.Shutdown(ctx)
	ep := p.Addr(proxy.ProtoUDP).String()
	owner, e := publishReceipt(dir, ep, nonce)
	if e != nil {
		t.Fatal(e)
	}
	defer owner()
	if _, e = publishReceipt(dir, ep, nonce); e == nil {
		t.Fatal("second producer")
	}
	if _, _, e = (&dns.Client{Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeA), ep); e != nil {
		t.Fatal(e)
	}
	r, e := readReport(dir)
	if e != nil || r.Total != 1 || r.Blocked != 1 || r.UnknownTotal != 1 || r.UnknownBlocked != 1 || r.Identity != "unverified" || !r.Enabled {
		t.Fatal(r, e)
	}
	owner()
	if _, e = readReport(dir); e == nil {
		t.Fatal("stale receipt")
	}
}
