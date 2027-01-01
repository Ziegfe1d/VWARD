package console

import (
	"bytes"
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"vward/internal/configtransfer"
	"vward/internal/diagnostic"
)

const fullTransferFixture = `{"schema":1,"components":{"intent":"all"},"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":500}}`
const componentCandidate = `{"schema":1,"components":{"intent":"vpn"}}`

func transferFixture(t testing.TB, input string) configtransfer.Transfer {
	t.Helper()
	v, err := configtransfer.Decode([]byte(input))
	if err != nil {
		t.Fatal(err)
	}
	return v
}

func transferHandler(t testing.TB, current configtransfer.Transfer, decision func(context.Context) bool) http.Handler {
	t.Helper()
	r, e := fixture(t, diagnostic.ModeAll, true)
	h, err := NewSyntheticHandler(r, e, current, decision)
	if err != nil {
		t.Fatal(err)
	}
	return h
}

func postTransfer(h http.Handler, path, contentType string, body io.Reader, permit bool) *httptest.ResponseRecorder {
	r := httptest.NewRequest(http.MethodPost, path, body)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	if permit {
		r = r.WithContext(context.WithValue(r.Context(), accessKey{}, true))
	}
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	return w
}

func requireHold(t *testing.T, w *httptest.ResponseRecorder, status int) {
	t.Helper()
	if w.Code != status || w.Body.String() != "HOLD\n" || w.Header().Get("Location") != "" {
		t.Errorf("want fixed HOLD %d, got %d %q", status, w.Code, w.Body.String())
	}
}

func TestExportAllowlistAndBound(t *testing.T) {
	current := transferFixture(t, fullTransferFixture)
	h := transferHandler(t, current, allowed)
	w := request(h, http.MethodGet, "/api/v1/config/export", true)
	if w.Code != 200 || w.Body.String() != fullTransferFixture || w.Body.Len() > 4096 ||
		w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" ||
		w.Header().Get("Content-Disposition") != "" {
		t.Fatal("export must be bounded synthetic JSON, not a file response")
	}
	r, e := fixture(t, diagnostic.ModeAll, true)
	if _, err := NewSyntheticHandler(r, e, configtransfer.Transfer{}, allowed); !errors.Is(err, ErrHold) {
		t.Fatal("invalid current fixture accepted")
	}
	partial := transferFixture(t, componentCandidate)
	h = transferHandler(t, partial, allowed)
	w = request(h, http.MethodGet, "/api/v1/config/export", true)
	if w.Code != 200 || w.Body.String() != componentCandidate {
		t.Fatal("export invented unselected section")
	}
}

func TestPreviewNoMutation(t *testing.T) {
	current := transferFixture(t, fullTransferFixture)
	h := transferHandler(t, current, allowed)
	candidate := transferFixture(t, componentCandidate)
	p, err := configtransfer.Preview(current, candidate)
	if err != nil {
		t.Fatal(err)
	}
	want, err := p.JSON()
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		w := postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(componentCandidate), true)
		if w.Code != 200 || !bytes.Equal(w.Body.Bytes(), want) || w.Body.Len() > 4096 ||
			w.Header().Get("Content-Type") != "application/json" || w.Header().Get("Cache-Control") != "no-store" ||
			w.Header().Get("Content-Disposition") != "" || !bytes.Contains(w.Body.Bytes(), []byte(`"scope":"synthetic_preview_only"`)) {
			t.Fatal("unexpected preview response")
		}
		requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader("{}"), true), 400)
		if w := request(h, http.MethodGet, "/api/v1/config/export", true); w.Body.String() != fullTransferFixture {
			t.Fatal("current fixture changed after preview")
		}
	}
	partial := transferFixture(t, componentCandidate)
	h = transferHandler(t, partial, allowed)
	requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(fullTransferFixture), true), 409)
	if w := request(h, http.MethodGet, "/api/v1/config/export", true); w.Body.String() != componentCandidate {
		t.Fatal("conflict changed current")
	}
	adsChange := `{"schema":1,"components":{"intent":"ads"},"failover":{"auto_server":true,"auto_country":true,"max_health_latency_ms":500}}`
	h = transferHandler(t, current, allowed)
	requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(adsChange), true), 409)
	if w := request(h, http.MethodGet, "/api/v1/config/export", true); w.Body.String() != fullTransferFixture {
		t.Fatal("ADS conflict changed current")
	}
}

type readCounter struct {
	reader io.Reader
	calls int
	bytes int
}

func (r *readCounter) Read(p []byte) (int, error) {
	r.calls++
	n, err := r.reader.Read(p)
	r.bytes += n
	return n, err
}

type failedRead struct{}

func (failedRead) Read([]byte) (int, error) { return 0, errors.New("synthetic read failure marker") }

type zeroProgressReader struct{}

func (zeroProgressReader) Read([]byte) (int, error) { return 0, nil }

type invalidCountReader int

func (r invalidCountReader) Read(p []byte) (int, error) {
	if r < 0 {
		return -1, nil
	}
	return len(p) + 1, nil
}

func TestPreviewMalformedOversize(t *testing.T) {
	h := transferHandler(t, transferFixture(t, fullTransferFixture), allowed)
	for _, input := range []string{
		"", "null", "[]", "{}", componentCandidate + "null",
		`{"schema":1,"components":{"intent":"all","intent":"ads"}}`,
		`{"schema":1,"components":{"intent":"marker"}}`,
		`{"schema":1,"components":{"intent":"all"},"marker":true}`,
		`{"schema":1,"components":{"intent":null}}`,
	} {
		requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(input), true), 400)
	}
	requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", failedRead{}, true), 400)
	for _, reader := range []io.Reader{zeroProgressReader{}, invalidCountReader(-1), invalidCountReader(1)} {
		requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", reader, true), 400)
	}
	for _, size := range []int64{-2, 0, int64(len(componentCandidate)-1), int64(len(componentCandidate)+1)} {
		reader := &readCounter{reader: strings.NewReader(componentCandidate)}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", reader)
		r.ContentLength = size
		r.Header.Set("Content-Type", "application/json")
		r = r.WithContext(context.WithValue(r.Context(), accessKey{}, true))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		requireHold(t, w, 400)
		if size <= 0 && reader.calls != 0 {
			t.Fatal("invalid declared body length was read")
		}
	}
	exact := componentCandidate + strings.Repeat(" ", 4096-len(componentCandidate))
	w := postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(exact), true)
	if w.Code != 200 {
		t.Fatalf("exact 4KiB rejected: %d", w.Code)
	}
	requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(exact+" "), true), 413)

	// A declared oversized body must fail before the handler reads any bytes.
	reader := &readCounter{reader: strings.NewReader(exact + " ")}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", reader)
	r.Header.Set("Content-Type", "application/json")
	r.ContentLength = 4097
	r = r.WithContext(context.WithValue(r.Context(), accessKey{}, true))
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	requireHold(t, w, 413)
	if reader.calls != 0 {
		t.Fatal("declared oversized body was read")
	}

	// Unknown body size is bounded before Decode, without reading the full body.
	reader = &readCounter{reader: strings.NewReader(exact + strings.Repeat(" ", 10000))}
	requireHold(t, postTransfer(h, "/api/v1/config/preview", "application/json", reader, true), 413)
	if reader.bytes > 4097 {
		t.Fatal("read exceeded size bound plus sentinel")
	}

	reader = &readCounter{reader: strings.NewReader(componentCandidate)}
	w = postTransfer(h, "/api/v1/config/preview", "application/json", reader, true)
	if w.Code != 200 {
		t.Fatal("bounded unknown-length body rejected")
	}
	if w := request(h, http.MethodGet, "/api/v1/config/export", true); w.Body.String() != fullTransferFixture {
		t.Fatal("malformed request changed current fixture")
	}
}

func TestPreviewAuthMethodAndContentType(t *testing.T) {
	current := transferFixture(t, fullTransferFixture)
	for _, decision := range []func(context.Context) bool{nil, func(context.Context) bool { return false }, allowed} {
		h := transferHandler(t, current, decision)
		requireHold(t, request(h, http.MethodGet, "/api/v1/config/export", false), 403)
		reader := &readCounter{reader: strings.NewReader(componentCandidate)}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", reader)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Authorization", "synthetic")
		r.Header.Set("Cookie", "access=true")
		r.Header.Set("X-Authorized", "true")
		w := httptest.NewRecorder()
		h.ServeHTTP(w,r)
		requireHold(t,w,403)
		if reader.calls != 0 {
			t.Fatal("denied body was read")
		}
	}
	h := transferHandler(t, current, allowed)
	for _, typ := range []string{"", "text/plain", "application/json; charset=utf-8", "Application/JSON"} {
		reader := &readCounter{reader: strings.NewReader(componentCandidate)}
		requireHold(t, postTransfer(h, "/api/v1/config/preview", typ, reader, true), 415)
		if reader.calls != 0 {
			t.Fatal("unsupported content-type body read")
		}
	}
	reader := &readCounter{reader: strings.NewReader(componentCandidate)}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", reader)
	r.Header.Add("Content-Type", "application/json")
	r.Header.Add("Content-Type", "application/json")
	r = r.WithContext(context.WithValue(r.Context(), accessKey{}, true))
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	requireHold(t, w, 415)
	if reader.calls != 0 {
		t.Fatal("duplicate content-type body read")
	}
	for _, encoding := range []string{"gzip", "identity", ""} {
		reader := &readCounter{reader: strings.NewReader(componentCandidate)}
		r := httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", reader)
		r.Header.Set("Content-Type", "application/json")
		r.Header.Set("Content-Encoding", encoding)
		r = r.WithContext(context.WithValue(r.Context(), accessKey{}, true))
		w := httptest.NewRecorder()
		h.ServeHTTP(w, r)
		requireHold(t, w, 415)
		if reader.calls != 0 {
			t.Fatal("encoded body was read")
		}
	}

	for _, tc := range []struct{ method, path, allow string }{
		{"GET", "/api/v1/config/preview", "POST"},
		{"PUT", "/api/v1/config/preview", "POST"},
		{"HEAD", "/api/v1/config/export", "GET"},
		{"POST", "/api/v1/config/export", "GET"},
	} {
		w := request(h, tc.method, tc.path, true)
		requireHold(t,w,405)
		if w.Header().Get("Allow") != tc.allow {
			t.Fatal("incorrect method allowlist")
		}
	}
	for _, path := range []string{"/api/v1/config/preview?x=1", "/api/v1/config/preview?", "/api/v1/config/%70review"} {
		requireHold(t, postTransfer(h, path, "application/json", strings.NewReader(componentCandidate), true), 400)
	}
	requireHold(t, request(h, "GET", "/api/v1/config/export?anything=1", true), 400)
}

type cancellingReader struct {
	cancel context.CancelFunc
	reader io.Reader
}

func (r cancellingReader) Read(p []byte) (int, error) {
	r.cancel()
	return r.reader.Read(p)
}

func TestPreviewCancellationConcurrent(t *testing.T) {
	h := transferHandler(t, transferFixture(t, fullTransferFixture), allowed)
	ctx, cancel := context.WithCancel(context.WithValue(context.Background(), accessKey{}, true))
	cancel()
	reader := &readCounter{reader: strings.NewReader(componentCandidate)}
	r := httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", reader).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	h.ServeHTTP(w, r)
	requireHold(t, w, 408)
	if reader.calls != 0 {
		t.Fatal("pre-cancelled body was read")
	}
	ctx, cancel = context.WithCancel(context.WithValue(context.Background(), accessKey{}, true))
	r = httptest.NewRequest(http.MethodPost, "/api/v1/config/preview", cancellingReader{cancel, strings.NewReader(componentCandidate)}).WithContext(ctx)
	r.Header.Set("Content-Type", "application/json")
	w = httptest.NewRecorder()
	h.ServeHTTP(w, r)
	requireHold(t, w, 408)

	want := postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(componentCandidate), true)
	if want.Code != 200 {
		t.Fatal("valid synthetic preview denied")
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			w := postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader(componentCandidate), true)
			if w.Code != 200 || w.Body.String() != want.Body.String() {
				t.Error("non-deterministic concurrent preview")
			}
			w = postTransfer(h, "/api/v1/config/preview", "application/json", strings.NewReader("null"), true)
			if w.Code != 400 || w.Body.String() != "HOLD\n" {
				t.Error("invalid concurrent preview accepted")
			}
			w = request(h, http.MethodGet, "/api/v1/config/export", true)
			if w.Code != 200 || w.Body.String() != fullTransferFixture {
				t.Error("concurrent fixture mutation")
			}
		}()
	}
	wg.Wait()
}

func TestNoApplyEndpoint(t *testing.T) {
	h := transferHandler(t, transferFixture(t, fullTransferFixture), allowed)
	for _, path := range []string{
		"/api/v1/config/apply", "/api/v1/config/save", "/api/v1/config/import",
		"/api/v1/config/write", "/api/v1/config/preview/", "/api/v1/config/export/",
	} {
		for _, method := range []string{"GET","POST","PUT","PATCH","DELETE"} {
			w := request(h, method, path, true)
			if w.Code < 400 || w.Body.String() != "HOLD\n" {
				t.Errorf("unexpected endpoint: %s %s", method, path)
			}
		}
	}
	page := request(h, "GET", "/", true).Body.String()
	for _, bad := range []string{"<form", "type=\"file\"", "download=", "fetch(", "/api/v1/config/apply"} {
		if strings.Contains(page, bad) {
			t.Errorf("unexpected UI operation %q", bad)
		}
	}
}
