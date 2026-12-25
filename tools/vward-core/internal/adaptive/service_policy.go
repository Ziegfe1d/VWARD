package adaptive

import (
	"context"
	"crypto/sha256"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"time"
)

type CatalogService struct {
	ID                  string              `json:"id"`
	Domains             []string            `json:"domains"`
	RoutingDependencies []ServiceDependency `json:"routing_dependencies,omitempty"`
}

// ServiceCatalog reuses the panel catalog as an index of possible membership.
// The catalog does not identify required functions or prove that a service is blocked.
type ServiceCatalog struct {
	domains map[string]map[string]bool
	owners  map[string][]string
}

func NewServiceCatalog(services []CatalogService) (*ServiceCatalog, error) {
	index := &ServiceCatalog{domains: make(map[string]map[string]bool), owners: make(map[string][]string)}
	for _, service := range services {
		if service.ID == "" || index.domains[service.ID] != nil {
			return nil, fmt.Errorf("invalid or duplicate catalog service %q", service.ID)
		}
		names := make(map[string]bool)
		for _, raw := range service.Domains {
			name := normalizeName(raw)
			if name == "" || names[name] {
				continue
			}
			names[name] = true
			index.owners[name] = append(index.owners[name], service.ID)
		}
		index.domains[service.ID] = names
	}
	return index, nil
}

// ServiceIDs returns all catalog identities, including services with no
// functional local binding. Used only to detect alias ambiguity.
func (c *ServiceCatalog) ServiceIDs() []string {
	ids := make([]string, 0, len(c.domains))
	for id := range c.domains {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	return ids
}

// ServiceForHost maps a captured DNS name to at most one service. A catalog
// match establishes scope eligibility, independently of probes and policy.
func (c *ServiceCatalog) ServiceForHost(raw string) string { return c.serviceForHost(raw, false) }

func (c *ServiceCatalog) serviceForHost(raw string, explicitVPN bool) string {
	host := normalizeName(raw)
	if host == "" || routerOwn(host) || (!explicitVPN && ruZone(host)) || AdName(host) != "" || SharedCDN(host) != "" {
		return ""
	}
	for domain := host; domain != ""; {
		if owners := c.owners[domain]; len(owners) != 0 {
			if len(owners) == 1 && !c.conflicts(owners[0], domain) {
				return owners[0]
			}
			return ""
		}
		_, domain, _ = strings.Cut(domain, ".")
	}
	return ""
}

type ServicePolicy string

const (
	ServiceUnknown      ServicePolicy = ""
	ServicePerDomain    ServicePolicy = "per_domain"
	ServiceDirect       ServicePolicy = "direct"
	ServiceManualDirect ServicePolicy = "manual_direct"
	ServiceManualVPN    ServicePolicy = "manual_vpn"
	ServiceTrustedVPN   ServicePolicy = "trusted_vpn"
	ServiceAutomaticVPN ServicePolicy = "automatic_vpn"
)

type ServiceDependency struct {
	Host      string `json:"host"`
	Required  bool   `json:"required"`
	Excluded  bool   `json:"excluded"`
	ProbePath string `json:"probe_path,omitempty"`
}

type ServiceEvidence struct {
	Direct        ProbeResult `json:"direct"`
	VPN           ProbeResult `json:"vpn"`
	DirectRetry   ProbeResult `json:"direct_retry"`
	VPNRetry      ProbeResult `json:"vpn_retry"`
	DirectControl bool        `json:"direct_control"`
	DNSBlocked    bool        `json:"dns_blocked"` // confirmed negative DNS via WAN and resolved via VPN
}

type ServicePolicyInput struct {
	Service           string                     `json:"service"`
	Dependencies      []ServiceDependency        `json:"dependencies"`
	Conflicts         []string                   `json:"conflicts"`
	Probes            map[string]ServiceEvidence `json:"probes"`
	Policy            ServicePolicy              `json:"policy"`
	PerDomain         bool                       `json:"per_domain"`
	AutomaticDisabled bool                       `json:"automatic_disabled"`
	TunnelDown        bool                       `json:"tunnel_down"`
	Nightly           bool                       `json:"nightly"`
	CheckedAt         time.Time                  `json:"checked_at"`
	LastSuccess       time.Time                  `json:"last_success"`
	DirectStreak      int                        `json:"direct_streak"`
	RecoveryScope     string                     `json:"recovery_scope,omitempty"`
}

type ServicePolicyDecision struct {
	Policy        ServicePolicy `json:"policy"`
	Domains       []string      `json:"domains,omitempty"`
	Exclude       []string      `json:"exclude,omitempty"`
	Unresolved    []string      `json:"unresolved,omitempty"`
	EvidenceHost  string        `json:"evidence_host,omitempty"`
	RequireVPN    bool          `json:"require_vpn"`
	BlockWAN      bool          `json:"block_wan"`
	Incomplete    bool          `json:"incomplete,omitempty"`
	DirectStreak  int           `json:"direct_streak"`
	LastSuccess   time.Time     `json:"last_success"`
	RecoveryScope string        `json:"recovery_scope,omitempty"`
}

func vpnPolicy(policy ServicePolicy) bool {
	return policy == ServiceManualVPN || policy == ServiceTrustedVPN || policy == ServiceAutomaticVPN
}

func serviceResponds(result ProbeResult) bool {
	code := HTTPCode(result.Why)
	return result.Verdict == Open && len(code) == 3 && code[0] == '2' && !Suspect(result)
}

func (e ServiceEvidence) requiresVPN() bool {
	if !serviceResponds(e.VPN) || WrongCert(e.Direct) || WrongCert(e.DirectRetry) {
		return false
	}
	if e.DNSBlocked {
		return true
	}
	if e.Direct.Verdict == Blocked &&
		(HTTPCode(e.Direct.Why) == "451" || hasMark(e.Direct.Why, "region")) {
		return true
	}
	return e.DirectControl && e.Direct.Verdict == Blocked && e.DirectRetry.Verdict == Blocked &&
		serviceResponds(e.VPNRetry)
}

// A suffix rule covers its children. Treat foreign parents and children as
// overlaps, even if a more specific catalog entry points to this service.
func domainsOverlap(a, b string) bool {
	return a == b || strings.HasSuffix(a, "."+b) || strings.HasSuffix(b, "."+a)
}

func (c *ServiceCatalog) conflicts(service, host string) bool {
	for other, owners := range c.owners {
		if !domainsOverlap(host, other) {
			continue
		}
		for _, owner := range owners {
			if owner != service {
				return true
			}
		}
	}
	return false
}

// DecideObserved is the foreground path for a captured name. Its evidence is
// used once and only for that known member. The round collecting evidence
// across required functions uses Decide directly.
func (c *ServiceCatalog) DecideObserved(in ServicePolicyInput, observed Result) (ServicePolicyDecision, error) {
	if in.Nightly {
		return ServicePolicyDecision{}, fmt.Errorf("a captured name cannot complete a service recovery round")
	}
	in.Probes = nil
	if owner, _ := c.MemberService(observed.Host); owner == in.Service && observed.Outcome == Add {
		host := normalizeName(observed.Host)
		var scope string
		for _, dep := range in.Dependencies {
			name := normalizeName(dep.Host)
			if suffixOf(host, []string{name}) == "" {
				continue
			}
			if dep.Excluded {
				scope = ""
				break
			}
			if dep.Required && len(name) > len(scope) {
				scope = name
			}
		}
		if scope != "" {
			in.Probes = map[string]ServiceEvidence{scope: observed.ServiceEvidence}
		}
	}
	return c.Decide(in)
}

// RecheckService obtains one independent WAN observation for each mandatory
// function. The caller supplies a WAN-bound probe and invokes this once for a
// complete scheduled round.
func (c *ServiceCatalog) RecheckService(ctx context.Context, in ServicePolicyInput, probe func(context.Context, string, string) ProbeResult) (ServicePolicyDecision, error) {
	in.Nightly = true
	in.Probes = make(map[string]ServiceEvidence)
	out, err := c.Decide(in)
	if err != nil || in.PerDomain || in.Policy != ServiceAutomaticVPN {
		return out, err
	}
	for _, endpoint := range serviceEndpoints(in.Dependencies) {
		host, path, _ := strings.Cut(endpoint, "\x00")
		if !containsDomain(out.Domains, host) {
			continue
		}
		prior, checked := in.Probes[host]
		if checked && !serviceResponds(prior.Direct) {
			continue
		}
		result := ProbeResult{Unknown, "functional endpoint unavailable"}
		if pathOK(path) && ctx.Err() == nil {
			result = probe(ctx, host, path)
		}
		in.Probes[host] = ServiceEvidence{Direct: result}
	}
	return c.Decide(in)
}

func serviceEndpoints(dependencies []ServiceDependency) []string {
	endpoints := make(map[string]bool)
	for _, entry := range dependencies {
		if entry.Required {
			endpoints[normalizeName(entry.Host)+"\x00"+entry.ProbePath] = true
		}
	}
	sorted := make([]string, 0, len(endpoints))
	for key := range endpoints {
		sorted = append(sorted, key)
	}
	sort.Strings(sorted)
	return sorted
}

func pathOK(path string) bool {
	if len(path) == 0 || len(path) > 512 || path[0] != '/' || strings.HasPrefix(path, "//") ||
		strings.ContainsAny(path, "\r\n\t ") {
		return false
	}
	u, err := url.ParseRequestURI(path)
	return err == nil && u.Host == "" && u.Fragment == ""
}

// Decide produces a proposed policy from explicit functional evidence. A caller
// still has to verify ownership, route capabilities and commit the whole change.
func (c *ServiceCatalog) Decide(in ServicePolicyInput) (ServicePolicyDecision, error) {
	out := ServicePolicyDecision{Policy: in.Policy, DirectStreak: in.DirectStreak, LastSuccess: in.LastSuccess, RecoveryScope: in.RecoveryScope}
	catalog, ok := c.domains[in.Service]
	if !ok {
		return out, fmt.Errorf("unknown catalog service %q", in.Service)
	}
	switch in.Policy {
	case ServiceUnknown, ServiceDirect, ServiceManualDirect, ServiceManualVPN, ServiceTrustedVPN, ServiceAutomaticVPN:
	default:
		return out, fmt.Errorf("unknown service policy %q", in.Policy)
	}
	if in.PerDomain {
		out.Policy = ServicePerDomain
		return out, nil
	}
	if in.Policy == ServiceManualDirect {
		return out, nil
	}

	excluded := make(map[string]bool)
	dependencies := make(map[string]bool)
	mandatory := make(map[string]bool)
	for _, entry := range in.Dependencies {
		host := normalizeName(entry.Host)
		if host == "" {
			return out, fmt.Errorf("invalid dependency %q", entry.Host)
		}
		if entry.Required {
			mandatory[host] = true
		}
		if entry.Excluded || AdName(host) != "" {
			excluded[host] = true
			continue
		}
		dependencies[host] = true
	}
	var required []string
	var domains []string
	var conflicts []string
	for _, raw := range in.Conflicts {
		name := normalizeName(raw)
		if name == "" {
			return out, fmt.Errorf("invalid conflicting domain %q", raw)
		}
		conflicts = append(conflicts, name)
	}
	for host := range mandatory {
		required = append(required, host)
	}
	for host := range dependencies {
		foreign := false
		for _, name := range conflicts {
			foreign = foreign || domainsOverlap(host, name)
		}
		switch {
		case coveredBy(host, excluded) != "":
		case coveredBy(host, catalog) == "", routerOwn(host), (in.Policy != ServiceManualVPN && ruZone(host)), suffixOf(host, sharedCDN) != "",
			foreign, c.conflicts(in.Service, host):
			out.Unresolved = append(out.Unresolved, host)
		default:
			domains = append(domains, host)
		}
	}
	sort.Strings(domains)
	sort.Strings(required)
	sort.Strings(out.Unresolved)
	if !in.AutomaticDisabled && !vpnPolicy(out.Policy) && requiredInScope(required, domains) {
		for _, host := range required {
			if !in.Probes[host].requiresVPN() {
				continue
			}
			out.Policy, out.EvidenceHost = ServiceAutomaticVPN, host
			break
		}
	}
	if in.Nightly && in.Policy == ServiceAutomaticVPN {
		reconcileService(&out, in, required, domains)
	}
	if vpnPolicy(out.Policy) {
		out.Domains = domains
		out.Incomplete = !requiredInScope(required, domains)
		for host := range excluded {
			if suffixOf(host, domains) != "" {
				out.Exclude = append(out.Exclude, host)
			}
		}
		sort.Strings(out.Exclude)
		out.RequireVPN, out.BlockWAN = true, in.TunnelDown
	}
	return out, nil
}

func containsDomain(sorted []string, name string) bool {
	i := sort.SearchStrings(sorted, name)
	return i < len(sorted) && sorted[i] == name
}

func requiredInScope(required, domains []string) bool {
	for _, host := range required {
		if !containsDomain(domains, host) {
			return false
		}
	}
	return len(required) > 0
}

func reconcileService(out *ServicePolicyDecision, in ServicePolicyInput, required, domains []string) {
	scope := fmt.Sprintf("%x", sha256.Sum256([]byte(strings.Join(serviceEndpoints(in.Dependencies), "\n"))))
	if out.RecoveryScope != scope {
		out.RecoveryScope, out.DirectStreak, out.LastSuccess = scope, 0, time.Time{}
	}
	complete := requiredInScope(required, domains)
	for _, host := range required {
		complete = complete && serviceResponds(in.Probes[host].Direct)
	}
	if !complete {
		out.DirectStreak, out.LastSuccess = 0, time.Time{}
		return
	}
	reconcile := DefaultReconcile()
	if in.CheckedAt.IsZero() || (!out.LastSuccess.IsZero() && in.CheckedAt.Sub(out.LastSuccess) < reconcile.MinGap) {
		return
	}
	out.DirectStreak++
	out.LastSuccess = in.CheckedAt
	if out.DirectStreak >= reconcile.Threshold {
		out.Policy = ServiceDirect
		out.DirectStreak, out.LastSuccess = 0, time.Time{}
	}
}
