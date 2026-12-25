package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

type fakeSourceHTTP func(*http.Request) (*http.Response, error)

func (f fakeSourceHTTP) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }
func TestPinnedSourceJob(t *testing.T) {
	base := t.TempDir()
	approvals := filepath.Join(base, "approvals")
	store := filepath.Join(base, "store")
	for _, d := range []string{approvals, store} {
		if e := os.Mkdir(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	write := func(leaf string, data []byte) {
		t.Helper()
		if e := os.WriteFile(filepath.Join(approvals, leaf), data, 0600); e != nil {
			t.Fatal(e)
		}
	}
	approve := func(q sourceApproval) string {
		t.Helper()
		v, e := json.Marshal(q)
		if e != nil {
			t.Fatal(e)
		}
		h := fmt.Sprintf("%x", sha256.Sum256(v))
		write("approval-"+h+".json", v)
		write("PENDING", []byte(h+"\n"))
		return h
	}
	b := filterpack.Budget{RAMMiB: 256, Available: 240 << 20, FreeDisk: 100 << 20}
	body := "||ads.example^\n||ads.example^\n"
	src := sourcePin{Spec: filterpack.Spec{ID: "hagezi-light", SHA: fmt.Sprintf("%x", sha256.Sum256([]byte(body))), Date: "2026-12-22", Bytes: len(body)}, Revision: strings.Repeat("a", 40)}
	q := sourceApproval{Expected: "none", RAMMiB: 256, Sources: []sourcePin{src}}
	h := approve(q)
	plan, err := readSourceApproval(approvals, h)
	if err != nil || len(plan.Sources) != 1 {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if err = sourceOffer(approvals, &out); err != nil || !strings.Contains(out.String(), h) || !strings.Contains(out.String(), "@"+src.Revision+"/") {
		t.Fatal("offer", err, out.String())
	}
	n := 0
	ok := fakeSourceHTTP(func(r *http.Request) (*http.Response, error) {
		n++
		if r.URL.String() != "https://cdn.jsdelivr.net/gh/hagezi/dns-blocklists@"+src.Revision+"/adblock/light.txt" || r.Header.Get("Accept-Encoding") != "identity" {
			t.Fatal(r.URL)
		}
		return &http.Response{StatusCode: 200, ContentLength: int64(len(body)), Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body))}, nil
	})
	good, err := runSourceUpdate(approvals, h, store, b, ok)
	if err != nil || n != 1 {
		t.Fatal("first", err, n)
	}
	p, which, e := filterpack.Load(store, b)
	if e != nil || which != "current" || p.Names() != 1 || !p.Shared().Blocks("sub.ads.example") {
		t.Fatal("packed result", e, which)
	}
	if _, e = runSourceUpdate(approvals, h, store, b, ok); e == nil || n != 1 {
		t.Fatal("stale approved CAS replay", e, n)
	}
	q.Expected = good
	q.Sources[0].SHA = strings.Repeat("b", 64)
	h = approve(q)
	oldBytes, _ := os.ReadFile(filepath.Join(store, "CURRENT"))
	for _, f := range []fakeSourceHTTP{
		ok, // mismatching digest
		func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: -1, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body + "overflow"))}, nil
		},
		func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, ContentLength: -1, Header: make(http.Header), Body: io.NopCloser(strings.NewReader(body[:8]))}, nil
		},
		func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 302, Header: http.Header{"Location": []string{"https://example.test/other"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		},
		func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Encoding": []string{"gzip"}}, Body: io.NopCloser(strings.NewReader(body))}, nil
		},
	} {
		if _, e = runSourceUpdate(approvals, h, store, b, f); e == nil {
			t.Fatal("bad transport accepted")
		}
		current, _ := os.ReadFile(filepath.Join(store, "CURRENT"))
		if !bytes.Equal(current, oldBytes) {
			t.Fatal("failed download displaced known good")
		}
	}
	q.Sources[0] = src
	h = approve(q)
	denied := fakeSourceHTTP(func(*http.Request) (*http.Response, error) {
		t.Fatal("unapproved request went online")
		return nil, nil
	})
	low := b
	low.Available = 1
	if _, e = runSourceUpdate(approvals, h, store, low, denied); e == nil {
		t.Fatal("resource admission")
	}
	q.Sources[0].ID = "native.oppo-realme"
	h = approve(q)
	if _, e = runSourceUpdate(approvals, h, store, b, denied); e == nil {
		t.Fatal("native source wrongly authorized")
	}
	q.Sources[0] = src
	h = approve(q)
	write("PENDING", []byte(strings.Repeat("0", 64)+"\n"))
	if _, e = runSourceUpdate(approvals, h, store, b, denied); e == nil {
		t.Fatal("unselected approval allowed")
	}
	h = approve(q)
	changed := fakeSourceHTTP(func(r *http.Request) (*http.Response, error) {
		write("PENDING", []byte(strings.Repeat("0", 64)+"\n"))
		return ok(r)
	})
	if _, e = runSourceUpdate(approvals, h, store, b, changed); e == nil {
		t.Fatal("stale offer published")
	}
	current, _ := os.ReadFile(filepath.Join(store, "CURRENT"))
	if !bytes.Equal(current, oldBytes) {
		t.Fatal("pointer changed")
	}
}
