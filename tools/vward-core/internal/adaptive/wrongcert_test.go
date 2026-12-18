package adaptive

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"
)

// certScript returns the actual verdict and certificate marker, unlike scripted
// (which only varies Verdict). It lets these tests exercise the production
// wrong-cert path without making network requests.
type certScript struct {
	mu      sync.Mutex
	results map[string]ProbeResult
	calls   []string
}

func (p *certScript) Probe(_ context.Context, host, dev string) ProbeResult {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := dev + " " + host
	p.calls = append(p.calls, key)
	if r, ok := p.results[key]; ok {
		return r
	}
	return ProbeResult{Unknown, "not scripted"}
}

func (p *certScript) count(key string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	n := 0
	for _, call := range p.calls {
		if call == key {
			n++
		}
	}
	return n
}

type probeSequence struct {
	*certScript
	next map[string][]ProbeResult
}

func (p probeSequence) Probe(ctx context.Context, host, dev string) ProbeResult {
	p.mu.Lock()
	key := dev + " " + host
	if values := p.next[key]; len(values) != 0 {
		p.next[key] = values[1:]
		p.calls = append(p.calls, key)
		p.mu.Unlock()
		return values[0]
	}
	p.mu.Unlock()
	return p.certScript.Probe(ctx, host, dev)
}

func TestProbeDecisionsRequireTheExpectedCertificate(t *testing.T) {
	const host = "cert.example.com"
	const control = "control.example.com"
	ok := ProbeResult{Open, "http 200"}
	wrong := ProbeResult{Open, "http 200 wrong-cert"}
	wrongBlock := ProbeResult{Blocked, "http 451 wrong-cert"}
	timeout := ProbeResult{Blocked, "connect: timeout"}
	for _, tc := range []struct {
		name        string
		direct, vpn []ProbeResult
		control     ProbeResult
		hint        bool
		want        Outcome
	}{
		{"wrong VPN certificate after WAN timeout", []ProbeResult{timeout, timeout}, []ProbeResult{wrong, wrong}, ok, false, ProbeUnknown},
		{"wrong certificate on the VPN retry", []ProbeResult{timeout, timeout}, []ProbeResult{ok, wrong}, ok, false, ProbeUnknown},
		{"wrong certificate on the WAN retry", []ProbeResult{timeout, wrong}, []ProbeResult{ok, ok}, ok, false, ProbeUnknown},
		{"wrong TLS identity on a denial page", []ProbeResult{wrongBlock}, []ProbeResult{ok, ok}, ok, false, ProbeUnknown},
		{"wrong certificate on a hinted VPN probe", []ProbeResult{timeout}, []ProbeResult{wrong}, ok, true, ProbeUnknown},
		{"wrong certificate on the WAN control", []ProbeResult{timeout, timeout}, []ProbeResult{ok, ok}, wrong, false, ProbeUnknown},
		{"verified direct retry", []ProbeResult{timeout, ok}, []ProbeResult{ok, ok}, ok, false, DirectOK},
		{"verified VPN replies after WAN timeout", []ProbeResult{timeout, timeout}, []ProbeResult{ok, ok}, ok, false, Add},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := probeSequence{&certScript{results: map[string]ProbeResult{"wan " + control: tc.control}},
				map[string][]ProbeResult{"wan " + host: tc.direct, "vpn " + host: tc.vpn}}
			cfg := DefaultConfig()
			cfg.WanDev, cfg.TunnelDev, cfg.Retry = "wan", "vpn", 0
			cfg.Control = []string{control}
			e := New(cfg, p)
			if tc.hint {
				e.SetHints(map[string]bool{host: true})
			}
			got := e.Check(context.Background(), host)
			if got.Outcome != tc.want {
				t.Fatalf("outcome = %s (%s), want %s", got.Outcome, got.Why, tc.want)
			}
			if tc.want == ProbeUnknown && tc.name != "wrong certificate on the WAN control" &&
				!strings.Contains(got.Why, "wrong-cert") {
				t.Fatalf("certificate mismatch missing from diagnostic: %+v", got)
			}
		})
	}
}

func TestReconcileWrongCertNeedsVerifiedDirectAnswer(t *testing.T) {
	const host = "cert.example.com"
	cases := []struct {
		name      string
		tunnel    string
		direct    ProbeResult
		vpn       ProbeResult
		wantEvent string
		wantCount int
		vpnCalls  int
	}{
		{"both paths wrong certificate", "opkgtun4", ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Open, "http 200 wrong-cert"}, "DIRECT_UNKNOWN", 0, 1},
		{"vpn is unavailable", "opkgtun4", ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Blocked, "tls: timeout"}, "DIRECT_UNKNOWN", 0, 1},
		{"no tunnel configured", "", ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{}, "DIRECT_UNKNOWN", 0, 0},
		{"vpn has a valid answer", "opkgtun4", ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Open, "http 200"}, "DIRECT_FAIL", 0, 1},
		{"foreign TLS identity on a directly denied request", "opkgtun4", ProbeResult{Blocked, "http 451 wrong-cert"}, ProbeResult{Open, "http 200"}, "DIRECT_UNKNOWN", 0, 0},
		{"foreign TLS identity on a denied VPN reply", "opkgtun4", ProbeResult{Blocked, "tls: timeout"}, ProbeResult{Blocked, "http 451 wrong-cert"}, "DIRECT_UNKNOWN", 0, 1},
		{"403 refusal remains blocked", "opkgtun4", ProbeResult{Open, "http 403"}, ProbeResult{Open, "http 200"}, "DIRECT_FAIL", 0, 1},
		{"verified direct answer can remove", "opkgtun4", ProbeResult{Open, "http 200"}, ProbeResult{}, "REMOVE", 3, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &certScript{results: map[string]ProbeResult{"ppp0 " + host: tc.direct}}
			if tc.tunnel != "" {
				p.results[tc.tunnel+" "+host] = tc.vpn
			}
			now := time.Unix(1000, 0)
			o := &Owned{Names: map[string]*Name{
				host: {Streak: 2, LastOK: now.Add(-10 * time.Minute),
					VPNFail: 2, LastVPNFail: now.Add(-10 * time.Minute)},
			}}
			rc := ReconcileConfig{Every: time.Minute, Batch: 8, Threshold: 3,
				MinGap: 4 * time.Minute, TunnelDev: tc.tunnel}
			removed, events := Reconcile(context.Background(), o, p, "ppp0", rc, now)
			if len(events) != 1 || events[0].Event != tc.wantEvent {
				t.Fatalf("events = %+v, want %s", events, tc.wantEvent)
			}
			if got := o.Names[host].Streak; got != tc.wantCount {
				t.Fatalf("direct success streak = %d, want %d", got, tc.wantCount)
			}
			if n := o.Names[host]; n.VPNFail != 0 || !n.LastVPNFail.IsZero() {
				t.Fatalf("unverified evidence preserved a failure streak: %+v", n)
			}
			if (len(removed) == 1) != (tc.wantEvent == "REMOVE") {
				t.Fatalf("removed = %v, event = %s", removed, tc.wantEvent)
			}
			if tc.wantEvent == "DIRECT_UNKNOWN" && !o.Names[host].LastOK.IsZero() {
				t.Fatalf("ambiguous result kept last valid confirmation: %+v", o.Names[host])
			}
			if got := p.count("opkgtun4 " + host); got != tc.vpnCalls {
				t.Fatalf("vpn calls = %d, want %d; calls = %v", got, tc.vpnCalls, p.calls)
			}
		})
	}
}

func TestEngineWrongCertDoesNotReportDirectOK(t *testing.T) {
	const host = "cert.example.com"
	cases := []struct {
		name     string
		tunnel   string
		hinted   bool
		direct   ProbeResult
		vpn      ProbeResult
		want     Outcome
		vpnCalls int
	}{
		{"ordinary both wrong", "opkgtun4", false, ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Open, "http 200 wrong-cert"}, ProbeUnknown, 1},
		{"ordinary vpn offline", "opkgtun4", false, ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Blocked, "tls: timeout"}, ProbeUnknown, 1},
		{"ordinary no tunnel", "", false, ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{}, ProbeUnknown, 0},
		{"ordinary vpn valid", "opkgtun4", false, ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Open, "http 200"}, Add, 1},
		{"hinted both wrong", "opkgtun4", true, ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Open, "http 200 wrong-cert"}, ProbeUnknown, 1},
		{"hinted vpn valid", "opkgtun4", true, ProbeResult{Open, "http 200 wrong-cert"}, ProbeResult{Open, "http 200"}, Add, 1},
		{"regular direct answer", "opkgtun4", false, ProbeResult{Open, "http 200"}, ProbeResult{}, DirectOK, 0},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := &certScript{results: map[string]ProbeResult{"ppp0 " + host: tc.direct}}
			if tc.tunnel != "" {
				p.results[tc.tunnel+" "+host] = tc.vpn
			}
			c := DefaultConfig()
			c.WanDev, c.TunnelDev, c.Retry = "ppp0", tc.tunnel, time.Millisecond
			e := New(c, p)
			if tc.hinted {
				e.SetHints(map[string]bool{host: true})
			}
			r := e.Check(context.Background(), host)
			if r.Outcome != tc.want {
				t.Fatalf("outcome = %s (%s), want %s; calls = %v", r.Outcome, r.Why, tc.want, p.calls)
			}
			if tc.want == ProbeUnknown && !strings.Contains(r.Why, "wrong-cert") {
				t.Fatalf("ambiguous certificate not explained: %+v", r)
			}
			if got := p.count("opkgtun4 " + host); got != tc.vpnCalls {
				t.Fatalf("vpn calls = %d, want %d; calls = %v", got, tc.vpnCalls, p.calls)
			}
		})
	}
}

func TestReconcileRequiresVerifiedVPNControlBeforeDropping(t *testing.T) {
	const host, control = "target.example.com", "control.example.com"
	for _, tc := range []struct {
		name, controlResult string
		drop                bool
	}{
		{"wrong certificate", "http 200 wrong-cert", false},
		{"verified certificate", "http 200", true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := &certScript{results: map[string]ProbeResult{
				"wan " + host:    {Blocked, "connect: timeout"},
				"vpn " + host:    {Blocked, "tls: timeout"},
				"vpn " + control: {Open, tc.controlResult},
			}}
			now := time.Now()
			o := &Owned{Names: map[string]*Name{host: {VPNFail: 2, LastVPNFail: now.Add(-time.Hour)}}}
			rc := DefaultReconcile()
			rc.TunnelDev, rc.VPNControl = "vpn", []string{control}
			remove, events := Reconcile(context.Background(), o, p, "wan", rc, now)
			if (len(remove) == 1) != tc.drop {
				t.Fatalf("remove = %v, events = %+v, want removal: %t", remove, events, tc.drop)
			}
		})
	}
}
