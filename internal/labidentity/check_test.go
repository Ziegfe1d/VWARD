package labidentity

import (
	"reflect"
	"strconv"
	"strings"
	"testing"
)

func checkFixturePlan(t *testing.T, req Request) Plan {
	t.Helper()
	p, err := Build(req)
	if err != nil {
		t.Fatal(err)
	}
	return p
}

func checkPresent(r Resource) Observed {
	return Observed{Resource: r, Present: true, Known: true, IdentityConfirmed: true}
}

func checkAbsent(r Resource) Observed {
	return Observed{Resource: r, Known: true}
}

func checkSnapshot(entries ...Observed) Snapshot {
	return Snapshot{Complete: true, Observed: entries}
}

func checkExpected(t *testing.T, p Plan, s Snapshot, status Status, reason string) {
	t.Helper()
	want := Result{Status: status, Reason: reason}
	if got := Check(p, s); got != want {
		t.Fatalf("Check = %+v; want %+v", got, want)
	}
}

func TestCheckCompleteDisjoint(t *testing.T) {
	for _, mode := range []Mode{All, VPN, ADS} {
		t.Run(string(mode), func(t *testing.T) {
			p := checkFixturePlan(t, fixtureRequest(mode))
			checkExpected(t, p, checkSnapshot(), ModelClear, "model-clear")
			s := checkSnapshot(
				checkPresent(Resource{Kind: Path, Name: "path", Value: "/tmp/vward-lab-test-other/case-2"}),
				checkPresent(Resource{Kind: Path, Name: "root-sibling", Value: "/tmp/vward-lab-test-suite/case-12"}),
				checkPresent(Resource{Kind: Label, Name: "label", Value: "vward-lab-case-10"}),
				checkPresent(Resource{Kind: Port, Name: "port", Number: 29999}),
				checkAbsent(Resource{Kind: Path, Name: "absent", Value: p.Resources()[0].Value}),
			)
			before := append([]Observed(nil), s.Observed...)
			planBefore := p.Resources()
			checkExpected(t, p, s, ModelClear, "model-clear")
			if !reflect.DeepEqual(s.Observed, before) || !reflect.DeepEqual(p.Resources(), planBefore) {
				t.Fatal("Check altered input")
			}
		})
	}
}

func TestCheckUnknownOrIncomplete(t *testing.T) {
	p := checkFixturePlan(t, fixtureRequest(All))
	checkExpected(t, p, Snapshot{}, Hold, "incomplete-snapshot")
	checkExpected(t, Plan{}, checkSnapshot(), Hold, "invalid-plan")
	altered := p
	altered.resources = p.Resources()
	altered.resources[0].Value += "-changed"
	checkExpected(t, altered, checkSnapshot(), Hold, "invalid-plan")
	altered.resources = nil
	checkExpected(t, altered, checkSnapshot(), Hold, "invalid-plan")
	altered.resources = make([]Resource, 25)
	checkExpected(t, altered, checkSnapshot(), Hold, "invalid-plan")
	r := Resource{Kind: Path, Name: "unrelated", Value: "/unrelated"}
	for _, tc := range []struct {
		name string
		o Observed
		reason string
	}{
		{"unknown-present", Observed{Resource:r, Present:true}, "unknown-identity"},
		{"unknown-absent", Observed{Resource:r}, "unknown-identity"},
		{"alias-present", Observed{Resource:r, Present:true, Known:true, IdentityConfirmed:true, Alias:true}, "unknown-identity"},
		{"alias-absent", Observed{Resource:r, Known:true, Alias:true}, "unknown-identity"},
		{"unconfirmed-present", Observed{Resource:r, Present:true, Known:true}, "unknown-identity"},
		{"confirmed-absent", Observed{Resource:r, Known:true, IdentityConfirmed:true}, "invalid-observation"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checkExpected(t, p, checkSnapshot(tc.o), Hold, tc.reason)
		})
	}
}

func TestCheckCollisions(t *testing.T) {
	p := checkFixturePlan(t, fixtureRequest(All))
	root := p.Resources()[0].Value
	for _, r := range []Resource{
		{Kind:Path, Name:"same-root", Value:root},
		{Kind:Path, Name:"ancestor", Value:"/tmp/vward-lab-test-suite"},
		{Kind:Path, Name:"descendant", Value:root+"/another"},
		{Kind:Path, Name:"global", Value:"/"},
		{Kind:Label, Name:"label", Value:"VWARD-LAB-CASE-1"},
		{Kind:Port, Name:"port", Number:20001},
		{Kind:Port, Name:"other-protocol", Number:20005},
	} {
		t.Run(r.Name, func(t *testing.T) {
			checkExpected(t, p, checkSnapshot(checkPresent(r)), Hold, "resource-conflict")
			checkExpected(t, p, checkSnapshot(checkAbsent(r)), ModelClear, "model-clear")
		})
	}
	checkExpected(t, p, checkSnapshot(checkPresent(Resource{Kind:Path, Name:"sibling", Value:root+"2"})), ModelClear, "model-clear")

	for _, pair := range [][2]Resource{
		{{Kind:Path, Name:"same", Value:"/elsewhere"}, {Kind:Path, Name:"other", Value:"/elsewhere"}},
		{{Kind:Label, Name:"same", Value:"Other"}, {Kind:Label, Name:"other", Value:"OTHER"}},
		{{Kind:Port, Name:"same", Number:25000}, {Kind:Port, Name:"other", Number:25000}},
		{{Kind:Path, Name:"same", Value:root}, {Kind:Path, Name:"other", Value:root}},
	} {
		checkExpected(t, p, checkSnapshot(checkAbsent(pair[0]), checkAbsent(pair[1])), Hold, "invalid-observation")
		checkExpected(t, p, checkSnapshot(checkPresent(pair[0]), checkAbsent(pair[1])), Hold, "invalid-observation")
		checkExpected(t, p, checkSnapshot(checkPresent(pair[0]), checkPresent(pair[1])), Hold, "invalid-observation")
	}

	inventory := func(p Plan) Snapshot {
		rs := p.Resources()
		obs := make([]Observed, len(rs))
		for i, r := range rs {
			obs[i] = checkPresent(r)
		}
		return checkSnapshot(obs...)
	}
	req := fixtureRequest(All)
	req.FixtureRoot = "/tmp/vward-lab-test-other"
	req.ProbePort = 22001
	req.ADSPorts = [4]uint16{22002, 22003, 22004, 22005}
	// Distinct roots and ports but the same run label still conflict.
	checkExpected(t,p,inventory(checkFixturePlan(t,req)),Hold,"resource-conflict")
	req.RunID = "case-2"
	req.ProbePort = 20001
	checkExpected(t,p,inventory(checkFixturePlan(t,req)),Hold,"resource-conflict")
	req.ProbePort = 22001
	checkExpected(t,p,inventory(checkFixturePlan(t,req)),ModelClear,"model-clear")
}

func TestCheckMalformedAndBounds(t *testing.T) {
	p := checkFixturePlan(t, fixtureRequest(All))
	bad := []Resource{
		{}, {Kind:"unknown",Name:"name",Value:"/x"},
		{Kind:Port,Name:"name"}, {Kind:Port,Name:"name",Number:1,Value:"bad"},
		{Kind:Path,Name:"name",Value:"/x",Number:1},
		{Kind:Path,Name:"name",Value:".x"},
		{Kind:Label,Name:"name",Value:"valid",Number:1},
		{Kind:Label,Name:"name",Value:""},
		{Kind:Label,Name:"name",Value:strings.Repeat("x",65)},
		{Kind:Label,Name:"name",Value:"bad label"},
		{Kind:Label,Name:"name",Value:"bad.label"},
		{Kind:Label,Name:"name",Value:"bad/label"},
		{Kind:Label,Name:"name",Value:"é"},
		{Kind:Path,Name:"",Value:"/x"},
		{Kind:Path,Name:strings.Repeat("x",65),Value:"/x"},
		{Kind:Path,Name:"bad name",Value:"/x"},
		{Kind:Path,Name:"bad.name",Value:"/x"},
		{Kind:Path,Name:"é",Value:"/x"},
	}
	for _, v := range []string{"","x","/x//y","/x/","/x/./y","/x/../y","//","/../x","/./x","/x\\y","/x y","/x\x00","/x\n","/é","/x%2fy","/"+strings.Repeat("x",256)} {
		bad=append(bad, Resource{Kind:Path,Name:"name",Value:v})
	}
	for i, r := range bad {
		t.Run(strconv.Itoa(i),func(t *testing.T) {
			checkExpected(t,p,checkSnapshot(checkPresent(r)),Hold,"invalid-observation")
		})
	}
	checkExpected(t,p,checkSnapshot(
		checkPresent(Resource{Kind:Path,Name:strings.Repeat("N",64),Value:"/"+strings.Repeat("x",255)}),
		checkPresent(Resource{Kind:Path,Name:"dots",Value:"/foo-bar_0/.hidden/a..b"}),
		checkPresent(Resource{Kind:Label,Name:"name",Value:strings.Repeat("x",64)}),
		checkPresent(Resource{Kind:Port,Name:"port",Number:1}),
	),ModelClear,"model-clear")
	valid:=make([]Observed,256)
	for i:=range valid {
		valid[i]=checkPresent(Resource{Kind:Label,Name:"item",Value:"other-"+strconv.Itoa(i)})
	}
	checkExpected(t,p,checkSnapshot(valid...),ModelClear,"model-clear")
	valid=append(valid,checkPresent(Resource{Kind:Label,Name:"item",Value:"over-limit"}))
	checkExpected(t,p,checkSnapshot(valid...),Hold,"snapshot-limit")
}

func TestCheckConcurrentReadOnly(t *testing.T) {
	p := checkFixturePlan(t, fixtureRequest(All))
	s := checkSnapshot(checkPresent(Resource{Kind:Label,Name:"name",Value:"elsewhere"}))
	before := append([]Observed(nil),s.Observed...)
	planBefore := p.Resources()
	const workers=32
	results:=make(chan Result,workers)
	for i:=0;i<workers;i++ {
		go func(){ results<-Check(p,s) }()
	}
	for i:=0;i<workers;i++ {
		if got:=<-results; got!=(Result{Status:ModelClear,Reason:"model-clear"}) {
			t.Fatalf("Check = %+v",got)
		}
	}
	if !reflect.DeepEqual(s.Observed,before)||!reflect.DeepEqual(p.Resources(),planBefore) {
		t.Fatal("Check altered shared read-only fixture")
	}
}
