package tunnelinventory

import (
	"reflect"
	"strings"
	"testing"
)

func selectionFixture(t *testing.T, complete bool, records ...Record) Inventory {
	t.Helper()
	inv, err := Build(Snapshot{Complete: complete, Interfaces: records})
	if err != nil {
		t.Fatalf("invalid synthetic fixture: %v", err)
	}
	return inv
}

func expectSelection(t *testing.T, inv Inventory, choice Choice, want Result) {
	t.Helper()
	if got := Select(inv, choice); got != want {
		t.Fatalf("selection: got %+v; want %+v", got, want)
	}
}

func TestSelectAutoOne(t *testing.T) {
	others := []Record{
		{ID: "ProviderFixture", NativeType: "PPTP", Role: RoleProvider, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "LANFixture", NativeType: "WireGuard", Role: RoleLAN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "OwnFixture", NativeType: "OpkgTun", Role: RoleOwnVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "OtherFixture", NativeType: "Proxy", Role: RoleOther, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
	}
	expectSelection(t, selectionFixture(t, true, others...), Choice{}, Result{Status: Hold, Reason: "no-candidate"})
	expectSelection(t, selectionFixture(t, true), Choice{}, Result{Status: Hold, Reason: "no-candidate"})
	records := append(others, configuredRecord("ChosenFixture", "WireGuard"))
	expectSelection(t, selectionFixture(t, true, records...), Choice{}, Result{Status: ModelSelected, Reason: "model-selected", ID: "ChosenFixture"})
}

func TestSelectMultipleRequiresExplicit(t *testing.T) {
	down := configuredRecord("DownFixture", "SSTP")
	down.State, down.Link = StateDown, StateDown
	up := configuredRecord("UpFixture", "WireGuard")
	inv := selectionFixture(t, true, down, up)
	expectSelection(t, inv, Choice{}, Result{Status: Hold, Reason: "multiple-candidates"})
	expectSelection(t, inv, Choice{ID: "UpFixture"}, Result{Status: ModelSelected, Reason: "model-selected", ID: "UpFixture"})
	expectSelection(t, inv, Choice{ID: "DownFixture"}, Result{Status: Hold, Reason: "not-ready"})
	expectSelection(t, selectionFixture(t, true, up, configuredRecord("AlsoReady", "OpenVPN")), Choice{}, Result{Status: Hold, Reason: "multiple-candidates"})
	bothDown := configuredRecord("AlsoDown", "OpenVPN")
	bothDown.Link = StateDown
	expectSelection(t, selectionFixture(t, true, down, bothDown), Choice{}, Result{Status: Hold, Reason: "multiple-candidates"})
}

func TestSelectExactIDAndReadiness(t *testing.T) {
	up := configuredRecord("Fixture/Ready", "WireGuard")
	down := configuredRecord("FixtureDown", "SSTP")
	down.State, down.Link = StateDown, StateDown
	mixed := configuredRecord("FixtureMixed", "OpenVPN")
	mixed.Link = StateDown
	nocap := configuredRecord("FixtureNoCap", "Proxy")
	nocap.NativeRoute = CapabilityNo
	inv := selectionFixture(t, true, up, down, mixed, nocap,
		Record{ID: "FixtureProvider", NativeType: "L2TP", Role: RoleProvider, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		Record{ID: "FixtureLAN", NativeType: "WireGuard", Role: RoleLAN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		Record{ID: "FixtureOwn", NativeType: "OpkgTun", Role: RoleOwnVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		Record{ID: "FixtureOther", NativeType: "Proxy", Role: RoleOther, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
	)
	expectSelection(t, inv, Choice{ID: up.ID}, Result{Status: ModelSelected, Reason: "model-selected", ID: up.ID})
	for _, id := range []string{"fixture/ready", "Fixture", "Fixture/Read", "UnlistedFixture"} {
		expectSelection(t, inv, Choice{ID: id}, Result{Status: Hold, Reason: "not-found"})
	}
	for _, id := range []string{"FixtureDown", "FixtureMixed"} {
		expectSelection(t, inv, Choice{ID: id}, Result{Status: Hold, Reason: "not-ready"})
	}
	for _, id := range []string{"FixtureNoCap", "FixtureProvider", "FixtureLAN", "FixtureOwn", "FixtureOther"} {
		expectSelection(t, inv, Choice{ID: id}, Result{Status: Hold, Reason: "not-candidate"})
	}
	for _, id := range []string{" Fixture/Ready", "Fixture/Ready ", "/Fixture", "Fixture/", "Fixture//Ready", "Fixture.Ready", "Fixture\\Ready", "1Fixture", "Fixture\x00Ready", "Fixture\nReady", "Fixtureé", strings.Repeat("X", 65)} {
		expectSelection(t, inv, Choice{ID: id}, Result{Status: Hold, Reason: "invalid-choice"})
	}
	boundary := configuredRecord(strings.Repeat("X", 64), "WireGuard")
	expectSelection(t, selectionFixture(t, true, boundary), Choice{ID: boundary.ID}, Result{Status: ModelSelected, Reason: "model-selected", ID: boundary.ID})
}

func TestSelectUnknownIncompleteAndDown(t *testing.T) {
	up := configuredRecord("KnownReady", "WireGuard")
	for _, choice := range []Choice{{}, {ID: up.ID}, {ID: " bad"}} {
		expectSelection(t, Inventory{}, choice, Result{Status: Hold, Reason: "invalid-inventory"})
		expectSelection(t, selectionFixture(t, false), choice, Result{Status: Hold, Reason: "incomplete-snapshot"})
		expectSelection(t, selectionFixture(t, false, up), choice, Result{Status: Hold, Reason: "incomplete-snapshot"})
	}
	unknownRole := Record{ID: "FixtureRole", NativeType: "WireGuard", Role: RoleUnknown, State: StateUp, Link: StateUp, NativeRoute: CapabilityUnknown}
	unknownCap := configuredRecord("FixtureCap", "Proxy")
	unknownCap.NativeRoute = CapabilityUnknown
	unknownState := configuredRecord("FixtureState", "SSTP")
	unknownState.State = StateUnknown
	unknownLink := configuredRecord("FixtureLink", "OpenVPN")
	unknownLink.Link = StateUnknown
	unknownType := configuredRecord("FixtureType", "unknown")
	unlistedType := configuredRecord("FixtureUnlisted", "Unlisted")
	for _, uncertain := range []Record{unknownRole, unknownCap, unknownState, unknownLink, unknownType, unlistedType} {
		inv := selectionFixture(t, true, up, uncertain)
		for _, choice := range []Choice{{}, {ID: up.ID}, {ID: uncertain.ID}, {ID: " bad"}} {
			expectSelection(t, inv, choice, Result{Status: Hold, Reason: "unknown-evidence"})
		}
		expectSelection(t, selectionFixture(t, false, up, uncertain), Choice{ID: up.ID}, Result{Status: Hold, Reason: "incomplete-snapshot"})
	}
	providerDown := Record{ID: "ProviderDown", NativeType: "PPTP", Role: RoleProvider, State: StateDown, Link: StateUnknown, NativeRoute: CapabilityNA}
	expectSelection(t, selectionFixture(t, true, providerDown, up), Choice{}, Result{Status: ModelSelected, Reason: "model-selected", ID: up.ID})
	down := configuredRecord("KnownDown", "WireGuard")
	down.State, down.Link = StateDown, StateDown
	expectSelection(t, selectionFixture(t, true, down), Choice{}, Result{Status: Hold, Reason: "not-ready"})
	expectSelection(t, selectionFixture(t, true, down), Choice{ID: down.ID}, Result{Status: Hold, Reason: "not-ready"})
	mixed := configuredRecord("KnownMixed", "WireGuard")
	mixed.State = StateDown
	expectSelection(t, selectionFixture(t, true, mixed), Choice{}, Result{Status: Hold, Reason: "not-ready"})
}

func TestSelectOrderIndependenceAndConcurrent(t *testing.T) {
	records := []Record{
		configuredRecord("SelectedFixture", "WireGuard"),
		configuredRecord("InactiveFixture", "OpenVPN"),
		{ID: "OtherFixture", NativeType: "PPTP", Role: RoleProvider, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
	}
	records[1].Link = StateDown
	original := append([]Record(nil), records...)
	inv := selectionFixture(t, true, records...)
	want := Result{Status: ModelSelected, Reason: "model-selected", ID: "SelectedFixture"}
	choice := Choice{ID: "SelectedFixture"}
	wantAuto := Result{Status: Hold, Reason: "multiple-candidates"}
	entries := inv.Entries()
	order := [][]int{{0, 1, 2}, {0, 2, 1}, {1, 0, 2}, {1, 2, 0}, {2, 0, 1}, {2, 1, 0}}
	for _, p := range order {
		perm := []Record{records[p[0]], records[p[1]], records[p[2]]}
		other := selectionFixture(t, true, perm...)
		expectSelection(t, other, choice, want)
		expectSelection(t, other, Choice{}, wantAuto)
		if !reflect.DeepEqual(other.Entries(), entries) {
			t.Fatal("input order changed synthetic inventory")
		}
	}
	copyOfEntries := inv.Entries()
	copyOfEntries[0] = Entry{ID: "ChangedFixture"}
	results := make(chan [2]Result, 32)
	for i := 0; i < cap(results); i++ {
		go func() {
			results <- [2]Result{Select(inv, choice), Select(inv, Choice{})}
		}()
	}
	for i := 0; i < cap(results); i++ {
		if got := <-results; got != [2]Result{want, wantAuto} {
			t.Fatalf("concurrent selection changed: %+v", got)
		}
	}
	if !reflect.DeepEqual(records, original) || !reflect.DeepEqual(inv.Entries(), entries) {
		t.Fatal("selection mutated fixture or inventory")
	}
}
