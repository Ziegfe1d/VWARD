package main

import (
	"context"
	"crypto/sha256"
	"fmt"
	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dnsfilter"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
	"github.com/miekg/dns"
	"net/netip"
	"os"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"testing"
	"time"
)

// Operator-supplied public fixtures ONLY. Each memory tier is a fresh host
// process; these are synthetic admission ceilings, not measured router RAM.
func TestExternalFilterSnapshotLab(t *testing.T) {
	dir := os.Getenv("VWARD_PUBLIC_FILTER_FIXTURES")
	if dir == "" {
		t.Skip("external fixture lab is opt-in")
	}
	tier, _ := strconv.Atoi(os.Getenv("VWARD_FILTER_TIER_MIB"))
	b := filterpack.Budget{RAMMiB: tier, Available: uint64(tier) << 20, FreeDisk: 100 << 20}
	configs := []struct{ id, file, pin, day string }{{"hagezi-light", "light.txt", "448f3cec8af45f002aadf4c17e5c8912de347833a50b7cf41b5024d97e094bc4", "2026-12-22"}, {"native.oppo-realme", "realme.txt", "2440767ec3a68cae336b88bde98e0dc44270e8f41739d9d685befa3c52f663e4", "2026-12-18"}}
	representative := os.Getenv("VWARD_FILTER_REPRESENTATIVE") == "1"
	if representative {
		switch tier {
		case 128:
			configs[0] = struct{ id, file, pin, day string }{"peter-lowe", "peter-lowe.txt", "09b90b2b2028153901d697ca39a9434ef70df0222e8001cc7c13440bfed2c36f", "2026-12-18"}
		case 512:
			configs[0] = struct{ id, file, pin, day string }{"hagezi-normal", "normal.txt", "f9db018f135530dc8e60dbbfce7ced860827a722bb507d92f0ebd64f8eca8269", "2026-12-22"}
		case 1024:
			configs[0] = struct{ id, file, pin, day string }{"hagezi-pro", "pro.txt", "6e478009216060cf866c5da3986967ee5bafd361abdeb2f5da4c3bbb3c59e375", "2026-12-22"}
		}
	}

	prepare := func() ([]byte, error) {
		var feeds []filterpack.Feed
		for _, c := range configs {
			f, e := os.Open(dir + "/" + c.file)
			if e != nil {
				t.Fatal(e)
			}
			defer f.Close()
			st, e := f.Stat()
			if e != nil {
				t.Fatal(e)
			}
			feeds = append(feeds, filterpack.Feed{Spec: filterpack.Spec{ID: c.id, Date: c.day, Bytes: int(st.Size()), SHA: c.pin}, Read: f})
		}
		return filterpack.Build(feeds, b)
	}
	start := time.Now()
	raw, e := prepare()
	if tier == 128 && !representative {
		if e == nil {
			t.Fatal("128 MiB policy accepted oversize large list")
		}
		t.Logf("tier=%d declined=%q", tier, e)
		return
	}
	if e != nil {
		t.Fatal(e)
	}
	buildTime := time.Since(start)
	store := t.TempDir()
	_ = os.Chmod(store, 0700)
	h, e := filterpack.Publish(store, "none", raw, b)
	if e != nil {
		t.Fatal(e)
	}
	p, source, e := filterpack.Load(store, b)
	if e != nil || source != "current" {
		t.Fatal(e, source)
	}
	// Keep two independent copies live during validation and check reproducibility.
	raw2, e := prepare()
	if e != nil || fmt.Sprintf("%x", sha256.Sum256(raw2)) != h {
		t.Fatal("non-reproducible compiled snapshot", e)
	}
	q, _, e := filterpack.Load(store, b)
	if e != nil {
		t.Fatal(e)
	}
	names := []string{"ads.example.test.", "good.example.test.", "alias.example.test.", "safe.ads.example.test."}
	// Verify all actual rows, not a sample; do not print domain names.
	for _, c := range configs {
		body, _ := os.ReadFile(dir + "/" + c.file)
		checked := 0
		for _, line := range strings.Split(string(body), "\n") {
			if c.id == "peter-lowe" {
				line = strings.TrimSpace(line)
				if line == "" || strings.HasPrefix(line, "#") {
					continue
				}
			} else if !strings.HasPrefix(line, "||") {
				continue
			}
			name := strings.TrimSuffix(strings.TrimPrefix(strings.TrimSpace(line), "||"), "^")
			if !p.Blocks(name) || c.id != "peter-lowe" && !p.Blocks("sub."+name) {
				t.Fatal("complete snapshot lookup failed")
			}
			if !strings.HasPrefix(c.id, "native.") && !p.Shared().Blocks(name) {
				t.Fatal("missing shared base row")
			}
			checked++
		}
		t.Logf("source=%s checked_all=%d", c.id, checked)
	}
	manual, _ := dnsfilter.Parse(strings.NewReader("block exact ads.example.test\nallow exact safe.ads.example.test"))
	opt := manual.WithExternal(p.Shared())
	ctx := context.Background()
	bench := func(label string, rules *dnsfilter.Policy) {
		u := &productAdUpstream{}
		s, e := newProxyWithFilter(netip.MustParseAddr("127.0.0.2"), 0, []upstream.Upstream{u}, []string{"example.test"}, "", rules)
		if e != nil {
			t.Fatal(e)
		}
		if e = s.Start(ctx); e != nil {
			t.Fatal(e)
		}
		defer s.Shutdown(ctx)
		c := &dns.Client{Timeout: time.Second}
		ep := s.Addr(proxy.ProtoUDP).String()
		t0 := time.Now()
		times := make([]int64, 1200)
		for i := range times {
			st := time.Now()
			resp, _, e := c.Exchange(new(dns.Msg).SetQuestion(names[i%len(names)], dns.TypeA), ep)
			if e != nil || resp == nil {
				t.Fatal(e)
			}
			if rules != nil && i%4 == 0 && resp.Rcode != dns.RcodeNameError {
				t.Fatal("missing local block")
			}
			times[i] = time.Since(st).Microseconds()
		}
		elapsed := time.Since(t0)
		sort.Slice(times, func(i, j int) bool { return times[i] < times[j] })
		t.Logf("tier=%d mode=%s loopback_udp_qps=%.0f p95_us=%d p99_us=%d", tier, label, 1200/elapsed.Seconds(), times[(len(times)*95+99)/100-1], times[(len(times)*99+99)/100-1])
	}
	bench("baseline", nil)
	bench("with_index", opt)
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	status, _ := os.ReadFile("/proc/self/status")
	for _, ln := range strings.Split(string(status), "\n") {
		if strings.HasPrefix(ln, "VmHWM:") {
			t.Logf("tier=%d rules=%d pack_bytes=%d build_ms=%d peak_rss=%s heap_live_bytes=%d", tier, p.Names(), len(raw), buildTime.Milliseconds(), strings.TrimSpace(strings.TrimPrefix(ln, "VmHWM:")), m.HeapAlloc)
		}
	}
	runtime.KeepAlive(q)
	runtime.KeepAlive(raw2)
	runtime.KeepAlive(p)
}
