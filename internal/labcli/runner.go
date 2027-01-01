package labcli

import (
	"encoding/json"
	"errors"
	"io"

	"vward/internal/configtransfer"
	"vward/internal/diagnostic"
	"vward/internal/labidentity"
	"vward/internal/tunnelinventory"
)

const (
	productVersion = "2.0.0"
	versionLine = "VWARD " + productVersion + " | LAB | NOT RELEASE | synthetic-only\n"
	helpText = versionLine + "Read-only synthetic commands:\n" +
		"  help, --help (or no arguments)\n" +
		"  version, --version\n" +
		"  info\n" +
		"  diagnostic\n" +
		"  logs summary\n" +
		"  tunnel inventory\n" +
		"  config preview\n" +
		"No actual router state is read or changed.\n"
	invalidUsage = "VWARD LAB | synthetic-only: invalid usage\n"
	failureText = "VWARD LAB | synthetic-only: HOLD\n"
	maxOutput = 16 * 1024
)

// Run accepts only exact fixed argument sequences; supplied arguments are
// never forwarded to any model or echoed in output. All responses are built
// and validated before the one attempted stdout write.
func Run(args []string, out, errOut io.Writer) int {
	var response []byte
	var err error
	switch {
	case len(args) == 0 || len(args) == 1 && (args[0] == "help" || args[0] == "--help"):
		response = []byte(helpText)
	case len(args) == 1 && (args[0] == "version" || args[0] == "--version"):
		response = []byte(versionLine)
	case len(args) == 1 && args[0] == "info":
		response, err = jsonResponse(infoData())
	case len(args) == 1 && args[0] == "diagnostic":
		response, err = jsonResponse(diagnosticData())
	case len(args) == 2 && args[0] == "logs" && args[1] == "summary":
		response, err = jsonResponse(eventData())
	case len(args) == 2 && args[0] == "tunnel" && args[1] == "inventory":
		response, err = jsonResponse(inventoryData())
	case len(args) == 2 && args[0] == "config" && args[1] == "preview":
		response, err = jsonResponse(previewData())
	default:
		return writeError(errOut, invalidUsage, 2)
	}
	if err != nil || len(response) == 0 || len(response) > maxOutput || out == nil {
		return writeError(errOut, failureText, 1)
	}
	n, err := out.Write(response)
	if err != nil || n != len(response) {
		// A partial write cannot be undone. Never report success for one.
		return writeError(errOut, failureText, 1)
	}
	return 0
}

func writeError(w io.Writer, message string, code int) int {
	if w == nil {
		return 1
	}
	n, err := w.Write([]byte(message))
	if err != nil || n != len(message) {
		return 1
	}
	return code
}

type responseEnvelope struct {
	Version string          `json:"version"`
	Channel string          `json:"channel"`
	Scope   string          `json:"scope"`
	Release bool            `json:"release"`
	Data    json.RawMessage `json:"data"`
}

// jsonResponse only receives bytes from the existing validated fixture models
// and fixed typed display adapters below. It does not accept CLI input JSON.
func jsonResponse(data []byte, err error) ([]byte, error) {
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data) >= maxOutput || !json.Valid(data) {
		return nil, errors.New("invalid synthetic response")
	}
	b, err := json.Marshal(responseEnvelope{
		Version: productVersion, Channel: "LAB", Scope: "synthetic",
		Release: false, Data: json.RawMessage(data),
	})
	if err != nil || len(b) >= maxOutput {
		return nil, errors.New("invalid synthetic response")
	}
	return append(b, '\n'), nil
}

// These fixed values describe imaginary local fixtures only. No path, port,
// version, interface state, or observation below is read from the host.
func infoData() ([]byte, error) {
	req := labidentity.Request{
		FixtureRoot: "/tmp/vward-lab-test-cli", RunID: "fixture",
		Mode: labidentity.VPN, ProbePort: 20001,
	}
	p, err := labidentity.Build(req)
	if err != nil {
		return nil, err
	}
	status := labidentity.Check(p, labidentity.Snapshot{Complete: true}).Status
	return json.Marshal(struct {
		DeclaredMode labidentity.Mode   `json:"declared_mode"`
		Status       labidentity.Status `json:"status"`
	}{DeclaredMode: req.Mode, Status: status})
}

func diagnosticData() ([]byte, error) {
	r, err := diagnostic.Build(diagnostic.Snapshot{
		AsOf: 1000, Version: diagnostic.Version{Known: true, Major: 2},
		Mode: diagnostic.ModeVPN, Model: diagnostic.ModelUnknown, Arch: diagnostic.ArchUnknown,
		VPNBackend: diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Unavailable},
		TunnelIPv4ConflictFree: diagnostic.Observation{Value: diagnostic.Positive, Reason: diagnostic.Observed, At: 699},
		DomainPending: diagnostic.Observation{Value: diagnostic.Disabled, Reason: diagnostic.DisabledReason, At: 1000},
		IPPending: diagnostic.Observation{Value: diagnostic.Unknown, Reason: diagnostic.Timeout},
		DomainGroupCount: diagnostic.Metric{Known: true, At: 1000, Count: 0},
	})
	if err != nil {
		return nil, err
	}
	return r.JSON()
}

func eventData() ([]byte, error) {
	// Incomplete supplied observations are unknown, not an empty real log.
	r, err := diagnostic.SummarizeEvents(diagnostic.EventSnapshot{
		Complete: false, AsOf: 1000, WindowSeconds: 60,
	})
	if err != nil {
		return nil, err
	}
	return r.JSON()
}

type inventoryEntry struct {
	ID        string                     `json:"id"`
	Family    tunnelinventory.Family     `json:"family"`
	Role      tunnelinventory.Role       `json:"role"`
	State     tunnelinventory.LinkState  `json:"state"`
	Link      tunnelinventory.LinkState  `json:"link"`
	Candidate bool                       `json:"candidate"`
	Ready     bool                       `json:"ready"`
	Uncertain bool                       `json:"uncertain"`
}

type modelRecommendation struct {
	Status tunnelinventory.Status `json:"status"`
	Reason string                 `json:"reason"`
	ID     string                 `json:"id"`
}

type inventoryDisplay struct {
	Entries        []inventoryEntry    `json:"entries"`
	Recommendation modelRecommendation `json:"recommendation"`
}

func inventoryData() ([]byte, error) {
	inv, err := tunnelinventory.Build(tunnelinventory.Snapshot{
		Complete: true, Interfaces: []tunnelinventory.Record{
			{ID: "fixture-provider", NativeType: "ethernet", Role: tunnelinventory.RoleProvider, State: tunnelinventory.StateUp, Link: tunnelinventory.StateUp, NativeRoute: tunnelinventory.CapabilityNA},
			{ID: "fixture-lan", NativeType: "bridge", Role: tunnelinventory.RoleLAN, State: tunnelinventory.StateUp, Link: tunnelinventory.StateUp, NativeRoute: tunnelinventory.CapabilityNA},
			{ID: "fixture-existing-vpn", NativeType: "wireguard", Role: tunnelinventory.RoleExistingVPN, State: tunnelinventory.StateUp, Link: tunnelinventory.StateUp, NativeRoute: tunnelinventory.CapabilityYes},
		},
	})
	if err != nil {
		return nil, err
	}
	// This is a recommendation over fixture IDs, not real route selection.
	selected := tunnelinventory.Select(inv, tunnelinventory.Choice{})
	entries := inv.Entries()
	view := inventoryDisplay{
		Entries: make([]inventoryEntry, 0, len(entries)),
		Recommendation: modelRecommendation{Status: selected.Status, Reason: selected.Reason, ID: selected.ID},
	}
	for _, e := range entries {
		view.Entries = append(view.Entries, inventoryEntry{
			ID: e.ID, Family: e.Family, Role: e.Role, State: e.State, Link: e.Link,
			Candidate: e.Candidate, Ready: e.Ready, Uncertain: e.Uncertain,
		})
	}
	return json.Marshal(view)
}

func previewData() ([]byte, error) {
	current, err := configtransfer.Decode([]byte(`{"schema":1,"components":{"intent":"vpn"},"failover":{"auto_server":true,"auto_country":false,"max_health_latency_ms":500}}`))
	if err != nil {
		return nil, err
	}
	candidate, err := configtransfer.Decode([]byte(`{"schema":1,"components":{"intent":"all"}}`))
	if err != nil {
		return nil, err
	}
	p, err := configtransfer.Preview(current, candidate)
	if err != nil {
		return nil, err
	}
	return p.JSON()
}
