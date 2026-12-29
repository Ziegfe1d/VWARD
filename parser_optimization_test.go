package main

import (
	"context"
	"fmt"
	"net/netip"
	"strings"
	"testing"
	"time"
)

func legacyNormalizeListItem(s string) (string, bool) {
	if p, e := netip.ParsePrefix(s); e == nil {
		return p.Masked().String(), true
	}
	if ip, e := netip.ParseAddr(s); e == nil && ip.Zone() == "" {
		return ip.String(), true
	}
	s = strings.TrimSuffix(strings.ToLower(s), ".")
	if len(s) == 0 || len(s) > 253 {
		return "", false
	}
	for _, l := range strings.Split(s, ".") {
		if len(l) == 0 || len(l) > 63 || l[0] == '-' || l[len(l)-1] == '-' {
			return "", false
		}
		for _, c := range l {
			if !(c >= 'a' && c <= 'z' || c >= '0' && c <= '9' || c == '-') {
				return "", false
			}
		}
	}
	return s, true
}
func legacyValidHost(h string) bool {
	if len(h) > 253 || !strings.Contains(h, ".") {
		return false
	}
	for _, l := range strings.Split(h, ".") {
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
func TestParserOrdinaryDomainAllocations(t *testing.T) {
	a := testing.AllocsPerRun(1000, func() {
		s, e := normalizeListItem("api.example.net")
		if e != nil || s != "api.example.net" {
			panic("invalid result")
		}
	})
	b := testing.AllocsPerRun(1000, func() {
		if !validHost("api.example.net") {
			panic("invalid result")
		}
	})
	t.Logf("normalize=%.0f validHost=%.0f allocations/op", a, b)
	if a != 0 || b != 0 {
		t.Fatalf("expected no heap allocation for a normal lowercase hostname")
	}
}
func TestParserNormalizationParity(t *testing.T) {
	cases := []string{"", "a", "ru", "xn--p1ai", "example.net", "EXAMPLE.NET.", "-x.com", "a-.com", "a..com", ".a", "a.", ".", "1.2.3.4", "01.2.3.4", "256.1.1.1", "1.2.3.4/24", "2001:DB8::1", "2001:db8::1/32", "fe80::1%eth0", "::ffff:192.0.2.1", "::ffff:192.0.2.1/120", "a/b", "a:b", "K.example", "é.example", "a\x00.b", "*.example", "_a.example", strings.Repeat("a", 63) + ".com", strings.Repeat("a", 64) + ".com", strings.Repeat("a.", 126) + "a", strings.Repeat("a.", 127) + "a"}
	for i := 0; i < 1000; i++ {
		cases = append(cases, fmt.Sprintf("a%d.g%d.example.net", i, i%29), fmt.Sprintf("%d.%d.%d.%d", i%300, i%251, i%256, i%255), fmt.Sprintf("2001:db8::%x/%d", i, i%130))
	}
	for _, s := range cases {
		want, ok := legacyNormalizeListItem(s)
		got, e := normalizeListItem(s)
		if (e == nil) != ok || got != want {
			t.Fatalf("normalize %q: (%q,%v) vs (%q,%v)", s, got, e, want, ok)
		}
		if validHost(s) != legacyValidHost(s) {
			t.Fatalf("validHost %q mismatch", s)
		}
	}
	t.Logf("%d parity cases", len(cases))
}
func BenchmarkParserNativeLists(b *testing.B) {
	for _, n := range []int{25, 270} {
		b.Run(fmt.Sprintf("29x%d", n), func(b *testing.B) {
			var s strings.Builder
			for g := 0; g < 29; g++ {
				fmt.Fprintf(&s, "object-group fqdn group%d\n    description Test%d\n", g, g)
				for i := 0; i < n; i++ {
					fmt.Fprintf(&s, "    include d%d.g%d.example.net\n", i, g)
				}
				s.WriteString("!\n")
			}
			s.WriteString("dns-proxy\n")
			for g := 0; g < 29; g++ {
				fmt.Fprintf(&s, "    route object-group group%d OpkgTun0 auto\n", g)
			}
			s.WriteString("!\n")
			raw := s.String()
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				m, e := parseNativeLists(raw)
				if e != nil || len(m) != 29 {
					b.Fatal(e)
				}
			}
		})
	}
}

func TestParsedPreviewCacheLifetime(t *testing.T) {
	f := autoFixture()
	var s autoPreviewCache
	now := time.Now()
	m, e := s.read(context.Background(), f.command, now)
	if e != nil || len(m) == 0 {
		t.Fatal(e)
	}
	g := m["Auto_Domains"]
	if g == nil {
		t.Fatal("missing group")
	}
	// Even a new query must not reparse or launch a native read.
	m, e = s.read(context.Background(), f.command, now.Add(59*time.Second))
	if e != nil || m["Auto_Domains"] != g || len(f.commands) != 1 {
		t.Fatal("cache missed", e, f.commands)
	}
	// Read after the original deadline, never extend the TTL on use.
	m, e = s.read(context.Background(), f.command, now.Add(time.Minute))
	if e != nil || m["Auto_Domains"] == g || len(f.commands) != 2 {
		t.Fatal("cache not refreshed", e, f.commands)
	}
	bad := func(context.Context, string) (string, error) { return "invalid", nil }
	if m, e = s.read(context.Background(), bad, now.Add(2*time.Minute)); e == nil || m != nil || s.lists != nil {
		t.Fatal("malformed read retained stale preview")
	}
	// A successful post-save snapshot is cached only from its existing read time.
	raw, e := f.command(context.Background(), "show running-config")
	if e != nil {
		t.Fatal(e)
	}
	s.store(raw, now)
	if m, e = s.read(context.Background(), bad, now.Add(59*time.Second)); e != nil || m == nil {
		t.Fatal("verified readback not reused", e)
	}
	if m, e = s.read(context.Background(), bad, now.Add(time.Minute)); e == nil || m != nil {
		t.Fatal("verified readback age extended")
	}
	s.store("invalid", now)
	if s.lists != nil {
		t.Fatal("invalid snapshot stored")
	}
}

func BenchmarkParsedPreview(b *testing.B) {
	var raw strings.Builder
	for i := 0; i < 29; i++ {
		fmt.Fprintf(&raw, "object-group fqdn group%d\n    description Test\n", i)
		for j := 0; j < 25; j++ {
			fmt.Fprintf(&raw, "    include d%d.g%d.example.net\n", j, i)
		}
		raw.WriteString("!\n")
	}
	cfg := raw.String()
	now := time.Now()
	for _, cached := range []bool{false, true} {
		b.Run(fmt.Sprintf("cached=%v", cached), func(b *testing.B) {
			var s autoPreviewCache
			call := func(context.Context, string) (string, error) { return cfg, nil }
			if _, e := s.read(context.Background(), call, now); e != nil {
				b.Fatal(e)
			}
			b.ReportAllocs()
			b.ResetTimer()
			for i := 0; i < b.N; i++ {
				var m map[string]*fqdnList
				var e error
				if cached {
					m, e = s.read(context.Background(), call, now)
				} else {
					m, e = parseNativeLists(cfg)
				}
				if e != nil || len(m) != 29 {
					b.Fatal(e)
				}
				if !chooseAuto(m, "Auto_Domains", "OpkgTun0", "fresh.example.com").fallback {
					b.Fatal("unexpected choice")
				}
			}
		})
	}
}
