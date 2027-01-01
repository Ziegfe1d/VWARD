package tunnelinventory

import (
	"errors"
	"fmt"
	"reflect"
	"strings"
	"testing"
)

func configuredRecord(id, nativeType string) Record {
	return Record{ID: id, NativeType: nativeType, Role: RoleExistingVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityYes}
}

func TestBuildClassification(t *testing.T) {
	fixture := []Record{
		configuredRecord("Kappa", "OpkgTap"),
		configuredRecord("Alpha", "wIrEgUaRd"),
		configuredRecord("Bravo", "AmneziaWG"),
		configuredRecord("Charlie", "OpenVPN"),
		configuredRecord("Delta", "SSTP"),
		configuredRecord("Echo", "PPTP"),
		configuredRecord("Foxtrot", "L2TP"),
		configuredRecord("Golf", "IPsec"),
		configuredRecord("Hotel", "IKE"),
		configuredRecord("India", "xFrM"),
		configuredRecord("Juliet", "Proxy"),
		configuredRecord("Lima", "OpkgTun"),
		{ID: "Mike", NativeType: "PPTP", Role: RoleProvider, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "November", NativeType: "L2TP", Role: RoleProvider, State: StateDown, Link: StateUnknown, NativeRoute: CapabilityNA},
		{ID: "Oscar", NativeType: "OpkgTun", Role: RoleOwnVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "Papa", NativeType: "WireGuard", Role: RoleLAN, State: StateUnknown, Link: StateUnknown, NativeRoute: CapabilityNA},
		{ID: "Quebec", NativeType: "Proxy", Role: RoleExistingVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityUnknown},
		{ID: "Romeo", NativeType: "WireGuard", Role: RoleUnknown, State: StateUp, Link: StateUp, NativeRoute: CapabilityUnknown},
		{ID: "Sierra", NativeType: "Unlisted", Role: RoleExistingVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "Tango", NativeType: "WireGuard", Role: RoleExistingVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNo},
		{ID: "Uniform", NativeType: "OpenVPN", Role: RoleExistingVPN, State: StateDown, Link: StateDown, NativeRoute: CapabilityYes},
		{ID: "Victor", NativeType: "SSTP", Role: RoleExistingVPN, State: StateUp, Link: StateDown, NativeRoute: CapabilityYes},
		{ID: "Whiskey", NativeType: "SSTP", Role: RoleExistingVPN, State: StateUnknown, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "xray", NativeType: "unknown", Role: RoleExistingVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "Yankee", NativeType: "OpkgTap", Role: RoleOther, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "Zulu", NativeType: "OpenVPN", Role: RoleExistingVPN, State: StateUp, Link: StateUnknown, NativeRoute: CapabilityYes},
	}
	orig := append([]Record(nil), fixture...)
	got, err := Build(Snapshot{Complete: true, Interfaces: fixture})
	if err != nil {
		t.Fatal(err)
	}
	up := func(id string, family Family) Entry {
		return Entry{ID: id, Family: family, Role: RoleExistingVPN, State: StateUp, Link: StateUp, Candidate: true, Ready: true}
	}
	want := []Entry{
		up("Alpha", FamilyWireGuard),
		up("Bravo", FamilyAmneziaWG),
		up("Charlie", FamilyOpenVPN),
		up("Delta", FamilySSTP),
		up("Echo", FamilyPPTP),
		up("Foxtrot", FamilyL2TP),
		up("Golf", FamilyIPsec),
		up("Hotel", FamilyIPsec),
		up("India", FamilyIPsec),
		up("Juliet", FamilyProxy),
		up("Kappa", FamilyOpkg),
		up("Lima", FamilyOpkg),
		{ID: "Mike", Family: FamilyPPTP, Role: RoleProvider, State: StateUp, Link: StateUp},
		{ID: "November", Family: FamilyL2TP, Role: RoleProvider, State: StateDown, Link: StateUnknown},
		{ID: "Oscar", Family: FamilyOpkg, Role: RoleOwnVPN, State: StateUp, Link: StateUp},
		{ID: "Papa", Family: FamilyWireGuard, Role: RoleLAN, State: StateUnknown, Link: StateUnknown},
		{ID: "Quebec", Family: FamilyProxy, Role: RoleExistingVPN, State: StateUp, Link: StateUp, Uncertain: true},
		{ID: "Romeo", Family: FamilyWireGuard, Role: RoleUnknown, State: StateUp, Link: StateUp, Uncertain: true},
		{ID: "Sierra", Family: FamilyOther, Role: RoleExistingVPN, State: StateUp, Link: StateUp, Uncertain: true},
		{ID: "Tango", Family: FamilyWireGuard, Role: RoleExistingVPN, State: StateUp, Link: StateUp},
		{ID: "Uniform", Family: FamilyOpenVPN, Role: RoleExistingVPN, State: StateDown, Link: StateDown, Candidate: true},
		{ID: "Victor", Family: FamilySSTP, Role: RoleExistingVPN, State: StateUp, Link: StateDown, Candidate: true},
		{ID: "Whiskey", Family: FamilySSTP, Role: RoleExistingVPN, State: StateUnknown, Link: StateUp, Candidate: true, Uncertain: true},
		{ID: "xray", Family: FamilyUnknown, Role: RoleExistingVPN, State: StateUp, Link: StateUp, Uncertain: true},
		{ID: "Yankee", Family: FamilyOpkg, Role: RoleOther, State: StateUp, Link: StateUp},
		{ID: "Zulu", Family: FamilyOpenVPN, Role: RoleExistingVPN, State: StateUp, Link: StateUnknown, Candidate: true, Uncertain: true},
	}
	if !got.valid || !got.complete || !reflect.DeepEqual(got.Entries(), want) {
		t.Fatalf("unexpected classification: %+v", got.Entries())
	}
	if !reflect.DeepEqual(fixture, orig) {
		t.Fatal("Build mutated input")
	}
}

func TestBuildRejectsInvalid(t *testing.T) {
	check := func(name string, snapshot Snapshot, reason string) {
		t.Run(name, func(t *testing.T) {
			got, err := Build(snapshot)
			if !errors.Is(err, ErrHold) || err.Error() != "HOLD: tunnel inventory not confirmed: "+reason {
				t.Fatalf("unexpected error: %v", err)
			}
			if !reflect.DeepEqual(got, Inventory{}) {
				t.Fatal("invalid input returned partial inventory")
			}
		})
	}
	good := configuredRecord("FixtureA", "WireGuard")
	for i, id := range []string{"", "1abc", "_abc", "/abc", "A/", "A//B", "A.B", "A\\B", " A", "A ", "A\tB", "A\nB", "A\x00B", "Aé", strings.Repeat("A", 65)} {
		bad := good
		bad.ID = id
		check(fmt.Sprintf("id-%d", i), Snapshot{Complete: true, Interfaces: []Record{good, bad}}, "invalid-record")
	}
	for i, typ := range []string{"", "1type", "_type", "A/B", "A.B", "A\\B", " A", "A ", "A\tB", "A\x00B", "Aé", strings.Repeat("A", 33)} {
		bad := good
		bad.NativeType = typ
		check(fmt.Sprintf("type-%d", i), Snapshot{Complete: true, Interfaces: []Record{bad}}, "invalid-record")
	}
	badRecords := []Record{
		{ID: "A", NativeType: "WireGuard", State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "A", NativeType: "WireGuard", Role: "bogus", State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "A", NativeType: "WireGuard", Role: RoleExistingVPN, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "A", NativeType: "WireGuard", Role: RoleExistingVPN, State: StateUp, Link: "bogus", NativeRoute: CapabilityYes},
		{ID: "A", NativeType: "WireGuard", Role: RoleExistingVPN, State: StateUp, Link: StateUp},
		{ID: "A", NativeType: "WireGuard", Role: RoleExistingVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNA},
		{ID: "A", NativeType: "WireGuard", Role: RoleUnknown, State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "A", NativeType: "WireGuard", Role: RoleProvider, State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
		{ID: "A", NativeType: "WireGuard", Role: RoleLAN, State: StateUp, Link: StateUp, NativeRoute: CapabilityNo},
		{ID: "A", NativeType: "WireGuard", Role: RoleOwnVPN, State: StateUp, Link: StateUp, NativeRoute: CapabilityUnknown},
		{ID: "A", NativeType: "WireGuard", Role: RoleOther, State: StateUp, Link: StateUp, NativeRoute: CapabilityYes},
	}
	for i, bad := range badRecords {
		check(fmt.Sprintf("record-%d", i), Snapshot{Complete: true, Interfaces: []Record{good, bad}}, "invalid-record")
	}
	check("duplicate", Snapshot{Complete: true, Interfaces: []Record{good, configuredRecord("fIXTUREa", "SSTP")}}, "duplicate-id")
	many := make([]Record, 128)
	for i := range many {
		many[i] = configuredRecord(fmt.Sprintf("Fixture%d", i), "WireGuard")
	}
	if got, err := Build(Snapshot{Complete: true, Interfaces: many}); err != nil || len(got.Entries()) != 128 {
		t.Fatalf("128 record boundary: %v / %d", err, len(got.Entries()))
	}
	check("129-record-limit-first", Snapshot{Complete: true, Interfaces: append(many, Record{})}, "snapshot-limit")
	boundary := configuredRecord(strings.Repeat("A", 64), strings.Repeat("T", 32))
	if got, err := Build(Snapshot{Complete: true, Interfaces: []Record{boundary, configuredRecord("A/B-1_C", "WireGuard")}}); err != nil || len(got.Entries()) != 2 {
		t.Fatalf("valid exact length/slash boundaries: %+v %v", got, err)
	}
	for _, complete := range []bool{false, true} {
		got, err := Build(Snapshot{Complete: complete})
		if err != nil || !got.valid || got.complete != complete || len(got.Entries()) != 0 {
			t.Fatalf("empty snapshot: %+v %v", got, err)
		}
	}
	got, err := Build(Snapshot{Interfaces: []Record{good}})
	if err != nil || !got.valid || got.complete || len(got.Entries()) != 1 {
		t.Fatalf("display-only incomplete snapshot: %+v %v", got, err)
	}
	if (Inventory{}).valid || len((Inventory{}).Entries()) != 0 {
		t.Fatal("zero inventory must not be valid")
	}
}

func TestInventoryDefensiveCopyAndConcurrent(t *testing.T) {
	input := []Record{configuredRecord("Zulu", "WireGuard"), configuredRecord("alpha", "SSTP")}
	before := append([]Record(nil), input...)
	snapshot := Snapshot{Complete: true, Interfaces: input}
	got, err := Build(snapshot)
	if err != nil {
		t.Fatal(err)
	}
	want := got.Entries()
	copyOfEntries := got.Entries()
	copyOfEntries[0] = Entry{ID: "Mutated"}
	if !reflect.DeepEqual(got.Entries(), want) {
		t.Fatal("Entries returned mutable internal slice")
	}
	results := make(chan bool, 32)
	for i := 0; i < cap(results); i++ {
		go func() {
			inv, err := Build(snapshot)
			results <- err == nil && reflect.DeepEqual(inv.Entries(), want) && reflect.DeepEqual(got.Entries(), want)
		}()
	}
	for i := 0; i < cap(results); i++ {
		if !<-results {
			t.Fatal("concurrent read/build was not deterministic")
		}
	}
	if !reflect.DeepEqual(input, before) {
		t.Fatal("Build mutated fixture")
	}
}
