package filtercmd

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"syscall"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
	"golang.org/x/sys/unix"
)

const serviceMapLimit = 128 << 10

var serviceName = regexp.MustCompile(`^[a-z0-9][a-z0-9.@_-]{0,62}$`)
var serviceServerID = regexp.MustCompile(`^(legacy|s[1-9][0-9]{0,7})$`)
var serviceDoHPath = regexp.MustCompile(`^(/[A-Za-z0-9._~/-]*)?$`)

type serviceEndpoint struct {
	ID        string `json:"id"`
	URL       string `json:"url"`
	Bootstrap string `json:"bootstrap"`
}

type serviceBinding struct {
	ID      string   `json:"id"`
	Server  string   `json:"server"`
	Domains []string `json:"domains"`
	Mode    string   `json:"mode,omitempty"`
}

type serviceMapDocument struct {
	IntentGeneration uint64            `json:"intent_generation,omitempty"`
	IntentSHA256     string            `json:"intent_sha256,omitempty"`
	InventorySHA256  string            `json:"inventory_sha256,omitempty"`
	CatalogRevision  uint64            `json:"catalog_revision,omitempty"`
	CatalogSHA256    string            `json:"catalog_sha256,omitempty"`
	Schema           int               `json:"schema"`
	Servers          []serviceEndpoint `json:"servers"`
	Bindings         []serviceBinding  `json:"bindings"`
}

type resolvedServiceEndpoint struct {
	u  *url.URL
	ip netip.Addr
}

type serviceMap struct {
	byName map[string]*proxy.CustomUpstreamConfig
	direct map[*proxy.CustomUpstreamConfig]upstream.Upstream
	opened []*proxy.CustomUpstreamConfig
}

func (s *serviceMap) selectFor(name string) *proxy.CustomUpstreamConfig {
	if s == nil {
		return nil
	}
	for tail := hostname(name); ; {
		if c := s.byName[tail]; c != nil {
			return c
		}
		_, n, found := strings.Cut(tail, ".")
		if !found {
			return nil
		}
		tail = n
	}
}

func (s *serviceMap) close() {
	if s != nil {
		for _, c := range s.opened {
			_ = c.Close()
		}
	}
}

// This is a private, local, precompiled input. A catalog entry by itself
// cannot activate a domain or authorize a fallback route.
func parseScopedURL(raw string) (*url.URL, error) {
	e := errors.New("scoped DoH endpoint requires a valid HTTPS address")
	if len(raw) > 480 {
		return nil, e
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.Fragment != "" ||
		u.ForceQuery || u.RawPath != "" || !serviceDoHPath.MatchString(u.Path) || !validName(hostname(u.Hostname())) {
		return nil, e
	}
	for _, p := range strings.Split(u.Path, "/") {
		if p == "." || p == ".." {
			return nil, e
		}
	}
	host := hostname(u.Hostname())
	port := u.Port()
	if port != "" {
		p, pErr := strconv.ParseUint(port, 10, 16)
		if pErr != nil || p == 0 {
			return nil, e
		}
		u.Host = net.JoinHostPort(host, strconv.FormatUint(p, 10))
	} else {
		if strings.HasSuffix(u.Host, ":") {
			return nil, e
		}
		u.Host = host
	}
	return u, nil
}

func parseScopedEndpoint(raw, bootstrap string) (resolvedServiceEndpoint, error) {
	u, err := parseScopedURL(raw)
	if err != nil {
		return resolvedServiceEndpoint{}, err
	}
	ip, ierr := netip.ParseAddr(bootstrap)
	if len(bootstrap) > 64 || ierr != nil || ip.Zone() != "" || !ip.Unmap().IsGlobalUnicast() || ip.Unmap().IsLoopback() {
		return resolvedServiceEndpoint{}, errors.New("scoped DoH endpoint requires a fixed bootstrap IP")
	}
	return resolvedServiceEndpoint{u: u, ip: ip.Unmap()}, nil
}

// Reject ambiguous JSON before creating runtime clients. The standard
// decoder otherwise accepts the last spelling of duplicate struct keys.
func unambiguousPlan(d *json.Decoder, depth int) bool {
	if depth > 8 {
		return false
	}
	t, err := d.Token()
	if err != nil {
		return false
	}
	tag, start := t.(json.Delim)
	if !start {
		return true
	}
	switch tag {
	case '{':
		seen := map[string]bool{}
		for d.More() {
			x, e := d.Token()
			k, ok := x.(string)
			if e != nil || !ok || seen[k] || strings.ToLower(k) != k {
				return false
			}
			seen[k] = true
			if !unambiguousPlan(d, depth+1) {
				return false
			}
		}
		end, e := d.Token()
		return e == nil && end == json.Delim('}')
	case '[':
		for d.More() {
			if !unambiguousPlan(d, depth+1) {
				return false
			}
		}
		end, e := d.Token()
		return e == nil && end == json.Delim(']')
	default:
		return false
	}
}

func compileServiceMap(r io.Reader, factory func(string, *url.URL, netip.Addr) (upstream.Upstream, error)) (*serviceMap, error) {
	return compileServiceMapWith(r, parseScopedEndpoint, factory)
}

func compileServiceMapWith(r io.Reader, endpoint func(string, string) (resolvedServiceEndpoint, error), factory func(string, *url.URL, netip.Addr) (upstream.Upstream, error)) (*serviceMap, error) {
	raw, err := io.ReadAll(io.LimitReader(r, serviceMapLimit+1))
	if err != nil || len(raw) > serviceMapLimit {
		return nil, errors.New("invalid scoped DoH configuration")
	}
	reader := bytes.NewReader(raw)
	scan := json.NewDecoder(reader)
	if !unambiguousPlan(scan, 0) || scan.Decode(new(any)) != io.EOF {
		return nil, errors.New("ambiguous scoped DoH configuration")
	}
	_, _ = reader.Seek(0, io.SeekStart)
	dec := json.NewDecoder(reader)
	dec.DisallowUnknownFields()
	var doc serviceMapDocument
	if dec.Decode(&doc) != nil || dec.Decode(new(any)) != io.EOF || doc.Schema != 1 ||
		len(doc.Servers) > 32 || len(doc.Bindings) > 64 {
		return nil, errors.New("invalid scoped DoH configuration")
	}
	ep := make(map[string]resolvedServiceEndpoint, len(doc.Servers))
	for _, row := range doc.Servers {
		u, err := endpoint(row.URL, row.Bootstrap)
		if err != nil || !serviceServerID.MatchString(row.ID) || ep[row.ID].u != nil {
			return nil, errors.New("invalid or duplicate scoped DoH endpoint")
		}
		ep[row.ID] = u
	}
	owners := map[string]string{}
	services := map[string]bool{}
	used := map[string]bool{}
	bindServer := map[string]string{}
	for _, b := range doc.Bindings {
		if !serviceName.MatchString(b.ID) || services[b.ID] || ep[b.Server].u == nil ||
			len(b.Domains) == 0 || len(b.Domains) > 64 {
			return nil, errors.New("invalid scoped DoH binding")
		}
		switch b.Mode {
		case "", "auto", "vpn", "isp", "wait":
		default:
			return nil, errors.New("invalid fallback mode")
		}
		services[b.ID] = true
		used[b.Server] = true
		bindServer[b.ID] = b.Server
		for _, d := range b.Domains {
			zone := hostname(d)
			if !validName(zone) || zone != d || owners[zone] != "" || len(owners) >= 1024 {
				return nil, errors.New("invalid or duplicate scoped DNS domain")
			}
			owners[zone] = b.ID
		}
	}
	for d, id := range owners {
		for tail := d; ; {
			_, parent, found := strings.Cut(tail, ".")
			if !found {
				break
			}
			if x := owners[parent]; x != "" && x != id {
				return nil, errors.New("different scoped services overlap")
			}
			tail = parent
		}
	}
	m := &serviceMap{byName: make(map[string]*proxy.CustomUpstreamConfig, len(owners)), direct: make(map[*proxy.CustomUpstreamConfig]upstream.Upstream)}
	byServer := map[string]*proxy.CustomUpstreamConfig{}
	for id := range used {
		ready, err := factory(id, ep[id].u, ep[id].ip)
		if err != nil || ready == nil {
			m.close()
			return nil, errors.New("could not prepare scoped DoH endpoint")
		}
		c := proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{ready}}, false, 0, false)
		byServer[id] = c
		m.direct[c] = ready
		m.opened = append(m.opened, c)
	}
	for d, owner := range owners {
		m.byName[d] = byServer[bindServer[owner]]
	}
	return m, nil
}

func openServiceMap(path string) (*os.File, error) {
	e := errors.New("scoped DoH configuration is not an owned private plain file")
	fd, err := unix.Open(path, unix.O_RDONLY|unix.O_NONBLOCK|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0)
	if err != nil {
		return nil, e
	}
	f := os.NewFile(uintptr(fd), "private scoped DoH configuration")
	st, err := f.Stat()
	if err == nil && st.Mode().IsRegular() && (st.Mode().Perm() == 0600 || st.Mode().Perm() == 0400) &&
		st.Size() <= serviceMapLimit && int(st.Sys().(*syscall.Stat_t).Uid) == os.Geteuid() {
		return f, nil
	}
	_ = f.Close()
	return nil, e
}
