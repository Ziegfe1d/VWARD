package adaptive

import (
	"context"
	"testing"
	"time"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
)

func TestNTPPoolNeverUsesWebEvidence(t *testing.T) {
	for _, tc := range []struct {
		host        string
		direct, vpn ProbeResult
	}{
		{"ru.pool.ntp.org", ProbeResult{Blocked, "connect: timeout"}, ProbeResult{Blocked, "tls: timeout"}},
		{"0.datadog.pool.ntp.org", ProbeResult{Blocked, "connect: timeout"}, ProbeResult{Open, "http 200 wrong-cert"}},
	} {
		t.Run(tc.host, func(t *testing.T) {
			p := &certScript{results: map[string]ProbeResult{"wan " + tc.host: tc.direct, "vpn " + tc.host: tc.vpn}}
			cfg := DefaultConfig()
			cfg.WanDev, cfg.TunnelDev, cfg.Retry = "wan", "vpn", 0
			e := New(cfg, p)
			e.SetHints(map[string]bool{tc.host: true})
			r := e.Check(context.Background(), tc.host)
			if r.Outcome != Outcome("PROTOCOL_UNCHECKED") || r.DNSAuto {
				t.Fatalf("foreground decision: %+v", r)
			}
			now := time.Now()
			member := &Name{Streak: 2, VPNFail: 2, LastOK: now.Add(-time.Hour), LastVPNFail: now.Add(-time.Hour)}
			o := &Owned{Names: map[string]*Name{tc.host: member}}
			rc := DefaultReconcile()
			rc.TunnelDev = "vpn"
			remove, events := Reconcile(context.Background(), o, p, "wan", rc, now)
			if len(remove) != 0 || len(events) != 1 || events[0].Event != "PROTOCOL_UNCHECKED" ||
				member.Streak != 0 || member.VPNFail != 0 || len(p.calls) != 0 {
				t.Fatalf("recheck used web evidence: remove=%v events=%v member=%+v calls=%v", remove, events, member, p.calls)
			}
		})
	}
}

func TestProtocolGuardPreservesManualAndOrdinaryHTTPS(t *testing.T) {
	const ordinary = "ntp-portal.example.com"
	const manual = "pool.ntp.org"
	p := &certScript{results: map[string]ProbeResult{"wan " + ordinary: {Open, "http 200"}}}
	cfg := DefaultConfig()
	cfg.WanDev, cfg.TunnelDev = "wan", "vpn"
	e := New(cfg, p)
	m := ndm.ParseRunning("object-group fqdn UserGroup\n include " + manual + "\n!\n")
	e.SetConfig(m)
	if r := e.Check(context.Background(), manual); r.Outcome != Outcome("PROTOCOL_UNCHECKED") {
		t.Fatalf("manual name: %+v", r)
	}
	if r := e.Check(context.Background(), ordinary); r.Outcome != DirectOK {
		t.Fatalf("ordinary HTTPS name: %+v", r)
	}
	if p.count("wan "+manual)+p.count("vpn "+manual) != 0 || p.count("wan "+ordinary) != 1 ||
		len(m.Groups["UserGroup"].Include) != 1 || m.Groups["UserGroup"].Include[0] != manual {
		t.Fatalf("manual rule or probe changed: config=%+v calls=%v", m.Groups, p.calls)
	}
}
