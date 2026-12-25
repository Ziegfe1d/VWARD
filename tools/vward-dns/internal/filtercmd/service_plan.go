package filtercmd

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/Ziegfe1d/VWARD/tools/vward-dns/internal/dohpolicy"
	"github.com/miekg/dns"
	"net"
	"net/netip"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
)

// DispatchLab is unreachable in release builds. The tagged local acceptance
// binary can use the existing CGI/state transaction in this same executable.
func DispatchLab(args []string) (bool, error) { return labDispatch(args) }

// PrepareServicePlan is a private read-only configuration export; it never
// binds a socket, starts a resolver or changes running DNS or routes.
func PrepareServicePlan(args []string) error { return prepareServicePlan(args) }

type ServicePlan struct {
	mu               sync.RWMutex
	selection        string
	suspended        bool
	fallback         map[string]scopedOrdinary
	scope            *serviceMap
	bindings         []serviceBinding
	generation       uint64
	intentGeneration uint64
	digest           string
}

// OpenServicePlan only constructs clients, using the existing admitted
// resolver's bound dialer. No system resolver, alternate server, or unbound
// retry is provided. tlsConfig is supplied by the owning resolver/test.
func OpenServicePlan(path, catalog string, eligible func(string) bool, config *tls.Config, dial DialContext) (*ServicePlan, int, error) {
	if eligible == nil || config == nil || dial == nil || config.InsecureSkipVerify {
		return nil, 0, errors.New("scoped DoH admission inputs unverified")
	}
	raw, err := checkedPreparedInput(path, catalog)
	if err != nil {
		return nil, 0, err
	}
	// Intent-backed runtime plans are only constructible from current persisted
	// settings, not a stale prepared file supplied to the older entry point.
	var check serviceMapDocument
	if json.Unmarshal(raw, &check) != nil || check.IntentGeneration != 0 || check.IntentSHA256 != "" || check.InventorySHA256 != "" {
		return nil, 0, errors.New("current saved intent required")
	}
	return openServicePlanBytes(raw, eligible, config, dial)
}

func openServicePlanBytes(raw []byte, eligible func(string) bool, config *tls.Config, dial DialContext) (*ServicePlan, int, error) {
	if eligible == nil || config == nil || dial == nil || config.InsecureSkipVerify {
		return nil, 0, errors.New("scoped DoH admission inputs unverified")
	}
	var doc serviceMapDocument
	if err := json.Unmarshal(raw, &doc); err != nil {
		return nil, 0, errors.New("invalid prepared service scope")
	}
	for _, b := range doc.Bindings {
		for _, domain := range b.Domains {
			if !eligible(domain) {
				return nil, 0, errors.New("DoH plan would expand the admitted DNS scope")
			}
		}
	}
	m, err := compileServiceMap(bytes.NewReader(raw), func(_ string, u *url.URL, ip netip.Addr) (upstream.Upstream, error) {
		return &dohUpstream{endpoint: u, client: newDoHClientWithDial(u, ip, config, dial)}, nil
	})
	if err != nil {
		return nil, 0, err
	}
	digest := sha256.Sum256(raw)
	return &ServicePlan{scope: m, bindings: doc.Bindings, selection: selectedIntentDigest(doc), generation: doc.CatalogRevision, intentGeneration: doc.IntentGeneration, digest: hex.EncodeToString(digest[:])}, len(doc.Bindings), nil
}

func (s *ServicePlan) Select(name string) *proxy.CustomUpstreamConfig {
	if s == nil {
		return nil
	}
	if f, ok := s.fallback[s.serviceOwner(name)]; ok && time.Now().Before(f.until) {
		return f.cfg
	}
	return s.scope.selectFor(name)
}

func (s *ServicePlan) Close() {
	if s != nil {
		s.scope.close()
	}
}

// ExchangeSelected performs a fresh request only against the endpoint selected
// for this name. It deliberately does not use a resolver cache or ordinary DNS.
func (s *ServicePlan) ExchangeSelected(q *dns.Msg) (*dns.Msg, error) {
	if s == nil || q == nil || len(q.Question) != 1 {
		return nil, errors.New("no selected endpoint")
	}
	u := s.scope.direct[s.scope.selectFor(q.Question[0].Name)]
	if u == nil {
		return nil, errors.New("no selected endpoint")
	}
	return u.Exchange(q)
}

// ServiceHealth describes endpoint DNS liveness, never a native client route.
// A plan change (including domains or endpoint URL) changes the exact digest.
type ServiceHealth struct {
	Service            string    `json:"service"`
	Server             string    `json:"server"`
	Plan               string    `json:"plan_sha256"`
	IntentGeneration   uint64    `json:"intent_generation,omitempty"`
	Mode               string    `json:"mode,omitempty"`
	CatalogRevision    uint64    `json:"catalog_revision"`
	Healthy            bool      `json:"healthy"`
	Usable             bool      `json:"usable"`
	Observed           bool      `json:"observed"`
	ClientPathVerified bool      `json:"client_path_verified"`
	Sampled            time.Time `json:"sampled"`
}

// ProbeService runs two direct TLS exchanges to the exact assigned endpoint,
// with one deterministic service domain and no ordinary DNS fallback. A
// valid negative response shows reachability; REFUSED/SERVFAIL do not.
// No domain names or private endpoint URL are emitted in the receipt.
func (s *ServicePlan) ProbeServiceAllowed(id string, allowed func(string) bool) (ServiceHealth, error) {
	return s.probeService(id, allowed)
}
func (s *ServicePlan) ProbeService(id string) (ServiceHealth, error) { return s.probeService(id, nil) }
func (s *ServicePlan) probeService(id string, allowed func(string) bool) (ServiceHealth, error) {
	if s == nil {
		return ServiceHealth{}, errors.New("no selected plan")
	}
	for _, b := range s.bindings {
		if b.ID != id {
			continue
		}
		out := ServiceHealth{Service: id, Server: b.Server, Plan: s.digest, CatalogRevision: s.generation, IntentGeneration: s.intentGeneration, Mode: b.Mode}
		chosen := healthName(b, allowed)
		if chosen == "" {
			out.Sampled = time.Now()
			return out, nil
		}
		out.Observed = true
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			q := new(dns.Msg).SetQuestion(dns.Fqdn(chosen), qt)
			m, e := s.ExchangeSelected(q)
			if e != nil || m == nil || (m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError) {
				out.Sampled = time.Now()
				return out, nil
			}
			if m.Rcode == dns.RcodeSuccess && positiveServiceAnswer(m, q.Question[0]) {
				out.Usable = true
			}
		}
		out.Healthy = true
		out.Sampled = time.Now()
		return out, nil
	}
	return ServiceHealth{}, errors.New("service not in selected plan")
}

// Observation binds the endpoint measurement to the immutable plan digest,
// never to a user-facing card or another service's endpoint status.
func (h ServiceHealth) Observation() dohpolicy.Observation {
	generation := h.IntentGeneration
	if generation == 0 {
		generation = h.CatalogRevision
	}
	return dohpolicy.Observation{Identity: dohpolicy.Identity{Service: h.Service, Scope: h.Plan, Generation: generation}, Sampled: h.Sampled, Healthy: h.Healthy}
}

// Hold protects the selected plan through the complete client exchange;
// Replace waits for admitted in-flight requests before closing old clients.
func (s *ServicePlan) Hold() func() {
	if s == nil {
		return func() {}
	}
	s.mu.RLock()
	return s.mu.RUnlock
}
func (s *ServicePlan) Selection() string { return s.selection }
func (s *ServicePlan) AllHealthy(allowed ...func(string) bool) bool {
	var check func(string) bool
	if len(allowed) == 1 {
		check = allowed[0]
	}
	for _, b := range s.bindings {
		h, e := s.probeService(b.ID, check)
		if e != nil || !h.Healthy || !h.Usable {
			return false
		}
	}
	return true
}
func (s *ServicePlan) Replace(next *ServicePlan) {
	s.mu.Lock()
	defer s.mu.Unlock()
	old := s.scope
	s.scope = next.scope
	next.scope = nil
	s.bindings = next.bindings
	s.generation = next.generation
	s.intentGeneration = next.intentGeneration
	s.digest = next.digest
	s.selection = next.selection
	s.suspended = false
	s.fallback = nil
	old.close()
}

// A previously active scoped DoH deployment may not silently fall back to
// the ordinary resolver during a process replacement awaiting fresh approval.
func NewSuspendedServicePlan() *ServicePlan { return &ServicePlan{suspended: true} }
func (s *ServicePlan) Suspended() bool      { return s != nil && s.suspended }

// DNS-only fallback is scoped to the same already admitted bound ordinary
// resolver, never the default/system DNS or another selected DoH endpoint.
type scopedOrdinary struct {
	cfg   *proxy.CustomUpstreamConfig
	up    upstream.Upstream
	until time.Time
}
type ScopedService struct{ ID, Mode string }

func (s *ServicePlan) Services() []ScopedService {
	if s == nil {
		return nil
	}
	out := make([]ScopedService, 0, len(s.bindings))
	for _, b := range s.bindings {
		out = append(out, ScopedService{b.ID, b.Mode})
	}
	return out
}
func (s *ServicePlan) serviceOwner(name string) string {
	if len(s.fallback) == 0 {
		return ""
	}
	name = hostname(name)
	for _, b := range s.bindings {
		for _, d := range b.Domains {
			if name == d || strings.HasSuffix(name, "."+d) {
				return b.ID
			}
		}
	}
	return ""
}

// Caller supplies only the specific tunnel-bound ordinary upstream, after
// fresh independent scope evidence and an observed DNS response. Lease is
// checked at every request; an expired receipt cannot select ordinary DNS.
func (s *ServicePlan) SetScopedOrdinary(id string, u upstream.Upstream, until time.Time) {
	s.setScopedOrdinary(id, u, until, "vpn")
}

// SetScopedProviderOrdinary is reserved for callers proving the exact existing
// provider scope and service-specific prior and current ordinary DNS response.
// This does not authorize a change of native routes or ordinary egress.
func (s *ServicePlan) SetScopedProviderOrdinary(id string, u upstream.Upstream, until time.Time) {
	s.setScopedOrdinary(id, u, until, "isp")
}
func (s *ServicePlan) setScopedOrdinary(id string, u upstream.Upstream, until time.Time, mode string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if u == nil || !until.After(time.Now()) {
		delete(s.fallback, id)
		return
	}
	found := false
	for _, b := range s.bindings {
		if b.ID == id && (b.Mode == mode || b.Mode == "auto") {
			found = true
		}
	}
	if !found {
		return
	}
	if s.fallback == nil {
		s.fallback = map[string]scopedOrdinary{}
	}
	f, ok := s.fallback[id]
	if !ok {
		f = scopedOrdinary{cfg: proxy.NewCustomUpstreamConfig(&proxy.UpstreamConfig{Upstreams: []upstream.Upstream{u}}, false, 0, false), up: u}
	}
	f.until = until
	s.fallback[id] = f
}
func (s *ServicePlan) ExchangeEffective(q *dns.Msg) (*dns.Msg, error) {
	if s != nil && q != nil && len(q.Question) == 1 {
		if f, ok := s.fallback[s.serviceOwner(q.Question[0].Name)]; ok && time.Now().Before(f.until) {
			return f.up.Exchange(q)
		}
	}
	return s.ExchangeSelected(q)
}
func healthName(b serviceBinding, allowed func(string) bool) string {
	names := append([]string(nil), b.Domains...)
	sort.Strings(names)
	for i, n := range names {
		if n == b.ID {
			names[0], names[i] = names[i], names[0]
			break
		}
	}
	for _, n := range names {
		if allowed == nil || allowed(n) {
			return n
		}
	}
	return ""
}

// OrdinaryHealthy checks both DNS types, requires a valid positive answer to
// at least one, and never asks a blocked name. It is resolver liveness, not
// proof of a native client data path.
func (s *ServicePlan) OrdinaryHealthy(id string, u upstream.Upstream, allowed func(string) bool) bool {
	if s == nil || u == nil {
		return false
	}
	for _, b := range s.bindings {
		if b.ID != id {
			continue
		}
		name := healthName(b, allowed)
		if name == "" {
			return false
		}
		positive := false
		for _, qt := range []uint16{dns.TypeA, dns.TypeAAAA} {
			q := new(dns.Msg).SetQuestion(dns.Fqdn(name), qt)
			m, e := u.Exchange(q)
			if e != nil || m == nil || !m.Response || m.Truncated || m.Id != q.Id || len(m.Question) != 1 || m.Question[0] != q.Question[0] || (m.Rcode != dns.RcodeSuccess && m.Rcode != dns.RcodeNameError) {
				return false
			}
			if m.Rcode == dns.RcodeSuccess && positiveServiceAnswer(m, q.Question[0]) {
				positive = true
			}
		}
		return positive
	}
	return false
}

func positiveServiceAnswer(m *dns.Msg, q dns.Question) bool {
	name := strings.ToLower(q.Name)
	seen := map[string]bool{}
	for i := 0; i < 8; i++ {
		if seen[name] {
			return false
		}
		seen[name] = true
		next := ""
		found := false
		for _, rr := range m.Answer {
			if !strings.EqualFold(rr.Header().Name, name) || rr.Header().Class != q.Qclass {
				continue
			}
			var ip net.IP
			switch x := rr.(type) {
			case *dns.A:
				if q.Qtype == dns.TypeA {
					ip = x.A
				}
			case *dns.AAAA:
				if q.Qtype == dns.TypeAAAA {
					ip = x.AAAA
				}
			case *dns.CNAME:
				target := strings.ToLower(x.Target)
				if next != "" && next != target {
					return false
				}
				next = target
			}
			if ip != nil && ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() {
				found = true
			}
		}
		if found {
			return next == ""
		}
		if next == "" {
			return false
		}
		name = next
	}
	return false
}
