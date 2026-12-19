package adaptive

import (
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/journal"
	"github.com/Ziegfe1d/VWARD/tools/vward-core/internal/ndm"
	"slices"
	"testing"
	"time"
)

const ruLegacyFixture = "interface PPPoE0\n!\ninterface OpkgTun0\n!\nobject-group fqdn AdaptiveAuto\n include approved.example.ru\n include retained.example.ru\n include manual.example.ru\n include outside.example\n!\nobject-group fqdn OwnerVPN\n include manual.example.ru\n!\ndns-proxy\n route object-group AdaptiveAuto OpkgTun0 auto\n route object-group OwnerVPN OpkgTun0\n!\n"

func TestRUWANLegacyOwnerApproval(t *testing.T) {
	const wan = "PPPoE0"
	const on = "ruwan-0000000000000001"
	const off = "ruwan-0000000000000002"
	lab := &ruWANLab{model: ndm.ParseRunning(ruLegacyFixture)}
	j := &journal.Journal{Dir: t.TempDir()}
	admit := func(string) error { return nil }
	protected := func() ([]string, error) { return nil, nil }
	baseline := lab.model.Clone()
	review, err := ReviewRUWANLegacy(lab.model, wan, nil)
	if err != nil || !slices.Equal(review.Eligible, []string{"approved.example.ru", "retained.example.ru"}) {
		t.Fatalf("unexpected approval choices: %+v %v", review, err)
	}
	if err := CommitRUWANLegacy(lab, j, on, wan, review.Token, []string{"manual.example.ru"}, admit, protected); err == nil || lab.batches != 0 {
		t.Fatal("manually pinned route was accepted for migration")
	}
	if err := CommitRUWANLegacy(lab, j, on, wan, "stale", []string{"approved.example.ru"}, admit, protected); err == nil || lab.batches != 0 {
		t.Fatal("stale plan was accepted for migration")
	}
	if err := CommitRUWANLegacy(lab, j, on, wan, review.Token, []string{"approved.example.ru"}, admit, protected); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(lab.model.Groups["AdaptiveAuto"].Include, baseline.Groups["AdaptiveAuto"].Include) ||
		!slices.Equal(lab.model.Groups["AdaptiveAuto"].Exclude, []string{"approved.example.ru"}) ||
		!slices.Contains(lab.model.Groups[RUWANGroup].Exclude, "retained.example.ru") ||
		!slices.Contains(lab.model.Groups[RUWANGroup].Exclude, "manual.example.ru") ||
		ServiceRouteImageFor(lab.model, "OwnerVPN") != ServiceRouteImageFor(baseline, "OwnerVPN") {
		t.Fatal("selected migration affected protected or unselected entries")
	}
	if err := lab.model.Apply("object-group fqdn AdaptiveAuto include added-later.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := baseline.Apply("object-group fqdn AdaptiveAuto include added-later.example.com"); err != nil {
		t.Fatal(err)
	}
	if err := CommitRUWAN(lab, j, off, "", false, nil); err != nil {
		t.Fatal(err)
	}
	if lab.model.Groups[RUWANGroup] != nil || ServiceRouteImageFor(lab.model, "AdaptiveAuto") != ServiceRouteImageFor(baseline, "AdaptiveAuto") {
		t.Fatal("owned withdrawal did not restore original adaptive configuration")
	}
}

func TestRUWANLegacyCompensationOrDrift(t *testing.T) {
	const wan = "PPPoE0"
	const on = "ruwan-1000000000000001"
	const off = "ruwan-1000000000000002"
	admit := func(string) error { return nil }
	protected := func() ([]string, error) { return nil, nil }
	for _, failSave := range []bool{false, true} {
		lab := &ruWANLab{model: ndm.ParseRunning(ruLegacyFixture), rejectSave: failSave}
		j := &journal.Journal{Dir: t.TempDir()}
		baseline := lab.model.Clone()
		review, err := ReviewRUWANLegacy(lab.model, wan, nil)
		if err != nil {
			t.Fatal(err)
		}
		err = CommitRUWANLegacy(lab, j, on, wan, review.Token, []string{"approved.example.ru"}, admit, protected)
		if failSave {
			if err == nil || lab.model.Groups[RUWANGroup] != nil || ServiceRouteImageFor(lab.model, "AdaptiveAuto") != ServiceRouteImageFor(baseline, "AdaptiveAuto") {
				t.Fatal("lost save not compensated")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := lab.model.Apply("object-group fqdn AdaptiveAuto include sub.approved.example.ru"); err != nil {
			t.Fatal(err)
		}
		before := lab.batches
		if err := CommitRUWAN(lab, j, off, "", false, nil); err == nil || lab.batches != before {
			t.Fatal("overlapping additive drift was accepted")
		}
		if err := lab.model.Apply("no object-group fqdn AdaptiveAuto include sub.approved.example.ru"); err != nil {
			t.Fatal(err)
		}
		if err := lab.model.Apply("object-group fqdn AdaptiveAuto exclude owner-edited.example"); err != nil {
			t.Fatal(err)
		}
		after := lab.batches
		if err := CommitRUWAN(lab, j, off, "", false, nil); err == nil || after != lab.batches {
			t.Fatal("drifted shared group was silently changed")
		}
	}
}

func TestRUWANInsertionProvenance(t *testing.T) {
	lab := &ruWANLab{model: ndm.ParseRunning(ruLegacyFixture)}
	j := &journal.Journal{Dir: t.TempDir()}
	w := &Writer{R: lab, J: j, Group: "AdaptiveAuto", Limit: 50}
	owned := &Owned{Names: map[string]*Name{}}
	owned.AdoptGroup(map[string]bool{"retained.example.ru": true}, time.Now())
	if owned.Names["retained.example.ru"].InsertionReceipt != "" {
		t.Fatal("adoption falsely got native insertion proof")
	}
	add, err := w.Add([]string{"newly-added.example.com"}, time.Now())
	if err != nil || add.InsertionReceipt == "" || len(add.Added) != 1 || !j.Saved(add.InsertionReceipt) {
		t.Fatalf("new verified write lacked receipt: %+v %v", add, err)
	}
	same, err := w.Add([]string{"newly-added.example.com"}, time.Now())
	if err != nil || same.InsertionReceipt != "" || len(same.Added) != 0 {
		t.Fatal("duplicate observation falsely got insertion proof")
	}
}
