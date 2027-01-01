package labidentity

import (
	"errors"
	"reflect"
	"strings"
	"testing"
)

func fixtureRequest(mode Mode) Request {
	req := Request{FixtureRoot: "/tmp/vward-lab-test-suite", RunID: "case-1", Mode: mode}
	if mode == All || mode == VPN {
		req.ProbePort = 20001
	}
	if mode == All || mode == ADS {
		req.ADSPorts = [4]uint16{20002, 20003, 20004, 20005}
	}
	return req
}

func fixtureResources(mode Mode) []Resource {
	const root = "/tmp/vward-lab-test-suite/case-1"
	const label = "vward-lab-case-1"
	common := []Resource{
		{Kind: Path, Name: "root", Value: root},
		{Kind: Path, Name: "config", Value: root + "/config"},
		{Kind: Path, Name: "runtime", Value: root + "/runtime"},
		{Kind: Path, Name: "logs", Value: root + "/logs"},
		{Kind: Label, Name: "package", Value: label},
	}
	vpn := []Resource{
		{Kind: Path, Name: "vpn-runtime", Value: root + "/runtime/vpn"},
		{Kind: Path, Name: "vpn-socket", Value: root + "/runtime/vpn/control.sock"},
		{Kind: Path, Name: "vpn-pid", Value: root + "/runtime/vpn/pid"},
		{Kind: Path, Name: "vpn-log", Value: root + "/logs/vpn.log"},
		{Kind: Label, Name: "vpn-process", Value: label + "-vpn"},
		{Kind: Port, Name: "vpn-probe", Number: 20001},
	}
	ads := []Resource{
		{Kind: Path, Name: "ads-config", Value: root + "/config/ads"},
		{Kind: Path, Name: "ads-runtime", Value: root + "/runtime/ads"},
		{Kind: Path, Name: "ads-pid", Value: root + "/runtime/ads/pid"},
		{Kind: Path, Name: "ads-log", Value: root + "/logs/ads.log"},
		{Kind: Label, Name: "ads-process", Value: label + "-ads"},
		{Kind: Label, Name: "ads-profile-base", Value: label + "-ads-base"},
		{Kind: Port, Name: "ads-port-base", Number: 20002},
		{Kind: Label, Name: "ads-profile-tv", Value: label + "-ads-tv"},
		{Kind: Port, Name: "ads-port-tv", Number: 20003},
		{Kind: Label, Name: "ads-profile-mobile", Value: label + "-ads-mobile"},
		{Kind: Port, Name: "ads-port-mobile", Number: 20004},
		{Kind: Label, Name: "ads-profile-iot", Value: label + "-ads-iot"},
		{Kind: Port, Name: "ads-port-iot", Number: 20005},
	}
	if mode == All || mode == VPN {
		common = append(common, vpn...)
	}
	if mode == All || mode == ADS {
		common = append(common, ads...)
	}
	return common
}

func TestBuildModeResources(t *testing.T) {
	for _, tc := range []struct {
		mode Mode
		size int
	}{{All, 24}, {VPN, 11}, {ADS, 18}} {
		t.Run(string(tc.mode), func(t *testing.T) {
			p, err := Build(fixtureRequest(tc.mode))
			if err != nil {
				t.Fatalf("Build: %v", err)
			}
			got := p.Resources()
			if len(got) != tc.size || !reflect.DeepEqual(got, fixtureResources(tc.mode)) {
				t.Fatalf("resource sequence = %#v; want %#v", got, fixtureResources(tc.mode))
			}
			names := make(map[string]bool)
			values := make(map[Resource]bool)
			for _, r := range got {
				if names[r.Name] {
					t.Fatalf("duplicate resource name: %q", r.Name)
				}
				names[r.Name] = true
				key := Resource{Kind: r.Kind, Value: r.Value, Number: r.Number}
				if values[key] {
					t.Fatalf("duplicate resource identity: %#v", key)
				}
				values[key] = true
			}
		})
	}
	for _, tc := range []struct {
		root string
		id string
		port uint16
	}{
		{"/tmp/vward-lab-test-a", "z", 1024},
		{"/tmp/vward-lab-test-" + strings.Repeat("x", 24), strings.Repeat("9", 24), 65535},
		{"/tmp/vward-lab-test-a-b", "a-0-z", 15352},
	} {
		req := Request{FixtureRoot: tc.root, RunID: tc.id, Mode: VPN, ProbePort: tc.port}
		p, err := Build(req)
		if err != nil || len(p.Resources()) != 11 {
			t.Fatalf("valid bounded request rejected: %v", err)
		}
	}
}

func TestBuildRejectsInvalidInput(t *testing.T) {
	check := func(t *testing.T, req Request) {
		t.Helper()
		p, err := Build(req)
		if !errors.Is(err, ErrHold) {
			t.Fatalf("Build error = %v; want ErrHold", err)
		}
		if len(p.Resources()) != 0 {
			t.Fatal("invalid request returned partial resources")
		}
		if len(err.Error()) > 128 || strings.Contains(err.Error(), "private-fixture-marker") {
			t.Fatal("unbounded or raw-input HOLD diagnostic")
		}
	}
	badRoots := []string{
		"", "/", "/opt", "/tmp/vward1", "/tmp/vward-ads", "tmp/vward-lab-test-a",
		"/tmp/vward-lab-test", "/tmp/vward-lab-test-", "/tmp/vward-lab-testing-a",
		"/tmp/vward-lab-test-a/b", "/tmp//vward-lab-test-a", "/tmp/vward-lab-test-a/",
		"/tmp/vward-lab-test-a/..", "/tmp/./vward-lab-test-a", "/tmp/vward-lab-test-.",
		"/tmp/vward-lab-test-..", "/tmp/vward-lab-test-a\\b", "/tmp/vward-lab-test-a\x00",
		"/tmp/vward-lab-test-a\n", "/tmp/vward-lab-test-a b", "/tmp/vward-lab-test-A",
		"/tmp/vward-lab-test-é", "/tmp/vward-lab-test--a", "/tmp/vward-lab-test-a-",
		"/tmp/vward-lab-test-" + strings.Repeat("x", 25), "/private-fixture-marker",
	}
	for i, root := range badRoots {
		req := fixtureRequest(All)
		req.FixtureRoot = root
		t.Run("bad-root-"+fixtureIndex(i), func(t *testing.T) { check(t, req) })
	}
	badIDs := []string{"", "-", "-x", "x-", "X", "a_b", "a/b", ".", "..", "x.y", "a\\b", "é", "x y", "x\t", "x\x00", strings.Repeat("x", 25), "private-fixture-marker!"}
	for i, id := range badIDs {
		req := fixtureRequest(All)
		req.RunID = id
		t.Run("bad-id-"+fixtureIndex(i), func(t *testing.T) { check(t, req) })
	}
	for i, mode := range []Mode{"", "ALL", "Vpn", "both", "private-fixture-marker"} {
		req := fixtureRequest(All)
		req.Mode = mode
		t.Run("bad-mode-"+fixtureIndex(i), func(t *testing.T) { check(t, req) })
	}
	check(t, Request{})
	for _, port := range []uint16{0, 1, 53, 1023, 15353, 15354, 15355, 15356, 15357, 15358, 15359, 15360, 17801} {
		req := fixtureRequest(All)
		req.ProbePort = port
		check(t, req)
		for index := range req.ADSPorts {
			req := fixtureRequest(All)
			req.ADSPorts[index] = port
			check(t, req)
		}
	}
	req := fixtureRequest(All)
	req.ADSPorts[3] = req.ProbePort
	check(t, req)
	req = fixtureRequest(All)
	req.ADSPorts[3] = req.ADSPorts[0]
	check(t, req)
	req = fixtureRequest(VPN)
	req.ADSPorts[0] = 20002
	check(t, req)
	req = fixtureRequest(ADS)
	req.ProbePort = 20001
	check(t, req)
}

func fixtureIndex(i int) string {
	const digits = "0123456789"
	if i < 10 {
		return string(digits[i])
	}
	return string([]byte{digits[i/10], digits[i%10]})
}

func TestResourcesDefensiveCopy(t *testing.T) {
	p, err := Build(fixtureRequest(All))
	if err != nil {
		t.Fatal(err)
	}
	first := p.Resources()
	first[0].Name = "changed"
	first[1].Value = "changed"
	first[len(first)-1].Number = 1
	if got := p.Resources(); !reflect.DeepEqual(got, fixtureResources(All)) {
		t.Fatal("Resources exposed mutable plan state")
	}
	if len((Plan{}).Resources()) != 0 {
		t.Fatal("zero plan returned resources")
	}
}

func TestBuildConcurrentDeterministic(t *testing.T) {
	type report struct {
		resources []Resource
		err error
	}
	const workers = 32
	results := make(chan report, workers)
	req := fixtureRequest(All)
	for i := 0; i < workers; i++ {
		go func() {
			p, err := Build(req)
			results <- report{resources: p.Resources(), err: err}
		}()
	}
	want := fixtureResources(All)
	for i := 0; i < workers; i++ {
		r := <-results
		if r.err != nil || !reflect.DeepEqual(r.resources, want) {
			t.Fatalf("concurrent build mismatch: %v", r.err)
		}
	}
}
