package main

import (
	"context"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/adaptive"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type memberDurableFixture struct {
	run, saved     string
	sent           [][]string
	failSave       bool
	beforeSnapshot func(*memberDurableFixture)
}

func (f *memberDurableFixture) Running(context.Context) (string, *ndm.Model, error) {
	return f.run, ndm.ParseRunning(f.run), nil
}
func (f *memberDurableFixture) Snapshot(ctx context.Context) (string, *ndm.Model, error) {
	if f.beforeSnapshot != nil {
		f.beforeSnapshot(f)
	}
	if f.run != f.saved {
		return "", nil, fmt.Errorf("unsaved")
	}
	return f.Running(ctx)
}
func (f *memberDurableFixture) Send(cmds []string) ([]rci.Result, error) {
	f.sent = append(f.sent, append([]string(nil), cmds...))
	out := []rci.Result{}
	for _, cmd := range cmds {
		if cmd == "system configuration save" {
			if !f.failSave {
				f.saved = f.run
			}
		} else {
			fields := strings.Fields(cmd)
			if strings.HasPrefix(cmd, "no ") {
				f.run = strings.Replace(f.run, " include "+fields[5]+"\n", "", 1)
			} else {
				f.run = strings.Replace(f.run, " include video.example.com\n", " include video.example.com\n include "+fields[4]+"\n", 1)
			}
		}
		out = append(out, rci.Result{Status: "ok", Command: cmd})
	}
	return out, nil
}
func TestNativeSelectedMembershipIndependentReadback(t *testing.T) {
	cfg := "interface OpkgTun0\n!\nobject-group fqdn Video\n include video.example.com\n!\ndns-proxy\n route object-group Video OpkgTun0 auto reject\n!\n"
	for _, mode := range []string{"normal", "down", "unsaved", "lost-save", "foreign-change", "forbidden-retarget", "down-after-write"} {
		t.Run(mode, func(t *testing.T) {
			f := &memberDurableFixture{run: cfg, saved: cfg}
			up := mode != "down"
			if mode == "unsaved" {
				f.saved = cfg + "!\n"
			}
			if mode == "lost-save" {
				f.failSave = true
			}
			w := &nativeServiceMemberRouter{backend: f, group: "Video", tunnel: "OpkgTun0", options: ndm.GlobalDNSRouteExclusiveOptions, linkReady: func() bool { return up }}
			_, err := w.Read(nil)
			if err != nil {
				if mode != "down" {
					t.Fatal(err)
				}
				if len(f.sent) != 0 {
					t.Fatal("down state wrote")
				}
				up = true
				if _, err = w.Read(nil); err != nil {
					t.Fatal(err)
				}
			}
			commands := []string{"object-group fqdn Video include img.video.example.com"}
			if mode == "forbidden-retarget" {
				commands = []string{"dns-proxy route object-group Video GigabitEthernet1"}
			}
			if mode == "foreign-change" {
				f.beforeSnapshot = func(f *memberDurableFixture) { f.run += "!\n"; f.saved = f.run }
			}
			_, err = w.Send(commands)
			if mode == "unsaved" || mode == "foreign-change" || mode == "forbidden-retarget" {
				if err == nil || len(f.sent) != 0 {
					t.Fatalf("unsafe write %v %v", err, f.sent)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if mode == "down-after-write" {
				up = false
			}
			if _, err = w.Read(nil); err != nil {
				t.Fatal(err)
			}
			_, err = w.Send([]string{"system configuration save"})
			if mode == "lost-save" {
				if err == nil {
					t.Fatal("save ACK falsely trusted")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if f.saved != f.run || !strings.Contains(f.saved, "include img.video.example.com") || !strings.Contains(f.saved, "route object-group Video OpkgTun0 auto reject") {
				t.Fatal("existing route or saved membership not preserved")
			}
		})
	}
}

func TestStockServiceOperationUsesDurableMembershipAdapter(t *testing.T) {
	const id = "video.example.com"
	c, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: id, Domains: []string{id, "media.example.net"}}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: c, byID: map[string]adaptive.ServicePolicyInput{id: {Service: id, Dependencies: []adaptive.ServiceDependency{{Host: id, Required: true}, {Host: "media.example.net", Required: true}}}}}
	for _, mode := range []string{"complete", "selected", "lost-save"} {
		t.Run(mode, func(t *testing.T) {
			options := ndm.GlobalDNSRouteExclusiveOptions
			kind, pin := "selected", "OpkgTun0"
			if mode == "complete" {
				kind, pin, options = "complete", "auto", "auto"
			}
			cfg := "interface OpkgTun0\n!\nobject-group fqdn Video\n include video.example.com\n!\nobject-group fqdn Unrelated\n include other.example.org\n!\ndns-proxy\n route object-group Video OpkgTun0 " + options + "\n!\n"
			f := &memberDurableFixture{run: cfg, saved: cfg, failSave: mode == "lost-save"}
			w := &nativeServiceMemberRouter{backend: f, group: "Video", tunnel: "OpkgTun0", options: options, linkReady: func() bool { return true }}
			paths := own.Paths{Etc: t.TempDir()}
			if err := os.MkdirAll(filepath.Join(paths.Etc, "services/owned"), 0700); err != nil {
				t.Fatal(err)
			}
			if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte(id+"\tVideo\t"+pin+"\n"), 0600); err != nil {
				t.Fatal(err)
			}
			signature, _ := ndm.ParseRunning(cfg).Signature("Video")
			if err := os.WriteFile(filepath.Join(paths.Etc, "services/owned/Video"), []byte(signature), 0600); err != nil {
				t.Fatal(err)
			}
			j := &journal.Journal{Dir: t.TempDir()}
			err := applyServiceOperation(w, j, "native-"+mode, inputs, paths, paths.Etc, serviceOperation{Kind: kind, Service: id, Tunnel: "OpkgTun0", Group: "Video"}, true)
			if mode == "lost-save" {
				if err == nil || j.Gate() == nil || len(f.sent) != 2 || f.saved == f.run {
					t.Fatalf("unknown save was not held %v %v %v", err, j.Gate(), f.sent)
				}
				return
			}
			if err != nil || f.saved != f.run || len(f.sent) != 2 || !strings.Contains(f.saved, "include media.example.net") || !strings.Contains(f.saved, "include other.example.org") || !strings.Contains(f.saved, "route object-group Video OpkgTun0 "+options) {
				t.Fatalf("stock operation did not preserve/verify native route: %v %v", err, f.sent)
			}
		})
	}
}

func TestCoveredMembershipDoesNotDispatchNativeWriter(t *testing.T) {
	const id = "video.example.com"
	c, err := adaptive.NewServiceCatalog([]adaptive.CatalogService{{ID: id, Domains: []string{id}}})
	if err != nil {
		t.Fatal(err)
	}
	inputs := &serviceInputs{catalog: c, byID: map[string]adaptive.ServicePolicyInput{id: {Service: id, Dependencies: []adaptive.ServiceDependency{{Host: id, Required: true}}}}}
	paths := own.Paths{Etc: t.TempDir()}
	if err := os.MkdirAll(filepath.Join(paths.Etc, "services"), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(paths.Etc, "services/enabled.tsv"), []byte(id+"\tVideo\tauto\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, options := range []string{"auto", ndm.GlobalDNSRouteExclusiveOptions} {
		m := ndm.ParseRunning("interface OpkgTun0\n!\nobject-group fqdn Video\n include video.example.com\n!\ndns-proxy\n route object-group Video OpkgTun0 " + options + "\n!\n")
		p, err := inputs.selectionPlan(paths, m, "OpkgTun0")
		if err != nil || len(p.operations) != 0 {
			t.Fatal("covered scope unnecessarily dispatches writer", p, err)
		}
	}
}
