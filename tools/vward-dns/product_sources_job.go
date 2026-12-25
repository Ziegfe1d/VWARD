package main

// Owner-pinned updates use the existing single worker. Nothing is downloaded by
// merely showing an offer; remote input can neither choose the URL nor its pin.
import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/filterpack"
)

var errSourceApproval = errors.New("invalid or unapproved filter-source offer")

type sourcePin struct {
	filterpack.Spec
	Revision string `json:"revision"`
}
type sourceApproval struct {
	Expected string      `json:"expected"`
	RAMMiB   int         `json:"ram_mib"`
	Sources  []sourcePin `json:"sources"`
}

func validFilterPin(s string, n int) bool {
	if len(s) != n || s != strings.ToLower(s) {
		return false
	}
	_, e := hex.DecodeString(s)
	return e == nil
}
func pinnedSourceURL(s sourcePin) (string, string, bool) {
	p, ok := filterpack.Provenance(s.ID)
	if !ok || strings.HasPrefix(s.ID, "native.") {
		return "", "", false
	}
	if s.ID == "peter-lowe" {
		if s.Revision != "" {
			return "", "", false
		}
		return p.URL, p.License, true
	}
	if !validFilterPin(s.Revision, 40) {
		return "", "", false
	}
	return strings.Replace(p.URL, "@latest/", "@"+s.Revision+"/", 1), strings.Replace(p.License, "/blob/main/", "/blob/"+s.Revision+"/", 1), true
}
func readPrivateSourceFile(dir, name string, limit int) ([]byte, error) {
	f, n, e := filterpack.PrivateInput(dir, name, limit)
	if e != nil {
		return nil, e
	}
	defer f.Close()
	raw, e := io.ReadAll(io.LimitReader(f, int64(limit+1)))
	if e != nil || len(raw) != n {
		return nil, errSourceApproval
	}
	return raw, nil
}
func pendingSourceOffer(dir string) (string, error) {
	body, e := readPrivateSourceFile(dir, "PENDING", 65)
	if e != nil || len(body) != 65 || body[64] != '\n' || !validFilterPin(string(body[:64]), 64) {
		return "", errSourceApproval
	}
	return string(body[:64]), nil
}
func readSourceApproval(dir, expectedPin string) (sourceApproval, error) {
	var q sourceApproval
	pin, e := pendingSourceOffer(dir)
	if e != nil || pin != expectedPin {
		return q, errSourceApproval
	}
	raw, e := readPrivateSourceFile(dir, "approval-"+pin+".json", 8192)
	if e != nil || fmt.Sprintf("%x", sha256.Sum256(raw)) != pin {
		return q, errSourceApproval
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if !uniqueTokens(dec, 0) || dec.Decode(new(any)) != io.EOF {
		return q, errSourceApproval
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if dec.Decode(&q) != nil || len(q.Sources) != 1 || q.Expected != "none" && !validFilterPin(q.Expected, 64) || q.RAMMiB < 96 || q.RAMMiB > 65536 {
		return q, errSourceApproval
	}
	s := q.Sources[0]
	if _, _, ok := pinnedSourceURL(s); !ok || !validFilterPin(s.SHA, 64) || s.Bytes <= 0 || s.Bytes > 40<<20 {
		return q, errSourceApproval
	}
	if _, e = time.Parse("2006-01-02", s.Date); e != nil {
		return q, errSourceApproval
	}
	return q, nil
}
func sourceOffer(dir string, out io.Writer) error {
	pin, e := pendingSourceOffer(dir)
	if e != nil {
		return e
	}
	q, e := readSourceApproval(dir, pin)
	if e != nil {
		return e
	}
	type item struct {
		ID      string `json:"id"`
		Bytes   int    `json:"bytes"`
		Date    string `json:"snapshot_date"`
		URL     string `json:"url"`
		License string `json:"license"`
	}
	sources := make([]item, 0, 1)
	for _, src := range q.Sources {
		url, license, _ := pinnedSourceURL(src)
		sources = append(sources, item{src.ID, src.Bytes, src.Date, url, license})
	}
	return json.NewEncoder(out).Encode(struct {
		Approval string `json:"approval"`
		Expected string `json:"expected"`
		RAMMiB   int    `json:"ram_mib"`
		Sources  []item `json:"sources"`
	}{pin, q.Expected, q.RAMMiB, sources})
}

// Verify the actual current pointer before even opening the upstream source.
// A previously compiled vendor supplement must not disappear as a side effect
// of a base-only job. Such combined generations need a separate approved job.
func checkSourceCurrent(store string, q sourceApproval, b filterpack.Budget) error {
	if !filepath.IsAbs(store) || filepath.Clean(store) != store || store == "/" {
		return errSourceApproval
	}
	st, e := os.Lstat(store)
	if e != nil || !st.IsDir() || st.Mode().Perm() != 0700 || st.Mode()&(os.ModeSetuid|os.ModeSetgid|os.ModeSticky) != 0 {
		return errSourceApproval
	}
	sys, ok := st.Sys().(*syscall.Stat_t)
	if !ok || sys.Uid != uint32(os.Geteuid()) {
		return errSourceApproval
	}
	f, e := readPrivateSourceFile(store, "CURRENT", 160)
	if errors.Is(e, os.ErrNotExist) && q.Expected == "none" {
		return nil
	}
	if e != nil || q.Expected == "none" {
		return errSourceApproval
	}
	words := strings.Split(strings.TrimSuffix(string(f), "\n"), " ")
	if len(words) != 3 || string(f) != strings.Join(words, " ")+"\n" || words[0] != "VWF1" || words[1] != q.Expected {
		return errSourceApproval
	}
	old, where, e := filterpack.Load(store, b)
	if e != nil || where != "current" || len(old.Specs()) != 1 || strings.HasPrefix(old.Specs()[0].ID, "native.") {
		return errors.New("current generation needs explicit recovery or supplement review")
	}
	return nil
}

type lazySourceHTTP struct {
	client   *http.Client
	source   sourcePin
	response *http.Response
}

func (s *lazySourceHTTP) Read(p []byte) (int, error) {
	if s.response == nil {
		url, _, ok := pinnedSourceURL(s.source)
		if !ok {
			return 0, errSourceApproval
		}
		req, e := http.NewRequest(http.MethodGet, url, nil)
		if e != nil {
			return 0, errSourceApproval
		}
		req.Header.Set("Accept-Encoding", "identity")
		resp, e := s.client.Do(req)
		if e != nil {
			return 0, errors.New("pinned filter download failed")
		}
		if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" || resp.Uncompressed || resp.ContentLength >= 0 && resp.ContentLength != int64(s.source.Bytes) {
			resp.Body.Close()
			return 0, errors.New("filter source response rejected")
		}
		s.response = resp
	}
	return s.response.Body.Read(p)
}
func (s *lazySourceHTTP) Close() {
	if s.response != nil {
		s.response.Body.Close()
	}
}
func runSourceUpdate(dir, pin, store string, b filterpack.Budget, transport http.RoundTripper) (string, error) {
	q, e := readSourceApproval(dir, pin)
	if e != nil {
		return "", e
	}
	if e = checkSourceCurrent(store, q, b); e != nil {
		return "", e
	}
	client := &http.Client{Transport: transport, Timeout: 45 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	source := &lazySourceHTTP{client: client, source: q.Sources[0]}
	defer source.Close()
	// Build performs all size/resource admission BEFORE the first Read, then
	// consumes at most bytes+1 and checks the exact independent SHA-256 pin.
	raw, e := filterpack.Build([]filterpack.Feed{{Spec: source.source.Spec, Read: source}}, b)
	if e != nil {
		return "", e
	}
	if _, e = readSourceApproval(dir, pin); e != nil {
		return "", e
	}
	return filterpack.Publish(store, q.Expected, raw, b)
}
func sourceOfferCommand(args []string) error {
	fs := flag.NewFlagSet("filter-source-offer", flag.ContinueOnError)
	dir := fs.String("dir", "", "owner-only filter approvals")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 || *dir == "" {
		return errSourceApproval
	}
	return sourceOffer(*dir, os.Stdout)
}
func sourceUpdateCommand(args []string) error {
	fs := flag.NewFlagSet("filter-sources-update", flag.ContinueOnError)
	dir := fs.String("dir", "", "owner-only filter approvals")
	pin := fs.String("approval", "", "approved offer SHA-256")
	store := fs.String("store", "", "filter generation store")
	if e := fs.Parse(args); e != nil {
		return e
	}
	if fs.NArg() != 0 || *dir == "" || *store == "" {
		return errSourceApproval
	}
	q, e := readSourceApproval(*dir, *pin)
	if e != nil {
		return e
	}
	b, e := localFilterBudget(*store, q.RAMMiB)
	if e != nil {
		return e
	}
	// Direct HTTPS with system trust; no proxy, redirects, cookies or external
	// URLs supplied by a caller. Bounded header, connect and whole response.
	tr := &http.Transport{DialContext: (&net.Dialer{Timeout: 5 * time.Second}).DialContext, TLSClientConfig: &tls.Config{MinVersion: tls.VersionTLS12}, TLSHandshakeTimeout: 5 * time.Second, ResponseHeaderTimeout: 10 * time.Second, MaxResponseHeaderBytes: 32768, DisableCompression: true, DisableKeepAlives: true}
	defer tr.CloseIdleConnections()
	h, e := runSourceUpdate(*dir, *pin, *store, b, tr)
	if e != nil {
		return e
	}
	fmt.Printf("generation=%s staged=1 router_changes=0\n", h)
	return nil
}
