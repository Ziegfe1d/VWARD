package main

import (
	"context"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/domaininventory"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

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
	raw, saved, mode         string
	snaps                    int
	runtimeReads             int
	runningReads, savedReads int
	calls                    []string
}

func (f *stageIO) Runtime(ctx context.Context, group string) (domaininventory.RuntimeGroup, error) {
	f.runtimeReads++
	if !strings.HasPrefix(f.mode, "runtime_") {
		return domaininventory.RuntimeGroup{}, fmt.Errorf("not observed")
	}
	raw := fmt.Sprintf("group:\n group-name: %s\n enabled: yes\n ipv4-addresses: 1\n ipv6-addresses: 1\n entry:\n fqdn: one.example.org\n type: config\n deadline4: 300\n deadline6: 300\n fail-counter4: 0\n fail-counter6: 0\n ipv4:\n address: 203.0.113.1\n ttl: 300\n last-updated: 2\n ipv6:\n address: 2001:db8::1\n ttl: 300\n last-updated: 2\n excluded-ipv4:\n excluded-ipv6:\n", group)
	if group == "Competing" {
		raw = strings.ReplaceAll(raw, "one.example.org", "different.example.net")
		if f.mode == "runtime_competing_clear" {
			raw = strings.ReplaceAll(raw, "203.0.113.1", "203.0.113.2")
			raw = strings.ReplaceAll(raw, "2001:db8::1", "2001:db8::2")
		}
		return domaininventory.ParseRuntimeGroup(raw, group)
	}
	if f.mode == "runtime_mismatch" && group == "Destination" {
		raw = strings.ReplaceAll(raw, "203.0.113.1", "203.0.113.2")
	}
	if f.mode == "runtime_changed" && f.runtimeReads >= 3 && group == "Destination" {
		raw = strings.ReplaceAll(raw, "203.0.113.1", "203.0.113.2")
	}
	if f.mode == "runtime_post_loss" && f.runtimeReads >= 5 && group == "Destination" {
		return domaininventory.RuntimeGroup{}, fmt.Errorf("runtime missing after write")
	}
	other := "keep.example.org"
	if group == "Destination" {
		other = "existing.example.org"
	}
	raw = strings.Replace(raw, " excluded-ipv4:", fmt.Sprintf(" entry:\n fqdn: %s\n type: config\n deadline4: 300\n deadline6: 300\n fail-counter4: 0\n fail-counter6: 0\n ipv4:\n ipv6:\n excluded-ipv4:", other), 1)
	return domaininventory.ParseRuntimeGroup(raw, group)
}
func (f *stageIO) Snapshot(ctx context.Context) (string, *ndm.Model, error) {
	f.snaps++
	if f.mode == "partial" || f.raw != f.saved {
		return "", nil, fmt.Errorf("incomplete")
	}

	return f.raw, ndm.ParseRunning(f.raw), nil
}
func (f *stageIO) Saved(ctx context.Context) (string, error) {
	f.savedReads++
	if f.mode == "saved_truncated_post" && f.savedReads == 4 {
		return strings.TrimSuffix(f.saved, "!\n"), nil
	}
	if f.mode == "unrelated_saved_post" && f.savedReads == 4 {
		return f.saved + "system hostname edited-outside\n!\n", nil
	}
	if f.mode == "concurrent_flash" && f.savedReads == 3 || f.mode == "concurrent_flash_prewrite" && f.savedReads == 2 {
		return f.saved + "some other saved change", nil
	}
	return f.saved, nil
}
func (f *stageIO) Running(ctx context.Context) (string, *ndm.Model, error) {
	f.runningReads++
	if f.mode == "partial" {
		return "", nil, fmt.Errorf("unreadable")
	}
	if f.mode == "truncated_prewrite" && f.runningReads == 2 {
		return strings.TrimSuffix(f.raw, "!\n"), ndm.ParseRunning(strings.TrimSuffix(f.raw, "!\n")), nil
	}
	if f.mode == "unrelated_running_prewrite" && f.runningReads == 2 {
		f.raw += "system hostname edited-outside\n!\n"
	}
	if f.mode == "unrelated_running_post" && f.runningReads == 4 {
		f.raw += "system hostname edited-outside\n!\n"
	}
	if f.mode == "concurrent" && f.runningReads == 2 {
		f.raw = strings.Replace(f.raw, "keep.example.org", "changed.example.org", 1)
		f.saved = f.raw
	}
	if f.mode == "external_after_add" && len(f.calls) > 0 {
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
	case "no object-group fqdn Source include one.example.org":
		f.raw = strings.Replace(f.raw, " include one.example.org\n", "", 1)
		if f.mode == "runtime_lost" {
			return nil, fmt.Errorf("lost ACK")
		}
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
		{"runtime_unbound", 2, "destination_saved"}, {"runtime_unbound_description", 2, "destination_saved"}, {"runtime_unbound_foreign", 0, "hold"}, {"runtime_unbound_mislabelled", 0, "hold"}, {"runtime_move", 2, "destination_saved"}, {"runtime_mismatch", 2, "destination_saved"}, {"runtime_changed", 2, "destination_saved"}, {"runtime_post_loss", 2, "destination_saved"}, {"runtime_competing", 2, "destination_saved"}, {"runtime_competing_clear", 2, "destination_saved"}, {"runtime_lost", 2, "destination_saved"}, {"foreign", 2, "destination_saved"}, {"owned", 2, "destination_saved"}, {"ordinary_auto", 2, "destination_saved"},
		{"lost_save", 2, "hold"}, {"save_not_persisted", 2, "hold"}, {"empty_ack", 1, "hold"}, {"external_after_add", 1, "hold"},
		{"concurrent", 0, "hold"}, {"concurrent_flash", 1, "hold"}, {"concurrent_flash_prewrite", 0, "hold"}, {"truncated_prewrite", 0, "hold"}, {"unrelated_running_prewrite", 0, "hold"}, {"saved_truncated_post", 2, "hold"}, {"unrelated_saved_post", 2, "hold"}, {"unrelated_running_post", 2, "hold"}, {"phase_budget", 0, "hold"}, {"covering_parent_only", 0, "hold"}, {"manually_adopted", 2, "destination_saved"}, {"manual_opt_out", 0, "hold"}, {"symlinked_binding", 0, "hold"}, {"reserved_device", 0, "hold"}, {"bad_prefs", 0, "hold"}, {"partial", 0, "hold"}, {"explicit_exclusion", 0, "hold"}, {"foreign_reference", 0, "hold"}, {"unmatched_options", 0, "hold"}, {"functional_exclude", 0, "hold"}, {"doh_intent", 0, "hold"}, {"stale_claim", 0, "hold"}, {"unknown_domain", 0, "hold"}, {"shared_domain", 0, "hold"}, {"paused", 0, "hold"},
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
			if strings.HasPrefix(tc.name, "runtime_unbound") {
				if tc.name != "runtime_unbound_description" {
					cat = strings.ReplaceAll(strings.ReplaceAll(cat, "service-a", "source"), "service-b", "destination")
				}
				write(filepath.Join(dir, "enabled.tsv"), "")
			}
			write(f.serviceCatalog, cat)
			opts := "auto reject"
			if tc.name == "ordinary_auto" {
				opts = "auto"
			}
			raw := strings.Replace(moveRaw, "Wireguard0", "OpkgTun0", 1) + "dns-proxy\n route object-group Source OpkgTun0 " + opts + "\n route object-group Destination OpkgTun0 " + opts + "\n!\n"
			switch tc.name {
			case "runtime_competing", "runtime_competing_clear":
				raw += "object-group fqdn Competing\n include different.example.net\n!\ndns-proxy\n route object-group Competing ISP auto\n!\ninterface ISP\n!\n"
			case "explicit_exclusion":
				raw += "object-group fqdn Misc\n exclude child.one.example.org\n!\n"
			case "covering_parent_only":
				raw = strings.Replace(raw, " include existing.example.org\n", " include existing.example.org\n include example.org\n", 1)
			case "foreign_reference", "runtime_unbound_foreign":
				raw += "opkg object-group fqdn Source enable\n!\n"
			case "runtime_unbound_description":
				raw = strings.Replace(raw, " include keep.example.org\n", " include keep.example.org\n description \"service-a\"\n", 1)
				raw = strings.Replace(raw, " include existing.example.org\n", " include existing.example.org\n description \"service-b\"\n", 1)
			case "runtime_unbound_mislabelled":
				// Name resembles the service but canonical evidence disagrees.
				// Existing names remain untouched.
				raw = strings.Replace(raw, " include keep.example.org", " include not-catalog.example.org", 1)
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
				ctx := context.Background()
				if tc.name == "phase_budget" {
					var cancel context.CancelFunc
					ctx, cancel = context.WithTimeout(ctx, time.Second)
					defer cancel()
				}
				return runNativeDestination(ctx, io, j, func(raw string, m, b *ndm.Model) (lc.State, error) { return nativeLifecycleImage(raw, m, &f, p, b) }, func() bool { return tc.name != "paused" }, func(a, b *ndm.Model, g string) error { return own.ContinueClaim(p, a, b, g) })
			}
			out := run()
			if tc.name == "phase_budget" && out.Reason != "native_phase_budget_unverified" {
				t.Fatalf("unexpected budget outcome %v", out)
			}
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
				if tc.name == "runtime_move" || tc.name == "runtime_competing_clear" || tc.name == "runtime_unbound" || tc.name == "runtime_unbound_description" {
					if again.State != "moved" || len(io.calls) != 4 || strings.Contains(io.saved, "object-group fqdn Source\n include one.example.org") || !strings.Contains(io.saved, " include existing.example.org\n include one.example.org") {
						t.Fatalf("retirement %+v calls %v", again, io.calls)
					}
					expectedRuntime := 6
					if tc.name == "runtime_competing_clear" {
						expectedRuntime = 10
					}
					if io.snaps != 0 || io.runningReads != 8 || io.savedReads != 8 || io.runtimeReads != expectedRuntime {
						t.Fatalf("unexpected read count: snapshot=%d running=%d saved=%d runtime=%d", io.snaps, io.runningReads, io.savedReads, io.runtimeReads)
					}
					return
				}
				if tc.name == "runtime_lost" || tc.name == "runtime_post_loss" {
					if again.State != "hold" || again.Reason != "native_write_unconfirmed" || len(io.calls) != 3 || j.Gate() == nil || !strings.Contains(io.saved, "object-group fqdn Source\n include one.example.org") {
						t.Fatalf("lost ACK %+v calls %v", again, io.calls)
					}
					return
				}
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
