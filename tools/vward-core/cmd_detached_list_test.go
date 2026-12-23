package main

import (
	"context"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/listops"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/own"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetachedExplicitOperations(t *testing.T) {
	m := ndm.ParseRunning("interface Wireguard0\n!\nobject-group fqdn Manual\n include one.example.org\n exclude no.example.org\n!\nobject-group fqdn Used\n include two.example.org\n!\ndns-proxy\n route object-group Used Wireguard0 auto\n!\n")
	for _, tc := range []struct {
		op   listops.Op
		want int
		ok   bool
	}{
		{listops.Op{Kind: "create", Group: "Fresh", Domain: "first.example.org"}, 2, true},
		{listops.Op{Kind: "create", Group: "Fresh"}, 1, true},
		{listops.Op{Kind: "create", Group: "manual", Domain: "first.example.org"}, 0, false},
		{listops.Op{Kind: "create", Group: "AdaptiveAuto"}, 0, false},
		{listops.Op{Kind: "create", Group: "vwardservice-new"}, 0, false},
		{listops.Op{Kind: "add", Group: "Manual", Domain: "three.example.org"}, 1, true},
		{listops.Op{Kind: "remove", Group: "Manual", Domain: "one.example.org"}, 1, true},
		{listops.Op{Kind: "clear", Group: "Manual"}, 1, true},
		{listops.Op{Kind: "delete", Group: "Manual"}, 1, true},
		{listops.Op{Kind: "delete", Group: "Used"}, 0, false},
	} {
		p, e := detachedListPlan(m, tc.op)
		if (e == nil) != tc.ok || len(p) != tc.want {
			t.Fatalf("%+v: %v %v", tc, p, e)
		}
	}
}

type detachedFake struct {
	run, saved       string
	badSave, unsaved bool
	calls            []string
}

func (f *detachedFake) Snapshot(_ context.Context) (string, *ndm.Model, error) {
	if f.run != f.saved {
		return "", nil, fmt.Errorf("unsaved")
	}
	return f.run, ndm.ParseRunning(f.run), nil
}
func (f *detachedFake) Running(_ context.Context) (string, *ndm.Model, error) {
	return f.run, ndm.ParseRunning(f.run), nil
}
func (f *detachedFake) Send(cmds []string) ([]rci.Result, error) {
	var r []rci.Result
	for _, c := range cmds {
		f.calls = append(f.calls, c)
		status := "ok"
		switch c {
		case "object-group fqdn Fresh":
			f.run += "object-group fqdn Fresh\n!\n"
		case "object-group fqdn Fresh include first.example.org":
			f.run = strings.Replace(f.run, "object-group fqdn Fresh\n!\n", "object-group fqdn Fresh\n include first.example.org\n!\n", 1)
		case "system configuration save":
			if f.badSave {
				status = ""
			} else if !f.unsaved {
				f.saved = f.run
			}
		default:
			return nil, fmt.Errorf("unexpected command")
		}
		r = append(r, rci.Result{Command: c, Status: status, Raw: []byte(`{"parse":{"status":[{"status":"` + status + `"}]}}`)})
	}
	return r, nil
}
func TestDetachedCreatePersistsOrBlocksOnUnknown(t *testing.T) {
	raw := "interface Wireguard0\n!\nobject-group fqdn Other\n include other.example.org\n!\n"
	for _, tc := range []struct {
		name         string
		bad, unsaved bool
		want         string
	}{{"saved", false, false, "changed"}, {"empty_ack", true, false, "unknown"}, {"save_ack_but_flash_unchanged", false, true, "unknown"}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &detachedFake{run: raw, saved: raw, badSave: tc.bad, unsaved: tc.unsaved}
			j := &journal.Journal{Dir: t.TempDir()}
			res := runDetachedList(context.Background(), f, j, listops.Op{Kind: "create", Group: "Fresh", Domain: "first.example.org"}, func(string) error { return nil })
			if res.State != tc.want {
				t.Fatalf("result=%+v calls=%v", res, f.calls)
			}
			p, e := j.Pending(res.Op)
			if e != nil || !p.RequireSaveProof {
				t.Fatalf("pending=%+v err=%v", p, e)
			}
			if tc.want == "changed" {
				if f.run != f.saved || j.Gate() != nil {
					t.Fatal("not saved")
				}
			} else if j.Gate() == nil {
				t.Fatal("unconfirmed transaction not blocked")
			}
			if !strings.Contains(f.run, "include other.example.org") {
				t.Fatal("unrelated list lost")
			}
		})
	}
}

func TestDetachedLocalInventoryCasefoldAndDuplicates(t *testing.T) {
	root := t.TempDir()
	paths := own.Paths{Etc: filepath.Join(root, "etc"), Backup: filepath.Join(root, "backup")}
	for _, d := range []string{paths.Etc, filepath.Join(paths.Etc, "route-engine"), filepath.Join(paths.Etc, "services"), paths.Backup} {
		if e := os.MkdirAll(d, 0700); e != nil {
			t.Fatal(e)
		}
	}
	profile := "VWARD_LAN_ADDRESS=192.168.1.1\nVWARD_LAN_SUBNET=192.168.1.0/24\nVWARD_LAN_INTERFACE=Bridge0\nVWARD_WAN_INTERFACE=GigabitEthernet1\nVWARD_TUNNEL_INTERFACE=OpkgTun0\nVWARD_POLICY_GROUP=Policy\n"
	file := filepath.Join(paths.Etc, "device.conf")
	write := func(path, text string) {
		t.Helper()
		if e := os.WriteFile(path, []byte(text), 0600); e != nil {
			t.Fatal(e)
		}
	}
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("missing profile admitted")
	}
	write(file, profile)
	if e := detachedLocalAllowed(paths, "Fresh"); e != nil {
		t.Fatal(e)
	}
	if detachedLocalAllowed(paths, "policy") == nil {
		t.Fatal("casefold policy alias admitted")
	}
	write(file, profile+"VWARD_POLICY_GROUP=Other\n")
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("duplicate profile admitted")
	}
	write(file, profile)
	prefs := filepath.Join(paths.Etc, "route-engine", "domain-lists.conf")
	write(prefs, "managed.fReSh=1\n")
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("casefold preference admitted")
	}
	write(prefs, "watch.X=1\nwatch.x=0\n")
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("duplicate preference admitted")
	}
	write(prefs, "")
	links := filepath.Join(paths.Etc, "services", "enabled.tsv")
	write(links, "svc\tfReSh\tauto\n")
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("casefold link admitted")
	}
	write(links, "svc\tOther\tauto\nSVC\tElse\tauto\n")
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("duplicate service admitted")
	}
	write(links, "")
	state := filepath.Join(paths.Etc, "services", "owned")
	if e := os.Mkdir(state, 0700); e != nil {
		t.Fatal(e)
	}
	write(filepath.Join(state, "FrEsH"), "claim\n")
	if detachedLocalAllowed(paths, "Fresh") == nil {
		t.Fatal("casefold state admitted")
	}
}
