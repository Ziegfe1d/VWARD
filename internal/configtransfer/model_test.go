package configtransfer

import (
	"bytes"
	"errors"
	"sync"
	"testing"
)

const fullFixture = `{"schema":1,"components":{"intent":"all"},"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":500}}`

func transfer(t testing.TB, text string) Transfer {
	t.Helper()
	v, err := Decode([]byte(text))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func previewJSON(t testing.TB, current, candidate Transfer) []byte {
	t.Helper()
	p, err := Preview(current, candidate)
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.JSON()
	if err != nil {
		t.Fatal(err)
	}
	return b
}

func TestPreviewSectionIsolation(t *testing.T) {
	current := transfer(t, fullFixture)
	cases := []struct {
		name      string
		candidate string
		expected  string
	}{
		{
			"components only",
			`{"schema":1,"components":{"intent":"vpn"}}`,
			`{"schema":1,"scope":"synthetic_preview_only","components":{"intent":{"before":"all","after":"vpn","changed":true}}}`,
		},
		{
			"failover only",
			`{"schema":1,"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":100}}`,
			`{"schema":1,"scope":"synthetic_preview_only","failover":{"auto_server":{"before":true,"after":true,"changed":false},"auto_country":{"before":false,"after":true,"changed":true},"max_health_latency_ms":{"before":500,"after":100,"changed":true}}}`,
		},
		{
			"both",
			`{"schema":1,"components":{"intent":"vpn"},"failover":{"auto_server":false,"auto_country":false,"max_health_latency_ms":0}}`,
			`{"schema":1,"scope":"synthetic_preview_only","components":{"intent":{"before":"all","after":"vpn","changed":true}},"failover":{"auto_server":{"before":true,"after":false,"changed":true},"auto_country":{"before":false,"after":false,"changed":false},"max_health_latency_ms":{"before":500,"after":0,"changed":true}}}`,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			b := previewJSON(t, current, transfer(t, tc.candidate))
			if string(b) != tc.expected {
				t.Errorf("unexpected preview: %s", b)
			}
			currentJSON, err := current.JSON()
			if err != nil || string(currentJSON) != fullFixture {
				t.Fatal("current fixture changed")
			}
		})
	}
}

func TestPreviewNoopAndConflict(t *testing.T) {
	const adsFixture = `{"schema":1,"components":{"intent":"ads"},"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":500}}`
	const failoverChange = `{"schema":1,"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":500}}`
	const componentsOnly = `{"schema":1,"components":{"intent":"all"}}`
	const failoverOnly = `{"schema":1,"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":500}}`
	const adsWithChange = `{"schema":1,"components":{"intent":"ads"},"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":500}}`
	for _, tc := range []struct {
		name, current, candidate string
	}{
		{"ADS current", adsFixture, failoverChange},
		{"ADS effective", fullFixture, adsWithChange},
		{"missing current failover", componentsOnly, failoverChange},
		{"missing current components", failoverOnly, componentsOnly},
	} {
		t.Run(tc.name, func(t *testing.T) {
			current := transfer(t, tc.current)
			p, err := Preview(current, transfer(t, tc.candidate))
			if !errors.Is(err, ErrHold) {
				t.Fatalf("want HOLD, got %v", err)
			}
			if _, err := p.JSON(); !errors.Is(err, ErrHold) {
				t.Fatal("invalid preview rendered")
			}
			if b, err := current.JSON(); err != nil || string(b) != tc.current {
				t.Fatal("HOLD mutated current")
			}
		})
	}

	for _, tc := range []struct {
		name, current, candidate string
	}{
		{"unchanged ADS", adsFixture, adsFixture},
		{"switch to ADS without changing failover", fullFixture, adsFixture},
		{"switch away from ADS and change failover", adsFixture, `{"schema":1,"components":{"intent":"vpn"},"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":100}}`},
		{"partial failover fixture", failoverOnly, failoverChange},
	} {
		t.Run(tc.name, func(t *testing.T) {
			b := previewJSON(t, transfer(t, tc.current), transfer(t, tc.candidate))
			if !bytes.Contains(b, []byte(`"scope":"synthetic_preview_only"`)) {
				t.Fatal("missing preview-only scope")
			}
		})
	}
	noChange := previewJSON(t, transfer(t, adsFixture), transfer(t, adsFixture))
	if bytes.Contains(noChange, []byte(`"changed":true`)) || bytes.Count(noChange, []byte(`"changed":false`)) != 4 {
		t.Fatal("no-op preview contains wrong changes")
	}
	if _, err := Preview(Transfer{}, transfer(t, fullFixture)); !errors.Is(err, ErrHold) {
		t.Fatal("invalid current accepted")
	}
	if _, err := Preview(transfer(t, fullFixture), Transfer{}); !errors.Is(err, ErrHold) {
		t.Fatal("invalid candidate accepted")
	}
}

func TestPreviewConcurrentReadOnly(t *testing.T) {
	current := transfer(t, fullFixture)
	candidate := transfer(t, `{"schema":1,"components":{"intent":"vpn"}}`)
	want := previewJSON(t, current, candidate)
	p, err := Preview(current, candidate)
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			b, err := p.JSON()
			if err != nil || !bytes.Equal(b, want) {
				t.Error("shared preview render mismatch")
				return
			}
			b[0] = 'X'
			next, err := Preview(current, candidate)
			if err != nil {
				t.Error(err)
				return
			}
			if b, err := next.JSON(); err != nil || !bytes.Equal(b, want) {
				t.Error("concurrent build mismatch")
			}
			if b, err := current.JSON(); err != nil || string(b) != fullFixture {
				t.Error("concurrent transfer mutation")
			}
		}()
	}
	wg.Wait()
}

func BenchmarkPreview(b *testing.B) {
	current := transfer(b, fullFixture)
	candidate := transfer(b, `{"schema":1,"components":{"intent":"vpn"}}`)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := Preview(current, candidate); err != nil {
			b.Fatal(err)
		}
	}
}
