package main

import (
	"context"
	"fmt"
	"math/rand"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const catFeed = "91.108.56.0/22\n91.108.4.0/22\n91.108.8.0/22\n91.108.16.0/22\n91.108.12.0/22\n149.154.160.0/20\n91.105.192.0/23\n91.108.20.0/22\n185.76.151.0/24\n2001:b28:f23d::/48\n2001:b28:f23f::/48\n2001:67c:4e8::/48\n2001:b28:f23c::/48\n2a0a:f280::/32\n"
const catBase = "interface OpkgTun0\n description Legacy existing\n ip address 198.18.0.1 255.255.255.252\n security-level public\n ip tcp adjust-mss pmtu\n up\n!\nobject-group fqdn Auto_Domains\n!\nobject-group fqdn Domain27\n description Telegram\n include telegram.org\n!\ndns-proxy\n route object-group Auto_Domains OpkgTun0 auto\n route object-group Domain27 OpkgTun0 auto\n!\n"

func TestIPCategoryOfficialFeed(t *testing.T) {
	f, e := parseIPCategoryFeed(catFeed)
	if e != nil || len(f.v4) != 9 || f.v6 != 5 {
		t.Fatalf("feed %+v %v", f, e)
	}
	for _, x := range []string{"", "garbage", catFeed + "0.0.0.0/0\n", catFeed + "192.168.0.0/16\n", catFeed + "100.64.0.0/16\n", catFeed + "203.0.113.0/24\n", catFeed + "91.108.56.0/23\n", catFeed + "91.108.56.1/22\n", strings.Repeat("x", 8193)} {
		if _, e := parseIPCategoryFeed(x); e == nil {
			t.Fatalf("accepted unsafe feed %q", x[:min(len(x), 90)])
		}
	}
}
func TestIPCategorySelection(t *testing.T) {
	cases := []struct {
		name, raw string
		want      bool
		hold      bool
	}{
		{"native active", catBase, true, false},
		{"name only", strings.Replace(catBase, "include telegram.org", "include unrelated.invalid", 1), false, false},
		{"provider", strings.Replace(catBase, "Domain27 OpkgTun0", "Domain27 ISP", 1), false, false},
		{"auto only", strings.Replace(strings.Replace(strings.Replace(catBase, "object-group fqdn Domain27\n description Telegram\n include telegram.org\n!\n", "", 1), "object-group fqdn Auto_Domains\n!", "object-group fqdn Auto_Domains\n include telegram.org\n!", 1), " route object-group Domain27 OpkgTun0 auto\n", "", 1), false, false},
		{"excluded", strings.Replace(catBase, "include telegram.org", "include telegram.org\n exclude t.me", 1), false, true},
		{"split route", catBase + "object-group fqdn Another\n include t.me\n!\ndns-proxy\n route object-group Another ISP auto\n!\n", false, true},
		{"scoped", catBase + "ip policy Private\n dns-proxy route object-group Domain27 ISP auto\n!\n", false, true},
		{"partial", strings.TrimSuffix(catBase, "!\n"), false, true},
		{"terminal", catBase + "\x1b[K", true, false},
		{"native header", "! $$$ Synthetic model metadata\n" + catBase, true, false},
		{"false marker", catBase + "! $$$ fake\n!\n", false, true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			s, e := parseIPCategorySnapshot(tc.raw, defaults())
			if (e != nil) != tc.hold || e == nil && s.active != tc.want {
				t.Fatalf("active=%v error=%v", s.active, e)
			}
		})
	}
}

type ipCatFixture struct {
	raw          string
	commands     []string
	fail, inject string
	failAfter    bool
}

func (f *ipCatFixture) call(ctx context.Context, cmd string) (string, error) {
	f.commands = append(f.commands, cmd)
	if cmd == "show running-config" {
		return f.raw + "\x1b[K", nil
	}
	if cmd == f.fail && !f.failAfter {
		return "", fmt.Errorf("synthetic fail")
	}
	if strings.HasPrefix(cmd, "ip route ") {
		f.raw += cmd + "\n!\n"
	}
	if strings.HasPrefix(cmd, "no ip route ") {
		target := strings.TrimPrefix(cmd, "no ") + " auto\n!\n"
		if !strings.Contains(f.raw, target) {
			return "", fmt.Errorf("not found")
		}
		f.raw = strings.Replace(f.raw, target, "", 1)
	}
	if f.inject != "" && (strings.HasPrefix(cmd, "ip route ") || strings.HasPrefix(cmd, "no ip route ")) {
		f.raw += f.inject
		f.inject = ""
	}
	if cmd == f.fail && f.failAfter {
		return "", fmt.Errorf("lost ack")
	}
	return "ok", nil
}
func (f *ipCatFixture) count(prefix string) int {
	n := 0
	for _, s := range f.commands {
		if strings.HasPrefix(s, prefix) {
			n++
		}
	}
	return n
}
func TestIPCategoryNativeLifecycle(t *testing.T) {
	c := defaults()
	f := &ipCatFixture{raw: catBase}
	feed, _ := parseIPCategoryFeed(catFeed)
	p := filepath.Join(t.TempDir(), "ip-owned.json")
	fetch := func(context.Context) (ipCategoryFeed, error) { return feed, nil }
	permit := func() bool { return true }
	// Existing user route may not be adopted/removed.
	manual := ipRouteLine(feed.v4[0], c.NativeTunnel)
	f.raw += manual + "\n!\n"
	r, e := syncIPCategory(context.Background(), c, p, f.call, fetch, permit, nil)
	if e != nil || r.added != 8 || r.external != 1 || f.count("system configuration save") != 1 {
		t.Fatalf("add %+v %v %v", r, e, f.commands)
	}
	s, e := readIPCategoryState(p, c.NativeTunnel)
	if e != nil || len(s.Owned) != 8 || s.Pending {
		t.Fatalf("state %+v %v", s, e)
	}
	f.commands = nil
	r, e = syncIPCategory(context.Background(), c, p, f.call, fetch, permit, nil)
	if e != nil || r.added != 0 || r.external != 1 || f.count("ip route ") != 0 || f.count("system configuration save") != 0 {
		t.Fatalf("repeat %+v %v %v", r, e, f.commands)
	}
	f.raw = strings.Replace(f.raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
	f.commands = nil
	r, e = syncIPCategory(context.Background(), c, p, f.call, fetch, permit, nil)
	if e != nil || r.removed != 8 || f.count("no ip route ") != 8 || !strings.Contains(f.raw, manual) || f.count("system configuration save") != 1 {
		t.Fatalf("remove %+v %v %v", r, e, f.commands)
	}
}
func TestIPCategoryHolds(t *testing.T) {
	c := defaults()
	feed, _ := parseIPCategoryFeed(catFeed)
	fetch := func(context.Context) (ipCategoryFeed, error) { return feed, nil }
	permit := func() bool { return true }
	for _, tc := range []struct {
		name, extra, fail, inject string
		after                     bool
		local                     []netip.Prefix
		wantPending               bool
	}{
		{"foreign-overlap", "ip route 91.108.56.0 255.255.255.0 ISP auto\n!\n", "", "", false, nil, false},
		{"foreign-same", "ip route 91.108.56.0 255.255.252.0 Wireguard0 auto\n!\n", "", "", false, nil, false},
		{"local-overlap", "", "", "", false, []netip.Prefix{netip.MustParsePrefix("91.108.56.2/32")}, false},
		{"lost-ack", "", ipRouteLine(feed.v4[0], c.NativeTunnel), "", true, nil, true},
		{"late-change", "", "", "ip route 203.0.113.0 255.255.255.0 ISP auto\n!\n", false, nil, true},
		{"save-fail", "", "system configuration save", "", false, nil, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "state")
			f := &ipCatFixture{raw: catBase + tc.extra, fail: tc.fail, failAfter: tc.after, inject: tc.inject}
			_, e := syncIPCategory(context.Background(), c, p, f.call, fetch, permit, tc.local)
			if e == nil {
				t.Fatal("false success")
			}
			s, se := readIPCategoryState(p, c.NativeTunnel)
			if se != nil || s.Pending != tc.wantPending || len(s.Owned) != 0 {
				t.Fatalf("state %+v %v", s, se)
			}
			if tc.wantPending {
				f.commands = nil
				_, e = syncIPCategory(context.Background(), c, p, f.call, fetch, permit, nil)
				if e == nil || f.count("ip route ") != 0 || f.count("system configuration save") != 0 {
					t.Fatal("unsafe retry")
				}
			}
			if !tc.wantPending && f.count("ip route ") != 0 {
				t.Fatal("wrote despite conflict")
			}
		})
	}
}

func TestIPCategoryManualNineAndSourceFailure(t *testing.T) {
	c := defaults()
	feed, _ := parseIPCategoryFeed(catFeed)
	f := &ipCatFixture{raw: catBase}
	for _, p := range feed.v4 {
		f.raw += ipRouteLine(p, c.NativeTunnel) + "\n!\n"
	}
	path := filepath.Join(t.TempDir(), "state")
	n := 0
	fetch := func(context.Context) (ipCategoryFeed, error) { n++; return feed, nil }
	r, e := syncIPCategory(context.Background(), c, path, f.call, fetch, func() bool { return true }, nil)
	if e != nil || r.external != 9 || r.owned != 0 || r.added != 0 || n != 1 || len(f.commands) != 1 {
		t.Fatalf("manual %+v %v %v", r, e, f.commands)
	}
	f.commands = nil
	_, e = syncIPCategory(context.Background(), c, path, f.call, func(context.Context) (ipCategoryFeed, error) { return ipCategoryFeed{}, fmt.Errorf("offline") }, func() bool { return true }, nil)
	if e == nil || len(f.commands) != 1 {
		t.Fatal("source failure mutated")
	}
	f.raw = strings.Replace(f.raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
	f.commands = nil
	r, e = syncIPCategory(context.Background(), c, path, f.call, fetch, func() bool { return true }, nil)
	if e != nil || r.removed != 0 || n != 1 || len(f.commands) != 1 {
		t.Fatalf("manual removal %+v %v", r, e)
	}
}
func TestIPCategoryWorkerCadence(t *testing.T) {
	now := time.Unix(1000, 0)
	var tick ipCategoryCadence
	if !tick.due(now) || tick.due(now.Add(time.Second)) || tick.due(now.Add(14*time.Minute)) {
		t.Fatal("cadence")
	}
	tick.changed(now.Add(30 * time.Second))
	if tick.due(now.Add(45*time.Second)) || !tick.due(now.Add(time.Minute)) {
		t.Fatal("event cooldown")
	}
	if tick.due(now.Add(2*time.Minute)) || !tick.due(now.Add(16*time.Minute)) {
		t.Fatal("periodic cadence")
	}
}

func TestIPCategoryPartialAutoAndCorruptReceipt(t *testing.T) {
	c := defaults()
	base := strings.Replace(strings.Replace(catBase, "object-group fqdn Auto_Domains\n!\n", "", 1), " route object-group Auto_Domains OpkgTun0 auto\n", "", 1)
	if _, e := parseIPCategorySnapshot(base, c); e == nil {
		t.Fatal("missing reserved Auto accepted")
	}
	p := filepath.Join(t.TempDir(), "state")
	for _, raw := range []string{
		`{"Schema":1,"Tunnel":"OpkgTun0","Owned":[],"Pending":true,"Pending":false}`,
		`{"Schema":1,"Tunnel":"OpkgTun0","Owned":[]}`,
		`{"Schema":1,"Tunnel":"OpkgTun0","Owned":[],"Pending":null}`,
		`{"Schema":1,"Tunnel":"OpkgTun0","Owned":["10.0.0.0/8"],"Pending":false}`,
	} {
		if e := os.WriteFile(p, []byte(raw), 0600); e != nil {
			t.Fatal(e)
		}
		if _, e := readIPCategoryState(p, c.NativeTunnel); e == nil {
			t.Fatal("bad receipt accepted")
		}
	}
}
func BenchmarkIPCategorySnapshot(b *testing.B) {
	c := defaults()
	raw := catBase
	for i := 0; i < 28; i++ {
		raw += fmt.Sprintf("object-group fqdn Bench%d\n description Synthetic\n", i)
		for j := 0; j < 35; j++ {
			raw += fmt.Sprintf(" include d%d.s%d.example.invalid\n", j, i)
		}
		raw += "!\n"
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, e := parseIPCategorySnapshot(raw, c); e != nil {
			b.Fatal(e)
		}
	}
}

func TestIPCategorySeededStress(t *testing.T) {
	c := defaults()
	feed, _ := parseIPCategoryFeed(catFeed)
	rnd := rand.New(rand.NewSource(20261229))
	for n := 0; n < 150; n++ {
		f := &ipCatFixture{raw: catBase}
		manual := 0
		for _, p := range feed.v4 {
			if rnd.Intn(2) == 0 {
				manual++
				f.raw += ipRouteLine(p, c.NativeTunnel) + "\n!\n"
			}
		}
		path := filepath.Join(t.TempDir(), fmt.Sprintf("state%d", n))
		fetch := func(context.Context) (ipCategoryFeed, error) { return feed, nil }
		permit := func() bool { return true }
		if n%5 == 0 {
			// A narrower foreign static route wins over a broader proposed prefix.
			f.raw += "ip route 149.154.167.51 ISP auto\n!\n"
			_, e := syncIPCategory(context.Background(), c, path, f.call, fetch, permit, nil)
			if e == nil || f.count("ip route ") != 0 || f.count("system configuration save") != 0 {
				t.Fatal("overlap false success", n)
			}
			continue
		}
		r, e := syncIPCategory(context.Background(), c, path, f.call, fetch, permit, nil)
		if e != nil || r.external != manual || r.added != 9-manual {
			t.Fatalf("scenario %d add %+v %v", n, r, e)
		}
		f.raw = strings.Replace(f.raw, "Domain27 OpkgTun0", "Domain27 ISP", 1)
		r, e = syncIPCategory(context.Background(), c, path, f.call, fetch, permit, nil)
		if e != nil || r.removed != 9-manual {
			t.Fatalf("scenario %d remove %+v %v", n, r, e)
		}
		s, e := parseIPCategorySnapshot(f.raw, c)
		if e != nil || len(s.routes) != manual {
			t.Fatalf("scenario %d external left %d %v", n, len(s.routes), e)
		}
	}
}
