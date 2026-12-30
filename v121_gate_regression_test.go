package main

import (
	"fmt"
	"math/rand"
	"os"
	"testing"
	"vward/internal/dnsfilter"
)

func legacyConsensus121(base *dnsfilter.Policy, extras []*dnsfilter.Policy, local *dnsfilter.Policy, d string) bool {
	if len(extras) == 0 || !dnsfilter.ValidName(d) {
		return false
	}
	for _, extra := range extras {
		if !adsBlockedWithCustom(base, extra, local, d, nil) {
			return false
		}
	}
	return true
}

func TestV121GateExactParity(t *testing.T) {
	r := rand.New(rand.NewSource(121))
	zones := []string{"ads.test", "googleads.g.doubleclick.net", "googleapis.com", "play.google.com", "youtube.com", "hihonor.com", "honor.com", "apm.yun.hihonor.com", "netcraze.io", "tracker.test", "invalid.test", "api.mixpanel.com", "clientmetrics-pa.googleapis.com", "clienttracing-pa.googleapis.com", "firebaselogging-pa.googleapis.com", "play-services-telemetry.googleapis.com", "mobilecrashreporting.googleapis.com", "crashlyticsreports-pa.googleapis.com"}
	actions := []string{"block", "allow"}
	scopes := []string{"exact", "suffix"}
	policies := []*dnsfilter.Policy{nil}
	for i := 0; i < 80; i++ {
		var s string
		for _, z := range zones {
			if r.Intn(3) == 0 {
				s += fmt.Sprintf("%s %s %s\n", actions[r.Intn(2)], scopes[r.Intn(2)], z)
			}
		}
		policies = append(policies, policyGateRules(t, s))
	}
	var names []string
	for _, z := range zones {
		names = append(names, z, "a."+z, "foo.a."+z, "not"+z)
	}
	names = append(names, "", "x", "a..b", "foo.test.", "1.2.3.4", "UPPERCASE.TEST")
	checks := 0
	for i := 0; i < 3000; i++ {
		b, l := policies[r.Intn(len(policies))], policies[r.Intn(len(policies))]
		ex := make([]*dnsfilter.Policy, r.Intn(9))
		for j := range ex {
			ex[j] = policies[r.Intn(len(policies))]
		}
		for _, d := range names {
			want, got := legacyConsensus121(b, ex, l, d), adsPolicyConsensus(b, ex, l, d)
			checks++
			if got != want {
				t.Fatalf("i=%d name=%q got=%t want=%t", i, d, got, want)
			}
		}
	}
	t.Logf("consensus parity: %d independently generated rule/name/profile combinations", checks)
}

func BenchmarkV121GateComparison(b *testing.B) {
	base := policyGateRules(b, "block suffix mixpanel.com\nblock exact googleads.g.doubleclick.net\n")
	if path := os.Getenv("VWARD_ADS_BENCH_FIXTURE"); path != "" {
		p, _, e := adsLoadPinned(path, adsBase)
		if e != nil {
			b.Fatal(e)
		}
		base = p
		base.ExcludeZone("hihonor.com", "honor.com")
	}
	var ex []*dnsfilter.Policy
	for _, pr := range adsProfiles {
		p, e := adsExtra(pr, base)
		if e != nil {
			b.Fatal(e)
		}
		ex = append(ex, p)
	}
	names := []struct {
		name  string
		hosts []string
	}{
		{"blocked", []string{"googleads.g.doubleclick.net", "api.mixpanel.com"}},
		{"mixed", []string{"googleads.g.doubleclick.net", "api.mixpanel.com", "play.googleapis.com", "yandex.ru", "unknown.example.net", "apm.yun.hihonor.com"}},
		{"allowed", []string{"www.youtube.com", "yandex.ru", "unknown.example.net", "apm.yun.hihonor.com"}},
	}
	for _, n := range names {
		for _, fn := range []struct {
			name string
			call func(*dnsfilter.Policy, []*dnsfilter.Policy, *dnsfilter.Policy, string) bool
		}{{"original", legacyConsensus121}, {"patch", adsPolicyConsensus}} {
			b.Run(n.name+"/"+fn.name, func(b *testing.B) {
				b.ReportAllocs()
				for i := 0; i < b.N; i++ {
					_ = fn.call(base, ex, nil, n.hosts[i%len(n.hosts)])
				}
			})
		}
	}
}
