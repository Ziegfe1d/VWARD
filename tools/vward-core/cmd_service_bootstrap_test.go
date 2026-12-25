package main

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

type bootFixture struct {
	raw, saved string
	sent       []string
	mode       string
	ready      bool
	seal       string
	completed  int
}

func (f *bootFixture) Running(context.Context) (string, *ndm.Model, error) {
	return f.raw, ndm.ParseRunning(f.raw), nil
}
func (f *bootFixture) Snapshot(ctx context.Context) (string, *ndm.Model, error) {
	if f.raw != f.saved {
		return "", nil, fmt.Errorf("saved mismatch")
	}
	return f.Running(ctx)
}
func (f *bootFixture) Send(cmds []string) ([]rci.Result, error) {
	var results []rci.Result
	for _, c := range cmds {
		f.sent = append(f.sent, c)
		p := strings.Fields(c)
		ack := c
		switch {
		case len(p) == 6 && p[0] == "dns-proxy" && p[1] == "no" && p[2] == "route":
			if f.mode == "off-refused" {
				return nil, fmt.Errorf("route removal refused")
			}
			line := " route object-group " + p[4] + " " + p[5] + " auto reject\n"
			f.raw = strings.Replace(f.raw, line, "", 1)
			if f.mode == "off-external" {
				f.raw += "interface Unknown\n!\n"
			}
		case len(p) == 4 && p[0] == "no" && p[1] == "object-group":
			if f.mode == "off-group-refused" {
				return nil, fmt.Errorf("group deletion refused")
			}
			f.raw = strings.TrimSuffix(detachedOutside(f.raw, p[3]), "\n")
		case c == "system configuration save":
			if f.mode != "save-unsaved" {
				f.saved = f.raw
			}
			if (f.mode == "off-save-lost" && !strings.Contains(f.raw, "auto reject")) || (f.mode == "route-save-lost" && strings.Contains(f.raw, "auto reject")) || (f.mode == "create-save-lost" && strings.Contains(f.raw, "description VWARD-")) || (f.mode == "members-save-lost" && strings.Contains(f.raw, "include video.example.com")) {
				f.mode = ""
				return nil, fmt.Errorf("save response lost")
			}
		case len(p) == 3 && p[0] == "object-group":
			f.raw += c + "\n!\n"
		case len(p) == 5 && p[0] == "object-group":
			g := "object-group fqdn " + p[2] + "\n"
			if p[3] == "include" && !strings.Contains(f.saved, "route object-group "+p[2]+" OpkgTun0 auto reject") {
				return nil, fmt.Errorf("membership before saved exclusive")
			}
			f.raw = strings.Replace(f.raw, g, g+" "+p[3]+" "+p[4]+"\n", 1)
			if f.mode == "wrong-ack" && p[3] == "description" {
				ack = "unexpected"
			}
		case len(p) == 7 && p[0] == "dns-proxy":
			if f.mode == "wrong-route" {
				c = strings.TrimSuffix(c, " reject")
			}
			f.raw = strings.Replace(f.raw, "dns-proxy\n", "dns-proxy\n "+strings.TrimPrefix(c, "dns-proxy ")+"\n", 1)
			if f.mode == "external-edit" {
				f.raw += "interface Unknown\n!\n"
			}
			if f.mode == "down-after-route" {
				f.ready = false
			}
			if f.mode == "changed-intent" {
				f.seal = "new"
			}
		default:
			return nil, fmt.Errorf("unknown command: %s", c)
		}
		results = append(results, rci.Result{Command: ack, Status: "ok", Raw: []byte(`{"parse":{"status":[{"status":"ok"}]}}`)})
	}
	return results, nil
}
func TestServiceBootstrapPhases(t *testing.T) {
	base := "interface OpkgTun0\n!\ninterface GigabitEthernet1\n!\nobject-group fqdn Foreign\n include control.example.net\n!\ndns-proxy\n route object-group Foreign GigabitEthernet1 auto\n!\n"
	for _, mode := range []string{"normal", "explicit-ru", "wrong-ack", "wrong-route", "save-unsaved", "external-edit", "down-after-route", "changed-intent", "route-save-lost", "create-save-lost", "members-save-lost", "collision", "down", "excluded", "overlap"} {
		t.Run(mode, func(t *testing.T) {
			f := &bootFixture{raw: base, saved: base, ready: mode != "down", mode: mode, seal: "old"}
			if mode == "collision" {
				f.raw += "object-group fqdn " + adaptive.ServiceRouteGroup("video") + "\n include old.example.net\n!\n"
				f.saved = f.raw
			}
			d := adaptive.ServicePolicyDecision{Policy: adaptive.ServiceManualVPN, RequireVPN: true, Domains: []string{"video.example.com", "api.video.example.com"}}
			if mode == "explicit-ru" {
				d.Domains = []string{"video.example.ru"}
			}
			if mode == "excluded" {
				d.Exclude = []string{"excluded.video.example.com"}
			}
			if mode == "overlap" {
				d.Domains = []string{"control.example.net"}
			}
			read := func() (bootstrapIntent, error) { return bootstrapIntent{Decision: d, Seal: f.seal}, nil }
			finish := func(m *ndm.Model, g string) error {
				f.completed++
				if !bootstrapPhase(m, g, "OpkgTun0", m.Groups[g].Description, d.Domains, 3) {
					t.Fatal("wrong final phase")
				}
				return nil
			}
			j := &journal.Journal{Dir: t.TempDir()}
			run := func() error {
				return runServiceBootstrap(context.Background(), f, j, "video", "OpkgTun0", read, func() bool { return f.ready }, finish)
			}
			e := run()
			if mode == "normal" || mode == "explicit-ru" {
				if e != nil || f.completed != 1 || len(j.Open()) != 0 || f.raw != f.saved {
					t.Fatalf("normal=%v sent=%v", e, f.sent)
				}
				if mode == "explicit-ru" && !strings.Contains(f.saved, "include video.example.ru") {
					t.Fatal("explicit VPN lost RU dependency")
				}
				if !strings.Contains(f.saved, "route object-group Foreign GigabitEthernet1 auto") {
					t.Fatal("foreign route changed")
				}
				return
			}
			if e == nil || f.completed != 0 {
				t.Fatalf("unsafe success mode=%s sent=%v", mode, f.sent)
			}
			if strings.HasSuffix(mode, "save-lost") {
				if e = run(); e != nil || f.completed != 1 {
					t.Fatalf("recovery %v calls=%v", e, f.sent)
				}
				count := 0
				for _, c := range f.sent {
					if strings.HasPrefix(c, "dns-proxy route object-group ") {
						count++
					}
				}
				if count != 1 {
					t.Fatalf("route replayed: %v", f.sent)
				}
			} else {
				for _, c := range f.sent {
					if strings.Contains(c, " include ") {
						t.Fatalf("held route got member: %v", f.sent)
					}
				}
			}
			if mode == "collision" || mode == "down" || mode == "overlap" || mode == "excluded" {
				if len(f.sent) != 0 {
					t.Fatalf("no admission wrote %v", f.sent)
				}
			}
			if mode == "wrong-ack" {
				count := len(f.sent)
				if run() == nil || len(f.sent) != count {
					t.Fatal("wrong ACK replayed")
				}
			}
		})
	}
}

func TestBootstrapDoHGuard(t *testing.T) {
	ep := "VWARD_DOH_CATALOG_V1\t1\ns1\thttps://dns.example.test/dns-query\n"
	in := "VWARD_DOH_INTENT_V1\t1\nother\ts1\twait\n"
	services := []adaptive.CatalogService{{ID: "other", Domains: []string{"other.example.net"}}}
	for _, tc := range []struct {
		name, raw, eps string
		domains        []string
		ok             bool
	}{
		{"unrelated", in, ep, []string{"video.example.com"}, true},
		{"same-id", strings.Replace(in, "other", "video", 1), ep, []string{"video.example.com"}, false},
		{"subdomain", in, ep, []string{"x.other.example.net"}, false},
		{"parent", in, ep, []string{"example.net"}, false},
		{"duplicate", in + "other\ts1\twait\n", ep, []string{"video.example.com"}, false},
		{"invalid-header", strings.Replace(in, "V1", "V2", 1), ep, []string{"video.example.com"}, false},
		{"invalid-generation", strings.Replace(in, "V1\t1", "V1\t01", 1), ep, []string{"video.example.com"}, false},
		{"invalid-mode", strings.Replace(in, "wait", "bad", 1), ep, []string{"video.example.com"}, false},
		{"dangling-server", strings.Replace(in, "s1", "s2", 1), ep, []string{"video.example.com"}, false},
		{"unknown-service", strings.Replace(in, "other", "unknown", 1), ep, []string{"video.example.com"}, false},
		{"duplicate-server", in, ep + "s1\thttps://dns.example.net/dns-query\n", []string{"video.example.com"}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := bootstrapDoHGuard(tc.raw, tc.eps, services, "video", tc.domains)
			if (e == nil) != tc.ok {
				t.Fatal(e)
			}
		})
	}
}

func TestServiceBootstrapOff(t *testing.T) {
	base := "interface OpkgTun0\n!\ninterface GigabitEthernet1\n!\nobject-group fqdn Foreign\n include control.example.net\n!\ndns-proxy\n route object-group Foreign GigabitEthernet1 auto\n!\n"
	for _, mode := range []string{"normal", "off-refused", "off-external", "off-group-refused", "off-save-lost", "wrong-owner", "foreign-reference"} {
		t.Run(mode, func(t *testing.T) {
			f := &bootFixture{raw: base, saved: base, ready: true, seal: "old"}
			j := &journal.Journal{Dir: t.TempDir()}
			d := adaptive.ServicePolicyDecision{Policy: adaptive.ServiceManualVPN, RequireVPN: true, Domains: []string{"video.example.com"}}
			g := adaptive.ServiceRouteGroup("video")
			var sig string
			err := runServiceBootstrap(context.Background(), f, j, "video", "OpkgTun0", func() (bootstrapIntent, error) { return bootstrapIntent{Decision: d, Seal: "old"}, nil }, func() bool { return true }, func(m *ndm.Model, g string) error { sig, _ = m.Signature(g); return nil })
			if err != nil {
				t.Fatal(err)
			}
			if mode == "wrong-owner" {
				sig += "include foreign.example.com\n"
			}
			if mode == "foreign-reference" {
				f.raw += "ip policy Foreign\n dns-proxy route object-group " + g + " OpkgTun0 auto reject\n!\n"
				f.saved = f.raw
			}
			f.mode = mode
			f.sent = nil
			done := 0
			local := func() (bootstrapOffLocal, error) {
				return bootstrapOffLocal{Seal: "old", Claim: sig, Enabled: done == 0}, nil
			}
			off := func() error {
				return runServiceBootstrapOff(context.Background(), f, j, "video", "OpkgTun0", local, func() bool { return true }, func(string) error { done++; sig = ""; return nil })
			}
			e := off()
			if mode == "normal" {
				if e != nil || done != 1 || f.raw != base {
					t.Fatalf("off %v raw=%q sent=%v", e, f.raw, f.sent)
				}
				return
			}
			if e == nil || done != 0 {
				t.Fatalf("unsafe OFF success %v", f.sent)
			}
			if mode == "off-save-lost" {
				if e = off(); e != nil || done != 1 {
					t.Fatalf("OFF recovery %v sent=%v", e, f.sent)
				}
			}
			if mode == "wrong-owner" || mode == "foreign-reference" {
				if len(f.sent) != 0 {
					t.Fatal("unowned OFF wrote")
				}
			}
			for _, c := range f.sent {
				if strings.HasPrefix(c, "dns-proxy route ") || strings.Contains(c, "ip name-server") {
					t.Fatalf("unexpected fallback/DNS %v", f.sent)
				}
			}
		})
	}
}
