package main

import (
	"errors"
	"path/filepath"
	"strings"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

type importTestRouter struct {
	model                        *ndm.Model
	saves, batches               int
	partial, lostReads, lostSave bool
}

func (r *importTestRouter) Read(_ []string) (*ndm.Model, error) {
	if r.lostReads && r.batches > 0 {
		return nil, errors.New("lost read")
	}
	return r.model.Clone(), nil
}
func (r *importTestRouter) Send(cmds []string) ([]rci.Result, error) {
	if len(cmds) == 1 && cmds[0] == "system configuration save" {
		r.saves++
		if r.lostSave {
			return nil, errors.New("lost save reply")
		}
		return []rci.Result{{Status: "message"}}, nil
	}
	r.batches++
	var out []rci.Result
	for i, c := range cmds {
		if r.partial && r.batches == 1 && i > 0 {
			return out, errors.New("reply lost mid-batch")
		}
		if err := r.model.Apply(c); err != nil {
			return nil, err
		}
		out = append(out, rci.Result{Status: "message"})
	}
	return out, nil
}
func newImportTest(t *testing.T) (*importTestRouter, *journal.Journal, importPlan) {
	t.Helper()
	r := &importTestRouter{model: ndm.ParseRunning("object-group fqdn local-list\n    include old.example\n!\nobject-group fqdn untouched\n    include keep.example\n!\n")}
	j := &journal.Journal{Dir: filepath.Join(t.TempDir(), "journal")}
	p, err := importRead(strings.NewReader(`{"version":1,"target":"local-list","before":{"include":["old.example"],"exclude":[]},"add":{"include":["new.example"],"exclude":["skip.example"]}}`))
	if err != nil {
		t.Fatal(err)
	}
	return r, j, p
}
func TestPortableImportApplyOnceAndStale(t *testing.T) {
	r, j, p := newImportTest(t)
	pre := r.model.Fingerprint("group:untouched")
	preview, err := portableImport(r, j, p, "", "own")
	if err != nil || preview.Token == "" || r.batches != 0 {
		t.Fatalf("preview %+v %v", preview, err)
	}
	if _, err = portableImport(r, j, p, preview.Token, "new-owner"); err == nil || r.batches != 0 {
		t.Fatal("stale owner was not refused")
	}
	res, err := portableImport(r, j, p, preview.Token, "own")
	if err != nil || res.Result != "changed" || r.batches != 1 || r.saves != 1 || !strings.Contains(r.model.Fingerprint("group:local-list"), "exclude skip.example") || r.model.Fingerprint("group:untouched") != pre {
		t.Fatalf("apply %+v %v: batches=%d saves=%d", res, err, r.batches, r.saves)
	}
	if _, err = portableImport(r, j, p, preview.Token, "own"); err == nil || r.batches != 1 {
		t.Fatal("stale plan was replayed")
	}
	p.Before = importMembers{[]string{"old.example", "new.example"}, []string{"skip.example"}}
	p.Add = importMembers{[]string{}, []string{}}
	preview, err = portableImport(r, j, p, "", "own")
	if err != nil {
		t.Fatal(err)
	}
	res, err = portableImport(r, j, p, preview.Token, "own")
	if err != nil || res.Result != "unchanged" || r.batches != 1 || r.saves != 1 {
		t.Fatalf("repeat %+v %v", res, err)
	}
}
func TestPortableImportFaults(t *testing.T) {
	for _, mode := range []string{"partial", "read-lost", "save-lost", "route"} {
		t.Run(mode, func(t *testing.T) {
			r, j, p := newImportTest(t)
			preview, err := portableImport(r, j, p, "", "own")
			if err != nil {
				t.Fatal(err)
			}
			before := r.model.Fingerprint("group:local-list")
			switch mode {
			case "partial":
				r.partial = true
			case "read-lost":
				r.lostReads = true
			case "save-lost":
				r.lostSave = true
			case "route":
				r.model = ndm.ParseRunning("object-group fqdn local-list\n    include old.example\n!\ndns-proxy\n    route object-group local-list Wireguard1\n!\n")
			}
			if _, err = portableImport(r, j, p, preview.Token, "own"); err == nil {
				t.Fatal("unexpected success")
			}
			if mode == "route" && r.batches != 0 {
				t.Fatal("routed destination changed")
			}
			if mode == "partial" && (r.model.Fingerprint("group:local-list") != before || r.batches != 2 || r.saves != 1 || j.Gate() != nil) {
				t.Fatalf("partial rollback not proven; writes=%d saves=%d", r.batches, r.saves)
			}
			if mode == "save-lost" && (r.batches != 1 || r.saves != 1) {
				t.Fatalf("uncertain save retried or compensated: batches=%d saves=%d", r.batches, r.saves)
			}
			if (mode == "save-lost" || mode == "read-lost") && j.Gate() == nil {
				t.Fatal("unproved operation did not block later writes")
			}
		})
	}
}
