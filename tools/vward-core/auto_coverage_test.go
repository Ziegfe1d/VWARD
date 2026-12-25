package main

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
)

func TestSelectedAutoCoverage(t *testing.T) {
	const id, tunnel = "youtube.com", "OpkgTun0"
	inputs, err := loadServiceInputs("../../components/console/data/services-catalog.json", filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, route, extra, pin, want string }{
		{"110", tunnel + " auto", "", "auto", ""},
		{"111", tunnel + " auto", "object-group fqdn Ready\n include separate.example.org\n!\ndns-proxy\n route object-group Ready OpkgTun0 auto\n!\n", "auto", ""},
		{"100", tunnel + " auto", "", "", ""},
		{"stale proof", tunnel + " auto", "", "auto", "ownership"},
		{"opt-out", tunnel + " auto", "", "auto", "managed.Manual"},
		{"competing", tunnel + " auto", "", "auto", "other.service"},
		{"wan", "ISP auto", "", "auto", "ISP"},
		{"other vpn", "OpkgTun1 auto", "", "auto", "OpkgTun1"},
		{"required WAN", tunnel + " auto", "object-group fqdn Direct\n include googlevideo.com\n!\ndns-proxy\n route object-group Direct ISP auto\n!\n", "auto", "Direct"},
		{"exclusion", tunnel + " auto", " exclude googlevideo.com\n", "auto", "googlevideo.com"},
		{"exclusive", tunnel, "", "auto", "exclusive"},
		{"pinned auto", tunnel + " auto", "", tunnel, "exclusive"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := own.Paths{Etc: t.TempDir(), Backup: t.TempDir()}
			extra, exclusion := tc.extra, ""
			if strings.HasPrefix(extra, " ") {
				extra, exclusion = "", extra
			}
			model := ndm.ParseRunning(fmt.Sprintf("interface %s\n!\nobject-group fqdn Manual\n include youtube.com\n exclude private.youtube.com\n%s!\ndns-proxy\n route object-group Manual %s\n!\n%s", tunnel, exclusion, tc.route, extra))
			r := &serviceTestRouter{model: model}
			before := model.Clone()
			j := &journal.Journal{Dir: t.TempDir()}
			if tc.pin != "" {
				if err := os.MkdirAll(filepath.Join(paths.Etc, "services"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte(id+"\tManual\t"+tc.pin+"\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			switch tc.name {
			case "stale proof":
				if err := os.MkdirAll(filepath.Join(paths.Etc, "services/owned"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(paths.Etc, "services/owned/Manual"), []byte("stale"), 0600); err != nil {
					t.Fatal(err)
				}
			case "opt-out":
				if err := os.MkdirAll(filepath.Join(paths.Etc, "route-engine"), 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(paths.Etc, "route-engine/domain-lists.conf"), []byte("managed.Manual=0\n"), 0600); err != nil {
					t.Fatal(err)
				}
			case "competing":
				if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte(id+"\tManual\tauto\nother.service\tManual\tauto\n"), 0600); err != nil {
					t.Fatal(err)
				}
			}
			for n := 0; n < 2; n++ {
				decisions, err := inputs.selectionPlan(paths, r.model, tunnel)
				if err != nil {
					t.Fatal(err)
				}
				err = decisions.refused[id]
				if request, ok := decisions.operations[id]; ok {
					err = applyServiceOperation(r, j, fmt.Sprint("sync", n), inputs, paths, paths.Etc, request, false)
				}
				if tc.want != "" {
					if err == nil || !strings.Contains(err.Error(), tc.want) {
						t.Fatalf("expected refusal naming %q, got %v", tc.want, err)
					}
				} else if err != nil {
					t.Fatal(err)
				}
				if tc.want != "" || tc.pin == "" {
					if r.sends != 0 {
						t.Fatal("unexpected write")
					}
				} else {
					g := r.model.Groups["Manual"]
					if len(g.Include) != 4 || strings.Join(g.Exclude, ",") != "private.youtube.com" || r.sends != 2 {
						t.Fatalf("required union missing or duplicated: %v, batches %d", g, r.sends)
					}
					for _, d := range inputs.byID[id].Dependencies {
						if d.Required && !slices.Contains(g.Include, d.Host) {
							t.Fatal(d.Host)
						}
					}
				}
				if r.model.Fingerprint("route:Manual") != before.Fingerprint("route:Manual") || r.model.Fingerprint("group:Ready") != before.Fingerprint("group:Ready") {
					t.Fatal("changed route or other list")
				}
				if ok, _ := own.Claim(paths, r.model, "Manual"); ok {
					t.Fatal("claimed manual group")
				}
			}
		})
	}
}

func TestAutoCoverageRechecksAndCompensates(t *testing.T) {
	const service = "youtube.com"
	const tunnel = "OpkgTun0"
	inputs, err := loadServiceInputs("../../components/console/data/services-catalog.json", filepath.Join(t.TempDir(), "absent"))
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, want string }{
		{"switch to exclusive", "exclusive"},
		{"switch to optionless", "expected OpkgTun0 auto"},
		{"switch to WAN", "ISP"},
		{"selection removed", "selection"},
		{"partial read", "incomplete"},
		{"save refused", "compensated"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			paths := own.Paths{Etc: t.TempDir(), Backup: t.TempDir()}
			file := filepath.Join(paths.Etc, "services/enabled.tsv")
			if err := os.MkdirAll(filepath.Dir(file), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(file, []byte(service+"\tManual\tauto\n"), 0600); err != nil {
				t.Fatal(err)
			}
			model := ndm.ParseRunning("interface OpkgTun0\n!\nobject-group fqdn Manual\n include youtube.com\n exclude private.youtube.com\n!\ndns-proxy\n route object-group Manual OpkgTun0 auto\n!\n")
			before := model.Fingerprint("group:Manual")
			r := &memberTestRouter{serviceTestRouter: serviceTestRouter{model: model}, failSave: tc.name == "save refused"}
			plan, err := inputs.selectionPlan(paths, model, tunnel)
			if err != nil {
				t.Fatal(err)
			}
			req := plan.operations[service]
			if req.Kind != "complete" {
				t.Fatal(req.Kind)
			}
			r.onRead = func(n int, m *ndm.Model) {
				if n != 2 {
					return
				}
				switch tc.name {
				case "switch to exclusive":
					m.Routes[0].Options = "auto reject"
				case "switch to optionless":
					m.Routes[0].Options = ""
				case "switch to WAN":
					m.Routes[0].Target = "ISP"
				case "selection removed":
					if err := os.Remove(file); err != nil {
						t.Fatal(err)
					}
				case "partial read":
					delete(m.Read, "routes")
				}
			}
			err = applyServiceOperation(r, &journal.Journal{Dir: t.TempDir()}, "race", inputs, paths, paths.Etc, req, false)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
			if model.Fingerprint("group:Manual") != before || (tc.name != "save refused" && r.sends != 0) {
				t.Fatalf("changed after refusal: %v, batches %d", model.Groups["Manual"], r.sends)
			}
		})
	}
}
