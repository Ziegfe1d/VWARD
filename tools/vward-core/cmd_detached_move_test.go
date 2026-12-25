package main

import (
	"context"
	"fmt"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/listops"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
	"strings"
	"testing"
)

const moveRaw = "interface Wireguard0\n!\nobject-group fqdn Source\n include one.example.org\n include keep.example.org\n!\nobject-group fqdn Destination\n include existing.example.org\n!\n"

type moveBackend struct {
	run, saved     string
	calls          []string
	failSave       int
	saves          int
	afterDestReads int
	mutateSource   bool
}

func (f *moveBackend) Snapshot(_ context.Context) (string, *ndm.Model, error) {
	if f.saves == 1 && f.mutateSource {
		f.afterDestReads++
		if f.afterDestReads == 2 {
			f.run = strings.Replace(f.run, " include keep.example.org", " include changed.example.org", 1)
			f.saved = f.run
		}
	}
	if f.run != f.saved {
		return "", nil, fmt.Errorf("unsaved")
	}
	return f.run, ndm.ParseRunning(f.run), nil
}
func (f *moveBackend) Running(_ context.Context) (string, *ndm.Model, error) {
	return f.run, ndm.ParseRunning(f.run), nil
}
func (f *moveBackend) Send(cmds []string) ([]rci.Result, error) {
	var r []rci.Result
	for _, c := range cmds {
		f.calls = append(f.calls, c)
		switch c {
		case "object-group fqdn Destination include one.example.org":
			f.run = strings.Replace(f.run, " include existing.example.org\n", " include existing.example.org\n include one.example.org\n", 1)
		case "no object-group fqdn Source include one.example.org":
			if !strings.Contains(f.saved, "include existing.example.org\n include one.example.org") {
				return nil, fmt.Errorf("source write before durable destination")
			}
			f.run = strings.Replace(f.run, " include one.example.org\n", "", 1)
		case "system configuration save":
			f.saves++
			if f.saves == f.failSave {
				return nil, fmt.Errorf("lost save")
			}
			f.saved = f.run
		default:
			return nil, fmt.Errorf("unexpected command")
		}
		r = append(r, rci.Result{Command: c, Status: "message", Raw: []byte(`{"parse":{"status":[{"status":"message"}]}}`)})
	}
	return r, nil
}
func TestDetachedMoveDestinationDurableFirst(t *testing.T) {
	for _, tc := range []struct {
		name   string
		fail   int
		want   string
		writes int
	}{{"success", 0, "changed", 4}, {"destination_save_lost", 1, "unknown", 2}, {"source_save_lost", 2, "unknown", 4}} {
		t.Run(tc.name, func(t *testing.T) {
			f := &moveBackend{run: moveRaw, saved: moveRaw, failSave: tc.fail}
			j := &journal.Journal{Dir: t.TempDir()}
			r := runDetachedMove(context.Background(), f, j, listops.Op{Kind: "move", Src: "Source", Group: "Destination", Domain: "one.example.org"}, func(string) error { return nil })
			if r.State != tc.want || len(f.calls) != tc.writes {
				t.Fatalf("res=%+v calls=%v", r, f.calls)
			}
			if tc.fail == 0 {
				if strings.Count(f.saved, "include one.example.org") != 1 || !strings.Contains(f.saved, "include keep.example.org") || !strings.Contains(f.saved, "include existing.example.org") || j.Gate() != nil {
					t.Fatal("wrong final image")
				}
			} else if j.Gate() == nil {
				t.Fatal("unknown did not block journal")
			}
			if tc.fail == 1 && !strings.Contains(f.run, "object-group fqdn Source\n include one.example.org") {
				t.Fatal("source lost")
			}
		})
	}
}

func TestDetachedMoveRejectsConflictsBeforeWrite(t *testing.T) {
	for _, raw := range []string{
		moveRaw + "dns-proxy\n route object-group Destination Wireguard0 auto\n!\n",
		strings.Replace(moveRaw, " include keep.example.org", " exclude sub.one.example.org\n include keep.example.org", 1),
		strings.Replace(moveRaw, " include existing.example.org", " include example.org\n include existing.example.org", 1),
		moveRaw + "object-group fqdn Other\n include one.example.org\n!\n",
		moveRaw + "ip name-server 192.0.2.1 one.example.org\n!\n",
		strings.Replace(moveRaw, " include one.example.org", " include one.example.org\n include one.example.org", 1),
	} {
		f := &moveBackend{run: raw, saved: raw}
		r := runDetachedMove(context.Background(), f, &journal.Journal{Dir: t.TempDir()}, listops.Op{Kind: "move", Src: "Source", Group: "Destination", Domain: "one.example.org"}, func(string) error { return nil })
		if r.State != "refused" || len(f.calls) > 0 {
			t.Fatalf("unexpected result %+v calls %v", r, f.calls)
		}
	}
}

func TestDetachedMoveCASAndRetry(t *testing.T) {
	op := listops.Op{Kind: "move", Src: "Source", Group: "Destination", Domain: "one.example.org"}
	allowed := func(string) error { return nil }
	f := &moveBackend{run: moveRaw, saved: moveRaw, mutateSource: true}
	j := &journal.Journal{Dir: t.TempDir()}
	r := runDetachedMove(context.Background(), f, j, op, allowed)
	if r.State != "refused" || len(f.calls) != 2 || strings.Count(f.saved, "include one.example.org") != 2 || j.Gate() != nil {
		t.Fatalf("changed source: %+v %v", r, f.calls)
	}
	f.mutateSource = false
	r = runDetachedMove(context.Background(), f, j, op, allowed)
	if r.State != "changed" || len(f.calls) != 4 || strings.Count(f.saved, "include one.example.org") != 1 {
		t.Fatalf("retry: %+v %v", r, f.calls)
	}
	r = runDetachedMove(context.Background(), f, j, op, allowed)
	if r.State != "unchanged" || len(f.calls) != 4 {
		t.Fatalf("repeat: %+v %v", r, f.calls)
	}
}
