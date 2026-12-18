package adaptive

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestAdaptiveNeedsUsableHTTPResponse(t *testing.T) {
	const host = "service.example.com"
	const control = "control.example.com"
	refused := ProbeResult{Blocked, "connect: refused"}
	ok := ProbeResult{Open, "http 200"}
	redirect := ProbeResult{Open, "http 302"}
	wrongCert := ProbeResult{Open, "http 302 wrong-cert"}
	serverError := ProbeResult{Open, "http 523"}
	cases := []struct {
		name                string
		direct, directRetry ProbeResult
		vpn, vpnRetry       ProbeResult
		control             ProbeResult
		hinted              bool
		want                Outcome
		reason              string
	}{
		{"wrong certificate through VPN", refused, refused, wrongCert, redirect, ok, false, ProbeUnknown, "http 302 wrong-cert"},
		{"wrong certificate on VPN retry", refused, refused, redirect, wrongCert, ok, false, ProbeUnknown, "http 302 wrong-cert"},
		{"wrong certificate on direct retry", refused, wrongCert, redirect, redirect, ok, false, ProbeUnknown, "http 302 wrong-cert"},
		{"hinted VPN wrong certificate", refused, refused, wrongCert, wrongCert, ok, true, ProbeUnknown, "http 302 wrong-cert"},
		{"direct application error", ProbeResult{Open, "http 500"}, ok, redirect, redirect, ok, false, ProbeUnknown, "http 500"},
		{"hinted direct application error", serverError, ok, redirect, redirect, ok, true, ProbeUnknown, "http 523"},
		{"application error on direct retry", refused, serverError, ok, ok, ok, false, ProbeUnknown, "http 523"},
		{"VPN application error", refused, refused, serverError, ok, ok, false, ProbeUnknown, "http 523"},
		{"VPN application error on retry", refused, refused, ok, serverError, ok, false, ProbeUnknown, "http 523"},
		{"hinted VPN application error", refused, refused, serverError, serverError, ok, true, ProbeUnknown, "http 523"},
		{"direct 403 and VPN application error", ProbeResult{Open, "http 403"}, ok, serverError, ok, ok, false, DirectOK, "http 403"},
		{"control application error", refused, refused, ok, ok, serverError, false, ProbeUnknown, "control sites"},
		{"valid VPN redirect", refused, refused, redirect, redirect, ok, false, Add, "http 302"},
		{"valid direct retry", refused, redirect, ok, ok, ok, false, DirectOK, "http 302"},
		{"compare direct certificate with verified VPN", wrongCert, wrongCert, ok, ok, ok, false, Add, "http 200"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := probeSequence{certScript: &certScript{results: map[string]ProbeResult{
				"wan " + host: tc.directRetry, "vpn " + host: tc.vpnRetry, "wan " + control: tc.control,
			}}, next: map[string][]ProbeResult{"wan " + host: {tc.direct}, "vpn " + host: {tc.vpn}}}
			cfg := DefaultConfig()
			cfg.WanDev, cfg.TunnelDev, cfg.Retry = "wan", "vpn", time.Millisecond
			cfg.Control = []string{control}
			e := New(cfg, p)
			if tc.hinted {
				e.SetHints(map[string]bool{host: true})
			}
			got := e.Check(context.Background(), host)
			if got.Outcome != tc.want || !strings.Contains(got.Why, tc.reason) {
				t.Fatalf("got %s (%s), want %s containing %q", got.Outcome, got.Why, tc.want, tc.reason)
			}
		})
	}
}

func TestAdaptiveHTTPSResponseEvidence(t *testing.T) {
	needRoot(t)
	for _, tc := range []struct {
		status int
		host   string
		want   Outcome
		reason string
	}{
		{523, "example.com", ProbeUnknown, "http 523"},
		{302, "foreign.example.net", ProbeUnknown, "http 302 wrong-cert"},
		{302, "example.com", DirectOK, "http 302"},
	} {
		p, closeServer := local(t, tc.status)
		cfg := DefaultConfig()
		cfg.WanDev = "lo"
		got := New(cfg, p).Check(context.Background(), tc.host)
		closeServer()
		if got.Outcome != tc.want || !strings.Contains(got.Why, tc.reason) {
			t.Errorf("%d %s: got %+v, want %s containing %q", tc.status, tc.host, got, tc.want, tc.reason)
		}
	}
}

func TestReconcileVPNServerErrorBreaksFailureStreak(t *testing.T) {
	const host = "service.example.com"
	const control = "control.example.com"
	now := time.Unix(1000, 0)
	refused := ProbeResult{Blocked, "connect: refused"}
	rc := ReconcileConfig{Batch: 1, Threshold: 3, TunnelDev: "vpn", VPNControl: []string{control}}
	p := &certScript{results: map[string]ProbeResult{
		"wan " + host: refused, "vpn " + host: ProbeResult{Open, "http 523"}, "vpn " + control: {Open, "http 200"},
	}}
	n := &Name{VPNFail: 2, LastVPNFail: now.Add(-time.Hour)}
	o := &Owned{Names: map[string]*Name{host: n}}
	removed, events := Reconcile(context.Background(), o, p, "wan", rc, now)
	if len(removed) != 0 || len(events) != 1 || !strings.Contains(events[0].Why, "http 523") ||
		n.VPNFail != 0 || !n.LastVPNFail.IsZero() {
		t.Fatalf("application error counted towards dropping a route: removed=%v events=%v name=%+v", removed, events, n)
	}

	p.results["vpn "+host] = refused
	p.results["vpn "+control] = ProbeResult{Open, "http 503"}
	removed, events = Reconcile(context.Background(), o, p, "wan", rc, now.Add(time.Hour))
	if len(removed) != 0 || len(events) != 2 || events[0].Event != "VPN_DOWN" || n.VPNFail != 0 {
		t.Fatalf("application error validated VPN controls: removed=%v events=%v name=%+v", removed, events, n)
	}
}

func TestOwnedDiscardsLegacyProbeStreaks(t *testing.T) {
	const host = "service.example.com"
	const previous = `{"names":{"service.example.com":{"dns_via":"vpn","added":"2026-12-01T00:00:00Z","streak":2,"last_ok":"2026-12-02T00:00:00Z","vpn_fail":2,"last_vpn_fail":"2026-12-02T00:00:00Z","why":"connect: refused"}},"refused":{"manual.example.com":"2026-12-02T00:00:00Z"}}`
	path := filepath.Join(t.TempDir(), "owned.json")
	if err := os.WriteFile(path, []byte(previous), 0o600); err != nil {
		t.Fatal(err)
	}
	o, err := LoadOwned(path)
	if err != nil {
		t.Fatal(err)
	}
	n := o.Names[host]
	if n == nil || n.Streak != 0 || !n.LastOK.IsZero() || n.VPNFail != 0 || !n.LastVPNFail.IsZero() ||
		n.DNSVia != "vpn" || n.Why != "connect: refused" || n.Added.IsZero() || len(o.Refused) != 1 {
		t.Fatalf("unexpected migrated ownership: %+v, refused=%v", n, o.Refused)
	}

	n.Streak, n.LastOK = 1, time.Unix(1000, 0)
	if err := o.Save(); err != nil {
		t.Fatal(err)
	}
	reloaded, err := LoadOwned(path)
	if err != nil {
		t.Fatal(err)
	}
	if n := reloaded.Names[host]; n.Streak != 1 || n.LastOK.IsZero() {
		t.Fatalf("new verified streak lost on restart: %+v", n)
	}
}
