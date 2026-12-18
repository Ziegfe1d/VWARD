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
		start + route + " filter engine public\n",
		start + route + " filter profile Test\n filter assign interface profile Bridge0 Test\n",
		start + route + " filter assign host preset 02:00:00:00:00:01 opendns-family\n",
		start + route + " filter profile Test unfamiliar\n",
		start + route + " rebind-protect unfamiliar\n",
		start + route + "!\nip hotspot host 02:00:00:00:00:01 filter profile Test\n",
		start + route + "!\nip hotspot\n host 02:00:00:00:00:01 filter profile Test\n",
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

func TestVerifyDNSAutoScopeAcceptsUnassignedProfiles(t *testing.T) {
	const config = `interface OpkgTun0
!
object-group fqdn Site
 include app.example.org
!
dns-proxy
 route object-group Site OpkgTun0 auto
 filter profile Test
 filter profile Test description "Test profile"
 filter profile Test dns53 upstream 192.0.2.1
 filter profile Test intercept enable
`
	for _, policy := range []string{"rebind-protect auto", "rebind-protect strict", "no filter engine"} {
		if !VerifyDNSAutoScope(config+" "+policy+"\n!\n", "opkgtun0", "app.example.org") {
			t.Errorf("unambiguous VPN route refused with %q", policy)
		}
	}
}

func TestDNSAutoTargetsRespondToFilterPolicyInRCI(t *testing.T) {
	const routes = `"route":[{"object-group":"Route","interface":"OpkgTun0","auto":true}]`
	const host = "app.example.org"
	cfg := DefaultConfig()
	cfg.DNSAuto, cfg.TunnelDev = true, "opkgtun0"
	e := New(cfg, nil)
	owned := &Owned{Names: map[string]*Name{host: {DNSVia: cfg.TunnelDev}}}
	model := ndm.ParseRunning("object-group fqdn Route\n include " + host + "\n!\n")
	for _, tc := range []struct {
		filter string
		count  int
	}{
		{`,"filter":{"profile":[{"name":"Test"}],"engine":"","assign":{"host":{"profile":[]}}}`, 1},
		{`,"filter":{"engine":"public","profile":[{"name":"Test"}]}`, 0},
		{`,"filter":{"assign":{"interface":{"profile":[{"name":"Test"}]}}}`, 0},
		{`,"filter":"unknown"`, 0},
		{"", 1},
	} {
		if err := ndm.DNSProxyFromRCI([]byte("{"+routes+tc.filter+"}"), model); err != nil {
			t.Fatal(err)
		}
		e.SetConfig(model)
		if got := e.DNSAutoTargets(owned); len(got) != tc.count {
			t.Errorf("RCI %q: got %v, want %d target(s)", tc.filter, got, tc.count)
		}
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
