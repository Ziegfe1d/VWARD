//go:build linux && vward_doh_lab

package filtercmd

// The scoped transaction stays in the explicitly tagged Linux lab
// binary. Nothing here inspects or changes client attachment, FIB or Keenetic.
import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"

	"github.com/AdguardTeam/dnsproxy/upstream"
	"github.com/miekg/dns"
	"golang.org/x/sys/unix"
)

type labFactory func(string, *url.URL, netip.Addr) (upstream.Upstream, error)
type labInventory struct {
	Schema     int                 `json:"schema"`
	Services   map[string][]string `json:"services"`
	Bootstraps map[string]string   `json:"bootstraps"`
}
type labSelection struct {
	Server string `json:"server"`
	Mode   string `json:"mode"`
}
type labSaved struct {
	Schema         int                     `json:"schema"`
	Generation     uint64                  `json:"generation"`
	InventorySHA   string                  `json:"inventory_sha256"`
	Bindings       map[string]labSelection `json:"bindings"`
	EndpointHashes map[string]string       `json:"endpoint_sha256"`
}
type labCommand struct {
	Op              string `json:"op"`
	Token           string `json:"token,omitempty"`
	CatalogRevision uint64 `json:"catalog_revision,omitempty"`
	Service         string `json:"service,omitempty"`
	Server          string `json:"server,omitempty"`
	Mode            string `json:"mode,omitempty"`
	Confirm         bool   `json:"confirm,omitempty"`
}
type labReadback struct {
	OK              bool                    `json:"ok"`
	Scope           string                  `json:"scope,omitempty"`
	Error           string                  `json:"error,omitempty"`
	Generation      uint64                  `json:"generation"`
	CatalogRevision uint64                  `json:"catalog_revision"`
	Token           string                  `json:"token,omitempty"`
	Bindings        map[string]labSelection `json:"bindings,omitempty"`
	Services        []string                `json:"services,omitempty"`
	Domains         map[string][]string     `json:"domains,omitempty"`
}
type labGeneration struct {
	dir, path, catalog, inventoryPath, inventorySHA string
	inventory                                       labInventory
	lock                                            *os.File
	factory                                         labFactory
	tx                                              sync.Mutex
	active                                          sync.RWMutex
	current                                         *serviceMap
	saved                                           labSaved
	raw                                             []byte
	uncertain                                       bool
}

func labHash(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }
func labDecode(raw []byte, v any) bool {
	if len(raw) == 0 || len(raw) > serviceMapLimit {
		return false
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	if !unambiguousPlan(dec, 0) || dec.Decode(new(any)) != io.EOF {
		return false
	}
	dec = json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	return dec.Decode(v) == nil && dec.Decode(new(any)) == io.EOF
}
func labFailure(code string) labReadback { return labReadback{Error: code} }
func labMode(s string) bool              { return s == "auto" || s == "vpn" || s == "isp" || s == "wait" }

func openLabGeneration(dir, catalog, inventory string, makeUpstream labFactory) (*labGeneration, error) {
	no := errors.New("lab generation prerequisites unverified")
	if privateControlPath(filepath.Join(dir, "control")) != nil || !filepath.IsAbs(dir) || filepath.Clean(dir) != dir || makeUpstream == nil {
		return nil, no
	}
	fd, e := unix.Open(filepath.Join(dir, "generation.lock"), unix.O_RDWR|unix.O_CREAT|unix.O_CLOEXEC|unix.O_NOFOLLOW, 0600)
	if e != nil {
		return nil, no
	}
	g := &labGeneration{dir: dir, path: filepath.Join(dir, "generation.json"), catalog: catalog, inventoryPath: inventory, factory: makeUpstream, lock: os.NewFile(uintptr(fd), "generation.lock")}
	fail := func() (*labGeneration, error) { g.close(); return nil, no }
	var st unix.Stat_t
	if unix.Fstat(fd, &st) != nil || st.Mode != (unix.S_IFREG|0600) || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 || unix.Flock(fd, unix.LOCK_EX|unix.LOCK_NB) != nil {
		return fail()
	}
	inv, e := boundedPrivateFile(inventory)
	if e != nil || !labDecode(inv, &g.inventory) || !g.validInventory() {
		return fail()
	}
	g.inventorySHA = labHash(inv)
	g.saved = labSaved{Schema: 1, InventorySHA: g.inventorySHA, Bindings: map[string]labSelection{}, EndpointHashes: map[string]string{}}
	if _, e = os.Lstat(g.path); !os.IsNotExist(e) {
		g.raw, e = boundedPrivateFile(g.path)
		if e != nil || !labDecode(g.raw, &g.saved) || g.saved.Schema != 1 || g.saved.Generation == 0 || g.saved.InventorySHA != g.inventorySHA || g.saved.Bindings == nil || g.saved.EndpointHashes == nil {
			return fail()
		}
	}
	_, addresses, _, e := g.catalogNow()
	if e != nil {
		return fail()
	}
	if len(g.saved.Bindings) > 0 {
		if !labMatches(g.saved, addresses) {
			return fail()
		}
		var opened map[string]upstream.Upstream
		g.current, opened, e = g.compile(g.saved, addresses)
		// Durable prior selections must stay scoped even when their upstream is
		// offline after restart. Probe is a gate for new mutations, not rollback.
		if e != nil || len(opened) == 0 {
			return fail()
		}
	} else if len(g.saved.EndpointHashes) != 0 {
		return fail()
	}
	return g, nil
}

// Lab transports are physically isolated to local TLS fixtures. This never
// relaxes the production scoped endpoint parser or accepts an OS bootstrap.
func labEndpoint(raw, bootstrap string) (resolvedServiceEndpoint, error) {
	u, e := parseScopedURL(raw)
	ip, ie := netip.ParseAddr(bootstrap)
	if e != nil || ie != nil || ip.Zone() != "" || !(ip == netip.IPv6Loopback() || ip == loopback) {
		return resolvedServiceEndpoint{}, errors.New("lab endpoint is not loopback")
	}
	port, pe := strconv.ParseUint(u.Port(), 10, 16)
	if pe != nil || port < 1024 {
		return resolvedServiceEndpoint{}, errors.New("lab endpoint requires a high port")
	}
	return resolvedServiceEndpoint{u: u, ip: ip}, nil
}

func (g *labGeneration) validInventory() bool {
	if g.inventory.Schema != 1 || len(g.inventory.Services) == 0 || len(g.inventory.Services) > 64 || len(g.inventory.Bootstraps) == 0 || len(g.inventory.Bootstraps) > 32 {
		return false
	}
	owners := map[string]bool{}
	for id, domains := range g.inventory.Services {
		if !serviceName.MatchString(id) || len(domains) == 0 || len(domains) > 64 {
			return false
		}
		for _, d := range domains {
			if !validName(d) || owners[d] || len(owners) >= 1024 {
				return false
			}
			owners[d] = true
		}
	}
	for id, ip := range g.inventory.Bootstraps {
		if id == "legacy" || !serviceServerID.MatchString(id) {
			return false
		}
		if _, e := labEndpoint("https://lab.invalid:8443/dns-query", ip); e != nil {
			return false
		}
	}
	return true
}
func (g *labGeneration) close() {
	g.active.Lock()
	defer g.active.Unlock()
	g.current.close()
	g.current = nil
	if g.lock != nil {
		_ = g.lock.Close()
		g.lock = nil
	}
}
func (g *labGeneration) catalogNow() (uint64, map[string]string, string, error) {
	// Before the first added server the console has no private catalog at all.
	if _, e := os.Lstat(g.catalog); os.IsNotExist(e) {
		return 0, map[string]string{}, labHash(nil), nil
	}
	raw, e := boundedPrivateFile(g.catalog)
	if e != nil {
		return 0, nil, "", e
	}
	n, rows, e := loadCatalogSnapshot(raw)
	return n, rows, labHash(raw), e
}
func labMatches(s labSaved, cat map[string]string) bool {
	seen := map[string]bool{}
	for _, sel := range s.Bindings {
		server := sel.Server
		if !labMode(sel.Mode) || cat[server] == "" || s.EndpointHashes[server] != labHash([]byte(cat[server])) {
			return false
		}
		seen[server] = true
	}
	return len(seen) == len(s.EndpointHashes)
}
func (g *labGeneration) fingerprints() (uint64, map[string]string, string, string) {
	if g.uncertain {
		return 0, nil, "", "generation_unverified"
	}
	now, e := boundedPrivateFile(g.inventoryPath)
	if e != nil || labHash(now) != g.inventorySHA {
		return 0, nil, "", "inventory_unverified"
	}
	if !g.sameSaved() {
		return 0, nil, "", "generation_unverified"
	}
	n, rows, digest, e := g.catalogNow()
	if e != nil || !labMatches(g.saved, rows) {
		return 0, nil, "", "catalog_unverified"
	}
	return n, rows, digest, ""
}
func (g *labGeneration) sameSaved() bool {
	if g.raw == nil {
		_, e := os.Lstat(g.path)
		return os.IsNotExist(e)
	}
	raw, e := boundedPrivateFile(g.path)
	return e == nil && bytes.Equal(raw, g.raw)
}
func (g *labGeneration) view(rev uint64, digest string) labReadback {
	out := labReadback{OK: true, Scope: "linux_loopback_only", Generation: g.saved.Generation, CatalogRevision: rev,
		Token: labHash(append([]byte(digest+g.inventorySHA), g.raw...)), Bindings: map[string]labSelection{}, Domains: map[string][]string{}}
	for k, v := range g.saved.Bindings {
		out.Bindings[k] = v
		out.Domains[k] = append([]string(nil), g.inventory.Services[k]...)
	}
	for k := range g.inventory.Services {
		out.Services = append(out.Services, k)
	}
	sort.Strings(out.Services)
	return out
}
func (g *labGeneration) status() labReadback {
	g.tx.Lock()
	defer g.tx.Unlock()
	n, _, d, fail := g.fingerprints()
	if fail != "" {
		return labFailure(fail)
	}
	return g.view(n, d)
}

func (g *labGeneration) compile(s labSaved, addresses map[string]string) (*serviceMap, map[string]upstream.Upstream, error) {
	if len(s.Bindings) == 0 {
		return nil, nil, nil
	}
	doc := serviceMapDocument{Schema: 1}
	for id, sel := range s.Bindings {
		doc.Bindings = append(doc.Bindings, serviceBinding{ID: id, Server: sel.Server, Domains: g.inventory.Services[id]})
	}
	for id := range s.EndpointHashes {
		doc.Servers = append(doc.Servers, serviceEndpoint{ID: id, URL: addresses[id], Bootstrap: g.inventory.Bootstraps[id]})
	}
	raw, e := json.Marshal(doc)
	if e != nil {
		return nil, nil, e
	}
	clients := map[string]upstream.Upstream{}
	rout, e := compileServiceMapWith(bytes.NewReader(raw), labEndpoint, func(id string, u *url.URL, ip netip.Addr) (upstream.Upstream, error) {
		c, e := g.factory(id, u, ip)
		if e == nil {
			clients[id] = c
		}
		return c, e
	})
	return rout, clients, e
}

func (g *labGeneration) apply(c labCommand) labReadback {
	g.tx.Lock()
	defer g.tx.Unlock()
	n, addresses, d, fail := g.fingerprints()
	if fail != "" {
		return labFailure(fail)
	}
	prior := g.view(n, d)
	if c.Token != prior.Token {
		return labFailure("stale_generation")
	}
	if c.CatalogRevision != n {
		return labFailure("stale_catalog")
	}
	s := labSaved{Schema: 1, Generation: g.saved.Generation + 1, InventorySHA: g.inventorySHA, Bindings: prior.Bindings, EndpointHashes: map[string]string{}}
	if s.Generation == 0 {
		return labFailure("generation_exhausted")
	}
	switch c.Op {
	case "bind", "bind-all":
		if !labMode(c.Mode) || addresses[c.Server] == "" || g.inventory.Bootstraps[c.Server] == "" {
			return labFailure("invalid_selection")
		}
		if c.Op == "bind" {
			if c.Confirm || g.inventory.Services[c.Service] == nil {
				return labFailure("unknown_service")
			}
			s.Bindings[c.Service] = labSelection{Server: c.Server, Mode: c.Mode}
		} else {
			if !c.Confirm {
				return labFailure("confirmation_required")
			}
			if c.Service != "" {
				return labFailure("invalid_selection")
			}
			for id := range g.inventory.Services {
				s.Bindings[id] = labSelection{Server: c.Server, Mode: c.Mode}
			}
		}
	case "clear":
		if c.Confirm || c.Mode != "" || c.Server != "" || g.inventory.Services[c.Service] == nil {
			return labFailure("invalid_selection")
		}
		delete(s.Bindings, c.Service)
	default:
		return labFailure("invalid_operation")
	}
	for _, v := range s.Bindings {
		s.EndpointHashes[v.Server] = labHash([]byte(addresses[v.Server]))
	}
	next, clients, e := g.compile(s, addresses)
	if e != nil {
		return labFailure("scope_unverified")
	}
	retain := false
	defer func() {
		if !retain {
			next.close()
		}
	}()
	// Probe each selected service through its selected upstream. This
	// proves the real upstream exchange, not client routes or the fallback.
	if c.Server != "" && !g.probeSelection(clients[c.Server], c) {
		return labFailure("upstream_unverified")
	}
	if nextN, _, nextD, err := g.fingerprints(); err != "" || nextN != n || nextD != d {
		return labFailure("precondition_changed")
	}
	raw, e := json.Marshal(s)
	if e != nil || len(raw) >= serviceMapLimit {
		return labFailure("generation_unverified")
	}
	raw = append(raw, '\n')
	renamed, e := g.publish(raw)
	if e != nil {
		if renamed {
			g.uncertain = true
		} // retain old live scope, never report success
		return labFailure("generation_unverified")
	}
	g.active.Lock()
	old := g.current
	g.current = next
	g.saved = s
	g.raw = raw
	g.active.Unlock()
	retain = true
	old.close()
	if got, _ := boundedPrivateFile(g.path); !bytes.Equal(got, raw) {
		g.uncertain = true
		return labFailure("generation_unverified")
	}
	return g.view(n, d)
}
func (g *labGeneration) probeSelection(u upstream.Upstream, c labCommand) bool {
	if c.Op == "bind" {
		return labProbe(u, g.inventory.Services[c.Service][0])
	}
	// One A/AAAA pair per selected service, bounded by 64 known service IDs
	// and the upstream client's total timeout (including its connection queue).
	checks := make(chan bool, len(g.inventory.Services))
	for _, domains := range g.inventory.Services {
		go func(d string) { checks <- labProbe(u, d) }(domains[0])
	}
	ok := true
	for range g.inventory.Services {
		if !<-checks {
			ok = false
		}
	}
	return ok
}

func labProbe(c upstream.Upstream, domain string) bool {
	if c == nil || domain == "" {
		return false
	}
	pass := make(chan bool, 2)
	for _, typ := range []uint16{dns.TypeA, dns.TypeAAAA} {
		go func(qtype uint16) {
			r, e := c.Exchange(new(dns.Msg).SetQuestion(dns.Fqdn(domain), qtype))
			pass <- e == nil && r != nil && r.Rcode == dns.RcodeSuccess
		}(typ)
	}
	a, b := <-pass, <-pass
	return a && b
}
func (g *labGeneration) publish(raw []byte) (bool, error) {
	f, e := os.CreateTemp(g.dir, ".generation-")
	if e != nil {
		return false, e
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if _, e = f.Write(raw); e != nil {
		return false, e
	}
	if e = f.Sync(); e != nil {
		return false, e
	}
	if e = f.Close(); e != nil {
		return false, e
	}
	if !g.sameSaved() {
		return false, errors.New("generation changed")
	}
	if e = os.Rename(f.Name(), g.path); e != nil {
		return false, e
	}
	dir, e := os.Open(g.dir)
	if e != nil {
		return true, e
	}
	defer dir.Close()
	return true, dir.Sync()
}

// Decode only fixed bounded identifiers; never accept an endpoint or path from
// browser or socket input. Extra bytes and a duplicate member are not allowed.
func decodeLabCommand(raw []byte, c *labCommand) bool {
	return len(raw) <= 4096 && labDecode(raw, c) && c.Op != "" && len(c.Token) <= 64 && len(c.Service) <= 63 && len(c.Server) <= 9 && len(c.Mode) <= 4 && !strings.ContainsAny(c.Op, "\r\n")
}
