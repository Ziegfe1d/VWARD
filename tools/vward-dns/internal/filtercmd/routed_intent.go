package filtercmd

import (
	"bytes"
	"crypto/sha256"
	"crypto/tls"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
)

// NativeDNSPath corresponds to an already admitted, interface-bound resolver.
// This does not grant authority to change a native route.
type NativeDNSPath struct {
	Dial      DialContext
	Bootstrap func(string) (netip.Addr, error)
}

// OpenRoutedIntentServicePlan binds distinct service scopes to their existing
// native exits. Even a catalog endpoint selected by both exits receives separate
// bootstrap resolution and HTTP transports, preventing cross-pool reuse.
func OpenRoutedIntentServicePlan(intent, catalog, inventory string, zones []string, paths map[string]NativeDNSPath, config *tls.Config) (*ServicePlan, []NativeServiceScope, error) {
	no := errors.New("routed DoH admission inputs unverified")
	if config == nil || config.InsecureSkipVerify {
		return nil, nil, no
	}
	a, e := boundedPrivateFile(intent)
	if e != nil {
		return nil, nil, e
	}
	b, e := boundedPrivateFile(catalog)
	if e != nil {
		return nil, nil, e
	}
	c, e := readIntentInventory(inventory)
	if e != nil {
		return nil, nil, e
	}
	raw, e := compileSavedIntent(a, b, c, func(string) bool { return true }, func(string) (netip.Addr, error) { return netip.MustParseAddr("192.0.2.1"), nil })
	if e != nil {
		return nil, nil, e
	}
	var doc serviceMapDocument
	if json.Unmarshal(raw, &doc) != nil {
		return nil, nil, no
	}
	scopes, e := nativeScopesForDocument(doc, zones)
	if e != nil || len(scopes) == 0 {
		return nil, nil, no
	}
	route := map[string]string{}
	for _, s := range scopes {
		path := paths[s.Exit]
		if (s.Exit != "isp" && s.Exit != "vpn") || path.Dial == nil || path.Bootstrap == nil {
			return nil, nil, no
		}
		route[s.ID] = s.Exit
	}
	// Before any real bootstrap, all domains and complete service ownership have
	// passed the original compiler and independent route classification.
	combined := &serviceMap{byName: map[string]*proxy.CustomUpstreamConfig{}, direct: map[*proxy.CustomUpstreamConfig]upstream.Upstream{}}
	ok := false
	defer func() {
		if !ok {
			combined.close()
		}
	}()
	digest := sha256.New()
	for _, exit := range []string{"isp", "vpn"} {
		sub := doc
		sub.Bindings = nil
		sub.Servers = nil
		used := map[string]bool{}
		for _, s := range doc.Bindings {
			if route[s.ID] == exit {
				sub.Bindings = append(sub.Bindings, s)
				used[s.Server] = true
			}
		}
		if len(sub.Bindings) == 0 {
			continue
		}
		path := paths[exit]
		hosts := map[string]netip.Addr{}
		for _, ep := range doc.Servers {
			if !used[ep.ID] {
				continue
			}
			u, e := parseScopedURL(ep.URL)
			if e != nil {
				return nil, nil, no
			}
			host := u.Hostname()
			ip, exists := hosts[host]
			if !exists {
				ip, e = path.Bootstrap(host)
				if e != nil {
					return nil, nil, errors.New("routed DoH bootstrap failed")
				}
				hosts[host] = ip
			}
			if _, e = parseScopedEndpoint(ep.URL, ip.String()); e != nil {
				return nil, nil, no
			}
			ep.Bootstrap = ip.String()
			sub.Servers = append(sub.Servers, ep)
		}
		contents, e := json.Marshal(sub)
		if e != nil || len(contents) > serviceMapLimit {
			return nil, nil, no
		}
		part, e := compileServiceMap(bytes.NewReader(contents), func(_ string, u *url.URL, ip netip.Addr) (upstream.Upstream, error) {
			return &dohUpstream{endpoint: u, client: newDoHClientWithDial(u, ip, config, path.Dial)}, nil
		})
		if e != nil {
			return nil, nil, e
		}
		for name, cfg := range part.byName {
			combined.byName[name] = cfg
		}
		for cfg, u := range part.direct {
			combined.direct[cfg] = u
		}
		combined.opened = append(combined.opened, part.opened...)
		digest.Write([]byte(exit + "\x00"))
		digest.Write(contents)
		digest.Write([]byte{0})
	}
	// Verify the exact persisted generation after both bootstraps. A concurrent
	// edit closes both candidate pools, and cannot install just one exit.
	aa, e := boundedPrivateFile(intent)
	if e != nil || !bytes.Equal(a, aa) {
		return nil, nil, errors.New("DoH intent changed")
	}
	bb, e := boundedPrivateFile(catalog)
	if e != nil || !bytes.Equal(b, bb) {
		return nil, nil, errors.New("DoH catalog changed")
	}
	cc, e := readIntentInventory(inventory)
	if e != nil || !bytes.Equal(c, cc) {
		return nil, nil, errors.New("service inventory changed")
	}
	ok = true
	return &ServicePlan{scope: combined, bindings: doc.Bindings, selection: selectedIntentDigest(doc), generation: doc.CatalogRevision, intentGeneration: doc.IntentGeneration, digest: hex.EncodeToString(digest.Sum(nil))}, scopes, nil
}
