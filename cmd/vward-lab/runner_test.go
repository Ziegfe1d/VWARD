package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"testing"

	"vward/internal/configtransfer"
	"vward/internal/diagnostic"
	"vward/internal/labidentity"
	"vward/internal/tunnelinventory"
)

const expectedVersion = "VWARD 2.0.0 | LAB | NOT RELEASE | synthetic-only\n"
const expectedHelp = expectedVersion + "Read-only synthetic commands:\n" +
	"  help, --help (or no arguments)\n" +
	"  version, --version\n" +
	"  info\n" +
	"  diagnostic\n" +
	"  logs summary\n" +
	"  tunnel inventory\n" +
	"  config preview\n" +
	"  panel preview\n" +
	"No actual router state is read or changed.\n"
const expectedUsageError = "VWARD LAB | synthetic-only: invalid usage\n"
const expectedFailure = "VWARD LAB | synthetic-only: HOLD\n"

func invoke(args ...string) (int, string, string) {
	var out, errOut bytes.Buffer
	code := run(args, &out, &errOut)
	return code, out.String(), errOut.String()
}

func requireOutput(t *testing.T, args []string, want string) {
	t.Helper()
	code, out, stderr := invoke(args...)
	if code != 0 || stderr != "" || out != want {
		t.Errorf("unexpected fixed command response: code=%d stdout=%q stderr=%q", code, out, stderr)
	}
}

func envelope(data []byte) string {
	return `{"version":"2.0.0","channel":"LAB","scope":"synthetic","release":false,"data":` + string(data) + "}\n"
}

func TestVersionExact(t *testing.T) {
	for _, cmd := range []string{"version", "--version"} {
		requireOutput(t, []string{cmd}, expectedVersion)
	}
}

func TestHelpExact(t *testing.T) {
	for _, args := range [][]string{nil, {}, {"help"}, {"--help"}} {
		requireOutput(t, args, expectedHelp)
	}
}

func TestInfoSynthetic(t *testing.T) {
	req := labidentity.Request{
		FixtureRoot: "/tmp/vward-lab-test-cli", RunID: "fixture",
		Mode: labidentity.VPN, ProbePort: 20001,
	}
	p, err := labidentity.Build(req)
	if err != nil {
		t.Fatal(err)
	}
	status := labidentity.Check(p, labidentity.Snapshot{Complete: true}).Status
	if status != labidentity.ModelClear {
		t.Fatal("inconsistent intended fixture")
	}
	want := envelope([]byte(`{"declared_mode":"vpn","status":"` + string(status) + `"}`))
	requireOutput(t, []string{"info"}, want)
	_, out, _ := invoke("info")
	for _, bad := range []string{req.FixtureRoot, req.RunID, "20001", "ownership", "installed"} {
		if strings.Contains(out, bad) {
			t.Errorf("info exposed unexpected field or claim %q", bad)
		}
	}
}

func TestDiagnosticParity(t *testing.T) {
	// Independently supply the same fixed typed fixture to the existing model.
	s := diagnostic.Snapshot{
		AsOf: 1000, Version: diagnostic.Version{Known: true, Major: 2},
		Mode: diagnostic.ModeVPN, Model: diagnostic.ModelUnknown, Arch: diagnostic.ArchUnknown,
		VPNBackend: diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Unavailable},
		TunnelIPv4ConflictFree: diagnostic.Observation{Value: diagnostic.Positive, Reason: diagnostic.Observed, At: 699},
		DomainPending: diagnostic.Observation{Value: diagnostic.Disabled, Reason: diagnostic.DisabledReason, At: 1000},
		IPPending: diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Timeout},
		DomainGroupCount: diagnostic.Metric{Known: true, At: 1000, Count: 0},
	}
	r, err := diagnostic.Build(s)
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.JSON()
	if err != nil {
		t.Fatal(err)
	}
	requireOutput(t, []string{"diagnostic"}, envelope(b))
	for _, expected := range []string{
		`"model":"unknown"`, `"arch":"unknown"`,
		`"vpn_backend":{"state":"unknown","reason":"unavailable"`,
		`"tunnel_ipv4_conflict_free":{"state":"unknown","reason":"stale"`,
		`"domain_pending":{"state":"disabled"`, `"ads_backend":{"state":"not_installed"`,
		`"domain_group_count":{"state":"known","count":0`, `"ip_owned_count":{"state":"unknown","count":0`,
	} {
		if !bytes.Contains(b, []byte(expected)) {
			t.Errorf("lost semantic distinction %q", expected)
		}
	}
	for _, bad := range []string{"client_connected", "actual_path", "change_applied", "actual_vpn", "timestamp"} {
		if bytes.Contains(b, []byte(bad)) {
			t.Errorf("unexpected operational claim %q", bad)
		}
	}
}

func TestLogsSummaryParity(t *testing.T) {
	fixture := diagnostic.EventSnapshot{Complete: false, AsOf: 1000, WindowSeconds: 60}
	r, err := diagnostic.SummarizeEvents(fixture)
	if err != nil {
		t.Fatal(err)
	}
	b, err := r.JSON()
	if err != nil {
		t.Fatal(err)
	}
	requireOutput(t, []string{"logs", "summary"}, envelope(b))
	if !bytes.Contains(b, []byte(`"state":"unknown","counts":null`)) {
		t.Fatal("incomplete synthetic events represented as complete")
	}
	fixture.Complete = true
	complete, err := diagnostic.SummarizeEvents(fixture)
	if err != nil {
		t.Fatal(err)
	}
	z, err := complete.JSON()
	if err != nil || bytes.Equal(z, b) || !bytes.Contains(z, []byte(`"state":"known","counts":{`)) {
		t.Fatal("complete empty and incomplete were conflated")
	}
}

func TestTunnelInventoryParity(t *testing.T) {
	fixture := tunnelinventory.Snapshot{Complete: true, Interfaces: []tunnelinventory.Record{
		{ID: "fixture-provider", NativeType: "ethernet", Role: tunnelinventory.RoleProvider, State: tunnelinventory.StateUp, Link: tunnelinventory.StateUp, NativeRoute: tunnelinventory.CapabilityNA},
		{ID: "fixture-lan", NativeType: "bridge", Role: tunnelinventory.RoleLAN, State: tunnelinventory.StateUp, Link: tunnelinventory.StateUp, NativeRoute: tunnelinventory.CapabilityNA},
		{ID: "fixture-existing-vpn", NativeType: "wireguard", Role: tunnelinventory.RoleExistingVPN, State: tunnelinventory.StateUp, Link: tunnelinventory.StateUp, NativeRoute: tunnelinventory.CapabilityYes},
	}}
	inv, err := tunnelinventory.Build(fixture)
	if err != nil {
		t.Fatal(err)
	}
	selected := tunnelinventory.Select(inv, tunnelinventory.Choice{})
	if selected.Status != tunnelinventory.ModelSelected {
		t.Fatal("inconsistent intended fixture")
	}
	type entry struct {
		ID string `json:"id"`
		Family tunnelinventory.Family `json:"family"`
		Role tunnelinventory.Role `json:"role"`
		State tunnelinventory.LinkState `json:"state"`
		Link tunnelinventory.LinkState `json:"link"`
		Candidate bool `json:"candidate"`
		Ready bool `json:"ready"`
		Uncertain bool `json:"uncertain"`
	}
	type recommendation struct {
		Status tunnelinventory.Status `json:"status"`
		Reason string `json:"reason"`
		ID string `json:"id"`
	}
	want := struct {
		Entries []entry `json:"entries"`
		Recommendation recommendation `json:"recommendation"`
	}{Recommendation: recommendation{selected.Status, selected.Reason, selected.ID}}
	for _, e := range inv.Entries() {
		want.Entries = append(want.Entries, entry{e.ID, e.Family, e.Role, e.State, e.Link, e.Candidate, e.Ready, e.Uncertain})
	}
	b, err := json.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	requireOutput(t, []string{"tunnel", "inventory"}, envelope(b))
	if selected.ID != "fixture-existing-vpn" || len(want.Entries) != 3 || !strings.HasPrefix(want.Entries[0].ID, "fixture-") {
		t.Fatal("unexpected fixed inventory model")
	}
}

func TestConfigPreviewParity(t *testing.T) {
	current, err := configtransfer.Decode([]byte(`{"schema":1,"components":{"intent":"vpn"},"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":500}}`))
	if err != nil {
		t.Fatal(err)
	}
	candidate, err := configtransfer.Decode([]byte(`{"schema":1,"components":{"intent":"all"}}`))
	if err != nil {
		t.Fatal(err)
	}
	p, err := configtransfer.Preview(current, candidate)
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.JSON()
	if err != nil {
		t.Fatal(err)
	}
	requireOutput(t, []string{"config", "preview"}, envelope(b))
	if !bytes.Contains(b, []byte(`"scope":"synthetic_preview_only"`)) ||
		bytes.Contains(b, []byte(`"failover"`)) {
		t.Fatal("preview not limited to selected synthetic section")
	}
}

func TestCLIRejectsUnknown(t *testing.T) {
	marker := "opaque-fixture-marker"
	for _, args := range [][]string{
		{marker}, {"info", marker}, {"diagnostic", "--extra"}, {"--help", marker},
		{"Version"}, {"--version", "extra"}, {"logs"}, {"tunnel"}, {"config"},
		{"logs summary"}, {"logs", "summary", marker}, {"tunnel", "select"},
		{"config", "apply"}, {"config", "preview", marker}, {"config", "export-file"},
		{"apply"}, {"start"}, {"stop"}, {"update"}, {"install"}, {"export-file"}, {""},
	} {
		code, out, stderr := invoke(args...)
		if code != 2 || out != "" || stderr != expectedUsageError || strings.Contains(stderr, marker) {
			t.Errorf("unrecognized grammar was accepted or echoed: code=%d", code)
		}
	}
}

func acceptedCommands() [][]string {
	return [][]string{nil, {"help"}, {"--help"}, {"version"}, {"--version"}, {"info"}, {"diagnostic"},
		{"logs", "summary"}, {"tunnel", "inventory"}, {"config", "preview"}, {"panel", "preview"}}
}

func TestCLIOutputBoundedDeterministic(t *testing.T) {
	for _, args := range acceptedCommands() {
		code, want, errOut := invoke(args...)
		if code != 0 || errOut != "" || len(want) == 0 || len(want) > 16*1024 || !strings.HasSuffix(want, "\n") {
			t.Fatal("invalid fixed command result")
		}
		if strings.HasPrefix(want, "{") {
			if !strings.HasPrefix(want, `{"version":"2.0.0","channel":"LAB","scope":"synthetic","release":false,"data":`) ||
				!json.Valid([]byte(want)) {
				t.Fatal("unexpected synthetic JSON envelope")
			}
		} else if len(args)==2 && args[0]=="panel" && args[1]=="preview" {
			if !strings.HasPrefix(want,"<!doctype html>") || !strings.Contains(want,"Синтетические данные") || !strings.Contains(want,"LAB") { t.Fatal("missing offline LAB marker") }
		} else if !strings.HasPrefix(want, expectedVersion) {
			t.Fatal("missing LAB header")
		}
		for i := 0; i < 10; i++ {
			requireOutput(t, args, want)
		}
	}
}

type shortWriter struct{}

func (shortWriter) Write(p []byte) (int, error) { return len(p) - 1, nil }

type errorWriter struct{}

func (errorWriter) Write([]byte) (int, error) { return 0, errors.New("synthetic writer failure marker") }

type fullErrorWriter struct{}

func (fullErrorWriter) Write(p []byte) (int, error) { return len(p), errors.New("synthetic writer failure marker") }

func TestCLIWriterFailure(t *testing.T) {
	for _, args := range [][]string{{"version"}, {"diagnostic"}, {"help"}, {"panel", "preview"}} {
		for _, kind := range []string{"short", "error", "full-error", "nil"} {
			var stderr bytes.Buffer
			var code int
			switch kind {
			case "short":
				code = run(args, shortWriter{}, &stderr)
			case "error":
				code = run(args, errorWriter{}, &stderr)
			case "full-error":
				code = run(args, fullErrorWriter{}, &stderr)
			case "nil":
				code = run(args, nil, &stderr)
			}
			if code != 1 || stderr.String() != expectedFailure {
				t.Errorf("writer failure was not fixed HOLD (%s)", kind)
			}
		}
	}
	var out bytes.Buffer
	if code := run([]string{"opaque-fixture-marker"}, &out, errorWriter{}); code != 1 || out.Len() != 0 {
		t.Fatal("stderr error not surfaced")
	}
	if code := run([]string{"opaque-fixture-marker"}, &out, shortWriter{}); code != 1 || out.Len() != 0 {
		t.Fatal("short stderr write not surfaced")
	}
}

func TestCLIConcurrentReadOnly(t *testing.T) {
	commands := acceptedCommands()
	want := make([]string,len(commands))
	for i, args := range commands {
		code, out, stderr := invoke(args...)
		if code != 0 || stderr != "" {
			t.Fatal("initial synthetic command failed")
		}
		want[i] = out
	}
	var wg sync.WaitGroup
	for i := 0; i < 32; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j, args := range commands {
				code, out, stderr := invoke(args...)
				if code != 0 || stderr != "" || out != want[j] {
					t.Error("parallel synthetic command mismatch")
				}
			}
		}()
	}
	wg.Wait()
}
