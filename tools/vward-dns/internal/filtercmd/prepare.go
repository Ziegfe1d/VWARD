package filtercmd

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/AdguardTeam/dnsproxy/upstream"
)

type preparationUpstream struct {
	ID        string `json:"id"`
	Bootstrap string `json:"bootstrap"`
}

type planPreparation struct {
	Schema    int                   `json:"schema"`
	Revision  uint64                `json:"revision"`
	Upstreams []preparationUpstream `json:"upstreams"`
	Bindings  []serviceBinding      `json:"bindings"`
}

func (p *planPreparation) decode(raw []byte) error {
	if len(raw) == 0 || len(raw) > serviceMapLimit {
		return errors.New("invalid private preparation request")
	}
	d := json.NewDecoder(bytes.NewReader(raw))
	if !unambiguousPlan(d, 0) || d.Decode(new(any)) != io.EOF {
		return errors.New("ambiguous private preparation request")
	}
	d = json.NewDecoder(bytes.NewReader(raw))
	d.DisallowUnknownFields()
	if d.Decode(p) != nil || d.Decode(new(any)) != io.EOF || p.Schema != 1 || p.Revision == 0 || p.Revision > 99999999 ||
		len(p.Upstreams) == 0 || len(p.Upstreams) > 32 || len(p.Bindings) == 0 || len(p.Bindings) > 64 {
		return errors.New("invalid private preparation request")
	}
	return nil
}

func boundedPrivateFile(path string) ([]byte, error) {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, errors.New("private input path required")
	}
	f, err := openServiceMap(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	raw, err := io.ReadAll(io.LimitReader(f, serviceMapLimit+1))
	if err != nil || len(raw) > serviceMapLimit {
		return nil, errors.New("could not read private input")
	}
	return raw, nil
}

func loadCatalogSnapshot(raw []byte) (rev uint64, addresses map[string]string, err error) {
	no := errors.New("invalid saved DoH catalog snapshot")
	if len(raw) == 0 || len(raw) > 32768 || raw[len(raw)-1] != '\n' {
		return 0, nil, no
	}
	rows := strings.Split(string(raw[:len(raw)-1]), "\n")
	marker := strings.Split(rows[0], "\t")
	if len(marker) != 2 || marker[0] != "VWARD_DOH_CATALOG_V1" || len(rows) > 33 {
		return 0, nil, no
	}
	r, e := strconv.ParseUint(marker[1], 10, 32)
	if e != nil || r == 0 || r > 99999999 || strconv.FormatUint(r, 10) != marker[1] {
		return 0, nil, no
	}
	addresses = map[string]string{}
	used := map[string]bool{}
	for _, row := range rows[1:] {
		f := strings.Split(row, "\t")
		if len(f) != 2 || !serviceServerID.MatchString(f[0]) || f[0] == "legacy" || addresses[f[0]] != "" || used[f[1]] {
			return 0, nil, no
		}
		id, e := strconv.ParseUint(f[0][1:], 10, 32)
		if e != nil || id > r {
			return 0, nil, no
		}
		if _, e := parseScopedURL(f[1]); e != nil {
			return 0, nil, no
		}
		addresses[f[0]] = f[1]
		used[f[1]] = true
	}
	return r, addresses, nil
}

func privatePlanWrite(path string, raw []byte) error {
	no := errors.New("private plan destination not available or already exists")
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return no
	}
	dir := filepath.Dir(path)
	st, err := os.Lstat(dir)
	if err != nil || !st.IsDir() || st.Mode().Perm() != 0700 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() {
		return no
	}
	f, err := os.CreateTemp(dir, ".doh-plan-*")
	if err != nil {
		return no
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, err = f.Write(raw); err != nil || f.Sync() != nil || f.Close() != nil {
		return no
	}
	// Link publishes a complete file and never replaces an existing plan.
	if err = os.Link(f.Name(), path); err != nil {
		return no
	}
	d, err := os.Open(dir)
	if err != nil {
		return no
	}
	defer d.Close()
	return d.Sync()
}

// prepareServicePlan exports an immutable draft from a checked catalog
// revision, selection and fixed bootstrap. It writes no service preferences,
// listener state, native configuration, or route. An activation gate is separate.
func prepareServicePlan(args []string) error {
	fs := flag.NewFlagSet("prepare-service-plan", flag.ContinueOnError)
	catalog := fs.String("catalog", "", "owned private saved DoH catalog")
	request := fs.String("request", "", "owned private prepared domain and bootstrap request")
	output := fs.String("output", "", "new private JSON plan, never overwritten")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if fs.NArg() != 0 {
		return errors.New("unexpected preparation argument")
	}
	cat, err := boundedPrivateFile(*catalog)
	if err != nil {
		return err
	}
	r, addresses, err := loadCatalogSnapshot(cat)
	if err != nil {
		return err
	}
	req, err := boundedPrivateFile(*request)
	if err != nil {
		return err
	}
	var selected planPreparation
	if err = selected.decode(req); err != nil {
		return err
	}
	if selected.Revision != r {
		return errors.New("saved DoH catalog revision changed")
	}
	digest := sha256.Sum256(cat)
	doc := serviceMapDocument{Schema: 1, CatalogRevision: r, CatalogSHA256: hex.EncodeToString(digest[:]), Bindings: selected.Bindings}
	used := map[string]bool{}
	for _, v := range selected.Upstreams {
		if addresses[v.ID] == "" || used[v.ID] {
			return errors.New("saved DoH endpoint not uniquely selected")
		}
		used[v.ID] = true
		doc.Servers = append(doc.Servers, serviceEndpoint{ID: v.ID, URL: addresses[v.ID], Bootstrap: v.Bootstrap})
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return errors.New("could not prepare private plan")
	}
	// Check the same parser the actual listener uses; validity is not a DNS
	// exchange, current state, proof of liveness, or permission to attach.
	m, err := compileServiceMap(bytes.NewReader(raw), func(_ string, e *url.URL, _ netip.Addr) (upstream.Upstream, error) {
		return &dohUpstream{endpoint: e, client: &http.Client{}}, nil
	})
	if err != nil {
		return err
	}
	m.close()
	return privatePlanWrite(*output, append(raw, '\n'))
}

func checkedPreparedInput(plan, catalog string) ([]byte, error) {
	no := errors.New("prepared DoH plan does not match the saved catalog")
	data, err := boundedPrivateFile(plan)
	if err != nil {
		return nil, err
	}
	cat, err := boundedPrivateFile(catalog)
	if err != nil {
		return nil, err
	}
	r, addresses, err := loadCatalogSnapshot(cat)
	if err != nil {
		return nil, err
	}
	var doc serviceMapDocument
	d := json.NewDecoder(bytes.NewReader(data))
	if !unambiguousPlan(d, 0) || d.Decode(new(any)) != io.EOF {
		return nil, no
	}
	d = json.NewDecoder(bytes.NewReader(data))
	d.DisallowUnknownFields()
	digest := sha256.Sum256(cat)
	if d.Decode(&doc) != nil || doc.Schema != 1 || doc.CatalogRevision != r || doc.CatalogSHA256 != hex.EncodeToString(digest[:]) {
		return nil, no
	}
	for _, v := range doc.Servers {
		if addresses[v.ID] == "" || addresses[v.ID] != v.URL {
			return nil, no
		}
	}
	return data, nil
}
