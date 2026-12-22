package filtercmd

import (
	"bytes"
	"crypto/tls"
	"encoding/json"
	"errors"
	"net/netip"
	"net/url"

	"github.com/AdguardTeam/dnsproxy/proxy"
	"github.com/AdguardTeam/dnsproxy/upstream"
)

// DispatchLab is unreachable in release builds. The tagged local acceptance
// binary can use the existing CGI/state transaction in this same executable.
func DispatchLab(args []string) (bool, error) { return labDispatch(args) }

// PrepareServicePlan is a private read-only configuration export; it never
// binds a socket, starts a resolver or changes running DNS or routes.
func PrepareServicePlan(args []string) error { return prepareServicePlan(args) }

type ServicePlan struct{ scope *serviceMap }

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
	var doc serviceMapDocument
	if err = json.Unmarshal(raw, &doc); err != nil {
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
	return &ServicePlan{scope: m}, len(doc.Bindings), nil
}

func (s *ServicePlan) Select(name string) *proxy.CustomUpstreamConfig {
	if s == nil {
		return nil
	}
	return s.scope.selectFor(name)
}

func (s *ServicePlan) Close() {
	if s != nil {
		s.scope.close()
	}
}
