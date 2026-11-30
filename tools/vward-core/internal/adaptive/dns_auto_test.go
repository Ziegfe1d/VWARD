package adaptive

import (
	"context"
	"net"
	"reflect"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

func TestDNSAutoTargetsRequireUnambiguousRouteAndSameTunnel(t *testing.T) {
	m := ndm.ParseRunning(`object-group fqdn AdaptiveAuto
 include one.example.org
 include other.example.org
 include not-owned.example.org
 include protected.example.org
 include competing.example.org
 include excluded.example.org
 exclude child.excluded.example.org
!
object-group fqdn OwnerList
 include child.competing.example.org
!
dns-proxy
 route object-group AdaptiveAuto OpkgTun0 auto
 https upstream https://dns.example.net/query domain protected.example.org
!
`)
	owned := &Owned{Names: map[string]*Name{
		"one.example.org":       {DNSVia: "opkgtun0"},
		"other.example.org":     {DNSVia: "opkgtun1"},
		"removed.example.org":   {DNSVia: "opkgtun0"},
		"protected.example.org": {DNSVia: "opkgtun0"},
		"competing.example.org": {DNSVia: "opkgtun0"},
		"excluded.example.org":  {DNSVia: "opkgtun0"},
	}}
	cfg := DefaultConfig()
	cfg.DNSAuto, cfg.TunnelDev = true, "opkgtun0"
	e := New(cfg, nil)
	e.SetConfig(m)
	if got := e.DNSAutoTargets(owned); !reflect.DeepEqual(got, []string{"one.example.org"}) {
		t.Fatalf("unsafe selection: %v", got)
	}
	cfg.TunnelDev = "opkgtun1"
	e = New(cfg, nil)
	e.SetConfig(m)
	if got := e.DNSAutoTargets(owned); len(got) != 0 {
		t.Fatalf("different VPN accepted: %v", got)
	}
}

type confirmedViaProber struct{ viaProber }

func (*confirmedViaProber) NameMissing(context.Context, string) bool { return true }

func TestConfiguredVPNNameGetsDNSOnly(t *testing.T) {
	const host = "app.configured.example.org"
	p := &confirmedViaProber{viaProber{via: map[string]string{host: "192.0.2.1"}}}
	cfg := DefaultConfig()
	cfg.DNSAuto, cfg.TunnelDev = true, "opkgtun0"
	cfg.DNSBlock = func() bool { return true }
	e := New(cfg, p)
	m := ndm.ParseRunning(`object-group fqdn OwnerList
 include configured.example.org
!
dns-proxy
 route object-group OwnerList OpkgTun0 auto
!
`)
	e.SetConfig(m)
	if r := e.Check(context.Background(), host); r.Outcome != Skip {
		t.Fatalf("owner's route must be retained: %+v", r)
	}
	if !e.CheckConfiguredDNS(context.Background(), host) {
		t.Fatal("DNS-only confirmation failed")
	}
	if got := e.DNSAutoTargets(&Owned{}); !reflect.DeepEqual(got, []string{host}) {
		t.Fatalf("confirmed name missing: %v", got)
	}
	if e.CheckConfiguredDNS(context.Background(), host) || len(p.probed) != 1 {
		t.Fatalf("an active name was probed again: %v", p.probed)
	}
	e.Refuse(host, time.Hour)
	if got := e.DNSAutoTargets(&Owned{}); len(got) != 0 {
		t.Fatalf("explicit removal left DNS attached: %v", got)
	}
	m.Routes[0].Target = "OpkgTun1"
	e.SetConfig(m)
	if got := e.DNSAutoTargets(&Owned{}); len(got) != 0 {
		t.Fatalf("old VPN evidence survived a route change: %v", got)
	}
}

func TestVerifyDNSAutoScopeRejectsUnfamiliarOrConflictingRules(t *testing.T) {
	const start = "object-group fqdn Route\n include example.org\n"
	const route = "!\ndns-proxy\n route object-group Route OpkgTun0 auto\n"
	for _, candidate := range []string{
		start + " exclude *.app.example.org\n" + route,
		start + " include extra example.org\n" + route,
		start + route + " filter unfamiliar-option\n",
		start + route + " route object-group Route ISP auto\n",
	} {
		if VerifyDNSAutoScope(candidate, "opkgtun0", "app.example.org") {
			t.Fatalf("unexpected permission for %q", candidate)
		}
	}
	if !VerifyDNSAutoScope(start+route, "opkgtun0", "app.example.org") {
		t.Fatal("unambiguous VPN rule refused")
	}
}

func TestNameMissingDoesNotLearnTransportError(t *testing.T) {
	p := NewProber(0, "")
	for _, err := range []*net.DNSError{
		{Err: "no such host", IsNotFound: true},
		{Err: "timeout", IsTimeout: true},
		{Err: "no response", IsTemporary: true},
	} {
		p.Lookup = func(context.Context, string) ([]net.IP, error) { return nil, err }
		if got := p.NameMissing(context.Background(), "site.example.org"); got != err.IsNotFound {
			t.Fatalf("%v: got %v", err, got)
		}
	}
}
