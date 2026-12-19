package adaptive

import (
	"fmt"
	"testing"

	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/rci"
)

type ruWANLab struct {
	model      *ndm.Model
	batches    int
	rejectSave bool
}

func (l *ruWANLab) Read(_ []string) (*ndm.Model, error) {
	out := l.model.Clone()
	for _, area := range ruWANAreas {
		out.Read[area] = true
	}
	return out, nil
}

func (l *ruWANLab) Send(commands []string) ([]rci.Result, error) {
	l.batches++
	var out []rci.Result
	for _, cmd := range commands {
		if cmd == "system configuration save" {
			if l.rejectSave {
				l.rejectSave = false
				return nil, fmt.Errorf("unconfirmed save")
			}
		} else if err := l.model.Apply(cmd); err != nil {
			return nil, err
		}
		out = append(out, rci.Result{Status: "message", Command: cmd})
	}
	return out, nil
}

func TestRUWANCommitLifecycle(t *testing.T) {
	const wan = "PPPoE0"
	const start = "interface PPPoE0\n!\ninterface OpkgTun0\n!\nobject-group fqdn OwnerVPN\n include media.example.ru\n!\ndns-proxy\n route object-group OwnerVPN OpkgTun0\n!\n"
	const on = "ruwan-0000000000000001"
	const off = "ruwan-0000000000000002"
	admit := func(w string) error {
		if w != wan {
			return fmt.Errorf("bad WAN")
		}
		return nil
	}
	t.Run("on repeat off preserves explicit VPN", func(t *testing.T) {
		lab := &ruWANLab{model: ndm.ParseRunning(start)}
		j := &journal.Journal{Dir: t.TempDir()}
		owned := ServiceRouteImageFor(lab.model, "OwnerVPN")
		if err := CommitRUWAN(lab, j, on, wan, true, admit); err != nil {
			t.Fatal(err)
		}
		n := lab.batches
		excluded, routes := lab.model.Groups[RUWANGroup].Exclude, lab.model.RoutesOf(RUWANGroup)
		if len(routes) != 1 || routes[0].Target != wan || len(excluded) != 1 || excluded[0] != "media.example.ru" {
			t.Fatalf("unexpected applied routing: %+v %+v", routes, excluded)
		}
		if err := CommitRUWAN(lab, j, on, wan, true, admit); err != nil || n != lab.batches {
			t.Fatalf("repeat produced a write: %v", err)
		}
		if err := CommitRUWAN(lab, j, off, "", false, nil); err != nil {
			t.Fatal(err)
		}
		if lab.model.Groups[RUWANGroup] != nil || len(lab.model.RoutesOf(RUWANGroup)) != 0 ||
			ServiceRouteImageFor(lab.model, "OwnerVPN") != owned {
			t.Fatal("withdrawal changed unrelated configuration")
		}
	})
	t.Run("unverified and foreign groups cannot write", func(t *testing.T) {
		lab := &ruWANLab{model: ndm.ParseRunning(start)}
		j := &journal.Journal{Dir: t.TempDir()}
		if err := CommitRUWAN(lab, j, on, wan, true, nil); err == nil || lab.batches != 0 {
			t.Fatal("unverified activation was allowed")
		}
		if err := lab.model.Apply("object-group fqdn " + RUWANGroup); err != nil {
			t.Fatal(err)
		}
		if err := CommitRUWAN(lab, j, off, wan, false, nil); err == nil || lab.batches != 0 {
			t.Fatal("foreign group withdrawal was allowed")
		}
	})
	t.Run("unconfirmed save is compensated", func(t *testing.T) {
		lab := &ruWANLab{model: ndm.ParseRunning(start), rejectSave: true}
		j := &journal.Journal{Dir: t.TempDir()}
		if err := CommitRUWAN(lab, j, on, wan, true, admit); err == nil {
			t.Fatal("unconfirmed save reported success")
		}
		if lab.model.Groups[RUWANGroup] != nil || len(lab.model.RoutesOf(RUWANGroup)) != 0 || j.Saved(on) {
			t.Fatal("failed activation remained applied or owned")
		}
	})
}
