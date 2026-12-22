package main

import (
	"context"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
)

func TestProductFilterConfiguration(t *testing.T) {
	if err := run([]string{"filter-capability"}); err != nil {
		t.Errorf("packaged resolver cannot describe built-in filter: %v", err)
	}
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	rules := filepath.Join(dir, "rules")
	write := func(raw string, mode os.FileMode) {
		t.Helper()
		if err := os.WriteFile(rules, []byte(raw), 0600); err != nil {
			t.Fatal(err)
		}
		if err := os.Chmod(rules, mode); err != nil {
			t.Fatal(err)
		}
	}
	valid := "block suffix ads.example.test\nallow exact safe.ads.example.test\n"
	check := func(path string) error { return run([]string{"filter-check", "-filter-rules", path}) }
	write(valid, 0600)
	if err := check(rules); err != nil {
		t.Errorf("valid private rules rejected: %v", err)
	}
	if err := run([]string{"serve", "-tunnel", "lo", "-port", "16553", "-filter-rules", rules}); err == nil ||
		(!strings.Contains(err.Error(), "not a point-to-point tunnel") && !strings.Contains(err.Error(), "operation not permitted")) {
		t.Errorf("existing tunnel admission bypassed or option not recognized: %v", err)
	}
	if err := run([]string{"serve", "-tunnel", "lo", "-port", "16553", "-filter-rules", ""}); err == nil || err != invalidFilterInput {
		t.Errorf("explicit empty rules must fail, not act like absent option: %v", err)
	}
	if err := run([]string{"probe", "-filter-rules", rules}); err == nil || !strings.Contains(err.Error(), "only for serve or filter-check") {
		t.Errorf("filter option not rejected before probe: %v", err)
	}
	for i, bad := range []struct {
		raw  string
		mode os.FileMode
	}{
		{"block regex ads.example.test\n", 0600}, {valid + "allow suffix ads.example.test\n", 0600},
		{valid, 0644}, {strings.Repeat("# ok\n", 430000), 0600},
	} {
		write(bad.raw, bad.mode)
		if err := check(rules); err == nil {
			t.Errorf("unsafe rules %d admitted", i)
		}
	}
	write(valid, 0600)
	link := filepath.Join(dir, "link")
	if err := os.Symlink(rules, link); err != nil {
		t.Fatal(err)
	}
	for _, bad := range []string{link, "relative", dir} {
		if err := check(bad); err == nil {
			t.Errorf("unsafe rules input accepted: %s", bad)
		}
	}
	if err := os.Chmod(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := check(rules); err == nil {
		t.Error("nonprivate directory accepted")
	}
}

type productAdUpstream struct{ calls atomic.Int32 }

func (*productAdUpstream) Address() string { return "test-ad-source" }
func (*productAdUpstream) Close() error    { return nil }
func (u *productAdUpstream) Exchange(q *dns.Msg) (*dns.Msg, error) {
	u.calls.Add(1)
	reply := new(dns.Msg).SetReply(q)
	name := strings.ToLower(q.Question[0].Name)
	if name == "alias.example.test." || name == "safe.ads.example.test." {
		rr, _ := dns.NewRR(name + " 0 IN CNAME track.ads.example.test.")
		reply.Answer = append(reply.Answer, rr)
	}
	if q.Question[0].Qtype == dns.TypeA {
		reply.Answer = append(reply.Answer, &dns.A{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeA, Class: dns.ClassINET}, A: net.IPv4(192, 0, 2, 1)})
	} else {
		reply.Answer = append(reply.Answer, &dns.AAAA{Hdr: dns.RR_Header{Name: q.Question[0].Name, Rrtype: dns.TypeAAAA, Class: dns.ClassINET}, AAAA: net.ParseIP("2001:db8::1")})
	}
	return reply, nil
}

func TestProductFilterOnScopedResolver(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "private")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	rules := filepath.Join(dir, "rules")
	if err := os.WriteFile(rules, []byte("block suffix ads.example.test\nallow exact safe.ads.example.test\nblock exact outside.test\n"), 0600); err != nil {
		t.Fatal(err)
	}
	up := &productAdUpstream{}
	cfg, err := loadProductFilter(rules)
	if err != nil {
		t.Fatal(err)
	}
	address := netip.MustParseAddr("127.0.0.2")
	ctx := context.Background()
	for _, enabled := range []bool{false, true} {
		opt := cfg
		if !enabled {
			opt = nil
		}
		p, err := newProxyWithFilter(address, 0, []upstream.Upstream{up}, []string{"example.test"}, "", opt)
		if err != nil {
			t.Fatal(err)
		}
		if err = p.Start(ctx); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = p.Shutdown(ctx) })
		for _, mode := range []proxy.Proto{proxy.ProtoUDP, proxy.ProtoTCP} {
			client := &dns.Client{Net: string(mode), Timeout: time.Second}
			ep := p.Addr(mode).String()
			for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
				for _, row := range []struct {
					name                                 string
					defaultRcode, enabledRcode, upstream int
				}{
					{"ads.example.test.", 0, 3, 0}, {"alias.example.test.", 0, 3, 1},
					{"safe.ads.example.test.", 0, 0, 1}, {"plain.example.test.", 0, 0, 1}, {"outside.test.", 5, 5, 0},
				} {
					want, reaches := row.defaultRcode, row.upstream
					if enabled {
						want = row.enabledRcode
					} else if want == 0 {
						reaches = 1
					}
					before := up.calls.Load()
					resp, _, e := client.Exchange(new(dns.Msg).SetQuestion(row.name, qt), ep)
					if e != nil || resp == nil || resp.Rcode != want || int(up.calls.Load()-before) != reaches || (want != dns.RcodeSuccess && len(resp.Answer) != 0) {
						t.Fatalf("filter=%v %s type=%d %s: r=%v err=%v upstream=%d/%d", enabled, mode, qt, row.name, resp, e, up.calls.Load()-before, reaches)
					}
				}
			}
		}
		ep := p.Addr(proxy.ProtoUDP).String()
		health, _, e := (&dns.Client{Timeout: time.Second}).Exchange(new(dns.Msg).SetQuestion(healthName, dns.TypeTXT), ep)
		if e != nil || health == nil || len(health.Answer) != 1 {
			t.Fatalf("lost existing health: %v %v", health, e)
		}
		other := &dns.Client{Timeout: time.Second, Dialer: &net.Dialer{LocalAddr: &net.UDPAddr{IP: net.IPv4(127, 0, 0, 3)}}}
		resp, _, e := other.Exchange(new(dns.Msg).SetQuestion("ads.example.test.", dns.TypeA), ep)
		if e != nil || resp == nil || resp.Rcode != dns.RcodeRefused {
			t.Fatalf("peer restriction changed: %v %v", resp, e)
		}
	}
}
