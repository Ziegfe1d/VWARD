package main

import (
	"context"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	lc "github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domainlifecycle"
)

func TestActiveStageProtectedPair(t *testing.T) {
	for _, tc := range []struct {
		name, src, dst string
		good           bool
	}{
		{"both ordinary", "auto", "auto", true}, {"both protected", "auto reject", "auto reject", true},
		{"no downgrade", "auto reject", "auto", false}, {"no silent upgrade", "auto", "auto reject", false}, {"unknown option", "auto xyz", "auto xyz", false}} {
		t.Run(tc.name, func(t *testing.T) {
			s := lifecycleFixtureImage()
			s.BaseRunning = strings.ReplaceAll(s.BaseRunning, "LegacyYouTube Wireguard0 auto", "LegacyYouTube Wireguard0 "+tc.src)
			s.BaseRunning = strings.ReplaceAll(s.BaseRunning, "ExistingFacebook Wireguard0 auto", "ExistingFacebook Wireguard0 "+tc.dst)
			s.BaseSaved = s.BaseRunning
			_, p := nativeLifecycleRequest(s)
			if (p.State == "planned") != tc.good {
				t.Fatalf("planned=%v reason=%s", p.State == "planned", p.Reason)
			}
			if tc.good {
				after := s
				after.Running = p.Phases[0].Commands
				after.Saved = after.Running
				if e := lc.VerifyPhase(after, p.Phases[0]); e != nil {
					t.Fatal(e)
				}
			}
		})
	}
}

type stageIO struct {
	raw, saved, mode string
	snaps            int
	calls            []string
}

func (f *stageIO) Snapshot(ctx context.Context) (string, *ndm.Model, error) {
	f.snaps++
	if f.mode == "partial" || f.raw != f.saved {
		return "", nil, fmt.Errorf("incomplete")
	}
	if f.mode == "concurrent" && f.snaps == 2 {
		f.raw = strings.Replace(f.raw, "keep.example.org", "changed.example.org", 1)
		f.saved = f.raw
	}
	return f.raw, ndm.ParseRunning(f.raw), nil
}
func (f *stageIO) Saved(ctx context.Context) (string, error) {
	if f.mode == "concurrent_flash" {
		return f.saved + "some other saved change", nil
	}
	return f.saved, nil
}
func (f *stageIO) Running(ctx context.Context) (string, *ndm.Model, error) {
	if f.mode == "external_after_add" {
		f.raw += "system hostname edited-outside\n!\n"
	}
	return f.raw, ndm.ParseRunning(f.raw), nil
}
func (f *stageIO) Send(cs []string) ([]rci.Result, error) {
	f.calls = append(f.calls, cs...)
	if len(cs) != 1 {
		return nil, fmt.Errorf("unexpected batch")
	}
	switch cs[0] {
	case "object-group fqdn Destination include one.example.org":
		f.raw = strings.Replace(f.raw, " include existing.example.org\n", " include existing.example.org\n include one.example.org\n", 1)
	case "system configuration save":
		if f.mode == "lost_save" {
			return nil, fmt.Errorf("uncertain")
		}
		if f.mode != "save_not_persisted" {
			f.saved = f.raw
		}
	default:
		return nil, fmt.Errorf("unexpected command")
	}
	if f.mode == "empty_ack" {
		return []rci.Result{{Command: cs[0], Status: "ok"}}, nil
	}
	return []rci.Result{{Command: cs[0], Status: "message", Raw: []byte(`{"status":"message"}`)}}, nil
}

func TestActiveStageRealWriter(t *testing.T) {
	for _, tc := range []struct {
		name   string
		writes int
		want   string
	}{
		{"foreign", 2, "destination_saved"}, {"owned", 2, "destination_saved"}, {"ordinary_auto", 2, "destination_saved"},
		{"lost_save", 2, "hold"}, {"save_not_persisted", 2, "hold"}, {"empty_ack", 1, "hold"}, {"external_after_add", 1, "hold"},
		{"concurrent", 0, "hold"}, {"concurrent_flash", 1, "hold"}, {"covering_parent_only", 0, "hold"}, {"manually_adopted", 2, "destination_saved"}, {"manual_opt_out", 0, "hold"}, {"symlinked_binding", 0, "hold"}, {"reserved_device", 0, "hold"}, {"bad_prefs", 0, "hold"}, {"partial", 0, "hold"}, {"explicit_exclusion", 0, "hold"}, {"foreign_reference", 0, "hold"}, {"unmatched_options", 0, "hold"}, {"functional_exclude", 0, "hold"}, {"doh_intent", 0, "hold"}, {"stale_claim", 0, "hold"}, {"unknown_domain", 0, "hold"}, {"shared_domain", 0, "hold"}, {"paused", 0, "hold"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := own.Paths{Etc: t.TempDir(), Backup: t.TempDir()}
			dir := filepath.Join(p.Etc, "services")
			if e := os.MkdirAll(filepath.Join(dir, "owned"), 0700); e != nil {
				t.Fatal(e)
			}
			write := func(path, s string) {
				t.Helper()
				if e := os.WriteFile(path, []byte(s), 0600); e != nil {
					t.Fatal(e)
				}
			}
			write(filepath.Join(p.Etc, "device.conf"), "VWARD_POLICY_GROUP=AdaptiveAuto\nVWARD_TUNNEL_INTERFACE=OpkgTun0\n")
			write(filepath.Join(dir, "enabled.tsv"), "service-a\tSource\tauto\nservice-b\tDestination\tOpkgTun0\n")
			f := adaptiveFlags{serviceCatalog: filepath.Join(p.Etc, "catalog.json"), serviceBindings: filepath.Join(p.Etc, "bindings.json"), tunDev: "OpkgTun0"}
			cat := `{"services":[{"id":"service-a","domains":["keep.example.org"],"routing_dependencies":[{"host":"keep.example.org","required":true}]},{"id":"service-b","domains":["one.example.org","existing.example.org"],"routing_dependencies":[{"host":"existing.example.org","required":true}]}]}`
			if tc.name == "functional_exclude" {
				cat = strings.Replace(cat, `{"host":"existing.example.org","required":true}`, `{"host":"existing.example.org","required":true},{"host":"one.example.org","excluded":true}`, 1)
			}
			if tc.name == "shared_domain" {
				cat = strings.Replace(cat, `"domains":["keep.example.org"]`, `"domains":["keep.example.org","one.example.org"]`, 1)
			}
			if tc.name == "unknown_domain" {
				cat = strings.Replace(cat, `"one.example.org","existing.example.org"`, `"existing.example.org"`, 1)
			}
			write(f.serviceCatalog, cat)
			opts := "auto reject"
			if tc.name == "ordinary_auto" {
				opts = "auto"
			}
			raw := strings.Replace(moveRaw, "Wireguard0", "OpkgTun0", 1) + "dns-proxy\n route object-group Source OpkgTun0 " + opts + "\n route object-group Destination OpkgTun0 " + opts + "\n!\n"
			switch tc.name {
			case "explicit_exclusion":
				raw += "object-group fqdn Misc\n exclude child.one.example.org\n!\n"
			case "covering_parent_only":
				raw = strings.Replace(raw, " include existing.example.org\n", " include existing.example.org\n include example.org\n", 1)
			case "foreign_reference":
				raw += "opkg object-group fqdn Source enable\n!\n"
			case "unmatched_options":
				raw = strings.Replace(raw, "Destination OpkgTun0 auto reject", "Destination OpkgTun0 auto", 1)
			case "doh_intent":
				write(filepath.Join(p.Etc, "doh-service-intents.private"), "VWARD_DOH_INTENT_V1\t1\nservice-b\ts1\tauto\n")
				write(filepath.Join(p.Etc, "doh-catalog.private"), "VWARD_DOH_CATALOG_V1\t1\ns1\thttps://ns.invalid/query\n")
			}
			switch tc.name {
			case "symlinked_binding":
				if e := os.Rename(filepath.Join(dir, "enabled.tsv"), filepath.Join(dir, "replacement")); e != nil {
					t.Fatal(e)
				}
				if e := os.Symlink(filepath.Join(dir, "replacement"), filepath.Join(dir, "enabled.tsv")); e != nil {
					t.Fatal(e)
				}
			case "reserved_device":
				write(filepath.Join(p.Etc, "device.conf"), "VWARD_POLICY_GROUP=dEsTinaTion\nVWARD_TUNNEL_INTERFACE=OpkgTun0\n")
			case "manually_adopted", "manual_opt_out":
				if e := os.Mkdir(filepath.Join(p.Etc, "route-engine"), 0700); e != nil {
					t.Fatal(e)
				}
				selected := "1"
				if tc.name == "manual_opt_out" {
					selected = "0"
				}
				write(filepath.Join(p.Etc, "route-engine/domain-lists.conf"), "managed.Destination="+selected+"\n")
			case "bad_prefs":
				if e := os.Mkdir(filepath.Join(p.Etc, "route-engine"), 0700); e != nil {
					t.Fatal(e)
				}
				write(filepath.Join(p.Etc, "route-engine/domain-lists.conf"), "managed.Destination=x\n")
			}
			claim := filepath.Join(dir, "owned", "Destination")
			if tc.name == "owned" {
				sig, _ := ndm.ParseRunning(raw).Signature("Destination")
				write(claim, sig)
			}
			if tc.name == "stale_claim" {
				write(claim, "wrong")
			}
			io := &stageIO{raw: raw, saved: raw, mode: tc.name}
			j := &journal.Journal{Dir: t.TempDir()}
			run := func() lc.Result {
				return runNativeDestination(context.Background(), io, j, func(raw string, m, b *ndm.Model) (lc.State, error) { return nativeLifecycleImage(raw, m, &f, p, b) }, func() bool { return tc.name != "paused" }, func(a, b *ndm.Model, g string) error { return own.ContinueClaim(p, a, b, g) })
			}
			out := run()
			if out.State != tc.want || len(io.calls) != tc.writes {
				t.Fatalf("got=%+v calls=%v", out, io.calls)
			}
			if !strings.Contains(io.raw, "object-group fqdn Source\n include one.example.org") || !strings.Contains(io.saved, "object-group fqdn Source\n include one.example.org") {
				t.Fatal("source lost")
			}
			if tc.want == "destination_saved" {
				if !slices.Equal(io.calls, []string{"object-group fqdn Destination include one.example.org", "system configuration save"}) {
					t.Fatal(io.calls)
				}
				if tc.name == "owned" {
					if ok, _ := own.Claim(p, ndm.ParseRunning(io.saved), "Destination"); !ok {
						t.Fatal("existing claim not continued")
					}
				} else if _, e := os.Lstat(claim); !os.IsNotExist(e) {
					t.Fatal("foreign claim created")
				}
				j = &journal.Journal{Dir: j.Dir}
				again := run()
				if again.State != "hold" || again.Reason != "destination_saved_waiting_forwarding_proof" || len(io.calls) != 2 {
					t.Fatalf("restart %+v calls %v", again, io.calls)
				}
			} else if tc.writes > 0 {
				j = &journal.Journal{Dir: j.Dir}
				if j.Gate() == nil || run().Reason != "journal_blocked" || len(io.calls) != tc.writes {
					t.Fatal("unsafe replay")
				}
			}
		})
	}
}
