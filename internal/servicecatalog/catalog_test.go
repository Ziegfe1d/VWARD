package servicecatalog

import (
	"crypto/sha256"
	"fmt"
	"strings"
	"testing"
)

func TestPinnedServiceRows(t *testing.T) {
	if len(Domains) != 21 {
		t.Fatal("service row count changed")
	}
	h := sha256.New()
	for _, r := range Domains {
		fmt.Fprintf(h, "%s\x00%s\x00%s\x00%s\x00", r.Name, r.Aliases, r.Roots, r.Exact)
	}
	if got := fmt.Sprintf("%x", h.Sum(nil)); got != "e3a868b568bfa510a8b628765165f15b4bfc412e1c335cc0faff87a335e39e57" {
		t.Fatalf("table bytes/order changed: %s", got)
	}
}

func TestStaticLookupCompatibility(t *testing.T) {
	for _, tc := range []struct{ input, want string }{
		{"youtube.com", "youtube"},
		{"sub.youtube.com", "youtube"},
		{"notyoutube.com", ""},
		{"YouTube.com", ""},
		{"youtubei.googleapis.com", "youtube"},
		{"sub.youtubei.googleapis.com", ""},
		{"unknown.example", ""},
		{"", ""},
	} {
		if got := Host(tc.input); got != tc.want {
			t.Fatalf("Host(%q)=%q want %q", tc.input, got, tc.want)
		}
	}
	for _, tc := range []struct{ input, want string }{
		{"  GOOGLE  AI ", "google-ai"},
		{"x (twitter)", "twitter"},
		{"  ТЕЛЕГРАМ ", "telegram"},
		{"not known", ""},
		{"", ""},
	} {
		if got := Label(tc.input); got != tc.want {
			t.Fatalf("Label(%q)=%q want %q", tc.input, got, tc.want)
		}
	}
}

// Use only synthetic in-memory data. The package globals are restored before
// returning; no parallel tests or network operations are used.
func TestSyntheticConflicts(t *testing.T) {
	oldDomains, oldAlias, oldRoot, oldExact := Domains, serviceAlias, serviceRoot, serviceExact
	defer func() { Domains, serviceAlias, serviceRoot, serviceExact = oldDomains, oldAlias, oldRoot, oldExact }()
	Domains = []DomainSet{
		{"alpha", "alpha|shared", "alpha.example shared.example", "exact.example clash.alpha.example"},
		{"beta", "beta|shared", "beta.example shared.example", "exact.example other.alpha.example"},
	}
	serviceAlias, serviceRoot, serviceExact = indexServices()
	for _, tc := range []struct{ input, want string }{
		{"sub.alpha.example", "alpha"},
		{"shared.example", ""},
		{"x.shared.example", ""},
		{"exact.example", ""},
		{"clash.alpha.example", "alpha"},
		{"other.alpha.example", ""},
		{"sub.exact.example", ""},
	} {
		if got := Host(tc.input); got != tc.want {
			t.Fatalf("synthetic Host(%q)=%q want %q", tc.input, got, tc.want)
		}
	}
	if Label("shared") != "" || Label(" ALPHA ") != "alpha" {
		t.Fatal("alias collision/normalization changed")
	}
}

// Exact previous lookup body for synthetic host comparison only.
func legacyHost(d string) string {
	result := ""
	if v, ok := serviceExact[d]; ok {
		if v == "" {
			return ""
		}
		result = v
	}
	for k := d; ; {
		if v, ok := serviceRoot[k]; ok {
			if v == "" || result != "" && result != v {
				return ""
			}
			result = v
		}
		pos := strings.IndexByte(k, '.')
		if pos < 0 {
			break
		}
		k = k[pos+1:]
	}
	return result
}
func legacyLabel(s string) string {
	return serviceAlias[strings.ToLower(strings.Join(strings.Fields(s), " "))]
}

var benchmarkString string
var benchmarkHosts = []string{"youtube.com", "sub.youtube.com", "notyoutube.com", "youtubei.googleapis.com", "sub.youtubei.googleapis.com", "unknown.example", "YouTube.com", ""}
var benchmarkLabels = []string{"  GOOGLE  AI ", "x (twitter)", "  ТЕЛЕГРАМ ", "not known", ""}

func BenchmarkLegacyServiceLookup(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, h := range benchmarkHosts {
			benchmarkString = legacyHost(h)
		}
		for _, l := range benchmarkLabels {
			benchmarkString = legacyLabel(l)
		}
	}
}
func BenchmarkMovedServiceLookup(b *testing.B) {
	b.ReportAllocs()
	for i := 0; i < b.N; i++ {
		for _, h := range benchmarkHosts {
			benchmarkString = Host(h)
		}
		for _, l := range benchmarkLabels {
			benchmarkString = Label(l)
		}
	}
}
