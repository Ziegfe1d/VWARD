package console

import (
	"encoding/base64"
	"net/http"
	"strings"
	"testing"

	"vward/internal/diagnostic"
)

// These are host-only synthetic recorder benchmarks, with no listener.
func BenchmarkConsolePanel(b *testing.B) {
	h := handler(b, diagnostic.ModeAll, true, allowed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := request(h, http.MethodGet, "/", true)
		if w.Code != http.StatusOK {
			b.Fatal("synthetic panel response failed")
		}
	}
}

func BenchmarkConsolePreview(b *testing.B) {
	h := transferHandler(b, transferFixture(b, fullTransferFixture), allowed)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		w := postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(componentCandidate), true)
		if w.Code != http.StatusOK {
			b.Fatal("synthetic preview response failed")
		}
	}
}

// The only published visual input is bounded recorder HTML from fixed synthetic
// fixtures; this never reads or writes config files and starts no listener.
func TestConsoleVisualFixture(t *testing.T) {
	for _, tc := range []struct {
		label string
		mode diagnostic.Mode
		complete bool
	}{
		{"mixed", diagnostic.ModeAll, true},
		{"unknown", diagnostic.ModeUnknown, false},
	} {
		h := handler(t, tc.mode, tc.complete, allowed)
		w := request(h, http.MethodGet, "/", true)
		if w.Code != http.StatusOK || w.Body.Len() == 0 || w.Body.Len() > 16384 {
			t.Fatal("bounded synthetic visual fixture unavailable")
		}
		t.Logf("VISUAL_FIXTURE_%s=%s", tc.label, base64.StdEncoding.EncodeToString(w.Body.Bytes()))
	}
}
