package adaptive

import (
	"context"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

// dnsAutoPolicy derives permission to attach a DNS suffix from the live
// routes. It never changes a configured group.
type dnsAutoPolicy struct {
	tunnel                 string
	vpn, blocked, narrower map[string]bool
}

func readDNSAutoPolicy(m *ndm.Model, tunnel string) dnsAutoPolicy {
	p := dnsAutoPolicy{tunnel: tunnel}
	if m == nil || m.DoH == nil || m.DNSFilterMayApply || !IsDNSAutoTunnel(tunnel) {
		return p
	}
	for _, rule := range m.DNSOther {
		if !dnsAutoAllowsDNSProxySetting(rule) {
			return p
		}
	}
	p.vpn, p.blocked, p.narrower = map[string]bool{}, map[string]bool{}, map[string]bool{}
	addBlocked := func(raw string) bool {
		if raw == "" {
			return true
		}
		h := normalizeName(strings.TrimPrefix(raw, "*."))
		if h == "" {
			return false
		}
		p.blocked[h] = true
		for {
			_, parent, ok := strings.Cut(h, ".")
			if !ok || !strings.Contains(parent, ".") {
				break
			}
			p.narrower[parent] = true
			h = parent
		}
		return true
	}
	routes := make(map[string][]ndm.Route)
	for _, route := range m.Routes {
		routes[route.Group] = append(routes[route.Group], route)
	}
	for name, group := range m.Groups {
		if len(group.Other) != 0 {
			return dnsAutoPolicy{}
		}
		r := routes[name]
		onVPN := len(r) == 1 && strings.EqualFold(r[0].Target, tunnel) && (r[0].Options == "" || r[0].Options == "auto" || r[0].Options == ndm.GlobalDNSRouteExclusiveOptions)
		for _, raw := range group.Include {
			if h := normalizeName(raw); onVPN && h != "" {
				p.vpn[h] = true
			} else if !addBlocked(raw) {
				return dnsAutoPolicy{}
			}
		}
		for _, h := range group.Exclude {
			if !addBlocked(h) {
				return dnsAutoPolicy{}
			}
		}
	}
	for _, rule := range m.DoH {
		if !addBlocked(rule.Domain) {
			return dnsAutoPolicy{}
		}
	}
	return p
}

// Profile definitions do not activate a filter. Engine selection and profile
// assignments are separate commands, which still block automatic DNS.
// Rebind protection stays in the DNS path and continues to validate answers.
func dnsAutoAllowsDNSProxySetting(rule string) bool {
	f := strings.Fields(rule)
	switch strings.Join(f, " ") {
	case "rebind-protect", "rebind-protect auto", "rebind-protect strict", "no rebind-protect", "no filter engine":
		return true
	}
	if len(f) < 3 || f[0] != "filter" || f[1] != "profile" {
		return false
	}
	if len(f) == 3 {
		return true
	}
	switch f[3] {
	case "description":
		return len(f) >= 5
	case "dns53", "https", "tls":
		return len(f) >= 6 && f[4] == "upstream"
	case "intercept":
		return len(f) == 5 && f[4] == "enable" || len(f) == 6 && f[4] == "no" && f[5] == "enable"
	default:
		return false
	}
}

func IsDNSAutoTunnel(tunnel string) bool {
	return len(tunnel) == len("opkgtun0") && strings.HasPrefix(tunnel, "opkgtun") && tunnel[7] >= '0' && tunnel[7] <= '9'
}

func (p dnsAutoPolicy) allows(h string) bool {
	return h != "" && coveredBy(h, p.vpn) != "" && coveredBy(h, p.blocked) == "" && !p.narrower[h]
}

// VerifyDNSAutoScope checks the fresh running-config already read under the
// route lock by the DNS controller. Its caller owns the DNS rows, not the groups.
func VerifyDNSAutoScope(config, tunnel, scope string) bool {
	p := readDNSAutoPolicy(ndm.ParseRunning(config), tunnel)
	hosts := strings.Fields(scope)
	if len(hosts) == 0 || len(hosts) > 32 {
		return false
	}
	for _, h := range hosts {
		if normalizeName(h) != h || !p.allows(h) {
			return false
		}
	}
	return true
}

type dnsObservation struct {
	checkAfter time.Time
	validUntil time.Time
}

func (e *Engine) dnsAllowedLocked(h string, now time.Time) bool {
	refused := e.seen[h]
	return e.dnsPolicy.allows(h) && coveredBy(h, e.skip) == "" &&
		!(refused.res.Outcome == Skip && now.Before(refused.until))
}

// CheckConfiguredDNS tries a DNS-only repair for a name already covered by
// a VPN route. The normal route decision and owner lists are untouched.
func (e *Engine) CheckConfiguredDNS(ctx context.Context, h string) bool {
	h = normalizeName(h)
	if h == "" || ntpPool(h) || (!e.cfg.AllowRU && ruZone(h)) || routerOwn(h) || AdName(h) != "" {
		return false
	}
	now := e.Now()
	e.mu.Lock()
	observation := e.dnsObserved[h]
	if !e.dnsAllowedLocked(h, now) || now.Before(observation.checkAfter) {
		e.mu.Unlock()
		return false
	}
	if now.Before(observation.validUntil) {
		e.mu.Unlock()
		return false
	}
	if len(e.dnsObserved) >= 512 {
		for name, old := range e.dnsObserved {
			if !now.Before(old.validUntil) && !now.Before(old.checkAfter) {
				delete(e.dnsObserved, name)
			}
		}
		if len(e.dnsObserved) >= 512 {
			e.mu.Unlock()
			return false
		}
	}
	e.dnsObserved[h] = dnsObservation{checkAfter: now.Add(e.cfg.UnknownFor)}
	e.mu.Unlock()
	if !confirmedMissing(ctx, e.p, h) || !e.dnsBlocked(ctx, Result{Host: h}, ProbeResult{Unknown, "no address"}).DNSAuto {
		return false
	}
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.dnsAllowedLocked(h, e.Now()) {
		return false
	}
	e.dnsObserved[h] = dnsObservation{validUntil: now.Add(24 * time.Hour)}
	return true
}

// DNSAutoTargets includes separately confirmed names already routed to the
// VPN and previously learned names whose matching route still exists.
func (e *Engine) DNSAutoTargets(owned *Owned) []string {
	now := e.Now()
	e.mu.Lock()
	defer e.mu.Unlock()
	hosts := make(map[string]bool)
	for h, n := range owned.Names {
		if n != nil && n.DNSVia == e.dnsPolicy.tunnel && normalizeName(h) == h && AdName(h) == "" && e.dnsAllowedLocked(h, now) {
			hosts[h] = true
		}
	}
	for h, observation := range e.dnsObserved {
		if now.Before(observation.validUntil) && e.dnsAllowedLocked(h, now) {
			hosts[h] = true
		}
	}
	var ordered []string
	for h := range hosts {
		ordered = append(ordered, h)
	}
	sort.Strings(ordered)
	// A DNS attachment also covers descendants. Keep one rule when two
	// independently confirmed names are in the same suffix.
	var result []string
	for _, h := range ordered {
		overlap := false
		for _, other := range result {
			if strings.HasSuffix(other, "."+h) || strings.HasSuffix(h, "."+other) {
				overlap = true
				break
			}
		}
		if !overlap {
			result = append(result, h)
		}
		if len(result) == 32 {
			break
		}
	}
	return result
}

// SaveDNSAutoTargets publishes a bounded, atomic snapshot. Readers never
// use the diagnostic journal to decide which DNS bindings to write.
func SaveDNSAutoTargets(path, tunnel string, hosts []string) error {
	if path == "" {
		return nil
	}
	stat, err := os.ReadFile("/proc/self/stat")
	if err != nil {
		return err
	}
	after := strings.LastIndexByte(string(stat), ')')
	fields := strings.Fields(string(stat[after+1:]))
	if after < 0 || len(fields) < 20 {
		return os.ErrInvalid
	}
	data := "tunnel=" + tunnel + "\nowner=" + strconv.Itoa(os.Getpid()) +
		" " + fields[19] + "\nobserved=" + strconv.FormatInt(time.Now().Unix(), 10) + "\n"
	if len(hosts) != 0 {
		data += strings.Join(hosts, "\n") + "\n"
	}
	if old, err := os.ReadFile(path); err == nil && string(old) == data {
		return nil
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".vward-dns-auto-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	_, writeErr := f.WriteString(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	return os.Rename(f.Name(), path)
}
